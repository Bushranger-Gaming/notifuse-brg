package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/Notifuse/notifuse/pkg/notifuse_mjml"
	"github.com/Notifuse/notifuse/pkg/safehttpclient"
	"github.com/google/uuid"
)

// NodeExecutionResult contains the outcome of executing a node
type NodeExecutionResult struct {
	NextNodeID  *string                        // Which node to go to next (nil = completed)
	ScheduledAt *time.Time                     // When to process next (nil = now)
	Status      domain.ContactAutomationStatus // New status (active, completed, exited)
	ExitReason  *string                        // Why contact exited (e.g., "unsubscribed", "bounced")
	Context     map[string]interface{}         // Updated context
	Output      map[string]interface{}         // Output for node execution log
	Error       error                          // Error if failed

	// SuppressLog, when true, says this pass re-checked something already logged (a
	// delay waiting for a queued send to go out) and must not be written to the node
	// executions: it is not a new pass on the node, and the node's stats count passes.
	SuppressLog bool
}

// NodeExecutionParams contains all data needed to execute a node
type NodeExecutionParams struct {
	WorkspaceID      string
	Contact          *domain.ContactAutomation
	Node             *domain.AutomationNode
	Automation       *domain.Automation
	ContactData      *domain.Contact        // Full contact data for template rendering
	ExecutionContext map[string]interface{} // Reconstructed context from previous node executions
}

// NodeExecutor executes a specific node type
type NodeExecutor interface {
	Execute(ctx context.Context, params NodeExecutionParams) (*NodeExecutionResult, error)
	NodeType() domain.NodeType
}

// buildNodeOutput creates an output map with node_type included
func buildNodeOutput(nodeType domain.NodeType, data map[string]interface{}) map[string]interface{} {
	if data == nil {
		data = make(map[string]interface{})
	}
	data["node_type"] = string(nodeType)
	return data
}

// TriggerNodeExecutor handles trigger nodes (pass-through to next node)
// Trigger nodes are entry points - the actual trigger logic is handled by the
// database trigger during enrollment. This executor just advances to the next node.
type TriggerNodeExecutor struct{}

// NewTriggerNodeExecutor creates a new trigger node executor
func NewTriggerNodeExecutor() *TriggerNodeExecutor {
	return &TriggerNodeExecutor{}
}

// NodeType returns the node type this executor handles
func (e *TriggerNodeExecutor) NodeType() domain.NodeType {
	return domain.NodeTypeTrigger
}

// Execute passes through to the next node
func (e *TriggerNodeExecutor) Execute(ctx context.Context, params NodeExecutionParams) (*NodeExecutionResult, error) {
	return &NodeExecutionResult{
		NextNodeID: params.Node.NextNodeID,
		Status:     domain.ContactAutomationStatusActive,
		Output:     buildNodeOutput(domain.NodeTypeTrigger, map[string]interface{}{"trigger_type": "timeline"}),
	}, nil
}

// stuckProcessingLimit is how old a queue row's last update may be while the row still
// says processing before the delay treats it as abandoned: a worker that died between
// claiming a row and finishing it leaves exactly that, and no live state to wait on.
const stuckProcessingLimit = 24 * time.Hour

// sendRecheckIntervalAfter says how long a delay node that is still waiting for a queued
// email waits before looking again, given how long the journey has already been waiting
// on that send (derived from the queue row's created_at). While the row stays live the
// wait has no end — sending is capped well below what a big enrolment needs, so a day-1
// row can sit pending for a week and must still be waited for — but every waiting
// journey re-checking every five minutes is its own load, so the interval backs off:
//
//	waited so far     re-check after
//	under 15 min      5 min
//	15 min to 1 h     15 min
//	over 1 h          60 min
//
// The interval actually used is min of this and the delay's own duration: while the
// email is queued its send cannot be earlier than now, so the delay cannot be due
// before now + duration, and a re-check never has to wait past that — a two-minute
// delay re-checks in two minutes, not five.
func sendRecheckIntervalAfter(waited time.Duration) time.Duration {
	switch {
	case waited < 15*time.Minute:
		return 5 * time.Minute
	case waited < time.Hour:
		return 15 * time.Minute
	default:
		return time.Hour
	}
}

// heldStepRecheckInterval is how long an email step held for want of a sender to send with (every
// sender of its pool held or over its day cap, only the rejected one left, or a sticky person's own
// sender held or full under when_full "wait") waits before it looks again: an hour, always, the same
// hour the delay holds a sender-side rejection for. A hold or a spent day does not end sooner than
// the next look can see it, and a journey that waits on one is not worth a look every five minutes.
const heldStepRecheckInterval = time.Hour

// DelayNodeExecutor executes delay nodes.
//
// A delay that follows an email step counts from the moment that email was handed to
// the provider, not from the moment it was queued: the queue drains at the
// integration's pace (a big enrolment behind a rate-limited integration waits hours),
// so a day counted from queue time can run out before day 1 goes out. The emails this
// journey queued are found in its reconstructed context (each email step's output
// carries its message id); the delay then waits, re-checking at most
// sendRecheckIntervalAfter apart (sooner when the delay itself is shorter), until the
// newest of them has gone out — or is known never to. Once the newest email has
// gone out, the delay stays on this node until sent_at + duration is due, so the
// pass that resolves the delay — and judges what became of that email — is this
// node's own.
type DelayNodeExecutor struct {
	messageHistoryRepo domain.MessageHistoryRepository
	emailQueueRepo     domain.EmailQueueRepository
	logger             logger.Logger
}

// NewDelayNodeExecutor creates a new delay node executor. A nil repository means the
// delay cannot look any send up and counts from now, exactly as delays without an
// email step before them always have. A nil logger silences the stuck-processing
// warning alone.
func NewDelayNodeExecutor(messageHistoryRepo domain.MessageHistoryRepository, emailQueueRepo domain.EmailQueueRepository, log logger.Logger) *DelayNodeExecutor {
	return &DelayNodeExecutor{
		messageHistoryRepo: messageHistoryRepo,
		emailQueueRepo:     emailQueueRepo,
		logger:             log,
	}
}

// NodeType returns the node type this executor handles
func (e *DelayNodeExecutor) NodeType() domain.NodeType {
	return domain.NodeTypeDelay
}

// Execute processes a delay node
func (e *DelayNodeExecutor) Execute(ctx context.Context, params NodeExecutionParams) (*NodeExecutionResult, error) {
	// Parse config
	config, err := parseDelayNodeConfig(params.Node.Config)
	if err != nil {
		return nil, fmt.Errorf("invalid delay node config: %w", err)
	}

	// Calculate scheduled time
	var duration time.Duration
	switch config.Unit {
	case "minutes":
		duration = time.Duration(config.Duration) * time.Minute
	case "hours":
		duration = time.Duration(config.Duration) * time.Hour
	case "days":
		duration = time.Duration(config.Duration) * 24 * time.Hour
	default:
		return nil, fmt.Errorf("invalid delay unit: %s", config.Unit)
	}

	now := time.Now().UTC()

	// The emails this journey has queued so far. Without one before the delay —
	// trigger -> delay, or a branch path that took no email — or without the
	// repositories to ask about them, the delay counts from now, exactly as before.
	messageIDs := journeyEmailMessageIDs(params.ExecutionContext)
	if len(messageIDs) == 0 || e.messageHistoryRepo == nil || e.emailQueueRepo == nil ||
		params.Automation == nil || params.Contact == nil {
		scheduledAt := now.Add(duration)
		return &NodeExecutionResult{
			NextNodeID:  params.Node.NextNodeID,
			ScheduledAt: &scheduledAt,
			Status:      domain.ContactAutomationStatusActive,
			Output: buildNodeOutput(domain.NodeTypeDelay, map[string]interface{}{
				"delay_duration": config.Duration,
				"delay_unit":     config.Unit,
				"delay_until":    scheduledAt,
			}),
		}, nil
	}

	base, delayFrom, fallbackReason, waited, wait, newest, err := e.sendBase(ctx, params, messageIDs, now)
	if err != nil {
		return nil, err
	}
	if wait {
		// The journey's newest email has not left the queue: stay on this node and
		// look again shortly — no later than the delay could first be due (the send
		// cannot happen before now, so that is now + duration) and no oftener than
		// the backed-off re-check interval. This pass has done nothing worth a
		// journey-history entry, so it is not logged; the pass that resolves the wait
		// writes the one.
		recheckAfter := min(sendRecheckIntervalAfter(waited), duration)
		recheckAt := now.Add(recheckAfter)
		self := params.Node.ID
		return &NodeExecutionResult{
			NextNodeID:  &self,
			ScheduledAt: &recheckAt,
			Status:      domain.ContactAutomationStatusActive,
			SuppressLog: true,
			Output: buildNodeOutput(domain.NodeTypeDelay, map[string]interface{}{
				"delay_duration": config.Duration,
				"delay_unit":     config.Unit,
				"delay_from":     "waiting_for_send",
				"recheck_at":     recheckAt,
			}),
		}, nil
	}

	scheduledAt := base.Add(duration)
	dueNow := !scheduledAt.After(now)

	// The delay counts from a send that has gone out and is not yet due: stay on
	// this node until it is due, exactly as a delay waiting for the send does.
	// Scheduling the advance on the next node hands the journey to it at the due
	// time without this node ever running again — and what became of the email is
	// judged when the delay is due, here (a bounce usually arrives minutes after
	// the send, long before the delay is due). The waiting pass writes no
	// node-execution row; the pass that resolves the delay writes the one.
	if !dueNow && delayFrom == "sent_at" {
		self := params.Node.ID
		return &NodeExecutionResult{
			NextNodeID:  &self,
			ScheduledAt: &scheduledAt,
			Status:      domain.ContactAutomationStatusActive,
			SuppressLog: true,
			Output: buildNodeOutput(domain.NodeTypeDelay, map[string]interface{}{
				"delay_duration": config.Duration,
				"delay_unit":     config.Unit,
				"delay_from":     "waiting_until_due",
				"sent_at":        base,
				"delay_until":    scheduledAt,
			}),
		}, nil
	}
	if dueNow {
		scheduledAt = now
	}

	// The delay is due: before it advances, look at what became of the newest email.
	// A bounce usually arrives minutes after the send, so the outcome is judged now,
	// not when the delay started. A rejection that follows the sender or the mail's
	// content is answered here — a retry from another sender of the step's pool, or
	// a hold for the sender-side classes — and everything else advances exactly as
	// it would have, a content rejection carrying its mark on the pass that judges
	// it, retry or advance.
	var rejectMark map[string]interface{}
	if dueNow && delayFrom == "sent_at" {
		decided, mark, handled := e.senderRejectDecision(params, newest, now)
		if handled {
			return decided, nil
		}
		rejectMark = mark
	}

	output := map[string]interface{}{
		"delay_duration": config.Duration,
		"delay_unit":     config.Unit,
		"delay_from":     delayFrom,
		"delay_until":    scheduledAt,
	}
	if delayFrom == "sent_at" {
		output["sent_at"] = base
	}
	if fallbackReason != "" {
		output["fallback_reason"] = fallbackReason
	}
	for field, value := range rejectMark {
		output[field] = value
	}

	return &NodeExecutionResult{
		NextNodeID:  params.Node.NextNodeID,
		ScheduledAt: &scheduledAt,
		Status:      domain.ContactAutomationStatusActive,
		Output:      buildNodeOutput(domain.NodeTypeDelay, output),
	}, nil
}

