package service

import (
	"context"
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

func (s *DeliverabilityService) ReenableBounced(ctx context.Context, workspaceID, email, listID string) (domain.ContactListStatus, error) {
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return "", fmt.Errorf("failed to authenticate user: %w", err)
	}
	if userWorkspace == nil || !userWorkspace.HasPermission(domain.PermissionResourceLists, domain.PermissionTypeWrite) {
		return "", domain.NewPermissionError(
			domain.PermissionResourceLists,
			domain.PermissionTypeWrite,
			"Insufficient permissions: write access to lists required",
		)
	}
	if !userWorkspace.HasPermission(domain.PermissionResourceContacts, domain.PermissionTypeWrite) {
		return "", domain.NewPermissionError(
			domain.PermissionResourceContacts,
			domain.PermissionTypeWrite,
			"Insufficient permissions: write access to contacts required",
		)
	}

	email = domain.NormalizeEmail(email)
	audit := domain.AuditFromContext(ctx)
	audit.SetWorkspace(workspaceID)
	audit.SetTarget(domain.AuditTargetContact, email, email)
	audit.AddMetadata("list_id", listID)

	restored, err := s.repo.ReenableBounced(ctx, workspaceID, email, listID)
	if err != nil {
		return "", err
	}
	audit.SetChanges(map[string]domain.AuditChange{
		"status": {Old: domain.ContactListStatusBounced, New: restored},
	})
	return restored, nil
}

var _ domain.DeliverabilityServiceInterface = (*DeliverabilityService)(nil)
