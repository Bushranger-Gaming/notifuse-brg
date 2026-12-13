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
	assert.Equal(t, "support@example.com", p.ReplyToOf("", "news@example.com", "template@example.com"), "the sender's wins, whatever the capitals")
	assert.Equal(t, "template@example.com", p.ReplyToOf("", "promo@example.com", "template@example.com"), "cleared")
	assert.Equal(t, "template@example.com", p.ReplyToOf("", "plain@example.com", "template@example.com"), "never set")
	assert.Equal(t, "template@example.com", p.ReplyToOf("", "gone@example.com", "template@example.com"), "a sender the integration does not have")
	assert.Equal(t, "", p.ReplyToOf("", "plain@example.com", ""))

	// Two senders with one address: the one the email was queued for answers.
	twice := providerWithSenders(
		EmailSender{ID: senderID1, Email: "news@example.com", Name: "News", ReplyTo: strPtr("support@example.com")},
		EmailSender{ID: senderID2, Email: "news@example.com", Name: "Offers"},
	)
	assert.Equal(t, "support@example.com", twice.ReplyToOf(senderID1, "news@example.com", "template@example.com"))
	assert.Equal(t, "template@example.com", twice.ReplyToOf(senderID2, "news@example.com", "template@example.com"))
	assert.Equal(t, "support@example.com", twice.ReplyToOf("an id that is gone", "news@example.com", "template@example.com"))
	assert.Equal(t, "template@example.com", (*EmailProvider)(nil).ReplyToOf("", "news@example.com", "template@example.com"))
}

func TestEmailProviderValidate_SenderReplyTo(t *testing.T) {
	check := func(replyTo *string) (EmailProvider, error) {
		p := providerWithSenders(EmailSender{ID: senderID1, Email: "a@example.com", Name: "A", ReplyTo: replyTo})
		return p, p.Validate("test-passphrase")
	}
	for _, bad := range []string{"support", "a@b@example.com", "a@example.com, b@example.com", "a@example.com\r\nBcc: b@example.com", "a@example.com.", "\"a\r\n b\"@example.com", "é@example.com", "A <a@example.com>"} {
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

// A new sender has no id yet: it inherits nothing, whoever else has none.
func TestKeepSenderReplyTo_ANewSenderInheritsNothing(t *testing.T) {
	stored := providerWithSenders(EmailSender{Email: "old@example.com", Name: "Old", ReplyTo: strPtr("support@example.com")},
		EmailSender{ID: senderID1, Email: "a@example.com", Name: "A", ReplyTo: strPtr("a-support@example.com")})
	saved := providerWithSenders(EmailSender{Email: "new@example.com", Name: "New"}, EmailSender{ID: senderID1, Email: "a@example.com", Name: "A"})
	saved.KeepSenderReplyTo(&stored)
	assert.Nil(t, saved.Senders[0].ReplyTo)
	require.NotNil(t, saved.Senders[1].ReplyTo)
	assert.Equal(t, "a-support@example.com", *saved.Senders[1].ReplyTo)
}
