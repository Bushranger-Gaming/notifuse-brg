package domain

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The reply address a sender has of its own, against the template's.
func TestEmailProviderReplyToOf(t *testing.T) {
	p := providerWithSenders(
		EmailSender{ID: senderID1, Email: "News@example.com", Name: "News", ReplyTo: strPtr("support@example.com")},
		EmailSender{ID: senderID2, Email: "promo@example.com", Name: "Promo", ReplyTo: strPtr("")},
		EmailSender{Email: "plain@example.com", Name: "Plain"},
	)
	assert.Equal(t, "support@example.com", p.ReplyToOf("news@example.com", "template@example.com"), "the sender's wins, whatever the capitals")
	assert.Equal(t, "template@example.com", p.ReplyToOf("promo@example.com", "template@example.com"), "cleared")
	assert.Equal(t, "template@example.com", p.ReplyToOf("plain@example.com", "template@example.com"), "never set")
	assert.Equal(t, "template@example.com", p.ReplyToOf("gone@example.com", "template@example.com"), "a sender the integration does not have")
	assert.Equal(t, "", p.ReplyToOf("plain@example.com", ""))
	assert.Equal(t, "template@example.com", (*EmailProvider)(nil).ReplyToOf("news@example.com", "template@example.com"))
}

func TestEmailProviderValidate_SenderReplyTo(t *testing.T) {
	check := func(replyTo *string) (EmailProvider, error) {
		p := providerWithSenders(EmailSender{ID: senderID1, Email: "a@example.com", Name: "A", ReplyTo: replyTo})
		return p, p.Validate("test-passphrase")
	}
	for _, bad := range []string{"support", "a@b@example.com", "a@example.com, b@example.com", "a@example.com\r\nBcc: b@example.com"} {
		_, err := check(&bad)
		require.Error(t, err, bad)
		assert.Contains(t, err.Error(), "reply_to")
	}
	p, err := check(strPtr("  support@example.com\n"))
	require.NoError(t, err)
	assert.Equal(t, "support@example.com", *p.Senders[0].ReplyTo, "trimmed")
	p, err = check(nil)
	require.NoError(t, err)
	encoded, err := json.Marshal(p.Senders[0])
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "reply_to", "absent when never set")
}
