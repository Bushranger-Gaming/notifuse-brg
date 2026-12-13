package domain

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Notifuse/notifuse/pkg/addresscheck"
)

//go:generate mockgen -destination mocks/mock_sender_domain_repository.go -package mocks github.com/Notifuse/notifuse/internal/domain SenderDomainRepository
//go:generate mockgen -destination mocks/mock_sender_domain_service.go -package mocks github.com/Notifuse/notifuse/internal/domain SenderDomainService

// The sender domain is the level between the workspace and the flow step: every sending
// domain of the workspace's email integrations gets one record, which holds the cap its
// sends are held to per day, the warm-up state that moves that cap day by day, and the
// blocklist verdicts of the domain checkers. The record is the one home of those numbers:
// the warm-up controller writes its decision through senderDomains.update, and the console
// reads (and edits what a person may edit) on the Sender domains page.

// SenderDomainCapWindow is the window a sender domain's daily cap is counted over: a
// sliding day, in the engine's existing destination throttle.
const SenderDomainCapWindow = 24 * time.Hour

// SenderDomainSeedDailyCap is the cap a domain is seeded with: today's effective
// per-domain pace, so the day the record appears changes no workspace's pace.
const SenderDomainSeedDailyCap = 480

// SenderDomainUnboundDailyCap is the daily_cap of a record the 5% stop makes for a sender
// domain that had none (the workspace's bounce_stop_scope is "all"): a domain with no record
// is not capped, so the record made for its stop must not cap it either. No real sender
// reaches it; the number only keeps the record from binding the pace.
const SenderDomainUnboundDailyCap = 100000000

// MaxSenderDomainReason is the most characters the free-text warm-up reason of a sender
// domain may hold, once trimmed.
const MaxSenderDomainReason = 500

// MinBounceStopReason is the fewest characters (after trimming) the reason for switching the 5%
// stop off for a domain may have.
const MinBounceStopReason = 10

// Warm-up statuses, the same words the warm-up controller uses for its senders.
const (
	SenderWarmupStatusWarming     = "warming"
	SenderWarmupStatusHeld        = "held"
	SenderWarmupStatusSteppedBack = "stepped_back"
	SenderWarmupStatusWarm        = "warm"
	SenderWarmupStatusOff         = "off"
)

// SenderWarmupStatuses is every status a sender domain's warm-up can be in.
var SenderWarmupStatuses = []string{
	SenderWarmupStatusWarming,
	SenderWarmupStatusHeld,
	SenderWarmupStatusSteppedBack,
	SenderWarmupStatusWarm,
	SenderWarmupStatusOff,
}

// Blocklist statuses: what the domain checkers (DBL, SURBL) last said about the domain.
const (
	SenderDomainBlocklistListed = "listed"
	SenderDomainBlocklistClear  = "clear"
)

// Sender domain states: whether the domain may send at all, and who holds it. Any held_*
// state makes the domain's senders ineligible (CheckSenderEligibility); active is the only
// state a domain sends in. The word after held_ names who holds it — the warm-up gate, a
// blocklist listing, or a person — because a hold's reason is only actionable if whoever
// lifts it can see it was theirs.
const (
	SenderDomainStateActive        = "active"
	SenderDomainStateHeldGate      = "held_gate"
	SenderDomainStateHeldBlocklist = "held_blocklist"
	SenderDomainStateHeldManual    = "held_manual"
)

// SenderDomainStates is every state a sender domain can be in.
var SenderDomainStates = []string{
	SenderDomainStateActive,
	SenderDomainStateHeldGate,
	SenderDomainStateHeldBlocklist,
	SenderDomainStateHeldManual,
}

// knownSenderDomainState reports whether the word is one of the states.
func knownSenderDomainState(state string) bool {
	for _, known := range SenderDomainStates {
		if state == known {
			return true
		}
	}
	return false
}

// SenderDomainHeld reports whether the domain is held by its state: anything that is not
// active. The CHECK constraint on the column keeps the words to the four states, so a word
// nobody knows holds rather than sends — a held domain's senders are not eligible to send
// (CheckSenderEligibility): a send already queued on one waits in the queue until the
// domain is released, and a pool pick falls back to the pool's other senders. The state
// itself says who holds it.
func (r *SenderDomain) SenderDomainHeld() bool {
	return r.State != SenderDomainStateActive
}

