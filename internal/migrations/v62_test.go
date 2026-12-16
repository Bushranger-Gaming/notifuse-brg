package migrations

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

var v62Columns = []string{"mail_hotmail_control_failed", "mail_accepts_all_day", "mail_accepts_all_passed", "mail_proof_refused", "mail_proof_refused_at", "mail_proof_pending", "mail_rejected_before"}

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

// A minor bump above 62.0 changes no schema and must not fail this, so it pins a floor.
func TestV62Migration_IsReachableFromTheCodeVersion(t *testing.T) {
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, codeVersion, 62.0, "config.VERSION is %q: v62 is above it and never runs", config.VERSION)
}

func TestV62Migration_RunsWhatAFreshWorkspaceGets(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	statements := v62WorkspaceStatements()
	require.Len(t, statements, len(schema.EmailValidationMailLimitsDefinitions())+2)
	assert.Equal(t, `SET LOCAL lock_timeout = '20s'`, statements[0], "every worker locks the one-row table: the migration gives up after 20 seconds")
	assert.Equal(t, `SET LOCAL lock_timeout TO DEFAULT`, statements[len(statements)-1])
	for _, statement := range statements {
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

func TestV62Migration_IsIdempotentAndWritesNoRow(t *testing.T) {
	text := ""
	for _, statement := range v62WorkspaceStatements() {
		if strings.HasPrefix(statement, "SET LOCAL lock_timeout") {
			continue
		}
		text += statement + "\n"
		assert.Regexp(t, `^ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS `, statement, "safe to run twice")
	}
	for _, column := range v62Columns {
		assert.Contains(t, text, "ADD COLUMN IF NOT EXISTS "+column+" ", column)
	}
	assert.NotContains(t, text, "CREATE TABLE")
	assert.NotContains(t, text, "DROP")
	assert.NotContains(t, text, "UPDATE")
	assert.NotContains(t, text, "INSERT")
}

// v61's columns stay v61's: the limits' columns are not among them (a v61 database lacks them), and v62 adds nothing else.
func TestV62Migration_LeavesV61WithItsOwnColumns(t *testing.T) {
	text := ""
	for _, statement := range schema.EmailValidationMailServerDefinitions() {
		text += statement + "\n"
	}
	for _, column := range v62Columns {
		assert.NotContains(t, text, column, column)
	}
}

// A database as v61 left it gets the seven columns, empty or at their defaults, in a transaction, twice; a fresh workspace has the same
// columns to the letter; and a row that was there keeps what it had.
func TestV62Migration_OnADatabaseAsV61LeftIt(t *testing.T) {
	db := migrationDatabase(t, false)
	for _, column := range v62Columns {
		_, err := db.Exec(`ALTER TABLE email_validation_state DROP COLUMN ` + column)
		require.NoError(t, err)
	}
	_, err := db.Exec(`INSERT INTO email_validation_state (id) VALUES (1) ON CONFLICT (id) DO NOTHING`)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE email_validation_state SET mail_stopped = TRUE, mail_rest_hours = 24 WHERE id = 1`)
	require.NoError(t, err)

	ctx := context.Background()
	run := func() {
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		require.NoError(t, (&V62Migration{}).UpdateWorkspace(ctx, &config.Config{}, &domain.Workspace{ID: "ws1"}, tx))
		require.NoError(t, tx.Commit())
	}
	run()
	run()

	fresh := migrationDatabase(t, false)
	for _, column := range v62Columns {
		assert.Equal(t, columnShape(t, fresh, "email_validation_state", column), columnShape(t, db, "email_validation_state", column), column)
	}
	var stopped bool
	var hours, failed, passed, rejectedBefore int
	var day, refused *string
	var pending bool
	require.NoError(t, db.QueryRow(`SELECT mail_stopped, mail_rest_hours, mail_hotmail_control_failed, mail_accepts_all_passed, mail_accepts_all_day::text, mail_proof_refused, mail_proof_pending, mail_rejected_before FROM email_validation_state WHERE id = 1`).
		Scan(&stopped, &hours, &failed, &passed, &day, &refused, &pending, &rejectedBefore))
	assert.True(t, stopped)
	assert.Equal(t, 24, hours)
	assert.Zero(t, failed)
	assert.Zero(t, passed)
	assert.Nil(t, day)
	assert.Nil(t, refused)
	assert.False(t, pending)
	assert.Zero(t, rejectedBefore)
	var rows int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM email_validation_state`).Scan(&rows))
	assert.Equal(t, 1, rows, "no row is written")
}

// Somebody's open transaction on the table does not hang the server's start: the migration gives up after its lock timeout, says what to do,
// and has changed nothing; once the transaction ends it runs. The lock timeout does not stay on the connection after it.
func TestV62Migration_AnOpenTransactionOnTheGate(t *testing.T) {
	v62MigrationBesideAnOpenTransaction(t) // how long it took to give up is ..._Timing's (the cost-tests switch)
}

// The time the migration takes to give up: inside 40 seconds. It measures wall-clock time, so it runs only with the cost-tests switch; that it gives up, says what to do,
// changes nothing and runs once the transaction ends is asserted without the clock above.
func TestV62Migration_AnOpenTransactionOnTheGate_Timing(t *testing.T) {
	requireCostTests(t)
	took := v62MigrationBesideAnOpenTransaction(t)
	t.Logf("the migration gave up on the open transaction after %s (bound: under 40s)", took)
	assert.Less(t, took, 40*time.Second)
}

// v62MigrationBesideAnOpenTransaction runs the migration against a table somebody's transaction holds, and answers how long it took to give up.
func v62MigrationBesideAnOpenTransaction(t *testing.T) time.Duration {
	t.Helper()
	db := migrationDatabase(t, false)
	_, err := db.Exec(`ALTER TABLE email_validation_state DROP COLUMN mail_proof_pending`)
	require.NoError(t, err)
	ctx := context.Background()
	blocker, err := db.Begin()
	require.NoError(t, err)
	_, err = blocker.Exec(`LOCK TABLE email_validation_state IN ACCESS EXCLUSIVE MODE`)
	require.NoError(t, err)

	run := func() error {
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		if err := (&V62Migration{}).UpdateWorkspace(ctx, &config.Config{}, &domain.Workspace{ID: "ws-busy"}, tx); err != nil {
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
	has := func() int {
		var n int
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM information_schema.columns WHERE table_name = 'email_validation_state' AND column_name = 'mail_proof_pending'`).Scan(&n))
		return n
	}
	assert.Zero(t, has(), "nothing was changed")
	require.NoError(t, run())
	assert.Equal(t, 1, has())
	return took
}
