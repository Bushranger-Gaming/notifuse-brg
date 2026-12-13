package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// brisbane is the zone of the default rule. It has no summer time, so a clock written in it
// is the clock the whole test reads.
func brisbane(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Australia/Brisbane")
	require.NoError(t, err)
	return loc
}

// atBrisbane is a clock time in Brisbane on 12 December 2026.
func atBrisbane(t *testing.T, hour, minute, second int) time.Time {
	t.Helper()
	return time.Date(2026, 12, 12, hour, minute, second, 0, brisbane(t))
}

func TestNightPauseRule_Validate(t *testing.T) {
	t.Run("the default rule validates", func(t *testing.T) {
		require.NoError(t, DefaultNightPauseRule().Validate())
	})

	t.Run("from equal to to is refused in the words of the decision", func(t *testing.T) {
		err := NightPauseRule{Mode: NightPauseModeHours, From: "03:00", To: "03:00", TimeZone: "Australia/Brisbane"}.Validate()
		require.Error(t, err)
		assert.Equal(t, "The pause must end at another time than it starts", err.Error())
	})

	t.Run("never skips the hours but not the zone", func(t *testing.T) {
		require.NoError(t, NightPauseRule{Mode: NightPauseModeNever, TimeZone: "UTC"}.Validate())
		require.Error(t, NightPauseRule{Mode: NightPauseModeNever}.Validate(), "a rule without a zone cannot say where its hours are read")
		err := NightPauseRule{Mode: NightPauseModeNever, TimeZone: "Mars/Olympus"}.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not a known time zone")
	})

	t.Run("an unknown mode is refused", func(t *testing.T) {
		err := NightPauseRule{Mode: "sometimes", From: "01:00", To: "08:00", TimeZone: "Australia/Brisbane"}.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), `mode must be "hours" or "never"`)
	})

	t.Run("a time that is not a time of day is refused", func(t *testing.T) {
		for _, rule := range []NightPauseRule{
			{Mode: NightPauseModeHours, From: "1:00", To: "08:00", TimeZone: "Australia/Brisbane"},
			{Mode: NightPauseModeHours, From: "01:0", To: "08:00", TimeZone: "Australia/Brisbane"},
			{Mode: NightPauseModeHours, From: "01:00", To: "08:0", TimeZone: "Australia/Brisbane"},
			{Mode: NightPauseModeHours, From: "01:00", To: "24:00", TimeZone: "Australia/Brisbane"},
			{Mode: NightPauseModeHours, From: "01:60", To: "08:00", TimeZone: "Australia/Brisbane"},
			{Mode: NightPauseModeHours, From: "", To: "08:00", TimeZone: "Australia/Brisbane"},
		} {
			require.Error(t, rule.Validate(), "%v", rule)
		}
	})

	t.Run("one time in two texts is refused, not read as equal times", func(t *testing.T) {
		// "01:0" and "01:00" are the same time written two ways; the check that from and to
		// differ must not be the one that catches it, because a text like this stored in a row
		// would answer every window question as unread.
		err := NightPauseRule{Mode: NightPauseModeHours, From: "01:0", To: "01:00", TimeZone: "Australia/Brisbane"}.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not a time of day", "the parse refuses it, not the equal-times check")
	})

	t.Run("an unknown time zone is refused", func(t *testing.T) {
		err := NightPauseRule{Mode: NightPauseModeHours, From: "01:00", To: "08:00", TimeZone: "Mars/Olympus"}.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not a known time zone")
	})
}

