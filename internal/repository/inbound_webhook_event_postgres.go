package repository

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/tracing"
	"github.com/lib/pq"
)

type inboundWebhookEventRepository struct {
	workspaceRepo domain.WorkspaceRepository
}

// NewInboundWebhookEventRepository creates a new PostgreSQL repository for inbound webhook events
func NewInboundWebhookEventRepository(workspaceRepo domain.WorkspaceRepository) domain.InboundWebhookEventRepository {
	return &inboundWebhookEventRepository{
		workspaceRepo: workspaceRepo,
	}
}

// StoreEvents stores multiple inbound webhook events in the database as a batch
func (r *inboundWebhookEventRepository) StoreEvents(ctx context.Context, workspaceID string, events []*domain.InboundWebhookEvent) error {
	// codecov:ignore:start
	ctx, span := tracing.StartServiceSpan(ctx, "InboundWebhookEventRepository", "StoreEvents")
	defer tracing.EndSpan(span, nil)
	tracing.AddAttribute(ctx, "workspaceID", workspaceID)
	tracing.AddAttribute(ctx, "eventCount", len(events))
	// codecov:ignore:end

	if len(events) == 0 {
		return nil
	}

	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		// codecov:ignore:start
		tracing.MarkSpanError(ctx, err)
		// codecov:ignore:end
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// Use multi-value INSERT for maximum batch efficiency
	// Batch size limit to avoid hitting Postgres parameter limits (max 65535 parameters)
	const batchSize = 1000 // Each event uses 13 parameters, so ~5000 events would hit the limit

	now := time.Now().UTC()

	// Process in batches
	for i := 0; i < len(events); i += batchSize {
		end := i + batchSize
		if end > len(events) {
			end = len(events)
		}

		batchSQL, args := buildEventInsert(events[i:end], now, "")

		_, err = workspaceDB.ExecContext(ctx, batchSQL, args...)

		if err != nil {
			// codecov:ignore:start
			tracing.MarkSpanError(ctx, err)
			// codecov:ignore:end
			return fmt.Errorf("failed to store inbound webhook events batch: %w", err)
		}
	}

	return nil
}

// buildEventInsert builds one multi-value INSERT for the batch with ON CONFLICT
// DO NOTHING, plus a trailing clause when the caller needs one (RETURNING id).
// Target-less ON CONFLICT so any unique violation is a no-op: the PK (id) AND
// the reply dedup index (integration_id, message_id) for replayed replies.
func buildEventInsert(events []*domain.InboundWebhookEvent, now time.Time, suffix string) (string, []interface{}) {
	baseSQL := `
		INSERT INTO inbound_webhook_events (
			id, type, source, integration_id, recipient_email,
			message_id, timestamp, raw_payload,
			bounce_type, bounce_category, bounce_diagnostic, complaint_feedback_type,
			created_at
		) VALUES `

	placeholders := make([]string, len(events))
	args := make([]interface{}, 0, len(events)*13)

	for j, event := range events {
		paramOffset := j * 13
		placeholders[j] = fmt.Sprintf("($%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d)",
			paramOffset+1, paramOffset+2, paramOffset+3, paramOffset+4, paramOffset+5,
			paramOffset+6, paramOffset+7, paramOffset+8, paramOffset+9, paramOffset+10,
			paramOffset+11, paramOffset+12, paramOffset+13)

		args = append(args,
			event.ID,
			event.Type,
			event.Source,
			event.IntegrationID,
			event.RecipientEmail,
			event.MessageID,
			event.Timestamp,
			event.RawPayload,
			event.BounceType,
			event.BounceCategory,
			event.BounceDiagnostic,
			event.ComplaintFeedbackType,
			now,
		)
	}

	return baseSQL + strings.Join(placeholders, ",") + " ON CONFLICT DO NOTHING" + suffix, args
}

