package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// workspaces.integrationHealth at the service level: a key for every email integration and
// only those, nulls for what nothing happened to, the queue's count for waiting, and the
// permission of workspaces.get.

type fakeHealthReader struct {
	started time.Time
	data    map[string]domain.IntegrationHealth
	asked   []string
}

func (f *fakeHealthReader) Started() time.Time { return f.started }
func (f *fakeHealthReader) Health(_ string, ids []string) map[string]domain.IntegrationHealth {
	f.asked = ids
	out := map[string]domain.IntegrationHealth{}
	for _, id := range ids {
		out[id] = f.data[id]
	}
	return out
}

type fakeHealthWaiting struct {
	counts map[string]int64
	err    error
	calls  int
	asked  []string
}

func (f *fakeHealthWaiting) CountWaitingByIntegration(_ context.Context, _ string, ids []string) (map[string]int64, error) {
	f.calls++
	f.asked = ids
	return f.counts, f.err
}

func healthService(t *testing.T) (*WorkspaceService, *domain.Workspace, context.Context) {
	t.Helper()
	service, repo, auth, workspace, _ := switchService(t)
	workspace.Integrations = append(workspace.Integrations,
		domain.Integration{ID: "intg-2", Name: "Second", Type: domain.IntegrationTypeEmail},
		domain.Integration{ID: "reacher-1", Name: "Checker", Type: domain.IntegrationTypeEmailValidation},
	)
	ctx := context.Background()
	auth.EXPECT().AuthenticateUserForWorkspace(ctx, "ws-1").
		Return(ctx, &domain.User{ID: "u"}, &domain.UserWorkspace{UserID: "u", WorkspaceID: "ws-1", Role: "member",
			Permissions: domain.UserPermissions{domain.PermissionResourceWorkspace: {Read: true}}}, nil).AnyTimes()
	repo.EXPECT().GetByID(gomock.Any(), "ws-1").Return(workspace, nil).AnyTimes()
	return service, workspace, ctx
}

func TestWorkspaceService_GetIntegrationHealth(t *testing.T) {
	t.Run("every email integration is a key, other types are not, nothing recorded is nulls", func(t *testing.T) {
		service, _, ctx := healthService(t)
		started := time.Date(2026, 12, 12, 3, 0, 2, 999, time.UTC)
		sent := time.Date(2026, 12, 12, 3, 36, 12, 0, time.UTC)
		zero := 0
		waitingFake := &fakeHealthWaiting{counts: map[string]int64{"intg-1": 41, "gone-integration": 9}}
		service.SetIntegrationHealth(
			&fakeHealthReader{started: started, data: map[string]domain.IntegrationHealth{"intg-1": {LastSentAt: &sent, ErrorsLastHour: &zero}}},
			waitingFake,
		)

		got, err := service.GetIntegrationHealth(ctx, "ws-1")
		require.NoError(t, err)
		assert.Equal(t, started.Truncate(time.Second), got.Since)
		require.Len(t, got.Integrations, 2)
		assert.NotContains(t, got.Integrations, "reacher-1")
		assert.ElementsMatch(t, []string{"intg-1", "intg-2"}, waitingFake.asked, "the queue is asked about the email integrations only")

		busy := got.Integrations["intg-1"]
		assert.Equal(t, &sent, busy.LastSentAt)
		require.NotNil(t, busy.ErrorsLastHour)
		assert.Equal(t, 0, *busy.ErrorsLastHour, "a number once something reached the provider, 0 included")
		assert.EqualValues(t, 41, busy.Waiting)

		quiet := got.Integrations["intg-2"]
		assert.Equal(t, domain.IntegrationHealth{}, quiet, "nothing to report is nulls and a waiting of 0")
		assert.Nil(t, quiet.ErrorsLastHour)
	})

	t.Run("no recorder wired still answers every key with nulls", func(t *testing.T) {
		service, _, ctx := healthService(t)
		got, err := service.GetIntegrationHealth(ctx, "ws-1")
		require.NoError(t, err)
		assert.Len(t, got.Integrations, 2)
		assert.False(t, got.Since.IsZero())
		assert.Nil(t, got.Integrations["intg-1"].ErrorsLastHour)
	})

	t.Run("a workspace with no email integration answers {} and does not count the queue", func(t *testing.T) {
		service, workspace, ctx := healthService(t)
		workspace.Integrations = nil
		waiting := &fakeHealthWaiting{}
		service.SetIntegrationHealth(&fakeHealthReader{started: time.Now()}, waiting)

		got, err := service.GetIntegrationHealth(ctx, "ws-1")
		require.NoError(t, err)
		require.NotNil(t, got.Integrations)
		assert.Empty(t, got.Integrations)
		assert.Zero(t, waiting.calls)
	})

	t.Run("a failed queue count fails the call", func(t *testing.T) {
		service, _, ctx := healthService(t)
		service.SetIntegrationHealth(&fakeHealthReader{started: time.Now()}, &fakeHealthWaiting{err: errors.New("db down")})
		_, err := service.GetIntegrationHealth(ctx, "ws-1")
		assert.Error(t, err)
	})
}

func TestWorkspaceService_GetIntegrationHealth_Permission(t *testing.T) {
	service, _, auth, _, _ := switchService(t)
	ctx := context.Background()
	auth.EXPECT().AuthenticateUserForWorkspace(ctx, "ws-1").
		Return(ctx, &domain.User{ID: "u"}, &domain.UserWorkspace{UserID: "u", WorkspaceID: "ws-1", Role: "member"}, nil)

	_, err := service.GetIntegrationHealth(ctx, "ws-1")
	var permErr *domain.PermissionError
	require.ErrorAs(t, err, &permErr, "a member with no read access to the workspace is refused, as workspaces.get refuses")
}
