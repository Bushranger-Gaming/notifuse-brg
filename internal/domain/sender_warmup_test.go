package domain

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The curve, with literal numbers: 500 a day at 25% growth over 14 days. Day 0 is the start date.
func TestWarmupCapForDayCurve(t *testing.T) {
	want := []int{500, 625, 782, 977, 1221, 1526, 1908, 2385, 2981, 3726, 4657, 5821, 7276, 9095}
	for day, expected := range want {
		assert.Equal(t, expected, WarmupCapForDay(500, 25, day, 14), "day %d after the start date", day)
	}
	assert.Equal(t, 9095, WarmupCapForDay(500, 25, 14, 14), "it holds at the end of the ramp")
	assert.Equal(t, 9095, WarmupCapForDay(500, 25, 40, 14), "and for as long as the warm-up stays on")
	assert.Equal(t, 500, WarmupCapForDay(500, 25, -3, 14), "a day before the start is the start")

	t.Run("it is the ceiling, so a cap that is exact in whole numbers is not pushed up", func(t *testing.T) {
		assert.Equal(t, 110, WarmupCapForDay(100, 10, 1, 14), "100 * 1.1 is 110, not 111")
		assert.Equal(t, 121, WarmupCapForDay(100, 10, 2, 14))
		assert.Equal(t, 1000, WarmupCapForDay(1000, 7, 0, 14))
	})
	t.Run("a one day ramp is its start cap", func(t *testing.T) {
		assert.Equal(t, 300, WarmupCapForDay(300, 50, 5, 1))
	})
}

func TestWarmupWindowLimit(t *testing.T) {
	assert.Equal(t, 6, WarmupWindowLimit(500), "500 a day is 6 in a 15-minute window, the day's own cap stops the 576th")
	assert.Equal(t, 16, WarmupWindowLimit(1526))
	assert.Equal(t, 95, WarmupWindowLimit(9095))
	assert.Equal(t, 1, WarmupWindowLimit(1))
	assert.Equal(t, 0, WarmupWindowLimit(0))
}

func TestSenderDomainEffectiveDailyCap(t *testing.T) {
	day := func(n int) *int { return &n }
	warming := func(n int) *SenderDomain {
		return &SenderDomain{DailyCap: 480, WarmupEnabled: true, WarmupDay: day(n), WarmupStartCap: 500, WarmupGrowthPct: 25, WarmupDays: 14}
	}

	t.Run("warm-up on: the curve owns the cap and daily_cap is ignored", func(t *testing.T) {
		assert.Equal(t, 500, warming(1).EffectiveDailyCap())
		assert.Equal(t, 625, warming(2).EffectiveDailyCap())
		assert.Equal(t, 1526, warming(6).EffectiveDailyCap())
		assert.Equal(t, 9095, warming(14).EffectiveDailyCap())
		assert.Equal(t, 9095, warming(30).EffectiveDailyCap(), "a day past the ramp is its end")
		record := warming(2)
		record.DailyCap = 100000
		assert.Equal(t, 625, record.EffectiveDailyCap())
	})
	t.Run("a warm-up with no day yet is on day 1", func(t *testing.T) {
		record := &SenderDomain{WarmupEnabled: true, WarmupStartCap: 500, WarmupGrowthPct: 25, WarmupDays: 14}
		assert.Equal(t, 500, record.EffectiveDailyCap())
		assert.Equal(t, 625, record.TomorrowCap())
	})
	t.Run("warm-up off: the cap is daily_cap", func(t *testing.T) {
		record := warming(6)
		record.WarmupEnabled = false
		assert.Equal(t, 480, record.EffectiveDailyCap())
		assert.Equal(t, 480, record.TomorrowCap())
	})
	t.Run("tomorrow's cap is one point on, held at the end", func(t *testing.T) {
		assert.Equal(t, 782, warming(2).TomorrowCap())
		assert.Equal(t, 9095, warming(13).TomorrowCap(), "the 14th day is 9095")
		assert.Equal(t, 9095, warming(14).TomorrowCap())
	})
}

