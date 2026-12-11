package queue

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// clockedThrottle is a throttle on a clock the test moves, with the jitter it is given.
func clockedThrottle(jitter float64) (*DestinationThrottle, *fakeClock) {
	clock := newFakeClock()
	th := NewDestinationThrottle()
	th.now = clock.Now
	th.jitter = func() float64 { return jitter }
	return th, clock
}

func providerWithThrottle(throttle *domain.ThrottleSettings, slowdowns ...domain.DestinationSlowdown) *domain.EmailProvider {
	return &domain.EmailProvider{Throttle: throttle, DestinationSlowdowns: slowdowns}
}

func enabledThrottle(perDestination bool, max, windowSeconds int, spread bool) *domain.ThrottleSettings {
	return &domain.ThrottleSettings{
		Enabled:        true,
		PerDestination: perDestination,
		MaxPerWindow:   max,
		WindowSeconds:  windowSeconds,
		SpreadRandomly: spread,
	}
}

// throttleJSON reads a throttle block the way a stored integration does, so that the settings
// a test runs under are the ones the console saves.
func throttleJSON(t *testing.T, raw string) *domain.ThrottleSettings {
	t.Helper()
	var throttle domain.ThrottleSettings
	require.NoError(t, json.Unmarshal([]byte(raw), &throttle))
	return &throttle
}

// researchedThrottle is a throttle of five minutes with a limit of its own for each group.
const researchedThrottle = `{"enabled": true, "per_destination": true, "max_per_window": 30, "window_seconds": 300,
	"group_limits": {"gmail": 15, "microsoft": 20, "yahoo": 10, "apple": 20, "other": 50}}`

func policyOf(t *testing.T, provider *domain.EmailProvider, rate int, now time.Time) *destinationPolicy {
	t.Helper()
	policy := destinationPolicyFor(provider, rate, nil, now)
	require.NotNil(t, policy)
	return policy
}

const anHour = time.Hour

