package domain

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// One function answers whether a waiting email may go: DecideSend. It is pure: it reads what
// it is given (SendFacts, what one round has read; SendQuestion, what is asked) and nothing
// else, and it has no clock of its own, because "now" is a fact like the others. The answer is
// every reason that holds, in the order of SendCodes; an empty answer is "may go", and the first
// reason is the one a screen shows. docs/send-decision.md says why and what comes after.
//
// Nothing calls it yet but its tests. The worker, the fetch, the pool and the broadcast send
// as they always did; the piece that puts them on this function removes the code that
// answers the same question in four places today.

// SendCode names one reason an email waits. The words are the ones agreed with the console.
type SendCode string

// The reasons, as constants. SendCodes lists them in the order of the answer.
const (
	SendCodeNotDue            SendCode = "not_due"
	SendCodeHeldByHand        SendCode = "held_by_hand"
	SendCodeNotChecked        SendCode = "not_checked"
	SendCodeMicrosoftBacklog  SendCode = "microsoft_backlog"
	SendCodeIntegrationOff    SendCode = "integration_off"
	SendCodeDomainHeld        SendCode = "domain_held"
	SendCodeMarketingPaused   SendCode = "marketing_paused"
	SendCodeNightPause        SendCode = "night_pause"
	SendCodeWarmupNotJudged   SendCode = "warmup_not_judged"
	SendCodeDomainDaySpent    SendCode = "domain_day_spent"
	SendCodeProviderShareFull SendCode = "provider_share_full"
	SendCodeUncheckedFull     SendCode = "unchecked_share_full"
	SendCodeProviderErrors    SendCode = "provider_errors"
	SendCodeProviderSlowdown  SendCode = "provider_slowdown"
	SendCodeProviderRoomFull  SendCode = "provider_room_full"
	SendCodeDomainRoomFull    SendCode = "domain_room_full"
	SendCodeOthersAhead       SendCode = "others_ahead"
	// SendCodeUnknown is the answer for a fact that could not be read: the email waits. It is
	// last, so that a reason that is known is the one shown first.
	SendCodeUnknown SendCode = "unknown"
)

// SendCodes is every code in the order of the table in the plan: the one place the order is
// written. An answer lists its reasons in this order.
var SendCodes = []SendCode{
	SendCodeNotDue,
	SendCodeHeldByHand,
	SendCodeNotChecked,
	SendCodeMicrosoftBacklog,
	SendCodeIntegrationOff,
	SendCodeDomainHeld,
	SendCodeMarketingPaused,
	SendCodeNightPause,
	SendCodeWarmupNotJudged,
	SendCodeDomainDaySpent,
	SendCodeProviderShareFull,
	SendCodeUncheckedFull,
	SendCodeProviderErrors,
	SendCodeProviderSlowdown,
	SendCodeProviderRoomFull,
	SendCodeDomainRoomFull,
	SendCodeOthersAhead,
	SendCodeUnknown,
}

// What an answer says it could not read, in the words of the detail of its `unknown` ("could not be read: " and these, in order, joined by ", "). A
// comparison that wants to know which read an `unknown` comes from asks UnreadOf and does not look at the text.
const (
	UnreadIntegration       = "integration"
	UnreadRecords           = "sender domain records"
	UnreadNightPause        = "night pause settings"
	UnreadDomainLimits      = "the daily limits of the sender domains"
	UnreadDay               = "the sends of the sender domain's day"
	UnreadIntegrationLimits = "the limits of the integration"
	UnreadProviderShare     = "the sender domain's share for the provider"
	UnreadUncheckedShare    = "the sends of the unchecked share"
	UnreadQuarterHour       = "the sends of the sender domain's quarter hour"
)

const unreadDetailPrefix = "could not be read: "

// UnreadOfWait is the reads one `unknown` reason names, and false when the reason is no `unknown` or carries no such detail: an `unknown` that says
// nothing of what it could not read proves nothing of where it comes from.
func UnreadOfWait(wait Wait) ([]string, bool) {
	if wait.Code != SendCodeUnknown {
		return nil, false
	}
	names, ok := strings.CutPrefix(wait.Detail, unreadDetailPrefix)
	if !ok || names == "" {
		return nil, false
	}
	return strings.Split(names, ", "), true
}

