package queue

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
	"github.com/Notifuse/notifuse/pkg/logger"
)

// The comparison's housekeeping: the old hours deleted for every workspace whatever its rule says, the counts that were dropped, the last write
// when the worker stops, and the limit of the minute's step.

// keepingWorker is a worker whose workspaces are the ones listed (three of them, each with a rule of its own, by default), with the comparison's store in memory.
func keepingWorker(t *testing.T, list ...*domain.Workspace) (*EmailQueueWorker, *memoryStore) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	repo := mocks.NewMockWorkspaceRepository(ctrl)
	repo.EXPECT().List(gomock.Any()).Return(list, nil).AnyTimes()
	cfg := DefaultWorkerConfig()
	cfg.PollInterval = 10 * time.Millisecond
	worker := NewEmailQueueWorker(nil, repo, nil, nil, cfg, logger.NewLoggerWithLevel("disabled"))
	worker.initContexts(context.Background())
	store := newMemoryStore()
	worker.SetSendDecisionStore(store)
	return worker, store
}

func workspaceWith(id string, shadow string) *domain.Workspace {
	workspace := &domain.Workspace{ID: id}
	if shadow != "" {
		rules := domain.DefaultSendingRules()
		rules.DecisionShadow = shadow
		workspace.Settings.SendingRules = &rules
	}
	return workspace
}

func threeWorkspaces() []*domain.Workspace {
	return []*domain.Workspace{workspaceWith("ws-on", domain.DecisionShadowOn), workspaceWith("ws-off", domain.DecisionShadowOff), workspaceWith("ws-none", "")}
}

func TestShadowKeep_TheOldHoursOfEveryWorkspaceAreDeletedWhateverItsRule(t *testing.T) {
	t.Run("one pass, every workspace, the 14 days", func(t *testing.T) {
		worker, store := keepingWorker(t, threeWorkspaces()...)
		worker.shadow.keepOnce(context.Background())
		assert.Equal(t, []string{"ws-on", "ws-off", "ws-none"}, store.purged(), "a workspace whose rule is off, or was never saved, as well")
		assert.False(t, store.purgeBefore.After(hourOf(time.Now()).Add(-14*24*time.Hour)))
		assert.True(t, store.purgeBefore.After(hourOf(time.Now()).Add(-14*24*time.Hour-time.Hour-time.Minute)))
	})

	t.Run("the worker does it when it starts, with the rule off, and not on a round's path", func(t *testing.T) {
		worker, store := keepingWorker(t, threeWorkspaces()...)
		worker.config.PollInterval = time.Hour // no round: the delete is the worker's own, not a round's
		require.NoError(t, worker.Start(context.Background()))
		require.Eventually(t, func() bool { return len(store.purged()) == 3 }, 5*time.Second, 5*time.Millisecond)
		worker.Stop()
		assert.Equal(t, []string{"ws-on", "ws-off", "ws-none"}, store.purged())
	})

	t.Run("at the start of the server and once a day, beside the rounds", func(t *testing.T) {
		defer func(old time.Duration) { shadowKeepInterval = old }(shadowKeepInterval)
		shadowKeepInterval = 30 * time.Millisecond
		worker, store := keepingWorker(t, threeWorkspaces()...)
		ctx, cancel := context.WithCancel(context.Background())
		worker.shadow.startKeeping(ctx)
		require.Eventually(t, func() bool { return len(store.purged()) >= 6 }, 5*time.Second, 5*time.Millisecond, "the first pass at the start, and the next one a day on")
		cancel()
		worker.shadow.keeps.Wait()
		stopped := len(store.purged())
		time.Sleep(100 * time.Millisecond)
		assert.Equal(t, stopped, len(store.purged()), "it stops with the worker")
	})

	t.Run("a failure is logged and nothing else comes of it", func(t *testing.T) {
		worker, store := keepingWorker(t, threeWorkspaces()...)
		store.purgeErr = errors.New("the database is away")
		worker.shadow.keepOnce(context.Background())
		assert.Equal(t, []string{"ws-on", "ws-off", "ws-none"}, store.purged(), "the others are tried all the same")
		assert.Empty(t, worker.ShadowCounts("ws-on"), "and nothing is counted of it")
	})

	t.Run("two seconds at most for a workspace", func(t *testing.T) {
		defer func(old time.Duration) { shadowKeepTimeout = old }(shadowKeepTimeout)
		shadowKeepTimeout = 40 * time.Millisecond
		worker, store := keepingWorker(t, threeWorkspaces()...)
		store.blockPurge = true
		took := within(t, 5*time.Second, func() { worker.shadow.keepOnce(context.Background()) })
		assert.Equal(t, 3, len(store.purged()))
		assert.GreaterOrEqual(t, took, 3*40*time.Millisecond)
		assert.Less(t, took, 2*time.Second)
	})

	t.Run("the rounds do not delete: with the rule off a round and its step write nothing and delete nothing", func(t *testing.T) {
		world := newShadowWorld(t, nil, false, shadowRows("news@free.example.com", "gmail.com", 3, false)...)
		world.roundAndStep(t)
		assert.Empty(t, world.store.purged())
		assert.Zero(t, world.store.callCount())
	})
}

