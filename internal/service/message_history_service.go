package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/Notifuse/notifuse/pkg/tracing"
)

// MessageHistoryService implements domain.MessageHistoryService interface
type MessageHistoryService struct {
	repo          domain.MessageHistoryRepository
	workspaceRepo domain.WorkspaceRepository
	logger        logger.Logger
	authService   domain.AuthService
	// emailQueueRepo is read-only here, for the broadcast delivery counts. Message
	// history does not own the queue; it is the only place the console asks about a
	// broadcast often enough to answer "is this finished?" without a second poll.
	emailQueueRepo domain.EmailQueueRepository
}

// NewMessageHistoryService creates a new message history service
func NewMessageHistoryService(repo domain.MessageHistoryRepository, workspaceRepo domain.WorkspaceRepository, logger logger.Logger, authService domain.AuthService, emailQueueRepo domain.EmailQueueRepository) *MessageHistoryService {
	return &MessageHistoryService{
		repo:           repo,
		workspaceRepo:  workspaceRepo,
		logger:         logger,
		authService:    authService,
		emailQueueRepo: emailQueueRepo,
	}
}

// ListMessages retrieves messages for a workspace with cursor-based pagination and filters
func (s *MessageHistoryService) ListMessages(ctx context.Context, workspaceID string, params domain.MessageListParams) (*domain.MessageListResult, error) {
	// codecov:ignore:start

	ctx, span := tracing.StartServiceSpan(ctx, "MessageHistoryService", "ListMessages")
	defer tracing.EndSpan(span, nil)
	tracing.AddAttribute(ctx, "workspaceID", workspaceID)
	// codecov:ignore:end

	var err error
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}

	// Check permission for reading message history
	if !userWorkspace.HasPermission(domain.PermissionResourceMessageHistory, domain.PermissionTypeRead) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceMessageHistory,
			domain.PermissionTypeRead,
			"Insufficient permissions: read access to message history required",
		)
	}

	// Get workspace to retrieve secret key for decryption
	workspace, err := s.workspaceRepo.GetByID(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace: %w", err)
	}

	// Call repository method with pagination and filtering parameters
	messages, nextCursor, err := s.repo.ListMessages(ctx, workspaceID, workspace.Settings.SecretKey, params)

	// codecov:ignore:start
	if err != nil {
		s.logger.Error(fmt.Sprintf("Failed to list messages: %v", err))
		tracing.MarkSpanError(ctx, err)
		return nil, err
	}
	// codecov:ignore:end

	return &domain.MessageListResult{
		Messages:   messages,
		NextCursor: nextCursor,
		HasMore:    nextCursor != "",
	}, nil
}

func (s *MessageHistoryService) GetBroadcastStats(ctx context.Context, workspaceID string, id string) (*domain.BroadcastDeliveryStats, error) {
	var err error
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}

	// Check permission for reading message history
	if !userWorkspace.HasPermission(domain.PermissionResourceMessageHistory, domain.PermissionTypeRead) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceMessageHistory,
			domain.PermissionTypeRead,
			"Insufficient permissions: read access to message history required",
		)
	}

	stats, err := s.repo.GetBroadcastStats(ctx, workspaceID, id)
	if err != nil {
		return nil, fmt.Errorf("failed to get broadcast stats: %w", err)
	}

	result := &domain.BroadcastDeliveryStats{Stats: stats}

	// The queue counts are what tell a finished campaign from one still working, and
	// a campaign that gave up on people from one that reached everyone. They are not
	// worth failing the whole call for: without them the page loses the completion
	// badge, with them missing entirely it loses the numbers too.
	if s.emailQueueRepo != nil {
		counts, countErr := s.emailQueueRepo.GetSourceCounts(ctx, workspaceID, domain.EmailQueueSourceBroadcast, id)
		if countErr != nil {
			s.logger.WithFields(map[string]interface{}{
				"workspace_id": workspaceID,
				"broadcast_id": id,
				"error":        countErr.Error(),
			}).Warn("Failed to read broadcast queue counts; returning stats without them")
		} else {
			result.Queue = counts
		}
	}

	return result, nil
}

// GetBroadcastLinkStats retrieves per-URL click statistics for a broadcast
func (s *MessageHistoryService) GetBroadcastLinkStats(ctx context.Context, workspaceID, broadcastID, templateID string) ([]domain.LinkClickStats, error) {
	var err error
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}

	// Check permission for reading message history
	if !userWorkspace.HasPermission(domain.PermissionResourceMessageHistory, domain.PermissionTypeRead) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceMessageHistory,
			domain.PermissionTypeRead,
			"Insufficient permissions: read access to message history required",
		)
	}

	stats, err := s.repo.GetBroadcastLinkStats(ctx, workspaceID, broadcastID, templateID)
	if err != nil {
		return nil, fmt.Errorf("failed to get broadcast link stats: %w", err)
	}

	return stats, nil
}

