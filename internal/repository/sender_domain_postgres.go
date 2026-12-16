package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/lib/pq"
)

// SenderDomainRepository reads and writes the sender_domains table of a workspace
// database. The table is written through the sender domains API, field by field under the row's
// lock (Patch), and read by the queue worker on every round (DailyCaps) and by the Sender
// domains page (List, StatsSince); every query is a primary-key or index read.
type SenderDomainRepository struct {
	workspaceRepo domain.WorkspaceRepository
}

// NewSenderDomainRepository creates a SenderDomainRepository.
func NewSenderDomainRepository(workspaceRepo domain.WorkspaceRepository) *SenderDomainRepository {
	return &SenderDomainRepository{workspaceRepo: workspaceRepo}
}

// senderDomainColumns is every column of sender_domains, in the order the scans read them.
const senderDomainColumns = `domain, daily_cap, warmup_day, warmup_status, warmup_gates_enabled,
	warmup_hold, warmup_start_date, last_reason, blocklist_status, blocklist_since,
	blocklist_checked_at, vendor_info, state, state_reason, state_since, state_by,
	warmup_enabled, warmup_start_cap, warmup_steps, warmup_bad_day_cut_pct, warmup_min_use_pct,
	warmup_cap, feedback_source, provider_shares, unchecked_share_pct,
	bounce_stop_enabled, bounce_stop_threshold_pct, bounce_stop_today_rate, bounce_stop_at,
	bounce_stop_reason, bounce_stop_changed_by, bounce_stop_changed_at,
	updated_at, updated_by`

// messageWentOutSQL is whether a message_history row is an email that went out. failed_at is written
// only when our own send failed or the provider refused it, and a later try that goes out clears it;
// a refusal that is a hard bounce has bounced_at too, and counts as sent and bounced.
const messageWentOutSQL = `(failed_at IS NULL OR bounced_at IS NOT NULL)`

func scanSenderDomain(scanner interface {
	Scan(dest ...interface{}) error
}) (*domain.SenderDomain, error) {
	return scanSenderDomainExtra(scanner)
}

// scanSenderDomainExtra scans a record's columns, and the extra destinations after them:
// a query that appends a column of its own to the column list (ListForSending's judgement
// EXISTS) scans it in the same call.
func scanSenderDomainExtra(scanner interface {
	Scan(dest ...interface{}) error
}, extra ...interface{}) (*domain.SenderDomain, error) {
	record := &domain.SenderDomain{}
	// vendor_info and warmup_steps are scanned through plain byte slices: a NULL column
	// cannot land in a json.RawMessage or a slice. The steps that cannot be read fall back
	// to the defaults in the domain's own accessors, so a bad document never stops a
	// domain's growth.
	var vendorInfo, steps, providerShares []byte
	destinations := []interface{}{
		&record.Domain,
		&record.DailyCap,
		&record.WarmupDay,
		&record.WarmupStatus,
		&record.WarmupGatesEnabled,
		&record.WarmupHold,
		&record.WarmupStartDate,
		&record.LastReason,
		&record.BlocklistStatus,
		&record.BlocklistSince,
		&record.BlocklistCheckedAt,
		&vendorInfo,
		&record.State,
		&record.StateReason,
		&record.StateSince,
		&record.StateBy,
		&record.WarmupEnabled,
		&record.WarmupStartCap,
		&steps,
		&record.WarmupBadDayCutPct,
		&record.WarmupMinUsePct,
		&record.WarmupCap,
		&record.FeedbackSource,
		&providerShares,
		&record.UncheckedSharePct,
		&record.BounceStopEnabled,
		&record.BounceStopThresholdPct,
		&record.BounceStopTodayRate,
		&record.BounceStopAt,
		&record.BounceStopReason,
		&record.BounceStopChangedBy,
		&record.BounceStopChangedAt,
		&record.UpdatedAt,
		&record.UpdatedBy,
	}
	destinations = append(destinations, extra...)
	err := scanner.Scan(destinations...)
	if err != nil {
		return nil, err
	}
	if record.State == "" {
		// The column's default is active; the rows the state columns were added to came
		// through as active, and so does a record that has not been written since.
		record.State = domain.SenderDomainStateActive
	}
	if len(steps) > 0 {
		if err := json.Unmarshal(steps, &record.WarmupSteps); err != nil {
			return nil, fmt.Errorf("failed to read the warm-up steps: %w", err)
		}
	}
	if len(providerShares) > 0 {
		if err := json.Unmarshal(providerShares, &record.ProviderShares); err != nil {
			return nil, fmt.Errorf("failed to read the provider shares: %w", err)
		}
	}
	record.VendorInfo = json.RawMessage(vendorInfo)
	return record, nil
}

