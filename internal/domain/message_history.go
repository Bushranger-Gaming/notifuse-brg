package domain

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"net/url"
	"time"

	"github.com/asaskevich/govalidator"
)

//go:generate mockgen -destination mocks/mock_message_history_service.go -package mocks github.com/Notifuse/notifuse/internal/domain MessageHistoryService
//go:generate mockgen -destination mocks/mock_message_history_repository.go -package mocks github.com/Notifuse/notifuse/internal/domain MessageHistoryRepository

// MessageStatus represents the current status of a message
type MessageEvent string

const (
	// Message status constants
	MessageEventSent         MessageEvent = "sent"
	MessageEventDelivered    MessageEvent = "delivered"
	MessageEventFailed       MessageEvent = "failed"
	MessageEventOpened       MessageEvent = "opened"
	MessageEventClicked      MessageEvent = "clicked"
	MessageEventBounced      MessageEvent = "bounced"
	MessageEventComplained   MessageEvent = "complained"
	MessageEventUnsubscribed MessageEvent = "unsubscribed"
)

// MessageEventUpdate represents a status update for a message
type MessageEventUpdate struct {
	ID         string       `json:"id"`
	Event      MessageEvent `json:"event"`
	Timestamp  time.Time    `json:"timestamp"`
	StatusInfo *string      `json:"status_info,omitempty"`

	// BounceSuppresses is for a bounced event: whether this hard bounce suppresses the
	// contact (the list the message was sent for goes to bounced and the address is
	// remembered in email_suppressions) or not (it followed the sender or the mail's
	// content, not the mailbox, so neither is touched). The writer that classified the
	// reason says; the database's status function reads it from the transaction-local
	// setting notifuse.bounce_suppresses that SetStatusesIfNotSet sets around the update.
	// nil — every writer with no opinion — suppresses, as the trigger always did.
	BounceSuppresses *bool `json:"-"`
}

// ChannelOptions represents channel-specific delivery options
// This structure allows future extension for SMS/push without breaking changes
type ChannelOptions struct {
	// Email-specific options
	FromAddress    string   `json:"from_address,omitempty"`
	FromName       *string  `json:"from_name,omitempty"`
	Subject        *string  `json:"subject,omitempty"`
	SubjectPreview *string  `json:"subject_preview,omitempty"`
	CC             []string `json:"cc,omitempty"`
	BCC            []string `json:"bcc,omitempty"`
	ReplyTo        string   `json:"reply_to,omitempty"`
	// IntegrationID is the email integration the row's message left through — the one that sent
	// THIS attempt, so a resend names the integration of the resend, not of the first try. Every
	// writer of an email's history row sets it; a row without one (written before the field
	// existed, or by a sender outside the integrations) counts with the rest wherever the row is
	// read. Nothing sends from it: it is a record, not an address to route by.
	IntegrationID string `json:"integration_id,omitempty"`
	// UncheckedFirst says the email was a first email to somebody without a good check when it
	// was sent (the queue row still carried the mark at the last look): it counted in its sender
	// domain's unchecked share. The throttle's counters of the class are started from it after a
	// restart (SenderDomainRepository.SendTimesSince), and the page counts it.
	UncheckedFirst bool `json:"unchecked_first,omitempty"`

	// Future: SMS options would go here
	// Future: Push notification options would go here
}

// Value implements the driver.Valuer interface for database storage
func (co ChannelOptions) Value() (driver.Value, error) {
	return json.Marshal(co)
}

// Scan implements the sql.Scanner interface for database retrieval
func (co *ChannelOptions) Scan(value interface{}) error {
	if value == nil {
		return nil
	}

	b, ok := value.([]byte)
	if !ok {
		return sql.ErrNoRows
	}

	cloned := bytes.Clone(b)
	return json.Unmarshal(cloned, co)
}

// MessageData represents the JSON data used to compile a template
type MessageData struct {
	// Custom fields used in template compilation
	Data map[string]interface{} `json:"data"`
	// Optional metadata for tracking
	Metadata map[string]interface{} `json:"metadata,omitempty"`
}

// Value implements the driver.Valuer interface for database storage
func (d MessageData) Value() (driver.Value, error) {
	return json.Marshal(d)
}

