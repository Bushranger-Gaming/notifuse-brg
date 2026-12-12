package service

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
)

// The engine's loop runs a pass at the moment of the reset itself, not at the next tick of
// its interval: the night pause holds a warming domain until its day is judged, so five
// minutes of a late pass is five minutes of a short sending day.

// resetEngineSoon builds an engine whose one known workspace turns its sending day soon
// from now, and answers how many passes have run.
func resetEngineSoon(t *testing.T, ahead time.Duration) (*SenderWarmupEngine, *atomic.Int64) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	// A reset at this many seconds past UTC midnight makes the next turn of the day fall
	// ahead from now: day boundaries sit at reset + k*24h.
	midnight := time.Now().UTC().Truncate(24 * time.Hour)
	reset := time.Now().UTC().Sub(midnight) + ahead

	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	var passes atomic.Int64
	workspace := &domain.Workspace{ID: "ws-1", Settings: domain.WorkspaceSettings{
		SendingRules: &domain.SendingRules{SendingDayResetUTC: domain.FormatSendingDayResetUTC(reset)},
	}}
	workspaceRepo.EXPECT().List(gomock.Any()).
		DoAndReturn(func(context.Context) ([]*domain.Workspace, error) {
			passes.Add(1)
			return []*domain.Workspace{workspace}, nil
		}).AnyTimes()
	workspaceRepo.EXPECT().GetByID(gomock.Any(), "ws-1").Return(workspace, nil).AnyTimes()
	domains := mocks.NewMockSenderDomainRepository(ctrl)
	domains.EXPECT().List(gomock.Any(), gomock.Any()).Return([]domain.SenderDomain{}, nil).AnyTimes()

	// No domains to judge, so the pass never asks the warm-up repository for anything.
	engine := NewSenderWarmupEngine(workspaceRepo, domains, nil, pkgmocks.NewMockLogger(ctrl))
	// Seed the schedule the loop arms its reset timer from, as the first pass would.
	engine.mu.Lock()
	engine.schedules = map[string]domain.SendingDaySchedule{"ws-1": {Reset: reset}}
	engine.mu.Unlock()
	return engine, &passes
}

func TestSenderWarmupEngine_APassRunsAtTheMomentOfTheReset(t *testing.T) {
	engine, passes := resetEngineSoon(t, 1500*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	engine.Start(ctx)
	defer engine.Stop()

	// Before the reset: no pass has run (the interval is five minutes, so any pass in this
	// window is the reset timer's).
	time.Sleep(600 * time.Millisecond)
	assert.Zero(t, passes.Load(), "no pass before the day turns")

	// The reset itself is 1.5s away; a pass runs within a second of it.
	time.Sleep(2 * time.Second)
	assert.GreaterOrEqual(t, passes.Load(), int64(1), "a pass ran at the moment of the reset")
}

func TestSenderWarmupEngine_UntilTheNextReset(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	engine := NewSenderWarmupEngine(nil, nil, nil, pkgmocks.NewMockLogger(ctrl))
	engine.schedules = map[string]domain.SendingDaySchedule{
		"ws-1": domain.DefaultSendingRules().SendingDay(), // 22:00 UTC
	}

	t.Run("the default reset is 22:00 UTC, a minute before it is a minute away", func(t *testing.T) {
		at := time.Date(2026, 12, 12, 21, 59, 0, 0, time.UTC)
		assert.Equal(t, time.Minute, engine.untilNextReset(at))
	})

	t.Run("the earliest of the workspaces' resets wins", func(t *testing.T) {
		engine.mu.Lock()
		engine.schedules["ws-2"] = domain.SendingDaySchedule{Reset: 12 * time.Hour}
		engine.mu.Unlock()
		at := time.Date(2026, 12, 12, 11, 0, 0, 0, time.UTC)
		assert.Equal(t, time.Hour, engine.untilNextReset(at), "ws-2 turns at 12:00, ws-1 not before 22:00")
	})

	t.Run("with no workspace known the default reset stands", func(t *testing.T) {
		engine.mu.Lock()
		engine.schedules = nil
		engine.mu.Unlock()
		at := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
		assert.Equal(t, 10*time.Hour, engine.untilNextReset(at))
	})
}
