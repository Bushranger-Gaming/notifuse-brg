package repository

// Real-PostgreSQL checks for the queue fetch. They run only when
// NOTIFUSE_TEST_PG_DSN names a PostgreSQL server the test may create databases on
// (for example postgres://postgres@localhost:5432/postgres?sslmode=disable) and are
// skipped otherwise, so the default test run stays hermetic. Each test makes its own
// database, builds the real workspace schema in it with database.
// InitializeWorkspaceDatabase, and drops it afterwards.
//
// What a mocked connection cannot show is what these pin: that the fetch skips the
// rows another instance's open transaction holds at the head of the queue and
// returns the due rows behind them, and that a queue the size of a real backlog
// still reads it through the status indexes.

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const emailQueueFetchPGWorkspace = "ws-queue-fetch"

// newEmailQueueFetchPG creates a scratch database with the real workspace schema and returns a
// queue repository wired to it, plus the database itself for the raw statements of the tests.
func newEmailQueueFetchPG(t *testing.T) (*EmailQueueRepository, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("NOTIFUSE_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("NOTIFUSE_TEST_PG_DSN is not set; skipping the real-PostgreSQL check")
	}

	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })

	name := fmt.Sprintf("email_queue_fetch_test_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE DATABASE " + name)
	require.NoError(t, err)
	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	parsed.Path = "/" + name
	db, err := sql.Open("postgres", parsed.String())
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)")
	})
	require.NoError(t, database.InitializeWorkspaceDatabase(db))

	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), gomock.Any()).Return(db, nil).AnyTimes()
	repo := NewEmailQueueRepository(workspaceRepo).(*EmailQueueRepository)
	return repo, db
}

// seedQueueRow inserts one due pending row of an integration, created at ago, with a
// payload the repository can unmarshal.
func seedQueueRow(t *testing.T, db *sql.DB, integrationID, id string, ago time.Duration) {
	t.Helper()
	_, err := db.Exec(`
		INSERT INTO email_queue
		(id, status, priority, source_type, source_id, integration_id, provider_kind,
		 contact_email, message_id, template_id, payload, attempts, max_attempts, created_at, updated_at)
		VALUES ($1, 'pending', $2, 'broadcast', 'source-1', $3, 'smtp',
		        'contact-' || $4 || '@example.com', $4, 'template-1', '{}'::jsonb, 0, 3, $5, $5)
	`, id, domain.EmailQueuePriorityMarketing, integrationID, id, time.Now().UTC().Add(-ago))
	require.NoError(t, err)
}

// lockQueueHead opens a transaction that holds the row locks of the due rows of an
// integration, up to n of them in the fetch's own order, for as long as the caller
// keeps it. It returns the transaction; rolling it back releases the rows untouched.
func lockQueueHead(t *testing.T, db *sql.DB, integrationID string, n int) *sql.Tx {
	t.Helper()
	tx, err := db.BeginTx(context.Background(), nil)
	require.NoError(t, err)
	rows, err := tx.Query(`
		SELECT id FROM email_queue
		WHERE integration_id = $1 AND status = 'pending'
		ORDER BY priority ASC, created_at ASC
		LIMIT $2
		FOR UPDATE
	`, integrationID, n)
	require.NoError(t, err)
	var locked []string
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		locked = append(locked, id)
	}
	require.NoError(t, rows.Err())
	rows.Close()
	require.Len(t, locked, n, "the queue head the test means to hold locked")
	t.Cleanup(func() { _ = tx.Rollback() })
	return tx
}

