package queue

import (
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
			continue
		}
		space.mu.Lock()
		rec := space.lanes[g.IntegrationID]
		space.mu.Unlock()
		if rec == nil || rec.facts == nil || now.Sub(rec.at) > groupRecordFreshness {
			continue
		}
		hits, ok := rec.hitsFor(g)
		if !ok {
			continue
		}
		rec.facts.ask([]askedLane{{integrationID: g.IntegrationID, senderDomain: g.SenderDomain, group: g.Group, unchecked: g.UncheckedFirst}})
		facts := rec.facts.get()
		q := domain.SendQuestion{Scope: domain.ScopeGroup, Integration: g.IntegrationID, SenderDomain: g.SenderDomain, Group: g.Group,
			SourceType: g.SourceType, SourceID: g.SourceID, UncheckedFirst: g.UncheckedFirst}
		waits := s.decide(facts, q)
		space.askedOnce(hour, domain.SendMomentGroups)

		name, differs := classifyGroup(hits, waits)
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

// classifyGroup compares the rules that left the group out with the group's reasons: each rule must have one of its codes in the
// answer, and a group the fetch did not leave out must have no reason. The sends the fetch cannot know of (a place that is
// taken, an "others ahead") are not compared.
func classifyGroup(hits []string, waits []domain.Wait) (string, bool) {
	if len(hits) == 0 {
		if len(waits) == 0 {
			return "", false
		}
		return domain.SendDiffUnexplained, true
	}
	unmet := false
	notRead := false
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
		if limitRules[rule] && answerHas(waits, domain.SendCodeUnknown) {
			notRead = true
		}
	}
	switch {
	case !unmet:
		return "", false
	case notRead:
		return domain.SendDiffNotRead, true
	}
	return domain.SendDiffUnexplained, true
}
