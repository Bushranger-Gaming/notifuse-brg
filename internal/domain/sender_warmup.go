package domain

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"
)

// The warm-up of a sender domain: while it is on, its daily limit moves one judged day at a
// time along a growth scale of steps — 25% for days 2-5, 15% for 6-10, 10% for 11-14 and 3%
// forever after — with a bad day cutting the limit and a clean day that barely used it
// holding it where it is, judged once a sending day (from the workspace's
// sending_day_reset_utc to the next, always in UTC) on the day before; and a bounce stop
// holds the domain for the rest of a day whose hard bounces pass a threshold. The health
// thresholds are the warm-up controller's (crm_warmup.py of brg-crm): the numbers below
// carry the line of the script they are taken from.

// Defaults of a sender domain's warm-up and bounce stop, the values the v56 columns default to.
const (
	SenderWarmupDefaultStartCap = 500
	SenderBounceStopDefaultPct  = 5.0
	// The bounds of the growth scale's own settings.
	SenderWarmupMaxSteps            = 10
	SenderWarmupMaxStepGrowthPct    = 100.0
	SenderWarmupMaxBadDayCutPct     = 90.0
	SenderWarmupMaxMinUsePct        = 100.0
	SenderBounceStopMaxThresholdPct = 50.0
	// SenderWarmupDefaultBadDayCutPct and SenderWarmupDefaultMinUsePct are what a bad day cuts
	// the limit by and the share of a day's limit that must be sent before it grows.
	SenderWarmupDefaultBadDayCutPct = 25.0
	SenderWarmupDefaultMinUsePct    = 50.0
)

// WarmupStep is one rung of the growth scale: the growth, in percent, that REACHING a day adds
// while the day is inside the step. Day 1 is the start limit; days 2 to the step's until_day
// grow at its growth_pct, and the step whose until_day is null has no end. The defaults are
// Adrian's scale of 12 Dec 2026: days 2-5 at 25%, 6-10 at 15%, 11-14 at 10%, and 3% a day
// forever after, with a bad day cutting the limit by a quarter (never below the start).
type WarmupStep struct {
	// UntilDay is the last day (whole numbers from 2) the step covers; exactly the last step
	// has it null.
	UntilDay  *int    `json:"until_day"`
	GrowthPct float64 `json:"growth_pct"`
}

// DefaultWarmupSteps is the growth scale a sender domain starts with. A fresh value on every
// call: the caller may keep it.
func DefaultWarmupSteps() []WarmupStep {
	five, ten, fourteen := 5, 10, 14
	return []WarmupStep{
		{UntilDay: &five, GrowthPct: 25},
		{UntilDay: &ten, GrowthPct: 15},
		{UntilDay: &fourteen, GrowthPct: 10},
		{UntilDay: nil, GrowthPct: 3},
	}
}

// ValidateWarmupSteps checks a scale a request names: 1 to 10 steps, each until_day a whole
// number from 2 and strictly rising, exactly the last one null, each growth between 0 and 100.
func ValidateWarmupSteps(steps []WarmupStep) error {
	if len(steps) < 1 || len(steps) > SenderWarmupMaxSteps {
		return fmt.Errorf("warmup_steps must hold between 1 and %d steps", SenderWarmupMaxSteps)
	}
	for i, step := range steps {
		last := i == len(steps)-1
		if step.UntilDay == nil {
			if !last {
				return fmt.Errorf("warmup_steps[%d].until_day: only the last step may leave it null", i)
			}
		} else {
			if *step.UntilDay < 2 {
				return fmt.Errorf("warmup_steps[%d].until_day must be at least 2: day 1 is the start limit", i)
			}
			if i > 0 && steps[i-1].UntilDay != nil && *step.UntilDay <= *steps[i-1].UntilDay {
				return fmt.Errorf("warmup_steps[%d].until_day must rise strictly", i)
			}
		}
		if last && step.UntilDay != nil {
			return fmt.Errorf("warmup_steps[%d].until_day: the last step must be null, the scale has no end", i)
		}
		if step.GrowthPct < 0 || step.GrowthPct > SenderWarmupMaxStepGrowthPct || math.IsNaN(step.GrowthPct) {
			return fmt.Errorf("warmup_steps[%d].growth_pct must be between 0 and %g", i, SenderWarmupMaxStepGrowthPct)
		}
	}
	return nil
}

// WarmupGrowthForDay is the growth, in percent, that reaching the day adds: 0 on day 1 (it is
// the start), and the growth of the step the day falls in afterwards. Steps nobody validated
// are read as the defaults, so a scale that cannot be read never stops a domain's growth.
func WarmupGrowthForDay(steps []WarmupStep, day int) float64 {
	if day <= 1 {
		return 0
	}
	if err := ValidateWarmupSteps(steps); err != nil {
		steps = DefaultWarmupSteps()
	}
	for _, step := range steps {
		if step.UntilDay == nil || day <= *step.UntilDay {
			return step.GrowthPct
		}
	}
	return 0
}

// SenderWarmupMinSent is the fewest messages a day may hold and still be judged; fewer is no
// data, and no data holds (crm_warmup.py MIN_SENT, line 58). It is the volume of the daily
// judgement only: the 5% stop has its own, SenderBounceStopMinSent.
const SenderWarmupMinSent = 20

// SenderBounceStopMinSent is the fewest messages a day must have sent before the bounce stop may
// fire (the live rule, kp2_bounce_gate.py MIN_SENT = 100). With 20, one bounce among the first 20
// emails would stop a sender for the day.
const SenderBounceStopMinSent = 100

// SenderWarmupWindowsPerDay is how many 15-minute windows a day holds: a warming domain is
// paced per window (crm_warmup.py throttle_for, lines 141-153, in a WINDOW_SECONDS = 900 s
// window, line 59).
const SenderWarmupWindowsPerDay = 96

