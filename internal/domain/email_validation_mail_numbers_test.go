package domain

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---- mail_lane_per_minute ---------------------------------------------------------------------------

func TestMailLanePerMinute_MissingZeroAndOutOfRangeReadAsFourNeverAsNoLimit(t *testing.T) {
	for _, stored := range []int{0, -1, -50, 17, 60, 1000} {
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
	for _, bad := range []int{-1, 17, 100} {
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

	// A value only STORED out of range (a row edited by hand) that the save does not name is carried over as it reads, 0, its
	// default, and does not make the save of something else fail; it reads as 4 at runtime whatever the row says. What the save
	// itself sends goes to the validation as sent: -1 is refused naming the field.
	hand := msBrowserSettings(nil)
	hand.MailLanePerMinute = 17
	save = msBrowserSettings(nil)
	save.KeepUnnamedFrom(hand)
	assert.Equal(t, 0, save.MailLanePerMinute, "carried as it reads")
	assert.NoError(t, save.ValidateForUpdate())
	assert.Equal(t, 4, (&EmailValidationSettings{MailLanePerMinute: 17}).MailLanePerMinuteOf(), "it still reads as 4")
	save = msBrowserSettings(nil)
	save.MailLanePerMinute = -1
	save.KeepUnnamedFrom(hand)
	err := save.ValidateForUpdate()
	require.Error(t, err, "what the save sends is validated as sent")
	assert.Contains(t, err.Error(), "mail_lane_per_minute")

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
	assert.Equal(t, 3, old.PacePerMinute, "the older pace_per_minute is untouched: still loaded and saved as stored")
}

// The day's capacity follows the mail lane, never the older pace_per_minute: with nothing set every
// number stays what it was (4 a minute, 5,760 a day).
func TestMailLanePerMinute_TheDayAnswersTheLaneNotTheOlderPacePerMinute(t *testing.T) {
	nothing := &EmailValidationSettings{}
	assert.Equal(t, 4, nothing.MailLanePerMinuteOf())
	assert.Equal(t, 4*24*60, nothing.DailyCapacity())

	// A stored pace_per_minute of 10 changes neither field; the lane at 2 gives 2,880 a day.
	s := &EmailValidationSettings{PacePerMinute: 10, MailLanePerMinute: 2}
	assert.Equal(t, 2, s.MailLanePerMinuteOf())
	assert.Equal(t, 2*24*60, s.DailyCapacity())

	// A daily cap below the lane's day wins; the older pace's own day (1,440 at a pace of 1) is nobody's measure.
	s = &EmailValidationSettings{PacePerMinute: 1, MailLanePerMinute: 2, DailyCap: 2000}
	assert.Equal(t, 2000, s.DailyCapacity())
}

// ---- the mail-server lane's rests, refusals, control and what becomes of the unconfirmed ------------------------

// every number of the mail-server way: its reading with nothing set, zero, too low and too high stored anyway, and
// what is set.
func TestMailNumbers_MissingZeroAndOutOfRangeReadAsTheDefault(t *testing.T) {
	for _, c := range []struct {
		name         string
		read         func(m *EmailValidationMicrosoftMailServer) int
		set          func(m *EmailValidationMicrosoftMailServer, n int)
		def          int
		low, high    int
		fine         []int
		stillTooHigh int
	}{
		{"first_rest_hours", (*EmailValidationMicrosoftMailServer).FirstRestHoursOf, func(m *EmailValidationMicrosoftMailServer, n int) { m.FirstRestHours = n }, 12, 1, 48, []int{1, 2, 12, 47, 48}, 49},
		{"longest_rest_hours", (*EmailValidationMicrosoftMailServer).LongestRestHoursOf, func(m *EmailValidationMicrosoftMailServer, n int) { m.LongestRestHours = n }, 48, 12, 168, []int{12, 13, 48, 100, 168}, 169},
		{"second_try_hours", (*EmailValidationMicrosoftMailServer).SecondTryHoursOf, func(m *EmailValidationMicrosoftMailServer, n int) { m.SecondTryHours = n }, 12, 1, 48, []int{1, 2, 12, 47, 48}, 49},
		{"ask_again_hours", (*EmailValidationMicrosoftMailServer).AskAgainHoursOf, func(m *EmailValidationMicrosoftMailServer, n int) { m.AskAgainHours = n }, 12, 12, 48, []int{12, 13, 24, 47, 48}, 49},
		{"refusals_in_a_row", (*EmailValidationMicrosoftMailServer).RefusalsInARowOf, func(m *EmailValidationMicrosoftMailServer, n int) { m.RefusalsInARow = n }, 6, 3, 20, []int{3, 4, 6, 19, 20}, 21},
		{"control_every", (*EmailValidationMicrosoftMailServer).ControlEveryOf, func(m *EmailValidationMicrosoftMailServer, n int) { m.ControlEvery = n }, 50, 10, 200, []int{10, 11, 50, 199, 200}, 201},
	} {
		t.Run(c.name, func(t *testing.T) {
			var none *EmailValidationMicrosoftMailServer
			assert.Equal(t, c.def, c.read(none), "no setting at all")
			assert.Equal(t, c.def, c.read(&EmailValidationMicrosoftMailServer{}), "missing")
			for _, stored := range []int{0, -1, -100, c.low - 1, c.stillTooHigh, c.high * 10} {
				if stored == c.low-1 && c.low <= 1 {
					continue
				}
				if c.name == "longest_rest_hours" && stored == c.low-1 {
					// below the first rest in force (12): reads as the default
					assert.Equal(t, c.def, c.read(&EmailValidationMicrosoftMailServer{LongestRestHours: stored}))
					continue
				}
				m := &EmailValidationMicrosoftMailServer{}
				c.set(m, stored)
				assert.Equal(t, c.def, c.read(m), "%d stored anyway reads as the default, never as no limit", stored)
			}
			for _, fine := range c.fine {
				m := &EmailValidationMicrosoftMailServer{}
				c.set(m, fine)
				assert.Equal(t, fine, c.read(m), "%d as set", fine)
			}
		})
	}
	assert.Equal(t, 12, EmailValidationDefaultMailFirstRestHours)
	assert.Equal(t, 48, EmailValidationDefaultMailLongestRestHours)
	assert.Equal(t, 12, EmailValidationDefaultMailSecondTryHours)
	assert.Equal(t, 12, EmailValidationDefaultMailAskAgainHours)
	assert.Equal(t, EmailValidationMailAskAgainAfter, 12*time.Hour)
	assert.Equal(t, 6, EmailValidationDefaultMailRefusalsInARow)
	assert.Equal(t, 50, EmailValidationDefaultMailControlEvery)
}

func TestMailNumbers_ASaveRefusesWhatIsOutOfRangeAndNamesTheField(t *testing.T) {
	check := func(m EmailValidationMicrosoftMailServer) error {
		return msBrowserSettings(&m).ValidateForUpdate()
	}
	for _, c := range []struct {
		field     string
		set       func(m *EmailValidationMicrosoftMailServer, n int)
		bad, good []int
	}{
		{"first_rest_hours", func(m *EmailValidationMicrosoftMailServer, n int) { m.FirstRestHours = n }, []int{-1, 49, 100}, []int{0, 1, 2, 48}},
		{"longest_rest_hours", func(m *EmailValidationMicrosoftMailServer, n int) { m.LongestRestHours = n }, []int{-1, 11, 169, 1000}, []int{0, 12, 48, 168}},
		{"second_try_hours", func(m *EmailValidationMicrosoftMailServer, n int) { m.SecondTryHours = n }, []int{-1, 49, 100}, []int{0, 1, 12, 48}},
		{"ask_again_hours", func(m *EmailValidationMicrosoftMailServer, n int) { m.AskAgainHours = n }, []int{-1, 1, 5, 11, 49, 100}, []int{0, 12, 13, 48}},
		{"refusals_in_a_row", func(m *EmailValidationMicrosoftMailServer, n int) { m.RefusalsInARow = n }, []int{-1, 1, 2, 21, 100}, []int{0, 3, 6, 20}},
		{"control_every", func(m *EmailValidationMicrosoftMailServer, n int) { m.ControlEvery = n }, []int{-1, 1, 9, 201, 1000}, []int{0, 10, 50, 200}},
	} {
		for _, bad := range c.bad {
			var m EmailValidationMicrosoftMailServer
			c.set(&m, bad)
			err := check(m)
			require.Error(t, err, "%s %d", c.field, bad)
			assert.Contains(t, err.Error(), c.field, "%s %d", c.field, bad)
		}
		for _, good := range c.good {
			var m EmailValidationMicrosoftMailServer
			c.set(&m, good)
			assert.NoError(t, check(m), "%s %d", c.field, good)
		}
	}
	// The longest rest may not be below the first rest.
	err := check(EmailValidationMicrosoftMailServer{FirstRestHours: 24, LongestRestHours: 12})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "longest_rest_hours")
	assert.NoError(t, check(EmailValidationMicrosoftMailServer{FirstRestHours: 24, LongestRestHours: 24}))
	assert.NoError(t, check(EmailValidationMicrosoftMailServer{FirstRestHours: 24, LongestRestHours: 168}))
	assert.NoError(t, check(EmailValidationMicrosoftMailServer{FirstRestHours: 48}), "first 48 with the default longest of 48")
	err = check(EmailValidationMicrosoftMailServer{LongestRestHours: 6})
	require.Error(t, err, "6 is below the default first rest of 12")
	assert.Contains(t, err.Error(), "longest_rest_hours")
	assert.NoError(t, check(EmailValidationMicrosoftMailServer{FirstRestHours: 2, LongestRestHours: 6}))
}

func TestMailNumbers_TheRestsDoubleFromTheFirstUpToTheLongest(t *testing.T) {
	rests := EmailValidationLaneRests{FirstHours: 2, LongestHours: 6}
	for _, c := range []struct {
		last, checks, want int
	}{{0, 6, 2}, {0, 1, 2}, {2, 6, 4}, {4, 6, 6}, {6, 6, 6}, {6, 30, 6}, {4, 30, 6}, {4, 31, 2}, {6, 31, 2}} {
		assert.Equal(t, c.want, rests.NextRestHours(c.last, c.checks), "last %d, %d checks", c.last, c.checks)
	}
	// A first rest that was raised since is never beaten by the doubling of a shorter one.
	assert.Equal(t, 30, EmailValidationLaneRests{FirstHours: 30, LongestHours: 100}.NextRestHours(2, 5))
	// The zero value is the browser lane's: 12, 24, 48.
	assert.Equal(t, 24, EmailValidationLaneRests{}.NextRestHours(12, 5))
	assert.Equal(t, 48, EmailValidationLaneRests{}.NextRestHours(48, 5))
	assert.Equal(t, 12*time.Hour, EmailValidationLaneRests{}.SecondTry())
	assert.Equal(t, 2*time.Hour, EmailValidationLaneRests{SecondTryHours: 2}.SecondTry())
	// In force through the settings: the mail lane has its own, the browser lane its own.
	s := msBrowserSettings(&EmailValidationMicrosoftMailServer{FirstRestHours: 2, LongestRestHours: 6, SecondTryHours: 3})
	assert.Equal(t, EmailValidationLaneRests{FirstHours: 2, LongestHours: 6, SecondTryHours: 3}, s.StopLimitsOf(EmailValidationLaneMicrosoftMail).Rests)
	assert.Equal(t, EmailValidationLaneRests{}, s.StopLimitsOf(EmailValidationLaneWeb).Rests, "the browser lane keeps its own")
	assert.Equal(t, EmailValidationLaneRests{FirstHours: 12, LongestHours: 48, SecondTryHours: 12}, (*EmailValidationSettings)(nil).MailRestsOf())
}

func TestMailNumbers_TheStopReasonSaysTheRealNumber(t *testing.T) {
	assert.Equal(t, EmailValidationMailStopRefusals, EmailValidationMailStopRefusalsText(6))
	assert.Equal(t, "4 refusals in a row: Microsoft may be refusing us", EmailValidationMailStopRefusalsText(4))
	for _, n := range []int{3, 6, 20} {
		assert.True(t, EmailValidationMailStopIsRefusals(EmailValidationMailStopRefusalsText(n)))
	}
	for _, other := range []string{"", EmailValidationMailStopRefused, "refusals in a row: Microsoft may be refusing us", "x refusals in a row: Microsoft may be refusing us", "6 refusals"} {
		assert.False(t, EmailValidationMailStopIsRefusals(other), other)
	}
}

func TestMailNumbers_ControlIsFreshForTheNumberOfChecksThatIsSet(t *testing.T) {
	t0 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	asked := func(since int) EmailValidationMailControl {
		return EmailValidationMailControl{State: EmailValidationControlGood, ChecksSince: &since, At: &t0}
	}
	s10, s0, s200 := msBrowserSettings(&EmailValidationMicrosoftMailServer{ControlEvery: 10}), msBrowserSettings(&EmailValidationMicrosoftMailServer{}), msBrowserSettings(&EmailValidationMicrosoftMailServer{ControlEvery: 200})
	assert.True(t, asked(9).Fresh(s10, t0))
	assert.False(t, asked(10).Fresh(s10, t0), "after ten checks it is asked again")
	assert.True(t, asked(49).Fresh(s0, t0))
	assert.False(t, asked(50).Fresh(s0, t0), "the default is 50")
	assert.True(t, asked(199).Fresh(s200, t0))
	assert.False(t, asked(200).Fresh(s200, t0))
	assert.True(t, asked(49).Fresh(nil, t0), "no settings: 50")
	assert.False(t, asked(50).Fresh(nil, t0))
	var stored = EmailValidationMicrosoftMailServer{ControlEvery: 5} // out of range, stored anyway
	assert.False(t, asked(50).Fresh(msBrowserSettings(&stored), t0))
	assert.True(t, asked(49).Fresh(msBrowserSettings(&stored), t0), "reads as 50, not as 5")
	// the age holds whatever the setting is
	assert.False(t, asked(9).Fresh(s10, t0.Add(EmailValidationMailControlMaxAge)))
	// the control at hotmail.com is the same rule and the same setting
	hotmail := asked(9)
	g := EmailValidationGate{HotmailControl: hotmail}
	assert.True(t, g.HotmailControl.Fresh(s10, t0))
	g = EmailValidationGate{HotmailControl: asked(10)}
	assert.False(t, g.HotmailControl.Fresh(s10, t0), "the setting's number holds for the control at hotmail.com too")
}

func TestMailNumbers_AControlThatStaysBadIsReadForTheNumberOfChecksThatIsSet(t *testing.T) {
	t0 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	bad := func(since int) EmailValidationMailControl {
		return EmailValidationMailControl{UnreliableChecks: &since, UnreliableAt: &t0}
	}
	s10, s0 := msBrowserSettings(&EmailValidationMicrosoftMailServer{ControlEvery: 10}), msBrowserSettings(&EmailValidationMicrosoftMailServer{})
	assert.True(t, bad(9).Unreliable(s10, t0))
	assert.False(t, bad(10).Unreliable(s10, t0), "after ten checks the control is asked again")
	assert.True(t, bad(49).Unreliable(s0, t0))
	assert.False(t, bad(50).Unreliable(s0, t0), "the default is 50")
	assert.True(t, bad(49).Unreliable(nil, t0), "no settings: 50")
	assert.False(t, bad(49).Unreliable(s0, t0.Add(EmailValidationMailControlMaxAge)), "twelve hours end it whatever the number")
}
func TestMailNumbers_UnconfirmedIsLeaveOutUnlessAddUncheckedIsSet(t *testing.T) {
	for _, stored := range []string{"", "leave_out", "ADD_UNCHECKED", "add", "reject", " add_unchecked", "nonsense"} {
		assert.Equal(t, EmailValidationUnconfirmedLeaveOut, (&EmailValidationMicrosoftMailServer{Unconfirmed: stored}).UnconfirmedOf(), "%q stored anyway reads as leave_out", stored)
	}
	assert.Equal(t, EmailValidationUnconfirmedAddUnchecked, (&EmailValidationMicrosoftMailServer{Unconfirmed: "add_unchecked"}).UnconfirmedOf())
	var none *EmailValidationMicrosoftMailServer
	assert.Equal(t, EmailValidationUnconfirmedLeaveOut, none.UnconfirmedOf())
	assert.Equal(t, EmailValidationUnconfirmedLeaveOut, (*EmailValidationSettings)(nil).MailUnconfirmedOf())
	assert.Equal(t, EmailValidationUnconfirmedAddUnchecked, msBrowserSettings(&EmailValidationMicrosoftMailServer{Unconfirmed: "add_unchecked"}).MailUnconfirmedOf())

	for _, bad := range []string{"nonsense", "ADD_UNCHECKED", "add", "reject", " add_unchecked"} {
		err := msBrowserSettings(&EmailValidationMicrosoftMailServer{Unconfirmed: bad}).ValidateForUpdate()
		require.Error(t, err, bad)
		assert.Contains(t, err.Error(), "unconfirmed", bad)
	}
	for _, good := range []string{"", "leave_out", "add_unchecked"} {
		assert.NoError(t, msBrowserSettings(&EmailValidationMicrosoftMailServer{Unconfirmed: good}).ValidateForUpdate(), good)
	}
}

// A settings JSON from before has none of the new fields: it loads, saves and reads back whole; a save that names the
// object but not the new numbers (a console that predates them) keeps the stored ones; a stored number out of range is
// carried as it is stored and refuses the save naming its field; the numbers that are set round-trip through JSON.
func TestMailNumbers_AnOldRowLoadsAndSavesWholeAndASaveThatLeavesThemOutKeepsThem(t *testing.T) {
	raw := `{"endpoint_url":"https://v.test","enabled":true,"microsoft_mail_server":{"hotmail":true,"others":true,"special_answer_exists":true,"special_answer_text":"belong to multiple regions","checks_per_minute":3}}`
	var old EmailValidationSettings
	require.NoError(t, json.Unmarshal([]byte(raw), &old))
	require.NoError(t, old.ValidateForUpdate())
	out, err := json.Marshal(old)
	require.NoError(t, err)
	var before, after map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &before))
	require.NoError(t, json.Unmarshal(out, &after))
	assert.Equal(t, before["microsoft_mail_server"], after["microsoft_mail_server"], "no field lost, none added")
	m := old.MicrosoftMailServer
	assert.Equal(t, 12, m.FirstRestHoursOf())
	assert.Equal(t, 48, m.LongestRestHoursOf())
	assert.Equal(t, 12, m.SecondTryHoursOf())
	assert.Equal(t, 12, m.AskAgainHoursOf())
	assert.Equal(t, 6, m.RefusalsInARowOf())
	assert.Equal(t, 50, m.ControlEveryOf())
	assert.Equal(t, "leave_out", m.UnconfirmedOf())

	set := `{"hotmail":true,"first_rest_hours":2,"longest_rest_hours":6,"second_try_hours":3,"ask_again_hours":24,"refusals_in_a_row":4,"control_every":10,"unconfirmed":"add_unchecked","checks_per_minute":2}`
	var got EmailValidationMicrosoftMailServer
	require.NoError(t, json.Unmarshal([]byte(set), &got))
	got.fromJSON = mailServerJSONPresence{} // the shape only: the presence notes are not part of it
	assert.Equal(t, EmailValidationMicrosoftMailServer{Hotmail: true, FirstRestHours: 2, LongestRestHours: 6, SecondTryHours: 3, AskAgainHours: 24, RefusalsInARow: 4, ControlEvery: 10, Unconfirmed: "add_unchecked", ChecksPerMinute: 2}, got)
	again, err := json.Marshal(got)
	require.NoError(t, err)
	var a, b map[string]any
	require.NoError(t, json.Unmarshal([]byte(set), &a))
	require.NoError(t, json.Unmarshal(again, &b))
	for key, want := range a {
		assert.Equal(t, want, b[key], key)
	}

	// The save leaves the object out: the stored one is kept, numbers included.
	stored := msBrowserSettings(&got)
	save := msBrowserSettings(nil)
	save.KeepUnnamedFrom(stored)
	require.NotNil(t, save.MicrosoftMailServer)
	assert.Equal(t, got, *save.MicrosoftMailServer)
	// It names the object and not the numbers: the stored numbers are kept; a number it names is what is saved.
	save = msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true, ChecksPerMinute: 4, FirstRestHours: 3})
	save.KeepUnnamedFrom(stored)
	assert.Equal(t, 3, save.MicrosoftMailServer.FirstRestHours, "named: what is saved")
	assert.Equal(t, 6, save.MicrosoftMailServer.LongestRestHours)
	assert.Equal(t, 3, save.MicrosoftMailServer.SecondTryHours)
	assert.Equal(t, 24, save.MicrosoftMailServer.AskAgainHours)
	assert.Equal(t, 4, save.MicrosoftMailServer.RefusalsInARow)
	assert.Equal(t, 10, save.MicrosoftMailServer.ControlEvery)
	assert.Equal(t, "add_unchecked", save.MicrosoftMailServer.Unconfirmed)
	assert.Equal(t, 4, save.MicrosoftMailServer.ChecksPerMinute, "this one is not kept: it is named")
	assert.NoError(t, save.ValidateForUpdate())
	// A stored longest rest below the first rest this save names is refused naming the field: the save has
	// to name them both, nothing is quietly turned into the default.
	save = msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true, FirstRestHours: 24})
	save.KeepUnnamedFrom(stored)
	err = save.ValidateForUpdate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "longest_rest_hours")

	// A number only stored out of range (a row edited by hand) that the save does not name is carried over as it reads, 0, its
	// default, and the save of something else does not fail on it; the one the save itself sends (-1 here) goes to the
	// validation as sent and is refused naming its field.
	for field, set := range map[string]func(m *EmailValidationMicrosoftMailServer, n int){
		"first_rest_hours":   func(m *EmailValidationMicrosoftMailServer, n int) { m.FirstRestHours = n },
		"longest_rest_hours": func(m *EmailValidationMicrosoftMailServer, n int) { m.LongestRestHours = n },
		"second_try_hours":   func(m *EmailValidationMicrosoftMailServer, n int) { m.SecondTryHours = n },
		"ask_again_hours":    func(m *EmailValidationMicrosoftMailServer, n int) { m.AskAgainHours = n },
		"refusals_in_a_row":  func(m *EmailValidationMicrosoftMailServer, n int) { m.RefusalsInARow = n },
		"control_every":      func(m *EmailValidationMicrosoftMailServer, n int) { m.ControlEvery = n },
	} {
		hand := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true})
		set(hand.MicrosoftMailServer, 999)
		// The save leaves the whole object out: the number is carried as it reads and the save goes through.
		save = msBrowserSettings(nil)
		save.KeepUnnamedFrom(hand)
		require.NoError(t, save.ValidateForUpdate(), field)
		zero := EmailValidationMicrosoftMailServer{Hotmail: true}
		assert.Equal(t, EmailValidationMicrosoftMailServer{Hotmail: true, ChecksPerMinute: 2}, *save.MicrosoftMailServer, "%s: carried as it reads (0; the pace as it always read, 2)", field)
		// The save names the object and not the number: the same.
		save = msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true})
		save.KeepUnnamedFrom(hand)
		require.NoError(t, save.ValidateForUpdate(), field)
		assert.Equal(t, zero, *save.MicrosoftMailServer, "%s: carried as it reads (0)", field)
		// The save sends one out of range itself: validated as sent, refused naming the field.
		save = msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true})
		set(save.MicrosoftMailServer, -1)
		save.KeepUnnamedFrom(hand)
		err = save.ValidateForUpdate()
		require.Error(t, err, field)
		assert.Contains(t, err.Error(), field, field)
	}
	// A stored number that is in range is carried as it is stored, next to one that is not.
	mixed := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true, SecondTryHours: 5, AskAgainHours: 99, ControlEvery: 20})
	save = msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true})
	save.KeepUnnamedFrom(mixed)
	assert.Equal(t, EmailValidationMicrosoftMailServer{Hotmail: true, SecondTryHours: 5, ControlEvery: 20}, *save.MicrosoftMailServer)
	// A stored longest rest below the stored first rest (a row edited by hand) reads as the default, so it is carried as 0.
	below := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true, FirstRestHours: 24, LongestRestHours: 10})
	save = msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true})
	save.KeepUnnamedFrom(below)
	assert.Equal(t, EmailValidationMicrosoftMailServer{Hotmail: true, FirstRestHours: 24}, *save.MicrosoftMailServer)
	assert.NoError(t, save.ValidateForUpdate())
	// checks_per_minute, the text, "others" and the unconfirmed setting still read as they read: a save that
	// does not name them does not fail on them.
	hand := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true, Others: true, ChecksPerMinute: 99, SpecialAnswerText: "x", Unconfirmed: "nonsense"})
	save = msBrowserSettings(nil)
	save.KeepUnnamedFrom(hand)
	assert.NoError(t, save.ValidateForUpdate())
	assert.Equal(t, EmailValidationMicrosoftMailServer{Hotmail: true, SpecialAnswerText: EmailValidationDefaultSpecialAnswerText, ChecksPerMinute: 2}, *save.MicrosoftMailServer, "kept as it reads, as before")
}

