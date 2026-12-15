package queue

import (
	"context"
	"errors"
	"fmt"
	"sync"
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

// The upper wall-clock bounds of this test are in its _Timing test, which runs only when asked (the cost-tests switch); this one checks everything
// else, every time. The same goes for TestShadow_TheCountsInMemoryAreWrittenOnceWhenTheWorkerStops and TestShadowStep_OneLimitForTheWholeStep below.
func TestShadowKeep_TheOldHoursAreDeletedAfterARoundOnceADayWhateverTheRule(t *testing.T) {
	testShadowKeepTheOldHoursAreDeleted(t, false)
}

// TestShadowKeep_TheOldHoursAreDeletedAfterARoundOnceADayWhateverTheRule_Timing is that test with its upper bounds on how long the round and the wait take;
// it prints the numbers before it asserts.
func TestShadowKeep_TheOldHoursAreDeletedAfterARoundOnceADayWhateverTheRule_Timing(t *testing.T) {
	requireCostTests(t)
	testShadowKeepTheOldHoursAreDeleted(t, true)
}

func testShadowKeepTheOldHoursAreDeleted(t *testing.T, timing bool) {
	rows := func() []*domain.EmailQueueEntry { return shadowRows("news@free.example.com", "gmail.com", 3, false) }

	t.Run("after the round of the workspace, once in 24 hours, with the rule off", func(t *testing.T) {
		world := newShadowWorld(t, nil, false, rows()...)
		world.round(t, world.workspace)
		world.w.ShadowWait()
		assert.Equal(t, []string{"ws-1"}, world.store.purged())
		assert.False(t, world.store.purgeBefore.After(hourOf(world.w.clock()).Add(-14*24*time.Hour)))
		assert.True(t, world.store.purgeBefore.After(hourOf(world.w.clock()).Add(-14*24*time.Hour-time.Hour-time.Minute)))

		world.clock.Advance(23 * time.Hour)
		world.round(t, world.workspace)
		world.w.ShadowWait()
		assert.Len(t, world.store.purged(), 1, "not twice in a day")
		world.clock.Advance(2 * time.Hour)
		world.round(t, world.workspace)
		world.w.ShadowWait()
		assert.Len(t, world.store.purged(), 2, "and again the day after")
	})

	t.Run("nothing is opened at the start of the server for every workspace", func(t *testing.T) {
		worker, store := keepingWorker(t, threeWorkspaces()...)
		worker.config.PollInterval = time.Hour
		require.NoError(t, worker.Start(context.Background()))
		time.Sleep(100 * time.Millisecond)
		worker.Stop()
		assert.Empty(t, store.purged(), "no walk over the workspaces: a workspace is deleted for after a round of its own")
	})

	t.Run("a failure is logged and nothing else comes of it", func(t *testing.T) {
		world := newShadowWorld(t, nil, false, rows()...)
		world.store.purgeErr = errors.New("the database is away")
		world.round(t, world.workspace)
		world.w.ShadowWait()
		assert.Len(t, world.sent(), 3, "the emails go")
		assert.Equal(t, []string{"ws-1"}, world.store.purged())
		assert.Empty(t, world.w.ShadowCounts("ws-1"), "and nothing is counted of it")
	})

	t.Run("two seconds at most", func(t *testing.T) {
		defer func(old time.Duration) { shadowKeepTimeout = old }(shadowKeepTimeout)
		shadowKeepTimeout = 60 * time.Millisecond
		world := newShadowWorld(t, nil, false, rows()...)
		world.store.blockPurge = true
		began := time.Now()
		world.round(t, world.workspace)
		roundTook := time.Since(began)
		took := within(t, 5*time.Second, world.w.ShadowWait)
		if timing {
			t.Logf("a delete held for its limit of %s: the round took %s (bound: under %s), the wait for the delete %s (bound: under 2s)",
				shadowKeepTimeout, roundTook, 50*time.Millisecond+shadowKeepTimeout, took)
			assert.Less(t, roundTook, 50*time.Millisecond+shadowKeepTimeout, "the round does not wait for it")
			assert.Less(t, took, 2*time.Second)
		}
		assert.Equal(t, 1, world.store.purgesEnded)
	})

	t.Run("the stop of the worker waits for it as it waits for the step", func(t *testing.T) {
		defer func(old time.Duration) { shadowKeepTimeout = old }(shadowKeepTimeout)
		shadowKeepTimeout = 5 * time.Second
		worker, store := keepingWorker(t)
		store.blockPurge = true
		worker.config.PollInterval = time.Hour
		require.NoError(t, worker.Start(context.Background()))
		worker.shadowKeep(workspaceWith("ws-1", ""))
		require.Eventually(t, func() bool { return len(store.purged()) == 1 }, 2*time.Second, 5*time.Millisecond)
		worker.Stop()
		store.mu.Lock()
		ended := store.purgesEnded
		store.mu.Unlock()
		assert.Equal(t, 1, ended, "the worker was not stopped before the delete was")
	})

	t.Run("a pool that is not open: nothing is deleted, nothing is marked, and the next round asks again", func(t *testing.T) {
		world := newShadowWorld(t, nil, false, rows()...)
		world.store.noPool = true
		for i := 0; i < 3; i++ {
			world.round(t, world.workspace)
			world.w.ShadowWait()
			world.clock.Advance(time.Second)
		}
		assert.Empty(t, world.store.purged(), "no delete")
		assert.Equal(t, 3, world.store.idleAsked, "asked after each round, and not marked as done")
		assert.Len(t, world.sent(), 3, "the emails go")
		assert.Empty(t, world.w.shadow.keptAt)

		world.store.noPool = false
		world.round(t, world.workspace)
		world.w.ShadowWait()
		assert.Equal(t, []string{"ws-1"}, world.store.purged(), "done as soon as the pool is open")
		world.round(t, world.workspace)
		world.w.ShadowWait()
		assert.Len(t, world.store.purged(), 1, "and then once a day")
	})

	t.Run("a pool with no idle connection is skipped, and tried again after the next round", func(t *testing.T) {
		world := newShadowWorld(t, nil, false, rows()...)
		world.store.busyPool = true
		world.round(t, world.workspace)
		world.w.ShadowWait()
		assert.Empty(t, world.store.purged())
		world.store.busyPool = false
		world.round(t, world.workspace)
		world.w.ShadowWait()
		assert.Equal(t, []string{"ws-1"}, world.store.purged())
	})

	t.Run("the stop does not wait for a delete beyond its own limit, whatever the database does with the cancel", func(t *testing.T) {
		defer func(old time.Duration) { shadowKeepTimeout = old }(shadowKeepTimeout)
		shadowKeepTimeout = 200 * time.Millisecond
		worker, store := keepingWorker(t)
		store.ignoreCancel = 3 * time.Second // the database does not answer the cancel
		worker.config.PollInterval = time.Hour
		require.NoError(t, worker.Start(context.Background()))
		worker.shadowKeep(workspaceWith("ws-1", ""))
		require.Eventually(t, func() bool { return len(store.purged()) == 1 }, 2*time.Second, time.Millisecond)
		took := within(t, 2*time.Second, worker.Stop)
		if timing {
			t.Logf("the stop with a delete that ignores the cancel for 3s, its own limit 200ms: %s (bound: under 900ms)", took)
			assert.Less(t, took, 900*time.Millisecond, "its own two seconds (here 200 ms) and a margin, not the database's three")
		}
	})

	t.Run("the mark of a workspace the worker no longer sees for 48 hours is forgotten", func(t *testing.T) {
		worker, _ := keepingWorker(t)
		clock := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
		worker.now = func() time.Time { return clock }
		worker.initContexts(context.Background())
		gone, here := workspaceWith("ws-gone", ""), workspaceWith("ws-here", "")
		worker.shadowKeep(gone)
		worker.shadowKeep(here)
		worker.shadow.keeps.Wait()
		require.Len(t, worker.shadow.keptAt, 2)

		for day := 0; day < 4; day++ { // only ws-here goes on being seen
			clock = clock.Add(25 * time.Hour)
			worker.shadowKeep(here)
			worker.shadow.keeps.Wait()
		}
		worker.shadow.mu.Lock()
		defer worker.shadow.mu.Unlock()
		assert.Contains(t, worker.shadow.keptAt, "ws-here")
		assert.NotContains(t, worker.shadow.keptAt, "ws-gone", "forgotten: the map is not the workspaces that ever were")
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
	testShadowTheCountsInMemoryAreWrittenOnceWhenTheWorkerStops(t, false)
}

// TestShadow_TheCountsInMemoryAreWrittenOnceWhenTheWorkerStops_Timing is that test with its bound on how long the stop takes; it prints the number
// before it asserts.
func TestShadow_TheCountsInMemoryAreWrittenOnceWhenTheWorkerStops_Timing(t *testing.T) {
	requireCostTests(t)
	testShadowTheCountsInMemoryAreWrittenOnceWhenTheWorkerStops(t, true)
}

func testShadowTheCountsInMemoryAreWrittenOnceWhenTheWorkerStops(t *testing.T, timing bool) {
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
		if timing {
			t.Logf("the stop with a write that blocks, its limit 60ms: %s (bound: under 2s)", took)
			assert.Less(t, took, 2*time.Second)
		}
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
	testShadowStepOneLimitForTheWholeStep(t, false)
}

// TestShadowStep_OneLimitForTheWholeStep_Timing is that test with its bounds on how long the step takes; it prints the numbers before it asserts.
func TestShadowStep_OneLimitForTheWholeStep_Timing(t *testing.T) {
	requireCostTests(t)
	testShadowStepOneLimitForTheWholeStep(t, true)
}

func testShadowStepOneLimitForTheWholeStep(t *testing.T, timing bool) {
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
		// Both calls wait for the step's context, so the step takes its whole limit: a slow box only lengthens it, so the lower bound holds every time.
		assert.GreaterOrEqual(t, took, 300*time.Millisecond)
		if timing {
			t.Logf("the step with the groups' read and the write both blocked, its one limit 300ms: %s (bound: under 900ms)", took)
			assert.Less(t, took, 900*time.Millisecond, "the step is held to its one limit and not to groups, then write, then delete in turn")
		}
		counts := worker.ShadowCounts("ws-1")
		assert.Equal(t, int64(1), counts["asked:1"], "what could not be written is kept for the next minute")
	})
	t.Run("a delete after a write that went through is held to what is left of it", func(t *testing.T) {
		took, _, store := run(t, func(store *memoryStore) { store.blockPurge = true })
		assert.Equal(t, 1, store.flushes)
		assert.Equal(t, []string{"ws-1"}, store.purged())
		if timing {
			t.Logf("the step with the delete blocked after a write that went through: %s (bound: under 900ms)", took)
			assert.Less(t, took, 900*time.Millisecond)
		}
	})
}

// Counts taken out of memory for a write are put back on every error, the one that the stop of the server makes included; the last write comes after
// the step that was running has ended and writes them.
func TestShadowWrite_AWriteThatTheStopCancelsLosesNothing(t *testing.T) {
	now := time.Now()
	worker, store := keepingWorker(t)
	space := worker.shadow.newSpace(now)
	worker.shadow.mu.Lock()
	worker.shadow.spaces["ws-1"] = space
	worker.shadow.mu.Unlock()
	for i := 0; i < 5; i++ {
		space.askedOnce(hourOf(now), domain.SendMomentLeaves)
	}
	space.record(hourOf(now), domain.SendMomentLeaves, "sent", "domain_held", domain.SendDiffUnexplained, "e-1", nil, now)
	store.blockFlushOnce = true

	stopping, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		worker.shadow.flush(stopping, stopping, space, "ws-1", now) // the step's write, which waits for the database
	}()
	require.Eventually(t, func() bool { return store.callCount() == 1 }, 2*time.Second, time.Millisecond)
	stop() // the server is stopping: the write is cancelled
	within(t, 5*time.Second, func() { <-done })
	assert.Zero(t, store.flushes)
	assert.Equal(t, int64(5), worker.ShadowCounts("ws-1")["asked:1"], "what was taken out of memory for it is back")
	assert.Equal(t, int64(1), worker.ShadowCounts("ws-1")[domain.SendDiffUnexplained])

	worker.shadow.writeAll() // the last write, after the step has ended
	assert.Equal(t, int64(5), store.askedAt(domain.SendMomentLeaves))
	assert.Equal(t, []string{"1 sent -> domain_held x1"}, store.named(domain.SendDiffUnexplained))
}

