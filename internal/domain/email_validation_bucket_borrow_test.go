package domain

// Round 9, point 2 (way E, the narrow borrow): the control inbox asked after a person's "invalid" may take the start that the bucket refuses only for the
// 0.05 of a start it keeps back for the way to the gate: never beyond the gate's own limit (excess at most the burst), so the gate never answers 429 for it by
// design, and a start borrowed leaves the excess where the replay itself refuses a second one and pushes the next start of anybody until it has drained.

import (
	"math/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailValidationBucket_TheBorrowTakesTheMarginAndNothingMore(t *testing.T) {
	for name, c := range map[string]struct {
		starts []float64
		now    float64
		normal bool // the start the bucket allows
		gate   bool // the start the gate's own limit allows (the borrow)
	}{
		"a full bucket, an instant control after the first start": {[]float64{0}, 0, false, true},
		"a full bucket, 0.4 s after the first start":              {[]float64{0}, 0.4, false, true},
		"a full bucket, 1.7 s after the first start":              {[]float64{0}, 1.7, true, true},
		"after a long quiet gap a person's start leaves it full":  {[]float64{0, 30}, 30.4, false, true},
		"the second of a pair has used the burst: 0.4 s":          {[]float64{0, 1}, 1.4, false, false},
		"the second of a pair has used the burst: 1.7 s":          {[]float64{0, 1}, 2.7, false, false},
		"a steady pace, 15.9 s apart, 0.4 s after a start":        {[]float64{0, 1, 16.91}, 17.31, false, false},
		"a steady pace, 15.9 s apart, 1.7 s after a start":        {[]float64{0, 1, 16.91}, 18.61, false, false},
	} {
		starts := toTimes(c.starts)
		now := bucketAt(c.now)
		assert.Equal(t, c.normal, EmailValidationBucketAllows(starts, 4, now), name+": the bucket")
		assert.Equal(t, c.gate, EmailValidationBucketAllowsAtTheGate(starts, 4, now), name+": the gate's own limit")
		if c.normal {
			assert.True(t, EmailValidationBucketAllowsAtTheGate(starts, 4, now), name+": what the bucket allows the gate allows")
		}
	}
}

// A borrowed start is an ordinary start of the replay: while it is not repaid a second borrow is refused (the excess is above the burst), and the next
// start of anybody waits until the bucket has drained, one interval after the borrow.
func TestEmailValidationBucket_ASecondBorrowWhileOneIsUnrepaidIsRefused(t *testing.T) {
	starts := toTimes([]float64{0, 0}) // a person's first start and the control that borrowed the margin at once
	for _, second := range []float64{0, 1, 5, 10, 14} {
		assert.False(t, EmailValidationBucketAllowsAtTheGate(starts, 4, bucketAt(second)), "no second borrow %.0f s after the first", second)
		assert.False(t, EmailValidationBucketAllows(starts, 4, bucketAt(second)), "and nobody's start")
	}
	assert.True(t, EmailValidationBucketAllowsAtTheGate(starts, 4, bucketAt(15.2)), "repaid after an interval")
	assert.False(t, EmailValidationBucketAllows(starts, 4, bucketAt(15.2)), "the margin still holds for an ordinary start")
	assert.True(t, EmailValidationBucketAllows(starts, 4, bucketAt(16)))
	opens := EmailValidationBucketOpensAt(starts, 4, bucketAt(0))
	assert.InDelta(t, 15.91, opens.Sub(bucketEpoch).Seconds(), 0.05, "the next start of anybody is one interval after the borrow, as it is after any start")
}

// A borrow is never refused by the gate's own algorithm when it arrives where the replay put it: ten thousand random arrivals, every control that is asked
// after a person's start goes through the borrow, and the gate (nginx's limit_req written out) refuses none of the starts.
func TestEmailValidationBucket_NoBorrowedStartIsRefusedByTheGate(t *testing.T) {
	rng := rand.New(rand.NewSource(14122026))
	gate := newNginxGate(4)
	var starts []time.Time
	now := bucketEpoch
	borrowed, ordinary := 0, 0
	for arrival := 0; arrival < 10000; arrival++ {
		switch rng.Intn(4) {
		case 0:
			now = now.Add(time.Duration(rng.Intn(800)) * time.Millisecond)
		case 1:
			now = now.Add(time.Duration(rng.Intn(5000)) * time.Millisecond)
		case 2:
			now = now.Add(time.Duration(rng.Intn(20000)) * time.Millisecond)
		default:
			now = now.Add(time.Duration(rng.Intn(300000)) * time.Millisecond)
		}
		for len(starts) > 0 && now.Sub(starts[0]) > EmailValidationBucketLookback {
			starts = starts[1:] // what the slot keeps: the starts of its lookback
		}
		borrow := rng.Intn(3) == 0
		switch {
		case EmailValidationBucketAllows(starts, 4, now):
			ordinary++
		case borrow && EmailValidationBucketAllowsAtTheGate(starts, 4, now):
			borrowed++
		default:
			continue
		}
		require.True(t, gate.allow(now.Sub(bucketEpoch).Milliseconds()), "the gate refused a start of ours at arrival %d", arrival)
		starts = append(starts, now)
	}
	assert.Greater(t, borrowed, 100, "the borrow was used")
	assert.Greater(t, ordinary, 1000)
}
