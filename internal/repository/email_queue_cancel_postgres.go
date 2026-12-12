package repository

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/lib/pq"
)

// The cancelling a release of held mail does first, before any of the held mail goes back
// on its way. The selection is Ops' own cancel script's (scripts/server/cancel_excluded.sql,
// brg-crm #84, head 83a1516f), so the two give the same numbers on the same data: the whole
// queue joined to contacts on lower(email), the rows the cancel_on_release rule blocks and
// that are still waiting (pending or failed — processing rows are mid-send and left alone),
// locked FOR UPDATE under a lock_timeout of 5 s, turned into EmailQueueStatusCancelled with
// the script's own wording in last_error.

// dbExec is what the cancelling needs of a database handle: the transaction of a release
// (SenderDomainRepository.Patch), or the EmailQueueRepository's own connection.
type dbExec interface {
	ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...interface{}) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row
}

// excludedContactSQL is the SQL of one check of the rule, read over the alias of contacts:
// the contact's current field, lower-cased and empty for NULL, against the check's values,
// lower-cased in turn, as Ops' script compares them ("TRUE" and "true" are one value; an empty
// or missing field matches no block). The field name is held by the rule's validation to a
// custom field column of contacts; the values are bound, never interpolated, and appended to args.
func excludedContactSQL(check domain.CancelOnReleaseCheck, alias string, args *[]interface{}) string {
	values := make([]string, 0, len(check.BlockIfEquals))
	for _, value := range check.BlockIfEquals {
		values = append(values, strings.ToLower(value))
	}
	*args = append(*args, pq.Array(values))
	return fmt.Sprintf("lower(coalesce(%s.%s::text, '')) = ANY($%d)", alias, check.Field, len(*args))
}

// blockedByCheckSQL reads the rule's checks over a queue row q joined to its contact row c,
// as the bracketed checks of a select list: "(lower(coalesce(c.custom_string_3, ”)) =
// ANY($1)) AS blocked_by_check_0, ...". Each predicate's args are appended to args, in the
// order of the checks, so the same strings can be reused in a WHERE clause below without
// binding anything twice.
func blockedByCheckSQL(rules domain.CancelOnReleaseRule, args *[]interface{}) string {
	columns := make([]string, 0, len(rules.Checks))
	for i, check := range rules.Checks {
		columns = append(columns, fmt.Sprintf("(%s) AS blocked_by_check_%d", excludedContactSQL(check, "c", args), i))
	}
	return strings.Join(columns, ", ")
}

// blockedAnySQL is the WHERE clause of the rows the rule blocks: any check blocking. Empty for
// a rule with no checks, which the rule's validation refuses.
func blockedAnySQL(rules domain.CancelOnReleaseRule, args *[]interface{}) string {
	if len(rules.Checks) == 0 {
		return ""
	}
	predicates := make([]string, 0, len(rules.Checks))
	for _, check := range rules.Checks {
		predicates = append(predicates, excludedContactSQL(check, "c", args))
	}
	return "(" + strings.Join(predicates, " OR ") + ")"
}

// blockedReturningSQL is the RETURNING list of the cancelling's update: each check's
// verdict on the row it cancelled, as one array, so one scan reads what matched.
func blockedReturningSQL(rules domain.CancelOnReleaseRule) string {
	verdicts := make([]string, 0, len(rules.Checks))
	for i := range rules.Checks {
		verdicts = append(verdicts, fmt.Sprintf("b.blocked_by_check_%d", i))
	}
	return "ARRAY[" + strings.Join(verdicts, ", ") + "]"
}

// checkCancelRules holds the cancelling's own bar for a rule, the one its saving is held
// to: exactly two checks, each on a custom field column of the contact model. The field
// names are the one thing the cancelling's SQL interpolates, so the repository does not
// take the settings' word for them.
func checkCancelRules(rules domain.CancelOnReleaseRule) error {
	if len(rules.Checks) != 2 {
		return fmt.Errorf("the cancel_on_release rule must hold two checks, not %d", len(rules.Checks))
	}
	for _, check := range rules.Checks {
		if !domain.IsCustomFieldColumn(check.Field) {
			return fmt.Errorf("the cancel_on_release check on %q is not a custom field of the contact model", check.Field)
		}
	}
	return nil
}

