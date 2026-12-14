package service

import (
	"context"
	"errors"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newEmailSuppressionService(t *testing.T) (*EmailSuppressionService, *mocks.MockEmailSuppressionRepository, *mocks.MockAuthService) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	repo := mocks.NewMockEmailSuppressionRepository(ctrl)
	auth := mocks.NewMockAuthService(ctrl)
	logger := pkgmocks.NewMockLogger(ctrl)
	logger.EXPECT().Error(gomock.Any()).AnyTimes()
	return NewEmailSuppressionService(repo, auth, logger), repo, auth
}

func writer(listsWrite, contactsWrite bool) *domain.UserWorkspace {
	return &domain.UserWorkspace{
		UserID:      "user123",
		WorkspaceID: "ws1",
		Role:        "member",
		Permissions: domain.UserPermissions{
			domain.PermissionResourceLists:    {Read: true, Write: listsWrite},
			domain.PermissionResourceContacts: {Read: true, Write: contactsWrite},
		},
	}
}

func TestEmailSuppressionService_Lift(t *testing.T) {
	ctx := context.Background()

	t.Run("lifts for a caller who may write lists and contacts, naming them in the audit", func(t *testing.T) {
		service, repo, auth := newEmailSuppressionService(t)
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws1").Return(ctx, &domain.User{ID: "u1", Email: "tony@example.com"}, writer(true, true), nil)
		want := &domain.EmailSuppressionLift{ID: "lift1", Email: "p@example.com", PriorCause: "bounced"}
		repo.EXPECT().Lift(gomock.Any(), "ws1", "p@example.com", "player fixed their mailbox", "tony@example.com", "").Return(want, nil)

		got, err := service.Lift(ctx, "ws1", "p@example.com", "player fixed their mailbox", "")

		require.NoError(t, err)
		assert.Equal(t, want, got)
	})

	t.Run("an API key with no email is named by its id", func(t *testing.T) {
		service, repo, auth := newEmailSuppressionService(t)
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws1").Return(ctx, &domain.User{ID: "key-7"}, writer(true, true), nil)
		repo.EXPECT().Lift(gomock.Any(), "ws1", "p@example.com", "why", "key-7", "").Return(&domain.EmailSuppressionLift{}, nil)

		_, err := service.Lift(ctx, "ws1", "p@example.com", "why", "")

		require.NoError(t, err)
	})

	t.Run("it needs what contactLists.suppress needs, write access to lists and to contacts", func(t *testing.T) {
		for name, user := range map[string]*domain.UserWorkspace{
			"no lists write":    writer(false, true),
			"no contacts write": writer(true, false),
		} {
			t.Run(name, func(t *testing.T) {
				service, _, auth := newEmailSuppressionService(t)
				auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws1").Return(ctx, &domain.User{}, user, nil)
				// No repository expectation: nothing is lifted.

				_, err := service.Lift(ctx, "ws1", "p@example.com", "why", "")

				var permissionErr *domain.PermissionError
				require.ErrorAs(t, err, &permissionErr)
			})
		}
	})

	t.Run("an authentication failure lifts nothing", func(t *testing.T) {
		service, _, auth := newEmailSuppressionService(t)
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws1").Return(ctx, nil, nil, errors.New("revoked"))

		_, err := service.Lift(ctx, "ws1", "p@example.com", "why", "")

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to authenticate user")
	})

	t.Run("an address with no suppression comes back as such", func(t *testing.T) {
		service, repo, auth := newEmailSuppressionService(t)
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws1").Return(ctx, &domain.User{Email: "tony@example.com"}, writer(true, true), nil)
		repo.EXPECT().Lift(gomock.Any(), "ws1", "p@example.com", "why", "tony@example.com", "").Return(nil, domain.ErrEmailSuppressionNotFound)

		_, err := service.Lift(ctx, "ws1", "p@example.com", "why", "")

		assert.ErrorIs(t, err, domain.ErrEmailSuppressionNotFound)
	})

	t.Run("the source the caller names goes to the repository, and a refusal for it is not wrapped or logged as a failure", func(t *testing.T) {
		service, repo, auth := newEmailSuppressionService(t)
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws1").Return(ctx, &domain.User{Email: "tony@example.com"}, writer(true, true), nil)
		repo.EXPECT().Lift(gomock.Any(), "ws1", "p@example.com", "why", "tony@example.com", "manual-owner").
			Return(nil, &domain.EmailSuppressionSourceError{Source: "manual-owner-2", ByHand: true})

		_, err := service.Lift(ctx, "ws1", "p@example.com", "why", "manual-owner")

		var wrong *domain.EmailSuppressionSourceError
		require.ErrorAs(t, err, &wrong)
		assert.Equal(t, "manual-owner-2", wrong.Source)
		assert.Equal(t, err, error(wrong), "returned as it is")
	})

	t.Run("a repository failure is wrapped", func(t *testing.T) {
		service, repo, auth := newEmailSuppressionService(t)
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws1").Return(ctx, &domain.User{Email: "tony@example.com"}, writer(true, true), nil)
		repo.EXPECT().Lift(gomock.Any(), "ws1", "p@example.com", "why", "tony@example.com", "").Return(nil, errors.New("deadlock"))

		_, err := service.Lift(ctx, "ws1", "p@example.com", "why", "")

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to lift email suppression")
		assert.NotErrorIs(t, err, domain.ErrEmailSuppressionNotFound)
	})
}