// SenderDomain is one sending domain's pace and health. The warm-up and blocklist fields
// are NULL until the controller that owns them writes the first value; a domain with no
// record at all sends as it always did, uncapped by this table.
type SenderDomain struct {
	// Domain is the lower-cased mail domain after the "@" of the senders it covers.
	Domain string `json:"domain"`
	// DailyCap is the most emails the domain may send in any sliding
	// SenderDomainCapWindow. Zero stops its mail until the cap is raised.
	DailyCap int `json:"daily_cap"`
	// ProviderShares is the domain's own share of its day, per destination group, in
	// percent: the most of the day's sends one receiving provider may take while the
	// domain's warm-up is on. Each 0 to 100, known groups only; a group it does not
	// name takes the integration's own ratio — its per-destination limit over the
	// window's total, when its throttle is enabled, valid and per destination; otherwise
	// no limit. NULL (nil), the same as an empty object, is every group taking the
	// integration's ratio; 100 is no limit and 0 is nothing. The share is one number for
	// the domain, counted once across every integration it sends from; a slowdown still
	// applies on top. Domains that are not warming are not held to it.
	ProviderShares map[DestinationGroup]int `json:"provider_shares,omitempty"`
	// UncheckedSharePct is the domain's own share of its day for first emails to people
	// without a good mailbox check, 0 to 100 percent: sender_domains.unchecked_share_pct.
	// NULL (nil) is the default, UncheckedFirstSharePctDefault. It holds every sender domain,
	// warming or not, and is one number across every integration the domain sends from.
	UncheckedSharePct *int `json:"unchecked_share_pct"`
	// WarmupDay is which day of the ramp the domain is on, from 1.
	WarmupDay *int `json:"warmup_day,omitempty"`
	// WarmupStatus is one of SenderWarmupStatuses.
	WarmupStatus *string `json:"warmup_status,omitempty"`
	// WarmupGatesEnabled says whether the domain's cap grows only on a healthy day.
	WarmupGatesEnabled *bool `json:"warmup_gates_enabled,omitempty"`
	// WarmupHold says the controller asked for the cap to be held where it is.
	WarmupHold *bool `json:"warmup_hold,omitempty"`
	// WarmupStartDate is the sending day the ramp started.
	WarmupStartDate *time.Time `json:"warmup_start_date,omitempty"`
	// WarmupStarts is in the answer of senderDomains.update only, and only for the request
	// that switched the warm-up ON: from which day and with which limit it starts. It is
	// never stored.
	WarmupStarts *SenderWarmupStart `json:"warmup_starts,omitempty"`
	// LastReason is why the last warm-up decision was what it was.
	LastReason *string `json:"last_reason,omitempty"`
	// BlocklistStatus, BlocklistSince and BlocklistCheckedAt are the domain checkers'
	// verdict, when it was reached, and when it was last looked at. Written by the
	// blocklist check through the same route, read-only in the console: nobody "edits"
	// a listing. A listing holds the domain's senders: through the same route, it sets
	// State to held_blocklist — only where the state is active, never over a hold
	// another holder made, and never on the domain of a big mail provider
	// (addresscheck.IsMailProvider) — and a delisting releases the hold the listing made,
	// back to active. A domain whose other hold is released while the verdict still says listed
	// lands in held_blocklist, not active: a listed domain does not send.
	BlocklistStatus    *string    `json:"blocklist_status,omitempty"`
	BlocklistSince     *time.Time `json:"blocklist_since,omitempty"`
	BlocklistCheckedAt *time.Time `json:"blocklist_checked_at,omitempty"`
	// State is whether the domain may send: active, or held by whoever its word names.
	// State is active until someone holds it; the migration's column default carries that.
	State string `json:"state"`
	// StateReason is why the domain is held, in plain words; StateSince is when the
	// current state began, and StateBy names the caller that wrote it: a user id or an
	// API key id. A reason is required for a manual hold, so the release knows what it
	// released; released domains carry no reason.
	StateReason *string    `json:"state_reason,omitempty"`
	StateSince  *time.Time `json:"state_since,omitempty"`
	StateBy     string     `json:"state_by"`
	// WarmupEnabled says the warm-up owns the cap: while it is on, the domain's limit is
	// WarmupCap (the start limit when it is NULL) moved one judged day at a time along
	// WarmupSteps, and DailyCap is ignored; when it is off, the cap is DailyCap.
	WarmupEnabled  bool `json:"warmup_enabled"`
	WarmupStartCap int  `json:"warmup_start_cap"`
	// WarmupSteps is the growth scale: what reaching each day adds (see WarmupStep). WarmupBadDayCutPct
	// is the share a bad day cuts the limit by, never below the start limit; WarmupMinUsePct is the
	// share of a day's limit that must be sent on a clean day before it grows, 0 switching the rule
	// off. Changing the start limit or the steps never changes today's limit, only later days.
	WarmupSteps        []WarmupStep `json:"warmup_steps"`
	WarmupBadDayCutPct float64      `json:"warmup_bad_day_cut_pct"`
	WarmupMinUsePct    float64      `json:"warmup_min_use_pct"`
	// WarmupCap is today's exact limit, kept unrounded because it depends on what happened,
	// not on the day number; NULL is the start limit. Rounded to the whole email only where
	// it is used or shown.
	WarmupCap *float64 `json:"warmup_cap,omitempty"`
	// FeedbackSource is where the day's deferrals and block codes are read from: one of
	// SenderFeedbackSources. Nil is delivery_events (FeedbackSourceName).
	FeedbackSource *string `json:"feedback_source,omitempty"`
	// BounceStopEnabled is the domain's own word on the 5% stop: true (it applies), false (it
	// never applies, also when the workspace stops all sender domains) or null, which follows
	// the workspace's sending rule bounce_stop_scope (BounceStopAppliesUnder). The column
	// is nullable with no default, so nothing is switched on by the migration.
	// BounceStopReason, BounceStopChangedBy and BounceStopChangedAt say why, by whom and
	// when it was last changed through senderDomains.update (last_reason stays the engine's own).
	// BounceStopThresholdPct: the domain stops for the rest of the sending
	// day (state held_gate) when its hard bounces of the day are the threshold or more (5% or
	// more by default) of the messages sent, with at least SenderBounceStopMinSent sent. BounceStopTodayRate is the last rate the engine read
	// for today; BounceStopAt is when the domain last stopped.
	BounceStopEnabled      *bool      `json:"bounce_stop_enabled"`
	BounceStopReason       *string    `json:"bounce_stop_reason,omitempty"`
	BounceStopChangedBy    *string    `json:"bounce_stop_changed_by,omitempty"`
	BounceStopChangedAt    *time.Time `json:"bounce_stop_changed_at,omitempty"`
	BounceStopThresholdPct float64    `json:"bounce_stop_threshold_pct"`
	BounceStopTodayRate    *float64   `json:"bounce_stop_today_rate,omitempty"`
	BounceStopAt           *time.Time `json:"bounce_stop_at,omitempty"`
	// VendorInfo is what the provider's own API says about the domain (UniOne's limits,
	// for example), refreshed by the sync. Read-only everywhere in this app.
	VendorInfo json.RawMessage `json:"vendor_info,omitempty"`
	// UpdatedAt and UpdatedBy say who wrote the record last.
	UpdatedAt time.Time `json:"updated_at"`
	// UpdatedBy names the caller that wrote the record last: a user id or an API key id.
	UpdatedBy string `json:"updated_by"`
	// WarmupDayJudged says whether the domain's judgement of the sending day the reader
	// asked about has been made. Answered only by ListForSending (one EXISTS for the whole
	// list); nil everywhere the question was not asked, List included. Not stored and not
	// part of any answer.
	WarmupDayJudged *bool `json:"-"`
}

// SenderDomainReleaseCounts is what a release of held mail answers: what may now go, and
// what the release cancelled before any of it went. Numbers only, never an address — in
// the response, the audit row and the logs alike. All are zero for a write that is
// not a release (nothing was held, or the record the request makes still holds the mail,
// as a release that lands in held_blocklist does).
type SenderDomainReleaseCounts struct {
	// ReleasedWaiting is how many of the domain's queued emails may now go: its waiting
	// rows (pending or failed) the cancel_on_release rule does not block.
	ReleasedWaiting int64 `json:"released_waiting"`
	// Cancelled is how many queued emails the release cancelled in all. A player who is both
	// self-excluded and disabled is one email here and one in each of the two counts below,
	// which therefore must not be added up.
	Cancelled int64 `json:"cancelled"`
	// CancelledSelfExcluded is how many queued emails the release cancelled on the rule's
	// first check — the self-exclusion flag by default — across the whole queue, not only
	// the released domain's rows.
	CancelledSelfExcluded int64 `json:"cancelled_self_excluded"`
	// CancelledDisabled is how many the rule's second check cancelled — the disabled-account
	// flag by default. A row both checks block is counted here and above, as Ops' own
	// cancel script counts it.
	CancelledDisabled int64 `json:"cancelled_disabled"`
	// AlreadyGoingOut is how many of the blocked contacts' queued emails were mid-send when
	// the release came: processing rows are never touched, and the answer says so.
	AlreadyGoingOut int64 `json:"already_going_out"`
}

// ReleasesHeldMail reports whether the change from before to after lets waiting mail go:
// the domain was held by its state or stopped by a cap of 0, and the record the change
// makes of it is active with a cap to send under. A record that did not exist (before is
// nil) held no mail — a domain without one sends as it always did — and a change that
// leaves the domain held, or its cap at 0, releases nothing however much else it changed.
func ReleasesHeldMail(before, after *SenderDomain) bool {
	if before == nil || after == nil {
		return false
	}
	// The cap in force: while the warm-up is on it owns the limit, so a domain stopped by a
	// daily cap of 0 is also released by switching its warm-up on.
	held := before.SenderDomainHeld() || before.EffectiveDailyCap() == 0
	sending := after.State == SenderDomainStateActive && after.EffectiveDailyCap() > 0
	return held && sending
}

// SenderDomainStats is a domain's sends of one window, read from message_history.
type SenderDomainStats struct {
	Sent      int `json:"sent"`
	Delivered int `json:"delivered"`
	Deferred  int `json:"deferred"`
	Bounced   int `json:"bounced"`
}

// Where a provider limit's share comes from (SenderProviderLimit.Source).
const (
	ProviderLimitSourceDomain      = "domain"
	ProviderLimitSourceIntegration = "integration"
)

