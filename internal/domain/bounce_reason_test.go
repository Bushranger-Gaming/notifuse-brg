package domain

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// matchSenderRejection returns the class a bounced message's reason is worth a retry for —
// the sender-side classes and, since the owner's ruling, the content class too — or "" when
// it is not: recipient-side, unknown or a deferral, which suppress, advance or carry no effect
// of their own.
func matchSenderRejection(reason string) string {
	class, behaviour := ClassifyBounceReason(reason)
	if !behaviour.Retry {
		return ""
	}
	return class
}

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
		// Round 7: the tightened stems keep the wordings that name the sender's side.
		{"authentication_failed", "hardbounce bird 554 5.7.1 Message rejected due to DMARC policy"},
		{"authentication_failed", "hardbounce bird 550 5.7.509 Access denied, sending domain example.com does not pass DMARC verification and has a DMARC policy of reject."},
		{"authentication_failed", "hardbounce bird 550 Message not accepted due to the sender domain's DMARC policy"},
		{"sender_blocklisted", "hardbounce bird 550 5.7.1 Unfortunately, messages from [192.0.2.1] weren't sent. Please contact your Email/Internet Service Provider since part of their network is on our block list (S3150)."},
		{"sender_blocklisted", "hardbounce bird 550 Your IP address is blocked"},
		{"sender_blocklisted", "hardbounce bird 550 5.7.1 Service unavailable; client host [192.0.2.7] blocked using zen.spamhaus.example"},
		{"sender_blocklisted", "hardbounce bird 554 5.7.1 Mail from IP 192.0.2.7 was blocked"},
		{"sender_blocklisted", "hardbounce bird 554 5.7.1 sender listed in cbl.example"},
	}
	for _, tt := range tests {
		t.Run(tt.name+": "+tt.reason, func(t *testing.T) {
			assert.Equal(t, tt.name, matchSenderRejection(tt.reason),
				"the reason must match its sender-side pattern")
		})
	}
}

