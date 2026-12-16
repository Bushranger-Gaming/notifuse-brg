package migrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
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
	"github.com/Notifuse/notifuse/pkg/logger"
)

// recordMigration is the migration of the record of changes: the one place the tests name its type, so a change of its number touches this
// file's name and this line.
func recordMigration() *V65Migration { return &V65Migration{} }

func TestRecordMigration_Metadata(t *testing.T) {
	m := recordMigration()
	assert.True(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	migration, ok := GetRegisteredMigration(m.GetMajorVersion())
	require.True(t, ok)
	assert.IsType(t, recordMigration(), migration)
}

// The code version is the migration's: a code version below it would never run it.
func TestRecordMigration_IsReachableFromTheCodeVersion(t *testing.T) {
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, codeVersion, recordMigration().GetMajorVersion(), "config.VERSION is %q: the migration of the record of changes is above it and never runs", config.VERSION)
}

// The migration runs what a fresh database gets, in the same order, between a lock timeout and its end, and names the database in a failure.
func TestRecordMigration_RunsWhatAFreshDatabaseGets(t *testing.T) {
	for name, tc := range map[string]struct {
		definitions []string
		run         func(db DBExecutor) error
	}{
		"workspace": {schema.SettingChangeWorkspaceDefinitions(), func(db DBExecutor) error {
			return recordMigration().UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
		}},
		"system": {schema.SettingChangeSystemDefinitions(), func(db DBExecutor) error {
			return recordMigration().UpdateSystem(context.Background(), &config.Config{}, db)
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
			assert.ErrorContains(t, err, "the migration of the record of changes")

			mock.ExpectExec(regexp.QuoteMeta(`SET LOCAL lock_timeout = '20s'`)).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec(regexp.QuoteMeta(tc.definitions[0])).WillReturnError(&pq.Error{Code: "55P03"})
			err = tc.run(db)
			require.Error(t, err)
			assert.ErrorContains(t, err, recordMigrationLockTimeout)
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
	name := fmt.Sprintf("record_migration_%d", time.Now().UnixNano())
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

// takeTheRecordOff puts a database back to where the version before the migration left it: no record, no function of it, no trigger. The
// functions are the ones the code lists, so a function added later is taken off as well.
func takeTheRecordOff(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.Exec(`DROP TABLE IF EXISTS setting_changes, setting_change_failures`)
	require.NoError(t, err)
	for _, name := range schema.SettingChangeFunctionNames() {
		_, err := db.Exec(`DROP FUNCTION IF EXISTS ` + name + ` CASCADE`)
		require.NoError(t, err, name)
	}
}

func recordObjects(t *testing.T, db *sql.DB) (tables, functions, triggers int) {
	t.Helper()
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM information_schema.tables WHERE table_name IN ('setting_changes', 'setting_change_failures')`).Scan(&tables))
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM pg_proc WHERE proname = ANY($1)`, pq.Array(schema.SettingChangeFunctionNames())).Scan(&functions))
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal AND tgname LIKE 'setting\_change%'`).Scan(&triggers))
	return
}

func snapshot(t *testing.T, db *sql.DB, table string) string {
	t.Helper()
	var text string
	require.NoError(t, db.QueryRow(`SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY to_jsonb(t)::text)::text, '') FROM `+table+` t`).Scan(&text))
	return text
}

// A workspace database as the version before the migration left it, with rows in the watched tables: the migration makes the record and the triggers, writes no row, touches
// no row, runs twice, and leaves what a fresh workspace has; the next change is recorded.
func TestRecordMigration_OnAWorkspaceDatabaseWithRows(t *testing.T) {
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
	require.NoError(t, recordMigration().UpdateWorkspace(ctx, &config.Config{}, workspace, db))
	tables, functions, triggers = recordObjects(t, db)
	assert.Equal(t, 2, tables)
	assert.Equal(t, len(schema.SettingChangeFunctionNames()), functions, "every function of the record is there")
	assert.Equal(t, 2+3*len(schema.SettingChangeWorkspaceTables), triggers, "three on each watched table, two that keep the record itself")

	// twice: the same
	require.NoError(t, recordMigration().UpdateWorkspace(ctx, &config.Config{}, workspace, db))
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
	require.NoError(t, database.SetMigrationWho(ctx, tx, 7.0))
	_, err = tx.Exec(`UPDATE sender_domains SET daily_cap = 500 WHERE domain = 'mail.example.com'`)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	var kind, who string
	require.NoError(t, db.QueryRow(`SELECT who_kind, who FROM setting_changes`).Scan(&kind, &who))
	assert.Equal(t, "migration", kind)
	assert.Equal(t, "v7", who)

	// a fresh workspace gets the same functions, to the letter
	fresh := migrationDatabase(t, false)
	definitions := func(db *sql.DB) string {
		var text string
		require.NoError(t, db.QueryRow(`SELECT string_agg(pg_get_functiondef(p.oid), E'\n' ORDER BY p.proname) FROM pg_proc p WHERE p.proname = ANY($1)`, pq.Array(schema.SettingChangeFunctionNames())).Scan(&text))
		return text
	}
	assert.Equal(t, definitions(fresh), definitions(db))
}

// A system database as the version before the migration left it: the migration makes the record and the one trigger of workspaces, touches no row and writes none.
func TestRecordMigration_OnASystemDatabaseWithRows(t *testing.T) {
	db := settingChangeScratchDatabase(t)
	require.NoError(t, database.InitializeDatabase(db, nil))
	takeTheRecordOff(t, db)
	_, err := db.Exec(`INSERT INTO workspaces (id, name, settings, created_at, updated_at) VALUES ('ws', 'Acme', '{"timezone":"UTC"}', now(), now())`)
	require.NoError(t, err)
	was := snapshot(t, db, "workspaces")

	for i := 0; i < 2; i++ {
		require.NoError(t, recordMigration().UpdateSystem(context.Background(), &config.Config{}, db))
	}
	tables, functions, triggers := recordObjects(t, db)
	assert.Equal(t, 2, tables)
	assert.Equal(t, len(schema.SettingChangeFunctionNames()), functions, "every function of the record is there")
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

// The migration does not hang on a lock somebody else holds: after its timeout it fails, names the database and says that nothing was changed.
func TestRecordMigration_DoesNotHangOnALockSomebodyHolds(t *testing.T) {
	db := settingChangeScratchDatabase(t)
	require.NoError(t, database.InitializeDatabase(db, nil))
	takeTheRecordOff(t, db)
	_, err := db.Exec(`INSERT INTO workspaces (id, name, settings, created_at, updated_at) VALUES ('ws', 'Acme', '{}', now(), now())`)
	require.NoError(t, err)

	holder, err := db.Begin()
	require.NoError(t, err)
	defer func() { _ = holder.Rollback() }()
	_, err = holder.Exec(`UPDATE workspaces SET name = 'Acme, being saved' WHERE id = 'ws'`)
	require.NoError(t, err)

	was := recordMigrationLockTimeout
	recordMigrationLockTimeout = "300ms"
	defer func() { recordMigrationLockTimeout = was }()

	tx, err := db.Begin()
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	started := time.Now()
	err = recordMigration().UpdateSystem(context.Background(), &config.Config{}, tx)
	require.Error(t, err)
	assert.Less(t, time.Since(started), 5*time.Second, "it stops at its timeout and does not wait for the holder")
	assert.ErrorContains(t, err, "the system database")
	assert.ErrorContains(t, err, "nothing was changed")
	var pgErr *pq.Error
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, pq.ErrorCode("55P03"), pgErr.Code)
}

// The manager, on a database at the version before, under a lock somebody holds: it fails clean within the migration's timeout, names the
// database, says that nothing was changed, and leaves the version where it was. Once the lock is let go, the same start migrates.
func TestRecordMigration_TheManagerDoesNotHangOnALockSomebodyHolds(t *testing.T) {
	db := settingChangeScratchDatabase(t)
	require.NoError(t, database.InitializeDatabase(db, nil))
	takeTheRecordOff(t, db)
	manager := NewManager(logger.NewLoggerWithLevel("error"))
	ctx := context.Background()
	version := recordMigration().GetMajorVersion()
	require.NoError(t, manager.SetCurrentDBVersion(ctx, db, version-1))

	holder, err := db.Begin()
	require.NoError(t, err)
	defer func() { _ = holder.Rollback() }()
	_, err = holder.Exec(`LOCK TABLE workspaces IN ROW EXCLUSIVE MODE`)
	require.NoError(t, err)

	was := recordMigrationLockTimeout
	recordMigrationLockTimeout = "300ms"
	defer func() { recordMigrationLockTimeout = was }()

	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	started := time.Now()
	err = manager.RunMigrations(runCtx, &config.Config{}, db)
	require.Error(t, err)
	assert.Less(t, time.Since(started), 5*time.Second, "the start stops at the migration's timeout and does not wait for the holder")
	assert.ErrorContains(t, err, "the migration of the record of changes failed for the system database")
	assert.ErrorContains(t, err, "nothing was changed")
	stamped, err, _ := manager.GetCurrentDBVersion(ctx, db)
	require.NoError(t, err)
	assert.Equal(t, version-1, stamped, "the version was not moved")
	tables, functions, triggers := recordObjects(t, db)
	assert.Zero(t, tables+functions+triggers, "nothing of the record was made")

	require.NoError(t, holder.Rollback())
	err = manager.RunMigrations(ctx, &config.Config{}, db)
	if err != nil {
		require.ErrorIs(t, err, ErrRestartRequired)
	}
	stamped, err, _ = manager.GetCurrentDBVersion(ctx, db)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, stamped, version)
	tables, functions, triggers = recordObjects(t, db)
	assert.Equal(t, 2, tables)
	assert.Equal(t, len(schema.SettingChangeFunctionNames()), functions)
	assert.Equal(t, 2+3*len(schema.SettingChangeSystemTables), triggers)
}

// F6. A database stamped with the version of the migration that makes the record, or with no version yet, and without the record, is not a
// database a migration will repair: the start refuses it with the way to repair it, and does not stamp the version over it.
func TestRecordMigration_AStartRefusesADatabaseThatLacksTheRecord(t *testing.T) {
	ctx := context.Background()
	version := recordMigration().GetMajorVersion()
	versionOf := func(manager *Manager, db *sql.DB) (float64, bool) {
		stamped, err, found := manager.GetCurrentDBVersion(ctx, db)
		require.NoError(t, err)
		return stamped, found
	}
	newDatabase := func(t *testing.T) (*sql.DB, *Manager) {
		db := settingChangeScratchDatabase(t)
		require.NoError(t, database.InitializeDatabase(db, nil))
		return db, NewManager(logger.NewLoggerWithLevel("error"))
	}

	t.Run("stamped with its version, and no record at all", func(t *testing.T) {
		db, manager := newDatabase(t)
		takeTheRecordOff(t, db)
		require.NoError(t, manager.SetCurrentDBVersion(ctx, db, version))

		err := manager.RunMigrations(ctx, &config.Config{}, db)
		require.ErrorIs(t, err, ErrRecordOfChangesMissing)
		assert.ErrorContains(t, err, "the table setting_changes")
		assert.ErrorContains(t, err, "To repair it")
		assert.ErrorContains(t, err, fmt.Sprintf("VALUES ('db_version', '%.0f')", version-1), "the sentence names the version to put back")
		stamped, _ := versionOf(manager, db)
		assert.Equal(t, version, stamped, "the version is not touched")
		tables, functions, triggers := recordObjects(t, db)
		assert.Zero(t, tables+functions+triggers, "nothing was made")
	})

	t.Run("the first start, stopped half way: the tables are there, the version is not, the record is not", func(t *testing.T) {
		db, manager := newDatabase(t)
		takeTheRecordOff(t, db)
		_, err := db.Exec(`DELETE FROM settings WHERE key = 'db_version'`)
		require.NoError(t, err)

		err = manager.RunMigrations(ctx, &config.Config{}, db)
		require.ErrorIs(t, err, ErrRecordOfChangesMissing)
		assert.ErrorContains(t, err, "has no version yet")
		_, found := versionOf(manager, db)
		assert.False(t, found, "the manager did not stamp a version over the hole")
	})

	// The table is there and the triggers are not (Ops' first aid when the trigger misbehaves, while the version stays): the server starts, which is
	// what P5 of the last round asks, and says so loudly (TestRecordMigration_AStartOnAnIncompleteRecordGoesOnAndSaysSo).
	t.Run("stamped, with the tables and without the triggers: it starts", func(t *testing.T) {
		db, manager := newDatabase(t)
		for _, statement := range schema.SettingChangeDropTriggerDefinitions(schema.SettingChangeSystemTables) {
			_, err := db.Exec(statement)
			require.NoError(t, err)
		}
		require.NoError(t, manager.SetCurrentDBVersion(ctx, db, version))
		require.NoError(t, manager.RunMigrations(ctx, &config.Config{}, db))
		stamped, _ := versionOf(manager, db)
		assert.Equal(t, version, stamped, "the version is not touched")
	})

	t.Run("stamped one below it: the migration makes the record, as it should", func(t *testing.T) {
		db, manager := newDatabase(t)
		takeTheRecordOff(t, db)
		require.NoError(t, manager.SetCurrentDBVersion(ctx, db, version-1))
		if err := manager.RunMigrations(ctx, &config.Config{}, db); err != nil {
			require.ErrorIs(t, err, ErrRestartRequired)
		}
		tables, functions, triggers := recordObjects(t, db)
		assert.Equal(t, 2, tables)
		assert.Equal(t, len(schema.SettingChangeFunctionNames()), functions)
		assert.Equal(t, 2+3*len(schema.SettingChangeSystemTables), triggers)
	})

	t.Run("the repair the sentence gives works", func(t *testing.T) {
		db, manager := newDatabase(t)
		takeTheRecordOff(t, db)
		require.NoError(t, manager.SetCurrentDBVersion(ctx, db, version))
		require.ErrorIs(t, manager.RunMigrations(ctx, &config.Config{}, db), ErrRecordOfChangesMissing)
		_, err := db.Exec(fmt.Sprintf(`INSERT INTO settings (key, value) VALUES ('db_version', '%.0f') ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, version-1))
		require.NoError(t, err)
		if err := manager.RunMigrations(ctx, &config.Config{}, db); err != nil {
			require.ErrorIs(t, err, ErrRestartRequired)
		}
		assert.NoError(t, database.CheckRecordOfChangesInSystemDatabase(ctx, db))
	})

	t.Run("a database that has the record starts", func(t *testing.T) {
		db, manager := newDatabase(t)
		require.NoError(t, manager.SetCurrentDBVersion(ctx, db, version))
		if err := manager.RunMigrations(ctx, &config.Config{}, db); err != nil {
			require.ErrorIs(t, err, ErrRestartRequired)
		}
	})
}