// TestEmailQueueFetchPassesRowsLockedAtTheHead pins the fetch a mocked connection
// cannot show: the head of the queue held by another instance's open transaction does
// not shorten the round. N rows at the head are locked; M due rows behind them are
// free; the fetch, sized for N+M, returns the M it can have — not an empty round while
// the rows behind wait.
func TestEmailQueueFetchPassesRowsLockedAtTheHead(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)
	ctx := context.Background()
	const integrationID = "integration-1"
	const limit = 3

	// The head: three due rows old enough to come first, another instance's
	// transaction claims them before our fetch.
	seedQueueRow(t, db, integrationID, "head-1", 3*time.Hour)
	seedQueueRow(t, db, integrationID, "head-2", 2*time.Hour)
	seedQueueRow(t, db, integrationID, "head-3", 1*time.Hour)
	// Behind them: four due rows that nothing holds.
	seedQueueRow(t, db, integrationID, "behind-1", 25*time.Minute)
	seedQueueRow(t, db, integrationID, "behind-2", 20*time.Minute)
	seedQueueRow(t, db, integrationID, "behind-3", 15*time.Minute)
	seedQueueRow(t, db, integrationID, "behind-4", 10*time.Minute)

	lockTx := lockQueueHead(t, db, integrationID, limit)

	entries, err := repo.FetchPendingForIntegration(ctx, emailQueueFetchPGWorkspace, integrationID, limit)
	require.NoError(t, err)
	require.Len(t, entries, limit, "the rows behind the locked head are due and free: the round is not short of them")
	assert.Equal(t, []string{"behind-1", "behind-2", "behind-3"},
		[]string{entries[0].ID, entries[1].ID, entries[2].ID}, "oldest first, and not the locked head")
	assert.Equal(t, domain.EmailQueueStatusPending, entries[0].Status)
	assert.Equal(t, 0, entries[0].Attempts, "the claim happens after the fetch, on the rows the fetch returned")

	// The rows the fetch returns can still be claimed: the fetch's own locks ended
	// with its statement, and the claim's re-check accepts them.
	require.NoError(t, repo.MarkAsProcessing(ctx, emailQueueFetchPGWorkspace, entries[0].ID, integrationID))
	var status string
	var attempts int
	require.NoError(t, db.QueryRow(`SELECT status, attempts FROM email_queue WHERE id = $1`, entries[0].ID).
		Scan(&status, &attempts))
	assert.Equal(t, string(domain.EmailQueueStatusProcessing), status)
	assert.Equal(t, 1, attempts)

	// Once the other instance's transaction goes away, the head is fetched again,
	// still first: the oldest rows went nowhere.
	require.NoError(t, lockTx.Rollback())
	entries, err = repo.FetchPendingForIntegration(ctx, emailQueueFetchPGWorkspace, integrationID, limit)
	require.NoError(t, err)
	require.Len(t, entries, limit)
	assert.Equal(t, []string{"head-1", "head-2", "head-3"},
		[]string{entries[0].ID, entries[1].ID, entries[2].ID}, "the head, oldest first, once its lock is gone")
}

// TestEmailQueueFetchKeepsThePriorityOrderAcrossLocks pins the order when the lock
// sits at the head of the highest priority: the round still reads by priority first,
// skipping only what the other instance holds.
func TestEmailQueueFetchKeepsThePriorityOrderAcrossLocks(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)
	ctx := context.Background()
	const integrationID = "integration-1"
	const limit = 2

	// One high-priority row at the head, held by another instance, and two marketing
	// rows behind it. The high-priority row must not be fetched around its lock.
	_, err := db.Exec(`
		INSERT INTO email_queue
		(id, status, priority, source_type, source_id, integration_id, provider_kind,
		 contact_email, message_id, template_id, payload, attempts, max_attempts, created_at, updated_at)
		VALUES ($1, 'pending', $2, 'broadcast', 'source-1', $3, 'smtp',
		        'high@example.com', $4, 'template-1', '{}'::jsonb, 0, 3, $5, $5)
	`, "high-held", domain.EmailQueuePriorityHigh, integrationID, "high-held", time.Now().UTC().Add(-time.Hour))
	require.NoError(t, err)
	seedQueueRow(t, db, integrationID, "marketing-1", 20*time.Minute)
	seedQueueRow(t, db, integrationID, "marketing-2", 10*time.Minute)

	// The other instance holds the one high-priority row at the head.
	lockQueueHead(t, db, integrationID, 1)

	// The other instance holds the one high-priority row: the round is the two
	// marketing rows behind it, in age order.
	entries, err := repo.FetchPendingForIntegration(ctx, emailQueueFetchPGWorkspace, integrationID, limit)
	require.NoError(t, err)
	require.Len(t, entries, 2)
	assert.Equal(t, []string{"marketing-1", "marketing-2"},
		[]string{entries[0].ID, entries[1].ID}, "priority first, then age, past the row held at the head")
}

// seedDueQueueRow inserts one due row of an integration in any of the three due
// statuses: a pending row needs no extra dates, a failed one a retry time already
// past, a processing one an updated_at more than two minutes old.
func seedDueQueueRow(t *testing.T, db *sql.DB, integrationID, id, status string, priority int, createdAgo time.Duration, attempts int) {
	t.Helper()
	created := time.Now().UTC().Add(-createdAgo)
	var nextRetry interface{}
	updated := created
	if status == "failed" {
		nextRetry = time.Now().UTC().Add(-time.Minute)
	}
	if status == "processing" {
		updated = time.Now().UTC().Add(-5 * time.Minute)
	}
	_, err := db.Exec(`
		INSERT INTO email_queue
		(id, status, priority, source_type, source_id, integration_id, provider_kind,
		 contact_email, message_id, template_id, payload, attempts, max_attempts,
		 next_retry_at, created_at, updated_at)
		VALUES ($1, $2, $3, 'broadcast', 'source-1', $4, 'smtp',
		        'contact-' || $5 || '@example.com', $5, 'template-1', '{}'::jsonb, $6, 3,
		        $7, $8, $9)
	`, id, status, priority, integrationID, id, attempts, nextRetry, created, updated)
	require.NoError(t, err)
}

