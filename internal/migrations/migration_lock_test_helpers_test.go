package migrations

import (
	"database/sql"
	"regexp"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/Notifuse/notifuse/internal/database"
)

// expectMigrationLockGranted expects RunMigrations to read the version, finding none
// (so nothing is compared with the version read under the lock), then take the
// migration lock at once, in a lock transaction of its own: its BEGIN and settings, then
// the try that wins. The transaction's COMMIT, or ROLLBACK on an error, comes after the
// run's own statements.
func expectMigrationLockGranted(mock sqlmock.Sqlmock) {
	mock.ExpectQuery("SELECT value FROM settings WHERE key = 'db_version'").WillReturnError(sql.ErrNoRows)
	expectMigrationLockTaken(mock)
}

// expectRecordPresent expects the manager's look at the record of changes, and answers that it is all there: the table, its counter, the
// function and the three triggers of the workspaces table.
func expectRecordPresent(mock sqlmock.Sqlmock) {
	mock.ExpectQuery(`to_regclass\('setting_changes'\)`).
		WillReturnRows(sqlmock.NewRows([]string{"a", "b", "c", "d", "e"}).AddRow(true, true, true, true, 3))
}

// expectMigrationLockTaken expects the lock transaction and a try that wins.
func expectMigrationLockTaken(mock sqlmock.Sqlmock) {
	mock.ExpectBegin()
	for _, statement := range lockSettingsForTest() {
		mock.ExpectExec(statement).WillReturnResult(sqlmock.NewResult(0, 0))
	}
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT pg_try_advisory_xact_lock($1)`)).WithArgs(database.MigrationLockKey).
		WillReturnRows(sqlmock.NewRows([]string{"granted"}).AddRow(true))
}

func lockSettingsForTest() []string {
	settings := database.LockTransactionSettings()
	for i, s := range settings {
		settings[i] = regexp.QuoteMeta(s)
	}
	return settings
}
