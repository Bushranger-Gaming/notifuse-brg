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

// RoundDecisions makes the answers of a round for every waiting email, in the order given (the queue's):
// the new function's, and the old functions' by the facts of the same moment (the sender eligibility, the night
// pause, the throttle's RefusedByFor, the breaker and the switch of the integration), as kinds of reason.
func (w *EmailQueueWorker) RoundDecisions(workspace *domain.Workspace, waiting []*domain.EmailQueueEntry) []RoundAnswer {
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
	return answers
}
