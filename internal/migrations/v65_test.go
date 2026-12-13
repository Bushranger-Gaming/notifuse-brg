package migrations

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	"database/sql"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

func TestV65Migration_Metadata(t *testing.T) {
	m := &V65Migration{}
	assert.Equal(t, 65.0, m.GetMajorVersion())
	assert.False(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	assert.NoError(t, m.UpdateSystem(context.Background(), &config.Config{}, nil))
	migration, ok := GetRegisteredMigration(65.0)
	require.True(t, ok)
	assert.IsType(t, &V65Migration{}, migration)
}

// The manager runs a migration only when the code is at its version or above: a code version below 65 would never run it.
func TestV65Migration_IsReachableFromTheCodeVersion(t *testing.T) {
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, codeVersion, 65.0, "config.VERSION is %q: v65 is above it and never runs", config.VERSION)
}

func TestV65Migration_RunsWhatAFreshWorkspaceGets(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	statements := v65WorkspaceStatements()
	require.Len(t, statements, len(schema.EmailValidationServerDayDefinitions())+2)
	assert.Equal(t, `SET LOCAL lock_timeout = '20s'`, statements[0])
	assert.Equal(t, `SET LOCAL lock_timeout TO DEFAULT`, statements[len(statements)-1])
	for _, statement := range statements {
		mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
	}
	require.NoError(t, (&V65Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())

	sentinel := errors.New("no room")
	mock.ExpectExec(regexp.QuoteMeta(statements[0])).WillReturnError(sentinel)
	err = (&V65Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
	require.ErrorIs(t, err, sentinel)
	assert.ErrorContains(t, err, "v65")
	assert.ErrorContains(t, err, "ws1")
}

func TestV65Migration_IsIdempotent(t *testing.T) {
	text := ""
	for _, statement := range v65WorkspaceStatements() {
		if strings.HasPrefix(statement, "SET LOCAL lock_timeout") {
			continue
		}
		text += statement + "\n"
	}
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS email_validation_server_days",
		"email_validation_rows ADD COLUMN IF NOT EXISTS asked JSONB NOT NULL DEFAULT '{}'",
		"email_validation_state ADD COLUMN IF NOT EXISTS mail_refusal_people INTEGER",
		"PRIMARY KEY (server, day, provider_group)",
	} {
		assert.Contains(t, text, want)
	}
	assert.NotContains(t, text, "DROP TABLE")
	assert.NotContains(t, text, "UPDATE email_validation")
}

// A database as v64 left it gets the table and the columns, twice the same as once, and nothing else changes.
func TestV65Migration_OnADatabaseAsV64LeftIt(t *testing.T) {
	db := migrationDatabase(t, false)
	asV64(t, db)
	ctx := context.Background()
	run := func() {
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		require.NoError(t, (&V65Migration{}).UpdateWorkspace(ctx, &config.Config{}, &domain.Workspace{ID: "ws1"}, tx))
		require.NoError(t, tx.Commit())
	}
	run()
	rowsTable := tableShape(t, db, "email_validation_server_days")
	run()
	assert.Equal(t, rowsTable, tableShape(t, db, "email_validation_server_days"), "twice is the same as once")

	fresh := migrationDatabase(t, false)
	assert.Equal(t, rowsTable, tableShape(t, fresh, "email_validation_server_days"), "the table is the one of a new database")
	for _, c := range [][2]string{{"email_validation_rows", "asked"}, {"email_validation_state", "mail_refusal_people"}} {
		assert.Equal(t, columnShape(t, fresh, c[0], c[1]), columnShape(t, db, c[0], c[1]), c[0]+"."+c[1])
	}

	// An existing row reads as asked by nobody ({}), and the day table starts empty.
	var jobID string
	require.NoError(t, db.QueryRow(`INSERT INTO email_validation_jobs (kind, name, state, total) VALUES ('upload', 'v65', 'running', 1) RETURNING id`).Scan(&jobID))
	_, err := db.Exec(`INSERT INTO email_validation_rows (job_id, row_number, email, state, lane) VALUES ($1, 1, 'a@ms.example', 'waiting', 'ms_mail')`, jobID)
	require.NoError(t, err)
	var asked string
	require.NoError(t, db.QueryRow(`SELECT asked::text FROM email_validation_rows WHERE job_id = $1`, jobID).Scan(&asked))
	assert.Equal(t, "{}", asked)
	var days int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM email_validation_server_days`).Scan(&days))
	assert.Equal(t, 0, days)
	// The counts are written where the starts and the decisions are, with the keys the status reads.
	_, err = db.Exec(`INSERT INTO email_validation_server_days (day, server, provider_group, starts, answers, noes) VALUES (CURRENT_DATE, 2, 'microsoft', 3, 2, 1)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO email_validation_server_days (day, server, provider_group, starts, answers, noes) VALUES (CURRENT_DATE, 2, 'microsoft', 1, 1, 1)
		ON CONFLICT (server, day, provider_group) DO UPDATE SET starts = email_validation_server_days.starts + EXCLUDED.starts,
			answers = email_validation_server_days.answers + EXCLUDED.answers, noes = email_validation_server_days.noes + EXCLUDED.noes`)
	require.NoError(t, err)
	var starts, answers, noes int
	require.NoError(t, db.QueryRow(`SELECT starts, answers, noes FROM email_validation_server_days WHERE server = 2 AND provider_group = 'microsoft'`).Scan(&starts, &answers, &noes))
	assert.Equal(t, 4, starts)
	assert.Equal(t, 3, answers)
	assert.Equal(t, 2, noes)
}

// asV64 turns a fresh workspace database into one as v64 left it: no day table, no asked, no refusal people.
func asV64(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.Exec(`DROP TABLE IF EXISTS email_validation_server_days`)
	require.NoError(t, err)
	_, err = db.Exec(`ALTER TABLE email_validation_rows DROP COLUMN asked`)
	require.NoError(t, err)
	_, err = db.Exec(`ALTER TABLE email_validation_state DROP COLUMN mail_refusal_people`)
	require.NoError(t, err)
}

// tableShape is the columns of a table with their types, so two databases can be compared.
func tableShape(t *testing.T, db *sql.DB, table string) string {
	t.Helper()
	rows, err := db.Query(`SELECT column_name, data_type, is_nullable, COALESCE(column_default, '') FROM information_schema.columns WHERE table_name = $1 ORDER BY ordinal_position`, table)
	require.NoError(t, err)
	defer rows.Close()
	var out string
	for rows.Next() {
		var name, dataType, nullable, def string
		require.NoError(t, rows.Scan(&name, &dataType, &nullable, &def))
		out += name + " " + dataType + " " + nullable + " " + def + ";"
	}
	require.NoError(t, rows.Err())
	return out
}
