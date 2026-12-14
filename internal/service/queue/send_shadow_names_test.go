package queue

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// A known name is given only when its proof is in the facts and nothing else is in the answer: a name that could cover a difference nobody has
// explained is worth nothing. The tests here each make one answer in which the name's own reason is true and something unrelated stands beside it
// or outside its bound, and ask for unexplained.

// sentAt adds sends of the sender domain at the moments given, to the group the world's others are in.
func (w *tableWorld) sentAt(name string, at ...time.Time) {
	sends := w.sends[name]
	if sends.ByGroup == nil {
		sends.ByGroup = map[domain.DestinationGroup][]time.Time{}
	}
	sends.ByGroup[domain.DestinationGroupOther] = append(sends.ByGroup[domain.DestinationGroupOther], at...)
	w.sends[name] = sends
}

// dayOf makes the day of the sender domain 480, with n sends in it from the hours before, and the sends given at the moments given.
func dayOf(t *testing.T, older int, at ...time.Time) *tableWorld {
	t.Helper()
	world := newTableWorld(t)
	world.setRecord("plain.example.com", func(r *domain.SenderDomain) { r.DailyCap = 480 })
	if older > 0 {
		world.sent("plain.example.com", domain.DestinationGroupOther, older, false, time.Hour)
	}
	world.sentAt("plain.example.com", at...)
	return world
}

// The flow's pool keeps its count of the day for half a minute. Its count differs from the limit's own by what happened in that time, and
// by no more: lower by the places booked in it, higher by the sends that left the 24 hours in it.
func TestShadowClassify_Pool_CountOlderHasADirectionAndABound(t *testing.T) {
	const limit = 480
	free := func(counted int) func(a *domain.PoolSenderAsk) {
		return func(a *domain.PoolSenderAsk) { a.Counted, a.CountKnown = counted, true }
	}
	spent := func(counted int) func(a *domain.PoolSenderAsk) {
		return func(a *domain.PoolSenderAsk) {
			a.Free, a.OldCode, a.Counted, a.CountKnown = false, domain.SendCodeDomainDaySpent, counted, true
		}
	}
	now := tableDay
	recent := func(seconds ...int) []time.Time {
		var at []time.Time
		for _, s := range seconds {
			at = append(at, now.Add(-time.Duration(s)*time.Second))
		}
		return at
	}
	gone := func(seconds ...int) []time.Time { // sends that left the 24 hours that many seconds ago
		var at []time.Time
		for _, s := range seconds {
			at = append(at, now.Add(-domain.SenderDomainCapWindow-time.Duration(s)*time.Second))
		}
		return at
	}

	t.Run("lower: the pool counts 400 where the limit counts 480 of 480 and nothing was booked in the last half minute", func(t *testing.T) {
		name, words := poolAsked(t, dayOf(t, limit), free(400))
		assert.Equal(t, domain.SendDiffUnexplained, name)
		assert.Equal(t, "flow:free -> domain_day_spent", words)
	})
	t.Run("lower: 478 against 480 with two sends in the last 20 seconds", func(t *testing.T) {
		name, _ := poolAsked(t, dayOf(t, limit-2, recent(5, 20)...), free(478))
		assert.Equal(t, domain.SendDiffPoolCountOlder, name)
	})
	t.Run("lower: the same with one send in the last 20 seconds", func(t *testing.T) {
		name, _ := poolAsked(t, dayOf(t, limit-1, recent(20)...), free(478))
		assert.Equal(t, domain.SendDiffUnexplained, name, "two short, and one place booked: the count's age explains one")
	})
	t.Run("lower: sends of the half minute before that are not the half minute", func(t *testing.T) {
		name, _ := poolAsked(t, dayOf(t, limit-2, recent(45, 50)...), free(478))
		assert.Equal(t, domain.SendDiffUnexplained, name)
	})
	t.Run("lower: sends that left the 24 hours do not explain a count that is too low", func(t *testing.T) {
		name, _ := poolAsked(t, dayOf(t, limit-1, append(gone(5, 20), recent(25)...)...), free(478))
		assert.Equal(t, domain.SendDiffUnexplained, name, "one booked place in the half minute, two short")
	})

	t.Run("higher: the pool counts 480 where the limit counts 400 and nothing left the 24 hours in the last half minute", func(t *testing.T) {
		name, words := poolAsked(t, dayOf(t, 400), spent(limit))
		assert.Equal(t, domain.SendDiffUnexplained, name)
		assert.Equal(t, "flow:domain_day_spent -> may_go", words)
	})
	t.Run("higher: 480 against 478 with two sends that left the 24 hours in the last 20 seconds", func(t *testing.T) {
		name, _ := poolAsked(t, dayOf(t, limit-2, gone(10, 20)...), spent(limit))
		assert.Equal(t, domain.SendDiffPoolCountOlder, name)
	})
	t.Run("higher: the same with one send that left", func(t *testing.T) {
		name, _ := poolAsked(t, dayOf(t, limit-2, gone(20)...), spent(limit))
		assert.Equal(t, domain.SendDiffUnexplained, name)
	})
	t.Run("higher: sends booked in the last half minute do not explain a count that is too high", func(t *testing.T) {
		name, _ := poolAsked(t, dayOf(t, limit-6, recent(5, 6, 7, 8)...), spent(limit))
		assert.Equal(t, domain.SendDiffUnexplained, name)
	})
	t.Run("higher: sends that left the 24 hours longer ago than half a minute are not in the bound", func(t *testing.T) {
		name, _ := poolAsked(t, dayOf(t, limit-2, gone(40, 50)...), spent(limit))
		assert.Equal(t, domain.SendDiffUnexplained, name)
	})

	t.Run("the two counts on one side of the limit are no difference of the clock", func(t *testing.T) {
		name, _ := poolAsked(t, dayOf(t, limit-10, recent(5, 6)...), free(limit-12))
		assert.Empty(t, name, "both below the limit: the answers agree")
	})

	// The copy the pool's question reads was made twenty seconds before the question. Two places were booked 25 seconds before the copy: inside the half
	// minute of the pool's count and the age of the copy together, counted back from the question, and not inside the half minute alone.
	t.Run("the age of the copy is added to the half minute", func(t *testing.T) {
		name, _ := poolAskedLater(t, dayOf(t, limit-2, recent(25, 26)...), 20*time.Second, free(478))
		assert.Equal(t, domain.SendDiffPoolCountOlder, name)
		name, _ = poolAskedLater(t, dayOf(t, limit-2, recent(45, 46)...), 20*time.Second, free(478))
		assert.Equal(t, domain.SendDiffUnexplained, name, "booked longer ago than the half minute and the copy's age")
	})
}

