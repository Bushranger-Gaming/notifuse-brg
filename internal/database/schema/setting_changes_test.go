package schema

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The lists of columns are what the triggers are built from: no column on both lists, none twice, and every one with a reason when it is not
// recorded.
func TestSettingChangeTables_ListsAreSound(t *testing.T) {
	names := map[string]bool{}
	for _, table := range allSettingChangeTables() {
		assert.False(t, names[table.Name], "%s is watched twice", table.Name)
		names[table.Name] = true
		assert.NotEmpty(t, table.Which, table.Name)
		assert.NotEmpty(t, table.Recorded, table.Name)
		seen := map[string]bool{}
		for _, column := range table.Recorded {
			assert.False(t, seen[column], "%s.%s twice", table.Name, column)
			seen[column] = true
			assert.Regexp(t, `^[a-z_]+$`, column, "a column name goes into the trigger's text")
		}
		for _, column := range table.NotRecorded {
			assert.False(t, seen[column.Name], "%s.%s is recorded and not recorded", table.Name, column.Name)
			seen[column.Name] = true
			assert.NotEmpty(t, column.Reason, "%s.%s", table.Name, column.Name)
		}
		assert.ElementsMatch(t, table.AllColumns(), keys(seen), table.Name)
		for _, key := range strings.Split(table.Which, ",") {
			assert.True(t, seen[key], "%s's key %s is a column", table.Name, key)
		}
		if table.WorkspaceColumn != "" {
			assert.True(t, seen[table.WorkspaceColumn], "%s's workspace column is a column", table.Name)
		}
	}
	for name, reason := range SettingChangeNoSetting {
		assert.NotEmpty(t, reason, name)
		assert.False(t, names[name], "%s is watched and listed as having no setting", name)
	}
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// A trigger fires only on the columns that are recorded, and calls the function only when one of them differs, in its own definition: a write
// of any other column never calls the function.
func TestSettingChangeTriggerDefinitions(t *testing.T) {
	for _, table := range allSettingChangeTables() {
		statements := SettingChangeTriggerDefinitions(table)
		require.Len(t, statements, 3)
		assert.Regexp(t, `^CREATE OR REPLACE TRIGGER setting_change_made AFTER INSERT ON `+table.Name+` FOR EACH ROW EXECUTE FUNCTION record_setting_change\(`, statements[0])
		assert.Regexp(t, `^CREATE OR REPLACE TRIGGER setting_change_deleted AFTER DELETE ON `+table.Name+` FOR EACH ROW EXECUTE FUNCTION record_setting_change\(`, statements[2])

		changed := statements[1]
		assert.Contains(t, changed, "AFTER UPDATE OF "+strings.Join(table.Recorded, ", ")+" ON "+table.Name)
		condition := regexp.MustCompile(`WHEN \((.+)\) EXECUTE`).FindStringSubmatch(changed)
		require.Len(t, condition, 2)
		for _, column := range table.Recorded {
			assert.Contains(t, condition[1], "OLD."+column+" IS DISTINCT FROM NEW."+column)
		}
		fires := regexp.MustCompile(`AFTER UPDATE OF (.+) ON `).FindStringSubmatch(changed)
		require.Len(t, fires, 2)
		for _, column := range table.NotRecorded {
			assert.NotContains(t, strings.Split(fires[1], ", "), column.Name, "%s.%s changes by itself and must not make the trigger fire", table.Name, column.Name)
			assert.NotContains(t, condition[1], "OLD."+column.Name+" ", "%s.%s", table.Name, column.Name)
		}
		for _, statement := range statements {
			assert.Contains(t, statement, "record_setting_change('"+table.Which+"', '"+table.WorkspaceColumn+"', '"+table.Recorded[0]+"'")
		}
	}
}

// What is left out inside a recorded document starts at a recorded column, and says why.
func TestSettingChangeTables_PathsLeftOutAreInsideARecordedColumn(t *testing.T) {
	for _, table := range allSettingChangeTables() {
		for _, path := range table.NotRecordedPaths {
			assert.NotEmpty(t, path.Reason, "%s.%s", table.Name, path.Name)
			assert.Contains(t, table.Recorded, strings.SplitN(path.Name, ".", 2)[0], "%s.%s is inside a column that is not recorded", table.Name, path.Name)
			assert.Contains(t, path.Name, ".", "%s.%s is a whole column: that is a NotRecorded entry", table.Name, path.Name)
		}
	}
}

// The names of the functions are read from their definitions, one for each, none twice: the tests that take the record off or count its
// objects use them, so a function added tomorrow is in them without anybody listing it by hand.
// The stop rule's own short list: only time stamps and who saved, on columns the table has, each with a reason, and a list for every table the
// stop function knows. It is not the list of what changes by itself (NotRecorded): the key and the data the server fetched are not on it.
func TestSettingChangeTables_TheStopRulesOwnListIsShort(t *testing.T) {
	stopTables := map[string]bool{"workspaces": true, "sender_domains": true, "automations": true, "broadcasts": true}
	for _, table := range allSettingChangeTables() {
		if !stopTables[table.Name] {
			assert.Empty(t, table.StopMayDiffer, "%s has no stop, so no list", table.Name)
			continue
		}
		assert.NotEmpty(t, table.StopMayDiffer, "%s: the stop rule needs its list", table.Name)
		for _, column := range table.StopMayDiffer {
			assert.Contains(t, table.AllColumns(), column.Name, "%s.%s is a column of the table", table.Name, column.Name)
			assert.NotEmpty(t, column.Reason, "%s.%s", table.Name, column.Name)
			assert.Regexp(t, `(_at|_by|_since)$`, column.Name, "%s.%s: only a time stamp or who saved may differ in a stop", table.Name, column.Name)
		}
		for _, notRecorded := range table.NotRecorded {
			if notRecorded.Name == "id" || notRecorded.Name == "domain" || notRecorded.Name == "workspace_id" {
				for _, may := range table.StopMayDiffer {
					assert.NotEqual(t, notRecorded.Name, may.Name, "%s: the key may not differ in a stop", table.Name)
				}
			}
		}
	}
	for _, name := range []string{"updated_at", "state_since", "paused_at", "cancelled_at"} {
		found := false
		for _, table := range allSettingChangeTables() {
			for _, column := range table.StopMayDiffer {
				found = found || column.Name == name
			}
		}
		assert.True(t, found, name)
	}
}

func TestSettingChangeFunctionNames(t *testing.T) {
	names := SettingChangeFunctionNames()
	definitions := SettingChangeFunctionDefinitions()
	require.Len(t, names, len(definitions))
	seen := map[string]bool{}
	for i, name := range names {
		assert.False(t, seen[name], "%s twice", name)
		seen[name] = true
		assert.Contains(t, definitions[i], "CREATE OR REPLACE FUNCTION "+name+"(")
	}
	for _, name := range []string{"record_setting_change", "setting_change_only_stops", "clean_setting_changes", "setting_changes_guard"} {
		assert.True(t, seen[name], name)
	}
}

func TestSettingChangeFunctionDefinitions(t *testing.T) {
	definitions := SettingChangeFunctionDefinitions()
	require.Len(t, definitions, len(settingChangeFunctionTemplates))
	for _, definition := range definitions {
		assert.NotContains(t, definition, "{{", "every limit and name is filled in")
		assert.Regexp(t, `^CREATE OR REPLACE FUNCTION `, definition)
	}
	joined := strings.Join(definitions, "\n")
	assert.Contains(t, joined, SettingChangeSecretNames, "the one list of secret names is in the function that hides them")
	assert.Contains(t, joined, "'"+SettingChangeFailureState+"'")
	for _, name := range []string{"password", "secret", "key", "token", "credential", "encrypted", "username"} {
		assert.Contains(t, SettingChangeSecretNames, name)
	}
}

func TestSettingChangeDefinitionsOrder(t *testing.T) {
	for name, statements := range map[string][]string{"system": SettingChangeSystemDefinitions(), "workspace": SettingChangeWorkspaceDefinitions()} {
		first := func(prefix string) int {
			for i, statement := range statements {
				if strings.HasPrefix(statement, prefix) {
					return i
				}
			}
			return -1
		}
		functions := first("CREATE OR REPLACE FUNCTION record_setting_change")
		table := first("CREATE TABLE IF NOT EXISTS setting_changes ")
		trigger := first("CREATE OR REPLACE TRIGGER setting_change_made")
		guard := first("CREATE OR REPLACE TRIGGER setting_changes_no_change")
		for label, at := range map[string]int{"the trigger function": functions, "the table": table, "a watched table's trigger": trigger, "the guard of the record": guard} {
			assert.GreaterOrEqual(t, at, 0, "%s: %s is there", name, label)
		}
		assert.Less(t, functions, trigger, "%s: the function comes before the triggers that name it", name)
		assert.Less(t, table, trigger, "%s: the record's table comes before the triggers that write it", name)
		assert.Less(t, first("CREATE OR REPLACE FUNCTION setting_changes_guard"), guard, "%s: the guard's function comes first", name)
	}
	// every statement of a definition may run twice
	for _, statement := range append(SettingChangeSystemDefinitions(), SettingChangeWorkspaceDefinitions()...) {
		assert.Regexp(t, `^(CREATE OR REPLACE |CREATE TABLE IF NOT EXISTS |CREATE INDEX IF NOT EXISTS |DO \$\$)`, statement)
	}
	drops := SettingChangeDropTriggerDefinitions(SettingChangeWorkspaceTables)
	assert.Len(t, drops, 3*len(SettingChangeWorkspaceTables))
	for _, statement := range drops {
		assert.Regexp(t, `^DROP TRIGGER IF EXISTS setting_change_(made|changed|deleted) ON [a-z_]+$`, statement)
	}
}

// The retention has a floor: a setting of none or less is the default, and one under the floor is the floor, so a mistaken value cannot wipe the
// record of what changed in the last month.
func TestSettingChangeKeepDaysFor(t *testing.T) {
	for configured, want := range map[int]int{
		-5: SettingChangeKeepDays, 0: SettingChangeKeepDays,
		1: SettingChangeKeepDaysFloor, 7: SettingChangeKeepDaysFloor, SettingChangeKeepDaysFloor - 1: SettingChangeKeepDaysFloor,
		SettingChangeKeepDaysFloor: SettingChangeKeepDaysFloor, SettingChangeKeepDaysFloor + 1: SettingChangeKeepDaysFloor + 1, 400: 400, 1000: 1000,
	} {
		assert.Equal(t, want, SettingChangeKeepDaysFor(configured), "configured %d", configured)
	}
}