// The totals of an hour that the alert for a silent hour reads are added for what was written. A write that failed and is made again does not count
// the same questions twice.
func TestShadowWrite_AFailedWriteIsNotCountedTwiceByTheAlerts(t *testing.T) {
	now := time.Date(2026, 12, 14, 3, 30, 0, 0, time.UTC)
	worker, store := keepingWorker(t)
	space := worker.shadow.newSpace(now.Add(-6 * time.Hour))
	worker.shadow.mu.Lock()
	worker.shadow.spaces["ws-1"] = space
	worker.shadow.mu.Unlock()
	for i := 0; i < 4; i++ {
		space.askedOnce(hourOf(now), domain.SendMomentLeaves)
	}
	space.sent[hourOf(now)] += 4
	totals := func() (asked, sent int64) {
		space.mu.Lock()
		defer space.mu.Unlock()
		if t := space.hours[hourOf(now)]; t != nil {
			return t.asked, t.sent
		}
		return 0, 0
	}

	store.flushErr = errors.New("the database is away")
	for i := 0; i < 3; i++ {
		worker.shadow.write(context.Background(), context.Background(), space, "ws-1", now)
	}
	asked, sent := totals()
	assert.Zero(t, asked+sent, "nothing was written, so nothing is added to the totals")

	store.flushErr = nil
	assert.True(t, worker.shadow.write(context.Background(), context.Background(), space, "ws-1", now))
	asked, sent = totals()
	assert.Equal(t, int64(4), asked, "once")
	assert.Equal(t, int64(4), sent)
	assert.Equal(t, int64(4), store.askedAt(domain.SendMomentLeaves))
}

