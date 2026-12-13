package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

// EmailQueueRepository implements domain.EmailQueueRepository
type EmailQueueRepository struct {
	workspaceRepo domain.WorkspaceRepository
	db            *sql.DB // Used for testing with sqlmock
}

// NewEmailQueueRepository creates a new EmailQueueRepository using workspace repository
func NewEmailQueueRepository(workspaceRepo domain.WorkspaceRepository) domain.EmailQueueRepository {
	return &EmailQueueRepository{
		workspaceRepo: workspaceRepo,
	}
}

// NewEmailQueueRepositoryWithDB creates a new EmailQueueRepository with a direct DB connection (for testing)
func NewEmailQueueRepositoryWithDB(db *sql.DB) domain.EmailQueueRepository {
	return &EmailQueueRepository{
		db: db,
	}
}

// getDB returns the database connection for a workspace
func (r *EmailQueueRepository) getDB(ctx context.Context, workspaceID string) (*sql.DB, error) {
	if r.db != nil {
		return r.db, nil
	}
	return r.workspaceRepo.GetConnection(ctx, workspaceID)
}

// psql is a Squirrel StatementBuilder configured for PostgreSQL
var emailQueuePsql = sq.StatementBuilder.PlaceholderFormat(sq.Dollar)

// Enqueue adds emails to the queue
func (r *EmailQueueRepository) Enqueue(ctx context.Context, workspaceID string, entries []*domain.EmailQueueEntry) error {
	if len(entries) == 0 {
		return nil
	}

	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get database connection: %w", err)
	}

	// Use a transaction for batch insert
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback()

	if err := r.EnqueueTx(ctx, tx, entries); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	return nil
}

// EnqueueAdvancingSenderPools adds emails to the queue and moves the sequential sender pools they
// took turns from, in one transaction, so a batch is queued exactly when its turns are taken. Each
// move applies only while the pool is still at the position the batch read, and a pool that is
// elsewhere, or whose row is gone, refuses the batch with domain.ErrSenderPoolPositionMoved: a
// missing row is never taken for a pool at 0 and started over.
//
// The moves run before the rows are inserted, so that a batch that finds a pool moved fails on the
// cursor row's lock and check, before it has written the HTML of its emails to be rolled back.
//   - A batch that read 0 inserts the pool's row if there is none, and moves it only if it is at 0.
//   - A batch that read a position above 0 only updates the row that is there, and only at that position.
func (r *EmailQueueRepository) EnqueueAdvancingSenderPools(ctx context.Context, workspaceID string, entries []*domain.EmailQueueEntry, moves []domain.SenderPoolMove) error {
	if len(moves) == 0 {
		return r.Enqueue(ctx, workspaceID, entries)
	}

	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get database connection: %w", err)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback()

	for _, move := range moves {
		if move.By <= 0 {
			continue
		}
		if move.From < 0 {
			return fmt.Errorf("cannot move sender pool %s from %d", move.Scope, move.From)
		}
		var result sql.Result
		if move.From == 0 {
			result, err = tx.ExecContext(ctx, `
				INSERT INTO sender_pool_cursors (scope, position, updated_at)
				VALUES ($1, $2::bigint, NOW())
				ON CONFLICT (scope) DO UPDATE
				SET position = sender_pool_cursors.position + EXCLUDED.position, updated_at = NOW()
				WHERE sender_pool_cursors.position = 0
			`, move.Scope, move.By)
		} else {
			result, err = tx.ExecContext(ctx, `
				UPDATE sender_pool_cursors
				SET position = position + $3::bigint, updated_at = NOW()
				WHERE scope = $1 AND position = $2::bigint
			`, move.Scope, move.From, move.By)
		}
		if err != nil {
			return fmt.Errorf("failed to advance sender pool position: %w", err)
		}
		moved, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("failed to advance sender pool position: %w", err)
		}
		if moved == 0 {
			return fmt.Errorf("%w: %s is no longer at %d", domain.ErrSenderPoolPositionMoved, move.Scope, move.From)
		}
	}

	if err := r.EnqueueTx(ctx, tx, entries); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}
	return nil
}

// EnqueueTx adds emails to the queue within an existing transaction
func (r *EmailQueueRepository) EnqueueTx(ctx context.Context, tx *sql.Tx, entries []*domain.EmailQueueEntry) error {
	if len(entries) == 0 {
		return nil
	}

	now := time.Now().UTC()

	// The mark of the unchecked share, for every entry that asks for it, in one query.
	if err := markUncheckedFirst(ctx, tx, entries, now); err != nil {
		return err
	}

	insertBuilder := emailQueuePsql.
		Insert("email_queue").
		Columns(
			"id", "status", "priority", "source_type", "source_id",
			"integration_id", "provider_kind", "contact_email", "message_id",
			"template_id", "payload", "unchecked_first", "attempts", "max_attempts",
			"created_at", "updated_at",
		)

	for _, entry := range entries {
		// Generate ID if not set
		if entry.ID == "" {
			entry.ID = uuid.New().String()
		}

		// Set defaults
		if entry.Status == "" {
			entry.Status = domain.EmailQueueStatusPending
		}
		if entry.Priority == 0 {
			entry.Priority = domain.EmailQueuePriorityMarketing
		}
		if entry.MaxAttempts == 0 {
			entry.MaxAttempts = 3
		}

		entry.CreatedAt = now
		entry.UpdatedAt = now

		payloadJSON, err := json.Marshal(entry.Payload)
		if err != nil {
			return fmt.Errorf("failed to marshal payload: %w", err)
		}

		insertBuilder = insertBuilder.Values(
			entry.ID, entry.Status, entry.Priority, entry.SourceType, entry.SourceID,
			entry.IntegrationID, entry.ProviderKind, entry.ContactEmail, entry.MessageID,
			entry.TemplateID, payloadJSON, entry.UncheckedFirst, entry.Attempts, entry.MaxAttempts,
			entry.CreatedAt, entry.UpdatedAt,
		)
	}

	query, args, err := insertBuilder.ToSql()
	if err != nil {
		return fmt.Errorf("failed to build query: %w", err)
	}

	_, err = tx.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("failed to insert queue entries: %w", err)
	}

	return nil
}

// The three ways a row is due for the worker. Each matches one index
// (idx_email_queue_pending, idx_email_queue_retry, idx_email_queue_integration), so a
// branch can be read in order and stop at its limit; ORed in one WHERE, they made
// PostgreSQL sort the whole backlog on every fetch.
//
// The attempt guard on the pending branch is a backstop. An entry that has spent
// its budget should never be 'pending', but anything that put it there would
// otherwise hand it straight back to the worker and mail someone the campaign has
// already reported as failed.
//
// Stuck processing rows (over 2 minutes) are recovered after a worker crash.
const (
	emailQueueDuePending      = `status = 'pending' AND attempts < max_attempts AND (next_retry_at IS NULL OR next_retry_at <= NOW())`
	emailQueueDueRetry        = `status = 'failed' AND attempts < max_attempts AND next_retry_at <= NOW()`
	emailQueueStuckProcessing = `status = 'processing' AND updated_at < NOW() - INTERVAL '2 minutes'`
)

var (
	// emailQueueDueKinds are the ways a row can be due: one fetch branch each.
	emailQueueDueKinds = []string{emailQueueDuePending, emailQueueDueRetry, emailQueueStuckProcessing}

	// emailQueueDue is any of them: what the fetches recheck under the lock and what
	// a claim requires, so the branches, the recheck and the claim cannot drift apart.
	emailQueueDue = `((` + strings.Join(emailQueueDueKinds, `) OR (`) + `))`
)

