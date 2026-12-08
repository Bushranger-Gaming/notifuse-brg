package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/tracing"
	"github.com/google/uuid"
)

// The ingest side of delivery events: see internal/domain/delivery_events.go for what
// they are. Everything an ingested event does to a message, a contact's list status or
// the broadcast stats is done by applyStoredEvents, the same code a built-in provider
// webhook runs; this file only turns a reported event into the stored shape and finds
// the message it belongs to.

// deliveryEventWindow is how far before an event a send may have happened for the two
// to be matched by recipient address.
const deliveryEventWindow = 72 * time.Hour

// deliveryEventCandidates caps how many messages of one address's window are read.
// More than this to one address inside three days is a loop, not a mailbox.
const deliveryEventCandidates = 50

// deliveryEventIntegrationID names the not-integration the ingested events arrive
// through, stored in inbound_webhook_events.integration_id.
const deliveryEventIntegrationID = "delivery-events"

// IngestDeliveryEvents matches, stores and applies a batch of provider delivery events
// reported by the sync job. See the interface doc for the contract.
func (s *InboundWebhookEventService) IngestDeliveryEvents(ctx context.Context, workspaceID string, events []domain.DeliveryEventIngest) (*domain.DeliveryEventCounts, error) {
	ctx, span := tracing.StartServiceSpan(ctx, "InboundWebhookEventService", "IngestDeliveryEvents")
	defer tracing.EndSpan(span, nil)
	tracing.AddAttribute(ctx, "workspaceID", workspaceID)
	tracing.AddAttribute(ctx, "eventCount", len(events))

	// The events carry recipient addresses and provider diagnostics, and writing
	// them changes contact statuses, so the caller must be able to write webhook
	// events. A nil membership denies: skipping the check on nil would be a silent
	// bypass rather than a nil-pointer guard.
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		tracing.MarkSpanError(ctx, err)
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}
	if userWorkspace == nil || !userWorkspace.HasPermission(domain.PermissionResourceWebhookEvents, domain.PermissionTypeWrite) {
		permErr := domain.NewPermissionError(
			domain.PermissionResourceWebhookEvents,
			domain.PermissionTypeWrite,
			"Insufficient permissions: write access to webhook events required",
		)
		tracing.MarkSpanError(ctx, permErr)
		return nil, permErr
	}

	counts := &domain.DeliveryEventCounts{}

	// An event's id is derived from its provider_event_id, so a replayed event
	// carries the id of the row that already stores it — in this batch or in the
	// table, whichever is seen first.
	type pendingEvent struct {
		reported domain.DeliveryEventIngest
		id       string
	}
	seen := map[string]bool{}
	var pending []pendingEvent
	for i := range events {
		reported := events[i]
		// One spelling of the provider before anything reads it: the
		// idempotency key is derived from it, so "UniOne " and "unione" must
		// name the same event, not a second one.
		reported.Provider = domain.NormalizeDeliveryEventProvider(reported.Provider)
		if reason := reported.InvalidReason(); reason != "" {
			counts.Invalid++
			s.logger.WithField("workspace_id", workspaceID).
				WithField("provider", reported.Provider).
				WithField("provider_event_id", reported.ProviderEventID).
				WithField("reason", reason).
				Warn("Ignored an invalid delivery event")
			continue
		}
		id := deliveryEventID(reported.Provider, reported.ProviderEventID)
		if seen[id] {
			counts.Duplicate++
			continue
		}
		seen[id] = true
		pending = append(pending, pendingEvent{reported: reported, id: id})
	}

	ids := make([]string, 0, len(pending))
	for _, p := range pending {
		ids = append(ids, p.id)
	}
	stored, err := s.repo.GetEventsByIDs(ctx, workspaceID, ids)
	if err != nil {
		tracing.MarkSpanError(ctx, err)
		return nil, fmt.Errorf("failed to look up stored delivery events: %w", err)
	}

	var fresh []pendingEvent
	// unapplied holds replayed events whose effects never landed: a request that
	// failed between the insert and the effects leaves its rows stored but
	// unmarked, and the replay of such an event is the retry that applies them.
	// Re-applying is safe anyway — every effect is idempotent — which is also
	// why rows stored before the marker existed can be re-applied once.
	var unapplied []*domain.InboundWebhookEvent
	for _, p := range pending {
		if existing, ok := stored[p.id]; ok {
			counts.Duplicate++
			if !deliveryEventEffectsApplied(existing.RawPayload) {
				unapplied = append(unapplied, existing)
			}
			continue
		}
		fresh = append(fresh, p)
	}

	// Match every fresh event to the message it reports on. A miss is counted,
	// never guessed at. The match itself is not a success yet: an event that
	// loses the insert race below is a duplicate, not a match.
	toStore := make([]*domain.InboundWebhookEvent, 0, len(fresh))
	for _, p := range fresh {
		matched, err := s.matchDeliveryEvent(ctx, workspaceID, p.reported)
		if err != nil {
			tracing.MarkSpanError(ctx, err)
			return nil, err
		}
		if matched == nil {
			counts.Unmatched++
			continue
		}
		toStore = append(toStore, deliveryEventToStored(p.reported, p.id, matched))
	}

	// Store and apply in one step per event: the insert reports which rows this
	// request actually inserted, and only those take the effects — so two
	// concurrent requests carrying the same event cannot both apply them. The
	// effects path writes through its own repositories and cannot join the
	// insert's transaction, so the pairing is recorded in the stored payload
	// instead: a request that dies between the insert and the effects leaves the
	// marker unset, and the retry applies them then.
	applied := unapplied
	if len(toStore) > 0 {
		inserted, err := s.repo.StoreEventsReturningInserted(ctx, workspaceID, toStore)
		if err != nil {
			tracing.MarkSpanError(ctx, err)
			return nil, fmt.Errorf("failed to store delivery events: %w", err)
		}
		for _, event := range toStore {
			if inserted[event.ID] {
				counts.Matched++
				applied = append(applied, event)
			} else {
				counts.Duplicate++
			}
		}
	}

	if len(applied) > 0 {
		// The bounce strings are hardbounce/softbounce, which the SMTP provider
		// kind classifies exactly as the ingest types mean them. Soft bounces are
		// recorded only: the sync job that reports them runs its own soft-bounce
		// rule, so the threshold the built-in providers' webhooks count must not
		// fire under it.
		if err := s.applyStoredEvents(ctx, workspaceID, applied, domain.EmailProviderKindSMTP, false); err != nil {
			tracing.MarkSpanError(ctx, err)
			return nil, err
		}
		appliedIDs := make([]string, 0, len(applied))
		for _, event := range applied {
			appliedIDs = append(appliedIDs, event.ID)
		}
		if err := s.repo.MarkDeliveryEventEffectsApplied(ctx, workspaceID, appliedIDs); err != nil {
			tracing.MarkSpanError(ctx, err)
			return nil, fmt.Errorf("failed to mark delivery events applied: %w", err)
		}
	}

	s.logger.WithField("workspace_id", workspaceID).
		WithField("matched", counts.Matched).
		WithField("unmatched", counts.Unmatched).
		WithField("duplicate", counts.Duplicate).
		WithField("invalid", counts.Invalid).
		Info("Ingested delivery events")

	return counts, nil
}

