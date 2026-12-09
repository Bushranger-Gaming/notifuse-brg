package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

type slowdownFixture struct {
	auth    *mocks.MockAuthService
	repo    *mocks.MockWorkspaceRepository
	service *IntegrationSlowdownService
	now     time.Time
	// stored is what the repository holds as the integration's slowdowns.
	stored []domain.DestinationSlowdown
}

func newSlowdownFixture(t *testing.T) *slowdownFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Error(gomock.Any()).AnyTimes()

	f := &slowdownFixture{
		auth: mocks.NewMockAuthService(ctrl),
		repo: mocks.NewMockWorkspaceRepository(ctrl),
		now:  time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC),
	}
	f.service = NewIntegrationSlowdownService(f.auth, f.repo, log)
	f.service.now = func() time.Time { return f.now }
	return f
}

// authenticate has the caller authenticate for the workspace with the permissions given.
func (f *slowdownFixture) authenticate(ctx context.Context, workspaceID string, membership *domain.UserWorkspace) {
	f.auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).
		Return(ctx, &domain.User{ID: "caller"}, membership, nil)
}

// store has the repository run the change over f.stored, as the real one runs it over the
// integration's stored slowdowns, and keep what it returns. No other repository call is
// expected, so a service that read or rewrote the workspace would fail the test.
func (f *slowdownFixture) store(workspaceID, integrationID string) {
	f.repo.EXPECT().UpdateIntegrationDestinationSlowdowns(gomock.Any(), workspaceID, integrationID, gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, change func([]domain.DestinationSlowdown) ([]domain.DestinationSlowdown, error)) ([]domain.DestinationSlowdown, error) {
			updated, err := change(f.stored)
			if err != nil {
				return nil, err
			}
			f.stored = updated
			return updated, nil
		})
}

func apiKeyWith(permissions domain.UserPermissions) *domain.UserWorkspace {
	return &domain.UserWorkspace{UserID: "caller", WorkspaceID: "ws-1", Role: "member", Permissions: permissions}
}

