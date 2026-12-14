package queue

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// The comparison looks after its own cost: it does not run for a workspace while one of its sender domains has a daily limit over shadowMaxDay, or holds more
// places than that in its day bucket. A domain with no limit has no number to look at.

type tooManyWorld struct {
	world  *tableWorld
	worker *EmailQueueWorker
	reads  roundReads
	log    *fieldLog
	copies int
}

func newTooManyWorld(t *testing.T, change func(w *tableWorld)) *tooManyWorld {
	t.Helper()
	world := newTableWorld(t)
	if change != nil {
		change(world)
	}
	worker, reads := world.reads()
	log := newFieldLog()
	worker.logger = log
	store := newMemoryStore()
	worker.SetSendDecisionStore(store)
	world.workspace.Settings.SendingRules.DecisionShadow = domain.DecisionShadowOn
	m := &tooManyWorld{world: world, worker: worker, reads: reads, log: log}
	worker.destThrottle.copyHeld = func(time.Duration) { m.copies++ }
	return m
}

func (m *tooManyWorld) begin() *roundShadow {
	return m.worker.shadowBeginRound(m.world.workspace, m.reads)
}

func TestShadowTooMany_ADailyLimitOverTheLimit(t *testing.T) {
	over := func(limit int) func(w *tableWorld) {
		return func(w *tableWorld) {
			w.setRecord("plain.example.com", func(r *domain.SenderDomain) { r.DailyCap = limit })
		}
	}

	t.Run("2001 stops it, and nothing is copied, asked or counted of the emails", func(t *testing.T) {
		m := newTooManyWorld(t, over(shadowMaxDay+1))
		for round := 0; round < 3; round++ {
			assert.Nil(t, m.begin())
		}
		assert.Zero(t, m.copies, "no copy of the buckets")
		assert.False(t, m.worker.shadow.Enabled(tableWorkspace), "the pools are not asked either")
		m.worker.shadow.PoolSenderAsked(tableWorkspace, domain.PoolSenderAsk{Pool: domain.SendPoolFlow, IntegrationID: tableIntegration, SenderDomain: "plain.example.com", Free: true})
		assert.Zero(t, m.copies)
		counts := m.worker.ShadowCounts(tableWorkspace)
		assert.Equal(t, int64(3), counts[domain.SendDiffNotRunTooMany], "a counted row for each round it did not run")
		assert.Zero(t, counts["asked:1"]+counts["asked:3"]+counts["asked:4"])
		assert.Equal(t, []string{"warn"}, m.log.events("send_decision_not_run"), "one line when it stops, and none while it stays stopped")
		assert.Empty(t, m.log.events("send_decision_not_run_back"))
	})

	t.Run("2000 is the most it runs for", func(t *testing.T) {
		m := newTooManyWorld(t, over(shadowMaxDay))
		round := m.begin()
		require.NotNil(t, round)
		round.lane(m.world.integration).pass([]*domain.EmailQueueEntry{capsRow("who@example.net", "plain.example.com")})
		assert.Positive(t, m.copies, "it copies, as it did")
		assert.Empty(t, m.log.events("send_decision_not_run"))
		assert.Zero(t, m.worker.ShadowCounts(tableWorkspace)[domain.SendDiffNotRunTooMany])
	})

	t.Run("it runs again when the limit is lowered, and says so once", func(t *testing.T) {
		m := newTooManyWorld(t, over(shadowMaxDay+500))
		assert.Nil(t, m.begin())
		m.reads.caps["plain.example.com"] = shadowMaxDay // the limit is lowered: the round reads it
		require.NotNil(t, m.begin())
		require.NotNil(t, m.begin())
		assert.Equal(t, []string{"warn"}, m.log.events("send_decision_not_run"))
		assert.Equal(t, []string{"info"}, m.log.events("send_decision_not_run_back"), "once, not at every round")
		assert.True(t, m.worker.shadow.Enabled(tableWorkspace))
		assert.Equal(t, int64(1), m.worker.ShadowCounts(tableWorkspace)[domain.SendDiffNotRunTooMany], "the one round it did not run")
	})

	t.Run("a day that holds more places than that stops it, whatever its limit", func(t *testing.T) {
		inDay := func(n int) []time.Duration {
			ago := make([]time.Duration, n)
			for i := range ago {
				ago[i] = time.Duration(n-i) * time.Second
			}
			return ago
		}
		m := newTooManyWorld(t, over(shadowMaxDay))
		m.fillDay("plain.example.com", inDay(shadowMaxDay+1)...)
		assert.Nil(t, m.begin())
		assert.Equal(t, int64(1), m.worker.ShadowCounts(tableWorkspace)[domain.SendDiffNotRunTooMany])
		m2 := newTooManyWorld(t, over(shadowMaxDay))
		m2.fillDay("plain.example.com", inDay(shadowMaxDay)...)
		assert.NotNil(t, m2.begin(), "exactly that many is not more")
	})

	t.Run("a domain with no limit has no number to look at", func(t *testing.T) {
		m := newTooManyWorld(t, func(w *tableWorld) {
			w.sent("free.example.com", domain.DestinationGroupOther, 3*shadowMaxDay, false, time.Minute)
		})
		assert.NotNil(t, m.begin(), "free.example.com has no record: a day of any size is nothing to compare")
	})

	t.Run("a round that could not read its limits has none to judge by", func(t *testing.T) {
		m := newTooManyWorld(t, over(shadowMaxDay+1))
		m.reads.capsOK = false
		assert.NotNil(t, m.begin())
	})
}

