package service

import (
	"regexp"
	"strings"

	"github.com/Notifuse/notifuse/internal/domain"
)

// This file knows one thing: whether a bounce reason is a sender-side rejection —
// the recipient (or its filter) refused the mail because of who sent it — as
// opposed to a bad-address bounce (the mailbox does not exist, is disabled, is
// full, ...), which is about the recipient. A flow's delay node uses the answer to
// decide whether the email step behind it is worth sending again through another
// sender of its pool: a bad address is suppressed anyway and the flow moves on,
// while a sender-side rejection follows the sender, and another sender may get the
// same mail through.

// senderRejectionPattern is one signature of a sender-side rejection: a name for
// the delay node's output, and the pattern a bounce reason is matched with
// (case-insensitively, on the whole status_info the message stored).
type senderRejectionPattern struct {
	name    string
	pattern *regexp.Regexp
}

// senderRejectionPatterns is the one list of sender-side rejection signatures.
// Each entry is matched against a bounced message's status_info (as the delivery
// events and provider webhooks store it: "hardbounce <provider> <reason>"), and
// the first match wins. Anything that matches none of them — the 5.1.x bad-address
// codes, mailbox-full, temporary unavailability — is treated as a normal bounce.
var senderRejectionPatterns = []senderRejectionPattern{
	{
		// Gmail: "550 5.7.26 Unauthenticated email from domain ... rejected by
		// recipient's domain DMARC policy" — the live reason this exists.
		name:    "gmail_unauthenticated",
		pattern: regexp.MustCompile(`\b5\.7\.26\b`),
	},
	{
		// DMARC eval failure / full policy reject (5.7.27).
		name:    "dmarc_policy_reject",
		pattern: regexp.MustCompile(`\b5\.7\.27\b`),
	},
	{
		// iCloud: "550 4.1.8 <sender> sender rejected / domain of sender address
		// does not resolve" — the sender's domain, not the mailbox.
		name:    "sender_domain_unresolvable",
		pattern: regexp.MustCompile(`\b4\.1\.8\b`),
	},
	{
		// Microsoft/Office 365: banned sending IP (5.7.606) and their
		// blocklist/reverse-DNS service unavailable code (4.7.650).
		name:    "microsoft_banned_sender",
		pattern: regexp.MustCompile(`\b(5\.7\.606|4\.7\.650)\b`),
	},
	{
		// Authentication failures named in words, whatever the code: DMARC, SPF,
		// DKIM, "unauthenticated email". Word-bounded so no ordinary word contains
		// them.
		name:    "authentication_failed",
		pattern: regexp.MustCompile(`(?i)\b(dmarc|spf|dkim|unauthenticated)\b`),
	},
	{
		// Blocklists: "blocked", "blocklist", "blacklist", "spamhaus", "listed"
		// (as in "listed in Spamhaus"), matched as stems so blocked/blocking/
		// blacklisted all hit.
		name:    "sender_blocklisted",
		pattern: regexp.MustCompile(`(?i)(block|blacklist|spamhaus|listed)`),
	},
}

// matchSenderRejection returns the name of the first sender-side rejection pattern
// reason matches, or "" when the reason is not a sender-side rejection.
func matchSenderRejection(reason string) string {
	if reason == "" {
		return ""
	}
	for _, rejection := range senderRejectionPatterns {
		if rejection.pattern.MatchString(reason) {
			return rejection.name
		}
	}
	return ""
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
