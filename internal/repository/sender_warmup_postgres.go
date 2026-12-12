package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/internal/domain"
)

// SenderWarmupRepository is the storage of the warm-up engine: the readings of a day of a sender
// domain's sends, the log of what happened on each sending day, and the conditional writes that
// move a record's day, status and state. Each write is one transaction, and the claim of a day's
// judgement is an insert on a primary key, so workers on several processes never decide a day twice.
type SenderWarmupRepository struct {
	workspaceRepo domain.WorkspaceRepository
}

// NewSenderWarmupRepository creates a SenderWarmupRepository.
func NewSenderWarmupRepository(workspaceRepo domain.WorkspaceRepository) *SenderWarmupRepository {
	return &SenderWarmupRepository{workspaceRepo: workspaceRepo}
}

var _ domain.SenderWarmupRepository = (*SenderWarmupRepository)(nil)

// engineActor is the name the engine's own writes carry in updated_by and state_by.
const engineActor = "warmup-engine"

// senderWarmupDeferralPattern is crm_warmup.py's DEFER_RE (line 68): a 4xx answer, "421 ..." or
// "4.7.28", as a POSIX regular expression with no backslash.
const senderWarmupDeferralPattern = `(^|[^0-9])4[0-9][0-9]([^0-9]|$)|4[.][0-9]+[.][0-9]+`

// dayString is the log's day as YYYY-MM-DD: the log stores the day's date, and the day a
// moment belongs to is read with the reset everywhere else.
func dayString(day time.Time) string {
	return day.UTC().Format("2006-01-02")
}

// sentThroughSQL is the integration a message left through, ” for a row that names none.
const sentThroughSQL = `COALESCE(channel_options->>'integration_id', '')`

// DayCounts counts the messages sent in [from, to) by the domain of their From address. A message
// is counted only when it went out (messageWentOutSQL), on the day it was SENT, whenever its bounce or complaint arrived, and is one row of
// message_history (its primary key), so every count is of distinct messages. The messages with no
// From address are counted under "": no domain's sends. The sent_at index carries the range, and
// the OFFSET 0 keeps the From domain to one evaluation per message (see SendCountsSince).
//
// The day is read by domain AND integration, in one scan, and added up here: the counts of a domain
// are all its messages, ByIntegration tells them apart for the 5% stop.
func (r *SenderWarmupRepository) DayCounts(ctx context.Context, workspaceID string, from, to time.Time) (map[string]domain.SenderDayCounts, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	rows, err := db.QueryContext(ctx, dayCountsSQL, from, to)
	if err != nil {
		return nil, fmt.Errorf("failed to count the sender domains' day: %w", err)
	}
	defer func() { _ = rows.Close() }()
	counts := make(map[string]domain.SenderDayCounts)
	for rows.Next() {
		var name, integrationID string
		var sent, bounced, complained int
		if err := rows.Scan(&name, &integrationID, &sent, &bounced, &complained); err != nil {
			return nil, fmt.Errorf("failed to read a sender domain's day: %w", err)
		}
		counts[name] = addSends(counts[name], integrationID, sent, bounced, complained)
	}
	return counts, rows.Err()
}

// dayCountsSQL reads a day by the domain of the From address and the integration.
var dayCountsSQL = `
	SELECT sender_domain, integration_id, COUNT(*),
		COUNT(*) FILTER (WHERE bounced_at IS NOT NULL),
		COUNT(*) FILTER (WHERE complained_at IS NOT NULL)
	FROM (
		SELECT ` + senderDomainOfSQL("channel_options->>'from_address'") + ` AS sender_domain,
			` + sentThroughSQL + ` AS integration_id, bounced_at, complained_at
		FROM message_history
		WHERE sent_at >= $1 AND sent_at < $2 AND channel = 'email' AND ` + messageWentOutSQL + `
		OFFSET 0
	) sends
	GROUP BY sender_domain, integration_id`