// cancelExcludedContacts cancels the queued emails the rule blocks and answers what it did:
// rows cancelled per check (the rule's first check under CancelledSelfExcluded, its second
// under CancelledDisabled, a row both block counted in both, as Ops' script counts it) and
// the blocked contacts' rows already going out, which no cancelling touches. The whole queue is read, not only one domain's rows: a player who
// self-excluded is not mailed through another domain either.
//
// The rule is the one the workspace's settings hold, which their saving already validated;
// what the cancelling needs of it here it checks itself anyway, because its checks are what
// stand between a stored field name and the SQL that reads it.
func cancelExcludedContacts(ctx context.Context, tx dbExec, rules domain.CancelOnReleaseRule) (domain.SenderDomainReleaseCounts, error) {
	if err := checkCancelRules(rules); err != nil {
		return domain.SenderDomainReleaseCounts{}, err
	}
	// The queue rows are locked before they are cancelled, and the lock is waited on for at
	// most 5 s: a cancel that cannot get its rows fails, and with it the release that asked
	// for it — the hold stays as it was rather than letting blocked mail go.
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
		return domain.SenderDomainReleaseCounts{}, fmt.Errorf("failed to set the cancel lock timeout: %w", err)
	}

	args := make([]interface{}, 0, 4)
	byCheck := blockedByCheckSQL(rules, &args)
	blocked := blockedAnySQL(rules, &args)
	args = append(args, domain.EmailQueueCancelExcludedReason)

	rows, err := tx.QueryContext(ctx, `
		WITH blocked AS (
			SELECT q.id, `+byCheck+`
			FROM email_queue q
			JOIN contacts c ON lower(c.email) = lower(q.contact_email)
			WHERE q.status IN ('pending', 'failed') AND `+blocked+`
			FOR UPDATE OF q
		)
		UPDATE email_queue q
		SET status = 'cancelled', last_error = $`+fmt.Sprint(len(args))+`, updated_at = NOW()
		FROM blocked b
		WHERE q.id = b.id AND q.status IN ('pending', 'failed')
		RETURNING `+blockedReturningSQL(rules), args...)
	if err != nil {
		return domain.SenderDomainReleaseCounts{}, fmt.Errorf("failed to cancel the queued emails of blocked contacts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	counts := domain.SenderDomainReleaseCounts{}
	for rows.Next() {
		counts.Cancelled++
		var verdicts []bool
		if err := rows.Scan(pq.Array(&verdicts)); err != nil {
			return domain.SenderDomainReleaseCounts{}, fmt.Errorf("failed to read what the cancelling cancelled: %w", err)
		}
		if len(verdicts) > 0 && verdicts[0] {
			counts.CancelledSelfExcluded++
		}
		if len(verdicts) > 1 && verdicts[1] {
			counts.CancelledDisabled++
		}
	}
	if err := rows.Err(); err != nil {
		return domain.SenderDomainReleaseCounts{}, fmt.Errorf("failed to cancel the queued emails of blocked contacts: %w", err)
	}

	goingOut, err := countExcludedGoingOut(ctx, tx, rules)
	if err != nil {
		return domain.SenderDomainReleaseCounts{}, err
	}
	counts.AlreadyGoingOut = goingOut
	return counts, nil
}

// countExcludedGoingOut counts the blocked contacts' queue rows that are mid-send: the one
// thing a cancelling never touches, and the release's answer names so nobody reads it as
// missed. Ops' script counts the same rows, as what it left in the queue.
func countExcludedGoingOut(ctx context.Context, tx dbExec, rules domain.CancelOnReleaseRule) (int64, error) {
	args := make([]interface{}, 0, 3)
	blocked := blockedAnySQL(rules, &args)
	var goingOut int64
	err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM email_queue q
		JOIN contacts c ON lower(c.email) = lower(q.contact_email)
		WHERE q.status = 'processing' AND `+blocked, args...).Scan(&goingOut)
	if err != nil {
		return 0, fmt.Errorf("failed to count the blocked contacts' emails already going out: %w", err)
	}
	return goingOut, nil
}

// countExcludedForRelease is what a preview answers: the numbers a release would answer,
// read and nothing written — the rows it would cancel, per check, and the blocked contacts'
// rows already going out, which no release touches either. The rule is checked the way the
// cancelling checks it.
func countExcludedForRelease(ctx context.Context, tx dbExec, rules domain.CancelOnReleaseRule) (domain.SenderDomainReleaseCounts, error) {
	if err := checkCancelRules(rules); err != nil {
		return domain.SenderDomainReleaseCounts{}, err
	}
	args := make([]interface{}, 0, 2)
	byCheck := blockedByCheckSQL(rules, &args)
	blocked := blockedAnySQL(rules, &args)

	// One count per check, of the waiting rows that check blocks, in the checks' order —
	// the same numbers the cancelling itself would count, on the same rows.
	var total int64
	counts := make([]int64, len(rules.Checks))
	dest := make([]interface{}, len(rules.Checks), len(rules.Checks)+1)
	expressions := make([]string, 0, len(rules.Checks)+1)
	for i := range rules.Checks {
		dest[i] = &counts[i]
		expressions = append(expressions, fmt.Sprintf("COUNT(*) FILTER (WHERE blocked_by_check_%d)", i))
	}
	dest, expressions = append(dest, &total), append(expressions, "COUNT(*)")
	err := tx.QueryRowContext(ctx, `
		SELECT `+strings.Join(expressions, ", ")+`
		FROM (
			SELECT `+byCheck+`
			FROM email_queue q
			JOIN contacts c ON lower(c.email) = lower(q.contact_email)
			WHERE q.status IN ('pending', 'failed') AND `+blocked+`
		) checks`, args...).Scan(dest...)
	if err != nil {
		return domain.SenderDomainReleaseCounts{}, fmt.Errorf("failed to count the queued emails a release would cancel: %w", err)
	}

	answer := domain.SenderDomainReleaseCounts{Cancelled: total}
	if len(counts) > 0 {
		answer.CancelledSelfExcluded = counts[0]
	}
	if len(counts) > 1 {
		answer.CancelledDisabled = counts[1]
	}
	goingOut, err := countExcludedGoingOut(ctx, tx, rules)
	if err != nil {
		return domain.SenderDomainReleaseCounts{}, err
	}
	answer.AlreadyGoingOut = goingOut
	return answer, nil
}

// countDomainWaitingUnblocked is how many of one domain's queued emails may now go: its
// waiting rows (pending or failed) whose contact the rule does not block. This is the
// release's own number — Ops' script has no equivalent — and so it is read apart from the
// cancelling, which is about the whole queue.
func countDomainWaitingUnblocked(ctx context.Context, tx dbExec, rules domain.CancelOnReleaseRule, name string) (int64, error) {
	args := make([]interface{}, 0, 3)
	blocked := blockedAnySQL(rules, &args)
	args = append(args, name)
	var waiting int64
	err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM email_queue q
		LEFT JOIN contacts c ON lower(c.email) = lower(q.contact_email)
		WHERE q.status IN ('pending', 'failed') AND NOT `+blocked+`
			AND `+senderDomainSQL+` = $`+fmt.Sprint(len(args)), args...).Scan(&waiting)
	if err != nil {
		return 0, fmt.Errorf("failed to count the domain's waiting emails a release would let go: %w", err)
	}
	return waiting, nil
}

