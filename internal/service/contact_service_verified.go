package service

import (
	"context"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/addresscheck"
)

// VerifiedStageInput is what the verified (cold) pipeline stages: the contacts of an upload, or
// the bare addresses of a "check a list".
type VerifiedStageInput struct {
	Kind            string
	Name            string
	ListIDs         []string
	Contacts        []*domain.Contact
	Emails          []string
	ImportAllAnyway bool
	DryRun          bool
	JobID           string
	ContentHash     string
	RowOffset       *int
	CreatedBy       string
}

// verifiedStager stages rows for the background worker. EmailValidationService is the one
// implementation; the contact service holds the interface so it does not depend on it.
type verifiedStager interface {
	StageAuthorized(ctx context.Context, workspaceID string, in VerifiedStageInput) (*domain.EmailValidationStageResult, error)
}

// SetVerifiedStager wires the verified (cold) import mode of contacts.import.
func (s *ContactService) SetVerifiedStager(stager verifiedStager) {
	s.verifiedStager = stager
}

// StageVerifiedImport is the verified mode of contacts.import. It asks what the plain import
// asks (write access to contacts, and to lists when the rows are subscribed) and stages the rows
// in a job instead of writing them: the worker checks each address and inserts the ones that pass.
func (s *ContactService) StageVerifiedImport(ctx context.Context, workspaceID string, contacts []*domain.Contact, listIDs []string, opts domain.VerifiedImportOptions) (*domain.EmailValidationStageResult, error) {
	ctx, user, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}
	if !userWorkspace.HasPermission(domain.PermissionResourceContacts, domain.PermissionTypeWrite) {
		return nil, domain.NewPermissionError(domain.PermissionResourceContacts, domain.PermissionTypeWrite,
			"Insufficient permissions: write access to contacts required")
	}
	if len(listIDs) > 0 && !userWorkspace.HasPermission(domain.PermissionResourceLists, domain.PermissionTypeWrite) {
		return nil, domain.NewPermissionError(domain.PermissionResourceLists, domain.PermissionTypeWrite,
			"Insufficient permissions: write access to lists required")
	}
	if s.verifiedStager == nil {
		return nil, domain.NewValidationError("the verified import is not available on this server")
	}
	for _, contact := range contacts {
		if contact != nil {
			contact.DefaultTrackingConsentSource(domain.TrackingConsentSourceImport)
		}
	}
	createdBy := user.Email
	if createdBy == "" {
		createdBy = user.ID
	}
	result, err := s.verifiedStager.StageAuthorized(ctx, workspaceID, VerifiedStageInput{
		Kind: domain.EmailValidationJobUpload, Name: opts.Name, ListIDs: listIDs, Contacts: contacts,
		ImportAllAnyway: opts.ImportAllAnyway, DryRun: opts.DryRun, JobID: opts.JobID, ContentHash: opts.ContentHash, RowOffset: opts.RowOffset, CreatedBy: createdBy,
	})
	if err != nil {
		return nil, err
	}
	if audit := domain.AuditFromContext(ctx); audit != nil && !opts.DryRun {
		audit.AddMetadata("count", len(contacts))
		audit.AddMetadata("verified", true)
		audit.AddMetadata("job_id", result.JobID)
		audit.AddMetadata("list_ids", listIDs)
	}
	return result, nil
}

// VerifiedRow is a contact whose address the validation pipeline decided, with how.
type VerifiedRow struct {
	Contact *domain.Contact
	// Result is safe, risky or delivered; ReasonCode the caveat of a risky one.
	Result     string
	ReasonCode string
}

// ImportVerified inserts contacts that passed the verified pipeline, through the same bulk path
// as every import (the contacts and their address check results in one transaction, then the
// list subscription), with no signed-in user: the user asked for it when they staged the rows.
// It returns the rows that could not be written, by address, and an error when the subscription
// to the lists failed, in which case the rows are written and will be written again (an import
// is idempotent) until it works.
func (s *ContactService) ImportVerified(ctx context.Context, workspaceID string, rows []VerifiedRow, listIDs []string, at time.Time) (map[string]string, error) {
	failed := map[string]string{}
	contacts := make([]*domain.Contact, 0, len(rows))
	indices := make([]int, 0, len(rows))
	checked := make(map[string]addresscheck.Result, len(rows))
	for i, row := range rows {
		contact := row.Contact
		if contact == nil {
			continue
		}
		contact.DefaultTrackingConsentSource(domain.TrackingConsentSourceImport)
		if err := contact.Validate(); err != nil {
			failed[contact.Email] = fmt.Sprintf("the contact could not be written: %v", err)
			continue
		}
		result := addresscheck.Result{Email: contact.Email, Status: addresscheck.StatusValid, Source: domain.EmailCheckSourceSMTPProbe}
		switch row.Result {
		case domain.EmailValidationResultRisky:
			result.Status = addresscheck.StatusRisky
			result.ReasonCode = row.ReasonCode
		case domain.EmailValidationResultDelivered:
			result.Source = addresscheck.SourceDeliveryHistory
		case domain.EmailValidationResultNotChecked:
			// Added without a mailbox check (its provider's method is off): the contact carries
			// the normal unchecked status and the reason in words.
			result.Status = addresscheck.StatusUnchecked
			result.ReasonCode = row.ReasonCode
		}
		checked[contact.Email] = result
		contacts = append(contacts, contact)
		indices = append(indices, i)
	}
	response := &domain.BatchImportContactsResponse{Operations: []*domain.UpsertContactOperation{}, Rejected: []domain.RejectedContact{}}
	listErr := s.importValidContacts(ctx, workspaceID, contacts, indices, checked, map[string]struct{}{}, at, listIDs, response)
	for _, op := range response.Operations {
		if op != nil && op.Action == domain.UpsertContactOperationError {
			failed[op.Email] = op.Error
		}
	}
	return failed, listErr
}
