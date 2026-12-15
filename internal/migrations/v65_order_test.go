package migrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// versionLog is a logger that keeps the versions the manager says it executes, in the order it says them.
type versionLog struct {
	mu       *sync.Mutex
	executed *[]string
	fields   map[string]interface{}
}

func newVersionLog() *versionLog {
	return &versionLog{mu: &sync.Mutex{}, executed: &[]string{}, fields: map[string]interface{}{}}
}

func (l *versionLog) Info(msg string) {
	if msg != "Executing migration" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	*l.executed = append(*l.executed, fmt.Sprint(l.fields["version"]))
}
func (l *versionLog) Debug(string) {}
func (l *versionLog) Warn(string)  {}
func (l *versionLog) Error(string) {}
func (l *versionLog) Fatal(string) {}
func (l *versionLog) WithField(key string, value interface{}) logger.Logger {
	return l.WithFields(map[string]interface{}{key: value})
}
func (l *versionLog) WithFields(fields map[string]interface{}) logger.Logger {
	merged := map[string]interface{}{}
	for k, v := range l.fields {
		merged[k] = v
	}
	for k, v := range fields {
		merged[k] = v
	}
	return &versionLog{mu: l.mu, executed: l.executed, fields: merged}
}

// inTheWindow keeps the versions from 64 to 65 of what the manager said it executed: a migration after 65 is none of this test's business.
func inTheWindow(executed []string) []string {
	var out []string
	for _, v := range executed {
		if v == "64" || v == "65" {
			out = append(out, v)
		}
	}
	return out
}

func (l *versionLog) versions() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), *l.executed...)
}

// reopeningConnector gives the manager a new connection to the workspace database each time it asks, as the real one does: the manager closes
// what it is given when a migration is done, and the next migration of the same start asks again.
type reopeningConnector struct{ dsn string }

func (c reopeningConnector) connectToWorkspace(ctx context.Context, cfg *config.DatabaseConfig, workspaceID string) (*sql.DB, error) {
	return sql.Open("postgres", c.dsn)
}

// connectorTo is a reopeningConnector for the database a test helper made.
func connectorTo(t *testing.T, db *sql.DB) reopeningConnector {
	t.Helper()
	var name string
	require.NoError(t, db.QueryRow(`SELECT current_database()`).Scan(&name))
	parsed, err := url.Parse(os.Getenv("NOTIFUSE_TEST_PG_DSN"))
	require.NoError(t, err)
	parsed.Path = "/" + name
	return reopeningConnector{dsn: parsed.String()}
}

// startThe runs a start of the manager on the system database; a start that asks for a restart is a start that worked.
func startThe(t *testing.T, manager *Manager, system *sql.DB) {
	t.Helper()
	err := manager.RunMigrations(context.Background(), &config.Config{}, system)
	if err != nil && !errors.Is(err, ErrRestartRequired) {
		require.NoError(t, err)
	}
}

