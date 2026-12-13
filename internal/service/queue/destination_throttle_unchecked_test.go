package queue

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// The unchecked share's class on the throttle: its day and its window per sender domain, counted
// once across integrations, for every domain.

func uncheckedPolicy(t *testing.T, now time.Time, caps map[string]int, pct map[string]int) *destinationPolicy {
	t.Helper()
	policy := destinationPolicyFor(&domain.EmailProvider{}, 60, caps, now)
	if policy == nil {
		policy = emptyDestinationPolicy()
	}
	for name, one := range pct {
		policy.uncheckedShare(name, one, false)
	}
	return policy
}

func TestUncheckedRefs(t *testing.T) {
	now := newFakeClock().Now()

	t.Run("a capped domain that is not warming has a day only: floor(5% of the cap), at least one", func(t *testing.T) {
		policy := uncheckedPolicy(t, now, map[string]int{"a.example.com": 480, "tiny.example.com": 10}, map[string]int{"a.example.com": 5, "tiny.example.com": 5})
		refs := policy.uncheckedRefs("a.example.com")
		require.Len(t, refs, 1)
		assert.Equal(t, classDayKey("a.example.com", domain.ShareClassUncheckedFirst), refs[0].key)
		assert.Equal(t, 24, refs[0].spec.limit)
		assert.Equal(t, domain.SenderDomainCapWindow, refs[0].spec.window)
		assert.Equal(t, 1, policy.uncheckedRefs("tiny.example.com")[0].spec.limit, "5% of 10 is under one: one")
	})
	t.Run("a warming domain has a window too: ceil(5% of its window limit)", func(t *testing.T) {
		policy := uncheckedPolicy(t, now, map[string]int{"w.example.com": 480}, map[string]int{"w.example.com": 5})
		policy.warm("w.example.com", 480, 96)
		refs := policy.uncheckedRefs("w.example.com")
		require.Len(t, refs, 2)
		assert.Equal(t, classWindowKey("w.example.com", domain.ShareClassUncheckedFirst), refs[0].key)
		assert.Equal(t, 1, refs[0].spec.limit, "ceil(5% of 5)")
		assert.Equal(t, domain.SenderWarmupWindow, refs[0].spec.window)
		assert.Equal(t, 24, refs[1].spec.limit)
	})
	t.Run("0 is nothing at all, 100 only counts", func(t *testing.T) {
		policy := uncheckedPolicy(t, now, map[string]int{"z.example.com": 480, "h.example.com": 480}, map[string]int{"z.example.com": 0, "h.example.com": 100})
		assert.Equal(t, 0, policy.uncheckedRefs("z.example.com")[0].spec.limit)
		assert.Equal(t, unlimitedBucket, policy.uncheckedRefs("h.example.com")[0].spec.limit)
	})
	t.Run("a domain with no cap has a day that follows what it sent", func(t *testing.T) {
		policy := uncheckedPolicy(t, now, nil, map[string]int{"free.example.com": 5})
		refs := policy.uncheckedRefs("free.example.com")
		require.Len(t, refs, 1)
		require.NotNil(t, refs[0].share)
		assert.Equal(t, 5.0, refs[0].share.pct)
		_, counted := policy.counted["free.example.com"]
		assert.True(t, counted, "every send of such a domain is counted in its own day")
	})
	t.Run("a domain the policy does not know takes no place", func(t *testing.T) {
		assert.Nil(t, uncheckedPolicy(t, now, nil, nil).uncheckedRefs("other.example.com"))
	})
	t.Run("a held domain's class takes no place", func(t *testing.T) {
		policy := uncheckedPolicy(t, now, map[string]int{"a.example.com": 480}, nil)
		policy.uncheckedShare("a.example.com", 5, true)
		assert.Equal(t, 0, policy.uncheckedRefs("a.example.com")[0].spec.limit)
	})
}

