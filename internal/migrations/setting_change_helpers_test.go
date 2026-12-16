package migrations

import (
	"database/sql"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/Notifuse/notifuse/internal/database/schema"
)

// expectMigrationWho queues the statement every migration's transaction starts with: the one that names the migration as the writer, for the
// record of changes (docs/setting-changes.md).
func expectMigrationWho(mock sqlmock.Sqlmock) {
	mock.ExpectExec(`SELECT set_config\('brg\.who'`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))
}

// dropSettingChangeTriggersForTest takes the triggers of the record of changes off a workspace database, the state of a database before the migration of the record of changes.
func dropSettingChangeTriggersForTest(t testing.TB, db *sql.DB) {
	t.Helper()
	for _, statement := range schema.SettingChangeDropTriggerDefinitions(schema.SettingChangeWorkspaceTables) {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("failed to take the record's triggers off: %v", err)
		}
	}
}

// expectLatestSystemUpdate queues the statements the system update of the latest migration runs on the migration's own transaction: the
// lock timeout, each statement of the record of changes, and the timeout put back. A test that runs the real registry one version behind goes
// through it.
func expectLatestSystemUpdate(mock sqlmock.Sqlmock) {
	mock.ExpectExec(`SET LOCAL lock_timeout = '20s'`).WillReturnResult(sqlmock.NewResult(0, 0))
	for range schema.SettingChangeSystemDefinitions() {
		mock.ExpectExec(".+").WillReturnResult(sqlmock.NewResult(0, 0))
	}
	mock.ExpectExec(`SET LOCAL lock_timeout TO DEFAULT`).WillReturnResult(sqlmock.NewResult(0, 0))
}
