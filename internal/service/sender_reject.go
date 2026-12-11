package service

import (
	"regexp"
	"strings"

	"github.com/Notifuse/notifuse/internal/domain"
)

// This file knows one thing: how a bounce reason sorts into a class, and what
// that class does to the player and their journey. A bad-address bounce (the
// mailbox does not exist, is disabled, is full, ...) is about the recipient: the
// contact is suppressed and the flow moves on. A sender-side rejection — the
// recipient refused the mail because of who sent it — follows the sender: the
// player is not given up on, and the email is worth one retry from another
// sender of its pool. A content rejection judged the mail itself: the address is
// fine (no suppression), but the same content from another sender would likely
// be rejected again, so the flow advances with no retry. The classes and their
// behaviours live here, in one table; the flow's delay node and the
// delivery-event code both read it through ClassifyBounce rather than pattern
// names.

// senderRejectionPattern is one signature of a sender-side rejection: a name for
// the delay node's output, and the pattern a bounce reason is matched with
// (case-insensitively, on the whole status_info the message stored).
type senderRejectionPattern struct {
	name    string
	pattern *regexp.Regexp
}

// recipientSideBouncePatterns is the first look of the classification: a reason
// that carries one of these codes, phrases or UniOne prefixes is about the
// RECIPIENT — its mailbox, its routing or its own rules — and is never read as a
// sender-side rejection, whatever else it mentions. This is what keeps a
// diagnostic that merely appends SPF/DKIM results to a 5.1.1 bounce, or a Domino
// "recipient not listed in public Name & Address Book", on the recipient's side.
var recipientSideBouncePatterns = []*regexp.Regexp{
	// Enhanced status codes that name the recipient's mailbox or its routing:
	// 5.1.x addressing, 5.2.1 disabled, 5.2.2 and 4.2.2 mailbox full, 5.4.4 no
	// route. (5.5.0 counts only with "user unknown", which the phrase pattern
	// below carries.)
	regexp.MustCompile(`\b5\.1\.(?:0|1|2|6|10)\b|\b5\.2\.[12]\b|\b4\.2\.2\b|\b5\.4\.4\b`),
	// Phrases a recipient-side bounce says, whatever the code: a dead or closed
	// mailbox, an address the recipient's own rules refuse, a quota, a domain
	// without mail hosts. "not listed in" is Domino's "recipient not listed in
	// public Name & Address Book" — user unknown, despite the word "listed".
	regexp.MustCompile(`(?i)\b(?:user unknown|does not exist|no such user|mailbox unavailable|mailbox not found|not listed in|account disabled|mailbox is disabled|inactive email address|recipient address rejected|no longer on system|recipient is invalid|over quota|out of storage|no such domain|no mail hosts)\b`),
	// UniOne's own classification prefixes for the recipient-side classes.
	regexp.MustCompile(`\berr_user_unknown\b|\berr_user_inactive\b|\berr_mailbox_full\b|\berr_domain_inactive\b`),
}

// BounceClassBehaviour is what a bounce of a class does: whether the contact is
// suppressed, whether the email is worth one retry from another sender of its
// pool, and whether the flow advances past it. It is the ruling the flow's delay
// node reads (retry-and-hold vs advance), and the one the delivery-event code
// will read for suppression — a class that does not suppress must not mark the
// contact bounced.
type BounceClassBehaviour struct {
	Suppress bool
	Retry    bool
	Advance  bool
}

// bounceClassBehaviours is the one table of what each class does. The
// sender-side classes (authentication_failed, microsoft_banned_sender,
// sender_blocklisted, sender_domain_unresolvable) retry the email and hold the
// journey for it; recipient_side and unknown — a reason nobody recognises is
// treated as recipient-side, because the alternative, retrying and not
// suppressing on a guess, is what a false positive would do — suppress the
// contact and advance; content_rejected advances without retrying (the same
// content from another sender would likely be rejected again, and repeated
// spam rejections cost reputation) and without suppressing (the filter judged
// the mail, not the address); deferral_only carries no effect of its own, and
// never reaches the delay's judgement anyway — a deferral alone sets no
// bounced_at, which is the only place the delay classifies.
var bounceClassBehaviours = map[string]BounceClassBehaviour{
	"recipient_side":             {Suppress: true, Advance: true},
	"unknown":                    {Suppress: true, Advance: true},
	"authentication_failed":      {Retry: true},
	"microsoft_banned_sender":    {Retry: true},
	"sender_blocklisted":         {Retry: true},
	"sender_domain_unresolvable": {Retry: true},
	"content_rejected":           {Advance: true},
	"deferral_only":              {},
}