func TestDestinationPolicyFor(t *testing.T) {
	now := newFakeClock().Now()

	t.Run("nothing limits an integration without a throttle or a slowdown", func(t *testing.T) {
		assert.Nil(t, destinationPolicyFor(&domain.EmailProvider{}, 60, nil, now))
		assert.Nil(t, destinationPolicyFor(providerWithThrottle(&domain.ThrottleSettings{Enabled: false, MaxPerWindow: 5, WindowSeconds: 60}), 60, nil, now))
	})

	t.Run("a throttle that would not validate is ignored", func(t *testing.T) {
		assert.Nil(t, destinationPolicyFor(providerWithThrottle(enabledThrottle(true, 0, 60, false)), 60, nil, now))
		assert.Nil(t, destinationPolicyFor(providerWithThrottle(enabledThrottle(true, 5, 61, false)), 60, nil, now))
	})

	t.Run("per destination caps every group together at max_per_window and each on its own", func(t *testing.T) {
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 10, 300, true)), 60, now)

		require.NotNil(t, policy.total)
		assert.Equal(t, bucketSpec{limit: 10, window: 5 * time.Minute, spread: true}, *policy.total)
		require.Len(t, policy.groups, len(domain.DestinationGroups))
		for _, group := range domain.DestinationGroups {
			assert.Equal(t, bucketSpec{limit: 10, window: 5 * time.Minute, spread: true}, policy.groups[group], group)
		}
		assert.Len(t, policy.chain(domain.DestinationGroupGmail, ""), 2, "a send draws from the total and its group's own")
	})

	t.Run("a total throttle is one bucket shared by every group", func(t *testing.T) {
		policy := policyOf(t, providerWithThrottle(enabledThrottle(false, 10, 900, false)), 60, now)

		require.NotNil(t, policy.total)
		assert.Equal(t, bucketSpec{limit: 10, window: 15 * time.Minute}, *policy.total)
		assert.Empty(t, policy.groups)
	})

	t.Run("a slowdown in force scales its group's limit, rounding up and never below one", func(t *testing.T) {
		slowdowns := []domain.DestinationSlowdown{
			{Group: domain.DestinationGroupGmail, Factor: 0.5, Until: now.Add(anHour)},
			{Group: domain.DestinationGroupYahoo, Factor: 0.05, Until: now.Add(anHour)},
			{Group: domain.DestinationGroupApple, Factor: 0.31, Until: now.Add(anHour)},
		}
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 10, 60, false), slowdowns...), 60, now)

		assert.Equal(t, 5, policy.groups[domain.DestinationGroupGmail].limit)
		assert.Equal(t, 1, policy.groups[domain.DestinationGroupYahoo].limit, "ceil(0.5) is one")
		assert.Equal(t, 4, policy.groups[domain.DestinationGroupApple].limit, "ceil(3.1)")
		assert.Equal(t, 10, policy.groups[domain.DestinationGroupMicrosoft].limit)
		assert.Equal(t, 10, policy.groups[domain.DestinationGroupOther].limit)
	})

	t.Run("an expired slowdown is ignored", func(t *testing.T) {
		expired := domain.DestinationSlowdown{Group: domain.DestinationGroupGmail, Factor: 0.1, Until: now}
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 10, 60, false), expired), 60, now)

		assert.Equal(t, 10, policy.groups[domain.DestinationGroupGmail].limit)
		assert.Nil(t, destinationPolicyFor(providerWithThrottle(nil, expired), 60, nil, now), "and with no throttle it leaves nothing to enforce")
	})

	t.Run("a slowdown while the throttle is not per destination gives the group a bucket of its own on top of the total", func(t *testing.T) {
		slowdown := domain.DestinationSlowdown{Group: domain.DestinationGroupGmail, Factor: 0.2, Until: now.Add(anHour)}
		policy := policyOf(t, providerWithThrottle(enabledThrottle(false, 10, 300, false), slowdown), 60, now)

		require.NotNil(t, policy.total)
		assert.Equal(t, 10, policy.total.limit)
		require.Len(t, policy.groups, 1)
		assert.Equal(t, 2, policy.groups[domain.DestinationGroupGmail].limit)
		assert.Equal(t, 5*time.Minute, policy.groups[domain.DestinationGroupGmail].window)

		assert.Len(t, policy.chain(domain.DestinationGroupGmail, ""), 2)
		assert.Len(t, policy.chain(domain.DestinationGroupMicrosoft, ""), 1, "the other groups only share the total")
	})

	t.Run("per destination gives each group the limit it was given, and the others max_per_window", func(t *testing.T) {
		policy := policyOf(t, providerWithThrottle(throttleJSON(t, researchedThrottle)), 60, now)

		require.NotNil(t, policy.total)
		assert.Equal(t, bucketSpec{limit: 30, window: 5 * time.Minute}, *policy.total, "the total is max_per_window")
		want := map[domain.DestinationGroup]int{
			domain.DestinationGroupGmail: 15, domain.DestinationGroupMicrosoft: 20, domain.DestinationGroupYahoo: 10,
			domain.DestinationGroupApple: 20, domain.DestinationGroupOther: 50,
		}
		for group, limit := range want {
			assert.Equal(t, bucketSpec{limit: limit, window: 5 * time.Minute}, policy.groups[group], group)
		}

		partial := policyOf(t, providerWithThrottle(throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 30,
			"window_seconds": 300, "spread_randomly": true, "group_limits": {"gmail": 15}}`)), 60, now)
		assert.Equal(t, bucketSpec{limit: 15, window: 5 * time.Minute, spread: true}, partial.groups[domain.DestinationGroupGmail])
		for _, group := range domain.DestinationGroups[1:] {
			assert.Equal(t, bucketSpec{limit: 30, window: 5 * time.Minute, spread: true}, partial.groups[group], group)
		}
	})

	t.Run("group limits are not read when the throttle is not per destination", func(t *testing.T) {
		policy := policyOf(t, providerWithThrottle(throttleJSON(t, `{"enabled": true, "per_destination": false, "max_per_window": 30,
			"window_seconds": 300, "group_limits": {"gmail": 15, "other": 50}}`)), 60, now)

		require.NotNil(t, policy.total)
		assert.Equal(t, bucketSpec{limit: 30, window: 5 * time.Minute}, *policy.total)
		assert.Empty(t, policy.groups)
	})

	t.Run("a slowdown scales the limit the group has of its own", func(t *testing.T) {
		slowdowns := []domain.DestinationSlowdown{
			{Group: domain.DestinationGroupGmail, Factor: 0.5, Until: now.Add(anHour)},
			{Group: domain.DestinationGroupYahoo, Factor: 0.05, Until: now.Add(anHour)},
			{Group: domain.DestinationGroupMicrosoft, Factor: 0.5, Until: now.Add(anHour)},
		}
		throttle := throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 30, "window_seconds": 300,
			"group_limits": {"gmail": 15, "yahoo": 10, "other": 50}}`)
		policy := policyOf(t, providerWithThrottle(throttle, slowdowns...), 60, now)

		assert.Equal(t, 8, policy.groups[domain.DestinationGroupGmail].limit, "ceil(15 * 0.5)")
		assert.Equal(t, 1, policy.groups[domain.DestinationGroupYahoo].limit, "ceil(0.5) is one")
		assert.Equal(t, 15, policy.groups[domain.DestinationGroupMicrosoft].limit, "no limit of its own: ceil(30 * 0.5)")
		assert.Equal(t, 50, policy.groups[domain.DestinationGroupOther].limit, "no slowdown")
		assert.Equal(t, 30, policy.groups[domain.DestinationGroupApple].limit)
	})

	t.Run("a slowdown while the throttle is not per destination scales the shared limit, not a group's", func(t *testing.T) {
		slowdown := domain.DestinationSlowdown{Group: domain.DestinationGroupGmail, Factor: 0.2, Until: now.Add(anHour)}
		throttle := throttleJSON(t, `{"enabled": true, "per_destination": false, "max_per_window": 30, "window_seconds": 300,
			"group_limits": {"gmail": 100}}`)
		policy := policyOf(t, providerWithThrottle(throttle, slowdown), 60, now)

		assert.Equal(t, 30, policy.total.limit)
		assert.Equal(t, 6, policy.groups[domain.DestinationGroupGmail].limit, "ceil(30 * 0.2)")
	})

	t.Run("group limits that would not validate leave no throttle to enforce", func(t *testing.T) {
		assert.Nil(t, destinationPolicyFor(providerWithThrottle(throttleJSON(t, `{"enabled": true, "per_destination": true,
			"max_per_window": 30, "window_seconds": 300, "group_limits": {"gmal": 5}}`)), 60, nil, now))
		assert.Nil(t, destinationPolicyFor(providerWithThrottle(throttleJSON(t, `{"enabled": true, "per_destination": true,
			"max_per_window": 30, "window_seconds": 300, "group_limits": {"gmail": 0}}`)), 60, nil, now))
	})

	t.Run("a slowdown with no throttle scales the integration's rate per minute", func(t *testing.T) {
		slowdown := domain.DestinationSlowdown{Group: domain.DestinationGroupGmail, Factor: 0.25, Until: now.Add(anHour)}
		policy := policyOf(t, providerWithThrottle(nil, slowdown), 100, now)

		assert.Nil(t, policy.total)
		assert.Equal(t, bucketSpec{limit: 25, window: time.Minute}, policy.groups[domain.DestinationGroupGmail])
		assert.Empty(t, policy.chain(domain.DestinationGroupYahoo, ""), "groups without a slowdown are not limited")
	})
}

