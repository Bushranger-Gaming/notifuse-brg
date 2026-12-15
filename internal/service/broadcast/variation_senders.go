package broadcast

import (
	"github.com/Notifuse/notifuse/internal/domain"
)

// checkVariationSenders resolves the sender of every variation a batch can draw, once, before
// anything is sent or enqueued. Until a winner is chosen the templates the orchestrator loads and
// the draw among them are not narrowed to one variation, so every variation that names a sender no
// integration of the workspace has is a pause waiting to happen. Once a winner is chosen the
// orchestrator loads the winning template alone and every recipient gets it, so only the variation
// that sends it is checked: a sender gone from a losing variation is no reason to stop the winner.
// A variation whose sender is gone from every integration fails every recipient it is drawn for,
// and finding that out on the recipient it first meets would leave the recipients before it sent
// while the orchestrator has not recorded them, so they are sent again when the broadcast resumes.
// A sender another email integration owns is fine — the send is routed there — and so is one only
// an integration too transactional for marketing owns: the send falls back to the default sender,
// as it does on each recipient. A variation with a sender pool is never stopped here: the pool
// replaces its sender override, which is not looked at, and a pool sender that is gone is skipped at
// send. A pool none of whose senders can send pauses the broadcast too, but at the first recipient
// the batch draws it for (senderFor, ErrSenderPoolNoneCanSend), not here: a pool of a variation the
// batch does not draw, such as the loser of a winner phase, is no reason to stop the others, and
// nothing of the batch is queued before the batch ends, so no recipient is sent and then sent again
// on resume. It returns the pause error for the first such variation, or nil.
func checkVariationSenders(broadcast *domain.Broadcast, emailProvider *domain.EmailProvider, integrationID string, senderRouter domain.SenderRouter) error {
	if emailProvider == nil {
		return nil
	}
	for _, variation := range broadcast.TestSettings.Variations {
		if variation.SenderID == "" {
			continue
		}
		if broadcast.WinningTemplate != nil && variation.TemplateID != *broadcast.WinningTemplate {
			continue
		}
		if variation.SenderPool != nil {
			continue
		}
		// Only the override is looked up: a variation without one sends with its template's sender,
		// which is resolved with the template of each recipient's language
		if _, err := senderRouter.ResolveSenderRoute(emailProvider, integrationID, variation.SenderID, ""); err != nil {
			return errVariationSenderMissing(variation.TemplateID, err)
		}
	}
	return nil
}