func TestNightPauseWindowHolds(t *testing.T) {
	window := NightPauseRule{Mode: NightPauseModeHours, From: "01:00", To: "08:00", TimeZone: "Australia/Brisbane"}

	t.Run("the boundaries: paused at 01:00:00 exactly, open at 08:00:00 exactly", func(t *testing.T) {
		for _, row := range []struct {
			clock time.Time
			holds bool
		}{
			{atBrisbane(t, 0, 59, 0), false},
			{atBrisbane(t, 0, 59, 59), false},
			{atBrisbane(t, 1, 0, 0), true},
			{atBrisbane(t, 7, 59, 59), true},
			{atBrisbane(t, 8, 0, 0), false},
		} {
			holds, _ := NightPauseWindowHolds(window, row.clock)
			assert.Equal(t, row.holds, holds, "at %s", row.clock)
		}
	})

	t.Run("resumes at To exactly, the same day", func(t *testing.T) {
		_, resumes := NightPauseWindowHolds(window, atBrisbane(t, 4, 30, 0))
		assert.Equal(t, atBrisbane(t, 8, 0, 0), resumes)
	})

	t.Run("hours over midnight hold from From until To of the next day", func(t *testing.T) {
		over := NightPauseRule{Mode: NightPauseModeHours, From: "22:00", To: "06:00", TimeZone: "Australia/Brisbane"}
		for _, row := range []struct {
			clock time.Time
			holds bool
		}{
			{atBrisbane(t, 5, 59, 59), true},
			{atBrisbane(t, 6, 0, 0), false},
			{atBrisbane(t, 12, 0, 0), false},
			{atBrisbane(t, 21, 59, 59), false},
			{atBrisbane(t, 22, 0, 0), true},
			{atBrisbane(t, 23, 59, 59), true},
		} {
			holds, _ := NightPauseWindowHolds(over, row.clock)
			assert.Equal(t, row.holds, holds, "at %s", row.clock)
		}
		// Before To the window ends today; after From it ends tomorrow.
		_, resumes := NightPauseWindowHolds(over, atBrisbane(t, 23, 0, 0))
		assert.Equal(t, time.Date(2026, 12, 13, 6, 0, 0, 0, brisbane(t)), resumes)
		_, resumes = NightPauseWindowHolds(over, atBrisbane(t, 5, 0, 0))
		assert.Equal(t, atBrisbane(t, 6, 0, 0), resumes)
	})

	t.Run("a zone with summer time is read right: 02:30 exists twice on the turn", func(t *testing.T) {
		// Lord Howe Island moves its clock 30 minutes. The window 01:00-08:00 there is
		// still the window of the zone's own clock, because the times are built with
		// time.Date in the zone.
		loc, err := time.LoadLocation("Australia/Lord_Howe")
		require.NoError(t, err)
		summer := NightPauseRule{Mode: NightPauseModeHours, From: "01:00", To: "08:00", TimeZone: "Australia/Lord_Howe"}
		clock := time.Date(2027, 1, 3, 4, 0, 0, 0, loc)
		holds, resumes := NightPauseWindowHolds(summer, clock)
		assert.True(t, holds)
		assert.Equal(t, time.Date(2027, 1, 3, 8, 0, 0, 0, loc), resumes)
	})

	t.Run("a rule that cannot be read holds nothing", func(t *testing.T) {
		for _, rule := range []NightPauseRule{
			{Mode: NightPauseModeHours, From: "nonsense", To: "08:00", TimeZone: "Australia/Brisbane"},
			{Mode: NightPauseModeHours, From: "01:00", To: "01:00", TimeZone: "Australia/Brisbane"},
			{Mode: NightPauseModeHours, From: "01:00", To: "08:00", TimeZone: "Mars/Olympus"},
		} {
			holds, resumes := NightPauseWindowHolds(rule, atBrisbane(t, 4, 0, 0))
			assert.False(t, holds)
			assert.True(t, resumes.IsZero())
		}
	})
}

// ownRow is a row of the table as the tests write one.
func ownRow(kind, ref, mode, from, to string) NightPauseRow {
	row := NightPauseRow{Kind: kind, Ref: ref, Mode: mode}
	if from != "" {
		row.From = &from
	}
	if to != "" {
		row.To = &to
	}
	return row
}

