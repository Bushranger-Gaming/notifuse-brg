package repository

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/tracing"
	"github.com/lib/pq"
)

type deliverabilityRepository struct {
	workspaceRepo domain.WorkspaceRepository
}

// NewDeliverabilityRepository creates the PostgreSQL repository the Deliverability
// page reads from.
func NewDeliverabilityRepository(workspaceRepo domain.WorkspaceRepository) domain.DeliverabilityRepository {
	return &deliverabilityRepository{workspaceRepo: workspaceRepo}
}

// dayExpression buckets a message by the date it was sent on in the zone $3, which every
// outcome of that message is counted under: the page answers "what happened to
// the day's sending", not "what landed today".
const dayExpression = `to_char((sent_at AT TIME ZONE $3::text)::date, 'YYYY-MM-DD')`

// The last instant an event can be reported for a message sent before $2, the end of the range: the
// 72-hour window delivery events are matched in. Later events are not read.
const eventRangeEnd = `$2::timestamptz + interval '72 hours'`

func (r *deliverabilityRepository) connection(ctx context.Context, workspaceID string) (*sql.DB, error) {
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	return workspaceDB, nil
}

// DailyStats returns one row per day of the zone in the range that sent anything. Hard
// bounces and complaints are the message columns the webhook and ingest paths
// set; soft bounces live only in inbound_webhook_events, so they are counted
// from there — every bounce event naming a message that never hard-bounced.
//
// $1 and $2 are the first instant of the range and the first one after it, $3 the zone the days are
// read in. The range is covered by idx_message_history_sent_at_id. The soft-bounce
// join reads only events from the range start up to 72 hours past its end, as an
// event cannot precede the send it reports on and none is reported later than the
// window events are matched in; within that, a bounce reported after the range
// ended still counts on the day its message was sent.
func (r *deliverabilityRepository) DailyStats(ctx context.Context, workspaceID string, params domain.DeliverabilityStatsParams) ([]domain.DeliverabilityDay, error) {
	ctx, span := tracing.StartServiceSpan(ctx, "DeliverabilityRepository", "DailyStats")
	defer tracing.EndSpan(span, nil)

	workspaceDB, err := r.connection(ctx, workspaceID)
	if err != nil {
		tracing.MarkSpanError(ctx, err)
		return nil, err
	}

	query := `
		WITH days AS (
			SELECT ` + dayExpression + ` AS day,
				COUNT(*)::int AS sent,
				COUNT(delivered_at)::int AS delivered,
				COUNT(bounced_at)::int AS bounce_hard,
				COUNT(complained_at)::int AS complaint
			FROM message_history
			WHERE sent_at >= $1
				AND sent_at < $2
			GROUP BY 1
		), soft AS (
			SELECT ` + dayExpression + ` AS day, COUNT(*)::int AS bounce_soft
			FROM inbound_webhook_events e
			JOIN message_history mh ON mh.id = e.message_id
			WHERE e.type = 'bounce'
				AND e.timestamp >= $1
				AND e.timestamp < ` + eventRangeEnd + `
				AND mh.bounced_at IS NULL
				AND mh.sent_at >= $1
				AND mh.sent_at < $2
			GROUP BY 1
		)
		SELECT days.day, days.sent, days.delivered, days.bounce_hard,
			COALESCE(soft.bounce_soft, 0), days.complaint
		FROM days
		LEFT JOIN soft ON soft.day = days.day
		ORDER BY days.day`

	start, end := params.Bounds()
	rows, err := workspaceDB.QueryContext(ctx, query, start, end, params.Zone())
	if err != nil {
		tracing.MarkSpanError(ctx, err)
		return nil, fmt.Errorf("failed to query daily deliverability: %w", err)
	}
	defer func() { _ = rows.Close() }()

	days := []domain.DeliverabilityDay{}
	for rows.Next() {
		var day domain.DeliverabilityDay
		if err := rows.Scan(&day.Date, &day.Sent, &day.Delivered, &day.BounceHard, &day.BounceSoft, &day.Complaint); err != nil {
			tracing.MarkSpanError(ctx, err)
			return nil, fmt.Errorf("failed to scan a daily deliverability row: %w", err)
		}
		days = append(days, day)
	}
	if err := rows.Err(); err != nil {
		tracing.MarkSpanError(ctx, err)
		return nil, fmt.Errorf("failed to read daily deliverability rows: %w", err)
	}
	return days, nil
}