// Scan implements the sql.Scanner interface for database retrieval
func (d *MessageData) Scan(value interface{}) error {
	if value == nil {
		return nil
	}

	b, ok := value.([]byte)
	if !ok {
		return sql.ErrNoRows
	}

	cloned := bytes.Clone(b)
	return json.Unmarshal(cloned, &d)
}

// MessageHistory represents a record of a message sent to a contact
type MessageHistory struct {
	ID                          string               `json:"id"`
	ExternalID                  *string              `json:"external_id,omitempty"`     // For idempotency checks
	SMTPMessageID               *string              `json:"smtp_message_id,omitempty"` // Recipient-visible RFC Message-ID for reply matching; set only for exit_on_reply sends
	ContactEmail                string               `json:"contact_email"`
	BroadcastID                 *string              `json:"broadcast_id,omitempty"`
	AutomationID                *string              `json:"automation_id,omitempty"`                 // Automation this message was sent from (nullable for broadcasts/transactional)
	TransactionalNotificationID *string              `json:"transactional_notification_id,omitempty"` // Transactional notification this message was sent from
	ListID                      *string              `json:"list_id,omitempty"`                       // List this message was sent to (nullable for transactional emails)
	TemplateID                  string               `json:"template_id"`
	TemplateVersion             int64                `json:"template_version"`
	Channel                     string               `json:"channel"` // email, sms, push, etc.
	StatusInfo                  *string              `json:"status_info,omitempty"`
	MessageData                 MessageData          `json:"message_data"`
	ChannelOptions              *ChannelOptions      `json:"channel_options,omitempty"` // Channel-specific delivery options
	Attachments                 []AttachmentMetadata `json:"attachments,omitempty"`

	// Event timestamps
	SentAt         time.Time  `json:"sent_at"`
	DeliveredAt    *time.Time `json:"delivered_at,omitempty"`
	FailedAt       *time.Time `json:"failed_at,omitempty"`
	OpenedAt       *time.Time `json:"opened_at,omitempty"`
	ClickedAt      *time.Time `json:"clicked_at,omitempty"`
	BouncedAt      *time.Time `json:"bounced_at,omitempty"`
	ComplainedAt   *time.Time `json:"complained_at,omitempty"`
	UnsubscribedAt *time.Time `json:"unsubscribed_at,omitempty"`

	// OpensTracked and ClicksTracked say whether the email carried the open
	// pixel and the click redirect. nil on a message sent before they existed,
	// which counts as tracked.
	OpensTracked  *bool `json:"opens_tracked,omitempty"`
	ClicksTracked *bool `json:"clicks_tracked,omitempty"`

	// System timestamps
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type MessageHistoryStatusSum struct {
	TotalSent         int `json:"total_sent"`
	TotalDelivered    int `json:"total_delivered"`
	TotalBounced      int `json:"total_bounced"`
	TotalComplained   int `json:"total_complained"`
	TotalFailed       int `json:"total_failed"`
	TotalOpened       int `json:"total_opened"`
	TotalClicked      int `json:"total_clicked"`
	TotalUnsubscribed int `json:"total_unsubscribed"`

	// Sends (not failed) whose email was tracked for opens or clicks: the
	// denominators of the open and click rates.
	TotalOpensTracked  int `json:"total_opens_tracked"`
	TotalClicksTracked int `json:"total_clicks_tracked"`
}

// LinkClickStats aggregates clicks for a single destination URL within a broadcast
type LinkClickStats struct {
	URL          string `json:"url"`
	TotalClicks  int64  `json:"total_clicks"`
	UniqueClicks int64  `json:"unique_clicks"` // messages that clicked this URL at least once
}

// MessageWindowLookup pairs the address a delivery event reports with the
// moment it happened: the window of the messages that may match it ends there.
// SentFrom, when set, restricts the window to messages sent from that address
// (compared case-insensitively); empty reads every sender's messages.
type MessageWindowLookup struct {
	Email    string
	NotAfter time.Time
	SentFrom string
}

// AutomationStepStats aggregates the messages one email step of an automation sent.
// message_history records no node id (node executions live in their own table,
// unlinked to messages), so the step is the template: each email step sends its
// own template, and messages are grouped by template_id. Two steps that share a
// template merge into one row.
type AutomationStepStats struct {
	TemplateID      string                  `json:"template_id"`
	TemplateName    string                  `json:"template_name,omitempty"`    // from the templates table; empty when it no longer exists
	TemplateSubject string                  `json:"template_subject,omitempty"` // subject of the version the messages were sent with; when message_history recorded no version (automation queue sends), the newest non-deleted version's
	Stats           MessageHistoryStatusSum `json:"stats"`
}

// AutomationStatsResult is a flow's delivery statistics: the totals over all its
// messages plus the same numbers per email step. Steps are ordered by first send.
type AutomationStatsResult struct {
	Totals MessageHistoryStatusSum `json:"totals"`
	Steps  []AutomationStepStats   `json:"steps"`
}

// AutomationMessageSummary is one live flow's message totals: the Totals
// AutomationStatsResult reports for it, counted the same way, without the per-step
// breakdown. A live flow with no message in scope is present with zero totals.
type AutomationMessageSummary struct {
	AutomationID string                  `json:"automation_id"`
	Stats        MessageHistoryStatusSum `json:"stats"`
}

// MessageHistoryRepository defines methods for message history persistence
type MessageHistoryRepository interface {
	// Create adds a new message history record
	Create(ctx context.Context, workspaceID string, secretKey string, message *MessageHistory) error

	// Upsert creates or updates a message history record (for retry handling)
	// On conflict, updates failed_at, status_info, and updated_at fields. A write that is a send
	// (no failure on it) over a row that records a failed attempt also moves sent_at to the
	// write's own: a message sent again is dated at the send that went out.
	Upsert(ctx context.Context, workspaceID string, secretKey string, message *MessageHistory) error

	// BeginResend records, just before the provider is called, that a message that has been
	// tried before is being sent again: sent_at is at, a failure the row recorded is cleared
	// with its text, and the row takes the sender of this attempt, options (the channel options a
	// send of it writes: the From address, its name, the reply-to), in place of the attempt
	// before's, which may have been another integration's. A message with no row (a first send)
	// matches nothing, and the answer says whether a row was there. It waits for the row's lock
	// like any update, so the context's deadline is what tells the caller the row cannot be
	// written now. Nil options leave the row's as they are.
	BeginResend(ctx context.Context, workspaceID string, messageID string, at time.Time, options *ChannelOptions) (bool, error)

	// GetByExternalID retrieves a message history by external ID for idempotency checks
	GetByExternalID(ctx context.Context, workspaceID string, secretKey string, externalID string) (*MessageHistory, error)

	// GetBySMTPMessageID looks up a send by its recipient-visible RFC Message-ID
	// (for matching an inbound reply's In-Reply-To). Returns (nil, nil) when there
	// is no match. Only id, contact_email and automation_id are populated.
	GetBySMTPMessageID(ctx context.Context, workspaceID string, smtpMessageID string) (*MessageHistory, error)

	// ListMessages retrieves message history with cursor-based pagination and filtering
	ListMessages(ctx context.Context, workspaceID string, secretKey string, params MessageListParams) ([]*MessageHistory, string, error)

	// SetStatusesIfNotSet updates multiple message statuses in a batch if they haven't been set before.
	// An unsubscribe is not recorded on a message whose address an erasure redacted.
	SetStatusesIfNotSet(ctx context.Context, workspaceID string, updates []MessageEventUpdate) error

	// SetClicked sets the clicked_at timestamp and ensures opened_at is also set.
	// When clickedURL is non-empty, the per-URL click counters in clicked_links are updated too.
	SetClicked(ctx context.Context, workspaceID, id string, timestamp time.Time, clickedURL string) error

	// SetOpened sets the opened_at timestamp if not already set
	SetOpened(ctx context.Context, workspaceID, id string, timestamp time.Time) error

	// GetBroadcastStats retrieves statistics for a broadcast
	// (message history only; the queue is not this repository's concern)
	GetBroadcastStats(ctx context.Context, workspaceID, broadcastID string) (*MessageHistoryStatusSum, error)

	// GetBroadcastVariationStats retrieves statistics for a specific variation of a broadcast
	GetBroadcastVariationStats(ctx context.Context, workspaceID, broadcastID, templateID string) (*MessageHistoryStatusSum, error)

	// GetBroadcastLinkStats retrieves per-URL click statistics for a broadcast.
	// When templateID is non-empty, only clicks on messages sent with that template
	// (i.e. that A/B variation) are counted; empty templateID covers the whole broadcast.
	GetBroadcastLinkStats(ctx context.Context, workspaceID, broadcastID, templateID string) ([]LinkClickStats, error)

	// GetAutomationStats retrieves message statistics for an automation: totals over
	// all its messages plus a breakdown per email step (template). from/to, when set,
	// restrict the rows to messages created in that range (created_at >= from and < to).
	GetAutomationStats(ctx context.Context, workspaceID, automationID string, from, to *time.Time) (*AutomationStatsResult, error)

	// GetLiveAutomationsSummary retrieves the message totals of every live (and not
	// deleted) automation of the workspace in one query, one entry per automation, ordered
	// by automation id. Each entry's totals equal GetAutomationStats(...).Totals over the
	// same rows; a live automation with no message in range reads as zeros. from/to, when
	// set, restrict the rows to messages created in that range (created_at >= from and < to).
	GetLiveAutomationsSummary(ctx context.Context, workspaceID string, from, to *time.Time) ([]AutomationMessageSummary, error)

	// GetAutomationLinkStats retrieves per-URL click statistics for an automation.
	// When templateID is non-empty, only clicks on messages sent with that template
	// (i.e. that email step) are counted; empty templateID covers the whole flow.
	// from/to restrict the rows to messages created in that range (created_at >= from and < to).
	GetAutomationLinkStats(ctx context.Context, workspaceID, automationID, templateID string, from, to *time.Time) ([]LinkClickStats, error)

	// WasSentForList reports whether message messageID was sent to email for listID: by
	// the list stored on the message, or, for an older automation message stored without
	// one, by the automation's current list
	WasSentForList(ctx context.Context, workspaceID, messageID, email, listID string) (bool, error)

	// GetRecipientAndList returns who message id was sent to and the list it was sent for,
	// read as WasSentForList reads it, so the automation's current list for an older
	// automation message stored without one (nil for a transactional email). Only id,
	// contact_email and list_id are populated. Returns (nil, nil) when there is no such
	// message.
	GetRecipientAndList(ctx context.Context, workspaceID, id string) (*MessageHistory, error)

	// GetRecipients returns, for each of ids that names a message, the address it was sent
	// to. Ids that name no message are absent from the map, as are the messages whose
	// address an erasure redacted: they name no one.
	GetRecipients(ctx context.Context, workspaceID string, ids []string) (map[string]string, error)

	// GetSendTimes returns, for each of ids that names a message, when it was handed
	// to the provider and whether the attempt failed, and — for a message that was
	// handed over and then bounced — when and why (bounced_at, the status_info the
	// delivery events stored, and the sender address the send recorded in
	// channel_options). Only id, sent_at, failed_at, bounced_at, status_info,
	// channel_options.from_address and created_at are populated; the message data
	// stays unread, so no secret key is needed. Ids that name no message are absent
	// from the result.
	GetSendTimes(ctx context.Context, workspaceID string, ids []string) ([]*MessageHistory, error)

	// FindRecentMessagesSentToBatch resolves, for a whole batch of delivery
	// events at once, up to limit messages sent to each lookup's address inside
	// the window ending at its moment, newest first, in the lookups' order (an
	// empty slice for a lookup nothing matches). The address is compared as
	// stored — contacts are normalized to lowercase on write — with the
	// lookup's address lowercased, so the index on contact_email serves the
	// query. Only id, contact_email, sent_at and channel_options.from_address
	// are populated; the message data stays unread, so no secret key is needed.
	FindRecentMessagesSentToBatch(ctx context.Context, workspaceID string, lookups []MessageWindowLookup, window time.Duration, limit int) ([][]*MessageHistory, error)

	// DeleteForEmail deletes all message history records for a specific email
	DeleteForEmail(ctx context.Context, workspaceID, email string) error
}

// BroadcastDeliveryStats pairs what message history knows about a broadcast with
// what its queue is still holding. The two answer different questions and only
// together say whether a campaign is finished: history records the outcome of each
// attempt, while the queue is the only thing that knows whether anything is still
// on its way out, or has been given up on.
type BroadcastDeliveryStats struct {
	Stats *MessageHistoryStatusSum `json:"stats"`
	// Queue is nil when the counts could not be read. The stats still stand on
	// their own, so a queue that cannot be reached degrades the page rather than
	// emptying it.
	Queue *EmailQueueSourceCounts `json:"queue,omitempty"`
}

// MessageHistoryService defines methods for interacting with message history
type MessageHistoryService interface {
	// ListMessages retrieves messages for a workspace with cursor-based pagination and filters
	ListMessages(ctx context.Context, workspaceID string, params MessageListParams) (*MessageListResult, error)

	// GetBroadcastStats retrieves statistics for a broadcast, together with what its queue is still holding
	GetBroadcastStats(ctx context.Context, workspaceID, broadcastID string) (*BroadcastDeliveryStats, error)

	// GetBroadcastVariationStats retrieves statistics for a specific variation of a broadcast
	GetBroadcastVariationStats(ctx context.Context, workspaceID, broadcastID, templateID string) (*MessageHistoryStatusSum, error)

	// GetBroadcastLinkStats retrieves per-URL click statistics for a broadcast.
	// When templateID is non-empty, only clicks on messages sent with that template
	// (i.e. that A/B variation) are counted; empty templateID covers the whole broadcast.
	GetBroadcastLinkStats(ctx context.Context, workspaceID, broadcastID, templateID string) ([]LinkClickStats, error)

	// GetAutomationStats retrieves message statistics for an automation: totals over
	// all its messages plus a breakdown per email step (template). from/to, when set,
	// restrict the rows to messages created in that range (created_at >= from and < to).
	GetAutomationStats(ctx context.Context, workspaceID, automationID string, from, to *time.Time) (*AutomationStatsResult, error)

	// GetAutomationsSummary retrieves the message totals of every live automation of the
	// workspace (see MessageHistoryRepository.GetLiveAutomationsSummary), for a caller
	// that may read the workspace's message history. from/to, when set, restrict the rows
	// to messages created in that range (created_at >= from and < to).
	GetAutomationsSummary(ctx context.Context, workspaceID string, from, to *time.Time) ([]AutomationMessageSummary, error)

	// GetAutomationLinkStats retrieves per-URL click statistics for an automation.
	// When templateID is non-empty, only clicks on messages sent with that template
	// (i.e. that email step) are counted; empty templateID covers the whole flow.
	GetAutomationLinkStats(ctx context.Context, workspaceID, automationID, templateID string, from, to *time.Time) ([]LinkClickStats, error)
}

// MessageSkippedPrefix begins the status_info of a message a send-time check refused: we never
// asked the provider. Every other message with a failed_at is one the provider did not take.
// The console reads the same prefix (messages/sendOutcome.ts).
const MessageSkippedPrefix = "skipped:"

// MessageListParams contains parameters for listing messages with pagination and filtering
type MessageListParams struct {
	// Cursor-based pagination
	Cursor string `json:"cursor,omitempty"`
	Limit  int    `json:"limit,omitempty"`

	// Filters
	ID             string `json:"id,omitempty"`              // filter by message ID
	ExternalID     string `json:"external_id,omitempty"`     // filter by external ID
	ListID         string `json:"list_id,omitempty"`         // filter by list ID (array contains)
	Channel        string `json:"channel,omitempty"`         // email, sms, push, etc.
	ContactEmail   string `json:"contact_email,omitempty"`   // filter by contact
	BroadcastID    string `json:"broadcast_id,omitempty"`    // filter by broadcast
	AutomationID   string `json:"automation_id,omitempty"`   // filter by automation (flow)
	TemplateID     string `json:"template_id,omitempty"`     // filter by template
	IsSent         *bool  `json:"is_sent,omitempty"`         // filter messages that are sent
	IsDelivered    *bool  `json:"is_delivered,omitempty"`    // filter messages that are delivered
	IsFailed       *bool  `json:"is_failed,omitempty"`       // filter messages that are failed
	IsSkipped      *bool  `json:"is_skipped,omitempty"`      // filter messages we never tried to send (MessageSkippedPrefix)
	IsRefused      *bool  `json:"is_refused,omitempty"`      // filter messages that failed at the provider: failed and not skipped
	IsOpened       *bool  `json:"is_opened,omitempty"`       // filter messages that are opened
	IsClicked      *bool  `json:"is_clicked,omitempty"`      // filter messages that are clicked
	IsBounced      *bool  `json:"is_bounced,omitempty"`      // filter messages that are bounced
	IsComplained   *bool  `json:"is_complained,omitempty"`   // filter messages that are complained
	IsUnsubscribed *bool  `json:"is_unsubscribed,omitempty"` // filter messages that are unsubscribed
	// Time range filters
	SentAfter     *time.Time `json:"sent_after,omitempty"`
	SentBefore    *time.Time `json:"sent_before,omitempty"`
	UpdatedAfter  *time.Time `json:"updated_after,omitempty"`
	UpdatedBefore *time.Time `json:"updated_before,omitempty"`
}

// FromQuery creates MessageListParams from HTTP query parameters
func (p *MessageListParams) FromQuery(query url.Values) error {
	// Parse cursor and basic string filters
	p.Cursor = query.Get("cursor")
	if p.Cursor != "" {
		if _, _, err := DecodeTimeCursor(p.Cursor); err != nil {
			return err
		}
	}
	p.ID = query.Get("id")
	p.ExternalID = query.Get("external_id")
	p.ListID = query.Get("list_id")
	p.Channel = query.Get("channel")
	p.ContactEmail = query.Get("contact_email")
	p.BroadcastID = query.Get("broadcast_id")
	p.AutomationID = query.Get("automation_id")
	p.TemplateID = query.Get("template_id")

	// Parse limit
	if limitStr := query.Get("limit"); limitStr != "" {
		var limit int
		if err := json.Unmarshal([]byte(limitStr), &limit); err != nil {
			return fmt.Errorf("invalid limit value: %s", limitStr)
		}
		p.Limit = limit
	}

	// Parse isSent if provided
	if isSentStr := query.Get("is_sent"); isSentStr != "" {
		var isSent bool
		if err := json.Unmarshal([]byte(isSentStr), &isSent); err != nil {
			return fmt.Errorf("invalid is_sent value: %s", isSentStr)
		}
		p.IsSent = &isSent
	}

	// Parse isDelivered if provided
	if isDeliveredStr := query.Get("is_delivered"); isDeliveredStr != "" {
		var isDelivered bool
		if err := json.Unmarshal([]byte(isDeliveredStr), &isDelivered); err != nil {
			return fmt.Errorf("invalid is_delivered value: %s", isDeliveredStr)
		}
		p.IsDelivered = &isDelivered
	}
	// Parse isFailed if provided
	if isFailedStr := query.Get("is_failed"); isFailedStr != "" {
		var isFailed bool
		if err := json.Unmarshal([]byte(isFailedStr), &isFailed); err != nil {
			return fmt.Errorf("invalid is_failed value: %s", isFailedStr)
		}
		p.IsFailed = &isFailed
	}
	// Parse isSkipped if provided
	if isSkippedStr := query.Get("is_skipped"); isSkippedStr != "" {
		var isSkipped bool
		if err := json.Unmarshal([]byte(isSkippedStr), &isSkipped); err != nil {
			return fmt.Errorf("invalid is_skipped value: %s", isSkippedStr)
		}
		p.IsSkipped = &isSkipped
	}
	// Parse isRefused if provided
	if isRefusedStr := query.Get("is_refused"); isRefusedStr != "" {
		var isRefused bool
		if err := json.Unmarshal([]byte(isRefusedStr), &isRefused); err != nil {
			return fmt.Errorf("invalid is_refused value: %s", isRefusedStr)
		}
		p.IsRefused = &isRefused
	}
	// Parse isOpened if provided
	if isOpenedStr := query.Get("is_opened"); isOpenedStr != "" {
		var isOpened bool
		if err := json.Unmarshal([]byte(isOpenedStr), &isOpened); err != nil {
			return fmt.Errorf("invalid is_opened value: %s", isOpenedStr)
		}
		p.IsOpened = &isOpened
	}

	// Parse isClicked if provided
	if isClickedStr := query.Get("is_clicked"); isClickedStr != "" {
		var isClicked bool
		if err := json.Unmarshal([]byte(isClickedStr), &isClicked); err != nil {
			return fmt.Errorf("invalid is_clicked value: %s", isClickedStr)
		}
		p.IsClicked = &isClicked
	}

	// Parse isBounced if provided
	if isBouncedStr := query.Get("is_bounced"); isBouncedStr != "" {
		var isBounced bool
		if err := json.Unmarshal([]byte(isBouncedStr), &isBounced); err != nil {
			return fmt.Errorf("invalid is_bounced value: %s", isBouncedStr)
		}
		p.IsBounced = &isBounced
	}
	// Parse isComplained if provided
	if isComplainedStr := query.Get("is_complained"); isComplainedStr != "" {
		var isComplained bool
		if err := json.Unmarshal([]byte(isComplainedStr), &isComplained); err != nil {
			return fmt.Errorf("invalid is_complained value: %s", isComplainedStr)
		}
		p.IsComplained = &isComplained
	}
	// Parse isUnsubscribed if provided
	if isUnsubscribedStr := query.Get("is_unsubscribed"); isUnsubscribedStr != "" {
		var isUnsubscribed bool
		if err := json.Unmarshal([]byte(isUnsubscribedStr), &isUnsubscribed); err != nil {
			return fmt.Errorf("invalid is_unsubscribed value: %s", isUnsubscribedStr)
		}
		p.IsUnsubscribed = &isUnsubscribed
	}
	// Parse time filters if provided
	if err := parseTimeParam(query, "sent_after", &p.SentAfter); err != nil {
		return err
	}
	if err := parseTimeParam(query, "sent_before", &p.SentBefore); err != nil {
		return err
	}
	if err := parseTimeParam(query, "updated_after", &p.UpdatedAfter); err != nil {
		return err
	}
	if err := parseTimeParam(query, "updated_before", &p.UpdatedBefore); err != nil {
		return err
	}

	// Validate all parameters
	return p.Validate()
}

// Helper function to parse time parameters
func parseTimeParam(query url.Values, paramName string, target **time.Time) error {
	if paramStr := query.Get(paramName); paramStr != "" {
		parsedTime, err := time.Parse(time.RFC3339, paramStr)
		if err != nil {
			return fmt.Errorf("invalid %s time format, expected RFC3339: %v", paramName, err)
		}
		*target = &parsedTime
	}
	return nil
}

func (p *MessageListParams) Validate() error {
	// Validate limit
	if p.Limit < 0 {
		return fmt.Errorf("limit cannot be negative")
	}
	if p.Limit > 100 {
		p.Limit = 100 // Cap at maximum 100 items
	}
	if p.Limit == 0 {
		p.Limit = 20 // Default limit
	}

	// Validate channel
	if p.Channel != "" {
		// Use govalidator to check if channel is valid
		if !govalidator.IsIn(p.Channel, "email", "sms", "push") {
			return fmt.Errorf("invalid channel type: %s", p.Channel)
		}
	}

	// Validate contact email if provided
	if p.ContactEmail != "" && !govalidator.IsEmail(p.ContactEmail) {
		return fmt.Errorf("invalid contact email format")
	}

	// Note: BroadcastID and TemplateID are not validated as UUIDs
	// They can be any non-empty string format

	// Validate time ranges
	if p.SentAfter != nil && p.SentBefore != nil {
		if p.SentAfter.After(*p.SentBefore) {
			return fmt.Errorf("sent_after must be before sent_before")
		}
	}

	if p.UpdatedAfter != nil && p.UpdatedBefore != nil {
		if p.UpdatedAfter.After(*p.UpdatedBefore) {
			return fmt.Errorf("updated_after must be before updated_before")
		}
	}

	return nil
}

// MessageListResult contains the result of a ListMessages operation
type MessageListResult struct {
	Messages   []*MessageHistory `json:"messages"`
	NextCursor string            `json:"next_cursor,omitempty"`
	HasMore    bool              `json:"has_more"`
}
