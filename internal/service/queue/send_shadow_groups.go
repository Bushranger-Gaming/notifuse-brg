package queue

import (
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// The third moment: once a minute, every group of waiting emails. The old answer is what the lane's fetch of its last round left
// out and by which rule (laneRecord, made from the lane's own excluded groups, sender domains, pairs and night filter); the new
// answer is DecideSend for the group. It is a question about a group and not about an email: the 14 groups of the live queue
// are 14 decisions, whatever the number of waiting emails, and nothing walks the queue.

// groupRecordFreshness is how old a lane's record may be and still stand for the minute's groups.
const groupRecordFreshness = 3 * time.Minute

// hitsFor are the rules of the lane's last round that left the group out, in the order of the table, or none when the fetch
// did not. A group nobody asked the lane about (it fetched none of its rows and left it out by no rule) has no old answer: ok is false.
func (rec *laneRecord) hitsFor(g domain.WaitingGroup) (hits []string, ok bool) {
	if rec.allOut != "" {
		return []string{rec.allOut}, true
	}
	if rec.notAsked {
		return nil, false
	}
	if rec.groups[g.Group] {
		hits = append(hits, ruleGroupFull)
	}
	var byDomain []string
	for rule := range rec.domains[g.SenderDomain] {
		byDomain = append(byDomain, rule)
	}
	sort.Strings(byDomain)
	hits = append(hits, byDomain...)
	if rule, ok := rec.pairs[domain.FullClassPair{Domain: g.SenderDomain, Class: domain.ShareClassOf(g.Group)}]; ok {
		hits = append(hits, rule)
	}
	if g.UncheckedFirst {
		if rule, ok := rec.pairs[domain.FullClassPair{Domain: g.SenderDomain, Class: domain.ShareClassUncheckedFirst}]; ok {
			hits = append(hits, rule)
		}
	}
	if rule := nightRuleOf(rec.night, domain.CampaignRef{Kind: domain.CampaignKindOfSource(g.SourceType), ID: g.SourceID}, g.SenderDomain); rule != "" {
		hits = append(hits, rule)
	}
	_, reached := rec.reached[reachKey{g.SenderDomain, g.Group, g.SourceType, g.SourceID, g.UncheckedFirst}]
	if reached {
		// The limits the fetch could not leave out: each row of the group meets them when it asks for its place.
		for _, rule := range rec.refused[reachKey{domain: g.SenderDomain, group: g.Group, unchecked: g.UncheckedFirst}] {
			if !containsString(hits, rule) {
				hits = append(hits, rule)
			}
		}
	}
	if len(hits) > 0 {
		return hits, true
	}
	return nil, reached
}

// nightRuleOf says which level of the night pause the lane's filter held the group's campaign out by, "" when it did not: the
// level order of the pause (the campaign's own rule, else the sender's, else the workspace's), as the fetch's filter carries it.
func nightRuleOf(filter *domain.NightPauseFetchFilter, campaign domain.CampaignRef, senderDomain string) string {
	if filter.Empty() {
		return ""
	}
	has := func(list []domain.CampaignRef) bool {
		for _, ref := range list {
			if ref == campaign {
				return true
			}
		}
		return false
	}
	switch {
	case has(filter.CampaignsOwn):
		if has(filter.CampaignsPaused) {
			return ruleNightCampaign
		}
	case len(filter.DomainsOwn) == 0:
		if filter.WorkspacePaused {
			return ruleNightWorkspace
		}
	case senderDomain == "":
	case containsString(filter.DomainsOwn, senderDomain):
		if containsString(filter.DomainsPaused, senderDomain) {
			return ruleNightDomain
		}
	case filter.WorkspacePaused:
		return ruleNightWorkspace
	}
	return ""
}

// compareGroups asks the function about each group the minute's read brought and counts where it disagrees with the lane's own
// answer. The groups' counts are the minute's; the lane's answer and the facts are of the same round, so that they are one moment.
func (s *sendShadow) compareGroups(space *shadowSpace, workspaceID string, groups []domain.WaitingGroup, now time.Time) {
	hour := hourOf(now)
	for _, g := range groups {
		// A row with no From address has no sender domain in the queue's column: the fetch cannot see it either, and the lane's
		// own check settles it row by row (entrySenderDomain reads the sender's address).
		if g.SenderDomain == "" {
			s.notCompared(space, hour, "no_sender_domain", g, now)
			continue
		}
		space.mu.Lock()
		rec := space.lanes[g.IntegrationID]
		space.mu.Unlock()
		if rec == nil || rec.facts == nil || now.Sub(rec.at) > groupRecordFreshness {
			s.notCompared(space, hour, "no_fresh_round_of_its_integration", g, now)
			continue
		}
		hits, ok := rec.hitsFor(g)
		if !ok {
			// Its rows wait behind others: the fetch neither left it out nor got as far as it.
			s.notCompared(space, hour, "behind_others", g, now)
			continue
		}
		rec.facts.ask([]askedLane{{integrationID: g.IntegrationID, senderDomain: g.SenderDomain, group: g.Group, unchecked: g.UncheckedFirst}})
		if !rec.facts.covers(g.SenderDomain) {
			s.notCompared(space, hour, "sender_domain_not_in_the_copy", g, now)
			continue
		}
		facts := rec.facts.get()
		q := domain.SendQuestion{Scope: domain.ScopeGroup, Integration: g.IntegrationID, SenderDomain: g.SenderDomain, Group: g.Group,
			SourceType: g.SourceType, SourceID: g.SourceID, UncheckedFirst: g.UncheckedFirst}
		waits := s.decide(facts, q)
		space.askedOnce(hour, domain.SendMomentGroups)

		name, differs := classifyGroup(hits, waits, rec.allOut != "" || rec.partial, limitNotRead(facts, q))
		if !differs {
			continue
		}
		old := "fetched"
		if len(hits) > 0 {
			old = strings.Join(hits, "+")
		}
		space.record(hour, domain.SendMomentGroups, old, newCodeOf(waits), name, g.ExampleEntryID,
			factsJSON(facts, q, waits, map[string]interface{}{"old_rules": hits, "emails_in_group": g.Count}), now)
	}
}

// notCompared counts a group the minute could not compare, and why.
func (s *sendShadow) notCompared(space *shadowSpace, hour time.Time, why string, g domain.WaitingGroup, now time.Time) {
	space.record(hour, domain.SendMomentGroups, why, "-", domain.SendDiffNotCompared, g.ExampleEntryID, nil, now)
}

// alwaysSaid are the codes whose old rule the lane writes down whenever it holds, whatever else holds the group: with none of those
// rules the function has no business naming them. The limits of the integration and the shares are not among them: the fetch
// does not work those out for a group it already leaves out for another reason.
var alwaysSaid = map[domain.SendCode][]string{
	domain.SendCodeDomainHeld:      {ruleDomainHeld},
	domain.SendCodeWarmupNotJudged: {ruleDomainUnjudged},
	domain.SendCodeNightPause:      {ruleNightCampaign, ruleNightDomain, ruleNightWorkspace},
	domain.SendCodeMarketingPaused: {ruleNightCampaign, ruleNightDomain, ruleNightWorkspace},
	domain.SendCodeDomainDaySpent:  {ruleDomainSpent},
	domain.SendCodeDomainRoomFull:  {ruleDomainSpent},
}

// limitNotRead says that a read behind the limits of the question's sender domain failed, by the facts themselves: an answer that only
// says "unknown" may be about something else.
func limitNotRead(facts domain.SendFacts, q domain.SendQuestion) bool {
	if !facts.Domains.OK {
		return true
	}
	known, ok := facts.Domains.Value[q.SenderDomain]
	if !ok || !known.Day.OK || !known.Window.OK || (q.UncheckedFirst && !known.Unchecked.OK) {
		return true
	}
	lane, ok := facts.Lanes[domain.LaneKey{Integration: q.Integration, Domain: q.SenderDomain, Group: q.Group}]
	return q.Scope != domain.ScopeSender && ok && !lane.Share.OK
}

// classifyGroup compares the rules that left the group out with the group's reasons: each rule must have one of its codes in the
// answer, no code may stand there whose rule the lane would have written down and did not (alwaysSaid), and a group the fetch did
// not leave out must have no reason. The sends the fetch cannot know of (a place that is taken, an "others ahead") are not
// compared. partial says the lane did not write down all its rules (it did not run, or stopped at the first).
func classifyGroup(hits []string, waits []domain.Wait, partial, notReadable bool) (string, bool) {
	if len(hits) == 0 {
		if len(waits) == 0 {
			return "", false
		}
		return domain.SendDiffUnexplained, true
	}
	if !partial {
		for _, wait := range waits {
			if rules := alwaysSaid[wait.Code]; rules != nil && !containsAny(hits, rules) {
				return domain.SendDiffUnexplained, true
			}
		}
	}
	unmet := false
	notRead := notReadable && onlyTheLimitsNotRead(hits, waits)
	for _, rule := range hits {
		met := false
		for _, code := range ruleCodes[rule] {
			if answerHas(waits, code) {
				met = true
				break
			}
		}
		if met {
			continue
		}
		unmet = true
		// A failed read explains a missing limit of the sends, and nothing else that is missing.
		notRead = notRead && limitRules[rule]
	}
	switch {
	case !unmet:
		return "", false
	case notRead:
		return domain.SendDiffNotRead, true
	}
	return domain.SendDiffUnexplained, true
}

// onlyTheLimitsNotRead says the answer holds an `unknown` that comes from the reads of the limits and from no other, and no reason beside it
// that the lane's rules (hits) do not name. A reason beside the `unknown` that no rule names is a second disagreement, and the failed read
// would hide it: it is for the lane's own hits to say, whether the answer has the code or not. An `unknown` beside a reason a rule does
// name stays: that rule is met, and the other is the missing limit.
func onlyTheLimitsNotRead(hits []string, waits []domain.Wait) bool {
	if !answerHas(waits, domain.SendCodeUnknown) || !unreadWithin(waits, limitReads...) {
		return false
	}
	for _, wait := range waits {
		if wait.Code == domain.SendCodeUnknown {
			continue
		}
		named := false
		for _, rule := range hits {
			if slices.Contains(ruleCodes[rule], wait.Code) {
				named = true
				break
			}
		}
		if !named {
			return false
		}
	}
	return true
}

func containsAny(list, any []string) bool {
	for _, one := range any {
		if containsString(list, one) {
			return true
		}
	}
	return false
}
