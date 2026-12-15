package migrations

import (
	"context"
	"database/sql"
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

func TestV64Migration_Metadata(t *testing.T) {
	m := &V64Migration{}
	assert.Equal(t, 64.0, m.GetMajorVersion())
	assert.False(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	assert.NoError(t, m.UpdateSystem(context.Background(), &config.Config{}, nil))
	migration, ok := GetRegisteredMigration(64.0)
	require.True(t, ok)
	assert.IsType(t, &V64Migration{}, migration)
}

// The manager runs a migration only when the code is at its version or above: a code version below 64 would never run it.
func TestV64Migration_IsReachableFromTheCodeVersion(t *testing.T) {
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, codeVersion, 64.0, "config.VERSION is %q: v64 is above it and never runs", config.VERSION)
}

func TestV64Migration_RunsWhatAFreshWorkspaceGets(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	statements := v64WorkspaceStatements()
	require.Len(t, statements, len(schema.EmailValidationServersDefinitions())+2)
	assert.Equal(t, `SET LOCAL lock_timeout = '20s'`, statements[0], "every worker locks the gate's rows: the migration gives up after 20 seconds")
	assert.Equal(t, `SET LOCAL lock_timeout TO DEFAULT`, statements[len(statements)-1])
	for _, statement := range statements {
		mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
	}
	require.NoError(t, (&V64Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())

	sentinel := errors.New("no room")
	mock.ExpectExec(regexp.QuoteMeta(statements[0])).WillReturnError(sentinel)
	err = (&V64Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
	require.ErrorIs(t, err, sentinel)
	assert.ErrorContains(t, err, "v64")
	assert.ErrorContains(t, err, "ws1")
}

func TestV64Migration_IsIdempotentAndWritesNoRow(t *testing.T) {
	text := ""
	for _, statement := range v64WorkspaceStatements() {
		if strings.HasPrefix(statement, "SET LOCAL lock_timeout") {
			continue
		}
		text += statement + "\n"
		if !strings.HasPrefix(statement, "DO ") {
			assert.Regexp(t, `^(ALTER TABLE email_validation_(pace_starts|lane_checks|rows|state) ADD COLUMN IF NOT EXISTS |CREATE INDEX IF NOT EXISTS idx_email_validation_rows_mail_markers |CREATE TABLE IF NOT EXISTS email_validation_server_days )`, statement, "safe to run twice")
		}
	}
	for _, want := range []string{
		"email_validation_pace_starts ADD COLUMN IF NOT EXISTS server INTEGER NOT NULL DEFAULT 1",
		"email_validation_lane_checks ADD COLUMN IF NOT EXISTS server INTEGER NOT NULL DEFAULT 1",
		"email_validation_rows ADD COLUMN IF NOT EXISTS server INTEGER NOT NULL DEFAULT 1",
		"email_validation_rows ADD COLUMN IF NOT EXISTS first_server INTEGER",
		"email_validation_state ADD COLUMN IF NOT EXISTS asked_host TEXT",
		"email_validation_state ADD COLUMN IF NOT EXISTS failing_since TIMESTAMPTZ",
		"email_validation_state ADD COLUMN IF NOT EXISTS mail_proof_catchall INTEGER NOT NULL DEFAULT 0",
		"email_validation_state ADD COLUMN IF NOT EXISTS mail_proof_catchall_at TIMESTAMPTZ",
		"email_validation_state ADD COLUMN IF NOT EXISTS stalls_at TIMESTAMPTZ[]",
		"email_validation_state ADD COLUMN IF NOT EXISTS resting_until TIMESTAMPTZ",
		"email_validation_state ADD COLUMN IF NOT EXISTS rest_bad_tries INTEGER NOT NULL DEFAULT 0",
		"email_validation_state ADD COLUMN IF NOT EXISTS down_until TIMESTAMPTZ",
		"email_validation_state ADD COLUMN IF NOT EXISTS rest_row_id BIGINT",
		"email_validation_state ADD COLUMN IF NOT EXISTS rest_row_tries INTEGER",
		"email_validation_rows ADD COLUMN IF NOT EXISTS stalled_at TIMESTAMPTZ",
		"email_validation_rows ADD COLUMN IF NOT EXISTS owed_server INTEGER",
		"email_validation_rows ADD COLUMN IF NOT EXISTS owed_at TIMESTAMPTZ",
		"CREATE TABLE IF NOT EXISTS email_validation_server_days",
		"PRIMARY KEY (server, day, provider_group)",
		"email_validation_rows ADD COLUMN IF NOT EXISTS asked JSONB NOT NULL DEFAULT '{}'",
		"email_validation_state ADD COLUMN IF NOT EXISTS mail_refusal_people INTEGER",
		"CHECK (id >= 1)",
		"pg_get_constraintdef(oid)",
		"idx_email_validation_rows_mail_markers ON email_validation_rows (server, id)",
	} {
		assert.Contains(t, text, want)
	}
	assert.Equal(t, 1, strings.Count(text, "CREATE TABLE"), "the one new table is the day counts")
	assert.NotContains(t, text, "DROP TABLE")
	assert.NotContains(t, text, "UPDATE email_validation")
	assert.NotContains(t, text, "INSERT")
	assert.NotContains(t, text, "conname = 'email_validation_state_id_check'", "the constraint is found by its definition, not by a guessed name")
}

// v62's definitions stay v62's: the new columns are not among them.
func TestV64Migration_LeavesV62WithItsOwnColumns(t *testing.T) {
	text := ""
	for _, statement := range append(schema.EmailValidationMailServerDefinitions(), schema.EmailValidationMailLimitsDefinitions()...) {
		text += statement + "\n"
	}
	assert.NotContains(t, text, "first_server")
	assert.NotContains(t, text, "INTEGER NOT NULL DEFAULT 1")
}

// asV62 turns a fresh workspace database into one as v62 left it: no server columns, and the check that allows the row 1 only.
func asV62(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, statement := range []string{
		`DROP INDEX IF EXISTS idx_email_validation_rows_mail_markers`,
		`ALTER TABLE email_validation_pace_starts DROP COLUMN server`,
		`ALTER TABLE email_validation_lane_checks DROP COLUMN server`,
		`ALTER TABLE email_validation_rows DROP COLUMN server`,
		`ALTER TABLE email_validation_rows DROP COLUMN first_server`,
		`ALTER TABLE email_validation_state DROP COLUMN asked_host`,
		`ALTER TABLE email_validation_state DROP COLUMN failing_since`,
		`ALTER TABLE email_validation_state DROP COLUMN mail_proof_catchall`,
		`ALTER TABLE email_validation_state DROP COLUMN mail_proof_catchall_at`,
		`ALTER TABLE email_validation_state DROP COLUMN stalls_at`,
		`ALTER TABLE email_validation_state DROP COLUMN resting_until`,
		`ALTER TABLE email_validation_state DROP COLUMN rest_bad_tries`,
		`ALTER TABLE email_validation_state DROP COLUMN down_until`,
		`ALTER TABLE email_validation_state DROP COLUMN rest_row_id`,
		`ALTER TABLE email_validation_state DROP COLUMN rest_row_tries`,
		`ALTER TABLE email_validation_rows DROP COLUMN stalled_at`,
		`ALTER TABLE email_validation_rows DROP COLUMN owed_server`,
		`ALTER TABLE email_validation_rows DROP COLUMN owed_at`,
		`DROP TABLE IF EXISTS email_validation_server_days`,
		`ALTER TABLE email_validation_rows DROP COLUMN asked`,
		`ALTER TABLE email_validation_state DROP COLUMN mail_refusal_people`,
		`DO $$ DECLARE c TEXT; BEGIN
			FOR c IN SELECT conname FROM pg_constraint WHERE conrelid = 'email_validation_state'::regclass AND contype = 'c' LOOP
				EXECUTE format('ALTER TABLE email_validation_state DROP CONSTRAINT %I', c);
			END LOOP; END $$`,
		`ALTER TABLE email_validation_state ADD CONSTRAINT email_validation_state_id_check CHECK (id = 1)`,
	} {
		_, err := db.Exec(statement)
		require.NoError(t, err, statement)
	}
}

func relfilenode(t *testing.T, db *sql.DB, table string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.QueryRow(`SELECT relfilenode::bigint FROM pg_class WHERE relname = $1`, table).Scan(&n))
	return n
}

func checkDefinitions(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conrelid = 'email_validation_state'::regclass AND contype = 'c' ORDER BY 1`)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var def string
		require.NoError(t, rows.Scan(&def))
		out = append(out, def)
	}
	return out
}

// T11. A database of 62 with a running job and rows in all five mail states: row 1 and every row are unchanged by the migration, it
// runs twice as it runs once, the tables keep their relfilenode (no rewrite: a column with a constant default is kept in the catalog),
// the columns and the check are those of a new database, any id from 1 up may be written, 0 may not.
func TestV64Migration_OnADatabaseAsV62LeftIt(t *testing.T) {
	db := migrationDatabase(t, false)
	asV62(t, db)
	require.Equal(t, []string{"CHECK ((id = 1))"}, checkDefinitions(t, db))

	var jobID string
	require.NoError(t, db.QueryRow(`INSERT INTO email_validation_jobs (kind, name, state, total, n_waiting, n_retry) VALUES ('upload', 'running job', 'running', 7, 4, 2) RETURNING id`).Scan(&jobID))
	retryAt := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	states := []struct{ email, state, reason string }{
		{"a1@ms.example", "waiting", "ms_invalid_waiting"},
		{"a2@ms.example", "waiting", "ms_invalid_confirmed"},
		{"a3@ms.example", "waiting", "ms_invalid_waiting_again"},
		{"a4@ms.example", "waiting", "ms_invalid_confirmed_again"},
		{"a5@ms.example", "retry", "ms_invalid_once"},
		{"a6@ms.example", "waiting", ""},
		{"a7@ms.example", "retry", ""},
	}
	for i, s := range states {
		var reason any
		if s.reason != "" {
			reason = s.reason
		}
		_, err := db.Exec(`INSERT INTO email_validation_rows (job_id, row_number, email, state, reason_code, retry_at, lane, provider_group, attempts)
			VALUES ($1, $2, $3, $4, $5, $6, 'ms_mail', 'microsoft', 1)`, jobID, i+1, s.email, s.state, reason, retryAt)
		require.NoError(t, err)
	}
	_, err := db.Exec(`INSERT INTO email_validation_pace_starts (started_at, lane, provider_group) VALUES (NOW(), 'port25', 'gmail')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO email_validation_lane_checks (lane, at, answered) VALUES ('ms_mail', NOW(), TRUE)`)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE email_validation_state SET mail_stopped = TRUE, mail_rest_hours = 24, probes_today = 9, canary_ok = TRUE WHERE id = 1`)
	require.NoError(t, err)

	snapshot := func() string {
		var out string
		require.NoError(t, db.QueryRow(`SELECT COALESCE(string_agg(to_jsonb(r)::text, '|' ORDER BY id), '') FROM
			(SELECT id, job_id, row_number, email, state, result, reason_code, retry_at, lane, provider_group, attempts, last_error, checked_at FROM email_validation_rows) r`).Scan(&out))
		var state string
		require.NoError(t, db.QueryRow(`SELECT COALESCE(string_agg((to_jsonb(s) - 'asked_host' - 'failing_since' - 'mail_refusal_people' - 'mail_proof_catchall' - 'mail_proof_catchall_at' - 'stalls_at' - 'resting_until' - 'rest_bad_tries' - 'down_until' - 'rest_row_id' - 'rest_row_tries')::text, '|' ORDER BY id), '') FROM email_validation_state s`).Scan(&state))
		return out + "#" + state
	}
	before := snapshot()
	rowsFile, pacesFile, checksFile, stateFile := relfilenode(t, db, "email_validation_rows"), relfilenode(t, db, "email_validation_pace_starts"),
		relfilenode(t, db, "email_validation_lane_checks"), relfilenode(t, db, "email_validation_state")

	ctx := context.Background()
	run := func() {
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		require.NoError(t, (&V64Migration{}).UpdateWorkspace(ctx, &config.Config{}, &domain.Workspace{ID: "ws1"}, tx))
		require.NoError(t, tx.Commit())
	}
	run()
	once := checkDefinitions(t, db)
	run()
	assert.Equal(t, once, checkDefinitions(t, db), "twice is the same as once")
	assert.Len(t, once, 1)

	fresh := migrationDatabase(t, false)
	assert.Equal(t, checkDefinitions(t, fresh), checkDefinitions(t, db), "the check is the one of a new database")
	assert.Equal(t, []string{"CHECK ((id >= 1))"}, once)
	for _, c := range [][2]string{{"email_validation_pace_starts", "server"}, {"email_validation_lane_checks", "server"}, {"email_validation_rows", "server"}, {"email_validation_rows", "first_server"},
		{"email_validation_rows", "asked"}, {"email_validation_state", "mail_refusal_people"}, {"email_validation_state", "failing_since"},
		{"email_validation_state", "mail_proof_catchall"}, {"email_validation_state", "mail_proof_catchall_at"},
		{"email_validation_state", "stalls_at"}, {"email_validation_state", "resting_until"}, {"email_validation_state", "rest_bad_tries"},
		{"email_validation_state", "down_until"}, {"email_validation_state", "rest_row_id"}, {"email_validation_state", "rest_row_tries"}, {"email_validation_rows", "stalled_at"},
		{"email_validation_rows", "owed_server"}, {"email_validation_rows", "owed_at"}} {
		assert.Equal(t, columnShape(t, fresh, c[0], c[1]), columnShape(t, db, c[0], c[1]), c[0]+"."+c[1])
	}
	assert.Equal(t, tableShape(t, fresh, "email_validation_server_days"), tableShape(t, db, "email_validation_server_days"), "the day table is the one of a new database")
	var markerIndexes int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM pg_indexes WHERE indexname = 'idx_email_validation_rows_mail_markers'`).Scan(&markerIndexes))
	assert.Equal(t, 1, markerIndexes, "the one index that EXPLAIN on 100,000 rows asked for")
	assert.Equal(t, before, snapshot(), "row 1 and every row are as they were")
	assert.Equal(t, rowsFile, relfilenode(t, db, "email_validation_rows"), "no rewrite of the rows")
	assert.Equal(t, pacesFile, relfilenode(t, db, "email_validation_pace_starts"))
	assert.Equal(t, checksFile, relfilenode(t, db, "email_validation_lane_checks"))
	assert.Equal(t, stateFile, relfilenode(t, db, "email_validation_state"))

	var servers, nulls, rowsOnOne int
	require.NoError(t, db.QueryRow(`SELECT COUNT(DISTINCT server), COUNT(*) FILTER (WHERE first_server IS NULL), COUNT(*) FILTER (WHERE server = 1) FROM email_validation_rows`).Scan(&servers, &nulls, &rowsOnOne))
	assert.Equal(t, 1, servers)
	assert.Equal(t, 7, nulls)
	assert.Equal(t, 7, rowsOnOne, "the rows read as server 1")
	// An existing row reads as asked by nobody ({}), and the day table starts empty.
	var asked string
	require.NoError(t, db.QueryRow(`SELECT asked::text FROM email_validation_rows WHERE email = 'a1@ms.example'`).Scan(&asked))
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
	_, err = db.Exec(`DELETE FROM email_validation_server_days`)
	require.NoError(t, err)
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM email_validation_state`).Scan(&n))
	assert.Equal(t, 1, n, "row 1 is not written, no other row is made")
	for _, id := range []int{2, 3, 4, 5, 1000, 2147483647} {
		_, err := db.Exec(`INSERT INTO email_validation_state (id) VALUES ($1)`, id)
		assert.NoError(t, err, "row %d may be written: no upper bound", id)
	}
	_, err = db.Exec(`INSERT INTO email_validation_state (id) VALUES (0)`)
	assert.Error(t, err)
}