// SenderWarmupWindow is the pacing window of a warming domain.
const SenderWarmupWindow = 15 * time.Minute

// Where a domain's deferrals and block codes are read from (feedback_source).
const (
	// SenderFeedbackDeliveryEvents is the workspace's own table of delivery events: what the
	// providers' webhooks and messages.ingestDeliveryEvents stored, whichever provider sent.
	// It is the source of every domain that names none.
	SenderFeedbackDeliveryEvents = "delivery_events"
	// SenderFeedbackMessageHistory is our own failed sends. They show no provider's
	// deferrals, so only a person chooses it.
	SenderFeedbackMessageHistory = "message_history"
)

// SenderFeedbackSources is every feedback source a sender domain can declare.
var SenderFeedbackSources = []string{
	SenderFeedbackDeliveryEvents,
	SenderFeedbackMessageHistory,
}

// FeedbackSourceName is the source the domain's days are read from.
func (d *SenderDomain) FeedbackSourceName() string {
	if d.FeedbackSource == nil || *d.FeedbackSource == "" {
		return SenderFeedbackDeliveryEvents
	}
	return *d.FeedbackSource
}

func knownSenderFeedbackSource(source string) bool {
	for _, known := range SenderFeedbackSources {
		if source == known {
			return true
		}
	}
	return false
}

// The thresholds of a day's judgement, crm_warmup.py's CLEAN (line 61) and BAD (lines 62-63):
// a day is clean when every rate is under its clean limit and no message answered with a
// block code, bad when any rate is over its bad limit or a twentieth of the messages
// sent drew a block code, and a moderate miss in between.
const (
	SenderWarmupCleanDeferrals  = 0.10
	SenderWarmupCleanBounces    = 0.02
	SenderWarmupCleanComplaints = 0.001
	SenderWarmupBadDeferrals    = 0.25
	SenderWarmupBadBounces      = 0.05
	SenderWarmupBadComplaints   = 0.003
	SenderWarmupBadBlocks       = 0.05
	// SenderWarmupMinReported is the share of a day's messages whose end must be known before the
	// day can be clean.
	SenderWarmupMinReported = 0.5
)

// SenderWarmupBlockCodePattern is the answers that read as a provider blocking the sender:
// Microsoft 4.7.650, Yahoo TSS04, Gmail's DMARC 5.7.26 (crm_warmup.py BLOCK_RE, line 67),
// as a POSIX regular expression.
const SenderWarmupBlockCodePattern = `4[.]7[.]650|TSS04|5[.]7[.]26`

// WarmupRoundCap rounds an exact limit to the nearest whole email: the limit itself is kept
// exactly (warmup_cap), because what a day grew to depends on what happened, and only where
// the number is used or shown — the day's bucket, the pool pick, the page — is it a whole
// number of emails.
func WarmupRoundCap(limit float64) int {
	if limit < 0 || math.IsNaN(limit) {
		return 0
	}
	return int(math.Round(limit))
}

// WarmupWindowLimit is how many sends a warming domain may make in one 15-minute window:
// ceil(cap / 96), at least 1. It is the domain's own pace; the integration's hand-set
// per-window total does not hold a warming domain below it. (crm_warmup.py throttle_for
// takes floor(cap/96), line 145 and window_limits line 135, so that a day never passes the
// cap; here the cap is its own bucket, the domain's day, so the pace may round up and the
// day's cap is the one limit that can be reached: with the floor, a cap of 1,526 would stop
// at 1,440.)
//
// A domain whose night pause closes part of the day spreads its cap over the windows that
// stay open instead: WarmupWindowLimitIn is that pace, ceil(cap / windows).
func WarmupWindowLimit(dailyCap int) int {
	if dailyCap < 1 {
		return 0
	}
	return (dailyCap + SenderWarmupWindowsPerDay - 1) / SenderWarmupWindowsPerDay
}

// WarmupDayNumber is the day of the warm-up the record is on, from 1: day 1 is the start
// limit, and there is no last day — the scale grows 3% forever. A record with no day is on
// day 1.
func (r *SenderDomain) WarmupDayNumber() int {
	if r.WarmupDay != nil && *r.WarmupDay > 1 {
		return *r.WarmupDay
	}
	return 1
}

// warmupStepsSafe is the record's growth scale, or the defaults when none is stored or what
// is stored cannot be read.
func (r *SenderDomain) warmupStepsSafe() []WarmupStep {
	if err := ValidateWarmupSteps(r.WarmupSteps); err != nil {
		return DefaultWarmupSteps()
	}
	return r.WarmupSteps
}

// WarmupStartLimit is the limit day 1 carries: the start cap, whose own default is 500.
func (r *SenderDomain) WarmupStartLimit() float64 {
	if r.WarmupStartCap < 1 {
		return SenderWarmupDefaultStartCap
	}
	return float64(r.WarmupStartCap)
}

// WarmupLimit is the exact limit in force on the record's day: warmup_cap, or the start
// limit when the column is NULL (the ramp began, or a takeover wrote none).
func (r *SenderDomain) WarmupLimit() float64 {
	if r.WarmupCap != nil && *r.WarmupCap > 0 {
		return *r.WarmupCap
	}
	return r.WarmupStartLimit()
}

// SenderWarmupStart says where a warm-up that was just switched on begins.
type SenderWarmupStart struct {
	Day   int    `json:"day"`
	Limit int    `json:"limit"`
	Text  string `json:"text"`
}

// WarmupStartedBy answers where the warm-up begins when the change from before to r switched it
// ON, and nil when it did not: day 1 with the start limit, or the day and limit the request
// took over. before is nil for a domain that had no record.
func (r *SenderDomain) WarmupStartedBy(before *SenderDomain) *SenderWarmupStart {
	if !r.WarmupEnabled || (before != nil && before.WarmupEnabled) {
		return nil
	}
	start := &SenderWarmupStart{Day: r.WarmupDayNumber(), Limit: WarmupRoundCap(r.WarmupLimit())}
	start.Text = fmt.Sprintf("The warm-up starts at day %d with a limit of %d a day", start.Day, start.Limit)
	return start
}