// emailQueueEntryColumns is every column the due branches read of a row, sender_domain and
// the unchecked_first mark included: the branches' WHERE filters on it, and the outer WHERE of dueRowsSQL repeats
// the filter against the union the branches feed, which can only name a column its rows
// carry.
const emailQueueEntryColumns = `id, status, priority, source_type, source_id, integration_id, provider_kind,
		       contact_email, message_id, template_id, payload, sender_domain, unchecked_first, attempts, max_attempts,
		       last_error, next_retry_at, created_at, updated_at, processed_at`

// emailQueueDueBranchNames are the names of the candidate scans of dueRowsSQL, one
// per eligibility kind, in the order of emailQueueDueKinds.
var emailQueueDueBranchNames = []string{"due_pending", "due_retry", "due_stuck"}

// dueRowsSQL selects up to $2 due rows that match filter, oldest first within
// priority. Each branch reads its own index in order and stops at its limit.
//
// The lock is taken on the candidate scan itself: FOR UPDATE SKIP LOCKED sits in each
// branch, above its sort and below its limit, so a branch skips the rows another
// instance's statement holds at the head of its index and keeps reading until it has
// its limit of unlocked rows. The rows another instance is sending, or that a slow
// transaction of anyone's holds at the head, therefore do not shorten — let alone
// empty — the round, and the rows behind them are fetched. Without this, the inner
// limit picked the candidates before the outer SKIP LOCKED skipped the locked ones,
// so one instance's fetch while another's was out made the batch a head shorter, and
// a head held by a longer transaction made it empty. The locks are taken by the one
// statement, so they end with it, exactly one round long.
//
// The branches select the rows' own columns, not just their ids: the lock is where
// the latest version of a row is read (a row another transaction updated and
// committed after this statement's snapshot is re-checked on that committed version),
// and an outer re-select by id read the snapshot's stale version back — the worker
// was handed a row that no longer existed as returned. With the columns flowing from
// the branches themselves, what the fetch returns is what it locked.
//
// The lock bound: each branch locks at most $2 rows, and the three branches are
// disjoint by status (a row is pending, failed or processing, never two), so the
// statement locks at most 3·$2 rows — fewer whenever a status has fewer due rows
// than the limit, which is the steady state, where the pending branch alone fills
// the round. Locking only the rows the outer pick keeps is not on offer: it would
// mean taking the locks after the branches' limits instead of inside them, which is
// the shape that let a locked head empty the round. The locks last exactly the one
// statement either way.
//
// The outer WHERE repeats the conditions so the branches, the outer select and the
// claim (markAsProcessingSQL) cannot drift apart.
func dueRowsSQL(filter string) string {
	branches := make([]string, len(emailQueueDueKinds))
	unions := make([]string, len(emailQueueDueKinds))
	for i, due := range emailQueueDueKinds {
		name := emailQueueDueBranchNames[i]
		branches[i] = name + ` AS (
			SELECT ` + emailQueueEntryColumns + `
			FROM email_queue
			WHERE (` + filter + `) AND (` + due + `)
			ORDER BY priority ASC, created_at ASC
			LIMIT $2
			FOR UPDATE SKIP LOCKED
		)`
		unions[i] = `SELECT ` + emailQueueEntryColumns + ` FROM ` + name
	}
	return `
	WITH ` + strings.Join(branches, `,
	`) + `
	SELECT ` + emailQueueEntryColumns + `
	FROM (
		` + strings.Join(unions, `
		UNION ALL
		`) + `
	) AS due_rows
	WHERE (` + filter + `) AND ` + emailQueueDue + `
	ORDER BY priority ASC, created_at ASC
	LIMIT $2
`
}

var (
	fetchPendingForIntegrationSQL = dueRowsSQL(`integration_id = $1`)
	// Without rows of unknown integrations, each branch reads its whole status, which
	// is why the worker runs it about once a minute per workspace rather than on every
	// round.
	fetchPendingOrphansSQL = dueRowsSQL(`integration_id <> ALL($1)`)

	// A row is claimed only while the fetch would return it. Another instance can fail
	// a row between this instance's fetch and its claim; without the conditions, the
	// row would be sent again at once, before its retry date or after it was given up. The
	// integration is the one the row was fetched for: an instance that fetched it, then waited
	// for its turn while another moved the row to the integration that owns its From, must
	// not claim it as its own.
	markAsProcessingSQL = `
		UPDATE email_queue
		SET status = 'processing', updated_at = NOW(), attempts = attempts + 1
		WHERE id = $1 AND integration_id = $2 AND ` + emailQueueDue + `
	`
)

// FetchPendingForIntegration returns up to limit due rows of one integration, ordered
// by priority (lower = higher priority), then creation time
func (r *EmailQueueRepository) FetchPendingForIntegration(ctx context.Context, workspaceID string, integrationID string, limit int) ([]*domain.EmailQueueEntry, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}

	rows, err := db.QueryContext(ctx, fetchPendingForIntegrationSQL, integrationID, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to query pending emails: %w", err)
	}
	return scanEmailQueueEntries(rows)
}

// recipientDomainSQL is the mail domain of a row's recipient in lower case, read the way
// domain.DestinationGroupOf reads it: after the last "@" of the address.
const recipientDomainSQL = `COALESCE(lower(substring(btrim(contact_email) from '@([^@]*)$')), '')`

// excludedGroupsFilter is the filter of the rows of one integration that are not addressed
// to any of the excluded destination groups, with the patterns it binds from $3 on. The
// patterns are the ones domain.DestinationGroupOf matches with, so the rows left out are
// the rows the worker would hold back; "other" is every row no other group claims.
func excludedGroupsFilter(excluded []domain.DestinationGroup) (string, []interface{}) {
	wanted := make(map[domain.DestinationGroup]bool, len(excluded))
	for _, group := range excluded {
		wanted[group] = true
	}

	var args []interface{}
	placeholders := map[domain.DestinationGroup]string{}
	for _, group := range domain.DestinationGroups {
		if group == domain.DestinationGroupOther || !(wanted[group] || wanted[domain.DestinationGroupOther]) {
			continue
		}
		args = append(args, domain.DestinationDomainPattern(group))
		placeholders[group] = fmt.Sprintf("$%d", len(args)+2)
	}

	var conditions []string
	for _, group := range domain.DestinationGroups {
		if !wanted[group] {
			continue
		}
		if group != domain.DestinationGroupOther {
			conditions = append(conditions, recipientDomainSQL+" ~ "+placeholders[group])
			continue
		}
		var claimed []string
		for _, known := range domain.DestinationGroups {
			if placeholder, ok := placeholders[known]; ok {
				claimed = append(claimed, recipientDomainSQL+" ~ "+placeholder)
			}
		}
		conditions = append(conditions, "NOT ("+strings.Join(claimed, " OR ")+")")
	}
	if len(conditions) == 0 {
		return `integration_id = $1`, nil
	}
	return `integration_id = $1 AND NOT (` + strings.Join(conditions, " OR ") + `)`, args
}

// FetchPendingForIntegrationExcludingGroups returns up to limit due rows of one
// integration, as FetchPendingForIntegration does, leaving out the rows addressed to the
// excluded destination groups
func (r *EmailQueueRepository) FetchPendingForIntegrationExcludingGroups(ctx context.Context, workspaceID string, integrationID string, limit int, excluded []domain.DestinationGroup) ([]*domain.EmailQueueEntry, error) {
	filter, patterns := excludedGroupsFilter(excluded)
	if len(patterns) == 0 && filter == `integration_id = $1` {
		return r.FetchPendingForIntegration(ctx, workspaceID, integrationID, limit)
	}

	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}

	args := append([]interface{}{integrationID, limit}, patterns...)
	rows, err := db.QueryContext(ctx, dueRowsSQL(filter), args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query pending emails: %w", err)
	}
	return scanEmailQueueEntries(rows)
}

