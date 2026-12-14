package domain

// Round 9, point 2 (way E): the burst of the gate belongs to the control inbox. A person's start is made only when the excess after it is nothing (one each
// 15 seconds at 4 a minute), so the burst is free whenever a person's "invalid" has just come back, and the control asked after it may use it, up to the gate's
// own limit and no further: the gate never answers 429 for it by design. The start it makes leaves the excess at the burst, so a second one is refused by the
// replay itself and the next person waits until the bucket has drained.

import (
	"math/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailValidationBucket_TheBurstIsFreeForTheControlAfterAPerson(t *testing.T) {
	for name, c := range map[string]struct {
		starts  []float64
		now     float64
		person  bool // a person's start
		control bool // another control (the limit it always had)
		gate    bool // the control after an "invalid"
	}{
		"the first start of a quiet bucket, an instant control":   {[]float64{0}, 0, false, false, true},
		"the first start, 0.4 s after it":                         {[]float64{0}, 0.4, false, false, true},
		"the first start, 1.7 s after it":                         {[]float64{0}, 1.7, false, true, true},
		"a person after a quiet gap leaves the burst free: 0.4 s": {[]float64{0, 30}, 30.4, false, false, true},
		"a steady pace, a person each 15.2 s, 0.4 s after one":    {[]float64{0, 15.2, 30.4, 45.6}, 46, false, false, true},
		"a steady pace, 1.7 s after one":                          {[]float64{0, 15.2, 30.4, 45.6}, 47.3, false, true, true},
		"a person is made to wait a whole interval":               {[]float64{0}, 15, false, true, true},
		"the interval is over":                                    {[]float64{0}, 15.2, true, true, true},
	} {
		starts := toTimes(c.starts)
		now := bucketAt(c.now)
		assert.Equal(t, c.person, EmailValidationBucketAllows(starts, 4, now), name+": a person")
		assert.Equal(t, c.control, EmailValidationBucketAllowsControl(starts, 4, now), name+": another control")
		assert.Equal(t, c.gate, EmailValidationBucketAllowsAtTheGate(starts, 4, now), name+": the control after an invalid")
		if c.person {
			assert.True(t, EmailValidationBucketAllowsControl(starts, 4, now), name+": what a person may do, a control may")
		}
	}
}

// The start the control makes is an ordinary start of the replay: a second one while it is not repaid is refused, and the next person waits until the bucket
// has drained, one interval more than after a person's start alone.
func TestEmailValidationBucket_ASecondBorrowWhileOneIsUnrepaidIsRefused(t *testing.T) {
	starts := toTimes([]float64{0, 0}) // a person's start and the control that used the burst at once
	for _, second := range []float64{0, 1, 5, 10, 14} {
		assert.False(t, EmailValidationBucketAllowsAtTheGate(starts, 4, bucketAt(second)), "no second borrow %.0f s after the first", second)
		assert.False(t, EmailValidationBucketAllows(starts, 4, bucketAt(second)), "and nobody's start")
	}
	assert.True(t, EmailValidationBucketAllowsAtTheGate(starts, 4, bucketAt(15.2)), "repaid after an interval")
	assert.False(t, EmailValidationBucketAllows(starts, 4, bucketAt(15.2)), "a person still waits: his start must leave nothing")
	opens := EmailValidationBucketOpensAt(starts, 4, bucketAt(0))
	assert.InDelta(t, 30.3, opens.Sub(bucketEpoch).Seconds(), 0.05, "the next person comes one interval later than after a person's start alone (15.2 s)")
}

// Ten thousand random arrivals through the gate's own algorithm: persons by the person's rule, controls by their own and after an "invalid" by the gate's
// limit. The gate refuses none of the starts when they arrive where the replay put them.
func TestEmailValidationBucket_NoStartIsRefusedByTheGateWhoeverMakesIt(t *testing.T) {
	rng := rand.New(rand.NewSource(14122026))
	gate := newNginxGate(4)
	var starts []time.Time
	now := bucketEpoch
	made := map[string]int{}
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
		kind := []string{"person", "control", "gate"}[rng.Intn(3)]
		allowed := map[string]func([]time.Time, int, time.Time) bool{
			"person": EmailValidationBucketAllows, "control": EmailValidationBucketAllowsControl, "gate": EmailValidationBucketAllowsAtTheGate,
		}[kind]
		if !allowed(starts, 4, now) {
			continue
		}
		require.True(t, gate.allow(now.Sub(bucketEpoch).Milliseconds()), "the gate refused a %s's start at arrival %d", kind, arrival)
		starts = append(starts, now)
		made[kind]++
	}
	assert.Greater(t, made["person"], 100)
	assert.Greater(t, made["control"], 100)
	assert.Greater(t, made["gate"], 100)
}