// The three levels against each other: every combination of the workspace's answer, a
// sender's own and a campaign's own, for a send of that campaign from that sender.
func TestNightPauseInForce_TheMostSpecificWins(t *testing.T) {
	workspace := NightPauseRule{Mode: NightPauseModeHours, From: "01:00", To: "08:00", TimeZone: "Australia/Brisbane"}
	senderOwn := ownRow(NightPauseKindSender, "mail.example.com", NightPauseModeHours, "02:00", "03:00")
	senderNever := ownRow(NightPauseKindSender, "mail.example.com", NightPauseModeNever, "", "")
	campaignOwn := ownRow(NightPauseKindAutomation, "flow-1", NightPauseModeHours, "04:00", "05:00")
	campaignNever := ownRow(NightPauseKindAutomation, "flow-1", NightPauseModeNever, "", "")
	broadcastOwn := ownRow(NightPauseKindBroadcast, "bc-1", NightPauseModeHours, "04:00", "05:00")

	rows := func(list ...NightPauseRow) map[NightPauseKey]NightPauseRow {
		own := make(map[NightPauseKey]NightPauseRow, len(list))
		for _, row := range list {
			own[row.Key()] = row
		}
		return own
	}

	t.Run("no own setting: the workspace answers", func(t *testing.T) {
		state := NightPauseInForce(atBrisbane(t, 4, 0, 0), workspace, rows(),
			NightPauseKindAutomation, "flow-1", "mail.example.com")
		assert.Equal(t, NightPauseSourceWorkspace, state.Source)
		assert.True(t, state.PausedNow)
		assert.Equal(t, "01:00", state.From)
	})

	t.Run("a sender's own setting beats the workspace, hours and never both", func(t *testing.T) {
		// Inside the workspace's window but outside the sender's.
		state := NightPauseInForce(atBrisbane(t, 4, 0, 0), workspace, rows(senderOwn),
			NightPauseKindAutomation, "flow-1", "mail.example.com")
		assert.Equal(t, NightPauseSourceSender, state.Source)
		assert.False(t, state.PausedNow)
		assert.Equal(t, "02:00", state.From)

		// The sender's own window holds where the workspace's does not.
		state = NightPauseInForce(atBrisbane(t, 2, 30, 0), workspace, rows(senderOwn),
			NightPauseKindAutomation, "flow-1", "mail.example.com")
		assert.True(t, state.PausedNow)
		require.NotNil(t, state.ResumesAt)
		assert.Equal(t, atBrisbane(t, 3, 0, 0), *state.ResumesAt)

		// The sender's never beats the workspace's hours.
		state = NightPauseInForce(atBrisbane(t, 4, 0, 0), workspace, rows(senderNever),
			NightPauseKindAutomation, "flow-1", "mail.example.com")
		assert.Equal(t, NightPauseSourceSender, state.Source)
		assert.False(t, state.PausedNow)
		assert.Equal(t, NightPauseModeNever, state.Mode)
	})

	t.Run("a campaign's own setting beats the sender's and the workspace's", func(t *testing.T) {
		// Outside the campaign's window (04:00-05:00), inside the workspace's.
		state := NightPauseInForce(atBrisbane(t, 5, 30, 0), workspace, rows(senderOwn, campaignOwn),
			NightPauseKindAutomation, "flow-1", "mail.example.com")
		assert.Equal(t, NightPauseSourceCampaign, state.Source)
		assert.False(t, state.PausedNow)
		assert.Equal(t, "04:00", state.From)

		// The campaign's own window holds.
		state = NightPauseInForce(atBrisbane(t, 4, 30, 0), workspace, rows(senderOwn, campaignOwn),
			NightPauseKindAutomation, "flow-1", "mail.example.com")
		assert.True(t, state.PausedNow)
		require.NotNil(t, state.ResumesAt)
		assert.Equal(t, atBrisbane(t, 5, 0, 0), *state.ResumesAt)

		// The campaign's never beats everything.
		state = NightPauseInForce(atBrisbane(t, 2, 30, 0), workspace, rows(senderOwn, campaignNever),
			NightPauseKindAutomation, "flow-1", "mail.example.com")
		assert.Equal(t, NightPauseSourceCampaign, state.Source)
		assert.False(t, state.PausedNow)
		assert.Equal(t, NightPauseModeNever, state.Mode)
	})

	t.Run("a broadcast's own setting is the campaign's", func(t *testing.T) {
		state := NightPauseInForce(atBrisbane(t, 4, 30, 0), workspace, rows(broadcastOwn),
			NightPauseKindBroadcast, "bc-1", "news@mail.example.com")
		assert.Equal(t, NightPauseSourceCampaign, state.Source)
		assert.True(t, state.PausedNow)
	})

	t.Run("another campaign's or sender's setting decides nothing for this send", func(t *testing.T) {
		state := NightPauseInForce(atBrisbane(t, 4, 0, 0), workspace,
			rows(ownRow(NightPauseKindAutomation, "other-flow", NightPauseModeNever, "", "")),
			NightPauseKindAutomation, "flow-1", "mail.example.com")
		assert.Equal(t, NightPauseSourceWorkspace, state.Source)

		state = NightPauseInForce(atBrisbane(t, 4, 0, 0), workspace,
			rows(ownRow(NightPauseKindSender, "other.example.com", NightPauseModeNever, "", "")),
			NightPauseKindAutomation, "flow-1", "mail.example.com")
		assert.Equal(t, NightPauseSourceWorkspace, state.Source)
	})

	t.Run("the sender domain is read normalised, and no From domain is the workspace's answer", func(t *testing.T) {
		state := NightPauseInForce(atBrisbane(t, 4, 0, 0), workspace, rows(senderNever),
			NightPauseKindAutomation, "flow-1", " Mail.Example.COM ")
		assert.Equal(t, NightPauseSourceSender, state.Source)

		state = NightPauseInForce(atBrisbane(t, 4, 0, 0), workspace, rows(senderNever),
			NightPauseKindAutomation, "flow-1", "")
		assert.Equal(t, NightPauseSourceWorkspace, state.Source)
		assert.True(t, state.PausedNow)
	})

	t.Run("an own setting's hours are read in the workspace rule's zone", func(t *testing.T) {
		// The workspace rule's zone is Perth and its window 01:00-08:00 there; the
		// sender's own hours are 02:00-03:00, which the rule says are Brisbane hours.
		perth := NightPauseRule{Mode: NightPauseModeHours, From: "01:00", To: "08:00", TimeZone: "Australia/Perth"}
		loc, err := time.LoadLocation("Australia/Perth")
		require.NoError(t, err)
		state := NightPauseInForce(time.Date(2026, 12, 12, 18, 30, 0, 0, loc), perth, rows(senderOwn),
			NightPauseKindAutomation, "flow-1", "mail.example.com")
		// 18:30 Perth is 20:30 Brisbane: outside the sender's window, whose hours were
		// read in Brisbane, the workspace's zone, not in Perth.
		assert.Equal(t, NightPauseSourceSender, state.Source)
		assert.False(t, state.PausedNow)
	})
}