// StoreEventsReturningInserted stores a batch like StoreEvents and reports which
// of the events' ids were newly inserted: a RETURNING row comes back only for a
// row that did not conflict, so a replayed ingest event (its id is derived from
// the provider's own event id) or a retried reply reports absent.
func (r *inboundWebhookEventRepository) StoreEventsReturningInserted(ctx context.Context, workspaceID string, events []*domain.InboundWebhookEvent) (map[string]bool, error) {
	if len(events) == 0 {
		return map[string]bool{}, nil
	}

	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	const batchSize = 1000
	now := time.Now().UTC()
	inserted := map[string]bool{}

	for i := 0; i < len(events); i += batchSize {
		end := i + batchSize
		if end > len(events) {
			end = len(events)
		}

		batchSQL, args := buildEventInsert(events[i:end], now, " RETURNING id")
		rows, err := workspaceDB.QueryContext(ctx, batchSQL, args...)
		if err != nil {
			return nil, fmt.Errorf("failed to store delivery events batch: %w", err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("failed to scan an inserted delivery event id: %w", err)
			}
			inserted[id] = true
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("failed to read inserted delivery event ids: %w", err)
		}
		_ = rows.Close()
	}

	return inserted, nil
}

// StoreEvent stores a single inbound webhook event in the database
func (r *inboundWebhookEventRepository) StoreEvent(ctx context.Context, workspaceID string, event *domain.InboundWebhookEvent) error {
	return r.StoreEvents(ctx, workspaceID, []*domain.InboundWebhookEvent{event})
}

// StoreReplyEvent inserts a single inbound reply event and reports whether it was newly
// stored. The reply dedup index (integration_id, message_id WHERE type IN reply/auto_reply)
// makes a provider retry of the same reply conflict; ON CONFLICT DO NOTHING ... RETURNING
// then yields no row, which we surface as inserted=false so callers don't re-fire side
// effects (e.g. exiting a journey twice).
func (r *inboundWebhookEventRepository) StoreReplyEvent(ctx context.Context, workspaceID string, event *domain.InboundWebhookEvent) (bool, error) {
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return false, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	const query = `
		INSERT INTO inbound_webhook_events (
			id, type, source, integration_id, recipient_email, message_id, timestamp, raw_payload, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT DO NOTHING
		RETURNING id`

	var id string
	err = workspaceDB.QueryRowContext(ctx, query,
		event.ID, event.Type, event.Source, event.IntegrationID, event.RecipientEmail,
		event.MessageID, event.Timestamp, event.RawPayload, time.Now().UTC(),
	).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil // deduplicated — an event with this Message-ID already exists
	}
	if err != nil {
		return false, fmt.Errorf("failed to store reply event: %w", err)
	}
	return true, nil
}