// EffectiveDailyCap is the cap the domain's sends are held to: while the warm-up is on the
// warm-up owns it — today's exact limit, rounded to the whole email, with daily_cap
// ignored — and when it is off the cap is daily_cap. It is the one number the eligibility
// function, the pool pick, the worker's day bucket and the page read.
func (r *SenderDomain) EffectiveDailyCap() int {
	if r.WarmupEnabled {
		return WarmupRoundCap(r.WarmupLimit())
	}
	return r.DailyCap
}

// TomorrowCapIfClean is the exact limit the next day would have if today is judged clean and
// used: the day's limit grown by the next day's step. TomorrowCapIfBad is the one a bad day
// would leave: cut by the bad-day share, never below the start limit. With the warm-up off
// both are the daily cap.
func (r *SenderDomain) TomorrowCapIfClean() float64 {
	if !r.WarmupEnabled {
		return float64(r.DailyCap)
	}
	if r.WarmupHeldByHand() {
		return r.WarmupLimit()
	}
	return WarmupGrownCap(r.WarmupLimit(), r.warmupStepsSafe(), r.WarmupDayNumber()+1)
}

// WarmupHeldByHand says somebody holds the warm-up (warmup_hold): a clean day leaves the limit where
// it is. A bad day still cuts it.
func (r *SenderDomain) WarmupHeldByHand() bool {
	return r.WarmupEnabled && r.WarmupHold != nil && *r.WarmupHold
}

// TomorrowCapWithoutHold is the limit a clean, used day would have brought if nobody held the warm-up.
func (r *SenderDomain) TomorrowCapWithoutHold() float64 {
	free := *r
	free.WarmupHold = nil
	return free.TomorrowCapIfClean()
}

func (r *SenderDomain) TomorrowCapIfBad() float64 {
	if !r.WarmupEnabled {
		return float64(r.DailyCap)
	}
	return WarmupCutCap(r.WarmupLimit(), r.BadDayCutPct(), r.WarmupStartLimit())
}

// NextGrowthPct is the growth the next day's step adds, in percent: what tomorrow's limit
// would grow by on a clean, used day.
func (r *SenderDomain) NextGrowthPct() float64 {
	return WarmupGrowthForDay(r.warmupStepsSafe(), r.WarmupDayNumber()+1)
}

// BadDayCutPct is the share, in percent, a bad day cuts the limit by.
func (r *SenderDomain) BadDayCutPct() float64 {
	if r.WarmupBadDayCutPct < 0 || r.WarmupBadDayCutPct > SenderWarmupMaxBadDayCutPct {
		return SenderWarmupDefaultBadDayCutPct
	}
	return r.WarmupBadDayCutPct
}

// MinUsePct is the share, in percent, of a day's limit that must be sent on a clean day
// before the limit grows. Zero switches the rule off.
func (r *SenderDomain) MinUsePct() float64 {
	if r.WarmupMinUsePct < 0 || r.WarmupMinUsePct > SenderWarmupMaxMinUsePct {
		return SenderWarmupDefaultMinUsePct
	}
	return r.WarmupMinUsePct
}

// WarmupScale is the settings a day of one record is judged under.
type SenderWarmupScale struct {
	StartLimit   float64
	Steps        []WarmupStep
	BadDayCutPct float64
	MinUsePct    float64
}

// WarmupScale is the record's own settings, the defaults filling whatever is not stored.
func (r *SenderDomain) WarmupScale() SenderWarmupScale {
	return SenderWarmupScale{
		StartLimit:   r.WarmupStartLimit(),
		Steps:        r.warmupStepsSafe(),
		BadDayCutPct: r.BadDayCutPct(),
		MinUsePct:    r.MinUsePct(),
	}
}

// WarmupGrownCap is the exact limit after a clean, used day moved the record to newDay: the
// limit grown by the growth the new day's step adds.
func WarmupGrownCap(limit float64, steps []WarmupStep, newDay int) float64 {
	return limit * (1 + WarmupGrowthForDay(steps, newDay)/100)
}

// WarmupCutCap is the exact limit after a bad day: the limit cut by cutPct, never below the
// start limit. Two bad days in a row cut twice, each from where the last one left the limit.
func WarmupCutCap(limit, cutPct, startLimit float64) float64 {
	cut := limit * (1 - cutPct/100)
	if cut < startLimit {
		return startLimit
	}
	return cut
}

// SenderDayHealth is what one sending day of a domain's sends came to, in MESSAGES (never
// events: a provider reports one event per retry, and crm_warmup.py's 12 Dec 2026 fix counts
// distinct messages, lines 17-22).
type SenderDayHealth struct {
	// Sent is the messages of the domain that went out that day, by the domain of their From
	// address: a send that failed on our side or was refused by the provider is not one.
	Sent int
	// Refused is the messages that did not go out because of a 4xx answer or a block code, read
	// only where message_history is the feedback source (they are its deferrals and blocks).
	// They are no sends, but the deferrals and blocks are measured against all that was tried.
	Refused int
	// Deferred is the messages with at least one deferral; Bounced the messages that hard
	// bounced (counted on the day they were SENT); Complained the messages complained of;
	// Blocked the messages whose answer holds a block code.
	Deferred   int
	Bounced    int
	Complained int
	Blocked    int
	// UnknownSender is the day's messages that carry no From address at all. They belong to
	// no domain's day: they are neither anyone's sends nor anyone's clean mail.
	UnknownSender int
	// Reported is the messages whose end somebody told us: a delivery event of any type, or a
	// bounce. It is read from the delivery events only; ReportedRead says that it was.
	Reported     int
	ReportedRead bool
	// Unreadable says why the day cannot be judged (a source that could not be read, a
	// declared event source that holds no row on a day with sends, a count above the sends).
	// Empty when the day is readable.
	Unreadable string
}

