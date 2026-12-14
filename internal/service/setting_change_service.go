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

// List is one page of the record of the workspace, newest first. It is for workspace owners and nobody else: a row names who made a change by
// email, and what the settings were, so no key and no member reads it, whatever else they may read.
func (s *SettingChangeService) List(ctx context.Context, req domain.ListSettingChangesRequest) (*domain.SettingChangePage, error) {
	if err := req.Validate(); err != nil {
		return nil, domain.NewValidationError(err.Error())
	}
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, req.WorkspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}
	if userWorkspace.Role != "owner" {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceWorkspace,
			domain.PermissionTypeRead,
			"Insufficient permissions: the record of changes is for workspace owners",
		)
	}

	allowed := append(append([]string{}, domain.SettingChangeSystemWhats...), domain.SettingChangeWorkspaceWhats...)

	page, err := s.repo.List(ctx, req, allowed)
	if err != nil {
		s.logger.WithField("workspace_id", req.WorkspaceID).WithField("error", err.Error()).Error("Failed to read the record of changes")
		return nil, err
	}
	return page, nil
}
