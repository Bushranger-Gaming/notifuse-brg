package domain

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---- mail_lane_per_minute ---------------------------------------------------------------------------

func TestMailLanePerMinute_MissingZeroAndOutOfRangeReadAsFourNeverAsNoLimit(t *testing.T) {
	for _, stored := range []int{0, -1, -50, 5, 6, 60, 1000} {
		s := &EmailValidationSettings{MailLanePerMinute: stored}
		assert.Equal(t, 4, s.MailLanePerMinuteOf(), "%d reads as 4", stored)
		assert.Equal(t, 4, EmailValidationLaneCeiling(stored), "the slot reads %d as 4", stored)
	}
	for pace := 1; pace <= 4; pace++ {
		assert.Equal(t, pace, (&EmailValidationSettings{MailLanePerMinute: pace}).MailLanePerMinuteOf())
		assert.Equal(t, pace, EmailValidationLaneCeiling(pace))
	}
	assert.Equal(t, 4, (*EmailValidationSettings)(nil).MailLanePerMinuteOf())
}

func TestMailLanePerMinute_ASaveRefusesWhatIsOutOfRangeAndNamesTheField(t *testing.T) {
	check := func(n int) error {
		s := msBrowserSettings(nil)
		s.MailLanePerMinute = n
		return s.ValidateForUpdate()
	}
	for _, bad := range []int{-1, 5, 6, 100} {
		err := check(bad)
		require.Error(t, err, "%d a minute", bad)
		assert.Contains(t, err.Error(), "mail_lane_per_minute")
	}
	for _, good := range []int{0, 1, 2, 3, 4} {
		assert.NoError(t, check(good), "%d a minute", good)
	}
}

func TestMailLanePerMinute_ASaveThatLeavesItOutKeepsTheStoredOneAndAnOldRowLoadsAndSavesWhole(t *testing.T) {
	stored := msBrowserSettings(nil)
	stored.MailLanePerMinute = 2
	save := msBrowserSettings(nil)
	save.KeepUnnamedFrom(stored)
	assert.Equal(t, 2, save.MailLanePerMinute)

	// A value stored out of range reads as 4 and must not make a save that does not name it fail.
	hand := msBrowserSettings(nil)
	hand.MailLanePerMinute = 9
	save = msBrowserSettings(nil)
	save.KeepUnnamedFrom(hand)
	assert.Zero(t, save.MailLanePerMinute)
	assert.NoError(t, save.ValidateForUpdate())

	// A settings JSON from before has none of the new fields: it loads, saves and reads back as it was.
	raw := `{"endpoint_url":"https://v.test","enabled":true,"pace_per_minute":3,"daily_cap":100,"unknown_retry_minutes":60,
		"microsoft_mail_server":{"hotmail":true,"others":false,"special_answer_exists":false,"special_answer_text":"","checks_per_minute":3}}`
	var old EmailValidationSettings
	require.NoError(t, json.Unmarshal([]byte(raw), &old))
	assert.Equal(t, 4, old.MailLanePerMinuteOf())
	require.NoError(t, old.ValidateForUpdate())
	out, err := json.Marshal(old)
	require.NoError(t, err)
	var before, after map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &before))
	require.NoError(t, json.Unmarshal(out, &after))
	for key, want := range before {
		assert.Equal(t, want, after[key], "%s survives a load and a save", key)
	}
	assert.NotContains(t, string(out), "mail_lane_per_minute", "a default adds nothing to the row")
	assert.Equal(t, 3, old.EffectivePacePerMinute(), "the older pace_per_minute is untouched")
}

func TestMailLanePerMinute_PacePerMinuteStaysWhatItWas(t *testing.T) {
	// pace_per_minute limits no start: it only sizes the day's capacity the dashboard shows. The new setting does not touch it.
	s := &EmailValidationSettings{PacePerMinute: 10, MailLanePerMinute: 2}
	assert.Equal(t, 10, s.EffectivePacePerMinute())
	assert.Equal(t, 10*24*60, s.DailyCapacity())
	assert.Equal(t, 2, s.MailLanePerMinuteOf())
}