// UnreadOf is what the answer says it could not read: the reads named in the detail of its `unknown`, none when it holds none.
func UnreadOf(waits []Wait) []string {
	var unread []string
	for _, wait := range waits {
		if wait.Code != SendCodeUnknown {
			continue
		}
		if names, ok := strings.CutPrefix(wait.Detail, unreadDetailPrefix); ok {
			unread = append(unread, strings.Split(names, ", ")...)
		}
	}
	return unread
}

// Wait is one reason an email waits, and until when it is known. Until is nil when nobody
// knows (a person has to lift it). Detail is plain words for a screen and never names a person's address.
type Wait struct {
	Code   SendCode
	Until  *time.Time
	Detail string
}

// Read is a fact that comes from a read. Value is good only when OK; the zero Read is "could not
// be read", so a fact nobody filled in never says "may go".
type Read[T any] struct {
	Value T
	OK    bool
}

// Got is a fact that was read.
func Got[T any](value T) Read[T] { return Read[T]{Value: value, OK: true} }

// Block is the answer of one limit at the moment of the round: full or not, and when it has room
// again. Until is nil when it is full and nobody knows when (a limit of zero). DayFull says the
// limit's day is what is full, not only its quarter of an hour.
type Block struct {
	Full    bool
	Until   *time.Time
	DayFull bool
	// FreeInWindow says a limit of the chain is reached now and its oldest counting send leaves it inside the
	// window the round looks ahead (two seconds), so it is not Full. It is proved by that limit alone: a place that
	// is later than now only because another send has it planned ahead does not make it true. It is what lets a
	// comparison tell an answer that differs only by that window from one that differs for another reason.
	FreeInWindow bool
}

// NightFacts is what the pause needs: the workspace's rule and the settings of the levels below
// it (the rows of night_pauses), as NightPauseInForce reads them. Asked false means no pause
// is asked this round (no repository is wired, and all marketing is not paused).
type NightFacts struct {
	Asked bool
	Rule  NightPauseRule
	Rows  map[NightPauseKey]NightPauseRow
}

// SenderRecordsFacts is the sender domain records of the workspace by normalised domain, and which
// warming domains have no judgement of their day yet.
type SenderRecordsFacts struct {
	ByDomain map[string]SenderDomain
	Unjudged map[string]bool
}

// IntegrationFacts is what one email integration says of itself.
type IntegrationFacts struct {
	// Enabled is the integration's switch (Integration.SendingEnabled).
	Enabled bool
	// Breaker is the circuit breaker: full while the integration is paused for its errors.
	Breaker Block
}

// DomainFacts is what a sender domain's buckets say. The day, the window and the unchecked share are
// the domain's own, counted once whichever integration sends from it.
type DomainFacts struct {
	// Day is the domain's daily limit. Window is its pacing window of a quarter of an hour
	// (a warming domain). Unchecked is its share of the day for first emails to people without a
	// good check.
	Day       Read[Block]
	Window    Read[Block]
	Unchecked Read[Block]
}

// LaneKey names one chain of limits: an integration, the sender domain of the email, and the
// destination group of its address.
type LaneKey struct {
	Integration string
	Domain      string
	Group       DestinationGroup
}

// LaneFacts is what the limits of one lane say.
type LaneFacts struct {
	// Slowdown is the integration's slowdown of the group; Room is the integration's own limit per
	// window, in total and of the group, which a warming domain's mail is not held to.
	Slowdown Block
	Room     Block
	// Share is the domain's share of its day for the group (the provider share).
	Share Read[Block]
	// PerHour is how many emails the domain's pace lets go in an hour, 0 when it is not known: it
	// turns the emails ahead of one into an estimate of when its turn comes.
	PerHour int
}