// ListEvents retrieves all inbound webhook events for a workspace
func (r *inboundWebhookEventRepository) ListEvents(ctx context.Context, workspaceID string, params domain.InboundWebhookEventListParams) (*domain.InboundWebhookEventListResult, error) {
	// codecov:ignore:start
	ctx, span := tracing.StartServiceSpan(ctx, "InboundWebhookEventRepository", "ListEvents")
	defer tracing.EndSpan(span, nil)
	tracing.AddAttribute(ctx, "workspaceID", workspaceID)
	// codecov:ignore:end

	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		// codecov:ignore:start
		tracing.MarkSpanError(ctx, err)
		// codecov:ignore:end
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// Use squirrel to build the query with placeholders
	psql := sq.StatementBuilder.PlaceholderFormat(sq.Dollar)
	queryBuilder := psql.Select(
		"id", "type", "source", "integration_id", "recipient_email",
		"message_id", "timestamp", "raw_payload",
		"bounce_type", "bounce_category", "bounce_diagnostic", "complaint_feedback_type",
		"created_at",
	).From("inbound_webhook_events")

	// Apply filters using squirrel
	if params.EventType != "" {
		queryBuilder = queryBuilder.Where(sq.Eq{"type": params.EventType})
	}

	if params.RecipientEmail != "" {
		queryBuilder = queryBuilder.Where(sq.Eq{"recipient_email": params.RecipientEmail})
	}

	if params.MessageID != "" {
		queryBuilder = queryBuilder.Where(sq.Eq{"message_id": params.MessageID})
	}

	// Time range filters
	if params.TimestampAfter != nil {
		queryBuilder = queryBuilder.Where(sq.GtOrEq{"timestamp": params.TimestampAfter})
	}

	if params.TimestampBefore != nil {
		queryBuilder = queryBuilder.Where(sq.LtOrEq{"timestamp": params.TimestampBefore})
	}

	// Handle cursor-based pagination
	if params.Cursor != "" {
		// Decode the base64 cursor
		decodedCursor, err := base64.StdEncoding.DecodeString(params.Cursor)
		if err != nil {
			// codecov:ignore:start
			tracing.MarkSpanError(ctx, err)
			// codecov:ignore:end
			return nil, fmt.Errorf("invalid cursor encoding: %w", err)
		}

		// Parse the compound cursor (timestamp~id)
		cursorStr := string(decodedCursor)
		cursorParts := strings.Split(cursorStr, "~")
		if len(cursorParts) != 2 {
			// codecov:ignore:start
			tracing.MarkSpanError(ctx, fmt.Errorf("invalid cursor format"))
			// codecov:ignore:end
			return nil, fmt.Errorf("invalid cursor format: expected timestamp~id")
		}

		cursorTime, err := time.Parse(time.RFC3339Nano, cursorParts[0])
		if err != nil {
			// codecov:ignore:start
			tracing.MarkSpanError(ctx, err)
			// codecov:ignore:end
			return nil, fmt.Errorf("invalid cursor timestamp format: %w", err)
		}

		cursorID := cursorParts[1]

		// Query for events before the cursor (newer events first)
		// Either timestamp is less than cursor time
		// OR timestamp equals cursor time AND id is less than cursor id
		queryBuilder = queryBuilder.Where(
			sq.Or{
				sq.Lt{"timestamp": cursorTime},
				sq.And{
					sq.Eq{"timestamp": cursorTime},
					sq.Lt{"id": cursorID},
				},
			},
		)
	}

	// Default ordering - most recent first
	queryBuilder = queryBuilder.OrderBy("timestamp DESC", "id DESC")

	// Add limit (fetch one extra to determine if there are more results)
	limit := params.Limit
	if limit <= 0 {
		limit = 20 // Default limit
	}
	queryBuilder = queryBuilder.Limit(uint64(limit + 1))

	// Execute the query
	query, args, err := queryBuilder.ToSql()
	if err != nil {
		// codecov:ignore:start
		tracing.MarkSpanError(ctx, err)
		// codecov:ignore:end
		return nil, fmt.Errorf("failed to build query: %w", err)
	}

	rows, err := workspaceDB.QueryContext(ctx, query, args...)
	if err != nil {
		// codecov:ignore:start
		tracing.MarkSpanError(ctx, err)
		// codecov:ignore:end
		return nil, fmt.Errorf("failed to query inbound webhook events: %w", err)
	}
	defer func() { _ = rows.Close() }()

	events := []*domain.InboundWebhookEvent{}
	for rows.Next() {
		event := &domain.InboundWebhookEvent{}
		var messageID, bounceType, bounceCategory, bounceDiagnostic, complaintFeedbackType sql.NullString

		err := rows.Scan(
			&event.ID,
			&event.Type,
			&event.Source,
			&event.IntegrationID,
			&event.RecipientEmail,
			&messageID,
			&event.Timestamp,
			&event.RawPayload,
			&bounceType,
			&bounceCategory,
			&bounceDiagnostic,
			&complaintFeedbackType,
			&event.CreatedAt,
		)

		if err != nil {
			// codecov:ignore:start
			tracing.MarkSpanError(ctx, err)
			// codecov:ignore:end
			return nil, fmt.Errorf("failed to scan inbound webhook event row: %w", err)
		}

		if messageID.Valid {
			event.MessageID = &messageID.String
		}

		if bounceType.Valid {
			event.BounceType = bounceType.String
		}

		if bounceCategory.Valid {
			event.BounceCategory = bounceCategory.String
		}

		if bounceDiagnostic.Valid {
			event.BounceDiagnostic = bounceDiagnostic.String
		}

		if complaintFeedbackType.Valid {
			event.ComplaintFeedbackType = complaintFeedbackType.String
		}

		events = append(events, event)
	}

	if err = rows.Err(); err != nil {
		// codecov:ignore:start
		tracing.MarkSpanError(ctx, err)
		// codecov:ignore:end
		return nil, fmt.Errorf("error iterating webhook event rows: %w", err)
	}

	// Determine if we have more results and generate cursor
	var nextCursor string
	hasMore := false

	// Check if we got an extra result, which indicates there are more results
	if len(events) > limit {
		hasMore = true
		events = events[:limit] // Remove the extra item
	}

	// Generate the next cursor based on the last item if we have results
	if len(events) > 0 && hasMore {
		lastEvent := events[len(events)-1]
		// Use RFC3339Nano to preserve sub-second precision and avoid skipping events
		// recorded within the same second
		cursorStr := fmt.Sprintf("%s~%s", lastEvent.Timestamp.Format(time.RFC3339Nano), lastEvent.ID)
		nextCursor = base64.StdEncoding.EncodeToString([]byte(cursorStr))
	}

	return &domain.InboundWebhookEventListResult{
		Events:     events,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

// GetEventsByIDs returns the stored events named by ids that exist. An ingest
// derives every event's id deterministically from its provider_event_id, so an
// id that is already there means the provider replayed the event — and the
// stored row's payload says whether its effects were applied.
func (r *inboundWebhookEventRepository) GetEventsByIDs(ctx context.Context, workspaceID string, ids []string) (map[string]*domain.InboundWebhookEvent, error) {
	existing := map[string]*domain.InboundWebhookEvent{}
	if len(ids) == 0 {
		return existing, nil
	}

	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	rows, err := workspaceDB.QueryContext(ctx,
		`SELECT id, type, source, integration_id, recipient_email, message_id, timestamp,
			raw_payload, bounce_type, bounce_category, bounce_diagnostic, complaint_feedback_type
		FROM inbound_webhook_events WHERE id = ANY($1)`,
		pq.Array(ids))
	if err != nil {
		return nil, fmt.Errorf("failed to look up existing webhook events: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		event := &domain.InboundWebhookEvent{}
		var messageID, bounceType, bounceCategory, bounceDiagnostic, complaintFeedbackType sql.NullString
		if err := rows.Scan(
			&event.ID, &event.Type, &event.Source, &event.IntegrationID, &event.RecipientEmail,
			&messageID, &event.Timestamp, &event.RawPayload,
			&bounceType, &bounceCategory, &bounceDiagnostic, &complaintFeedbackType,
		); err != nil {
			return nil, fmt.Errorf("failed to scan an existing webhook event: %w", err)
		}
		if messageID.Valid {
			event.MessageID = &messageID.String
		}
		if bounceType.Valid {
			event.BounceType = bounceType.String
		}
		if bounceCategory.Valid {
			event.BounceCategory = bounceCategory.String
		}
		if bounceDiagnostic.Valid {
			event.BounceDiagnostic = bounceDiagnostic.String
		}
		if complaintFeedbackType.Valid {
			event.ComplaintFeedbackType = complaintFeedbackType.String
		}
		existing[event.ID] = event
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read existing webhook events: %w", err)
	}
	return existing, nil
}

// MarkDeliveryEventEffectsApplied sets the effects_applied marker inside the
// stored payload of the named events. The marker lives in the payload rather
// than a column because no migration may ship with the ingest: a replay reads
// it back through GetEventsByIDs and knows the effects landed.
func (r *inboundWebhookEventRepository) MarkDeliveryEventEffectsApplied(ctx context.Context, workspaceID string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}

	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// The payload of an ingested event is the compact JSON the ingest itself
	// wrote, so the cast cannot fail on the ids this is called with.
	query := `UPDATE inbound_webhook_events
		SET raw_payload = jsonb_set(raw_payload::jsonb, '{effects_applied}', 'true'::jsonb, true)::text
		WHERE id = ANY($1)`

	if _, err := workspaceDB.ExecContext(ctx, query, pq.Array(ids)); err != nil {
		return fmt.Errorf("failed to mark delivery events applied: %w", err)
	}
	return nil
}

// countConsecutiveSoftBouncesSQL reads the bounce events that could count toward the
// soft-bounce threshold for each recipient email since that email's last successful
// delivery.
//
// We do not filter on bounce_type or bounce_category because the per-provider strings
// vary (`Transient` for SES, `Failed` for Mailgun, `Bounce` for SparkPost/SMTP,
// `bounce`/`blocked`/`dropped` for SendGrid, etc.) and every hand-kept SQL list of them
// has drifted from the classifier (the SES-only ignore list missed Postmark's
// MessageContent/RuleBlocked). The whole judgement lives in the one classifier the
// ingest ruled by, in Go: how permanent the bounce is (ClassifyBounce, on the provider
// kind the event's source maps to) and whether its stored reason suppresses
// (BounceCountsTowardSuppression). Only a SoftCount verdict that suppresses counts; a
// hard verdict and a sender-side or content rejection never do, whatever their number,
// and a non-suppressing bounce breaks no streak: the "consecutive" of the count stays
// "since the last successful delivery", the only reset a player's address knows.
//
// The query returns one row per DISTINCT stored reason — recipient, bounce_type,
// bounce_category, bounce_diagnostic, source and integration_id, with the number of events
// that carry it — so the classifier runs once per distinct reason and the count multiplies,
// not once per event. The integration_id rides along because the source alone cannot say
// which provider kind a row is judged as: the delivery-events sync stores its rows under
// the sync provider's name, and ses is also the built-in SES webhook's source.
//
// A bounce counts only when it names an email sent to that address. The service
// stores no other event, so this only leaves out what was stored before it checked
// that. Its addresses are the ones stored on the emails, so the match is exact.
//
// $2 is the workspace's soft_bounce_rule.window_days: a positive value leaves out
// bounces older than that many days, zero counts every bounce since the last delivery.
const countConsecutiveSoftBouncesSQL = `
WITH last_delivery AS (
  SELECT contact_email AS email, MAX(delivered_at) AS ts
    FROM message_history
   WHERE contact_email = ANY($1)
     AND delivered_at IS NOT NULL
   GROUP BY contact_email
)
SELECT e.recipient_email, coalesce(e.bounce_type, ''), coalesce(e.bounce_category, ''),
       coalesce(e.bounce_diagnostic, ''), coalesce(e.source, ''), coalesce(e.integration_id, ''), COUNT(*)::int
  FROM inbound_webhook_events e
  JOIN message_history mh ON mh.id = e.message_id AND mh.contact_email = e.recipient_email
  LEFT JOIN last_delivery d ON d.email = e.recipient_email
 WHERE e.recipient_email = ANY($1)
   AND e.type = 'bounce'
   AND e.timestamp > COALESCE(d.ts, 'epoch'::timestamptz)
   AND ($2::int <= 0 OR e.timestamp > now() - make_interval(days => $2::int))
 GROUP BY e.recipient_email, e.bounce_type, e.bounce_category, e.bounce_diagnostic, e.source, e.integration_id`

// CountConsecutiveSoftBounces returns, per email, the number of countable soft bounces
// that suppress the address — classified at count time through the same construction the
// ingest classified with (BounceInput, the provider kind the event's source and
// integration_id resolve to): only a SoftCount verdict whose stored reason suppresses
// counts, never a hard verdict and never a sender-side or content rejection — recorded
// since that email's last successful delivery, and within the last windowDays days when
// that is positive.
func (r *inboundWebhookEventRepository) CountConsecutiveSoftBounces(ctx context.Context, workspaceID string, emails []string, windowDays int) (map[string]int, error) {
	// codecov:ignore:start
	ctx, span := tracing.StartServiceSpan(ctx, "InboundWebhookEventRepository", "CountConsecutiveSoftBounces")
	defer tracing.EndSpan(span, nil)
	tracing.AddAttribute(ctx, "workspaceID", workspaceID)
	tracing.AddAttribute(ctx, "emailCount", len(emails))
	// codecov:ignore:end

	result := map[string]int{}
	if len(emails) == 0 {
		return result, nil
	}

	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		// codecov:ignore:start
		tracing.MarkSpanError(ctx, err)
		// codecov:ignore:end
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	rows, err := workspaceDB.QueryContext(ctx, countConsecutiveSoftBouncesSQL, pq.Array(emails), windowDays)
	if err != nil {
		// codecov:ignore:start
		tracing.MarkSpanError(ctx, err)
		// codecov:ignore:end
		return nil, fmt.Errorf("failed to count consecutive soft bounces: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var email, bounceType, bounceCategory, bounceDiagnostic, source, integrationID string
		var occurrences int
		if err := rows.Scan(&email, &bounceType, &bounceCategory, &bounceDiagnostic, &source, &integrationID, &occurrences); err != nil {
			// codecov:ignore:start
			tracing.MarkSpanError(ctx, err)
			// codecov:ignore:end
			return nil, fmt.Errorf("failed to scan soft-bounce count row: %w", err)
		}
		// One classification per distinct stored reason, the same one construction the
		// ingest classified with: the provider kind comes from the event's own source and
		// integration_id, exactly the kind its ingest judged it as.
		event := &domain.InboundWebhookEvent{
			Source:           domain.WebhookSource(source),
			IntegrationID:    integrationID,
			BounceType:       bounceType,
			BounceCategory:   bounceCategory,
			BounceDiagnostic: bounceDiagnostic,
		}
		verdict := domain.ClassifyBounceEvent(event.BounceInput(event.BounceProviderKind()))
		if verdict.Classification == domain.BounceClassificationSoftCount && verdict.Behaviour.Suppress {
			result[email] += occurrences
		}
	}

	if err := rows.Err(); err != nil {
		// codecov:ignore:start
		tracing.MarkSpanError(ctx, err)
		// codecov:ignore:end
		return nil, fmt.Errorf("error iterating soft-bounce count rows: %w", err)
	}

	return result, nil
}

// DeleteForEmail redacts the email address in all inbound webhook events for a specific email
func (r *inboundWebhookEventRepository) DeleteForEmail(ctx context.Context, workspaceID, email string) error {
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// Redact the email address by replacing it with a generic redacted identifier.
	//
	// raw_payload is cleared with it. It holds the verbatim provider body the
	// address was parsed out of — and, for replies, the from/to pair as top-level
	// JSON keys — and inboundWebhookEvents.list returns it. Redacting
	// recipient_email alone left the address in the same row.
	//
	// '{}' rather than '': the column is TEXT, but the console renders the tab
	// with JSON.parse(raw_payload), and an empty string throws — so a redacted
	// row would crash the inbound events tab for everyone.
	redactedEmail := redactedContactEmail
	query := `UPDATE inbound_webhook_events SET recipient_email = $1, raw_payload = '{}' WHERE recipient_email = $2`

	result, err := workspaceDB.ExecContext(ctx, query, redactedEmail, email)
	if err != nil {
		return fmt.Errorf("failed to redact email in inbound webhook events: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get affected rows: %w", err)
	}

	// Note: We don't return an error if no rows were affected since the contact might not have any webhook events
	_ = rows

	return nil
}