// senderDomainSQL is the mail domain of a queue row's From address: the column
// email_queue.sender_domain (schema.EmailQueueSenderDomainColumn), generated from the payload by the one reading
// every other place uses (senderDomainOfSQL). Before it, every filter of a fetch read
// the domain out of the payload — a regular expression over 10 kB for every waiting row,
// 1.3 s at 60,000 rows for each integration, each round — and read the payload itself
// (TOAST) wherever the WHERE said it. Now the domain is in the row, computed once at
// write time by the generation; a WHERE that names it detoasts nothing.
var senderDomainSQL = `sender_domain`

// excludedFilter is excludedGroupsFilter that also leaves out the rows sent from the
// excluded sender domains, bound as one array after the group patterns.
func excludedFilter(excludedGroups []domain.DestinationGroup, excludedSenderDomains []string) (string, []interface{}) {
	filter, args := excludedGroupsFilter(excludedGroups)
	if len(excludedSenderDomains) == 0 {
		return filter, args
	}
	lowered := make([]string, len(excludedSenderDomains))
	for i, name := range excludedSenderDomains {
		lowered[i] = domain.NormalizeSenderDomain(name)
	}
	args = append(args, pq.Array(lowered))
	return filter + fmt.Sprintf(` AND %s <> ALL($%d)`, senderDomainSQL, len(args)+2), args
}

// FetchPendingForIntegrationExcludingSenderDomains returns up to limit due rows of one
// integration, as FetchPendingForIntegrationExcludingGroups does, also leaving out the
// rows whose From address is on one of the excluded sender domains.
func (r *EmailQueueRepository) FetchPendingForIntegrationExcludingSenderDomains(ctx context.Context, workspaceID string, integrationID string, limit int, excludedGroups []domain.DestinationGroup, excludedSenderDomains []string) ([]*domain.EmailQueueEntry, error) {
	if len(excludedSenderDomains) == 0 {
		return r.FetchPendingForIntegrationExcludingGroups(ctx, workspaceID, integrationID, limit, excludedGroups)
	}
	filter, args := excludedFilter(excludedGroups, excludedSenderDomains)

	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}

	rows, err := db.QueryContext(ctx, dueRowsSQL(filter), append([]interface{}{integrationID, limit}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("failed to query pending emails: %w", err)
	}
	return scanEmailQueueEntries(rows)
}

// campaignRefArrays are the kinds and the ids of campaigns as two arrays of one length, so that a
// row's (source_type, source_id) is matched as the pair it is.
func campaignRefArrays(refs []domain.CampaignRef) (interface{}, interface{}) {
	kinds, ids := make([]string, len(refs)), make([]string, len(refs))
	for i, ref := range refs {
		kinds[i], ids[i] = ref.Kind, ref.ID
	}
	return pq.Array(kinds), pq.Array(ids)
}

// senderDomainArray is sender domains as one array, never NULL: "= ANY(NULL)" is neither true nor
// false, and a row it decides would be neither fetched nor left out on purpose.
func senderDomainArray(names []string) interface{} {
	normalised := make([]string, len(names))
	for i, name := range names {
		normalised[i] = domain.NormalizeSenderDomain(name)
	}
	return pq.Array(normalised)
}

// nightPauseExclusion is the SQL that leaves the rows the night pause holds out of a fetch,
// appended to the filter the other exclusions built, with its own arguments. It is
// domain.NightPauseInForce as a statement, level by level:
//
//	the campaign has a rule of its own -> held when that rule holds now
//	else the sender's domain has one   -> held when that one holds now
//	else                               -> held when the workspace's holds now
//
// It is always the whole statement, whatever the filter names: an earlier version left out the parts
// with nothing in them, and the "no rule of its own" that was left standing alone held every such
// campaign all day. While no domain has a rule, the workspace answers for every sender and the payload
// is not read: that is the usual night, and reading it for each waiting row is most of the cost. Once
// one has, a row with no From address is left to the worker's per-row check: the SQL cannot see the
// domain its sender resolves to.
//
// args hold the placeholders from $3 on ($1 is the integration and $2 the limit), as in every filter
// the fetch builds.
func nightPauseExclusion(night *domain.NightPauseFetchFilter, filter string, args []interface{}) (string, []interface{}) {
	pausedKinds, pausedIDs := campaignRefArrays(night.CampaignsPaused)
	ownKinds, ownIDs := campaignRefArrays(night.CampaignsOwn)
	first := len(args) + 3
	args = append(args, pausedKinds, pausedIDs, ownKinds, ownIDs,
		senderDomainArray(night.DomainsPaused), senderDomainArray(night.DomainsOwn), night.WorkspacePaused)
	campaignIn := func(kinds int) string {
		return fmt.Sprintf(`(source_type::text, source_id::text) IN (SELECT kind, id FROM unnest($%d::text[], $%d::text[]) AS campaign(kind, id))`, kinds, kinds+1)
	}
	return filter + fmt.Sprintf(` AND NOT (CASE
		WHEN %s THEN %s
		WHEN CARDINALITY($%d::text[]) = 0 THEN $%d::boolean
		ELSE (SELECT CASE
				WHEN sender.domain = '' THEN FALSE
				WHEN sender.domain = ANY($%d::text[]) THEN sender.domain = ANY($%d::text[])
				ELSE $%d::boolean END
			FROM (SELECT %s AS domain OFFSET 0) AS sender) END)`,
		campaignIn(first+2), campaignIn(first),
		first+5, first+6,
		first+5, first+4, first+6,
		senderDomainSQL), args
}

// classPairsExclusion is the filter that leaves the rows of full (sender domain, class)
// pairs out of a fetch: a warming domain's share of its day, or of its pacing window, for
// one class is spent, so that class's rows of that domain cannot go until the day slides.
// They are left out as the pair they are - never the class of every domain, whose rows
// from other domains may still go, and never the whole domain, whose rows of other
// classes still can - because the pair's rows are the oldest of the queue's for that class
// and, left in, they would fill each batch ahead of the rows that may go. The domain is the
// column the queue stores (sender_domain, the domain of the payload's From address). A
// class is today a destination group, read as the pattern domain.DestinationDomainPattern
// matches, the same patterns as the groups' exclusion, so the worker and the SQL cannot
// disagree about which group a row belongs to - "other" is what no known pattern claims.
// The unchecked class (domain.ShareClassUncheckedFirst) is the mark on the row,
// unchecked_first: "sender_domain = $x AND unchecked_first". A class of another kind adds its
// own condition in classCondition. Every value is bound, never interpolated.
func classPairsExclusion(pairs []domain.FullClassPair, filter string, args []interface{}) (string, []interface{}) {
	if len(pairs) == 0 {
		return filter, args
	}
	// The patterns of the known groups, bound once for every pair that needs them.
	patterns := map[domain.DestinationGroup]int{}
	bindPattern := func(group domain.DestinationGroup) int {
		if at, ok := patterns[group]; ok {
			return at
		}
		args = append(args, domain.DestinationDomainPattern(group))
		at := len(args) + 2
		patterns[group] = at
		return at
	}
	// classCondition is the SQL that says a row is in the class, "" for a class it does not know.
	classCondition := func(class domain.ShareClass) string {
		if class == domain.ShareClassUncheckedFirst {
			// The mark on the row: the first emails to people without a good check, which the
			// worker wrote when they were queued. The domain's checked mail is not marked.
			return "unchecked_first"
		}
		group := domain.DestinationGroup(class)
		if !group.IsValid() {
			return ""
		}
		if group != domain.DestinationGroupOther {
			return fmt.Sprintf("%s ~ $%d", recipientDomainSQL, bindPattern(group))
		}
		// "other": the row's recipient belongs to no known group, so it is inside the class
		// only when none of their patterns claims it.
		var claimed []string
		for _, known := range domain.DestinationGroups {
			if known == domain.DestinationGroupOther {
				continue
			}
			claimed = append(claimed, fmt.Sprintf("%s ~ $%d", recipientDomainSQL, bindPattern(known)))
		}
		return "NOT (" + strings.Join(claimed, " OR ") + ")"
	}
	var conditions []string
	for _, pair := range pairs {
		condition := classCondition(pair.Class)
		if condition == "" {
			continue
		}
		args = append(args, domain.NormalizeSenderDomain(pair.Domain))
		conditions = append(conditions, fmt.Sprintf("(sender_domain = $%d AND %s)", len(args)+2, condition))
	}
	if len(conditions) == 0 {
		return filter, args
	}
	return filter + " AND NOT (" + strings.Join(conditions, " OR ") + ")", args
}