// journeyEmailMessageIDs collects the message ids of the email steps this journey has
// completed, from the context the executor reconstructs from its node executions:
// each email step's output carries the message id of the email it queued. The ids
// name exactly this journey's emails, so a contact re-enrolled in the same automation
// waits on the new run's send, not the old one's.
func journeyEmailMessageIDs(executionContext map[string]interface{}) []string {
	var ids []string
	for _, output := range executionContext {
		nodeOutput, ok := output.(map[string]interface{})
		if !ok || nodeOutput["node_type"] != string(domain.NodeTypeEmail) {
			continue
		}
		if id, ok := nodeOutput["message_id"].(string); ok && id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// sendBase works out what a delay following email steps counts from. wait says the
// journey's newest email is still making its way out of the queue and the caller
// should look again later; waited is then how long the journey has been waiting on
// that send, which the re-check interval backs off against. Otherwise base is the
// moment the newest email was handed to the provider (delayFrom "sent_at"), or now
// when none of them will ever be sent (delayFrom "now", with fallbackReason saying
// why: send_failed, no_send_record or stuck_processing); newest is then the record
// of that newest sent email, for the caller to judge its outcome, and nil when
// there is none.
func (e *DelayNodeExecutor) sendBase(ctx context.Context, params NodeExecutionParams, messageIDs []string, now time.Time) (base time.Time, delayFrom string, fallbackReason string, waited time.Duration, wait bool, newest *domain.MessageHistory, err error) {
	sent, err := e.messageHistoryRepo.GetSendTimes(ctx, params.WorkspaceID, messageIDs)
	if err != nil {
		return time.Time{}, "", "", 0, false, nil, fmt.Errorf("failed to get the send times of the journey's emails: %w", err)
	}
	// A history row exists only after an attempt: sent_at is stamped just before the
	// provider call, and failed_at is set when the attempt failed. A message counts
	// as sent when its attempt did not fail and no queue row is held for it any more.
	failed := make(map[string]bool, len(sent))
	for _, message := range sent {
		failed[message.ID] = message.FailedAt != nil
	}

	// The queue holds rows for every journey of this contact in this automation, so
	// only the ones this journey queued are this delay's business.
	journeyMessages := make(map[string]bool, len(messageIDs))
	for _, id := range messageIDs {
		journeyMessages[id] = true
	}
	queued, err := e.emailQueueRepo.GetBySourceAndContact(ctx, params.WorkspaceID,
		domain.EmailQueueSourceAutomation, params.Automation.ID, params.Contact.ContactEmail)
	if err != nil {
		return time.Time{}, "", "", 0, false, nil, fmt.Errorf("failed to get the queued emails of the journey: %w", err)
	}

	// A row is stuck when it still says processing but has not been touched for longer
	// than stuckProcessingLimit: the worker that claimed it is gone, and waiting on it
	// would hang the journey. The warning names the entry and the workspace, never an
	// address.
	var stuckEntry *domain.EmailQueueEntry
	for _, entry := range queued {
		if !journeyMessages[entry.MessageID] {
			continue
		}
		if entry.Status == domain.EmailQueueStatusProcessing &&
			now.Sub(entry.UpdatedAt) > stuckProcessingLimit {
			stuckEntry = entry
			continue
		}
		// 'failed' splits on the retry date, as GetSourceCounts splits it: a row that
		// has been given up on carries none. Every other state — pending, paused,
		// processing, failed with a retry, and cancelled (EmailQueueStatusCancelled, what a
		// release turned the queued email of a player who self-excluded or was disabled
		// into) — reads as still coming, and sending is slow enough that there is no time
		// cap on waiting for it. That is wanted for cancelled: the journey of an excluded
		// player stays parked here, on purpose, and no later email of the flow is queued
		// for them.
		live := entry.Status != domain.EmailQueueStatusFailed || entry.NextRetryAt != nil
		if !live {
			continue
		}
		return time.Time{}, "", "", now.Sub(entry.CreatedAt), true, nil, nil
	}
	if stuckEntry != nil {
		if e.logger != nil {
			e.logger.WithFields(map[string]interface{}{
				"workspace_id": params.WorkspaceID,
				"entry_id":     stuckEntry.ID,
			}).Warn("Delay no longer waits on an email stuck in processing: counting from now")
		}
		return now, "now", "stuck_processing", 0, false, nil, nil
	}

	var latest time.Time
	var newestRecord *domain.MessageHistory
	for _, message := range sent {
		if failed[message.ID] || queuedFor(message.ID, queued) {
			continue
		}
		if message.SentAt.After(latest) {
			latest = message.SentAt
			newestRecord = message
		}
	}
	if !latest.IsZero() {
		return latest, "sent_at", "", 0, false, newestRecord, nil
	}

	if fallbackReason == "" {
		if len(sent) > 0 || len(queued) > 0 {
			// An attempt was made, or a row is still held: the email is known not to
			// be coming (given up on), rather than simply unrecorded.
			fallbackReason = "send_failed"
		} else {
			fallbackReason = "no_send_record"
		}
	}
	return now, "now", fallbackReason, 0, false, nil, nil
}

// queuedFor says whether a queue row is still held for message id, in any state.
func queuedFor(messageID string, queued []*domain.EmailQueueEntry) bool {
	for _, entry := range queued {
		if entry.MessageID == messageID {
			return true
		}
	}
	return false
}

// senderRejectDecision answers the bounce of the journey's newest email at the
// moment the delay is due to advance, reading each class's behaviour from
// domain.ClassifyBounceReason rather than its name. handled says the delay did not advance
// and the returned result is the journey's next step; a class whose behaviour
// retries gets that answer — the content class too, which never holds: once its
// one retry is spent (or there is no pool, or the step that sent the email
// cannot be found) it returns its mark for the advancing pass to carry — and
// everything else leaves the delay to advance exactly as before.
//
// A rejection that follows the sender, not the mailbox, makes the email worth
// one retry from another sender of the step's pool: the journey is sent back
// to the email step that queued it, with the rejected sender's address kept in the
// journey's context for the step to leave out of its pool — a content rejection
// also marks its retry as one, so the step prefers a sender on another sender
// domain (the owner's ruling: kp1's Gmail "unsolicited" and HM08 rejections are
// domain-driven, and the same template lands from kp2). The step's position in
// the flow is no part of it: the first email of a flow (day 1, directly after
// the trigger) is retried exactly the same way, because the delay only names
// the step to go back to. Exactly one retry per email step per journey, derived
// from the journey's own executions (the retried
// send's output carries sender_reject_retry). A sender-side class without a
// pool to pick from, after
// that one retry, or when the step that sent the email cannot be found, the
// journey is held on this node instead and re-checked hourly — holding never sends
// — with delay_from "held_sender_reject" and the rejection's details in the
// output, which is how a checker counts held journeys (the alerting itself lives
// in the CRM, not here).
//
// KNOWN LIMIT: a rejection is only ever judged here, at a DELAY node, when the
// delay behind an email step is due. A pooled email step with no delay behind it
// — the last node of a flow, or one followed directly by another email, a filter
// or a condition — is never judged, so its rejected email is never retried and
// the journey moves on as it always did. The sequence emails of a cold flow
// (email, wait, email, wait, ...) are covered except their final one. To find
// the steps affected, list the active automations' pooled email nodes whose
// next node is not a delay (the SQL is in BUILDER-REPORT.md round 7).
func (e *DelayNodeExecutor) senderRejectDecision(params NodeExecutionParams, newest *domain.MessageHistory, now time.Time) (*NodeExecutionResult, map[string]interface{}, bool) {
	if newest == nil || newest.BouncedAt == nil {
		return nil, nil, false
	}
	reason := ""
	if newest.StatusInfo != nil {
		reason = *newest.StatusInfo
	}
	class, behaviour := domain.ClassifyBounceReason(reason)
	if !behaviour.Retry {
		return nil, nil, false
	}
	matched := class

	emailNodeID := emailNodeIDForMessage(params.ExecutionContext, newest.ID)
	canRetry := emailNodeID != "" &&
		!emailStepAlreadyRetriedForSenderReject(params.ExecutionContext, emailNodeID) &&
		e.emailStepHasSenderPool(params, emailNodeID)

	// A content rejection never holds the journey: with no step to retry, no pool
	// or the one retry spent, it advances carrying the content mark, so a
	// log-tier check can read "content rejected: N (template X)" off the delay's
	// own output.
	if behaviour.LogAsContent && !canRetry {
		return nil, contentRejectionMark(params, newest), false
	}

	output := map[string]interface{}{
		"delay_unit": delayUnitOf(params.Node.Config),
		"delay_from": "held_sender_reject",
	}
	if duration := delayDurationOf(params.Node.Config); duration != 0 {
		output["delay_duration"] = duration
	}
	for field, value := range senderRejectionOutputFields(newest, matched) {
		output[field] = value
	}

	if canRetry {
		output["delay_from"] = "retry_sender_reject"
		output["retry_email_node"] = emailNodeID
		// The rejected sender's address travels in the journey's context, which the
		// executor stores with this result; the step drops it once it has queued.
		// A content rejection marks its retry as one, for the step to prefer a
		// sender on another sender domain, and its retry pass carries the content
		// mark for a log-tier count.
		if params.Contact != nil {
			if params.Contact.Context == nil {
				params.Contact.Context = map[string]interface{}{}
			}
			if newest.ChannelOptions != nil {
				params.Contact.Context[senderRejectExcludeKey(emailNodeID)] = newest.ChannelOptions.FromAddress
			}
			if behaviour.LogAsContent {
				params.Contact.Context[senderRejectContentKey(emailNodeID)] = true
				for field, value := range contentRejectionMark(params, newest) {
					output[field] = value
				}
			}
		}
		back := emailNodeID
		return &NodeExecutionResult{
			NextNodeID: &back,
			Status:     domain.ContactAutomationStatusActive,
			Output:     buildNodeOutput(domain.NodeTypeDelay, output),
		}, nil, true
	}

	// Held: stay on this node and look again in an hour, on the same re-check path
	// a waiting delay uses. The first hold is a pass worth a history entry; an
	// hourly look that finds the journey held exactly as it left it is not.
	recheckAt := now.Add(sendRecheckIntervalAfter(time.Hour))
	self := params.Node.ID
	return &NodeExecutionResult{
		NextNodeID:  &self,
		ScheduledAt: &recheckAt,
		Status:      domain.ContactAutomationStatusActive,
		SuppressLog: delayAlreadyHeldForSenderReject(params.ExecutionContext, params.Node.ID),
		Output:      buildNodeOutput(domain.NodeTypeDelay, output),
	}, nil, true
}

// contentRejectionMark is what a delay's pass records when the newest
// email was rejected as content — the retry it answers with, or the advance
// once that retry is spent: that it was, the template that was rejected
// (read off the email step's own output) and the message that carried it, so a
// log-tier check can count "content rejected: N (template X)" per day. The
// alerting itself lives in the CRM, not here.
func contentRejectionMark(params NodeExecutionParams, newest *domain.MessageHistory) map[string]interface{} {
	mark := map[string]interface{}{
		"content_rejected": true,
		"message_id":       newest.ID,
	}
	if emailNodeID := emailNodeIDForMessage(params.ExecutionContext, newest.ID); emailNodeID != "" {
		if output, _ := params.ExecutionContext[emailNodeID].(map[string]interface{}); output != nil {
			if templateID, _ := output["template_id"].(string); templateID != "" {
				mark["template_id"] = templateID
			}
		}
	}
	return mark
}

// emailStepHasSenderPool says whether the automation's email node nodeID is
// configured with a sender pool, without which a retry would send the same mail
// from the same sender again. A config that does not decode answers false: the
// step would fail its own validation anyway.
func (e *DelayNodeExecutor) emailStepHasSenderPool(params NodeExecutionParams, nodeID string) bool {
	node := params.Automation.GetNodeByID(nodeID)
	if node == nil {
		return false
	}
	config, err := parseEmailNodeConfig(node.Config)
	if err != nil {
		return false
	}
	return config.SenderPool != nil
}

// delayDurationOf reads a delay node's duration out of its config for the output
// of a sender-reject pass, or 0 when it does not decode (which Execute would have
// refused before reaching this point).
func delayDurationOf(config map[string]interface{}) int {
	if duration, ok := config["duration"].(float64); ok {
		return int(duration)
	}
	return 0
}

// delayUnitOf reads a delay node's unit out of its config for the output of a
// sender-reject pass, or "" when it does not decode.
func delayUnitOf(config map[string]interface{}) string {
	if unit, ok := config["unit"].(string); ok {
		return unit
	}
	return ""
}

// delayAlreadyHeldForSenderReject says whether the delay's latest logged pass
// already held the journey for a sender-side rejection, so an hourly re-check that
// finds nothing changed is not written to the journey's history.
func delayAlreadyHeldForSenderReject(executionContext map[string]interface{}, delayNodeID string) bool {
	output, _ := executionContext[delayNodeID].(map[string]interface{})
	if output == nil {
		return false
	}
	return output["delay_from"] == "held_sender_reject"
}

// parseDelayNodeConfig parses delay node configuration from map
func parseDelayNodeConfig(config map[string]interface{}) (*domain.DelayNodeConfig, error) {
	data, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal config: %w", err)
	}

	var c domain.DelayNodeConfig
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}

	if err := c.Validate(); err != nil {
		return nil, err
	}

	return &c, nil
}

// EmailNodeExecutor executes email nodes
type EmailNodeExecutor struct {
	emailQueueRepo  domain.EmailQueueRepository
	templateRepo    domain.TemplateRepository
	workspaceRepo   domain.WorkspaceRepository
	listRepo        domain.ListRepository
	contactListRepo domain.ContactListRepository
	apiEndpoint     string
	logger          logger.Logger

	// senderDomainRepo is optional; when set, the pool pick asks each sender's domain the one
	// eligibility question (poolSenderEligibility, domain.CheckSenderEligibility) before it
	// picks: a held domain's senders are never picked, and a domain over its day cap's
	// senders are left for a round that can send them. Without it the pick is what it always
	// was. Injected via SetSenderDomainRepo, the same way the queue worker's is.
	senderDomainRepo domain.SenderDomainRepository

	// sendDecisionShadow is optional; when set, and the workspace's comparison of the send decision is on, the pool pick
	// tells it which senders it found free and which not (poolShadow). It changes nothing the pick does. Injected via
	// SetSendDecisionShadow.
	sendDecisionShadow domain.SendDecisionPoolShadow

	// sendCounts keeps, for sendCountsTTL, how many sends each sender domain made in the day, by
	// workspace and domain: the pick asks a count, never the day's rows, and a pool of senders
	// asked once a contact would otherwise count the same day for every contact of a big
	// enrolment. The states are never cached: a hold stops the very next pick.
	sendCountsMu sync.Mutex
	sendCounts   map[string]cachedSendCount
	// now is the clock the counts' cache reads; the zero value is time.Now.
	now func() time.Time

	// blockedSenderWarned keeps the warning about a sender that cannot send marketing email to
	// once per automation, template and sender instead of once per contact
	blockedSenderWarned logger.Once

	// stickyWaits remembers, for each automation, step and sender, the sender domain a sticky wait was said
	// for (the key is stickyOwnerKey), so that its end can still be said when the sender is no longer there to
	// name its domain: blocked for marketing, or its integration switched off. It is bounded and its entry goes
	// when the wait ends.
	stickyWaits stickyWaitMemory

	// randIntn returns a random number from 0 to n-1, for the random mode of a sender pool; the
	// zero value uses math/rand
	randIntn func(n int) int
}

