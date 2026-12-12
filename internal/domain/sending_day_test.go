package domain

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func utcAt(month time.Month, day, hour, minute, second int) time.Time {
	return time.Date(2026, month, day, hour, minute, second, 0, time.UTC)
}

func TestSendingDayIsTheUTCDay(t *testing.T) {
	schedule := utcDayRules().SendingDay()
	cases := []struct {
		at    time.Time
		start time.Time
	}{
		{utcAt(12, 12, 0, 0, 0), utcAt(12, 12, 0, 0, 0)},
		{utcAt(12, 11, 23, 59, 59), utcAt(12, 11, 0, 0, 0)},
		// nothing turns at 14:00Z.
		{utcAt(12, 11, 14, 0, 0), utcAt(12, 11, 0, 0, 0)},
		{utcAt(12, 11, 13, 59, 59), utcAt(12, 11, 0, 0, 0)},
		{utcAt(7, 1, 0, 0, 0), utcAt(7, 1, 0, 0, 0)},
	}
	for _, c := range cases {
		assert.Equal(t, c.start, schedule.DayStart(c.at), c.at.String())
		assert.Equal(t, c.start.Add(24*time.Hour), schedule.NextDayStart(c.at), c.at.String())
	}
	assert.Equal(t, "2026-12-11", DayKey(schedule.DayStart(utcAt(12, 11, 14, 0, 0))))
}

func TestSendingDayResetTime(t *testing.T) {
	rules := utcDayRules()
	rules.SendingDayResetUTC = "06:30"
	require.NoError(t, rules.Validate())
	schedule := rules.SendingDay()
	assert.Equal(t, utcAt(12, 11, 6, 30, 0), schedule.DayStart(utcAt(12, 11, 6, 30, 0)))
	assert.Equal(t, utcAt(12, 10, 6, 30, 0), schedule.DayStart(utcAt(12, 11, 6, 29, 59)))
	assert.Equal(t, utcAt(12, 11, 6, 30, 0), schedule.DayStart(utcAt(12, 11, 23, 0, 0)))
	assert.Equal(t, utcAt(12, 12, 6, 30, 0), schedule.NextDayStart(utcAt(12, 11, 23, 0, 0)))
	assert.Equal(t, "2026-12-10", DayKey(schedule.DayStart(utcAt(12, 11, 0, 30, 0))))
}

func TestSendingDayResetValidation(t *testing.T) {
	for _, good := range []string{"", "00:00", "06:30", "23:59"} {
		rules := utcDayRules()
		rules.SendingDayResetUTC = good
		assert.NoError(t, rules.Validate(), good)
	}
	for _, bad := range []string{"24:00", "6:30", "06:60", "0630", "midnight", "06:30:00", "6", "-1:00", "06:3"} {
		rules := utcDayRules()
		rules.SendingDayResetUTC = bad
		assert.Error(t, rules.Validate(), bad)
	}
	assert.Equal(t, "22:00", DefaultSendingRules().SendingDayResetUTC, "08:00 in Brisbane")
}

