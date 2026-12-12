package domain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/asaskevich/govalidator"
)

// Permanent (client/config) errors for inbound reply processing. The HTTP handler maps
// these to 4xx so the provider stops retrying, instead of 5xx (which triggers retries).
var (
	ErrInboundIntegrationNotFound = errors.New("inbound: integration not found")
	ErrInboundProviderUnsupported = errors.New("inbound: provider does not support inbound replies")
	// ErrInboundControlMessage signals that a ReplyParser handled a provider control
	// message (e.g. an SNS subscription confirmation) rather than a real reply. The caller
	// acknowledges with 200 and ingests nothing.
	ErrInboundControlMessage = errors.New("inbound: provider control message (no reply)")
)

//go:generate mockgen -destination mocks/mock_inbound_webhook_event_repository.go -package mocks github.com/Notifuse/notifuse/internal/domain InboundWebhookEventRepository
//go:generate mockgen -destination mocks/mock_inbound_webhook_event_service.go -package mocks github.com/Notifuse/notifuse/internal/domain InboundWebhookEventServiceInterface

// EmailEventType defines the type of email webhook event
type EmailEventType string

const (
	// EmailEventDelivered indicates a successful email delivery
	EmailEventDelivered EmailEventType = "delivered"

	// EmailEventBounce indicates a bounced email
	EmailEventBounce EmailEventType = "bounce"

	// EmailEventComplaint indicates a complaint was filed for the email
	EmailEventComplaint EmailEventType = "complaint"

	// EmailEventDeferred indicates the receiving server put the email off; the provider tries
	// again. It is kept for the sender warm-up and has no effect of its own (no timeline
	// entry either: the table's trigger leaves it out).
	EmailEventDeferred EmailEventType = "deferred"

	// EmailEventUnsubscribe indicates the recipient unsubscribed through the provider,
	// as Mailjet's "unsub" event reports. It is recorded as the email's own unsubscribe
	// link records an opt-out.
	EmailEventUnsubscribe EmailEventType = "unsubscribe"

	// EmailEventReply indicates the contact replied to an email we sent. Unlike the
	// other (outbound-tracking) event types, a reply is an inbound message: the
	// contact is the SENDER. It is surfaced on the contact timeline as kind
	// "email.replied" so automations can stop a sequence on reply.
	EmailEventReply EmailEventType = "reply"

	// EmailEventAutoReply indicates an inbound auto-responder / out-of-office reply.
	// Recorded for visibility (timeline kind "email.auto_reply") but never exits a
	// journey.
	EmailEventAutoReply EmailEventType = "auto_reply"

	// EmailEventAuthEmail indicates a Supabase auth email webhook
	EmailEventAuthEmail EmailEventType = "auth_email"

	// EmailEventBeforeUserCreated indicates a Supabase before user created webhook
	EmailEventBeforeUserCreated EmailEventType = "before_user_created"
)

// WebhookSource defines the source of the webhook event
type WebhookSource string

const (
	// WebhookSourceSES indicates webhook from Amazon SES
	WebhookSourceSES WebhookSource = "ses"

	// WebhookSourcePostmark indicates webhook from Postmark
	WebhookSourcePostmark WebhookSource = "postmark"

	// WebhookSourceMailgun indicates webhook from Mailgun
	WebhookSourceMailgun WebhookSource = "mailgun"

	// WebhookSourceSparkPost indicates webhook from SparkPost
	WebhookSourceSparkPost WebhookSource = "sparkpost"

	// WebhookSourceMailjet indicates webhook from Mailjet
	WebhookSourceMailjet WebhookSource = "mailjet"

	// WebhookSourceSMTP indicates webhook from SMTP
	WebhookSourceSMTP WebhookSource = "smtp"

	// WebhookSourceSupabase indicates webhook from Supabase
	WebhookSourceSupabase WebhookSource = "supabase"

	// WebhookSourceSendGrid indicates webhook from SendGrid
	WebhookSourceSendGrid WebhookSource = "sendgrid"
)

// WebhookIntegrationDeliveryEvents is the integration_id the delivery-events sync ingest
// stores every ingested event under (IngestDeliveryEvents): a not-integration no provider
// integration carries, so it marks a row as the sync's whatever provider the row's source
// names — and that source is the sync provider's own name, which for ses doubles as a
// built-in webhook source.
const WebhookIntegrationDeliveryEvents = "delivery-events"

// InboundWebhookEvent represents an event received from an email provider or integration webhook
type InboundWebhookEvent struct {
	ID             string         `json:"id"`
	Type           EmailEventType `json:"type"`
	Source         WebhookSource  `json:"source"`
	IntegrationID  string         `json:"integration_id"`
	RecipientEmail string         `json:"recipient_email"`
	MessageID      *string        `json:"message_id,omitempty"`
	Timestamp      time.Time      `json:"timestamp"`
	RawPayload     string         `json:"raw_payload"`

	// Bounce specific fields
	BounceType       string `json:"bounce_type,omitempty"`
	BounceCategory   string `json:"bounce_category,omitempty"`
	BounceDiagnostic string `json:"bounce_diagnostic,omitempty"`

	// Complaint specific fields
	ComplaintFeedbackType string `json:"complaint_feedback_type,omitempty"`

	CreatedAt time.Time `json:"created_at"` // Creation timestamp in the database
}

