package queue

import (
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewIntegrationRateLimiter(t *testing.T) {
	limiter := NewIntegrationRateLimiter()

	require.NotNil(t, limiter)
	// Should have empty stats initially
	stats := limiter.GetStats()
	assert.Empty(t, stats)
}

func TestIntegrationRateLimiter_ConfiguredRate(t *testing.T) {
	t.Run("a new integration starts at its configured rate, one token at a time", func(t *testing.T) {
		irl := NewIntegrationRateLimiter()

		assert.Equal(t, 60, irl.EffectivePerMinute("integration-1", 60))
		assert.InDelta(t, 1.0, irl.GetCurrentRate("integration-1"), 0.001)
		assert.Equal(t, 1, irl.GetStats()["integration-1"].Burst)
	})

	t.Run("an edited rate applies at once", func(t *testing.T) {
		irl := NewIntegrationRateLimiter()

		irl.EffectivePerMinute("integration-1", 60)
		assert.Equal(t, 120, irl.EffectivePerMinute("integration-1", 120))
		assert.InDelta(t, 2.0, irl.GetCurrentRate("integration-1"), 0.001)
	})

	t.Run("enforces minimum rate of 1 per minute", func(t *testing.T) {
		irl := NewIntegrationRateLimiter()

		assert.Equal(t, 1, irl.EffectivePerMinute("zero", 0))
		assert.Equal(t, 1, irl.EffectivePerMinute("negative", -100))
		assert.InDelta(t, 1.0/60.0, irl.GetCurrentRate("zero"), 0.0001)
	})

	t.Run("handles high rate correctly", func(t *testing.T) {
		irl := NewIntegrationRateLimiter()

		assert.Equal(t, 6000, irl.EffectivePerMinute("integration-1", 6000))
		assert.InDelta(t, 100.0, irl.GetCurrentRate("integration-1"), 0.001)
	})

	t.Run("a rate that does not divide by 60 is reported as configured", func(t *testing.T) {
		irl := NewIntegrationRateLimiter()

		assert.Equal(t, 29, irl.EffectivePerMinute("integration-1", 29))
	})
}

func TestIntegrationRateLimiter_TokenDueBy(t *testing.T) {
	irl := NewIntegrationRateLimiter()
	now := time.Now()
	assert.True(t, irl.TokenDueBy("integ", 60, now), "a new limiter has its token now")

	_, ok := irl.ReserveBefore("integ", 60, now.Add(time.Second))
	require.True(t, ok)
	// 60/min: the next token is a second after the one just taken.
	assert.False(t, irl.TokenDueBy("integ", 60, now.Add(500*time.Millisecond)))
	assert.True(t, irl.TokenDueBy("integ", 60, now.Add(1100*time.Millisecond)))

	// Had a check taken the next token, the one after would be two seconds away.
	slot, ok := irl.ReserveBefore("integ", 60, now.Add(1500*time.Millisecond))
	require.True(t, ok, "the checks took nothing")
	assert.LessOrEqual(t, slot.Delay, 1100*time.Millisecond)
}

// reserveConcurrently has several callers take a token at once from the limiter, at 600 a minute (one every 100ms), and returns the delays they
// were given, sorted.
func reserveConcurrently(t *testing.T, irl *IntegrationRateLimiter, now func() time.Time) []time.Duration {
	t.Helper()
	deadline := now().Add(time.Minute)

	const callers = 10
	delays := make([]time.Duration, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			slot, ok := irl.ReserveBefore("integration-1", 600, deadline) // one every 100ms
			assert.True(t, ok)
			assert.NotNil(t, slot.Reservation)
			delays[i] = slot.Delay
		}(i)
	}
	wg.Wait()

	sorted := append([]time.Duration(nil), delays...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	return sorted
}

// reserveRefusedAndGivenBack takes tokens at 60 a minute with a deadline of 1.5 seconds, until the one that falls due at two seconds is refused,
// asserts that the refused one is given back, and returns the delays of the first, the second and the token offered again.
func reserveRefusedAndGivenBack(t *testing.T, irl *IntegrationRateLimiter, now func() time.Time) (first, second, next time.Duration) {
	t.Helper()
	deadline := now().Add(1500 * time.Millisecond)

	// 60/min: tokens at 0s and 1s fall within the deadline, the one at 2s does not.
	firstSlot, ok := irl.ReserveBefore("integration-1", 60, deadline)
	require.True(t, ok)
	secondSlot, ok := irl.ReserveBefore("integration-1", 60, deadline)
	require.True(t, ok)

	refused, ok := irl.ReserveBefore("integration-1", 60, deadline)
	assert.False(t, ok)
	assert.Nil(t, refused.Reservation)
	assert.Zero(t, refused.Delay)

	// The refused token was cancelled, so the next caller is offered the same one
	// rather than the one after it.
	nextSlot, ok := irl.ReserveBefore("integration-1", 60, now().Add(time.Minute))
	require.True(t, ok)
	return firstSlot.Delay, secondSlot.Delay, nextSlot.Delay
}

// TestIntegrationRateLimiter_ReserveBefore checks which tokens are given and refused, and the delay of every slot, on the limiter's own
// clock moved by hand: nothing here waits for the real clock, so every delay is exact. The same limiter on the real clock is
// TestIntegrationRateLimiter_ReserveBefore_Timing, which runs only when asked (the cost-tests switch).
func TestIntegrationRateLimiter_ReserveBefore(t *testing.T) {
	t.Run("concurrent callers get tokens spaced by the rate", func(t *testing.T) {
		irl, clock := newClockedLimiter()

		sorted := reserveConcurrently(t, irl, clock.Now)

		// The clock stands still, so the first caller has the banked token and each next one falls due one interval after the one before.
		assert.Zero(t, sorted[0], "the first caller gets the banked token")
		for i := 1; i < len(sorted); i++ {
			assert.InDelta(t, float64(100*time.Millisecond), float64(sorted[i]-sorted[i-1]), float64(time.Microsecond),
				"each token comes one interval after the previous one: %v", sorted)
		}
	})

	t.Run("a token due after the deadline is refused and given back", func(t *testing.T) {
		irl, clock := newClockedLimiter()

		first, second, next := reserveRefusedAndGivenBack(t, irl, clock.Now)

		assert.Zero(t, first, "the first token is the banked one")
		assert.Equal(t, time.Second, second, "the second falls due an interval after the first")
		assert.Equal(t, 2*time.Second, next, "the token offered again is the one the refusal gave back, not the one after it")
	})
}

// TestIntegrationRateLimiter_ReserveBefore_Timing is the same limiter on the real clock, with the upper bounds on the delays of its slots (the
// real clock decides them, to within a few milliseconds); it prints the delays before it asserts. That every delay is at least its interval
// is asserted, on the clock moved by hand, in TestIntegrationRateLimiter_ReserveBefore.
func TestIntegrationRateLimiter_ReserveBefore_Timing(t *testing.T) {
	requireCostTests(t)

	t.Run("concurrent callers get tokens spaced by the rate", func(t *testing.T) {
		sorted := reserveConcurrently(t, NewIntegrationRateLimiter(), time.Now)

		t.Logf("delays of the concurrent callers, sorted: %v (bounds: the first under 10ms, then at most 110ms apart)", sorted)
		assert.Less(t, sorted[0], 10*time.Millisecond, "the first caller gets the banked token")
		for i := 1; i < len(sorted); i++ {
			assert.LessOrEqual(t, sorted[i]-sorted[i-1], 110*time.Millisecond, "each token comes one interval after the previous one")
		}
	})

	t.Run("a token due after the deadline is refused and given back", func(t *testing.T) {
		first, second, next := reserveRefusedAndGivenBack(t, NewIntegrationRateLimiter(), time.Now)

		t.Logf("delays of the first and second token and of the token offered again: %s, %s, %s (bounds: under 10ms, at most 1.02s, at most 2.05s)", first, second, next)
		assert.Less(t, first, 10*time.Millisecond)
		assert.LessOrEqual(t, second, time.Second+20*time.Millisecond)
		assert.LessOrEqual(t, next, 2*time.Second+50*time.Millisecond)
	})
}

func TestIntegrationRateLimiter_GetCurrentRate(t *testing.T) {
	t.Run("returns rate for known integration", func(t *testing.T) {
		irl := NewIntegrationRateLimiter()

		// Create a limiter first
		irl.EffectivePerMinute("integration-1", 120) // 2 per second

		rate := irl.GetCurrentRate("integration-1")
		assert.InDelta(t, 2.0, rate, 0.001)
	})

	t.Run("returns 0 for unknown integration", func(t *testing.T) {
		irl := NewIntegrationRateLimiter()

		rate := irl.GetCurrentRate("unknown-integration")
		assert.Equal(t, 0.0, rate)
	})
}

func TestIntegrationRateLimiter_GetStats(t *testing.T) {
	t.Run("returns stats for all limiters", func(t *testing.T) {
		irl := NewIntegrationRateLimiter()

		// Create multiple limiters
		irl.EffectivePerMinute("integration-1", 60)  // 1 per second
		irl.EffectivePerMinute("integration-2", 120) // 2 per second
		irl.EffectivePerMinute("integration-3", 180) // 3 per second

		stats := irl.GetStats()

		assert.Len(t, stats, 3)

		// Check integration-1 stats
		stat1, ok := stats["integration-1"]
		require.True(t, ok)
		assert.InDelta(t, 1.0, stat1.RatePerSecond, 0.001)
		assert.InDelta(t, 60.0, stat1.RatePerMinute, 0.1)
		assert.Equal(t, 1, stat1.Burst)

		// Check integration-2 stats
		stat2, ok := stats["integration-2"]
		require.True(t, ok)
		assert.InDelta(t, 2.0, stat2.RatePerSecond, 0.001)
		assert.InDelta(t, 120.0, stat2.RatePerMinute, 0.1)

		// Check integration-3 stats
		stat3, ok := stats["integration-3"]
		require.True(t, ok)
		assert.InDelta(t, 3.0, stat3.RatePerSecond, 0.001)
	})

	t.Run("returns empty map when no limiters", func(t *testing.T) {
		irl := NewIntegrationRateLimiter()

		stats := irl.GetStats()
		assert.Empty(t, stats)
	})
}

func TestIntegrationRateLimiter_Clear(t *testing.T) {
	t.Run("removes all limiters", func(t *testing.T) {
		irl := NewIntegrationRateLimiter()

		// Create multiple limiters
		irl.EffectivePerMinute("integration-1", 60)
		irl.EffectivePerMinute("integration-2", 120)
		irl.EffectivePerMinute("integration-3", 180)

		// Verify they exist
		assert.Len(t, irl.GetStats(), 3)

		// Clear all
		irl.Clear()

		// Verify all removed
		assert.Empty(t, irl.GetStats())
	})

	t.Run("stats returns empty after clear", func(t *testing.T) {
		irl := NewIntegrationRateLimiter()

		irl.EffectivePerMinute("integration-1", 60)
		irl.Clear()

		stats := irl.GetStats()
		assert.Empty(t, stats)
	})
}

func TestIntegrationRateLimiter_Remove(t *testing.T) {
	t.Run("removes specific limiter", func(t *testing.T) {
		irl := NewIntegrationRateLimiter()

		// Create multiple limiters
		irl.EffectivePerMinute("integration-1", 60)
		irl.EffectivePerMinute("integration-2", 120)
		irl.EffectivePerMinute("integration-3", 180)

		// Remove one
		irl.Remove("integration-2")

		// Verify only integration-2 is removed
		stats := irl.GetStats()
		assert.Len(t, stats, 2)
		_, ok1 := stats["integration-1"]
		assert.True(t, ok1)
		_, ok2 := stats["integration-2"]
		assert.False(t, ok2)
		_, ok3 := stats["integration-3"]
		assert.True(t, ok3)
	})

	t.Run("no-op for unknown integration", func(t *testing.T) {
		irl := NewIntegrationRateLimiter()

		// Create a limiter
		irl.EffectivePerMinute("integration-1", 60)

		// Remove unknown - should not panic or affect existing
		irl.Remove("unknown-integration")

		stats := irl.GetStats()
		assert.Len(t, stats, 1)
	})
}

func TestIntegrationRateLimiter_ConcurrentAccess(t *testing.T) {
	t.Run("handles concurrent limiter creation safely", func(t *testing.T) {
		irl := NewIntegrationRateLimiter()

		var wg sync.WaitGroup
		numGoroutines := 100
		integrationID := "integration-1"

		wg.Add(numGoroutines)
		for i := 0; i < numGoroutines; i++ {
			go func(rate int) {
				defer wg.Done()
				assert.Positive(t, irl.EffectivePerMinute(integrationID, rate))
			}(60 + i)
		}
		wg.Wait()

		// Should have exactly one limiter
		stats := irl.GetStats()
		assert.Len(t, stats, 1)
	})

	t.Run("handles concurrent access to different integrations", func(t *testing.T) {
		irl := NewIntegrationRateLimiter()

		var wg sync.WaitGroup
		numGoroutines := 50

		wg.Add(numGoroutines)
		for i := 0; i < numGoroutines; i++ {
			go func(idx int) {
				defer wg.Done()
				integrationID := string(rune('A' + idx%26))
				assert.Positive(t, irl.EffectivePerMinute(integrationID, 60+idx))
			}(i)
		}
		wg.Wait()

		// Should have up to 26 unique limiters (A-Z)
		stats := irl.GetStats()
		assert.LessOrEqual(t, len(stats), 26)
		assert.Greater(t, len(stats), 0)
	})
}

func TestRateLimiterStats(t *testing.T) {
	t.Run("contains expected fields", func(t *testing.T) {
		stats := RateLimiterStats{
			RatePerSecond:   2.5,
			RatePerMinute:   150.0,
			TokensAvailable: 0.5,
			Burst:           1,
		}

		assert.Equal(t, 2.5, stats.RatePerSecond)
		assert.Equal(t, 150.0, stats.RatePerMinute)
		assert.Equal(t, 0.5, stats.TokensAvailable)
		assert.Equal(t, 1, stats.Burst)
	})
}
