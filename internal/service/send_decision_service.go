package service

import (
	"context"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// SendDecisionService answers the route of the comparison of the send decision (docs/send-decision-shadow.md). It reads the two small
// tables and nothing else: no work on the queue.
type SendDecisionService struct {
	authService domain.AuthService
	store       domain.SendDecisionStore
	logger      logger.Logger
	now         func() time.Time
}

// NewSendDecisionService creates a SendDecisionService.
func NewSendDecisionService(authService domain.AuthService, store domain.SendDecisionStore, log logger.Logger) *SendDecisionService {
	return &SendDecisionService{authService: authService, store: store, logger: log, now: time.Now}
}

// Differences is the last 14 days by hour. For owners, and for an API key with the right that reads the sender domains (the read of
// the workspace): the comparison's numbers are the ones Ops and the checker read, not a member's page.
func (s *SendDecisionService) Differences(ctx context.Context, workspaceID string) (*domain.SendDecisionReport, error) {
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}
	byAPIKey := ctx.Value(domain.UserTypeKey) == string(domain.UserTypeAPIKey)
	canRead := userWorkspace.HasPermission(domain.PermissionResourceWorkspace, domain.PermissionTypeRead) ||
		userWorkspace.HasPermission(domain.PermissionResourceWorkspace, domain.PermissionTypeWrite)
	if userWorkspace.Role != "owner" && !(byAPIKey && canRead) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceWorkspace,
			domain.PermissionTypeRead,
			"Insufficient permissions: the differences of the send decision are for workspace owners and API keys that read the sender domains",
		)
	}

	now := s.now().UTC()
	since := now.Truncate(time.Hour).Add(-domain.SendDecisionKeepDays * 24 * time.Hour)
	differences, err := s.store.Differences(ctx, workspaceID, since)
	if err != nil {
		s.logger.WithField("workspace_id", workspaceID).WithField("error", err.Error()).Error("Failed to read the differences of the send decision")
		return nil, err
	}
	questions, err := s.store.Questions(ctx, workspaceID, since)
	if err != nil {
		s.logger.WithField("workspace_id", workspaceID).WithField("error", err.Error()).Error("Failed to read the questions of the send decision")
		return nil, err
	}
	report := domain.BuildSendDecisionReport(since, now, differences, questions)
	return &report, nil
}