// TestEmailQueueFetchOrdersTheThreeBranchesGlobally populates all three due kinds at
// once — pending, retry and stuck — and pins that one round still reads them as one
// queue: the global priority-then-age order across the branches, capped at the limit,
// with each row returned in the status it is due in.
func TestEmailQueueFetchOrdersTheThreeBranchesGlobally(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)
	ctx := context.Background()
	const integrationID = "integration-1"

	// Marketing priority, mixed ages: the stuck row is the oldest, then the retry
	// row, then two pending rows behind them.
	seedDueQueueRow(t, db, integrationID, "stuck-old", "processing", domain.EmailQueuePriorityMarketing, 4*time.Hour, 1)
	seedDueQueueRow(t, db, integrationID, "retry-old", "failed", domain.EmailQueuePriorityMarketing, 3*time.Hour, 1)
	seedDueQueueRow(t, db, integrationID, "pending-mid", "pending", domain.EmailQueuePriorityMarketing, 2*time.Hour, 0)
	seedDueQueueRow(t, db, integrationID, "pending-new", "pending", domain.EmailQueuePriorityMarketing, 1*time.Hour, 0)
	// A high-priority retry row, younger than all of them.
	seedDueQueueRow(t, db, integrationID, "retry-high", "failed", domain.EmailQueuePriorityHigh, 30*time.Minute, 1)

	// A round of three: the high-priority row first whatever its age, then the
	// oldest two of the rest, across the branches; the round is capped, so the two
	// pending rows behind wait for the next one.
	entries, err := repo.FetchPendingForIntegration(ctx, emailQueueFetchPGWorkspace, integrationID, 3)
	require.NoError(t, err)
	require.Len(t, entries, 3, "the round is capped at its limit")
	assert.Equal(t, []string{"retry-high", "stuck-old", "retry-old"},
		[]string{entries[0].ID, entries[1].ID, entries[2].ID},
		"priority first, then age, across the three due kinds")
	assert.Equal(t, domain.EmailQueueStatusFailed, entries[0].Status)
	assert.Equal(t, domain.EmailQueueStatusProcessing, entries[1].Status)
	assert.Equal(t, domain.EmailQueueStatusFailed, entries[2].Status)
}

// TestEmailQueueFetchReturnsTheRowTheLockSaw pins what a mocked connection cannot
// show: a row another transaction updates and commits after the fetch's statement
// took its snapshot but before its FOR UPDATE reaches the row — here, while the
// statement is still reading the backlog it sorts before it locks anything. The lock
// re-reads the committed version, and the columns the fetch returns must be that
// version's, not the snapshot's stale ones: the queue row the worker is handed is the
// one that exists when the round starts, not the one that existed a moment earlier.
func TestEmailQueueFetchReturnsTheRowTheLockSaw(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)
	ctx := context.Background()
	const integrationID = "integration-1"

	// A backlog big enough that the fetch's own scan and sort of it outlast the
	// update below: the branches read every due row of the integration before they
	// lock the first of them.
	_, err := db.Exec(`
		INSERT INTO email_queue
		(id, status, priority, source_type, source_id, integration_id, provider_kind,
		 contact_email, message_id, template_id, payload, attempts, max_attempts, created_at, updated_at)
		SELECT 'bulk-' || g, 'pending', $2, 'broadcast', 'source-1', $1, 'smtp',
		       'contact-' || g || '@example.com', 'msg-' || g, 'template-1', '{}'::jsonb, 0, 3,
		       NOW() - make_interval(mins => 60 + g), NOW() - make_interval(mins => 60 + g)
		FROM generate_series(1, 30000) g
	`, integrationID, domain.EmailQueuePriorityMarketing)
	require.NoError(t, err)
	_, err = db.Exec(`ANALYZE email_queue`)
	require.NoError(t, err)

	// The row the other transaction will move: the oldest of all, so it is the
	// first the branches lock once their sort is done.
	seedQueueRow(t, db, integrationID, "row-x", 10*time.Hour)

	// The interleave is a race the backlog makes wide, so it is run until it is
	// won: each attempt restores the row, starts a fetch under it, and moves the
	// row — priority only, nothing the branch's own conditions re-check — while
	// the fetch's statement is running.
	var sawLockedVersion bool
	for attempt := 0; attempt < 20 && !sawLockedVersion; attempt++ {
		_, err = db.Exec(`UPDATE email_queue SET priority = $1 WHERE id = 'row-x'`, domain.EmailQueuePriorityMarketing)
		require.NoError(t, err)

		fetched := make(chan []*domain.EmailQueueEntry, 1)
		fetchErr := make(chan error, 1)
		go func() {
			entries, err := repo.FetchPendingForIntegration(ctx, emailQueueFetchPGWorkspace, integrationID, 5)
			fetched <- entries
			fetchErr <- err
		}()

		// Wait until the fetch's statement is running, then commit the move under
		// it: after its snapshot, before its lock. The probe excludes its own
		// backend, whose query text also names the branches.
		require.Eventually(t, func() bool {
			var running bool
			err := db.QueryRow(`
				SELECT EXISTS (SELECT 1 FROM pg_stat_activity
				               WHERE state = 'active' AND pid <> pg_backend_pid()
				                 AND query LIKE '%due_pending%')
			`).Scan(&running)
			return err == nil && running
		}, 5*time.Second, time.Millisecond, "the fetch's statement is running")

		_, err = db.Exec(`UPDATE email_queue SET priority = $1 WHERE id = 'row-x'`, domain.EmailQueuePriorityHigh)
		require.NoError(t, err)

		entries := <-fetched
		require.NoError(t, <-fetchErr)
		if len(entries) > 0 && entries[0].ID == "row-x" &&
			entries[0].Priority == domain.EmailQueuePriorityHigh {
			sawLockedVersion = true
		}
		// Any other outcome — the row skipped because the update's own lock happened
		// to overlap the lock attempt, or the statement done before the commit — is
		// an attempt the interleave missed, not one it disproved: run it again.
	}
	require.True(t, sawLockedVersion,
		"the fetch never returned the row another transaction moved under it: every round handed the worker the snapshot's stale version")
}