// FetchPendingForIntegrationWithNightPause is FetchPendingForIntegrationExcludingSenderDomains
// that also leaves out the rows the night pause holds: the ones of a campaign paused by its
// own rule, and the ones of a campaign with no rule of its own whose sender domain's answer
// (that domain's own rule, else the workspace's) is paused. They stay queued as they are,
// due; leaving them out of the fetch is what keeps a paused campaign's rows from filling
// every batch ahead of the ones that may go. The fullClassPairs it is given, each a (sender
// domain, destination group) pair whose provider share of a warming domain's day is
// spent, leave their rows out the same way, as pairs.
func (r *EmailQueueRepository) FetchPendingForIntegrationWithNightPause(ctx context.Context, workspaceID string, integrationID string, limit int, excludedGroups []domain.DestinationGroup, excludedSenderDomains []string, fullClassPairs []domain.FullClassPair, night *domain.NightPauseFetchFilter) ([]*domain.EmailQueueEntry, error) {
	if night.Empty() && len(fullClassPairs) == 0 {
		return r.FetchPendingForIntegrationExcludingSenderDomains(ctx, workspaceID, integrationID, limit, excludedGroups, excludedSenderDomains)
	}
	filter, args := excludedFilter(excludedGroups, excludedSenderDomains)
	filter, args = classPairsExclusion(fullClassPairs, filter, args)
	if !night.Empty() {
		filter, args = nightPauseExclusion(night, filter, args)
	}

	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}

	rows, err := db.QueryContext(ctx, dueRowsSQL(filter), append([]interface{}{integrationID, limit}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("failed to query pending emails: %w", err)
	}
	return scanEmailQueueEntries(rows)
}

// FetchPendingOrphans returns up to limit due rows whose integration is not in
// integrationIDs
func (r *EmailQueueRepository) FetchPendingOrphans(ctx context.Context, workspaceID string, integrationIDs []string, limit int) ([]*domain.EmailQueueEntry, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}

	// pq.Array(nil) is NULL, and integration_id <> ALL(NULL) matches nothing: a
	// workspace whose email integrations were all deleted would keep its rows forever.
	if integrationIDs == nil {
		integrationIDs = []string{}
	}

	rows, err := db.QueryContext(ctx, fetchPendingOrphansSQL, pq.Array(integrationIDs), limit)
	if err != nil {
		return nil, fmt.Errorf("failed to query orphaned emails: %w", err)
	}
	return scanEmailQueueEntries(rows)
}