// deliveryEventEffectsApplied reads the effects_applied marker out of a stored
// event's payload. Absent (a row stored before the marker existed) reads as
// false: the effects are idempotent, so applying them once more is the safe
// reading of a row whose state is unknown.
func deliveryEventEffectsApplied(rawPayload string) bool {
	var payload struct {
		EffectsApplied *bool `json:"effects_applied"`
	}
	if err := json.Unmarshal([]byte(rawPayload), &payload); err != nil {
		return false
	}
	return payload.EffectsApplied != nil && *payload.EffectsApplied
}

// deliveryEventID derives the stored event's id from the provider's own event id, so
// the second copy of the same event — in one batch or a replayed one — conflicts on
// the primary key and changes nothing.
func deliveryEventID(provider, providerEventID string) string {
	return uuid.NewSHA1(uuid.NameSpaceURL,
		[]byte("notifuse/delivery-event/"+provider+"/"+providerEventID)).String()
}

// matchDeliveryEvent finds the message an event reports on. An event that names a
// message id is matched by that id alone, exactly: the address, when it names one,
// must be the address the message was sent to. An event without an id is matched by
// recipient address: the most recent message sent to it at or before the event inside
// the window, preferring the sender's domain when the event names one. Returns nil
// when nothing matches.
func (s *InboundWebhookEventService) matchDeliveryEvent(ctx context.Context, workspaceID string, reported domain.DeliveryEventIngest) (*domain.MessageHistory, error) {
	if reported.MessageID != "" {
		recipients, err := s.messageHistoryRepo.GetRecipients(ctx, workspaceID, []string{reported.MessageID})
		if err != nil {
			return nil, fmt.Errorf("failed to look up the message a delivery event names: %w", err)
		}
		recipient, ok := recipients[reported.MessageID]
		if !ok {
			return nil, nil
		}
		if reported.ContactEmail != "" && !sameAddress(recipient, reported.ContactEmail) {
			return nil, nil
		}
		return &domain.MessageHistory{ID: reported.MessageID, ContactEmail: recipient}, nil
	}

	candidates, err := s.messageHistoryRepo.FindRecentMessagesSentTo(ctx, workspaceID, reported.ContactEmail, reported.EventTime, deliveryEventWindow, deliveryEventCandidates)
	if err != nil {
		return nil, fmt.Errorf("failed to find the messages sent to a delivery event's address: %w", err)
	}
	return pickDeliveryEventCandidate(candidates, reported.SentFrom), nil
}