// Check reports why a health that looks readable cannot be right, or "" (crm_warmup.py
// health_error, lines 156-170): every count is messages, so a count above the messages sent
// is a counting error, never clamped.
func (h SenderDayHealth) Check() string {
	for _, one := range []struct {
		n    int
		what string
	}{
		{h.Deferred, "deferred messages"},
		{h.Bounced, "bounced messages"},
		{h.Complained, "complained messages"},
		{h.Blocked, "block-code messages"},
	} {
		if tried := h.Sent + h.Refused; one.n > tried {
			return fmt.Sprintf("%d %s against %d sent (over 100%%: a counting error)", one.n, one.what, tried)
		}
	}
	return ""
}

// SenderWarmupWarmFromDay is the first day whose status word is `warm`: the ramp's own days are
// over, and the 3%-a-day growth of the endless step has begun. The word is read by WarmupOn,
// v52's warm-up target check, which treats a warm domain as one whose daily_cap is no longer
// bound by the ramp; the warm-up itself never ends — the limit keeps growing by the last
// step's growth for as long as it is on.
const SenderWarmupWarmFromDay = 15

// Warm-up outcomes of one day's judgement.
const (
	SenderWarmupOutcomeGrew        = "grew"
	SenderWarmupOutcomeHeld        = "held"
	SenderWarmupOutcomeSteppedBack = "stepped_back"
)

// SenderWarmupJudgement is the decision for the day after one judged day: the day number and
// the EXACT limit that follow from it (the limit is rounded only where it is used or shown).
type SenderWarmupJudgement struct {
	Day     int // the 1-based day number after the decision
	Cap     float64
	Status  string
	Outcome string
	Reason  string
}

// Percent formats a rate as a plain percentage: 5%, 2.5%, 0.3%.
func Percent(rate float64) string {
	return strings.Replace(fmt.Sprintf("%.1f%%", rate*100), ".0%", "%", 1)
}

