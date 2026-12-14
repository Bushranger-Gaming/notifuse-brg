package database

import (
	"database/sql"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
)

// A new column or a new table cannot appear unseen (docs/setting-changes.md): the real schema of both databases is read, and everything in it
// stands on a list that says why.

func tableColumns(t *testing.T, db *sql.DB, table string) []string {
	t.Helper()
	rows, err := db.Query(`SELECT column_name FROM information_schema.columns WHERE table_schema = 'public' AND table_name = $1 ORDER BY ordinal_position`, table)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		names = append(names, name)
	}
	require.NoError(t, rows.Err())
	return names
}

func tableNames(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p') AND NOT c.relispartition ORDER BY c.relname`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		names = append(names, name)
	}
	require.NoError(t, rows.Err())
	return names
}

// Every column of a watched table is recorded, or is on the table's list of columns that are not, with the reason: a new column on neither
// fails, and so does a name on a list that is not a column.
func TestSettingChanges_EveryColumnOfAWatchedTableIsOnAList(t *testing.T) {
	system := settingChangeSystemDB(t)
	workspace := settingChangeWorkspaceDB(t)
	for _, spec := range allSettingChangeTables() {
		db := settingChangeDBFor(spec.Name, system, workspace)
		real := tableColumns(t, db, spec.Name)
		require.NotEmpty(t, real, spec.Name)

		listed := map[string]int{}
		for _, c := range spec.Recorded {
			listed[c]++
		}
		for _, c := range spec.NotRecorded {
			listed[c.Name]++
			assert.NotEmpty(t, c.Reason, "%s.%s is not recorded and says no reason", spec.Name, c.Name)
		}
		for _, c := range real {
			assert.Equal(t, 1, listed[c], "%s.%s must be on exactly one of the lists: recorded, or not recorded with a reason", spec.Name, c)
		}
		for c := range listed {
			assert.Contains(t, real, c, "%s.%s is on a list but is not a column of the table", spec.Name, c)
		}
	}
}

// Every table of both databases is watched, or is on the list of tables with no setting in them, with the reason.
func TestSettingChanges_EveryTableIsWatchedOrSaysWhyNot(t *testing.T) {
	watched := map[string]bool{}
	for _, spec := range allSettingChangeTables() {
		watched[spec.Name] = true
	}
	for name, reason := range schema.SettingChangeNoSetting {
		assert.NotEmpty(t, reason, name)
		assert.False(t, watched[name], "%s is watched and also listed as having no setting", name)
	}

	for label, db := range map[string]*sql.DB{"system": settingChangeSystemDB(t), "workspace": settingChangeWorkspaceDB(t)} {
		var unknown []string
		for _, name := range tableNames(t, db) {
			if !watched[name] && schema.SettingChangeNoSetting[name] == "" {
				unknown = append(unknown, name)
			}
		}
		sort.Strings(unknown)
		assert.Empty(t, unknown, "the %s database has tables that are neither watched by the record of changes nor listed in schema.SettingChangeNoSetting with a reason", label)
	}

	// A watched table is in the database it is said to be in, and has its three triggers.
	for _, group := range []struct {
		db     *sql.DB
		tables []schema.SettingChangeTable
	}{{settingChangeSystemDB(t), schema.SettingChangeSystemTables}, {settingChangeWorkspaceDB(t), schema.SettingChangeWorkspaceTables}} {
		for _, spec := range group.tables {
			var n int
			require.NoError(t, group.db.QueryRow(`SELECT count(*) FROM pg_trigger WHERE tgrelid = $1::regclass AND tgname IN ('setting_change_made', 'setting_change_changed', 'setting_change_deleted') AND NOT tgisinternal`, spec.Name).Scan(&n))
			assert.Equal(t, 3, n, "%s has its three triggers", spec.Name)
		}
	}
}