// pickDeliveryEventCandidate chooses the message an event without an id belongs to:
// the most recent one in the window, preferring one sent from the event's sender
// domain. The domain is read off smtp_message_id, which carries the domain of the
// address the send went out from; a message stored without one cannot be told apart
// by sender and keeps its place in the recency order.
func pickDeliveryEventCandidate(candidates []*domain.MessageHistory, sentFrom string) *domain.MessageHistory {
	if len(candidates) == 0 {
		return nil
	}
	if senderDomain := addressDomain(sentFrom); senderDomain != "" {
		for _, candidate := range candidates {
			if candidate.SMTPMessageID != nil && addressDomain(*candidate.SMTPMessageID) == senderDomain {
				return candidate
			}
		}
	}
	return candidates[0]
}

// addressDomain is the lowercased domain of an address, "" for none. An RFC
// Message-ID value is local@domain, so it reads the same way.
func addressDomain(address string) string {
	at := strings.LastIndex(address, "@")
	if at < 0 || at == len(address)-1 {
		return ""
	}
	return strings.ToLower(address[at+1:])
}

// deliveryEventToStored turns a matched reported event into the stored event shape,
// whose fields drive the shared effects: bounce_type hardbounce/softbounce (the SMTP
// classification of those strings is the ingest's own hard/soft), the provider in
// bounce_category so a hard bounce's status_info reads "hardbounce unione …", the
// reason as the diagnostic, and a compact one-line JSON payload.
func deliveryEventToStored(reported domain.DeliveryEventIngest, id string, matched *domain.MessageHistory) *domain.InboundWebhookEvent {
	eventType := domain.EmailEventDelivered
	var bounceType, bounceDiagnostic, complaintFeedbackType string
	messageID := matched.ID
	var bounceCategory string

	switch reported.Type {
	case domain.DeliveryEventBounceHard:
		eventType = domain.EmailEventBounce
		bounceType = "hardbounce"
		bounceCategory = reported.Provider
		bounceDiagnostic = reported.Reason
	case domain.DeliveryEventBounceSoft:
		eventType = domain.EmailEventBounce
		bounceType = "softbounce"
		bounceCategory = reported.Provider
		bounceDiagnostic = reported.Reason
	case domain.DeliveryEventComplaint:
		eventType = domain.EmailEventComplaint
		complaintFeedbackType = domain.TruncateUTF8(reported.Reason, 100)
	}

	payload, _ := json.Marshal(map[string]interface{}{
		"type":              string(reported.Type),
		"provider":          reported.Provider,
		"provider_event_id": reported.ProviderEventID,
		"event_time":        reported.EventTime,
		"message_id":        reported.MessageID,
		"contact_email":     reported.ContactEmail,
		"sent_from":         reported.SentFrom,
		"reason":            reported.Reason,
		"matched_message":   matched.ID,
		// Set true by MarkDeliveryEventEffectsApplied once the effects have
		// landed; a replay of an event whose marker is unset applies them.
		"effects_applied": false,
	})

	event := domain.NewInboundWebhookEvent(
		id,
		eventType,
		domain.WebhookSource(reported.Provider),
		deliveryEventIntegrationID,
		matched.ContactEmail,
		&messageID,
		reported.EventTime,
		string(payload),
	)
	event.BounceType = bounceType
	event.BounceCategory = bounceCategory
	event.BounceDiagnostic = bounceDiagnostic
	event.ComplaintFeedbackType = complaintFeedbackType
	return event
}