func messagesWord(n int, what string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", what)
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// JudgeWarmupDay is crm_warmup.py's decide() (lines 177-221) rethought for the growth scale of
// 12 Dec 2026, for one domain, the exact limit of its day and the health of the day before.
// Rules, in order: unreadable health holds (fail safe); a day too short of mail to judge holds
// (never a cut); a bad day — by the rates, or because the 5% stop fired on it — moves the day
// on and cuts the limit, never below the start limit; a moderate miss holds; a clean day that
// sent at least the min-use share of its limit grows by the next day's step, and a clean day
// that did not holds, the day number standing still. With the gates off the domain grows
// whatever the day looked like, except that a day the stop fired is still a bad day, and the
// use rule still applies: growth answers use, not health alone.
func JudgeWarmupDay(day int, limit float64, scale SenderWarmupScale, gatesOn, stopFired, heldByLimit bool, h SenderDayHealth) SenderWarmupJudgement {
	if day < 1 {
		day = 1
	}
	if limit < scale.StartLimit {
		limit = scale.StartLimit
	}
	statusAt := func(d int) string {
		if d >= SenderWarmupWarmFromDay {
			return SenderWarmupStatusWarm
		}
		return SenderWarmupStatusWarming
	}
	grow := func(reason string) SenderWarmupJudgement {
		return SenderWarmupJudgement{
			Day: day + 1, Cap: WarmupGrownCap(limit, scale.Steps, day+1),
			Status: statusAt(day + 1), Outcome: SenderWarmupOutcomeGrew, Reason: reason,
		}
	}
	hold := func(reason string) SenderWarmupJudgement {
		return SenderWarmupJudgement{Day: day, Cap: limit, Status: SenderWarmupStatusHeld, Outcome: SenderWarmupOutcomeHeld, Reason: reason}
	}
	// A bad day cuts the limit whatever the use was, and moves the day number on.
	badDay := func(reason string) SenderWarmupJudgement {
		return SenderWarmupJudgement{
			Day: day + 1, Cap: WarmupCutCap(limit, scale.BadDayCutPct, scale.StartLimit),
			Status: SenderWarmupStatusSteppedBack, Outcome: SenderWarmupOutcomeSteppedBack, Reason: reason,
		}
	}
	// The use rule: a limit grows only after a clean day on which at least this share of the
	// day's limit was sent; 0 switches the rule off. The comparison is on whole numbers, so
	// 250 of 500 is exactly half and grows. A day the sender was really held by its limit
	// also counts as used — the cap slides over 24 hours, so a late-evening burst can leave
	// the next day little room in the window while it sent far under the day's limit — but
	// only with the minimum volume behind it: three sends held by the cap say nothing.
	used := func() bool {
		if scale.MinUsePct <= 0 {
			return true
		}
		if float64(h.Sent)*100 >= scale.MinUsePct*limit-1e-9 {
			return true
		}
		return heldByLimit && h.Sent >= SenderWarmupMinSent
	}
	useReason := func() string {
		return fmt.Sprintf("%d of %d sent; the limit grows once %s of it is used",
			h.Sent, WarmupRoundCap(limit), Percent(scale.MinUsePct/100))
	}

	// A day the bounce stop fired on is a bad day, first of all rules: the stop has its own
	// evidence (the day's own sends in message_history), so a day whose feedback cannot be
	// read, or whose counts fail Check(), is still a bad day — holding it would let a domain
	// that was stopped for bouncing keep its limit. It is so with the gates off too, and the
	// sends after the stop that diluted the day's rate do not undo it.
	if stopFired {
		if !gatesOn {
			return badDay("bad day: the bounce stop held the domain, and gates off does not make a bad day clean")
		}
		return badDay("bad day: the bounce stop held the domain for the day")
	}
	unreadable := h.Unreadable
	if unreadable == "" {
		unreadable = h.Check()
	}
	if unreadable != "" {
		if len(unreadable) > 120 {
			unreadable = unreadable[:120]
		}
		return hold("health unreadable: " + unreadable)
	}
	// A day may be called clean only when somebody told us what became of most of it: when the
	// results stop arriving at noon, the bounces of the evening are missing and the rest looks
	// clean. It never stands in the way of a cut: what did arrive can only be too little.
	tooFewReports := func() bool {
		return h.ReportedRead && float64(h.Reported) < SenderWarmupMinReported*float64(h.Sent)
	}
	reportsReason := func() string {
		return fmt.Sprintf("held: results arrived for only %d of %d emails, so the day can't be called clean", h.Reported, h.Sent)
	}
	if !gatesOn {
		if tooFewReports() {
			return hold(reportsReason())
		}
		if !used() {
			return hold(useReason())
		}
		return grow("gates off: growing regardless of health")
	}
	if h.Sent < SenderWarmupMinSent {
		return hold(fmt.Sprintf("held: not enough mail to judge (%d sent)", h.Sent))
	}
	sent := float64(h.Sent)
	tried := float64(h.Sent + h.Refused)
	deferrals, bounces, complaints := float64(h.Deferred)/tried, float64(h.Bounced)/sent, float64(h.Complained)/sent
	blocks := float64(h.Blocked) / tried

	var bad []string
	if deferrals > SenderWarmupBadDeferrals {
		bad = append(bad, fmt.Sprintf("%s deferrals (over %s)", Percent(deferrals), Percent(SenderWarmupBadDeferrals)))
	}
	if bounces > SenderWarmupBadBounces {
		bad = append(bad, fmt.Sprintf("%s bounces (over %s)", Percent(bounces), Percent(SenderWarmupBadBounces)))
	}
	if complaints > SenderWarmupBadComplaints {
		bad = append(bad, fmt.Sprintf("%s complaints (over %s)", Percent(complaints), Percent(SenderWarmupBadComplaints)))
	}
	// "5% or more": 25 of 500 is exactly 5% (crm_warmup.py line 206).
	if blocks >= SenderWarmupBadBlocks {
		bad = append(bad, fmt.Sprintf("%s block-code messages (%s or more)", Percent(blocks), Percent(SenderWarmupBadBlocks)))
	}
	if len(bad) > 0 {
		return badDay("bad day: " + joinWords(bad))
	}

	var missed []string
	if deferrals >= SenderWarmupCleanDeferrals {
		missed = append(missed, fmt.Sprintf("%s deferrals (clean needs under %s)", Percent(deferrals), Percent(SenderWarmupCleanDeferrals)))
	}
	if bounces >= SenderWarmupCleanBounces {
		missed = append(missed, fmt.Sprintf("%s bounces (clean needs under %s)", Percent(bounces), Percent(SenderWarmupCleanBounces)))
	}
	if complaints >= SenderWarmupCleanComplaints {
		missed = append(missed, fmt.Sprintf("%s complaints (clean needs under %s)", Percent(complaints), Percent(SenderWarmupCleanComplaints)))
	}
	if h.Blocked > 0 {
		missed = append(missed, fmt.Sprintf("%s (clean needs zero)", messagesWord(h.Blocked, "block-code message")))
	}
	if len(missed) > 0 {
		return hold("held: " + joinWords(missed))
	}
	if tooFewReports() {
		return hold(reportsReason())
	}
	if !used() {
		return hold(useReason())
	}
	return grow(fmt.Sprintf("clean day: %s deferred, %s bounced, %s complained, no block codes",
		Percent(deferrals), Percent(bounces), Percent(complaints)))
}

func joinWords(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += ", "
		}
		out += p
	}
	return out
}

// BounceStopRate is the share of the day's messages that hard bounced, 0 for a day with no sends.
func BounceStopRate(sent, bounced int) float64 {
	if sent <= 0 {
		return 0
	}
	return float64(bounced) / float64(sent)
}

// BounceStopReached reports whether the day's hard bounces have reached the threshold (a
// percentage) with at least SenderBounceStopMinSent messages sent: below that volume the rate says
// nothing and the domain never stops. The comparison is done on whole numbers, so exactly 5 of 100
// is 5%.
func BounceStopReached(sent, bounced int, thresholdPct float64) bool {
	if sent < SenderBounceStopMinSent || bounced <= 0 || thresholdPct <= 0 {
		return false
	}
	return float64(bounced)*100 >= thresholdPct*float64(sent)-1e-9
}

// BounceStopReason is the plain words a stopped domain carries as its reason.
func BounceStopReason(sent, bounced int) string {
	return fmt.Sprintf("%s of today's emails bounced", Percent(BounceStopRate(sent, bounced)))
}

// The kinds of one log row of a sender domain's day.
const (
	SenderLogKindJudgement = "judgement"
	SenderLogKindStop      = "stop"
	SenderLogKindResume    = "resume"
)

// SenderDomainLogEntry is one thing that happened to a domain on a sending day: the
// day's judgement, the stop of a day, or the resume of a new one. (domain, day, kind) is the
// key, so the judgement of a day is made once, whatever the number of workers. CapAfter is
// the EXACT limit the entry left in force, rounded only where it is shown.
type SenderDomainLogEntry struct {
	Domain    string
	Day       time.Time // the sending day it happened on, at the day's start
	Kind      string
	Outcome   string
	Detail    string
	DayBefore int
	DayAfter  int
	CapBefore float64
	CapAfter  float64
	CreatedAt time.Time
}

