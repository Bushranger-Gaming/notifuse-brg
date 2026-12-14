package queue

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// "A place comes free inside the round's window" (two_seconds) needs a proof: a limit of the chain that is reached, and an oldest counting send that leaves
// it inside the window. A place that is only planned ahead by another lane of the round is a plan and proves nothing.

// dayChainOf is the chain of one sender domain's day, as the lane's facts ask it.
func dayChainOf(name string, limit int) []bucketRef {
	return []bucketRef{{key: senderDomainBucketPrefix + name, spec: bucketSpec{limit: limit, window: domain.SenderDomainCapWindow}}}
}

// dayWorld is a throttle with a sender domain's day started from sends made earlier, and the places other lanes have planned ahead of the clock,
// on a clock that stands still. The copy is the one the facts are made from.
type dayWorld struct {
	throttle *DestinationThrottle
	now      time.Time
}

func newDayWorld(t *testing.T, name string, sentAgo []time.Duration, plannedAhead []time.Duration) *dayWorld {
	t.Helper()
	w := &dayWorld{throttle: NewDestinationThrottle(), now: time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)}
	w.throttle.now = func() time.Time { return w.now }
	w.throttle.jitter = func() float64 { return 0 }
	var sends []time.Time
	for _, ago := range sentAgo {
		sends = append(sends, w.now.Add(-ago))
	}
	w.throttle.SeedDomain("ws-1", name, sends)
	// The places of the round's other lanes: taken in the bucket and moved ahead, not handed to the provider.
	w.throttle.mu.Lock()
	bucket := w.throttle.buckets[destBucketID{"ws-1", senderDomainBucketPrefix + name}]
	if bucket == nil {
		bucket = &destBucket{}
		w.throttle.buckets[destBucketID{"ws-1", senderDomainBucketPrefix + name}] = bucket
	}
	for _, ahead := range plannedAhead {
		w.throttle.seq++
		bucket.slots = append(bucket.slots, destSlot{seq: w.throttle.seq, at: w.now.Add(ahead)})
	}
	w.throttle.mu.Unlock()
	return w
}

// block is what the facts say of the domain's day from a copy of the buckets.
func (w *dayWorld) block(name string, limit int) domain.Block {
	view := w.throttle.viewOf("ws-1", []string{"intg-1"})
	return view.blockOf("ws-1", "ws-1", dayChainOf(name, limit), w.now.Add(2*time.Second))
}

