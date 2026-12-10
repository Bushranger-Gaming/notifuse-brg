package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestSenderRejectionPatterns_Match pins every sender-side rejection signature on
// a reason as it is stored: a bounce's status_info reads "hardbounce <provider>
// <the provider's reason>", so each sample is matched in that dress.
func TestSenderRejectionPatterns_Match(t *testing.T) {
	tests := []struct {
		name   string
		reason string
	}{
		{"gmail_unauthenticated", "hardbounce bird 550 5.7.26 Unauthenticated email from domain example.com. This message does not pass our DMARC requirements"},
		{"dmarc_policy_reject", "hardbounce unione 550 5.7.27 Reject due to DMARC evaluation failure"},
		{"sender_domain_unresolvable", "hardbounce bird 550 4.1.8 <promo@sender.example>: sender rejected, domain of sender address does not resolve"},
		{"microsoft_banned_sender", "hardbounce bird 550 5.7.606 Access denied, banned sending IP"},
		{"microsoft_banned_sender", "hardbounce unione 451 4.7.650 The mail server encountered an unexpected error, please retry later"},
		{"authentication_failed", "hardbounce bird 550 5.7.1 Email rejected: DMARC policy violation for sender"},
		{"authentication_failed", "hardbounce unione 550 5.7.1 SPF verification failed for sender domain"},
		{"authentication_failed", "hardbounce bird 550 5.7.1 DKIM signature verification did not pass"},
		{"authentication_failed", "hardbounce smtp Unauthenticated email from domain example.com"},
		{"sender_blocklisted", "hardbounce bird 550 5.7.1 Message rejected because the sender is blocked"},
		{"sender_blocklisted", "hardbounce smtp 554 5.7.1 Service unavailable; client host listed in Spamhaus"},
		{"sender_blocklisted", "hardbounce smtp 554 Email rejected: address blacklisted by policy"},
		{"sender_blocklisted", "hardbounce smtp 554 5.7.1 The sending IP is on a blocklist"},
	}
	for _, tt := range tests {
		t.Run(tt.name+": "+tt.reason, func(t *testing.T) {
			assert.Equal(t, tt.name, matchSenderRejection(tt.reason),
				"the reason must match its sender-side pattern")
		})
	}
}

// TestSenderRejectionPatterns_NonMatch pins what is NOT a sender-side rejection:
// bad-address and recipient-side bounces advance exactly as before, and so does an
// empty reason.
func TestSenderRejectionPatterns_NonMatch(t *testing.T) {
	reasons := []string{
		"", // no status_info at all
		"hardbounce unione 550 5.1.1 User unknown",
		"hardbounce unione 550 5.1.10 Recipient address rejected: no such user",
		"hardbounce bird 550 5.2.1 The email account that you tried to reach is disabled",
		"hardbounce bird 552 5.2.2 Mailbox full",
		"hardbounce unione 450 4.2.1 The mailbox is busy",
		"softbounce unione 421 4.7.0 Try again later",
		"hardbounce smtp 550 Requested action aborted: mailbox unavailable",
	}
	for _, reason := range reasons {
		t.Run(reason, func(t *testing.T) {
			assert.Empty(t, matchSenderRejection(reason),
				"a recipient-side bounce must not be read as a sender-side rejection")
		})
	}
}

func TestSenderDomainOf(t *testing.T) {
	assert.Equal(t, "mail.sender.example", senderDomainOf("promo@mail.sender.example"))
	assert.Equal(t, "example.com", senderDomainOf("Sender@Example.COM"))
	assert.Empty(t, senderDomainOf("no-at-sign"))
	assert.Empty(t, senderDomainOf("trailing@"))
}

func TestEmailNodeIDForMessage(t *testing.T) {
	context := map[string]interface{}{
		"trigger": map[string]interface{}{"node_type": "trigger"},
		"email1":  map[string]interface{}{"node_type": "email", "message_id": "ws1_m1", "queued": true},
		"delay1":  map[string]interface{}{"node_type": "delay", "delay_from": "sent_at"},
		"email2":  map[string]interface{}{"node_type": "email", "message_id": "ws1_m2", "queued": true},
	}
	assert.Equal(t, "email1", emailNodeIDForMessage(context, "ws1_m1"))
	assert.Equal(t, "email2", emailNodeIDForMessage(context, "ws1_m2"))
	assert.Empty(t, emailNodeIDForMessage(context, "ws1_gone"), "no step names it")
	assert.Empty(t, emailNodeIDForMessage(context, ""), "no step names the empty id")
}

func TestEmailStepAlreadyRetriedForSenderReject(t *testing.T) {
	assert.True(t, emailStepAlreadyRetriedForSenderReject(map[string]interface{}{
		"email1": map[string]interface{}{"node_type": "email", "message_id": "ws1_m2", "sender_reject_retry": true},
	}, "email1"))
	assert.False(t, emailStepAlreadyRetriedForSenderReject(map[string]interface{}{
		"email1": map[string]interface{}{"node_type": "email", "message_id": "ws1_m1"},
	}, "email1"))
	assert.False(t, emailStepAlreadyRetriedForSenderReject(map[string]interface{}{}, "email1"))
}