// The silent alert says the comparison is on, emails left in a full hour and none was asked about. An hour in which the comparison did not run is not
// one: the emails that left while it did not run are not counted as sent, and the alert has nothing to say.
func TestShadowTooMany_NoSilentAlertForHoursItDidNotRun(t *testing.T) {
	m := newTooManyWorld(t, func(w *tableWorld) {
		w.setRecord("plain.example.com", func(r *domain.SenderDomain) { r.DailyCap = shadowMaxDay + 1 })
	})
	clock := time.Date(2026, 12, 14, 3, 10, 0, 0, time.UTC)
	m.worker.now = func() time.Time { return clock }
	space := m.worker.shadow.newSpace(clock.Add(-time.Hour))
	m.worker.shadow.mu.Lock()
	m.worker.shadow.spaces[tableWorkspace] = space
	m.worker.shadow.mu.Unlock()

	for hour := 0; hour < 4; hour++ {
		clock = clock.Add(time.Hour)
		assert.Nil(t, m.begin())
		for i := 0; i < 20; i++ {
			m.worker.shadow.sentOK(tableWorkspace) // emails leave, and the comparison does not run
		}
		m.worker.shadow.write(context.Background(), context.Background(), space, tableWorkspace, clock)
	}
	assert.Empty(t, m.log.events("send_decision_silent"), "the comparison was not running: no hour of it is silent")
	space.mu.Lock()
	assert.Empty(t, space.sent)
	space.mu.Unlock()
}

// fillDay puts places into a sender domain's day bucket of the live throttle, each as many ago as given (oldest first), without any read that would trim them.
func (m *tooManyWorld) fillDay(name string, ago ...time.Duration) {
	throttle := m.worker.destThrottle
	now := throttle.now()
	bucket := &destBucket{}
	for i, d := range ago {
		bucket.slots = append(bucket.slots, destSlot{seq: uint64(i + 1), at: now.Add(-d), sent: true})
	}
	throttle.mu.Lock()
	throttle.buckets[destBucketID{tableWorkspace, senderDomainBucketPrefix + name}] = bucket
	throttle.mu.Unlock()
}