// SenderHistoryDay is one row of a domain's small history: the day, what it sent,
// the share of those messages that hard bounced, the limit that was in force that day, and
// what happened to the domain. Outcome is the warm-up's verdict on the day as a word for the
// screen (grew, held or stepped_back; empty for today, which has no verdict yet, and for a day
// without warm-up), Stopped whether the 5% stop fired on it; Happened is the same as text.
type SenderHistoryDay struct {
	Date       string  `json:"date"`
	Sent       int     `json:"sent"`
	BouncedPct float64 `json:"bounced_pct"`
	Limit      int     `json:"limit,omitempty"`
	Outcome    string  `json:"outcome"`
	Stopped    bool    `json:"stopped"`
	Happened   string  `json:"happened"`
}

// Binding limit codes: the one limit a domain's pace is held by, as a word for machines.
const (
	SenderLimitHeld        = "held"
	SenderLimitCapZero     = "cap_zero"
	SenderLimitDomainCap   = "domain_cap"
	SenderLimitWarmupCap   = "warmup_cap"
	SenderLimitIntegration = "integration_throttle"
	SenderLimitProvider    = "provider_rate"
	SenderLimitNone        = "none"
)

// thousands writes n with a comma between thousands: 9,095.
func thousands(n int) string {
	text := fmt.Sprintf("%d", n)
	if n < 1000 {
		return text
	}
	var out []byte
	for i, digit := range []byte(text) {
		if i > 0 && (len(text)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, digit)
	}
	return string(out)
}

// senderHolderWords names, for the page, who holds a held domain.
var senderHolderWords = map[string]string{
	SenderDomainStateHeldGate:      "the bounce stop (until the sending day turns)",
	SenderDomainStateHeldBlocklist: "a blocklist listing",
	SenderDomainStateHeldManual:    "a person",
}

// SenderPace answers which limit holds the domain's pace, as a code and in plain words: held
// (nothing sends), a cap of zero, the domain's own cap (the warm-up's while it is on, daily_cap
// when it is off), or what the integrations it sends from allow in a day at most (their throttle,
// which a warming domain is not held by, and their provider's rate per minute). A domain with no
// record has no cap of its own. It is an estimate of a day's volume, the number the page shows.
//
// openWindows is how many of the day's 15-minute windows the domain may send in: all
// SenderWarmupWindowsPerDay without a night pause, 68 with one from 01:00 to 08:00. What an
// integration allows in a day is what it allows in those.
func SenderPace(record *SenderDomain, hasRecord bool, providers []EmailProvider, openWindows int) (code, words string) {
	code, words, _ = SenderDayPace(record, hasRecord, providers, openWindows)
	return code, words
}

// SenderDayPace is SenderPace with the number its words name: about how many emails the domain sends
// in a day, 0 while nothing is sent, nil when no limit holds it.
func SenderDayPace(record *SenderDomain, hasRecord bool, providers []EmailProvider, openWindows int) (code, words string, perDay *int) {
	none := 0
	openMinutes := openWindows * int(SenderWarmupWindow/time.Minute)
	if hasRecord && record.SenderDomainHeld() {
		who := senderHolderWords[record.State]
		if who == "" {
			who = record.State
		}
		words = "Not sending: held by " + who
		if record.StateReason != nil && *record.StateReason != "" {
			words += " (" + *record.StateReason + ")"
		}
		return SenderLimitHeld, words, &none
	}
	warming := hasRecord && record.WarmupEnabled
	cap := 0 // 0 is no cap of the domain's own
	if hasRecord {
		cap = record.EffectiveDailyCap()
		if cap <= 0 {
			return SenderLimitCapZero, "Not sending: the domain's limit is 0 a day", &none
		}
	}

	// What the integrations allow in a day: the sum over the ones the domain sends from, each
	// the stricter of its throttle and its provider's rate; any one with no limit lifts the sum.
	integrations, integrationCode, unlimited := 0, "", len(providers) == 0
	lowest := 0
	for i := range providers {
		provider := &providers[i]
		perProvider, source := 0, ""
		if provider.RateLimitPerMinute > 0 {
			perProvider, source = provider.RateLimitPerMinute*openMinutes, SenderLimitProvider
		}
		throttle := provider.Throttle
		if !warming && throttle != nil && throttle.Enabled && throttle.Validate() == nil && throttle.WindowSeconds > 0 {
			if day := throttle.MaxPerWindow * (openMinutes * 60 / throttle.WindowSeconds); perProvider == 0 || day < perProvider {
				perProvider, source = day, SenderLimitIntegration
			}
		}
		if perProvider == 0 {
			unlimited = true
			continue
		}
		integrations += perProvider
		if lowest == 0 || perProvider < lowest {
			lowest, integrationCode = perProvider, source
		}
	}
	integrationBinds := !unlimited && integrations > 0 && (cap == 0 || integrations < cap)

	switch {
	case integrationBinds && integrationCode == SenderLimitProvider:
		return SenderLimitProvider, fmt.Sprintf("About %s a day today, held by the provider's rate limit", thousands(integrations)), &integrations
	case integrationBinds:
		return SenderLimitIntegration, fmt.Sprintf("About %s a day today, held by the integration's throttle", thousands(integrations)), &integrations
	case cap == 0:
		return SenderLimitNone, "No daily limit on this domain: it sends at the integration's pace", nil
	case warming:
		return SenderLimitWarmupCap, fmt.Sprintf("About %s a day today, held by the warm-up's limit (day %d)",
			thousands(cap), record.WarmupDayNumber()), &cap
	}
	return SenderLimitDomainCap, fmt.Sprintf("About %s a day today, held by the domain's limit", thousands(cap)), &cap
}

