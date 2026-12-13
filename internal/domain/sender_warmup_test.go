package domain

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The growth scale, with literal numbers: 500 on day 1, days 2-5 grow 25%, 6-10 15%, 11-14
// 10%, and 3% a day forever after. The limit itself is exact; the whole email shown is the
// nearest one.
func TestWarmupScaleCleanDays(t *testing.T) {
	scale := SenderWarmupScale{StartLimit: 500, Steps: DefaultWarmupSteps(), BadDayCutPct: 25, MinUsePct: 50}
	clean := SenderDayHealth{Sent: 10000, Deferred: 100, Bounced: 10} // clean, and always half the limit used

	want := []int{500, 625, 781, 977, 1221, 1404, 1614, 1857, 2135, 2455, 2701, 2971, 3268, 3595}
	limit := scale.StartLimit
	for day := 1; day <= 14; day++ {
		assert.Equal(t, want[day-1], WarmupRoundCap(limit), "day %d", day)
		got := JudgeWarmupDay(day, limit, scale, true, false, false, clean)
		assert.Equal(t, day+1, got.Day, "day %d clean and used grows to the next", day)
		assert.Equal(t, SenderWarmupOutcomeGrew, got.Outcome)
		limit = got.Cap
	}
	assert.Equal(t, 3703, WarmupRoundCap(limit), "day 15 grows 3% forever")
	for day := 15; day < 30; day++ {
		limit = JudgeWarmupDay(day, limit, scale, true, false, false, clean).Cap
	}
	assert.Equal(t, 5769, WarmupRoundCap(limit), "day 30")
	// The exact limit is not the rounded one: it is what the record keeps.
	assert.InDelta(t, 5768.54, limit, 0.01, "kept exactly, rounded only where used or shown")
	assert.Equal(t, 3.0, scale.Steps[len(scale.Steps)-1].GrowthPct)
}

// The step a day falls in: day 1 is the start, and the last step has no end.
func TestWarmupGrowthForDay(t *testing.T) {
	steps := DefaultWarmupSteps()
	assert.Equal(t, 0.0, WarmupGrowthForDay(steps, 1))
	assert.Equal(t, 25.0, WarmupGrowthForDay(steps, 2))
	assert.Equal(t, 25.0, WarmupGrowthForDay(steps, 5))
	assert.Equal(t, 15.0, WarmupGrowthForDay(steps, 6))
	assert.Equal(t, 15.0, WarmupGrowthForDay(steps, 10))
	assert.Equal(t, 10.0, WarmupGrowthForDay(steps, 11))
	assert.Equal(t, 10.0, WarmupGrowthForDay(steps, 14))
	assert.Equal(t, 3.0, WarmupGrowthForDay(steps, 15))
	assert.Equal(t, 3.0, WarmupGrowthForDay(steps, 400))
	// A scale nobody validated is read as the defaults, so it never stops a domain's growth.
	assert.Equal(t, 3.0, WarmupGrowthForDay(nil, 400))
	assert.Equal(t, 25.0, WarmupGrowthForDay([]WarmupStep{{UntilDay: nil, GrowthPct: 150}}, 2), "an unreadable scale is the defaults")
}

// A bad day in each of the four steps cuts the limit by the cut share and moves the day on;
// clean days after it grow again from the lower limit, by the step of the day's number.
func TestWarmupBadDayInEachStep(t *testing.T) {
	scale := SenderWarmupScale{StartLimit: 500, Steps: DefaultWarmupSteps(), BadDayCutPct: 25, MinUsePct: 50}
	clean := SenderDayHealth{Sent: 10000}
	bad := SenderDayHealth{Sent: 10000, Bounced: 600} // 6%: over the bad 5%

	cases := []struct {
		day      int
		limit    float64
		wantCap  int // the limit after the bad day, rounded
		wantNext int // the day number after it
	}{
		{2, 625, 500, 3},     // cut below the start limit: never below the start
		{5, 1221, 916, 6},    // 1221 * 0.75 = 915.75 -> 916, and day 6 grows 15%
		{10, 2455, 1841, 11}, // 2455.27 * 0.75 = 1841.45
		{15, 3703, 2777, 16}, // the endless step cuts the same
	}
	for _, c := range cases {
		got := JudgeWarmupDay(c.day, c.limit, scale, true, false, false, bad)
		assert.Equal(t, c.wantNext, got.Day, "day %d: a bad day still moves the day on", c.day)
		assert.Equal(t, c.wantCap, WarmupRoundCap(got.Cap), "day %d", c.day)
		assert.Equal(t, SenderWarmupOutcomeSteppedBack, got.Outcome)
		// A clean day after it grows from the lower limit, by the new day's step.
		next := JudgeWarmupDay(got.Day, got.Cap, scale, true, false, false, clean)
		assert.Equal(t, got.Day+1, next.Day)
		assert.InDelta(t, got.Cap*(1+WarmupGrowthForDay(scale.Steps, got.Day+1)/100), next.Cap, 1e-9)
	}
}

