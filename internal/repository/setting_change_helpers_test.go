package repository

import (
	"github.com/DATA-DOG/go-sqlmock"
)

// expectChangeWho queues the one statement every write of a watched table starts with, the one that says who writes for the record of changes
// (docs/setting-changes.md). The statement is the same for every writer; a test of one writer's own statements puts it where the writer does.
func expectChangeWho(mock sqlmock.Sqlmock) {
	mock.ExpectExec(`SELECT set_config\('brg\.who'`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))
}

// expectChangeWhoAnyText is expectChangeWho for a test whose matcher compares the statement's text itself (the arity recorder): it names no text,
// and the seven arguments are what it checks.
func expectChangeWhoAnyText(mock sqlmock.Sqlmock) {
	mock.ExpectExec("").
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))
}