// F6. On an existing database neither the initializer nor the manager touches the record: the functions and the triggers are the same rows, not
// written again with the same text (a catalogue row written again has a new xmin).
func TestRecordMigration_AStartDoesNotTouchTheRecordOfAnExistingDatabase(t *testing.T) {
	ctx := context.Background()
	db := settingChangeScratchDatabase(t)
	require.NoError(t, database.InitializeDatabase(db, nil))
	manager := NewManager(logger.NewLoggerWithLevel("error"))
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	require.NoError(t, manager.SetCurrentDBVersion(ctx, db, codeVersion))

	// the catalogue rows of the record: which row, and the transaction that wrote it
	snapshot := func() string {
		var text string
		require.NoError(t, db.QueryRow(`SELECT coalesce(string_agg(kind || ':' || name || ':' || xmin, ' ' ORDER BY kind, name), '') FROM (
				SELECT 'function' AS kind, proname::text AS name, xmin::text AS xmin FROM pg_proc WHERE proname = ANY($1)
				UNION ALL
				SELECT 'trigger', tgname::text, xmin::text FROM pg_trigger WHERE NOT tgisinternal AND tgname LIKE 'setting\_change%') AS rows`,
			pq.Array(schema.SettingChangeFunctionNames())).Scan(&text))
		return text
	}
	before := snapshot()
	require.NotEmpty(t, before)
	assert.Contains(t, before, "trigger:setting_change_made:")

	for i := 0; i < 2; i++ {
		require.NoError(t, database.InitializeDatabase(db, nil), "the start of an existing database")
		if err := manager.RunMigrations(ctx, &config.Config{}, db); err != nil {
			require.ErrorIs(t, err, ErrRestartRequired)
		}
	}
	assert.Equal(t, before, snapshot(), "the start wrote none of the functions or the triggers again")
}

