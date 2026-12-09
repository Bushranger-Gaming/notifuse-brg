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

// authedSummaryUser mocks a member whose role grants what the summary needs: read access
// to message history and to automations.
func authedSummaryUser(mockAuthService *mocks.MockAuthService, workspaceID string) {
	mockAuthService.EXPECT().
		AuthenticateUserForWorkspace(gomock.Any(), workspaceID).
		Return(context.Background(), &domain.User{}, &domain.UserWorkspace{
			UserID:      "user123",
			WorkspaceID: workspaceID,
			Role:        "member",
			Permissions: domain.UserPermissions{
				domain.PermissionResourceMessageHistory: {Read: true, Write: false},
				domain.PermissionResourceAutomations:    {Read: true, Write: false},
			},
		}, nil)
}

func TestMessageHistoryService_GetAutomationsSummary(t *testing.T) {
	workspaceID := "workspace-123"
	from := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)

	newService := func(t *testing.T) (*MessageHistoryService, *mocks.MockMessageHistoryRepository, *mocks.MockAuthService) {
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)
		repo := mocks.NewMockMessageHistoryRepository(ctrl)
		auth := mocks.NewMockAuthService(ctrl)
		return NewMessageHistoryService(repo, nil, pkgmocks.NewMockLogger(ctrl), auth, nil), repo, auth
	}

	t.Run("a reader gets the repository's summaries for the requested workspace and range", func(t *testing.T) {
		svc, repo, auth := newService(t)
		authedSummaryUser(auth, workspaceID)

		want := []domain.AutomationMessageSummary{
			{AutomationID: "auto-a", Stats: domain.MessageHistoryStatusSum{TotalSent: 100, TotalOpened: 40}},
			{AutomationID: "auto-b"},
		}
		repo.EXPECT().GetLiveAutomationsSummary(gomock.Any(), workspaceID, &from, &to).Return(want, nil)

		got, err := svc.GetAutomationsSummary(context.Background(), workspaceID, &from, &to)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	})

	t.Run("authentication failure never reaches the repository", func(t *testing.T) {
		svc, repo, auth := newService(t)
		auth.EXPECT().
			AuthenticateUserForWorkspace(gomock.Any(), workspaceID).
			Return(nil, nil, nil, errors.New("authentication failed"))
		repo.EXPECT().GetLiveAutomationsSummary(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

		got, err := svc.GetAutomationsSummary(context.Background(), workspaceID, nil, nil)
		assert.Nil(t, got)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to authenticate user")
	})

	t.Run("a member with no message-history grant is refused", func(t *testing.T) {
		svc, repo, auth := newService(t)
		auth.EXPECT().
			AuthenticateUserForWorkspace(gomock.Any(), workspaceID).
			Return(context.Background(), &domain.User{}, &domain.UserWorkspace{
				UserID: "user123", WorkspaceID: workspaceID, Role: "member",
			}, nil)
		repo.EXPECT().GetLiveAutomationsSummary(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

		got, err := svc.GetAutomationsSummary(context.Background(), workspaceID, nil, nil)
		assert.Nil(t, got)
		var permErr *domain.PermissionError
		require.ErrorAs(t, err, &permErr)
		assert.Equal(t, domain.PermissionResourceMessageHistory, permErr.Resource)
		assert.Equal(t, domain.PermissionTypeRead, permErr.Permission)
	})

	t.Run("write access without read access is refused", func(t *testing.T) {
		svc, repo, auth := newService(t)
		auth.EXPECT().
			AuthenticateUserForWorkspace(gomock.Any(), workspaceID).
			Return(context.Background(), &domain.User{}, &domain.UserWorkspace{
				UserID: "user123", WorkspaceID: workspaceID, Role: "member",
				Permissions: domain.UserPermissions{
					domain.PermissionResourceMessageHistory: {Read: false, Write: true},
					// Reading the automations themselves does not open their message totals.
					domain.PermissionResourceAutomations: {Read: true, Write: true},
				},
			}, nil)
		repo.EXPECT().GetLiveAutomationsSummary(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

		got, err := svc.GetAutomationsSummary(context.Background(), workspaceID, nil, nil)
		assert.Nil(t, got)
		var permErr *domain.PermissionError
		require.ErrorAs(t, err, &permErr)
	})

	t.Run("message-history read without automations read is refused as an automations denial", func(t *testing.T) {
		svc, repo, auth := newService(t)
		auth.EXPECT().
			AuthenticateUserForWorkspace(gomock.Any(), workspaceID).
			Return(context.Background(), &domain.User{}, &domain.UserWorkspace{
				UserID: "user123", WorkspaceID: workspaceID, Role: "member",
				Permissions: domain.UserPermissions{
					domain.PermissionResourceMessageHistory: {Read: true, Write: true},
					domain.PermissionResourceAutomations:    {Read: false, Write: true},
				},
			}, nil)
		// The summary lists the workspace's live automations itself, so message-history
		// access alone must not reach the repository.
		repo.EXPECT().GetLiveAutomationsSummary(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

		got, err := svc.GetAutomationsSummary(context.Background(), workspaceID, nil, nil)
		assert.Nil(t, got)
		var permErr *domain.PermissionError
		require.ErrorAs(t, err, &permErr)
		assert.Equal(t, domain.PermissionResourceAutomations, permErr.Resource)
		assert.Equal(t, domain.PermissionTypeRead, permErr.Permission)
	})

	t.Run("a member who names no automations resource at all is refused", func(t *testing.T) {
		svc, repo, auth := newService(t)
		auth.EXPECT().
			AuthenticateUserForWorkspace(gomock.Any(), workspaceID).
			Return(context.Background(), &domain.User{}, &domain.UserWorkspace{
				UserID: "user123", WorkspaceID: workspaceID, Role: "member",
				Permissions: domain.UserPermissions{
					domain.PermissionResourceMessageHistory: {Read: true},
				},
			}, nil)
		repo.EXPECT().GetLiveAutomationsSummary(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

		_, err := svc.GetAutomationsSummary(context.Background(), workspaceID, nil, nil)
		var permErr *domain.PermissionError
		require.ErrorAs(t, err, &permErr)
		assert.Equal(t, domain.PermissionResourceAutomations, permErr.Resource)
	})

	t.Run("automations read without message-history read is refused as a message-history denial", func(t *testing.T) {
		svc, repo, auth := newService(t)
		auth.EXPECT().
			AuthenticateUserForWorkspace(gomock.Any(), workspaceID).
			Return(context.Background(), &domain.User{}, &domain.UserWorkspace{
				UserID: "user123", WorkspaceID: workspaceID, Role: "member",
				Permissions: domain.UserPermissions{
					domain.PermissionResourceAutomations: {Read: true, Write: true},
				},
			}, nil)
		repo.EXPECT().GetLiveAutomationsSummary(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

		_, err := svc.GetAutomationsSummary(context.Background(), workspaceID, nil, nil)
		var permErr *domain.PermissionError
		require.ErrorAs(t, err, &permErr)
		assert.Equal(t, domain.PermissionResourceMessageHistory, permErr.Resource)
	})

	t.Run("an owner needs no explicit grant", func(t *testing.T) {
		svc, repo, auth := newService(t)
		auth.EXPECT().
			AuthenticateUserForWorkspace(gomock.Any(), workspaceID).
			Return(context.Background(), &domain.User{}, &domain.UserWorkspace{
				UserID: "owner1", WorkspaceID: workspaceID, Role: "owner",
			}, nil)
		repo.EXPECT().GetLiveAutomationsSummary(gomock.Any(), workspaceID, nil, nil).Return(nil, nil)

		_, err := svc.GetAutomationsSummary(context.Background(), workspaceID, nil, nil)
		require.NoError(t, err)
	})

	t.Run("each call reads the workspace it was authenticated for", func(t *testing.T) {
		svc, repo, auth := newService(t)
		for _, ws := range []string{"ws-a", "ws-b"} {
			authedSummaryUser(auth, ws)
		}
		repo.EXPECT().GetLiveAutomationsSummary(gomock.Any(), "ws-a", nil, nil).
			Return([]domain.AutomationMessageSummary{{AutomationID: "auto-of-a"}}, nil)
		repo.EXPECT().GetLiveAutomationsSummary(gomock.Any(), "ws-b", nil, nil).
			Return([]domain.AutomationMessageSummary{{AutomationID: "auto-of-b"}}, nil)

		a, err := svc.GetAutomationsSummary(context.Background(), "ws-a", nil, nil)
		require.NoError(t, err)
		b, err := svc.GetAutomationsSummary(context.Background(), "ws-b", nil, nil)
		require.NoError(t, err)
		assert.Equal(t, "auto-of-a", a[0].AutomationID)
		assert.Equal(t, "auto-of-b", b[0].AutomationID)
	})

	t.Run("from after to is rejected before the repository", func(t *testing.T) {
		svc, repo, auth := newService(t)
		authedSummaryUser(auth, workspaceID)
		repo.EXPECT().GetLiveAutomationsSummary(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

		got, err := svc.GetAutomationsSummary(context.Background(), workspaceID, &to, &from)
		assert.Nil(t, got)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "from must not be after to")
	})

	t.Run("a repository failure is wrapped", func(t *testing.T) {
		svc, repo, auth := newService(t)
		authedSummaryUser(auth, workspaceID)
		repo.EXPECT().GetLiveAutomationsSummary(gomock.Any(), workspaceID, nil, nil).Return(nil, errors.New("boom"))

		got, err := svc.GetAutomationsSummary(context.Background(), workspaceID, nil, nil)
		assert.Nil(t, got)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to get automations summary")
		assert.Contains(t, err.Error(), "boom")
	})
}