// CountDue: see the interface.
func (r *EmailQueueRepository) CountDue(ctx context.Context, workspaceID string) (int, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get database connection: %w", err)
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM email_queue WHERE (`+emailQueueDuePending+`) OR (`+emailQueueDueRetry+`)`).Scan(&n); err != nil {
		return 0, fmt.Errorf("failed to count the due emails: %w", err)
	}
	return n, nil
}

// CampaignsWithQueuedRows answers, in one query for all the campaigns given, which of
// them still have rows waiting in the queue: pending, processing, or failed with a retry
// to come. A processed broadcast with such rows still sends them, so its own settings
// still matter.
func (r *EmailQueueRepository) CampaignsWithQueuedRows(ctx context.Context, workspaceID string, campaigns []domain.CampaignRef) (map[domain.CampaignRef]bool, error) {
	waiting := make(map[domain.CampaignRef]bool, len(campaigns))
	if len(campaigns) == 0 {
		return waiting, nil
	}
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}

	values := make([]string, 0, len(campaigns))
	args := make([]interface{}, 0, len(campaigns)*2)
	for i, ref := range campaigns {
		args = append(args, ref.Kind, ref.ID)
		values = append(values, fmt.Sprintf("($%d::varchar, $%d::varchar)", i*2+1, i*2+2))
	}
	query := fmt.Sprintf(`SELECT DISTINCT source_type, source_id FROM email_queue
		WHERE (source_type, source_id) IN (VALUES %s)
		AND (status IN ($%d, $%d) OR (status = $%d AND attempts < max_attempts))`,
		strings.Join(values, ", "), len(args)+1, len(args)+2, len(args)+3)
	args = append(args,
		domain.EmailQueueStatusPending, domain.EmailQueueStatusProcessing, domain.EmailQueueStatusFailed)

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query the campaigns' queued rows: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var ref domain.CampaignRef
		if err := rows.Scan(&ref.Kind, &ref.ID); err != nil {
			return nil, fmt.Errorf("failed to read a campaign with queued rows: %w", err)
		}
		waiting[ref] = true
	}
	return waiting, rows.Err()
}

// scanEmailQueueEntries reads every row and closes rows
func scanEmailQueueEntries(rows *sql.Rows) ([]*domain.EmailQueueEntry, error) {
	defer rows.Close()

	var entries []*domain.EmailQueueEntry
	for rows.Next() {
		entry, err := scanEmailQueueEntry(rows)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating rows: %w", err)
	}

	return entries, nil
}

// MarkAsProcessing atomically marks an entry as processing, while it is still queued on
// integrationID
func (r *EmailQueueRepository) MarkAsProcessing(ctx context.Context, workspaceID string, id string, integrationID string) error {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get database connection: %w", err)
	}

	result, err := db.ExecContext(ctx, markAsProcessingSQL, id, integrationID)
	if err != nil {
		return fmt.Errorf("failed to mark email as processing: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}

	if rowsAffected == 0 {
		return fmt.Errorf("email not found, already processing, not due, or no longer queued on %s: %s", integrationID, id)
	}

	return nil
}

// MarkAsSent deletes the entry after successful send
// (entries are removed immediately rather than kept with a "sent" status)
func (r *EmailQueueRepository) MarkAsSent(ctx context.Context, workspaceID string, id string) error {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get database connection: %w", err)
	}

	query := `DELETE FROM email_queue WHERE id = $1`

	_, err = db.ExecContext(ctx, query, id)
	if err != nil {
		return fmt.Errorf("failed to delete sent email: %w", err)
	}

	return nil
}

// MarkAsFailed marks an entry as failed and schedules retry
func (r *EmailQueueRepository) MarkAsFailed(ctx context.Context, workspaceID string, id string, errorMsg string, nextRetryAt *time.Time) error {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get database connection: %w", err)
	}

	now := time.Now().UTC()
	query := `
		UPDATE email_queue
		SET status = 'failed', updated_at = $2, last_error = $3, next_retry_at = $4
		WHERE id = $1
	`

	_, err = db.ExecContext(ctx, query, id, now, errorMsg, nextRetryAt)
	if err != nil {
		return fmt.Errorf("failed to mark email as failed: %w", err)
	}

	return nil
}

// releaseThrottledSQL gives a row back after the provider refused its send for the
// sending pace. The attempt the claim counted is returned, and the row is due at once,
// in its place in the queue. The count is kept below max_attempts: a row reclaimed from
// stuck processing can be one over it after its claim, and a pending row at
// max_attempts is neither fetched nor finished.
const releaseThrottledSQL = `
		UPDATE email_queue
		SET status = 'pending',
		    attempts = LEAST(GREATEST(attempts - 1, 0), GREATEST(max_attempts - 1, 0)),
		    next_retry_at = NULL,
		    last_error = $2,
		    updated_at = NOW()
		WHERE id = $1 AND status = 'processing'
	`

// ReleaseThrottled gives back a row whose send the provider refused for its pace. A row
// that is no longer processing is left alone.
func (r *EmailQueueRepository) ReleaseThrottled(ctx context.Context, workspaceID string, id string, errorMsg string) error {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get database connection: %w", err)
	}

	if _, err := db.ExecContext(ctx, releaseThrottledSQL, id, errorMsg); err != nil {
		return fmt.Errorf("failed to release throttled email: %w", err)
	}

	return nil
}

// rebindToIntegrationSQL moves a claimed row to the integration that owns its From. The row
// goes back to pending and is due at once; the attempt its claim counted is returned, and the
// count is kept below max_attempts as releaseThrottledSQL keeps it. The provider kind and the
// payload's rate limit are the target's: the row describes the integration it is queued on. A
// row that is no longer processing on the integration it was claimed on, because a retry or
// another instance moved it meanwhile, is left as it is.
const rebindToIntegrationSQL = `
		UPDATE email_queue
		SET status = 'pending',
		    attempts = LEAST(GREATEST(attempts - 1, 0), GREATEST(max_attempts - 1, 0)),
		    next_retry_at = NULL,
		    integration_id = $3,
		    provider_kind = $4,
		    payload = jsonb_set(payload, '{rate_limit_per_minute}', to_jsonb($5::int))
		        || CASE WHEN $6::text <> '' THEN jsonb_build_object('resolved_sender_id', $6::text) ELSE '{}'::jsonb END
		        || CASE WHEN $6::text <> '' AND COALESCE(payload->>'sender_id', '') <> ''
		                THEN jsonb_build_object('sender_id', $6::text) ELSE '{}'::jsonb END,
		    updated_at = NOW()
		WHERE id = $1 AND status = 'processing' AND integration_id = $2
	`

// releaseClaimSQL gives back a row the worker claimed on an integration and will not send, as
// releaseThrottledSQL does for a row the provider refused for its pace, but only while the row
// is still the claim of that integration: a row another instance has moved or claimed since
// is not ours to put back. $4 is when the row is due again: NULL is at once, a time is the
// backoff of a release whose cause is likely to last (the due-pending fetch honours it).
const releaseClaimSQL = `
		UPDATE email_queue
		SET status = 'pending',
		    attempts = LEAST(GREATEST(attempts - 1, 0), GREATEST(max_attempts - 1, 0)),
		    next_retry_at = $4::timestamptz,
		    last_error = $3,
		    updated_at = NOW()
		WHERE id = $1 AND status = 'processing' AND integration_id = $2
	`

// moveAsideSQL is releaseClaimSQL for a row the worker could neither send nor settle: it also
// writes how many times the row has been moved aside into its payload ($5), which is where the
// count lives, so it needs no column and survives a restart. A revived row starts again at
// zero (resetTerminallyFailedBySourceSQL drops the key).
const moveAsideSQL = `
		UPDATE email_queue
		SET status = 'pending',
		    attempts = LEAST(GREATEST(attempts - 1, 0), GREATEST(max_attempts - 1, 0)),
		    next_retry_at = $4::timestamptz,
		    last_error = $3,
		    payload = jsonb_set(payload, '{moved_aside}', to_jsonb($5::int)),
		    updated_at = NOW()
		WHERE id = $1 AND status = 'processing' AND integration_id = $2
	`

// MoveAside gives back a claimed row that could be neither sent nor settled, due again at retryAt,
// and records how many times it has been moved aside. See moveAsideSQL.
func (r *EmailQueueRepository) MoveAside(ctx context.Context, workspaceID string, id string, integrationID string, errorMsg string, retryAt time.Time, times int) error {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get database connection: %w", err)
	}

	if _, err := db.ExecContext(ctx, moveAsideSQL, id, integrationID, errorMsg, retryAt.UTC(), times); err != nil {
		return fmt.Errorf("failed to move the email aside: %w", err)
	}

	return nil
}

// ReleaseClaim gives back a claimed row that will not be sent, due again at once. See releaseClaimSQL.
func (r *EmailQueueRepository) ReleaseClaim(ctx context.Context, workspaceID string, id string, integrationID string, errorMsg string) error {
	return r.releaseClaim(ctx, workspaceID, id, integrationID, errorMsg, nil)
}

// ReleaseClaimUntil gives back a claimed row that will not be sent, due again at retryAt. See
// releaseClaimSQL.
func (r *EmailQueueRepository) ReleaseClaimUntil(ctx context.Context, workspaceID string, id string, integrationID string, errorMsg string, retryAt time.Time) error {
	retryAt = retryAt.UTC()
	return r.releaseClaim(ctx, workspaceID, id, integrationID, errorMsg, &retryAt)
}

func (r *EmailQueueRepository) releaseClaim(ctx context.Context, workspaceID string, id string, integrationID string, errorMsg string, retryAt *time.Time) error {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get database connection: %w", err)
	}

	if _, err := db.ExecContext(ctx, releaseClaimSQL, id, integrationID, errorMsg, retryAt); err != nil {
		return fmt.Errorf("failed to release claimed email: %w", err)
	}

	return nil
}

// RebindToIntegration moves a claimed row to the integration that owns its From. See
// rebindToIntegrationSQL; the answer says whether the row was moved.
func (r *EmailQueueRepository) RebindToIntegration(ctx context.Context, workspaceID string, id string, fromIntegrationID string, toIntegrationID string, providerKind domain.EmailProviderKind, rateLimitPerMinute int, senderID string) (bool, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return false, fmt.Errorf("failed to get database connection: %w", err)
	}

	result, err := db.ExecContext(ctx, rebindToIntegrationSQL, id, fromIntegrationID, toIntegrationID, providerKind, rateLimitPerMinute, senderID)
	if err != nil {
		return false, fmt.Errorf("failed to rebind email to its sender's integration: %w", err)
	}
	moved, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("failed to get rows affected: %w", err)
	}
	return moved > 0, nil
}

// Delete removes a queue entry (used when max retries exhausted)
func (r *EmailQueueRepository) Delete(ctx context.Context, workspaceID string, entryID string) error {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get database connection: %w", err)
	}

	_, err = db.ExecContext(ctx, `DELETE FROM email_queue WHERE id = $1`, entryID)
	if err != nil {
		return fmt.Errorf("failed to delete queue entry: %w", err)
	}

	return nil
}

// ListActiveSourcesByIntegration returns the sources still riding on one integration.
// Covered by idx_email_queue_integration (integration_id, status).
func (r *EmailQueueRepository) ListActiveSourcesByIntegration(ctx context.Context, workspaceID string, sourceType domain.EmailQueueSourceType, integrationID string) ([]string, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}

	// 'paused' is excluded on purpose: a source already stopped needs nothing done
	// to it, and including it would make a flapping breaker rewrite its pause reason.
	query := `
		SELECT DISTINCT source_id
		FROM email_queue
		WHERE source_type = $1 AND integration_id = $2
		  AND status IN ('pending', 'processing', 'failed')
	`

	rows, err := db.QueryContext(ctx, query, sourceType, integrationID)
	if err != nil {
		return nil, fmt.Errorf("failed to list active sources by integration: %w", err)
	}
	defer rows.Close()

	var sourceIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("failed to scan source id: %w", err)
		}
		sourceIDs = append(sourceIDs, id)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating source ids: %w", err)
	}

	return sourceIDs, nil
}

// CountWaitingForIntegration counts the rows of one integration that are waiting for
// it: pending and not out of attempts, or failed with a retry still to come — the mail
// a switched-off integration is holding. Covered by idx_email_queue_integration.
func (r *EmailQueueRepository) CountWaitingForIntegration(ctx context.Context, workspaceID string, integrationID string) (int64, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get database connection: %w", err)
	}

	// The two halves of what the worker's fetch calls due, without the dates: a row
	// waiting for a retry that is not due yet is waiting all the same.
	query := `
		SELECT COUNT(*)
		FROM email_queue
		WHERE integration_id = $1
		  AND ((status = 'pending' AND attempts < max_attempts)
		       OR (status = 'failed' AND next_retry_at IS NOT NULL))
	`

	var count int64
	if err := db.QueryRowContext(ctx, query, integrationID).Scan(&count); err != nil {
		return 0, fmt.Errorf("failed to count waiting entries for integration: %w", err)
	}
	return count, nil
}

// CountWaitingByIntegration is CountWaitingForIntegration for several integrations of the
// workspace at once, as one grouped count: the integrations' ids with the number of their
// rows that are waiting. An integration with nothing waiting is not a key. It asks for the
// integrations by id, so that it is idx_email_queue_integration (integration_id, status) it
// reads, never the whole queue.
func (r *EmailQueueRepository) CountWaitingByIntegration(ctx context.Context, workspaceID string, integrationIDs []string) (map[string]int64, error) {
	counts := make(map[string]int64)
	if len(integrationIDs) == 0 {
		return counts, nil
	}
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}

	query := `
		SELECT integration_id, COUNT(*)
		FROM email_queue
		WHERE integration_id = ANY($1)
		  AND ((status = 'pending' AND attempts < max_attempts)
		       OR (status = 'failed' AND next_retry_at IS NOT NULL))
		GROUP BY integration_id
	`

	rows, err := db.QueryContext(ctx, query, pq.Array(integrationIDs))
	if err != nil {
		return nil, fmt.Errorf("failed to count waiting entries by integration: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var integrationID string
		var count int64
		if err := rows.Scan(&integrationID, &count); err != nil {
			return nil, fmt.Errorf("failed to scan waiting count: %w", err)
		}
		counts[integrationID] = count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating waiting counts: %w", err)
	}
	return counts, nil
}

// MarkAsPermanentlyFailed records that an entry has spent every attempt.
// The row stays: deleting it was what made the recipient unrecoverable and left the
// broadcast reading as complete. processed_at is stamped here — this is its first
// writer — because the retention sweep needs to know when the entry was given up on.
func (r *EmailQueueRepository) MarkAsPermanentlyFailed(ctx context.Context, workspaceID string, entryID string, errorMsg string) error {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get database connection: %w", err)
	}

	query := `
		UPDATE email_queue
		SET status = 'failed',
		    last_error = $2,
		    next_retry_at = NULL,
		    processed_at = NOW(),
		    updated_at = NOW()
		WHERE id = $1
	`

	if _, err := db.ExecContext(ctx, query, entryID, errorMsg); err != nil {
		return fmt.Errorf("failed to mark entry as permanently failed: %w", err)
	}

	return nil
}

// ListTerminallyFailedRoutes groups the entries a source gave up on by how they were queued:
// the integration, the sender recorded and the one chosen, the template and the From. The
// groups are few, and the payloads, which hold the compiled emails, are never read out.
func (r *EmailQueueRepository) ListTerminallyFailedRoutes(ctx context.Context, workspaceID string, sourceType domain.EmailQueueSourceType, sourceID string) ([]domain.EmailQueueRetryRoute, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}

	query := `
		SELECT integration_id,
		       COALESCE(payload->>'resolved_sender_id', ''),
		       COALESCE(payload->>'sender_id', ''),
		       template_id,
		       COALESCE(payload->>'from_address', ''),
		       COUNT(*)
		FROM email_queue
		WHERE source_type = $1 AND source_id = $2
		  AND status = 'failed' AND next_retry_at IS NULL
		GROUP BY 1, 2, 3, 4, 5
		ORDER BY 1, 2, 3, 4, 5
	`

	rows, err := db.QueryContext(ctx, query, sourceType, sourceID)
	if err != nil {
		return nil, fmt.Errorf("failed to list terminally failed routes: %w", err)
	}
	defer rows.Close()

	var routes []domain.EmailQueueRetryRoute
	for rows.Next() {
		var route domain.EmailQueueRetryRoute
		if err := rows.Scan(&route.IntegrationID, &route.ResolvedSenderID, &route.SenderID, &route.TemplateID, &route.FromAddress, &route.Count); err != nil {
			return nil, fmt.Errorf("failed to scan terminally failed route: %w", err)
		}
		routes = append(routes, route)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating terminally failed routes: %w", err)
	}
	return routes, nil
}

// resetTerminallyFailedBySourceSQL requeues the abandoned rows of the groups that have a target. The
// rows take the target's provider kind and rate limit with them, since they describe the
// integration a row is queued on; a group handed in without them (the caller did not say) keeps
// what its rows carry.
const resetTerminallyFailedBySourceSQL = `
		UPDATE email_queue AS q
		SET status = 'pending',
		    attempts = 0,
		    next_retry_at = NULL,
		    last_error = NULL,
		    processed_at = NULL,
		    integration_id = r.target_integration_id,
		    provider_kind = CASE WHEN r.target_provider_kind <> '' THEN r.target_provider_kind ELSE q.provider_kind END,
		    payload = ((CASE WHEN r.target_rate_limit_per_minute > 0
		                     THEN jsonb_set(q.payload, '{rate_limit_per_minute}', to_jsonb(r.target_rate_limit_per_minute))
		                     ELSE q.payload END)
		        || CASE WHEN r.target_sender_id <> '' THEN jsonb_build_object('resolved_sender_id', r.target_sender_id) ELSE '{}'::jsonb END
		        || CASE WHEN r.target_sender_id <> '' AND COALESCE(q.payload->>'sender_id', '') <> ''
		                THEN jsonb_build_object('sender_id', r.target_sender_id) ELSE '{}'::jsonb END)
		        - 'moved_aside',
		    updated_at = NOW()
		FROM jsonb_to_recordset($3::jsonb) AS r(
		    integration_id text, resolved_sender_id text, sender_id text,
		    template_id text, from_address text, target_integration_id text,
		    target_provider_kind text, target_rate_limit_per_minute int, target_sender_id text)
		WHERE q.source_type = $1 AND q.source_id = $2
		  AND q.status = 'failed' AND q.next_retry_at IS NULL
		  AND q.integration_id = r.integration_id
		  AND COALESCE(q.payload->>'resolved_sender_id', '') = r.resolved_sender_id
		  AND COALESCE(q.payload->>'sender_id', '') = r.sender_id
		  AND q.template_id = r.template_id
		  AND COALESCE(q.payload->>'from_address', '') = r.from_address
		  AND r.target_integration_id <> ''
	`

// ResetTerminallyFailedBySource requeues the entries a source gave up on, each group on the
// integration its target names. An entry belongs to a group when it matches all five of the
// group's fields, which is how ListTerminallyFailedRoutes grouped it; an entry of a group with
// no target, or of no group handed in, is left as it is.
func (r *EmailQueueRepository) ResetTerminallyFailedBySource(ctx context.Context, workspaceID string, sourceType domain.EmailQueueSourceType, sourceID string, routes []domain.EmailQueueRetryRoute) (int64, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get database connection: %w", err)
	}

	targeted := make([]domain.EmailQueueRetryRoute, 0, len(routes))
	for _, route := range routes {
		if route.TargetIntegrationID != "" {
			targeted = append(targeted, route)
		}
	}
	if len(targeted) == 0 {
		return 0, nil
	}
	routesJSON, err := json.Marshal(targeted)
	if err != nil {
		return 0, fmt.Errorf("failed to encode routes: %w", err)
	}

	query := resetTerminallyFailedBySourceSQL

	result, err := db.ExecContext(ctx, query, sourceType, sourceID, string(routesJSON))
	if err != nil {
		return 0, fmt.Errorf("failed to requeue terminally failed entries: %w", err)
	}

	return result.RowsAffected()
}

// DeleteTerminallyFailedOlderThan sweeps abandoned entries past the retention window.
func (r *EmailQueueRepository) DeleteTerminallyFailedOlderThan(ctx context.Context, workspaceID string, days int) (int64, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get database connection: %w", err)
	}

	query := `
		DELETE FROM email_queue
		WHERE status = 'failed'
		  AND next_retry_at IS NULL
		  AND processed_at IS NOT NULL
		  AND processed_at < NOW() - make_interval(days => $1)
	`

	result, err := db.ExecContext(ctx, query, days)
	if err != nil {
		return 0, fmt.Errorf("failed to delete expired terminally failed entries: %w", err)
	}

	return result.RowsAffected()
}

// GetStats returns queue statistics for a workspace
func (r *EmailQueueRepository) GetStats(ctx context.Context, workspaceID string) (*domain.EmailQueueStats, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}

	// Note: sent entries are deleted immediately, so we don't track them in stats
	query := `
		SELECT
			COALESCE(SUM(CASE WHEN status = 'pending' THEN 1 ELSE 0 END), 0) as pending,
			COALESCE(SUM(CASE WHEN status = 'processing' THEN 1 ELSE 0 END), 0) as processing,
			COALESCE(SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END), 0) as failed
		FROM email_queue
	`

	var stats domain.EmailQueueStats
	err = db.QueryRowContext(ctx, query).Scan(
		&stats.Pending, &stats.Processing, &stats.Failed,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to get queue stats: %w", err)
	}

	return &stats, nil
}

// GetBySourceID retrieves queue entries by source type and ID
func (r *EmailQueueRepository) GetBySourceID(ctx context.Context, workspaceID string, sourceType domain.EmailQueueSourceType, sourceID string) ([]*domain.EmailQueueEntry, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}

	query := `
		SELECT ` + emailQueueEntryColumns + `
		FROM email_queue
		WHERE source_type = $1 AND source_id = $2
		ORDER BY created_at ASC
	`

	rows, err := db.QueryContext(ctx, query, sourceType, sourceID)
	if err != nil {
		return nil, fmt.Errorf("failed to query by source: %w", err)
	}
	defer rows.Close()

	var entries []*domain.EmailQueueEntry
	for rows.Next() {
		entry, err := scanEmailQueueEntry(rows)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}

	return entries, rows.Err()
}

// GetBySourceAndContactQuery is the statement GetBySourceAndContact runs. It is exported so that
// the integration test can EXPLAIN exactly this text against a real Postgres and prove that
// idx_email_queue_automation_contact (v51; partial on source_type = 'automation', over
// source_id and contact_email) serves it: change the filter here and that test fails until the
// index's predicate is changed with it.
const GetBySourceAndContactQuery = `
		SELECT ` + emailQueueEntryColumns + `
		FROM email_queue
		WHERE source_type = $1 AND source_id = $2 AND contact_email = $3
		ORDER BY created_at ASC
	`

// GetBySourceAndContact returns the source's queue rows addressed to one contact: what a
// delay step asks about when it waits for the journey's emails to leave the queue. Served
// by idx_email_queue_automation_contact (v51), which reaches the contact's rows of one
// automation directly; before it, idx_email_queue_source ended at (source_type, source_id,
// status), so the lookup read every queued row of the automation to find one contact's. The
// planner only uses that partial index when it can prove source_type = 'automation' from the
// parameter, which the driver's per-execution (custom) plan does. The payload is not read, so
// only the row's own columns are populated.
func (r *EmailQueueRepository) GetBySourceAndContact(ctx context.Context, workspaceID string, sourceType domain.EmailQueueSourceType, sourceID string, contactEmail string) ([]*domain.EmailQueueEntry, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}

	rows, err := db.QueryContext(ctx, GetBySourceAndContactQuery, sourceType, sourceID, contactEmail)
	if err != nil {
		return nil, fmt.Errorf("failed to query by source and contact: %w", err)
	}
	defer rows.Close()

	var entries []*domain.EmailQueueEntry
	for rows.Next() {
		entry, err := scanEmailQueueEntry(rows)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}

	return entries, rows.Err()
}

// GetSenderPoolPosition returns the position of a sequential sender pool, which is the number of
// picks made from it so far, 0 for a pool that has made none.
func (r *EmailQueueRepository) GetSenderPoolPosition(ctx context.Context, workspaceID, scope string) (int64, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get database connection: %w", err)
	}

	var position int64
	err = db.QueryRowContext(ctx, `SELECT position FROM sender_pool_cursors WHERE scope = $1`, scope).Scan(&position)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("failed to read sender pool position: %w", err)
	}
	return position, nil
}

// AdvanceSenderPoolPosition moves the position of a sequential sender pool on by `by` and returns
// where it stood before, which is the first of the `by` positions the caller now holds. It is one
// statement, so callers running at once, in this process or another, never hold the same position.
func (r *EmailQueueRepository) AdvanceSenderPoolPosition(ctx context.Context, workspaceID, scope string, by int64) (int64, error) {
	if by < 0 {
		return 0, fmt.Errorf("cannot move a sender pool position back by %d", -by)
	}
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get database connection: %w", err)
	}

	var before int64
	err = db.QueryRowContext(ctx, `
		INSERT INTO sender_pool_cursors (scope, position, updated_at)
		VALUES ($1, $2::bigint, NOW())
		ON CONFLICT (scope) DO UPDATE
		SET position = sender_pool_cursors.position + EXCLUDED.position, updated_at = NOW()
		RETURNING position - $2::bigint
	`, scope, by).Scan(&before)
	if err != nil {
		return 0, fmt.Errorf("failed to advance sender pool position: %w", err)
	}
	return before, nil
}

// CountBySourceAndStatus counts entries by source and status
func (r *EmailQueueRepository) CountBySourceAndStatus(ctx context.Context, workspaceID string, sourceType domain.EmailQueueSourceType, sourceID string, status domain.EmailQueueStatus) (int64, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get database connection: %w", err)
	}

	query := `
		SELECT COUNT(*)
		FROM email_queue
		WHERE source_type = $1 AND source_id = $2 AND status = $3
	`

	var count int64
	err = db.QueryRowContext(ctx, query, sourceType, sourceID, status).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("failed to count by source and status: %w", err)
	}

	return count, nil
}

// GetSourceCounts breaks a source's rows down by what each one is waiting on.
// Covered by idx_email_queue_source (source_type, source_id, status).
func (r *EmailQueueRepository) GetSourceCounts(ctx context.Context, workspaceID string, sourceType domain.EmailQueueSourceType, sourceID string) (*domain.EmailQueueSourceCounts, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}

	// 'failed' splits on next_retry_at, not on the attempt count. A row that has been
	// given up on carries no retry date, and that is true whether it exhausted three
	// attempts or was refused once by a rejection there is no point repeating — a
	// mailbox that does not exist gets one attempt, and counting attempts would file
	// it under "still coming back".
	query := `
		SELECT
			COALESCE(SUM(CASE WHEN status = 'pending' THEN 1 ELSE 0 END), 0) AS pending,
			COALESCE(SUM(CASE WHEN status = 'processing' THEN 1 ELSE 0 END), 0) AS processing,
			COALESCE(SUM(CASE WHEN status = 'paused' THEN 1 ELSE 0 END), 0) AS paused,
			COALESCE(SUM(CASE WHEN status = 'failed' AND next_retry_at IS NOT NULL THEN 1 ELSE 0 END), 0) AS failed_retrying,
			COALESCE(SUM(CASE WHEN status = 'failed' AND next_retry_at IS NULL THEN 1 ELSE 0 END), 0) AS failed_terminal
		FROM email_queue
		WHERE source_type = $1 AND source_id = $2
	`

	counts := &domain.EmailQueueSourceCounts{}
	err = db.QueryRowContext(ctx, query, sourceType, sourceID).Scan(
		&counts.Pending, &counts.Processing, &counts.Paused,
		&counts.FailedRetrying, &counts.FailedTerminal,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to get source counts: %w", err)
	}

	return counts, nil
}

// emailQueueExecutor is satisfied by both *sql.DB and *sql.Tx.
type emailQueueExecutor interface {
	ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error)
}

// Pausing must not touch an entry that has already been given up on. Sweeping it
// into 'paused' would make it come back as 'pending' on resume, so a pause and a
// resume would silently retry recipients nobody asked to retry — and the count
// behind "Completed — N failed" would fall to zero on its own.
const pauseBySourceSQL = `
	UPDATE email_queue
	SET status = 'paused', updated_at = NOW()
	WHERE source_type = $1 AND source_id = $2
	  AND status IN ('pending', 'failed')
	  AND NOT (status = 'failed' AND next_retry_at IS NULL)
