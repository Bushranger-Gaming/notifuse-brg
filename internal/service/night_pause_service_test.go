package service

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

// The night pause service: the write of one level's own setting, its permissions, its 404s,
// and the list of the levels that still send.

type nightPauseFixture struct {
	auth     *mocks.MockAuthService
	wsRepo   *mocks.MockWorkspaceRepository
	night    *mocks.MockNightPauseRepository
	flows    *mocks.MockAutomationRepository
	shows    *mocks.MockBroadcastRepository
	queue    *mocks.MockEmailQueueRepository
	service  domain.NightPauseService
	now      time.Time
	settings []domain.NightPauseRow
}

const nightPauseWorkspaceID = "ws-night"

func newNightPauseFixture(t *testing.T) *nightPauseFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Error(gomock.Any()).AnyTimes()

	f := &nightPauseFixture{
		auth:   mocks.NewMockAuthService(ctrl),
		wsRepo: mocks.NewMockWorkspaceRepository(ctrl),
		night:  mocks.NewMockNightPauseRepository(ctrl),
		flows:  mocks.NewMockAutomationRepository(ctrl),
		shows:  mocks.NewMockBroadcastRepository(ctrl),
		queue:  mocks.NewMockEmailQueueRepository(ctrl),
		// 04:00 Brisbane: the default window holds.
		now: time.Date(2026, 12, 11, 18, 0, 0, 0, time.UTC),
	}
	service := NewNightPauseService(f.auth, f.wsRepo, f.night, f.flows, f.shows, f.queue, log)
	f.service = service
	impl := service.(*nightPauseService)
	impl.now = func() time.Time { return f.now }
	f.wsRepo.EXPECT().GetByID(gomock.Any(), nightPauseWorkspaceID).
		DoAndReturn(func(context.Context, string) (*domain.Workspace, error) {
			workspace := &domain.Workspace{ID: nightPauseWorkspaceID, Integrations: []domain.Integration{{
				ID:   "intg-1",
				Type: domain.IntegrationTypeEmail,
				EmailProvider: domain.EmailProvider{
					Kind:    domain.EmailProviderKindSES,
					Senders: []domain.EmailSender{{ID: "s1", Email: "news@mail.example.com", IsDefault: true}},
				},
			}}}
			return workspace, nil
		}).AnyTimes()
	return f
}

// owner has the caller authenticate as an owner, who holds every permission.
func (f *nightPauseFixture) owner() {
	f.auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), nightPauseWorkspaceID).
		DoAndReturn(func(ctx context.Context, _ string) (context.Context, *domain.User, *domain.UserWorkspace, error) {
			return ctx, &domain.User{ID: "caller"}, &domain.UserWorkspace{Role: "owner"}, nil
		}).AnyTimes()
}

// memberWithout has the caller authenticate as a member whose permissions hold nothing.
func (f *nightPauseFixture) memberWithout() {
	f.auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), nightPauseWorkspaceID).
		DoAndReturn(func(ctx context.Context, _ string) (context.Context, *domain.User, *domain.UserWorkspace, error) {
			return ctx, &domain.User{ID: "caller"}, &domain.UserWorkspace{
				UserID:      "caller",
				WorkspaceID: nightPauseWorkspaceID,
				Permissions: domain.NewEmptyPermissions(),
			}, nil
		}).AnyTimes()
}

// holdSettings has the repository answer with the settings given.
func (f *nightPauseFixture) holdSettings(rows ...domain.NightPauseRow) {
	f.settings = rows
	f.night.EXPECT().List(gomock.Any(), nightPauseWorkspaceID).
		DoAndReturn(func(context.Context, string) ([]domain.NightPauseRow, error) {
			return append([]domain.NightPauseRow(nil), rows...), nil
		}).AnyTimes()
}

