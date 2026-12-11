//go:build integration

package integration

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/migrations"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// v51Shape is what the v51 objects look like in a workspace database, read from the catalog, so
// a fresh workspace and a migrated one can be compared.
type v51Shape struct {
	Columns []string
	Index   string
	Tables  map[string][]string
}

func readV51Shape(t *testing.T, db *sql.DB) v51Shape {
	t.Helper()
	bg := context.Background()
	shape := v51Shape{Tables: map[string][]string{}}

	rows, err := db.QueryContext(bg, `
		SELECT table_name || '.' || column_name || ' ' || data_type || ' null=' || is_nullable || ' default=' || COALESCE(column_default, '-')
		FROM information_schema.columns
		WHERE (table_name = 'contacts' AND column_name LIKE 'email_check_%')
		   OR table_name IN ('email_suppressions', 'email_suppression_lifts')
		ORDER BY table_name, ordinal_position`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var column string
		require.NoError(t, rows.Scan(&column))
		if strings.HasPrefix(column, "contacts.") {
			shape.Columns = append(shape.Columns, column)
		} else {
			table := column[:strings.Index(column, ".")]
			shape.Tables[table] = append(shape.Tables[table], column)
		}
	}
	require.NoError(t, rows.Err())

	require.NoError(t, db.QueryRowContext(bg,
		`SELECT COALESCE(pg_get_indexdef(i.indexrelid), '') FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid WHERE c.relname = 'idx_email_queue_automation_contact'`).
		Scan(&shape.Index))
	return shape
}

