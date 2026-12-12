package queue

import (
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
)

// The integration's on/off switch, through the round that sends the mail: a switched-off
// integration gets no lane — nothing of it is fetched, claimed, failed or counted as an
// attempt — and its rows wait in the queue as they are, still due.

// switchWorkspace is a workspace of two email integrations: "intg-1", which is on, and
// "intg-2", whose switch the test sets to enabled.
func switchWorkspace(enabled bool) *domain.Workspace {
	workspace := &domain.Workspace{ID: "ws-1", Integrations: []domain.Integration{
		emailIntegration("intg-1", domain.EmailProviderKindSMTP, 6000),
		emailIntegration("intg-2", domain.EmailProviderKindSMTP, 6000),
	}}
	workspace.Integrations[1].Enabled = &enabled
	return workspace
}

func TestEmailQueueWorker_IntegrationSwitchedOff(t *testing.T) {
	t.Run("a switched-off integration gets no lane: nothing fetched, claimed or sent, its rows wait", func(t *testing.T) {
		rows := append(mailRows("intg-1", "on-1@example.net", "on-2@example.net"),
			mailRows("intg-2", "off-1@example.net", "off-2@example.net")...)
		l := newThrottleLane(t, batchOf(10), 0, rows...)

		l.round(t, switchWorkspace(false))

		assert.Equal(t, []string{"on-1@example.net", "on-2@example.net"}, l.sent(),
			"only the integration that is on sent")
		_, fetched := l.queue.fetches["intg-2"]
		assert.False(t, fetched, "the switched-off integration's lane never fetched at all")
		for _, row := range l.queue.rows {
			if row.IntegrationID != "intg-2" {
				continue
			}
			assert.Equal(t, domain.EmailQueueStatusPending, row.Status, row.ContactEmail)
			assert.Equal(t, 0, row.Attempts, "%s was never claimed, so no attempt of it spent", row.ContactEmail)
			assert.Nil(t, row.NextRetryAt, "%s is due, as it always was", row.ContactEmail)
		}
		offIDs := map[string]bool{"intg-2-row-off-1@example.net": true, "intg-2-row-off-2@example.net": true}
		for _, message := range l.historyMessages() {
			assert.False(t, offIDs[message.ID], "%s: a row that waits has no history row, it was neither sent nor failed", message.ID)
		}
	})

	t.Run("switched back on, the waiting rows go", func(t *testing.T) {
		rows := mailRows("intg-2", "off-1@example.net")
		l := newThrottleLane(t, batchOf(10), 0, rows...)

		l.round(t, switchWorkspace(true))

		assert.Equal(t, []string{"off-1@example.net"}, l.sent())
	})
}
