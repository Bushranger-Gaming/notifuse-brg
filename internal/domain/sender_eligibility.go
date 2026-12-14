package domain

import (
	"fmt"
)

// CampaignKind names which kind of campaign a send belongs to: a broadcast or an
// automation flow.
const (
	CampaignKindBroadcast  = "broadcast"
	CampaignKindAutomation = "automation"
)

// CampaignRef names the campaign a send belongs to. It is all the eligibility of a
// sender needs to know about the campaign today; the send's own settings (a flow's
// or a broadcast's COLD/WARM, when it moves into them) are read through it.
type CampaignRef struct {
	Kind string
	ID   string
}

// SenderSendContext is the context of one send that the eligibility of its sender is
// judged in. The judgement of today is only of the sender's own domain — its state, its
// cap, its day's sends — so the fields name things v54 does not read; they are the
// extension points the planned rules hang from, and the send's context is asked for
// now so those rules reshape the answer, not the callers:
//
//   - NewAddress is whether the recipient has never been delivered to by this
//     workspace. The day-1/day-2+ scope of a domain (a domain over its bounce
//     threshold stops taking NEW contacts and keeps only contacts already mailed)
//     and the campaign role cold_capable/warm_only both turn on it: the first
//     email of a contact may be sent by a day-1 domain, a later one may not.
//   - Campaign is which flow or broadcast the send belongs to, so a campaign's
//     COLD/WARM setting (a COLD campaign may contact new addresses; a WARM one
//     refuses them at enqueue) can be read where the sender is judged.
//
// v54 ignores both: every eligible sender may serve every send. But the sender state's
// shape (a scope column beside the state, a role beside the domain) was chosen so
// these arrive as fields of the same record, answered by the same function.
type SenderSendContext struct {
	NewAddress bool
	Campaign   CampaignRef
}

// SenderEligibility is the answer to whether a sender may send now, and how many today.
// RoomToday is how many more sends of the domain's day cap the day holds; a domain with
// no record is uncapped, so its RoomToday is 0 and its cap is said to be none — the
// record's own words, not this answer's, tell which is which.
type SenderEligibility struct {
	Eligible bool
	// Held says the sender is not eligible because its domain is held by its state, not because its day is spent.
	Held bool
	// Reason says, in plain words, why a sender that cannot send cannot: the hold on
	// its domain and who made it, or its day cap spent. Empty when eligible.
	Reason string
	// DailyCap is the domain's effective daily cap; SentToday is the sends its day has
	// already counted, across every integration the domain sends from.
	DailyCap  int
	SentToday int
	RoomToday int
}

// CheckSenderEligibility is the one answer to whether a sender domain may send now, and
// how many today: it is asked by the pool pick before a send is queued
// (service.pickPoolSender) and by the queue worker before the provider is called
// (queue.EmailQueueWorker), and by nothing in between, so that a held domain stops both
// at once and a capped one slows both at once. What it answers from:
//
//   - the record's state: any held_* word holds the domain's senders, whoever held it
//     (a person, the warm-up gate, a blocklist listing) — nothing else about the domain
//     can put a send through while it is on;
//   - the domain's effective daily cap (SenderDomain.EffectiveDailyCap: the warm-up's
//     curve while the warm-up is on, daily_cap when it is off), one number for every integration its senders sit
//     on, counted by the day's sends: sentToday is what the day already holds, which the
//     callers read from the same counting the cap is enforced by (v52's domain bucket of
//     the destination throttle, seeded from message_history after a restart), never a
//     second limiter of their own;
//   - the send's context (SenderSendContext), which today says nothing and tomorrow says
//     which send a domain's scope or role may serve.
//
// A domain with no record (record nil) sends as it always did: eligible, uncapped by
// this answer. A cap of zero is a record that holds the domain's mail by the cap alone
// — "zero stops its mail until the cap is raised" — so it is not eligible, with its day
// spent, rather than by a hold.
func CheckSenderEligibility(record *SenderDomain, sentToday int, ctxt SenderSendContext) SenderEligibility {
	if record == nil {
		return SenderEligibility{Eligible: true}
	}
	// The cap is the record's effective one: the warm-up's today while the warm-up is on
	// (daily_cap is ignored then), daily_cap when it is off. The same number the worker's day
	// bucket is built from, so the answer and the enforcement cannot differ.
	dailyCap := record.EffectiveDailyCap()
	answer := SenderEligibility{DailyCap: dailyCap, SentToday: sentToday}
	if held := record.SenderDomainHeld(); held {
		answer.Held = true
		answer.Reason = fmt.Sprintf("sender domain held (%s): %s", record.State, stateReasonOf(record))
		return answer
	}
	if dailyCap <= 0 {
		answer.Reason = "sender domain's day cap is 0: its mail waits until the cap is raised"
		return answer
	}
	answer.RoomToday = dailyCap - sentToday
	if answer.RoomToday <= 0 {
		answer.Reason = fmt.Sprintf("sender domain's day cap spent: %d sent of %d today", sentToday, dailyCap)
		return answer
	}
	answer.Eligible = true
	return answer
}

// stateReasonOf is the record's hold reason, or "no reason given" when it has none.
func stateReasonOf(record *SenderDomain) string {
	if record.StateReason == nil || *record.StateReason == "" {
		return "no reason given"
	}
	return *record.StateReason
}
