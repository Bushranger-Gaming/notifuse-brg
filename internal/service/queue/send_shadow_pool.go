package queue

import (
	"github.com/Notifuse/notifuse/internal/domain"
)

// The fourth moment: a flow or a broadcast picks a sender, and says which senders it found free and which not. The pools are given
// this object through a small interface (domain.SendDecisionPoolShadow) and call Enabled before anything else; with the rule
// off they call nothing more. The question is the sender's own checks (scope sender: its integration switched off, its domain held,
// its day spent), asked of the facts of the worker's latest round, and only the checks the pool itself makes are compared: the
// broadcast's pool does not look at the day, and the function is not held to what the old pool never asked.

// Enabled says whether the comparison of the workspace is on and has a round to ask: a workspace the worker has not run a round for
// since its rule was switched on has no facts.
func (s *sendShadow) Enabled(workspaceID string) bool {
	space := s.spaceOf(workspaceID)
	if space == nil {
		return false
	}
	space.mu.Lock()
	defer space.mu.Unlock()
	return space.round != nil
}

// PoolSenderAsked is one sender a pool asked about.
func (s *sendShadow) PoolSenderAsked(workspaceID string, ask domain.PoolSenderAsk) {
	space := s.spaceOf(workspaceID)
	if space == nil {
		return
	}
	defer s.recoverIn(workspaceID, domain.SendMomentPool, "pool")
	space.mu.Lock()
	round := space.round
	space.mu.Unlock()
	if round == nil {
		return
	}

	now := s.w.clock()
	hour := hourOf(now)
	// The sender's own checks read the domain's buckets and nothing of a lane: only a domain the facts do not know yet is added.
	poolFacts := round.forPool()
	poolFacts.ask([]askedLane{{integrationID: ask.IntegrationID, senderDomain: ask.SenderDomain}})
	facts := poolFacts.get()
	// What the pool could not read is a fact the function does not have either: it is asked as the pool was, without it.
	if !ask.RecordsRead {
		facts.Records = domain.Read[domain.SenderRecordsFacts]{}
	}
	if !ask.CountsRead && facts.Domains.OK {
		domains := make(map[string]domain.DomainFacts, len(facts.Domains.Value))
		for name, known := range facts.Domains.Value {
			domains[name] = known
		}
		known := domains[ask.SenderDomain]
		known.Day = domain.Read[domain.Block]{}
		domains[ask.SenderDomain] = known
		facts.Domains = domain.Got(domains)
	}
	q := domain.SendQuestion{Scope: domain.ScopeSender, Integration: ask.IntegrationID, SenderDomain: ask.SenderDomain}
	waits := poolChecked(s.decide(facts, q), ask.Checked)
	space.askedOnce(hour, domain.SendMomentPool)

	oldWord := "free"
	if !ask.Free {
		oldWord = string(ask.OldCode)
	}
	spent, counted := poolFacts.sentInDay(ask.SenderDomain)
	name, differs := classifyPool(ask, facts, q, waits, counted && ask.CountKnown && spent != ask.Counted)
	if !differs {
		return
	}
	space.record(hour, domain.SendMomentPool, ask.Pool+":"+oldWord, newCodeOf(waits), name, "",
		factsJSON(facts, q, waits, map[string]interface{}{"pool": ask.Pool, "pool_free": ask.Free, "pool_read_records": ask.RecordsRead, "pool_read_counts": ask.CountsRead}), now)
}

// poolChecked keeps of an answer what the pool asks: its checks, and `unknown`, which a fact the pool could not read gives.
func poolChecked(waits []domain.Wait, checked []domain.SendCode) []domain.Wait {
	kept := make([]domain.Wait, 0, len(waits))
	for _, wait := range waits {
		if wait.Code == domain.SendCodeUnknown {
			kept = append(kept, wait)
			continue
		}
		for _, code := range checked {
			if wait.Code == code {
				kept = append(kept, wait)
				break
			}
		}
	}
	return kept
}

// classifyPool says whether the pool's answer and the function's differ, and under which name. otherCount says the pool answered from
// another count of the day than the limit's: it keeps its count for half a minute.
func classifyPool(ask domain.PoolSenderAsk, facts domain.SendFacts, q domain.SendQuestion, waits []domain.Wait, otherCount bool) (string, bool) {
	switch {
	case ask.Free && len(waits) == 0:
		return "", false
	case !ask.Free && answerHas(waits, ask.OldCode):
		return "", false
	case ask.Free && answerHas(waits, domain.SendCodeUnknown) && (!ask.RecordsRead || !ask.CountsRead):
		// The pool went on when its read failed; the function says the sender waits.
		return domain.SendDiffPoolReadFailed, true
	case !ask.Free && ask.OldCode == domain.SendCodeDomainDaySpent:
		// The pool's count and the throttle's place two seconds apart.
		if known, ok := facts.Domains.Value[q.SenderDomain]; facts.Domains.OK && ok && known.Day.OK && known.Day.Value.FreeInWindow {
			return domain.SendDiffTwoSeconds, true
		}
		// Not free by its own count, and nothing else against it: only an older count explains that.
		if otherCount && len(waits) == 0 {
			return domain.SendDiffPoolCountOlder, true
		}
	case ask.Free && otherCount && onlyCode(waits, domain.SendCodeDomainDaySpent):
		return domain.SendDiffPoolCountOlder, true
	}
	return domain.SendDiffUnexplained, true
}