// TestContentRejection_OwnBehaviour pins the owner's ruling: a content
// rejection is its own class, not a sender-side one — the player's address is
// fine (no suppression), the rejection followed the mail's sending domain (kp1's
// Gmail "unsolicited" and Microsoft HM08 are domain-driven; the same template
// lands from kp2), so the email is worth one retry from another sender, and once
// that retry is spent the flow advances: a journey is never held for content.
func TestContentRejection_OwnBehaviour(t *testing.T) {
	reasons := []string{
		"hardbounce unione err_spam_rejected: 550 5.7.1 [192.0.2.13 12] Gmail has detected that this message is likely unsolicited mail and has blocked it",
		"hardbounce unione err_delivery_failed: 554 5.7.1 rejected by rspamd filter",
		"hardbounce unione err_spam_rejected: 550 5.7.0 Rejected by spam filter",
		"hardbounce unione err_delivery_failed: 550 5.7.1 [HCM2] Your mail from 192.0.2.1 was rejected",
		"hardbounce unione err_spam_rejected: 554 5.7.1 [HM08] Message rejected due to local policy. Please visit <url>",
	}
	for _, reason := range reasons {
		t.Run(reason, func(t *testing.T) {
			class, behaviour := ClassifyBounceReason(reason)
			assert.Equal(t, "content_rejected", class)
			assert.False(t, behaviour.Suppress, "the filter judged the mail, not the address")
			assert.True(t, behaviour.Retry, "the rejection followed the sending domain: one retry from another sender")
			assert.True(t, behaviour.Advance, "once the retry is spent, a content rejection advances — never a hold")
			assert.True(t, behaviour.LogAsContent, "the content mark is an explicit field, not inferred")
			assert.Equal(t, "content_rejected", matchSenderRejection(reason),
				"a content rejection is retried, from a sender on another sender domain when the pool has one")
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
	for class, ruling := range bounceClassBehaviours {
		behaviour := ruling.Behaviour
		switch {
		case senderSide[class]:
			assert.True(t, behaviour.Retry, "%s retries from another sender", class)
			assert.False(t, behaviour.Suppress, "%s follows the sender, not the mailbox", class)
			assert.False(t, behaviour.Advance, "%s advances only once retried or held", class)
			assert.False(t, behaviour.LogAsContent, "the content mark belongs to the content class alone")
		case class == "recipient_side" || class == "unknown":
			assert.True(t, behaviour.Suppress, "%s is a dead address", class)
			assert.False(t, behaviour.Retry, "%s is not worth a retry", class)
			assert.True(t, behaviour.Advance, "%s advances", class)
			assert.False(t, behaviour.LogAsContent, "the content mark belongs to the content class alone")
		case class == "content_rejected":
			assert.False(t, behaviour.Suppress, "the filter judged the mail, not the address")
			assert.True(t, behaviour.Retry, "the rejection followed the sending domain: one retry from another sender")
			assert.True(t, behaviour.Advance, "once the retry is spent, a content rejection advances — never a hold")
			assert.True(t, behaviour.LogAsContent, "the content mark is an explicit field, not inferred")
		case class == "deferral_only":
			assert.False(t, behaviour.Suppress, "a deferral is no bounce")
			assert.False(t, behaviour.Retry, "a deferral is no rejection")
			assert.False(t, behaviour.Advance, "a deferral has no effect of its own")
			assert.False(t, behaviour.LogAsContent, "the content mark belongs to the content class alone")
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
		"err_delivery_failed: bounce-queue;reply:554 5.7.1 <<addr>>: Relay access denied",
	}
	for _, reason := range reasons {
		t.Run(reason, func(t *testing.T) {
			assert.Empty(t, matchSenderRejection(reason),
				"a recipient-side bounce must not be read as a sender-side rejection")
		})
	}
}

// TestClassifyBounceReason_HostileFooters pins round 7's second finding: a bounce
// that is plainly about the recipient but carries an authentication or blocklist
// word in a footer, an appended result or a policy page must not be read as a
// sender-side rejection — that would stop suppressing a dead address. Each row
// is a dead address (or text that names no sender-side refusal at all) and must
// keep the class it had: recipient_side where a recipient code or phrase is there,
// unknown (which behaves as recipient-side) where nothing says what happened.
func TestClassifyBounceReason_HostileFooters(t *testing.T) {
	tests := []struct {
		reason string
		class  string
	}{
		// The finding's own examples.
		{"550 5.1.1 unknown recipient; DMARC policy=none", "recipient_side"},
		{"hardbounce smtp 550 unknown recipient; DMARC policy=none", "recipient_side"},
		{"hardbounce smtp 550 user unknown ... (listed in our spam policy page)", "recipient_side"},
		// The recipient phrases the finding asked for.
		{"hardbounce smtp 550 recipient unknown. Authentication-Results: spf=pass; dkim=pass; dmarc=pass (p=reject sp=reject dis=none)", "recipient_side"},
		{"hardbounce smtp 550 no mailbox here. DMARC policy: none; SPF: pass; DKIM: pass", "recipient_side"},
		{"hardbounce smtp 550 invalid recipient <<addr>>; Received-SPF: pass; arc=none; dmarc policy=none", "recipient_side"},
		{"hardbounce smtp 550 <<addr>>: address rejected. (listed in our spam policy page; DMARC policy=pass)", "recipient_side"},
		{"hardbounce smtp 550 unknown user; sender domain policy: dmarc=pass", "recipient_side"},
		{"hardbounce smtp 550 user not found. DKIM policy=none", "recipient_side"},
		{"hardbounce smtp 550 recipient not found; your SPF domain passed", "recipient_side"},
		{"hardbounce smtp 550 invalid address; message was not blocked by any blocklist rule of ours", "recipient_side"},
		// Footers on a bounce that says nothing else: no sender-side refusal, so the
		// class is unknown and the contact is suppressed as before.
		{"hardbounce smtp 550 Requested action not taken. DMARC policy=none", "unknown"},
		{"hardbounce smtp 554 Rejected. DMARC policy: none, SPF: pass, DKIM: pass", "unknown"},
		{"hardbounce smtp 550 Delivery failed. Authentication-Results: spf=pass; dkim=pass; dmarc=pass (p=none sp=none dis=none)", "unknown"},
		{"hardbounce smtp 550 Your message to <<addr>> was blocked by a policy of the recipient's server", "unknown"},
		{"hardbounce smtp 550 Mail refused: see our blocklist policy page for how we treat unknown senders' content", "unknown"},
		// (Postfix's "Sender address rejected" used to sit here as unknown; since
		// round 8a it is a sender-side rejection — see TestSenderSideForms_*.)
	}
	for _, tt := range tests {
		t.Run(tt.reason, func(t *testing.T) {
			class, behaviour := ClassifyBounceReason(tt.reason)
			assert.Equal(t, tt.class, class)
			assert.True(t, behaviour.Suppress, "a dead address stays suppressed")
			assert.False(t, behaviour.Retry, "a recipient-side bounce is not worth a retry")
			assert.Empty(t, matchSenderRejection(tt.reason))
		})
	}
}

// TestSenderSideForms_RetryNoSuppress pins round 8a: the wordings of a rejection
// of the SENDER that the narrowed round-7 stems missed, which fell through to
// unknown and suppressed a valid player. Each is a sender-side class — not
// suppressed, worth one retry from another sender, never an advance on its own
// (so a second rejection holds the journey) — and matchSenderRejection names it.
func TestSenderSideForms_RetryNoSuppress(t *testing.T) {
	tests := []struct {
		reason string
		class  string
	}{
		// The sender's address or domain: Postfix, and the enhanced codes 5.1.7 /
		// 5.1.8 in 4.x.x and 5.x.x form.
		{"hardbounce smtp 450 4.1.8 <promo@sender.example>: Sender address rejected: Domain not found", "sender_domain_unresolvable"},
		{"hardbounce smtp 550 <promo@sender.example>: Sender address rejected: Domain not found", "sender_domain_unresolvable"},
		{"hardbounce smtp 553 5.7.1 <promo@sender.example>: Sender address rejected: not owned by user bounce@sender.example", "sender_domain_unresolvable"},
		{"hardbounce smtp 550 5.1.8 Bad sender's system address", "sender_domain_unresolvable"},
		{"hardbounce smtp 553 5.1.7 Bad sender's mailbox address syntax", "sender_domain_unresolvable"},
		{"hardbounce smtp 451 4.1.7 Bad sender's mailbox address syntax", "sender_domain_unresolvable"},
		// "User unknown" after "Sender address rejected:" is about the sender's
		// address (reject_unlisted_sender), not the recipient's.
		{"hardbounce smtp 550 <promo@sender.example>: Sender address rejected: User unknown in virtual mailbox table", "sender_domain_unresolvable"},
		// Block lists, as the big ones word them.
		{"hardbounce smtp 554 5.7.1 Service unavailable; Client host [192.0.2.1] blocked using bl.spamcop.net; Blocked - see https://www.spamcop.net/bl.shtml?192.0.2.1", "sender_blocklisted"},
		{"hardbounce smtp 550 5.7.1 192.0.2.1 is listed on the SpamCop Blocking List", "sender_blocklisted"},
		{"hardbounce smtp 554 5.7.1 Service unavailable; 192.0.2.1 listed in zen.spamhaus.org", "sender_blocklisted"},
		{"hardbounce smtp 554 5.7.1 Service unavailable; Client host [192.0.2.1] blocked using Barracuda Reputation; http://www.barracudanetworks.com/reputation/?pr=1&ip=192.0.2.1", "sender_blocklisted"},
		{"hardbounce smtp 554 5.7.1 Service unavailable; Client host [192.0.2.1] blocked using dnsbl.sorbs.net; Currently Sending Spam See: http://www.sorbs.net/lookup.shtml?192.0.2.1", "sender_blocklisted"},
		{"hardbounce smtp 550 rejected because 192.0.2.1 is in a black list at dnsbl.sorbs.net", "sender_blocklisted"},
		{"hardbounce smtp 550 rejected because 192.0.2.1 is in a block list at b.barracudacentral.org", "sender_blocklisted"},
		{"hardbounce smtp 554 5.7.1 IP 192.0.2.1 is listed on UCEPROTECT-Level-1 (https://www.uceprotect.net)", "sender_blocklisted"},
		{"hardbounce smtp 550 Blocked - see https://psbl.org/listing?ip=192.0.2.1", "sender_blocklisted"},
		// Round 8b: an IP is bound to a list by a listing phrase, an ownership word
		// or the list's own lookup URL — never by sitting near a list name.
		{"hardbounce smtp 550 5.7.1 Mail from 192.0.2.1 refused: listed in cbl.abuseat.org", "sender_blocklisted"},
		{"hardbounce smtp 550 5.7.1 Mail from 192.0.2.1 was blocked", "sender_blocklisted"},
		{"hardbounce smtp 550 5.7.1 Your IP 192.0.2.1 is listed", "sender_blocklisted"},
		{"hardbounce smtp 550 5.7.1 connecting IP address 192.0.2.1 is blocked", "sender_blocklisted"},
		{"hardbounce smtp 550 Blocked - see https://www.spamcop.net/bl.shtml?192.0.2.1", "sender_blocklisted"},
		{"hardbounce smtp 554 5.7.1 see http://www.barracudanetworks.com/reputation/?pr=1&ip=192.0.2.1", "sender_blocklisted"},
		{"hardbounce smtp 550 <promo@sender.example>: Sender address rejected: User unknown in local recipient table", "sender_domain_unresolvable"},
		{"hardbounce smtp 550 5.7.1 sender mail.sender.example listed at bl.spamcop.net", "sender_blocklisted"},
		{"hardbounce smtp 550 5.7.1 <ip> is listed on the Invaluement list", "sender_blocklisted"},
	}
	for _, tt := range tests {
		t.Run(tt.reason, func(t *testing.T) {
			class, behaviour := ClassifyBounceReason(tt.reason)
			assert.Equal(t, tt.class, class)
			assert.False(t, behaviour.Suppress, "a refusal of the sender never suppresses the player")
			assert.True(t, behaviour.Retry, "one retry from another sender")
			assert.False(t, behaviour.Advance, "and a hold after it, not an advance")
			assert.Equal(t, tt.class, matchSenderRejection(tt.reason))
		})
	}
}

// TestSenderSideForms_RecipientPrecedenceStillWins: a line that names a sender-side
// wording AND a recipient failure is the recipient's: the player's address is
// dead whatever else the line says.
func TestSenderSideForms_RecipientPrecedenceStillWins(t *testing.T) {
	reasons := []string{
		"hardbounce smtp 550 5.1.1 <rcpt@example.com>: Recipient address rejected: User unknown in virtual mailbox table",
		"hardbounce smtp 550 5.1.1 user unknown; Sender address rejected: Domain not found",
		"hardbounce smtp 550 Sender address rejected: Domain not found; Recipient address rejected: User unknown in virtual mailbox table",
		"hardbounce smtp 550 5.1.8 Bad sender's system address; recipient unknown",
		// Round 8b: the sender clause is cut at its own first comma, semicolon or
		// full stop, and explicit recipient evidence is read before any cutting, so
		// no clause can swallow a recipient failure.
		"hardbounce smtp 550 Sender address rejected: Domain not found, Recipient address rejected: User unknown",
		"hardbounce smtp 550 5.7.1 <promo@sender.example>: Sender address rejected: Domain not found: Recipient address rejected: User unknown in virtual mailbox table",
		"hardbounce smtp 550 Sender address rejected: not owned by user, no such user here",
		"hardbounce smtp 550 Sender address rejected: Domain not found: unknown recipient",
		"hardbounce smtp 550 5.1.1 no such user; client host [192.0.2.1] blocked using bl.spamcop.net",
		"hardbounce smtp 552 5.2.2 mailbox over quota; 192.0.2.1 is listed on the SpamCop Blocking List",
	}
	for _, reason := range reasons {
		t.Run(reason, func(t *testing.T) {
			class, behaviour := ClassifyBounceReason(reason)
			assert.Equal(t, "recipient_side", class)
			assert.True(t, behaviour.Suppress)
			assert.Empty(t, matchSenderRejection(reason))
		})
	}
}

// TestSenderSideForms_NoFalsePositives: the wider stems still need a listing verb
// with a named list, or a literal IP: a mailbox "is blocked", a recipient's own
// block list, a bare list name in a footer are not a refusal of the sender.
func TestSenderSideForms_NoFalsePositives(t *testing.T) {
	reasons := []string{
		"hardbounce smtp 550 user@example.com is blocked",
		"hardbounce smtp 550 message blocked by the recipient's block list",
		"hardbounce smtp 550 Your message to <<addr>> was blocked by a policy of the recipient's server",
		"hardbounce smtp 550 Mail refused: see our blocklist policy page for how we treat unknown senders' content",
		"hardbounce smtp 550 Delivery failed. We use Barracuda and SpamCop for our own filtering",
		"hardbounce smtp 550 Delivery failed (relay 192.0.2.9 accepted the message earlier today)",
		// Round 8b: an IP that "is blocked/listed" without an owner is not the
		// sender's (it can be the recipient's relay or MX).
		"hardbounce smtp 550 Delivery failed: relay 192.0.2.9 is blocked for this domain",
		"hardbounce smtp 550 Delivery failed: relay host 192.0.2.9 is blocked",
		"hardbounce smtp 554 MX 192.0.2.9 for example.net is listed as unreachable",
		"hardbounce smtp 550 192.0.2.9 is blocked",
		// A list name beside an IP, with no listing phrase and no lookup URL.
		"hardbounce smtp 550 Delivery failed (relay 192.0.2.9 uses Barracuda and SpamCop filtering)",
		"hardbounce smtp 550 Unable to deliver; 192.0.2.9 returned: see the SpamCop FAQ about forwarding",
		"hardbounce smtp 550 Unable to deliver, see https://www.spamcop.net/help about our forwarding",
		// "rejected" and "flagged" can describe a recipient turned away by a gateway.
		"hardbounce smtp 550 Recipient rejected by Barracuda spam firewall",
		"hardbounce smtp 550 Message flagged by Barracuda gateway",
	}
	for _, reason := range reasons {
		t.Run(reason, func(t *testing.T) {
			class, behaviour := ClassifyBounceReason(reason)
			assert.Equal(t, "unknown", class)
			assert.True(t, behaviour.Suppress, "not a sender-side wording: suppressed as before")
			assert.Empty(t, matchSenderRejection(reason))
		})
	}
}

// TestRelayRefusals_AreRecipientSide pins the CRM lead's ruling on the live
// relay refusals: "... is not permitted to relay through this server without
// authentication" and "Relay access denied" are RECIPIENT-side. The recipient
// domain's MX is refusing to relay, which means that host does not serve the
// recipient's domain at all — the address is not deliverable there — so the
// player is suppressed as before. They are not read as a SENDER-side SMTP
// authentication failure, whatever the words "authentication" and "your mail
// client" suggest. No stem matches them, so they stay unknown, which behaves as
// recipient-side (suppress, advance, no retry). Texts as sampled, redacted.
func TestRelayRefusals_AreRecipientSide(t *testing.T) {
	reasons := []string{
		"hardbounce unione err_delivery_failed: 550 Please turn on SMTP Authentication in your mail client. smtp1.mail.kangapokies1.com [<ip>]:62916 is not permitted to relay through this server without authentication.",
		"hardbounce unione err_delivery_failed: 550 Please turn on SMTP Authentication in your mail client. smtp1.mail.kangapokies1.com [<ip>]:49678 is not permitted to relay through this server without authentication.",
		"err_delivery_failed: bounce-queue;reply:554 5.7.1 <<addr>>: Relay access denied",
	}
	for _, reason := range reasons {
		t.Run(reason, func(t *testing.T) {
			class, behaviour := ClassifyBounceReason(reason)
			assert.Equal(t, "unknown", class)
			assert.True(t, behaviour.Suppress, "the recipient's domain is not served by that host: suppressed")
			assert.False(t, behaviour.Retry, "not worth a retry from another sender")
			assert.True(t, behaviour.Advance)
			assert.Empty(t, matchSenderRejection(reason))
		})
	}
}

// TestClassifyBounceReason_LiveBounceStrings runs the whole classification over
// the sampled live bounce texts (addresses, IPs and ids redacted by the
// supervisor) plus the reviewer's synthetic cases. A row pins BOTH the class and
// whether the delay node retries for it: every recipient-side, unknown and
// deferral row must not (they suppress, advance or count for nothing), every
// sender-side and content row must — the owner's ruling reads a content
// rejection as "our sending domain, not their mailbox". The err_will_retry rows
// are the deferrals: they classify as deferral_only and count for nothing on
// their own (the delay node judges only messages with bounced_at set).
func TestClassifyBounceReason_LiveBounceStrings(t *testing.T) {
	tests := []struct {
		reason string
		class  string
		retry  bool
	}{
		// Live texts, taken word for word from the samples (example.* domains and
		// 192.0.2.x addresses where a real one appears).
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
		{reason: "email.bounced: 550 550-5.7.26 {hash} email from signupbonus.example is not accepted due to\n550-5.7.26 domain's DMARC policy. Please contact the {hash} of\n550-5.7.26 signupbonus.example domain if this was a legitimate mail. To learn about\n550-5.7.26 the DMARC ini", class: "authentication_failed", retry: true},
		{reason: "email.bounced: 550 550 5.7.606 Access denied, banned sending IP [192.0.2.7]. To request removal from this list please visit <url> and follow the directions. For more information please go to <url>", class: "microsoft_banned_sender", retry: true},
		{reason: "hardbounce unione err_delivery_failed: 550 5.7.1 Message rejected: sender domain is blocklisted, ref: <url>", class: "sender_blocklisted", retry: true},
		{reason: "hardbounce unione err_spam_rejected: 550 5.7.1 [192.0.2.13 12] Gmail has detected that this message is likely unsolicited mail. To reduce the amount of spam sent to Gmail, this message has been blocked. For more information, go to <url>", class: "content_rejected", retry: true},
		{reason: "hardbounce unione err_spam_rejected: 550 5.7.0 Rejected by spam filter", class: "content_rejected", retry: true},
		{reason: "hardbounce unione err_delivery_failed: 554 5.7.1 rejected by rspamd filter", class: "content_rejected", retry: true},
		{reason: "hardbounce unione err_unknown: 554 5.7.1 rejected by rspamd filter", class: "content_rejected", retry: true},
		{reason: "hardbounce unione err_delivery_failed: 550 5.7.1 [HCM2] Your mail from 192.0.2.1 was rejected. Please visit <url>", class: "content_rejected", retry: true},
		// Round 6: today's live lines, redacted. Microsoft's HM08 local-policy
		// verdict is the content class, and so is UniOne's err_spam_rejected
		// prefix alone — read AFTER recipient precedence, so the same prefix over a
		// bad-address line stays recipient-side and a 5.1.1 stays suppressed.
		{reason: "hardbounce unione err_spam_rejected: 554 5.7.1 [HM08] Message rejected due to local policy. Please visit <url> Txn ID <id>-d357-4f74-a917-<id>", class: "content_rejected", retry: true},
		{reason: "err_spam_rejected: 554 5.7.1 [HM08] Message rejected due to local policy. Please visit <url> Txn ID <id>-866f-49e7-8b2a-<id>", class: "content_rejected", retry: true},
		{reason: "err_user_unknown: 550 Requested action not taken: mailbox unavailable Reject due to policy restrictions. For explanation visit <url>", class: "recipient_side"},
		{reason: "hardbounce unione err_spam_rejected: 550 5.7.0 Rejected by spam filter", class: "content_rejected", retry: true},
		// The CRM lead's late ruling: the label err_spam_rejected AND the word
		// policy make "mailbox unavailable" the generic words of a policy refusal,
		// not a dead mailbox — content, retried and never suppressed — while the
		// same text under the err_user_unknown label (above, live: 63 of them)
		// stays recipient-side.
		{reason: "hardbounce unione err_spam_rejected: 550 Requested action not taken: mailbox unavailable Reject due to policy restrictions. For explanation visit <url>", class: "content_rejected", retry: true},
		{reason: "err_spam_rejected: 550 Requested action not taken: mailbox unavailable Reject due to policy restrictions. For explanation visit <url>", class: "content_rejected", retry: true},
		// Everything else a bad address says still wins over the label, policy
		// word or not: a bare 5.1.1, "user unknown", "does not exist".
		{reason: "err_spam_rejected: 550 Requested action not taken: mailbox unavailable", class: "recipient_side"},
		{reason: "hardbounce unione err_spam_rejected: 550 5.1.1 <<addr>>: user does not exist", class: "recipient_side"},
		{reason: "hardbounce unione err_spam_rejected: 550 5.1.1 <<addr>> Reject due to policy restrictions", class: "recipient_side"},
		{reason: "hardbounce unione err_spam_rejected: 550 User unknown. Requested action not taken: mailbox unavailable Reject due to policy restrictions", class: "recipient_side"},
		{reason: "hardbounce unione err_spam_rejected: 550 The account does not exist. Reject due to policy restrictions", class: "recipient_side"},
		// A blocklist mention stays sender-side, even inside a 5.7.1 line and
		// whatever else the line says.
		{reason: "hardbounce unione err_spam_rejected: 550 5.7.1 Message rejected: sender domain is blocklisted, ref: <url>", class: "sender_blocklisted", retry: true},
		{reason: "550 5.7.1 Service unavailable; Client host [192.0.2.7] blocked using zen.spamhaus.example; see <url>", class: "sender_blocklisted", retry: true},
		{reason: "hardbounce unione err_spam_rejected: 550 5.7.1 This message is likely unsolicited mail, and the sender domain is blocklisted", class: "sender_blocklisted", retry: true},
		{reason: "hardbounce unione err_spam_rejected: 550 5.7.1 the sending domain's mail was refused", class: "content_rejected", retry: true},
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
			if tt.retry {
				expected = tt.class
			}
			assert.Equal(t, expected, matchSenderRejection(tt.reason),
				"recipient-side, unknown and deferral reasons must never count as worth a retry")
		})
	}
}

// ClassifyBounceEvent is the one call the ingest makes: how permanent the bounce is, and whose
// fault its stored reason reads as. It must say exactly what the two classifiers it is made of
// say, for the reason the message stores, so the flow's delay (which classifies the stored text
// later) and the ingest cannot disagree about a bounce.
func TestClassifyBounceEvent_IsTheTwoClassifiersOnTheStoredReason(t *testing.T) {
	events := []BounceInput{
		{Provider: EmailProviderKindSMTP, Type: "hardbounce", Subtype: "", Diagnostic: "550 5.1.1 User unknown"},
		{Provider: EmailProviderKindSMTP, Type: "hardbounce", Subtype: "", Diagnostic: "554 5.7.1 [HM08] Message rejected due to local policy"},
		{Provider: EmailProviderKindSMTP, Type: "hardbounce", Subtype: "", Diagnostic: "550 5.7.26 Unauthenticated email: DMARC policy"},
		{Provider: EmailProviderKindSES, Type: "Permanent", Subtype: "General", Diagnostic: "smtp; 550 5.1.1 user unknown"},
		{Provider: EmailProviderKindSES, Type: "Transient", Subtype: "General", Diagnostic: "message expired"},
		{Provider: EmailProviderKindSES, Type: "Transient", Subtype: "ContentRejected", Diagnostic: ""},
		{Provider: EmailProviderKindMailgun, Type: "softbounce", Subtype: "", Diagnostic: "452 4.2.2 over quota"},
		{Provider: EmailProviderKindSendGrid, Type: "bounce", Subtype: "", Diagnostic: "550 mailbox unavailable"},
		{Provider: EmailProviderKindPostmark, Type: "HardBounce", Subtype: "", Diagnostic: ""},
		{Provider: EmailProviderKind("unknown-provider"), Type: "", Subtype: "", Diagnostic: ""},
	}
	for _, in := range events {
		t.Run(in.Type+"/"+in.Subtype+"/"+in.Diagnostic, func(t *testing.T) {
			verdict := ClassifyBounceEvent(in)

			assert.Equal(t, ClassifyBounce(in), verdict.Classification, "the permanence is the structural classifier's")
			assert.Equal(t, in.StoredReason(), verdict.Reason)
			class, behaviour := ClassifyBounceReason(verdict.Reason)
			assert.Equal(t, class, verdict.Class, "the class is the reason classifier's, on the stored text")
			assert.Equal(t, behaviour, verdict.Behaviour)
		})
	}
}

// The stored reason is "<type> <subtype> <diagnostic>", cut at a character to the 255 the
// column keeps: half of a character is not UTF-8, which PostgreSQL refuses.
func TestBounceInput_StoredReason(t *testing.T) {
	in := BounceInput{Type: "hardbounce", Subtype: "unione", Diagnostic: "err_user_unknown: 550 5.1.1 no such user"}
	assert.Equal(t, "hardbounce unione err_user_unknown: 550 5.1.1 no such user", in.StoredReason())

	long := BounceInput{Type: "a", Subtype: "b", Diagnostic: strings.Repeat("é", 400)}
	stored := long.StoredReason()
	assert.LessOrEqual(t, len(stored), 255)
	assert.True(t, utf8.ValidString(stored), "cut at a character, not in the middle of one")
	assert.True(t, strings.HasPrefix(stored, "a b é"))
}

// The structural classifier's retry-exhausted check reads its patterns from this file: the
// SES "message expired" and 4.4.7 diagnostics still escalate a transient General bounce.
func TestClassifyBounce_RetryExhaustionStillReadsTheSharedPatterns(t *testing.T) {
	ses := func(diagnostic string) BounceClassification {
		return ClassifyBounce(BounceInput{Provider: EmailProviderKindSES, Type: "Transient", Subtype: "General", Diagnostic: diagnostic})
	}
	assert.Equal(t, BounceClassificationHard, ses("smtp; 554 4.4.7 Message expired: unable to deliver in 840 minutes"))
	assert.Equal(t, BounceClassificationHard, ses("Message Expired"))
	assert.Equal(t, BounceClassificationSoftCount, ses("smtp; 450 4.2.0 try again later"))
	assert.Equal(t, BounceClassificationSoftCount, ses(""))
}

// There is one home of bounce text: no other package of the code base classifies a bounce, so a
// second list of signatures cannot drift from this one. The two classifiers and the pattern list
// live in internal/domain/bounce_*.go; anything else that defines a function named like a bounce
// classifier is a second home.
func TestThereIsOneBounceClassifierHome(t *testing.T) {
	definition := regexp.MustCompile(`(?m)^func (?:\([^)]*\) )?[A-Za-z]*[Cc]lassif[A-Za-z]*Bounce[A-Za-z]*\(|^func (?:\([^)]*\) )?[A-Za-z]*[Bb]ounce[A-Za-z]*Class[A-Za-z]*\(`)
	var strays []string
	err := filepath.Walk("..", func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		slashed := filepath.ToSlash(path)
		if strings.Contains(slashed, "/mocks/") || strings.HasPrefix(slashed, "../domain/bounce_") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if definition.Match(raw) {
			strays = append(strays, slashed)
		}
		return nil
	})
	require.NoError(t, err)
	assert.Empty(t, strays, "a bounce classifier outside internal/domain/bounce_*.go is a second home of the signatures")
}

// TestBounceCountsTowardSuppression pins the soft-bounce count's gate: a stored bounce counts
// toward the consecutive-soft-bounce suppression threshold only when its class suppresses the
// contact — a sender-side rejection (blocklist, DMARC, refused sender address) and a content
// rejection never do, whatever their number, because they are not about the mailbox.
func TestBounceCountsTowardSuppression(t *testing.T) {
	counts := []struct {
		reason string
		want   bool
	}{
		// Recipient-side and unrecognised reasons count: the address is what they judge.
		{"bounce general 550 5.1.1 user unknown", true},
		{"bounce general 554 5.2.2 mailbox full", true},
		{"hardbounce ses 550 550 5.1.1 recipient address rejected", true},
		{"Transient General 421 temporary", true},
		{"hardbounce unione 550 err_user_unknown user does not exist", true},
		{"softbounce smtp 451 temporary local problem", true},
		{"", true},
		// Sender-side rejections never count: they follow the sender.
		{"hardbounce bird 550 5.7.26 Unauthenticated email from domain example.com. This message does not pass our DMARC requirements", false},
		{"hardbounce smtp 554 5.7.1 Service unavailable; client host [192.0.2.7] blocked using zen.spamhaus.example", false},
		{"hardbounce bird 550 4.1.8 <promo@sender.example>: sender rejected, domain of sender address does not resolve", false},
		{"hardbounce bird 550 5.7.606 Access denied, banned sending IP", false},
		// Nor does a content rejection: the mail was judged, not the mailbox.
		{"hardbounce gmail 550 5.7.1 This message was blocked because its content is likely unsolicited mail", false},
		{"hardbounce unione 550 err_spam_rejected rejected by spam filter", false},
		// A deferral carrier has no behaviour of its own and counts no more than it suppresses.
		{"err_will_retry provider will try again", false},
	}
	for _, tt := range counts {
		assert.Equal(t, tt.want, BounceCountsTowardSuppression(tt.reason), tt.reason)
	}
}

// TestBounceStoredReason_MatchesTheMessage pins the event's reason text to the one the
// message stores: the count classifies exactly the text the ingest classified.
func TestBounceStoredReason_MatchesTheMessage(t *testing.T) {
	event := &InboundWebhookEvent{BounceType: "hardbounce", BounceCategory: "general", BounceDiagnostic: "550 5.1.1 user unknown"}
	want := BounceInput{Type: "hardbounce", Subtype: "general", Diagnostic: "550 5.1.1 user unknown"}.StoredReason()
	assert.Equal(t, want, event.BounceStoredReason())
	assert.Equal(t, "hardbounce general 550 5.1.1 user unknown", event.BounceStoredReason())
}

// TestEventBounceInput pins the one construction of the classifier input: the event's own
// bounce fields under the provider kind it is judged as — the same construction the ingest
// classifies with, which is why the soft-bounce count uses it too.
func TestEventBounceInput(t *testing.T) {
	event := &InboundWebhookEvent{BounceType: "HardBounce", BounceCategory: "HardBounce", BounceDiagnostic: "550 5.1.1 user unknown"}
	assert.Equal(t, BounceInput{
		Provider:   EmailProviderKindPostmark,
		Type:       "HardBounce",
		Subtype:    "HardBounce",
		Diagnostic: "550 5.1.1 user unknown",
	}, event.BounceInput(EmailProviderKindPostmark))
	// The stored reason is provider-independent, so the provider of the construction it is
	// built through changes nothing.
	assert.Equal(t,
		event.BounceInput(EmailProviderKindSES).StoredReason(),
		event.BounceInput("").StoredReason())
}

// TestWebhookSource_BounceProviderKind pins the source-to-kind mapping the soft-bounce count
// derives the provider kind of a stored row from: each built-in provider's own source maps to
// its provider kind, and every other source — the sync provider's name an ingested delivery
// event stores — maps to SMTP, the kind that ingest applies its effects with.
func TestWebhookSource_BounceProviderKind(t *testing.T) {
	kinds := map[WebhookSource]EmailProviderKind{
		WebhookSourceSES:       EmailProviderKindSES,
		WebhookSourcePostmark:  EmailProviderKindPostmark,
		WebhookSourceMailgun:   EmailProviderKindMailgun,
		WebhookSourceSparkPost: EmailProviderKindSparkPost,
		WebhookSourceMailjet:   EmailProviderKindMailjet,
		WebhookSourceSendGrid:  EmailProviderKindSendGrid,
		WebhookSourceSMTP:      EmailProviderKindSMTP,
		// The sync providers of ingested delivery events, as they are stored in source.
		WebhookSource("unione"):    EmailProviderKindSMTP,
		WebhookSource("microsoft"): EmailProviderKindSMTP,
		WebhookSource("supabase"):  EmailProviderKindSMTP,
		WebhookSource(""):          EmailProviderKindSMTP,
	}
	for source, kind := range kinds {
		assert.Equal(t, kind, source.BounceProviderKind(), string(source))
	}
}

// TestInboundWebhookEvent_BounceProviderKind pins how the provider kind of a stored bounce
// event is resolved from the row itself: from its source, unless the row came through the
// delivery-events sync — its integration_id carries WebhookIntegrationDeliveryEvents — in
// which case SMTP, the kind that ingest applies its effects with. The integration_id is the
// only honest tell: ses is both a sync provider and the built-in SES webhook's source, so
// the source alone would judge an ingested ses bounce as SES and read its hardbounce/soft-
// bounce typing as the webhook's Transient/Permanent.
func TestInboundWebhookEvent_BounceProviderKind(t *testing.T) {
	tests := []struct {
		name  string
		event *InboundWebhookEvent
		kind  EmailProviderKind
	}{
		{
			name:  "a webhook row of ses is judged as SES",
			event: &InboundWebhookEvent{Source: WebhookSourceSES, IntegrationID: "int1"},
			kind:  EmailProviderKindSES,
		},
		{
			name:  "an ingested ses row is judged as SMTP",
			event: &InboundWebhookEvent{Source: WebhookSourceSES, IntegrationID: WebhookIntegrationDeliveryEvents},
			kind:  EmailProviderKindSMTP,
		},
		{
			name:  "a webhook row of postmark is judged as Postmark",
			event: &InboundWebhookEvent{Source: WebhookSourcePostmark, IntegrationID: "int1"},
			kind:  EmailProviderKindPostmark,
		},
		{
			name:  "an ingested row of a provider that is no webhook source is judged as SMTP",
			event: &InboundWebhookEvent{Source: WebhookSource("unione"), IntegrationID: WebhookIntegrationDeliveryEvents},
			kind:  EmailProviderKindSMTP,
		},
		{
			name:  "an ingested smtp row is judged as SMTP",
			event: &InboundWebhookEvent{Source: WebhookSourceSMTP, IntegrationID: WebhookIntegrationDeliveryEvents},
			kind:  EmailProviderKindSMTP,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.kind, tt.event.BounceProviderKind())
		})
	}
}
