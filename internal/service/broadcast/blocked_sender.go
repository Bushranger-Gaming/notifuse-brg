package broadcast

import (
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// warnBlockedSender says that the sender chosen for a send lives only on an integration that
// cannot send marketing email, so the send goes out with the marketing integration's default
// sender. Every recipient of the broadcast hits this, so it is logged once for each workspace,
// broadcast, template and sender rather than once per recipient. It names the sender the warning is about:
// the one the variation chose, or, when it chose none, the template's own.
func warnBlockedSender(log logger.Logger, warned *logger.Once, workspaceID string, broadcast *domain.Broadcast, templateID, overrideSenderID, templateSenderID string) {
	senderID, source := overrideSenderID, "variation"
	if senderID == "" {
		senderID, source = templateSenderID, "template"
	}
	if !warned.First(workspaceID + "/" + broadcast.ID + "/" + templateID + "/" + senderID) {
		return
	}
	log.WithFields(map[string]interface{}{
		"broadcast_id":  broadcast.ID,
		"workspace_id":  workspaceID,
		"template_id":   templateID,
		"sender_id":     senderID,
		"sender_source": source,
	}).Warn("Sender is on an integration that cannot send marketing email, sending with the default sender")
}