func TestDestinationThrottle_Reserve(t *testing.T) {
	const key = "ws-1/intg-1"

	t.Run("a window takes its limit at once, then the next send waits for the oldest to leave", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(enabledThrottle(false, 3, 60, false)), 60, clock.Now())
		round := clock.Now().Add(2 * time.Second)

		for i := 0; i < 3; i++ {
			slot, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", round)
			require.True(t, ok)
			assert.Zero(t, slot.Delay)
		}

		_, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", round)
		assert.False(t, ok, "a fourth place falls due a minute away, after the round")

		slot, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", clock.Now().Add(61*time.Second))
		require.True(t, ok)
		assert.Equal(t, 60*time.Second, slot.Delay)
	})

	t.Run("a refused reservation takes nothing", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(enabledThrottle(false, 1, 60, false)), 60, clock.Now())
		_, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", clock.Now())
		require.True(t, ok)

		for i := 0; i < 5; i++ {
			_, ok = th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", clock.Now().Add(time.Second))
			assert.False(t, ok)
		}

		slot, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", clock.Now().Add(time.Minute))
		require.True(t, ok)
		assert.Equal(t, time.Minute, slot.Delay, "the refusals did not push the next place back")
	})

	t.Run("the window slides: a send leaves it a window after it was reserved, not a window after the last", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(enabledThrottle(false, 2, 60, false)), 60, clock.Now())
		far := clock.Now().Add(24 * time.Hour)

		_, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far)
		require.True(t, ok)
		clock.Advance(30 * time.Second)
		_, ok = th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far)
		require.True(t, ok)

		third, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far)
		require.True(t, ok)
		assert.Equal(t, 30*time.Second, third.Delay, "the first send leaves the window at 60s, 30s from now")

		clock.Advance(30 * time.Second)
		fourth, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far)
		require.True(t, ok)
		assert.Equal(t, 30*time.Second, fourth.Delay, "the second, at 30s, leaves at 90s")
	})

	t.Run("each destination group has its own window inside the total", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 10,
			"window_seconds": 300, "group_limits": {"gmail": 2}}`)), 60, clock.Now())
		round := clock.Now().Add(2 * time.Second)

		for i := 0; i < 2; i++ {
			_, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", round)
			require.True(t, ok)
		}
		_, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", round)
		assert.False(t, ok, "Gmail's own window is full")

		for _, group := range []domain.DestinationGroup{
			domain.DestinationGroupMicrosoft, domain.DestinationGroupYahoo, domain.DestinationGroupApple, domain.DestinationGroupOther,
		} {
			slot, ok := th.Reserve(key, key, policy, group, "", round)
			assert.True(t, ok, group)
			assert.Zero(t, slot.Delay, group)
		}
	})

	t.Run("a total window is shared by every group", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(enabledThrottle(false, 2, 300, false)), 60, clock.Now())
		round := clock.Now().Add(2 * time.Second)

		_, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", round)
		require.True(t, ok)
		_, ok = th.Reserve(key, key, policy, domain.DestinationGroupMicrosoft, "", round)
		require.True(t, ok)

		_, ok = th.Reserve(key, key, policy, domain.DestinationGroupYahoo, "", round)
		assert.False(t, ok)
	})

	t.Run("integrations do not share a window", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 1, 300, false)), 60, clock.Now())
		round := clock.Now().Add(2 * time.Second)

		_, ok := th.Reserve("ws-1/intg-1", "ws-1/intg-1", policy, domain.DestinationGroupGmail, "", round)
		require.True(t, ok)
		_, ok = th.Reserve("ws-1/intg-1", "ws-1/intg-1", policy, domain.DestinationGroupGmail, "", round)
		require.False(t, ok)

		_, ok = th.Reserve("ws-1/intg-2", "ws-1/intg-2", policy, domain.DestinationGroupGmail, "", round)
		assert.True(t, ok, "another integration")
		_, ok = th.Reserve("ws-2/intg-1", "ws-2/intg-1", policy, domain.DestinationGroupGmail, "", round)
		assert.True(t, ok, "the same integration ID in another workspace")
	})

	t.Run("a cancelled reservation frees its place", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 2, 300, false)), 60, clock.Now())
		round := clock.Now().Add(2 * time.Second)

		first, _ := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", round)
		_, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", round)
		require.True(t, ok)
		_, ok = th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", round)
		require.False(t, ok)

		th.Cancel(first)
		th.Cancel(first) // once more changes nothing
		th.Cancel(DestinationSlot{})

		slot, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", round)
		require.True(t, ok)
		assert.Zero(t, slot.Delay)
		_, ok = th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", round)
		assert.False(t, ok, "and only one place was freed")
	})

	t.Run("a group with no bucket is never held back", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		slowdown := domain.DestinationSlowdown{Group: domain.DestinationGroupGmail, Factor: 0.05, Until: clock.Now().Add(anHour)}
		policy := policyOf(t, providerWithThrottle(nil, slowdown), 20, clock.Now())

		for i := 0; i < 100; i++ {
			slot, ok := th.Reserve(key, key, policy, domain.DestinationGroupMicrosoft, "", clock.Now())
			require.True(t, ok)
			assert.Zero(t, slot.Delay)
		}
		assert.Empty(t, th.buckets)
	})

	t.Run("a slowdown holds its group to a share of the limit and leaves the others", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		slowdown := domain.DestinationSlowdown{Group: domain.DestinationGroupGmail, Factor: 0.5, Until: clock.Now().Add(anHour)}
		policy := policyOf(t, providerWithThrottle(throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 8,
			"window_seconds": 300, "group_limits": {"gmail": 4, "microsoft": 4}}`), slowdown), 60, clock.Now())
		round := clock.Now().Add(2 * time.Second)

		gmail := 0
		for i := 0; i < 10; i++ {
			if _, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", round); ok {
				gmail++
			}
		}
		microsoft := 0
		for i := 0; i < 10; i++ {
			if _, ok := th.Reserve(key, key, policy, domain.DestinationGroupMicrosoft, "", round); ok {
				microsoft++
			}
		}

		assert.Equal(t, 2, gmail, "ceil(4 * 0.5)")
		assert.Equal(t, 4, microsoft)
		assert.Equal(t, 6, len(th.buckets[destBucketID{key, totalBucketKey}].slots), "and the total counts both")
	})

	t.Run("with the throttle in total mode a slowed group also draws from the total", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		slowdown := domain.DestinationSlowdown{Group: domain.DestinationGroupGmail, Factor: 0.5, Until: clock.Now().Add(anHour)}
		policy := policyOf(t, providerWithThrottle(enabledThrottle(false, 4, 300, false), slowdown), 60, clock.Now())
		round := clock.Now().Add(2 * time.Second)

		for i := 0; i < 2; i++ {
			_, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", round)
			require.True(t, ok)
		}
		_, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", round)
		assert.False(t, ok, "Gmail is held to two of the four")

		for i := 0; i < 2; i++ {
			_, ok := th.Reserve(key, key, policy, domain.DestinationGroupYahoo, "", round)
			assert.True(t, ok, "the total still has two places for the others")
		}
		_, ok = th.Reserve(key, key, policy, domain.DestinationGroupYahoo, "", round)
		assert.False(t, ok, "and the two Gmail sends were drawn from it")
	})

	t.Run("a slowdown with no throttle holds the group to a share of the rate per minute", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		slowdown := domain.DestinationSlowdown{Group: domain.DestinationGroupGmail, Factor: 0.1, Until: clock.Now().Add(anHour)}
		policy := policyOf(t, providerWithThrottle(nil, slowdown), 30, clock.Now())

		gmail := 0
		for i := 0; i < 10; i++ {
			if _, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", clock.Now().Add(2*time.Second)); ok {
				gmail++
			}
		}
		assert.Equal(t, 3, gmail, "ceil(30 * 0.1) in a minute")
	})

	t.Run("buckets that have emptied are forgotten", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 5, 60, false)), 60, clock.Now())
		for _, group := range domain.DestinationGroups {
			_, ok := th.Reserve(key, key, policy, group, "", clock.Now())
			require.True(t, ok)
		}
		require.Len(t, th.buckets, len(domain.DestinationGroups)+1, "every group's own bucket and the integration's total")

		// Once no window an integration can have still holds a send of theirs.
		clock.Advance(retainedHistory + time.Second)
		blocked, all := th.Blocked(key, policy, clock.Now())

		assert.Empty(t, blocked)
		assert.False(t, all)
		assert.Empty(t, th.buckets)
	})

	t.Run("no more than the limit is given under concurrent reservations", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 50, 60, false)), 60, clock.Now())

		var granted atomic.Int64
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 100; i++ {
					if _, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", clock.Now()); ok {
						granted.Add(1)
					}
				}
			}()
		}
		wg.Wait()

		assert.Equal(t, int64(50), granted.Load())
	})
}