// SenderDayCounts are the messages one domain sent on one sending day, counted from
// message_history by the domain of their From address: how many, and how many of those hard
// bounced or drew a complaint, whenever the bounce or the complaint arrived (a message is
// counted on the day it was SENT, so a bounce that arrives after the reset is yesterday's).
//
// Sent and Bounced are ALL the day's messages: the warm-up's judgement, the half-used rule and the
// limits read them. ByIntegration is the same day told apart by the integration each message left
// through ("" for a row that names none: written before the field existed, or sent from outside the
// integrations). The 5% stop adds up its own pair from it (StopCounts).
type SenderDayCounts struct {
	Sent          int
	Bounced       int
	Complained    int
	ByIntegration map[string]SenderSendCounts
}

// SenderSendCounts is how many messages one integration sent and how many of them hard bounced.
type SenderSendCounts struct {
	Sent    int
	Bounced int
}

// StopCounts is what the 5% stop counts of the day: every message but those of the integrations it
// leaves out. A message that names no integration always counts.
func (c SenderDayCounts) StopCounts(leftOut map[string]bool) (sent, bounced int) {
	for integrationID, one := range c.ByIntegration {
		if integrationID != "" && leftOut[integrationID] {
			continue
		}
		sent += one.Sent
		bounced += one.Bounced
	}
	return sent, bounced
}

// SenderResultsLookback is how far back the engine looks for a sign that an integration reports
// what became of its emails.
const SenderResultsLookback = 3 * 24 * time.Hour

// Without a single delivery reported, bounces are a sign only when there are SenderResultsMinBounced
// of them and they are SenderResultsMinBouncedPct or more of what the integration sent: a server can
// refuse a message while we send it, so an integration that reports nothing at all still has a few
// bounces, and counting it would add all its other messages as good ones nobody vouched for.
const (
	SenderResultsMinBounced    = 5
	SenderResultsMinBouncedPct = 5.0
)

// SenderIntegrationResults is what we know of the messages one integration sent of late.
type SenderIntegrationResults struct {
	Sent      int
	Bounced   int
	Delivered int
}

// Reported says whether the integration reports results to us: a message of it was reported
// delivered, or so many bounced that the bounces themselves are the report (a new or a broken
// sender whose messages all bounce must not pass for a silent one).
func (r SenderIntegrationResults) Reported() bool {
	if r.Delivered > 0 {
		return true
	}
	return r.Bounced >= SenderResultsMinBounced && float64(r.Bounced)*100 >= SenderResultsMinBouncedPct*float64(r.Sent)-1e-9
}

// SilentIntegrations are the integrations that sent something of late and reported nothing of it. An
// integration that sent nothing is not in the answer: there is nothing to hear about it.
func SilentIntegrations(results map[string]SenderIntegrationResults) map[string]bool {
	silent := map[string]bool{}
	for integrationID, one := range results {
		if integrationID != "" && one.Sent > 0 && !one.Reported() {
			silent[integrationID] = true
		}
	}
	return silent
}

// BounceStopLeavesOut are the integrations whose messages the 5% stop does not count for a domain:
// the silent ones always (a message nobody reports on is no good one), and those of the platforms
// the workspace leaves out, unless the domain's own word is true: a person asked for the stop there.
func BounceStopLeavesOut(ownWord *bool, skipped, silent map[string]bool) map[string]bool {
	out := make(map[string]bool, len(skipped)+len(silent))
	for integrationID := range silent {
		out[integrationID] = true
	}
	if ownWord == nil || !*ownWord {
		for integrationID := range skipped {
			out[integrationID] = true
		}
	}
	return out
}

// SenderDayFeedback is a domain's deferrals and block codes of a day as its declared feedback
// source counts them, in distinct messages. Rows is the source's rows of the day of any kind
// (delivered ones included): none on a day with sends means the source is not being fed.
type SenderDayFeedback struct {
	Deferred int
	Blocked  int
	// Refused is the messages counted in Deferred or Blocked that never went out, for a
	// message_history source (0 for the event tables: they know accepted messages only).
	Refused int
	Rows    int
	// Reported is the messages with a delivery event or a bounce (delivery events only).
	Reported int
}

// ReleaseCancelling is the cancelling of excluded players' queued emails that the wake-up at the
// reset does, as every release does it (the workspace's cancel_on_release rule). One value
// serves one pass over one workspace: the first release of the pass that really lets a domain
// go cancels, inside its own transaction and before it, and the releases after it find the
// queue already cleaned. Done is set only by a transaction that committed, so a failed release
// leaves it for the next try. A nil *ReleaseCancelling cancels nothing.
type ReleaseCancelling struct {
	Rules CancelOnReleaseRule
	// Done is true once a committed release of this pass has cancelled.
	Done bool
	// Counts is what that cancelling did, set with Done. Ran is true only on the call that
	// did it, so the one log line and the one log row of it carry the numbers.
	Counts SenderDomainReleaseCounts
	Ran    bool
}

// Finish records, after the transaction that did it committed, what the cancelling did: it is
// done for the rest of the pass, and Ran is true until the next call. A call with no cancelling
// (nil counts) only clears Ran. Safe on a nil receiver.
func (c *ReleaseCancelling) Finish(counts *SenderDomainReleaseCounts) {
	if c == nil {
		return
	}
	c.Ran = counts != nil
	if counts != nil {
		c.Done = true
		c.Counts = *counts
	}
}

// Words says what a cancelling did in numbers only, for a log row and a log line: never an
// address.
func (c SenderDomainReleaseCounts) Words() string {
	return fmt.Sprintf("cancelled %d queued emails of excluded players (%d self-excluded, %d disabled), %d already going out",
		c.Cancelled, c.CancelledSelfExcluded, c.CancelledDisabled, c.AlreadyGoingOut)
}