// F7. The manager does not wait without end for the name lock of a workspace: held elsewhere (by a deletion, which waits for the rows the
// migration holds), it fails clean inside its timeout, names the workspace, and the start tries again.
func TestRecordMigration_TheManagerDoesNotWaitWithoutEndForANameLock(t *testing.T) {
	dsn := os.Getenv("NOTIFUSE_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("NOTIFUSE_TEST_PG_DSN is not set; skipping the real-PostgreSQL check")
	}
	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	port, err := strconv.Atoi(parsed.Port())
	require.NoError(t, err)
	password, _ := parsed.User.Password()
	cfg := &config.Config{Database: config.DatabaseConfig{Host: parsed.Hostname(), Port: port, User: parsed.User.Username(), Password: password,
		DBName: "postgres", Prefix: "notifuse", SSLMode: "disable"}}
	dbName, err := database.WorkspaceDatabaseName(cfg.Database.Prefix, "wslocked")
	require.NoError(t, err)

	held, release := make(chan struct{}), make(chan struct{})
	holderDone := make(chan error, 1)
	go func() {
		holderDone <- database.WithWorkspaceDatabaseLock(context.Background(), &cfg.Database, dbName, func(context.Context, *sql.DB) error {
			close(held)
			<-release
			return nil
		})
	}()
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatal("the lock was not taken")
	}
	defer func() {
		close(release)
		require.NoError(t, <-holderDone)
	}()

	db := settingChangeScratchDatabase(t)
	require.NoError(t, database.InitializeDatabase(db, nil))
	tx, err := db.Begin()
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	was := nameLockWait
	nameLockWait = 500 * time.Millisecond
	defer func() { nameLockWait = was }()

	manager := NewManager(logger.NewLoggerWithLevel("error"))
	started := time.Now()
	migrate, err := manager.lookAgainUnderNameLock(context.Background(), cfg, tx, "wslocked")
	assert.False(t, migrate)
	require.ErrorIs(t, err, database.ErrWorkspaceNameLockBusy)
	assert.Less(t, time.Since(started), 5*time.Second, "it fails at its timeout and does not wait for the holder")
	assert.ErrorContains(t, err, "wslocked")
	assert.ErrorContains(t, err, "tried again at the next start")
}