// sendCountsTTL is how long the day's send count of a sender domain, as the pool pick asked it,
// is kept for the next pick of the workspace. The count only chooses among senders; the cap itself
// is enforced where it always was, by the throttle's domain bucket, which counts every send exactly,
// so a count up to this much behind can let the pick favour a sender that is about to be capped (its
// rows then wait in the queue) and never lets a send past its cap.
const sendCountsTTL = domain.SenderPoolCountsTTL

// cachedSendCount is one sender domain's count of the day's sends and when it was read.
type cachedSendCount struct {
	count int
	at    time.Time
}

// sendCountsFor answers how many sends each of the domains made in the day behind now, from the
// cache when the workspace's count of that domain is younger than sendCountsTTL, and otherwise from
// ONE grouped count of the database for every domain that is stale or unknown. A domain that sent
// nothing counts 0 and is cached as such. When wantReadAt is set it also answers when each count was read (the moment of the read for a fresh one, the
// cache entry's for a kept one), which the comparison of the send decision uses to say how far behind the limit's own count the pool's can be; with the
// comparison off the map is nil and nothing of it is made or filled.
func (e *EmailNodeExecutor) sendCountsFor(ctx context.Context, workspaceID string, names []string, wantReadAt bool) (map[string]int, map[string]time.Time, error) {
	now := time.Now()
	if e.now != nil {
		now = e.now()
	}
	counts := make(map[string]int, len(names))
	var readAt map[string]time.Time
	if wantReadAt {
		readAt = make(map[string]time.Time, len(names))
	}
	var stale []string

	e.sendCountsMu.Lock()
	for _, name := range names {
		if hit, ok := e.sendCounts[workspaceID+"/"+name]; ok && now.Sub(hit.at) < sendCountsTTL {
			counts[name] = hit.count
			if wantReadAt {
				readAt[name] = hit.at
			}
			continue
		}
		stale = append(stale, name)
	}
	e.sendCountsMu.Unlock()
	if len(stale) == 0 {
		return counts, readAt, nil
	}

	read, err := e.senderDomainRepo.SendCountsSince(ctx, workspaceID, stale, now.Add(-domain.SenderDomainCapWindow))
	if err != nil {
		return nil, nil, err
	}
	e.sendCountsMu.Lock()
	if e.sendCounts == nil {
		e.sendCounts = make(map[string]cachedSendCount)
	}
	for _, name := range stale {
		counts[name] = read[name]
		if wantReadAt {
			readAt[name] = now
		}
		e.sendCounts[workspaceID+"/"+name] = cachedSendCount{count: read[name], at: now}
	}
	e.sendCountsMu.Unlock()
	return counts, readAt, nil
}

// SetSenderDomainRepo injects the sender domain repository whose states and caps the pool
// pick asks. Without it the pick sends as it always did.
func (e *EmailNodeExecutor) SetSenderDomainRepo(repo domain.SenderDomainRepository) {
	e.senderDomainRepo = repo
}

// SetSendDecisionShadow gives the pool pick the comparison of the send decision to tell its answers to. With none, or while the
// workspace's rule is off, nothing is called beyond its Enabled.
func (e *EmailNodeExecutor) SetSendDecisionShadow(shadow domain.SendDecisionPoolShadow) {
	e.sendDecisionShadow = shadow
}

// senderPoolPickKey is the key, in the context of a contact's journey, under which the sender a
// sequential pool took a turn for is kept until the step has queued its email.
func senderPoolPickKey(nodeID string) string {
	return "sender_pool_pick:" + nodeID
}

// poolNoneCanSendKey is the key, once for each automation and step, of the wait of a step whose sender
// pool has nobody to send: said when it starts (warnPoolNoneCanSend), and once more when it is over. A
// pool with group-limited entries is one pool for each recipient group (poolForRecipientGroup), so its
// wait is kept for each group: the Microsoft part of a pool can have nobody left while the Gmail part
// sends, and a Gmail recipient's send must not say the Microsoft wait is over.
func poolNoneCanSendKey(params NodeExecutionParams, pool *domain.SenderPool) string {
	key := params.WorkspaceID + "/" + params.Automation.ID + "/" + params.Node.ID + "/pool-none-can-send"
	if pool != nil && poolForRecipientGroup(pool, params.ContactData.Email) != pool {
		key += "/" + string(domain.DestinationGroupOf(params.ContactData.Email))
	}
	return key
}

// warnPoolNoneCanSend says, once for each automation and step (and recipient group, for a pool with
// group-limited entries) instead of once per contact, that nobody in the step's sender pool can send
// marketing email, so the step waits and looks again later.
func (e *EmailNodeExecutor) warnPoolNoneCanSend(params NodeExecutionParams, pool *domain.SenderPool) {
	if !e.blockedSenderWarned.First(poolNoneCanSendKey(params, pool)) {
		return
	}
	fields := map[string]interface{}{
		"workspace_id":  params.WorkspaceID,
		"automation_id": params.Automation.ID,
		"node_id":       params.Node.ID,
	}
	if pool != nil && poolForRecipientGroup(pool, params.ContactData.Email) != pool {
		fields["destination_group"] = domain.DestinationGroupOf(params.ContactData.Email)
	}
	e.logger.WithFields(fields).Warn("No sender of the sender pool can send marketing email; the step waits and looks again later, it does not send from the template's sender or the default sender")
}

// heldEmailStep is the answer of an email step that waits on itself and looks again after
// heldStepRecheckInterval, for the reason named: the journey is held, never failed. A look that finds
// the step held for the same reason as the pass before it is not written to the history again
// (emailStepAlreadyHeldFor).
func heldEmailStep(params NodeExecutionParams, templateID, reason string) *NodeExecutionResult {
	self := params.Node.ID
	recheckAt := time.Now().UTC().Add(heldStepRecheckInterval)
	return &NodeExecutionResult{
		NextNodeID:  &self,
		ScheduledAt: &recheckAt,
		Status:      domain.ContactAutomationStatusActive,
		SuppressLog: emailStepAlreadyHeldFor(params.ExecutionContext, params.Node.ID, reason),
		Output: buildNodeOutput(domain.NodeTypeEmail, map[string]interface{}{
			"template_id": templateID,
			"skipped":     true,
			"skip_reason": reason,
		}),
	}
}

