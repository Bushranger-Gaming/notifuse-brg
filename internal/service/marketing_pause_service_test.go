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
	"github.com/Notifuse/notifuse/pkg/logger"
)

type marketingPauseBed struct {
	service    *marketingPauseService
	workspaces *mocks.MockWorkspaceRepository
	queue      *mocks.MockEmailQueueRepository
}

func newMarketingPauseBed(t *testing.T, user *domain.User, role string) *marketingPauseBed {
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	auth := mocks.NewMockAuthService(ctrl)
	auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws").DoAndReturn(func(ctx context.Context, _ string) (context.Context, *domain.User, *domain.UserWorkspace, error) {
		return ctx, user, &domain.UserWorkspace{UserID: user.ID, WorkspaceID: "ws", Role: role}, nil
	}).AnyTimes()
	b := &marketingPauseBed{workspaces: mocks.NewMockWorkspaceRepository(ctrl), queue: mocks.NewMockEmailQueueRepository(ctrl)}
	b.service = NewMarketingPauseService(auth, b.workspaces, b.queue, logger.NewLoggerWithLevel("disabled")).(*marketingPauseService)
	b.service.now = func() time.Time { return time.Date(2026, 12, 13, 14, 0, 0, 0, time.FixedZone("Brisbane", 10*3600)) }
	return b
}

func TestMarketingPauseService_Set(t *testing.T) {
	on, off := true, false
	tony := &domain.User{ID: "u1", Email: "tony@example.test", Name: "Tony"}
	at := time.Date(2026, 12, 13, 4, 0, 0, 0, time.UTC)

	t.Run("an owner pauses: who, when and why are kept, and how many wait is answered", func(t *testing.T) {
		b := newMarketingPauseBed(t, tony, "owner")
		want := domain.MarketingPause{On: true, Since: at, By: "tony@example.test", ByName: "Tony", Reason: "wrong price"}
		b.workspaces.EXPECT().SetMarketingPause(gomock.Any(), "ws", want).Return(want, true, nil)
		b.queue.EXPECT().CountDue(gomock.Any(), "ws").Return(312, nil)
		answer, err := b.service.Set(context.Background(), domain.SetMarketingPauseRequest{WorkspaceID: "ws", On: &on, Reason: " wrong price "})
		require.NoError(t, err)
		waiting := 312
		assert.Equal(t, &domain.MarketingPauseAnswer{On: true, Since: &at, By: "tony@example.test", ByName: "Tony", Reason: "wrong price", Waiting: &waiting}, answer)
	})
	t.Run("a resume keeps no reason, and a count that fails does not hide that it worked", func(t *testing.T) {
		b := newMarketingPauseBed(t, &domain.User{ID: "u2"}, "owner")
		want := domain.MarketingPause{On: false, Since: at, By: "u2"}
		b.workspaces.EXPECT().GetByID(gomock.Any(), "ws").Return(&domain.Workspace{ID: "ws"}, nil)
		b.workspaces.EXPECT().SetMarketingPause(gomock.Any(), "ws", want).Return(want, true, nil)
		b.queue.EXPECT().CountDue(gomock.Any(), "ws").Return(0, errors.New("no database"))
		answer, err := b.service.Set(context.Background(), domain.SetMarketingPauseRequest{WorkspaceID: "ws", On: &off, Reason: "ignored"})
		require.NoError(t, err)
		assert.False(t, answer.On)
		assert.Nil(t, answer.Waiting)
	})
	t.Run("a member may not, and nothing is written", func(t *testing.T) {
		b := newMarketingPauseBed(t, tony, "member")
		_, err := b.service.Set(context.Background(), domain.SetMarketingPauseRequest{WorkspaceID: "ws", On: &on})
		var unauthorized *domain.ErrUnauthorized
		assert.ErrorAs(t, err, &unauthorized)
	})
	t.Run("a request that does not say on or off is refused", func(t *testing.T) {
		b := newMarketingPauseBed(t, tony, "owner")
		_, err := b.service.Set(context.Background(), domain.SetMarketingPauseRequest{WorkspaceID: "ws"})
		var validation domain.ValidationError
		assert.ErrorAs(t, err, &validation)
	})
	t.Run("a write that fails is an error", func(t *testing.T) {
		b := newMarketingPauseBed(t, tony, "owner")
		b.workspaces.EXPECT().SetMarketingPause(gomock.Any(), "ws", gomock.Any()).Return(domain.MarketingPause{}, false, errors.New("no database"))
		_, err := b.service.Set(context.Background(), domain.SetMarketingPauseRequest{WorkspaceID: "ws", On: &on})
		assert.Error(t, err)
	})
}

