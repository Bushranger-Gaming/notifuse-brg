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
		{"microsoft_banned_sender", "hardbounce bird 550 5.7.606 Access denied, banned sending IP"},
		{"microsoft_banned_sender", "hardbounce unione 451 4.7.650 The mail server encountered an unexpected error, please retry later"},
		{"authentication_failed", "hardbounce bird 550 5.7.26 Unauthenticated email from domain example.com. This message does not pass our DMARC requirements"},
		{"authentication_failed", "hardbounce unione 550 5.7.27 Reject: DMARC policy of the sender's domain"},
		{"authentication_failed", "hardbounce bird 550 5.7.1 Message rejected: SPF check failed"},
		{"authentication_failed", "hardbounce bird 550 5.7.1 Message rejected: DKIM check failed"},
		{"authentication_failed", "hardbounce bird 550 5.7.1 Message rejected: failed DMARC"},
		{"sender_blocklisted", "hardbounce bird 550 5.7.1 Message rejected: sender domain is blocklisted"},
		{"sender_blocklisted", "hardbounce smtp 554 5.7.1 Service unavailable; client host listed in Spamhaus"},
		{"sender_blocklisted", "hardbounce smtp 554 5.7.1 Service unavailable; client host listed on xbl.spamhaus"},
		{"sender_blocklisted", "hardbounce smtp 554 Email rejected: address blacklisted by policy"},
		{"sender_blocklisted", "hardbounce bird 550 5.7.1 Message rejected because the sender is blocked"},
		{"sender_blocklisted", "hardbounce bird 550 5.7.1 Access denied: sending IP blocked"},
		{"sender_domain_unresolvable", "hardbounce bird 550 4.1.8 <promo@sender.example>: sender rejected, domain of sender address does not resolve"},
	}
	for _, tt := range tests {
		t.Run(tt.name+": "+tt.reason, func(t *testing.T) {
			assert.Equal(t, tt.name, matchSenderRejection(tt.reason),
				"the reason must match its sender-side pattern")
		})
	}
}

// TestContentRejection_OwnBehaviour pins the CRM lead's ruling: a content
// rejection is its own class, not a sender-side one — the player's address is
// fine (no suppression), the same content from another sender would likely be
// rejected again (no retry), and the flow advances as a normal send.
func TestContentRejection_OwnBehaviour(t *testing.T) {
	reasons := []string{
		"hardbounce unione err_spam_rejected: 550 5.7.1 Gmail has detected that this message is likely unsolicited mail and has blocked it",
		"hardbounce unione err_delivery_failed: 554 5.7.1 rejected by rspamd filter",
		"hardbounce unione err_spam_rejected: 550 5.7.0 Rejected by spam filter",
		"hardbounce unione err_delivery_failed: 550 5.7.1 [HCM2] Your mail from 192.0.2.1 was rejected",
	}
	for _, reason := range reasons {
		t.Run(reason, func(t *testing.T) {
			class, behaviour := ClassifyBounce(reason)
			assert.Equal(t, "content_rejected", class)
			assert.False(t, behaviour.Suppress, "the filter judged the mail, not the address")
			assert.False(t, behaviour.Retry, "the same content from another sender would likely be rejected again")
			assert.True(t, behaviour.Advance, "a content rejection advances as a normal send")
			assert.Empty(t, matchSenderRejection(reason),
				"a content rejection is not a sender-side one")
		})
	}
}

// TestBounceClassBehaviours_CoverEveryClass fails when a class the classifier
// can return has no behaviour: every pattern's name and the fixed classes must
// be ruled on, and the ruling is pinned per family.
func TestBounceClassBehaviours_CoverEveryClass(t *testing.T) {
	classes := []string{"recipient_side", "content_rejected", "deferral_only", "unknown"}
	senderSide := map[string]bool{}
	for _, rejection := range senderRejectionPatterns {
		classes = append(classes, rejection.name)
		senderSide[rejection.name] = true
	}
	for _, class := range classes {
		_, ok := bounceClassBehaviours[class]
		assert.True(t, ok, "class %q has no behaviour", class)
	}
	for class, behaviour := range bounceClassBehaviours {
		switch {
		case senderSide[class]:
			assert.True(t, behaviour.Retry, "%s retries from another sender", class)
			assert.False(t, behaviour.Suppress, "%s follows the sender, not the mailbox", class)
			assert.False(t, behaviour.Advance, "%s advances only once retried or held", class)
		case class == "recipient_side" || class == "unknown":
			assert.True(t, behaviour.Suppress, "%s is a dead address", class)
			assert.False(t, behaviour.Retry, "%s is not worth a retry", class)
			assert.True(t, behaviour.Advance, "%s advances", class)
		case class == "content_rejected":
			assert.False(t, behaviour.Suppress, "the filter judged the mail, not the address")
			assert.False(t, behaviour.Retry, "the same content would likely be rejected again")
			assert.True(t, behaviour.Advance, "a content rejection advances as a normal send")
		case class == "deferral_only":
			assert.False(t, behaviour.Suppress, "a deferral is no bounce")
			assert.False(t, behaviour.Retry, "a deferral is no rejection")
			assert.False(t, behaviour.Advance, "a deferral has no effect of its own")
		default:
			t.Errorf("unexpected class %q in the behaviour table", class)
		}
	}
}

