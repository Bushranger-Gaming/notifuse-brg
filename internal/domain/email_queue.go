package domain

import (
	"context"
	"database/sql"
	"os"
	"time"
)

//go:generate mockgen -destination mocks/mock_email_queue_repository.go -package mocks github.com/Notifuse/notifuse/internal/domain EmailQueueRepository

// EmailQueueStatus represents the status of a queued email
type EmailQueueStatus string

const (
	EmailQueueStatusPending    EmailQueueStatus = "pending"
	EmailQueueStatusProcessing EmailQueueStatus = "processing"
	EmailQueueStatusFailed     EmailQueueStatus = "failed"
	EmailQueueStatusPaused     EmailQueueStatus = "paused"
	// EmailQueueStatusCancelled is what a release of held mail turns the queued emails of
	// players the cancel_on_release rule blocks into, before any of the held mail goes back
	// on its way. It is terminal like a given-up-on failure, but no retry route resets it
	// and no sweep deletes it: the worker never fetches it, and a delay step following the
	// email counts it as still coming (DelayNodeExecutor.sendBase), so the journey of an
	// excluded player stays parked instead of queueing the flow's next email.
	EmailQueueStatusCancelled EmailQueueStatus = "cancelled"
	// Note: There is no "sent" status - entries are deleted immediately after successful send
)

// EmailQueueCancelExcludedReason is the last_error a cancelled queue row carries, the one
// wording Ops' own cancel script writes (scripts/server/cancel_excluded.sql, brg-crm #84),
// so a row the script cancelled and a row a release cancelled read the same.
const EmailQueueCancelExcludedReason = "player self-excluded or disabled after queueing"

// EmailQueueSourceType identifies the origin of the queued email
type EmailQueueSourceType string

const (
	EmailQueueSourceBroadcast  EmailQueueSourceType = "broadcast"
	EmailQueueSourceAutomation EmailQueueSourceType = "automation"
)

// Queue priorities. The worker takes the lowest number first within an integration,
// then the oldest row, so a smaller number goes ahead of a larger one whatever its age.
// Never 0: Enqueue reads 0 as "not set" and stores EmailQueuePriorityMarketing.
const (
	// EmailQueuePriorityHigh is the priority of an email sent from an automation email
	// step marked high priority (welcome and verification mail, say). It goes ahead of
	// every marketing row, broadcast or automation, that is queued. 1 and 2 are left
	// free above it.
	EmailQueuePriorityHigh = 3

	// EmailQueuePriorityMarketing is the default priority for marketing emails
	// (broadcasts and automations)
	EmailQueuePriorityMarketing = 5
)

// The base numbers of the recency priority bands. A step with a recency setting
// queues its emails at its band's base plus one step per tier below the freshest, so
// the high band runs 1..4 and the normal one 5..8 at the three tiers allowed: the
// worst high row still stands before the best normal one, as 3 stands before 5 today.
const (
	// RecencyPriorityHighBase is the freshest band of a high step with a recency
	// setting; the bands below it run 2, 3, 4.
	RecencyPriorityHighBase = 1

	// RecencyPriorityNormalBase is the freshest band of a normal step with a recency
	// setting; the bands below it run 6, 7, 8.
	RecencyPriorityNormalBase = 5
)