// The gate counts the places within the last 24 hours, and not the length of the slice: places that have gone out of the day and that no read has trimmed
// yet are still in it.
func TestShadowTooMany_OnlyThePlacesOfTheLast24HoursCount(t *testing.T) {
	over := func(w *tableWorld) {
		w.setRecord("plain.example.com", func(r *domain.SenderDomain) { r.DailyCap = shadowMaxDay })
	}
	var ago []time.Duration
	for i := 0; i < shadowMaxDay+500; i++ { // 2,500 places from 25 to 26 hours ago, which no read has trimmed
		ago = append(ago, 26*time.Hour-time.Duration(i)*time.Second)
	}
	for i := 0; i < 100; i++ {
		ago = append(ago, time.Duration(100-i)*time.Minute)
	}
	m := newTooManyWorld(t, over)
	m.fillDay("plain.example.com", ago...)
	require.Greater(t, len(m.worker.destThrottle.buckets[destBucketID{tableWorkspace, senderDomainBucketPrefix + "plain.example.com"}].slots), shadowMaxDay)
	assert.Equal(t, 100, m.worker.destThrottle.dayPlaces(tableWorkspace, "plain.example.com"), "the places of the last 24 hours")
	assert.NotNil(t, m.begin(), "it runs: the day holds 100 places, not 2,600")
	assert.Zero(t, m.worker.ShadowCounts(tableWorkspace)[domain.SendDiffNotRunTooMany])

	// And the day that does hold that many in the 24 hours stops it, with the expired ones beside them.
	var full []time.Duration
	full = append(full, ago[:shadowMaxDay+500]...)
	for i := 0; i < shadowMaxDay+1; i++ {
		full = append(full, time.Duration(shadowMaxDay+1-i)*time.Second)
	}
	m2 := newTooManyWorld(t, over)
	m2.fillDay("plain.example.com", full...)
	assert.Equal(t, shadowMaxDay+1, m2.worker.destThrottle.dayPlaces(tableWorkspace, "plain.example.com"))
	assert.Nil(t, m2.begin())
}

// When the limits cannot be read the gate keeps the state it had: no resume without a successful read, no stop on a failed one, and a line in the log only
// when the state changes.
func TestShadowTooMany_WhenTheLimitsCannotBeReadTheGateKeepsItsState(t *testing.T) {
	m := newTooManyWorld(t, func(w *tableWorld) {
		w.setRecord("plain.example.com", func(r *domain.SenderDomain) { r.DailyCap = shadowMaxDay + 1 })
	})
	over := m.reads.caps["plain.example.com"]
	require.Greater(t, over, shadowMaxDay)
	readable := func(ok bool, limit int) {
		m.reads.capsOK = ok
		if ok {
			m.reads.caps["plain.example.com"] = limit
		}
	}

	// A comparison that runs, and a read that fails: it goes on running, with no line.
	readable(true, shadowMaxDay)
	require.NotNil(t, m.begin())
	readable(false, 0)
	require.NotNil(t, m.begin(), "no stop on a failed read")
	assert.Empty(t, m.log.events("send_decision_not_run"))

	// Stopped, then alternating errors and successes that all say "too large": one stop line, and it stays stopped through every error.
	for round := 0; round < 4; round++ {
		readable(true, over)
		assert.Nil(t, m.begin())
		readable(false, 0)
		assert.Nil(t, m.begin(), "no resume without a successful read")
		assert.False(t, m.worker.shadow.Enabled(tableWorkspace))
	}
	assert.Equal(t, []string{"warn"}, m.log.events("send_decision_not_run"), "one stop line")
	assert.Empty(t, m.log.events("send_decision_not_run_back"), "and no resume line while the reads fail or say it is too large")
	assert.Equal(t, int64(8), m.worker.ShadowCounts(tableWorkspace)[domain.SendDiffNotRunTooMany], "one counted row for each round it did not run, the failed reads included")

	// A successful read that says it is small again is the one that resumes, once, and the errors after it keep it running.
	readable(true, shadowMaxDay)
	require.NotNil(t, m.begin())
	readable(false, 0)
	require.NotNil(t, m.begin())
	assert.Equal(t, []string{"info"}, m.log.events("send_decision_not_run_back"))
	assert.Equal(t, []string{"warn"}, m.log.events("send_decision_not_run"))
}