func TestIntegrationSlowdownService_Set(t *testing.T) {
	ctx := context.Background()
	request := func(f *slowdownFixture) domain.SetDestinationSlowdownRequest {
		return domain.SetDestinationSlowdownRequest{
			WorkspaceID: "ws-1", IntegrationID: "intg-1", Group: domain.DestinationGroupGmail,
			Factor: 0.25, Until: f.now.Add(2 * time.Hour), Reason: "SMTP 421 4.7.28",
		}
	}

	t.Run("a key that can write broadcasts sets a slowdown, and gets the slowdowns in force back", func(t *testing.T) {
		f := newSlowdownFixture(t)
		f.authenticate(ctx, "ws-1", apiKeyWith(domain.UserPermissions{domain.PermissionResourceBroadcasts: {Write: true}}))
		f.store("ws-1", "intg-1")

		got, err := f.service.SetDestinationSlowdown(ctx, request(f))

		require.NoError(t, err)
		want := []domain.DestinationSlowdown{{Group: domain.DestinationGroupGmail, Factor: 0.25, Until: f.now.Add(2 * time.Hour), Reason: "SMTP 421 4.7.28"}}
		assert.Equal(t, want, got)
		assert.Equal(t, want, f.stored)
	})

	t.Run("a workspace owner may too", func(t *testing.T) {
		f := newSlowdownFixture(t)
		f.authenticate(ctx, "ws-1", &domain.UserWorkspace{Role: "owner"})
		f.store("ws-1", "intg-1")

		_, err := f.service.SetDestinationSlowdown(ctx, request(f))

		assert.NoError(t, err)
	})

	t.Run("it replaces the group's slowdown, keeps the others and drops the ones that ended", func(t *testing.T) {
		f := newSlowdownFixture(t)
		f.stored = []domain.DestinationSlowdown{
			{Group: domain.DestinationGroupGmail, Factor: 0.9, Until: f.now.Add(time.Hour), Reason: "old"},
			{Group: domain.DestinationGroupApple, Factor: 0.4, Until: f.now.Add(time.Hour), Reason: "apple"},
			{Group: domain.DestinationGroupYahoo, Factor: 0.4, Until: f.now.Add(-time.Second), Reason: "ended"},
		}
		f.authenticate(ctx, "ws-1", apiKeyWith(domain.UserPermissions{domain.PermissionResourceBroadcasts: {Write: true}}))
		f.store("ws-1", "intg-1")

		got, err := f.service.SetDestinationSlowdown(ctx, request(f))

		require.NoError(t, err)
		assert.Equal(t, []domain.DestinationSlowdown{
			{Group: domain.DestinationGroupGmail, Factor: 0.25, Until: f.now.Add(2 * time.Hour), Reason: "SMTP 421 4.7.28"},
			{Group: domain.DestinationGroupApple, Factor: 0.4, Until: f.now.Add(time.Hour), Reason: "apple"},
		}, got)
	})

	t.Run("without the grant it is refused before anything is read or written", func(t *testing.T) {
		denied := map[string]*domain.UserWorkspace{
			"no permissions at all":      apiKeyWith(nil),
			"read access to broadcasts":  apiKeyWith(domain.UserPermissions{domain.PermissionResourceBroadcasts: {Read: true}}),
			"write access to contacts":   apiKeyWith(domain.UserPermissions{domain.PermissionResourceContacts: {Read: true, Write: true}}),
			"write access to workspace":  apiKeyWith(domain.UserPermissions{domain.PermissionResourceWorkspace: {Read: true, Write: true}}),
			"write access to automation": apiKeyWith(domain.UserPermissions{domain.PermissionResourceAutomations: {Read: true, Write: true}}),
		}
		for name, membership := range denied {
			t.Run(name, func(t *testing.T) {
				f := newSlowdownFixture(t)
				f.authenticate(ctx, "ws-1", membership)

				_, err := f.service.SetDestinationSlowdown(ctx, request(f))

				var permErr *domain.PermissionError
				require.ErrorAs(t, err, &permErr)
				assert.Equal(t, domain.PermissionResourceBroadcasts, permErr.Resource)
				assert.Equal(t, domain.PermissionTypeWrite, permErr.Permission)
			})
		}
	})

	t.Run("a caller who cannot authenticate for the workspace is refused", func(t *testing.T) {
		f := newSlowdownFixture(t)
		f.auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws-1").
			Return(ctx, nil, nil, domain.ErrUserNotInWorkspace)

		_, err := f.service.SetDestinationSlowdown(ctx, request(f))

		assert.ErrorIs(t, err, domain.ErrUserNotInWorkspace)
	})

	t.Run("the workspace asked for is the one authenticated, and the only one written", func(t *testing.T) {
		f := newSlowdownFixture(t)
		f.authenticate(ctx, "ws-1", apiKeyWith(domain.UserPermissions{domain.PermissionResourceBroadcasts: {Write: true}}))
		// An integration ID of another workspace is looked up in this one and is not there.
		f.repo.EXPECT().UpdateIntegrationDestinationSlowdowns(gomock.Any(), "ws-1", "intg-of-ws-2", gomock.Any()).
			Return(nil, domain.ErrIntegrationNotFound)
		req := request(f)
		req.IntegrationID = "intg-of-ws-2"

		_, err := f.service.SetDestinationSlowdown(ctx, req)

		assert.ErrorIs(t, err, domain.ErrIntegrationNotFound)
	})

	t.Run("an integration that is not an email provider is passed back as it is", func(t *testing.T) {
		f := newSlowdownFixture(t)
		f.authenticate(ctx, "ws-1", apiKeyWith(domain.UserPermissions{domain.PermissionResourceBroadcasts: {Write: true}}))
		f.repo.EXPECT().UpdateIntegrationDestinationSlowdowns(gomock.Any(), "ws-1", "intg-1", gomock.Any()).
			Return(nil, domain.ErrNotEmailIntegration)

		_, err := f.service.SetDestinationSlowdown(ctx, request(f))

		assert.ErrorIs(t, err, domain.ErrNotEmailIntegration)
	})

	t.Run("a storage error is returned", func(t *testing.T) {
		f := newSlowdownFixture(t)
		f.authenticate(ctx, "ws-1", apiKeyWith(domain.UserPermissions{domain.PermissionResourceBroadcasts: {Write: true}}))
		f.repo.EXPECT().UpdateIntegrationDestinationSlowdowns(gomock.Any(), "ws-1", "intg-1", gomock.Any()).
			Return(nil, errors.New("db down"))

		_, err := f.service.SetDestinationSlowdown(ctx, request(f))

		assert.EqualError(t, err, "db down")
	})

	t.Run("the audit row names the integration, the group, and what changed", func(t *testing.T) {
		f := newSlowdownFixture(t)
		auditCtx, record := auditContext()
		f.authenticate(auditCtx, "ws-1", apiKeyWith(domain.UserPermissions{domain.PermissionResourceBroadcasts: {Write: true}}))
		f.store("ws-1", "intg-1")

		_, err := f.service.SetDestinationSlowdown(auditCtx, request(f))
		require.NoError(t, err)

		event, _ := record.Finalize(200)
		assert.Equal(t, domain.AuditTargetIntegration, event.TargetType)
		assert.Equal(t, "intg-1", event.TargetID)
		assert.Equal(t, "gmail", event.Metadata["group"])
		assert.Equal(t, 0.25, event.Metadata["factor"])
		assert.Equal(t, "2026-12-09T14:00:00Z", event.Metadata["until"])
		assert.Equal(t, "SMTP 421 4.7.28", event.Metadata["reason"])
		change, ok := event.Changes["destination_slowdowns"]
		require.True(t, ok)
		assert.Empty(t, change.Old)
		assert.Len(t, change.New, 1)
		assert.Len(t, event.Changes, 1, "nothing else of the integration is in the diff")
	})
}

