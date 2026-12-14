package service

import (
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// poolReads says which reads the pool pick made for its senders' eligibility, and which of them worked: the pick goes on when one
// fails (it holds no sender back), and the comparison of the send decision counts such an answer under its own name.
type poolReads struct {
	// asked says the pick asked the repository at all (it has one).
	asked bool
	// records and counts are the sender domain records and the day's sends. counts is false when the read of the day's sends failed for the pool;
	// uncounted names the sender domains whose day was asked and could not be read: a sender whose domain has no record was never asked its day,
	// and keeps what is known of it.
	records, counts bool
	uncounted       map[string]struct{}
	// countReadAt is when the count of each sender domain's day was read (see sendCountsFor).
	countReadAt map[string]time.Time
}

// answered says whether the pick could read what it needs to call a sender domain free: it asked the repository, read the
// domain records, and read the day's sends of that domain. A pick that could not has not seen the domain recover.
func (r poolReads) answered(senderDomain string) bool {
	if !r.asked || !r.records {
		return false
	}
	_, uncounted := r.uncounted[senderDomain]
	return !uncounted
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
		name := domain.SenderDomainOfEmail(route.Sender.Email)
		_, uncounted := reads.uncounted[name]
		ask := domain.PoolSenderAsk{Pool: domain.SendPoolFlow, IntegrationID: route.IntegrationID, SenderDomain: name,
			Free: true, Checked: flowPoolChecks, RecordsRead: reads.records, CountsRead: !uncounted}
		if answer, known := eligibility[senderID]; known {
			// The limit the pool judged the day against, which the comparison's names of the day need on both sides.
			ask.Limit, ask.LimitKnown = answer.DailyCap, true
			if !uncounted {
				ask.Counted, ask.CountKnown, ask.CountReadAt = answer.SentToday, true, reads.countReadAt[name]
			}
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
