package domain

import (
	"fmt"
	"strings"
	"time"

	"github.com/asaskevich/govalidator"
)

// Delivery events ingested over the authenticated API by the external sync job
// that downloads provider delivery feedback (UniOne, Postal, SES…) for emails
// sent over our own SMTP relay, which returns no feedback itself. They take the
// same path a built-in provider webhook takes: they are stored in
// inbound_webhook_events and applied to message_history and contact list
// statuses by the shared code in InboundWebhookEventService.

// DeliveryEventType is the type of an ingested delivery event. The provider's
// own vocabulary is reduced to what the pipeline acts on: a bounce is either
// hard (permanent) or soft (temporary); the classification arrives with the
// event instead of being derived from provider-specific strings. One reading of
// the reason happens on the way in: a soft bounce whose reason says the provider
// throttled the sender (IsThrottlingDeferral) is stored as a deferral, not a
// bounce, because it says nothing about the recipient.
type DeliveryEventType string

const (
	DeliveryEventDelivered  DeliveryEventType = "delivered"
	DeliveryEventBounceHard DeliveryEventType = "bounce_hard"
	DeliveryEventBounceSoft DeliveryEventType = "bounce_soft"
	DeliveryEventComplaint  DeliveryEventType = "complaint"
)

// MaxDeliveryEventsPerBatch is the most events one ingest request accepts.
const MaxDeliveryEventsPerBatch = 1000

// throttlingDeferralPhrases are what a provider says in a soft bounce's reason
// when it deferred the send for the sender's pace or reputation rather than
// refusing it for anything about the recipient or the message: Gmail's 421 rate
// deferrals, the "throttling" status of a relay, the rate limits of self-hosted
// upstreams. The phrases walk with the send-side reading of the same replies
// (smtpThrottlePhrases in pkg/emailerror), which this package cannot import
// because emailerror imports domain.
var throttlingDeferralPhrases = []string{
	"throttl",
	"rate limit",
	"ratelimit",
	"rate exceeded",
	"sending rate",
	"submission rate",
	"unusual rate",
	"too many messages",
	"too many emails",
	"too much mail",
	"receiving mail at a rate",
	"receiving mail too quickly",
}

// deferralRetryCodes are the temporary reply codes a bare "try again later"
// deferral arrives beside: Gmail's 421 and the greylisting and busy-mailbox 4xx
// codes. A 452 (mailbox full, over quota) is deliberately not among them — that
// one is about the recipient and stays a soft bounce.
var deferralRetryCodes = []string{"421", "450", "451"}

// IsThrottlingDeferral reports whether a reported soft bounce's reason says the
// provider deferred the send for the sender's pace or reputation — throttling —
// rather than refusing it for anything about the recipient or the message. Such
// an event is recorded, but it is not a bounce: it says nothing about the
// address, so it never counts toward the soft-bounce rate or threshold.
func IsThrottlingDeferral(reason string) bool {
	lower := strings.ToLower(reason)
	if lower == "" {
		return false
	}
	for _, phrase := range throttlingDeferralPhrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	// Gmail's plain 421 deferral often carries no rate word at all, only the
	// code and "try again later".
	if strings.Contains(lower, "try again later") {
		for _, code := range deferralRetryCodes {
			if strings.Contains(lower, code) {
				return true
			}
		}
	}
	return false
}

// deliveryEventProviders is the closed set a delivery event's provider may be:
// the relay's upstreams the sync job downloads events from, plus "smtp" for a
// plain relay report and "other" for whatever arrives next. The provider is
// part of the idempotency key, so a different spelling of the same provider
// must not become a second event.
var deliveryEventProviders = map[string]struct{}{
	"unione": {},
	"postal": {},
	"ses":    {},
	"smtp":   {},
	"other":  {},
}

// NormalizeDeliveryEventProvider spells a provider one way — trimmed and
// lowercased — so the idempotency key, the stored source and the payload all
// see the same string whatever case or padding the sync job sent.
func NormalizeDeliveryEventProvider(provider string) string {
	return strings.ToLower(strings.TrimSpace(provider))
}