// A new database has the same: the columns, the check, any id from 1 up allowed.
func TestV64Migration_ANewDatabaseHasTheSame(t *testing.T) {
	db := migrationDatabase(t, false)
	assert.Equal(t, []string{"CHECK ((id >= 1))"}, checkDefinitions(t, db))
	for _, c := range [][2]string{{"email_validation_pace_starts", "server"}, {"email_validation_lane_checks", "server"}, {"email_validation_rows", "server"}, {"email_validation_rows", "first_server"}} {
		shape := columnShape(t, db, c[0], c[1])
		assert.Contains(t, shape, "integer")
	}
	_, err := db.Exec(`INSERT INTO email_validation_state (id) VALUES (4) ON CONFLICT (id) DO NOTHING`)
	assert.NoError(t, err)
	_, err = db.Exec(`INSERT INTO email_validation_state (id) VALUES (5000)`)
	assert.NoError(t, err)
	_, err = db.Exec(`INSERT INTO email_validation_state (id) VALUES (0)`)
	assert.Error(t, err)
}

// Somebody's open transaction on a table does not hang the server's start: the migration gives up after its lock timeout, says what to
// do, and has changed nothing; once the transaction ends it runs.
func TestV64Migration_AnOpenTransactionOnTheRows(t *testing.T) {
	v64MigrationBesideAnOpenTransaction(t) // how long it took to give up is ..._Timing's (the cost-tests switch)
}