// SenderProviderLimit is one destination group's limit on a warming domain's day, as the
// Sender domains page reads it: the share of the day the group may take, whose it is, what
// that comes to today and what the group has taken in the last 24 hours.
type SenderProviderLimit struct {
	Group DestinationGroup `json:"group"`
	// SharePct is the share of the day in percent: the domain's own (provider_shares) or the
	// integration's ratio of the group's limit to the window's total. With several
	// integrations that send from the domain, the lowest of their ratios.
	SharePct float64 `json:"share_pct"`
	// Source is ProviderLimitSourceDomain or ProviderLimitSourceIntegration.
	Source string `json:"source"`
	// DayLimit is floor(today's cap * share), at least 1 unless the share is 0.
	DayLimit int `json:"day_limit"`
	// Sent24h is what the domain sent to the group in the last 24 hours, read as the
	// restart's seed reads it; null when that read failed.
	Sent24h *int `json:"sent_24h"`
}

// DomainSends is what a sender domain sent from a moment on, oldest first, as the throttle
// seeds its counters from it after a restart: the sends by the destination group their
// recipient belongs to, and, counted again, the ones that were first emails to people without
// a good check (the unchecked share's class). Every message is in one group, and in the
// unchecked list too when it was one of those.
type DomainSends struct {
	ByGroup        map[DestinationGroup][]time.Time
	UncheckedFirst []time.Time
}

// UncheckedShareCounts are the numbers of one sender domain the page's unchecked share reads.
type UncheckedShareCounts struct {
	// Sent24h is every message of the queue the domain sent in the window.
	Sent24h int
	// Unchecked24h is how many of them were first emails to people without a good check.
	Unchecked24h int
	// Waiting is how many waiting emails of the domain carry the mark.
	Waiting int
}

// SenderUncheckedShare is a domain's share of its day for first emails to people without a good
// check, as the Sender domains page reads it.
type SenderUncheckedShare struct {
	// SharePct is the share in percent: the domain's own, or the default.
	SharePct int `json:"share_pct"`
	// Source is UncheckedShareSourceDomain or UncheckedShareSourceDefault.
	Source string `json:"source"`
	// DayLimit is floor(share of the domain's day), at least 1 unless the share is 0. The day of a
	// domain with a daily limit is its cap of today; the day of one without is what it sent in
	// the last 24 hours.
	DayLimit int `json:"day_limit"`
	// Sent24h is how many first emails to people without a good check the domain sent in the
	// last 24 hours.
	Sent24h int `json:"sent_24h"`
	// Waiting is how many waiting emails of the domain carry the mark.
	Waiting int `json:"waiting"`
}

// SenderDomainUse names one place a domain is sent from: the integration and the sender
// addresses of it that sit on the domain.
type SenderDomainUse struct {
	IntegrationID   string   `json:"integration_id"`
	IntegrationName string   `json:"integration_name"`
	SenderAddresses []string `json:"sender_addresses"`
}

// useOf returns the entry of the integration, or nil when it does not send from the
// domain.
func (v *SenderDomainView) UseOf(integrationID string) *SenderDomainUse {
	for i := range v.Integrations {
		if v.Integrations[i].IntegrationID == integrationID {
			return &v.Integrations[i]
		}
	}
	return nil
}

// SenderPoolKind says what kind of send holds a sender pool.
const (
	SenderPoolKindBroadcast  = "broadcast"
	SenderPoolKindAutomation = "automation"
)

// SenderDomainPool names one sender pool that sends from a domain: the broadcast or the
// automation whose pool has a sender on it.
type SenderDomainPool struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// SenderPoolUser is a broadcast or an automation with a sender pool, and the ids of the
// senders in it, as the repository reads them.
type SenderPoolUser struct {
	Kind      string
	ID        string
	Name      string
	SenderIDs []string
}

// SenderDomainView is a record as the Sender domains page reads it: the stored fields,
// which integrations send from the domain, and its last 24 hours.
type SenderDomainView struct {
	SenderDomain
	// HasRecord says whether a sender_domains row holds the domain. A domain without one
	// is shown with the seed values but is not capped: it sends as it always did until
	// someone writes its first record.
	HasRecord bool `json:"has_record"`
	// Integrations is every email integration with a sender on the domain, so the page
	// can say what uses it.
	Integrations []SenderDomainUse `json:"integrations"`
	// Pools is every broadcast and automation, not finished or deleted, whose sender pool
	// has a sender on the domain.
	Pools []SenderDomainPool `json:"pools"`
	// Last24h is the domain's sends of the day behind now.
	Last24h SenderDomainStats `json:"last_24h"`
	// TodaysCap is the cap the domain is held to today (EffectiveDailyCap, the exact limit
	// rounded), TomorrowsCapIfClean the one it would have tomorrow if today is judged clean
	// and used, and TomorrowsCapIfBad the one a bad day would leave. All three are the daily
	// cap while the warm-up is off.
	TodaysCap           int `json:"todays_cap"`
	TomorrowsCapIfClean int `json:"tomorrows_cap_if_clean"`
	TomorrowsCapIfBad   int `json:"tomorrows_cap_if_bad"`
	// TomorrowsCapWithoutHold is answered only while somebody holds the warm-up (warmup_hold):
	// TomorrowsCapIfClean is today's limit then, and this is what it would have grown to.
	TomorrowsCapWithoutHold *int `json:"tomorrows_cap_without_hold,omitempty"`
	// NextGrowthPct is the growth, in percent, the next day's step of the scale adds; it is
	// answered while the warm-up is on.
	NextGrowthPct *float64 `json:"next_growth_pct,omitempty"`
	// ProviderLimits is, for a domain whose warm-up is on, the destination groups with a limit
	// on its day, in the order of DestinationGroups; a group with no limit (a share of 100, or
	// none the domain or its integrations name) is left out. Empty for every other domain.
	ProviderLimits []SenderProviderLimit `json:"provider_limits"`
	// UncheckedShare is the domain's share of first emails to people without a good check:
	// answered for every domain, warming or not. Nil when the counts could not be read.
	UncheckedShare *SenderUncheckedShare `json:"unchecked_share,omitempty"`
	// NightPause is this domain's own night pause setting as every answer carries it
	// (mode, from, to; "follow" when the domain has no row of its own); nil means the
	// answer cannot read the table.
	NightPause *NightPauseSetting `json:"night_pause,omitempty"`
	// NightPauseInForce is the pause that holds this domain's emails, from its own setting
	// or the workspace's.
	NightPauseInForce *NightPauseState `json:"night_pause_in_force,omitempty"`
	// HardBounceRateToday is the share, in percent, of the messages sent on the current
	// sending day that hard bounced; absent on a day with no sends.
	HardBounceRateToday *float64 `json:"hard_bounce_rate_today,omitempty"`
	// BounceStopApplies says whether the 5% stop applies to this domain under the workspace's
	// bounce_stop_scope: under "all" always, under "listed" only when its record has its own
	// bounce_stop_enabled on. It is false for one more kind of domain whatever the scope: one
	// whose own word is null and every email integration it sends from sends through a platform
	// the workspace's bounce_stop_skip_platforms leaves out — all of its mail is left out, so
	// the stop has nothing to count. BounceStopSkippedPlatform names that platform then.
	BounceStopApplies bool `json:"bounce_stop_applies"`
	// BounceStopSkippedPlatform names the platform that leaves the domain's mail out of the 5%
	// stop: every email integration the domain sends from sends through it, and the workspace's
	// bounce_stop_skip_platforms names it. Empty for every other domain.
	BounceStopSkippedPlatform string `json:"bounce_stop_skipped_platform,omitempty"`
	// BounceStopBlind is true when the 5% stop applies to the domain but can see nothing: every
	// one of its integrations that sends reports no results to us. The domain is not protected
	// until the first results arrive.
	BounceStopBlind bool `json:"bounce_stop_blind"`
	// BounceStopToday is what the 5% stop counts of the current sending day: its own sends and
	// hard bounces, the rate it reads, and what it leaves out. Absent when the day could not be
	// read; SentToday and HardBouncedToday stay all mail whatever this says.
	BounceStopToday *SenderBounceStopToday `json:"bounce_stop_today,omitempty"`
	// Feedback is what the delivery events say of the domain's messages of the last three days.
	// Absent when it could not be read. It is there for every domain, also before its warm-up is
	// switched on: the check before a release reads it.
	Feedback *SenderFeedbackSeen `json:"feedback,omitempty"`
	// FeedbackMissing is true when the domain sent mail in the last three days and not one
	// delivery event about it arrived, while its days are read from the delivery events: with the
	// warm-up on every such day is held, the limit never grows.
	FeedbackMissing bool `json:"feedback_missing"`
	// SentToday and HardBouncedToday are the numbers behind that rate: the messages sent on
	// the current sending day and how many of them hard bounced, read with the rate in one
	// query. Both are 0 on a day with no sends; absent when the day could not be read.
	SentToday        *int `json:"sent_today,omitempty"`
	HardBouncedToday *int `json:"hard_bounced_today,omitempty"`
	// BindingLimit is the one limit that holds the domain's pace, as a code (SenderLimit*),
	// and BindingLimitText the same in plain words.
	BindingLimit     string `json:"binding_limit"`
	BindingLimitText string `json:"binding_limit_text"`
	// PacePerDay is the number those words name: about how many emails the domain sends in a day.
	// 0 while it sends nothing; absent when no limit holds it.
	PacePerDay *int `json:"pace_per_day,omitempty"`
	// StateResumesAt is when a domain the 5% stop holds sends again: the next sending-day
	// reset, in UTC (RFC 3339). Null for every other hold, for a held_gate an API key wrote
	// by other means, and for a stop whose day has ended while its judging has not
	// succeeded yet — the moment has passed and would be a lie.
	StateResumesAt *time.Time `json:"state_resumes_at"`
	// History is the last 14 sending days, newest first: what the domain sent, the share
	// that hard bounced, the limit that was in force that day, and what happened to it.
	History []SenderHistoryDay `json:"history"`
}