func TestJudgeWarmupDay(t *testing.T) {
	clean := SenderDayHealth{Sent: 1000, Deferred: 50, Bounced: 10, Complained: 0}
	t.Run("a clean day grows", func(t *testing.T) {
		got := JudgeWarmupDay(3, 14, true, clean)
		assert.Equal(t, 4, got.Day)
		assert.Equal(t, SenderWarmupOutcomeGrew, got.Outcome)
		assert.Equal(t, SenderWarmupStatusWarming, got.Status)
		assert.Contains(t, got.Reason, "clean day")
	})
	t.Run("a clean day at the end of the ramp stays and is warm", func(t *testing.T) {
		got := JudgeWarmupDay(14, 14, true, clean)
		assert.Equal(t, 14, got.Day)
		assert.Equal(t, SenderWarmupOutcomeSteady, got.Outcome)
		assert.Equal(t, SenderWarmupStatusWarm, got.Status)
		got = JudgeWarmupDay(13, 14, true, clean)
		assert.Equal(t, 14, got.Day)
		assert.Equal(t, SenderWarmupStatusWarm, got.Status, "the last step of the ramp is warm")
	})
	t.Run("a moderate miss holds", func(t *testing.T) {
		// 15% deferred: over the clean 10%, under the bad 25%.
		got := JudgeWarmupDay(5, 14, true, SenderDayHealth{Sent: 1000, Deferred: 150})
		assert.Equal(t, 5, got.Day)
		assert.Equal(t, SenderWarmupOutcomeHeld, got.Outcome)
		assert.Equal(t, SenderWarmupStatusHeld, got.Status)
		assert.Contains(t, got.Reason, "15% deferrals")
		// 3% bounced is the same: over 2%, under 5%.
		assert.Equal(t, SenderWarmupOutcomeHeld, JudgeWarmupDay(5, 14, true, SenderDayHealth{Sent: 1000, Bounced: 30}).Outcome)
		// One block-code message is not clean.
		got = JudgeWarmupDay(5, 14, true, SenderDayHealth{Sent: 1000, Blocked: 1})
		assert.Equal(t, SenderWarmupOutcomeHeld, got.Outcome)
		assert.Contains(t, got.Reason, "1 block-code message (clean needs zero)")
	})
	t.Run("a bad day steps back one", func(t *testing.T) {
		for name, health := range map[string]SenderDayHealth{
			"deferrals":  {Sent: 1000, Deferred: 260},
			"bounces":    {Sent: 1000, Bounced: 60},
			"complaints": {Sent: 1000, Complained: 4},
			"blocks":     {Sent: 500, Blocked: 25}, // exactly 5%
		} {
			got := JudgeWarmupDay(5, 14, true, health)
			assert.Equal(t, 4, got.Day, name)
			assert.Equal(t, SenderWarmupOutcomeSteppedBack, got.Outcome, name)
			assert.Equal(t, SenderWarmupStatusSteppedBack, got.Status, name)
			assert.Contains(t, got.Reason, "bad day", name)
		}
	})
	t.Run("a bad day on day 1 can't step back", func(t *testing.T) {
		got := JudgeWarmupDay(1, 14, true, SenderDayHealth{Sent: 1000, Bounced: 200})
		assert.Equal(t, 1, got.Day)
		assert.Equal(t, SenderWarmupOutcomeSteppedBack, got.Outcome)
		assert.Contains(t, got.Reason, "can't step back further")
	})
	t.Run("too little mail holds, never steps back, however it bounced", func(t *testing.T) {
		got := JudgeWarmupDay(5, 14, true, SenderDayHealth{Sent: 19, Bounced: 19})
		assert.Equal(t, 5, got.Day)
		assert.Equal(t, SenderWarmupOutcomeHeld, got.Outcome)
		assert.Contains(t, got.Reason, "not enough mail to judge (19 sent)")
		got = JudgeWarmupDay(5, 14, true, SenderDayHealth{Sent: 20})
		assert.Equal(t, 6, got.Day, "20 sends are enough to judge")
	})
	t.Run("an unreadable day holds, gates on or off", func(t *testing.T) {
		for _, gates := range []bool{true, false} {
			got := JudgeWarmupDay(5, 14, gates, SenderDayHealth{Sent: 500, Unreadable: "no rows"})
			assert.Equal(t, 5, got.Day)
			assert.Equal(t, SenderWarmupOutcomeHeld, got.Outcome)
			assert.Contains(t, got.Reason, "health unreadable: no rows")
		}
	})
	t.Run("a count above the sends is a counting error, never judged", func(t *testing.T) {
		got := JudgeWarmupDay(5, 14, false, SenderDayHealth{Sent: 5, Deferred: 12})
		assert.Equal(t, 5, got.Day)
		assert.Equal(t, SenderWarmupOutcomeHeld, got.Outcome)
		assert.Contains(t, got.Reason, "12 deferred messages against 5 sent")
	})
	t.Run("gates off grows regardless of the health", func(t *testing.T) {
		got := JudgeWarmupDay(5, 14, false, SenderDayHealth{Sent: 1000, Bounced: 400})
		assert.Equal(t, 6, got.Day)
		assert.Equal(t, SenderWarmupOutcomeGrew, got.Outcome)
	})
}

