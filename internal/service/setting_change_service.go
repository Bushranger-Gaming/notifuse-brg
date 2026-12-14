package service

import (
	"context"
	"fmt"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// SettingChangeService answers the route that lists the record of changes (docs/setting-changes.md). It reads the rows the database wrote and
// nothing else: no work on any watched table.
type SettingChangeService struct {
	authService domain.AuthService
	repo        domain.SettingChangeRepository
	logger      logger.Logger
}

var _ domain.SettingChangeService = (*SettingChangeService)(nil)

// NewSettingChangeService creates a SettingChangeService.
func NewSettingChangeService(authService domain.AuthService, repo domain.SettingChangeRepository, log logger.Logger) *SettingChangeService {
	return &SettingChangeService{authService: authService, repo: repo, logger: log}
}

// List is one page of the record of the workspace, newest first. It is for workspace owners, and for an API key with the right that reads the
// workspace, as the comparison of the send decision is. It shows no more than the console's own pages would show that caller: a key sees the
// changes of the flows or the broadcasts only when it may read them.
func (s *SettingChangeService) List(ctx context.Context, req domain.ListSettingChangesRequest) (*domain.SettingChangePage, error) {
	if err := req.Validate(); err != nil {
		return nil, domain.NewValidationError(err.Error())
	}
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, req.WorkspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}
	byAPIKey := ctx.Value(domain.UserTypeKey) == string(domain.UserTypeAPIKey)
	canRead := userWorkspace.HasPermission(domain.PermissionResourceWorkspace, domain.PermissionTypeRead) ||
		userWorkspace.HasPermission(domain.PermissionResourceWorkspace, domain.PermissionTypeWrite)
	owner := userWorkspace.Role == "owner"
	if !owner && !(byAPIKey && canRead) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceWorkspace,
			domain.PermissionTypeRead,
			"Insufficient permissions: the record of changes is for workspace owners and API keys that read the workspace",
		)
	}

	allowed := append(append([]string{}, domain.SettingChangeSystemWhats...), domain.SettingChangeWorkspaceWhats...)
	if !owner {
		allowed = []string{"workspaces", "sender_domains", "night_pauses"}
		if userWorkspace.HasPermission(domain.PermissionResourceAutomations, domain.PermissionTypeRead) {
			allowed = append(allowed, "automations")
		}
		if userWorkspace.HasPermission(domain.PermissionResourceBroadcasts, domain.PermissionTypeRead) {
			allowed = append(allowed, "broadcasts")
		}
	}
	if req.What != "" {
		permitted := false
		for _, name := range allowed {
			permitted = permitted || name == req.What
		}
		if !permitted {
			return nil, domain.NewPermissionError(
				domain.PermissionResourceWorkspace,
				domain.PermissionTypeRead,
				"Insufficient permissions: this key may not read the changes of "+req.What,
			)
		}
	}

	page, err := s.repo.List(ctx, req, allowed)
	if err != nil {
		s.logger.WithField("workspace_id", req.WorkspaceID).WithField("error", err.Error()).Error("Failed to read the record of changes")
		return nil, err
	}
	return page, nil
}
