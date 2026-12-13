package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	domainmocks "github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// broadcasts.create and broadcasts.update take night_pause and write it in the same
// transaction as the broadcast: a key left out keeps the stored setting, "follow" removes
// it, a failed write of either leaves neither, and a bad setting writes no broadcast.

// broadcastWithNightPause wires the night pause repository into a broadcast service.
func broadcastWithNightPause(d *broadcastSvcDeps) *domainmocks.MockNightPauseRepository {
	night := domainmocks.NewMockNightPauseRepository(d.ctrl)
	d.svc.SetNightPauseRepo(night)
	return night
}

// runInTransaction mocks the repository's WithTransaction by running the body.
func runInTransaction(d *broadcastSvcDeps, workspaceID string) {
	d.repo.EXPECT().WithTransaction(gomock.Any(), workspaceID, gomock.Any()).DoAndReturn(
		func(_ context.Context, _ string, fn func(*sql.Tx) error) error { return fn(nil) },
	)
}

func TestBroadcastService_CreateBroadcast_NightPause(t *testing.T) {
	t.Run("hours are written in the same transaction as the broadcast", func(t *testing.T) {
		d := setupBroadcastSvc(t)
		defer d.ctrl.Finish()
		night := broadcastWithNightPause(d)
		ctx := context.Background()
		req := &domain.CreateBroadcastRequest{
			WorkspaceID: "w1",
			Name:        "My Campaign",
			Audience:    domain.AudienceSettings{List: "list1"},
			NightPause:  &domain.NightPauseSetting{Mode: domain.NightPauseModeHours, From: "01:00", To: "08:00"},
		}
		authOK(d.authService, ctx, req.WorkspaceID)

		runInTransaction(d, req.WorkspaceID)
		d.repo.EXPECT().CreateBroadcastTx(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
		d.repo.EXPECT().CreateBroadcast(gomock.Any(), gomock.Any()).Times(0)
		night.EXPECT().UpsertTx(gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, _ *sql.Tx, row domain.NightPauseRow) error {
				assert.Equal(t, domain.NightPauseKindBroadcast, row.Kind)
				assert.Equal(t, domain.NightPauseModeHours, row.Mode)
				require.NotNil(t, row.From)
				assert.Equal(t, "01:00", *row.From)
				require.NotNil(t, row.To)
				assert.Equal(t, "08:00", *row.To)
				assert.Equal(t, "user1", row.UpdatedBy)
				return nil
			})

		b, err := d.svc.CreateBroadcast(ctx, req)
		require.NoError(t, err)
		require.NotNil(t, b)
	})

	t.Run("a key left out, or follow, writes no setting", func(t *testing.T) {
		for _, setting := range []*domain.NightPauseSetting{
			nil,
			{Mode: domain.NightPauseModeFollow},
		} {
			d := setupBroadcastSvc(t)
			night := broadcastWithNightPause(d)
			ctx := context.Background()
			req := &domain.CreateBroadcastRequest{
				WorkspaceID: "w1",
				Name:        "My Campaign",
				Audience:    domain.AudienceSettings{List: "list1"},
				NightPause:  setting,
			}
			authOK(d.authService, ctx, req.WorkspaceID)
			d.repo.EXPECT().CreateBroadcast(gomock.Any(), gomock.Any()).Return(nil)
			night.EXPECT().UpsertTx(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
			night.EXPECT().DeleteTx(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

			b, err := d.svc.CreateBroadcast(ctx, req)
			require.NoError(t, err)
			require.NotNil(t, b)
			d.ctrl.Finish()
		}
	})

	t.Run("a bad night_pause writes no broadcast", func(t *testing.T) {
		d := setupBroadcastSvc(t)
		defer d.ctrl.Finish()
		broadcastWithNightPause(d)
		ctx := context.Background()
		req := &domain.CreateBroadcastRequest{
			WorkspaceID: "w1",
			Name:        "My Campaign",
			Audience:    domain.AudienceSettings{List: "list1"},
			NightPause:  &domain.NightPauseSetting{Mode: domain.NightPauseModeHours, From: "03:00", To: "03:00"},
		}
		authOK(d.authService, ctx, req.WorkspaceID)
		d.repo.EXPECT().CreateBroadcast(gomock.Any(), gomock.Any()).Times(0)
		d.repo.EXPECT().CreateBroadcastTx(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

		_, err := d.svc.CreateBroadcast(ctx, req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "night_pause")
	})

	t.Run("a broadcast write that fails leaves no night_pause row", func(t *testing.T) {
		d := setupBroadcastSvc(t)
		defer d.ctrl.Finish()
		night := broadcastWithNightPause(d)
		ctx := context.Background()
		req := &domain.CreateBroadcastRequest{
			WorkspaceID: "w1",
			Name:        "My Campaign",
			Audience:    domain.AudienceSettings{List: "list1"},
			NightPause:  &domain.NightPauseSetting{Mode: domain.NightPauseModeNever},
		}
		authOK(d.authService, ctx, req.WorkspaceID)

		runInTransaction(d, req.WorkspaceID)
		d.repo.EXPECT().CreateBroadcastTx(gomock.Any(), gomock.Any(), gomock.Any()).
			Return(assert.AnError)
		night.EXPECT().UpsertTx(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

		_, err := d.svc.CreateBroadcast(ctx, req)
		require.Error(t, err)
	})
}

func TestBroadcastService_UpdateBroadcast_NightPause(t *testing.T) {
	for _, row := range []struct {
		name    string
		setting *domain.NightPauseSetting
		upsert  bool
	}{
		{"hours replace the setting", &domain.NightPauseSetting{Mode: domain.NightPauseModeHours, From: "02:00", To: "05:00"}, true},
		{"never replaces the setting", &domain.NightPauseSetting{Mode: domain.NightPauseModeNever}, true},
		{"follow removes the setting", &domain.NightPauseSetting{Mode: domain.NightPauseModeFollow}, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			d := setupBroadcastSvc(t)
			defer d.ctrl.Finish()
			night := broadcastWithNightPause(d)
			ctx := context.Background()
			existing := testBroadcast("w1", "b1")
			d.repo.EXPECT().GetBroadcast(ctx, "w1", "b1").Return(existing, nil)

			req := &domain.UpdateBroadcastRequest{
				WorkspaceID: "w1",
				ID:          "b1",
				Name:        "Renamed",
				Audience:    domain.AudienceSettings{List: "list1"},
				NightPause:  row.setting,
			}
			authOK(d.authService, ctx, req.WorkspaceID)

			runInTransaction(d, req.WorkspaceID)
			d.repo.EXPECT().UpdateBroadcastTx(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			d.repo.EXPECT().UpdateBroadcast(gomock.Any(), gomock.Any()).Times(0)
			if row.upsert {
				night.EXPECT().UpsertTx(gomock.Any(), gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, _ *sql.Tx, row domain.NightPauseRow) error {
						assert.Equal(t, "b1", row.Ref)
						return nil
					})
			} else {
				night.EXPECT().DeleteTx(gomock.Any(), gomock.Any(), domain.NightPauseKindBroadcast, "b1").Return(nil)
			}

			b, err := d.svc.UpdateBroadcast(ctx, req)
			require.NoError(t, err)
			assert.Equal(t, "Renamed", b.Name)
		})
	}

	t.Run("a key left out keeps the stored setting", func(t *testing.T) {
		d := setupBroadcastSvc(t)
		defer d.ctrl.Finish()
		night := broadcastWithNightPause(d)
		ctx := context.Background()
		existing := testBroadcast("w1", "b1")
		d.repo.EXPECT().GetBroadcast(ctx, "w1", "b1").Return(existing, nil)

		req := &domain.UpdateBroadcastRequest{WorkspaceID: "w1", ID: "b1", Name: "Renamed", Audience: domain.AudienceSettings{List: "list1"}}
		authOK(d.authService, ctx, req.WorkspaceID)
		d.repo.EXPECT().UpdateBroadcast(gomock.Any(), gomock.Any()).Return(nil)
		night.EXPECT().UpsertTx(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
		night.EXPECT().DeleteTx(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

		_, err := d.svc.UpdateBroadcast(ctx, req)
		require.NoError(t, err)
	})

	t.Run("a null night_pause counts as left out", func(t *testing.T) {
		var req domain.UpdateBroadcastRequest
		require.NoError(t, jsonUnmarshal(`{"workspace_id":"w1","id":"b1","name":"N","night_pause":null}`, &req))
		assert.Nil(t, req.NightPause, "a null leaves the stored setting alone")

		var withValue domain.UpdateBroadcastRequest
		require.NoError(t, jsonUnmarshal(`{"workspace_id":"w1","id":"b1","name":"N","night_pause":{"mode":"follow"}}`, &withValue))
		require.NotNil(t, withValue.NightPause)
		assert.Equal(t, domain.NightPauseModeFollow, withValue.NightPause.Mode)

		var create domain.CreateBroadcastRequest
		require.NoError(t, jsonUnmarshal(`{"workspace_id":"w1","name":"N","audience":{"list":"l1"},"night_pause":null}`, &create))
		assert.Nil(t, create.NightPause)
	})
}

// jsonUnmarshal decodes a wire body, so the tests read as the requests arrive.
func jsonUnmarshal(body string, into interface{}) error {
	return json.Unmarshal([]byte(body), into)
}

// A pause that cannot be written fails the whole save: the error leaves the transaction's body, which
// rolls the broadcast back. Without it a broadcast could go out at night although its owner said no.
func TestBroadcastService_APauseThatCannotBeWrittenFailsTheSave(t *testing.T) {
	ctx := context.Background()
	failed := errors.New("the pause cannot be written")

	t.Run("create", func(t *testing.T) {
		d := setupBroadcastSvc(t)
		defer d.ctrl.Finish()
		night := broadcastWithNightPause(d)
		authOK(d.authService, ctx, "w1")
		runInTransaction(d, "w1")
		d.repo.EXPECT().CreateBroadcastTx(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
		night.EXPECT().UpsertTx(gomock.Any(), gomock.Any(), gomock.Any()).Return(failed)

		_, err := d.svc.CreateBroadcast(ctx, &domain.CreateBroadcastRequest{
			WorkspaceID: "w1", Name: "My Campaign", Audience: domain.AudienceSettings{List: "list1"},
			NightPause: &domain.NightPauseSetting{Mode: domain.NightPauseModeNever},
		})
		assert.ErrorIs(t, err, failed)
	})

	t.Run("update", func(t *testing.T) {
		d := setupBroadcastSvc(t)
		defer d.ctrl.Finish()
		night := broadcastWithNightPause(d)
		authOK(d.authService, ctx, "w1")
		existing := testBroadcast("w1", "b1")
		d.repo.EXPECT().GetBroadcast(gomock.Any(), "w1", "b1").Return(existing, nil)
		runInTransaction(d, "w1")
		d.repo.EXPECT().UpdateBroadcastTx(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
		night.EXPECT().DeleteTx(gomock.Any(), gomock.Any(), domain.NightPauseKindBroadcast, "b1").Return(failed)

		_, err := d.svc.UpdateBroadcast(ctx, &domain.UpdateBroadcastRequest{
			WorkspaceID: "w1", ID: "b1", Name: existing.Name, Audience: existing.Audience, Schedule: existing.Schedule,
			TestSettings: existing.TestSettings, NightPause: &domain.NightPauseSetting{Mode: domain.NightPauseModeFollow},
		})
		assert.ErrorIs(t, err, failed)
	})
}
