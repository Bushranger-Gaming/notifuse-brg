package service

import (
	"context"
	"database/sql"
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
	// ExistingContacts is skip (default) or update.
	ExistingContacts string
	CreatedBy        string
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
		ImportAllAnyway: opts.ImportAllAnyway, DryRun: opts.DryRun, JobID: opts.JobID, ContentHash: opts.ContentHash, RowOffset: opts.RowOffset, ExistingContacts: opts.ExistingContacts, CreatedBy: createdBy,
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

// VerifiedImportOutcome is what an ImportVerified call did, by address.
type VerifiedImportOutcome struct {
	// Failed holds the rows that could not be written, with why.
	Failed map[string]string
	// AlreadyContact holds the addresses that were contacts already (skip mode): left untouched.
	AlreadyContact map[string]struct{}
	// Suppressed holds the addresses on the suppression list: not written.
	Suppressed map[string]struct{}
	// KeptStricter holds the written addresses that kept a stricter protection than their row had.
	KeptStricter map[string]struct{}
	// LeftOffLists holds the written addresses that joined no list because they are protected.
	LeftOffLists map[string]struct{}
}

// ImportVerified inserts contacts that passed the verified pipeline on the caller's transaction:
// the contacts, their address check results and their memberships of ALL the job's lists are
// written there and committed (or not) together with the rows' own state, so a person is either
// on every list with their row inserted, or on none. It goes through the same bulk statements as
// every import, with no signed-in user: the user asked for it when they staged the rows. In skip
// mode an address that is a contact by now is left exactly as it is.
func (s *ContactService) ImportVerified(ctx context.Context, tx *sql.Tx, workspaceID string, rows []VerifiedRow, listIDs []string, skipExisting bool, at time.Time) (*VerifiedImportOutcome, error) {
	outcome := &VerifiedImportOutcome{Failed: map[string]string{}, AlreadyContact: map[string]struct{}{}, Suppressed: map[string]struct{}{}, KeptStricter: map[string]struct{}{}, LeftOffLists: map[string]struct{}{}}
	// Always, whoever made the upload: it runs later, with nobody signed in. Read now and not at the
	// staging, for the upload can run for days.
	protection, err := s.contactProtection(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	contacts := make([]*domain.Contact, 0, len(rows))
	checks := make([]domain.EmailCheckWrite, 0, len(rows))
	for _, row := range rows {
		contact := row.Contact
		if contact == nil {
			continue
		}
		contact.DefaultTrackingConsentSource(domain.TrackingConsentSourceImport)
		protection.Settle(contact)
		if err := contact.Validate(); err != nil {
			outcome.Failed[contact.Email] = fmt.Sprintf("the contact could not be written: %v", err)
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
		contacts = append(contacts, contact)
		checks = append(checks, emailCheckWrite(result, at))
	}
	written, err := s.repo.WriteVerifiedContacts(ctx, tx, domain.VerifiedContactsWrite{
		Contacts: contacts, Checks: checks, ListIDs: listIDs, SkipExisting: skipExisting, Protection: protection,
	})
	if err != nil {
		return nil, err
	}
	for _, email := range written.AlreadyContact {
		outcome.AlreadyContact[email] = struct{}{}
	}
	for _, email := range written.KeptStricter {
		outcome.KeptStricter[email] = struct{}{}
	}
	for _, email := range written.LeftOffLists {
		outcome.LeftOffLists[email] = struct{}{}
	}
	for _, email := range written.Suppressed {
		outcome.Suppressed[email] = struct{}{}
	}
	return outcome, nil
}