// addSends adds one integration's messages to a domain's day.
func addSends(day domain.SenderDayCounts, integrationID string, sent, bounced, complained int) domain.SenderDayCounts {
	day.Sent += sent
	day.Bounced += bounced
	day.Complained += complained
	if day.ByIntegration == nil {
		day.ByIntegration = map[string]domain.SenderSendCounts{}
	}
	one := day.ByIntegration[integrationID]
	day.ByIntegration[integrationID] = domain.SenderSendCounts{Sent: one.Sent + sent, Bounced: one.Bounced + bounced}
	return day
}

// integrationResultsSQL reads what became of the messages each integration sent. Only a provider's
// report sets delivered_at; bounced_at is also set when a server refuses a message while we send it.
const integrationResultsSQL = `
	SELECT channel_options->>'integration_id', COUNT(*),
		COUNT(*) FILTER (WHERE bounced_at IS NOT NULL),
		COUNT(*) FILTER (WHERE delivered_at IS NOT NULL)
	FROM message_history
	WHERE sent_at >= $1 AND sent_at < $2 AND channel = 'email' AND ` + messageWentOutSQL + `
		AND channel_options->>'integration_id' IS NOT NULL
	GROUP BY 1`

// IntegrationResults answers, for every integration that sent an email in [from, to), how many, how
// many of them hard bounced and how many were reported delivered.
func (r *SenderWarmupRepository) IntegrationResults(ctx context.Context, workspaceID string, from, to time.Time) (map[string]domain.SenderIntegrationResults, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	rows, err := db.QueryContext(ctx, integrationResultsSQL, from, to)
	if err != nil {
		return nil, fmt.Errorf("failed to read what the integrations reported: %w", err)
	}
	defer func() { _ = rows.Close() }()
	results := make(map[string]domain.SenderIntegrationResults)
	for rows.Next() {
		var integrationID string
		var one domain.SenderIntegrationResults
		if err := rows.Scan(&integrationID, &one.Sent, &one.Bounced, &one.Delivered); err != nil {
			return nil, fmt.Errorf("failed to read an integration's results: %w", err)
		}
		results[integrationID] = one
	}
	return results, rows.Err()
}

// eventTableOf maps a declared feedback source to the table and the SQL of its message key. The
// two event tables are the provider feedback the CRM's sync keeps: a UniOne job is one message
// (job_id and the recipient), and another provider's message is its message_ref and the recipient
// (a row with no message_ref counts as a message of its own).
var eventSources = map[string]struct{ table, message string }{
	domain.SenderFeedbackUnioneEvents: {
		"unione_events", `job_id || '|' || lower(email)`,
	},
	domain.SenderFeedbackProviderEvents: {
		"provider_events", `CASE WHEN coalesce(message_ref, '') <> '' THEN message_ref || '|' || lower(email) ELSE provider || '|' || event_id END`,
	},
}