// SendFacts is everything one round has read. Every fact that comes from a read is a Read: one
// that failed is answered as `unknown` for the emails it is about. The zero SendFacts knows nothing,
// so nothing goes.
type SendFacts struct {
	Now time.Time
	// NextReset is when the sending day turns: the end of a hold of the 5% stop.
	NextReset time.Time
	// MarketingPaused is the switch of all marketing, kept with the workspace's sending rules.
	MarketingPaused bool
	// Night is the night pause: the rule and the rows of night_pauses.
	Night Read[NightFacts]
	// Records is the sender domain records.
	Records Read[SenderRecordsFacts]
	// Domains are the sender domains' buckets; a domain not in it has no daily limit and no window (its
	// unchecked share is unknown then). The read of the daily limits as a whole can fail too.
	Domains Read[map[string]DomainFacts]
	// Integrations by id; one not in it is unknown.
	Integrations map[string]IntegrationFacts
	// Lanes are the chains of limits, by lane; one not in it is unknown.
	Lanes map[LaneKey]LaneFacts
}

// QuestionScope says how much of the list a question asks.
type QuestionScope int

const (
	// ScopeGroup asks every check about a group of emails that get the same answer.
	ScopeGroup QuestionScope = iota
	// ScopeEmail asks every check about one email: its due time and its holds as well.
	ScopeEmail
	// ScopeSender asks only what is about a sender: its integration switched off, its domain
	// held, its day spent. It is what the pool asks when a flow or a broadcast picks one.
	ScopeSender
)

// SendHolds are the holds on one email that have no table to read yet: a person's, the checker's
// and the backlog of Microsoft's. The question carries them; the function answers from them.
type SendHolds struct {
	ByHand           bool
	ByHandNote       string
	NotChecked       bool
	MicrosoftBacklog bool
}

// SendQuestion is what is asked: a group (Integration, SenderDomain, Group, SourceType, SourceID,
// UncheckedFirst), one email (the same, with DueAt, Holds and Ahead), or a sender (Integration
// and SenderDomain only).
type SendQuestion struct {
	Scope QuestionScope
	// Integration is the id of the integration the email is queued on; SenderDomain the domain it
	// sends from, as the worker reads it (entrySenderDomain), "" when it has none.
	Integration  string
	SenderDomain string
	// Group is the destination group of the address.
	Group DestinationGroup
	// SourceType and SourceID name the campaign: the night pause's own settings are about it.
	SourceType EmailQueueSourceType
	SourceID   string
	// UncheckedFirst is the mark of the unchecked share on the group's emails.
	UncheckedFirst bool

	// DueAt, Holds and Ahead are for one email. Ahead is 0 unless the places its limits have this
	// round run out before it: then it is how many emails before it in the queue take places of the
	// limits it draws from (the round's own walk of the queue counts them, see queue.decideRound).
	DueAt time.Time
	Holds SendHolds
	Ahead int
}

// CampaignKindOfSource is the kind of campaign a queue row's source is, the word the night pause
// keys its own settings by: a broadcast, or else a flow.
func CampaignKindOfSource(sourceType EmailQueueSourceType) string {
	if sourceType == EmailQueueSourceBroadcast {
		return CampaignKindBroadcast
	}
	return CampaignKindAutomation
}

// decision collects the reasons of one question.
type decision struct {
	facts   SendFacts
	q       SendQuestion
	waits   []Wait
	unknown []string
}

func (d *decision) wait(code SendCode, until *time.Time, detail string) {
	d.waits = append(d.waits, Wait{Code: code, Until: until, Detail: detail})
}

// cannotRead notes a fact that could not be read, once.
func (d *decision) cannotRead(what string) {
	for _, known := range d.unknown {
		if known == what {
			return
		}
	}
	d.unknown = append(d.unknown, what)
}

// DecideSend answers why an email, or a group of emails, may not go now: every reason that holds,
// in the order of SendCodes. An empty answer means it may go. A fact that could not be read gives
// the code `unknown` and never "may go".
func DecideSend(facts SendFacts, q SendQuestion) []Wait {
	d := &decision{facts: facts, q: q}
	if q.Scope == ScopeEmail {
		d.notDue()
		d.holds()
	}
	d.integrationOff()
	d.domainHeld()
	if q.Scope == ScopeSender {
		d.domainDaySpent()
		return d.answer()
	}
	d.marketingPaused()
	d.nightPause()
	d.warmupNotJudged()
	d.domainDaySpent()
	d.providerShareFull()
	d.uncheckedShareFull()
	d.providerErrors()
	d.providerSlowdown()
	d.providerRoomFull()
	d.domainRoomFull()
	if q.Scope == ScopeEmail {
		d.othersAhead()
	}
	return d.answer()
}