// pickPoolSender returns the sender override an email step with a sender pool sends this contact's
// email with: the one the pool picks (a sequential pool takes its next turn, which the database
// keeps), or, when no sender of the pool can send marketing email any more, the wait
// sender_pool_none_can_send: the pool replaces the step's own sender, and the template's sender and
// the default sender of the integration are no answer for a pool that has nobody to send. A pool
// sender that cannot send is skipped and the weights of the others carry on in proportion. Each is
// logged once for each automation and step instead of once per contact. Before the pick the pool is
// narrowed to the entries that may serve the recipient's mailbox provider (poolForRecipientGroup);
// when no entry serves it the whole pool sends, which is said once per automation, step and group,
// and which waits like any pool when the whole pool cannot send either. A pool with group-limited
// entries keeps its sequential turns for each group (AutomationSenderPoolGroupScope), the whole-pool
// fallback of a group included; a pool without them keeps the one position of the step, as ever.
//
// excludeAddress, when not empty, is a sender this send must not use — the sender a recipient
// rejected on the step's previous send, whose address the delay node kept in the journey's context.
// That sender is skipped like one that cannot send. When it leaves no other sender of the pool, the
// pick answers starved instead of falling back to the template's sender: re-sending the same mail
// through the sender it was rejected for (or the one behind it) is what the retry exists to avoid,
// so the caller holds the journey rather than send.
//
// preferOtherDomain, when true, is the content rejection's retry: the rejection followed the mail's
// sending domain, so the pick prefers a sender on a DIFFERENT sender domain than the rejected one
// when the pool has one, and falls back to any other sender when it does not.
//
// A sender whose domain cannot send now — it is held, whoever holds it, or its day cap is spent
// (domain.CheckSenderEligibility, read once for the pick by poolSenderEligibility) — is skipped
// like one that cannot send marketing email, and the weights of the others carry on. A pool left
// with no sender that may send answers wait instead of falling back to the template's sender: the
// template's sender can sit on the same held domain the pool was held for, so it is no answer.
// The caller then holds the journey for a later re-check, which never fails it.
//
// A sticky pool that says when_full "wait" does not move a recipient off their own sender for a
// domain that cannot send now: the recipient's first sticky position is read against every configured
// entry (ResolvedSenderPool.StickyOwner), and when that sender is out ONLY for its domain (held, or its
// day cap spent), the pick answers sticky_sender_held or sticky_sender_full, though the pool has other
// senders to send with, and the caller holds the journey for the hourly look. A sender that is out for
// any other reason (gone, blocked for marketing, its integration switched off) places the recipient
// among the others as it always did, and so does a sender-reject retry, whose point is another sender.
//
// A step whose email could not be queued is tried again, up to three times, and each try would take
// another turn. So the turn is taken once for each contact's journey and step: the sender it picked is
// kept in the journey's context, which the executor stores whether the step succeeds or fails, and a
// try that finds it there, with that sender still live in the pool, sends with it and takes no turn.
// The email's queueing clears it (forgetPoolPick). Only the journey of a contact whose step never
// succeeds, or a crash between the pick and the store, loses a turn, which is one turn of the sequence.
func (e *EmailNodeExecutor) pickPoolSender(ctx context.Context, params NodeExecutionParams, emailProvider *domain.EmailProvider, integrationID string, router domain.SenderRouter, pool *domain.SenderPool, excludeAddress string, preferOtherDomain bool) (senderID string, wait string, err error) {
	key := params.WorkspaceID + "/" + params.Automation.ID + "/" + params.Node.ID
	fields := func(extra map[string]interface{}) map[string]interface{} {
		extra["workspace_id"] = params.WorkspaceID
		extra["automation_id"] = params.Automation.ID
		extra["node_id"] = params.Node.ID
		return extra
	}
	group := domain.DestinationGroupOf(params.ContactData.Email)
	limited := poolForRecipientGroup(pool, params.ContactData.Email)
	// A pool with group-limited entries is one pool for each group, which takes its turns from
	// its own scope below; a pool without them is the one pool it always was.
	grouped := limited != pool
	if limited == nil {
		// No entry of the pool serves the recipient's group: the whole pool carries on rather
		// than the send failing, which is said once per automation, step and group.
		if e.blockedSenderWarned.First(key + "/pool-group-empty/" + string(group)) {
			e.logger.WithFields(fields(map[string]interface{}{"destination_group": group})).
				Warn("No sender of the sender pool serves the recipient's mailbox provider, sending from the whole pool")
		}
		limited = pool
	}
	// The one eligibility question of each sender of the pool — may its domain send now,
	// and how many today — read once for the pick (poolSenderEligibility). A sender the
	// answer does not know is eligible: its domain has no record, or its answer could not
	// be read, which the helper says its own way. The pick's usability below asks it
	// after the route.
	eligibility, reads := e.poolSenderEligibility(ctx, params, emailProvider, integrationID, router, limited)
	e.poolShadow(params.WorkspaceID, emailProvider, integrationID, router, limited, eligibility, reads)
	// The senders of a switched-off integration are left out of the pick as a held
	// domain's are, and for the same reading of the route: the integration the route
	// names says itself whether it may send now.
	senderIntegrationOff := func(senderID string) bool {
		route, routeErr := router.ResolveSenderRoute(emailProvider, integrationID, senderID, "")
		return routeErr == nil && !route.SendingEnabled
	}
	routeUsable := func(senderID string) bool {
		route, routeErr := router.ResolveSenderRoute(emailProvider, integrationID, senderID, "")
		return routeErr == nil && !route.Blocked && (excludeAddress == "" || !sameAddress(route.Sender.Email, excludeAddress))
	}
	usable := func(senderID string) bool {
		if !routeUsable(senderID) {
			return false
		}
		if senderIntegrationOff(senderID) {
			return false
		}
		answer, known := eligibility[senderID]
		if known && !answer.Eligible {
			return false
		}
		return true
	}
	resolved := domain.ResolveSenderPool(limited, usable)
	if preferOtherDomain && excludeAddress != "" && resolved.LiveCount() > 0 {
		// The content rejection followed the mail's sending domain: prefer a sender
		// on another domain. When the pool has none, the exclusion-only resolution
		// stands and any other sender sends.
		rejectedDomain := senderDomainOf(excludeAddress)
		otherDomain := domain.ResolveSenderPool(limited, func(senderID string) bool {
			if !usable(senderID) {
				return false
			}
			route, _ := router.ResolveSenderRoute(emailProvider, integrationID, senderID, "")
			return senderDomainOf(route.Sender.Email) != rejectedDomain
		})
		if otherDomain.LiveCount() > 0 {
			resolved = otherDomain
		}
	}
	// when_full "wait": a sticky recipient whose own sender is out only for its domain waits for
	// it. A retry (excludeAddress, preferOtherDomain) wants another sender and moves as always.
	stickyWait := excludeAddress == "" && !preferOtherDomain && limited.WaitsWhenFull()
	if stickyWait {
		// The recipient's own sender, out of the pick or not. Only a sender that can send
		// marketing email through an integration that is on, and whose domain says no, is waited
		// for: gone, blocked and switched off place the recipient among the others, as ever.
		if owner := resolved.StickyOwner(params.WorkspaceID, params.ContactData.Email); owner >= 0 {
			ownerID := limited.Senders[owner].SenderID
			ownerKey := stickyOwnerKey(key, ownerID)
			route, routeErr := router.ResolveSenderRoute(emailProvider, integrationID, ownerID, "")
			if routeErr != nil || route.Blocked || !route.SendingEnabled {
				// The sender is not there to wait for, so its people move; a wait that was said
				// for it is over, and the domain it was said for is the one remembered.
				e.endStickyWait(fields, key, ownerKey, "", ownerID)
			} else {
				// Said once for each automation, step and sender domain when the wait starts, and
				// once when a recipient of that domain no longer waits, never for each contact.
				ownerDomain := domain.SenderDomainOfEmail(route.Sender.Email)
				answer, known := eligibility[ownerID]
				if known && !answer.Eligible {
					reason := "sticky_sender_full"
					if answer.Held {
						reason = "sticky_sender_held"
					}
					e.stickyWaits.remember(ownerKey, ownerDomain)
					if e.blockedSenderWarned.First(stickyWaitKey(key, ownerDomain)) {
						e.logger.WithFields(fields(map[string]interface{}{"sender_id": ownerID, "sender_domain": ownerDomain, "reason": answer.Reason, "skip_reason": reason})).
							Warn("The sender of a sticky pool cannot send now, its domain is held or over its day cap; the people of that sender wait for it and the step looks again later")
					}
					return "", reason, nil
				}
				// A read that failed says nothing of the domain: it is not a recovery, and the wait
				// stays said until a pick that could read the domain finds it free.
				if reads.answered(ownerDomain) {
					e.endStickyWait(fields, key, ownerKey, ownerDomain, ownerID)
				}
			}
		}
	}
	// A sender-reject retry skips senders for a reason that is not the pool's
	// configuration (the rejected address), so its skipping is not warned: the
	// warning would say marketing email where the truth is a rejection.
	if excludeAddress == "" {
		for _, senderID := range resolved.Skipped() {
			// A sender skipped for its domain — held, or over its day cap — is said
			// differently from one that cannot send marketing email: the pool carrying
			// on around a held domain is the point of the hold, not a misconfiguration.
			// A pool that waits for it carries on around nothing: its people wait, and
			// the wait above says so.
			if answer, known := eligibility[senderID]; known && !answer.Eligible {
				if !stickyWait && e.blockedSenderWarned.First(key+"/pool-domain-not-eligible/"+senderID) {
					e.logger.WithFields(fields(map[string]interface{}{"sender_id": senderID, "reason": answer.Reason})).
						Warn("Sender of the sender pool cannot send now, its domain is held or over its day cap; skipping it and sharing its volume among the others")
				}
				continue
			}
			// So is one skipped for its integration being switched off: the pool
			// carrying on around a stopped provider is the point of the switch.
			if senderIntegrationOff(senderID) {
				if e.blockedSenderWarned.First(key + "/pool-integration-off/" + senderID) {
					e.logger.WithFields(fields(map[string]interface{}{"sender_id": senderID})).
						Warn("Sender of the sender pool cannot send now, its integration is switched off; skipping it and sharing its volume among the others")
				}
				continue
			}
			if e.blockedSenderWarned.First(key + "/pool-skipped/" + senderID) {
				e.logger.WithFields(fields(map[string]interface{}{"sender_id": senderID})).
					Warn("Sender of the sender pool cannot send marketing email, skipping it and sharing its volume among the others")
			}
		}
	}
	if resolved.LiveCount() == 0 {
		// The senders that could serve this send (marketing mail, and not the rejected
		// one on a retry), held back only because their domains cannot send now: every
		// domain of the pool is held or over its day cap, and the template's sender is
		// no answer either — it can sit on the very domain the hold is on. The step
		// waits and looks again later, and the caller holds the journey rather than
		// fails it. This is asked before the sender-reject starvation below, so a retry
		// whose other senders are only held waits: it is not out of senders, and a
		// content rejection's one retry is not spent on a send that cannot happen yet.
		if domain.ResolveSenderPool(limited, routeUsable).LiveCount() > 0 {
			// Which of the two waits it is says what would resume it: a sender whose
			// integration is switched off names the switch, everything else names the
			// domains.
			anyOff := false
			for _, entry := range limited.Senders {
				if resolved.Has(entry.SenderID) || !routeUsable(entry.SenderID) {
					continue
				}
				if senderIntegrationOff(entry.SenderID) {
					anyOff = true
					break
				}
			}
			if anyOff {
				if excludeAddress == "" && e.blockedSenderWarned.First(key+"/pool-integration-off") {
					e.logger.WithFields(fields(map[string]interface{}{})).
						Warn("No sender of the sender pool may send now, an integration it needs is switched off; the step waits and looks again later")
				}
				return "", "integration_off", nil
			}
			if excludeAddress == "" && e.blockedSenderWarned.First(key+"/pool-not-eligible") {
				e.logger.WithFields(fields(map[string]interface{}{})).
					Warn("No sender of the sender pool may send now, every domain is held or over its day cap; the step waits and looks again later")
			}
			return "", "sender_domain_not_eligible", nil
		}
		if excludeAddress != "" {
			// Every sender of the pool is the rejected one or cannot send marketing email:
			// the template's sender is no answer to a sender-side rejection, so the
			// journey is held instead. Not warned once-per-step like the empty pool:
			// this is one journey's retry, not a configuration everyone hits.
			return "", "sender_reject_no_other_sender", nil
		}
		// Nobody of the pool can send marketing email at all (removed from their integration, their
		// route blocked): the pool is the step's only way to send, so the step waits for it, as for
		// a held domain, and never falls back to the template's sender or to the default sender of
		// the integration, which may be one this step must never send from.
		e.warnPoolNoneCanSend(params, pool)
		return "", "sender_pool_none_can_send", nil
	}
	// Somebody of the pool can send: a wait said for a pool with nobody to send is over.
	if excludeAddress == "" && e.blockedSenderWarned.Forget(poolNoneCanSendKey(params, pool)) {
		ended := map[string]interface{}{}
		if grouped {
			ended["destination_group"] = group
		}
		e.logger.WithFields(fields(ended)).
			Info("A sender of the sender pool can send marketing email again; the step no longer waits")
	}

	pickKey := senderPoolPickKey(params.Node.ID)
	if params.Contact != nil {
		if prior, ok := params.Contact.Context[pickKey].(string); ok && resolved.Has(prior) {
			return prior, "", nil
		}
	}

	intn := e.randIntn
	if intn == nil {
		intn = mrand.IntN
	}
	scope := domain.AutomationSenderPoolScope(params.Automation.ID, params.Node.ID)
	if grouped {
		// One position for each group: with the recipients of two groups interleaved, a shared
		// position hands every other turn to each group, and when a group's senders are two the
		// same one takes all of that group's turns. Each group's senders share its volume by weight.
		scope = domain.AutomationSenderPoolGroupScope(params.Automation.ID, params.Node.ID, group)
	}
	tookTurn := false
	picked, chooseErr := resolved.Choose(params.WorkspaceID, params.ContactData.Email, func() (int64, error) {
		tookTurn = true
		return e.emailQueueRepo.AdvanceSenderPoolPosition(ctx, params.WorkspaceID, scope, 1)
	}, intn)
	if chooseErr != nil {
		return "", "", fmt.Errorf("failed to pick the sender of the sender pool: %w", chooseErr)
	}
	if tookTurn && params.Contact != nil {
		if params.Contact.Context == nil {
			params.Contact.Context = map[string]interface{}{}
		}
		params.Contact.Context[pickKey] = picked
	}
	return picked, "", nil
}

// maxStickyWaits bounds what stickyWaitMemory remembers, as logger.Once bounds its keys: past it the memory
// forgets everything, which costs an end line that is not said, never memory.
const maxStickyWaits = 4096

// stickyWaitMemory is the sender domain each sticky wait was said for, by stickyOwnerKey. The zero value is
// ready to use and safe for concurrent use.
type stickyWaitMemory struct {
	mu      sync.Mutex
	domains map[string]string
}

// remember keeps the domain a wait was said for.
func (m *stickyWaitMemory) remember(ownerKey, senderDomain string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, known := m.domains[ownerKey]; !known && len(m.domains) >= maxStickyWaits {
		m.domains = nil
	}
	if m.domains == nil {
		m.domains = make(map[string]string)
	}
	m.domains[ownerKey] = senderDomain
}

// forget drops the domain remembered for a wait, and says what it was and whether there was one.
func (m *stickyWaitMemory) forget(ownerKey string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	senderDomain, ok := m.domains[ownerKey]
	delete(m.domains, ownerKey)
	return senderDomain, ok
}

// stickyOwnerKey and stickyWaitKey are the keys of a sticky wait: the first for a sender of a step, the
// second for a sender domain of a step, which is what the wait is said for.
func stickyOwnerKey(stepKey, senderID string) string { return stepKey + "/sticky-owner/" + senderID }

func stickyWaitKey(stepKey, senderDomain string) string {
	return stepKey + "/sticky-wait/" + senderDomain
}

// endStickyWait says, once, that the people of a sender no longer wait for it, when a wait was said for its
// domain, and lets the next wait be said again. senderDomain is the domain the pick read from the sender's
// route; it is empty when the sender has no route to read it from (removed, blocked for marketing, its
// integration switched off) and the domain remembered for the sender when its wait was said stands in.
func (e *EmailNodeExecutor) endStickyWait(fields func(map[string]interface{}) map[string]interface{}, stepKey, ownerKey, senderDomain, senderID string) {
	remembered, wasWaiting := e.stickyWaits.forget(ownerKey)
	if senderDomain == "" {
		if !wasWaiting {
			return
		}
		senderDomain = remembered
	}
	if e.blockedSenderWarned.Forget(stickyWaitKey(stepKey, senderDomain)) {
		e.logger.WithFields(fields(map[string]interface{}{"sender_id": senderID, "sender_domain": senderDomain})).
			Info("The sender of a sticky pool can send again; its people no longer wait for it")
	}
}

