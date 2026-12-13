package repository

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/internal/domain"
)

// EnsureServer makes the bound server's row of email_validation_state if it is not there (the row of server 1 is made by every statement that
// needs it, as it always was; the rows of the others are made when a server first needs one). Cheap and idempotent.
func (r *emailValidationRepository) EnsureServer(ctx context.Context, workspaceID string) error {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO email_validation_state (id) VALUES (`+r.sid()+`) ON CONFLICT (id) DO NOTHING`)
	return err
}

// ServerFacts is what each server's row says about whether it can ask and how long it has been asking, one query for every server: the facts
// R10 and R12 are decided on. A server without a row is not in the answer.
func (r *emailValidationRepository) ServerFacts(ctx context.Context, workspaceID string) ([]domain.EmailValidationServerFact, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT id, COALESCE(blocked_reason, '') <> '', ip_listed_at, last_success_at, last_error_at, last_started_at, mail_stopped, web_stopped
		FROM email_validation_state ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("failed to read the servers' state: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []domain.EmailValidationServerFact
	for rows.Next() {
		var f domain.EmailValidationServerFact
		var listed, success, failed, started sql.NullTime
		if err := rows.Scan(&f.Server, &f.Blocked, &listed, &success, &failed, &started, &f.MailStopped, &f.WebStopped); err != nil {
			return nil, err
		}
		f.IPListedAt, f.LastSuccessAt, f.LastErrorAt, f.LastStartedAt = nullTimePtr(listed), nullTimePtr(success), nullTimePtr(failed), nullTimePtr(started)
		out = append(out, f)
	}
	return out, rows.Err()
}

func nullTimePtr(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}

// ProviderStarts is every start of the last hour, per server and per pace key (the provider group, or microsoft_mail), oldest first: what the
// providers are split equally by (R12). The window is the one the pace starts are kept for.
func (r *emailValidationRepository) ProviderStarts(ctx context.Context, workspaceID string, since time.Time) (map[int]map[string][]time.Time, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT server, COALESCE(provider_group, 'other'), started_at FROM email_validation_pace_starts WHERE started_at > $1 ORDER BY started_at`, since.UTC())
	if err != nil {
		return nil, fmt.Errorf("failed to read the servers' starts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[int]map[string][]time.Time{}
	for rows.Next() {
		var server int
		var group string
		var at time.Time
		if err := rows.Scan(&server, &group, &at); err != nil {
			return nil, err
		}
		if out[server] == nil {
			out[server] = map[string][]time.Time{}
		}
		out[server][group] = append(out[server][group], at)
	}
	return out, rows.Err()
}

// ServersLeftWithPeople answers which servers, other than those named, still have people who wait on an answer of theirs (an "invalid" answer that
// waits for a good one, or a confirmed one that housekeeping has not decided): the servers that can not ask any more. One cheap query that
// finds nothing when there is nothing (R10).
func (r *emailValidationRepository) ServersLeftWithPeople(ctx context.Context, workspaceID string, canAsk []int) ([]int, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(canAsk))
	for _, id := range canAsk {
		ids = append(ids, int64(id))
	}
	rows, err := db.QueryContext(ctx, `
		SELECT DISTINCT r.server FROM email_validation_rows r
		WHERE r.lane = $1 AND r.state = 'waiting' AND r.reason_code IN (`+mailMarkers+`) AND r.server <> ALL($2::int[]) LIMIT 100`,
		domain.EmailValidationLaneMicrosoftMail, pq.Array(ids))
	if err != nil {
		return nil, fmt.Errorf("failed to look for people who wait on a server that cannot ask: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ReleaseServer gives the people of the bound server back (R10), which can not ask: what a pause does today (InvalidateMailControl: what the server
// learned is forgotten, the answers that wait for a good one are ordinary waiting rows again, second waits are second checks again with their note)
// and its confirmed ones too (a first confirmation is an ordinary waiting row again, a second one a second check again with its note, due now). The
// notes (first_server) stay and its lease simply ends. One transaction: the server's row first, then its rows, held ones skipped, never waited for.
func (r *emailValidationRepository) ReleaseServer(ctx context.Context, workspaceID string, at time.Time) (int, error) {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return 0, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO email_validation_state (id) VALUES (`+sid+`) ON CONFLICT (id) DO NOTHING`); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE email_validation_state SET mail_control_check_id = NULL, mail_invalid_streak = 0, mail_hotmail_control_check_id = NULL, mail_hotmail_control_accepted = 0, mail_proof_pending = FALSE`+mailUnreliableRunOut+mailRestedForgotten+` WHERE id = `+sid); err != nil {
		return 0, err
	}
	released, err := releaseMailInvalidWaiting(ctx, tx, sid, nil, at)
	if err != nil {
		return 0, err
	}
	confirmed, err := releaseConfirmedMail(ctx, tx, sid, at.UTC())
	if err != nil {
		return 0, err
	}
	return released + confirmed, tx.Commit()
}

// HoldServer holds the bound server's own lease until the time (R13): its next question waits, whatever lane asks. Never earlier than a lease it
// holds already.
func (r *emailValidationRepository) HoldServer(ctx context.Context, workspaceID string, until time.Time) error {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `
		UPDATE email_validation_state SET
			in_flight_until = GREATEST(COALESCE(in_flight_until, $1::timestamptz), $1::timestamptz),
			web_in_flight_until = GREATEST(COALESCE(web_in_flight_until, $1::timestamptz), $1::timestamptz)
		WHERE id = `+r.sid(), until.UTC())
	return err
}