// DeliveryEventIngest is one event as the sync job reports it.
type DeliveryEventIngest struct {
	// MessageID is Notifuse's own message id (the X-Message-ID / X-Metadata
	// value stamped on the send). Optional: an event without it is matched by
	// recipient and time instead.
	MessageID string `json:"message_id,omitempty"`
	// ContactEmail is the address the email went to. Required: an event that
	// names neither a message nor an address cannot be matched at all.
	ContactEmail string `json:"contact_email"`
	// SentFrom is the address the email was sent from, when the job knows it.
	// An event without a message_id matches only a message this exact
	// address sent; with a message_id it is not read.
	SentFrom string `json:"sent_from,omitempty"`
	// EventTime is when the provider recorded the event.
	EventTime time.Time         `json:"event_time"`
	Type      DeliveryEventType `json:"type"`
	// Reason is the provider's failure explanation, stored on the message and
	// the event.
	Reason string `json:"reason,omitempty"`
	// Provider names the source ("unione", "postal", "ses", ...).
	Provider string `json:"provider"`
	// ProviderEventID is the provider's own event id, the idempotency key:
	// replaying a batch stores nothing twice.
	ProviderEventID string `json:"provider_event_id"`
}

// IngestDeliveryEventsRequest is the body of POST /api/messages.ingestDeliveryEvents.
type IngestDeliveryEventsRequest struct {
	WorkspaceID string                `json:"workspace_id"`
	Events      []DeliveryEventIngest `json:"events"`
}

// Validate checks the request shape: the batch limit and each event on its own.
// Per-event problems are counted as invalid by the ingest itself rather than
// rejecting the batch, so one bad event in a thousand does not block the rest.
func (r *IngestDeliveryEventsRequest) Validate() error {
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace_id is required")
	}
	if len(r.Events) == 0 {
		return fmt.Errorf("events is required")
	}
	if len(r.Events) > MaxDeliveryEventsPerBatch {
		return fmt.Errorf("too many events: %d exceeds the batch limit of %d", len(r.Events), MaxDeliveryEventsPerBatch)
	}
	return nil
}

// InvalidReason returns the reason an event cannot be ingested, or "" when it can.
// An event is invalid when it names no message and no address, when the address
// is not an address, or when the type or provider is missing or unknown: the
// provider is validated in its normalized spelling against the closed set
// deliveryEventProviders. The sender must be an address only when the event has no
// message id: with one the message matches exactly and the sender is never read, so
// a malformed sender does not cost the event (WithoutUnusableSentFrom drops it).
func (e *DeliveryEventIngest) InvalidReason() string {
	if e.MessageID == "" && e.ContactEmail == "" {
		return "no message_id and no contact_email"
	}
	// PostgreSQL stores a NUL in neither text nor jsonb, and the identifiers go into
	// the stored payload: one carrying a NUL would fail every retry of its batch.
	if strings.ContainsRune(e.MessageID, 0) {
		return "message_id contains a NUL byte"
	}
	if strings.ContainsRune(e.ProviderEventID, 0) {
		return "provider_event_id contains a NUL byte"
	}
	if e.ContactEmail != "" && !govalidator.IsEmail(e.ContactEmail) {
		return "invalid contact_email"
	}
	if e.MessageID == "" && e.SentFrom != "" && !govalidator.IsEmail(e.SentFrom) {
		return "invalid sent_from"
	}
	switch e.Type {
	case DeliveryEventDelivered, DeliveryEventBounceHard, DeliveryEventBounceSoft, DeliveryEventComplaint:
	default:
		return "invalid type"
	}
	if _, ok := deliveryEventProviders[NormalizeDeliveryEventProvider(e.Provider)]; !ok {
		return "unknown provider: " + e.Provider
	}
	if e.ProviderEventID == "" {
		return "provider_event_id is required"
	}
	if e.EventTime.IsZero() {
		return "event_time is required"
	}
	return ""
}

// WithoutUnusableSentFrom returns the event with a sender that is not an address
// cleared. InvalidReason lets such a sender through on an event that names its
// message (the sender is never read on that path), so it is dropped before the
// event is stored rather than kept as text nothing validated.
func (e DeliveryEventIngest) WithoutUnusableSentFrom() DeliveryEventIngest {
	if e.SentFrom != "" && !govalidator.IsEmail(e.SentFrom) {
		e.SentFrom = ""
	}
	return e
}

// DeliveryEventCounts is the ingest response: what happened to each event.
// matched + unmatched + duplicate + invalid is the number of events received.
type DeliveryEventCounts struct {
	Matched   int `json:"matched"`
	Unmatched int `json:"unmatched"`
	Duplicate int `json:"duplicate"`
	Invalid   int `json:"invalid"`
}