// ask_again_hours is 12 to 48: below 12 both questions could fit inside one spell of refusals. A stored smaller one reads as 12 (and is carried over
// as 0 by a save that does not name it); a save that names one is refused naming the field and the range.
func TestMailNumbers_AskAgainHoursIs12To48(t *testing.T) {
	assert.Equal(t, 12, EmailValidationMinMailAskAgainHours)
	assert.Equal(t, 48, EmailValidationMaxMailAskAgainHours)
	for _, stored := range []int{1, 2, 11} {
		m := &EmailValidationMicrosoftMailServer{AskAgainHours: stored}
		assert.Equal(t, 12, m.AskAgainHoursOf(), "%d stored reads as 12", stored)
		settings := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true, AskAgainHours: stored})
		assert.Equal(t, 12*time.Hour, settings.MailAskAgainAfter(), "%d", stored)
		save := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true})
		save.KeepUnnamedFrom(settings)
		assert.Zero(t, save.MicrosoftMailServer.AskAgainHours, "a save that does not name it carries a stored %d as 0, which does not refuse it", stored)
		assert.NoError(t, save.ValidateForUpdate())

		err := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true, AskAgainHours: stored}).ValidateForUpdate()
		require.Error(t, err, "a save that names %d is refused", stored)
		assert.Contains(t, err.Error(), "microsoft_mail_server.ask_again_hours")
		assert.Contains(t, err.Error(), "between 12 and 48")
	}
	for _, ok := range []int{12, 13, 48} {
		assert.NoError(t, msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true, AskAgainHours: ok}).ValidateForUpdate(), "%d", ok)
		assert.Equal(t, ok, (&EmailValidationMicrosoftMailServer{AskAgainHours: ok}).AskAgainHoursOf())
	}
}