func TestDestinationThrottle_NotBefore(t *testing.T) {
	const key = "ws-1/intg-1"
	far := func(clock *fakeClock) time.Time { return clock.Now().Add(24 * time.Hour) }

	t.Run("a place moved later is counted from there: the next one waits a window from it", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 1, 60, false)), 60, clock.Now())
		first, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
		require.True(t, ok)
		require.Zero(t, first.Delay)

		moved := th.NotBefore(first, clock.Now().Add(2*time.Second))

		assert.Equal(t, 2*time.Second, moved.Delay, "the delay follows the time")
		second, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
		require.True(t, ok)
		assert.Equal(t, 62*time.Second, second.Delay)
	})

	t.Run("a time that is not later changes nothing", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 1, 60, false)), 60, clock.Now())
		first, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
		require.True(t, ok)
		clock.Advance(10 * time.Second)

		same := th.NotBefore(first, clock.Now().Add(-10*time.Second))
		earlier := th.NotBefore(first, clock.Now().Add(-time.Hour))

		assert.Equal(t, first, same)
		assert.Equal(t, first, earlier)
		second, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
		require.True(t, ok)
		assert.Equal(t, 50*time.Second, second.Delay, "a window from the place at 0")
	})

	t.Run("every bucket of the chain moves with it", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		slowdown := domain.DestinationSlowdown{Group: domain.DestinationGroupGmail, Factor: 0.5, Until: clock.Now().Add(anHour)}
		policy := policyOf(t, providerWithThrottle(enabledThrottle(false, 1, 60, false), slowdown), 60, clock.Now())
		first, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
		require.True(t, ok)
		require.Len(t, first.ids, 2, "the total and the group's own")

		th.NotBefore(first, clock.Now().Add(3*time.Second))

		for _, id := range first.ids {
			require.Len(t, th.buckets[id].slots, 1)
			assert.Equal(t, clock.Now().Add(3*time.Second), th.buckets[id].slots[0].at, id.key)
		}
	})

	t.Run("a spread gap moves with the place", func(t *testing.T) {
		th, clock := clockedThrottle(0.5)
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 4, 60, true)), 60, clock.Now())
		first, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
		require.True(t, ok)

		th.NotBefore(first, clock.Now().Add(4*time.Second))

		second, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
		require.True(t, ok)
		assert.Equal(t, 19*time.Second, second.Delay, "4s for the send and the gap of 15s after it")
	})

	t.Run("the places stay in time order when one is moved past another", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 3, 60, false)), 60, clock.Now())
		first, _ := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
		second, _ := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
		_, _ = th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))

		th.NotBefore(first, clock.Now().Add(5*time.Second))
		th.NotBefore(second, clock.Now().Add(2*time.Second))

		id := destBucketID{key, string(domain.DestinationGroupGmail)}
		var times []time.Time
		for _, slot := range th.buckets[id].slots {
			times = append(times, slot.at)
		}
		assert.IsNonDecreasing(t, durations(clock.Now(), times))
		// The window is full: the next place is a window after the earliest of the three.
		fourth, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
		require.True(t, ok)
		assert.Equal(t, 60*time.Second, fourth.Delay, "from the third place, still at 0, then the others later")
	})

	t.Run("a cancelled place that was moved is gone, and nothing is left behind", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 1, 60, false)), 60, clock.Now())
		first, _ := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))

		moved := th.NotBefore(first, clock.Now().Add(5*time.Second))
		th.Cancel(moved)

		assert.Empty(t, th.buckets)
	})

	t.Run("the zero slot is left alone", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		assert.Equal(t, DestinationSlot{}, th.NotBefore(DestinationSlot{}, clock.Now().Add(time.Hour)))
		assert.Empty(t, th.buckets)
	})
}

func durations(from time.Time, times []time.Time) []time.Duration {
	out := make([]time.Duration, len(times))
	for i, t := range times {
		out[i] = t.Sub(from)
	}
	return out
}

func TestDestinationThrottle_Spread(t *testing.T) {
	const key = "ws-1/intg-1"

	t.Run("without spreading the window's quota goes at once", func(t *testing.T) {
		th, clock := clockedThrottle(0.5)
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 4, 60, false)), 60, clock.Now())

		for i := 0; i < 4; i++ {
			slot, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", clock.Now())
			require.True(t, ok)
			assert.Zero(t, slot.Delay)
		}
	})

	t.Run("spreading puts a gap of about the window over the limit after each send", func(t *testing.T) {
		cases := []struct {
			name   string
			jitter float64
			gap    time.Duration
		}{
			{"the shortest gap is half the interval", 0, 7500 * time.Millisecond},
			{"the middle is the interval", 0.5, 15 * time.Second},
			{"the longest approaches one and a half", 0.999, 22485 * time.Millisecond},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				th, clock := clockedThrottle(tc.jitter)
				policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 4, 60, true)), 60, clock.Now())

				first, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", clock.Now())
				require.True(t, ok)
				assert.Zero(t, first.Delay, "the first of an idle window goes now")

				second, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", clock.Now().Add(time.Minute))
				require.True(t, ok)
				assert.InDelta(t, tc.gap.Seconds(), second.Delay.Seconds(), 0.001)
			})
		}
	})

	t.Run("a gap is never longer than the window", func(t *testing.T) {
		th, clock := clockedThrottle(0.99)
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 1, 60, true)), 60, clock.Now())

		_, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", clock.Now())
		require.True(t, ok)
		second, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", clock.Now().Add(2*time.Minute))
		require.True(t, ok)

		assert.Equal(t, time.Minute, second.Delay)
	})

	t.Run("random jitter keeps every send in its gap and no window over the limit", func(t *testing.T) {
		th := NewDestinationThrottle()
		clock := newFakeClock()
		th.now = clock.Now
		rng := rand.New(rand.NewPCG(7, 11))
		th.jitter = rng.Float64
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 4, 60, true)), 60, clock.Now())
		const window = 60 * time.Second
		interval := window / 4

		start := clock.Now()
		var times []time.Time
		for i := 0; i < 300; i++ {
			slot, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", start.Add(24*time.Hour))
			require.True(t, ok)
			times = append(times, clock.Now().Add(slot.Delay))
			// Nothing waits for the clock: the sends are all reserved ahead, as a lane
			// reserves what falls due in its round.
		}

		for i := 1; i < len(times); i++ {
			gap := times[i].Sub(times[i-1])
			assert.GreaterOrEqual(t, gap, interval/2, "send %d", i)
			assert.LessOrEqual(t, gap, window, "send %d stays within a window of the one before", i)
		}
		for i := range times {
			inWindow := 0
			for j := 0; j <= i; j++ {
				if times[j].After(times[i].Add(-window)) {
					inWindow++
				}
			}
			assert.LessOrEqual(t, inWindow, 4, "window ending at send %d", i)
		}
		assert.True(t, times[1].After(times[0]), "the quota is not sent at once")
		assert.True(t, times[3].Sub(times[0]) >= 3*interval/2, "the first four are spread, not bunched")
	})
}