// poolSenderEligibility answers the one eligibility question (domain.CheckSenderEligibility)
// of every sender of the pool: may its domain send now, and how many today. It is asked once
// per pick, before the pool's own usability, so that a held domain's senders are never picked
// and a domain over its day cap's senders are left for a round that can send them — the pick
// is the sending side of the same answer the queue worker asks before the provider call, so a
// hold stops both at once. A sender absent from the answer is eligible: its domain has no
// record (it sends as it always did), or its route could not be resolved, which the pick
// answers its own way below.
//
// The day's sends are COUNTED by the database (the repository's SendCountsSince, the same
// reading as the SendTimesSince the destination throttle is seeded from after a restart: the
// campaign messages by the domain of their From address, across every integration the domain
// sends from), grouped by domain, and kept for sendCountsTTL for each workspace and domain. The
// cap itself is enforced where it always was, by the throttle's domain bucket (v52); this answer
// only chooses, it never counts twice.
//
// A read that fails is not a hold: the caps and states are a limit on top of the send, not a
// safety check that must fail closed, and the worker asks the state again before the provider
// is called. The failure is said once for the automation and step, and the pick carries on
// holding no sender back.
func (e *EmailNodeExecutor) poolSenderEligibility(ctx context.Context, params NodeExecutionParams, emailProvider *domain.EmailProvider, integrationID string, router domain.SenderRouter, pool *domain.SenderPool) (map[string]domain.SenderEligibility, poolReads) {
	answer := map[string]domain.SenderEligibility{}
	if e.senderDomainRepo == nil {
		return answer, poolReads{}
	}
	reads := poolReads{asked: true, records: true, counts: true}

	// The domain each sender of the pool sends from, by its route — the same reading the
	// worker counts a row's send under (domain.SenderDomainOfEmail of the sender's address).
	owned := make(map[string]string, len(pool.Senders))
	domains := make(map[string]struct{}, len(pool.Senders))
	for i := range pool.Senders {
		route, routeErr := router.ResolveSenderRoute(emailProvider, integrationID, pool.Senders[i].SenderID, "")
		if routeErr != nil || route.Blocked {
			continue
		}
		if name := domain.SenderDomainOfEmail(route.Sender.Email); name != "" {
			owned[pool.Senders[i].SenderID] = name
			domains[name] = struct{}{}
		}
	}
	if len(domains) == 0 {
		return answer, reads
	}

	records, err := e.senderDomainRepo.List(ctx, params.WorkspaceID)
	if err != nil {
		e.logger.WithFields(map[string]interface{}{
			"workspace_id":  params.WorkspaceID,
			"automation_id": params.Automation.ID,
			"node_id":       params.Node.ID,
			"error":         err.Error(),
		}).Warn("Failed to read the sender domains of the pool; this pick holds no sender back")
		reads.records = false
		return answer, reads
	}
	byDomain := make(map[string]*domain.SenderDomain, len(domains))
	for i := range records {
		// Keyed the way a sender's own domain is read (domain.SenderDomainOfEmail), whoever
		// wrote the record's key.
		name := domain.NormalizeSenderDomain(records[i].Domain)
		if _, ok := domains[name]; ok {
			record := records[i]
			byDomain[name] = &record
		}
	}
	// Only the domains with a record are asked their day: a domain without one sends as
	// it always did, and there is no cap to read against.
	capped := make([]string, 0, len(byDomain))
	for name := range byDomain {
		capped = append(capped, name)
	}
	sort.Strings(capped)
	// The moments the counts were read are the comparison's alone: nothing of them is made while it is off.
	sends, readAt, err := e.sendCountsFor(ctx, params.WorkspaceID, capped, e.sendDecisionShadow != nil && e.sendDecisionShadow.Enabled(params.WorkspaceID))
	if err != nil {
		// The states were read, so a held domain still holds its senders out of the pick;
		// only the day's sends are unknown, so no domain is held back by its cap.
		e.logger.WithFields(map[string]interface{}{
			"workspace_id":  params.WorkspaceID,
			"automation_id": params.Automation.ID,
			"node_id":       params.Node.ID,
			"error":         err.Error(),
		}).Warn("Failed to read the day's sends of the pool's domains; this pick holds no capped sender back")
		sends, readAt = nil, nil
		reads.counts = false
		reads.uncounted = make(map[string]struct{}, len(capped))
		for _, name := range capped {
			reads.uncounted[name] = struct{}{}
		}
	}

	// The send's context, which today says only which campaign asked. The planned scope
	// and role rules (a domain that stops taking new contacts, a COLD campaign that may
	// contact new addresses) read NewAddress — whether the workspace has ever delivered
	// to this recipient — and the campaign's own settings here; v54 answers for every
	// send the same, and the extension points are named in domain.SenderSendContext.
	ctxt := domain.SenderSendContext{
		Campaign: domain.CampaignRef{Kind: domain.CampaignKindAutomation, ID: params.Automation.ID},
	}
	for senderID, name := range owned {
		if record := byDomain[name]; record != nil {
			answer[senderID] = domain.CheckSenderEligibility(record, sends[name], ctxt)
		}
	}
	reads.countReadAt = readAt
	return answer, reads
}

// poolForRecipientGroup narrows a sender pool to the entries that may serve a recipient's
// destination group (the classifier of the destination throttle, DestinationGroupOf), before
// the weighted pick: an entry with only_groups is kept only for a group it lists, and one with
// except_groups for a group it does not, so the weights carry on in proportion among what is
// left. It returns the pool itself, untouched, when no entry carries a group list — the picks
// of a pool saved before the lists existed are exactly what they were — and nil when no entry
// serves the group, for the caller to fall back to the whole pool. The group comes from the
// throttle's domain list alone, with no MX lookup: a custom domain whose mail is hosted on
// Microsoft is "other", not "microsoft".
func poolForRecipientGroup(pool *domain.SenderPool, email string) *domain.SenderPool {
	group := domain.DestinationGroupOf(email)
	limited := false
	kept := make([]domain.SenderPoolEntry, 0, len(pool.Senders))
	for i := range pool.Senders {
		entry := &pool.Senders[i]
		if len(entry.OnlyGroups) > 0 || len(entry.ExceptGroups) > 0 {
			limited = true
		}
		if entry.ServesGroup(group) {
			kept = append(kept, *entry)
		}
	}
	if !limited {
		return pool
	}
	if len(kept) == 0 {
		return nil
	}
	filtered := *pool
	filtered.Senders = kept
	return &filtered
}

// forgetPoolPick drops the sender kept for a contact's journey and step once the step's email is queued.
func forgetPoolPick(params NodeExecutionParams) {
	if params.Contact != nil {
		delete(params.Contact.Context, senderPoolPickKey(params.Node.ID))
	}
}

// warnBlockedSender says that the sender chosen for an email step lives only on an integration
// that cannot send marketing email, so the send goes out with the default sender. Every contact
// that reaches the step hits this, so it is logged once for each automation, template and
// sender rather than once per contact. It names the sender the warning is about: the one the
// step chose, or, when it chose none, the template's own.
func (e *EmailNodeExecutor) warnBlockedSender(workspaceID, automationID, templateID, nodeSenderID, templateSenderID string) {
	senderID, source := nodeSenderID, "node"
	if senderID == "" {
		senderID, source = templateSenderID, "template"
	}
	if !e.blockedSenderWarned.First(workspaceID + "/" + automationID + "/" + templateID + "/" + senderID) {
		return
	}
	e.logger.WithFields(map[string]interface{}{
		"workspace_id":  workspaceID,
		"automation_id": automationID,
		"template_id":   templateID,
		"sender_id":     senderID,
		"sender_source": source,
	}).Warn("Sender is on an integration that cannot send marketing email, sending with the default sender")
}

// warnBlockedIntegration says that an email step names an integration of a kind that cannot
// serve marketing sends, so the send goes through the marketing integration. Every contact that
// reaches the step hits this, so it is logged once for each workspace, automation, template and
// integration rather than once per contact.
func (e *EmailNodeExecutor) warnBlockedIntegration(workspaceID, automationID, templateID, integrationID string) {
	if !e.blockedSenderWarned.First(workspaceID + "/" + automationID + "/" + templateID + "/integration/" + integrationID) {
		return
	}
	e.logger.WithFields(map[string]interface{}{
		"workspace_id":   workspaceID,
		"automation_id":  automationID,
		"template_id":    templateID,
		"integration_id": integrationID,
	}).Warn("Email step names an integration that cannot send marketing email, sending through the marketing integration")
}

// NewEmailNodeExecutor creates a new email node executor
func NewEmailNodeExecutor(
	emailQueueRepo domain.EmailQueueRepository,
	templateRepo domain.TemplateRepository,
	workspaceRepo domain.WorkspaceRepository,
	listRepo domain.ListRepository,
	contactListRepo domain.ContactListRepository,
	apiEndpoint string,
	log logger.Logger,
) *EmailNodeExecutor {
	return &EmailNodeExecutor{
		emailQueueRepo:  emailQueueRepo,
		templateRepo:    templateRepo,
		workspaceRepo:   workspaceRepo,
		listRepo:        listRepo,
		contactListRepo: contactListRepo,
		apiEndpoint:     apiEndpoint,
		logger:          log,
	}
}

// NodeType returns the node type this executor handles
func (e *EmailNodeExecutor) NodeType() domain.NodeType {
	return domain.NodeTypeEmail
}

// isSubscriptionSensitiveCategory returns true for template categories
// that should respect contact unsubscribe status (marketing content).
func isSubscriptionSensitiveCategory(category string) bool {
	switch domain.TemplateCategory(category) {
	case domain.TemplateCategoryMarketing, domain.TemplateCategoryBlog:
		return true
	default:
		return false
	}
}