func TestNightPauseOpenWindows(t *testing.T) {
	t.Run("the default pause leaves 68 of the 96 windows open", func(t *testing.T) {
		assert.Equal(t, 68, NightPauseOpenWindows(DefaultNightPauseRule()))
	})

	t.Run("never leaves all 96 open", func(t *testing.T) {
		assert.Equal(t, 96, NightPauseOpenWindows(NightPauseRule{Mode: NightPauseModeNever}))
	})

	t.Run("a pause over midnight still counts its paused windows once", func(t *testing.T) {
		// 22:00-06:00 is 8 hours, 32 windows, the same total as by day.
		over := NightPauseRule{Mode: NightPauseModeHours, From: "22:00", To: "06:00", TimeZone: "Australia/Brisbane"}
		assert.Equal(t, 64, NightPauseOpenWindows(over))
	})

	t.Run("a whole day of pause still leaves one window", func(t *testing.T) {
		rule := NightPauseRule{Mode: NightPauseModeHours, From: "00:00", To: "23:45", TimeZone: "Australia/Brisbane"}
		assert.Equal(t, 96-95, NightPauseOpenWindows(rule))
	})

	t.Run("a rule that cannot be read leaves all 96 open", func(t *testing.T) {
		assert.Equal(t, 96, NightPauseOpenWindows(NightPauseRule{Mode: NightPauseModeHours, From: "x", To: "y", TimeZone: "nope"}))
	})

	t.Run("the window limit is the cap over the open windows: 500 over 68 is 8", func(t *testing.T) {
		assert.Equal(t, 8, WarmupWindowLimitIn(500, 68))
		assert.Equal(t, 6, WarmupWindowLimitIn(500, 96))
		assert.Equal(t, 1, WarmupWindowLimitIn(1, 68))
		assert.Equal(t, 500, WarmupWindowLimitIn(500, 1))
	})
}

func TestSetNightPauseRequest_Validate(t *testing.T) {
	base := func() *SetNightPauseRequest {
		return &SetNightPauseRequest{WorkspaceID: "ws-1", Kind: NightPauseKindAutomation, ID: "flow-1", Mode: NightPauseModeHours, From: "01:00", To: "08:00"}
	}
	t.Run("a whole request passes", func(t *testing.T) {
		require.NoError(t, base().Validate())
	})
	t.Run("follow and never need no hours", func(t *testing.T) {
		follow := base()
		follow.Mode = NightPauseModeFollow
		require.NoError(t, follow.Validate())
		never := base()
		never.Mode = NightPauseModeNever
		require.NoError(t, never.Validate())
	})
	t.Run("the words of the decision on from equal to to", func(t *testing.T) {
		req := base()
		req.From, req.To = "03:00", "03:00"
		err := req.Validate()
		require.Error(t, err)
		assert.Equal(t, "The pause must end at another time than it starts", err.Error())
	})
	t.Run("one time in two texts is refused", func(t *testing.T) {
		req := base()
		req.From, req.To = "01:0", "01:00"
		err := req.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not a time of day", "the parse refuses it, not the equal-times check")
	})
	t.Run("the workspace_id, the kind and the id are required", func(t *testing.T) {
		req := base()
		req.WorkspaceID = ""
		require.ErrorContains(t, req.Validate(), "workspace_id is required")
		req = base()
		req.Kind = "campaign"
		require.ErrorContains(t, req.Validate(), `kind must be`)
		req = base()
		req.ID = ""
		require.ErrorContains(t, req.Validate(), "id is required")
	})
}

