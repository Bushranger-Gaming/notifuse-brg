package broadcast

import (
	"github.com/Notifuse/notifuse/internal/domain"
)

// broadcastPoolChecks are the checks of a sender the broadcast's pool makes: its integration switched off and its domain held. It
// never looks at the day: the throttle does when the row is fetched.
var broadcastPoolChecks = []domain.SendCode{domain.SendCodeIntegrationOff, domain.SendCodeDomainHeld}

// poolShadow tells the comparison of the send decision what the pool found for each sender: free, or off, or held. It reads nothing,
// changes nothing and returns nothing; with no comparison wired, or the workspace's rule off, it asks whether it is on and no more.
// A read of the sender domains that failed leaves held nil, and the pool goes on as if nothing were held: the comparison is told.
func (s *queueMessageSender) poolShadow(workspaceID string, pool *domain.SenderPool, router domain.SenderRouter, provider *domain.EmailProvider, integrationID string, held map[string]struct{}) {
	shadow := s.sendDecisionShadow
	if shadow == nil || s.senderDomainRepo == nil || !shadow.Enabled(workspaceID) {
		return
	}
	defer func() {
		if recover() != nil {
			shadow.PoolFailed(workspaceID) // the pick goes on as if nobody had asked
		}
	}()
	readFailed := held == nil
	for _, entry := range pool.Senders {
		route, err := router.ResolveSenderRoute(provider, integrationID, entry.SenderID, "")
		if err != nil || route.Blocked || route.Sender == nil {
			continue
		}
		name := domain.SenderDomainOfEmail(route.Sender.Email)
		ask := domain.PoolSenderAsk{Pool: domain.SendPoolBroadcast, IntegrationID: route.IntegrationID, SenderDomain: name, Free: true,
			Checked: broadcastPoolChecks, RecordsRead: !readFailed, CountsRead: true}
		if !route.SendingEnabled {
			ask.Free, ask.OldCode = false, domain.SendCodeIntegrationOff
		} else if _, isHeld := held[name]; isHeld {
			ask.Free, ask.OldCode = false, domain.SendCodeDomainHeld
		}
		shadow.PoolSenderAsked(workspaceID, ask)
	}
}