// A change counts from the next reset: the running day ends where the OLD reset ends it, no day
// is judged twice and none is skipped, and a day that is under way is never cut short.
func TestSendingDayResetChangeCountsFromTheNextReset(t *testing.T) {
	old := utcDayRules()
	next := utcDayRules()
	next.SendingDayResetUTC = "06:30"
	now := utcAt(12, 12, 10, 0, 0)
	saved, err := old.WithChange(next, now)
	require.NoError(t, err)
	require.NotNil(t, saved.SendingDayResetChange)
	assert.Equal(t, "00:00", saved.SendingDayResetChange.PreviousUTC)
	assert.Equal(t, utcAt(12, 13, 0, 0, 0), saved.SendingDayResetChange.EffectiveFrom)

	schedule := saved.SendingDay()
	// The running day ends at the old reset, not at 06:30 (which has passed today anyway).
	assert.Equal(t, utcAt(12, 12, 0, 0, 0), schedule.DayStart(now))
	assert.Equal(t, utcAt(12, 13, 0, 0, 0), schedule.NextDayStart(now))
	// The first day under the new reset begins at the old reset and runs to the second 06:30,
	// so two days never share a date; from then on the new reset.
	assert.Equal(t, utcAt(12, 13, 0, 0, 0), schedule.DayStart(utcAt(12, 13, 5, 0, 0)))
	assert.Equal(t, utcAt(12, 13, 0, 0, 0), schedule.DayStart(utcAt(12, 14, 6, 29, 59)))
	assert.Equal(t, utcAt(12, 14, 6, 30, 0), schedule.NextDayStart(utcAt(12, 13, 5, 0, 0)))
	assert.Equal(t, utcAt(12, 14, 6, 30, 0), schedule.DayStart(utcAt(12, 14, 6, 30, 0)))
	assert.Equal(t, utcAt(12, 15, 6, 30, 0), schedule.NextDayStart(utcAt(12, 14, 6, 30, 0)))

	// Every instant belongs to exactly one day, the days follow each other without a gap, and
	// no two days share a date.
	seen := map[string]time.Time{}
	var last time.Time
	for at := utcAt(12, 10, 0, 0, 0); at.Before(utcAt(12, 20, 0, 0, 0)); at = at.Add(17 * time.Minute) {
		start, end := schedule.DayStart(at), schedule.NextDayStart(at)
		assert.False(t, at.Before(start) || !at.Before(end), at.String())
		assert.Equal(t, start, schedule.DayStart(end.Add(-time.Nanosecond)))
		assert.Equal(t, end, schedule.NextDayStart(start))
		key := DayKey(start)
		if other, ok := seen[key]; ok {
			assert.Equal(t, other, start, "two days share the date "+key)
		}
		seen[key] = start
		if !last.IsZero() && !start.Equal(last) {
			assert.Equal(t, last, schedule.PreviousDayStart(start), "a gap before "+start.String())
		}
		last = start
	}

	// A second change waits until the first has finished taking over; saving the same reset
	// again changes nothing.
	again := utcDayRules()
	again.SendingDayResetUTC = "12:00"
	_, err = saved.WithChange(again, utcAt(12, 13, 9, 0, 0))
	assert.Error(t, err)
	same := saved.Clone()
	kept, err := saved.WithChange(same, utcAt(12, 13, 9, 0, 0))
	require.NoError(t, err)
	assert.NotNil(t, kept.SendingDayResetChange)
	done, err := saved.WithChange(again, utcAt(12, 14, 6, 30, 0))
	require.NoError(t, err)
	require.NotNil(t, done.SendingDayResetChange)
	assert.Equal(t, "06:30", done.SendingDayResetChange.PreviousUTC)
	assert.Equal(t, utcAt(12, 15, 6, 30, 0), done.SendingDayResetChange.EffectiveFrom)
	// A client's own change record is never believed.
	forged := utcDayRules()
	forged.SendingDayResetChange = &SendingDayResetChange{PreviousUTC: "09:00", EffectiveFrom: utcAt(1, 1, 0, 0, 0)}
	clean, err := utcDayRules().WithChange(forged, now)
	require.NoError(t, err)
	assert.Nil(t, clean.SendingDayResetChange)
}

func TestSendingDayResetChangeToAnEarlierTime(t *testing.T) {
	old := utcDayRules()
	old.SendingDayResetUTC = "06:30"
	next := utcDayRules()
	saved, err := old.WithChange(next, utcAt(12, 12, 10, 0, 0))
	require.NoError(t, err)
	schedule := saved.SendingDay()
	assert.Equal(t, utcAt(12, 13, 6, 30, 0), saved.SendingDayResetChange.EffectiveFrom)
	assert.Equal(t, utcAt(12, 13, 6, 30, 0), schedule.NextDayStart(utcAt(12, 12, 10, 0, 0)))
	// The first day under 00:00 begins at 06:30 and ends at the next 00:00.
	assert.Equal(t, utcAt(12, 13, 6, 30, 0), schedule.DayStart(utcAt(12, 13, 20, 0, 0)))
	assert.Equal(t, utcAt(12, 14, 0, 0, 0), schedule.NextDayStart(utcAt(12, 13, 20, 0, 0)))
	assert.Equal(t, utcAt(12, 14, 0, 0, 0), schedule.DayStart(utcAt(12, 14, 0, 0, 0)))
}

func TestSendingDayStartsWalkBack(t *testing.T) {
	starts := utcDayRules().SendingDay().DayStarts(utcAt(12, 12, 9, 0, 0), 3)
	assert.Equal(t, []time.Time{utcAt(12, 10, 0, 0, 0), utcAt(12, 11, 0, 0, 0), utcAt(12, 12, 0, 0, 0)}, starts)
}

// utcDayRules are the rules with the day from 00:00 UTC, which these tests count in.
func utcDayRules() SendingRules {
	rules := DefaultSendingRules()
	rules.SendingDayResetUTC = "00:00"
	return rules
}

// The day turns at 22:00 UTC from the first moment, also for a workspace whose saved rules are older
// than the setting: nothing changes over, so there is no long first day.
func TestSendingDayDefaultNeedsNoChangeOver(t *testing.T) {
	var saved SendingRules
	require.NoError(t, json.Unmarshal([]byte(`{"signup_alert": {"enabled": false}}`), &saved))
	assert.Equal(t, "22:00", saved.SendingDayResetUTC)
	now := utcAt(12, 12, 14, 0, 0)
	for name, rules := range map[string]SendingRules{"never saved": DefaultSendingRules(), "saved before the setting": saved, "empty": {}} {
		schedule := rules.SendingDay()
		assert.Equal(t, utcAt(12, 11, 22, 0, 0), schedule.DayStart(now), name)
		assert.Equal(t, utcAt(12, 12, 22, 0, 0), schedule.NextDayStart(now), name)
	}
	again, err := saved.WithChange(DefaultSendingRules(), now)
	require.NoError(t, err)
	assert.Nil(t, again.SendingDayResetChange, "saving the default over it is no change")
}