// senderDomainSpace is the whitespace trimmed off an address and off a domain: the ASCII
// set, which the SQL that reads the same From addresses out of the queue and message_history
// (repository.senderDomainOfSQL) trims too, so both read one domain out of one address.
const senderDomainSpace = " \t\r\n\v\f"

// SenderBounceStopToday is what the 5% stop counts of one sending day: the pair it reads the
// threshold from, the rate they make, and how many of the day's emails it leaves out.
type SenderBounceStopToday struct {
	// Sent is the day's messages the stop counts, HardBounced how many of them hard bounced.
	Sent        int `json:"sent"`
	HardBounced int `json:"hard_bounced"`
	// RatePct is that pair as a percentage, one decimal; absent on a day the stop counts no
	// sends of.
	RatePct *float64 `json:"rate_pct,omitempty"`
	// LeftOut is how many of the day's emails the stop leaves out: the skipped platforms' and
	// those of the integrations that report no results to us.
	LeftOut int `json:"left_out"`
	// NoResults names the domain's integrations that sent mail in the last three days and
	// reported nothing of it. An empty list when all report.
	NoResults []string `json:"no_results"`
}

// SenderDomainOfEmail returns the lower-cased mail domain after the LAST "@" of an
// address, or "" for an address with none. The last "@" is the one that starts the domain:
// a quoted local part may hold others ("a@b"@example.com is mail for example.com). It is
// the one reading of a From address's domain: the sends are counted under it (the worker),
// the page and the restart read the day's sends by it (the repository's SQL mirrors it and a
// test pins the two together), and the seed of the migration takes it from the senders.
func SenderDomainOfEmail(email string) string {
	email = strings.Trim(email, senderDomainSpace)
	at := strings.LastIndex(email, "@")
	if at < 0 || at == len(email)-1 {
		return ""
	}
	return strings.ToLower(email[at+1:])
}

// NormalizeSenderDomain is the key a mail domain is stored and counted under: trimmed and
// lower-cased, as SenderDomainOfEmail returns it.
func NormalizeSenderDomain(name string) string {
	return strings.ToLower(strings.Trim(name, senderDomainSpace))
}

// WarmupOn reports whether the record's warm-up is in force: a status is set and it names
// a domain still on the ramp. A domain that is warm, or was never added, is not on it.
func (r *SenderDomain) WarmupOn() bool {
	if r.WarmupStatus == nil {
		return false
	}
	switch *r.WarmupStatus {
	case SenderWarmupStatusWarming, SenderWarmupStatusHeld, SenderWarmupStatusSteppedBack:
		return true
	}
	return false
}

// SettableProviderShares is the provider_shares field of senderDomains.update: it tells a
// request that leaves the field out (nothing changes) from one that names it — null, back
// to the integration's own ratio for every group, or an object naming shares. Only its
// UnmarshalJSON can tell the two apart: a field that is not in the body is never unmarshalled.
type SettableProviderShares struct {
	// Named says the field was in the request at all.
	Named bool
	// Shares is the object named: nil for null, and a group-to-percent map for an
	// object (an empty one names no group, the same as null).
	Shares map[DestinationGroup]int
}

// UnmarshalJSON reads the field as the request carries it: "null" is named-and-nil, an
// object is named-and-mapped, and a body without the field never calls this at all.
func (s *SettableProviderShares) UnmarshalJSON(data []byte) error {
	s.Named = true
	if string(data) == "null" {
		s.Shares = nil
		return nil
	}
	var shares map[string]int
	if err := json.Unmarshal(data, &shares); err != nil {
		return fmt.Errorf("provider_shares: %w", err)
	}
	s.Shares = make(map[DestinationGroup]int, len(shares))
	for group, pct := range shares {
		s.Shares[DestinationGroup(group)] = pct
	}
	return nil
}

// SettableUncheckedSharePct is the unchecked_share_pct field of senderDomains.update: a field
// the body leaves out changes nothing, null goes back to the default share, a number from 0 to
// 100 is the domain's own. Only its UnmarshalJSON can tell the three apart.
type SettableUncheckedSharePct struct {
	// Named says the field was in the request at all.
	Named bool
	// Pct is the number named: nil for null.
	Pct *int
}

// UnmarshalJSON reads the field as the request carries it.
func (s *SettableUncheckedSharePct) UnmarshalJSON(data []byte) error {
	s.Named = true
	if string(data) == "null" {
		s.Pct = nil
		return nil
	}
	var pct int
	if err := json.Unmarshal(data, &pct); err != nil {
		return fmt.Errorf("unchecked_share_pct must be a whole number from 0 to 100 or null")
	}
	s.Pct = &pct
	return nil
}

// UncheckedShare is the share of the sender domain's day for first emails to people without a
// good check: the domain's own percent, or the default. The source says which. A domain with
// no record (nil) has the default.
func (r *SenderDomain) UncheckedShare() (pct int, source string) {
	if r == nil || r.UncheckedSharePct == nil {
		return UncheckedFirstSharePctDefault, UncheckedShareSourceDefault
	}
	return *r.UncheckedSharePct, UncheckedShareSourceDomain
}