func TestBlockOf_FreeInWindowIsProvedByALimitAndNotByAPlan(t *testing.T) {
	const limit = 480
	// n sends of the last 24 hours, the oldest of them leaving the day after oldestLeavesIn, the others a second apart behind it.
	spread := func(n int, oldestLeavesIn time.Duration) []time.Duration {
		ago := make([]time.Duration, n)
		for i := range ago {
			ago[i] = domain.SenderDomainCapWindow - oldestLeavesIn - time.Duration(i)*time.Second
		}
		return ago
	}

	t.Run("three lanes of one sender domain have planned places ahead, 3 of 480 sent: no limit is reached, nothing comes free", func(t *testing.T) {
		w := newDayWorld(t, "plain.example.com", []time.Duration{time.Hour, 2 * time.Hour, 3 * time.Hour}, []time.Duration{time.Second, time.Second, 1500 * time.Millisecond})
		block := w.block("plain.example.com", limit)
		assert.False(t, block.Full)
		assert.False(t, block.FreeInWindow, "a place planned a second ahead is a plan, not a limit that lets go")
	})
	t.Run("a full day whose oldest counting send leaves in 1 second", func(t *testing.T) {
		w := newDayWorld(t, "plain.example.com", spread(limit, time.Second), nil)
		block := w.block("plain.example.com", limit)
		assert.False(t, block.Full, "a place is free inside the round's two seconds")
		assert.True(t, block.FreeInWindow)
	})
	t.Run("the same with places of other lanes planned ahead: they hold places of the day too", func(t *testing.T) {
		w := newDayWorld(t, "plain.example.com", spread(limit-2, time.Second), []time.Duration{500 * time.Millisecond, time.Second})
		block := w.block("plain.example.com", limit)
		assert.False(t, block.Full)
		assert.True(t, block.FreeInWindow)
	})
	t.Run("a full day whose oldest counting send leaves in 3 seconds is full", func(t *testing.T) {
		w := newDayWorld(t, "plain.example.com", spread(limit, 3*time.Second), nil)
		block := w.block("plain.example.com", limit)
		assert.True(t, block.Full)
		assert.False(t, block.FreeInWindow)
		require.NotNil(t, block.Until)
		assert.Equal(t, w.now.Add(3*time.Second), *block.Until)
	})
	t.Run("a day one place short of its limit has no place that waits for a send to leave", func(t *testing.T) {
		w := newDayWorld(t, "plain.example.com", spread(limit-1, time.Second), nil)
		block := w.block("plain.example.com", limit)
		assert.False(t, block.Full)
		assert.False(t, block.FreeInWindow)
	})
	t.Run("sends older than the day are not counted from the front: the limit's own send is the one asked about", func(t *testing.T) {
		// Five sends that left the day a minute ago are still in the bucket (a bucket is trimmed when it is read); the 480 that count are after them.
		ago := append([]time.Duration{26 * time.Hour, 25 * time.Hour, 25 * time.Hour, 25 * time.Hour, 25 * time.Hour}, spread(limit, time.Second)...)
		w := newDayWorld(t, "plain.example.com", ago, nil)
		throttle := w.throttle
		throttle.mu.Lock()
		before := len(throttle.buckets[destBucketID{"ws-1", senderDomainBucketPrefix + "plain.example.com"}].slots)
		in := throttle.holdsLimitUntilLocked(destBucketID{"ws-1", senderDomainBucketPrefix + "plain.example.com"}, dayChainOf("plain.example.com", limit)[0].spec, w.now, w.now.Add(2*time.Second))
		after := len(throttle.buckets[destBucketID{"ws-1", senderDomainBucketPrefix + "plain.example.com"}].slots)
		throttle.mu.Unlock()
		assert.True(t, in)
		assert.Equal(t, before, after, "the helper reads and trims nothing")
		assert.True(t, w.block("plain.example.com", limit).FreeInWindow)
	})
	t.Run("a limit of none is never free", func(t *testing.T) {
		w := newDayWorld(t, "plain.example.com", spread(3, time.Second), nil)
		block := w.block("plain.example.com", 0)
		assert.True(t, block.Full)
		assert.False(t, block.FreeInWindow)
	})
}