// TestV51AddressCheckMigration puts a workspace back in its pre-51 state, runs v51 the way the
// manager does (twice), and checks it ends up exactly like a workspace created fresh, with the
// contacts it already had untouched and not rewritten.
func TestV51AddressCheckMigration(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	defer suite.Cleanup()

	factory := suite.DataFactory
	bg := context.Background()

	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	fresh := readV51Shape(t, db)
	require.NotEmpty(t, fresh.Index, "a fresh workspace has the queue index")
	require.Len(t, fresh.Columns, 4, "a fresh workspace has the four check columns")
	require.NotEmpty(t, fresh.Tables["email_suppressions"])
	require.NotEmpty(t, fresh.Tables["email_suppression_lifts"])

	email := fmt.Sprintf("v51-%s@example.com", uuid.New().String()[:8])
	_, err = factory.CreateContact(workspace.ID, testutil.WithContactEmail(email))
	require.NoError(t, err)

	// --- pre-51 state ------------------------------------------------------------------
	for _, statement := range []string{
		`DROP TABLE email_suppression_lifts`,
		`DROP TABLE email_suppressions`,
		`DROP INDEX idx_email_queue_automation_contact`,
		`ALTER TABLE contacts DROP COLUMN email_check_status, DROP COLUMN email_check_reason,
			DROP COLUMN email_check_source, DROP COLUMN email_check_at`,
	} {
		_, err := db.ExecContext(bg, statement)
		require.NoError(t, err, statement)
	}
	var pre struct{ Index string }
	require.NoError(t, db.QueryRowContext(bg, `SELECT COALESCE((SELECT 'x' FROM pg_class WHERE relname = 'idx_email_queue_automation_contact'), '')`).Scan(&pre.Index))
	require.Empty(t, pre.Index, "the pre-51 state has no queue index")

	var relfilenodeBefore uint32
	require.NoError(t, db.QueryRowContext(bg, `SELECT relfilenode::text::bigint FROM pg_class WHERE relname = 'contacts'`).Scan(&relfilenodeBefore))

	runV51 := func(t *testing.T) {
		t.Helper()
		tx, err := db.BeginTx(bg, nil)
		require.NoError(t, err)
		if mErr := (&migrations.V51Migration{}).UpdateWorkspace(bg, &config.Config{}, workspace, tx); mErr != nil {
			_ = tx.Rollback()
			t.Fatalf("v51 UpdateWorkspace failed: %v", mErr)
		}
		require.NoError(t, tx.Commit())
	}
	runV51(t)
	runV51(t) // idempotent

	t.Run("the migrated workspace is exactly a fresh one", func(t *testing.T) {
		assert.Equal(t, fresh, readV51Shape(t, db))
	})

	t.Run("adding the columns did not rewrite the contacts table", func(t *testing.T) {
		var after uint32
		require.NoError(t, db.QueryRowContext(bg, `SELECT relfilenode::text::bigint FROM pg_class WHERE relname = 'contacts'`).Scan(&after))
		assert.Equal(t, relfilenodeBefore, after, "a constant default is added without a rewrite")
	})

	t.Run("a contact from before reads as unchecked", func(t *testing.T) {
		var status string
		var reason, source sql.NullString
		var at sql.NullTime
		require.NoError(t, db.QueryRowContext(bg,
			`SELECT email_check_status, email_check_reason, email_check_source, email_check_at FROM contacts WHERE email = $1`, email).
			Scan(&status, &reason, &source, &at))
		assert.Equal(t, "unchecked", status)
		assert.False(t, reason.Valid)
		assert.False(t, source.Valid)
		assert.False(t, at.Valid)
	})

	t.Run("a check result alone writes no timeline row", func(t *testing.T) {
		var before, after int
		require.NoError(t, db.QueryRowContext(bg, `SELECT COUNT(*) FROM contact_timeline WHERE email = $1`, email).Scan(&before))
		_, err := db.ExecContext(bg,
			`UPDATE contacts SET email_check_status = 'risky', email_check_reason = 'role', email_check_source = 'import_rules', email_check_at = NOW() WHERE email = $1`, email)
		require.NoError(t, err)
		require.NoError(t, db.QueryRowContext(bg, `SELECT COUNT(*) FROM contact_timeline WHERE email = $1`, email).Scan(&after))
		assert.Equal(t, before, after, "the columns are not in TrackedContactColumns")
	})

	t.Run("email_suppressions refuses an address that is not lower-cased or a cause that is not known", func(t *testing.T) {
		_, err := db.ExecContext(bg, `INSERT INTO email_suppressions (email, cause) VALUES ('Mixed@Example.com', 'bounced')`)
		require.Error(t, err)
		_, err = db.ExecContext(bg, `INSERT INTO email_suppressions (email, cause) VALUES ('ok@example.com', 'sulking')`)
		require.Error(t, err)
		_, err = db.ExecContext(bg, `INSERT INTO email_suppressions (email, cause) VALUES ('ok@example.com', 'bounced')`)
		require.NoError(t, err)
		_, err = db.ExecContext(bg, `INSERT INTO email_suppressions (email, cause) VALUES ('ok@example.com', 'complained')`)
		require.Error(t, err, "one row per address")
	})
}

// explainNode is the part of an EXPLAIN (FORMAT JSON) plan the test reads.
type explainNode struct {
	NodeType          string        `json:"Node Type"`
	IndexName         string        `json:"Index Name"`
	RelationName      string        `json:"Relation Name"`
	IndexCond         string        `json:"Index Cond"`
	Filter            string        `json:"Filter"`
	RowsRemoved       int64         `json:"Rows Removed by Filter"`
	ActualRows        float64       `json:"Actual Rows"`
	SharedHitBlocks   int64         `json:"Shared Hit Blocks"`
	SharedReadBlocks  int64         `json:"Shared Read Blocks"`
	Plans             []explainNode `json:"Plans"`
	ExecutionTimeOnly float64       `json:"-"`
}

func (n explainNode) walk(visit func(explainNode)) {
	visit(n)
	for _, child := range n.Plans {
		child.walk(visit)
	}
}

type explainResult struct {
	Plan          explainNode `json:"Plan"`
	ExecutionTime float64     `json:"Execution Time"`
}

