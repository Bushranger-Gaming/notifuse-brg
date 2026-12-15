package migrations

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
)

func TestV60Migration_Metadata(t *testing.T) {
	m := &V60Migration{}
	assert.Equal(t, 60.0, m.GetMajorVersion())
	assert.False(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	assert.NoError(t, m.UpdateSystem(context.Background(), &config.Config{}, nil))
}

func TestV60Migration_IsRegistered(t *testing.T) {
	migration, ok := GetRegisteredMigration(60.0)
	require.True(t, ok)
	assert.IsType(t, &V60Migration{}, migration)
}

// A minor bump above 60.0 changes no schema and must not fail this, so it pins a floor.
func TestV60Migration_IsReachableFromTheCodeVersion(t *testing.T) {
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, codeVersion, 60.0, "config.VERSION is %q: v60 is above it and never runs", config.VERSION)
}

func TestV60Migration_UpdateWorkspaceRunsEveryStatement(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	statements := v60WorkspaceStatements()
	require.Len(t, statements, 4)
	for _, statement := range statements {
		mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
	}
	mock.ExpectExec(`UPDATE email_queue q\s+SET unchecked_first = true`).WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 7))

	require.NoError(t, (&V60Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestV60Migration_IsIdempotent(t *testing.T) {
	for _, statement := range v60WorkspaceStatements() {
		if strings.HasPrefix(statement, "SET LOCAL lock_timeout") {
			continue
		}
		assert.Contains(t, statement, "ADD COLUMN IF NOT EXISTS", "every statement must be safe to run twice: %s", statement)
	}
	assert.Contains(t, v60MarkWaitingSQL, "WHERE NOT q.unchecked_first", "the marking only ever turns false into true")
}

func TestV60Migration_NamesTheWorkspaceWhenAStatementFails(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	mock.ExpectExec(`SET LOCAL lock_timeout`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`ALTER TABLE email_queue`).WillReturnError(fmt.Errorf("boom"))

	err = (&V60Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws-bad"}, db)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "ws-bad")
}

func TestV60Migration_NamesTheWorkspaceWhenTheMarkingFails(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	for range v60WorkspaceStatements() {
		mock.ExpectExec(`.`).WillReturnResult(sqlmock.NewResult(0, 0))
	}
	mock.ExpectExec(`UPDATE email_queue q`).WillReturnError(fmt.Errorf("boom"))

	err = (&V60Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws-bad"}, db)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "ws-bad")
	assert.Contains(t, err.Error(), "boom")
}

// migrationBeforeV60Database is a throwaway database in the shape the version before left it: the workspace schema without
// the two columns of v60.
func migrationBeforeV60Database(t *testing.T) *sql.DB {
	t.Helper()
	db := migrationDatabase(t, false)
	// A database before the migration of the record of changes has no record of changes: its triggers name the columns dropped here.
	dropSettingChangeTriggersForTest(t, db)
	_, err := db.Exec(`ALTER TABLE email_queue DROP COLUMN unchecked_first`)
	require.NoError(t, err)
	_, err = db.Exec(`ALTER TABLE sender_domains DROP COLUMN unchecked_share_pct`)
	require.NoError(t, err)
	return db
}

func v60QueueRow(t *testing.T, db *sql.DB, id, source, sourceID, email, status string) {
	t.Helper()
	_, err := db.Exec(`
		INSERT INTO email_queue
		(id, status, priority, source_type, source_id, integration_id, provider_kind,
		 contact_email, message_id, template_id, payload, attempts, max_attempts, created_at, updated_at)
		VALUES ($1, $5, 100, $2, $3, 'intg-1', 'smtp', $4, $1, 'tpl', '{"from_address": "news@mail.example.com"}'::jsonb, 0, 3, NOW(), NOW())`,
		id, source, sourceID, email, status)
	require.NoError(t, err)
}

// On a database as the version before left it, with emails already waiting: each gets the mark the definition gives it,
// the flows of a left-out category (Welcome, in any case) do not, a person with a good check or a
// delivery does not, and the migration runs twice. A fresh workspace gets the same two columns, to the letter.
func TestV60Migration_OnAQueueThatHasRows(t *testing.T) {
	db := migrationBeforeV60Database(t)
	ctx := context.Background()
	exec := func(query string, args ...interface{}) {
		t.Helper()
		_, err := db.Exec(query, args...)
		require.NoError(t, err)
	}
	exec(`INSERT INTO automations (id, workspace_id, name, status, trigger_config, nodes, created_at, updated_at, category)
		VALUES ('welcome-flow', 'ws', 'w', 'draft', '{}'::jsonb, '[]'::jsonb, NOW(), NOW(), '  WELCOME '),
		       ('cold-flow', 'ws', 'c', 'draft', '{}'::jsonb, '[]'::jsonb, NOW(), NOW(), 'Cold')`)
	exec(`INSERT INTO contacts (email, email_check_status) VALUES ('good@example.test', 'valid'), ('risky@example.test', 'risky')`)
	exec(`INSERT INTO contacts (email, email_check_status, email_check_reason) VALUES ('catchall@example.test', 'valid', 'accepts_all')`)
	exec(`INSERT INTO message_history (id, contact_email, template_id, template_version, channel, message_data, channel_options, sent_at, delivered_at)
		VALUES ('mh-1', 'delivered@example.test', 'tpl', 1, 'email', '{}'::jsonb, '{"integration_id":"ses"}'::jsonb, NOW() - interval '2 days', NOW() - interval '2 days')`)

	v60QueueRow(t, db, "broadcast-nobody", "broadcast", "b1", "nobody@example.test", "pending")
	v60QueueRow(t, db, "broadcast-risky", "broadcast", "b1", "risky@example.test", "pending")
	v60QueueRow(t, db, "broadcast-catchall", "broadcast", "b1", "catchall@example.test", "failed")
	v60QueueRow(t, db, "broadcast-good", "broadcast", "b1", "good@example.test", "pending")
	v60QueueRow(t, db, "broadcast-delivered", "broadcast", "b1", "delivered@example.test", "pending")
	v60QueueRow(t, db, "welcome-nobody", "automation", "welcome-flow", "nobody2@example.test", "pending")
	v60QueueRow(t, db, "cold-nobody", "automation", "cold-flow", "nobody3@example.test", "pending")
	v60QueueRow(t, db, "gone-flow-nobody", "automation", "no-such-flow", "nobody4@example.test", "pending")
	_, err := db.Exec(`UPDATE email_queue SET attempts = 3 WHERE id = 'broadcast-nobody'`)
	require.NoError(t, err)
	v60QueueRow(t, db, "given-up", "broadcast", "b1", "nobody5@example.test", "failed")
	_, err = db.Exec(`UPDATE email_queue SET attempts = 3 WHERE id = 'given-up'`)
	require.NoError(t, err)

	workspace := &domain.Workspace{ID: "ws"}
	migration := &V60Migration{}
	require.NoError(t, migration.UpdateWorkspace(ctx, &config.Config{}, workspace, db))
	require.NoError(t, migration.UpdateWorkspace(ctx, &config.Config{}, workspace, db), "the migration runs twice")

	marks := map[string]bool{}
	rows, err := db.Query(`SELECT id, unchecked_first FROM email_queue`)
	require.NoError(t, err)
	for rows.Next() {
		var id string
		var mark bool
		require.NoError(t, rows.Scan(&id, &mark))
		marks[id] = mark
	}
	require.NoError(t, rows.Close())
	assert.Equal(t, map[string]bool{
		"broadcast-nobody":    true,
		"broadcast-risky":     true,
		"broadcast-catchall":  true,
		"broadcast-good":      false,
		"broadcast-delivered": false,
		"welcome-nobody":      false,
		"cold-nobody":         true,
		"gone-flow-nobody":    true,
		"given-up":            false,
	}, marks)

	fresh := migrationDatabase(t, false)
	for _, column := range [][2]string{{"email_queue", "unchecked_first"}, {"sender_domains", "unchecked_share_pct"}} {
		assert.Equal(t, columnShape(t, fresh, column[0], column[1]), columnShape(t, db, column[0], column[1]), "%s.%s as init.go makes it", column[0], column[1])
	}
	assert.Equal(t, "boolean|NEVER|NO|", columnShape(t, db, "email_queue", "unchecked_first"))
	assert.Equal(t, "smallint|NEVER|YES|", columnShape(t, db, "sender_domains", "unchecked_share_pct"))
	var defaultValue string
	require.NoError(t, db.QueryRow(`SELECT column_default FROM information_schema.columns WHERE table_name = 'email_queue' AND column_name = 'unchecked_first'`).Scan(&defaultValue))
	assert.Equal(t, "false", defaultValue)
}

// The workspace's own list of left-out categories is read: with the list emptied, the Welcome flow's
// emails are marked too; with another category named, that one is left out and Welcome is not.
func TestV60Migration_ReadsTheWorkspacesLeftOutCategories(t *testing.T) {
	for name, tc := range map[string]struct {
		skip    []string
		welcome bool
		onboard bool
	}{
		"the default is Welcome": {skip: []string{"Welcome"}, welcome: false, onboard: true},
		"an empty list stays":    {skip: []string{}, welcome: true, onboard: true},
		"another category named": {skip: []string{" onboarding "}, welcome: true, onboard: false},
	} {
		t.Run(name, func(t *testing.T) {
			db := migrationBeforeV60Database(t)
			_, err := db.Exec(`INSERT INTO automations (id, workspace_id, name, status, trigger_config, nodes, created_at, updated_at, category)
				VALUES ('welcome-flow', 'ws', 'w', 'draft', '{}'::jsonb, '[]'::jsonb, NOW(), NOW(), 'Welcome'),
				       ('onboard-flow', 'ws', 'o', 'draft', '{}'::jsonb, '[]'::jsonb, NOW(), NOW(), 'Onboarding')`)
			require.NoError(t, err)
			v60QueueRow(t, db, "welcome", "automation", "welcome-flow", "a@example.test", "pending")
			v60QueueRow(t, db, "onboard", "automation", "onboard-flow", "b@example.test", "pending")
			rules := domain.DefaultSendingRules()
			rules.UncheckedShareSkipCategories = tc.skip
			workspace := &domain.Workspace{ID: "ws", Settings: domain.WorkspaceSettings{SendingRules: &rules}}

			require.NoError(t, (&V60Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, workspace, db))

			var welcome, onboard bool
			require.NoError(t, db.QueryRow(`SELECT unchecked_first FROM email_queue WHERE id = 'welcome'`).Scan(&welcome))
			require.NoError(t, db.QueryRow(`SELECT unchecked_first FROM email_queue WHERE id = 'onboard'`).Scan(&onboard))
			assert.Equal(t, tc.welcome, welcome)
			assert.Equal(t, tc.onboard, onboard)
		})
	}
}

// Somebody's open transaction on the queue does not hang the server's start: the migration gives up
// after its lock timeout, says what to do, and has changed nothing; once the transaction ends it runs.
func TestV60Migration_AnOpenTransactionOnTheQueue(t *testing.T) {
	v60MigrationBesideAnOpenTransaction(t) // how long it took to give up is ..._Timing's (the cost-tests switch)
}

// The time the migration takes to give up: inside 40 seconds. It measures wall-clock time, so it runs only with the cost-tests switch; that it gives up, says what to do,
// changes nothing and runs once the transaction ends is asserted without the clock above.
func TestV60Migration_AnOpenTransactionOnTheQueue_Timing(t *testing.T) {
	requireCostTests(t)
	took := v60MigrationBesideAnOpenTransaction(t)
	t.Logf("the migration gave up on the open transaction after %s (bound: under 40s)", took)
	assert.Less(t, took, 40*time.Second)
}

// v60MigrationBesideAnOpenTransaction runs the migration against a queue somebody's transaction holds, and answers how long it took to give up.
func v60MigrationBesideAnOpenTransaction(t *testing.T) time.Duration {
	t.Helper()
	db := migrationBeforeV60Database(t)
	ctx := context.Background()
	blocker, err := db.Begin()
	require.NoError(t, err)
	_, err = blocker.Exec(`LOCK TABLE email_queue IN ACCESS EXCLUSIVE MODE`)
	require.NoError(t, err)

	run := func() error {
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		if err := (&V60Migration{}).UpdateWorkspace(ctx, &config.Config{}, &domain.Workspace{ID: "ws-busy"}, tx); err != nil {
			return err
		}
		return tx.Commit()
	}
	started := time.Now()
	err = run()
	took := time.Since(started)
	require.ErrorContains(t, err, "ws-busy")
	require.ErrorContains(t, err, "start the server again")

	require.NoError(t, blocker.Rollback())
	var columns int
	count := `SELECT COUNT(*) FROM information_schema.columns WHERE column_name IN ('unchecked_first', 'unchecked_share_pct') AND table_name IN ('email_queue', 'sender_domains')`
	require.NoError(t, db.QueryRow(count).Scan(&columns))
	assert.Zero(t, columns, "nothing was changed")
	require.NoError(t, run())
	require.NoError(t, db.QueryRow(count).Scan(&columns))
	assert.Equal(t, 2, columns)
	return took
}

// What the migration costs a queue of real size. Opt-in (NOTIFUSE_TEST_PG_EXPLAIN=1 with
// NOTIFUSE_TEST_PG_DSN): it queues 15,000 and 60,000 rows of 10 kB, a third of them to people with a
// good check, and prints how long adding the columns and marking the waiting emails take, for the pull request.
func TestV60Migration_HowLongItHoldsTheQueue(t *testing.T) {
	if os.Getenv("NOTIFUSE_TEST_PG_EXPLAIN") != "1" {
		t.Skip("NOTIFUSE_TEST_PG_EXPLAIN=1 is not set; skipping the production-shaped timing")
	}
	for _, rows := range []int{15000, 60000} {
		db := migrationBeforeV60Database(t)
		_, err := db.Exec(`
			INSERT INTO email_queue
			(id, status, priority, source_type, source_id, integration_id, provider_kind,
			 contact_email, message_id, template_id, payload, attempts, max_attempts, created_at, updated_at)
			SELECT 'row-' || g, 'pending', 100, 'broadcast', 'b1', 'intg-1', 'smtp', 'to' || g || '@example.com', 'msg-' || g, 'tpl',
			       jsonb_build_object('from_address', 'news@d' || (g % 5) || '.example.com', 'html', (SELECT string_agg(md5(g::text || s::text), '') FROM generate_series(1, 312) s)), 0, 3, NOW(), NOW()
			FROM generate_series(1, $1) g`, rows)
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO contacts (email, email_check_status) SELECT 'to' || g || '@example.com', CASE WHEN g % 3 = 0 THEN 'valid' ELSE 'unchecked' END FROM generate_series(1, $1) g`, rows)
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO message_history (id, contact_email, template_id, template_version, channel, message_data, channel_options, sent_at, delivered_at)
			SELECT 'mh-' || g, 'to' || g || '@example.com', 'tpl', 1, 'email', '{}'::jsonb, '{"integration_id":"ses"}'::jsonb, NOW() - interval '10 days', NOW() - interval '10 days'
			FROM generate_series(1, $1) g WHERE g % 7 = 0`, rows)
		require.NoError(t, err)
		_, err = db.Exec(`ANALYZE`)
		require.NoError(t, err)
		var size int64
		require.NoError(t, db.QueryRow(`SELECT pg_total_relation_size('email_queue')`).Scan(&size))

		ctx := context.Background()
		columns := time.Now()
		for _, statement := range v60WorkspaceStatements() {
			_, err := db.ExecContext(ctx, statement)
			require.NoError(t, err)
		}
		addedColumns := time.Since(columns)
		marking := time.Now()
		_, err = db.ExecContext(ctx, v60MarkWaitingSQL, time.Now().UTC(), []byte(`{welcome}`))
		require.NoError(t, err)
		var marked int
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM email_queue WHERE unchecked_first`).Scan(&marked))
		t.Logf("%d rows of about 10 kB (the table %d MB): adding the columns %s, marking the waiting emails %s (%d marked)", rows, size>>20, addedColumns, time.Since(marking), marked)
	}
}