// UpdateSenderDomainRequest writes one sender domain's editable fields. A field left out
// is left as it is; the blocklist fields and vendor_info are written only by an API key
// (the blocklist check and the sync), never from the console.
type UpdateSenderDomainRequest struct {
	WorkspaceID string `json:"workspace_id"`
	Domain      string `json:"domain"`

	DailyCap           *int       `json:"daily_cap,omitempty"`
	WarmupDay          *int       `json:"warmup_day,omitempty"`
	WarmupStatus       *string    `json:"warmup_status,omitempty"`
	WarmupGatesEnabled *bool      `json:"warmup_gates_enabled,omitempty"`
	WarmupHold         *bool      `json:"warmup_hold,omitempty"`
	WarmupStartDate    *time.Time `json:"warmup_start_date,omitempty"`
	LastReason         *string    `json:"last_reason,omitempty"`

	// The warm-up's own settings, the growth scale and where its feedback is read from, and
	// the bounce stop's. Every one is a person's to write. Switching the warm-up on starts at
	// day 1 and the start limit unless the request gives BOTH WarmupDay and WarmupCap, which
	// is how the live day and limit are taken over at the switch (an API key or a person).
	WarmupEnabled      *bool        `json:"warmup_enabled,omitempty"`
	WarmupStartCap     *int         `json:"warmup_start_cap,omitempty"`
	WarmupSteps        []WarmupStep `json:"warmup_steps,omitempty"`
	WarmupBadDayCutPct *float64     `json:"warmup_bad_day_cut_pct,omitempty"`
	WarmupMinUsePct    *float64     `json:"warmup_min_use_pct,omitempty"`
	WarmupCap          *float64     `json:"warmup_cap,omitempty"`
	FeedbackSource     *string      `json:"feedback_source,omitempty"`

	// ProviderShares writes the domain's own shares of its day per destination group
	// (SettableProviderShares): left out, nothing changes; null or an empty object,
	// back to the integration's own ratio for every group; an object, the shares named.
	ProviderShares SettableProviderShares `json:"provider_shares,omitempty"`
	// UncheckedSharePct writes the domain's own share of its day for first emails to people
	// without a good check (SettableUncheckedSharePct): left out, nothing changes; null, the
	// default share; a number from 0 to 100, the domain's own.
	UncheckedSharePct      SettableUncheckedSharePct `json:"unchecked_share_pct,omitempty"`
	BounceStopEnabled      *bool                     `json:"bounce_stop_enabled,omitempty"`
	BounceStopThresholdPct *float64                  `json:"bounce_stop_threshold_pct,omitempty"`
	// BounceStopReason says why the stop is switched off for a domain it applied to: required
	// then (at least MinBounceStopReason characters after trimming, at most
	// MaxSenderDomainReason), kept on the record with who and when;
	// switching it on takes one if given. It goes with bounce_stop_enabled.
	BounceStopReason *string `json:"bounce_stop_reason,omitempty"`
	// BounceStopScopeAll is the workspace's bounce_stop_scope as "all", set by the service
	// from the sending rules before the write; a client's value is ignored.
	BounceStopScopeAll bool `json:"-"`

	// State and StateReason hold the domain: held_manual with a reason, or active to
	// release it. The console's Hold button answers these two; held_gate and
	// held_blocklist are the controllers' words, refused to every caller but an API key
	// (the same guard the blocklist verdicts have), and a blocklist listing writes
	// held_blocklist itself through the fields below.
	State       *string `json:"state,omitempty"`
	StateReason *string `json:"state_reason,omitempty"`

	// WarmupTargetCap bounds DailyCap while the domain's warm-up is on. It is not
	// stored: the ramp's numbers live with the warm-up controller until they move into
	// the sending rules, so the caller that knows the target (the controller) passes it
	// and every other caller is not bound by a number this app does not have.
	WarmupTargetCap *int `json:"warmup_target_cap,omitempty"`

	BlocklistStatus    *string         `json:"blocklist_status,omitempty"`
	BlocklistSince     *time.Time      `json:"blocklist_since,omitempty"`
	BlocklistCheckedAt *time.Time      `json:"blocklist_checked_at,omitempty"`
	VendorInfo         json.RawMessage `json:"vendor_info,omitempty"`

	// ByAPIKey says the caller is an API key (a controller), not a person in the console. The
	// service sets it from the caller it authenticated; it is never read from the request body.
	// CheckStateWriter reads it under the row's lock.
	ByAPIKey bool `json:"-"`

	// Preview says the request is asking what a release would do, not doing it: the same
	// numbers a release answers (SenderDomainReleaseCounts), with nothing written — not the
	// record, not the cancelling, not an audit row. The console's release dialog reads it
	// before it offers the button. A request that is not a release answers zeroes.
	Preview bool `json:"preview,omitempty"`
}

// WritableOnlyByAPIKey reports whether the request touches a field the console may not
// write: the blocklist verdicts and the vendor's own view of the domain, and the states
// only a controller writes (held_gate is the warm-up gate's, held_blocklist the domain
// check's; a blocklist listing writes it through the verdict, not through the state).
func (r *UpdateSenderDomainRequest) WritableOnlyByAPIKey() bool {
	controllerState := r.State != nil &&
		(*r.State == SenderDomainStateHeldGate || *r.State == SenderDomainStateHeldBlocklist)
	return controllerState || r.BlocklistStatus != nil || r.BlocklistSince != nil ||
		r.BlocklistCheckedAt != nil || len(r.VendorInfo) > 0
}