// NewInboundWebhookEvent creates a new inbound webhook event
func NewInboundWebhookEvent(
	id string,
	eventType EmailEventType,
	source WebhookSource,
	integrationID string,
	recipientEmail string,
	messageID *string,
	timestamp time.Time,
	rawPayload string,
) *InboundWebhookEvent {
	return &InboundWebhookEvent{
		ID:             id,
		Type:           eventType,
		Source:         source,
		IntegrationID:  integrationID,
		RecipientEmail: recipientEmail,
		MessageID:      messageID,
		Timestamp:      timestamp,
		RawPayload:     rawPayload,
	}
}

// ErrInboundWebhookEventNotFound is returned when an inbound webhook event is not found
type ErrInboundWebhookEventNotFound struct {
	ID string
}

// Error returns the error message
func (e *ErrInboundWebhookEventNotFound) Error() string {
	return fmt.Sprintf("inbound webhook event with ID %s not found", e.ID)
}

// GetEventByIDRequest defines the parameters for retrieving a webhook event by ID
type GetEventByIDRequest struct {
	ID string `json:"id"`
}

// GetEventsByMessageIDRequest defines the parameters for retrieving webhook events by message ID
type GetEventsByMessageIDRequest struct {
	MessageID string `json:"message_id"`
	Limit     int    `json:"limit,omitempty"`
	Offset    int    `json:"offset,omitempty"`
}
type InboundWebhookEventListParams struct {
	// Cursor-based pagination
	Cursor string `json:"cursor,omitempty"`
	Limit  int    `json:"limit,omitempty"`

	// Workspace identification
	WorkspaceID string `json:"workspace_id"`

	// Filters
	EventType      EmailEventType `json:"event_type,omitempty"`
	RecipientEmail string         `json:"recipient_email,omitempty"`
	MessageID      string         `json:"message_id,omitempty"`

	// Time range filters
	TimestampAfter  *time.Time `json:"timestamp_after,omitempty"`
	TimestampBefore *time.Time `json:"timestamp_before,omitempty"`
}

// FromQuery creates InboundWebhookEventListParams from HTTP query parameters
func (p *InboundWebhookEventListParams) FromQuery(query url.Values) error {
	// Parse cursor and basic string filters
	p.Cursor = query.Get("cursor")
	if p.Cursor != "" {
		if _, _, err := DecodeTimeCursor(p.Cursor); err != nil {
			return err
		}
	}
	p.WorkspaceID = query.Get("workspace_id")
	p.EventType = EmailEventType(query.Get("event_type"))
	p.RecipientEmail = query.Get("recipient_email")
	p.MessageID = query.Get("message_id")

	// Parse limit
	if limitStr := query.Get("limit"); limitStr != "" {
		var limit int
		if err := json.Unmarshal([]byte(limitStr), &limit); err != nil {
			return fmt.Errorf("invalid limit value: %s", limitStr)
		}
		p.Limit = limit
	}

	// Parse time filters if provided
	if err := parseTimeParam(query, "timestamp_after", &p.TimestampAfter); err != nil {
		return err
	}
	if err := parseTimeParam(query, "timestamp_before", &p.TimestampBefore); err != nil {
		return err
	}

	// Validate all parameters
	return p.Validate()
}

func (p *InboundWebhookEventListParams) Validate() error {
	// Validate workspace ID
	if p.WorkspaceID == "" {
		return fmt.Errorf("workspace_id is required")
	}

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

	// Validate event type
	if p.EventType != "" {
		validEventTypes := []string{
			string(EmailEventDelivered),
			string(EmailEventBounce),
			string(EmailEventComplaint),
			string(EmailEventDeferred),
			string(EmailEventUnsubscribe),
			string(EmailEventReply),
			string(EmailEventAutoReply),
		}
		if !govalidator.IsIn(string(p.EventType), validEventTypes...) {
			return fmt.Errorf("invalid event type: %s", p.EventType)
		}
	}

	// Validate contact email if provided
	if p.RecipientEmail != "" && !govalidator.IsEmail(p.RecipientEmail) {
		return fmt.Errorf("invalid contact email format")
	}

	// Validate time ranges
	if p.TimestampAfter != nil && p.TimestampBefore != nil {
		if p.TimestampAfter.After(*p.TimestampBefore) {
			return fmt.Errorf("timestamp_after must be before timestamp_before")
		}
	}

	return nil
}