func TestBounceStopReached(t *testing.T) {
	assert.True(t, BounceStopReached(100, 5, 5), "5 of 100 is the threshold")
	assert.False(t, BounceStopReached(100, 4, 5))
	assert.True(t, BounceStopReached(1000, 53, 5))
	assert.False(t, BounceStopReached(19, 19, 5), "below the minimum volume the rate says nothing")
	assert.True(t, BounceStopReached(20, 1, 5), "20 sends is the minimum, and 1 of 20 is 5%")
	assert.False(t, BounceStopReached(100, 0, 5))
	assert.False(t, BounceStopReached(100, 50, 0), "no threshold is no stop")
	assert.Equal(t, "5.3% of today's emails bounced", BounceStopReason(1000, 53))
	assert.Equal(t, "5% of today's emails bounced", BounceStopReason(100, 5))
}

func TestBrisbaneDay(t *testing.T) {
	// Brisbane is UTC+10, no daylight saving.
	assert.Equal(t, "2026-12-12", BrisbaneDayString(time.Date(2026, 12, 11, 14, 0, 0, 0, time.UTC)), "14:00 UTC is midnight in Brisbane")
	assert.Equal(t, "2026-12-11", BrisbaneDayString(time.Date(2026, 12, 11, 13, 59, 59, 0, time.UTC)))
	assert.Equal(t, "2026-07-01", BrisbaneDayString(time.Date(2026, 6, 30, 14, 0, 0, 0, time.UTC)), "winter is the same offset")
	start := BrisbaneDay(time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC))
	assert.Equal(t, time.Date(2026, 12, 11, 14, 0, 0, 0, time.UTC), start.UTC())
}

