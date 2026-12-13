package queue

import (
	"github.com/Notifuse/notifuse/internal/domain"
)

// What the simulated weeks (send_decision_weeks_pg_test.go, which needs the real repositories and so is
// outside the package) may ask of a worker: before a round, what DecideSend says of every waiting email with
// the facts of that round, and what the functions of today say of it at the same moment.

// RoundAnswer is one waiting email's answers.
type RoundAnswer struct {
	ID    string
	New   []domain.Wait
	NewOf map[string]bool // the new answer as kinds of reason (see newKinds)
	OldOf map[string]bool // the old functions' answer as kinds of reason (see oldKinds)
	// Edge says the sender eligibility said "day spent" while the throttle had a place due inside the round's window.
	Edge bool
}

// SenderAnswer is what the function and the old functions say of a sender domain on an integration, the
// question the pool asks: its integration switched off, its domain held, its day spent.
type SenderAnswer struct {
	Integration, Domain string
	NewOf, OldOf        map[string]bool
	// Edge: the sender eligibility says "day spent" and the throttle has a place due inside the round's window.
	Edge bool
}

// RoundDecisions makes the answers of a round for every waiting email, in the order given (the queue's):
// the new function's, and the old functions' by the facts of the same moment (the sender eligibility, the night
// pause, the throttle's RefusedByFor, the breaker and the switch of the integration), as kinds of reason.
func (w *EmailQueueWorker) RoundDecisions(workspace *domain.Workspace, waiting []*domain.EmailQueueEntry) ([]RoundAnswer, []SenderAnswer) {
	round := w.decideRound(workspace, waiting)
	integrations := map[string]*domain.Integration{}
	for _, integration := range workspace.GetIntegrationsByType(domain.IntegrationTypeEmail) {
		integrations[integration.ID] = integration
	}
	answers := make([]RoundAnswer, len(waiting))
	for i, entry := range waiting {
		integration := integrations[entry.IntegrationID]
		if integration == nil {
			continue
		}
		q := sendQuestionOf(integration, entry, 0)
		waits := round.waits[i]
		old, edge := oldKinds(integration, w, round.reads, round.policies[entry.IntegrationID], q.SenderDomain, q.Group, q.UncheckedFirst,
			domain.CampaignRef{Kind: domain.CampaignKindOfSource(q.SourceType), ID: q.SourceID})
		if entry.NextRetryAt != nil && entry.NextRetryAt.After(w.clock()) {
			old[kindNotDue] = true
		}
		answers[i] = RoundAnswer{ID: entry.ID, New: waits, NewOf: newKinds(waits), OldOf: old, Edge: edge}
	}

	// The pool's question, for every sender domain of every integration: the sender scope.
	var senders []SenderAnswer
	if round.reads.recordsOK && round.reads.capsOK {
		for id, integration := range integrations {
			names := laneSenderDomains(integration, round.reads.caps)
			for _, name := range names {
				waits := domain.DecideSend(round.facts, domain.SendQuestion{Scope: domain.ScopeSender, Integration: id, SenderDomain: name})
				old := map[string]bool{}
				if !integration.SendingEnabled() {
					old[kindOff] = true
				}
				edge := false
				if record, ok := round.reads.records[name]; ok {
					answer := domain.CheckSenderEligibility(&record, w.destThrottle.DomainSentToday(workspace.ID, name), domain.SenderSendContext{})
					switch {
					case record.SenderDomainHeld():
						old[kindHeld] = true
					case !answer.Eligible:
						old[kindDay] = true
						// The throttle's own answer, a place due inside the round's window.
						if _, domainFull, _, _ := w.destThrottle.RefusedByFor(workspace.ID+"/"+id, workspace.ID, round.policies[id], domain.DestinationGroupOther, name, false, w.clock().Add(w.config.RoundWindow)); !domainFull {
							delete(old, kindDay)
							edge = true
						}
					}
				}
				senders = append(senders, SenderAnswer{Integration: id, Domain: name, NewOf: newKinds(waits), OldOf: old, Edge: edge})
			}
		}
	}
	return answers, senders
}