`

const resumeBySourceSQL = `
	UPDATE email_queue
	SET status = 'pending', next_retry_at = NULL, updated_at = NOW()
	WHERE source_type = $1 AND source_id = $2
	  AND status = 'paused'
`

const deleteBySourceSQL = `
	DELETE FROM email_queue
	WHERE source_type = $1 AND source_id = $2
	  AND status IN ('pending', 'failed', 'paused')
`

func execBySource(ctx context.Context, exec emailQueueExecutor, query string, sourceType domain.EmailQueueSourceType, sourceID string) (int64, error) {
	result, err := exec.ExecContext(ctx, query, sourceType, sourceID)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// PauseBySource marks pending/failed entries for a source as paused.
func (r *EmailQueueRepository) PauseBySource(ctx context.Context, workspaceID string, sourceType domain.EmailQueueSourceType, sourceID string) (int64, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get database connection: %w", err)
	}
	n, err := execBySource(ctx, db, pauseBySourceSQL, sourceType, sourceID)
	if err != nil {
		return 0, fmt.Errorf("failed to pause queue entries by source: %w", err)
	}
	return n, nil
}

// PauseBySourceTx is the transactional variant of PauseBySource.
func (r *EmailQueueRepository) PauseBySourceTx(ctx context.Context, tx *sql.Tx, sourceType domain.EmailQueueSourceType, sourceID string) (int64, error) {
	n, err := execBySource(ctx, tx, pauseBySourceSQL, sourceType, sourceID)
	if err != nil {
		return 0, fmt.Errorf("failed to pause queue entries by source: %w", err)
	}
	return n, nil
}

// ResumeBySource flips paused entries back to pending and clears next_retry_at.
func (r *EmailQueueRepository) ResumeBySource(ctx context.Context, workspaceID string, sourceType domain.EmailQueueSourceType, sourceID string) (int64, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get database connection: %w", err)
	}
	n, err := execBySource(ctx, db, resumeBySourceSQL, sourceType, sourceID)
	if err != nil {
		return 0, fmt.Errorf("failed to resume queue entries by source: %w", err)
	}
	return n, nil
}

// ResumeBySourceTx is the transactional variant of ResumeBySource.
func (r *EmailQueueRepository) ResumeBySourceTx(ctx context.Context, tx *sql.Tx, sourceType domain.EmailQueueSourceType, sourceID string) (int64, error) {
	n, err := execBySource(ctx, tx, resumeBySourceSQL, sourceType, sourceID)
	if err != nil {
		return 0, fmt.Errorf("failed to resume queue entries by source: %w", err)
	}
	return n, nil
}

// DeleteBySource deletes pending/failed/paused entries for a source.
func (r *EmailQueueRepository) DeleteBySource(ctx context.Context, workspaceID string, sourceType domain.EmailQueueSourceType, sourceID string) (int64, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get database connection: %w", err)
	}
	n, err := execBySource(ctx, db, deleteBySourceSQL, sourceType, sourceID)
	if err != nil {
		return 0, fmt.Errorf("failed to delete queue entries by source: %w", err)
	}
	return n, nil
}

// DeleteBySourceTx is the transactional variant of DeleteBySource.
func (r *EmailQueueRepository) DeleteBySourceTx(ctx context.Context, tx *sql.Tx, sourceType domain.EmailQueueSourceType, sourceID string) (int64, error) {
	n, err := execBySource(ctx, tx, deleteBySourceSQL, sourceType, sourceID)
	if err != nil {
		return 0, fmt.Errorf("failed to delete queue entries by source: %w", err)
	}
	return n, nil
}

// scanEmailQueueEntry scans a row into an EmailQueueEntry
func scanEmailQueueEntry(rows *sql.Rows) (*domain.EmailQueueEntry, error) {
	var entry domain.EmailQueueEntry
	var payloadJSON []byte
	var lastError sql.NullString
	var nextRetryAt sql.NullTime
	var processedAt sql.NullTime

	err := rows.Scan(
		&entry.ID, &entry.Status, &entry.Priority, &entry.SourceType, &entry.SourceID,
		&entry.IntegrationID, &entry.ProviderKind, &entry.ContactEmail, &entry.MessageID,
		&entry.TemplateID, &payloadJSON, &entry.SenderDomain, &entry.UncheckedFirst, &entry.Attempts, &entry.MaxAttempts,
		&lastError, &nextRetryAt, &entry.CreatedAt, &entry.UpdatedAt, &processedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to scan email queue entry: %w", err)
	}

	if lastError.Valid {
		entry.LastError = &lastError.String
	}
	if nextRetryAt.Valid {
		entry.NextRetryAt = &nextRetryAt.Time
	}
	if processedAt.Valid {
		entry.ProcessedAt = &processedAt.Time
	}

	if err := json.Unmarshal(payloadJSON, &entry.Payload); err != nil {
		return nil, fmt.Errorf("failed to unmarshal payload: %w", err)
	}

	return &entry, nil
}

const deleteForEmailSQL = `
	DELETE FROM email_queue
	WHERE contact_email = $1
`

// DeleteForEmail removes every queued email addressed to a contact.
//
// No status filter: see the interface doc for why 'processing' is included here
// but excluded from DeleteBySource.
func (r *EmailQueueRepository) DeleteForEmail(ctx context.Context, workspaceID string, email string) (int64, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get database connection: %w", err)
	}

	result, err := db.ExecContext(ctx, deleteForEmailSQL, email)
	if err != nil {
		return 0, fmt.Errorf("failed to delete queue entries for contact: %w", err)
	}
	return result.RowsAffected()
}