// The comparison names a difference two_seconds only with that proof: a day that is not full while another lane's place is planned a second ahead is
// unexplained, a full day that lets its oldest send go inside the window is two_seconds. Through the put-back and through the flow's pool.
func TestShadowClassify_TwoSeconds_NeedsAProof(t *testing.T) {
	const limit = 480
	// plain's day is 480. Three lanes (Gmail, Apple, the rest) of the one sender domain: two of them have taken a place a second ahead.
	planned := func(world *tableWorld) {
		world.setRecord("plain.example.com", func(r *domain.SenderDomain) { r.DailyCap = limit })
		world.fills = append(world.fills, planAhead(world.t, "plain.example.com", domain.DestinationGroupGmail, time.Second),
			planAhead(world.t, "plain.example.com", domain.DestinationGroupApple, time.Second))
	}
	full := func(leavesIn time.Duration) func(world *tableWorld) {
		return func(world *tableWorld) {
			world.setRecord("plain.example.com", func(r *domain.SenderDomain) { r.DailyCap = limit })
			sends := domain.DomainSends{ByGroup: map[domain.DestinationGroup][]time.Time{}}
			for i := 0; i < limit; i++ {
				sends.ByGroup[domain.DestinationGroupOther] = append(sends.ByGroup[domain.DestinationGroupOther],
					world.now.Add(-domain.SenderDomainCapWindow+leavesIn+time.Duration(i)*time.Second))
			}
			world.sends["plain.example.com"] = sends
		}
	}

	t.Run("put back: a day that is not full, with places planned ahead, is unexplained", func(t *testing.T) {
		world := newTableWorld(t)
		world.sent("plain.example.com", domain.DestinationGroupOther, 3, false, time.Hour)
		planned(world)
		p := newPutBackWorld(t, world)
		require.False(t, p.facts.Domains.Value["plain.example.com"].Day.Value.FreeInWindow)
		name, differs := p.classify("plain.example.com", shadowCampaign, domain.SendCodeDomainDaySpent, p.world.now)
		assert.True(t, differs)
		assert.Equal(t, domain.SendDiffUnexplained, name)
	})
	t.Run("put back: a full day that lets its oldest send go in a second is two_seconds", func(t *testing.T) {
		world := newTableWorld(t)
		full(time.Second)(world)
		p := newPutBackWorld(t, world)
		name, differs := p.classify("plain.example.com", shadowCampaign, domain.SendCodeDomainDaySpent, p.world.now)
		assert.True(t, differs)
		assert.Equal(t, domain.SendDiffTwoSeconds, name)
	})
	t.Run("put back: in 3 seconds it is full, and the two answers agree", func(t *testing.T) {
		world := newTableWorld(t)
		full(3 * time.Second)(world)
		p := newPutBackWorld(t, world)
		_, differs := p.classify("plain.example.com", shadowCampaign, domain.SendCodeDomainDaySpent, p.world.now)
		assert.False(t, differs)
	})

	pool := func(world *tableWorld) (string, string) {
		return poolAsked(t, world, func(a *domain.PoolSenderAsk) { a.Free, a.OldCode = false, domain.SendCodeDomainDaySpent })
	}
	t.Run("flow pool: a day that is not full, with places planned ahead, is unexplained", func(t *testing.T) {
		world := newTableWorld(t)
		world.sent("plain.example.com", domain.DestinationGroupOther, 3, false, time.Hour)
		planned(world)
		name, words := pool(world)
		assert.Equal(t, domain.SendDiffUnexplained, name)
		assert.Equal(t, "flow:domain_day_spent -> may_go", words)
	})
	t.Run("flow pool: a full day that lets its oldest send go in a second is two_seconds", func(t *testing.T) {
		world := newTableWorld(t)
		full(time.Second)(world)
		name, _ := pool(world)
		assert.Equal(t, domain.SendDiffTwoSeconds, name)
	})
}

// planAhead takes a place of the sender domain's day for a lane of the round (the group's) a stretch ahead of the clock and hands nothing to the
// provider: what a lane that has reserved and is waiting for its turn holds.
func planAhead(t *testing.T, name string, group domain.DestinationGroup, ahead time.Duration) func(w *EmailQueueWorker, policy *destinationPolicy) {
	return func(w *EmailQueueWorker, policy *destinationPolicy) {
		now := w.destThrottle.now()
		slot, ok := w.destThrottle.ReserveFor(tableWorkspace+"/"+tableIntegration, tableWorkspace, policy, group, name, false, now.Add(time.Hour))
		require.True(t, ok)
		w.destThrottle.NotBefore(slot, now.Add(ahead))
	}
}

// poolAsked is one question of the flow's pool, asked of a round of the world, and what the comparison made of it: the name and the two answers.
func poolAsked(t *testing.T, world *tableWorld, mutate func(a *domain.PoolSenderAsk)) (string, string) {
	t.Helper()
	worker, reads := world.reads()
	store := newMemoryStore()
	worker.SetSendDecisionStore(store)
	world.workspace.Settings.SendingRules.DecisionShadow = domain.DecisionShadowOn
	require.NotNil(t, worker.shadowBeginRound(world.workspace, reads))
	require.True(t, worker.shadow.Enabled(tableWorkspace))
	checks := []domain.SendCode{domain.SendCodeIntegrationOff, domain.SendCodeDomainHeld, domain.SendCodeDomainDaySpent}
	a := domain.PoolSenderAsk{Pool: domain.SendPoolFlow, IntegrationID: tableIntegration, SenderDomain: "plain.example.com", Free: true, Checked: checks, RecordsRead: true, CountsRead: true,
		Limit: world.limitOf("plain.example.com"), LimitKnown: true}
	mutate(&a)
	worker.shadow.PoolSenderAsked(tableWorkspace, a)
	worker.ShadowFlushNow(tableWorkspace)
	rows := store.rows()
	require.LessOrEqual(t, len(rows), 1)
	require.Equal(t, int64(1), store.askedAt(domain.SendMomentPool))
	if len(rows) == 0 {
		return "", ""
	}
	return rows[0].Name, rows[0].OldCode + " -> " + rows[0].NewCode
}