// A read of the limits that failed is never a fresh one, even when the worker stands the last good read in for it: the gate resumes only on a read that
// succeeded. Through the real path: DailyCaps fails, senderDomainCaps answers the cached limits (ok), and the places of the bucket have aged out meanwhile.
func TestShadowTooMany_ALimitsReadThatFailedStandingInDoesNotResumeIt(t *testing.T) {
	m := newTooManyWorld(t, func(w *tableWorld) {
		w.setRecord("plain.example.com", func(r *domain.SenderDomain) { r.DailyCap = shadowMaxDay })
	})
	// 2,001 places that left 23 hours and 58 minutes ago: in the day, and over what the comparison copies.
	ago := make([]time.Duration, shadowMaxDay+1)
	for i := range ago {
		ago[i] = 23*time.Hour + 58*time.Minute - time.Duration(i)*time.Millisecond
	}
	m.fillDay("plain.example.com", ago...)
	require.Nil(t, m.begin(), "its day holds too many places")
	require.Equal(t, shadowMaxDay+1, m.worker.destThrottle.dayPlaces(tableWorkspace, "plain.example.com"))

	// Five minutes later the places have left the day, and the read of the limits fails: the worker stands in the limits of the last good read.
	m.world.now = m.world.now.Add(5 * time.Minute)
	m.world.failCaps = true
	m.reads.caps, m.reads.capsOK, m.reads.capsFresh = m.worker.senderDomainCaps(m.world.workspace)
	require.True(t, m.reads.capsOK, "the last good read stands in")
	require.False(t, m.reads.capsFresh, "and it is not a read of today's limits")
	require.Zero(t, m.worker.destThrottle.dayPlaces(tableWorkspace, "plain.example.com"), "the places have aged out of the day")
	for round := 0; round < 3; round++ {
		assert.Nil(t, m.begin(), "no resume on a read that failed")
	}
	assert.False(t, m.worker.shadow.Enabled(tableWorkspace))
	assert.Empty(t, m.log.events("send_decision_not_run_back"))

	// The read succeeds: it runs again, once.
	m.world.failCaps = false
	m.reads.caps, m.reads.capsOK, m.reads.capsFresh = m.worker.senderDomainCaps(m.world.workspace)
	require.True(t, m.reads.capsFresh)
	require.NotNil(t, m.begin())
	assert.Equal(t, []string{"info"}, m.log.events("send_decision_not_run_back"))
}