// TestSenderRejectionPatterns_NonMatch pins what is NOT a sender-side rejection:
// bad-address and recipient-side bounces advance exactly as before, and so does an
// empty reason. The reviewer's false positives are here: a bounce that merely
// mentions SPF/DKIM, a Gmail 4.7.28 rate deferral naming "your SPF domain",
// Domino's "recipient not listed in public Name & Address Book", a blocked
// mailbox, and the recipient's own blocking rules.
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
		"hardbounce smtp 550 5.1.1 User unknown; Received-SPF: pass (sender authorized)",
		"err_will_retry: 421 4.7.28 Gmail has detected an unusual rate of mail originating from your SPF domain [track.example.com 35]. To protect our users from spam, mail sent from your domain has been temporarily rate limited",
		"hardbounce smtp 550 recipient not listed in public Name & Address Book",
		"hardbounce smtp 550 mailbox blocked",
		"hardbounce smtp 550 blocked by the recipient's own rules",
		"hardbounce unione err_spam_rejected: 550 5.7.0 Rejected by spam filter", // content: advances instead
		"err_delivery_failed: bounce-queue;reply:554 5.7.1 <<addr>>: Relay access denied",
	}
	for _, reason := range reasons {
		t.Run(reason, func(t *testing.T) {
			assert.Empty(t, matchSenderRejection(reason),
				"a recipient-side bounce must not be read as a sender-side rejection")
		})
	}
}