// answer is the reasons in order, with `unknown` last when something could not be read.
func (d *decision) answer() []Wait {
	if len(d.unknown) > 0 {
		sort.Strings(d.unknown)
		d.wait(SendCodeUnknown, nil, unreadDetailPrefix+strings.Join(d.unknown, ", "))
	}
	return d.waits
}

func (d *decision) notDue() {
	if d.q.DueAt.After(d.facts.Now) {
		due := d.q.DueAt
		d.wait(SendCodeNotDue, &due, "")
	}
}

// holds are answered from the question: no table is read for them yet.
func (d *decision) holds() {
	if d.q.Holds.ByHand {
		d.wait(SendCodeHeldByHand, nil, d.q.Holds.ByHandNote)
	}
	if d.q.Holds.NotChecked {
		d.wait(SendCodeNotChecked, nil, "")
	}
	if d.q.Holds.MicrosoftBacklog {
		d.wait(SendCodeMicrosoftBacklog, nil, "")
	}
}

func (d *decision) integrationOff() {
	integration, ok := d.facts.Integrations[d.q.Integration]
	if !ok {
		d.cannotRead(UnreadIntegration)
		return
	}
	if !integration.Enabled {
		d.wait(SendCodeIntegrationOff, nil, "")
	}
}

// domainHeld is the hold on the sender domain by its state: by a person, a block list, or the
// 5% stop, which lets go at the reset of the sending day.
//
// Records that could not be read hold every email, also one with no sender domain, as the worker
// sends nothing of the workspace in such a round.
func (d *decision) domainHeld() {
	if !d.facts.Records.OK {
		d.cannotRead(UnreadRecords)
		return
	}
	if d.q.SenderDomain == "" {
		return
	}
	record, ok := d.facts.Records.Value.ByDomain[d.q.SenderDomain]
	if !ok || !record.SenderDomainHeld() {
		return
	}
	switch record.State {
	case SenderDomainStateHeldManual:
		d.wait(SendCodeDomainHeld, nil, "by a person")
	case SenderDomainStateHeldBlocklist:
		d.wait(SendCodeDomainHeld, nil, "block list")
	case SenderDomainStateHeldGate:
		var until *time.Time
		if !d.facts.NextReset.IsZero() {
			reset := d.facts.NextReset
			until = &reset
		}
		d.wait(SendCodeDomainHeld, until, "5% stop")
	default:
		// A word nobody knows holds, as CheckSenderEligibility holds it.
		d.wait(SendCodeDomainHeld, nil, fmt.Sprintf("state %s", record.State))
	}
}

func (d *decision) marketingPaused() {
	if d.facts.MarketingPaused {
		d.wait(SendCodeMarketingPaused, nil, "")
	}
}

// nightPause is NightPauseInForce, asked of the campaign, the sender and the workspace. The switch of all
// marketing is its own reason, so the rule asked here is the pause's alone.
func (d *decision) nightPause() {
	if !d.facts.Night.OK {
		d.cannotRead(UnreadNightPause)
		return
	}
	night := d.facts.Night.Value
	if !night.Asked {
		return
	}
	state := NightPauseInForce(d.facts.Now, night.Rule, night.Rows, CampaignKindOfSource(d.q.SourceType), d.q.SourceID, d.q.SenderDomain)
	if !state.PausedNow {
		return
	}
	d.wait(SendCodeNightPause, state.ResumesAt, "the hours of the "+state.Source)
}

// warmupNotJudged holds a warming domain whose day has not been judged: nothing of it leaves
// until the daily step is done, which is a minute at most when the engine is well.
func (d *decision) warmupNotJudged() {
	if d.q.SenderDomain == "" {
		return
	}
	if !d.facts.Records.OK {
		d.cannotRead(UnreadRecords)
		return
	}
	if !d.facts.Records.Value.Unjudged[d.q.SenderDomain] {
		return
	}
	until := d.facts.Now.Add(time.Minute)
	d.wait(SendCodeWarmupNotJudged, &until, "")
}