// Validate checks the request's own fields, whatever the stored record says.
func (r *UpdateSenderDomainRequest) Validate() error {
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace_id is required")
	}
	domain := NormalizeSenderDomain(r.Domain)
	if domain == "" || strings.ContainsAny(domain, "@ \t") {
		return fmt.Errorf("domain must be a mail domain, for example mail.example.com")
	}
	if r.DailyCap != nil && *r.DailyCap < 0 {
		return fmt.Errorf("daily_cap must be at least 0")
	}
	if r.WarmupDay != nil && *r.WarmupDay < 0 {
		return fmt.Errorf("warmup_day must be at least 0")
	}
	if r.WarmupTargetCap != nil && *r.WarmupTargetCap < 0 {
		return fmt.Errorf("warmup_target_cap must be at least 0")
	}
	if r.WarmupStartCap != nil && *r.WarmupStartCap < 1 {
		return fmt.Errorf("warmup_start_cap must be at least 1")
	}
	if r.WarmupSteps != nil {
		if err := ValidateWarmupSteps(r.WarmupSteps); err != nil {
			return err
		}
	}
	if r.WarmupBadDayCutPct != nil && (*r.WarmupBadDayCutPct < 0 || *r.WarmupBadDayCutPct > SenderWarmupMaxBadDayCutPct) {
		return fmt.Errorf("warmup_bad_day_cut_pct must be between 0 and %g", SenderWarmupMaxBadDayCutPct)
	}
	if r.WarmupMinUsePct != nil && (*r.WarmupMinUsePct < 0 || *r.WarmupMinUsePct > SenderWarmupMaxMinUsePct) {
		return fmt.Errorf("warmup_min_use_pct must be between 0 and %g", SenderWarmupMaxMinUsePct)
	}
	if r.WarmupCap != nil && *r.WarmupCap < 1 {
		return fmt.Errorf("warmup_cap must be at least 1")
	}
	if r.BounceStopThresholdPct != nil && (*r.BounceStopThresholdPct < 1 || *r.BounceStopThresholdPct > SenderBounceStopMaxThresholdPct) {
		return fmt.Errorf("bounce_stop_threshold_pct must be between 1 and %d", int(SenderBounceStopMaxThresholdPct))
	}
	if r.BounceStopReason != nil {
		reason := strings.TrimSpace(*r.BounceStopReason)
		if r.BounceStopEnabled == nil && reason != "" {
			return fmt.Errorf("bounce_stop_reason goes with bounce_stop_enabled")
		}
		if reason != "" && utf8.RuneCountInString(reason) < MinBounceStopReason {
			return fmt.Errorf("bounce_stop_reason must be at least %d characters", MinBounceStopReason)
		}
		if utf8.RuneCountInString(reason) > MaxSenderDomainReason {
			return fmt.Errorf("bounce_stop_reason must be at most %d characters", MaxSenderDomainReason)
		}
	}
	if r.FeedbackSource != nil && !knownSenderFeedbackSource(*r.FeedbackSource) {
		return fmt.Errorf("feedback_source must be one of %s", strings.Join(SenderFeedbackSources, ", "))
	}
	if r.ProviderShares.Named {
		for group, pct := range r.ProviderShares.Shares {
			if !group.IsValid() {
				return fmt.Errorf("provider_shares names an unknown group %q: use gmail, microsoft, yahoo, apple or other", group)
			}
			if pct < 0 || pct > 100 {
				return fmt.Errorf("provider_shares for %s must be between 0 and 100", group)
			}
		}
	}
	if r.UncheckedSharePct.Named && r.UncheckedSharePct.Pct != nil && (*r.UncheckedSharePct.Pct < 0 || *r.UncheckedSharePct.Pct > 100) {
		return fmt.Errorf("unchecked_share_pct must be between 0 and 100")
	}
	if r.WarmupStatus != nil && !knownSenderWarmupStatus(*r.WarmupStatus) {
		return fmt.Errorf("warmup_status must be one of %s", strings.Join(SenderWarmupStatuses, ", "))
	}
	if r.BlocklistStatus != nil && !knownSenderBlocklistStatus(*r.BlocklistStatus) {
		return fmt.Errorf("blocklist_status must be %q or %q", SenderDomainBlocklistListed, SenderDomainBlocklistClear)
	}
	if r.LastReason != nil && utf8.RuneCountInString(strings.TrimSpace(*r.LastReason)) > MaxSenderDomainReason {
		return fmt.Errorf("last_reason must be at most %d characters", MaxSenderDomainReason)
	}
	if r.State != nil && !knownSenderDomainState(*r.State) {
		return fmt.Errorf("state must be one of %s", strings.Join(SenderDomainStates, ", "))
	}
	// The reason's length is checked whenever one is present, not only beside a State: the
	// domain check sends a listing's reason with its verdict and no state of its own.
	if r.StateReason != nil && utf8.RuneCountInString(strings.TrimSpace(*r.StateReason)) > MaxSenderDomainReason {
		return fmt.Errorf("state_reason must be at most %d characters", MaxSenderDomainReason)
	}
	if r.State != nil {
		if *r.State == SenderDomainStateHeldManual &&
			(r.StateReason == nil || strings.TrimSpace(*r.StateReason) == "") {
			// A hold without a reason cannot be released by anyone who did not make it:
			// the console's Hold button asks for one, and the route refuses to hold
			// without it.
			return fmt.Errorf("state_reason is required to hold a sender domain")
		}
	}
	if len(r.VendorInfo) > 0 && !json.Valid(r.VendorInfo) {
		return fmt.Errorf("vendor_info must be valid JSON")
	}
	return nil
}

func knownSenderWarmupStatus(status string) bool {
	for _, known := range SenderWarmupStatuses {
		if status == known {
			return true
		}
	}
	return false
}

func knownSenderBlocklistStatus(status string) bool {
	return status == SenderDomainBlocklistListed || status == SenderDomainBlocklistClear
}