// TestClassifyBounceReason_LiveBounceStrings runs the whole classification over
// the last 7 days of live bounce texts (addresses, IPs and ids redacted by the
// supervisor) plus the reviewer's synthetic cases. A row pins BOTH the class and
// the behaviour the delay node reads from it: every recipient-side, unknown,
// deferral and content row must not retry (the content class advances instead —
// the CRM lead's ruling), every sender-side row must. The err_will_retry rows
// are the deferrals: they classify as deferral_only and count for nothing on
// their own (the delay node judges only messages with bounced_at set).
func TestClassifyBounceReason_LiveBounceStrings(t *testing.T) {
	tests := []struct {
		reason     string
		class      string
		senderSide bool
	}{
		// Live texts, taken word for word from the sampled week.
		{reason: "err_will_retry: 421 4.7.28 Gmail has detected an unusual rate of mail originating from your SPF domain [track.example.com 35]. To protect our users from spam, mail sent from your domain has been temporarily rate limited", class: "deferral_only"},
		{reason: "err_will_retry: 421 4.7.28 Gmail has detected an unusual rate of mail originating from your DKIM domain [example.com 36]. To protect our users from spam, mail sent from your domain has been temporarily rate limited", class: "deferral_only"},
		{reason: "err_will_retry: 421 4.7.0 [TSS04] Messages from 192.0.2.1 temporarily deferred due to unexpected volume or user complaints - 192.0.2.1; see <url>", class: "deferral_only"},
		{reason: "hardbounce unione err_user_unknown: 550 5.1.1 The email account that you tried to reach does not exist. Please try double-checking the recipient's email address for typos or unnecessary spaces. For more information, go to <url>", class: "recipient_side"},
		{reason: "hardbounce unione err_user_unknown: 552 1 Requested mail action aborted, mailbox not found", class: "recipient_side"},
		{reason: "err_mailbox_full: 552 5.2.2 <<addr>>: user is over quota", class: "recipient_side"},
		{reason: "email.bounced: 552 552 5.2.2 <addr> user is over quota", class: "recipient_side"},
		{reason: "hardbounce unione err_mailbox_full: 552 5.2.2 The recipient's inbox is out of storage space and inactive. Please direct the recipient to <url> <id>-<tok>.17 - gsmtp", class: "recipient_side"},
		{reason: "hardbounce unione err_mailbox_full: 452 4.2.2 The recipient's inbox is out of storage space. Please direct the recipient to <url> <id>-<tok>.11 - gsmtp", class: "recipient_side"},
		{reason: "hardbounce unione err_mailbox_full: 552 5.2.2 <<addr>>: Recipient address rejected: Recipient mailbox quota exceeded", class: "recipient_side"},
		{reason: "hardbounce unione err_user_unknown: 550 Requested action not taken: mailbox unavailable Reject due to policy restrictions. For explanation visit <url>", class: "recipient_side"},
		{reason: "hardbounce unione err_user_unknown: 550 Requested action not taken: mailbox unavailable For explanation visit <url>", class: "recipient_side"},
		{reason: "hardbounce unione err_user_inactive: 554 30 Sorry, your message to <addr> cannot be delivered. This mailbox is disabled (554.30).", class: "recipient_side"},
		{reason: "hardbounce unione err_user_inactive: 550 5.1.1 <<addr>>: inactive email address", class: "recipient_side"},
		{reason: "hardbounce unione err_user_unknown: 550 5.1.1 <<addr>>: Recipient address rejected: Address does not exist", class: "recipient_side"},
		{reason: "hardbounce unione err_user_unknown: 550 5.1.1 <<addr>>: Recipient address rejected: Address is not configured to receive emails", class: "recipient_side"},
		{reason: "hardbounce unione err_user_unknown: 550 5.1.1 <<addr>>: user does not exist", class: "recipient_side"},
		{reason: "hardbounce unione err_user_unknown: 550 5.1.1 <addr> recipient rejected", class: "recipient_side"},
		{reason: "hardbounce unione err_user_unknown: 550 <addr> is rejected.", class: "recipient_side"},
		{reason: "hardbounce unione err_domain_inactive: 5.1.2 (bad destination system: no such domain)", class: "recipient_side"},
		{reason: "hardbounce unione err_domain_inactive: 5.4.4 (unable to route: no mail hosts for domain)", class: "recipient_side"},
		{reason: "hardbounce unione err_unknown: 550 5.1.6 user no longer on system:<addr>", class: "recipient_side"},
		{reason: "hardbounce other email.out_of_band_bounce: 550 550 [internal] [oob] The recipient is invalid.", class: "recipient_side"},
		{reason: "err_delivery_failed: bounce-queue;reply:554 5.7.1 <<addr>>: Relay access denied", class: "unknown"},
		{reason: "hardbounce unione <tok>", class: "unknown"},
		// The live Gmail DMARC rejection, as its multi-line 550-5.7.26 body stores.
		{reason: "email.bounced: 550 550-5.7.26 {hash} email from signupbonus.example is not accepted due to\n550-5.7.26 domain's DMARC policy. Please contact the {hash} of\n550-5.7.26 signupbonus.example domain if this was a legitimate mail. To learn about\n550-5.7.26 the DMARC ini", class: "authentication_failed", senderSide: true},
		{reason: "email.bounced: 550 550 5.7.606 Access denied, banned sending IP [192.0.2.7]. To request removal from this list please visit <url> and follow the directions. For more information please go to <url>", class: "microsoft_banned_sender", senderSide: true},
		{reason: "hardbounce unione err_delivery_failed: 550 5.7.1 Message rejected: sender domain is blocklisted, ref: <url>", class: "sender_blocklisted", senderSide: true},
		{reason: "hardbounce unione err_spam_rejected: 550 5.7.1 [192.0.2.13 12] Gmail has detected that this message is likely unsolicited mail. To reduce the amount of spam sent to Gmail, this message has been blocked. For more information, go to <url>", class: "content_rejected"},
		{reason: "hardbounce unione err_spam_rejected: 550 5.7.0 Rejected by spam filter", class: "content_rejected"},
		{reason: "hardbounce unione err_delivery_failed: 554 5.7.1 rejected by rspamd filter", class: "content_rejected"},
		{reason: "hardbounce unione err_unknown: 554 5.7.1 rejected by rspamd filter", class: "content_rejected"},
		{reason: "hardbounce unione err_delivery_failed: 550 5.7.1 [HCM2] Your mail from <ip> was rejected. Please visit <url>", class: "content_rejected"},
		// The reviewer's synthetic cases.
		{reason: "550 recipient not listed in public Name & Address Book", class: "recipient_side"},
		{reason: "550 mailbox blocked", class: "unknown"},
		{reason: "550 blocked by the recipient's own rules", class: "unknown"},
		{reason: "550 5.1.1 User unknown; authentication results: spf=pass dkim=pass dmarc=pass", class: "recipient_side"},
	}
	for _, tt := range tests {
		t.Run(tt.reason, func(t *testing.T) {
			assert.Equal(t, tt.class, classifyBounceReason(tt.reason),
				"the classification of a live bounce text is pinned")
			expected := ""
			if tt.senderSide {
				expected = tt.class
			}
			assert.Equal(t, expected, matchSenderRejection(tt.reason),
				"recipient-side, unknown, deferral and content reasons must never count as sender-side")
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
