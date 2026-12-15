package service

import (
	"strings"

	"github.com/Notifuse/notifuse/internal/domain"
)

// This file is the flow's side of a sender-side or content rejection: the journey-context
// keys the delay node and the email step share (the rejected sender, the content mark), the
// helpers that find the email step a message came from and whether its one retry is spent,
// and the fields of the delay's output. What a bounce reason MEANS is not decided here: the
// classification and its behaviour table live in the domain package (ClassifyBounceReason),
// the one home of bounce text.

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

// senderRejectContentKey is the key, in the journey's context, under which a
// delay node that retries a CONTENT rejection marks the retry as one — the mail
// was rejected for its sending domain, so the retry prefers a sender on another
// sender domain. Dropped with the excluded address once the step's email is
// queued.
func senderRejectContentKey(nodeID string) string {
	return "sender_reject_content:" + nodeID
}

// senderRejectContentRetry says whether the address the delay node named as
// rejected for this email step was rejected as content, so the retry prefers a
// sender on a different sender domain when the pool has one.
func senderRejectContentRetry(params NodeExecutionParams) bool {
	if params.Contact == nil {
		return false
	}
	content, _ := params.Contact.Context[senderRejectContentKey(params.Node.ID)].(bool)
	return content
}

// forgetSenderRejectExclusion drops the rejected sender (and the content mark of
// its retry) kept for a contact's journey and step once the step's email is
// queued.
func forgetSenderRejectExclusion(params NodeExecutionParams) {
	if params.Contact != nil {
		delete(params.Contact.Context, senderRejectExcludeKey(params.Node.ID))
		delete(params.Contact.Context, senderRejectContentKey(params.Node.ID))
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

// emailStepAlreadyHeldFor says whether the email step's latest logged pass already held the journey
// for the same reason (reason is the word the pass would give: no other sender to send a sender-reject
// retry from, every sender's domain held or over its day cap, a sticky recipient's own sender full or
// held, an integration the pool needs switched off, or nobody of the pool able to send marketing email
// at all: sender_pool_none_can_send), so an hourly re-check that finds nothing
// changed is not written to the journey's history, and one that finds another reason is: the stored
// output, and the count of journeys held for each reason, follow the real one.
func emailStepAlreadyHeldFor(executionContext map[string]interface{}, emailNodeID, reason string) bool {
	output, _ := executionContext[emailNodeID].(map[string]interface{})
	if output == nil || reason == "" {
		return false
	}
	return output["skip_reason"] == reason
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
