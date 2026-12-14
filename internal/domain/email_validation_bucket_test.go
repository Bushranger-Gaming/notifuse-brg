package domain

import (
	"math/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nginxGate is the algorithm of nginx's limit_req (ngx_http_limit_req_lookup) with burst=1 and nodelay, written out as the module has it: the rate is
// requests a minute in thousandths of a request a second, rounded down; the excess in thousandths; a request that is refused leaves the state as it
// was. A new key starts at 0.
type nginxGate struct {
	rate, burst int64
	excess      int64
	last        int64 // ms
	known       bool
}

func newNginxGate(perMinute int) *nginxGate {
	return &nginxGate{rate: int64(perMinute) * 1000 / 60, burst: 1000}
}

func (g *nginxGate) allow(nowMs int64) bool {
	if !g.known {
		g.known, g.excess, g.last = true, 0, nowMs
		return true
	}
	ms := nowMs - g.last
	if ms < -60000 {
		ms = 1
	}
	if ms < 0 {
		ms = -ms
	}
	excess := g.excess - g.rate*ms/1000 + 1000
	if excess < 0 {
		excess = 0
	}
	if excess > g.burst {
		return false
	}
	g.excess, g.last = excess, nowMs
	return true
}

var bucketEpoch = time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

func bucketAt(seconds float64) time.Time {
	return bucketEpoch.Add(time.Duration(seconds * float64(time.Second)))
}

// The table: what the bucket says to a person's start at a pace of 4 a minute (a gate of 4r/m, burst 1). The burst belongs to the control inbox: a
// person's start is made only when the excess after it is nothing, so one start each 15 seconds, and the first start of a quiet bucket is followed by the next
// person a whole interval later.
func TestEmailValidationBucket_Table(t *testing.T) {
	for name, c := range map[string]struct {
		starts []float64
		pace   int
		now    float64
		allows bool
		opens  float64 // seconds
	}{
		"no start yet":                       {nil, 4, 0, true, 0},
		"one start, the same second":         {[]float64{0}, 4, 0, false, 15.152},
		"one start, 15 seconds on":           {[]float64{0}, 4, 15, false, 15.152},
		"one start, 16 seconds on":           {[]float64{0}, 4, 16, true, 16},
		"two a second apart, now":            {[]float64{0, 1}, 4, 1, false, 30.304},
		"two a second apart, 30 seconds on":  {[]float64{0, 1}, 4, 30, false, 30.304},
		"two a second apart, 31 seconds on":  {[]float64{0, 1}, 4, 31, true, 31},
		"three within eight seconds":         {[]float64{0, 3, 6}, 4, 8, false, 45.455},
		"a long quiet gap forgets the burst": {[]float64{0, 1, 2}, 4, 300, true, 300},
		"one a minute: the second waits":     {[]float64{0}, 1, 4, false, 62.5},
		"one a minute: the third waits more": {[]float64{0, 4}, 1, 5, false, 125},
	} {
		now := bucketAt(c.now)
		assert.Equal(t, c.allows, EmailValidationBucketAllows(toTimes(c.starts), c.pace, now), name)
		opens := EmailValidationBucketOpensAt(toTimes(c.starts), c.pace, now)
		assert.InDelta(t, c.opens, opens.Sub(bucketEpoch).Seconds(), 0.05, name+": opens")
		if len(c.starts) > 0 {
			assert.True(t, EmailValidationBucketAllows(toTimes(c.starts), c.pace, opens), name+": allowed at the moment it says")
			if opens.After(now) {
				assert.False(t, EmailValidationBucketAllows(toTimes(c.starts), c.pace, opens.Add(-time.Millisecond)), name+": and not a millisecond before")
			}
		}
	}
}

func toTimes(seconds []float64) []time.Time {
	out := make([]time.Time, len(seconds))
	for i, s := range seconds {
		out[i] = bucketAt(s)
	}
	return out
}

// Ten thousand random arrivals through the bucket and through the gate's own algorithm: no start of ours is refused by it. Our pace is the gate's, or
// lower (a server asked 1 to 4 a minute behind a gate of 4), arrivals come in bursts and in gaps, and the way to the gate has a jitter that stays
// inside the margin that is kept back for it.
func TestEmailValidationBucket_NoStartOfOursIsRefusedByTheGate(t *testing.T) {
	for gatePace := 1; gatePace <= 16; gatePace++ {
		for pace := 1; pace <= gatePace; pace++ {
			for _, jitter := range []time.Duration{0, 100 * time.Millisecond} {
				if gatePace != 4 && pace != gatePace {
					continue // the gate of the checker is 4 a minute; the others are the gate at our own pace (a router with checkers behind)
				}
				rng := rand.New(rand.NewSource(int64(gatePace*100 + pace)))
				gate := newNginxGate(gatePace)
				var starts []time.Time
				now := bucketEpoch
				starts10 := 0
				for arrival := 0; arrival < 10000; arrival++ {
					// bursts (a pass every 2 seconds asks again and again) and gaps
					switch rng.Intn(4) {
					case 0:
						now = now.Add(time.Duration(rng.Intn(500)) * time.Millisecond)
					case 1:
						now = now.Add(time.Duration(rng.Intn(5000)) * time.Millisecond)
					case 2:
						now = now.Add(time.Duration(rng.Intn(20000)) * time.Millisecond)
					default:
						now = now.Add(time.Duration(rng.Intn(120000)) * time.Millisecond)
					}
					window := starts
					for len(window) > 0 && now.Sub(window[0]) > EmailValidationBucketLookback {
						window = window[1:]
					}
					starts = window
					if !EmailValidationBucketAllows(starts, pace, now) {
						continue
					}
					starts = append(starts, now)
					starts10++
					arrives := now
					if jitter > 0 {
						arrives = now.Add(time.Duration(rng.Int63n(int64(jitter))))
					}
					require.True(t, gate.allow(arrives.Sub(bucketEpoch).Milliseconds()),
						"a start of ours was refused by the gate: our pace %d, the gate's %d, jitter %s, arrival %d at %s", pace, gatePace, jitter, arrival, now.Sub(bucketEpoch))
				}
				require.Greater(t, starts10, 100, "starts were made")
			}
		}
	}
}

// A rolling count of four in any 60 seconds is NOT the gate: three starts within eight seconds are let through by it, and the gate refuses the third.
func TestEmailValidationBucket_TheRollingCountIsRefusedWhereTheBucketIsNot(t *testing.T) {
	gate := newNginxGate(4)
	var starts []time.Time
	for _, s := range []float64{0, 3, 6} {
		starts = append(starts, bucketAt(s))
	}
	// Three within eight seconds: a count of four in a minute lets the third through, and the gate does not.
	assert.True(t, gate.allow(0))
	assert.True(t, gate.allow(3000))
	assert.False(t, gate.allow(6000), "the gate refuses the third start within eight seconds")
	assert.False(t, EmailValidationBucketAllows(starts[:2], 4, bucketAt(6)), "and the bucket does not make it")
}

// The pace the bucket uses is the slot's own: out of range reads as 4, as everywhere.
func TestEmailValidationBucket_PaceOutOfRangeReadsAsFour(t *testing.T) {
	starts := toTimes([]float64{0, 1})
	assert.Equal(t, EmailValidationBucketOpensAt(starts, 4, bucketAt(1)), EmailValidationBucketOpensAt(starts, 0, bucketAt(1)))
	assert.Equal(t, EmailValidationBucketOpensAt(starts, 4, bucketAt(1)), EmailValidationBucketOpensAt(starts, 99, bucketAt(1)))
}