func TestWarmupBadDays(t *testing.T) {
	scale := SenderWarmupScale{StartLimit: 500, Steps: DefaultWarmupSteps(), BadDayCutPct: 25, MinUsePct: 50}
	bad := SenderDayHealth{Sent: 1000, Bounced: 60} // 6% of any limit under 1200: over the bad 5%

	t.Run("two bad days in a row cut twice", func(t *testing.T) {
		first := JudgeWarmupDay(10, 2455, scale, true, false, false, bad)
		second := JudgeWarmupDay(first.Day, first.Cap, scale, true, false, false, bad)
		assert.Equal(t, 11, first.Day)
		assert.Equal(t, 12, second.Day, "the day moves on; the limit carries the two cuts")
		assert.Equal(t, 1381, WarmupRoundCap(second.Cap), "2455 * 0.75 * 0.75 = 1381.09")
	})

	t.Run("a bad day at the start limit stays 500", func(t *testing.T) {
		got := JudgeWarmupDay(1, 500, scale, true, false, false, bad)
		assert.Equal(t, 2, got.Day, "the day still moves on")
		assert.Equal(t, 500.0, got.Cap, "never below the start limit")
	})

	t.Run("a held day moves neither day nor limit", func(t *testing.T) {
		got := JudgeWarmupDay(7, 1614.3798828125, scale, true, false, false, SenderDayHealth{Sent: 1000, Deferred: 150})
		assert.Equal(t, 7, got.Day)
		assert.Equal(t, 1614.3798828125, got.Cap)
		assert.Equal(t, SenderWarmupOutcomeHeld, got.Outcome)
	})

	t.Run("a bad day with 30 sent still cuts", func(t *testing.T) {
		got := JudgeWarmupDay(7, 1614.3798828125, scale, true, false, false, SenderDayHealth{Sent: 30, Bounced: 5})
		assert.Equal(t, 8, got.Day)
		assert.Equal(t, 1211, WarmupRoundCap(got.Cap))
	})

	t.Run("a day with too little mail to judge holds, however it bounced", func(t *testing.T) {
		got := JudgeWarmupDay(7, 1614, scale, true, false, false, SenderDayHealth{Sent: 19, Bounced: 19})
		assert.Equal(t, 7, got.Day)
		assert.Equal(t, SenderWarmupOutcomeHeld, got.Outcome)
		assert.Contains(t, got.Reason, "not enough mail to judge (19 sent)")
	})
}