// AppliedTo answers the record the request makes of existing: every field it names
// replaced, the ones it leaves out kept. A record that does not exist yet is seeded with
// today's pace, the same cap the migration seeds, so the first edit of a domain never
// changes its pace by accident.
func (r *UpdateSenderDomainRequest) AppliedTo(existing *SenderDomain, now time.Time, updatedBy string) SenderDomain {
	record := SenderDomain{
		Domain:                 NormalizeSenderDomain(r.Domain),
		DailyCap:               SenderDomainSeedDailyCap,
		WarmupStartCap:         SenderWarmupDefaultStartCap,
		WarmupSteps:            DefaultWarmupSteps(),
		WarmupBadDayCutPct:     SenderWarmupDefaultBadDayCutPct,
		WarmupMinUsePct:        SenderWarmupDefaultMinUsePct,
		BounceStopEnabled:      nil,
		BounceStopThresholdPct: SenderBounceStopDefaultPct,
	}
	if existing != nil {
		record.DailyCap = existing.DailyCap
		record.WarmupEnabled = existing.WarmupEnabled
		record.WarmupStartCap = existing.WarmupStartCap
		record.WarmupSteps = existing.WarmupSteps
		record.WarmupBadDayCutPct = existing.WarmupBadDayCutPct
		record.WarmupMinUsePct = existing.WarmupMinUsePct
		record.WarmupCap = existing.WarmupCap
		record.FeedbackSource = existing.FeedbackSource
		record.ProviderShares = existing.ProviderShares
		record.UncheckedSharePct = existing.UncheckedSharePct
		record.BounceStopEnabled = existing.BounceStopEnabled
		record.BounceStopReason = existing.BounceStopReason
		record.BounceStopChangedBy = existing.BounceStopChangedBy
		record.BounceStopChangedAt = existing.BounceStopChangedAt
		record.BounceStopThresholdPct = existing.BounceStopThresholdPct
		record.BounceStopTodayRate = existing.BounceStopTodayRate
		record.BounceStopAt = existing.BounceStopAt
		record.WarmupDay = existing.WarmupDay
		record.WarmupStatus = existing.WarmupStatus
		record.WarmupGatesEnabled = existing.WarmupGatesEnabled
		record.WarmupHold = existing.WarmupHold
		record.WarmupStartDate = existing.WarmupStartDate
		record.LastReason = existing.LastReason
		record.BlocklistStatus = existing.BlocklistStatus
		record.BlocklistSince = existing.BlocklistSince
		record.BlocklistCheckedAt = existing.BlocklistCheckedAt
		record.VendorInfo = existing.VendorInfo
		record.State = existing.State
		record.StateReason = existing.StateReason
		record.StateSince = existing.StateSince
		record.StateBy = existing.StateBy
	}
	if record.State == "" {
		// A record that does not exist yet, or one written before states did, sends as
		// active: that is the column's default, and what a held word must always be
		// measured against.
		record.State = SenderDomainStateActive
	}
	if r.DailyCap != nil {
		record.DailyCap = *r.DailyCap
	}
	if r.WarmupStartCap != nil {
		record.WarmupStartCap = *r.WarmupStartCap
	}
	if r.WarmupSteps != nil {
		record.WarmupSteps = r.WarmupSteps
	}
	if r.WarmupBadDayCutPct != nil {
		record.WarmupBadDayCutPct = *r.WarmupBadDayCutPct
	}
	if r.WarmupMinUsePct != nil {
		record.WarmupMinUsePct = *r.WarmupMinUsePct
	}
	if r.WarmupCap != nil {
		limit := *r.WarmupCap
		record.WarmupCap = &limit
	}
	if r.FeedbackSource != nil {
		record.FeedbackSource = r.FeedbackSource
	}
	if r.ProviderShares.Named {
		// Nil is null: back to the integration's own ratio for every group. An empty
		// object says the same thing, and is stored as the empty object.
		record.ProviderShares = r.ProviderShares.Shares
	}
	if r.UncheckedSharePct.Named {
		// Nil is null: back to the default share.
		record.UncheckedSharePct = r.UncheckedSharePct.Pct
	}
	if r.BounceStopEnabled != nil {
		value := *r.BounceStopEnabled
		reason := ""
		if r.BounceStopReason != nil {
			reason = strings.TrimSpace(*r.BounceStopReason)
		}
		// Who, when and why are written when the word changes or a reason comes with it: a
		// request that repeats the word as it stands changes nothing. A change with no
		// reason clears the old one, which is not the new change's.
		if existing == nil || existing.BounceStopEnabled == nil || *existing.BounceStopEnabled != value || reason != "" {
			record.BounceStopEnabled = &value
			by, at := updatedBy, now
			record.BounceStopChangedBy, record.BounceStopChangedAt = &by, &at
			record.BounceStopReason = nil
			if reason != "" {
				record.BounceStopReason = &reason
			}
		}
	}
	if r.BounceStopThresholdPct != nil {
		record.BounceStopThresholdPct = *r.BounceStopThresholdPct
	}
	if r.WarmupEnabled != nil {
		was := record.WarmupEnabled
		record.WarmupEnabled = *r.WarmupEnabled
		if record.WarmupEnabled && !was {
			// Switching the warm-up on starts at day 1 and the start limit, unless the
			// request names BOTH the day and the limit itself: that is how the live values
			// are taken over at the switch, by an API key or a person. The day it is
			// switched on is never judged: it only began.
			record.WarmupCap = nil
			// A hold left from before is cleared by switching on: the ramp begins free. A
			// warmup_hold the same request names is applied below.
			hold := false
			record.WarmupHold = &hold
			if r.WarmupDay != nil && r.WarmupCap != nil {
				limit := *r.WarmupCap
				record.WarmupCap = &limit
			} else {
				day := 1
				record.WarmupDay = &day
			}
			start := now
			record.WarmupStartDate = &start
			status := SenderWarmupStatusWarming
			if record.WarmupDay != nil && *record.WarmupDay >= SenderWarmupWarmFromDay {
				status = SenderWarmupStatusWarm
			}
			record.WarmupStatus = &status
		} else if !record.WarmupEnabled && was {
			status := SenderWarmupStatusOff
			record.WarmupStatus = &status
		}
	}
	if r.WarmupDay != nil {
		record.WarmupDay = r.WarmupDay
	}
	if r.WarmupStatus != nil {
		record.WarmupStatus = r.WarmupStatus
	}
	if r.WarmupGatesEnabled != nil {
		record.WarmupGatesEnabled = r.WarmupGatesEnabled
	}
	if r.WarmupHold != nil {
		record.WarmupHold = r.WarmupHold
	}
	if r.WarmupStartDate != nil {
		record.WarmupStartDate = r.WarmupStartDate
	}
	if r.LastReason != nil {
		reason := strings.TrimSpace(*r.LastReason)
		record.LastReason = &reason
	}
	if r.BlocklistStatus != nil {
		record.BlocklistStatus = r.BlocklistStatus
	}
	if r.BlocklistSince != nil {
		record.BlocklistSince = r.BlocklistSince
	}
	if r.BlocklistCheckedAt != nil {
		record.BlocklistCheckedAt = r.BlocklistCheckedAt
	}
	// The state an explicit State request asks for is written first: a person's hold or
	// release is their own, whatever else the request carries.
	if r.State != nil {
		record.State = *r.State
		record.StateReason = nil
		// Only a hold keeps its reason on the record: a release's own reason is audited with
		// the request (the audit row's metadata), and the released domain carries none.
		if r.StateReason != nil && *r.State != SenderDomainStateActive {
			if reason := strings.TrimSpace(*r.StateReason); reason != "" {
				record.StateReason = &reason
			}
		}
		record.StateSince = &now
		record.StateBy = updatedBy
	}
	// A listing never holds the domain of a big mail provider (gmail.com, outlook.com,
	// bigpond.com): the listing is recorded, and the domain goes on sending. Holding a
	// domain millions share over one listing would stop our own mail for somebody else's.
	listingHolds := !addresscheck.IsMailProvider(record.Domain)
	listed := r.BlocklistStatus != nil && *r.BlocklistStatus == SenderDomainBlocklistListed
	if listed && listingHolds && record.State == SenderDomainStateActive {
		// The verdict holds the domain's senders, but it never lifts another holder's
		// hand: a listing sets held_blocklist only where the state is active, so a manual
		// hold (or a gate's) rides a listing out untouched, and a repeated listed write
		// finds its own hold already down and moves nothing — the since, by and reason of
		// the hold the first listing made stay as they are. The domain is held either way
		// while the listing stands: whoever releases the other hold lands in held_blocklist,
		// not active, below.
		record.State = SenderDomainStateHeldBlocklist
		// The listing's own reason comes with its verdict; a request that also names a state
		// of its own has used its reason for that state.
		reason := ""
		if r.StateReason != nil && r.State == nil {
			reason = strings.TrimSpace(*r.StateReason)
		}
		if reason == "" {
			reason = "listed on a domain blocklist"
		}
		record.StateReason = &reason
		record.StateSince = &now
		record.StateBy = updatedBy
	} else if r.BlocklistStatus != nil && !listed && record.State == SenderDomainStateHeldBlocklist {
		// A delisting releases the hold the listing made, no other, and only to active:
		// a manual or gate hold survives a delisting, because the listing never made it.
		record.State = SenderDomainStateActive
		record.StateReason = nil
		record.StateSince = &now
		record.StateBy = updatedBy
	}
	if r.State != nil && *r.State == SenderDomainStateActive && record.State == SenderDomainStateActive &&
		listingHolds && record.BlocklistStatus != nil && *record.BlocklistStatus == SenderDomainBlocklistListed {
		// A release that lands while the verdict still says listed does not send: the
		// domain goes to held_blocklist — the hold the listing made, with its own words —
		// whoever the release released (a person letting go of a manual hold, the gate of
		// its own). The verdict itself is written above the state, so a release that
		// clears it in the same request has already made BlocklistStatus clear here. A listing's
		// own hold, released and re-made in one write, keeps its reason, since and by.
		record.State = SenderDomainStateHeldBlocklist
		if existing != nil && existing.State == SenderDomainStateHeldBlocklist {
			record.StateReason, record.StateSince, record.StateBy = existing.StateReason, existing.StateSince, existing.StateBy
		} else {
			reason := "listed on a domain blocklist"
			record.StateReason = &reason
			record.StateSince = &now
			record.StateBy = updatedBy
		}
	}
	if len(r.VendorInfo) > 0 {
		record.VendorInfo = r.VendorInfo
	}
	record.UpdatedAt = now
	record.UpdatedBy = updatedBy
	return record
}

// CheckWarmupTarget refuses the record the request makes when its warm-up is on and its cap is
// over the warm-up target the caller passed. The target stays with the warm-up controller until
// its numbers move into the sending rules, so a request that does not pass one is not bound by
// a number this app does not have.
func (r *UpdateSenderDomainRequest) CheckWarmupTarget(record *SenderDomain) error {
	if r.WarmupTargetCap != nil && record.WarmupOn() && record.DailyCap > *r.WarmupTargetCap {
		return NewValidationError(fmt.Sprintf(
			"daily_cap must be at most the warm-up target %d while the domain is warming up", *r.WarmupTargetCap))
	}
	return nil
}

// BounceStopAppliesUnder reports whether the 5% stop applies to the domain: when its own
// bounce_stop_enabled is true, never when it is false (also if the workspace stops all sender
// domains), and when it is null, or the domain has no record (a nil receiver), as the
// workspace's scope says: all means it applies, listed means it does not.
func (r *SenderDomain) BounceStopAppliesUnder(stopAll bool) bool {
	if r == nil || r.BounceStopEnabled == nil {
		return stopAll
	}
	return *r.BounceStopEnabled
}

