package queue

import (
	"slices"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// The questions of the send's own path, moments 1 and 2. Everything here is a pure calculation on facts the round already made,
// in a recover: a panic is counted and the email goes as it would have. Nothing reads the database.

// sendOf finds the comparison's handle on an email being sent, nil when the lane is not being compared.
func (s *sendShadow) sendOf(entry *domain.EmailQueueEntry) *shadowSend {
	if loaded, ok := s.sends.Load(entry.ID); ok {
		return loaded.(*shadowSend)
	}
	return nil
}

// leaving is the first moment: the email is about to leave, right before the throttle's last step and the provider call, so the
// old answer is "it goes" and the function must say the same.
//
// Whose buckets: the email that leaves holds a place in the buckets itself (the lane took it with ReserveFor), and a limit of
// one place would read as full to the very email that holds it. The facts of the lane are a copy made before the lane took
// any place of the round (laneShadow.pass), so the email is asked as it was before it took its place: that is the
// copy, and not a copy with its place given back. The test of the limit of 1 asks both ways.
func (s *sendShadow) leaving(entry *domain.EmailQueueEntry) {
	defer s.recoverIn("", domain.SendMomentShadow, "handle")
	send := s.sendOf(entry)
	if send == nil {
		return
	}
	lane := send.lane
	workspaceID := lane.r.workspace.ID
	defer s.timed()()
	defer s.recoverIn(workspaceID, domain.SendMomentLeaves, "leaving")

	now := s.w.clock()
	q := shadowQuestion(lane.integration, entry)
	if !lane.facts.covers(q.SenderDomain) {
		s.notInTheCopy(lane.r.space, domain.SendMomentLeaves, entry, now)
		return
	}
	facts := lane.facts.get()
	if hooks := s.hooks.Load(); hooks != nil && hooks.askAfterPlace {
		// The wrong way, for the test that shows the right way is right: the copy is made after the email took its place.
		facts = newShadowFacts(s.w, lane.r.workspace, lane.r.reads, []askedLane{askedOf(lane.integration, entry)}).get()
	}
	waits := s.decide(facts, q)
	hour := hourOf(now)
	lane.r.space.askedOnce(hour, domain.SendMomentLeaves)
	if len(waits) == 0 {
		return
	}
	name := domain.SendDiffUnexplained
	// The one test email after a pause for provider errors: the breaker's answer is "held" while a probe is out, and the lane
	// sends the probe. Only the last look and the lane know it.
	if send.probe && onlyCode(waits, domain.SendCodeProviderErrors) {
		name = domain.SendDiffLastLookOnly
	}
	lane.r.space.record(hour, domain.SendMomentLeaves, "sent", joinCodes(waits), name, entry.ID, factsJSON(facts, q, waits, nil), now)
}

// notInTheCopy counts an email the comparison could not ask about: it leaves from a sender domain the lane's copy of the buckets does not hold (a
// domain none of the lane's senders is on, that nothing of its fetch named, and that its first rows did not come from), whose day would read as one
// with nothing in it. It is no difference, and it is said.
func (s *sendShadow) notInTheCopy(space *shadowSpace, moment int, entry *domain.EmailQueueEntry, now time.Time) {
	space.record(hourOf(now), moment, "sender_domain_not_in_the_copy", "-", domain.SendDiffNotCompared, entry.ID, nil, now)
}

// sentOK counts an email the provider took, in the hour it was sent: the number a silent hour is told by. It does not go
// through the comparison's handle on the email (sendOf): a comparison that has lost its handles asks nothing, and emails
// counted the same way would be zero with it, which looks like a quiet hour.
func (s *sendShadow) sentOK(workspaceID string) {
	space := s.spaceOf(workspaceID)
	if space == nil {
		return
	}
	defer s.timed()()
	defer s.recoverIn(workspaceID, domain.SendMomentLeaves, "sent")
	space.mu.Lock()
	if !space.notRun {
		space.sent[hourOf(s.w.clock())]++
	}
	space.mu.Unlock()
}

// putBack is the second moment: a claim is given back with a reason in words, which the table turns into a code of the function,
// and the answer for the same email must hold it. What only the last look knows is counted under its own name, and a reason that
// no row of the table knows is unexplained, with its words.
func (s *sendShadow) putBack(entry *domain.EmailQueueEntry, reason string) {
	defer s.recoverIn("", domain.SendMomentShadow, "handle")
	send := s.sendOf(entry)
	if send == nil {
		return
	}
	lane := send.lane
	defer s.timed()()
	defer s.recoverIn(lane.r.workspace.ID, domain.SendMomentPutBack, "put back")

	kind, known := putBackKindOf(reason)
	now := s.w.clock()
	hour := hourOf(now)
	facts := lane.facts.get()
	q := shadowQuestion(lane.integration, entry)
	switch {
	case known && kind.skip:
		return
	case !known:
		lane.r.space.askedOnce(hour, domain.SendMomentPutBack)
		lane.r.space.record(hour, domain.SendMomentPutBack, "reason not in the table", "-", domain.SendDiffUnexplained, entry.ID,
			factsJSON(facts, q, nil, map[string]interface{}{"reason_words": scrubbed(reason)}), now)
		return
	case kind.lastLook != "":
		s.lastLookOf(send, entry, kind.lastLook)
		return
	}

	if !lane.facts.covers(q.SenderDomain) {
		s.notInTheCopy(lane.r.space, domain.SendMomentPutBack, entry, now)
		return
	}
	waits := s.decide(facts, q)
	lane.r.space.askedOnce(hour, domain.SendMomentPutBack)
	name, differs := s.classifyPutBack(lane, facts, q, kind.code, now, waits, send.probe)
	if !differs {
		return
	}
	lane.r.space.record(hour, domain.SendMomentPutBack, string(kind.code), newCodeOf(waits), name, entry.ID, factsJSON(facts, q, waits, nil), now)
}

// lastLook counts what only the last look knows, for an email that is not put back with a reason of the table: the mark of the
// unchecked share that was turned off because a check or a delivery came in since. The email then goes on.
func (s *sendShadow) lastLook(entry *domain.EmailQueueEntry, kind string) {
	defer s.recoverIn("", domain.SendMomentShadow, "handle")
	send := s.sendOf(entry)
	if send == nil {
		return
	}
	defer s.recoverIn(send.lane.r.workspace.ID, domain.SendMomentPutBack, "last look")
	s.lastLookOf(send, entry, kind)
}

func (s *sendShadow) lastLookOf(send *shadowSend, entry *domain.EmailQueueEntry, kind string) {
	lane := send.lane
	now := s.w.clock()
	hour := hourOf(now)
	facts := lane.facts.get()
	q := shadowQuestion(lane.integration, entry)
	if !lane.facts.covers(q.SenderDomain) {
		s.notInTheCopy(lane.r.space, domain.SendMomentPutBack, entry, now)
		return
	}
	waits := s.decide(facts, q)
	lane.r.space.askedOnce(hour, domain.SendMomentPutBack)
	// The lane took this email to send it, so the function must say "may go" like for one that leaves: what only the last look knows
	// is the difference, and a reason of the function's own is a fault that this name must not cover.
	name := domain.SendDiffLastLookOnly
	if len(waits) > 0 && !(send.probe && onlyCode(waits, domain.SendCodeProviderErrors)) {
		name = domain.SendDiffUnexplained
	}
	lane.r.space.record(hour, domain.SendMomentPutBack, "last_look:"+kind, newCodeOf(waits), name, entry.ID, factsJSON(facts, q, waits, nil), now)
}

// classifyPutBack says whether the function's answer disagrees with the old reason, and under which name. The known differences are
// decided from the facts: the same facts asked at the moment of the last look, the window the round looks ahead by, a read that
// failed. A name is given only when nothing else is in the answer: the one reason it is about, and what the name itself says can stand
// beside it. Whatever is left is unexplained. probe says the email is the one test email after a pause for provider errors, which the
// breaker's answer holds on purpose.
func (s *sendShadow) classifyPutBack(lane *laneShadow, facts domain.SendFacts, q domain.SendQuestion, old domain.SendCode, lookedAt time.Time, waits []domain.Wait, probe bool) (string, bool) {
	if answerHas(waits, old) {
		return "", false
	}
	// A limit of 0 that is really a failed read of the sends already made: the old reasons say the day is spent, the function says
	// it cannot know, and every reason it gives is that. An `unknown` of another read (the records, the pause) is another fact.
	if old == domain.SendCodeDomainDaySpent && onlyCodes(waits, domain.SendCodeUnknown) && unreadWithin(waits, limitReads...) && limitNotRead(facts, q) {
		return domain.SendDiffNotRead, true
	}
	switch old {
	case domain.SendCodeNightPause, domain.SendCodeMarketingPaused, domain.SendCodeWarmupNotJudged:
		// A pause or a new day that began between the round's reads and the last look: the round's answer is empty (the one test email's
		// breaker apart), and the same facts, asked with the clock of the last look, give the old reason and no reason but the ones a clock
		// brings beside it.
		if clockOnlyBefore(waits, probe) {
			clock := []domain.SendCode{old, domain.SendCodeNightPause, domain.SendCodeMarketingPaused, domain.SendCodeWarmupNotJudged}
			if probe {
				clock = append(clock, domain.SendCodeProviderErrors)
			}
			if onlyCodes(s.decide(lane.facts.at(lookedAt), q), clock...) {
				return domain.SendDiffBeganMeanwhile, true
			}
		}
	case domain.SendCodeDomainDaySpent:
		// The round looks two seconds ahead for a place and the last look does not: the limit has no place now and has one inside
		// the window, and nothing else is in the way.
		if known, ok := facts.Domains.Value[q.SenderDomain]; facts.Domains.OK && ok && len(waits) == 0 && known.Day.OK && known.Day.Value.FreeInWindow {
			return domain.SendDiffTwoSeconds, true
		}
	}
	return domain.SendDiffUnexplained, true
}

// clockOnlyBefore says the answer at the moment of the round has nothing in it: no reason at all, or for the one test email after a pause
// for provider errors that reason alone, as lastLookOf lets it.
func clockOnlyBefore(waits []domain.Wait, probe bool) bool {
	return len(waits) == 0 || probe && onlyCode(waits, domain.SendCodeProviderErrors)
}

// shadowQuestion is the question about one email of a lane, asked of the facts of the round. The email's due time is left out:
// the fetch decided it was due, by the database's clock, which the worker's cannot be compared with.
func shadowQuestion(integration *domain.Integration, entry *domain.EmailQueueEntry) domain.SendQuestion {
	q := sendQuestionOf(integration, entry, 0)
	q.DueAt = time.Time{}
	return q
}

func askedOf(integration *domain.Integration, entry *domain.EmailQueueEntry) askedLane {
	return askedLane{integrationID: integration.ID, senderDomain: entrySenderDomain(&integration.EmailProvider, entry),
		group: domain.DestinationGroupOf(entry.ContactEmail), unchecked: entry.UncheckedFirst}
}

func onlyCode(waits []domain.Wait, code domain.SendCode) bool { return onlyCodes(waits, code) }

// onlyCodes says the answer has the first code, and no code but these.
func onlyCodes(waits []domain.Wait, codes ...domain.SendCode) bool {
	for _, wait := range waits {
		if !slices.Contains(codes, wait.Code) {
			return false
		}
	}
	return answerHas(waits, codes[0])
}

// joinCodes is an answer as one word: its codes in order, joined by "+".
func joinCodes(waits []domain.Wait) string {
	codes := answerCodes(waits)
	words := make([]string, len(codes))
	for i, code := range codes {
		words[i] = string(code)
	}
	return strings.Join(words, "+")
}

// newCodeOf is the function's answer as the table keeps it: "may_go" for no reason.
func newCodeOf(waits []domain.Wait) string {
	if len(waits) == 0 {
		return "may_go"
	}
	return joinCodes(waits)
}

// scrubbed is the beginning of a reason's words, up to the first sign that is no plain word: a database's own error can carry an
// address or a name after it, and the table keeps neither.
func scrubbed(reason string) string {
	const limit = 100
	for i, r := range reason {
		plain := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == ' ' || r == ',' || r == '\'' || r == '-'
		if (!plain && !(r == ':' && strings.HasPrefix(reason, "claim released") && i == len("claim released"))) || i >= limit {
			return strings.TrimSpace(reason[:i])
		}
	}
	return reason
}
