package migrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

func TestV64Migration_Metadata(t *testing.T) {
	m := &V64Migration{}
	assert.Equal(t, 64.0, m.GetMajorVersion())
	assert.True(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	migration, ok := GetRegisteredMigration(64.0)
	require.True(t, ok)
	assert.IsType(t, &V64Migration{}, migration)
}

// The code version is the migration's: a code version below it would never run it.
func TestV64Migration_IsReachableFromTheCodeVersion(t *testing.T) {
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, codeVersion, 64.0, "config.VERSION is %q: v64 is above it and never runs", config.VERSION)
}

// The migration runs what a fresh database gets, in the same order, between a lock timeout and its end, and names the database in a failure.
func TestV64Migration_RunsWhatAFreshDatabaseGets(t *testing.T) {
	for name, tc := range map[string]struct {
		definitions []string
		run         func(db DBExecutor) error
	}{
		"workspace": {schema.SettingChangeWorkspaceDefinitions(), func(db DBExecutor) error {
			return (&V64Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
		}},
		"system": {schema.SettingChangeSystemDefinitions(), func(db DBExecutor) error {
			return (&V64Migration{}).UpdateSystem(context.Background(), &config.Config{}, db)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer func() { _ = db.Close() }()
			mock.ExpectExec(regexp.QuoteMeta(`SET LOCAL lock_timeout = '20s'`)).WillReturnResult(sqlmock.NewResult(0, 0))
			for _, statement := range tc.definitions {
				mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
			}
			mock.ExpectExec(regexp.QuoteMeta(`SET LOCAL lock_timeout TO DEFAULT`)).WillReturnResult(sqlmock.NewResult(0, 0))
			require.NoError(t, tc.run(db))
			require.NoError(t, mock.ExpectationsWereMet())

			// a statement that fails, and a lock that is held too long
			sentinel := errors.New("no room")
			mock.ExpectExec(regexp.QuoteMeta(`SET LOCAL lock_timeout = '20s'`)).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec(regexp.QuoteMeta(tc.definitions[0])).WillReturnError(sentinel)
			err = tc.run(db)
			require.ErrorIs(t, err, sentinel)
			assert.ErrorContains(t, err, "v64")

			mock.ExpectExec(regexp.QuoteMeta(`SET LOCAL lock_timeout = '20s'`)).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec(regexp.QuoteMeta(tc.definitions[0])).WillReturnError(&pq.Error{Code: "55P03"})
			err = tc.run(db)
			require.Error(t, err)
			assert.ErrorContains(t, err, "20 seconds")
			assert.ErrorContains(t, err, "nothing was changed")
		})
	}
}

// settingChangeScratchDatabase makes an empty database of its own and drops it at the end.
func settingChangeScratchDatabase(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("NOTIFUSE_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("NOTIFUSE_TEST_PG_DSN is not set; skipping the real-PostgreSQL check")
	}
	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })
	name := fmt.Sprintf("v64_migration_%d", time.Now().UnixNano())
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
	return db
}

// takeTheRecordOff puts a database back to where v63 left it: no record, no function of it, no trigger.
func takeTheRecordOff(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, statement := range []string{
		`DROP TABLE IF EXISTS setting_changes, setting_change_failures`,
		`DROP FUNCTION IF EXISTS record_setting_change() CASCADE`,
		`DROP FUNCTION IF EXISTS setting_changes_guard() CASCADE`,
		`DROP FUNCTION IF EXISTS clean_setting_changes(integer)`,
		`DROP FUNCTION IF EXISTS setting_changes_walk(text, text, jsonb, jsonb)`,
		`DROP FUNCTION IF EXISTS setting_changes_entry(text, jsonb, jsonb)`,
		`DROP FUNCTION IF EXISTS setting_changes_clean(jsonb)`,
		`DROP FUNCTION IF EXISTS setting_changes_hidden_key(text)`,
	} {
		_, err := db.Exec(statement)
		require.NoError(t, err, statement)
	}
}

