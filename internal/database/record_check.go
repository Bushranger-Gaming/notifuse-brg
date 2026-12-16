package database

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// The record of changes (docs/setting-changes.md) is made by the migration of its own, and by the creation of a database that is new. A first
// start that stopped half way leaves tables and no record, and the next start finds the tables, so it takes the database for an old one and
// stamps its version over the hole. MissingFromTheSystemDatabase says what is missing, so the start can refuse instead.

// recordTriggerNames are the three triggers each watched table has.
var recordTriggerNames = []string{"setting_change_made", "setting_change_changed", "setting_change_deleted"}

// RecordOfChangesMissingError says which parts of the record of changes the system database lacks. TableMissing says that the table setting_changes
// is not there at all: no record was ever made here (or it was dropped whole), and no migration will make it, so a start refuses. When the table is
// there and something else is missing (the triggers taken off by Ops as first aid, the function), the record is incomplete and a start goes on,
// loudly (RecordOfChangesIncompleteEvent in the migrations).
type RecordOfChangesMissingError struct {
	Missing      []string
	TableMissing bool
}

func (e *RecordOfChangesMissingError) Error() string {
	return "the record of changes is missing from the system database: " + strings.Join(e.Missing, ", ")
}

// CheckRecordOfChangesInSystemDatabase returns a *RecordOfChangesMissingError when the system database lacks the record's tables, its trigger
// function or the three triggers of the workspaces table, and nil when they are all there. Whether the workspaces table itself is there is not
// its business: a database with no tables has nothing to record.
func CheckRecordOfChangesInSystemDatabase(ctx context.Context, db *sql.DB) error {
	var changes, failures, function, workspaces bool
	var triggers int
	err := db.QueryRowContext(ctx, `SELECT
			to_regclass('setting_changes') IS NOT NULL,
			to_regclass('setting_change_failures') IS NOT NULL,
			to_regprocedure('record_setting_change()') IS NOT NULL,
			to_regclass('workspaces') IS NOT NULL,
			(SELECT count(*) FROM pg_trigger WHERE tgrelid = to_regclass('workspaces') AND NOT tgisinternal AND tgname = ANY($1::text[]))`,
		"{"+strings.Join(recordTriggerNames, ",")+"}").Scan(&changes, &failures, &function, &workspaces, &triggers)
	if err != nil {
		return fmt.Errorf("failed to look for the record of changes: %w", err)
	}
	if !workspaces {
		return nil
	}
	var missing []string
	if !changes {
		missing = append(missing, "the table setting_changes")
	}
	if !failures {
		missing = append(missing, "the table setting_change_failures")
	}
	if !function {
		missing = append(missing, "the function record_setting_change")
	}
	if triggers != len(recordTriggerNames) {
		missing = append(missing, fmt.Sprintf("the triggers of the table workspaces (%d of %d)", triggers, len(recordTriggerNames)))
	}
	if len(missing) > 0 {
		return &RecordOfChangesMissingError{Missing: missing, TableMissing: !changes}
	}
	return nil
}
