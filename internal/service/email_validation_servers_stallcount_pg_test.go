package service_test

// Round 6, G2: a check that stalled reached a mail server (or waited on one), so it keeps its place in the day's count of checks: it is not given back as a
// check that never started. What is given back is what never reached one: a 429 of the checker's own gate, and a checker that could not be reached. Real
// PostgreSQL, the real worker, a fake checker.

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRest_G2_AStalledCheckKeepsItsCountOfTheDay(t *testing.T) {
	for name, c := range map[string]struct {
		people []string
		slow   bool
	}{
		"an invalid that came back after 13 seconds": {[]string{"invalid1@gmail.com", "invalid2@icloud.com"}, true},
		"a check that got no answer at all":          {[]string{"timeout1@gmail.com", "timeout2@icloud.com"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			b := newMultiBed(t, 1, defaultEvSettings())
			b.controlsGood()
			if c.slow {
				b.stallsOf(1, func(string) bool { return true })
			}
			b.upload("stalls", c.people...)
			// The first stall, then the second, which rests the server: each is a check that was asked, and counts.
			b.runOn([]int{1}, 1, 20*time.Second, nil)
			assert.Equal(t, 1, b.gateOf(1).ProbesToday, "the first stall keeps its count")
			b.runOn([]int{1}, 1, 20*time.Second, nil)
			rest, _ := b.restOf(1)
			require.NotNil(t, rest, "the second stall rests the server\n%s", b.log.text())
			assert.Equal(t, 2, b.gateOf(1).ProbesToday, "and so does the one that began the rest")
		})
	}

	// What never reached a mail server is still given back: the gate of the checker itself (429).
	b := newMultiBed(t, 1, defaultEvSettings())
	b.controlsGood()
	b.probes[1].gate = func(string, time.Time) bool { return false }
	b.upload("gate", "person1@gmail.com")
	b.runOn([]int{1}, 1, 20*time.Second, nil)
	require.Positive(t, b.probes[1].gated, "the checker's gate answered 429")
	assert.Zero(t, b.gateOf(1).ProbesToday, "a 429 is given back: nothing was asked of any mail server")
}
