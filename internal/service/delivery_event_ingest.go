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

// deliveryEventClockSkew is how far a send may lie AFTER the event that reports it and
// still match. A provider stamps its event on its own clock, and a message's sent_at is
// stamped on ours at the provider handoff, so the two disagree by a little: live on
// 10 Dec 2026, UniOne's delivered/bounced times came 0.07-0.67 s before the sent_at of
// the message they belonged to, and those events went unmatched. Two minutes covers
// any honest clock difference. It is safe because a wrong match needs a second send
// from the same sender to the same address inside those two minutes, and every
// integration is capped far below that (one send a minute per integration, a few per
// destination per 15 minutes); the window's ORDER BY sent_at DESC still prefers the
// newest send at or before the widened bound.
const deliveryEventClockSkew = 2 * time.Minute

// deliveryEventCandidates caps how many messages of one address's window from the
// event's sender are read: the query filters by sender before it caps. More than
// this from one sender to one address inside three days is a loop, not a mailbox.
const deliveryEventCandidates = 50

// deliveryEventReasonBytes caps the reason an ingested event stores. The reason is
// free text from a provider, and it ends up in the message's status_info
// (varchar 255) and the event's payload and diagnostic, so one long reason must
// not be able to fail the batch that carries it.
const deliveryEventReasonBytes = 255

// cleanDeliveryEventReason makes a provider's reason storable. A NUL byte is
// dropped, since PostgreSQL stores it in neither text nor jsonb (the payload's
// effects marker is written through a jsonb cast, so even a NUL escaped as
// \u0000 in the payload would fail it for good). The text is then cut at a
// character boundary within deliveryEventReasonBytes: a cut character is not
// UTF-8, which PostgreSQL refuses in text.
func cleanDeliveryEventReason(reason string) string {
	reason = strings.ToValidUTF8(strings.ReplaceAll(reason, "\x00", ""), "\ufffd")
	return domain.TruncateUTF8(reason, deliveryEventReasonBytes)
}

type pendingEvent struct {
	reported domain.DeliveryEventIngest
	id       string
}

// IngestDeliveryEvents matches, stores and applies a batch of provider delivery events
// reported by the sync job. See the interface doc for the contract.
func (s *InboundWebhookEventService) IngestDeliveryEvents(ctx context.Context, workspaceID string, events []domain.DeliveryEventIngest) (*domain.DeliveryEventCounts, error) {
	ctx, span := tracing.StartServiceSpan(ctx, "InboundWebhookEventService", "IngestDeliveryEvents")
	defer tracing.EndSpan(span, nil)
	tracing.AddAttribute(ctx, "workspaceID", workspaceID)
	tracing.AddAttribute(ctx, "eventCount", len(events))

	// A bounce or a complaint marks the contact bounced or complained on its lists,
	// so the caller needs the permissions that write needs elsewhere: lists write
	// and contacts write, as for contactLists.updateStatus. Webhook-events write
	// is no gate: no endpoint checks it, so every saved permission set carries
	// it, read-only API keys included. A nil membership denies: skipping the
	// check on nil would be a silent bypass rather than a nil-pointer guard.
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		tracing.MarkSpanError(ctx, err)
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}
	if userWorkspace == nil || !userWorkspace.HasPermission(domain.PermissionResourceLists, domain.PermissionTypeWrite) {
		permErr := domain.NewPermissionError(
			domain.PermissionResourceLists,
			domain.PermissionTypeWrite,
			"Insufficient permissions: write access to lists required",
		)
		tracing.MarkSpanError(ctx, permErr)
		return nil, permErr
	}
	if !userWorkspace.HasPermission(domain.PermissionResourceContacts, domain.PermissionTypeWrite) {
		permErr := domain.NewPermissionError(
			domain.PermissionResourceContacts,
			domain.PermissionTypeWrite,
			"Insufficient permissions: write access to contacts required",
		)
		tracing.MarkSpanError(ctx, permErr)
		return nil, permErr
	}

	counts := &domain.DeliveryEventCounts{}

	// An event's id is derived from its provider_event_id, so a replayed event
	// carries the id of the row that already stores it — in this batch or in the
	// table, whichever is seen first.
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
		// An event that names its message never reads its sender, so a sender
		// that is not an address is dropped rather than stored unchecked.
		reported = reported.WithoutUnusableSentFrom()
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
	toStore, unmatched, err := s.matchDeliveryEvents(ctx, workspaceID, fresh)
	if err != nil {
		tracing.MarkSpanError(ctx, err)
		return nil, err
	}
	counts.Unmatched += unmatched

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
		if err := s.applyStoredEvents(ctx, workspaceID, applied, domain.EmailProviderKindSMTP, nil); err != nil {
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

// matchDeliveryEvents finds the message each fresh event reports on. An event
// that names a message id is matched by that id alone, exactly: the address,
// when it names one, must be the address the message was sent to. An event
// without an id must name its sender, and matches only a message that sender
// verifiably sent (see pickDeliveryEventCandidate); an event that names
// neither id nor sender is never guessed at. Both lookups run once for the
// whole batch, not once per event.
func (s *InboundWebhookEventService) matchDeliveryEvents(ctx context.Context, workspaceID string, fresh []pendingEvent) ([]*domain.InboundWebhookEvent, int, error) {
	var byID, byAddress []pendingEvent
	for _, p := range fresh {
		if p.reported.MessageID != "" {
			byID = append(byID, p)
		} else {
			byAddress = append(byAddress, p)
		}
	}

	var recipients map[string]string
	if len(byID) > 0 {
		ids := make([]string, 0, len(byID))
		for _, p := range byID {
			ids = append(ids, p.reported.MessageID)
		}
		var err error
		recipients, err = s.messageHistoryRepo.GetRecipients(ctx, workspaceID, dedupeStrings(ids))
		if err != nil {
			return nil, 0, fmt.Errorf("failed to look up the messages delivery events name: %w", err)
		}
	}

	// Only events that name a sender reach the window query; the others are
	// unmatched without one.
	lookups := make([]domain.MessageWindowLookup, 0, len(byAddress))
	lookupIndexes := make([]int, 0, len(byAddress))
	for i, p := range byAddress {
		if p.reported.SentFrom == "" {
			continue
		}
		// The sender goes down to the query: its cap of candidates per address
		// must count this sender's messages only, not every sender's.
		lookups = append(lookups, domain.MessageWindowLookup{
			Email: p.reported.ContactEmail, NotAfter: p.reported.EventTime.Add(deliveryEventClockSkew), SentFrom: p.reported.SentFrom,
		})
		lookupIndexes = append(lookupIndexes, i)
	}
	candidates := make([][]*domain.MessageHistory, len(byAddress))
	if len(lookups) > 0 {
		found, err := s.messageHistoryRepo.FindRecentMessagesSentToBatch(ctx, workspaceID, lookups, deliveryEventWindow, deliveryEventCandidates)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to find the messages sent to a batch of delivery events' addresses: %w", err)
		}
		for i, byAddressIndex := range lookupIndexes {
			if i < len(found) {
				candidates[byAddressIndex] = found[i]
			}
		}
	}

	toStore := make([]*domain.InboundWebhookEvent, 0, len(fresh))
	unmatched := 0
	for _, p := range byID {
		recipient, ok := recipients[p.reported.MessageID]
		if !ok {
			unmatched++
			continue
		}
		if p.reported.ContactEmail != "" && !sameAddress(recipient, p.reported.ContactEmail) {
			unmatched++
			continue
		}
		toStore = append(toStore, deliveryEventToStored(p.reported, p.id,
			&domain.MessageHistory{ID: p.reported.MessageID, ContactEmail: recipient}))
	}
	for i, p := range byAddress {
		if p.reported.SentFrom == "" {
			// No id and no sender: nothing to match but the address alone,
			// which several sends may share — never guess.
			unmatched++
			continue
		}
		matched := pickDeliveryEventCandidate(candidates[i], p.reported.SentFrom)
		if matched == nil {
			unmatched++
			continue
		}
		toStore = append(toStore, deliveryEventToStored(p.reported, p.id, matched))
	}
	return toStore, unmatched, nil
}

