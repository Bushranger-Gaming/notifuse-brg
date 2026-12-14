package queue

import (
	"context"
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
		m := newTooManyWorld(t, func(w *tableWorld) {
			over(shadowMaxDay)(w)
			w.sent("plain.example.com", domain.DestinationGroupOther, shadowMaxDay+1, false, time.Minute)
		})
		assert.Nil(t, m.begin())
		assert.Equal(t, int64(1), m.worker.ShadowCounts(tableWorkspace)[domain.SendDiffNotRunTooMany])
		m2 := newTooManyWorld(t, func(w *tableWorld) {
			over(shadowMaxDay)(w)
			w.sent("plain.example.com", domain.DestinationGroupOther, shadowMaxDay, false, time.Minute)
		})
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