// TestEmailQueueFetchExplainOnARealBacklog runs the fetch's own statement against a
// queue the size of a real one (60,000 due rows) and pins the plan: no branch may fall
// back to a sequential scan of the table — a fetch that locks a whole queue's worth of
// rows through a seq scan would hold the round's locks the whole scan long. Opt-in:
// NOTIFUSE_TEST_PG_EXPLAIN=1 (and NOTIFUSE_TEST_PG_DSN); it inserts 60k rows, so it
// takes a while, and it prints the plan with -v for the record.
func TestEmailQueueFetchExplainOnARealBacklog(t *testing.T) {
	if os.Getenv("NOTIFUSE_TEST_PG_EXPLAIN") != "1" {
		t.Skip("NOTIFUSE_TEST_PG_EXPLAIN=1 is not set; skipping the production-shaped plan check")
	}
	_, db := newEmailQueueFetchPG(t)
	const integrationID = "integration-explain"

	_, err := db.Exec(`
		INSERT INTO email_queue
		(id, status, priority, source_type, source_id, integration_id, provider_kind,
		 contact_email, message_id, template_id, payload, attempts, max_attempts, created_at, updated_at)
		SELECT 'row-' || g, 'pending', $2, 'broadcast', 'source-1', $1, 'smtp',
		       'contact-' || g || '@example.com', 'msg-' || g, 'template-1', '{}'::jsonb, 0, 3,
		       NOW() - make_interval(mins => g), NOW() - make_interval(mins => g)
		FROM generate_series(1, 60000) g
	`, integrationID, domain.EmailQueuePriorityMarketing)
	require.NoError(t, err)
	_, err = db.Exec(`ANALYZE email_queue`)
	require.NoError(t, err)

	rows, err := db.QueryContext(context.Background(), "EXPLAIN (ANALYZE, BUFFERS) "+fetchPendingForIntegrationSQL, integrationID, 200)
	require.NoError(t, err)
	defer rows.Close()

	var plan []string
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		plan = append(plan, line)
	}
	require.NoError(t, rows.Err())
	t.Log("the fetch's plan on a 60,000-row backlog:\n" + strings.Join(plan, "\n"))

	seqScans := 0
	indexReads := 0
	for _, line := range plan {
		if strings.Contains(line, "Seq Scan on email_queue") {
			seqScans++
		}
		if strings.Contains(line, "idx_email_queue_pending") || strings.Contains(line, "idx_email_queue_retry") || strings.Contains(line, "idx_email_queue_integration") {
			indexReads++
		}
	}
	assert.Zero(t, seqScans, "no branch of the fetch may read the queue table sequentially:\n%s", strings.Join(plan, "\n"))
	assert.NotZero(t, indexReads, "the fetch reads through the status indexes:\n%s", strings.Join(plan, "\n"))
}