// TopBounceReasons returns the distinct bounce explanations of the events in the
// range, most frequent first. An event without a diagnostic counts as unknown
// rather than disappearing, so the numbers add up to the bounce events.
func (r *deliverabilityRepository) TopBounceReasons(ctx context.Context, workspaceID string, params domain.DeliverabilityStatsParams, limit int) ([]domain.BounceReasonCount, error) {
	ctx, span := tracing.StartServiceSpan(ctx, "DeliverabilityRepository", "TopBounceReasons")
	defer tracing.EndSpan(span, nil)

	workspaceDB, err := r.connection(ctx, workspaceID)
	if err != nil {
		tracing.MarkSpanError(ctx, err)
		return nil, err
	}

	query := `
		SELECT COALESCE(NULLIF(trim(e.bounce_diagnostic), ''), 'unknown') AS reason, COUNT(*)::int
		FROM inbound_webhook_events e
		WHERE e.type = 'bounce'
			AND e.timestamp >= $1
			AND e.timestamp < $2
		GROUP BY 1
		ORDER BY 2 DESC, 1
		LIMIT $3`

	start, end := params.Bounds()
	rows, err := workspaceDB.QueryContext(ctx, query, start, end, limit)
	if err != nil {
		tracing.MarkSpanError(ctx, err)
		return nil, fmt.Errorf("failed to query top bounce reasons: %w", err)
	}
	defer func() { _ = rows.Close() }()

	reasons := []domain.BounceReasonCount{}
	for rows.Next() {
		var reason domain.BounceReasonCount
		if err := rows.Scan(&reason.Reason, &reason.Count); err != nil {
			tracing.MarkSpanError(ctx, err)
			return nil, fmt.Errorf("failed to scan a top bounce reason row: %w", err)
		}
		reasons = append(reasons, reason)
	}
	if err := rows.Err(); err != nil {
		tracing.MarkSpanError(ctx, err)
		return nil, fmt.Errorf("failed to read top bounce reason rows: %w", err)
	}
	return reasons, nil
}

// suppressedStatuses is the tab a status filter selects.
func suppressedStatuses(status string) []string {
	if status == "unsubscribed" {
		return []string{"unsubscribed"}
	}
	return []string{"bounced", "complained"}
}

// suppressedReasonSQL reads the row's reason out of the message that took the
// contact out: the status_info the outcome of the row's own status recorded, a
// bounce's for a bounced row, a complaint's for a complained one. status_info is a
// single column that the later of a message's bounce and complaint overwrote, so a
// message whose other outcome came later is passed over rather than shown with the
// wrong one's text; the row then reads empty. For an unsubscribed row there
// usually is none, so the column reads empty.
const suppressedReasonSQL = `
	(SELECT mh.status_info FROM message_history mh
	 WHERE mh.contact_email = cl.email
	 AND mh.list_id = cl.list_id
	 AND (CASE cl.status
	      WHEN 'unsubscribed' THEN mh.unsubscribed_at IS NOT NULL
	      WHEN 'bounced' THEN mh.bounced_at IS NOT NULL
	           AND (mh.complained_at IS NULL OR mh.complained_at <= mh.bounced_at)
	      WHEN 'complained' THEN mh.complained_at IS NOT NULL
	           AND (mh.bounced_at IS NULL OR mh.bounced_at <= mh.complained_at)
	      ELSE FALSE END)
	 ORDER BY CASE cl.status
	          WHEN 'unsubscribed' THEN mh.unsubscribed_at
	          WHEN 'bounced' THEN mh.bounced_at
	          ELSE mh.complained_at END DESC
	 LIMIT 1)`