// The stop of the worker joins what is running before it writes: the step that was in the middle of a write when the stop came puts its counts back when
// the write is cancelled, and the last write, which the worker makes itself after the step has ended, writes them. Driven through the real Start and Stop
// of the worker, with its real rounds and no wait of the test's own before the last write: a join that is missing loses the counts, because the last write
// would find memory empty (the step took the counts) and the step would put them back after it.
func TestShadow_TheStopWritesWhatTheRunningStepPutBack(t *testing.T) {
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	repo := mocks.NewMockWorkspaceRepository(ctrl)
	workspace := workspaceWith("ws-1", domain.DecisionShadowOn)
	repo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{workspace}, nil).AnyTimes()
	queueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	queueRepo.EXPECT().FetchPendingOrphans(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	queueRepo.EXPECT().DeleteTerminallyFailedOlderThan(gomock.Any(), gomock.Any(), gomock.Any()).Return(int64(0), nil).AnyTimes()
	cfg := DefaultWorkerConfig()
	cfg.PollInterval = 5 * time.Millisecond
	worker := NewEmailQueueWorker(queueRepo, repo, nil, nil, cfg, quietLogger(ctrl))
	store := newMemoryStore()
	worker.SetSendDecisionStore(store)

	now := time.Now()
	space := worker.shadow.newSpace(now)
	worker.shadow.mu.Lock()
	worker.shadow.spaces["ws-1"] = space
	worker.shadow.mu.Unlock()
	for i := 0; i < 5; i++ {
		space.askedOnce(hourOf(now), domain.SendMomentLeaves)
	}
	space.record(hourOf(now), domain.SendMomentLeaves, "sent", "domain_held", domain.SendDiffUnexplained, "e-1", nil, now)

	entered := make(chan struct{})
	var once sync.Once
	store.mu.Lock()
	store.blockFlushOnce = true                // the step's write waits for the database, and the stop cancels it
	store.cancelDelay = 300 * time.Millisecond // and the database takes its time to answer the cancel: the stop has to wait for the step, not race it
	store.duringFlush = func() { once.Do(func() { close(entered) }) }
	store.mu.Unlock()

	require.NoError(t, worker.Start(context.Background()))
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the step never reached its write")
	}
	within(t, 10*time.Second, worker.Stop)

	assert.Equal(t, int64(5), store.askedAt(domain.SendMomentLeaves), "the counts the step took out of memory are written by the stop")
	assert.Equal(t, []string{"1 sent -> domain_held x1"}, store.named(domain.SendDiffUnexplained))
	assert.Equal(t, 1, store.flushes, "in one write")
	assert.Empty(t, worker.ShadowCounts("ws-1")["asked:1"], "and nothing is left in memory")
}