// The sending rule carries the night pause the way it carries its other rules: a document
// that does not name it keeps what is saved, and a default-merged decode never reads a zero
// mode as a rule.
func TestSendingRules_NightPause(t *testing.T) {
	t.Run("the default rules carry the default pause", func(t *testing.T) {
		assert.Equal(t, DefaultNightPauseRule(), DefaultSendingRules().NightPause)
	})

	t.Run("a document that names the rule replaces it whole; one that does not keeps the default", func(t *testing.T) {
		var rules SendingRules
		require.NoError(t, rules.UnmarshalJSON([]byte(`{"night_pause": {"mode": "never"}}`)))
		assert.Equal(t, NightPauseModeNever, rules.NightPause.Mode)

		var kept SendingRules
		require.NoError(t, kept.UnmarshalJSON([]byte(`{"bounce_stop_scope": "all"}`)))
		assert.Equal(t, DefaultNightPauseRule(), kept.NightPause)
	})

	t.Run("an update that does not name the rule keeps the saved one", func(t *testing.T) {
		var req UpdateSendingRulesRequest
		require.NoError(t, req.UnmarshalJSON([]byte(`{"workspace_id": "ws-1", "sending_rules": {"bounce_alert": {"enabled": false, "rate_pct": 3, "min_sent": 200}}}`)))
		require.NotNil(t, req.SendingRules)
		require.Contains(t, req.SendingRules.omittedKeys, "night_pause")

		saved := DefaultSendingRules()
		saved.NightPause = NightPauseRule{Mode: NightPauseModeNever}
		req.SendingRules.PreserveOmitted(saved)
		assert.Equal(t, NightPauseModeNever, req.SendingRules.NightPause.Mode)
	})

	t.Run("validate names the rule when it refuses it", func(t *testing.T) {
		rules := DefaultSendingRules()
		rules.NightPause = NightPauseRule{Mode: NightPauseModeHours, From: "03:00", To: "03:00", TimeZone: "Australia/Brisbane"}
		err := rules.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "night_pause:")
		assert.Contains(t, err.Error(), "The pause must end at another time than it starts")
	})
}

// What an integration allows in a day is what it allows in the hours the pause leaves open.
func TestSenderPaceCountsTheOpenHours(t *testing.T) {
	warming := SenderDomain{Domain: "warm.example.com", State: SenderDomainStateActive, WarmupEnabled: true, WarmupCap: func() *float64 { v := 2000.0; return &v }()}
	plain := SenderDomain{Domain: "plain.example.com", State: SenderDomainStateActive, DailyCap: 100000}
	one := []EmailProvider{{RateLimitPerMinute: 1}}
	fiveAQuarter := []EmailProvider{{RateLimitPerMinute: 6, Throttle: &ThrottleSettings{Enabled: true, MaxPerWindow: 5, WindowSeconds: 900}}}

	for _, c := range []struct {
		what    string
		record  SenderDomain
		via     []EmailProvider
		windows int
		code    string
		words   string
	}{
		{"one a minute, never paused", warming, one, 96, SenderLimitProvider, "About 1,440 a day"},
		{"one a minute, paused 01:00-08:00", warming, one, 68, SenderLimitProvider, "About 1,020 a day"},
		{"five a quarter hour, never paused", plain, fiveAQuarter, 96, SenderLimitIntegration, "About 480 a day"},
		{"five a quarter hour, paused 01:00-08:00", plain, fiveAQuarter, 68, SenderLimitIntegration, "About 340 a day"},
	} {
		code, words, perDay := SenderDayPace(&c.record, true, c.via, c.windows)
		require.NotNil(t, perDay, c.what)
		assert.Contains(t, words, "About "+thousands(*perDay)+" a day", c.what)
		assert.Equal(t, c.code, code, c.what)
		assert.Contains(t, words, c.words, c.what)
	}
}

func TestSenderDayPaceOfADomainThatSendsNothingAndOfOneWithoutALimit(t *testing.T) {
	held := SenderDomain{Domain: "held.example.com", State: SenderDomainStateHeldManual, DailyCap: 500}
	_, _, perDay := SenderDayPace(&held, true, nil, 96)
	require.NotNil(t, perDay)
	assert.Equal(t, 0, *perDay)
	free := SenderDomain{Domain: "free.example.com", State: SenderDomainStateActive}
	code, _, perDay := SenderDayPace(&free, false, nil, 96)
	assert.Equal(t, SenderLimitNone, code)
	assert.Nil(t, perDay)
}