// statusBeforeBounceSQL is the one reading of "what the membership was before its bounce", for
// the three places that put a bounced row back: the lift of a block (restoreBouncedListsQuery), the
// grouped table that offers a re-enable (restoreStatusSQL) and the re-enable itself
// (ReenableBounced). email and list are SQL expressions for the address and the list id of the
// membership; the text is a scalar subquery, active or pending, or NULL when the row must not be put
// back. A copy of it anywhere else is a second reading that will drift.
//
// The newest timeline entry about the membership must be the list.bounced one, and the status it
// records as left must be active or pending. A newer entry of any other kind means the history moved
// on after the bounce; no entry, or none that says what the row left (it was created already bounced),
// means nothing says what it was.
//
// And no opt-out may be lost. Until the opt-out of a bounced row was recorded, an unsubscribe link, a
// provider's unsubscribe event or a reply that asked to stop could reach a bounced list and be kept
// nowhere but on the message (message_history.unsubscribed_at) or in the inbound events. So the row is
// not put back when a message of the address, on any list, was marked unsubscribed at or after the
// bounce's entry, or an inbound event of type unsubscribe for the address came at or after it. It
// stays bounced; an opt-out at exactly the bounce's time counts as after it (the order of the two is
// unknown, and the safe side is to keep the list closed).
//
// What holds, then: an opt-out known only from a message or an event keeps every list of the address
// bounced (it may be one of the lists that were lost, and nothing says which); an opt-out recorded on
// a list closes that list alone (its row is unsubscribed, not bounced, so nothing puts it back).
//
// Every comparison is in lower case on both sides. The contact's address is stored that way; a
// message's is not always (a send that took the address as it was typed). So message_history is read
// twice: by the address itself, through its index, and once per query, not per row, for the few
// opted-out messages whose address has capitals. For those the day is not compared: such a person
// stays bounced whenever the opt-out was, which is the safe side. The events are found by their type,
// which is rare, and compared lower-cased.
func statusBeforeBounceSQL(email, list string) string {
	return `(SELECT CASE WHEN t.kind = 'list.bounced' AND t.prior IN ('active', 'pending')
	      AND NOT EXISTS (SELECT 1 FROM message_history mh
	                      WHERE mh.contact_email = lower(` + email + `) AND mh.unsubscribed_at >= t.at)
	      AND lower(` + email + `) NOT IN (SELECT lower(mc.contact_email) FROM message_history mc
	                      WHERE mc.unsubscribed_at IS NOT NULL AND mc.contact_email <> lower(mc.contact_email))
	      AND NOT EXISTS (SELECT 1 FROM inbound_webhook_events ev
	                      WHERE ev.type = 'unsubscribe' AND lower(ev.recipient_email) = lower(` + email + `) AND ev.timestamp >= t.at)
	     THEN t.prior END
	 FROM (SELECT kind, created_at AS at, changes->'status'->>'old' AS prior
	       FROM contact_timeline
	       WHERE email = ` + email + ` AND entity_type = 'contact_list' AND entity_id = ` + list + `
	       ORDER BY created_at DESC, id DESC
	       LIMIT 1) t)`
}

// restoreStatusSQL is the status re-enabling a bounced row would restore, so the table never offers
// what the action would refuse: statusBeforeBounceSQL for a bounced row, NULL for any other.
var restoreStatusSQL = `
	(CASE WHEN cl.status = 'bounced' THEN ` + statusBeforeBounceSQL("cl.email", "cl.list_id") + ` END)`

