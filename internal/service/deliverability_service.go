package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// DeliverabilityService reads what the console's Deliverability page shows. It
// adds no data of its own: every count comes from the tables the webhook and
// ingest paths write, so the page is a view of them, gated like the Logs page
// that shows the same messages.
type DeliverabilityService struct {
	repo        domain.DeliverabilityRepository
	authService domain.AuthService
	logger      logger.Logger
}

// NewDeliverabilityService creates a DeliverabilityService.
func NewDeliverabilityService(repo domain.DeliverabilityRepository, authService domain.AuthService, logger logger.Logger) *DeliverabilityService {
	return &DeliverabilityService{repo: repo, authService: authService, logger: logger}
}

// authenticate gates a read the way the message history reads are gated: the
// rows carry recipient addresses, so membership alone is not enough and a nil
// membership denies.
func (s *DeliverabilityService) authenticate(ctx context.Context, workspaceID string) (context.Context, error) {
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return ctx, fmt.Errorf("failed to authenticate user: %w", err)
	}
	if userWorkspace == nil || !userWorkspace.HasPermission(domain.PermissionResourceMessageHistory, domain.PermissionTypeRead) {
		return ctx, domain.NewPermissionError(
			domain.PermissionResourceMessageHistory,
			domain.PermissionTypeRead,
			"Insufficient permissions: read access to message history required",
		)
	}
	return ctx, nil
}

// maxDeliverabilityRange bounds the queried date range: the per-day query walks
// message_history by sent date, and no deliverability question needs a decade.
const maxDeliverabilityRange = 366 * 24 * time.Hour