func TestNightPauseService_Set(t *testing.T) {
	t.Run("the hours of a broadcast are written and answered as in force", func(t *testing.T) {
		f := newNightPauseFixture(t)
		f.owner()
		f.shows.EXPECT().GetBroadcast(gomock.Any(), nightPauseWorkspaceID, "bc-1").
			Return(&domain.Broadcast{ID: "bc-1", Name: "Friday", Status: domain.BroadcastStatusScheduled}, nil)
		f.night.EXPECT().Upsert(gomock.Any(), nightPauseWorkspaceID, gomock.Any()).
			DoAndReturn(func(_ context.Context, _ string, row domain.NightPauseRow) error {
				assert.Equal(t, domain.NightPauseKindBroadcast, row.Kind)
				assert.Equal(t, "bc-1", row.Ref)
				assert.Equal(t, domain.NightPauseModeHours, row.Mode)
				require.NotNil(t, row.From)
				assert.Equal(t, "02:00", *row.From)
				require.NotNil(t, row.To)
				assert.Equal(t, "05:00", *row.To)
				assert.Equal(t, "caller", row.UpdatedBy)
				return nil
			})
		f.holdSettings(domain.NightPauseRow{Kind: domain.NightPauseKindBroadcast, Ref: "bc-1", Mode: domain.NightPauseModeHours, From: strPtrService("02:00"), To: strPtrService("05:00")})

		answer, err := f.service.Set(context.Background(), domain.SetNightPauseRequest{
			WorkspaceID: nightPauseWorkspaceID, Kind: domain.NightPauseKindBroadcast, ID: "bc-1",
			Mode: domain.NightPauseModeHours, From: "02:00", To: "05:00",
		}, "")
		require.NoError(t, err)
		assert.Equal(t, domain.NightPauseSetting{Mode: domain.NightPauseModeHours, From: "02:00", To: "05:00"}, answer.NightPause)
		assert.Equal(t, domain.NightPauseSourceCampaign, answer.InForce.Source)
		assert.Equal(t, "02:00", answer.InForce.From)
		assert.True(t, answer.InForce.PausedNow, "the clock is 04:00 Brisbane, inside 02:00-05:00")
		require.NotNil(t, answer.InForce.ResumesAt)
	})

	t.Run("follow deletes the row and the workspace's answer comes back", func(t *testing.T) {
		f := newNightPauseFixture(t)
		f.owner()
		f.flows.EXPECT().GetByID(gomock.Any(), nightPauseWorkspaceID, "flow-1").
			Return(&domain.Automation{ID: "flow-1", Name: "Welcome"}, nil)
		f.night.EXPECT().Delete(gomock.Any(), nightPauseWorkspaceID, domain.NightPauseKindAutomation, "flow-1").Return(nil)
		f.holdSettings()

		answer, err := f.service.Set(context.Background(), domain.SetNightPauseRequest{
			WorkspaceID: nightPauseWorkspaceID, Kind: domain.NightPauseKindAutomation, ID: "flow-1",
			Mode: domain.NightPauseModeFollow,
		}, "")
		require.NoError(t, err)
		assert.Equal(t, domain.NightPauseSetting{Mode: domain.NightPauseModeFollow}, answer.NightPause,
			"follow deletes the row, so the level's own setting answers as follow")
		assert.Equal(t, domain.NightPauseSourceWorkspace, answer.InForce.Source)
		assert.True(t, answer.InForce.PausedNow, "the default window holds at 04:00 Brisbane")
	})

	t.Run("a sender domain is read normalised, and an unknown one is a 404", func(t *testing.T) {
		f := newNightPauseFixture(t)
		f.owner()
		f.holdSettings()
		f.night.EXPECT().Upsert(gomock.Any(), nightPauseWorkspaceID, gomock.Any()).Return(nil)

		_, err := f.service.Set(context.Background(), domain.SetNightPauseRequest{
			WorkspaceID: nightPauseWorkspaceID, Kind: domain.NightPauseKindSender, ID: "Mail.Example.COM",
			Mode: domain.NightPauseModeNever,
		}, "")
		require.NoError(t, err)

		_, err = f.service.Set(context.Background(), domain.SetNightPauseRequest{
			WorkspaceID: nightPauseWorkspaceID, Kind: domain.NightPauseKindSender, ID: "gone.example.com",
			Mode: domain.NightPauseModeNever,
		}, "")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "sender domain not found")
	})

	t.Run("an unknown flow and an unknown broadcast are 404s", func(t *testing.T) {
		f := newNightPauseFixture(t)
		f.owner()
		f.flows.EXPECT().GetByID(gomock.Any(), nightPauseWorkspaceID, "no-flow").
			Return(nil, &domain.AutomationNotFoundError{ID: "no-flow"})
		f.shows.EXPECT().GetBroadcast(gomock.Any(), nightPauseWorkspaceID, "no-bc").
			Return(nil, &domain.ErrBroadcastNotFound{ID: "no-bc"})

		_, err := f.service.Set(context.Background(), domain.SetNightPauseRequest{
			WorkspaceID: nightPauseWorkspaceID, Kind: domain.NightPauseKindAutomation, ID: "no-flow",
			Mode: domain.NightPauseModeNever,
		}, "")
		require.Error(t, err)
		var notFound *domain.ErrNotFound
		require.ErrorAs(t, err, &notFound, "a missing flow is a 404, not a 500")
		assert.Equal(t, "automation", notFound.Entity)

		_, err = f.service.Set(context.Background(), domain.SetNightPauseRequest{
			WorkspaceID: nightPauseWorkspaceID, Kind: domain.NightPauseKindBroadcast, ID: "no-bc",
			Mode: domain.NightPauseModeNever,
		}, "")
		require.Error(t, err)
		require.ErrorAs(t, err, &notFound, "a missing broadcast is a 404, not a 500")
		assert.Equal(t, "broadcast", notFound.Entity)
	})

	t.Run("a read that fails for another reason is not a 404", func(t *testing.T) {
		f := newNightPauseFixture(t)
		f.owner()
		f.flows.EXPECT().GetByID(gomock.Any(), nightPauseWorkspaceID, "flow-1").
			Return(nil, fmt.Errorf("database gone"))

		_, err := f.service.Set(context.Background(), domain.SetNightPauseRequest{
			WorkspaceID: nightPauseWorkspaceID, Kind: domain.NightPauseKindAutomation, ID: "flow-1",
			Mode: domain.NightPauseModeNever,
		}, "")
		require.Error(t, err)
		var notFound *domain.ErrNotFound
		assert.False(t, errors.As(err, &notFound), "a database failure is a 500, not a 404")
	})

	t.Run("a member without the write of the level's page is refused", func(t *testing.T) {
		f := newNightPauseFixture(t)
		f.memberWithout()

		_, err := f.service.Set(context.Background(), domain.SetNightPauseRequest{
			WorkspaceID: nightPauseWorkspaceID, Kind: domain.NightPauseKindAutomation, ID: "flow-1",
			Mode: domain.NightPauseModeNever,
		}, "")
		require.Error(t, err)
		var permission *domain.PermissionError
		require.ErrorAs(t, err, &permission)
	})
}