func TestDestinationThrottle_Blocked(t *testing.T) {
	const key = "ws-1/intg-1"

	t.Run("names the groups whose window has no place left in the round", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 5,
			"window_seconds": 300, "group_limits": {"gmail": 1, "microsoft": 1, "yahoo": 1, "apple": 1, "other": 1}}`)), 60, clock.Now())
		round := clock.Now().Add(2 * time.Second)

		blocked, all := th.Blocked(key, policy, round)
		assert.Empty(t, blocked)
		assert.False(t, all)

		_, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", round)
		require.True(t, ok)
		blocked, all = th.Blocked(key, policy, round)
		assert.Equal(t, []domain.DestinationGroup{domain.DestinationGroupGmail}, blocked)
		assert.False(t, all)

		for _, group := range domain.DestinationGroups[1:] {
			_, ok = th.Reserve(key, key, policy, group, "", round)
			require.True(t, ok)
		}
		blocked, all = th.Blocked(key, policy, round)
		assert.Equal(t, domain.DestinationGroups, blocked)
		assert.True(t, all)
	})

	t.Run("a full total window blocks every group", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(enabledThrottle(false, 1, 300, false)), 60, clock.Now())
		round := clock.Now().Add(2 * time.Second)
		_, ok := th.Reserve(key, key, policy, domain.DestinationGroupYahoo, "", round)
		require.True(t, ok)

		blocked, all := th.Blocked(key, policy, round)

		assert.Equal(t, domain.DestinationGroups, blocked)
		assert.True(t, all)
	})

	t.Run("a full total window blocks every group of a per-destination throttle too", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 5, 300, false)), 60, clock.Now())
		round := clock.Now().Add(2 * time.Second)
		for i := 0; i < 5; i++ {
			_, ok := th.Reserve(key, key, policy, domain.DestinationGroupOf(fmt.Sprintf("u%d@example.com", i)), "", round)
			require.True(t, ok)
		}

		blocked, all := th.Blocked(key, policy, round)

		assert.Equal(t, domain.DestinationGroups, blocked)
		assert.True(t, all, "every group still has its own places, and no total place to use them in")
	})

	t.Run("a window that frees up within the round is not blocked", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 10,
			"window_seconds": 60, "group_limits": {"gmail": 1}}`)), 60, clock.Now())
		_, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", clock.Now())
		require.True(t, ok)
		clock.Advance(59 * time.Second)

		blocked, _ := th.Blocked(key, policy, clock.Now().Add(2*time.Second))
		assert.Empty(t, blocked)

		blocked, _ = th.Blocked(key, policy, clock.Now().Add(500*time.Millisecond))
		assert.Equal(t, []domain.DestinationGroup{domain.DestinationGroupGmail}, blocked)
	})

	t.Run("a slowdown on one group blocks only that group", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		slowdown := domain.DestinationSlowdown{Group: domain.DestinationGroupApple, Factor: 0.05, Until: clock.Now().Add(anHour)}
		policy := policyOf(t, providerWithThrottle(nil, slowdown), 20, clock.Now())
		round := clock.Now().Add(2 * time.Second)

		_, ok := th.Reserve(key, key, policy, domain.DestinationGroupApple, "", round)
		require.True(t, ok)

		blocked, all := th.Blocked(key, policy, round)
		assert.Equal(t, []domain.DestinationGroup{domain.DestinationGroupApple}, blocked)
		assert.False(t, all)
	})
}

func TestDestinationThrottle_Sweep(t *testing.T) {
	policyAt := func(clock *fakeClock, windowSeconds int) *destinationPolicy {
		return policyOf(t, providerWithThrottle(enabledThrottle(true, 1, windowSeconds, false)), 60, clock.Now())
	}

	t.Run("forgets the buckets nothing can count any more, whatever integration they were of", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyAt(clock, 60)
		for _, key := range []string{"ws-1/deleted", "ws-1/switched-off", "ws-2/other"} {
			_, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", clock.Now())
			require.True(t, ok)
		}
		// Two buckets a key: the group's own and the integration's total.
		require.Len(t, th.buckets, 6)

		clock.Advance(retainedHistory + time.Second)
		th.Sweep()

		assert.Empty(t, th.buckets, "no lane asked about them, and none had to")
	})

	t.Run("keeps a bucket until its last send is older than the longest window", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyAt(clock, 300)
		_, ok := th.Reserve("ws-1/intg-1", "ws-1/intg-1", policy, domain.DestinationGroupGmail, "", clock.Now())
		require.True(t, ok)

		clock.Advance(299 * time.Second)
		th.Sweep()
		require.Len(t, th.buckets, 2, "a second short of its window: the group's bucket and the total's")
		_, ok = th.Reserve("ws-1/intg-1", "ws-1/intg-1", policy, domain.DestinationGroupGmail, "", clock.Now())
		assert.False(t, ok, "and still counting")

		// The window of 300s is over at 300s, but the integration can be given one of an hour.
		clock.Advance(time.Second)
		th.Sweep()
		assert.Len(t, th.buckets, 2)

		clock.Advance(retainedHistory - 300*time.Second - time.Second)
		th.Sweep()
		assert.Len(t, th.buckets, 2, "a second short of the longest window")

		clock.Advance(time.Second)
		th.Sweep()
		assert.Empty(t, th.buckets)
	})

	t.Run("keeps a bucket with a send still to go", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyAt(clock, 3600)
		_, ok := th.Reserve("ws-1/old", "ws-1/old", policy, domain.DestinationGroupGmail, "", clock.Now())
		require.True(t, ok)
		// A second place a window ahead: the send is not made yet.
		_, ok = th.Reserve("ws-1/ahead", "ws-1/ahead", policy, domain.DestinationGroupGmail, "", clock.Now())
		require.True(t, ok)
		_, ok = th.Reserve("ws-1/ahead", "ws-1/ahead", policy, domain.DestinationGroupGmail, "", clock.Now().Add(2*time.Hour))
		require.True(t, ok)

		clock.Advance(retainedHistory + time.Second)
		th.Sweep()

		assert.NotContains(t, th.buckets, destBucketID{"ws-1/old", "gmail"})
		assert.NotContains(t, th.buckets, destBucketID{"ws-1/old", totalBucketKey})
		assert.Contains(t, th.buckets, destBucketID{"ws-1/ahead", "gmail"})
		assert.Contains(t, th.buckets, destBucketID{"ws-1/ahead", totalBucketKey})
	})

	t.Run("a window raised after the sends of the old one were swept still counts them", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		_, ok := th.Reserve("ws-1/intg-1", "ws-1/intg-1", policyAt(clock, 60), domain.DestinationGroupGmail, "", clock.Now())
		require.True(t, ok)

		// The window of a minute is long over, and the integration is then given a window of
		// an hour, in which that send still counts.
		clock.Advance(90 * time.Second)
		th.Sweep()
		next, ok := th.Reserve("ws-1/intg-1", "ws-1/intg-1", policyAt(clock, 3600), domain.DestinationGroupGmail, "", clock.Now().Add(anHour))

		require.True(t, ok)
		assert.Equal(t, 3510*time.Second, next.Delay, "an hour from the send at 0, which was 90s ago")
	})

	t.Run("an empty throttle sweeps to an empty throttle", func(t *testing.T) {
		th, _ := clockedThrottle(0)
		th.Sweep()
		assert.Empty(t, th.buckets)
	})
}

