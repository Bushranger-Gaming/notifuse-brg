package migrations

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

func TestV62Migration_Metadata(t *testing.T) {
	m := &V62Migration{}
	assert.Equal(t, 62.0, m.GetMajorVersion())
	assert.False(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	assert.NoError(t, m.UpdateSystem(context.Background(), &config.Config{}, nil))
	migration, ok := GetRegisteredMigration(62.0)
	require.True(t, ok)
	assert.IsType(t, &V62Migration{}, migration)
}

// The code version is the migration's: a code version below it would never run it.
func TestV62Migration_IsReachableFromTheCodeVersion(t *testing.T) {
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, codeVersion, 62.0, "config.VERSION is %q: v62 is above it and never runs", config.VERSION)
}

func TestV62Migration_RunsWhatAFreshWorkspaceGets(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	statements := schema.SendDecisionTableDefinitions()
	require.Len(t, statements, 2)
	for _, statement := range statements {
		assert.Regexp(t, `^CREATE TABLE IF NOT EXISTS send_decision_`, statement, "safe to run twice, and it writes no row")
		mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
	}
	require.NoError(t, (&V62Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())

	sentinel := errors.New("no room")
	mock.ExpectExec(regexp.QuoteMeta(statements[0])).WillReturnError(sentinel)
	err = (&V62Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
	require.ErrorIs(t, err, sentinel)
	assert.ErrorContains(t, err, "v62")
	assert.ErrorContains(t, err, "ws1")
}

// migrationBeforeV62Database is a workspace database as v61 left it: the two tables are not there.
func migrationBeforeV62Database(t *testing.T) *sql.DB {
	t.Helper()
	db := migrationDatabase(t, false)
	_, err := db.Exec(`DROP TABLE send_decision_differences, send_decision_questions`)
	require.NoError(t, err)
	return db
}

func tablesOfV62(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM information_schema.tables WHERE table_name IN ('send_decision_differences', 'send_decision_questions')`).Scan(&n))
	return n
}

// On a database as v61 left it, with emails waiting and rows in the tables that matter: the migration makes the two tables, runs twice, and touches
// nothing else; a fresh workspace gets the same two tables from init.go.
func TestV62Migration_OnADatabaseWithRows(t *testing.T) {
	db := migrationBeforeV62Database(t)
	ctx := context.Background()
	require.Zero(t, tablesOfV62(t, db))
	v60QueueRow(t, db, "waiting-1", "broadcast", "b1", "a@example.test", "pending")
	v60QueueRow(t, db, "waiting-2", "automation", "f1", "b@example.test", "pending")
	_, err := db.Exec(`INSERT INTO sender_domains (domain, daily_cap, state) VALUES ('mail.example.com', 480, 'active')`)
	require.NoError(t, err)
	var queueBefore, domainsBefore string
	snapshot := func(table string) string {
		var text string
		require.NoError(t, db.QueryRow(`SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY 1)::text, '') FROM `+table+` t`).Scan(&text))
		return text
	}
	queueBefore, domainsBefore = snapshot("email_queue"), snapshot("sender_domains")

	workspace := &domain.Workspace{ID: "ws"}
	require.NoError(t, (&V62Migration{}).UpdateWorkspace(ctx, &config.Config{}, workspace, db))
	assert.Equal(t, 2, tablesOfV62(t, db))
	_, err = db.Exec(`INSERT INTO send_decision_questions (hour, moment, asked) VALUES ('2026-12-14 03:00+00', 1, 5)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO send_decision_differences (hour, moment, old_code, new_code, name, count) VALUES ('2026-12-14 03:00+00', 3, 'a', 'b', 'unexplained', 2)`)
	require.NoError(t, err)

	// twice: nothing is lost, nothing is written
	require.NoError(t, (&V62Migration{}).UpdateWorkspace(ctx, &config.Config{}, workspace, db))
	assert.Equal(t, 2, tablesOfV62(t, db))
	var asked, count int
	require.NoError(t, db.QueryRow(`SELECT asked FROM send_decision_questions`).Scan(&asked))
	require.NoError(t, db.QueryRow(`SELECT count FROM send_decision_differences`).Scan(&count))
	assert.Equal(t, 5, asked)
	assert.Equal(t, 2, count)
	assert.Equal(t, queueBefore, snapshot("email_queue"), "the queue is not touched")
	assert.Equal(t, domainsBefore, snapshot("sender_domains"))

	// the key is the kind and the hour: the same kind in the same hour is one row
	_, err = db.Exec(`INSERT INTO send_decision_differences (hour, moment, old_code, new_code, name, count) VALUES ('2026-12-14 03:00+00', 3, 'a', 'b', 'unexplained', 1)`)
	require.Error(t, err)

	// a fresh workspace gets the same two tables, to the letter
	fresh := migrationDatabase(t, false)
	assert.Equal(t, 2, tablesOfV62(t, fresh))
	for _, table := range []string{"send_decision_differences", "send_decision_questions"} {
		columns := func(db *sql.DB) string {
			var text string
			require.NoError(t, db.QueryRow(`SELECT string_agg(column_name || ' ' || data_type || ' ' || is_nullable || ' ' || COALESCE(column_default, ''), ', ' ORDER BY ordinal_position)
				FROM information_schema.columns WHERE table_name = $1`, table).Scan(&text))
			return text
		}
		assert.Equal(t, columns(fresh), columns(db), table)
	}
}