func recordObjects(t *testing.T, db *sql.DB) (tables, functions, triggers int) {
	t.Helper()
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM information_schema.tables WHERE table_name IN ('setting_changes', 'setting_change_failures')`).Scan(&tables))
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM pg_proc WHERE proname IN ('record_setting_change', 'setting_changes_guard', 'clean_setting_changes', 'setting_changes_walk', 'setting_changes_entry', 'setting_changes_clean', 'setting_changes_hidden_key')`).Scan(&functions))
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal AND tgname LIKE 'setting\_change%'`).Scan(&triggers))
	return
}

func snapshot(t *testing.T, db *sql.DB, table string) string {
	t.Helper()
	var text string
	require.NoError(t, db.QueryRow(`SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY to_jsonb(t)::text)::text, '') FROM `+table+` t`).Scan(&text))
	return text
}

// A workspace database as v63 left it, with rows in the watched tables: the migration makes the record and the triggers, writes no row, touches
// no row, runs twice, and leaves what a fresh workspace has; the next change is recorded.
func TestV64Migration_OnAWorkspaceDatabaseWithRows(t *testing.T) {
	db := migrationDatabase(t, false)
	ctx := context.Background()
	takeTheRecordOff(t, db)
	tables, functions, triggers := recordObjects(t, db)
	require.Zero(t, tables+functions+triggers)

	_, err := db.Exec(`INSERT INTO sender_domains (domain, daily_cap) VALUES ('mail.example.com', 480)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO night_pauses (kind, ref, mode, from_time, to_time) VALUES ('sender', 'mail.example.com', 'hours', '01:00', '05:00')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO automations (id, workspace_id, name, status, tags, exit_on_reply, trigger_config, root_node_id, nodes)
		VALUES ('f1', 'ws', 'Flow', 'draft', '{}', false, '{}', 'n1', '[{"id":"n1","type":"email","config":{}}]')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO broadcasts (id, workspace_id, name, status, tags, audience, schedule, test_settings, created_at, updated_at)
		VALUES ('b1', 'ws', 'Broadcast', 'draft', '{}', '{}', '{}', '{}', now(), now())`)
	require.NoError(t, err)
	before := map[string]string{}
	for _, table := range []string{"sender_domains", "night_pauses", "automations", "broadcasts"} {
		before[table] = snapshot(t, db, table)
	}

	workspace := &domain.Workspace{ID: "ws"}
	require.NoError(t, (&V64Migration{}).UpdateWorkspace(ctx, &config.Config{}, workspace, db))
	tables, functions, triggers = recordObjects(t, db)
	assert.Equal(t, 2, tables)
	assert.Equal(t, 7, functions)
	assert.Equal(t, 2+3*len(schema.SettingChangeWorkspaceTables), triggers, "three on each watched table, two that keep the record itself")

	// twice: the same
	require.NoError(t, (&V64Migration{}).UpdateWorkspace(ctx, &config.Config{}, workspace, db))
	tables2, functions2, triggers2 := recordObjects(t, db)
	assert.Equal(t, []int{tables, functions, triggers}, []int{tables2, functions2, triggers2})

	var rows int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM setting_changes`).Scan(&rows))
	assert.Zero(t, rows, "the migration writes no row, and records none of the rows that were there")
	for table, was := range before {
		assert.Equal(t, was, snapshot(t, db, table), "%s is not touched", table)
	}

	// the next change is recorded, by the migration when a migration makes it
	tx, err := db.Begin()
	require.NoError(t, err)
	require.NoError(t, database.SetMigrationWho(ctx, tx, 65.0))
	_, err = tx.Exec(`UPDATE sender_domains SET daily_cap = 500 WHERE domain = 'mail.example.com'`)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	var kind, who string
	require.NoError(t, db.QueryRow(`SELECT who_kind, who FROM setting_changes`).Scan(&kind, &who))
	assert.Equal(t, "migration", kind)
	assert.Equal(t, "v65", who)

	// a fresh workspace gets the same functions, to the letter
	fresh := migrationDatabase(t, false)
	definitions := func(db *sql.DB) string {
		var text string
		require.NoError(t, db.QueryRow(`SELECT string_agg(pg_get_functiondef(p.oid), E'\n' ORDER BY p.proname) FROM pg_proc p WHERE p.proname IN ('record_setting_change', 'setting_changes_guard', 'clean_setting_changes', 'setting_changes_walk', 'setting_changes_entry', 'setting_changes_clean', 'setting_changes_hidden_key')`).Scan(&text))
		return text
	}
	assert.Equal(t, definitions(fresh), definitions(db))
}

// A system database as v63 left it: the migration makes the record and the one trigger of workspaces, touches no row and writes none.
func TestV64Migration_OnASystemDatabaseWithRows(t *testing.T) {
	db := settingChangeScratchDatabase(t)
	require.NoError(t, database.InitializeDatabase(db, nil))
	takeTheRecordOff(t, db)
	_, err := db.Exec(`INSERT INTO workspaces (id, name, settings, created_at, updated_at) VALUES ('ws', 'Acme', '{"timezone":"UTC"}', now(), now())`)
	require.NoError(t, err)
	was := snapshot(t, db, "workspaces")

	for i := 0; i < 2; i++ {
		require.NoError(t, (&V64Migration{}).UpdateSystem(context.Background(), &config.Config{}, db))
	}
	tables, functions, triggers := recordObjects(t, db)
	assert.Equal(t, 2, tables)
	assert.Equal(t, 7, functions)
	assert.Equal(t, 2+3*len(schema.SettingChangeSystemTables), triggers)
	var rows int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM setting_changes`).Scan(&rows))
	assert.Zero(t, rows)
	assert.Equal(t, was, snapshot(t, db, "workspaces"))

	_, err = db.Exec(`UPDATE workspaces SET name = 'Acme 2' WHERE id = 'ws'`)
	require.NoError(t, err)
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM setting_changes WHERE what = 'workspaces' AND which = 'ws'`).Scan(&rows))
	assert.Equal(t, 1, rows)
}