// The history of a bucket is kept for the longest window an integration can be given, not the
// one it has now: the window can be raised, and the sends of the last hour then all count.
func TestDestinationThrottle_HistoryOutlivesTheWindowItWasTakenUnder(t *testing.T) {
	const key = "ws-1/intg-1"
	policyAt := func(clock *fakeClock, windowSeconds int) *destinationPolicy {
		return policyOf(t, providerWithThrottle(enabledThrottle(true, 2, windowSeconds, false)), 60, clock.Now())
	}

	t.Run("a place asked for under the short window does not drop what a longer one will count", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		short := policyAt(clock, 60)
		for i := 0; i < 2; i++ {
			_, ok := th.Reserve(key, key, short, domain.DestinationGroupGmail, "", clock.Now())
			require.True(t, ok)
		}
		clock.Advance(90 * time.Second)
		_, ok := th.Reserve(key, key, short, domain.DestinationGroupGmail, "", clock.Now())
		require.True(t, ok, "the window of a minute is empty by now")

		clock.Advance(10 * time.Second)
		next, ok := th.Reserve(key, key, policyAt(clock, 3600), domain.DestinationGroupGmail, "", clock.Now().Add(anHour))

		require.True(t, ok)
		assert.Equal(t, 3500*time.Second, next.Delay, "two sends at 0 and one at 90 are three in the hour: the next waits for the first to leave it")
	})
}

// The last step before an email goes to the provider holds it to the sends that were really
// made: places are taken in order, but their emails are not handed over in it.
func TestDestinationThrottle_Handoff(t *testing.T) {
	const key = "ws-1/intg-1"
	far := func(clock *fakeClock) time.Time { return clock.Now().Add(24 * time.Hour) }
	// waits is what the throttle waited, on a clock that moves by it.
	handoffThrottle := func(jitter float64) (*DestinationThrottle, *fakeClock, *[]time.Duration) {
		th, clock := clockedThrottle(jitter)
		var waits []time.Duration
		th.sleep = func(ctx context.Context, d time.Duration) bool {
			waits = append(waits, d)
			clock.Advance(d)
			return ctx.Err() == nil
		}
		return th, clock, &waits
	}
	sendTimes := func(th *DestinationThrottle, id destBucketID) []time.Time {
		var times []time.Time
		for _, slot := range th.buckets[id].slots {
			if slot.sent {
				times = append(times, slot.at)
			}
		}
		return times
	}
	gmailID := destBucketID{key, string(domain.DestinationGroupGmail)}

	t.Run("an earlier place handed over after the next one waits for the gap that follows it", func(t *testing.T) {
		th, clock, waits := handoffThrottle(0.5)
		start := clock.Now()
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 4, 60, true)), 60, clock.Now())
		first, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
		require.True(t, ok)
		second, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
		require.True(t, ok)
		require.Equal(t, 15*time.Second, second.Delay, "the places are a gap of 15s apart")

		// The second goes at 15s. The first is held up until 20s.
		clock.Advance(15 * time.Second)
		require.True(t, th.Handoff(context.Background(), second))
		clock.Advance(5 * time.Second)
		require.True(t, th.Handoff(context.Background(), first))

		assert.Equal(t, []time.Duration{10 * time.Second}, *waits, "it waits for the gap after the send at 15s: till 30s")
		assert.Equal(t, []time.Time{start.Add(15 * time.Second), start.Add(30 * time.Second)}, sendTimes(th, gmailID))
		next, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
		require.True(t, ok)
		assert.Equal(t, 15*time.Second, next.Delay, "and the next is a gap from the send at 30s")
	})

	t.Run("a window holds on the sends that were made, not on the places that were taken", func(t *testing.T) {
		th, clock, waits := handoffThrottle(0)
		start := clock.Now()
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 2, 60, false)), 60, clock.Now())
		var places []DestinationSlot
		for i := 0; i < 4; i++ {
			place, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
			require.True(t, ok)
			places = append(places, place)
		}
		require.Equal(t, []time.Duration{0, 0, 60 * time.Second, 60 * time.Second},
			[]time.Duration{places[0].Delay, places[1].Delay, places[2].Delay, places[3].Delay})

		// The second goes at once; the third and fourth at 60s; the first only at 70s.
		require.True(t, th.Handoff(context.Background(), places[1]))
		clock.Advance(60 * time.Second)
		require.True(t, th.Handoff(context.Background(), places[2]))
		require.True(t, th.Handoff(context.Background(), places[3]))
		clock.Advance(10 * time.Second)
		require.True(t, th.Handoff(context.Background(), places[0]))

		times := sendTimes(th, gmailID)
		require.Len(t, times, 4)
		for i, at := range times {
			inWindow := 0
			for _, other := range times[:i+1] {
				if other.After(at.Add(-time.Minute)) {
					inWindow++
				}
			}
			assert.LessOrEqual(t, inWindow, 2, "the window ending at the send made at %s", at.Sub(start))
		}
		assert.Equal(t, []time.Duration{50 * time.Second}, *waits, "the first waits for the send at 60s to leave the window: till 120s")
	})

	t.Run("a send of another group does not hold it back, the shared total does", func(t *testing.T) {
		th, clock, waits := handoffThrottle(0)
		slowdown := domain.DestinationSlowdown{Group: domain.DestinationGroupGmail, Factor: 0.5, Until: clock.Now().Add(anHour)}
		policy := policyOf(t, providerWithThrottle(enabledThrottle(false, 2, 60, false), slowdown), 60, clock.Now())
		gmailFirst, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
		require.True(t, ok)
		yahooFirst, ok := th.Reserve(key, key, policy, domain.DestinationGroupYahoo, "", far(clock))
		require.True(t, ok)
		yahooSecond, ok := th.Reserve(key, key, policy, domain.DestinationGroupYahoo, "", far(clock))
		require.True(t, ok)
		require.Equal(t, 60*time.Second, yahooSecond.Delay, "the total of two is used up by the first two places")

		clock.Advance(60 * time.Second)
		require.True(t, th.Handoff(context.Background(), yahooFirst))
		require.True(t, th.Handoff(context.Background(), yahooSecond))
		require.Empty(t, *waits)
		// The Gmail email was held up until after both: the total has two sends in its minute.
		require.True(t, th.Handoff(context.Background(), gmailFirst))

		assert.Equal(t, []time.Duration{60 * time.Second}, *waits, "till the first of the two leaves the total's window")
	})

	t.Run("a place handed over before its time is dated from its time", func(t *testing.T) {
		th, clock, waits := handoffThrottle(0)
		start := clock.Now()
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 1, 60, false)), 60, clock.Now())
		_, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
		require.True(t, ok)
		second, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
		require.True(t, ok)

		require.True(t, th.Handoff(context.Background(), second))

		assert.Empty(t, *waits)
		assert.Equal(t, []time.Time{start.Add(60 * time.Second)}, sendTimes(th, gmailID), "never earlier than the place it was given")
	})

	t.Run("a place handed over late is dated from when it went", func(t *testing.T) {
		th, clock, _ := handoffThrottle(0)
		start := clock.Now()
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 1, 60, false)), 60, clock.Now())
		first, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
		require.True(t, ok)
		clock.Advance(5 * time.Second)

		require.True(t, th.Handoff(context.Background(), first))

		assert.Equal(t, []time.Time{start.Add(5 * time.Second)}, sendTimes(th, gmailID))
		next, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
		require.True(t, ok)
		assert.Equal(t, 60*time.Second, next.Delay, "a window from the send, not from the place")
	})

	t.Run("a wait that is cut short records nothing, and the place can still be given back", func(t *testing.T) {
		th, clock := clockedThrottle(0.5)
		th.sleep = func(ctx context.Context, d time.Duration) bool { return false }
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 4, 60, true)), 60, clock.Now())
		first, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
		require.True(t, ok)
		second, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
		require.True(t, ok)
		clock.Advance(15 * time.Second)
		require.True(t, th.Handoff(context.Background(), second))

		assert.False(t, th.Handoff(context.Background(), first), "it has to wait, and the wait was cut short")

		assert.Len(t, sendTimes(th, gmailID), 1, "only the send that was made")
		th.Cancel(first)
		assert.Len(t, th.buckets[gmailID].slots, 1)
	})

	t.Run("the zero place has nothing to wait for", func(t *testing.T) {
		th, _, waits := handoffThrottle(0)
		assert.True(t, th.Handoff(context.Background(), DestinationSlot{}))
		assert.Empty(t, *waits)
		assert.Empty(t, th.buckets)
	})

	t.Run("a bucket that was forgotten while the place waited is not an obstacle", func(t *testing.T) {
		th, clock, waits := handoffThrottle(0)
		policy := policyOf(t, providerWithThrottle(enabledThrottle(true, 1, 60, false)), 60, clock.Now())
		first, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far(clock))
		require.True(t, ok)
		th.Cancel(first)

		assert.True(t, th.Handoff(context.Background(), first))
		assert.Empty(t, *waits)
	})
}

