package domain

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"
)

// The warm-up of a sender domain: its daily cap grows along a curve while the warm-up is
// on, judged once a Brisbane day on the day before, and a bounce stop holds the domain for
// the rest of a day whose hard bounces pass a threshold. The rules are the warm-up
// controller's (crm_warmup.py of brg-crm), moved into the engine: the numbers below carry
// the line of the script they are taken from.

// Defaults of a sender domain's warm-up and bounce stop, the values the v56 columns default to.
const (
	SenderWarmupDefaultStartCap     = 500
	SenderWarmupDefaultGrowthPct    = 25.0
	SenderWarmupDefaultDays         = 14
	SenderBounceStopDefaultPct      = 5.0
	SenderWarmupMaxGrowthPct        = 100.0
	SenderWarmupMaxDays             = 60
	SenderBounceStopMaxThresholdPct = 50.0
)

// SenderWarmupMinSent is the fewest messages a day may hold and still be judged; fewer is no
// data, and no data holds (crm_warmup.py MIN_SENT, line 58). It is also the volume a bounce
// stop needs before it may fire: five bounces of seven sends say nothing.
const SenderWarmupMinSent = 20

// SenderWarmupWindowsPerDay is how many 15-minute windows a day holds: a warming domain is
// paced per window (crm_warmup.py throttle_for, lines 141-153, in a WINDOW_SECONDS = 900 s
// window, line 59).
const SenderWarmupWindowsPerDay = 96

// SenderWarmupWindow is the pacing window of a warming domain.
const SenderWarmupWindow = 15 * time.Minute

// Where a domain's deferrals and block codes are read from (feedback_source).
const (
	SenderFeedbackUnioneEvents   = "unione_events"
	SenderFeedbackProviderEvents = "provider_events"
	SenderFeedbackMessageHistory = "message_history"
)

// SenderFeedbackSources is every feedback source a sender domain can declare.
var SenderFeedbackSources = []string{
	SenderFeedbackUnioneEvents,
	SenderFeedbackProviderEvents,
	SenderFeedbackMessageHistory,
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
)

// SenderWarmupBlockCodePattern is the answers that read as a provider blocking the sender:
// Microsoft 4.7.650, Yahoo TSS04, Gmail's DMARC 5.7.26 (crm_warmup.py BLOCK_RE, line 67),
// as a POSIX regular expression.
const SenderWarmupBlockCodePattern = `4[.]7[.]650|TSS04|5[.]7[.]26`

// BrisbaneLocation is the zone of the day the warm-up is judged in: Brisbane is UTC+10 with
// no daylight saving (crm_warmup.py BRISBANE, lines 71-75), so a fixed zone is exact and
// needs no tz database.
var BrisbaneLocation = time.FixedZone("Australia/Brisbane", 10*60*60)

// BrisbaneDay returns the Brisbane calendar day t falls on, as a time at that day's midnight
// in Brisbane.
func BrisbaneDay(t time.Time) time.Time {
	local := t.In(BrisbaneLocation)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, BrisbaneLocation)
}

// BrisbaneDayString is the day as YYYY-MM-DD.
func BrisbaneDayString(t time.Time) string {
	return BrisbaneDay(t).Format("2006-01-02")
}

// WarmupCapForDay is the cap of the day that is `day` days after the start date (day 0 on
// the start date): ceil(startCap * (1 + growthPct/100)^day), held at the last day of the
// ramp, which is day days-1 (the ramp is `days` days long, the start date the first).
// 500 at 25% a day: 500, 625, 782, 977, 1222, 1526, ... 9095 on the 14th day, and 9095
// after it. The product is rounded to six decimals before the ceiling, so a cap that is a
// whole number in exact arithmetic is not pushed up by the float's last digit.
func WarmupCapForDay(startCap int, growthPct float64, day, days int) int {
	if startCap < 1 {
		return 0
	}
	if days < 1 {
		days = 1
	}
	if day > days-1 {
		day = days - 1
	}
	if day < 0 {
		day = 0
	}
	exact := float64(startCap) * math.Pow(1+growthPct/100, float64(day))
	return int(math.Ceil(math.Round(exact*1e6) / 1e6))
}

