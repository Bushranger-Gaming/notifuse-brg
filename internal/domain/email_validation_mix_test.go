package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEmailValidationMixCounts_Allowed(t *testing.T) {
	for _, c := range []struct {
		name string
		in   EmailValidationMixCounts
		want int
	}{
		{"nobody has been decided yet", EmailValidationMixCounts{Pending: 14535, Unchecked: 449, Ready: 449}, 0},
		{"a tenth is decided, a tenth joins", EmailValidationMixCounts{Decided: 100, Pending: 900, Unchecked: 50, Ready: 50}, 5},
		{"rounded down", EmailValidationMixCounts{Decided: 199, Pending: 801, Unchecked: 50, Ready: 50}, 9},
		{"those who joined count", EmailValidationMixCounts{Decided: 200, Pending: 800, Unchecked: 50, Ready: 45}, 5},
		{"an import from before: more have joined than would now", EmailValidationMixCounts{Decided: 100, Pending: 900, Unchecked: 50, Ready: 10}, 0},
		{"nobody is left to check", EmailValidationMixCounts{Decided: 1000, Unchecked: 50, Ready: 7}, 7},
		{"only a provider that stands still is left", EmailValidationMixCounts{Decided: 1000, Still: 300, Unchecked: 50, Ready: 7}, 7},
		{"a file of people nobody can check", EmailValidationMixCounts{Unchecked: 50, Ready: 50}, 50},
		{"nobody checked yet, and everybody who needs a check stands still", EmailValidationMixCounts{Still: 300, Unchecked: 50, Ready: 50}, 0},
		{"nobody is ready", EmailValidationMixCounts{Decided: 10, Unchecked: 50}, 0},
	} {
		assert.Equal(t, c.want, c.in.Allowed(), c.name)
	}
}

// A file like the one of 12 Dec 2026: 14,984 people, 449 of them at a provider nobody can check. One in
// six is rejected. The unchecked people are spread over the whole run: none at the start, never more
// than a person ahead of the checked ones' share, and no lump at the end.
func TestEmailValidationMixCounts_AFileOf14984IsSpreadEvenly(t *testing.T) {
	const unchecked, toCheck = 449, 14984 - 449
	joined, passed, last, longest := 0, 0, 0, 0
	for decided := 1; decided <= toCheck; decided++ {
		if decided%6 != 0 {
			passed++
		}
		n := EmailValidationMixCounts{Decided: decided, Pending: toCheck - decided, Unchecked: unchecked, Ready: unchecked - joined}.Allowed()
		assert.LessOrEqual(t, n, 1, "one at a time at %d", decided)
		joined += n
		assert.LessOrEqual(t, joined*toCheck, unchecked*decided, "never a larger share than of the checked ones")
		if n > 0 {
			longest, last = max(longest, decided-last), decided
		}
		if decided == 10 {
			assert.Zero(t, joined, "none at the start")
		}
	}
	assert.Equal(t, unchecked, joined)
	assert.LessOrEqual(t, longest, toCheck/unchecked+1, "the checked people between two of them")
	assert.InDelta(t, 0.036, float64(joined)/float64(joined+passed), 0.001)
}
