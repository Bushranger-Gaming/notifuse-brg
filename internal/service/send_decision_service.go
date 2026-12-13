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
	// workspaceRepo writes the switch, and nothing else here.
	workspaceRepo domain.WorkspaceRepository
	logger        logger.Logger
	now           func() time.Time
}

// NewSendDecisionService creates a SendDecisionService.
func NewSendDecisionService(authService domain.AuthService, store domain.SendDecisionStore, workspaceRepo domain.WorkspaceRepository, log logger.Logger) *SendDecisionService {
	return &SendDecisionService{authService: authService, store: store, workspaceRepo: workspaceRepo, logger: log, now: time.Now}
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

// SetShadow switches the comparison on or off, and changes nothing else. It asks for the right a caller needs to end a destination
// slowdown (write access to broadcasts), and not for the owner the sending rules ask for: the comparison changes nothing about what is
// sent, and Ops has to be able to switch it off at night. Every use is recorded, also one that finds the switch already there.
func (s *SendDecisionService) SetShadow(ctx context.Context, req domain.SetDecisionShadowRequest) (*domain.DecisionShadowChange, error) {
	if err := req.Validate(); err != nil {
		return nil, domain.NewValidationError(err.Error())
	}
	ctx, user, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, req.WorkspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}
	if !userWorkspace.HasPermission(slowdownResource, slowdownPermission) {
		return nil, domain.NewPermissionError(slowdownResource, slowdownPermission, "Insufficient permissions: write access to broadcasts required")
	}
	before, err := s.workspaceRepo.SetDecisionShadow(ctx, req.WorkspaceID, req.DecisionShadow, s.now().UTC())
	if err != nil {
		s.logger.WithField("workspace_id", req.WorkspaceID).WithField("error", err.Error()).Error("Failed to switch the comparison of the send decision")
		return nil, err
	}
	change := &domain.DecisionShadowChange{Before: before, After: req.DecisionShadow}
	s.logger.WithFields(map[string]interface{}{
		"event":        "send_decision_shadow_set",
		"workspace_id": req.WorkspaceID,
		"user_id":      user.ID,
		"before":       change.Before,
		"after":        change.After,
	}).Info("The comparison of the send decision was switched")
	if audit := domain.AuditFromContext(ctx); audit != nil {
		audit.SetTarget(domain.AuditTargetWorkspace, req.WorkspaceID, "")
		audit.AddMetadata("before", change.Before)
		audit.AddMetadata("after", change.After)
		audit.SetChanges(domain.AuditDiff(map[string]any{"decision_shadow": change.Before}, map[string]any{"decision_shadow": change.After}))
	}
	return change, nil
}