// The use rule, at a limit of 500: 245 sent clean holds, 250 sent clean grows; setting 0
// grows at 30 sent; the rule also applies with the gates off.
func TestWarmupUseRule(t *testing.T) {
	withUse := SenderWarmupScale{StartLimit: 500, Steps: DefaultWarmupSteps(), BadDayCutPct: 25, MinUsePct: 50}
	off := withUse
	off.MinUsePct = 0
	clean245 := SenderDayHealth{Sent: 245}
	clean250 := SenderDayHealth{Sent: 250}

	t.Run("245 of 500 sent clean holds, 250 grows", func(t *testing.T) {
		got := JudgeWarmupDay(3, 500, withUse, true, false, false, clean245)
		assert.Equal(t, 3, got.Day)
		assert.Equal(t, SenderWarmupOutcomeHeld, got.Outcome)
		assert.Contains(t, got.Reason, "245 of 500 sent; the limit grows once 50% of it is used")

		got = JudgeWarmupDay(3, 500, withUse, true, false, false, clean250)
		assert.Equal(t, 4, got.Day)
		assert.Equal(t, 625.0, got.Cap)
		assert.Equal(t, SenderWarmupOutcomeGrew, got.Outcome)
	})

	t.Run("setting 0 grows at 30 sent", func(t *testing.T) {
		got := JudgeWarmupDay(3, 500, off, true, false, false, SenderDayHealth{Sent: 30})
		assert.Equal(t, 4, got.Day)
		assert.Equal(t, SenderWarmupOutcomeGrew, got.Outcome)
	})

	t.Run("the use rule also applies with gates off", func(t *testing.T) {
		got := JudgeWarmupDay(3, 500, withUse, false, false, false, SenderDayHealth{Sent: 245, Bounced: 100})
		assert.Equal(t, 3, got.Day, "gates off grows whatever the day looked like, use excepted")
		assert.Contains(t, got.Reason, "245 of 500 sent")

		got = JudgeWarmupDay(3, 500, withUse, false, false, false, SenderDayHealth{Sent: 260, Bounced: 104})
		assert.Equal(t, 4, got.Day)
		assert.Equal(t, SenderWarmupOutcomeGrew, got.Outcome)
		assert.Contains(t, got.Reason, "gates off")
	})

	t.Run("a day the stop fired is a bad day even diluted below the threshold, gates on or off", func(t *testing.T) {
		for _, gates := range []bool{true, false} {
			got := JudgeWarmupDay(3, 500, withUse, gates, true, false, SenderDayHealth{Sent: 1000, Bounced: 10})
			assert.Equal(t, 4, got.Day, "gates %v", gates)
			assert.Equal(t, SenderWarmupOutcomeSteppedBack, got.Outcome, "gates %v", gates)
			assert.Equal(t, 500.0, got.Cap, "gates %v: cut to the start limit", gates)
			assert.Contains(t, got.Reason, "the bounce stop held the domain")
		}
	})

	t.Run("gates off grows regardless of the health", func(t *testing.T) {
		got := JudgeWarmupDay(5, 1221, withUse, false, false, false, SenderDayHealth{Sent: 1000, Bounced: 400})
		assert.Equal(t, 6, got.Day)
		assert.Equal(t, SenderWarmupOutcomeGrew, got.Outcome)
	})

	t.Run("a stop day is a bad day also when its feedback cannot be read, or its counts fail Check()", func(t *testing.T) {
		for _, gates := range []bool{true, false} {
			unread := JudgeWarmupDay(5, 1221, withUse, gates, true, false, SenderDayHealth{Sent: 500, Unreadable: "no rows"})
			assert.Equal(t, 6, unread.Day, "gates %v", gates)
			assert.Equal(t, SenderWarmupOutcomeSteppedBack, unread.Outcome, "gates %v", gates)
			assert.Equal(t, 916.0, math.Round(unread.Cap), "gates %v: 1221 cut 25%%", gates)

			counting := JudgeWarmupDay(5, 1221, withUse, gates, true, false, SenderDayHealth{Sent: 100, Bounced: 150})
			assert.Equal(t, SenderWarmupOutcomeSteppedBack, counting.Outcome, "gates %v: counts above the sends", gates)
			assert.Equal(t, 6, counting.Day, "gates %v", gates)
		}
		// Without the stop the same two days still hold.
		assert.Equal(t, SenderWarmupOutcomeHeld, JudgeWarmupDay(5, 1221, withUse, true, false, false, SenderDayHealth{Sent: 500, Unreadable: "no rows"}).Outcome)
		assert.Equal(t, SenderWarmupOutcomeHeld, JudgeWarmupDay(5, 1221, withUse, true, false, false, SenderDayHealth{Sent: 100, Bounced: 150}).Outcome)
	})

	t.Run("an unreadable day holds, gates on or off", func(t *testing.T) {
		for _, gates := range []bool{true, false} {
			got := JudgeWarmupDay(5, 1221, withUse, gates, false, false, SenderDayHealth{Sent: 500, Unreadable: "no rows"})
			assert.Equal(t, 5, got.Day)
			assert.Equal(t, SenderWarmupOutcomeHeld, got.Outcome)
			assert.Contains(t, got.Reason, "health unreadable: no rows")
		}
	})
}

