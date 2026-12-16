package migrations

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
)

func TestV58Migration_Metadata(t *testing.T) {
	m := &V58Migration{}
	assert.Equal(t, 58.0, m.GetMajorVersion())
	assert.False(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	assert.NoError(t, m.UpdateSystem(context.Background(), &config.Config{}, nil))
}

func TestV58Migration_IsRegistered(t *testing.T) {
	migration, ok := GetRegisteredMigration(58.0)
	require.True(t, ok)
	assert.IsType(t, &V58Migration{}, migration)
}

// A minor bump above 58.0 changes no schema and must not fail this, so it pins a floor.
func TestV58Migration_IsReachableFromTheCodeVersion(t *testing.T) {
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, codeVersion, 58.0, "config.VERSION is %q: v58 is above it and never runs", config.VERSION)
}

func TestV58Migration_UpdateWorkspaceRunsEveryStatement(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	statements := v58WorkspaceStatements()
	require.Len(t, statements, 4)
	for _, statement := range statements {
		mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
	}

	require.NoError(t, (&V58Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestV58Migration_IsIdempotent(t *testing.T) {
	for _, statement := range v58WorkspaceStatements() {
		if strings.HasPrefix(statement, "SET LOCAL lock_timeout") {
			continue
		}
		assert.Contains(t, statement, "ADD COLUMN IF NOT EXISTS", "every statement must be safe to run twice: %s", statement)
	}
}

func TestV58Migration_NamesTheWorkspaceWhenAStatementFails(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	mock.ExpectExec(`SET LOCAL lock_timeout`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`ALTER TABLE email_queue`).WillReturnError(fmt.Errorf("boom"))

	err = (&V58Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws-bad"}, db)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "ws-bad")
}

// migrationV57Database is a throwaway database in the shape v57 left it: the workspace schema
// without the two columns.
func migrationV57Database(t *testing.T) *sql.DB { return migrationDatabase(t, true) }

// migrationDatabase is a throwaway workspace database, without the two columns of v58 when asked.
func migrationDatabase(t *testing.T, v57 bool) *sql.DB {
	t.Helper()
	dsn := os.Getenv("NOTIFUSE_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("NOTIFUSE_TEST_PG_DSN is not set; skipping the real-PostgreSQL check")
	}
	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })
	name := fmt.Sprintf("v58_migration_%d", time.Now().UnixNano())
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
	if !v57 {
		return db
	}
	// A database before the migration of the record of changes has no record of changes: its triggers name the columns dropped here.
	dropSettingChangeTriggersForTest(t, db)
	_, err = db.Exec(`ALTER TABLE email_queue DROP COLUMN sender_domain`)
	require.NoError(t, err)
	_, err = db.Exec(`ALTER TABLE sender_domains DROP COLUMN provider_shares`)
	require.NoError(t, err)
	return db
}

// columnShape says what a column is: its type, whether it is generated and from what, nullable or not.
func columnShape(t *testing.T, db *sql.DB, table, column string) string {
	t.Helper()
	var dataType, generated, nullable, expression sql.NullString
	require.NoError(t, db.QueryRow(`
		SELECT data_type, is_generated, is_nullable, generation_expression
		FROM information_schema.columns WHERE table_name = $1 AND column_name = $2`, table, column).
		Scan(&dataType, &generated, &nullable, &expression))
	return strings.Join([]string{dataType.String, generated.String, nullable.String, expression.String}, "|")
}

// On a database as v57 left it, with rows already queued: the migration fills the column of every
// row with the domain the worker reads out of the same address, adds the shares column, runs twice,
// and leaves both columns as a fresh workspace has them.
func TestV58Migration_OnAQueueThatHasRows(t *testing.T) {
	db := migrationV57Database(t)
	ctx := context.Background()

	froms := []interface{}{"News@Mail.Example.COM", "a@b@chained.example.com", `"a@b"@quoted.example.com`, " padded@x.example.org ", "no-at", "", nil}
	for i, from := range froms {
		payload := `{}`
		if from != nil {
			payload = fmt.Sprintf(`{"from_address": %q}`, from)
		}
		_, err := db.Exec(`
			INSERT INTO email_queue
			(id, status, priority, source_type, source_id, integration_id, provider_kind,
			 contact_email, message_id, template_id, payload, attempts, max_attempts, created_at, updated_at)
			VALUES ($1, 'pending', 100, 'broadcast', 'b1', 'intg-1', 'smtp', 'to@example.com', $1, 'tpl', $2::jsonb, 0, 3, NOW(), NOW())`,
			fmt.Sprintf("row-%d", i), payload)
		require.NoError(t, err)
	}

	migration := &V58Migration{}
	require.NoError(t, migration.UpdateWorkspace(ctx, &config.Config{}, &domain.Workspace{ID: "ws"}, db))
	require.NoError(t, migration.UpdateWorkspace(ctx, &config.Config{}, &domain.Workspace{ID: "ws"}, db), "the migration runs twice")

	for i, from := range froms {
		var stored string
		require.NoError(t, db.QueryRow(`SELECT sender_domain FROM email_queue WHERE id = $1`, fmt.Sprintf("row-%d", i)).Scan(&stored))
		want := ""
		if from != nil {
			want = domain.SenderDomainOfEmail(from.(string))
		}
		assert.Equal(t, want, stored, "the row from %v", from)
	}

	// A fresh workspace gets the same two columns, to the letter.
	fresh := migrationDatabase(t, false)
	for _, column := range [][2]string{{"email_queue", "sender_domain"}, {"sender_domains", "provider_shares"}} {
		assert.Equal(t, columnShape(t, fresh, column[0], column[1]), columnShape(t, db, column[0], column[1]), "%s.%s as init.go makes it", column[0], column[1])
	}
	assert.Contains(t, columnShape(t, db, "email_queue", "sender_domain"), "ALWAYS", "the column is generated")
	assert.Equal(t, "jsonb|NEVER|YES|", columnShape(t, db, "sender_domains", "provider_shares"))
}

// What the migration costs a queue of real size: it rewrites the table and holds its lock while
// it does. Opt-in (NOTIFUSE_TEST_PG_EXPLAIN=1 with NOTIFUSE_TEST_PG_DSN): it queues 15,000 and
// 60,000 rows of 10 kB and prints how long adding the column takes, for the changelog.
func TestV58Migration_HowLongItHoldsTheQueue(t *testing.T) {
	if os.Getenv("NOTIFUSE_TEST_PG_EXPLAIN") != "1" {
		t.Skip("NOTIFUSE_TEST_PG_EXPLAIN=1 is not set; skipping the production-shaped timing")
	}
	for _, rows := range []int{15000, 60000} {
		db := migrationV57Database(t)
		_, err := db.Exec(`
			INSERT INTO email_queue
			(id, status, priority, source_type, source_id, integration_id, provider_kind,
			 contact_email, message_id, template_id, payload, attempts, max_attempts, created_at, updated_at)
			SELECT 'row-' || g, 'pending', 100, 'broadcast', 'b1', 'intg-1', 'smtp', 'to' || g || '@example.com', 'msg-' || g, 'tpl',
			       jsonb_build_object('from_address', 'news@d' || (g % 5) || '.example.com', 'html', (SELECT string_agg(md5(g::text || s::text), '') FROM generate_series(1, 312) s)), 0, 3, NOW(), NOW()
			FROM generate_series(1, $1) g`, rows)
		require.NoError(t, err)
		var size int64
		require.NoError(t, db.QueryRow(`SELECT pg_total_relation_size('email_queue')`).Scan(&size))

		started := time.Now()
		require.NoError(t, (&V58Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws"}, db))
		t.Logf("%d rows of about 10 kB (the table %d MB): the migration held the queue for %s", rows, size>>20, time.Since(started))
	}
}

// Somebody's open transaction on the queue does not hang the server's start: the migration gives up
// after its lock timeout, says what to do, and has changed nothing; once the transaction ends it runs.
func TestV58Migration_AnOpenTransactionOnTheQueue(t *testing.T) {
	v58MigrationBesideAnOpenTransaction(t) // how long it took to give up is ..._Timing's (the cost-tests switch)
}

// The time the migration takes to give up: inside 40 seconds. It measures wall-clock time, so it runs only with the cost-tests switch; that it gives up, says what to do,
// changes nothing and runs once the transaction ends is asserted without the clock above.
func TestV58Migration_AnOpenTransactionOnTheQueue_Timing(t *testing.T) {
	requireCostTests(t)
	took := v58MigrationBesideAnOpenTransaction(t)
	t.Logf("the migration gave up on the open transaction after %s (bound: under 40s)", took)
	assert.Less(t, took, 40*time.Second)
}

// v58MigrationBesideAnOpenTransaction runs the migration against a queue somebody's transaction holds, and answers how long it took to give up.
func v58MigrationBesideAnOpenTransaction(t *testing.T) time.Duration {
	t.Helper()
	db := migrationV57Database(t)
	ctx := context.Background()
	blocker, err := db.Begin()
	require.NoError(t, err)
	_, err = blocker.Exec(`UPDATE email_queue SET updated_at = NOW()`)
	require.NoError(t, err)

	run := func() error {
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		if err := (&V58Migration{}).UpdateWorkspace(ctx, &config.Config{}, &domain.Workspace{ID: "ws-busy"}, tx); err != nil {
			return err
		}
		return tx.Commit()
	}
	started := time.Now()
	err = run()
	took := time.Since(started)
	require.ErrorContains(t, err, "ws-busy")
	require.ErrorContains(t, err, "start the server again")
	var columns int
	count := `SELECT COUNT(*) FROM information_schema.columns WHERE column_name IN ('sender_domain', 'provider_shares') AND table_name IN ('email_queue', 'sender_domains')`
	require.NoError(t, db.QueryRow(count).Scan(&columns))
	assert.Zero(t, columns, "nothing was changed")

	require.NoError(t, blocker.Rollback())
	require.NoError(t, run())
	require.NoError(t, db.QueryRow(count).Scan(&columns))
	assert.Equal(t, 2, columns)
	return took
}

// The live Kanga database has a trigger of its own on the queue, which pins held rows to the year
// 2099 (brg-crm, scripts/server/brg_row_hold.sql; the same function and tables here). With it there,
// the migration runs, rows that were held stay held, and an email can be queued, held, let go and
// fetched as before.
func TestV58Migration_WithTheHoldTriggerOfTheLiveDatabase(t *testing.T) {
	db := migrationV57Database(t)
	ctx := context.Background()
	exec := func(query string, args ...interface{}) {
		_, err := db.Exec(query, args...)
		require.NoError(t, err)
	}
	exec(`CREATE TABLE brg_row_hold (id text NOT NULL, reason text NOT NULL, held_at timestamptz NOT NULL DEFAULT now(), saved_next_retry_at timestamptz, PRIMARY KEY (id, reason));
		CREATE TABLE brg_bird_hold_ints (integration_id text PRIMARY KEY, name text);
		CREATE TABLE brg_ms_hold (id text PRIMARY KEY, held_at timestamptz DEFAULT now());
		CREATE TABLE brg_d1_hold_ints (integration_id text PRIMARY KEY, name text, held_day date);
		CREATE FUNCTION public.brg_bird_hold() RETURNS trigger LANGUAGE plpgsql AS $f$
		BEGIN
			IF ((new.integration_id IN (SELECT integration_id FROM brg_bird_hold_ints)) OR (new.id IN (SELECT id FROM brg_ms_hold))
				OR (new.id IN (SELECT id FROM brg_row_hold))
				OR (new.template_id = 'kanga-kp001-cold-d1-50' AND new.integration_id IN (SELECT integration_id FROM brg_d1_hold_ints)))
				AND (new.status = 'pending' OR (new.status = 'failed' AND new.next_retry_at IS NOT NULL)) THEN
				new.next_retry_at := '2099-01-01T00:00:00Z';
			END IF;
			RETURN new;
		END $f$;
		CREATE TRIGGER brg_bird_hold BEFORE INSERT OR UPDATE ON email_queue FOR EACH ROW EXECUTE FUNCTION brg_bird_hold()`)
	queue := func(id string) {
		exec(`INSERT INTO email_queue (id, status, priority, source_type, source_id, integration_id, provider_kind, contact_email, message_id, template_id, payload, attempts, max_attempts, created_at, updated_at)
			VALUES ($1, 'pending', 5, 'automation', 'cold', 'intg-1', 'smtp', 'to@example.com', $1, 'tpl', '{"from_address": "News@Mail.Example.com"}', 0, 3, NOW(), NOW())`, id)
	}
	hold := func(id string) {
		exec(`INSERT INTO brg_row_hold (id, reason, saved_next_retry_at) SELECT id, 'test', next_retry_at FROM email_queue WHERE id = $1`, id)
		exec(`UPDATE email_queue SET next_retry_at = next_retry_at WHERE id = $1`, id)
	}
	due := func() (ids []string) {
		rows, err := db.Query(`SELECT id || ' ' || sender_domain FROM email_queue WHERE status = 'pending' AND (next_retry_at IS NULL OR next_retry_at <= NOW()) ORDER BY id`)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id string
			require.NoError(t, rows.Scan(&id))
			ids = append(ids, id)
		}
		return ids
	}
	queue("held-before")
	hold("held-before")
	queue("free-before")

	require.NoError(t, (&V58Migration{}).UpdateWorkspace(ctx, &config.Config{}, &domain.Workspace{ID: "ws"}, db))

	queue("after")
	assert.Equal(t, []string{"after mail.example.com", "free-before mail.example.com"}, due(), "the row held before the migration stays held")
	hold("after")
	assert.Equal(t, []string{"free-before mail.example.com"}, due(), "an email can be held")
	exec(`DELETE FROM brg_row_hold`)
	exec(`UPDATE email_queue SET next_retry_at = NULL`)
	assert.Equal(t, []string{"after mail.example.com", "free-before mail.example.com", "held-before mail.example.com"}, due(), "and let go")
}
