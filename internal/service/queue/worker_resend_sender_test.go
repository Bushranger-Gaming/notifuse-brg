package queue

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// A message sent again is marked in history with the sender of THIS attempt, the From (and the other
// channel options) of the queue row it is sent from, which an operator's requeue or a move to the
// integration that owns the From can have made another than the failed attempt's. The mark carries
// exactly what the write of the send records: one home for what a send writes.
func TestEmailQueueWorker_ResendMarksTheHistoryWithTheSenderOfThisAttempt(t *testing.T) {
	t.Run("the mark carries what the write of the send records", func(t *testing.T) {
		rows := sesRows(1)
		rows[0].Payload.FromAddress = "hello@example.com" // a sender of the integration, not the default one
		rows[0].Payload.FromName = "Hello Beta"
		rows[0].Payload.EmailOptions.ReplyTo = "reply@example.com"
		id := rows[0].MessageID
		f := newRoundTwoFixture(t, DefaultWorkerConfig(), sesBroadcastWorkspace(), rows...)
		f.resender.failed[id] = true
		f.sends(nil)

		within(t, 5*time.Second, func() { f.w.processWorkspace(f.workspace) })

		f.resender.mu.Lock()
		defer f.resender.mu.Unlock()
		require.Len(t, f.resender.options, 1)
		marked := f.resender.options[0]
		require.NotNil(t, marked)
		assert.Equal(t, "hello@example.com", marked.FromAddress, "the From of this attempt")
		require.NotNil(t, marked.FromName, "and the name it goes out with")
		assert.Equal(t, "Hello Beta", *marked.FromName)
		assert.Equal(t, "reply@example.com", marked.ReplyTo)

		f.history.mu.Lock()
		defer f.history.mu.Unlock()
		require.Len(t, f.history.writes, 1, "the write after the send")
		assert.Equal(t, f.history.writes[0].ChannelOptions, marked, "the mark and the write of the send record the same options")
	})

	t.Run("the name of the row is recorded, and a name the email's own options carry stays when the row has none", func(t *testing.T) {
		override := "Override Name"
		withName := &domain.EmailQueueEntry{Payload: domain.EmailQueuePayload{FromAddress: "a@example.com", FromName: "Row Name", EmailOptions: domain.EmailOptions{FromName: &override}}}
		got := historyChannelOptions(withName)
		require.NotNil(t, got.FromName)
		assert.Equal(t, "Row Name", *got.FromName, "the name the provider is given")
		assert.Equal(t, "Override Name", override, "the payload's option is not rewritten")

		noName := &domain.EmailQueueEntry{Payload: domain.EmailQueuePayload{FromAddress: "a@example.com", EmailOptions: domain.EmailOptions{FromName: &override}}}
		got = historyChannelOptions(noName)
		require.NotNil(t, got.FromName)
		assert.Equal(t, "Override Name", *got.FromName)

		bare := &domain.EmailQueueEntry{Payload: domain.EmailQueuePayload{FromAddress: "a@example.com"}}
		assert.Nil(t, historyChannelOptions(bare).FromName, "no name anywhere records none")
	})

	t.Run("a row with no options of its own still has its From", func(t *testing.T) {
		rows := sesRows(1)
		id := rows[0].MessageID
		f := newRoundTwoFixture(t, DefaultWorkerConfig(), sesBroadcastWorkspace(), rows...)
		f.resender.failed[id] = true
		f.sends(nil)

		within(t, 5*time.Second, func() { f.w.processWorkspace(f.workspace) })

		f.resender.mu.Lock()
		defer f.resender.mu.Unlock()
		require.Len(t, f.resender.options, 1)
		require.NotNil(t, f.resender.options[0])
		assert.Equal(t, "sender@example.com", f.resender.options[0].FromAddress)
	})

	t.Run("a Mailgun automation row: the mark, the stop-on-reply row and its Message-ID are all this attempt's", func(t *testing.T) {
		rows := mailgunRows(1)
		rows[0].Payload.FromAddress = "hello@example.com"
		id := rows[0].MessageID
		f := newRoundTwoFixture(t, DefaultWorkerConfig(), mailgunWorkspace(), rows...)
		f.resender.failed[id] = true
		f.sends(nil)

		within(t, 5*time.Second, func() { f.w.processWorkspace(f.workspace) })

		f.resender.mu.Lock()
		marked := f.resender.options[0]
		f.resender.mu.Unlock()
		require.NotNil(t, marked)
		assert.Equal(t, "hello@example.com", marked.FromAddress)

		f.history.mu.Lock()
		defer f.history.mu.Unlock()
		require.Len(t, f.history.writes, 2, "the stop-on-reply row, then the write after the send")
		for _, write := range f.history.writes {
			assert.Equal(t, "hello@example.com", write.ChannelOptions.FromAddress)
		}
		require.NotNil(t, f.history.writes[0].SMTPMessageID)
		assert.Equal(t, domain.RFCMessageIDValue(id, "hello@example.com"), *f.history.writes[0].SMTPMessageID,
			"the Message-ID the reply is matched by is the one of the From this attempt goes out from")
	})
}