func (s *DeliverabilityService) DailyStats(ctx context.Context, workspaceID string, params domain.DeliverabilityStatsParams) ([]domain.DeliverabilityDay, error) {
	ctx, err := s.authenticate(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if params.To.Sub(params.From) > maxDeliverabilityRange {
		return nil, fmt.Errorf("date range too wide: at most 366 days")
	}

	days, err := s.repo.DailyStats(ctx, workspaceID, params)
	if err != nil {
		s.logger.WithField("workspace_id", workspaceID).
			WithField("error", err.Error()).
			Error("Failed to read daily deliverability")
		return nil, fmt.Errorf("failed to read daily deliverability: %w", err)
	}
	return days, nil
}

func (s *DeliverabilityService) TopBounceReasons(ctx context.Context, workspaceID string, params domain.DeliverabilityStatsParams, limit int) ([]domain.BounceReasonCount, error) {
	ctx, err := s.authenticate(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if params.To.Sub(params.From) > maxDeliverabilityRange {
		return nil, fmt.Errorf("date range too wide: at most 366 days")
	}
	if limit <= 0 || limit > 50 {
		limit = 10
	}

	reasons, err := s.repo.TopBounceReasons(ctx, workspaceID, params, limit)
	if err != nil {
		s.logger.WithField("workspace_id", workspaceID).
			WithField("error", err.Error()).
			Error("Failed to read top bounce reasons")
		return nil, fmt.Errorf("failed to read top bounce reasons: %w", err)
	}
	return reasons, nil
}

func (s *DeliverabilityService) ListSuppressed(ctx context.Context, workspaceID string, params domain.SuppressedListParams) (*domain.SuppressedListResult, error) {
	ctx, err := s.authenticate(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if err := params.Validate(); err != nil {
		return nil, fmt.Errorf("invalid parameters: %w", err)
	}

	result, err := s.repo.ListSuppressed(ctx, workspaceID, params)
	if err != nil {
		s.logger.WithField("workspace_id", workspaceID).
			WithField("error", err.Error()).
			Error("Failed to read suppressed contacts")
		return nil, fmt.Errorf("failed to read suppressed contacts: %w", err)
	}
	return result, nil
}

func (s *DeliverabilityService) ListSuppressedByAddress(ctx context.Context, workspaceID string, params domain.SuppressedListParams) (*domain.SuppressedAddressResult, error) {
	ctx, err := s.authenticate(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if err := params.Validate(); err != nil {
		return nil, fmt.Errorf("invalid parameters: %w", err)
	}

	result, err := s.repo.ListSuppressedByAddress(ctx, workspaceID, params)
	if err != nil {
		s.logger.WithField("workspace_id", workspaceID).
			WithField("error", err.Error()).
			Error("Failed to read suppressed addresses")
		return nil, fmt.Errorf("failed to read suppressed addresses: %w", err)
	}
	return result, nil
}

// ReenableBounced moves the address on each of the lists from bounced back to the status
// it had before the bounce, one list at a time, each in its own locked transaction. Which
// status that was is the repository's call and is never assumed to be active: a list whose
// history does not show it was active or pending before the bounce is refused, so an
// opt-out a bounce once overwrote is not undone. The lists are judged one by one, not as
// a unit: the page the operator ticked them on can be stale, and a complaint or an
// unsubscribe that landed on one list since must leave that list alone without taking the
// others down with it. Every list's outcome is returned, and every change is audited as
// its own row with the status that list actually came back to.
//
// The error is returned for a refusal of the whole call (permissions), or as a
// *domain.ReenableFailedError, with the results, when a list failed on a server error: the
// handler answers that 500, the lists that did go through stay re-enabled.
func (s *DeliverabilityService) ReenableBounced(ctx context.Context, workspaceID, email string, listIDs []string) ([]domain.ReenableListResult, error) {
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}
	if userWorkspace == nil || !userWorkspace.HasPermission(domain.PermissionResourceLists, domain.PermissionTypeWrite) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceLists,
			domain.PermissionTypeWrite,
			"Insufficient permissions: write access to lists required",
		)
	}
	if !userWorkspace.HasPermission(domain.PermissionResourceContacts, domain.PermissionTypeWrite) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceContacts,
			domain.PermissionTypeWrite,
			"Insufficient permissions: write access to contacts required",
		)
	}

	email = domain.NormalizeEmail(email)
	audit := domain.AuditFromContext(ctx)
	audit.SetWorkspace(workspaceID)
	audit.SetTarget(domain.AuditTargetContact, email, email)

	results := make([]domain.ReenableListResult, 0, len(listIDs))
	var notReenabled []string
	var firstFailure error
	reenabled := 0
	for _, listID := range listIDs {
		result := domain.ReenableListResult{ListID: listID}
		restored, err := s.repo.ReenableBounced(ctx, workspaceID, email, listID)

		var refused *domain.SuppressionReenableRefused
		var notFound *domain.ErrContactListNotFound
		switch {
		case err == nil:
			result.Outcome = domain.ReenableOutcomeReenabled
			result.Status = restored
			// The request's own row carries the first change, each further one a row of its
			// own: no list's change is folded into another's, and each says what that list
			// actually came back to (active, or pending), never a blanket "active".
			change := map[string]domain.AuditChange{
				"status": {Old: domain.ContactListStatusBounced, New: restored},
			}
			if reenabled == 0 {
				audit.AddMetadata("list_id", listID)
				audit.SetChanges(change)
			} else {
				audit.AddSibling(change, map[string]any{"list_id": listID})
			}
			reenabled++
		case errors.As(err, &refused):
			result.Outcome = domain.ReenableOutcomeRefused
			result.Status = refused.Status
			result.Reason = refused.Error()
		case errors.As(err, &notFound):
			result.Outcome = domain.ReenableOutcomeNotFound
		default:
			result.Outcome = domain.ReenableOutcomeFailed
			if firstFailure == nil {
				firstFailure = err
			}
			s.logger.WithField("workspace_id", workspaceID).
				WithField("list_id", listID).
				WithField("error", err.Error()).
				Error("Failed to re-enable a bounced contact")
		}
		if result.Outcome != domain.ReenableOutcomeReenabled {
			notReenabled = append(notReenabled, listID)
		}
		results = append(results, result)
	}

	if len(notReenabled) > 0 {
		audit.AddMetadata("not_reenabled", notReenabled)
	}
	if reenabled == 0 || firstFailure != nil {
		// A call that changed nothing, or that hit a server error, is not a success
		// whatever the response says
		if reenabled == 0 {
			audit.AddMetadata("list_ids", listIDs)
		}
		reason := "no_list_reenabled"
		if firstFailure != nil {
			reason = "reenable_failed"
		}
		audit.Fail(reason)
	}
	if firstFailure != nil {
		return results, &domain.ReenableFailedError{Results: results, Err: firstFailure}
	}
	return results, nil
}

var _ domain.DeliverabilityServiceInterface = (*DeliverabilityService)(nil)