// Feedback reads one domain's deferrals and block codes for [from, to) from the declared source
// and from no other: a message with a deferral counts once however many retries the provider
// reported, a bounce is not read here at all (message_history holds it once), and a source that
// cannot be read is an error, which the caller judges as an unreadable day.
func (r *SenderWarmupRepository) Feedback(ctx context.Context, workspaceID, name, source string, from, to time.Time) (domain.SenderDayFeedback, error) {
	var feedback domain.SenderDayFeedback
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return feedback, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	name = domain.NormalizeSenderDomain(name)

	if source == domain.SenderFeedbackMessageHistory {
		// The failed sends of message_history: a 4xx answer that never bounced is a deferral,
		// and a block code in any answer a block. One row is one message.
		err := db.QueryRowContext(ctx, `
			SELECT COUNT(*) FILTER (WHERE failed_at IS NOT NULL AND bounced_at IS NULL
					AND coalesce(status_info, '') ~ '`+senderWarmupDeferralPattern+`'),
				COUNT(*) FILTER (WHERE coalesce(status_info, '') ~ '`+domain.SenderWarmupBlockCodePattern+`'),
				COUNT(*) FILTER (WHERE NOT `+messageWentOutSQL+`
					AND coalesce(status_info, '') ~ '(`+senderWarmupDeferralPattern+`)|(`+domain.SenderWarmupBlockCodePattern+`)'),
				COUNT(*)
			FROM message_history
			WHERE sent_at >= $1 AND sent_at < $2 AND channel = 'email'
				AND `+senderDomainOfSQL("channel_options->>'from_address'")+` = $3
		`, from, to, name).Scan(&feedback.Deferred, &feedback.Blocked, &feedback.Refused, &feedback.Rows)
		if err != nil {
			return domain.SenderDayFeedback{}, fmt.Errorf("failed to read the failed sends of %s: %w", source, err)
		}
		return feedback, nil
	}

	one, ok := eventSources[source]
	if !ok {
		return feedback, fmt.Errorf("unknown feedback source %q", source)
	}
	var present bool
	if err := db.QueryRowContext(ctx, `SELECT to_regclass($1) IS NOT NULL`, one.table).Scan(&present); err != nil {
		return feedback, fmt.Errorf("failed to look for the event table %s: %w", one.table, err)
	}
	if !present {
		return feedback, fmt.Errorf("the event table %s does not exist", one.table)
	}
	// The domain is read from the event's From address by the same rule as a message's.
	err = db.QueryRowContext(ctx, `
		WITH ev AS (
			SELECT event_time, status, coalesce(destination_response, '') AS response, `+one.message+` AS msg
			FROM `+one.table+`
			WHERE `+senderDomainOfSQL("from_email")+` = $3 AND event_time >= $1 AND event_time < $2
		)
		SELECT
			COUNT(DISTINCT msg) FILTER (WHERE status = 'deferred'
				OR (status = 'soft_bounced' AND response ~ '`+senderWarmupDeferralPattern+`')),
			COUNT(DISTINCT msg) FILTER (WHERE status IN ('hard_bounced', 'soft_bounced', 'spam', 'deferred')
				AND response ~ '`+domain.SenderWarmupBlockCodePattern+`'),
			COUNT(*)
		FROM ev
	`, from, to, name).Scan(&feedback.Deferred, &feedback.Blocked, &feedback.Rows)
	if err != nil {
		return domain.SenderDayFeedback{}, fmt.Errorf("failed to read %s: %w", one.table, err)
	}
	return feedback, nil
}

// feedbackSourceOrder is the order the sources are looked at when the engine picks one for a
// domain: the event tables only. message_history is never picked: it holds our own failures,
// which show no provider's deferrals, so it is declared by a person or not at all.
var feedbackSourceOrder = []string{domain.SenderFeedbackUnioneEvents, domain.SenderFeedbackProviderEvents}

