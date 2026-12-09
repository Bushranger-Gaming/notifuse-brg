package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// authedAutomationStatsUser mocks a member whose role grants message-history read.
func authedAutomationStatsUser(ctrl *gomock.Controller, mockAuthService *mocks.MockAuthService, workspaceID string) {
	mockAuthService.EXPECT().
		AuthenticateUserForWorkspace(gomock.Any(), workspaceID).
		Return(context.Background(), &domain.User{}, &domain.UserWorkspace{
			UserID:      "user123",
			WorkspaceID: workspaceID,
			Role:        "member",
			Permissions: domain.UserPermissions{
				domain.PermissionResourceMessageHistory: {Read: true, Write: true},
			},
		}, nil)
}

func TestMessageHistoryService_GetAutomationStats(t *testing.T) {
	workspaceID := "workspace-123"
	automationID := "auto-123"
	from := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)

	t.Run("success returns the repo result", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockAuthService := mocks.NewMockAuthService(ctrl)
		authedAutomationStatsUser(ctrl, mockAuthService, workspaceID)

		result := &domain.AutomationStatsResult{
			Totals: domain.MessageHistoryStatusSum{TotalSent: 180, TotalOpened: 70},
			Steps: []domain.AutomationStepStats{
				{TemplateID: "tpl-welcome", TemplateName: "Welcome email", Stats: domain.MessageHistoryStatusSum{TotalSent: 100}},
				{TemplateID: "tpl-day3", Stats: domain.MessageHistoryStatusSum{TotalSent: 80}},
			},
		}
		mockRepo.EXPECT().
			GetAutomationStats(gomock.Any(), workspaceID, automationID, &from, &to).
			Return(result, nil)

		service := NewMessageHistoryService(mockRepo, nil, pkgmocks.NewMockLogger(ctrl), mockAuthService, nil)
		got, err := service.GetAutomationStats(context.Background(), workspaceID, automationID, &from, &to)

		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, result, got)
	})

	t.Run("authentication error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockAuthService := mocks.NewMockAuthService(ctrl)
		mockAuthService.EXPECT().
			AuthenticateUserForWorkspace(gomock.Any(), workspaceID).
			Return(nil, nil, nil, errors.New("authentication failed"))

		service := NewMessageHistoryService(mockRepo, nil, pkgmocks.NewMockLogger(ctrl), mockAuthService, nil)
		got, err := service.GetAutomationStats(context.Background(), workspaceID, automationID, nil, nil)

		assert.Nil(t, got)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to authenticate user")
	})

	t.Run("permission denied without message-history read", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockAuthService := mocks.NewMockAuthService(ctrl)
		// A user whose permissions name no message-history resource at all: the
		// repository must never be reached.
		mockAuthService.EXPECT().
			AuthenticateUserForWorkspace(gomock.Any(), workspaceID).
			Return(context.Background(), &domain.User{}, &domain.UserWorkspace{
				UserID:      "user123",
				WorkspaceID: workspaceID,
				Role:        "member",
			}, nil)
		mockRepo.EXPECT().GetAutomationStats(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

		service := NewMessageHistoryService(mockRepo, nil, pkgmocks.NewMockLogger(ctrl), mockAuthService, nil)
		got, err := service.GetAutomationStats(context.Background(), workspaceID, automationID, nil, nil)

		assert.Nil(t, got)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Insufficient permissions")
	})

	t.Run("from after to is rejected before the repository", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockAuthService := mocks.NewMockAuthService(ctrl)
		authedAutomationStatsUser(ctrl, mockAuthService, workspaceID)
		mockRepo.EXPECT().GetAutomationStats(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

		service := NewMessageHistoryService(mockRepo, nil, pkgmocks.NewMockLogger(ctrl), mockAuthService, nil)
		got, err := service.GetAutomationStats(context.Background(), workspaceID, automationID, &to, &from)

		assert.Nil(t, got)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "from must not be after to")
	})

	t.Run("repository error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockAuthService := mocks.NewMockAuthService(ctrl)
		authedAutomationStatsUser(ctrl, mockAuthService, workspaceID)

		mockRepo.EXPECT().
			GetAutomationStats(gomock.Any(), workspaceID, automationID, nil, nil).
			Return(nil, errors.New("database error"))

		service := NewMessageHistoryService(mockRepo, nil, pkgmocks.NewMockLogger(ctrl), mockAuthService, nil)
		got, err := service.GetAutomationStats(context.Background(), workspaceID, automationID, nil, nil)

		assert.Nil(t, got)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to get automation stats")
	})
}

func TestMessageHistoryService_GetAutomationLinkStats(t *testing.T) {
	workspaceID := "workspace-123"
	automationID := "auto-123"

	t.Run("success passes the step filter through", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockAuthService := mocks.NewMockAuthService(ctrl)
		authedAutomationStatsUser(ctrl, mockAuthService, workspaceID)

		linkStats := []domain.LinkClickStats{
			{URL: "https://example.com/promo", TotalClicks: 9, UniqueClicks: 6},
		}
		mockRepo.EXPECT().
			GetAutomationLinkStats(gomock.Any(), workspaceID, automationID, "tpl-welcome", nil, nil).
			Return(linkStats, nil)

		service := NewMessageHistoryService(mockRepo, nil, pkgmocks.NewMockLogger(ctrl), mockAuthService, nil)
		got, err := service.GetAutomationLinkStats(context.Background(), workspaceID, automationID, "tpl-welcome", nil, nil)

		require.NoError(t, err)
		assert.Equal(t, linkStats, got)
	})

	t.Run("permission denied without message-history read", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockAuthService := mocks.NewMockAuthService(ctrl)
		mockAuthService.EXPECT().
			AuthenticateUserForWorkspace(gomock.Any(), workspaceID).
			Return(context.Background(), &domain.User{}, &domain.UserWorkspace{
				UserID:      "user123",
				WorkspaceID: workspaceID,
				Role:        "member",
			}, nil)
		mockRepo.EXPECT().GetAutomationLinkStats(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

		service := NewMessageHistoryService(mockRepo, nil, pkgmocks.NewMockLogger(ctrl), mockAuthService, nil)
		got, err := service.GetAutomationLinkStats(context.Background(), workspaceID, automationID, "", nil, nil)

		assert.Nil(t, got)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Insufficient permissions")
	})

	t.Run("repository error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockAuthService := mocks.NewMockAuthService(ctrl)
		authedAutomationStatsUser(ctrl, mockAuthService, workspaceID)

		mockRepo.EXPECT().
			GetAutomationLinkStats(gomock.Any(), workspaceID, automationID, "", nil, nil).
			Return(nil, errors.New("database error"))

		service := NewMessageHistoryService(mockRepo, nil, pkgmocks.NewMockLogger(ctrl), mockAuthService, nil)
		got, err := service.GetAutomationLinkStats(context.Background(), workspaceID, automationID, "", nil, nil)

		assert.Nil(t, got)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to get automation link stats")
	})
}