// contentRejectionPatterns is the spam-content class: rejections that judged the
// MAIL, not the sender's identity and not the mailbox — Gmail's unsolicited-mail
// block, rspamd and generic spam filters, Microsoft's HCM2 content verdict.
// Matched after the recipient-side look and before the sender-side stems, so a
// text that names both ("... likely unsolicited mail ... has been blocked") is
// content, not a blocklist.
var contentRejectionPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)likely unsolicited mail`),
	regexp.MustCompile(`(?i)rejected by (?:rspamd|spam) filter`),
	regexp.MustCompile(`(?i)\[HCM2\].*rejected`),
}

// deferralOnlyPattern names the deferral carrier: the sync's err_will_retry
// lines, which say the provider will try again and never set bounced_at. Such a
// reason sorts as deferral_only, a class with no effect — the delay node judges
// only messages with bounced_at set, so this is what ClassifyBounce answers to
// the delivery-event code for a deferral that is still only a deferral.
var deferralOnlyPattern = regexp.MustCompile(`(?i)^err_will_retry\b`)

// senderRejectionPatterns is the one list of sender-side rejection signatures:
// each entry is matched against a bounced message's status_info (as the delivery
// events and provider webhooks store it: "hardbounce <provider> <reason>") only
// after the recipient-side and content looks above, and the first match wins.
// The stems are deliberately tight — a false positive here would stop
// suppressing a dead address — so they name the refusal of the SENDER, not any
// mention of a blocklist word or an authentication word: many MTAs append
// SPF/DKIM results to every bounce, and Gmail's 4.7.28 rate deferral names
// "your SPF domain" while saying nothing about authentication failing.
var senderRejectionPatterns = []senderRejectionPattern{
	{
		// Microsoft/Office 365: banned sending IP (5.7.606) and their
		// blocklist/reverse-DNS service unavailable code (4.7.650). Both are 4xx/5xx
		// deferral-flavoured codes, so they count only on a message whose final
		// outcome is the hard bounce carrying them — which is the only place this
		// list is consulted (the delay node judges a message with bounced_at set; a
		// deferral alone, the err_will_retry lines, does nothing).
		name:    "microsoft_banned_sender",
		pattern: regexp.MustCompile(`\b(?:5\.7\.606|4\.7\.650)\b`),
	},
	{
		// Authentication refused: the DMARC policy-reject codes, a DMARC policy
		// named in words, a failed SPF/DKIM/DMARC check, "unauthenticated email".
		// A mere mention of SPF/DKIM ("your SPF domain", an appended auth footer)
		// does not match.
		name:    "authentication_failed",
		pattern: regexp.MustCompile(`(?i)5\.7\.26|5\.7\.27|dmarc policy|failed (?:spf|dkim|dmarc)|(?:spf|dkim|dmarc) (?:fail|failed|check failed)|unauthenticated email`),
	},
	{
		// Blocklists and blocks of the sender or its IP: "blocklist"/"blacklist"/
		// "spamhaus" outright, "listed in/by <some dnsbl>", a blocked sender or IP,
		// a banned sending IP, a blocklisted sender domain. Not "blocked" alone —
		// a blocked mailbox or a recipient's own rule blocking the mail is
		// recipient-side (and the recipient-side look above has already run).
		name:    "sender_blocklisted",
		pattern: regexp.MustCompile(`(?i)blocklist|blacklist|spamhaus|block list|listed (?:in|on|at|by) [a-z]*(?:bl|spamhaus|blocklist|dbl|rbl)|sender .*blocked|ip .*blocked|banned sending ip|sender domain is blocklisted`),
	},
	{
		// iCloud: "550 4.1.8 <sender> sender rejected / domain of sender address
		// does not resolve" — the sender's domain, not the mailbox.
		name:    "sender_domain_unresolvable",
		pattern: regexp.MustCompile(`\b4\.1\.8\b`),
	},
}

// classifyBounceReason sorts a bounce reason into exactly one class, in this
// order: a recipient-side code, phrase or UniOne prefix wins outright
// ("recipient_side"); then a spam-content rejection ("content_rejected"); then
// the first sender-side signature that matches (its name); then the deferral
// carrier ("deferral_only"); anything else is "unknown" — a reason nobody
// recognises is treated as recipient-side by the caller, because the
// alternative (retrying and not suppressing on a guess) is what a false
// positive would do.
func classifyBounceReason(reason string) string {
	if reason == "" {
		return "unknown"
	}
	for _, pattern := range recipientSideBouncePatterns {
		if pattern.MatchString(reason) {
			return "recipient_side"
		}
	}
	for _, pattern := range contentRejectionPatterns {
		if pattern.MatchString(reason) {
			return "content_rejected"
		}
	}
	for _, rejection := range senderRejectionPatterns {
		if rejection.pattern.MatchString(reason) {
			return rejection.name
		}
	}
	if deferralOnlyPattern.MatchString(reason) {
		return "deferral_only"
	}
	return "unknown"
}

// ClassifyBounce sorts a bounce reason into exactly one class and returns the
// behaviour that class carries, from bounceClassBehaviours. Exported for the
// delivery-event code, which will need the suppress ruling (a content rejection
// and a sender-side rejection must not mark the contact bounced); the flow's
// delay node reads the retry ruling today. A class missing from the table is
// answered with the recipient-side behaviour — the safest reading, and what a
// bounce did before any of this.
func ClassifyBounce(reason string) (string, BounceClassBehaviour) {
	class := classifyBounceReason(reason)
	if behaviour, ok := bounceClassBehaviours[class]; ok {
		return class, behaviour
	}
	return class, bounceClassBehaviours["recipient_side"]
}

// matchSenderRejection returns the class a bounced message's reason is a
// sender-side rejection of — a class whose behaviour retries the email from
// another sender — or "" when it is not: recipient-side, unknown, a deferral,
// or a content rejection, which advances instead.
func matchSenderRejection(reason string) string {
	class, behaviour := ClassifyBounce(reason)
	if !behaviour.Retry {
		return ""
	}
	return class
}

// senderRejectExcludeKey is the key, in the journey's context (the contact
// automation's context column), under which a delay node that sends an email step
// back for a sender-side rejection keeps the rejected sender's address, for the
// step to leave out of its sender pool. The step drops it once its email is
// queued, as it drops a pool pick.
func senderRejectExcludeKey(nodeID string) string {
	return "sender_reject_exclude:" + nodeID
}

// senderRejectExclusion returns the address the delay node named as rejected for
// this email step, or "" when the step is not a sender-reject retry.
func senderRejectExclusion(params NodeExecutionParams) string {
	if params.Contact == nil {
		return ""
	}
	excluded, _ := params.Contact.Context[senderRejectExcludeKey(params.Node.ID)].(string)
	return excluded
}

// forgetSenderRejectExclusion drops the rejected sender kept for a contact's
// journey and step once the step's email is queued.
func forgetSenderRejectExclusion(params NodeExecutionParams) {
	if params.Contact != nil {
		delete(params.Contact.Context, senderRejectExcludeKey(params.Node.ID))
	}
}

// senderDomainOf returns the domain of a sender address in lower case, or "" when
// the address has none. The delay node records the rejected sender's domain in its
// output — never the recipient — so a held journey names the sender that was
// refused.
func senderDomainOf(address string) string {
	at := strings.LastIndex(address, "@")
	if at < 0 || at == len(address)-1 {
		return ""
	}
	return strings.ToLower(address[at+1:])
}

// emailNodeIDForMessage returns the id of the email step whose latest completed
// output names messageID, or "" when no email step of the journey's context does.
// A delay that has decided to retry needs the step to send the journey back to,
// and the step is the one that queued this very message.
func emailNodeIDForMessage(executionContext map[string]interface{}, messageID string) string {
	for nodeID, output := range executionContext {
		nodeOutput, ok := output.(map[string]interface{})
		if !ok || nodeOutput["node_type"] != string(domain.NodeTypeEmail) {
			continue
		}
		if id, _ := nodeOutput["message_id"].(string); id == messageID && id != "" {
			return nodeID
		}
	}
	return ""
}

// emailStepAlreadyRetriedForSenderReject says whether the email step's latest
// completed output was a sender-reject retry: the retried send carries
// sender_reject_retry, so exactly one retry per email step per journey needs no
// state of its own — the journey's own executions say it.
func emailStepAlreadyRetriedForSenderReject(executionContext map[string]interface{}, emailNodeID string) bool {
	output, _ := executionContext[emailNodeID].(map[string]interface{})
	if output == nil {
		return false
	}
	retried, _ := output["sender_reject_retry"].(bool)
	return retried
}

// emailStepAlreadyHeldForNoSender says whether the email step's latest logged pass
// already held the journey with no other sender to send a sender-reject retry
// from, so an hourly re-check that finds nothing changed is not written to the
// journey's history.
func emailStepAlreadyHeldForNoSender(executionContext map[string]interface{}, emailNodeID string) bool {
	output, _ := executionContext[emailNodeID].(map[string]interface{})
	if output == nil {
		return false
	}
	return output["skip_reason"] == "sender_reject_no_other_sender"
}

// senderRejectionOutputFields are the fields a delay node's pass records when the
// newest email of its journey was rejected by the recipient for who sent it: the
// rejected sender's domain (never the recipient), the matched pattern's name and
// the message that was rejected.
func senderRejectionOutputFields(newest *domain.MessageHistory, matched string) map[string]interface{} {
	fields := map[string]interface{}{
		"reject_reason": matched,
		"message_id":    newest.ID,
	}
	if newest.ChannelOptions != nil {
		if senderDomain := senderDomainOf(newest.ChannelOptions.FromAddress); senderDomain != "" {
			fields["rejected_sender_domain"] = senderDomain
		}
	}
	return fields
}