func TestUpdateSenderDomainRequestWarmupSettings(t *testing.T) {
	now := time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)
	intPtr := func(v int) *int { return &v }
	floatPtr := func(v float64) *float64 { return &v }
	boolPtr := func(v bool) *bool { return &v }
	strPtr := func(v string) *string { return &v }

	t.Run("validation", func(t *testing.T) {
		base := func() UpdateSenderDomainRequest {
			return UpdateSenderDomainRequest{WorkspaceID: "w", Domain: "mail.example.com"}
		}
		cases := map[string]func(*UpdateSenderDomainRequest){
			"warmup_start_cap must be at least 1":         func(r *UpdateSenderDomainRequest) { r.WarmupStartCap = intPtr(0) },
			"warmup_growth_pct must be between 1 and 100": func(r *UpdateSenderDomainRequest) { r.WarmupGrowthPct = floatPtr(101) },
			"warmup_growth_pct":                           func(r *UpdateSenderDomainRequest) { r.WarmupGrowthPct = floatPtr(0.5) },
			"warmup_days must be between 1 and 60":        func(r *UpdateSenderDomainRequest) { r.WarmupDays = intPtr(61) },
			"warmup_days":                                 func(r *UpdateSenderDomainRequest) { r.WarmupDays = intPtr(0) },
			"bounce_stop_threshold_pct must be between":   func(r *UpdateSenderDomainRequest) { r.BounceStopThresholdPct = floatPtr(51) },
			"bounce_stop_threshold_pct":                   func(r *UpdateSenderDomainRequest) { r.BounceStopThresholdPct = floatPtr(0.9) },
			"feedback_source must be one of":              func(r *UpdateSenderDomainRequest) { r.FeedbackSource = strPtr("csv") },
		}
		for want, mutate := range cases {
			req := base()
			mutate(&req)
			err := req.Validate()
			require.Error(t, err, want)
			assert.Contains(t, err.Error(), want)
		}
		ok := base()
		ok.WarmupStartCap, ok.WarmupGrowthPct, ok.WarmupDays = intPtr(1), floatPtr(100), intPtr(60)
		ok.BounceStopThresholdPct, ok.FeedbackSource = floatPtr(50), strPtr(SenderFeedbackMessageHistory)
		assert.NoError(t, ok.Validate(), "the edges of every range are allowed")
		ok.WarmupGrowthPct, ok.WarmupDays, ok.BounceStopThresholdPct, ok.WarmupStartCap = floatPtr(1), intPtr(1), floatPtr(1), intPtr(500)
		assert.NoError(t, ok.Validate())
	})

	t.Run("a domain with no record gets the defaults", func(t *testing.T) {
		req := UpdateSenderDomainRequest{Domain: "mail.example.com"}
		record := req.AppliedTo(nil, now, "u")
		assert.False(t, record.WarmupEnabled)
		assert.Equal(t, 500, record.WarmupStartCap)
		assert.Equal(t, 25.0, record.WarmupGrowthPct)
		assert.Equal(t, 14, record.WarmupDays)
		assert.True(t, record.BounceStopEnabled)
		assert.Equal(t, 5.0, record.BounceStopThresholdPct)
		assert.Nil(t, record.FeedbackSource)
		assert.Equal(t, 480, record.EffectiveDailyCap(), "nothing about the cap changes until the warm-up is switched on")
	})

	t.Run("switching it on starts the ramp today on day 1", func(t *testing.T) {
		req := UpdateSenderDomainRequest{Domain: "mail.example.com", WarmupEnabled: boolPtr(true), FeedbackSource: strPtr(SenderFeedbackUnioneEvents)}
		record := req.AppliedTo(nil, now, "u")
		assert.True(t, record.WarmupEnabled)
		require.NotNil(t, record.WarmupDay)
		assert.Equal(t, 1, *record.WarmupDay)
		require.NotNil(t, record.WarmupStartDate)
		assert.Equal(t, now, *record.WarmupStartDate)
		assert.Equal(t, SenderWarmupStatusWarming, *record.WarmupStatus)
		assert.Equal(t, 500, record.EffectiveDailyCap())
		assert.Equal(t, SenderFeedbackUnioneEvents, *record.FeedbackSource)
	})

	t.Run("a ramp moved in names its own day", func(t *testing.T) {
		req := UpdateSenderDomainRequest{Domain: "mail.example.com", WarmupEnabled: boolPtr(true), WarmupDay: intPtr(6)}
		record := req.AppliedTo(nil, now, "u")
		assert.Equal(t, 6, *record.WarmupDay)
		assert.Equal(t, 1526, record.EffectiveDailyCap())
	})

	t.Run("switching it off gives the cap back to daily_cap", func(t *testing.T) {
		day := 6
		existing := &SenderDomain{Domain: "mail.example.com", DailyCap: 480, WarmupEnabled: true, WarmupDay: &day,
			WarmupStartCap: 500, WarmupGrowthPct: 25, WarmupDays: 14}
		req := UpdateSenderDomainRequest{Domain: "mail.example.com", WarmupEnabled: boolPtr(false)}
		record := req.AppliedTo(existing, now, "u")
		assert.False(t, record.WarmupEnabled)
		assert.Equal(t, SenderWarmupStatusOff, *record.WarmupStatus)
		assert.Equal(t, 480, record.EffectiveDailyCap())
	})

	t.Run("saving the settings of a running warm-up does not restart it", func(t *testing.T) {
		day := 6
		existing := &SenderDomain{Domain: "mail.example.com", DailyCap: 480, WarmupEnabled: true, WarmupDay: &day,
			WarmupStartCap: 500, WarmupGrowthPct: 25, WarmupDays: 14}
		req := UpdateSenderDomainRequest{Domain: "mail.example.com", WarmupEnabled: boolPtr(true), WarmupGrowthPct: floatPtr(30)}
		record := req.AppliedTo(existing, now, "u")
		assert.Equal(t, 6, *record.WarmupDay)
		assert.Equal(t, 30.0, record.WarmupGrowthPct)
	})
}

func TestEligibilityUsesTheWarmupCap(t *testing.T) {
	day := 3
	record := &SenderDomain{Domain: "mail.example.com", DailyCap: 100000, State: SenderDomainStateActive,
		WarmupEnabled: true, WarmupDay: &day, WarmupStartCap: 500, WarmupGrowthPct: 25, WarmupDays: 14}

	answer := CheckSenderEligibility(record, 781, SenderSendContext{})
	require.True(t, answer.Eligible)
	assert.Equal(t, 782, answer.DailyCap, "the warm-up's day 3, not daily_cap")
	assert.Equal(t, 1, answer.RoomToday)

	answer = CheckSenderEligibility(record, 782, SenderSendContext{})
	assert.False(t, answer.Eligible)
	assert.True(t, strings.Contains(answer.Reason, "782 sent of 782 today"), answer.Reason)

	record.WarmupEnabled = false
	answer = CheckSenderEligibility(record, 782, SenderSendContext{})
	assert.True(t, answer.Eligible, "warm-up off: daily_cap is the cap again")
	assert.Equal(t, 100000, answer.DailyCap)
}