func TestShadowCounts_TheOnesDroppedAreCounted(t *testing.T) {
	now := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
	fill := func(space *shadowSpace, from, n int) {
		for i := from; i < from+n; i++ {
			space.record(hourOf(now), domain.SendMomentGroups, fmt.Sprintf("kind %d", i), "-", domain.SendDiffNotCompared, "", nil, now)
		}
	}
	room := func(t *testing.T) (*EmailQueueWorker, *memoryStore, *shadowSpace) {
		worker, store := keepingWorker(t)
		space := worker.shadow.newSpace(now)
		worker.shadow.mu.Lock()
		worker.shadow.spaces["ws-1"] = space
		worker.shadow.mu.Unlock()
		return worker, store, space
	}

	t.Run("above the limit of kinds, written as one count", func(t *testing.T) {
		worker, store, space := room(t)
		fill(space, 0, shadowKeepCounts)
		fill(space, shadowKeepCounts, 5) // five new kinds there is no room for
		fill(space, 0, 2)                // two more of kinds that are kept: counted, not dropped
		assert.Equal(t, int64(5), worker.ShadowCounts("ws-1")[shadowCountsDropped])
		worker.ShadowFlushNow("ws-1")
		assert.Equal(t, []string{"0 - -> counts_dropped x5"}, store.named(domain.SendDiffShadowFailed))
		assert.Zero(t, worker.ShadowCounts("ws-1")[shadowCountsDropped], "written once")
		worker.ShadowFlushNow("ws-1")
		assert.Equal(t, []string{"0 - -> counts_dropped x5"}, store.named(domain.SendDiffShadowFailed))
	})

	t.Run("when a write that failed is put back and there is no room", func(t *testing.T) {
		worker, store, space := room(t)
		fill(space, 0, 3)
		store.flushErr = errors.New("the database is away")
		store.duringFlush = func() { fill(space, 100, shadowKeepCounts) } // the sends go on while it fails, and fill the room with kinds of their own
		worker.ShadowFlushNow("ws-1")
		// The three kinds could not come back, and the note of the failed write is a kind of its own that has no room either.
		assert.Equal(t, int64(4), worker.ShadowCounts("ws-1")[shadowCountsDropped])

		store.flushErr, store.duringFlush = nil, nil
		worker.ShadowFlushNow("ws-1")
		assert.Equal(t, []string{"0 - -> counts_dropped x4"}, store.named(domain.SendDiffShadowFailed))
	})

	t.Run("a write that fails keeps the number too", func(t *testing.T) {
		worker, store, space := room(t)
		fill(space, 0, shadowKeepCounts+4)
		store.flushErr = errors.New("the database is away")
		worker.ShadowFlushNow("ws-1")
		assert.Equal(t, int64(5), worker.ShadowCounts("ws-1")[shadowCountsDropped], "the four, and the note of the failed write, which has no room")
		store.flushErr = nil
		worker.ShadowFlushNow("ws-1")
		assert.Contains(t, store.named(domain.SendDiffShadowFailed), "0 - -> counts_dropped x5")
	})
}