func (e explainResult) indexesUsed() []string {
	var names []string
	e.Plan.walk(func(n explainNode) {
		if n.IndexName != "" {
			names = append(names, n.IndexName)
		}
	})
	return names
}

func (e explainResult) rowsRemovedByFilter() int64 {
	var removed int64
	e.Plan.walk(func(n explainNode) { removed += n.RowsRemoved })
	return removed
}

func (e explainResult) sharedBlocks() int64 {
	var blocks int64
	e.Plan.walk(func(n explainNode) { blocks += n.SharedHitBlocks + n.SharedReadBlocks })
	return blocks
}

// explain runs EXPLAIN over the statement with the same parameters the repository passes, over
// the same driver path, so the plan is the one the application gets.
func explain(t *testing.T, db *sql.DB, format string, query string, args ...interface{}) (explainResult, string) {
	t.Helper()
	bg := context.Background()

	var textPlan strings.Builder
	rows, err := db.QueryContext(bg, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	require.NoError(t, err)
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		textPlan.WriteString(line + "\n")
	}
	require.NoError(t, rows.Err())
	_ = rows.Close()

	var raw string
	require.NoError(t, db.QueryRowContext(bg, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&raw))
	var parsed []explainResult
	require.NoError(t, json.Unmarshal([]byte(raw), &parsed))
	require.Len(t, parsed, 1)
	return parsed[0], textPlan.String()
}