// DetectFeedbackSource answers where the domain's events of [since, until) arrived: the first
// of unione_events and provider_events that holds one, or "" when neither does (a table that
// does not exist holds none).
func (r *SenderWarmupRepository) DetectFeedbackSource(ctx context.Context, workspaceID, name string, since, until time.Time) (string, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return "", fmt.Errorf("failed to get workspace connection: %w", err)
	}
	name = domain.NormalizeSenderDomain(name)
	for _, source := range feedbackSourceOrder {
		one := eventSources[source]
		var present bool
		if err := db.QueryRowContext(ctx, `SELECT to_regclass($1) IS NOT NULL`, one.table).Scan(&present); err != nil {
			return "", fmt.Errorf("failed to look for the event table %s: %w", one.table, err)
		}
		if !present {
			continue
		}
		var found bool
		if err := db.QueryRowContext(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM `+one.table+`
				WHERE `+senderDomainOfSQL("from_email")+` = $1 AND event_time >= $2 AND event_time < $3
			)`, name, since, until).Scan(&found); err != nil {
			return "", fmt.Errorf("failed to look for the events of %s in %s: %w", name, one.table, err)
		}
		if found {
			return source, nil
		}
	}
	return "", nil
}

// SetFeedbackSource stores the source the engine chose for a warming domain that has none,
// as the engine's write: updated_by names the engine, and the log keeps a row of kind
// feedback_source with what was chosen and why. It changes the record only where no source is
// set yet, so a person's choice made in between is never overwritten, and it reports whether
// this call wrote it.
func (r *SenderWarmupRepository) SetFeedbackSource(ctx context.Context, workspaceID string, entry domain.SenderDomainLogEntry, source string, now time.Time) (bool, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return false, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("failed to begin the feedback source write: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	set, err := tx.ExecContext(ctx, `
		UPDATE sender_domains SET feedback_source = $2, updated_at = $3, updated_by = $4
		WHERE domain = $1 AND warmup_enabled AND COALESCE(feedback_source, '') = ''`,
		domain.NormalizeSenderDomain(entry.Domain), source, now, engineActor)
	if err != nil {
		return false, fmt.Errorf("failed to store the feedback source: %w", err)
	}
	if n, err := set.RowsAffected(); err != nil || n != 1 {
		return false, err
	}
	entry.Kind = domain.SenderLogKindFeedbackSource
	if _, err := insertLog(ctx, tx, entry, now, true); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("failed to commit the feedback source write: %w", err)
	}
	return true, nil
}

// Judged reports whether the domain's judgement of the sending day has been made.
func (r *SenderWarmupRepository) Judged(ctx context.Context, workspaceID, name string, day time.Time) (bool, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return false, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	var judged bool
	err = db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM sender_domain_log WHERE domain = $1 AND day = $2::date AND kind = $3)`,
		domain.NormalizeSenderDomain(name), dayString(day), domain.SenderLogKindJudgement).Scan(&judged)
	if err != nil {
		return false, fmt.Errorf("failed to read the judgement log: %w", err)
	}
	return judged, nil
}

