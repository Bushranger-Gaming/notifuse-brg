package queue

import (
	"slices"
	"strings"

	"github.com/Notifuse/notifuse/internal/domain"
)

// What the old checks say when they put an email back, in words, and what each is in the codes of DecideSend: the one
// table of the comparison's second moment. A reason is matched by a part of its text (the reasons carry details, the
// sender domain's own words among them); the first row that matches wins. A reason that is in no row is counted as
// unexplained, with the words it came with, so that a new way to give a claim back cannot go uncounted; a test reads
// worker.go and asks that every reason it writes has a row here.
type putBackKind struct {
	// match is a part of the reason's text.
	match string
	// code is the reason in the codes of DecideSend: the answer for the same email must hold it.
	code domain.SendCode
	// lastLook names what only the last look knows (an unsubscribe, the block list, a person's check read now): the new
	// function cannot, and the difference is counted under its own name, last_look_only.
	lastLook string
	// skip says the email is given back for a reason that is no decision of any send check (the move to the integration that
	// owns its sender, a history that could not be written, the provider's own request to slow down): nothing is asked.
	skip bool
}

var putBackKinds = []putBackKind{
	// checkSenderDomainState: the words of CheckSenderEligibility
	{match: "the sender domain cannot send now: sender domain held", code: domain.SendCodeDomainHeld},
	{match: "the sender domain cannot send now: sender domain's day cap", code: domain.SendCodeDomainDaySpent},
	// checkNightPause
	{match: "all marketing is paused", code: domain.SendCodeMarketingPaused},
	{match: "the night pause holds the email", code: domain.SendCodeNightPause},
	{match: "the day of the sender domain has not been judged yet", code: domain.SendCodeWarmupNotJudged},
	// the last look at the person: the reads that failed, the unsubscribe, the block list, a check that came in
	{match: "reading the email suppression failed", lastLook: "suppression_read_failed"},
	{match: "reading the contact's list status failed", lastLook: "list_status_read_failed"},
	{match: "reading the check and the history of the address failed", lastLook: "check_read_failed"},
	{match: "address suppressed", lastLook: "suppressed"},
	{match: "the person unsubscribed after this email was queued", lastLook: "unsubscribed"},
	{match: "the person complained after this email was queued", lastLook: "complained"},
	// not decisions
	{match: "moving the email to the integration that owns its sender failed", skip: true},
	{match: "the email's integration changed while it waited", skip: true},
	{match: "message history could not", skip: true},
	{match: "the provider refused the email for its pace", skip: true},
	{match: "processing the email failed unexpectedly", skip: true},
}

// putBackKindOf finds the row of a reason's words.
func putBackKindOf(reason string) (putBackKind, bool) {
	for _, kind := range putBackKinds {
		if strings.Contains(reason, kind.match) {
			return kind, true
		}
	}
	return putBackKind{}, false
}

// The old rules of the fetch that leave a group out, each with the codes of DecideSend that answer it: the third
// moment's table. The sender domain's day and its pacing window are one rule of the fetch (BlockedDomains), so either
// code answers it; the same for the night pause and the switch of all marketing, which one filter carries.
const (
	ruleGroupFull      = "group_full"
	ruleDomainSpent    = "domain_spent"
	ruleDomainHeld     = "domain_held"
	ruleDomainUnjudged = "domain_unjudged"
	rulePairShare      = "pair_share"
	rulePairUnchecked  = "pair_unchecked"
	ruleNightCampaign  = "night_campaign"
	ruleNightDomain    = "night_domain"
	ruleNightWorkspace = "night_workspace"
	// the rounds that fetched nothing for the integration at all
	ruleReadFailed     = "round_unreadable"
	ruleIntegrationOff = "integration_off"
	ruleBreaker        = "circuit_open"
)

var ruleCodes = map[string][]domain.SendCode{
	ruleGroupFull:      {domain.SendCodeProviderRoomFull, domain.SendCodeProviderSlowdown},
	ruleDomainSpent:    {domain.SendCodeDomainDaySpent, domain.SendCodeDomainRoomFull},
	ruleDomainHeld:     {domain.SendCodeDomainHeld},
	ruleDomainUnjudged: {domain.SendCodeWarmupNotJudged},
	rulePairShare:      {domain.SendCodeProviderShareFull},
	rulePairUnchecked:  {domain.SendCodeUncheckedFull},
	ruleNightCampaign:  {domain.SendCodeNightPause, domain.SendCodeMarketingPaused},
	ruleNightDomain:    {domain.SendCodeNightPause, domain.SendCodeMarketingPaused},
	ruleNightWorkspace: {domain.SendCodeNightPause, domain.SendCodeMarketingPaused},
	ruleReadFailed:     {domain.SendCodeUnknown},
	ruleIntegrationOff: {domain.SendCodeIntegrationOff},
	ruleBreaker:        {domain.SendCodeProviderErrors},
}

// limitRules are the rules that stand on a count of the sends a sender domain has already made, which a failed read of them turns into a
// limit of 0: where the function says it cannot know, the difference can be not_read. The integration's own group limits are not among them:
// nothing is read for them, so no failed read can be why one is missing from the answer.
var limitRules = map[string]bool{ruleDomainSpent: true, rulePairShare: true, rulePairUnchecked: true}

// limitReads are the reads of DecideSend a failed read of a sender domain's sends comes out of: its day, its quarter hour, its share for a
// provider and its unchecked share, and the daily limits of all of them. They fail together (the domain was never started from its sends), and
// an `unknown` that names any other read (the records, the pause, the integration) is about something else.
var limitReads = []string{domain.UnreadDomainLimits, domain.UnreadDay, domain.UnreadQuarterHour, domain.UnreadProviderShare, domain.UnreadUncheckedShare}

// unreadWithin says the answer has an `unknown`, and that every read it names is one of those given: an `unknown` that comes from another
// fact is no excuse for what the name is about.
func unreadWithin(waits []domain.Wait, allowed ...string) bool {
	unread := domain.UnreadOf(waits)
	for _, name := range unread {
		if !slices.Contains(allowed, name) {
			return false
		}
	}
	return len(unread) > 0
}
