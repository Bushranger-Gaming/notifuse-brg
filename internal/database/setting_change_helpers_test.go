package database

import "github.com/DATA-DOG/go-sqlmock"

// expectChangeWho queues the statement every write of a watched table starts with: the one that says who writes, for the record of changes
// (docs/setting-changes.md).
func expectChangeWho(mock sqlmock.Sqlmock) {
	mock.ExpectExec(`SELECT set_config\('brg\.who'`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))
}
