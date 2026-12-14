package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// EmailSuppressionService lifts an address's suppression for an operator. A suppression is
// written by contactLists.suppress, the guarded path; nothing else adds one.
type EmailSuppressionService struct {
	repo        domain.EmailSuppressionRepository
	authService domain.AuthService
	logger      logger.Logger
}

// NewEmailSuppressionService creates the lift service.
func NewEmailSuppressionService(repo domain.EmailSuppressionRepository, authService domain.AuthService, log logger.Logger) *EmailSuppressionService {
	return &EmailSuppressionService{repo: repo, authService: authService, logger: log}
}

// Lift removes the address's suppression and records who did it and why. It needs what
// contactLists.suppress needs, the permission to write lists and contacts: it undoes that call.
//
// source is what the caller named of the block: a block set by hand is lifted only when it is exactly
// the block's own source (see EmailSuppressionRepository.Lift).
func (s *EmailSuppressionService) Lift(ctx context.Context, workspaceID, email, reason, source string) (*domain.EmailSuppressionLift, error) {
	ctx, user, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}

	if !userWorkspace.HasPermission(domain.PermissionResourceLists, domain.PermissionTypeWrite) {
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

	liftedBy := user.Email
	if liftedBy == "" {
		liftedBy = user.ID
	}

	lift, err := s.repo.Lift(ctx, workspaceID, email, reason, liftedBy, source)
	if err != nil {
		if errors.Is(err, domain.ErrEmailSuppressionNotFound) {
			return nil, err
		}
		var wrongSource *domain.EmailSuppressionSourceError
		if errors.As(err, &wrongSource) {
			return nil, err
		}
		// No address in the log line: it is a player's.
		s.logger.Error(fmt.Sprintf("Failed to lift an email suppression: %v", err))
		return nil, fmt.Errorf("failed to lift email suppression: %w", err)
	}

	if audit := domain.AuditFromContext(ctx); audit != nil {
		audit.AddMetadata("prior_cause", lift.PriorCause)
		audit.AddMetadata("lists_restored", len(lift.RestoredLists))
		audit.AddMetadata("lists_left_bounced", len(lift.BouncedLists))
	}
	return lift, nil
}