// InboundWebhookEventListResult contains the result of a ListInboundWebhookEvents operation
type InboundWebhookEventListResult struct {
	Events     []*InboundWebhookEvent `json:"events"`
	NextCursor string                 `json:"next_cursor,omitempty"`
	HasMore    bool                   `json:"has_more"`
}

// InboundWebhookEventServiceInterface defines the interface for inbound webhook event service
type InboundWebhookEventServiceInterface interface {
	// ProcessWebhook processes a webhook event from an email provider
	ProcessWebhook(ctx context.Context, workspaceID, integrationID string, rawPayload []byte) error

	// ProcessInboundReply ingests an inbound reply forwarded by a provider's inbound
	// parsing feature: it verifies the provider signature, parses + classifies the
	// message, matches it to a contact/journey, records the event, and exits the
	// contact's exit_on_reply journeys on a genuine reply.
	ProcessInboundReply(ctx context.Context, workspaceID, integrationID string, req *InboundRequest) error

	// ListEvents retrieves all inbound webhook events for a workspace
	ListEvents(ctx context.Context, workspaceID string, params InboundWebhookEventListParams) (*InboundWebhookEventListResult, error)

	// IngestDeliveryEvents applies a batch of provider delivery events reported
	// by the external sync job (see DeliveryEventIngest): each event is matched
	// to a sent message, stored in inbound_webhook_events idempotently on its
	// provider_event_id, and takes the same effects a built-in provider webhook
	// of that event type takes. Unmatched events are counted, never guessed.
	// The caller needs lists write and contacts write: the effects are writes
	// to contacts and their list subscriptions.
	IngestDeliveryEvents(ctx context.Context, workspaceID string, events []DeliveryEventIngest) (*DeliveryEventCounts, error)
}

// InboundWebhookEventRepository is the interface for inbound webhook event operations
type InboundWebhookEventRepository interface {
	// StoreEvents stores an inbound webhook event in the database
	StoreEvents(ctx context.Context, workspaceID string, events []*InboundWebhookEvent) error

	// StoreReplyEvent inserts a single inbound reply event, deduplicating on the reply's
	// Message-ID. Returns inserted=false when an event with the same Message-ID already
	// exists (a provider retry), so the caller can avoid re-firing side effects.
	StoreReplyEvent(ctx context.Context, workspaceID string, event *InboundWebhookEvent) (inserted bool, err error)

	// ListEvents retrieves all inbound webhook events for a workspace
	ListEvents(ctx context.Context, workspaceID string, params InboundWebhookEventListParams) (*InboundWebhookEventListResult, error)

	// DeleteForEmail redacts a contact out of every inbound webhook event.
	//
	// It does NOT delete the rows, despite the name: the events are provider
	// facts about deliverability, not contact data, so the address and the raw
	// payload are cleared and the rows stay.
	DeleteForEmail(ctx context.Context, workspaceID, email string) error

	// StoreEventsReturningInserted stores events like StoreEvents and reports
	// which of their ids were newly inserted. An event that conflicts — a
	// replayed ingest event on the primary key, a retried reply on the dedup
	// index — returns no row and is reported absent, so exactly one of two
	// concurrent callers of a batch learns it won and applies the effects.
	StoreEventsReturningInserted(ctx context.Context, workspaceID string, events []*InboundWebhookEvent) (map[string]bool, error)

	// GetEventsByIDs returns the stored events named by ids that exist, so an
	// ingest can tell a replayed provider event from a new one and read back
	// whether the replayed one's effects were applied.
	GetEventsByIDs(ctx context.Context, workspaceID string, ids []string) (map[string]*InboundWebhookEvent, error)

	// MarkDeliveryEventEffectsApplied sets the effects_applied marker in the
	// stored payload of the named ingested delivery events, so a replay knows
	// their effects landed and must not apply them again.
	MarkDeliveryEventEffectsApplied(ctx context.Context, workspaceID string, ids []string) error

	// CountConsecutiveSoftBounces returns, for each given recipient email, the
	// number of countable soft-bounce events recorded since that email's last
	// successful delivery (or all-time if it has never been delivered to).
	// Only bounces of emails sent to that address count: an event's message ID
	// must name a message_history row whose contact_email is the address.
	// A bounce counts only when it is classified the way its ingest classified it
	// (InboundWebhookEvent.BounceInput, the provider kind mapped from the event's
	// source) and that classification is SoftCount AND its stored reason's class
	// suppresses: a hard verdict never counts (it is the hard path's business), and
	// a sender-side or content rejection — which is not about the mailbox — never
	// counts, whatever its number, and breaks no streak: the count's
	// "consecutive" stays "since the last successful delivery".
	// windowDays, when positive, also leaves out bounces older than that many days (the
	// workspace's soft_bounce_rule.window_days); zero counts every bounce since the last
	// delivery, as before the rule had a window.
	// The returned map only contains entries with a positive count.
	CountConsecutiveSoftBounces(ctx context.Context, workspaceID string, emails []string, windowDays int) (map[string]int, error)
}