// ListSuppressed pages the contact-list rows a delivery outcome suppressed, in
// (email, list) order, keyset-paginated so a contact added mid-scroll cannot
// shift the page. Only live memberships are listed: a row a removal deleted
// stays removed even while it keeps the status.
func (r *deliverabilityRepository) ListSuppressed(ctx context.Context, workspaceID string, params domain.SuppressedListParams) (*domain.SuppressedListResult, error) {
	ctx, span := tracing.StartServiceSpan(ctx, "DeliverabilityRepository", "ListSuppressed")
	defer tracing.EndSpan(span, nil)

	workspaceDB, err := r.connection(ctx, workspaceID)
	if err != nil {
		tracing.MarkSpanError(ctx, err)
		return nil, err
	}

	args := []interface{}{pq.Array(suppressedStatuses(params.Status))}
	query := `
		SELECT cl.email, cl.list_id, l.name, cl.status, cl.updated_at,
			` + suppressedReasonSQL + `
		FROM contact_lists cl
		LEFT JOIN lists l ON l.id = cl.list_id AND l.deleted_at IS NULL
		WHERE cl.status = ANY($1)
		AND cl.deleted_at IS NULL`

	if params.Search != "" {
		args = append(args, "%"+params.Search+"%")
		query += fmt.Sprintf(" AND cl.email ILIKE $%d", len(args))
	}

	if params.Cursor != "" {
		cursor, err := decodeSuppressedCursor(params.Cursor)
		if err != nil {
			return nil, err
		}
		args = append(args, cursor.email, cursor.listID)
		query += fmt.Sprintf(" AND (cl.email > $%d OR (cl.email = $%d AND cl.list_id > $%d))",
			len(args)-1, len(args)-1, len(args))
	}

	args = append(args, params.Limit+1)
	query += fmt.Sprintf(" ORDER BY cl.email, cl.list_id LIMIT $%d", len(args))

	rows, err := workspaceDB.QueryContext(ctx, query, args...)
	if err != nil {
		tracing.MarkSpanError(ctx, err)
		return nil, fmt.Errorf("failed to query suppressed contacts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	contacts := []*domain.SuppressedContact{}
	for rows.Next() {
		contact := &domain.SuppressedContact{}
		var listName sql.NullString
		var reason sql.NullString
		if err := rows.Scan(&contact.Email, &contact.ListID, &listName, &contact.Status, &contact.Date, &reason); err != nil {
			tracing.MarkSpanError(ctx, err)
			return nil, fmt.Errorf("failed to scan a suppressed contact row: %w", err)
		}
		if listName.Valid {
			contact.ListName = listName.String
		}
		if reason.Valid {
			contact.Reason = reason.String
		}
		contacts = append(contacts, contact)
	}
	if err := rows.Err(); err != nil {
		tracing.MarkSpanError(ctx, err)
		return nil, fmt.Errorf("failed to read suppressed contact rows: %w", err)
	}

	result := &domain.SuppressedListResult{Contacts: contacts}
	if len(contacts) > params.Limit {
		result.HasMore = true
		result.Contacts = contacts[:params.Limit]
		last := result.Contacts[len(result.Contacts)-1]
		result.NextCursor = encodeSuppressedCursor(last.Email, last.ListID)
	}
	return result, nil
}

// ListSuppressedByAddress pages the same rows as ListSuppressed one entry per
// address. The page is chosen by address (keyset on the address, Limit addresses),
// then every suppressed row of those addresses is read, so an address on eight
// lists is one entry on one page and is never split between two. An address
// shows the lists of the tab's statuses only: on the bounced-and-complained tab, an
// address's unsubscribed lists are not part of its entry.
func (r *deliverabilityRepository) ListSuppressedByAddress(ctx context.Context, workspaceID string, params domain.SuppressedListParams) (*domain.SuppressedAddressResult, error) {
	ctx, span := tracing.StartServiceSpan(ctx, "DeliverabilityRepository", "ListSuppressedByAddress")
	defer tracing.EndSpan(span, nil)

	workspaceDB, err := r.connection(ctx, workspaceID)
	if err != nil {
		tracing.MarkSpanError(ctx, err)
		return nil, err
	}

	args := []interface{}{pq.Array(suppressedStatuses(params.Status))}
	pageQuery := `
		SELECT cl.email
		FROM contact_lists cl
		WHERE cl.status = ANY($1)
		AND cl.deleted_at IS NULL`

	if params.Search != "" {
		args = append(args, "%"+params.Search+"%")
		pageQuery += fmt.Sprintf(" AND cl.email ILIKE $%d", len(args))
	}

	if params.Cursor != "" {
		cursor, err := decodeSuppressedGroupCursor(params.Cursor)
		if err != nil {
			return nil, err
		}
		args = append(args, cursor)
		pageQuery += fmt.Sprintf(" AND cl.email > $%d", len(args))
	}

	args = append(args, params.Limit+1)
	pageQuery += fmt.Sprintf(" GROUP BY cl.email ORDER BY cl.email LIMIT $%d", len(args))

	query := `
		WITH page AS (` + pageQuery + `)
		SELECT cl.email, cl.list_id, l.name, cl.status, cl.updated_at,
			` + suppressedReasonSQL + `,
			` + restoreStatusSQL + `
		FROM contact_lists cl
		JOIN page ON page.email = cl.email
		LEFT JOIN lists l ON l.id = cl.list_id AND l.deleted_at IS NULL
		WHERE cl.status = ANY($1)
		AND cl.deleted_at IS NULL
		ORDER BY cl.email, cl.list_id`

	rows, err := workspaceDB.QueryContext(ctx, query, args...)
	if err != nil {
		tracing.MarkSpanError(ctx, err)
		return nil, fmt.Errorf("failed to query suppressed addresses: %w", err)
	}
	defer func() { _ = rows.Close() }()

	addresses := []*domain.SuppressedAddress{}
	for rows.Next() {
		contact := &domain.SuppressedContact{}
		var listName sql.NullString
		var reason sql.NullString
		var restore sql.NullString
		if err := rows.Scan(&contact.Email, &contact.ListID, &listName, &contact.Status, &contact.Date, &reason, &restore); err != nil {
			tracing.MarkSpanError(ctx, err)
			return nil, fmt.Errorf("failed to scan a suppressed address row: %w", err)
		}
		if listName.Valid {
			contact.ListName = listName.String
		}
		if reason.Valid {
			contact.Reason = reason.String
		}
		if restore.Valid {
			contact.RestoreStatus = restore.String
		}
		// The rows arrive ordered by address, so an address is one run of rows.
		if n := len(addresses); n == 0 || addresses[n-1].Email != contact.Email {
			addresses = append(addresses, &domain.SuppressedAddress{Email: contact.Email, Lists: []*domain.SuppressedContact{}})
		}
		address := addresses[len(addresses)-1]
		address.Lists = append(address.Lists, contact)
	}
	if err := rows.Err(); err != nil {
		tracing.MarkSpanError(ctx, err)
		return nil, fmt.Errorf("failed to read suppressed address rows: %w", err)
	}

	for _, address := range addresses {
		summarizeSuppressedAddress(address)
	}

	result := &domain.SuppressedAddressResult{Addresses: addresses}
	if len(addresses) > params.Limit {
		result.HasMore = true
		result.Addresses = addresses[:params.Limit]
		result.NextCursor = encodeSuppressedGroupCursor(result.Addresses[len(result.Addresses)-1].Email)
	}
	return result, nil
}

// summarizeSuppressedAddress fills the entry's own fields from its lists: the
// status they share (or "mixed"), their count, the most recent date, and the most
// recent reason any of them recorded.
func summarizeSuppressedAddress(address *domain.SuppressedAddress) {
	address.ListCount = len(address.Lists)
	for i, list := range address.Lists {
		if i == 0 {
			address.Status = list.Status
		} else if list.Status != address.Status {
			address.Status = domain.SuppressedStatusMixed
		}
		if list.Date != nil && (address.Date == nil || list.Date.After(*address.Date)) {
			date := *list.Date
			address.Date = &date
		}
	}
	// The reason of the most recent list that has one: a list without a recorded
	// reason must not blank the entry's reason.
	var reasonDate *time.Time
	for _, list := range address.Lists {
		if list.Reason == "" {
			continue
		}
		if address.Reason == "" || (list.Date != nil && (reasonDate == nil || list.Date.After(*reasonDate))) {
			address.Reason = list.Reason
			reasonDate = list.Date
		}
	}
}

// ReenableBounced locks the live membership and moves it from bounced back to the status
// it had before the bounce: active, or pending for a double opt-in that was never confirmed.
// The lock keeps a complaint or unsubscribe written concurrently from being overwritten
// after a stale read.
//
// The prior status is read by statusBeforeBounceSQL, the one reading every place that puts a
// bounced row back shares: the newest timeline entry about the membership must be the
// list.bounced one, which records the status the row left, active or pending, and no message of
// the address may have been marked unsubscribed, nor an unsubscribe event reported, after it.
// A bounced row says nothing by itself about whether the contact ever wanted the mail: a
// bounce turns an active or a pending row into bounced, and until 47 it turned an
// unsubscribed one too. Whatever the reading does not give is refused rather than guessed at.
func (r *deliverabilityRepository) ReenableBounced(ctx context.Context, workspaceID, email, listID string) (domain.ContactListStatus, error) {
	workspaceDB, err := r.connection(ctx, workspaceID)
	if err != nil {
		return "", err
	}

	tx, err := workspaceDB.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("failed to begin re-enable transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	email = domain.NormalizeEmail(email)

	var status domain.ContactListStatus
	err = tx.QueryRowContext(ctx, `
		SELECT status
		FROM contact_lists
		WHERE email = $1 AND list_id = $2 AND deleted_at IS NULL
		FOR UPDATE`, email, listID).Scan(&status)
	if err != nil {
		if err == sql.ErrNoRows {
			return "", &domain.ErrContactListNotFound{Message: "contact list relationship not found"}
		}
		return "", fmt.Errorf("failed to read contact-list status for re-enable: %w", err)
	}
	if status != domain.ContactListStatusBounced {
		return "", &domain.SuppressionReenableRefused{Status: status}
	}

	var before sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT `+statusBeforeBounceSQL("$1::text", "$2::text"), email, listID).Scan(&before); err != nil {
		return "", fmt.Errorf("failed to read the status before the bounce: %w", err)
	}
	if !before.Valid {
		return "", domain.SuppressionReenablePriorStatusUnknown()
	}
	restored := domain.ContactListStatus(before.String)

	result, err := tx.ExecContext(ctx, `
		UPDATE contact_lists
		SET status = $1, updated_at = $2
		WHERE email = $3 AND list_id = $4
		AND deleted_at IS NULL AND status = $5`,
		restored, time.Now().UTC(), email, listID, domain.ContactListStatusBounced)
	if err != nil {
		return "", fmt.Errorf("failed to re-enable bounced contact: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return "", fmt.Errorf("failed to read re-enable result: %w", err)
	}
	if rows != 1 {
		return "", fmt.Errorf("re-enable changed %d memberships, expected 1", rows)
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("failed to commit re-enable: %w", err)
	}
	return restored, nil
}

// encodeSuppressedGroupCursor names the position after one address of the grouped
// table. The payload is the same JSON object with no list id.
func encodeSuppressedGroupCursor(email string) string {
	payload, _ := json.Marshal(suppressedCursorJSON{Email: email})
	return base64.RawURLEncoding.EncodeToString(payload)
}

// decodeSuppressedGroupCursor returns the address a grouped page starts after.
func decodeSuppressedGroupCursor(encoded string) (string, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("invalid cursor encoding: %w", err)
	}
	var payload suppressedCursorJSON
	if err := json.Unmarshal(decoded, &payload); err != nil {
		return "", fmt.Errorf("invalid cursor format: %w", err)
	}
	if payload.Email == "" {
		return "", fmt.Errorf("invalid cursor format: email is required")
	}
	// A cursor with a list id was issued for a page of single rows; resuming a grouped page
	// from it would skip the rest of that address's lists
	if payload.ListID != "" {
		return "", fmt.Errorf("invalid cursor format: not a cursor of a page grouped by address")
	}
	return payload.Email, nil
}

type suppressedCursor struct {
	email  string
	listID string
}

// suppressedCursorJSON is the cursor's payload. A JSON pair rather than
// "email~list_id": an address may itself contain "~", and splitting on it
// would hand the next page the wrong keyset position.
type suppressedCursorJSON struct {
	Email  string `json:"e"`
	ListID string `json:"l,omitempty"`
}

// encodeSuppressedCursor names the position after one (address, list) row. It is
// URL-safe base64, so it travels in a query string as it is.
func encodeSuppressedCursor(email, listID string) string {
	payload, _ := json.Marshal(suppressedCursorJSON{Email: email, ListID: listID})
	return base64.RawURLEncoding.EncodeToString(payload)
}

func decodeSuppressedCursor(encoded string) (*suppressedCursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("invalid cursor encoding: %w", err)
	}
	var payload suppressedCursorJSON
	if err := json.Unmarshal(decoded, &payload); err != nil {
		return nil, fmt.Errorf("invalid cursor format: %w", err)
	}
	if payload.Email == "" || payload.ListID == "" {
		return nil, fmt.Errorf("invalid cursor format: email and list id are required")
	}
	return &suppressedCursor{email: payload.Email, listID: payload.ListID}, nil
}