// GetBroadcastVariationStats retrieves statistics for a specific variation of a broadcast
func (s *MessageHistoryService) GetBroadcastVariationStats(ctx context.Context, workspaceID, broadcastID, templateID string) (*domain.MessageHistoryStatusSum, error) {
	var err error
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}

	// Check permission for reading message history
	if !userWorkspace.HasPermission(domain.PermissionResourceMessageHistory, domain.PermissionTypeRead) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceMessageHistory,
			domain.PermissionTypeRead,
			"Insufficient permissions: read access to message history required",
		)
	}

	// Validate input parameters
	if templateID == "" {
		return nil, errors.New("template ID cannot be empty")
	}

	stats, err := s.repo.GetBroadcastVariationStats(ctx, workspaceID, broadcastID, templateID)
	if err != nil {
		return nil, fmt.Errorf("failed to get broadcast variation stats: %w", err)
	}

	return stats, nil
}

// GetAutomationStats retrieves message statistics for an automation: totals over all
// its messages plus the same numbers per email step (template). from/to, when set,
// restrict the rows to messages sent in that range (sent_at >= from and < to); a message
// never sent has no send time and so falls outside every range.
func (s *MessageHistoryService) GetAutomationStats(ctx context.Context, workspaceID, automationID string, from, to *time.Time) (*domain.AutomationStatsResult, error) {
	var err error
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}

	// Check permission for reading message history
	if !userWorkspace.HasPermission(domain.PermissionResourceMessageHistory, domain.PermissionTypeRead) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceMessageHistory,
			domain.PermissionTypeRead,
			"Insufficient permissions: read access to message history required",
		)
	}

	if from != nil && to != nil && from.After(*to) {
		return nil, errors.New("from must not be after to")
	}

	stats, err := s.repo.GetAutomationStats(ctx, workspaceID, automationID, from, to)
	if err != nil {
		return nil, fmt.Errorf("failed to get automation stats: %w", err)
	}

	return stats, nil
}

// GetAutomationsSummary retrieves the message totals of every live automation of the
// workspace in one repository query. It needs read access to message history (the totals
// are the numbers GetAutomationStats gives, for all live flows at once) and read access to
// automations too: unlike a per-flow call, it enumerates the workspace's live automations
// itself, including the ones that have sent nothing, which is the automations resource's
// to give.
func (s *MessageHistoryService) GetAutomationsSummary(ctx context.Context, workspaceID string, from, to *time.Time) ([]domain.AutomationMessageSummary, error) {
	var err error
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}

	// Check permission for reading message history
	if !userWorkspace.HasPermission(domain.PermissionResourceMessageHistory, domain.PermissionTypeRead) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceMessageHistory,
			domain.PermissionTypeRead,
			"Insufficient permissions: read access to message history required",
		)
	}

	// And for reading the automations whose ids and status the answer lists
	if !userWorkspace.HasPermission(domain.PermissionResourceAutomations, domain.PermissionTypeRead) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceAutomations,
			domain.PermissionTypeRead,
			"Insufficient permissions: read access to automations required",
		)
	}

	if from != nil && to != nil && from.After(*to) {
		return nil, errors.New("from must not be after to")
	}

	summaries, err := s.repo.GetLiveAutomationsSummary(ctx, workspaceID, from, to)
	if err != nil {
		return nil, fmt.Errorf("failed to get automations summary: %w", err)
	}

	return summaries, nil
}

// GetAutomationLinkStats retrieves per-URL click statistics for an automation.
// When templateID is non-empty, only clicks on messages sent with that template
// (i.e. that email step) are counted; empty templateID covers the whole flow.
func (s *MessageHistoryService) GetAutomationLinkStats(ctx context.Context, workspaceID, automationID, templateID string, from, to *time.Time) ([]domain.LinkClickStats, error) {
	var err error
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}

	// Check permission for reading message history
	if !userWorkspace.HasPermission(domain.PermissionResourceMessageHistory, domain.PermissionTypeRead) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceMessageHistory,
			domain.PermissionTypeRead,
			"Insufficient permissions: read access to message history required",
		)
	}

	if from != nil && to != nil && from.After(*to) {
		return nil, errors.New("from must not be after to")
	}

	stats, err := s.repo.GetAutomationLinkStats(ctx, workspaceID, automationID, templateID, from, to)
	if err != nil {
		return nil, fmt.Errorf("failed to get automation link stats: %w", err)
	}

	return stats, nil
}