// pickDeliveryEventCandidate chooses the message an event without an id belongs
// to: the most recent candidate whose sender address matches the event's
// sender. The send address is kept in channel_options.from_address and compared
// case-insensitively. A candidate stored before that field existed cannot be
// told apart by sender and is no candidate: better an unmatched event the sync
// job replays with a message id than a guess. (The normal path is that id:
// X-Metadata names the message, and the sync job sends it whenever the provider
// echoes the header.)
func pickDeliveryEventCandidate(candidates []*domain.MessageHistory, sentFrom string) *domain.MessageHistory {
	if strings.TrimSpace(sentFrom) == "" {
		return nil
	}
	for _, candidate := range candidates {
		if candidate.ChannelOptions != nil && sameAddress(candidate.ChannelOptions.FromAddress, sentFrom) {
			return candidate
		}
	}
	return nil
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
	reason := cleanDeliveryEventReason(reported.Reason)

	switch reported.Type {
	case domain.DeliveryEventBounceHard:
		eventType = domain.EmailEventBounce
		bounceType = "hardbounce"
		bounceCategory = reported.Provider
		bounceDiagnostic = reason
	case domain.DeliveryEventBounceSoft:
		eventType = domain.EmailEventBounce
		bounceType = "softbounce"
		bounceCategory = reported.Provider
		bounceDiagnostic = reason
	case domain.DeliveryEventComplaint:
		eventType = domain.EmailEventComplaint
		complaintFeedbackType = domain.TruncateUTF8(reason, 100)
	case domain.DeliveryEventDeferred:
		eventType = domain.EmailEventDeferred
		bounceCategory = reported.Provider
		bounceDiagnostic = reason
	}

	payload, _ := json.Marshal(map[string]interface{}{
		"type":              string(reported.Type),
		"provider":          reported.Provider,
		"provider_event_id": reported.ProviderEventID,
		"event_time":        reported.EventTime,
		"message_id":        reported.MessageID,
		"contact_email":     reported.ContactEmail,
		"sent_from":         reported.SentFrom,
		"reason":            reason,
		"matched_message":   matched.ID,
		// Set true by MarkDeliveryEventEffectsApplied once the effects have
		// landed; a replay of an event whose marker is unset applies them.
		"effects_applied": false,
	})

	event := domain.NewInboundWebhookEvent(
		id,
		eventType,
		domain.WebhookSource(reported.Provider),
		// The not-integration every ingested row carries: it marks the row as the
		// sync's whatever provider it names — the source is that provider's own
		// name, and ses doubles as a built-in webhook source (WebhookIntegration-
		// DeliveryEvents is what keeps the count from judging those rows as SES).
		domain.WebhookIntegrationDeliveryEvents,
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