// WarmupWindowLimit is how many sends a warming domain may make in one 15-minute window:
// ceil(cap / 96), at least 1. It is the domain's own pace; the integration's hand-set
// per-window total does not hold a warming domain below it. (crm_warmup.py throttle_for
// takes floor(cap/96), line 145 and window_limits line 135, so that a day never passes the
// cap; here the cap is its own bucket, the domain's day, so the pace may round up and the
// day's cap is the one limit that can be reached: with the floor, a cap of 1,526 would stop
// at 1,440.)
func WarmupWindowLimit(dailyCap int) int {
	if dailyCap < 1 {
		return 0
	}
	return (dailyCap + SenderWarmupWindowsPerDay - 1) / SenderWarmupWindowsPerDay
}

// WarmupDayNumber is the day of the ramp the record is on, 1-based like the warm-up
// controller's day (v52's warmup_day, "from 1"): day 1 is the start date. A record with no day
// is on day 1; a day beyond the ramp is the ramp's last.
func (r *SenderDomain) WarmupDayNumber() int {
	day := 1
	if r.WarmupDay != nil && *r.WarmupDay > 1 {
		day = *r.WarmupDay
	}
	if days := r.warmupDays(); day > days {
		day = days
	}
	return day
}

func (r *SenderDomain) warmupDays() int {
	if r.WarmupDays < 1 {
		return SenderWarmupDefaultDays
	}
	return r.WarmupDays
}

func (r *SenderDomain) warmupStartCap() int {
	if r.WarmupStartCap < 1 {
		return SenderWarmupDefaultStartCap
	}
	return r.WarmupStartCap
}

// warmupCapOfDayNumber is the cap of the 1-based day number n of the record's own settings.
func (r *SenderDomain) warmupCapOfDayNumber(n int) int {
	return WarmupCapForDay(r.warmupStartCap(), r.WarmupGrowthPct, n-1, r.warmupDays())
}

// EffectiveDailyCap is the cap the domain's sends are held to: while the warm-up is on the
// warm-up owns it — today's point of the curve, with daily_cap ignored — and when it is
// off the cap is daily_cap. It is the one number the eligibility function, the pool pick,
// the worker's day bucket and the page read.
func (r *SenderDomain) EffectiveDailyCap() int {
	if r.WarmupEnabled {
		return r.warmupCapOfDayNumber(r.WarmupDayNumber())
	}
	return r.DailyCap
}

// TomorrowCap is the cap the next day would have if today is judged clean: one point on the
// curve, held at the end of the ramp. With the warm-up off it is the daily cap.
func (r *SenderDomain) TomorrowCap() int {
	if !r.WarmupEnabled {
		return r.DailyCap
	}
	next := r.WarmupDayNumber() + 1
	if next > r.warmupDays() {
		next = r.warmupDays()
	}
	return r.warmupCapOfDayNumber(next)
}

// SenderDayHealth is what one Brisbane day of a domain's sends came to, in MESSAGES (never
// events: a provider reports one event per retry, and crm_warmup.py's 12 Dec 2026 fix counts
// distinct messages, lines 17-22).
type SenderDayHealth struct {
	// Sent is the messages the domain sent that day, by the domain of their From address.
	Sent int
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
		if one.n > h.Sent {
			return fmt.Sprintf("%d %s against %d sent (over 100%%: a counting error)", one.n, one.what, h.Sent)
		}
	}
	return ""
}

// Warm-up outcomes of one day's judgement.
const (
	SenderWarmupOutcomeGrew        = "grew"
	SenderWarmupOutcomeHeld        = "held"
	SenderWarmupOutcomeSteppedBack = "stepped_back"
	// SenderWarmupOutcomeSteady is a clean day at the end of the ramp: nothing to grow into.
	SenderWarmupOutcomeSteady = "steady"
)