// A day also counts as used when the sender was really held by its limit: the cap slides over
// 24 hours, so a late-evening burst leaves the next morning little room, and that is not
// "barely used". It takes the minimum volume behind it.
func TestWarmupUseRuleCountsADayHeldByItsLimit(t *testing.T) {
	scale := SenderWarmupScale{StartLimit: 500, Steps: DefaultWarmupSteps(), BadDayCutPct: 25, MinUsePct: 50}

	got := JudgeWarmupDay(4, 625, scale, true, false, true, SenderDayHealth{Sent: 125})
	assert.Equal(t, SenderWarmupOutcomeGrew, got.Outcome, "125 of 625 sent while the window was full is used")
	assert.Equal(t, 5, got.Day)

	got = JudgeWarmupDay(4, 625, scale, true, false, false, SenderDayHealth{Sent: 125})
	assert.Equal(t, SenderWarmupOutcomeHeld, got.Outcome, "the same count with room to spare is not used")
	got = JudgeWarmupDay(4, 625, scale, true, false, false, SenderDayHealth{Sent: 30})
	assert.Equal(t, SenderWarmupOutcomeHeld, got.Outcome, "30 sent and nothing waiting is not used")
	assert.Contains(t, got.Reason, "30 of 625 sent")

	got = JudgeWarmupDay(4, 625, scale, true, false, true, SenderDayHealth{Sent: SenderWarmupMinSent - 1})
	assert.Equal(t, SenderWarmupOutcomeHeld, got.Outcome, "under the minimum volume nothing is judged, held by the limit or not")
	assert.Equal(t, 4, got.Day)
}

func TestJudgeWarmupDayHealthThresholds(t *testing.T) {
	scale := SenderWarmupScale{StartLimit: 500, Steps: DefaultWarmupSteps(), BadDayCutPct: 25, MinUsePct: 50}

	t.Run("a moderate miss holds", func(t *testing.T) {
		// 15% deferred: over the clean 10%, under the bad 25%.
		got := JudgeWarmupDay(5, 1221, scale, true, false, false, SenderDayHealth{Sent: 1000, Deferred: 150})
		assert.Equal(t, 5, got.Day)
		assert.Equal(t, SenderWarmupOutcomeHeld, got.Outcome)
		assert.Contains(t, got.Reason, "15% deferrals")
		// 3% bounced is the same: over 2%, under 5%.
		assert.Equal(t, SenderWarmupOutcomeHeld, JudgeWarmupDay(5, 1221, scale, true, false, false, SenderDayHealth{Sent: 1000, Bounced: 30}).Outcome)
		// One block-code message is not clean.
		got = JudgeWarmupDay(5, 1221, scale, true, false, false, SenderDayHealth{Sent: 1000, Blocked: 1})
		assert.Equal(t, SenderWarmupOutcomeHeld, got.Outcome)
		assert.Contains(t, got.Reason, "1 block-code message (clean needs zero)")
	})
	t.Run("a bad day by the rates", func(t *testing.T) {
		for name, health := range map[string]SenderDayHealth{
			"deferrals":  {Sent: 1000, Deferred: 260},
			"bounces":    {Sent: 1000, Bounced: 60},
			"complaints": {Sent: 1000, Complained: 4},
			"blocks":     {Sent: 500, Blocked: 25}, // exactly 5%
		} {
			got := JudgeWarmupDay(5, 1221, scale, true, false, false, health)
			assert.Equal(t, SenderWarmupOutcomeSteppedBack, got.Outcome, name)
			assert.Equal(t, 6, got.Day, name)
			assert.Contains(t, got.Reason, "bad day", name)
		}
	})
	t.Run("a count above the sends is a counting error, never judged", func(t *testing.T) {
		got := JudgeWarmupDay(5, 1221, scale, false, false, false, SenderDayHealth{Sent: 5, Deferred: 12})
		assert.Equal(t, 5, got.Day)
		assert.Equal(t, SenderWarmupOutcomeHeld, got.Outcome)
		assert.Contains(t, got.Reason, "12 deferred messages against 5 sent")
	})
	t.Run("twenty sends are enough to judge", func(t *testing.T) {
		noUse := scale
		noUse.MinUsePct = 0
		got := JudgeWarmupDay(5, 500, noUse, true, false, false, SenderDayHealth{Sent: 20})
		assert.Equal(t, 6, got.Day)
	})
}

func TestWarmupWindowLimit(t *testing.T) {
	assert.Equal(t, 6, WarmupWindowLimit(500), "500 a day is 6 in a 15-minute window, the day's own cap stops the 576th")
	assert.Equal(t, 16, WarmupWindowLimit(1526))
	assert.Equal(t, 9, WarmupWindowLimit(781), "the rounded limit of an exact 781.25")
	assert.Equal(t, 1, WarmupWindowLimit(1))
	assert.Equal(t, 0, WarmupWindowLimit(0))
}