// CountExcludedForIntegration is what switching an integration on would do, read and nothing
// written: the rows CancelExcluded would cancel, over the whole queue, and under ReleasedWaiting the
// integration's own waiting emails that would be left to go.
func (r *EmailQueueRepository) CountExcludedForIntegration(ctx context.Context, workspaceID, integrationID string, rules domain.CancelOnReleaseRule) (domain.SenderDomainReleaseCounts, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return domain.SenderDomainReleaseCounts{}, fmt.Errorf("failed to get database connection: %w", err)
	}
	counts, err := countExcludedForRelease(ctx, db, rules)
	if err != nil {
		return domain.SenderDomainReleaseCounts{}, err
	}
	args := make([]interface{}, 0, 3)
	blocked := blockedAnySQL(rules, &args)
	args = append(args, integrationID)
	// The same rows CountWaitingForIntegration counts, less the ones the rule blocks.
	if err := db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM email_queue q
		LEFT JOIN contacts c ON lower(c.email) = lower(q.contact_email)
		WHERE q.integration_id = $`+fmt.Sprint(len(args))+`
			AND ((q.status = 'pending' AND q.attempts < q.max_attempts) OR (q.status = 'failed' AND q.next_retry_at IS NOT NULL))
			AND NOT `+blocked, args...).Scan(&counts.ReleasedWaiting); err != nil {
		return domain.SenderDomainReleaseCounts{}, fmt.Errorf("failed to count the emails switching the integration on would let go: %w", err)
	}
	return counts, nil
}

// CancelExcluded runs the release's cancelling on its own, in one transaction of the
// workspace's database, and answers the same counts a release answers (ReleasedWaiting
// empty: that number is about a domain, and this call is not). For the releases that do not go
// through senderDomains.update: the resume after the 5% stop (v56) and an integration switched
// back on wire it when they land.
func (r *EmailQueueRepository) CancelExcluded(ctx context.Context, workspaceID string, rules domain.CancelOnReleaseRule) (domain.SenderDomainReleaseCounts, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return domain.SenderDomainReleaseCounts{}, fmt.Errorf("failed to get database connection: %w", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return domain.SenderDomainReleaseCounts{}, fmt.Errorf("failed to begin the cancelling: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	counts, err := cancelExcludedContacts(ctx, tx, rules)
	if err != nil {
		return domain.SenderDomainReleaseCounts{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.SenderDomainReleaseCounts{}, fmt.Errorf("failed to commit the cancelling: %w", err)
	}
	return counts, nil
}