func TestIntegrationSlowdownService_Clear(t *testing.T) {
	ctx := context.Background()
	request := domain.ClearDestinationSlowdownRequest{WorkspaceID: "ws-1", IntegrationID: "intg-1", Group: domain.DestinationGroupGmail}
	broadcastsWriter := apiKeyWith(domain.UserPermissions{domain.PermissionResourceBroadcasts: {Write: true}})

	t.Run("it removes the group's slowdown and keeps the others", func(t *testing.T) {
		f := newSlowdownFixture(t)
		apple := domain.DestinationSlowdown{Group: domain.DestinationGroupApple, Factor: 0.4, Until: f.now.Add(time.Hour)}
		f.stored = []domain.DestinationSlowdown{
			{Group: domain.DestinationGroupGmail, Factor: 0.5, Until: f.now.Add(time.Hour)},
			apple,
			{Group: domain.DestinationGroupYahoo, Factor: 0.4, Until: f.now.Add(-time.Hour)},
		}
		f.authenticate(ctx, "ws-1", broadcastsWriter)
		f.store("ws-1", "intg-1")

		got, err := f.service.ClearDestinationSlowdown(ctx, request)

		require.NoError(t, err)
		assert.Equal(t, []domain.DestinationSlowdown{apple}, got)
	})

	t.Run("a group with none is already as asked", func(t *testing.T) {
		f := newSlowdownFixture(t)
		f.authenticate(ctx, "ws-1", broadcastsWriter)
		f.store("ws-1", "intg-1")

		got, err := f.service.ClearDestinationSlowdown(ctx, request)

		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("it needs the same grant", func(t *testing.T) {
		f := newSlowdownFixture(t)
		f.authenticate(ctx, "ws-1", apiKeyWith(domain.UserPermissions{domain.PermissionResourceBroadcasts: {Read: true}}))

		_, err := f.service.ClearDestinationSlowdown(ctx, request)

		var permErr *domain.PermissionError
		assert.ErrorAs(t, err, &permErr)
	})

	t.Run("errors from the repository are returned", func(t *testing.T) {
		f := newSlowdownFixture(t)
		f.authenticate(ctx, "ws-1", broadcastsWriter)
		f.repo.EXPECT().UpdateIntegrationDestinationSlowdowns(gomock.Any(), "ws-1", "intg-1", gomock.Any()).
			Return(nil, domain.ErrIntegrationNotFound)

		_, err := f.service.ClearDestinationSlowdown(ctx, request)

		assert.ErrorIs(t, err, domain.ErrIntegrationNotFound)
	})

	t.Run("the audit row records the slowdowns before and after", func(t *testing.T) {
		f := newSlowdownFixture(t)
		auditCtx, record := auditContext()
		f.stored = []domain.DestinationSlowdown{{Group: domain.DestinationGroupGmail, Factor: 0.5, Until: f.now.Add(time.Hour)}}
		f.authenticate(auditCtx, "ws-1", broadcastsWriter)
		f.store("ws-1", "intg-1")

		_, err := f.service.ClearDestinationSlowdown(auditCtx, request)
		require.NoError(t, err)

		event, _ := record.Finalize(200)
		assert.Equal(t, "intg-1", event.TargetID)
		assert.Equal(t, "gmail", event.Metadata["group"])
		assert.Len(t, event.Changes["destination_slowdowns"].Old, 1)
		assert.Empty(t, event.Changes["destination_slowdowns"].New)
	})
}