// A stop clears the lanes of the rounds before it, so that a comparison that runs again waits for lanes of its own; and what still holds the round of before
// the stop (a step, a pool's question) takes no copy of the live buckets from it.
func TestShadowTooMany_AStopClearsTheLanesAndHaltsTheRoundThatWasCaptured(t *testing.T) {
	m := newTooManyWorld(t, nil)
	integration := m.world.integration
	round := m.begin()
	require.NotNil(t, round)
	lane := round.lane(integration)
	lane.pass([]*domain.EmailQueueEntry{capsRow("who@example.net", "plain.example.com")})
	lane.publish()
	space := m.worker.shadow.spaceOf(tableWorkspace)
	space.mu.Lock()
	require.Len(t, space.lanes, 1)
	space.mu.Unlock()
	require.Positive(t, m.copies)

	// The limits say too large: the stop clears the lanes.
	m.reads.caps["plain.example.com"] = shadowMaxDay + 1
	require.Nil(t, m.begin())
	space.mu.Lock()
	assert.Empty(t, space.lanes, "the lanes of the round before the stop are gone")
	space.mu.Unlock()

	// What captured the round before the stop takes no copy after it.
	copies := m.copies
	assert.Nil(t, round.startFacts(), "a step that captured the round")
	assert.Nil(t, round.forPool(), "a pool's question that captured it")
	late := round.lane(integration)
	late.pass([]*domain.EmailQueueEntry{capsRow("late@example.net", "plain.example.com")})
	late.publish()
	assert.Nil(t, late.facts, "and a lane of it")
	assert.Equal(t, copies, m.copies, "no copy of the live buckets was made")
	space.mu.Lock()
	assert.Empty(t, space.lanes, "and its lane is not published after the stop")
	space.mu.Unlock()

	// It runs again: the minute's step finds no lane of the round before the stop, and says so.
	m.reads.caps["plain.example.com"] = shadowMaxDay
	require.NotNil(t, m.begin())
	store := m.worker.shadow.store.(*memoryStore)
	group := domain.WaitingGroup{IntegrationID: tableIntegration, SenderDomain: "plain.example.com", Group: domain.DestinationGroupOther,
		SourceType: domain.EmailQueueSourceBroadcast, SourceID: "friday", Count: 3, ExampleEntryID: "e-1"}
	m.worker.shadow.compareGroups(space, tableWorkspace, []domain.WaitingGroup{group}, m.worker.clock())
	m.worker.ShadowFlushNow(tableWorkspace)
	assert.Zero(t, store.askedAt(domain.SendMomentGroups), "no group was compared with an answer of before the stop")
	assert.Equal(t, []string{"3 no_fresh_round_of_its_integration -> - x1"}, store.named(domain.SendDiffNotCompared))
}

// A halted round makes no copy wherever its handle is held, and not only the space's current round: a pool's question that holds round A across the
// publishing of round B, and the stop after it, takes no copy from A.
func TestShadowTooMany_APoolHoldingAnOlderRoundTakesNoCopyAfterAStop(t *testing.T) {
	m := newTooManyWorld(t, nil)
	require.NotNil(t, m.begin(), "round A is the space's round")
	m.worker.shadow.hooks.Store(&shadowHooks{poolHolds: func() {
		require.NotNil(t, m.begin(), "round B is published while the question holds A")
		m.reads.caps["plain.example.com"] = shadowMaxDay + 1
		require.Nil(t, m.begin(), "and the comparison stops")
	}})
	m.worker.shadow.PoolSenderAsked(tableWorkspace, domain.PoolSenderAsk{Pool: domain.SendPoolFlow, IntegrationID: tableIntegration, SenderDomain: "plain.example.com", Free: true})
	assert.Zero(t, m.copies, "the question held round A, which the stop halted with B")
	assert.Zero(t, m.worker.ShadowCounts(tableWorkspace)["asked:"+strconv.Itoa(domain.SendMomentPool)], "and nothing was asked")
}

// A copy is told to stop inside the live throttle's mutex: a stop that comes after the caller looked, and before the copy began, makes no copy.
func TestViewWhere_StopIsAskedWithTheMutexHeldAndMakesNoCopy(t *testing.T) {
	throttle := NewDestinationThrottle()
	copies := 0
	throttle.copyHeld = func(time.Duration) { copies++ }
	var heldWhenAsked bool
	stop := func() bool {
		if throttle.mu.TryLock() {
			throttle.mu.Unlock()
		} else {
			heldWhenAsked = true
		}
		return true
	}
	view := throttle.viewWhere("ws-1", []string{"intg-1"}, &copyFilter{stop: stop})
	assert.Nil(t, view)
	assert.True(t, heldWhenAsked, "the stop is asked once the mutex of the live throttle is held")
	assert.Zero(t, copies)
	assert.NotNil(t, throttle.viewWhere("ws-1", []string{"intg-1"}, &copyFilter{stop: func() bool { return false }}))
	assert.Equal(t, 1, copies, "and a copy that is not stopped is made")
}