// SenderFeedbackSeen is what the delivery events said of a domain's messages of the last days.
// Each number counts messages, not events.
type SenderFeedbackSeen struct {
	// Sent are the messages that went out, whatever is known of them.
	Sent int `json:"sent"`
	// Reported are those with at least one delivery event of any type.
	Reported int `json:"reported"`
	// Delivered, Bounced and Deferred are those with an event of that type; a message that was
	// put off and then delivered is in both.
	Delivered int `json:"delivered"`
	Bounced   int `json:"bounced"`
	Deferred  int `json:"deferred"`
	// LastSentAt is the newest of the messages, LastEventAt the newest event about any of them:
	// events that end long before the sending does have stopped arriving.
	LastSentAt  *time.Time `json:"last_sent_at,omitempty"`
	LastEventAt *time.Time `json:"last_event_at,omitempty"`
}

// Missing reports that the domain sent and nobody said what became of it: a warm-up has nothing
// to judge the days by, and holds them.
func (s SenderFeedbackSeen) Missing() bool { return s.Sent > 0 && s.Reported == 0 }

// SenderWarmupRepository is the storage the warm-up engine works on: the readings of a day, the
// log of what happened on each day, and the writes that move a record's day, status and state.
// Every write is conditional, so several workers on one database never decide a day twice.
type SenderWarmupRepository interface {
	// DayCounts counts the messages sent in [from, to) by the domain of their From address,
	// for every domain at once. The messages with no From address at all are counted under
	// the key "": they are no domain's sends, and never anyone's clean mail. Each answer also
	// tells the day apart by the integration the messages left through (ByIntegration), from
	// the same single scan.
	DayCounts(ctx context.Context, workspaceID string, from, to time.Time) (map[string]SenderDayCounts, error)
	// IntegrationResults answers, for every integration that sent an email in [from, to), how
	// many, how many of them hard bounced and how many were reported delivered.
	IntegrationResults(ctx context.Context, workspaceID string, from, to time.Time) (map[string]SenderIntegrationResults, error)
	// Feedback reads one domain's deferrals and block codes for [from, to) from the declared
	// source only. An error is an unreadable day.
	Feedback(ctx context.Context, workspaceID, domain, source string, from, to time.Time) (SenderDayFeedback, error)
	// ApplyJudgement makes the judgement of one domain for the sending day entry.Day, once,
	// in one transaction: it claims (domain, day, judgement) in the log, writes the record's
	// day, limit, status and reason — only if the record is still on the day and the exact
	// limit the judgement was made of (entry.DayBefore, entry.CapBefore) — and then, after
	// the new limit is set, ends the bounce stop whose day ended (a stop made before
	// dayStart): a release never goes out on the old limit. A transaction that fails rolls
	// the judgement and the release back together, and the domain stays stopped until the
	// next pass tries again. A release first cancels the excluded players' queued emails
	// (cancel, once a pass), in that same transaction and before the release: when the
	// cancelling fails, so does the release, and the domain stays stopped. It reports
	// whether this call made the judgement, and whether it ended a stop.
	ApplyJudgement(ctx context.Context, workspaceID string, entry SenderDomainLogEntry, status string, dayStart, now time.Time, cancel *ReleaseCancelling) (applied, released bool, err error)
	// FeedbackSeen answers, for every domain at once, what the delivery events say of the
	// messages sent in [from, to): the check before a release, and what the page shows.
	FeedbackSeen(ctx context.Context, workspaceID string, from, to time.Time) (map[string]SenderFeedbackSeen, error)
	// Judged reports whether the domain's judgement of the day has been made.
	Judged(ctx context.Context, workspaceID, domain string, day time.Time) (bool, error)
	// StopsOnDay reports, for each domain the log records, that the bounce stop fired on the
	// day: a day the stop fired is a bad day of the warm-up even if the final rate is under
	// the threshold, because sends after the stop diluted it.
	StopsOnDay(ctx context.Context, workspaceID string, day time.Time) (map[string]bool, error)
	// ApplyStop holds an active domain in held_gate with the reason, and reports whether this
	// call made the hold (a domain held by anyone is left as it is).
	//
	// With stopAll (the workspace's bounce_stop_scope "all") the domain's own
	// bounce_stop_enabled is not asked, and a domain with no record gets one made first (with
	// SenderDomainUnboundDailyCap, so the record does not cap a domain that was not capped).
	ApplyStop(ctx context.Context, workspaceID string, entry SenderDomainLogEntry, reason string, ratePct float64, now time.Time, stopAll bool) (bool, error)
	// RecordStopRate stores today's hard-bounce rate (a percentage) on the record.
	RecordStopRate(ctx context.Context, workspaceID, domain string, ratePct float64) error
	// ReleaseStop ends the bounce stop of one domain whose day has ended, on its own — for a
	// domain no judgement is due for (the warm-up off, or the day already judged). A stop of
	// the current day never ends early, and a held_gate no stop made (an API key's own hold)
	// is never touched. It cancels first, as ApplyJudgement does. It reports whether this call
	// released the domain.
	ReleaseStop(ctx context.Context, workspaceID, domain string, dayStart, now time.Time, cancel *ReleaseCancelling) (bool, error)
	// DayWindowPeaks answers, for each domain, the most messages any sliding 24 hours held
	// at a moment of [from, to): the cap is a sliding window (v52), so an evening that fills
	// it leaves the next morning little room, and such a day still counts as used.
	DayWindowPeaks(ctx context.Context, workspaceID string, from, to time.Time) (map[string]int, error)
	// History returns, for each domain, its sends and hard bounces per sending day — the days
	// that begin at `starts` (oldest first, from the workspace's schedule), the last ending at
	// `to` — keyed by the UTC date each day began, and the log entries of those days. Like
	// DayCounts, each day is told apart by integration too, from the same single scan.
	History(ctx context.Context, workspaceID string, starts []time.Time, to time.Time) (map[string]map[string]SenderDayCounts, []SenderDomainLogEntry, error)
}