// EmailQueueEntry represents a single email in the queue
type EmailQueueEntry struct {
	ID            string               `json:"id"`
	Status        EmailQueueStatus     `json:"status"`
	Priority      int                  `json:"priority"`
	SourceType    EmailQueueSourceType `json:"source_type"`
	SourceID      string               `json:"source_id"` // BroadcastID or AutomationID
	IntegrationID string               `json:"integration_id"`
	ProviderKind  EmailProviderKind    `json:"provider_kind"`

	// Email identification
	ContactEmail string `json:"contact_email"`
	MessageID    string `json:"message_id"`
	TemplateID   string `json:"template_id"`

	// Serialized payload for sending (contains all data needed to send)
	Payload EmailQueuePayload `json:"payload"`

	// SenderDomain is the mail domain of the From address, read the way every place reads
	// it (domain.SenderDomainOfEmail): the database column email_queue.sender_domain,
	// generated from the payload, and carried here so the fetches — which need it in
	// WHERE clauses of their own — can name it in the rows they return. "" for a row
	// with no From address, which no cap and no pair ever matches; the worker's own
	// reading of a row's domain (entrySenderDomain) still resolves such a row through
	// the sender it names.
	SenderDomain string `json:"sender_domain,omitempty"`

	// UncheckedFirst is the mark on a waiting email: a first email to somebody without a good
	// mailbox check (IsUncheckedFirst), counted in its sender domain's unchecked share. It is
	// the database column email_queue.unchecked_first, written when the email is queued
	// (AskUncheckedFirst) and only ever turned from true to false after that.
	UncheckedFirst bool `json:"unchecked_first,omitempty"`

	// AskUncheckedFirst asks the queue to write the mark when the entry is queued, for the
	// whole batch in one query: set by the writers of flows and broadcasts, left false for a flow
	// of a category the share leaves out (SendingRules.UncheckedShareLeavesOut). Never stored.
	AskUncheckedFirst bool `json:"-"`

	// Retry tracking
	Attempts    int        `json:"attempts"`
	MaxAttempts int        `json:"max_attempts"`
	LastError   *string    `json:"last_error,omitempty"`
	NextRetryAt *time.Time `json:"next_retry_at,omitempty"`

	// Timestamps
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	ProcessedAt *time.Time `json:"processed_at,omitempty"`
}

// EmailQueuePayload contains all data needed to send the email
// This is stored as JSONB in the database
type EmailQueuePayload struct {
	// Email content (compiled and ready to send)
	FromAddress string `json:"from_address"`
	FromName    string `json:"from_name"`
	Subject     string `json:"subject"`
	HTMLContent string `json:"html_content"`

	// SenderID is the sender a broadcast variation or an automation step chose in place of
	// its template's, which FromAddress and FromName were resolved from. The worker sends
	// the entry only while that sender is still on the provider it sends through. Absent
	// when there is no override, and on entries queued before it existed.
	SenderID string `json:"sender_id,omitempty"`

	// ResolvedSenderID is the sender FromAddress and FromName were actually resolved from,
	// whether a variation or step chose it or the template or the provider's default did.
	// It tells a retry who owned the From, which SenderID cannot for a row that went out with
	// its template's sender. The worker does not check it: SenderID alone is what it holds an
	// override to. Absent on entries queued before it existed.
	ResolvedSenderID string `json:"resolved_sender_id,omitempty"`

	// Options
	EmailOptions EmailOptions `json:"email_options"`

	// Provider configuration (rate limit needed for worker)
	RateLimitPerMinute int `json:"rate_limit_per_minute"`

	// Provider settings (encrypted, will be decrypted by worker)
	ProviderSettings map[string]interface{} `json:"provider_settings"`

	// Message history tracking fields
	TemplateVersion int                    `json:"template_version"`        // Needed for message_history
	ListID          string                 `json:"list_id,omitempty"`       // List the email is sent for (broadcasts and automations)
	TemplateData    map[string]interface{} `json:"template_data,omitempty"` // For message history logging

	// IgnoresOptOut is set when the email goes to unsubscribed people on purpose: a flow's
	// email whose template is not marketing or blog, and a broadcast that keeps the list's
	// unsubscribed contacts (a notice). The worker then skips its last look at the list.
	// Rows queued before it existed have no field: a flow's row is checked, a broadcast's
	// row only when it carries a List-Unsubscribe URL (a notice carries none).
	IgnoresOptOut bool `json:"ignores_opt_out,omitempty"`

	// MovedAside is how many times the worker has put this row back in the queue because it
	// could neither send it nor settle it for a reason that is not the provider's or a
	// throttle's (its history cannot be written). It lives on the row, so a restart of the
	// worker does not start the count over, and a retry that revives the row starts it again
	// at zero. Absent until the first time.
	MovedAside int `json:"moved_aside,omitempty"`

	// ContactAutomationID is set only for sends from an exit_on_reply automation.
	// When present, the worker performs the just-in-time reply guard before sending
	// and records the recipient-visible Message-ID for reply matching. Absent for
	// all other sends (the feature is free for everyone else).
	ContactAutomationID *string `json:"contact_automation_id,omitempty"`

	// OpensTracked and ClicksTracked record what the compiled HTML carries, for
	// message_history. An entry queued before they existed has neither.
	OpensTracked  *bool `json:"opens_tracked,omitempty"`
	ClicksTracked *bool `json:"clicks_tracked,omitempty"`
}