// Each group has the limit it was given, in one window, on one integration.
func TestDestinationThrottle_LimitsOfTheirOwnPerGroup(t *testing.T) {
	const key = "ws-1/intg-1"
	reserveAll := func(th *DestinationThrottle, policy *destinationPolicy, group domain.DestinationGroup, now time.Time) int {
		n := 0
		for i := 0; i < 100; i++ {
			if _, ok := th.Reserve(key, key, policy, group, "", now); !ok {
				break
			}
			n++
		}
		return n
	}

	t.Run("a group is held to its own limit while another uses a higher one", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 20,
			"window_seconds": 300, "group_limits": {"gmail": 2, "other": 6}}`)), 60, clock.Now())
		round := clock.Now().Add(2 * time.Second)

		assert.Equal(t, 2, reserveAll(th, policy, domain.DestinationGroupGmail, round))
		assert.Equal(t, 6, reserveAll(th, policy, domain.DestinationGroupOther, round))
		assert.Equal(t, 12, reserveAll(th, policy, domain.DestinationGroupYahoo, round),
			"no limit of its own: max_per_window, less what the two groups took of it")
	})

	t.Run("each group's window frees up on its own limit", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 5,
			"window_seconds": 300, "group_limits": {"gmail": 1, "other": 2}}`)), 60, clock.Now())
		far := clock.Now().Add(anHour)

		_, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far)
		require.True(t, ok)
		next, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far)
		require.True(t, ok)
		assert.Equal(t, 300*time.Second, next.Delay, "one in the window: the second waits for the first to leave it")

		// A window later, Gmail's second place is still in its window, and Other's two places
		// are free whatever Gmail is doing: Other's own window is empty.
		clock.Advance(300 * time.Second)
		for i := 0; i < 2; i++ {
			other, ok := th.Reserve(key, key, policy, domain.DestinationGroupOther, "", far)
			require.True(t, ok)
			assert.Zero(t, other.Delay)
		}
		third, ok := th.Reserve(key, key, policy, domain.DestinationGroupOther, "", far)
		require.True(t, ok)
		assert.Equal(t, 300*time.Second, third.Delay, "a window from Other's own two, on its own limit")

		// And Gmail's one place comes back a window after Gmail's second send, not after
		// Other's.
		clock.Advance(300 * time.Second)
		again, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far)
		require.True(t, ok)
		assert.Zero(t, again.Delay)
	})

	t.Run("the spread gap of a group is the window over the group's own limit", func(t *testing.T) {
		th, clock := clockedThrottle(0.5)
		// The total of 24 spreads at 2.5s, finer than every group's own gap, so the gap a
		// group's sends keep is its own.
		policy := policyOf(t, providerWithThrottle(throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 24,
			"window_seconds": 60, "spread_randomly": true, "group_limits": {"gmail": 2, "other": 12}}`)), 60, clock.Now())
		far := clock.Now().Add(anHour)

		gmailFirst, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far)
		require.True(t, ok)
		assert.Zero(t, gmailFirst.Delay, "the first of an idle window goes now")
		gmailSecond, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", far)
		require.True(t, ok)
		assert.Equal(t, 30*time.Second, gmailSecond.Delay, "60s over 2")

		otherFirst, ok := th.Reserve(key, key, policy, domain.DestinationGroupOther, "", far)
		require.True(t, ok)
		otherSecond, ok := th.Reserve(key, key, policy, domain.DestinationGroupOther, "", far)
		require.True(t, ok)
		assert.Equal(t, 5*time.Second, otherSecond.Delay-otherFirst.Delay, "60s over 12")

		yahooFirst, ok := th.Reserve(key, key, policy, domain.DestinationGroupYahoo, "", far)
		require.True(t, ok)
		yahooSecond, ok := th.Reserve(key, key, policy, domain.DestinationGroupYahoo, "", far)
		require.True(t, ok)
		assert.Equal(t, 2500*time.Millisecond, yahooSecond.Delay-yahooFirst.Delay, "60s over max_per_window of 24")
	})

	t.Run("a slowdown scales the group's own limit in the window", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		slowdown := domain.DestinationSlowdown{Group: domain.DestinationGroupGmail, Factor: 0.5, Until: clock.Now().Add(anHour)}
		policy := policyOf(t, providerWithThrottle(throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 100,
			"window_seconds": 300, "group_limits": {"gmail": 10, "other": 6}}`), slowdown), 60, clock.Now())
		round := clock.Now().Add(2 * time.Second)

		assert.Equal(t, 5, reserveAll(th, policy, domain.DestinationGroupGmail, round), "ceil(10 * 0.5), not 10")
		assert.Equal(t, 6, reserveAll(th, policy, domain.DestinationGroupOther, round))
	})
}

