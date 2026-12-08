package service

import (
	"context"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// IntegrationSlowdownService sets and clears the temporary slowdowns of an email
// integration's destination groups. A slowdown lowers what the queue worker sends to one
// group (Gmail, say) for a while, so that a caller who sees the group's servers refusing
// mail, our sync reading a provider's throttling reports, can slow it down without being
// allowed to edit the integration.
type IntegrationSlowdownService struct {
	authService   domain.AuthService
	workspaceRepo domain.WorkspaceRepository
	logger        logger.Logger
	now           func() time.Time
}

// NewIntegrationSlowdownService creates an IntegrationSlowdownService
func NewIntegrationSlowdownService(
	authService domain.AuthService,
	workspaceRepo domain.WorkspaceRepository,
	logger logger.Logger,
) *IntegrationSlowdownService {
	return &IntegrationSlowdownService{
		authService:   authService,
		workspaceRepo: workspaceRepo,
		logger:        logger,
		now:           time.Now,
	}
}

// slowdownPermission is what a caller needs: write access to broadcasts. The slowdown
// changes the pace of the sends of broadcasts and automations alike, and the nearest grant
// there is for running campaigns is the one to manage broadcasts. It is deliberately not the
// workspace owner role the integration form asks for: the API can only hold sends back, for
// at most a day, and an API key that is not an owner is how it is meant to be called.
const (
	slowdownResource   = domain.PermissionResourceBroadcasts
	slowdownPermission = domain.PermissionTypeWrite
)

// SetDestinationSlowdown slows a destination group of an email integration down to a
// factor of its limit until a time, replacing the group's earlier slowdown, and returns the
// slowdowns in force afterwards. It writes the integration's slowdowns and nothing else of it.
func (s *IntegrationSlowdownService) SetDestinationSlowdown(ctx context.Context, req domain.SetDestinationSlowdownRequest) ([]domain.DestinationSlowdown, error) {
	ctx, err := s.authorize(ctx, req.WorkspaceID)
	if err != nil {
		return nil, err
	}

	now := s.now()
	var before []domain.DestinationSlowdown
	after, err := s.workspaceRepo.UpdateIntegrationDestinationSlowdowns(ctx, req.WorkspaceID, req.IntegrationID,
		func(current []domain.DestinationSlowdown) ([]domain.DestinationSlowdown, error) {
			before = current
			return domain.WithDestinationSlowdown(current, req.Slowdown(), now), nil
		})
	if err != nil {
		s.logger.WithField("workspace_id", req.WorkspaceID).WithField("integration_id", req.IntegrationID).
			WithField("error", err.Error()).Error("Failed to set destination slowdown")
		return nil, err
	}

	s.audit(ctx, req.IntegrationID, req.Group, before, after)
	if audit := domain.AuditFromContext(ctx); audit != nil {
		audit.AddMetadata("factor", req.Factor)
		audit.AddMetadata("until", req.Until.UTC().Format(time.RFC3339))
		audit.AddMetadata("reason", req.Reason)
	}
	return after, nil
}

// ClearDestinationSlowdown ends a destination group's slowdown and returns the slowdowns in
// force afterwards. A group with none is not an error: it is already as asked.
func (s *IntegrationSlowdownService) ClearDestinationSlowdown(ctx context.Context, req domain.ClearDestinationSlowdownRequest) ([]domain.DestinationSlowdown, error) {
	ctx, err := s.authorize(ctx, req.WorkspaceID)
	if err != nil {
		return nil, err
	}

	now := s.now()
	var before []domain.DestinationSlowdown
	after, err := s.workspaceRepo.UpdateIntegrationDestinationSlowdowns(ctx, req.WorkspaceID, req.IntegrationID,
		func(current []domain.DestinationSlowdown) ([]domain.DestinationSlowdown, error) {
			before = current
			return domain.WithoutDestinationSlowdown(current, req.Group, now), nil
		})
	if err != nil {
		s.logger.WithField("workspace_id", req.WorkspaceID).WithField("integration_id", req.IntegrationID).
			WithField("error", err.Error()).Error("Failed to clear destination slowdown")
		return nil, err
	}

	s.audit(ctx, req.IntegrationID, req.Group, before, after)
	return after, nil
}

// authorize authenticates the caller for the workspace and checks the grant. The workspace
// is the one the caller is a member of: an integration of another workspace is never looked
// at, whatever integration_id says.
func (s *IntegrationSlowdownService) authorize(ctx context.Context, workspaceID string) (context.Context, error) {
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return ctx, fmt.Errorf("failed to authenticate user: %w", err)
	}
	if !userWorkspace.HasPermission(slowdownResource, slowdownPermission) {
		return ctx, domain.NewPermissionError(
			slowdownResource,
			slowdownPermission,
			"Insufficient permissions: write access to broadcasts required",
		)
	}
	return ctx, nil
}

// audit names what the request changed: the integration and the slowdowns before and after.
func (s *IntegrationSlowdownService) audit(ctx context.Context, integrationID string, group domain.DestinationGroup, before, after []domain.DestinationSlowdown) {
	record := domain.AuditFromContext(ctx)
	if record == nil {
		return
	}
	record.SetTarget(domain.AuditTargetIntegration, integrationID, "")
	record.AddMetadata("group", string(group))
	record.SetChanges(domain.AuditDiff(
		map[string]any{"destination_slowdowns": nonNilSlowdowns(before)},
		map[string]any{"destination_slowdowns": nonNilSlowdowns(after)},
	))
}

func nonNilSlowdowns(slowdowns []domain.DestinationSlowdown) []domain.DestinationSlowdown {
	if slowdowns == nil {
		return []domain.DestinationSlowdown{}
	}
	return slowdowns
}