func TestNightPauseService_List(t *testing.T) {
	t.Run("the workspace rule with its answer, and the levels that still send", func(t *testing.T) {
		f := newNightPauseFixture(t)
		f.owner()
		f.flows.EXPECT().GetByID(gomock.Any(), nightPauseWorkspaceID, "flow-live").
			Return(&domain.Automation{ID: "flow-live", Name: "Welcome"}, nil)
		f.flows.EXPECT().GetByID(gomock.Any(), nightPauseWorkspaceID, "flow-deleted").
			Return(nil, &domain.AutomationNotFoundError{ID: "flow-deleted"})
		f.shows.EXPECT().GetBroadcast(gomock.Any(), nightPauseWorkspaceID, "bc-scheduled").
			Return(&domain.Broadcast{ID: "bc-scheduled", Name: "Friday", Status: domain.BroadcastStatusScheduled}, nil)
		f.shows.EXPECT().GetBroadcast(gomock.Any(), nightPauseWorkspaceID, "bc-sent").
			Return(&domain.Broadcast{ID: "bc-sent", Name: "Old", Status: domain.BroadcastStatusProcessed}, nil)
		f.shows.EXPECT().GetBroadcast(gomock.Any(), nightPauseWorkspaceID, "bc-gone").
			Return(nil, &domain.ErrBroadcastNotFound{ID: "bc-gone"})
		f.holdSettings(
			domain.NightPauseRow{Kind: domain.NightPauseKindAutomation, Ref: "flow-live", Mode: domain.NightPauseModeNever},
			domain.NightPauseRow{Kind: domain.NightPauseKindAutomation, Ref: "flow-deleted", Mode: domain.NightPauseModeNever},
			domain.NightPauseRow{Kind: domain.NightPauseKindBroadcast, Ref: "bc-scheduled", Mode: domain.NightPauseModeHours, From: strPtrService("02:00"), To: strPtrService("05:00")},
			domain.NightPauseRow{Kind: domain.NightPauseKindBroadcast, Ref: "bc-sent", Mode: domain.NightPauseModeNever},
			domain.NightPauseRow{Kind: domain.NightPauseKindBroadcast, Ref: "bc-gone", Mode: domain.NightPauseModeNever},
			domain.NightPauseRow{Kind: domain.NightPauseKindSender, Ref: "mail.example.com", Mode: domain.NightPauseModeHours, From: strPtrService("03:00"), To: strPtrService("06:00")},
		)
		f.queue.EXPECT().CampaignsWithQueuedRows(gomock.Any(), nightPauseWorkspaceID, gomock.Any()).
			Return(map[domain.CampaignRef]bool{}, nil).AnyTimes()

		answer, err := f.service.List(context.Background(), nightPauseWorkspaceID)
		require.NoError(t, err)
		assert.Equal(t, domain.DefaultNightPauseRule(), answer.Workspace.Rule)
		assert.True(t, answer.Workspace.InForce.PausedNow, "04:00 Brisbane: the default window holds")
		require.Len(t, answer.Items, 3)
		byKey := map[string]domain.NightPauseListItem{}
		for _, item := range answer.Items {
			byKey[item.Type+"/"+item.ID] = item
		}
		assert.Equal(t, "Welcome", byKey["automation/flow-live"].Name)
		assert.Equal(t, domain.NightPauseModeNever, byKey["automation/flow-live"].NightPause.Mode)
		assert.Equal(t, "Friday", byKey["broadcast/bc-scheduled"].Name)
		assert.Equal(t, "02:00", byKey["broadcast/bc-scheduled"].NightPause.From)
		assert.Equal(t, "mail.example.com", byKey["sender/mail.example.com"].Name)
		_, listed := byKey["automation/flow-deleted"]
		assert.False(t, listed, "a deleted flow no longer sends")
		_, listed = byKey["broadcast/bc-sent"]
		assert.False(t, listed, "a finished broadcast with no row waiting no longer sends")
		_, listed = byKey["broadcast/bc-gone"]
		assert.False(t, listed, "a deleted broadcast no longer sends, and one deleted row does not fail the whole list")
	})

	t.Run("a processed broadcast is listed while it has rows waiting in the queue", func(t *testing.T) {
		f := newNightPauseFixture(t)
		f.owner()
		// Two finished broadcasts: one with a pending row, one with none left.
		f.shows.EXPECT().GetBroadcast(gomock.Any(), nightPauseWorkspaceID, "bc-draining").
			Return(&domain.Broadcast{ID: "bc-draining", Name: "Draining", Status: domain.BroadcastStatusProcessed}, nil)
		f.shows.EXPECT().GetBroadcast(gomock.Any(), nightPauseWorkspaceID, "bc-drained").
			Return(&domain.Broadcast{ID: "bc-drained", Name: "Drained", Status: domain.BroadcastStatusProcessed}, nil)
		// Its test done and its winner chosen still send: listed without asking the queue.
		f.shows.EXPECT().GetBroadcast(gomock.Any(), nightPauseWorkspaceID, "bc-winner").
			Return(&domain.Broadcast{ID: "bc-winner", Name: "Winner", Status: domain.BroadcastStatusWinnerSelected}, nil)
		f.holdSettings(
			domain.NightPauseRow{Kind: domain.NightPauseKindBroadcast, Ref: "bc-draining", Mode: domain.NightPauseModeNever},
			domain.NightPauseRow{Kind: domain.NightPauseKindBroadcast, Ref: "bc-drained", Mode: domain.NightPauseModeNever},
			domain.NightPauseRow{Kind: domain.NightPauseKindBroadcast, Ref: "bc-winner", Mode: domain.NightPauseModeNever},
		)
		// One ask for every finished broadcast, never one per broadcast.
		f.queue.EXPECT().CampaignsWithQueuedRows(gomock.Any(), nightPauseWorkspaceID, gomock.Any()).
			DoAndReturn(func(_ context.Context, _ string, refs []domain.CampaignRef) (map[domain.CampaignRef]bool, error) {
				require.ElementsMatch(t, []domain.CampaignRef{
					{Kind: domain.NightPauseKindBroadcast, ID: "bc-draining"},
					{Kind: domain.NightPauseKindBroadcast, ID: "bc-drained"},
				}, refs)
				return map[domain.CampaignRef]bool{
					{Kind: domain.NightPauseKindBroadcast, ID: "bc-draining"}: true,
				}, nil
			}).Times(1)

		answer, err := f.service.List(context.Background(), nightPauseWorkspaceID)
		require.NoError(t, err)
		require.Len(t, answer.Items, 2)
		byKey := map[string]domain.NightPauseListItem{}
		for _, item := range answer.Items {
			byKey[item.ID] = item
		}
		assert.Contains(t, byKey, "bc-draining", "a processed broadcast with a row waiting still sends")
		assert.Contains(t, byKey, "bc-winner", "a broadcast whose winner is chosen still sends")
		assert.NotContains(t, byKey, "bc-drained", "a processed broadcast with nothing waiting no longer sends")
	})

	t.Run("a read that fails for another reason fails the list", func(t *testing.T) {
		f := newNightPauseFixture(t)
		f.owner()
		f.flows.EXPECT().GetByID(gomock.Any(), nightPauseWorkspaceID, "flow-live").
			Return(nil, fmt.Errorf("database gone"))
		f.holdSettings(domain.NightPauseRow{Kind: domain.NightPauseKindAutomation, Ref: "flow-live", Mode: domain.NightPauseModeNever})

		_, err := f.service.List(context.Background(), nightPauseWorkspaceID)
		require.Error(t, err)
	})
}

// strPtrService is a string pointer, the shape the rows carry their times in.
func strPtrService(v string) *string { return &v }