// insertLog writes one log entry, and reports whether it was new. A conflict does nothing unless
// overwrite is set, which a stop uses: a domain can be stopped, released by hand and stopped again
// in one day, and the log says the last. The exact limit the entry left in force is rounded to
// the whole email here: the log is what the page reads.
func insertLog(ctx context.Context, tx sqlTx, entry domain.SenderDomainLogEntry, now time.Time, overwrite bool) (bool, error) {
	conflict := `DO NOTHING`
	if overwrite {
		conflict = `DO UPDATE SET outcome = EXCLUDED.outcome, detail = EXCLUDED.detail, day_before = EXCLUDED.day_before,
			day_after = EXCLUDED.day_after, cap_after = EXCLUDED.cap_after, created_at = EXCLUDED.created_at`
	}
	result, err := tx.ExecContext(ctx, `
		INSERT INTO sender_domain_log (domain, day, kind, outcome, detail, day_before, day_after, cap_after, created_at)
		VALUES ($1, $2::date, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (domain, day, kind) `+conflict,
		domain.NormalizeSenderDomain(entry.Domain), dayString(entry.Day), entry.Kind, entry.Outcome, entry.Detail,
		entry.DayBefore, entry.DayAfter, domain.WarmupRoundCap(entry.CapAfter), now)
	if err != nil {
		return false, fmt.Errorf("failed to write the sender domain log: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// StopsOnDay reports, for each domain the log records, that the bounce stop fired on the day.
func (r *SenderWarmupRepository) StopsOnDay(ctx context.Context, workspaceID string, day time.Time) (map[string]bool, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	rows, err := db.QueryContext(ctx,
		`SELECT domain FROM sender_domain_log WHERE day = $1::date AND kind = $2`,
		dayString(day), domain.SenderLogKindStop)
	if err != nil {
		return nil, fmt.Errorf("failed to read the day's stops: %w", err)
	}
	defer func() { _ = rows.Close() }()
	stops := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("failed to read a stopped domain: %w", err)
		}
		stops[name] = true
	}
	return stops, rows.Err()
}

// ApplyJudgement makes one domain's judgement of a day, in one transaction with the release
// of the bounce stop whose day ended: it claims (domain, day, judgement) in the log, and only
// the transaction that wins the claim moves the record. A second worker's insert waits on the
// first's row and, when the first commits, does nothing and reports false; when the first rolls
// back (its record had moved under it), the second's insert is the claim. The record is moved
// only if it is still on the day the judgement was made from, so a person's edit between the
// reading and the write is never overwritten.
func (r *SenderWarmupRepository) ApplyJudgement(ctx context.Context, workspaceID string, entry domain.SenderDomainLogEntry, status string, dayStart, now time.Time, cancel *domain.ReleaseCancelling) (bool, bool, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return false, false, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, false, fmt.Errorf("failed to begin the judgement: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	entry.Kind = domain.SenderLogKindJudgement
	won, err := insertLog(ctx, tx, entry, now, false)
	if err != nil || !won {
		return false, false, err
	}
	// The record is moved only if it is still on the day and the exact limit the judgement
	// was made of, so a person's edit between the reading and the write is never overwritten.
	// The exact limit is written unrounded: it survives the day and the restarts, and is
	// rounded only where it is used or shown. The daily cap itself stays v52's sliding
	// 24 hours: what is set here is the warm-up's limit for the day, the number that bucket
	// is seeded with.
	moved, err := tx.ExecContext(ctx, `
		UPDATE sender_domains
		SET warmup_day = $2, warmup_status = $3, warmup_cap = $4, last_reason = $5, updated_at = $6, updated_by = $7
		WHERE domain = $1 AND warmup_enabled
			AND COALESCE(warmup_day, 1) = $8 AND COALESCE(warmup_cap, warmup_start_cap) = $9`,
		domain.NormalizeSenderDomain(entry.Domain), entry.DayAfter, status, entry.CapAfter, entry.Detail, now, engineActor,
		entry.DayBefore, entry.CapBefore)
	if err != nil {
		return false, false, fmt.Errorf("failed to move the warm-up day: %w", err)
	}
	if n, err := moved.RowsAffected(); err != nil || n != 1 {
		// The record is no longer what the judgement was made of: not judged, the claim goes
		// with the rollback and the next pass looks again.
		return false, false, err
	}
	released, resumed, counts, err := releaseEndedStop(ctx, tx, entry.Domain, dayStart, now, cancel)
	if err != nil {
		return false, false, err
	}
	if err := tx.Commit(); err != nil {
		return false, false, fmt.Errorf("failed to commit the judgement: %w", err)
	}
	cancel.Finish(counts)
	return true, released && resumed == domain.SenderDomainStateActive, nil
}

// releaseEndedStop ends the bounce stop of a domain whose day has ended, inside a transaction:
// only a held_gate a stop made (its state_since is the stop's own timestamp, bounce_stop_at; an API
// key's own held_gate never matches, even on a record that was stopped long ago) and only one of a
// day before dayStart. The order is the caller's: the record's new day and limit are already
// written, so the release goes out on the new limit. A domain whose listing still stands lands
// in held_blocklist, as a release of any hold on a listed domain does.
//
// The wake-up is a release, so before the domain is let go the queued emails of the players the
// workspace's cancel_on_release rule blocks are cancelled, in this transaction (cancel: once a
// pass and workspace, so when an earlier release of the pass did it, this one does not). When the
// cancelling fails, the error rolls the release back and the domain stays stopped. It answers
// whether a row changed, the state the domain landed in, and what this call's cancelling did
// (nil when it did none).
func releaseEndedStop(ctx context.Context, tx sqlTx, name string, dayStart, now time.Time, cancel *domain.ReleaseCancelling) (bool, string, *domain.SenderDomainReleaseCounts, error) {
	name = domain.NormalizeSenderDomain(name)
	var counts *domain.SenderDomainReleaseCounts
	if cancel != nil && !cancel.Done {
		// The row is locked first: only a domain that is really being released cancels.
		var due bool
		err := tx.QueryRowContext(ctx, `
			SELECT TRUE FROM sender_domains
			WHERE domain = $1 AND state = 'held_gate' AND bounce_stop_at IS NOT NULL AND bounce_stop_at < $2
				AND state_since = bounce_stop_at
			FOR UPDATE`, name, dayStart).Scan(&due)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return false, "", nil, nil
		case err != nil:
			return false, "", nil, fmt.Errorf("failed to look for the stopped sender domain: %w", err)
		}
		done, err := cancelExcludedContacts(ctx, tx, cancel.Rules)
		if err != nil {
			return false, "", nil, fmt.Errorf("the queued emails of excluded players could not be cancelled, so %s stays stopped: %w", name, err)
		}
		counts = &done
	}
	rows, err := tx.QueryContext(ctx, `
		UPDATE sender_domains
		SET state = CASE WHEN blocklist_status = 'listed' THEN 'held_blocklist' ELSE 'active' END,
			state_reason = CASE WHEN blocklist_status = 'listed' THEN 'listed on a domain blocklist' ELSE NULL END,
			state_since = $4, state_by = $3, bounce_stop_today_rate = NULL, updated_at = $4, updated_by = $3
		WHERE domain = $1 AND state = 'held_gate' AND bounce_stop_at IS NOT NULL AND bounce_stop_at < $2
			AND state_since = bounce_stop_at
		RETURNING state`,
		name, dayStart, engineActor, now)
	if err != nil {
		return false, "", nil, fmt.Errorf("failed to release the stopped sender domain: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var state string
	changed := false
	for rows.Next() {
		if err := rows.Scan(&state); err != nil {
			return false, "", nil, fmt.Errorf("failed to read a released sender domain: %w", err)
		}
		changed = true
	}
	if err := rows.Err(); err != nil {
		return false, "", nil, err
	}
	if changed {
		entry := domain.SenderDomainLogEntry{Domain: name, Day: dayStart, Kind: domain.SenderLogKindResume, Outcome: state,
			Detail: "sending again (new day)"}
		if state != domain.SenderDomainStateActive {
			entry.Detail = "new day, still held: " + state
		}
		if counts != nil {
			entry.Detail += "; " + counts.Words()
		}
		if _, err := insertLog(ctx, tx, entry, now, true); err != nil {
			return false, "", nil, err
		}
	}
	return changed, state, counts, nil
}

// ReleaseStop ends the bounce stop of one domain whose day has ended, on its own: for a domain
// no judgement is due for. A stop of the current day never ends early, and a held_gate no stop
// made is never touched.
func (r *SenderWarmupRepository) ReleaseStop(ctx context.Context, workspaceID, name string, dayStart, now time.Time, cancel *domain.ReleaseCancelling) (bool, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return false, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("failed to begin the release: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	changed, state, counts, err := releaseEndedStop(ctx, tx, name, dayStart, now, cancel)
	if err != nil {
		return false, err
	}
	if !changed {
		return false, nil
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("failed to commit the release: %w", err)
	}
	cancel.Finish(counts)
	return state == domain.SenderDomainStateActive, nil
}

// DayWindowPeaks answers, for each domain, the most messages any sliding 24 hours held at a
// moment of [from, to): for every message sent in the window, how many messages the 24 hours
// behind its sending held, and the most of those per domain. It is what tells a day the sender
// was really held by its cap — the cap slides, so the day's own total can be far under the
// limit while the window was full all morning.
func (r *SenderWarmupRepository) DayWindowPeaks(ctx context.Context, workspaceID string, from, to time.Time) (map[string]int, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	rows, err := db.QueryContext(ctx, `
		SELECT sender_domain, MAX(in_window)
		FROM (
			SELECT sender_domain, sent_at,
				COUNT(*) OVER (PARTITION BY sender_domain ORDER BY sent_at
					RANGE BETWEEN interval '24 hours' PRECEDING AND CURRENT ROW) AS in_window
			FROM (
				SELECT `+senderDomainOfSQL("channel_options->>'from_address'")+` AS sender_domain, sent_at
				FROM message_history
				WHERE sent_at >= $1 AND sent_at < $2 AND channel = 'email' AND `+messageWentOutSQL+`
				OFFSET 0
			) sends
		) windows
		WHERE sent_at >= $3
		GROUP BY sender_domain
	`, from.Add(-domain.SenderDomainCapWindow), to, from)
	if err != nil {
		return nil, fmt.Errorf("failed to read the sender domains' window peaks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	peaks := make(map[string]int)
	for rows.Next() {
		var name string
		var peak int
		if err := rows.Scan(&name, &peak); err != nil {
			return nil, fmt.Errorf("failed to read a sender domain's window peak: %w", err)
		}
		peaks[name] = peak
	}
	return peaks, rows.Err()
}

// ApplyStop holds an active domain in held_gate with the reason, and writes the day's stop in the
// log. The domain is changed only where its state is active and its bounce stop is on, in one
// conditional update, so two workers stop it once and a hold of anyone else (a person's, a
// listing's, an earlier stop) is never overwritten. It reports whether this call made the hold.
func (r *SenderWarmupRepository) ApplyStop(ctx context.Context, workspaceID string, entry domain.SenderDomainLogEntry, reason string, ratePct float64, now time.Time, stopAll bool) (bool, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return false, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("failed to begin the stop: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// The domain's own word decides: true stops it, false never does, and null follows the
	// workspace, which under "all" stops it too; a domain with no record then gets one, in this
	// transaction, that caps nothing.
	flag := ` AND bounce_stop_enabled IS TRUE`
	if stopAll {
		flag = ` AND bounce_stop_enabled IS DISTINCT FROM FALSE`
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO sender_domains (domain, daily_cap, updated_at, updated_by) VALUES ($1, $2, $3, $4)
			ON CONFLICT (domain) DO NOTHING`,
			domain.NormalizeSenderDomain(entry.Domain), domain.SenderDomainUnboundDailyCap, now, engineActor); err != nil {
			return false, fmt.Errorf("failed to make the record of the stopped sender domain: %w", err)
		}
	}

	held, err := tx.ExecContext(ctx, `
		UPDATE sender_domains
		SET state = $2, state_reason = $3, state_since = $4, state_by = $5,
			bounce_stop_at = $4, bounce_stop_today_rate = $6, updated_at = $4, updated_by = $5
		WHERE domain = $1 AND state = $7`+flag,
		domain.NormalizeSenderDomain(entry.Domain), domain.SenderDomainStateHeldGate, reason, now, engineActor, ratePct,
		domain.SenderDomainStateActive)
	if err != nil {
		return false, fmt.Errorf("failed to hold the sender domain: %w", err)
	}
	if n, err := held.RowsAffected(); err != nil || n != 1 {
		return false, err
	}
	entry.Kind = domain.SenderLogKindStop
	if _, err := insertLog(ctx, tx, entry, now, true); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("failed to commit the stop: %w", err)
	}
	return true, nil
}

// RecordStopRate stores today's hard-bounce rate (a percentage) on the record.
func (r *SenderWarmupRepository) RecordStopRate(ctx context.Context, workspaceID, name string, ratePct float64) error {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}
	if _, err := db.ExecContext(ctx,
		`UPDATE sender_domains SET bounce_stop_today_rate = $2 WHERE domain = $1 AND bounce_stop_today_rate IS DISTINCT FROM $2`,
		domain.NormalizeSenderDomain(name), ratePct); err != nil {
		return fmt.Errorf("failed to record the day's bounce rate: %w", err)
	}
	return nil
}

// historySQL reads the days by the domain of the From address, the sending day and the integration.
var historySQL = `
	SELECT sender_domain, send_day, integration_id, COUNT(*), COUNT(*) FILTER (WHERE bounced_at IS NOT NULL)
	FROM (
		SELECT ` + senderDomainOfSQL("channel_options->>'from_address'") + ` AS sender_domain,
			` + sentThroughSQL + ` AS integration_id,
			to_char((SELECT MAX(s) FROM unnest($3::timestamptz[]) AS s WHERE s <= sent_at) AT TIME ZONE 'UTC', 'YYYY-MM-DD') AS send_day,
			bounced_at
		FROM message_history
		WHERE sent_at >= $1 AND sent_at < $2 AND channel = 'email' AND ` + messageWentOutSQL + `
		OFFSET 0
	) sends
	WHERE sender_domain <> ''
	GROUP BY sender_domain, send_day, integration_id`

// History returns, for each domain, its sends and hard bounces per sending day, keyed by the
// day as YYYY-MM-DD (the UTC date its start falls on), and the log entries of those days. The
// days are the ones that begin at `starts` (oldest first, from the workspace's schedule: its
// reset, and a reset change that is still settling) and the last of them ends at `to`. Like
// DayCounts, each day is told apart by integration too, from the same single scan.
func (r *SenderWarmupRepository) History(ctx context.Context, workspaceID string, starts []time.Time, to time.Time) (map[string]map[string]domain.SenderDayCounts, []domain.SenderDomainLogEntry, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	if len(starts) == 0 {
		return map[string]map[string]domain.SenderDayCounts{}, nil, nil
	}
	from := starts[0]
	utcStarts := make([]time.Time, len(starts))
	for i, start := range starts {
		utcStarts[i] = start.UTC()
	}
	rows, err := db.QueryContext(ctx, historySQL, from, to, pq.Array(utcStarts))
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read the sender domains' history: %w", err)
	}
	defer func() { _ = rows.Close() }()

	days := make(map[string]map[string]domain.SenderDayCounts)
	for rows.Next() {
		var name, day, integrationID string
		var sent, bounced int
		if err := rows.Scan(&name, &day, &integrationID, &sent, &bounced); err != nil {
			return nil, nil, fmt.Errorf("failed to read a day of a sender domain's history: %w", err)
		}
		if days[name] == nil {
			days[name] = make(map[string]domain.SenderDayCounts)
		}
		days[name][day] = addSends(days[name][day], integrationID, sent, bounced, 0)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	logRows, err := db.QueryContext(ctx, `
		SELECT domain, to_char(day, 'YYYY-MM-DD'), kind, outcome, detail,
			COALESCE(day_before, 0), COALESCE(day_after, 0), COALESCE(cap_after, 0), created_at
		FROM sender_domain_log WHERE day >= $1::date ORDER BY day, created_at`, dayString(from))
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read the sender domain log: %w", err)
	}
	defer func() { _ = logRows.Close() }()
	var entries []domain.SenderDomainLogEntry
	for logRows.Next() {
		var entry domain.SenderDomainLogEntry
		var day string
		if err := logRows.Scan(&entry.Domain, &day, &entry.Kind, &entry.Outcome, &entry.Detail,
			&entry.DayBefore, &entry.DayAfter, &entry.CapAfter, &entry.CreatedAt); err != nil {
			return nil, nil, fmt.Errorf("failed to read a sender domain log entry: %w", err)
		}
		parsed, err := time.ParseInLocation("2006-01-02", day, time.UTC)
		if err != nil {
			return nil, nil, err
		}
		entry.Day = parsed
		entries = append(entries, entry)
	}
	return days, entries, logRows.Err()
}