// domainFacts is the domain's buckets: found, not found (no limit), or not readable, which holds an
// email with no sender domain too.
func (d *decision) domainFacts() (DomainFacts, bool) {
	if !d.facts.Domains.OK {
		d.cannotRead(UnreadDomainLimits)
		return DomainFacts{}, false
	}
	if d.q.SenderDomain == "" {
		return DomainFacts{}, false
	}
	known, ok := d.facts.Domains.Value[d.q.SenderDomain]
	return known, ok
}

func (d *decision) domainDaySpent() {
	known, ok := d.domainFacts()
	if !ok {
		return
	}
	if !known.Day.OK {
		d.cannotRead(UnreadDay)
		return
	}
	if known.Day.Value.Full {
		d.wait(SendCodeDomainDaySpent, known.Day.Value.Until, "")
	}
}

func (d *decision) lane() (LaneFacts, bool) {
	lane, ok := d.facts.Lanes[LaneKey{Integration: d.q.Integration, Domain: d.q.SenderDomain, Group: d.q.Group}]
	if !ok {
		d.cannotRead(UnreadIntegrationLimits)
	}
	return lane, ok
}

func (d *decision) providerShareFull() {
	if d.q.SenderDomain == "" {
		return
	}
	lane, ok := d.lane()
	if !ok {
		return
	}
	if !lane.Share.OK {
		d.cannotRead(UnreadProviderShare)
		return
	}
	if lane.Share.Value.Full {
		d.wait(SendCodeProviderShareFull, lane.Share.Value.Until, shareDetail("provider share", lane.Share.Value))
	}
}

// uncheckedShareFull holds a marked email (a first email to somebody without a good check) when the
// domain's share of its day for them has no place left.
func (d *decision) uncheckedShareFull() {
	if !d.q.UncheckedFirst || d.q.SenderDomain == "" {
		return
	}
	// Every sender domain has this share, also one with no limit and no record: one the facts do not
	// hold is not one without a share, its sends were not counted.
	known, ok := d.domainFacts()
	if !ok {
		d.cannotRead(UnreadUncheckedShare)
		return
	}
	if !known.Unchecked.OK {
		d.cannotRead(UnreadUncheckedShare)
		return
	}
	if known.Unchecked.Value.Full {
		d.wait(SendCodeUncheckedFull, known.Unchecked.Value.Until, shareDetail("unchecked share", known.Unchecked.Value))
	}
}

func shareDetail(name string, block Block) string {
	if block.DayFull {
		return name + " used up for today"
	}
	return name + " used up for this quarter hour"
}

func (d *decision) providerErrors() {
	integration, ok := d.facts.Integrations[d.q.Integration]
	if !ok {
		d.cannotRead(UnreadIntegration)
		return
	}
	if integration.Breaker.Full {
		d.wait(SendCodeProviderErrors, integration.Breaker.Until, "")
	}
}

func (d *decision) providerSlowdown() {
	if lane, ok := d.lane(); ok && lane.Slowdown.Full {
		d.wait(SendCodeProviderSlowdown, lane.Slowdown.Until, "")
	}
}

func (d *decision) providerRoomFull() {
	if lane, ok := d.lane(); ok && lane.Room.Full {
		d.wait(SendCodeProviderRoomFull, lane.Room.Until, "")
	}
}

func (d *decision) domainRoomFull() {
	known, ok := d.domainFacts()
	if !ok {
		return
	}
	if !known.Window.OK {
		d.cannotRead(UnreadQuarterHour)
		return
	}
	if known.Window.Value.Full {
		d.wait(SendCodeDomainRoomFull, known.Window.Value.Until, "")
	}
}

// othersAhead is the estimate for an email that may go but whose turn has not come: the emails before it
// in the queue take the places of the limits it draws from. It goes when its turn comes, about as many
// hours from now as the emails ahead of it take at the pace of its domain; "about", never a promise.
func (d *decision) othersAhead() {
	if d.q.Ahead <= 0 {
		return
	}
	var until *time.Time
	if lane, ok := d.facts.Lanes[LaneKey{Integration: d.q.Integration, Domain: d.q.SenderDomain, Group: d.q.Group}]; ok && lane.PerHour > 0 {
		at := d.facts.Now.Add(time.Duration(float64(d.q.Ahead) / float64(lane.PerHour) * float64(time.Hour)))
		until = &at
	}
	d.wait(SendCodeOthersAhead, until, "about")
}
