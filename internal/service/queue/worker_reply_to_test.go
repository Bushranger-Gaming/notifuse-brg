package queue

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The sender's own reply address is read when the email leaves: it wins over what the email was queued
// with and is what the history says. A flow that stops when the contact replies keeps its template's.
func TestEmailQueueWorker_TheSendersReplyAddress(t *testing.T) {
	journey := "journey-1"
	for _, tc := range []struct {
		name, sender, want string
		journey            *string
	}{
		{"none of its own: the template's", "", "template@example.com", nil},
		{"its own wins", "support@example.com", "support@example.com", nil},
		{"a flow that stops on a reply keeps the template's", "support@example.com", "template@example.com", &journey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := capsRow("who@example.net", "news.example.com")
			row.Payload.EmailOptions.ReplyTo = "template@example.com"
			row.Payload.ContactAutomationID = tc.journey
			l := newThrottleLane(t, batchOf(10), 0, row)
			workspace := capsWorkspace("news.example.com")
			if tc.sender != "" {
				workspace.Integrations[0].EmailProvider.Senders[0].ReplyTo = &tc.sender
			}

			l.round(t, workspace)

			assert.Equal(t, []string{"who@example.net"}, l.sent())
			messages := l.historyMessages()
			require.NotEmpty(t, messages)
			assert.Equal(t, tc.want, messages[len(messages)-1].ChannelOptions.ReplyTo)
		})
	}
}