// Execute processes an email node by enqueuing to the email queue
func (e *EmailNodeExecutor) Execute(ctx context.Context, params NodeExecutionParams) (*NodeExecutionResult, error) {
	// 0. Validate required parameters
	if params.ContactData == nil {
		return nil, fmt.Errorf("contact data is required for email node")
	}
	if params.Automation == nil {
		return nil, fmt.Errorf("automation is required for email node")
	}

	// 1. Parse config
	config, err := parseEmailNodeConfig(params.Node.Config)
	if err != nil {
		return nil, fmt.Errorf("invalid email node config: %w", err)
	}

	// 2. Get workspace for email provider
	workspace, err := e.workspaceRepo.GetByID(ctx, params.WorkspaceID)
	if err != nil {
		return nil, fmt.Errorf("workspace not found: %w", err)
	}

	// 3. Get email provider - use node-level override if set, else workspace default
	var emailProvider *domain.EmailProvider
	var integrationID string

	// A node that names an integration sends through it, unless its kind cannot serve
	// marketing sends: every send of this node goes through the queue as marketing, and
	// GetEmailProviderWithIntegrationID refuses such a kind for the workspace default for
	// the same reason. The send then goes through the marketing integration as a node that
	// names none does (a save refuses such a node, so this is an automation saved before).
	integrationFallback := false
	namesIntegration := config.IntegrationID != nil && *config.IntegrationID != ""
	if namesIntegration {
		integration := workspace.GetIntegrationByID(*config.IntegrationID)
		if integration == nil {
			return nil, fmt.Errorf("integration %s not found in workspace", *config.IntegrationID)
		}
		if integration.Type != domain.IntegrationTypeEmail {
			return nil, fmt.Errorf("integration %s is not an email provider", *config.IntegrationID)
		}
		if integration.EmailProvider.Kind.IsTransactionalOnly() {
			e.warnBlockedIntegration(params.WorkspaceID, params.Automation.ID, config.TemplateID, integration.ID)
			integrationFallback = true
			namesIntegration = false
		} else {
			emailProvider = &integration.EmailProvider
			integrationID = integration.ID
		}
	}
	if !namesIntegration {
		var err error
		emailProvider, integrationID, err = workspace.GetEmailProviderWithIntegrationID(true)
		if err != nil {
			return nil, fmt.Errorf("failed to get email provider: %w", err)
		}
	}
	if emailProvider == nil {
		return nil, fmt.Errorf("no email provider configured for workspace")
	}

	// 4. Get template (version 0 means latest version)
	template, err := e.templateRepo.GetTemplateByID(ctx, params.WorkspaceID, config.TemplateID, 0)
	if err != nil {
		return nil, fmt.Errorf("failed to get template: %w", err)
	}

	// 4b. Check subscription status for marketing/blog emails. Contacts with no row on the
	// list are emailed by design, and so are contacts removed from it. A removal ends
	// membership but not the opt-out, bounce or complaint on the row, so the row is read
	// whether or not the contact was removed.
	if isSubscriptionSensitiveCategory(template.Category) && params.Automation.ListID != "" {
		contactList, clErr := e.contactListRepo.GetContactListIncludingRemoved(
			ctx,
			params.WorkspaceID,
			params.ContactData.Email,
			params.Automation.ListID,
		)
		if clErr != nil {
			// "Not found" means the contact has no row on the list — proceed with sending
			if _, ok := clErr.(*domain.ErrContactListNotFound); !ok {
				return nil, fmt.Errorf("failed to check contact subscription status: %w", clErr)
			}
		} else {
			// Contact has a row on the list, removed or not — check status. A bounce
			// does not stop a sender-reject retry: the delay that sent the journey
			// back here judged that very bounce sender-side, so the mailbox is not
			// the problem and the one retry goes out. An opt-out or a complaint
			// stops everything, retry included.
			//
			// Since v53 the ingest tells the database that a bounce which followed
			// the sender or the content does not suppress, so such a bounce no longer
			// leaves the list bounced and this exception is rarely needed. It stays
			// for the journeys already in flight when v53 lands — their lists were
			// bounced by the old trigger, and they are exactly the players the retry
			// exists for — and for a writer that records a bounce without saying
			// whether it suppresses (the database then suppresses, as it always did).
			if contactList.Status == domain.ContactListStatusBounced && senderRejectExclusion(params) != "" {
				e.logger.WithFields(map[string]interface{}{
					"workspace_id":  params.WorkspaceID,
					"automation_id": params.Automation.ID,
					"contact_email": params.ContactData.Email,
					"template_id":   config.TemplateID,
					"list_id":       params.Automation.ListID,
				}).Info("Email node retrying after a sender-side rejection although the contact is marked bounced")
			} else {
				switch contactList.Status {
				case domain.ContactListStatusUnsubscribed,
					domain.ContactListStatusBounced,
					domain.ContactListStatusComplained:
					exitReason := string(contactList.Status)
					e.logger.WithFields(map[string]interface{}{
						"workspace_id":      params.WorkspaceID,
						"automation_id":     params.Automation.ID,
						"contact_email":     params.ContactData.Email,
						"template_id":       config.TemplateID,
						"list_id":           params.Automation.ListID,
						"contact_status":    exitReason,
						"template_category": template.Category,
					}).Info("Email node skipped - contact not subscribed for marketing email")

					return &NodeExecutionResult{
						NextNodeID: nil,
						Status:     domain.ContactAutomationStatusExited,
						ExitReason: &exitReason,
						Output: buildNodeOutput(domain.NodeTypeEmail, map[string]interface{}{
							"template_id":    config.TemplateID,
							"skipped":        true,
							"skip_reason":    exitReason,
							"contact_status": exitReason,
							"to":             params.ContactData.Email,
						}),
					}, nil
				}
			}
		}
	}

	// 5. Generate message ID
	messageID := fmt.Sprintf("%s_%s", params.WorkspaceID, uuid.New().String())

	// 6. Setup tracking settings, including this contact's web analytics identity
	trackingSettings, trackingDecision := e.buildTrackingSettings(params, workspace, config.TemplateID, messageID)

	// 7. Build template data using shared domain.BuildTemplateData
	var listID, listName string
	if params.Automation.ListID != "" {
		list, err := e.listRepo.GetListByID(ctx, params.WorkspaceID, params.Automation.ListID)
		if err != nil {
			return nil, fmt.Errorf("failed to get list: %w", err)
		}
		listID = list.ID
		listName = list.Name
	}

	templateData, err := domain.BuildTemplateData(domain.TemplateDataRequest{
		WorkspaceID:         params.WorkspaceID,
		WorkspaceSecretKey:  workspace.Settings.SecretKey,
		WorkspaceWebsiteURL: workspace.Settings.WebsiteURL,
		ContactWithList:     domain.ContactWithList{Contact: params.ContactData, ListID: listID, ListName: listName},
		MessageID:           messageID,
		TrackingSettings:    trackingSettings,
		ProvidedData: domain.MapOfAny{
			"automation_id":   params.Automation.ID,
			"automation_name": params.Automation.Name,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to build template data: %w", err)
	}

	// 8. Resolve language variant based on contact's language
	contactLang := ""
	if params.ContactData.Language != nil && !params.ContactData.Language.IsNull {
		contactLang = params.ContactData.Language.String
	}
	emailContent := template.ResolveEmailContent(contactLang, workspace.Settings.DefaultLanguage)

	// 9. Compile template
	compileReq := notifuse_mjml.CompileTemplateRequest{
		WorkspaceID:      params.WorkspaceID,
		MessageID:        messageID,
		TemplateData:     notifuse_mjml.MapOfAny(templateData),
		TrackingSettings: trackingSettings,
	}
	// Wires the resolved variant's tree/source + its inbox-preview override.
	emailContent.ApplyToCompileRequest(&compileReq, nil)
	compiledTemplate, err := notifuse_mjml.CompileTemplate(compileReq)
	if err != nil {
		return nil, fmt.Errorf("failed to compile template: %w", err)
	}
	if !compiledTemplate.Success || compiledTemplate.HTML == nil {
		errMsg := "template compilation failed"
		if compiledTemplate.Error != nil {
			errMsg = compiledTemplate.Error.Message
		}
		return nil, fmt.Errorf("%s", errMsg)
	}
	htmlContent := *compiledTemplate.HTML

	// 10. Process subject line through Liquid templating
	subject, err := notifuse_mjml.ProcessLiquidTemplate(
		emailContent.Subject,
		templateData,
		"email_subject",
	)
	if err != nil {
		return nil, fmt.Errorf("failed to process subject: %w", err)
	}

	// 11. Get sender (the node's sender wins over the template's), through the
	// integration that owns the sender the send resolves to: a sender may live in
	// another email integration of the workspace, with its own rate limit.
	var nodeSenderID string
	if config.SenderID != nil {
		nodeSenderID = *config.SenderID
	}
	if config.SenderPool != nil {
		// The pool replaces the step's own sender: a step saved with both has the override cleared, and
		// one stored with both before that sends as if it had none. With no sender of the pool left
		// the step waits (sender_pool_none_can_send): neither the template's sender nor the default
		// sender of the integration sends for it. The row is built as for a step that chose the picked
		// sender, so it goes out through the integration that owns it.
		//
		// On a sender-reject retry (the delay node kept the rejected address in the
		// journey's context) the pool leaves that sender out; a content rejection's
		// retry prefers a sender on another sender domain; when no other sender is
		// left, the step sends nothing: a sender-side retry holds the journey on
		// itself for an hourly re-check — the same hold the delay applies, found by
		// the same output field — while a content retry never holds and moves on
		// (below).
		exclude := senderRejectExclusion(params)
		var wait string
		nodeSenderID, wait, err = e.pickPoolSender(ctx, params, emailProvider, integrationID, workspace, config.SenderPool, exclude, senderRejectContentRetry(params))
		if err != nil {
			return nil, err
		}
		if wait == "sender_reject_no_other_sender" && senderRejectContentRetry(params) {
			// A content rejection never holds the journey. The pool has no sender
			// left to retry from (the one that was rejected is the only usable one, or
			// the others cannot send marketing email), so the one retry is spent
			// without a send: the exclusion and its content mark are dropped and the
			// journey moves on to the next node, whose delay judges the rejected
			// message again, finds the retry spent and advances with the content mark.
			// The output carries what that judgement reads — the rejected message's
			// id (the step's previous output has it), the template, and the retry
			// marker — and says why nothing was sent.
			rejectedMessageID := ""
			if previous, ok := params.ExecutionContext[params.Node.ID].(map[string]interface{}); ok {
				rejectedMessageID, _ = previous["message_id"].(string)
			}
			forgetSenderRejectExclusion(params)
			output := map[string]interface{}{
				"template_id":         config.TemplateID,
				"skipped":             true,
				"skip_reason":         "sender_reject_content_no_other_sender",
				"sender_reject_retry": true,
				"content_rejected":    true,
			}
			if rejectedMessageID != "" {
				output["message_id"] = rejectedMessageID
			}
			return &NodeExecutionResult{
				NextNodeID: params.Node.NextNodeID,
				Status:     domain.ContactAutomationStatusActive,
				Output:     buildNodeOutput(domain.NodeTypeEmail, output),
			}, nil
		}
		if wait != "" {
			// The step waits and looks again later, whichever word stopped it: every
			// sender it could send with is the rejected one (a sender-reject retry with
			// no other sender), its domain cannot send now (held, or over its day cap),
			// or nobody of the pool can send marketing email at all. The journey is held,
			// never failed, and looked at again every hour; an hourly look that finds the
			// step held for the same reason as it left it is not written to the history
			// again, and one that finds another reason is.
			return heldEmailStep(params, config.TemplateID, wait), nil
		}
	}
	route, err := workspace.ResolveSenderRoute(emailProvider, integrationID, nodeSenderID, emailContent.SenderID)
	if err != nil {
		return nil, err
	}
	if route.Blocked && config.SenderPool != nil {
		// The pick left out every sender whose route is blocked, so this is a sender that
		// became blocked between the pick and here. A step with a pool sends from its pool or
		// waits: the default sender of the integration is no answer, as it is none for a pool
		// nobody of which can send.
		e.warnPoolNoneCanSend(params, config.SenderPool)
		return heldEmailStep(params, config.TemplateID, "sender_pool_none_can_send"), nil
	}
	if route.Blocked {
		// The chosen sender lives only on an integration that cannot send marketing
		// email: the send goes out with the default sender of the integration the
		// node resolved to, exactly as a send without a chosen sender would. When the
		// node's own integration was the one that could not send marketing email, that
		// is what the warning already said, and the sender chosen from it follows.
		if !integrationFallback {
			e.warnBlockedSender(params.WorkspaceID, params.Automation.ID, config.TemplateID, nodeSenderID, emailContent.SenderID)
		}
		nodeSenderID = ""
	}
	sender := route.Sender
	emailProvider, integrationID = route.Provider, route.IntegrationID

	// Flag the send for stop-on-reply only when the automation opts in. This drives
	// the worker's just-in-time reply guard and the Message-ID capture; absent for
	// every other send so the feature stays free for non-users.
	var contactAutomationID *string
	if params.Automation != nil && params.Automation.ExitOnReply {
		id := params.Contact.ID
		contactAutomationID = &id
	}

	// 12. Create queue entry.
	//
	// Note what this stores: htmlContent carries this contact's nf_id on every
	// allowed link, and Payload is persisted as JSONB in the workspace's
	// email_queue table. The row is deleted once the entry is sent (MarkAsSent)
	// and once the worker gives up on it, but for as long as it waits — a backed
	// up queue, or a source paused mid-send, whose entries keep status 'paused'
	// until they are resumed or deleted — a credential that stays valid for
	// domain.WebIdentifyTokenTTL sits in the database. Only the TrackingSettings
	// struct itself stays out of storage; the HTML it produced does not.
	//
	// The priority is the step's, spread across its band by the contact's recency when
	// the step asks for that: a step marked high priority queues ahead of every marketing
	// row, so that a welcome email does not wait behind a campaign's backlog, and a step
	// with a recency setting sends its recently active contacts first within that order.
	// The contact is already loaded here, so the recency costs no extra query.
	entry := &domain.EmailQueueEntry{
		ID:            uuid.New().String(),
		Status:        domain.EmailQueueStatusPending,
		Priority:      config.QueuePriority(params.ContactData),
		SourceType:    domain.EmailQueueSourceAutomation,
		SourceID:      params.Automation.ID,
		IntegrationID: integrationID,
		ProviderKind:  emailProvider.Kind,
		ContactEmail:  params.ContactData.Email,
		MessageID:     messageID,
		TemplateID:    config.TemplateID,
		Payload: domain.EmailQueuePayload{
			FromAddress:         sender.Email,
			FromName:            sender.Name,
			SenderID:            nodeSenderID,
			ResolvedSenderID:    sender.ID,
			Subject:             subject,
			HTMLContent:         htmlContent,
			RateLimitPerMinute:  emailProvider.RateLimitPerMinute,
			ContactAutomationID: contactAutomationID,
			// The list this email is sent for, as broadcasts set it. The worker stores
			// it as message_history.list_id, which the complaint/bounce trigger needs
			// to record the contact's status on the list.
			ListID: listID,
			EmailOptions: domain.EmailOptions{
				ReplyTo: emailContent.ReplyTo,
			},
			// A template that is not marketing or blog goes to unsubscribed people on
			// purpose; the worker's last look at the list leaves it alone.
			IgnoresOptOut: !isSubscriptionSensitiveCategory(template.Category),
		},
		// The queue writes the mark of the unchecked share when it takes the entry, unless the
		// flow's category is one the workspace leaves out of it (read now, as the email is queued).
		AskUncheckedFirst: !workspace.Settings.EffectiveSendingRules().UncheckedShareLeavesOut(params.Automation.Category),
		MaxAttempts:       3,
		CreatedAt:         time.Now().UTC(),
		UpdatedAt:         time.Now().UTC(),
	}
	entry.Payload.OpensTracked, entry.Payload.ClicksTracked = trackingDecision.TrackedFlags()

	// 13. Add List-Unsubscribe header for RFC-8058 compliance
	if url, ok := templateData["oneclick_unsubscribe_url"].(string); ok && url != "" {
		entry.Payload.EmailOptions.ListUnsubscribeURL = url
	}

	// 14. Enqueue the email
	if err := e.emailQueueRepo.Enqueue(ctx, params.WorkspaceID, []*domain.EmailQueueEntry{entry}); err != nil {
		return nil, fmt.Errorf("failed to enqueue email: %w", err)
	}
	forgetPoolPick(params)
	// A sender-reject retry has queued: the rejected sender's address is no longer
	// this step's business, and the send carries the marker the delay reads to know
	// this step's one retry is spent.
	senderRejectRetry := false
	if senderRejectExclusion(params) != "" {
		forgetSenderRejectExclusion(params)
		senderRejectRetry = true
	}

	e.logger.WithFields(map[string]interface{}{
		"workspace_id":  params.WorkspaceID,
		"automation_id": params.Automation.ID,
		"template_id":   config.TemplateID,
		"contact_email": params.ContactData.Email,
		"message_id":    messageID,
	}).Info("Email node executed - email enqueued")

	output := map[string]interface{}{
		"template_id": config.TemplateID,
		"message_id":  messageID,
		"to":          params.ContactData.Email,
		"queued":      true,
	}
	if senderRejectRetry {
		output["sender_reject_retry"] = true
	}
	return &NodeExecutionResult{
		NextNodeID: params.Node.NextNodeID,
		Status:     domain.ContactAutomationStatusActive,
		Output:     buildNodeOutput(domain.NodeTypeEmail, output),
	}, nil
}

// buildTrackingSettings assembles the settings one automation email is compiled
// with: the endpoint its links are rewritten against, the automation's UTM
// tagging, and the web analytics identity minted for THIS contact — one
// enrolment, one recipient, one token. Callers must have validated
// params.ContactData and params.Automation, as Execute does.
//
// The identity gate is the feature being on AND at least one declared
// destination. An empty allowlist is not "no opinion": the workspace-level
// reading of the same list, WebAnalyticsSettings.MatchesAllowedDomain, answers
// true for every hostname when it is empty, so a workspace that enabled web
// analytics without naming a domain must mint nothing here rather than inherit
// that fail-open. The per-link host match runs later, in TrackLinks, against
// these same hosts. The token is also withheld from a contact whose click
// consent does not allow tracking: it identifies them on the site.
//
// Opens and clicks follow the workspace policy and the contact's consent; the
// decision is returned so the queue entry records what the email tracks.
//
// Splitting this out of Execute is what makes that gate testable: with the
// emptiness check gone, a token is minted but applyIdentityParam still writes
// nothing, because it returns early on an empty host list too. The compiled HTML
// therefore looks identical either way — what changed is that these settings now
// carry a live per-contact credential into the compiler, held out of the email's
// links by that one downstream check alone.
func (e *EmailNodeExecutor) buildTrackingSettings(
	params NodeExecutionParams,
	workspace *domain.Workspace,
	templateID string,
	messageID string,
) (notifuse_mjml.TrackingSettings, domain.EmailTrackingDecision) {
	decision := domain.ResolveEmailTracking(workspace.Settings.TrackingPolicy(), params.ContactData, "")

	var identifyToken string
	var identifyAllowedHosts []string
	if wa := workspace.Settings.WebAnalytics; decision.Identify && wa.CanIdentifyFromEmailLinks() {
		token, err := domain.BuildWebIdentifyToken(
			params.ContactData.Email,
			workspace.Settings.SecretKey,
			domain.WebIdentifyTokenTTL,
			time.Now().UTC(),
		)
		if err != nil {
			// Identity is an analytics enrichment on top of the send; the send is
			// the legitimate work. A token that cannot be built costs the visit its
			// attribution, never the automation's email.
			e.logger.WithFields(map[string]interface{}{
				"error":         err.Error(),
				"workspace_id":  params.WorkspaceID,
				"automation_id": params.Automation.ID,
				"message_id":    messageID,
			}).Error("Failed to mint the web analytics identity token, sending without it")
		} else {
			identifyToken = token
			identifyAllowedHosts = wa.AllowedDomains
		}
	}

	settings := notifuse_mjml.TrackingSettings{
		// Custom endpoint if set, else the API endpoint.
		Endpoint:    workspace.Settings.ResolveEndpoint(e.apiEndpoint),
		UTMSource:   "automation",
		UTMMedium:   "email",
		UTMCampaign: params.Automation.Name,
		UTMContent:  templateID,
		WorkspaceID: params.WorkspaceID,
		MessageID:   messageID,
		// Request-scoped, and both json:"-": the credential reaches the compiler
		// without ever reaching a stored tracking_settings row. That says nothing
		// about the HTML the compiler returns, which Execute does persist — see
		// the queue entry it builds.
		IdentifyToken:        identifyToken,
		IdentifyAllowedHosts: identifyAllowedHosts,
		SigningKey:           domain.TrackingSigningKey(workspace.Settings.SecretKey),
	}
	decision.Apply(&settings)
	return settings, decision
}

// parseEmailNodeConfig parses email node configuration from map
func parseEmailNodeConfig(config map[string]interface{}) (*domain.EmailNodeConfig, error) {
	data, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal config: %w", err)
	}

	var c domain.EmailNodeConfig
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}

	if err := c.Validate(); err != nil {
		return nil, err
	}

	return &c, nil
}

