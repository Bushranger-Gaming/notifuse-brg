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
	require.Len(t, statements, 2)
	for _, statement := range statements {
		mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
	}

	require.NoError(t, (&V58Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestV58Migration_IsIdempotent(t *testing.T) {
	for _, statement := range v58WorkspaceStatements() {
		assert.Contains(t, statement, "ADD COLUMN IF NOT EXISTS", "every statement must be safe to run twice: %s", statement)
	}
}

func TestV58Migration_NamesTheWorkspaceWhenAStatementFails(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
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