// SenderWarmupJudgement is the decision for the day after one judged day.
type SenderWarmupJudgement struct {
	Day     int // the 1-based day number after the decision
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

// JudgeWarmupDay is crm_warmup.py's decide() (lines 177-221) for one domain and the health of
// the day before. Rules, in order: unreadable health holds (fail safe); gates off grows
// regardless; too little mail to judge holds (never a step back); a bad day steps back one
// day, never below day 1; a moderate miss holds; a clean day grows to the end of the ramp, and
// stays there.
func JudgeWarmupDay(day, days int, gatesOn bool, h SenderDayHealth) SenderWarmupJudgement {
	if days < 1 {
		days = SenderWarmupDefaultDays
	}
	if day < 1 {
		day = 1
	}
	if day > days {
		day = days
	}
	statusAt := func(d int) string {
		if d >= days {
			return SenderWarmupStatusWarm
		}
		return SenderWarmupStatusWarming
	}
	grow := func(reason string) SenderWarmupJudgement {
		next := day + 1
		if next > days {
			next = days
		}
		outcome := SenderWarmupOutcomeGrew
		if next == day {
			outcome = SenderWarmupOutcomeSteady
		}
		if statusAt(next) == SenderWarmupStatusWarm {
			reason += "; at the end of the ramp, holding here"
		}
		return SenderWarmupJudgement{Day: next, Status: statusAt(next), Outcome: outcome, Reason: reason}
	}
	hold := func(reason string) SenderWarmupJudgement {
		return SenderWarmupJudgement{Day: day, Status: SenderWarmupStatusHeld, Outcome: SenderWarmupOutcomeHeld, Reason: reason}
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
	if !gatesOn {
		return grow("gates off: growing regardless of health")
	}
	if h.Sent < SenderWarmupMinSent {
		return hold(fmt.Sprintf("held: not enough mail to judge (%d sent)", h.Sent))
	}
	sent := float64(h.Sent)
	deferrals, bounces, complaints := float64(h.Deferred)/sent, float64(h.Bounced)/sent, float64(h.Complained)/sent
	blocks := float64(h.Blocked) / sent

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
		next := day - 1
		if next < 1 {
			next = 1
		}
		reason := "bad day: " + joinWords(bad)
		if next == day {
			reason += " (can't step back further)"
		}
		return SenderWarmupJudgement{Day: next, Status: SenderWarmupStatusSteppedBack, Outcome: SenderWarmupOutcomeSteppedBack, Reason: reason}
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
// percentage) with at least SenderWarmupMinSent messages sent: below that volume the rate says
// nothing and the domain never stops. The comparison is done on whole numbers, so exactly 5 of 100
// is 5%.
func BounceStopReached(sent, bounced int, thresholdPct float64) bool {
	if sent < SenderWarmupMinSent || bounced <= 0 || thresholdPct <= 0 {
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

// SenderDomainLogEntry is one thing that happened to a domain on a Brisbane day: the
// day's judgement, the stop of a day, or the resume of a new one. (domain, day, kind) is the
// key, so the judgement of a day is made once, whatever the number of workers.
type SenderDomainLogEntry struct {
	Domain    string
	Day       time.Time // the Brisbane day it happened on, at its midnight
	Kind      string
	Outcome   string
	Detail    string
	DayBefore int
	DayAfter  int
	CapAfter  int
	CreatedAt time.Time
}

// SenderHistoryDay is one row of a domain's small history: the Brisbane day, what it sent and
// the share of those messages that hard bounced, and what happened to the domain.
type SenderHistoryDay struct {
	Date       string  `json:"date"`
	Sent       int     `json:"sent"`
	BouncedPct float64 `json:"bounced_pct"`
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

// SenderWarmupProgress is "day N of M" of a domain's ramp.
type SenderWarmupProgress struct {
	Day int `json:"day"`
	Of  int `json:"of"`
}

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
	SenderDomainStateHeldGate:      "the bounce stop (until Brisbane midnight)",
	SenderDomainStateHeldBlocklist: "a blocklist listing",
	SenderDomainStateHeldManual:    "a person",
}

// SenderPace answers which limit holds the domain's pace, as a code and in plain words: held
// (nothing sends), a cap of zero, the domain's own cap (the warm-up's while it is on, daily_cap
// when it is off), or what the integrations it sends from allow in a day at most (their throttle,
// which a warming domain is not held by, and their provider's rate per minute). A domain with no
// record has no cap of its own. It is an estimate of a day's volume, the number the page shows.
func SenderPace(record *SenderDomain, hasRecord bool, providers []EmailProvider) (code, words string) {
	if hasRecord && record.SenderDomainHeld() {
		who := senderHolderWords[record.State]
		if who == "" {
			who = record.State
		}
		words = "Not sending: held by " + who
		if record.StateReason != nil && *record.StateReason != "" {
			words += " (" + *record.StateReason + ")"
		}
		return SenderLimitHeld, words
	}
	warming := hasRecord && record.WarmupEnabled
	cap := 0 // 0 is no cap of the domain's own
	if hasRecord {
		cap = record.EffectiveDailyCap()
		if cap <= 0 {
			return SenderLimitCapZero, "Not sending: the domain's limit is 0 a day"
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
			perProvider, source = provider.RateLimitPerMinute*24*60, SenderLimitProvider
		}
		throttle := provider.Throttle
		if !warming && throttle != nil && throttle.Enabled && throttle.Validate() == nil && throttle.WindowSeconds > 0 {
			if day := throttle.MaxPerWindow * (24 * 60 * 60 / throttle.WindowSeconds); perProvider == 0 || day < perProvider {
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
		return SenderLimitProvider, fmt.Sprintf("About %s a day today, held by the provider's rate limit", thousands(integrations))
	case integrationBinds:
		return SenderLimitIntegration, fmt.Sprintf("About %s a day today, held by the integration's throttle", thousands(integrations))
	case cap == 0:
		return SenderLimitNone, "No daily limit on this domain: it sends at the integration's pace"
	case warming:
		return SenderLimitWarmupCap, fmt.Sprintf("About %s a day today, held by the warm-up's limit (day %d of %d)",
			thousands(cap), record.WarmupDayNumber(), record.warmupDays())
	}
	return SenderLimitDomainCap, fmt.Sprintf("About %s a day today, held by the domain's limit", thousands(cap))
}

// SenderDayCounts are the messages one domain sent on one Brisbane day, counted from
// message_history by the domain of their From address: how many, and how many of those hard
// bounced or drew a complaint, whenever the bounce or the complaint arrived (a message is
// counted on the day it was SENT, so a bounce that arrives after midnight is yesterday's).
type SenderDayCounts struct {
	Sent       int
	Bounced    int
	Complained int
}

// SenderDayFeedback is a domain's deferrals and block codes of a day as its declared feedback
// source counts them, in distinct messages. Rows is the source's rows of the day of any kind
// (delivered ones included): none on a day with sends means the source is not being fed.
type SenderDayFeedback struct {
	Deferred int
	Blocked  int
	Rows     int
}

// SenderWarmupRepository is the storage the warm-up engine works on: the readings of a day, the
// log of what happened on each day, and the writes that move a record's day, status and state.
// Every write is conditional, so several workers on one database never decide a day twice.
type SenderWarmupRepository interface {
	// DayCounts counts the messages sent in [from, to) by the domain of their From address,
	// for every domain at once. The messages with no From address at all are counted under
	// the key "": they are no domain's sends, and never anyone's clean mail.
	DayCounts(ctx context.Context, workspaceID string, from, to time.Time) (map[string]SenderDayCounts, error)
	// Feedback reads one domain's deferrals and block codes for [from, to) from the declared
	// source only. An error is an unreadable day.
	Feedback(ctx context.Context, workspaceID, domain, source string, from, to time.Time) (SenderDayFeedback, error)
	// ApplyJudgement makes the judgement of one domain for the Brisbane day entry.Day, once: it
	// claims (domain, day, judgement) in the log, and only the worker that wins the claim writes
	// the record's day, status and reason, if the record is still on entry.DayBefore. It reports
	// whether this call made the judgement.
	ApplyJudgement(ctx context.Context, workspaceID string, entry SenderDomainLogEntry, status string, now time.Time) (bool, error)
	// Judged reports whether the domain's judgement of the day has been made.
	Judged(ctx context.Context, workspaceID, domain string, day time.Time) (bool, error)
	// ApplyStop holds an active domain in held_gate with the reason, and reports whether this
	// call made the hold (a domain held by anyone is left as it is).
	ApplyStop(ctx context.Context, workspaceID string, entry SenderDomainLogEntry, reason string, ratePct float64, now time.Time) (bool, error)
	// RecordStopRate stores today's hard-bounce rate (a percentage) on the record.
	RecordStopRate(ctx context.Context, workspaceID, domain string, ratePct float64) error
	// ResumeGateHolds sets every domain in held_gate whose hold began before the Brisbane day
	// `today` back to active, and returns what became of each: held_manual and held_blocklist
	// are never touched, and a domain that is still listed lands in held_blocklist.
	ResumeGateHolds(ctx context.Context, workspaceID string, today time.Time, now time.Time) ([]SenderResume, error)
	// History returns, for each domain, its sends and hard bounces per Brisbane send day from
	// `from` up to `to`, and the log entries of those days.
	History(ctx context.Context, workspaceID string, from, to time.Time) (map[string]map[string]SenderDayCounts, []SenderDomainLogEntry, error)
}

// SenderResume is the outcome of one domain's release from a day's stop.
type SenderResume struct {
	Domain string
	// State is the state the domain landed in: active, or held_blocklist when its listing
	// still stands.
	State string
}
