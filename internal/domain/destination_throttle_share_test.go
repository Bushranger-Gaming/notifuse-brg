package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestShareLimits_RoundTheWayTheThrottleDoes(t *testing.T) {
	for _, tc := range []struct {
		name        string
		limit       int
		pct         float64
		day, window int
	}{
		{"35% of 20 is 7 and not 8", 20, 35, 7, 7},
		{"7% of 100 is 7 although 100 * 0.07 is 7.000000000000001", 100, 7, 7, 7},
		{"40% of 480", 480, 40, 192, 192},
		{"40% of 60", 60, 40, 24, 24},
		{"40% of 5: the window rounds up", 5, 40, 2, 2},
		{"40% of 8 is 3.2: the day rounds down, the window up", 8, 40, 3, 4},
		{"a share too small for one place still has one in the day", 1, 10, 1, 1},
		{"0% is nothing at all", 480, 0, 0, 0},
		{"100% is the whole limit", 480, 100, 480, 480},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.day, ShareDayLimit(tc.limit, tc.pct), "the day")
			assert.Equal(t, tc.window, ShareWindowLimit(tc.limit, tc.pct), "the window")
		})
	}
	assert.Equal(t, 0, ShareWindowLimit(0, 40), "no limit to take a share of")

	// A share that comes from a ratio (the integration's 7 of 100 and 29 of 100) is a float a hair off
	// the whole percent: it must not move a limit by one.
	seven, twentyNine := 0.07, 0.29
	above, below := seven*100, twentyNine*100
	assert.Greater(t, above, 7.0)
	assert.Less(t, below, 29.0)
	assert.Equal(t, 7, ShareWindowLimit(100, above), "7.000000000000001 does not round up to 8")
	assert.Equal(t, 29, ShareDayLimit(100, below), "28.999999999999996 does not round down to 28")
}

func TestThrottleSettings_GroupRatio(t *testing.T) {
	handSet := func(mutate func(*ThrottleSettings)) *ThrottleSettings {
		settings := &ThrottleSettings{Enabled: true, PerDestination: true, MaxPerWindow: 5, WindowSeconds: 900,
			GroupLimits: map[DestinationGroup]int{DestinationGroupMicrosoft: 2, DestinationGroupGmail: 5, DestinationGroupYahoo: 7}}
		if mutate != nil {
			mutate(settings)
		}
		return settings
	}
	ratio, ok := handSet(nil).GroupRatio(DestinationGroupMicrosoft)
	assert.True(t, ok)
	assert.Equal(t, 0.4, ratio, "2 of 5")

	_, ok = handSet(nil).GroupRatio(DestinationGroupGmail)
	assert.False(t, ok, "5 of 5 is no share")
	_, ok = handSet(nil).GroupRatio(DestinationGroupApple)
	assert.False(t, ok, "a group with no limit of its own takes the window's total: no share")

	var nilSettings *ThrottleSettings
	_, ok = nilSettings.GroupRatio(DestinationGroupMicrosoft)
	assert.False(t, ok, "no throttle")
	_, ok = handSet(func(s *ThrottleSettings) { s.Enabled = false }).GroupRatio(DestinationGroupMicrosoft)
	assert.False(t, ok, "a throttle that is off")
	_, ok = handSet(func(s *ThrottleSettings) { s.PerDestination = false }).GroupRatio(DestinationGroupMicrosoft)
	assert.False(t, ok, "not per destination")
	_, ok = handSet(func(s *ThrottleSettings) { s.WindowSeconds = 7 }).GroupRatio(DestinationGroupMicrosoft)
	assert.False(t, ok, "a throttle that does not validate is ignored")
}