// TestEmailQueueAutomationContactIndex proves, on Postgres 17 with a queue the size of a big
// enrolment behind a rate-limited integration, that the flow delay's "is my email still queued"
// lookup (EmailQueueRepository.GetBySourceAndContact) uses the v51 partial index: the plan before
// the index reads every queued row of the automation to find one contact's, the plan after reads
// the one entry.
func TestEmailQueueAutomationContactIndex(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	defer suite.Cleanup()

	bg := context.Background()
	workspace, err := suite.DataFactory.CreateWorkspace()
	require.NoError(t, err)
	db, err := suite.DataFactory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	var versionNum int
	require.NoError(t, db.QueryRowContext(bg, `SHOW server_version_num`).Scan(&versionNum))
	var versionText string
	require.NoError(t, db.QueryRowContext(bg, `SHOW server_version`).Scan(&versionText))
	t.Logf("PostgreSQL %s", versionText)
	require.GreaterOrEqual(t, versionNum, 170000, "the proof is on PostgreSQL 17")

	// A big automation (60,000 rows queued, one per contact), a broadcast as large, and a small
	// second automation: the shapes the lookup runs against.
	automation := uuid.New().String()
	otherAutomation := uuid.New().String()
	broadcast := uuid.New().String()
	insert := func(sourceType, sourceID, prefix string, n int) {
		_, err := db.ExecContext(bg, `
			INSERT INTO email_queue (id, status, source_type, source_id, integration_id, provider_kind, contact_email, message_id, template_id, payload)
			SELECT gen_random_uuid()::text, 'pending', $1, $2, 'integration-1', 'smtp', $3 || i || '@example.com', 'msg-' || i, 'template-1', '{}'::jsonb
			FROM generate_series(1, $4) AS i`, sourceType, sourceID, prefix, n)
		require.NoError(t, err)
	}
	insert("automation", automation, "journey-", 60000)
	insert("broadcast", broadcast, "player-", 60000)
	insert("automation", otherAutomation, "other-", 2000)
	_, err = db.ExecContext(bg, `ANALYZE email_queue`)
	require.NoError(t, err)

	const wanted = "journey-31337@example.com"
	args := []interface{}{"automation", automation, wanted}

	// --- before: the pre-51 schema -------------------------------------------------------
	_, err = db.ExecContext(bg, `DROP INDEX idx_email_queue_automation_contact`)
	require.NoError(t, err)
	before, beforeText := explain(t, db, "json", repository.GetBySourceAndContactQuery, args...)
	t.Logf("BEFORE (no idx_email_queue_automation_contact):\n%s", beforeText)

	// --- after: the v51 index, created by the migration's own statement -------------------
	for _, statement := range schema.EmailCheckTableDefinitions() {
		if strings.Contains(statement, "idx_email_queue_automation_contact") {
			_, err := db.ExecContext(bg, statement)
			require.NoError(t, err)
		}
	}
	_, err = db.ExecContext(bg, `ANALYZE email_queue`)
	require.NoError(t, err)
	after, afterText := explain(t, db, "json", repository.GetBySourceAndContactQuery, args...)
	t.Logf("AFTER (with idx_email_queue_automation_contact):\n%s", afterText)

	t.Run("before the index the lookup reads the automation's queue to find one contact", func(t *testing.T) {
		assert.NotContains(t, before.indexesUsed(), "idx_email_queue_automation_contact")
		assert.Contains(t, before.indexesUsed(), "idx_email_queue_source", "it walked the (source_type, source_id, status) index")
		assert.GreaterOrEqual(t, before.rowsRemovedByFilter(), int64(59000), "and discarded the other contacts' rows one by one")
	})

	t.Run("after the index the lookup is an index read of the one entry", func(t *testing.T) {
		assert.Contains(t, after.indexesUsed(), "idx_email_queue_automation_contact", "the partial index serves the lookup's own filter")
		assert.NotContains(t, after.indexesUsed(), "idx_email_queue_source")
		assert.Zero(t, after.rowsRemovedByFilter(), "no row is read and thrown away")
		assert.EqualValues(t, 1, after.Plan.ActualRows)

		var indexCondition string
		after.Plan.walk(func(n explainNode) {
			if n.IndexName == "idx_email_queue_automation_contact" {
				indexCondition = n.IndexCond
			}
		})
		assert.Contains(t, indexCondition, "source_id", "the index is entered by source_id")
		assert.Contains(t, indexCondition, "contact_email", "and by contact_email")
		assert.Less(t, after.sharedBlocks()*20, before.sharedBlocks(), "a fraction of the pages: before=%d after=%d", before.sharedBlocks(), after.sharedBlocks())
	})

	t.Run("the repository method returns the entry through it", func(t *testing.T) {
		entries, err := suite.ServerManager.GetApp().GetEmailQueueRepository().
			GetBySourceAndContact(bg, workspace.ID, "automation", automation, wanted)
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, wanted, entries[0].ContactEmail)

		none, err := suite.ServerManager.GetApp().GetEmailQueueRepository().
			GetBySourceAndContact(bg, workspace.ID, "automation", automation, "nobody@example.com")
		require.NoError(t, err)
		assert.Empty(t, none)
	})

	t.Run("a broadcast row of the same contact is not in the partial index, so broadcast sends pay nothing for it", func(t *testing.T) {
		var indexed, automationRows int64
		require.NoError(t, db.QueryRowContext(bg,
			`SELECT reltuples::bigint FROM pg_class WHERE relname = 'idx_email_queue_automation_contact'`).Scan(&indexed))
		require.NoError(t, db.QueryRowContext(bg, `SELECT COUNT(*) FROM email_queue WHERE source_type = 'automation'`).Scan(&automationRows))
		var queuedRows int64
		require.NoError(t, db.QueryRowContext(bg, `SELECT COUNT(*) FROM email_queue`).Scan(&queuedRows))
		require.Greater(t, queuedRows, automationRows*3/2, "the queue holds many more rows than the index should")
		// reltuples is the planner's estimate, so it is compared with a margin: it must be the
		// automation rows (about 62,000), not the whole queue (about 122,000).
		assert.InDelta(t, float64(automationRows), float64(indexed), float64(automationRows)/10,
			"the index holds the automation rows only, not the %d queued rows", queuedRows)
	})
}