// BranchNodeExecutor executes branch nodes using database queries
type BranchNodeExecutor struct {
	queryBuilder  *QueryBuilder
	workspaceRepo domain.WorkspaceRepository
}

// NewBranchNodeExecutor creates a new branch node executor
func NewBranchNodeExecutor(queryBuilder *QueryBuilder, workspaceRepo domain.WorkspaceRepository) *BranchNodeExecutor {
	return &BranchNodeExecutor{
		queryBuilder:  queryBuilder,
		workspaceRepo: workspaceRepo,
	}
}

// NodeType returns the node type this executor handles
func (e *BranchNodeExecutor) NodeType() domain.NodeType {
	return domain.NodeTypeBranch
}

// Execute processes a branch node
func (e *BranchNodeExecutor) Execute(ctx context.Context, params NodeExecutionParams) (*NodeExecutionResult, error) {
	config, err := parseBranchNodeConfig(params.Node.Config)
	if err != nil {
		return nil, fmt.Errorf("invalid branch node config: %w", err)
	}

	// Get workspace DB connection for query execution
	db, err := e.workspaceRepo.GetConnection(ctx, params.WorkspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get db connection: %w", err)
	}

	// Evaluate each path's conditions against contact using database query
	for _, path := range config.Paths {
		if path.Conditions == nil {
			continue
		}

		matches, err := e.evaluateConditionsWithDB(ctx, db, params.ContactData.Email, path.Conditions)
		if err != nil {
			return nil, fmt.Errorf("failed to evaluate path %s: %w", path.ID, err)
		}

		if matches {
			nextNodeID := path.NextNodeID
			return &NodeExecutionResult{
				NextNodeID: &nextNodeID,
				Status:     domain.ContactAutomationStatusActive,
				Output: buildNodeOutput(domain.NodeTypeBranch, map[string]interface{}{
					"path_taken": path.ID,
					"path_name":  path.Name,
				}),
			}, nil
		}
	}

	// Fall through to default path
	defaultPath := findDefaultPath(config.Paths, config.DefaultPathID)
	if defaultPath != nil {
		nextNodeID := defaultPath.NextNodeID
		return &NodeExecutionResult{
			NextNodeID: &nextNodeID,
			Status:     domain.ContactAutomationStatusActive,
			Output: buildNodeOutput(domain.NodeTypeBranch, map[string]interface{}{
				"path_taken": "default",
			}),
		}, nil
	}

	// No default path found, complete the automation
	return &NodeExecutionResult{
		NextNodeID: nil,
		Status:     domain.ContactAutomationStatusCompleted,
		Output: buildNodeOutput(domain.NodeTypeBranch, map[string]interface{}{
			"path_taken": "none",
		}),
	}, nil
}

// evaluateConditionsWithDB uses QueryBuilder to check if contact matches conditions
func (e *BranchNodeExecutor) evaluateConditionsWithDB(ctx context.Context, db *sql.DB, email string, conditions *domain.TreeNode) (bool, error) {
	// Build SQL using QueryBuilder (same as segments/triggers)
	sqlStr, args, err := e.queryBuilder.BuildSQL(conditions)
	if err != nil {
		return false, err
	}

	// Wrap in EXISTS with email filter
	// The QueryBuilder returns a SELECT ... FROM contacts ... WHERE ... query
	// We need to add the email filter
	checkSQL := fmt.Sprintf("SELECT EXISTS (%s AND email = $%d)", sqlStr, len(args)+1)
	args = append(args, email)

	var exists bool
	err = db.QueryRowContext(ctx, checkSQL, args...).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("condition query failed: %w", err)
	}

	return exists, nil
}

// parseBranchNodeConfig parses branch node configuration from map
func parseBranchNodeConfig(config map[string]interface{}) (*domain.BranchNodeConfig, error) {
	data, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal config: %w", err)
	}

	var c domain.BranchNodeConfig
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}

	return &c, nil
}

// findDefaultPath finds the default path in a list of branch paths
func findDefaultPath(paths []domain.BranchPath, defaultPathID string) *domain.BranchPath {
	for i := range paths {
		if paths[i].ID == defaultPathID {
			return &paths[i]
		}
	}
	// Return first path if no default found
	if len(paths) > 0 {
		return &paths[0]
	}
	return nil
}

// FilterNodeExecutor executes filter nodes using database queries
type FilterNodeExecutor struct {
	queryBuilder  *QueryBuilder
	workspaceRepo domain.WorkspaceRepository
}

// NewFilterNodeExecutor creates a new filter node executor
func NewFilterNodeExecutor(queryBuilder *QueryBuilder, workspaceRepo domain.WorkspaceRepository) *FilterNodeExecutor {
	return &FilterNodeExecutor{
		queryBuilder:  queryBuilder,
		workspaceRepo: workspaceRepo,
	}
}

// NodeType returns the node type this executor handles
func (e *FilterNodeExecutor) NodeType() domain.NodeType {
	return domain.NodeTypeFilter
}

// Execute processes a filter node
func (e *FilterNodeExecutor) Execute(ctx context.Context, params NodeExecutionParams) (*NodeExecutionResult, error) {
	config, err := parseFilterNodeConfig(params.Node.Config)
	if err != nil {
		return nil, fmt.Errorf("invalid filter node config: %w", err)
	}

	// Get workspace DB connection
	db, err := e.workspaceRepo.GetConnection(ctx, params.WorkspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get db connection: %w", err)
	}

	// Evaluate conditions using database query
	matches, err := e.evaluateConditionsWithDB(ctx, db, params.ContactData.Email, config.Conditions)
	if err != nil {
		return nil, fmt.Errorf("failed to evaluate filter: %w", err)
	}

	if matches {
		// Filter passed - continue to next node (or complete if empty)
		var nextNodeID *string
		if config.ContinueNodeID != "" {
			nextNodeID = &config.ContinueNodeID
		}
		status := domain.ContactAutomationStatusActive
		if nextNodeID == nil {
			status = domain.ContactAutomationStatusCompleted
		}
		return &NodeExecutionResult{
			NextNodeID: nextNodeID,
			Status:     status,
			Output:     buildNodeOutput(domain.NodeTypeFilter, map[string]interface{}{"filter_passed": true}),
		}, nil
	}

	// Filter failed - go to rejection path (or complete if empty)
	var nextNodeID *string
	if config.ExitNodeID != "" {
		nextNodeID = &config.ExitNodeID
	}
	status := domain.ContactAutomationStatusActive
	if nextNodeID == nil {
		status = domain.ContactAutomationStatusCompleted
	}
	return &NodeExecutionResult{
		NextNodeID: nextNodeID,
		Status:     status,
		Output:     buildNodeOutput(domain.NodeTypeFilter, map[string]interface{}{"filter_passed": false}),
	}, nil
}

// evaluateConditionsWithDB uses QueryBuilder to check if contact matches conditions
func (e *FilterNodeExecutor) evaluateConditionsWithDB(ctx context.Context, db *sql.DB, email string, conditions *domain.TreeNode) (bool, error) {
	sqlStr, args, err := e.queryBuilder.BuildSQL(conditions)
	if err != nil {
		return false, err
	}

	checkSQL := fmt.Sprintf("SELECT EXISTS (%s AND email = $%d)", sqlStr, len(args)+1)
	args = append(args, email)

	var exists bool
	err = db.QueryRowContext(ctx, checkSQL, args...).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("condition query failed: %w", err)
	}

	return exists, nil
}

// parseFilterNodeConfig parses filter node configuration from map
func parseFilterNodeConfig(config map[string]interface{}) (*domain.FilterNodeConfig, error) {
	data, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal config: %w", err)
	}

	var c domain.FilterNodeConfig
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}

	return &c, nil
}

// AddToListNodeExecutor executes add-to-list nodes
type AddToListNodeExecutor struct {
	contactListRepo domain.ContactListRepository
}

// NewAddToListNodeExecutor creates a new add-to-list node executor
func NewAddToListNodeExecutor(contactListRepo domain.ContactListRepository) *AddToListNodeExecutor {
	return &AddToListNodeExecutor{
		contactListRepo: contactListRepo,
	}
}

// NodeType returns the node type this executor handles
func (e *AddToListNodeExecutor) NodeType() domain.NodeType {
	return domain.NodeTypeAddToList
}

// Execute processes an add-to-list node
func (e *AddToListNodeExecutor) Execute(ctx context.Context, params NodeExecutionParams) (*NodeExecutionResult, error) {
	config, err := parseAddToListNodeConfig(params.Node.Config)
	if err != nil {
		return nil, fmt.Errorf("invalid add-to-list node config: %w", err)
	}

	// Add contact to list
	now := time.Now().UTC()
	contactList := &domain.ContactList{
		Email:     params.Contact.ContactEmail,
		ListID:    config.ListID,
		Status:    domain.ContactListStatus(config.Status),
		CreatedAt: now,
		UpdatedAt: now,
	}

	err = e.contactListRepo.AddContactToList(ctx, params.WorkspaceID, contactList)
	if err != nil {
		// Log but don't fail - contact might already be in list
		return &NodeExecutionResult{
			NextNodeID: params.Node.NextNodeID,
			Status:     domain.ContactAutomationStatusActive,
			Output: buildNodeOutput(domain.NodeTypeAddToList, map[string]interface{}{
				"list_id": config.ListID,
				"status":  config.Status,
				"error":   err.Error(),
			}),
		}, nil
	}

	return &NodeExecutionResult{
		NextNodeID: params.Node.NextNodeID,
		Status:     domain.ContactAutomationStatusActive,
		Output: buildNodeOutput(domain.NodeTypeAddToList, map[string]interface{}{
			"list_id": config.ListID,
			"status":  config.Status,
		}),
	}, nil
}

// parseAddToListNodeConfig parses add-to-list node configuration from map
func parseAddToListNodeConfig(config map[string]interface{}) (*domain.AddToListNodeConfig, error) {
	data, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal config: %w", err)
	}

	var c domain.AddToListNodeConfig
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}

	if err := c.Validate(); err != nil {
		return nil, err
	}

	return &c, nil
}

// RemoveFromListNodeExecutor executes remove-from-list nodes
type RemoveFromListNodeExecutor struct {
	contactListRepo domain.ContactListRepository
}