func TestValidateWarmupSteps(t *testing.T) {
	assert.NoError(t, ValidateWarmupSteps(DefaultWarmupSteps()))
	five := 5
	assert.NoError(t, ValidateWarmupSteps([]WarmupStep{{UntilDay: &five, GrowthPct: 20}, {UntilDay: nil, GrowthPct: 3}}))
	assert.NoError(t, ValidateWarmupSteps([]WarmupStep{{UntilDay: nil, GrowthPct: 0}}), "a scale that never grows is a valid one")

	step := func(until int, growth float64) WarmupStep { return WarmupStep{UntilDay: &until, GrowthPct: growth} }
	for name, steps := range map[string][]WarmupStep{
		"no steps":        {},
		"eleven steps":    {step(2, 1), step(3, 1), step(4, 1), step(5, 1), step(6, 1), step(7, 1), step(8, 1), step(9, 1), step(10, 1), step(11, 1), {UntilDay: nil, GrowthPct: 1}},
		"from day 1":      {step(1, 10), {UntilDay: nil, GrowthPct: 3}},
		"not rising":      {step(10, 10), step(10, 5), {UntilDay: nil, GrowthPct: 3}},
		"falling":         {step(10, 10), step(5, 5), {UntilDay: nil, GrowthPct: 3}},
		"null not last":   {{UntilDay: nil, GrowthPct: 3}, step(10, 10)},
		"last not null":   {step(5, 10), step(10, 10)},
		"growth over 100": {step(5, 101), {UntilDay: nil, GrowthPct: 3}},
		"growth negative": {step(5, -1), {UntilDay: nil, GrowthPct: 3}},
	} {
		err := ValidateWarmupSteps(steps)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), "warmup_steps", name)
	}
}

func TestBounceStopReached(t *testing.T) {
	assert.True(t, BounceStopReached(100, 5, 5), "5 of 100 is the threshold")
	assert.False(t, BounceStopReached(100, 4, 5))
	assert.True(t, BounceStopReached(1000, 53, 5))
	assert.False(t, BounceStopReached(19, 19, 5), "below the minimum volume the rate says nothing")
	assert.False(t, BounceStopReached(20, 1, 5), "one bounce among the first 20 emails does not stop a sender")
	assert.False(t, BounceStopReached(99, 10, 5), "99 sent is under the stop's minimum, whatever bounced")
	assert.True(t, BounceStopReached(100, 5, 5))
	assert.False(t, BounceStopReached(100, 4, 5))
	assert.False(t, BounceStopReached(100, 0, 5))
	assert.False(t, BounceStopReached(100, 50, 0), "no threshold is no stop")
	assert.Equal(t, "5.3% of today's emails bounced", BounceStopReason(1000, 53))
	assert.Equal(t, "5% of today's emails bounced", BounceStopReason(100, 5))
}

