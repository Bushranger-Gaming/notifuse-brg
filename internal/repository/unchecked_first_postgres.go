package repository

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// uncheckedFirstEmailsSQL answers which of the addresses given ($1) are first emails to
// somebody without a good check: the SQL twin of domain.IsUncheckedFirst (leftOut false: the
// caller does not ask about the left-out flows), pinned to it by a test over every combination.
// $2 is the moment the delivery rule of the silent integrations is read at.
var uncheckedFirstEmailsSQL = `
	WITH ` + schema.UncheckedFirstSilentCTE("$2") + `,
	asked AS (SELECT DISTINCT a AS email FROM unnest($1::text[]) AS t(a))
	SELECT asked.email FROM asked
	WHERE ` + schema.UncheckedFirstSQL("asked.email", "$2")

// markUncheckedFirst writes the mark of the unchecked share on every entry that asks for it
// (AskUncheckedFirst), for the whole batch in one query, never one per person. It runs inside
// the transaction that queues the batch, so the mark and the rows are one write.
func markUncheckedFirst(ctx context.Context, tx *sql.Tx, entries []*domain.EmailQueueEntry, now time.Time) error {
	seen := map[string]struct{}{}
	var addresses []string
	for _, entry := range entries {
		if !entry.AskUncheckedFirst {
			continue
		}
		if _, done := seen[entry.ContactEmail]; !done {
			seen[entry.ContactEmail] = struct{}{}
			addresses = append(addresses, entry.ContactEmail)
		}
	}
	if len(addresses) == 0 {
		return nil
	}
	rows, err := tx.QueryContext(ctx, uncheckedFirstEmailsSQL, pq.Array(addresses), now)
	if err != nil {
		return fmt.Errorf("failed to mark the first emails to people without a good check: %w", err)
	}
	defer func() { _ = rows.Close() }()
	marked := make(map[string]struct{}, len(addresses))
	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			return fmt.Errorf("failed to read the marks of the first emails: %w", err)
		}
		marked[email] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("failed to read the marks of the first emails: %w", err)
	}
	for _, entry := range entries {
		if !entry.AskUncheckedFirst {
			continue
		}
		_, entry.UncheckedFirst = marked[entry.ContactEmail]
	}
	return nil
}

// refreshUncheckedFirstSQL turns off the marks that are no longer true: a good check or a
// delivery came in since the email was queued, or the flow's category ($2, trimmed and without
// capitals) is left out of the share now. It only ever turns true into false. A row somebody
// else has locked is passed over: the worker runs this before its sends, which must not wait.
var refreshUncheckedFirstSQL = `
	WITH ` + schema.UncheckedFirstSilentCTE("$1") + `,
	gone AS (
		SELECT email_queue.id FROM email_queue
		WHERE unchecked_first AND (
			NOT ` + schema.UncheckedFirstSQL("email_queue.contact_email", "$1") + `
			OR (source_type = 'automation' AND EXISTS (
				SELECT 1 FROM automations a
				WHERE a.id = email_queue.source_id AND lower(btrim(COALESCE(a.category, ''))) = ANY($2::text[])
			))
		)
		FOR UPDATE OF email_queue SKIP LOCKED
	)
	UPDATE email_queue SET unchecked_first = false FROM gone WHERE email_queue.id = gone.id`

// RefreshUncheckedFirst turns off, in one UPDATE, the marks of the waiting emails that are no
// longer first emails to somebody without a good check or whose flow's category is left out of
// the share, and answers how many. Never false into true.
func (r *EmailQueueRepository) RefreshUncheckedFirst(ctx context.Context, workspaceID string, skipCategories []string) (int64, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get database connection: %w", err)
	}
	skipped := make([]string, len(skipCategories))
	for i, category := range skipCategories {
		skipped[i] = domain.NormalizeUncheckedShareCategory(category)
	}
	result, err := db.ExecContext(ctx, refreshUncheckedFirstSQL, time.Now().UTC(), pq.Array(skipped))
	if err != nil {
		return 0, fmt.Errorf("failed to refresh the marks of the first emails: %w", err)
	}
	return result.RowsAffected()
}

// ClearUncheckedFirst turns one row's mark off.
func (r *EmailQueueRepository) ClearUncheckedFirst(ctx context.Context, workspaceID string, id string) error {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get database connection: %w", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE email_queue SET unchecked_first = false WHERE id = $1 AND unchecked_first`, id); err != nil {
		return fmt.Errorf("failed to clear the mark of a first email: %w", err)
	}
	return nil
}

// uncheckedFirstHistorySQL reads the message_history rows of one address ($1), each with
// whether it went out through an integration that reports no results; $2 is now.
var uncheckedFirstHistorySQL = `
	WITH ` + schema.UncheckedFirstSilentCTE("$2") + `
	SELECT mh.sent_at, mh.delivered_at, mh.failed_at, mh.bounced_at,
		COALESCE(mh.channel_options->>'integration_id' IN (SELECT integration_id FROM silent), false)
	FROM message_history mh
	WHERE mh.contact_email = $1`

// UncheckedFirstFacts reads, now, what domain.IsUncheckedFirst needs of an address: its check
// on the contact (the zero check when there is no contact) and its message_history rows.
func (r *EmailQueueRepository) UncheckedFirstFacts(ctx context.Context, workspaceID string, email string) (domain.EmailCheck, []domain.PriorSend, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return domain.EmailCheck{}, nil, fmt.Errorf("failed to get database connection: %w", err)
	}
	var check domain.EmailCheck
	err = db.QueryRowContext(ctx, `SELECT email_check_status, COALESCE(email_check_reason, '') FROM contacts WHERE email = $1`, email).
		Scan(&check.Status, &check.Reason)
	if err != nil && err != sql.ErrNoRows {
		return domain.EmailCheck{}, nil, fmt.Errorf("failed to read the check of an address: %w", err)
	}
	rows, err := db.QueryContext(ctx, uncheckedFirstHistorySQL, email, time.Now().UTC())
	if err != nil {
		return domain.EmailCheck{}, nil, fmt.Errorf("failed to read the history of an address: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var sends []domain.PriorSend
	for rows.Next() {
		var send domain.PriorSend
		if err := rows.Scan(&send.SentAt, &send.DeliveredAt, &send.FailedAt, &send.BouncedAt, &send.Silent); err != nil {
			return domain.EmailCheck{}, nil, fmt.Errorf("failed to read the history of an address: %w", err)
		}
		sends = append(sends, send)
	}
	if err := rows.Err(); err != nil {
		return domain.EmailCheck{}, nil, fmt.Errorf("failed to read the history of an address: %w", err)
	}
	return check, sends, nil
}

var _ domain.UncheckedFirstStore = (*EmailQueueRepository)(nil)