// CheckBounceStopReason refuses the request that makes the 5% stop stop applying to a domain it
// applied to unless it carries a reason (at least MinBounceStopReason characters, trimmed): the
// switch-off is audited with its why. before is the record under the row's lock (nil for a domain
// with no record, which follows the workspace), after the record the request makes of it. A
// preview is asked before the person has typed a reason and is never refused here.
func (r *UpdateSenderDomainRequest) CheckBounceStopReason(before, after *SenderDomain) error {
	if r.BounceStopEnabled == nil || r.Preview {
		return nil
	}
	if !before.BounceStopAppliesUnder(r.BounceStopScopeAll) || after.BounceStopAppliesUnder(r.BounceStopScopeAll) {
		return nil
	}
	if r.BounceStopReason == nil || utf8.RuneCountInString(strings.TrimSpace(*r.BounceStopReason)) < MinBounceStopReason {
		return NewValidationError(fmt.Sprintf(
			"bounce_stop_reason is required (at least %d characters) to stop the 5%% stop applying to a domain it applied to: the reason is kept on its record",
			MinBounceStopReason))
	}
	return nil
}

// stateHolderWords names, for the refusal a person gets, who holds each controller state and so
// who lets it go.
var stateHolderWords = map[string]string{
	SenderDomainStateHeldGate:      "the warm-up gate, which releases it when the domain passes its gate",
	SenderDomainStateHeldBlocklist: "a blocklist listing, which is released when the domain checkers delist the domain",
}

// CheckStateWriter refuses the request's state write when the caller may not make it on the
// record as it is under the row's lock: a person in the console may release or overwrite only
// a manual hold (held_manual) or a domain that is not held at all — held_gate and held_blocklist
// are the controllers' holds, changed by API keys only — and every caller releasing a held
// domain says why, so the release is as audited as the hold. A request that names no State
// writes no state and is never refused here. existing is nil for a domain with no record, which
// is active.
func (r *UpdateSenderDomainRequest) CheckStateWriter(existing *SenderDomain) error {
	if r.State == nil {
		return nil
	}
	current := SenderDomainStateActive
	if existing != nil && existing.State != "" {
		current = existing.State
	}
	if holder, controllers := stateHolderWords[current]; controllers && !r.ByAPIKey {
		return NewPermissionError(
			PermissionResourceBroadcasts,
			PermissionTypeWrite,
			"This domain is held by "+holder+". Only an API key can release or change that hold, not the console.",
		)
	}
	// A preview releases nothing, and is asked before the person has typed a reason.
	if !r.Preview && *r.State == SenderDomainStateActive && current != SenderDomainStateActive &&
		(r.StateReason == nil || strings.TrimSpace(*r.StateReason) == "") {
		return NewValidationError("state_reason is required to release a sender domain: the release is audited with its reason")
	}
	return nil
}

// SenderDomainRepository reads and writes the workspace's sender_domains table.
type SenderDomainRepository interface {
	// List returns every stored record, by domain.
	List(ctx context.Context, workspaceID string) ([]SenderDomain, error)
	// ListForSending is List with each record's WarmupDayJudged: whether the domain's
	// judgement of the sending day that starts at dayStart has been made. One EXISTS over
	// sender_domain_log for the whole list, never a query per row; the worker asks it once
	// a round, because a warming domain sends nothing after the reset until its day has
	// been judged. A zero dayStart answers records whose WarmupDayJudged is nil.
	ListForSending(ctx context.Context, workspaceID string, dayStart time.Time) ([]SenderDomain, error)
	// Get returns one record, or nil when the domain has none.
	Get(ctx context.Context, workspaceID, domain string) (*SenderDomain, error)
	// Patch writes the fields the request names of one domain's record, and only those, in
	// one transaction that holds the row's lock from the read of what is there to the commit:
	// two writers at once (the warm-up controller, the domain check, a person in the console)
	// each change their own fields on top of the other's, and none writes back a stale
	// copy of a field it did not name. A domain with no record is created at the seed cap in
	// the same transaction, so a refused request creates nothing. The request's warm-up target
	// is checked against the record it would make, under the lock. It answers the record as it
	// was just before (nil when there was none) and as it is committed, which is what the audit
	// log records.
	//
	// A write the change releases held mail (ReleasesHeldMail) first cancels, in the same
	// transaction, the queued emails the cancel_on_release rule blocks — the whole queue, not
	// only the domain's rows — and answers what that did under release. A cancelling that
	// fails fails the whole write: the hold stays as it was. A preview request (req.Preview)
	// runs everything up to the numbers, writes nothing, and answers the record the request
	// would make.
	Patch(ctx context.Context, workspaceID string, req *UpdateSenderDomainRequest, rules CancelOnReleaseRule, now time.Time, updatedBy string) (before, after *SenderDomain, release SenderDomainReleaseCounts, err error)
	// DailyCaps returns the effective cap of every domain that has a record (the rounded
	// warm-up limit while the warm-up is on, daily_cap when it is off), worked out in SQL.
	// A domain absent from the answer sends as it always did.
	DailyCaps(ctx context.Context, workspaceID string) (map[string]int, error)
	// PoolUsers returns every broadcast not yet finished and every automation not deleted
	// that has a sender pool, with the ids of the senders in it.
	PoolUsers(ctx context.Context, workspaceID string) ([]SenderPoolUser, error)
	// SendTimesSince returns, for each of the domains given, when its messages were sent
	// from the given moment on, oldest first, read from message_history by the From
	// address, with the destination group each message's recipient belongs to (the
	// reading DestinationGroupOf makes, pinned to it): the day's sends are one number for
	// the domain, and a provider limit holds a share of them per group. It is what the
	// destination throttle starts a domain's day and its pairs' days from after a
	// restart: its history is kept in memory, and a day is longer than a process lives.
	SendTimesSince(ctx context.Context, workspaceID string, domains []string, since time.Time) (map[string]DomainSends, error)
	// SendCountsSince is SendTimesSince as counts, not rows: how many messages each of the
	// domains given sent from the given moment on, by the same reading (the queue's messages,
	// by the domain of the From address), one number for each domain that sent any, a COUNT
	// grouped by domain in the database. It is what the pool pick asks of the day's sends, which
	// needs how many and never when — a domain with a cap of 480 would otherwise cost the pick
	// 480 rows a read.
	SendCountsSince(ctx context.Context, workspaceID string, domains []string, since time.Time) (map[string]int, error)
	// UncheckedShareCounts reads, for every sender domain at once and in one query, what the
	// unchecked share's page needs: the messages the domain sent from the given moment on, how
	// many of them were first emails to people without a good check (message_history's
	// channel_options.unchecked_first), and how many waiting emails carry the mark. A domain with
	// none of the three is absent.
	UncheckedShareCounts(ctx context.Context, workspaceID string, since time.Time) (map[string]UncheckedShareCounts, error)
	// StatsSince returns each domain's sends from the given moment on, read from
	// message_history by the From address of its messages.
	StatsSince(ctx context.Context, workspaceID string, since time.Time) (map[string]SenderDomainStats, error)
}

// SenderDomainService is the sender domains API.
type SenderDomainService interface {
	// List answers every sending domain of the workspace's email integrations: the
	// stored record where there is one, the seed values where there is not, with the
	// integrations that use the domain and its last 24 hours.
	List(ctx context.Context, workspaceID string) ([]SenderDomainView, error)
	// Update writes the request's fields of one domain and answers the record now in
	// force. The blocklist fields and vendor_info are refused unless the caller is an
	// API key. A write that releases held mail also cancels, inside it, the queued emails
	// the workspace's cancel_on_release rule blocks, and answers what that did under
	// release; a preview request answers the same numbers and writes nothing.
	Update(ctx context.Context, req UpdateSenderDomainRequest) (*SenderDomain, SenderDomainReleaseCounts, error)
}