func TestShadow_TheCountsInMemoryAreWrittenOnceWhenTheWorkerStops(t *testing.T) {
	now := time.Now()
	setup := func(t *testing.T) (*EmailQueueWorker, *memoryStore, *shadowSpace) {
		worker, store := keepingWorker(t)
		space := worker.shadow.newSpace(now)
		worker.shadow.mu.Lock()
		worker.shadow.spaces["ws-1"] = space
		worker.shadow.mu.Unlock()
		space.askedOnce(hourOf(now), domain.SendMomentLeaves)
		space.askedOnce(hourOf(now), domain.SendMomentLeaves)
		space.record(hourOf(now), domain.SendMomentLeaves, "sent", "domain_held", domain.SendDiffUnexplained, "e-1", nil, now)
		return worker, store, space
	}

	t.Run("after the sends, in one write", func(t *testing.T) {
		worker, store, _ := setup(t)
		require.NoError(t, worker.Start(context.Background()))
		worker.Stop()
		assert.Equal(t, int64(2), store.askedAt(domain.SendMomentLeaves))
		assert.Equal(t, []string{"1 sent -> domain_held x1"}, store.named(domain.SendDiffUnexplained))
		assert.Equal(t, 1, store.flushes, "once")
		assert.Empty(t, store.purged(), "the stop deletes nothing")
	})

	t.Run("two seconds at most", func(t *testing.T) {
		defer func(old time.Duration) { shadowKeepTimeout = old }(shadowKeepTimeout)
		shadowKeepTimeout = 60 * time.Millisecond
		worker, store, _ := setup(t)
		store.blockFlush = true
		require.NoError(t, worker.Start(context.Background()))
		took := within(t, 10*time.Second, worker.Stop)
		assert.Less(t, took, 2*time.Second)
		assert.Zero(t, store.flushes)
	})

	t.Run("a worker that never had the comparison on has nothing to write", func(t *testing.T) {
		worker, store := keepingWorker(t)
		require.NoError(t, worker.Start(context.Background()))
		worker.Stop()
		assert.Zero(t, store.flushes)
	})
}

// The whole step holds a connection for five seconds at most, the groups' read two of them, however the write and the delete are slow.
func TestShadowStep_OneLimitForTheWholeStep(t *testing.T) {
	defer func(a, b, c time.Duration) { shadowStepTimeout, shadowGroupsTimeout, shadowFlushTimeout = a, b, c }(shadowStepTimeout, shadowGroupsTimeout, shadowFlushTimeout)
	shadowStepTimeout, shadowGroupsTimeout, shadowFlushTimeout = 300*time.Millisecond, 100*time.Millisecond, 10*time.Second
	now := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
	run := func(t *testing.T, slow func(store *memoryStore)) (time.Duration, *EmailQueueWorker, *memoryStore) {
		worker, store := keepingWorker(t)
		space := worker.shadow.newSpace(now)
		worker.shadow.mu.Lock()
		worker.shadow.spaces["ws-1"] = space
		worker.shadow.mu.Unlock()
		space.askedOnce(hourOf(now), domain.SendMomentLeaves)
		slow(store)
		took := within(t, 10*time.Second, func() { worker.shadow.runStep(context.Background(), space, "ws-1") })
		return took, worker, store
	}

	t.Run("the groups' read takes its two seconds and the write all it can", func(t *testing.T) {
		took, worker, _ := run(t, func(store *memoryStore) { store.blockGroups, store.blockFlush = true, true })
		assert.GreaterOrEqual(t, took, 300*time.Millisecond)
		assert.Less(t, took, 900*time.Millisecond, "the step is held to its one limit and not to groups, then write, then delete in turn")
		counts := worker.ShadowCounts("ws-1")
		assert.Equal(t, int64(1), counts["asked:1"], "what could not be written is kept for the next minute")
	})
	t.Run("a delete after a write that went through is held to what is left of it", func(t *testing.T) {
		took, _, store := run(t, func(store *memoryStore) { store.blockPurge = true })
		assert.Equal(t, 1, store.flushes)
		assert.Equal(t, []string{"ws-1"}, store.purged())
		assert.Less(t, took, 900*time.Millisecond)
	})
}