func TestSenderDomainEffectiveDailyCap(t *testing.T) {
	day := func(n int) *int { return &n }
	limit := func(v float64) *float64 { return &v }
	warming := func(n int, cap float64) *SenderDomain {
		record := &SenderDomain{DailyCap: 480, WarmupEnabled: true, WarmupDay: day(n),
			WarmupStartCap: 500, WarmupSteps: DefaultWarmupSteps(), WarmupBadDayCutPct: 25, WarmupMinUsePct: 50}
		if cap > 0 {
			record.WarmupCap = limit(cap)
		}
		return record
	}

	t.Run("warm-up on: the exact limit owns the cap and daily_cap is ignored", func(t *testing.T) {
		assert.Equal(t, 500, warming(1, 0).EffectiveDailyCap())
		assert.Equal(t, 625, warming(2, 625).EffectiveDailyCap())
		assert.Equal(t, 781, warming(3, 781.25).EffectiveDailyCap(), "rounded to the nearest whole email")
		record := warming(2, 625)
		record.DailyCap = 100000
		assert.Equal(t, 625, record.EffectiveDailyCap())
	})
	t.Run("a warm-up with no day yet is on day 1", func(t *testing.T) {
		record := warming(0, 0)
		assert.Equal(t, 500, record.EffectiveDailyCap())
		assert.Equal(t, 625, WarmupRoundCap(record.TomorrowCapIfClean()))
	})
	t.Run("warm-up off: the cap is daily_cap", func(t *testing.T) {
		record := warming(6, 1403.81)
		record.WarmupEnabled = false
		assert.Equal(t, 480, record.EffectiveDailyCap())
		assert.Equal(t, 480, WarmupRoundCap(record.TomorrowCapIfClean()))
		assert.Equal(t, 480, WarmupRoundCap(record.TomorrowCapIfBad()))
	})
	t.Run("tomorrow's cap both ways", func(t *testing.T) {
		record := warming(10, 2455.27) // day 10: the next day's step is 10%
		assert.Equal(t, 2701, WarmupRoundCap(record.TomorrowCapIfClean()))
		assert.Equal(t, 1841, WarmupRoundCap(record.TomorrowCapIfBad()))
		assert.Equal(t, 10.0, record.NextGrowthPct())
	})
	t.Run("held by hand: a clean day changes nothing, a bad day still cuts", func(t *testing.T) {
		record := warming(2, 625)
		assert.False(t, record.WarmupHeldByHand())
		hold := true
		record.WarmupHold = &hold
		assert.True(t, record.WarmupHeldByHand())
		assert.Equal(t, 625, WarmupRoundCap(record.TomorrowCapIfClean()))
		assert.Equal(t, 781, WarmupRoundCap(record.TomorrowCapWithoutHold()))
		assert.Equal(t, 500, WarmupRoundCap(record.TomorrowCapIfBad()))
		assert.True(t, *record.WarmupHold, "asking what would have been leaves the hold alone")
		record.WarmupEnabled = false
		assert.False(t, record.WarmupHeldByHand(), "no warm-up, nothing to hold")
		assert.Equal(t, 480, WarmupRoundCap(record.TomorrowCapIfClean()))
	})
	t.Run("a limit below the start is cut no further, and reads as itself", func(t *testing.T) {
		record := warming(3, 100)
		assert.Equal(t, 100.0, record.WarmupLimit(), "what is stored is the limit; the floor is a cut's, not a read's")
		got := JudgeWarmupDay(3, 100, record.WarmupScale(), true, false, false, SenderDayHealth{Sent: 100, Bounced: 10})
		assert.Equal(t, 500.0, got.Cap, "a bad day never cuts below the start limit")
	})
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
		until := 3
		cases := map[string]func(*UpdateSenderDomainRequest){
			"warmup_start_cap must be at least 1":     func(r *UpdateSenderDomainRequest) { r.WarmupStartCap = intPtr(0) },
			"warmup_bad_day_cut_pct must be between":  func(r *UpdateSenderDomainRequest) { r.WarmupBadDayCutPct = floatPtr(91) },
			"warmup_bad_day_cut_pct":                  func(r *UpdateSenderDomainRequest) { r.WarmupBadDayCutPct = floatPtr(-1) },
			"warmup_min_use_pct must be between":      func(r *UpdateSenderDomainRequest) { r.WarmupMinUsePct = floatPtr(101) },
			"warmup_min_use_pct":                      func(r *UpdateSenderDomainRequest) { r.WarmupMinUsePct = floatPtr(-0.5) },
			"warmup_cap must be at least 1":           func(r *UpdateSenderDomainRequest) { r.WarmupCap = floatPtr(0) },
			"warmup_steps must hold between 1 and 10": func(r *UpdateSenderDomainRequest) { r.WarmupSteps = []WarmupStep{} },
			"warmup_steps[0].until_day must be at least 2": func(r *UpdateSenderDomainRequest) {
				r.WarmupSteps = []WarmupStep{{UntilDay: intPtr(1), GrowthPct: 10}, {UntilDay: nil, GrowthPct: 3}}
			},
			"warmup_steps[1].until_day must rise strictly": func(r *UpdateSenderDomainRequest) {
				r.WarmupSteps = []WarmupStep{{UntilDay: intPtr(5), GrowthPct: 10}, {UntilDay: &until, GrowthPct: 3}, {UntilDay: nil, GrowthPct: 3}}
			},
			"warmup_steps[0].until_day: only the last step may leave it null": func(r *UpdateSenderDomainRequest) {
				r.WarmupSteps = []WarmupStep{{UntilDay: nil, GrowthPct: 10}, {UntilDay: nil, GrowthPct: 3}}
			},
			"warmup_steps[0].until_day: the last step must be null": func(r *UpdateSenderDomainRequest) {
				r.WarmupSteps = []WarmupStep{{UntilDay: intPtr(5), GrowthPct: 10}}
			},
			"warmup_steps[0].growth_pct must be between 0 and 100": func(r *UpdateSenderDomainRequest) {
				r.WarmupSteps = []WarmupStep{{UntilDay: intPtr(5), GrowthPct: 150}, {UntilDay: nil, GrowthPct: 3}}
			},
			"bounce_stop_threshold_pct must be between": func(r *UpdateSenderDomainRequest) { r.BounceStopThresholdPct = floatPtr(51) },
			"bounce_stop_threshold_pct":                 func(r *UpdateSenderDomainRequest) { r.BounceStopThresholdPct = floatPtr(0.9) },
			"feedback_source must be one of":            func(r *UpdateSenderDomainRequest) { r.FeedbackSource = strPtr("csv") },
		}
		for want, mutate := range cases {
			req := base()
			mutate(&req)
			err := req.Validate()
			require.Error(t, err, want)
			assert.Contains(t, err.Error(), want)
		}
		ok := base()
		ok.WarmupStartCap = intPtr(1)
		ok.WarmupSteps = DefaultWarmupSteps()
		ok.WarmupBadDayCutPct, ok.WarmupMinUsePct, ok.WarmupCap = floatPtr(90), floatPtr(100), floatPtr(9000)
		ok.BounceStopThresholdPct, ok.FeedbackSource = floatPtr(50), strPtr(SenderFeedbackMessageHistory)
		assert.NoError(t, ok.Validate(), "the edges of every range are allowed")
	})

	t.Run("a domain with no record gets the defaults", func(t *testing.T) {
		req := UpdateSenderDomainRequest{Domain: "mail.example.com"}
		record := req.AppliedTo(nil, now, "u")
		assert.False(t, record.WarmupEnabled)
		assert.Equal(t, 500, record.WarmupStartCap)
		assert.Equal(t, DefaultWarmupSteps(), record.WarmupSteps)
		assert.Equal(t, 25.0, record.WarmupBadDayCutPct)
		assert.Equal(t, 50.0, record.WarmupMinUsePct)
		assert.Nil(t, record.WarmupCap)
		assert.Nil(t, record.BounceStopEnabled, "null: follow the workspace; nothing is switched on by creating a record")
		assert.Equal(t, 5.0, record.BounceStopThresholdPct)
		assert.Nil(t, record.FeedbackSource)
		assert.Equal(t, 480, record.EffectiveDailyCap(), "nothing about the cap changes until the warm-up is switched on")
	})

	t.Run("switching it on starts at day 1 and the start limit", func(t *testing.T) {
		req := UpdateSenderDomainRequest{Domain: "mail.example.com", WarmupEnabled: boolPtr(true), FeedbackSource: strPtr(SenderFeedbackDeliveryEvents)}
		record := req.AppliedTo(nil, now, "u")
		assert.True(t, record.WarmupEnabled)
		require.NotNil(t, record.WarmupDay)
		assert.Equal(t, 1, *record.WarmupDay)
		require.NotNil(t, record.WarmupStartDate)
		assert.Equal(t, now, *record.WarmupStartDate)
		assert.Equal(t, SenderWarmupStatusWarming, *record.WarmupStatus)
		assert.Nil(t, record.WarmupCap, "NULL is the start limit")
		assert.Equal(t, 500, record.EffectiveDailyCap())
		assert.Equal(t, SenderFeedbackDeliveryEvents, *record.FeedbackSource)
	})

	t.Run("a takeover names both the day and the limit", func(t *testing.T) {
		req := UpdateSenderDomainRequest{Domain: "mail.example.com", WarmupEnabled: boolPtr(true), WarmupDay: intPtr(6), WarmupCap: floatPtr(1404.5)}
		record := req.AppliedTo(nil, now, "u")
		assert.Equal(t, 6, *record.WarmupDay)
		require.NotNil(t, record.WarmupCap)
		assert.Equal(t, 1404.5, *record.WarmupCap)
		assert.Equal(t, 1405, record.EffectiveDailyCap(), "rounded where it is used")
	})

	t.Run("switching it off gives the cap back to daily_cap", func(t *testing.T) {
		day, limit := 6, 1404.5
		existing := &SenderDomain{Domain: "mail.example.com", DailyCap: 480, WarmupEnabled: true, WarmupDay: &day,
			WarmupCap: &limit, WarmupStartCap: 500, WarmupSteps: DefaultWarmupSteps()}
		req := UpdateSenderDomainRequest{Domain: "mail.example.com", WarmupEnabled: boolPtr(false)}
		record := req.AppliedTo(existing, now, "u")
		assert.False(t, record.WarmupEnabled)
		assert.Equal(t, SenderWarmupStatusOff, *record.WarmupStatus)
		assert.Equal(t, 480, record.EffectiveDailyCap())
	})

	t.Run("saving the settings of a running warm-up does not restart it", func(t *testing.T) {
		day, limit := 6, 1404.5
		existing := &SenderDomain{Domain: "mail.example.com", DailyCap: 480, WarmupEnabled: true, WarmupDay: &day,
			WarmupCap: &limit, WarmupStartCap: 500, WarmupSteps: DefaultWarmupSteps(), WarmupBadDayCutPct: 25}
		cut := 30.0
		req := UpdateSenderDomainRequest{Domain: "mail.example.com", WarmupEnabled: boolPtr(true), WarmupBadDayCutPct: &cut}
		record := req.AppliedTo(existing, now, "u")
		assert.Equal(t, 6, *record.WarmupDay)
		assert.Equal(t, 30.0, record.WarmupBadDayCutPct)
		require.NotNil(t, record.WarmupCap)
		assert.Equal(t, 1404.5, *record.WarmupCap, "changing the settings never changes today's limit")
	})

	t.Run("changing the start limit changes only later days", func(t *testing.T) {
		day, limit := 6, 1404.5
		existing := &SenderDomain{Domain: "mail.example.com", DailyCap: 480, WarmupEnabled: true, WarmupDay: &day,
			WarmupCap: &limit, WarmupStartCap: 500, WarmupSteps: DefaultWarmupSteps()}
		start := 800
		req := UpdateSenderDomainRequest{Domain: "mail.example.com", WarmupStartCap: &start}
		record := req.AppliedTo(existing, now, "u")
		require.NotNil(t, record.WarmupCap)
		assert.Equal(t, 1404.5, *record.WarmupCap, "today's limit is what it was")
		assert.Equal(t, 800.0, record.WarmupStartLimit())
	})
}