// The record of changes is the migration after the checker servers': a system database and a workspace database as 63 left them (no server
// columns, the check that allows the row 1 only, no record) are brought to 65 by one start, v64 first and then v65, and each leaves what its
// own says. The way back to 64 is the documented one (the triggers off, the version put back): 64's own stays, nothing of the record is
// written, and the next start at 65 makes the record again and runs only v65. The way back from 64 to 63 is the checker servers' own
// (internal/migrations/email_validation_servers_way_back.sql, TestEmailValidationServersWayBack...), run on databases that now hold the record.
func TestMigrationOrder_63To64To65AndTheWayBack(t *testing.T) {
	ctx := context.Background()

	// the versions are a chain: 64 and 65 follow 63 with no gap (a later migration may follow 65: only this window is looked at)
	var window []float64
	for _, migration := range GetRegisteredMigrations() {
		if v := migration.GetMajorVersion(); v > 63 && v <= 65 {
			window = append(window, v)
		}
	}
	require.Equal(t, []float64{64, 65}, window, "the migrations from 64 to 65, in the order they run")
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	require.GreaterOrEqual(t, codeVersion, 65.0)

	system := settingChangeScratchDatabase(t)
	require.NoError(t, database.InitializeDatabase(system, nil))
	workspaceDB := migrationDatabase(t, false)
	fresh := migrationDatabase(t, false)

	// as 63 left them
	takeTheRecordOff(t, system)
	takeTheRecordOff(t, workspaceDB)
	asV62(t, workspaceDB)
	require.Equal(t, []string{"CHECK ((id = 1))"}, checkDefinitions(t, workspaceDB))
	_, err = system.Exec(`INSERT INTO workspaces (id, name, settings, created_at, updated_at) VALUES ('ws1', 'Acme', '{"timezone":"UTC"}', now(), now())`)
	require.NoError(t, err)
	tables, functions, triggers := recordObjects(t, workspaceDB)
	require.Zero(t, tables+functions+triggers)
	tables, functions, triggers = recordObjects(t, system)
	require.Zero(t, tables+functions+triggers)

	said := newVersionLog()
	manager := NewManager(said)
	manager.connector = connectorTo(t, workspaceDB)
	require.NoError(t, manager.SetCurrentDBVersion(ctx, system, 63))

	// 63 to 65 in one start
	startThe(t, manager, system)
	assert.Equal(t, []string{"64", "65"}, inTheWindow(said.versions()), "v64 runs before v65")
	stamped, err, _ := manager.GetCurrentDBVersion(ctx, system)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, stamped, 65.0)

	// what v64 left in the workspace database
	assert.Equal(t, []string{"CHECK ((id >= 1))"}, checkDefinitions(t, workspaceDB))
	assert.Contains(t, columnShape(t, workspaceDB, "email_validation_rows", "server"), "integer")
	_, err = workspaceDB.Exec(`INSERT INTO email_validation_state (id) VALUES (5)`)
	require.NoError(t, err, "a server from 2 up may be written")
	// what v65 left, in both
	tables, functions, triggers = recordObjects(t, workspaceDB)
	freshTables, freshFunctions, freshTriggers := recordObjects(t, fresh)
	assert.Equal(t, []int{freshTables, freshFunctions, freshTriggers}, []int{tables, functions, triggers}, "the workspace has what a fresh workspace has")
	assert.Equal(t, 2+3*len(schema.SettingChangeWorkspaceTables), triggers)
	tables, functions, triggers = recordObjects(t, system)
	assert.Equal(t, 2, tables)
	assert.Equal(t, len(schema.SettingChangeFunctionNames()), functions)
	assert.Equal(t, 2+3*len(schema.SettingChangeSystemTables), triggers)

	// the way back to 64: the triggers off, the version put back
	for _, statement := range schema.SettingChangeDropTriggerDefinitions(schema.SettingChangeSystemTables) {
		_, err := system.Exec(statement)
		require.NoError(t, err, statement)
	}
	for _, statement := range schema.SettingChangeDropTriggerDefinitions(schema.SettingChangeWorkspaceTables) {
		_, err := workspaceDB.Exec(statement)
		require.NoError(t, err, statement)
	}
	require.NoError(t, manager.SetCurrentDBVersion(ctx, system, 64))
	_, _, systemTriggers := recordObjects(t, system)
	_, _, workspaceTriggers := recordObjects(t, workspaceDB)
	assert.Equal(t, []int{2, 2}, []int{systemTriggers, workspaceTriggers}, "only the two that keep the record itself are left, in both databases")
	_, err = workspaceDB.Exec(`INSERT INTO sender_domains (domain, daily_cap) VALUES ('mail.example.com', 480)`)
	require.NoError(t, err)
	_, err = workspaceDB.Exec(`UPDATE sender_domains SET daily_cap = 500 WHERE domain = 'mail.example.com'`)
	require.NoError(t, err)
	var workspaceRows int
	require.NoError(t, workspaceDB.QueryRow(`SELECT count(*) FROM setting_changes`).Scan(&workspaceRows))
	assert.Zero(t, workspaceRows, "with the triggers off nothing of a workspace database is recorded either")
	var rows int
	require.NoError(t, system.QueryRow(`SELECT count(*) FROM setting_changes`).Scan(&rows))
	was := rows
	_, err = system.Exec(`UPDATE workspaces SET name = 'Acme, with the triggers off' WHERE id = 'ws1'`)
	require.NoError(t, err)
	require.NoError(t, system.QueryRow(`SELECT count(*) FROM setting_changes`).Scan(&rows))
	assert.Equal(t, was, rows, "with the triggers off nothing is recorded, and nothing fails")
	assert.Equal(t, []string{"CHECK ((id >= 1))"}, checkDefinitions(t, workspaceDB), "64's own stays")
	assert.Contains(t, columnShape(t, workspaceDB, "email_validation_rows", "server"), "integer")

	// forward again: only v65 runs, and the record is made again
	again := newVersionLog()
	manager = NewManager(again)
	manager.connector = connectorTo(t, workspaceDB)
	startThe(t, manager, system)
	assert.Equal(t, []string{"65"}, inTheWindow(again.versions()), "the start at 64 runs v65 and not v64 again")
	stamped, err, _ = manager.GetCurrentDBVersion(ctx, system)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, stamped, 65.0)
	_, systemFunctions, systemTriggers := recordObjects(t, system)
	assert.Equal(t, len(schema.SettingChangeFunctionNames()), systemFunctions)
	assert.Equal(t, 2+3*len(schema.SettingChangeSystemTables), systemTriggers)
	_, _, workspaceTriggers = recordObjects(t, workspaceDB)
	assert.Equal(t, 2+3*len(schema.SettingChangeWorkspaceTables), workspaceTriggers, "the record is made again in the workspace database")
	_, err = workspaceDB.Exec(`UPDATE sender_domains SET daily_cap = 600 WHERE domain = 'mail.example.com'`)
	require.NoError(t, err)
	require.NoError(t, workspaceDB.QueryRow(`SELECT count(*) FROM setting_changes WHERE what = 'sender_domains'`).Scan(&workspaceRows))
	assert.Equal(t, 1, workspaceRows, "and the next change in it is recorded")
	_, err = system.Exec(`UPDATE workspaces SET name = 'Acme, recorded again' WHERE id = 'ws1'`)
	require.NoError(t, err)
	require.NoError(t, system.QueryRow(`SELECT count(*) FROM setting_changes`).Scan(&rows))
	assert.Equal(t, was+1, rows, "the next change is recorded again")
}