// The audit record of the switch says why a pause was made, and which pause a resume ended.
func TestMarketingPauseService_Set_AuditMetadata(t *testing.T) {
	on, off := true, false
	tony := &domain.User{ID: "u1", Email: "tony@example.test", Name: "Tony"}
	at := time.Date(2026, 12, 13, 4, 0, 0, 0, time.UTC)
	metadataOf := func(record *domain.AuditRecord) map[string]any {
		event, skipped := record.Finalize(200)
		require.False(t, skipped)
		return event.Metadata
	}
	pausedWorkspace := func() *domain.Workspace {
		rules := domain.DefaultSendingRules()
		rules.MarketingPause = &domain.MarketingPause{On: true, Since: at, By: "ann@example.test", ByName: "Ann", Reason: "wrong price"}
		return &domain.Workspace{ID: "ws", Settings: domain.WorkspaceSettings{SendingRules: &rules}}
	}

	t.Run("a pause keeps its reason", func(t *testing.T) {
		b := newMarketingPauseBed(t, tony, "owner")
		record := domain.NewAuditRecord("", "", "")
		ctx := domain.WithAuditRecord(context.Background(), record)
		want := domain.MarketingPause{On: true, Since: at, By: "tony@example.test", ByName: "Tony", Reason: "wrong price"}
		b.workspaces.EXPECT().SetMarketingPause(gomock.Any(), "ws", want).Return(want, true, nil)
		b.queue.EXPECT().CountDue(gomock.Any(), "ws").Return(1, nil)
		_, err := b.service.Set(ctx, domain.SetMarketingPauseRequest{WorkspaceID: "ws", On: &on, Reason: "wrong price"})
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"on": true, "reason": "wrong price"}, metadataOf(record))
	})
	t.Run("a resume keeps who paused and since when", func(t *testing.T) {
		b := newMarketingPauseBed(t, tony, "owner")
		record := domain.NewAuditRecord("", "", "")
		ctx := domain.WithAuditRecord(context.Background(), record)
		want := domain.MarketingPause{On: false, Since: at.Add(10 * time.Hour), By: "tony@example.test", ByName: "Tony"}
		gomock.InOrder(
			b.workspaces.EXPECT().GetByID(gomock.Any(), "ws").Return(pausedWorkspace(), nil),
			b.workspaces.EXPECT().SetMarketingPause(gomock.Any(), "ws", gomock.Any()).Return(want, true, nil),
		)
		b.queue.EXPECT().CountDue(gomock.Any(), "ws").Return(1, nil)
		_, err := b.service.Set(ctx, domain.SetMarketingPauseRequest{WorkspaceID: "ws", On: &off})
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"on": false, "paused_since": at, "paused_by": "ann@example.test"}, metadataOf(record))
	})
	t.Run("a resume whose read of the pause fails still resumes", func(t *testing.T) {
		b := newMarketingPauseBed(t, tony, "owner")
		record := domain.NewAuditRecord("", "", "")
		ctx := domain.WithAuditRecord(context.Background(), record)
		want := domain.MarketingPause{On: false, Since: at, By: "tony@example.test", ByName: "Tony"}
		b.workspaces.EXPECT().GetByID(gomock.Any(), "ws").Return(nil, errors.New("no database"))
		b.workspaces.EXPECT().SetMarketingPause(gomock.Any(), "ws", gomock.Any()).Return(want, true, nil)
		b.queue.EXPECT().CountDue(gomock.Any(), "ws").Return(1, nil)
		_, err := b.service.Set(ctx, domain.SetMarketingPauseRequest{WorkspaceID: "ws", On: &off})
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"on": false}, metadataOf(record))
	})
}

func TestMarketingPauseService_Get(t *testing.T) {
	at := time.Date(2026, 12, 13, 4, 0, 0, 0, time.UTC)
	rules := domain.DefaultSendingRules()
	rules.MarketingPause = &domain.MarketingPause{On: true, Since: at, By: "tony@example.test", ByName: "Tony"}
	b := newMarketingPauseBed(t, &domain.User{ID: "u3"}, "member")
	b.workspaces.EXPECT().GetByID(gomock.Any(), "ws").Return(&domain.Workspace{ID: "ws", Settings: domain.WorkspaceSettings{SendingRules: &rules}}, nil).Times(2)
	answer, err := b.service.Get(context.Background(), "ws", false)
	require.NoError(t, err)
	assert.Equal(t, &domain.MarketingPauseAnswer{On: true, Since: &at, By: "tony@example.test", ByName: "Tony"}, answer, "any member reads it, and nothing is counted")
	b.queue.EXPECT().CountDue(gomock.Any(), "ws").Return(7, nil)
	answer, err = b.service.Get(context.Background(), "ws", true)
	require.NoError(t, err)
	assert.Equal(t, 7, *answer.Waiting)

	b.workspaces.EXPECT().GetByID(gomock.Any(), "ws").Return(&domain.Workspace{ID: "ws"}, nil)
	answer, err = b.service.Get(context.Background(), "ws", false)
	require.NoError(t, err)
	assert.Equal(t, &domain.MarketingPauseAnswer{}, answer, "never used")
}