func TestEligibilityUsesTheWarmupCap(t *testing.T) {
	day := 3
	limit := 781.25
	record := &SenderDomain{Domain: "mail.example.com", DailyCap: 100000, State: SenderDomainStateActive,
		WarmupEnabled: true, WarmupDay: &day, WarmupCap: &limit, WarmupStartCap: 500, WarmupSteps: DefaultWarmupSteps()}

	answer := CheckSenderEligibility(record, 780, SenderSendContext{})
	require.True(t, answer.Eligible)
	assert.Equal(t, 781, answer.DailyCap, "the warm-up's exact day 3 limit rounded, not daily_cap")
	assert.Equal(t, 1, answer.RoomToday)

	answer = CheckSenderEligibility(record, 781, SenderSendContext{})
	assert.False(t, answer.Eligible)
	assert.Contains(t, answer.Reason, "781 sent of 781 today")

	record.WarmupEnabled = false
	answer = CheckSenderEligibility(record, 781, SenderSendContext{})
	assert.True(t, answer.Eligible, "warm-up off: daily_cap is the cap again")
	assert.Equal(t, 100000, answer.DailyCap)
}

// The exact limits of the first clean days, so the rounded numbers above are pinned to the
// scale's arithmetic and not to a rounding habit.
func TestWarmupExactCleanLimits(t *testing.T) {
	scale := SenderWarmupScale{StartLimit: 500, Steps: DefaultWarmupSteps()}
	exact := []float64{500, 625, 781.25, 976.5625, 1220.703125, 1403.80859375, 1614.3798828125,
		1856.536865234375, 2135.0173950195312, 2455.270004272461, 2700.797004699707, 2970.8767051696777,
		3267.9643756866455, 3594.76081325531}
	limit := scale.StartLimit
	for day, want := range exact {
		assert.InDelta(t, want, limit, 1e-9, "day %d", day+1)
		assert.False(t, math.IsNaN(limit))
		limit = WarmupGrownCap(limit, scale.Steps, day+2)
	}
}

// The rule of the results holds with the gates off too, and never where nobody counts them.
func TestJudgeWarmupDayNeedsTheResultsOfHalfTheDay(t *testing.T) {
	scale := SenderWarmupScale{StartLimit: 500, Steps: DefaultWarmupSteps(), BadDayCutPct: 25, MinUsePct: 50}
	judge := func(gatesOn bool, h SenderDayHealth) string {
		return JudgeWarmupDay(5, 1000, scale, gatesOn, false, false, h).Outcome
	}
	for _, gatesOn := range []bool{true, false} {
		assert.Equal(t, SenderWarmupOutcomeHeld, judge(gatesOn, SenderDayHealth{Sent: 1000, Reported: 499, ReportedRead: true}), gatesOn)
		assert.Equal(t, SenderWarmupOutcomeGrew, judge(gatesOn, SenderDayHealth{Sent: 1000, Reported: 500, ReportedRead: true}), gatesOn)
		assert.Equal(t, SenderWarmupOutcomeGrew, judge(gatesOn, SenderDayHealth{Sent: 1000}), "a source that does not count the results")
	}
}