func TestDestinationThrottle_UncheckedClass(t *testing.T) {
	deadline := func(c *fakeClock) time.Time { return c.Now().Add(time.Second) }

	t.Run("only a marked send draws from the class: the day's share is spent and the others go on", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := uncheckedPolicy(t, clock.Now(), map[string]int{"a.example.com": 100}, map[string]int{"a.example.com": 5})
		for i := 0; i < 5; i++ {
			slot, ok := th.ReserveFor("intg", "ws", policy, domain.DestinationGroupOther, "a.example.com", true, deadline(clock))
			require.True(t, ok, "marked send %d", i)
			require.True(t, th.Handoff(t.Context(), slot))
		}
		_, ok := th.ReserveFor("intg", "ws", policy, domain.DestinationGroupOther, "a.example.com", true, deadline(clock))
		assert.False(t, ok, "floor(5% of 100) is five: the sixth marked send waits")
		groupFull, domainFull, classFull, uncheckedFull := th.RefusedByFor("intg", "ws", policy, domain.DestinationGroupOther, "a.example.com", true, deadline(clock))
		assert.True(t, uncheckedFull, "the class is what is full")
		assert.False(t, groupFull || domainFull || classFull, "nothing else")
		_, ok = th.ReserveFor("intg", "ws", policy, domain.DestinationGroupOther, "a.example.com", false, deadline(clock))
		assert.True(t, ok, "an unmarked send of the same domain goes")
		_, ok = th.ReserveFor("intg", "ws", policy, domain.DestinationGroupOther, "b.example.com", true, deadline(clock))
		assert.True(t, ok, "so does a marked send of another domain, which the policy does not know")
	})

	t.Run("the pair is blocked as a pair", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := uncheckedPolicy(t, clock.Now(), map[string]int{"a.example.com": 100, "b.example.com": 100}, map[string]int{"a.example.com": 5, "b.example.com": 5})
		assert.Empty(t, th.BlockedClassPairs("ws", policy, deadline(clock)))
		for i := 0; i < 5; i++ {
			slot, ok := th.ReserveFor("intg", "ws", policy, domain.DestinationGroupOther, "a.example.com", true, deadline(clock))
			require.True(t, ok)
			require.True(t, th.Handoff(t.Context(), slot))
		}
		assert.Equal(t, []domain.FullClassPair{{Domain: "a.example.com", Class: domain.ShareClassUncheckedFirst}},
			th.BlockedClassPairs("ws", policy, deadline(clock)), "that domain's unchecked class, and no other pair")
	})

	t.Run("it is counted once across integrations", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := uncheckedPolicy(t, clock.Now(), map[string]int{"a.example.com": 40}, map[string]int{"a.example.com": 5})
		for _, integration := range []string{"one", "two"} {
			slot, ok := th.ReserveFor(integration, "ws", policy, domain.DestinationGroupOther, "a.example.com", true, deadline(clock))
			require.True(t, ok)
			require.True(t, th.Handoff(t.Context(), slot))
		}
		_, ok := th.ReserveFor("one", "ws", policy, domain.DestinationGroupOther, "a.example.com", true, deadline(clock))
		assert.False(t, ok, "floor(5% of 40) is two: both integrations drew from the one day")
	})

	t.Run("a warming domain's window is ceil(5% of its pace), and a quarter of an hour later it is free again", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := uncheckedPolicy(t, clock.Now(), map[string]int{"w.example.com": 480}, map[string]int{"w.example.com": 5})
		policy.warm("w.example.com", 480, 96)
		slot, ok := th.ReserveFor("intg", "ws", policy, domain.DestinationGroupOther, "w.example.com", true, deadline(clock))
		require.True(t, ok)
		require.True(t, th.Handoff(t.Context(), slot))
		_, ok = th.ReserveFor("intg", "ws", policy, domain.DestinationGroupOther, "w.example.com", true, deadline(clock))
		assert.False(t, ok, "one in a quarter of an hour")
		clock.Advance(domain.SenderWarmupWindow + time.Second)
		_, ok = th.ReserveFor("intg", "ws", policy, domain.DestinationGroupOther, "w.example.com", true, deadline(clock))
		assert.True(t, ok)
	})

	t.Run("a domain with no cap: the day is what it sent, at least one send, and the share follows", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := uncheckedPolicy(t, clock.Now(), nil, map[string]int{"free.example.com": 5})
		send := func(unchecked bool) bool {
			slot, ok := th.ReserveFor("intg", "ws", policy, domain.DestinationGroupOther, "free.example.com", unchecked, deadline(clock))
			if ok {
				require.True(t, th.Handoff(t.Context(), slot))
			}
			return ok
		}
		assert.True(t, send(true), "nothing sent yet: at least one")
		assert.False(t, send(true), "5% of one send is under one: still one in all")
		for i := 0; i < 39; i++ {
			require.True(t, send(false))
		}
		assert.Equal(t, 40, th.DomainSentToday("ws", "free.example.com"), "every send of the domain is counted in its own day")
		assert.True(t, send(true), "floor(5% of 40) is two")
		assert.False(t, send(true))
	})

	t.Run("the place of a send that is no longer of the class is given back, the others kept", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := uncheckedPolicy(t, clock.Now(), map[string]int{"a.example.com": 20}, map[string]int{"a.example.com": 5})
		slot, ok := th.ReserveFor("intg", "ws", policy, domain.DestinationGroupOther, "a.example.com", true, deadline(clock))
		require.True(t, ok)
		_, ok = th.ReserveFor("intg", "ws", policy, domain.DestinationGroupOther, "a.example.com", true, deadline(clock))
		require.False(t, ok, "floor(5% of 20) is one, and the first send holds it")

		slot = th.ReleaseClass(slot, domain.ShareClassUncheckedFirst)

		other, ok := th.ReserveFor("intg", "ws", policy, domain.DestinationGroupOther, "a.example.com", true, deadline(clock))
		assert.True(t, ok, "the place in the class is free for the next one")
		assert.True(t, th.Handoff(t.Context(), slot), "the first send still holds its place in the domain's day")
		assert.Equal(t, 1, th.DomainSentToday("ws", "a.example.com"))
		th.Cancel(other)
	})
}