// List returns every stored record, by domain.
func (r *SenderDomainRepository) List(ctx context.Context, workspaceID string) ([]domain.SenderDomain, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	rows, err := db.QueryContext(ctx, `SELECT `+senderDomainColumns+` FROM sender_domains ORDER BY domain`)
	if err != nil {
		return nil, fmt.Errorf("failed to list sender domains: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var records []domain.SenderDomain
	for rows.Next() {
		record, err := scanSenderDomain(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to read a sender domain: %w", err)
		}
		records = append(records, *record)
	}
	return records, rows.Err()
}

// ListForSending is List with each record's WarmupDayJudged: whether the domain's judgement
// of the sending day that starts at dayStart has been made, one EXISTS over sender_domain_log
// for the whole list. A zero dayStart leaves WarmupDayJudged nil.
func (r *SenderDomainRepository) ListForSending(ctx context.Context, workspaceID string, dayStart time.Time) ([]domain.SenderDomain, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	if dayStart.IsZero() {
		return r.List(ctx, workspaceID)
	}

	rows, err := db.QueryContext(ctx, `
		SELECT `+senderDomainColumns+`,
			EXISTS (SELECT 1 FROM sender_domain_log l
				WHERE l.domain = sender_domains.domain AND l.day = $1::date AND l.kind = 'judgement')
		FROM sender_domains ORDER BY domain`, dayString(dayStart))
	if err != nil {
		return nil, fmt.Errorf("failed to list the sender domains for sending: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var records []domain.SenderDomain
	for rows.Next() {
		var judged bool
		record, err := scanSenderDomainExtra(rows, &judged)
		if err != nil {
			return nil, fmt.Errorf("failed to read a sender domain: %w", err)
		}
		record.WarmupDayJudged = &judged
		records = append(records, *record)
	}
	return records, rows.Err()
}

// Get returns one record, or nil when the domain has none.
func (r *SenderDomainRepository) Get(ctx context.Context, workspaceID, domainName string) (*domain.SenderDomain, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	row := db.QueryRowContext(ctx, `SELECT `+senderDomainColumns+` FROM sender_domains WHERE domain = $1`, domainName)
	record, err := scanSenderDomain(row)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get the sender domain: %w", err)
	}
	return record, nil
}

// sqlTx is what Patch needs of a transaction.
type sqlTx interface {
	QueryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row
	QueryContext(ctx context.Context, query string, args ...interface{}) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error)
}

// lockSenderDomain reads the record of one domain and holds its row lock until the transaction
// ends; nil when the domain has none.
func lockSenderDomain(ctx context.Context, tx sqlTx, name string) (*domain.SenderDomain, error) {
	record, err := scanSenderDomain(tx.QueryRowContext(ctx,
		`SELECT `+senderDomainColumns+` FROM sender_domains WHERE domain = $1 FOR UPDATE`, name))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the sender domain for update: %w", err)
	}
	return record, nil
}

// patchedColumns lists the columns the request names, with what it writes into each: the
// request's own fields and no others. Column names are fixed here, never taken from a caller.
// The state columns are written whole from the candidate the request makes of the record
// (req.AppliedTo), because the state moves two ways: by the State the request names, and
// by the blocklist verdict it names — a listing holds the domain, a delisting releases
// the hold the listing made — and the second is a change to columns the request never
// named.
func patchedColumns(req *domain.UpdateSenderDomainRequest, candidate *domain.SenderDomain, stepsJSON, sharesJSON []byte) (columns []string, values []interface{}) {
	set := func(column string, value interface{}) {
		columns = append(columns, column)
		values = append(values, value)
	}
	if req.DailyCap != nil {
		set("daily_cap", *req.DailyCap)
	}
	if req.WarmupDay != nil {
		set("warmup_day", *req.WarmupDay)
	}
	if req.WarmupStatus != nil {
		set("warmup_status", *req.WarmupStatus)
	}
	if req.WarmupGatesEnabled != nil {
		set("warmup_gates_enabled", *req.WarmupGatesEnabled)
	}
	if req.WarmupHold != nil {
		set("warmup_hold", *req.WarmupHold)
	}
	if req.WarmupStartDate != nil {
		set("warmup_start_date", *req.WarmupStartDate)
	}
	if req.LastReason != nil {
		set("last_reason", strings.TrimSpace(*req.LastReason))
	}
	if req.BlocklistStatus != nil {
		set("blocklist_status", *req.BlocklistStatus)
	}
	if req.BlocklistSince != nil {
		set("blocklist_since", *req.BlocklistSince)
	}
	if req.BlocklistCheckedAt != nil {
		set("blocklist_checked_at", *req.BlocklistCheckedAt)
	}
	if req.State != nil || req.BlocklistStatus != nil {
		// One of the two ways the state moves was named, so all four of its columns are
		// written together: a state without its reason, since and by is half a hold. The
		// values are the candidate's, which is the record under the lock with the state
		// move the request makes of it.
		set("state", candidate.State)
		set("state_reason", candidate.StateReason)
		set("state_since", candidate.StateSince)
		set("state_by", candidate.StateBy)
	}
	if req.WarmupStartCap != nil {
		set("warmup_start_cap", *req.WarmupStartCap)
	}
	if stepsJSON != nil {
		set("warmup_steps", []byte(stepsJSON))
	}
	if req.WarmupBadDayCutPct != nil {
		set("warmup_bad_day_cut_pct", *req.WarmupBadDayCutPct)
	}
	if req.WarmupMinUsePct != nil {
		set("warmup_min_use_pct", *req.WarmupMinUsePct)
	}
	if req.WarmupCap != nil {
		set("warmup_cap", *req.WarmupCap)
	}
	if req.FeedbackSource != nil {
		set("feedback_source", *req.FeedbackSource)
	}
	if req.ProviderShares.Named && req.ProviderShares.Shares != nil {
		// The object is the shares named, encoded by Patch where an error can leave the
		// write undone.
		set("provider_shares", sharesJSON)
	}
	if req.ProviderShares.Named && req.ProviderShares.Shares == nil {
		// null: back to the integration's own ratio for every group.
		set("provider_shares", nil)
	}
	if req.UncheckedSharePct.Named {
		// The number named, or null for the default share.
		if req.UncheckedSharePct.Pct != nil {
			set("unchecked_share_pct", *req.UncheckedSharePct.Pct)
		} else {
			set("unchecked_share_pct", nil)
		}
	}
	if req.BounceStopEnabled != nil {
		// The word, and who, when and why it changed, are the candidate's: a request that
		// repeats the word as it stands leaves the earlier change's who, when and why.
		set("bounce_stop_enabled", candidate.BounceStopEnabled)
		set("bounce_stop_reason", candidate.BounceStopReason)
		set("bounce_stop_changed_by", candidate.BounceStopChangedBy)
		set("bounce_stop_changed_at", candidate.BounceStopChangedAt)
	}
	if req.BounceStopThresholdPct != nil {
		set("bounce_stop_threshold_pct", *req.BounceStopThresholdPct)
	}
	if req.WarmupEnabled != nil {
		// Switching the warm-up on or off moves the day, the limit, the status and the start
		// date with it (AppliedTo): those columns are written from the candidate, unless the
		// request named them itself above.
		set("warmup_enabled", *req.WarmupEnabled)
		named := make(map[string]bool, len(columns))
		for _, column := range columns {
			named[column] = true
		}
		if !named["warmup_day"] {
			set("warmup_day", candidate.WarmupDay)
		}
		if !named["warmup_cap"] {
			set("warmup_cap", candidate.WarmupCap)
		}
		if !named["warmup_status"] {
			set("warmup_status", candidate.WarmupStatus)
		}
		if !named["warmup_start_date"] {
			set("warmup_start_date", candidate.WarmupStartDate)
		}
		// A warmup_hold left from before is cleared by switching on (AppliedTo).
		if !named["warmup_hold"] {
			set("warmup_hold", candidate.WarmupHold)
		}
	}
	if len(req.VendorInfo) > 0 {
		set("vendor_info", []byte(req.VendorInfo))
	}
	return columns, values
}

// Patch writes the fields the request names of one domain's record, and only those, in one
// transaction that holds the row's lock from the read of what is there to the commit. Writers
// of different fields (the warm-up controller's cap and day, the domain check's verdict, a
// person's hold) therefore each land on top of the other's, which a read, a merge in the
// application and a write of the whole row did not give them: the second writer put back the
// first's old values of the fields it never named. A domain with no record is created at the
// seed cap in the same transaction; a request the record refuses (its warm-up target) rolls
// that back, so a refusal leaves nothing behind. It answers the record as it was before the
// write (nil when there was none) and as it is committed.
//
// A write the request releases held mail with (domain.ReleasesHeldMail: a held_* state to
// active, a cap raised from 0) cancels first, in this same transaction, the queued emails
// the cancel_on_release rule blocks — the whole queue, not only this domain's rows — so that
// a player who self-excluded or was disabled while the mail waited is not mailed by the
// release itself. The cancelling comes before the release write and fails it: a hold is left
// as it was rather than released over a cancelling that did not happen. A preview request
// (req.Preview) runs everything up to the numbers a release answers and writes nothing: no
// record is created, nothing cancelled, and the record answered is the one the request would
// make, not one committed.
func (r *SenderDomainRepository) Patch(ctx context.Context, workspaceID string, req *domain.UpdateSenderDomainRequest, rules domain.CancelOnReleaseRule, now time.Time, updatedBy string) (*domain.SenderDomain, *domain.SenderDomain, domain.SenderDomainReleaseCounts, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, nil, domain.SenderDomainReleaseCounts{}, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, domain.SenderDomainReleaseCounts{}, fmt.Errorf("failed to begin the sender domain update: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// A preview writes nothing; a real update says who writes, for the record of changes.
	if !req.Preview {
		if err := database.SetChangeWho(ctx, tx, workspaceID, domain.ChangePartSenderDomain); err != nil {
			return nil, nil, domain.SenderDomainReleaseCounts{}, err
		}
	}

	name := domain.NormalizeSenderDomain(req.Domain)
	before, err := lockSenderDomain(ctx, tx, name)
	if err != nil {
		return nil, nil, domain.SenderDomainReleaseCounts{}, err
	}
	if before == nil && !req.Preview {
		// Created here, at the seed cap, and held by this transaction until it ends. When
		// another transaction created the row between the read and this insert, the insert does
		// nothing and the row it made is the one to lock and read. A preview writes nothing,
		// so it creates nothing either: it answers the record the request would make of none.
		created, err := tx.ExecContext(ctx,
			`INSERT INTO sender_domains (domain, daily_cap, updated_at, updated_by)
				VALUES ($1, $2, $3, $4)
				ON CONFLICT (domain) DO NOTHING`,
			name, domain.SenderDomainSeedDailyCap, now, updatedBy)
		if err != nil {
			return nil, nil, domain.SenderDomainReleaseCounts{}, fmt.Errorf("failed to create the sender domain: %w", err)
		}
		if n, err := created.RowsAffected(); err == nil && n == 0 {
			if before, err = lockSenderDomain(ctx, tx, name); err != nil {
				return nil, nil, domain.SenderDomainReleaseCounts{}, err
			}
			if before == nil {
				return nil, nil, domain.SenderDomainReleaseCounts{}, fmt.Errorf("the sender domain %s vanished while it was being updated", name)
			}
		}
	}

	// Who may write the state, judged on the record as it is under the lock: a person releases
	// or overwrites only a manual hold, the controllers' holds are changed by API keys only.
	if err := req.CheckStateWriter(before); err != nil {
		return nil, nil, domain.SenderDomainReleaseCounts{}, err
	}

	// What the request would make of the record under the lock, checked before it is written.
	candidate := req.AppliedTo(before, now, updatedBy)
	if err := req.CheckBounceStopReason(before, &candidate); err != nil {
		return nil, nil, domain.SenderDomainReleaseCounts{}, err
	}
	if err := req.CheckWarmupTarget(&candidate); err != nil {
		return nil, nil, domain.SenderDomainReleaseCounts{}, err
	}

	// Before anything the request holds is let go, the queued emails of the contacts the
	// workspace's cancel_on_release rule blocks are cancelled — here, inside the transaction,
	// so the cancel and the release land together or not at all. A preview answers the same
	// numbers and cancels nothing.
	release := domain.SenderDomainReleaseCounts{}
	if domain.ReleasesHeldMail(before, &candidate) {
		if req.Preview {
			release, err = countExcludedForRelease(ctx, tx, rules)
		} else {
			release, err = cancelExcludedContacts(ctx, tx, rules)
		}
		if err != nil {
			return nil, nil, domain.SenderDomainReleaseCounts{}, err
		}
		if release.ReleasedWaiting, err = countDomainWaitingUnblocked(ctx, tx, rules, name); err != nil {
			return nil, nil, domain.SenderDomainReleaseCounts{}, err
		}
	}
	if req.Preview {
		return before, &candidate, release, nil
	}

	// The growth scale a request names, and the provider shares, are encoded here, where an
	// error can leave the whole write undone; the columns below only carry bytes.
	var stepsJSON, sharesJSON []byte
	if req.WarmupSteps != nil {
		encoded, err := json.Marshal(req.WarmupSteps)
		if err != nil {
			return nil, nil, domain.SenderDomainReleaseCounts{}, fmt.Errorf("failed to encode the warm-up steps: %w", err)
		}
		stepsJSON = encoded
	}
	if req.ProviderShares.Named && req.ProviderShares.Shares != nil {
		encoded, err := json.Marshal(req.ProviderShares.Shares)
		if err != nil {
			return nil, nil, domain.SenderDomainReleaseCounts{}, fmt.Errorf("failed to encode the provider shares: %w", err)
		}
		sharesJSON = encoded
	}

	columns, values := patchedColumns(req, &candidate, stepsJSON, sharesJSON)
	args := []interface{}{name}
	assignments := make([]string, 0, len(columns)+2)
	for i, column := range columns {
		args = append(args, values[i])
		assignments = append(assignments, fmt.Sprintf("%s = $%d", column, len(args)))
	}
	args = append(args, now, updatedBy)
	assignments = append(assignments,
		fmt.Sprintf("updated_at = $%d", len(args)-1), fmt.Sprintf("updated_by = $%d", len(args)))

	after, err := scanSenderDomain(tx.QueryRowContext(ctx,
		`UPDATE sender_domains SET `+strings.Join(assignments, ", ")+
			` WHERE domain = $1 RETURNING `+senderDomainColumns, args...))
	if err != nil {
		return nil, nil, domain.SenderDomainReleaseCounts{}, fmt.Errorf("failed to update the sender domain: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, domain.SenderDomainReleaseCounts{}, fmt.Errorf("failed to commit the sender domain update: %w", err)
	}
	return before, after, release, nil
}

// effectiveDailyCapSQL is SenderDomain.EffectiveDailyCap in SQL: while the warm-up is on, the
// exact limit of the day (warmup_cap, or the start limit when it is NULL or not above 0, or
// the default start limit when that is under 1) rounded to the whole email, half away from
// zero as Go's math.Round does; with the warm-up off, daily_cap. The two are pinned together
// by a test against PostgreSQL.
var effectiveDailyCapSQL = fmt.Sprintf(`CASE WHEN warmup_enabled THEN ROUND(CASE
		WHEN warmup_cap IS NOT NULL AND warmup_cap > 0 THEN warmup_cap
		WHEN warmup_start_cap >= 1 THEN warmup_start_cap
		ELSE %d END)::integer
	ELSE daily_cap END`, domain.SenderWarmupDefaultStartCap)

// DailyCaps returns the cap of every domain that has a record: the effective cap, which is the
// warm-up's rounded limit while the warm-up is on and daily_cap when it is off. It is worked
// out here, in SQL, so no caller can read daily_cap of a warming domain by mistake: the queue
// worker's day bucket takes the number as it is.
func (r *SenderDomainRepository) DailyCaps(ctx context.Context, workspaceID string) (map[string]int, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	rows, err := db.QueryContext(ctx, `SELECT domain, `+effectiveDailyCapSQL+` AS daily_cap FROM sender_domains`)
	if err != nil {
		return nil, fmt.Errorf("failed to read the sender domain caps: %w", err)
	}
	defer func() { _ = rows.Close() }()

	caps := make(map[string]int)
	for rows.Next() {
		var name string
		var cap int
		if err := rows.Scan(&name, &cap); err != nil {
			return nil, fmt.Errorf("failed to read a sender domain cap: %w", err)
		}
		// Keyed the way the worker reads a row's From domain, whoever wrote the row's key.
		caps[domain.NormalizeSenderDomain(name)] = cap
	}
	return caps, rows.Err()
}

// senderDomainOfSQL is the SQL twin of domain.SenderDomainOfEmail: the lower-cased mail domain
// of an address expression, read after the LAST "@" (a quoted local part may hold others), with
// the ASCII whitespace trimmed, and "" for an address with none. Every place that reads the
// domain out of a stored From address uses it — the queue fetch that leaves a spent domain's
// rows out, the page's counts, the restart's seed of the day — so that they all agree with the
// worker that counts a send under domain.SenderDomainOfEmail. The two are pinned together by a
// test against PostgreSQL over addresses that tell the readings apart.
func senderDomainOfSQL(address string) string {
	return `COALESCE(lower(substring(btrim(` + address + `, E' \t\r\n\v\f') from '@([^@]*)$')), '')`
}

// senderDomainDeferralPattern is what a failed send's status_info says when the receiving
// server deferred it: a 4xx reply code opening a line ("451 4.7.1 try again later") or a 4.x.x
// enhanced status code, never a number inside a longer one or an IPv4 address. It is written
// with [0-9] and no backslash, which a Go raw string and a PostgreSQL string literal would read
// each their own way.
const senderDomainDeferralPattern = `(^|[^0-9.])(4[0-9]{2}([ -]|$)|4[.][0-9]{1,3}[.][0-9]{1,3}([^0-9.]|$))`

// StatsSince returns each domain's sends from the given moment on. A message belongs to
// the domain of the From address its channel options carry, which every queued send
// records; a deferral is a send that failed on a 4xx answer and never bounced — the same
// reading the warm-up controller makes of Postal and SMTP mail. The sent_at index carries
// the range.
func (r *SenderDomainRepository) StatsSince(ctx context.Context, workspaceID string, since time.Time) (map[string]domain.SenderDomainStats, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	rows, err := db.QueryContext(ctx, `
		SELECT `+senderDomainOfSQL("channel_options->>'from_address'")+` AS sender_domain,
			COUNT(*) FILTER (WHERE `+messageWentOutSQL+`) AS sent,
			COUNT(*) FILTER (WHERE delivered_at IS NOT NULL) AS delivered,
			COUNT(*) FILTER (WHERE failed_at IS NOT NULL AND bounced_at IS NULL
				AND coalesce(status_info, '') ~ '`+senderDomainDeferralPattern+`') AS deferred,
			COUNT(*) FILTER (WHERE bounced_at IS NOT NULL) AS bounced
		FROM message_history
		WHERE sent_at >= $1
			AND channel = 'email'
			AND channel_options->>'from_address' IS NOT NULL
		GROUP BY sender_domain
	`, since)
	if err != nil {
		return nil, fmt.Errorf("failed to read the sender domain stats: %w", err)
	}
	defer func() { _ = rows.Close() }()

	stats := make(map[string]domain.SenderDomainStats)
	for rows.Next() {
		var name string
		var one domain.SenderDomainStats
		if err := rows.Scan(&name, &one.Sent, &one.Delivered, &one.Deferred, &one.Bounced); err != nil {
			return nil, fmt.Errorf("failed to read a sender domain's stats: %w", err)
		}
		stats[name] = one
	}
	return stats, rows.Err()
}

// PoolUsers returns every broadcast not yet finished and every automation not deleted that has
// a sender pool, with the ids of the senders in it. Both are one pass over a table that holds
// a workspace's few hundred broadcasts and automations, each row read for the pools its JSON
// carries; a row with none yields nothing.
func (r *SenderDomainRepository) PoolUsers(ctx context.Context, workspaceID string) ([]domain.SenderPoolUser, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	rows, err := db.QueryContext(ctx, `
		SELECT 'broadcast' AS kind, b.id, b.name, pool_sender ->> 'sender_id' AS sender_id
		FROM broadcasts b
		CROSS JOIN LATERAL jsonb_array_elements(
			CASE WHEN jsonb_typeof(b.test_settings -> 'variations') = 'array'
				THEN b.test_settings -> 'variations' ELSE '[]'::jsonb END) AS v
		CROSS JOIN LATERAL jsonb_array_elements(
			CASE WHEN jsonb_typeof(v -> 'sender_pool' -> 'senders') = 'array'
				THEN v -> 'sender_pool' -> 'senders' ELSE '[]'::jsonb END) AS pool_sender
		WHERE b.status NOT IN ('processed', 'cancelled', 'failed')
		UNION ALL
		SELECT 'automation' AS kind, a.id, a.name, pool_sender ->> 'sender_id' AS sender_id
		FROM automations a
		CROSS JOIN LATERAL jsonb_array_elements(
			CASE WHEN jsonb_typeof(a.nodes) = 'array' THEN a.nodes ELSE '[]'::jsonb END) AS n
		CROSS JOIN LATERAL jsonb_array_elements(
			CASE WHEN jsonb_typeof(n -> 'config' -> 'sender_pool' -> 'senders') = 'array'
				THEN n -> 'config' -> 'sender_pool' -> 'senders' ELSE '[]'::jsonb END) AS pool_sender
		WHERE a.deleted_at IS NULL AND n ->> 'type' = 'email'
		ORDER BY 1, 3, 2
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to read the sender pools: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var users []domain.SenderPoolUser
	for rows.Next() {
		var kind, id, name string
		var senderID sql.NullString
		if err := rows.Scan(&kind, &id, &name, &senderID); err != nil {
			return nil, fmt.Errorf("failed to read a sender pool: %w", err)
		}
		if !senderID.Valid || senderID.String == "" {
			continue
		}
		if n := len(users); n > 0 && users[n-1].Kind == kind && users[n-1].ID == id {
			users[n-1].SenderIDs = append(users[n-1].SenderIDs, senderID.String)
			continue
		}
		users = append(users, domain.SenderPoolUser{Kind: kind, ID: id, Name: name, SenderIDs: []string{senderID.String}})
	}
	return users, rows.Err()
}

// SendTimesSince returns, for each of the domains given, when its messages were sent from
// the given moment on, oldest first, with the destination group each message's recipient
// belongs to: what the destination throttle starts a domain's day from after a restart, and
// its pairs' days too - a provider limit holds a share of the day per group, so the seed needs
// the group each send went to, not only the time. The group is the reading
// DestinationGroupOf makes of the recipient, in Go where the reading lives.
//
// What it counts, and where that differs from what the throttle charged. The throttle holds one
// place for every time a queue row was handed to the provider, at that moment. message_history
// holds one row for each message, dated by its first attempt (the row's sent_at is moved by a
// retry only when the attempt it records failed and the message is sent again: then it is the
// send that went out). This reads the messages of the queue (a broadcast's or an automation's, as the
// throttle only ever sees those; transactional or any other direct send is not a place it
// held), one place for each, by the domain of the From address its channel options carry (the
// same reading the worker makes: senderDomainOfSQL). The two agree for a message sent at its
// first attempt, which is nearly all of them. They differ in three ways, none of which the
// existing data can settle, a per-attempt ledger being what it would take:
//   - a message attempted more than once (a provider failure that was retried, an attempt the
//     provider refused for its pace and gave back) held one place a try in the throttle and
//     holds one here, dated by the first try (by the send that went out, when the earlier tries
//     failed): after a restart a domain can send as many more than its cap as the day's extra
//     tries were, and a retried message's place frees up a little early;
//   - a row the worker settled without handing it to the provider (skipped at send time, its
//     sender refused) has a history row and held no place: the seed holds one the throttle did
//     not, which can only make the domain send less after a restart, never more;
//   - a send cut by a shutdown, or a pace refusal on a row with no history yet, held a place and
//     has no row, like the extra tries.
//
// The bound, then: after a restart a domain can send over its cap by the number of extra tries
// (and uncounted refusals) it made in the last 24 hours, which for a domain with no retry that
// day is none; and it can send under its cap by the number of rows the worker settled unsent,
// which is the safe side. The throttle itself, once running, counts every try exactly. A read
// that fails makes the domain wait.
// The sent_at index carries the range, and only the rows of the named domains come back, at most
// what their caps let through in a day.
func (r *SenderDomainRepository) SendTimesSince(ctx context.Context, workspaceID string, domains []string, since time.Time) (map[string]domain.DomainSends, error) {
	times := make(map[string]domain.DomainSends, len(domains))
	if len(domains) == 0 {
		return times, nil
	}
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	lowered := make([]string, len(domains))
	for i, name := range domains {
		lowered[i] = domain.NormalizeSenderDomain(name)
	}

	rows, err := db.QueryContext(ctx, `
		SELECT `+senderDomainOfSQL("channel_options->>'from_address'")+` AS sender_domain, contact_email, sent_at,
			COALESCE((channel_options->>'unchecked_first')::boolean, false)
		FROM message_history
		WHERE sent_at >= $1
			AND channel = 'email'
			AND (broadcast_id IS NOT NULL OR automation_id IS NOT NULL)
			AND `+senderDomainOfSQL("channel_options->>'from_address'")+` = ANY($2)
		ORDER BY sent_at
	`, since, pq.Array(lowered))
	if err != nil {
		return nil, fmt.Errorf("failed to read the sender domain sends: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var name, contact string
		var sentAt time.Time
		var unchecked bool
		if err := rows.Scan(&name, &contact, &sentAt, &unchecked); err != nil {
			return nil, fmt.Errorf("failed to read a sender domain send: %w", err)
		}
		group := domain.DestinationGroupOf(contact)
		sends := times[name]
		if sends.ByGroup == nil {
			sends.ByGroup = map[domain.DestinationGroup][]time.Time{}
		}
		sends.ByGroup[group] = append(sends.ByGroup[group], sentAt)
		if unchecked {
			sends.UncheckedFirst = append(sends.UncheckedFirst, sentAt)
		}
		times[name] = sends
	}
	return times, rows.Err()
}

// UncheckedShareCounts reads, in one query for every sender domain, the numbers the page's
// unchecked share shows: what the domain sent from the given moment on (the same messages
// SendCountsSince counts), how many of those were first emails to people without a good check
// (channel_options.unchecked_first, written at the send), and how many waiting emails carry the
// mark (a row waiting as CountWaitingForIntegration counts it).
func (r *SenderDomainRepository) UncheckedShareCounts(ctx context.Context, workspaceID string, since time.Time) (map[string]domain.UncheckedShareCounts, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	rows, err := db.QueryContext(ctx, `
		WITH sent AS (
			SELECT sender_domain, COUNT(*) AS sent, COUNT(*) FILTER (WHERE unchecked) AS unchecked
			FROM (
				SELECT `+senderDomainOfSQL("channel_options->>'from_address'")+` AS sender_domain,
					COALESCE((channel_options->>'unchecked_first')::boolean, false) AS unchecked
				FROM message_history
				WHERE sent_at >= $1
					AND channel = 'email'
					AND (broadcast_id IS NOT NULL OR automation_id IS NOT NULL)
				OFFSET 0
			) sends
			GROUP BY sender_domain
		), waiting AS (
			SELECT sender_domain, COUNT(*) AS waiting
			FROM email_queue
			WHERE unchecked_first
				AND ((status = 'pending' AND attempts < max_attempts)
					OR (status = 'failed' AND next_retry_at IS NOT NULL))
			GROUP BY sender_domain
		)
		SELECT COALESCE(sent.sender_domain, waiting.sender_domain), COALESCE(sent.sent, 0),
			COALESCE(sent.unchecked, 0), COALESCE(waiting.waiting, 0)
		FROM sent FULL JOIN waiting ON waiting.sender_domain = sent.sender_domain
	`, since)
	if err != nil {
		return nil, fmt.Errorf("failed to read the unchecked share counts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	counts := make(map[string]domain.UncheckedShareCounts)
	for rows.Next() {
		var name string
		var one domain.UncheckedShareCounts
		if err := rows.Scan(&name, &one.Sent24h, &one.Unchecked24h, &one.Waiting); err != nil {
			return nil, fmt.Errorf("failed to read a domain's unchecked share counts: %w", err)
		}
		counts[name] = one
	}
	return counts, rows.Err()
}

// SendCountsSince returns how many messages each of the domains given sent from the given moment
// on: SendTimesSince's reading (the queue's messages, by the domain of the From address their
// channel options carry, across every integration) as one COUNT for each domain instead of one row
// for each message, which is all the pool pick asks. A domain that sent nothing is absent from the
// answer. The sent_at index carries the range, and the database counts what it filters, so what
// comes back is as many numbers as there are domains asked about, never as many rows as the caps
// let through in a day. The OFFSET 0 keeps the From domain, a regular expression over the stored
// address, to one evaluation per message of the window: without it the planner folds the inner
// select into the outer one and evaluates the expression again for the filter and the grouping.
func (r *SenderDomainRepository) SendCountsSince(ctx context.Context, workspaceID string, domains []string, since time.Time) (map[string]int, error) {
	counts := make(map[string]int, len(domains))
	if len(domains) == 0 {
		return counts, nil
	}
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	lowered := make([]string, len(domains))
	for i, name := range domains {
		lowered[i] = domain.NormalizeSenderDomain(name)
	}

	rows, err := db.QueryContext(ctx, `
		SELECT sender_domain, COUNT(*)
		FROM (
			SELECT `+senderDomainOfSQL("channel_options->>'from_address'")+` AS sender_domain
			FROM message_history
			WHERE sent_at >= $1
				AND channel = 'email'
				AND (broadcast_id IS NOT NULL OR automation_id IS NOT NULL)
			OFFSET 0
		) sends
		WHERE sender_domain = ANY($2)
		GROUP BY sender_domain
	`, since, pq.Array(lowered))
	if err != nil {
		return nil, fmt.Errorf("failed to count the sender domain sends: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var name string
		var count int
		if err := rows.Scan(&name, &count); err != nil {
			return nil, fmt.Errorf("failed to read a sender domain's send count: %w", err)
		}
		counts[name] = count
	}
	return counts, rows.Err()
}