// NewRemoveFromListNodeExecutor creates a new remove-from-list node executor
func NewRemoveFromListNodeExecutor(contactListRepo domain.ContactListRepository) *RemoveFromListNodeExecutor {
	return &RemoveFromListNodeExecutor{
		contactListRepo: contactListRepo,
	}
}

// NodeType returns the node type this executor handles
func (e *RemoveFromListNodeExecutor) NodeType() domain.NodeType {
	return domain.NodeTypeRemoveFromList
}

// Execute processes a remove-from-list node
func (e *RemoveFromListNodeExecutor) Execute(ctx context.Context, params NodeExecutionParams) (*NodeExecutionResult, error) {
	config, err := parseRemoveFromListNodeConfig(params.Node.Config)
	if err != nil {
		return nil, fmt.Errorf("invalid remove-from-list node config: %w", err)
	}

	// Remove contact from list
	err = e.contactListRepo.RemoveContactFromList(ctx, params.WorkspaceID, params.Contact.ContactEmail, config.ListID)
	if err != nil {
		// Log but don't fail - contact might not be in list
		return &NodeExecutionResult{
			NextNodeID: params.Node.NextNodeID,
			Status:     domain.ContactAutomationStatusActive,
			Output: buildNodeOutput(domain.NodeTypeRemoveFromList, map[string]interface{}{
				"list_id": config.ListID,
				"error":   err.Error(),
			}),
		}, nil
	}

	return &NodeExecutionResult{
		NextNodeID: params.Node.NextNodeID,
		Status:     domain.ContactAutomationStatusActive,
		Output: buildNodeOutput(domain.NodeTypeRemoveFromList, map[string]interface{}{
			"list_id": config.ListID,
		}),
	}, nil
}

// parseRemoveFromListNodeConfig parses remove-from-list node configuration from map
func parseRemoveFromListNodeConfig(config map[string]interface{}) (*domain.RemoveFromListNodeConfig, error) {
	data, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal config: %w", err)
	}

	var c domain.RemoveFromListNodeConfig
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}

	if err := c.Validate(); err != nil {
		return nil, err
	}

	return &c, nil
}

// ListStatusBranchNodeExecutor executes list status branch nodes
type ListStatusBranchNodeExecutor struct {
	contactListRepo domain.ContactListRepository
}

// NewListStatusBranchNodeExecutor creates a new list status branch node executor
func NewListStatusBranchNodeExecutor(contactListRepo domain.ContactListRepository) *ListStatusBranchNodeExecutor {
	return &ListStatusBranchNodeExecutor{
		contactListRepo: contactListRepo,
	}
}

// NodeType returns the node type this executor handles
func (e *ListStatusBranchNodeExecutor) NodeType() domain.NodeType {
	return domain.NodeTypeListStatusBranch
}

// Execute processes a list status branch node
func (e *ListStatusBranchNodeExecutor) Execute(ctx context.Context, params NodeExecutionParams) (*NodeExecutionResult, error) {
	config, err := parseListStatusBranchNodeConfig(params.Node.Config)
	if err != nil {
		return nil, fmt.Errorf("invalid list_status_branch node config: %w", err)
	}

	// Query contact's status in the specified list
	contactList, err := e.contactListRepo.GetContactListByIDs(
		ctx,
		params.WorkspaceID,
		params.Contact.ContactEmail,
		config.ListID,
	)

	var nextNodeID string
	var branchTaken string
	var contactStatus string

	if err != nil {
		// Check if error is "not found" - means contact is not in list
		if _, ok := err.(*domain.ErrContactListNotFound); ok {
			nextNodeID = config.NotInListNodeID
			branchTaken = "not_in_list"
			contactStatus = "not_found"
		} else {
			// Actual error - propagate it
			return nil, fmt.Errorf("failed to check contact list status: %w", err)
		}
	} else {
		// Contact found in list - check status
		contactStatus = string(contactList.Status)
		if contactList.Status == domain.ContactListStatusActive {
			nextNodeID = config.ActiveNodeID
			branchTaken = "active"
		} else {
			// Any non-active status: pending, unsubscribed, bounced, complained
			nextNodeID = config.NonActiveNodeID
			branchTaken = "non_active"
		}
	}

	// Handle case where branch has no target (terminal)
	var nextNodePtr *string
	if nextNodeID != "" {
		nextNodePtr = &nextNodeID
	}

	status := domain.ContactAutomationStatusActive
	if nextNodePtr == nil {
		status = domain.ContactAutomationStatusCompleted
	}

	return &NodeExecutionResult{
		NextNodeID: nextNodePtr,
		Status:     status,
		Output: buildNodeOutput(domain.NodeTypeListStatusBranch, map[string]interface{}{
			"list_id":        config.ListID,
			"branch_taken":   branchTaken,
			"contact_status": contactStatus,
		}),
	}, nil
}

// parseListStatusBranchNodeConfig parses list status branch node configuration from map
func parseListStatusBranchNodeConfig(config map[string]interface{}) (*domain.ListStatusBranchNodeConfig, error) {
	data, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal config: %w", err)
	}

	var c domain.ListStatusBranchNodeConfig
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}

	if err := c.Validate(); err != nil {
		return nil, err
	}

	return &c, nil
}

// ABTestNodeExecutor executes A/B test nodes
type ABTestNodeExecutor struct{}

// NewABTestNodeExecutor creates a new A/B test node executor
func NewABTestNodeExecutor() *ABTestNodeExecutor {
	return &ABTestNodeExecutor{}
}

// NodeType returns the node type this executor handles
func (e *ABTestNodeExecutor) NodeType() domain.NodeType {
	return domain.NodeTypeABTest
}

// Execute processes an A/B test node using deterministic variant selection
func (e *ABTestNodeExecutor) Execute(ctx context.Context, params NodeExecutionParams) (*NodeExecutionResult, error) {
	config, err := parseABTestNodeConfig(params.Node.Config)
	if err != nil {
		return nil, fmt.Errorf("invalid ab_test node config: %w", err)
	}

	// Select variant deterministically based on email + nodeID
	variant := e.selectVariantDeterministic(
		params.Contact.ContactEmail,
		params.Node.ID,
		config.Variants,
	)

	return &NodeExecutionResult{
		NextNodeID: &variant.NextNodeID,
		Status:     domain.ContactAutomationStatusActive,
		Output: buildNodeOutput(domain.NodeTypeABTest, map[string]interface{}{
			"variant_id":   variant.ID,
			"variant_name": variant.Name,
		}),
	}, nil
}

// selectVariantDeterministic selects a variant using deterministic hashing
// Same email + nodeID will always result in the same variant
func (e *ABTestNodeExecutor) selectVariantDeterministic(email, nodeID string, variants []domain.ABTestVariant) domain.ABTestVariant {
	// Use FNV-32a hash for deterministic selection
	h := fnv32a(email + nodeID)
	roll := int(h % 100)

	cumulative := 0
	for _, v := range variants {
		cumulative += v.Weight
		if roll < cumulative {
			return v
		}
	}
	// Fallback to last variant if weights don't sum to 100
	return variants[len(variants)-1]
}

// fnv32a computes FNV-1a 32-bit hash
func fnv32a(s string) uint32 {
	const prime32 = 16777619
	const offset32 = 2166136261

	h := uint32(offset32)
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= prime32
	}
	return h
}

// parseABTestNodeConfig parses A/B test node configuration from map
func parseABTestNodeConfig(config map[string]interface{}) (*domain.ABTestNodeConfig, error) {
	data, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal config: %w", err)
	}

	var c domain.ABTestNodeConfig
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}

	if err := c.Validate(); err != nil {
		return nil, err
	}

	return &c, nil
}

// WebhookNodeExecutor executes webhook nodes.
//
// The URL is whatever a member holding automations:write typed, and up to 10 KB
// of the response is stored on the node execution, where automations read
// returns it. The client therefore decides where a node may connect: app wiring
// passes the SSRF-safe one, which refuses private, loopback, link-local and
// reserved addresses on the first hop and on every redirect, unless the
// deployment opts out with WEBHOOK_DELIVERY_ALLOW_PRIVATE_HOSTS.
type WebhookNodeExecutor struct {
	httpClient *http.Client
	logger     logger.Logger
}

// NewWebhookNodeExecutor creates a webhook node executor that sends with
// httpClient. A nil client gets the SSRF-safe one, with the node's 30s timeout,
// rather than an unguarded default: a caller that forgets to wire a client must
// fail closed.
func NewWebhookNodeExecutor(log logger.Logger, httpClient *http.Client) *WebhookNodeExecutor {
	if httpClient == nil {
		httpClient = safehttpclient.New()
		httpClient.Timeout = 30 * time.Second
	}
	return &WebhookNodeExecutor{
		httpClient: httpClient,
		logger:     log,
	}
}

// NodeType returns the node type this executor handles
func (e *WebhookNodeExecutor) NodeType() domain.NodeType {
	return domain.NodeTypeWebhook
}

// Execute processes a webhook node
func (e *WebhookNodeExecutor) Execute(ctx context.Context, params NodeExecutionParams) (*NodeExecutionResult, error) {
	// 1. Parse config
	config, err := parseWebhookNodeConfig(params.Node.Config)
	if err != nil {
		return nil, fmt.Errorf("invalid webhook node config: %w", err)
	}

	// 2. Build payload with contact data
	payload := buildWebhookPayload(params.ContactData, params.Automation, params.Node.ID)

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal webhook payload: %w", err)
	}

	// 3. Create HTTP request
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, config.URL, bytes.NewReader(payloadBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to create webhook request: %w", err)
	}

	// Set headers
	req.Header.Set("Content-Type", "application/json")
	if config.Secret != nil && *config.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+*config.Secret)
	}

	// 4. Make HTTP POST request
	resp, err := e.httpClient.Do(req)
	if err != nil {
		// The guard refused the address, on the first hop or on a redirect from it,
		// so the message cannot assume the configured URL itself resolved privately.
		// It names the opt-out because the likeliest cause after an upgrade is a
		// deployment that deliberately posts to its own network.
		if errors.Is(err, safehttpclient.ErrPrivateIP) {
			return nil, fmt.Errorf("webhook request refused: %s, or a redirect from it, leads to a private or reserved address, which webhook nodes do not connect to; set WEBHOOK_DELIVERY_ALLOW_PRIVATE_HOSTS=true to deliver to your own network: %w", config.URL, err)
		}
		return nil, fmt.Errorf("webhook request failed: %w", err)
	}
	defer resp.Body.Close()

	// Read response body (limit to 10KB)
	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 10*1024))
	if err != nil {
		return nil, fmt.Errorf("failed to read webhook response: %w", err)
	}

	// 5. Handle response status
	if resp.StatusCode >= 400 && resp.StatusCode < 500 {
		// 4xx - client error. Retried on the executor's backoff like any other node
		// error (handleError has no non-retryable class) until the journey's
		// retries run out.
		return nil, fmt.Errorf("webhook returned client error: %d %s", resp.StatusCode, string(bodyBytes))
	}
	if resp.StatusCode >= 500 {
		// 5xx - server error, return error to trigger retry via existing backoff
		return nil, fmt.Errorf("webhook returned server error: %d %s", resp.StatusCode, string(bodyBytes))
	}

	// 6. Parse JSON response for context storage
	var responseData map[string]interface{}
	if len(bodyBytes) > 0 {
		if err := json.Unmarshal(bodyBytes, &responseData); err != nil {
			// If response isn't valid JSON, store as raw string
			responseData = map[string]interface{}{
				"raw": string(bodyBytes),
			}
		}
	}

	e.logger.WithFields(map[string]interface{}{
		"workspace_id":  params.WorkspaceID,
		"automation_id": params.Automation.ID,
		"url":           config.URL,
		"status_code":   resp.StatusCode,
	}).Info("Webhook node executed successfully")

	return &NodeExecutionResult{
		NextNodeID: params.Node.NextNodeID,
		Status:     domain.ContactAutomationStatusActive,
		Output: buildNodeOutput(domain.NodeTypeWebhook, map[string]interface{}{
			"url":         config.URL,
			"status_code": resp.StatusCode,
			"response":    responseData,
		}),
	}, nil
}

// buildWebhookPayload creates the payload for webhook requests
func buildWebhookPayload(contact *domain.Contact, automation *domain.Automation, nodeID string) map[string]interface{} {
	payload := map[string]interface{}{
		"node_id":   nodeID,
		"timestamp": time.Now().UTC().Format(time.RFC3339),
	}

	if contact != nil {
		payload["email"] = contact.Email
		payload["contact"] = contact
	}

	if automation != nil {
		payload["automation_id"] = automation.ID
		payload["automation_name"] = automation.Name
	}

	return payload
}

// parseWebhookNodeConfig parses webhook node configuration from map
func parseWebhookNodeConfig(config map[string]interface{}) (*domain.WebhookNodeConfig, error) {
	data, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal config: %w", err)
	}

	var c domain.WebhookNodeConfig
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}

	if err := c.Validate(); err != nil {
		return nil, err
	}

	return &c, nil
}