// ToSendEmailProviderRequest converts the payload to a SendEmailProviderRequest
// The provider must be passed in separately as it's not stored in the payload
func (p *EmailQueuePayload) ToSendEmailProviderRequest(workspaceID, integrationID, messageID, toEmail string, provider *EmailProvider) *SendEmailProviderRequest {
	return &SendEmailProviderRequest{
		WorkspaceID:   workspaceID,
		IntegrationID: integrationID,
		MessageID:     messageID,
		FromAddress:   p.FromAddress,
		FromName:      p.FromName,
		To:            toEmail,
		Subject:       p.Subject,
		Content:       p.HTMLContent,
		Provider:      provider,
		EmailOptions:  p.EmailOptions,
	}
}

// EmailQueueSourceCounts breaks one source's queue rows down by what they are
// waiting on. It answers the question the broadcast page could not: a campaign is
// finished when nothing here is still in flight, and a campaign that finished with
// FailedTerminal above zero did not reach everyone.
//
// This has to come from the queue rather than from message history. sent_at is
// stamped on the first attempt whatever happens next (and moved to the send that goes out when
// a message that failed is sent again), so counting history rows
// cannot separate "delivered" from "gave up", and history is written after the
// queue row is deleted, so its row count is not a reliable denominator either.
type EmailQueueSourceCounts struct {
	Pending    int64 `json:"pending"`
	Processing int64 `json:"processing"`
	Paused     int64 `json:"paused"`
	// FailedRetrying carries a retry date and will be picked up again on its own.
	FailedRetrying int64 `json:"failed_retrying"`
	// FailedTerminal has been given up on: no retry date, nothing will pick it up.
	// That covers both an entry that spent every attempt and one refused by something
	// there is no point repeating, such as a mailbox that does not exist.
	FailedTerminal int64 `json:"failed_terminal"`
}

// InFlight reports whether anything is still on its way out for this source.
func (c *EmailQueueSourceCounts) InFlight() int64 {
	return c.Pending + c.Processing + c.Paused + c.FailedRetrying
}

// EmailQueueRetryRoute is one group of the abandoned rows of a source that were queued the
// same way: on the same integration, with the same sender and From, for the same template. A
// retry decides where each group goes back to, because what a row may be sent through depends
// on who owns its From, which only the workspace knows.
type EmailQueueRetryRoute struct {
	// IntegrationID is the integration the rows were queued on.
	IntegrationID string `json:"integration_id"`
	// ResolvedSenderID is the sender the rows were queued with, recorded on every row since
	// it was added. Empty on rows queued before.
	ResolvedSenderID string `json:"resolved_sender_id"`
	// SenderID is the sender a broadcast variation or an automation step chose in place of
	// its template's. Empty when none was chosen.
	SenderID string `json:"sender_id"`
	// TemplateID is the template the rows were compiled from.
	TemplateID string `json:"template_id"`
	// FromAddress is the From the rows carry.
	FromAddress string `json:"from_address"`
	// Count is how many rows the group has. Set when the groups are listed.
	Count int64 `json:"count"`
	// TargetIntegrationID is where the caller sends the group back to. Empty leaves the
	// group failed. Set by the caller before the groups are handed back to be requeued.
	TargetIntegrationID string `json:"target_integration_id"`
	// TargetProviderKind and TargetRateLimitPerMinute are the target's own, which the rows
	// take with it: the provider kind of a row and the rate limit on its payload describe the
	// integration it is queued on. Set by the caller together with TargetIntegrationID.
	TargetProviderKind       EmailProviderKind `json:"target_provider_kind"`
	TargetRateLimitPerMinute int               `json:"target_rate_limit_per_minute"`
	// TargetSenderID is the sender of the target that has the group's From, set when the rows
	// name a sender (a variation's or step's, or the one their From was resolved from): they
	// take it, so the sender they name is one the target has. Empty leaves the rows' as they are.
	TargetSenderID string `json:"target_sender_id"`
}

