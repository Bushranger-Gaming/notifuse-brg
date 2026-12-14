package service

import (
	"github.com/Notifuse/notifuse/internal/domain"
)

// poolReads says which reads the pool pick made for its senders' eligibility, and which of them worked: the pick goes on when one
// fails (it holds no sender back), and the comparison of the send decision counts such an answer under its own name.
type poolReads struct {
	// asked says the pick asked the repository at all (it has one).
	asked bool
	// records and counts are the sender domain records and the day's sends.
	records, counts bool
}

// flowPoolChecks are the checks of a sender the flow's pool makes: its integration switched off, its domain held, its day spent.
var flowPoolChecks = []domain.SendCode{domain.SendCodeIntegrationOff, domain.SendCodeDomainHeld, domain.SendCodeDomainDaySpent}

// poolShadow tells the comparison of the send decision what the pick found for each sender of the pool: free or not, and the check that
// held it. It reads nothing, changes nothing and returns nothing: with no comparison wired, or the workspace's rule off, it does
// no more than ask whether it is on.
func (e *EmailNodeExecutor) poolShadow(workspaceID string, emailProvider *domain.EmailProvider, integrationID string, router domain.SenderRouter,
	pool *domain.SenderPool, eligibility map[string]domain.SenderEligibility, reads poolReads) {
	shadow := e.sendDecisionShadow
	if shadow == nil || !reads.asked || !shadow.Enabled(workspaceID) {
		return
	}
	defer func() {
		if recover() != nil {
			shadow.PoolFailed(workspaceID) // the pick goes on as if nobody had asked
		}
	}()
	for i := range pool.Senders {
		senderID := pool.Senders[i].SenderID
		route, err := router.ResolveSenderRoute(emailProvider, integrationID, senderID, "")
		if err != nil || route.Blocked || route.Sender == nil {
			continue
		}
		ask := domain.PoolSenderAsk{Pool: domain.SendPoolFlow, IntegrationID: route.IntegrationID, SenderDomain: domain.SenderDomainOfEmail(route.Sender.Email),
			Free: true, Checked: flowPoolChecks, RecordsRead: reads.records, CountsRead: reads.counts}
		if answer, known := eligibility[senderID]; known && reads.counts {
			ask.Counted, ask.CountKnown = answer.SentToday, true
		}
		if !route.SendingEnabled {
			ask.Free, ask.OldCode = false, domain.SendCodeIntegrationOff
		} else if answer, known := eligibility[senderID]; known && !answer.Eligible {
			ask.Free, ask.OldCode = false, domain.SendCodeDomainDaySpent
			if answer.Held {
				ask.OldCode = domain.SendCodeDomainHeld
			}
		}
		shadow.PoolSenderAsked(workspaceID, ask)
	}
}