// A save that sends 0 (or leaves the field out) keeps the stored number, and without a stored one it is the default: the words of the errors, the
// Go comments' counterpart in openapi (yaml and json, each field's own description) and the console's types say exactly that, and none says
// "0 or missing is the default".
func TestMailNumbers_TheWordsAboutZeroSayWhatHolds(t *testing.T) {
	err := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true, FirstRestHours: 49}).ValidateForUpdate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "0 or missing keeps the stored number, and is 12 where none is stored")
	assert.NotContains(t, err.Error(), "for the default")
	err = msBrowserSettings(nil).ValidateForUpdate()
	require.NoError(t, err)
	lane := msBrowserSettings(nil)
	lane.MailLanePerMinute = 17
	err = lane.ValidateForUpdate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mail_lane_per_minute")
	assert.Contains(t, err.Error(), "0 or missing keeps the stored number, and is 4 where none is stored")

	// The behaviour the words describe: kept when stored, the default when none is.
	stored := &EmailValidationSettings{MailLanePerMinute: 3}
	save := &EmailValidationSettings{}
	save.KeepUnnamedFrom(stored)
	assert.Equal(t, 3, save.MailLanePerMinute)
	assert.Equal(t, 4, (&EmailValidationSettings{}).MailLanePerMinuteOf())

	for _, file := range []string{"../../openapi.json", "../../openapi/paths/email-validation.yaml", "../../console/src/services/api/workspace.ts"} {
		raw, readErr := os.ReadFile(file)
		require.NoError(t, readErr, file)
		text := string(raw)
		for _, field := range fieldsAboutZero {
			i := strings.Index(text, field)
			require.GreaterOrEqual(t, i, 0, "%s names %s", file, field)
		}
		for _, old := range []string{"missing or 0 is 4", "0 or missing is 2", "0 or missing is 12", "0 or missing is 48", "0 or missing is 6", "0 or missing is 50"} {
			assert.NotContains(t, text, old, "%s still says %q", file, old)
		}
		assert.Contains(t, text, "keeps the stored number, and it is 4 where none is stored", file)
		assert.Contains(t, text, "keeps the stored number, and it is 12 where none is stored", file)
	}

	// openapi.json says it of each field itself, not only somewhere in the file: one field's description can lack the
	// sentence while another's has it.
	raw, readErr := os.ReadFile("../../openapi.json")
	require.NoError(t, readErr)
	var doc struct {
		Components struct {
			Schemas map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	require.NoError(t, json.Unmarshal(raw, &doc))
	type schemaOf struct {
		Description string              `json:"description"`
		Properties  map[string]schemaOf `json:"properties"`
	}
	var settings struct {
		Properties map[string]schemaOf `json:"properties"`
	}
	require.NoError(t, json.Unmarshal(doc.Components.Schemas["EmailValidationSettings"], &settings), "openapi.json has no EmailValidationSettings")
	// Every field but mail_lane_per_minute lives in the microsoft_mail_server object.
	for _, field := range fieldsAboutZero {
		schema, named := settings.Properties[field]
		if !named {
			schema, named = settings.Properties["microsoft_mail_server"].Properties[field]
		}
		if !named {
			t.Fatalf("openapi.json has no %s", field)
		}
		assert.Contains(t, schema.Description, "a save that sends 0, or leaves it out, keeps the stored number",
			"openapi.json: the description of %s says what 0 and leaving it out do", field)
	}
}

// fieldsAboutZero are the numbers whose 0 means "left out" (mail_lane_per_minute and the mail-server way's).
var fieldsAboutZero = []string{"mail_lane_per_minute", "checks_per_minute", "first_rest_hours", "longest_rest_hours", "second_try_hours", "ask_again_hours", "refusals_in_a_row", "control_every"}

// 4 for each checker server, so 4 times the number of servers: 1 to 16 is read as given, 16 is accepted by a save and 17 is
// refused, 0 keeps the stored number and where none is stored it is 4. The same 1 to 16 for the mail server's checks a minute.
func TestMailLanePerMinute_UpToSixteenForSeveralCheckerServers(t *testing.T) {
	assert.Equal(t, 4, EmailValidationChecksPerMinutePerChecker)
	assert.Equal(t, 16, EmailValidationMaxMailLanePerMinute)
	assert.Equal(t, 16, EmailValidationMaxMailChecksPerMinute)
	assert.Equal(t, 4, EmailValidationDefaultMailLanePerMinute)
	assert.Equal(t, 4, EmailValidationPort25LanePerMinute)
	assert.Equal(t, 2, EmailValidationDefaultMailChecksPerMinute)
	for n := 1; n <= 16; n++ {
		assert.Equal(t, n, (&EmailValidationSettings{MailLanePerMinute: n}).MailLanePerMinuteOf())
		assert.Equal(t, n, EmailValidationLaneCeiling(n))
		assert.Equal(t, n, (&EmailValidationMicrosoftMailServer{ChecksPerMinute: n}).ChecksPerMinuteOf())
		lane := msBrowserSettings(nil)
		lane.MailLanePerMinute = n
		assert.NoError(t, lane.ValidateForUpdate(), "%d a minute", n)
		assert.NoError(t, msBrowserSettings(&EmailValidationMicrosoftMailServer{ChecksPerMinute: n}).ValidateForUpdate(), "%d a minute", n)
	}
	for _, bad := range []int{17, 18, 100} {
		lane := msBrowserSettings(nil)
		lane.MailLanePerMinute = bad
		err := lane.ValidateForUpdate()
		require.Error(t, err, "%d", bad)
		assert.Contains(t, err.Error(), "mail_lane_per_minute must be between 1 and 16")
		err = msBrowserSettings(&EmailValidationMicrosoftMailServer{ChecksPerMinute: bad}).ValidateForUpdate()
		require.Error(t, err, "%d", bad)
		assert.Contains(t, err.Error(), "checks_per_minute must be between 1 and 16")
	}

	// A save that sends 0 keeps the stored number, where none is stored it is 4.
	stored := msBrowserSettings(nil)
	stored.MailLanePerMinute = 12
	save := msBrowserSettings(nil)
	save.KeepUnnamedFrom(stored)
	assert.Equal(t, 12, save.MailLanePerMinute)
	none := msBrowserSettings(nil)
	none.KeepUnnamedFrom(msBrowserSettings(nil))
	assert.Equal(t, 4, none.MailLanePerMinuteOf())

	// The mail server's pace never runs above the slot it shares; the day's capacity follows the number.
	fast := msBrowserSettings(&EmailValidationMicrosoftMailServer{ChecksPerMinute: 16})
	fast.MailLanePerMinute = 8
	assert.Equal(t, 8, fast.MailSlotPaceOf())
	fast.MailLanePerMinute = 16
	assert.Equal(t, 16, fast.MailSlotPaceOf())
	assert.Equal(t, 16*1440, fast.DailyCapacity())
}
