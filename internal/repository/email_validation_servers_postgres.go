package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
		SELECT id, COALESCE(blocked_reason, '') <> '', ip_listed_at, failing_since, last_success_at, last_error_at, last_started_at, mail_stopped, web_stopped,
			COALESCE(to_char(day, 'YYYY-MM-DD'), ''), probes_today, COALESCE(last_error, ''), resting_until, rest_bad_tries, down_until
		FROM email_validation_state ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("failed to read the servers' state: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []domain.EmailValidationServerFact
	for rows.Next() {
		var f domain.EmailValidationServerFact
		var listed, failingSince, success, failed, started, resting, down sql.NullTime
		if err := rows.Scan(&f.Server, &f.Blocked, &listed, &failingSince, &success, &failed, &started, &f.MailStopped, &f.WebStopped,
			&f.Day, &f.ProbesToday, &f.LastError, &resting, &f.RestBadTries, &down); err != nil {
			return nil, err
		}
		f.IPListedAt, f.FailingSince, f.RestingUntil, f.DownUntil = nullTimePtr(listed), nullTimePtr(failingSince), nullTimePtr(resting), nullTimePtr(down)
		f.LastSuccessAt, f.LastErrorAt, f.LastStartedAt = nullTimePtr(success), nullTimePtr(failed), nullTimePtr(started)
		out = append(out, f)
	}
	return out, rows.Err()
}