// With per destination on, max_per_window is the integration's total for a window as well,
// and the group limits are caps inside it. The numbers are the ones ruled on 10 Dec 2026
// ("every Kanga send capped at 500 a day per domain", applied as 5 per 15 minutes in total):
// the groups could make nine of a window between them, and the engine let them all go.
func TestDestinationThrottle_MaxPerWindowIsAlsoTheTotal(t *testing.T) {
	const key = "ws-1/intg-1"

	// ruled is the throttle as it runs live: a limit of its own for every group, inside the
	// total of max.
	ruled := func(max int) *domain.ThrottleSettings {
		return throttleJSON(t, fmt.Sprintf(`{"enabled": true, "per_destination": true, "max_per_window": %d,
			"window_seconds": 900, "group_limits": {"gmail": 4, "microsoft": 2, "yahoo": 1, "apple": 1, "other": 1}}`, max))
	}
	reserveAll := func(th *DestinationThrottle, policy *destinationPolicy, group domain.DestinationGroup, deadline time.Time) int {
		n := 0
		for i := 0; i < 20; i++ {
			if _, ok := th.Reserve(key, key, policy, group, "", deadline); !ok {
				break
			}
			n++
		}
		return n
	}

	t.Run("nine sends across the groups: the total takes five and the rest wait", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(ruled(5)), 60, clock.Now())
		round := clock.Now().Add(2 * time.Second)

		// Nine queued in the order the queue would hold them.
		queued := []domain.DestinationGroup{
			domain.DestinationGroupGmail, domain.DestinationGroupGmail, domain.DestinationGroupGmail, domain.DestinationGroupGmail,
			domain.DestinationGroupMicrosoft, domain.DestinationGroupMicrosoft,
			domain.DestinationGroupYahoo, domain.DestinationGroupApple, domain.DestinationGroupOther,
		}
		granted := 0
		for _, group := range queued {
			if _, ok := th.Reserve(key, key, policy, group, "", round); ok {
				granted++
			}
		}
		assert.Equal(t, 5, granted, "the integration sends five a window, not the nine its groups add up to")

		// The four left wait for the next window, and then they go.
		waiting := 0
		for _, group := range queued[5:] {
			if _, ok := th.Reserve(key, key, policy, group, "", round); !ok {
				waiting++
			}
		}
		assert.Equal(t, 4, waiting)
		clock.Advance(901 * time.Second)
		for _, group := range queued[5:] {
			slot, ok := th.Reserve(key, key, policy, group, "", clock.Now().Add(2*time.Second))
			require.True(t, ok, group)
			assert.Zero(t, slot.Delay, group)
		}
	})

	t.Run("a group is still held to its own limit inside a higher total", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(ruled(5)), 60, clock.Now())
		round := clock.Now().Add(2 * time.Second)

		assert.Equal(t, 4, reserveAll(th, policy, domain.DestinationGroupGmail, round), "six queued, four of Gmail's own limit")

		// Gmail stopped at its own limit, not the total's: Microsoft still has the fifth place.
		assert.Equal(t, 1, reserveAll(th, policy, domain.DestinationGroupMicrosoft, round))
		assert.Equal(t, 0, reserveAll(th, policy, domain.DestinationGroupYahoo, round), "the total of five is used up")
	})

	t.Run("a slowdown scales a group's limit, never the total", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		slowdown := domain.DestinationSlowdown{Group: domain.DestinationGroupGmail, Factor: 0.5, Until: clock.Now().Add(anHour)}
		policy := policyOf(t, providerWithThrottle(ruled(5), slowdown), 60, clock.Now())
		round := clock.Now().Add(2 * time.Second)

		assert.Equal(t, 2, reserveAll(th, policy, domain.DestinationGroupGmail, round), "ceil(4 * 0.5)")

		// The total is still the owner's five: 2 + 2 + 1 makes it, and the two groups left
		// have places of their own and no total place to use them in.
		assert.Equal(t, 2, reserveAll(th, policy, domain.DestinationGroupMicrosoft, round))
		assert.Equal(t, 1, reserveAll(th, policy, domain.DestinationGroupYahoo, round))
		assert.Equal(t, 0, reserveAll(th, policy, domain.DestinationGroupApple, round))
		assert.Equal(t, 0, reserveAll(th, policy, domain.DestinationGroupOther, round))
	})

	t.Run("a send that does not happen gives its total place back", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		policy := policyOf(t, providerWithThrottle(ruled(1)), 60, clock.Now())

		gmail, ok := th.Reserve(key, key, policy, domain.DestinationGroupGmail, "", clock.Now())
		require.True(t, ok)
		_, ok = th.Reserve(key, key, policy, domain.DestinationGroupOther, "", clock.Now().Add(2*time.Second))
		assert.False(t, ok, "the total's one place is held, though Other's own window is empty")

		th.Cancel(gmail)

		other, ok := th.Reserve(key, key, policy, domain.DestinationGroupOther, "", clock.Now())
		require.True(t, ok)
		assert.Zero(t, other.Delay, "the place is free again, not a window away")
	})
}
