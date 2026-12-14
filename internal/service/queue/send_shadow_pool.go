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

	if hooks := s.hooks.Load(); hooks != nil && hooks.poolHolds != nil {
		hooks.poolHolds()
	}
	now := s.w.clock()
	hour := hourOf(now)
	// The sender's own checks read the domain's buckets and nothing of a lane: only a domain the facts do not know yet is added.
	poolFacts := round.forPool()
	if poolFacts == nil {
		return // the round was halted after the question captured it: nothing is copied for it
	}
	poolFacts.ask([]askedLane{{integrationID: ask.IntegrationID, senderDomain: ask.SenderDomain}})
	roundFacts := poolFacts.get()
	facts := roundFacts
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
	shown := poolShown{facts: facts, round: roundFacts, snapshotHas: round.workspace.GetIntegrationByID(ask.IntegrationID) != nil}
	name := domain.NormalizeSenderDomain(ask.SenderDomain)
	if day, counted := poolFacts.oneClockOf(name); counted {
		// The pool and the function judge the day against one limit, or the name that blames the clock or the count's age is not theirs to give.
		shown.sameLimit = ask.LimitKnown && ask.Limit == day.limit
		// The pool's count was read at the moment it says, and not at the question's: when the question is asked is when the count's age is taken. A pool
		// that did not say is taken to have read it half a minute before, the oldest the count can be.
		readAt := ask.CountReadAt
		if readAt.IsZero() {
			readAt = now.Add(-domain.SenderPoolCountsTTL)
		} else if now.Sub(readAt) > poolCountWindow {
			// The copy keeps the sends that left the day only for that long before it, so the count can no longer be placed against it: no name that rests
			// on the count's age is given, and the day is not compared (not_compared, with the reason in the details).
			shown.countTooOld = true
		}
		booked, left := poolFacts.poolEdges(name, readAt)
		shown.older = shown.sameLimit && poolCountOlder(ask, day, booked, left)
	}
	kind, differs := classifyPool(ask, shown, q, waits)
	if !differs {
		return
	}
	details := map[string]interface{}{"pool": ask.Pool, "pool_free": ask.Free, "pool_read_records": ask.RecordsRead, "pool_read_counts": ask.CountsRead}
	if kind == domain.SendDiffNotCompared {
		details["reason"] = poolCountTooOld
		details["count_age_seconds"] = int(now.Sub(ask.CountReadAt).Seconds())
	}
	space.record(hour, domain.SendMomentPool, ask.Pool+":"+oldWord, newCodeOf(waits), kind, "", factsJSON(facts, q, waits, details), now)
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
// direction they are. The pool read its count at most half a minute before its question: a count that is LOWER lacks at most the places of the
// copy dated after (question - 30 s) (booked), and one that is HIGHER still holds at most the sends whose 24 hours ended between (question - 30 s)
// and the moment of the copy (left); edgesAt counts both. A difference outside its bound is something else, and stays unexplained.
func poolCountOlder(ask domain.PoolSenderAsk, day oneClockCount, booked, left int) bool {
	if !ask.CountKnown || (day.in24h >= day.limit) == (ask.Counted >= day.limit) {
		return false
	}
	if ask.Counted < day.in24h {
		return day.in24h-ask.Counted <= booked
	}
	return ask.Counted-day.in24h <= left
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

// poolCountTooOld is the reason a pool's day is not compared: its count was read longer before the comparison than the copy of the buckets can place it.
const poolCountTooOld = "count_too_old"

// poolShown is what the pool's answer is judged against: the facts the function was asked with (without what the pool could not read), the round's
// own facts (what the worker's round read), and whether the pool and the function judged the day against one limit and the pool's older count
// can be why they differ (poolCountOlder, which holds only with one limit).
type poolShown struct {
	facts, round domain.SendFacts
	sameLimit    bool
	older        bool
	// snapshotHas says the workspace the round was made from has the integration of the question.
	snapshotHas bool
	// countTooOld says the pool's count was read more than poolCountWindow before the comparison: it cannot be placed against the copy.
	countTooOld bool
}

// classifyPool says whether the pool's answer and the function's differ, and under which name. pool_read_failed is tried first, narrow as it is,
// then round_read_failed; two_seconds and pool_count_older need the same limit on both sides.
func classifyPool(ask domain.PoolSenderAsk, shown poolShown, q domain.SendQuestion, waits []domain.Wait) (string, bool) {
	facts := shown.facts
	switch {
	case ask.Free && len(waits) == 0:
		return "", false
	case !ask.Free && answerHas(waits, ask.OldCode):
		return "", false
	case ask.Free && poolReadFailed(ask, waits):
		// The pool went on when its read failed; the function says the sender waits.
		return domain.SendDiffPoolReadFailed, true
	case roundReadFailed(waits, shown.round, q):
		// The round's own reads failed (the records, the daily limits), the pool read for itself and went on, and the function can only say it cannot know.
		return domain.SendDiffRoundReadFailed, true
	case integrationNotInRound(waits, shown.round, q, shown.snapshotHas):
		// The integration was added after the round read the workspace: no read failed, the round simply has no fact of it.
		return domain.SendDiffIntegrationNotInRound, true
	case shown.countTooOld && ((!ask.Free && ask.OldCode == domain.SendCodeDomainDaySpent && len(waits) == 0) || (ask.Free && onlyCode(waits, domain.SendCodeDomainDaySpent))):
		// The difference is the day's, and the count it rests on is older than the copy can place: it is not compared, whichever name it would have had.
		return domain.SendDiffNotCompared, true
	case !ask.Free && ask.OldCode == domain.SendCodeDomainDaySpent:
		// The pool's count and the throttle's place two seconds apart.
		if known, ok := facts.Domains.Value[q.SenderDomain]; shown.sameLimit && facts.Domains.OK && ok && len(waits) == 0 && known.Day.OK && known.Day.Value.FreeInWindow {
			return domain.SendDiffTwoSeconds, true
		}
		// Not free by its own count, and nothing else against it: only an older count explains that.
		if shown.older && len(waits) == 0 {
			return domain.SendDiffPoolCountOlder, true
		}
	case ask.Free && shown.older && onlyCode(waits, domain.SendCodeDomainDaySpent):
		return domain.SendDiffPoolCountOlder, true
	}
	return domain.SendDiffUnexplained, true
}

// roundReadFailed says the answer is made of `unknown` reasons and of nothing else, that EVERY one of them carries a detail naming the reads it could not
// make, and that each read named is one the round's own facts show as failed. One reason without such a detail, or one that names a read that did not fail
// in the round, makes the whole answer something else: an `unknown` that does not say where it comes from may come from anywhere.
func roundReadFailed(waits []domain.Wait, round domain.SendFacts, q domain.SendQuestion) bool {
	if len(waits) == 0 {
		return false
	}
	for _, wait := range waits {
		names, ok := domain.UnreadOfWait(wait)
		if !ok {
			return false
		}
		for _, name := range names {
			if !failedInRound(name, round, q) {
				return false
			}
		}
	}
	return true
}

// failedInRound says whether the round's facts show the read of that name as failed, for the question's sender. The integration is no read that can fail:
// one that is missing from the round's facts was never in the round's snapshot of the workspace (integrationNotInRound).
func failedInRound(name string, round domain.SendFacts, q domain.SendQuestion) bool {
	var known domain.DomainFacts
	var found bool
	if round.Domains.OK {
		known, found = round.Domains.Value[q.SenderDomain]
	}
	switch name {
	case domain.UnreadRecords:
		return !round.Records.OK
	case domain.UnreadDomainLimits:
		return !round.Domains.OK
	case domain.UnreadDay:
		return found && !known.Day.OK
	case domain.UnreadQuarterHour:
		return found && !known.Window.OK
	case domain.UnreadNightPause:
		return !round.Night.OK
	}
	return false
}

// integrationNotInRound says the whole answer is the `unknown` of the integration alone, and that the integration is not in the round's facts nor in the
// snapshot of the workspace the round was made from: it was added after the round read the workspace, so nothing could be known of it and no read failed.
// An integration that the snapshot has and the facts lack, or an `unknown` of any other read beside it, is not this, and stays unexplained.
func integrationNotInRound(waits []domain.Wait, round domain.SendFacts, q domain.SendQuestion, snapshotHas bool) bool {
	if snapshotHas || len(waits) == 0 {
		return false
	}
	if _, inFacts := round.Integrations[q.Integration]; inFacts {
		return false
	}
	for _, wait := range waits {
		names, ok := domain.UnreadOfWait(wait)
		if !ok || len(names) != 1 || names[0] != domain.UnreadIntegration {
			return false
		}
	}
	return true
}
