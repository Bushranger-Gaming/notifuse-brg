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

// PoolFailed counts a panic in a pool's own part of the comparison.
func (s *sendShadow) PoolFailed(workspaceID string) {
	s.failed(workspaceID, domain.SendMomentPool, "pool")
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
	day, counted := poolFacts.oneClockOf(domain.NormalizeSenderDomain(ask.SenderDomain))
	name, differs := classifyPool(ask, facts, q, waits, counted && poolCountOlder(ask, day))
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

// poolCountOlder says the pool's count of the sender domain's day, which it keeps for half a minute, can be why its answer and the
// limit's differ: the two counts stand on two sides of the limit, and they are no further apart than what half a minute brings, in the
// direction they are. A pool count that is LOWER lacks at most the places booked in the last half minute; one that is HIGHER still holds
// at most the sends that have left the 24 hours in the last half minute (dayEdge). The pool's count is up to half a minute older than
// its answer, and the copy the limit is counted from as old as it is when the question comes: back from the question that is the half
// minute and the age of the copy, which is half a minute back from the moment of the copy, where the edges were counted (dayEdgesOf).
// A difference outside its bound is something else, and stays unexplained.
func poolCountOlder(ask domain.PoolSenderAsk, day oneClockCount) bool {
	if !ask.CountKnown || (day.in24h >= day.limit) == (ask.Counted >= day.limit) {
		return false
	}
	if ask.Counted < day.in24h {
		return day.in24h-ask.Counted <= day.booked
	}
	return ask.Counted-day.in24h <= day.left
}

// poolReadFailed says the pool's own failed read is the whole of why the function says the sender waits: a failed read explains only what that
// read would have told. The records not read: an `unknown` of the records, and the day's reason, which the pool never asked. The counts not
// read: an `unknown` of the day. An `unknown` that names another read, or any other reason, is something else.
func poolReadFailed(ask domain.PoolSenderAsk, waits []domain.Wait) bool {
	if ask.RecordsRead && ask.CountsRead {
		return false
	}
	var unread []string
	codes := []domain.SendCode{domain.SendCodeUnknown}
	if !ask.RecordsRead {
		unread = append(unread, domain.UnreadRecords)
	}
	if !ask.CountsRead {
		unread = append(unread, domain.UnreadDay)
	} else {
		codes = append(codes, domain.SendCodeDomainDaySpent)
	}
	return onlyCodes(waits, codes...) && unreadWithin(waits, unread...)
}

// classifyPool says whether the pool's answer and the function's differ, and under which name. otherCount says the pool's
// count of the day is older than the limit's own by no more than half a minute brings (poolCountOlder).
func classifyPool(ask domain.PoolSenderAsk, facts domain.SendFacts, q domain.SendQuestion, waits []domain.Wait, otherCount bool) (string, bool) {
	switch {
	case ask.Free && len(waits) == 0:
		return "", false
	case !ask.Free && answerHas(waits, ask.OldCode):
		return "", false
	case ask.Free && poolReadFailed(ask, waits):
		// The pool went on when its read failed; the function says the sender waits.
		return domain.SendDiffPoolReadFailed, true
	case !ask.Free && ask.OldCode == domain.SendCodeDomainDaySpent:
		// The pool's count and the throttle's place two seconds apart.
		if known, ok := facts.Domains.Value[q.SenderDomain]; facts.Domains.OK && ok && len(waits) == 0 && known.Day.OK && known.Day.Value.FreeInWindow {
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