// EmailQueueStats provides queue statistics for a workspace
type EmailQueueStats struct {
	Pending    int64 `json:"pending"`
	Processing int64 `json:"processing"`
	Failed     int64 `json:"failed"`
	// Note: Sent entries are deleted immediately, not tracked in stats
}

// EmailQueueRepository defines data access for the email queue
type EmailQueueRepository interface {
	// The position of each sequential sender pool lives in the workspace database next to the
	// queue its rows go to, so the turns of a pool carry on after a restart
	SenderPoolCursors

	// Enqueue adds emails to the queue
	Enqueue(ctx context.Context, workspaceID string, entries []*EmailQueueEntry) error

	// EnqueueTx adds emails to the queue within an existing transaction
	EnqueueTx(ctx context.Context, tx *sql.Tx, entries []*EmailQueueEntry) error

	// EnqueueAdvancingSenderPools adds the emails and, in the same transaction, moves each
	// sequential sender pool on by the turns the batch took from it: a batch is queued if and only if
	// its turns are taken. A move applies only while the pool is still at the position the batch
	// started from, and a pool that is elsewhere, or whose row is gone, refuses the batch: nothing is
	// written and the error is ErrSenderPoolPositionMoved, for the batch to be built again from the
	// new position. The moves are applied before the rows are inserted.
	EnqueueAdvancingSenderPools(ctx context.Context, workspaceID string, entries []*EmailQueueEntry, moves []SenderPoolMove) error

	// FetchPendingForIntegration returns up to limit rows of one integration that are
	// due: pending and not out of attempts, failed with a retry date in the past, or
	// stuck in processing for over two minutes. Ordered by priority ASC (lower =
	// higher priority), then created_at ASC.
	FetchPendingForIntegration(ctx context.Context, workspaceID string, integrationID string, limit int) ([]*EmailQueueEntry, error)

	// FetchPendingForIntegrationExcludingGroups is FetchPendingForIntegration without the
	// rows addressed to the destination groups given, which an email throttle has no
	// place left for. They stay queued as they are; leaving them out of the fetch is what
	// keeps a full group from filling the batch ahead of the others.
	FetchPendingForIntegrationExcludingGroups(ctx context.Context, workspaceID string, integrationID string, limit int, excluded []DestinationGroup) ([]*EmailQueueEntry, error)

	// FetchPendingForIntegrationExcludingSenderDomains is FetchPendingForIntegrationExcludingGroups
	// that also leaves out the rows whose From address is on one of the sender domains
	// given, the domains that have spent their daily cap. Without it a spent domain's rows,
	// first in the queue and never sent, would fill every batch and keep the other
	// domains' rows from being fetched at all. Rows with no From address are left in.
	FetchPendingForIntegrationExcludingSenderDomains(ctx context.Context, workspaceID string, integrationID string, limit int, excludedGroups []DestinationGroup, excludedSenderDomains []string) ([]*EmailQueueEntry, error)

	// FetchPendingForIntegrationWithNightPause is FetchPendingForIntegrationExcludingSenderDomains
	// that also leaves out the rows the night pause holds (see NightPauseFetchFilter): the
	// rows of a campaign paused by its own rule, and the rows of a campaign with no rule of
	// its own whose sender domain's answer (that domain's own rule, else the workspace's)
	// is paused. Without it a paused campaign's rows, first in the queue and never sent,
	// would fill every batch and keep the rows that may go from being fetched at all. The
	// fullClassPairs it is given, each a (sender domain, class) pair whose share of a warming
	// domain's day is spent (the classes there are today are the destination groups), leave
	// out their rows the same way — as pairs: rows of the same domain in other classes, and
	// of other domains in the same class, are still fetched.
	FetchPendingForIntegrationWithNightPause(ctx context.Context, workspaceID string, integrationID string, limit int, excludedGroups []DestinationGroup, excludedSenderDomains []string, fullClassPairs []FullClassPair, night *NightPauseFetchFilter) ([]*EmailQueueEntry, error)

	// FetchPendingOrphans returns up to limit due rows whose integration is not in
	// integrationIDs, so that rows of a deleted integration still reach a terminal
	// state. An empty list matches every due row.
	FetchPendingOrphans(ctx context.Context, workspaceID string, integrationIDs []string, limit int) ([]*EmailQueueEntry, error)

	// CampaignsWithQueuedRows answers, in one query, which of the campaigns given still
	// have rows waiting in the queue: pending, processing, or failed with a retry to come.
	// A processed broadcast with such rows still sends them, so its own settings still
	// matter; the list of the night pause levels reads this rather than the status alone.
	CampaignsWithQueuedRows(ctx context.Context, workspaceID string, campaigns []CampaignRef) (map[CampaignRef]bool, error)

	// MarkAsProcessing atomically claims an entry for sending: it marks it processing
	// and counts the attempt, but only while the fetches would return it (due pending or
	// failed, or stuck in processing) and it is still queued on integrationID, the one the
	// caller fetched it for. A row another instance moved to another integration in between
	// is not the caller's to send. Otherwise it returns an error and changes nothing.
	MarkAsProcessing(ctx context.Context, workspaceID string, id string, integrationID string) error

	// MarkAsSent deletes the entry after successful send
	// (entries are removed immediately rather than marked with a "sent" status)
	MarkAsSent(ctx context.Context, workspaceID string, id string) error

	// MarkAsFailed marks an entry as failed and schedules retry
	MarkAsFailed(ctx context.Context, workspaceID string, id string, errorMsg string, nextRetryAt *time.Time) error

	// ReleaseThrottled gives back a row whose send the provider refused for its pace:
	// the row is due again at once and the attempt its claim counted is returned. Only
	// a row still processing is changed.
	ReleaseThrottled(ctx context.Context, workspaceID string, id string, errorMsg string) error

	// ReleaseClaim gives back a row the worker claimed on integrationID and will not send:
	// it is pending and due again at once, and the attempt its claim counted is returned. Only
	// a row still processing on integrationID is changed, so a row another instance has since
	// moved or claimed is left alone.
	ReleaseClaim(ctx context.Context, workspaceID string, id string, integrationID string, errorMsg string) error

	// ReleaseClaimUntil is ReleaseClaim for a row that must not be read again at once, because
	// what stopped it (a database read that failed) will most likely still fail: the row is
	// pending, its attempt is returned, and it is not due before retryAt.
	ReleaseClaimUntil(ctx context.Context, workspaceID string, id string, integrationID string, errorMsg string, retryAt time.Time) error

	// MoveAside is ReleaseClaimUntil for a row the worker could neither send nor settle, for a
	// reason that is not the provider's or a throttle's: it also records on the row, in its
	// payload, how many times it has been moved aside (times), so that the count survives a
	// restart and a worker that finds the row later knows how often it has been tried.
	MoveAside(ctx context.Context, workspaceID string, id string, integrationID string, errorMsg string, retryAt time.Time, times int) error

	// RebindToIntegration moves a row the worker has claimed to the integration that owns
	// its From, and leaves it pending for that integration's lane: the integration, the
	// provider kind and the rate limit on the payload become the target's, the row is due
	// at once, and the attempt its claim counted is returned, since nothing was sent and
	// no provider refused it. senderID, when not empty, is the sender of the target that has
	// the From: it becomes the row's recorded sender (and its chosen one, when it had one), so
	// that the sender the row names is one the target has. Only a row still processing on
	// fromIntegrationID is changed; the answer says whether it was.
	RebindToIntegration(ctx context.Context, workspaceID string, id string, fromIntegrationID string, toIntegrationID string, providerKind EmailProviderKind, rateLimitPerMinute int, senderID string) (bool, error)

	// Delete removes a queue entry
	Delete(ctx context.Context, workspaceID string, entryID string) error

	// MarkAsPermanentlyFailed records that an entry has spent every attempt and
	// nothing will retry it on its own. The row is kept rather than deleted: it is
	// the only record of who was not reached and the only thing a retry can revive.
	MarkAsPermanentlyFailed(ctx context.Context, workspaceID string, entryID string, errorMsg string) error

	// ListTerminallyFailedRoutes returns the abandoned entries of a source grouped by how
	// they were queued, so that a retry can decide for each group which integration it may
	// go back to.
	ListTerminallyFailedRoutes(ctx context.Context, workspaceID string, sourceType EmailQueueSourceType, sourceID string) ([]EmailQueueRetryRoute, error)

	// ResetTerminallyFailedBySource puts the abandoned entries of the groups that have a
	// target back in the queue with a fresh attempt budget, on the integration their group's
	// target names. Entries of a group with no target stay failed. Returns how many were
	// requeued.
	//
	// Deliberately narrow: an entry still retrying is on its way back by itself, and
	// resetting its counter mid-flight would give it more tries than the policy allows.
	// The target is the caller's to choose because an entry carries the From of the sender it
	// was queued with, which only the integration that owns the sender may send as.
	ResetTerminallyFailedBySource(ctx context.Context, workspaceID string, sourceType EmailQueueSourceType, sourceID string, routes []EmailQueueRetryRoute) (int64, error)

	// DeleteTerminallyFailedOlderThan sweeps abandoned entries past the retention
	// window. They hold one recipient's compiled email, so they cannot be kept
	// forever; the window is what a retry has to be used within.
	DeleteTerminallyFailedOlderThan(ctx context.Context, workspaceID string, days int) (int64, error)

	// CountDue is how many queued emails are due now: pending, or failed with their retry due. The queue
	// holds marketing only, so while all marketing is paused these are the emails that wait for it.
	CountDue(ctx context.Context, workspaceID string) (int, error)

	// GetStats returns queue statistics for a workspace
	GetStats(ctx context.Context, workspaceID string) (*EmailQueueStats, error)

	// GetBySourceID retrieves queue entries by source type and ID
	// Useful for tracking broadcast/automation progress
	GetBySourceID(ctx context.Context, workspaceID string, sourceType EmailQueueSourceType, sourceID string) ([]*EmailQueueEntry, error)

	// GetBySourceAndContact returns the source's queue rows addressed to one
	// contact: what a delay step asks about when it waits for the journey's
	// emails to leave the queue. Served by idx_email_queue_source, which the
	// contact filter narrows; the payload is not read, so only the row's own
	// columns are populated (Payload stays empty).
	GetBySourceAndContact(ctx context.Context, workspaceID string, sourceType EmailQueueSourceType, sourceID string, contactEmail string) ([]*EmailQueueEntry, error)

	// CountBySourceAndStatus counts entries by source and status
	CountBySourceAndStatus(ctx context.Context, workspaceID string, sourceType EmailQueueSourceType, sourceID string, status EmailQueueStatus) (int64, error)

	// GetSourceCounts breaks a source's rows down by what they are waiting on, in
	// one round trip. This is the authority on whether a broadcast has finished.
	GetSourceCounts(ctx context.Context, workspaceID string, sourceType EmailQueueSourceType, sourceID string) (*EmailQueueSourceCounts, error)

	// ListActiveSourcesByIntegration returns the distinct sources that still have
	// live rows on one integration. Used to find what an outage on that integration
	// is actually affecting.
	ListActiveSourcesByIntegration(ctx context.Context, workspaceID string, sourceType EmailQueueSourceType, integrationID string) ([]string, error)

	// CountWaitingForIntegration counts the rows of one integration that are waiting
	// for it: pending and not out of attempts, or failed with a retry still to come.
	// This is what workspaces.setIntegrationEnabled answers as `waiting` — the mail a
	// switched-off integration is holding — so terminal failures and rows mid-send are
	// not part of it.
	CountWaitingForIntegration(ctx context.Context, workspaceID string, integrationID string) (int64, error)

	// CountWaitingByIntegration is that count for the given integrations of the workspace in one
	// grouped query (an integration with nothing waiting is not a key). It is the `waiting` of
	// workspaces.integrationHealth.
	CountWaitingByIntegration(ctx context.Context, workspaceID string, integrationIDs []string) (map[string]int64, error)

	// CancelExcluded cancels the queued emails of the players the rule blocks, over the whole
	// queue and in one transaction, and answers the numbers (ReleasedWaiting stays empty). It is
	// what a release that does not go through senderDomains.update does first.
	CancelExcluded(ctx context.Context, workspaceID string, rules CancelOnReleaseRule) (SenderDomainReleaseCounts, error)

	// CountExcludedForIntegration answers what switching an integration on would cancel and, under
	// ReleasedWaiting, how many of its emails would then go. It writes nothing.
	CountExcludedForIntegration(ctx context.Context, workspaceID, integrationID string, rules CancelOnReleaseRule) (SenderDomainReleaseCounts, error)

	// PauseBySource marks all pending/failed entries for a source as paused.
	// Processing entries are untouched (mid-send, will complete naturally).
	// Returns the number of rows affected.
	PauseBySource(ctx context.Context, workspaceID string, sourceType EmailQueueSourceType, sourceID string) (int64, error)

	// PauseBySourceTx is the transactional variant of PauseBySource.
	PauseBySourceTx(ctx context.Context, tx *sql.Tx, sourceType EmailQueueSourceType, sourceID string) (int64, error)

	// ResumeBySource marks all paused entries for a source back to pending
	// and clears next_retry_at so retries pick up immediately.
	// Returns the number of rows affected.
	ResumeBySource(ctx context.Context, workspaceID string, sourceType EmailQueueSourceType, sourceID string) (int64, error)

	// ResumeBySourceTx is the transactional variant of ResumeBySource.
	ResumeBySourceTx(ctx context.Context, tx *sql.Tx, sourceType EmailQueueSourceType, sourceID string) (int64, error)

	// DeleteBySource deletes all pending/failed/paused entries for a source.
	// Processing entries are untouched (mid-send, will complete naturally).
	// Returns the number of rows deleted.
	DeleteBySource(ctx context.Context, workspaceID string, sourceType EmailQueueSourceType, sourceID string) (int64, error)

	// DeleteBySourceTx is the transactional variant of DeleteBySource.
	DeleteBySourceTx(ctx context.Context, tx *sql.Tx, sourceType EmailQueueSourceType, sourceID string) (int64, error)

	// DeleteForEmail removes every queued email addressed to a contact, so that
	// deleting the contact also stops mail already waiting to go out to them.
	// Returns the number of rows deleted.
	//
	// Unlike DeleteBySource this does NOT spare 'processing' entries. There the
	// exclusion is right — the row is mid-send and will resolve itself. Here it
	// would not: a worker that dies mid-send leaves the row in 'processing', and
	// the worker's fetch reclaims anything stuck there for more than two minutes, which
	// would then send to the address we were asked to erase.
	DeleteForEmail(ctx context.Context, workspaceID string, email string) (int64, error)
}

// getEmailQueueRetryBase returns the base retry interval for exponential backoff.
// Can be overridden via EMAIL_QUEUE_RETRY_BASE environment variable for testing.
// Default is 1 minute.
func getEmailQueueRetryBase() time.Duration {
	if base := os.Getenv("EMAIL_QUEUE_RETRY_BASE"); base != "" {
		if d, err := time.ParseDuration(base); err == nil {
			return d
		}
	}
	return 1 * time.Minute
}

// CalculateNextRetryTime calculates the next retry time using exponential backoff
// Backoff: base, 2*base, 4*base for attempts 1, 2, 3 (default base = 1min)
func CalculateNextRetryTime(attempts int) time.Time {
	if attempts <= 0 {
		attempts = 1
	}
	// 2^(attempts-1) * base
	base := getEmailQueueRetryBase()
	multiplier := 1 << uint(attempts-1)
	return time.Now().UTC().Add(time.Duration(multiplier) * base)
}