// The time the migration takes to give up: inside 40 seconds. It measures wall-clock time, so it runs only with the cost-tests switch; that it gives up, says what to do,
// changes nothing and runs once the transaction ends is asserted without the clock above.
func TestV64Migration_AnOpenTransactionOnTheRows_Timing(t *testing.T) {
	requireCostTests(t)
	took := v64MigrationBesideAnOpenTransaction(t)
	t.Logf("the migration gave up on the open transaction after %s (bound: under 40s)", took)
	assert.Less(t, took, 40*time.Second)
}

// v64MigrationBesideAnOpenTransaction runs the migration against a table somebody's transaction holds, and answers how long it took to give up.
func v64MigrationBesideAnOpenTransaction(t *testing.T) time.Duration {
	t.Helper()
	db := migrationDatabase(t, false)
	asV62(t, db)
	ctx := context.Background()
	blocker, err := db.Begin()
	require.NoError(t, err)
	_, err = blocker.Exec(`LOCK TABLE email_validation_rows IN ACCESS EXCLUSIVE MODE`)
	require.NoError(t, err)

	run := func() error {
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		if err := (&V64Migration{}).UpdateWorkspace(ctx, &config.Config{}, &domain.Workspace{ID: "ws-busy"}, tx); err != nil {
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
	assert.Equal(t, []string{"CHECK ((id = 1))"}, checkDefinitions(t, db), "nothing was changed")
	require.NoError(t, run())
	assert.Equal(t, []string{"CHECK ((id >= 1))"}, checkDefinitions(t, db))
	return took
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