// ServerDayCounts is the numbers of one day per server and provider (starts, answers, noes), one query for the whole list: what the status
// shows as the split of the checks of today per provider and server (judged on starts, the answers beside them) and as the final noes per
// server and day. Servers and providers with no row are absent (their numbers are zero).
func (r *emailValidationRepository) ServerDayCounts(ctx context.Context, workspaceID, day string) (map[int]map[string]domain.EmailValidationServerDayCount, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT server, provider_group, starts, answers, noes FROM email_validation_server_days WHERE day = $1::date`, day)
	if err != nil {
		return nil, fmt.Errorf("failed to read the day counts of the servers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[int]map[string]domain.EmailValidationServerDayCount{}
	for rows.Next() {
		var server int
		var group string
		var c domain.EmailValidationServerDayCount
		if err := rows.Scan(&server, &group, &c.Starts, &c.Answers, &c.Noes); err != nil {
			return nil, err
		}
		if out[server] == nil {
			out[server] = map[string]domain.EmailValidationServerDayCount{}
		}
		out[server][group] = c
	}
	return out, rows.Err()
}

// WaitingOnServers is how many people wait for an answer of exactly each server (their check is that server's and its answer waits for its
// good one): the people who are given back when it is switched off or taken out. One query over the partial index; servers nobody waits on
// are absent.
func (r *emailValidationRepository) WaitingOnServers(ctx context.Context, workspaceID string) (map[int]int, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT server, COUNT(*) FROM email_validation_rows
		WHERE state = 'waiting' AND reason_code IN (`+mailMarkers+`) GROUP BY server`)
	if err != nil {
		return nil, fmt.Errorf("failed to count the people who wait on a server: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[int]int{}
	for rows.Next() {
		var server, n int
		if err := rows.Scan(&server, &n); err != nil {
			return nil, err
		}
		out[server] = n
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
// holds already. The server is down until then (down_until, which the split of the providers reads: G4).
func (r *emailValidationRepository) HoldServer(ctx context.Context, workspaceID string, until time.Time) error {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `
		UPDATE email_validation_state SET
			in_flight_until = GREATEST(COALESCE(in_flight_until, $1::timestamptz), $1::timestamptz),
			web_in_flight_until = GREATEST(COALESCE(web_in_flight_until, $1::timestamptz), $1::timestamptz),
			down_until = $1::timestamptz
		WHERE id = `+r.sid(), until.UTC())
	return err
}

// NoteStall records a stall of the bound server's port 25 (R14). The stalls of the row are those within EmailValidationStallWithin of the newest;
// when this one is the EmailValidationStallsToRest-th the server rests EmailValidationStallRest from it: the stalls are forgotten, the bad tries
// start at zero. A stall that comes while the row rests (a check that was in flight when the rest began) changes nothing. One transaction on the row,
// so two checks of a server that stall at once count once each.
func (r *emailValidationRepository) NoteStall(ctx context.Context, workspaceID string, at time.Time) (bool, time.Time, error) {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return false, time.Time{}, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, time.Time{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO email_validation_state (id) VALUES (`+sid+`) ON CONFLICT (id) DO NOTHING`); err != nil {
		return false, time.Time{}, err
	}
	// F7: a stall of a check that was asked at the old address of the server is nobody's (the address changed, and what the row learned was forgotten).
	if stale, err := r.staleAddress(ctx, tx); err != nil {
		return false, time.Time{}, err
	} else if stale {
		return false, time.Time{}, tx.Commit()
	}
	var stalls string
	var resting sql.NullTime
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(to_json(stalls_at)::text, '[]'), resting_until FROM email_validation_state WHERE id = `+sid+` FOR UPDATE`).Scan(&stalls, &resting); err != nil {
		return false, time.Time{}, err
	}
	if resting.Valid {
		return false, resting.Time, tx.Commit()
	}
	var before []time.Time
	if err := json.Unmarshal([]byte(stalls), &before); err != nil {
		return false, time.Time{}, fmt.Errorf("failed to read the stalls of the server: %w", err)
	}
	kept := []time.Time{}
	for _, t := range before {
		if t.After(at.Add(-domain.EmailValidationStallWithin)) && !t.After(at) {
			kept = append(kept, t)
		}
	}
	kept = append(kept, at)
	if len(kept) >= domain.EmailValidationStallsToRest {
		until := at.Add(domain.EmailValidationStallRest)
		if _, err := tx.ExecContext(ctx, `UPDATE email_validation_state SET stalls_at = NULL, resting_until = $1, rest_bad_tries = 0, rest_row_id = NULL, rest_row_tries = NULL WHERE id = `+sid, until.UTC()); err != nil {
			return false, time.Time{}, err
		}
		return true, until, tx.Commit()
	}
	text := make([]string, len(kept))
	for i, t := range kept {
		text[i] = t.UTC().Format(time.RFC3339Nano)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE email_validation_state SET stalls_at = $1::timestamptz[] WHERE id = `+sid, pq.Array(text)); err != nil {
		return false, time.Time{}, err
	}
	return false, time.Time{}, tx.Commit()
}

// NoteRestRow keeps with the rest that ends at until the person whose check began it, and his tries then (F4): see the interface. Compare and set on the
// rest: a row that rests no more, or rests until another time, is not written, and nobody is kept for it.
func (r *emailValidationRepository) NoteRestRow(ctx context.Context, workspaceID string, until time.Time, rowID int64, tries int) error {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `UPDATE email_validation_state SET rest_row_id = $2, rest_row_tries = $3
		WHERE id = `+r.sid()+` AND resting_until = $1::timestamptz AND rest_row_id IS NULL`, until.UTC(), rowID, tries)
	return err
}

// ChargeRestRow charges the person whose check began a rest that ended well that check as one try (F4): see the interface. The row is claimed as a probe
// claims it (locked, a row held by another worker is skipped) and decided in the same transaction as any probe's decision, so the addresses come first
// in its locks, like everywhere.
func (r *emailValidationRepository) ChargeRestRow(ctx context.Context, workspaceID string, rowID int64, tries int, charge func(domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error)) (bool, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return false, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	c, err := scanClaimed(tx.QueryRowContext(ctx, `
		SELECT `+claimedColumns+` FROM email_validation_rows r JOIN email_validation_jobs j ON j.id = r.job_id
		WHERE r.id = $1 AND j.state = 'running' AND r.state IN ('waiting', 'retry') AND r.attempts = $2
			AND COALESCE(r.reason_code, '') NOT IN (`+mailMarkers+`)
		FOR UPDATE OF r SKIP LOCKED`, rowID, tries))
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to claim the row of a rest: %w", err)
	}
	decision, err := charge(c)
	if err != nil {
		return false, err
	}
	decision.RowID = c.ID
	if err := applyEmailValidationDecisions(ctx, tx, map[int64]domain.EmailValidationClaimedRow{c.ID: c}, []domain.EmailValidationDecision{decision}, nil, r.sid(), r.peers, r.askedHost); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// RestTried is the end of the one question asked after a rest (R14): a good one ends the rest and the counts of it, a bad one rests the server again
// EmailValidationStallRest from the time and counts one more bad try in a row. It is compare and set (F2): the write happens only when the rest of the
// row is still the one the pass read (resting_until = readUntil), so a second process that read the same expired rest, or a result that comes late
// after the rest was ended or moved, changes nothing and is no bad try (applied false). The control inbox's answer is written in the same transaction
// (F3): "good" records it safe and ends the spell of failures with the rest; a safe answer that was too slow ("not safe") records the control as not
// good, no fresh proof and failing_since as it was; no answer records nothing. So there is no "good" without its proof written, and no proof without
// the rest it ended.
func (r *emailValidationRepository) RestTried(ctx context.Context, workspaceID string, readUntil time.Time, answer string, at time.Time) (int, bool, error) {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return 0, false, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO email_validation_state (id) VALUES (`+sid+`) ON CONFLICT (id) DO NOTHING`); err != nil {
		return 0, false, err
	}
	// An answer of a question that was asked at the old address of the server says nothing of the new one (the same test as every write of an answer).
	if stale, err := r.staleAddress(ctx, tx); err != nil {
		return 0, false, err
	} else if stale {
		return 0, false, tx.Commit()
	}
	var resting sql.NullTime
	if err := tx.QueryRowContext(ctx, `SELECT resting_until FROM email_validation_state WHERE id = `+sid+` FOR UPDATE`).Scan(&resting); err != nil {
		return 0, false, err
	}
	if !resting.Valid || !resting.Time.Equal(readUntil) {
		return 0, false, tx.Commit()
	}
	switch answer {
	case domain.EmailValidationRestAnswerGood:
		if _, err := tx.ExecContext(ctx, `UPDATE email_validation_state SET canary_at = $1, canary_ok = TRUE, canary_wanted = FALSE, failing_since = NULL,
			stalls_at = NULL, resting_until = NULL, rest_bad_tries = 0, rest_row_id = NULL, rest_row_tries = NULL WHERE id = `+sid, at.UTC()); err != nil {
			return 0, false, err
		}
		return 0, true, tx.Commit()
	case domain.EmailValidationRestAnswerNotSafe:
		if _, err := tx.ExecContext(ctx, `UPDATE email_validation_state SET canary_at = $1, canary_ok = FALSE, canary_wanted = FALSE WHERE id = `+sid, at.UTC()); err != nil {
			return 0, false, err
		}
	}
	var bad int
	if err := tx.QueryRowContext(ctx, `
		UPDATE email_validation_state SET resting_until = $1, rest_bad_tries = rest_bad_tries + 1 WHERE id = `+sid+`
		RETURNING rest_bad_tries`, at.Add(domain.EmailValidationStallRest).UTC()).Scan(&bad); err != nil {
		return 0, false, err
	}
	return bad, true, tx.Commit()
}

// ForgetAddress is "another address is another sender" (13 Dec 2026): when the address the bound server asks through is not the one its row last asked
// through (asked_host), what the row learned is from the old address, and is forgotten, once, before the server's next question. The same as a pause
// does (InvalidateMailControl: the made-up controls and the refusals in a row start over, the answers that wait for a good one are ordinary again, the
// second waits are second checks again with their note), and besides its control inbox, its streak without an answer, its listing and its blocked
// reason, the silent windows start anew, and a first or second confirmation that is not decided yet is undecided again (a second one is a second check
// again with its note, due now). The notes and the tries stay, no note is moved earlier, and a stop and its rest stay. The first time a server asks
// there is nothing to forget: its address is only kept. Rows held by a worker are skipped, never waited for. One cheap read in every pass; true when
// something was forgotten.
func (r *emailValidationRepository) ForgetAddress(ctx context.Context, workspaceID, host string, at time.Time) (bool, error) {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return false, err
	}
	var known sql.NullString
	err = db.QueryRowContext(ctx, `SELECT asked_host FROM email_validation_state WHERE id = `+sid).Scan(&known)
	if err == nil && known.Valid && known.String == host {
		return false, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO email_validation_state (id) VALUES (`+sid+`) ON CONFLICT (id) DO NOTHING`); err != nil {
		return false, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT asked_host FROM email_validation_state WHERE id = `+sid+` FOR UPDATE`).Scan(&known); err != nil {
		return false, err
	}
	if known.Valid && known.String == host {
		return false, tx.Commit()
	}
	if !known.Valid || known.String == "" {
		_, err := tx.ExecContext(ctx, `UPDATE email_validation_state SET asked_host = $1 WHERE id = `+sid, host)
		if err != nil {
			return false, err
		}
		return false, tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE email_validation_state SET asked_host = $1,
			canary_at = NULL, canary_ok = NULL, canary_wanted = FALSE, no_answer_streak = 0, ip_listed_at = NULL, failing_since = NULL, blocked_reason = NULL, blocked_at = NULL,
			stalls_at = NULL, resting_until = NULL, rest_bad_tries = 0, rest_row_id = NULL, rest_row_tries = NULL,
			mail_control_check_id = NULL, mail_invalid_streak = 0, mail_hotmail_control_check_id = NULL, mail_hotmail_control_accepted = 0, mail_proof_pending = FALSE,
			mail_control_at = NULL, mail_control_state = '', mail_control_since = NULL, mail_control_wanted = FALSE,
			mail_hotmail_control_at = NULL, mail_hotmail_control_state = '', mail_hotmail_control_wanted = FALSE,
			web_a_silent = 0, web_a_of = 0, web_b_silent = 0, web_b_of = 0, mail_a_silent = 0, mail_a_of = 0, mail_b_silent = 0, mail_b_of = 0,
			web_since_check_id = COALESCE((SELECT MAX(id) FROM email_validation_lane_checks WHERE lane = 'web' AND server = `+sid+`), 0),
			mail_since_check_id = COALESCE((SELECT MAX(id) FROM email_validation_lane_checks WHERE lane = 'ms_mail' AND server = `+sid+`), 0)`+
		mailUnreliableRunOut+mailRestedForgotten+` WHERE id = `+sid, host); err != nil {
		return false, err
	}
	if _, err := releaseMailInvalidWaiting(ctx, tx, sid, nil, at.UTC()); err != nil {
		return false, err
	}
	if _, err := releaseConfirmedMail(ctx, tx, sid, at.UTC()); err != nil {
		return false, err
	}
	return true, tx.Commit()
}