// poolAskedLater is poolAsked with the question put the wait given after the copy of the round's buckets was made.
func poolAskedLater(t *testing.T, world *tableWorld, wait time.Duration, mutate func(a *domain.PoolSenderAsk)) (string, string) {
	t.Helper()
	worker, reads := world.reads()
	store := newMemoryStore()
	worker.SetSendDecisionStore(store)
	world.workspace.Settings.SendingRules.DecisionShadow = domain.DecisionShadowOn
	round := worker.shadowBeginRound(world.workspace, reads)
	require.NotNil(t, round)
	round.startFacts()
	world.now = world.now.Add(wait)
	a := domain.PoolSenderAsk{Pool: domain.SendPoolFlow, IntegrationID: tableIntegration, SenderDomain: "plain.example.com", Free: true,
		Checked: []domain.SendCode{domain.SendCodeIntegrationOff, domain.SendCodeDomainHeld, domain.SendCodeDomainDaySpent}, RecordsRead: true, CountsRead: true}
	mutate(&a)
	worker.shadow.PoolSenderAsked(tableWorkspace, a)
	worker.ShadowFlushNow(tableWorkspace)
	rows := store.rows()
	require.LessOrEqual(t, len(rows), 1)
	if len(rows) == 0 {
		return "", ""
	}
	return rows[0].Name, rows[0].OldCode + " -> " + rows[0].NewCode
}
