package database

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
)

// A limit to the work (docs/setting-changes.md): below a depth the document is "changed" and no more, the walk stops after the fields a row
// holds, and a list is matched by id only when every entry on both sides has an id and none comes twice.

// The bounds of a timed walk. The complete run shares its 3.75 CPUs between the packages that run side by side, so one save of the twenty can be
// slow because the machine was busy and not because of the walk: a single outlier is contention, two are the walk. So the middle one stays under
// walkMedianBound, the second slowest under walkMedianBound as well (it takes two slow saves to fail), and the slowest has the room walkSlowestBound
// of a save that met a busy machine.
const (
	walkMedianBound  = 50 * time.Millisecond
	walkSlowestBound = 200 * time.Millisecond
)

// timeSaves makes runs saves and says how long the middle one took, the second slowest and the slowest.
func timeSaves(t *testing.T, db *sql.DB, runs int, save func(i int)) (median, secondSlowest, slowest time.Duration) {
	t.Helper()
	took := make([]time.Duration, 0, runs)
	for i := 0; i < runs; i++ {
		started := time.Now()
		save(i)
		took = append(took, time.Since(started))
	}
	sort.Slice(took, func(i, j int) bool { return took[i] < took[j] })
	return took[len(took)/2], took[len(took)-2], took[len(took)-1]
}

// What the walk of a deep document keeps (the level below the depth limit is "changed" and no more, and a deep save does not fail) is asserted
// every time; how long the saves took is TestSettingChanges_ADeepDocumentIsChangedAndNoMore_Timing's, which runs only on request (the cost-tests
// switch): a bound on time cannot hold on a shared, capped test box.
func TestSettingChanges_ADeepDocumentIsChangedAndNoMore(t *testing.T) {
	saveADeepDocument(t)
}

// How long the twenty saves of a deep document took: the middle one, the second slowest and the slowest, against their bounds.
func TestSettingChanges_ADeepDocumentIsChangedAndNoMore_Timing(t *testing.T) {
	requireCostTests(t)
	median, secondSlowest, slowest := saveADeepDocument(t)
	t.Logf("DEEP 50 levels: median %s, second slowest %s, slowest %s (bounds: %s, %s, %s)", median, secondSlowest, slowest, walkMedianBound, walkMedianBound, walkSlowestBound)
	assert.Less(t, median, walkMedianBound)
	assert.Less(t, secondSlowest, walkMedianBound, "two slow saves are the walk; one is a busy machine")
	assert.Less(t, slowest, walkSlowestBound, "the slowest of the saves, with the room of a busy machine")
}

// saveADeepDocument saves a document fifty levels deep twenty times, checks what the record of the saves holds, and says how long the saves took.
func saveADeepDocument(t *testing.T) (median, secondSlowest, slowest time.Duration) {
	t.Helper()
	db := settingChangeWorkspaceDB(t)
	mustExec(t, db, `INSERT INTO broadcasts (id, workspace_id, name, status, tags, audience, schedule, test_settings, created_at, updated_at)
		VALUES ('b1', 'wsA', 'Broadcast', 'draft', '{}', '{}', '{}', '{}', now(), now())`)
	deep := func(leaf string) string {
		return strings.Repeat(`{"k":`, 50) + leaf + strings.Repeat(`}`, 50)
	}
	mustExec(t, db, `UPDATE broadcasts SET metadata = $1::jsonb WHERE id = 'b1'`, deep(`"first"`))
	last := settingChangeLastID(t, db)

	median, secondSlowest, slowest = timeSaves(t, db, 20, func(i int) {
		asChangeUser(t, db, func(tx *sql.Tx) {
			mustExec(t, tx, `UPDATE broadcasts SET metadata = $1::jsonb WHERE id = 'b1'`, deep(`"leaf `+string(rune('a'+i))+`"`))
		})
	})

	rows := settingChangeRows(t, db, `id > $1`, last)
	require.Len(t, rows, 20, "a deep save does not fail")
	assert.Equal(t, 12, schema.SettingChangeMaxDepth, "the depth the documentation names")
	for _, row := range rows {
		require.Len(t, row.Changes, 1)
		for path, entry := range row.Changes {
			// The column is depth 0 and each key one more: the level below the limit is "changed" and no more.
			assert.Equal(t, "metadata"+strings.Repeat(".k", schema.SettingChangeMaxDepth+1), path, "the walk stops below the depth")
			assert.JSONEq(t, `{"changed":true}`, mustJSON(t, entry), "below the depth the document only changed")
		}
	}
	return median, secondSlowest, slowest
}

// What the walk of a wide document keeps (the fields a row holds, and the count that says there were more) is asserted every time; how long
// the saves took is TestSettingChanges_AWideDocumentStopsAfterTheFieldsARowHolds_Timing's, which runs only on request (the cost-tests switch).
func TestSettingChanges_AWideDocumentStopsAfterTheFieldsARowHolds(t *testing.T) {
	saveAWideDocument(t)
}

// How long the twenty saves of a wide document took: the middle one, the second slowest and the slowest, against their bounds.
func TestSettingChanges_AWideDocumentStopsAfterTheFieldsARowHolds_Timing(t *testing.T) {
	requireCostTests(t)
	median, secondSlowest, slowest := saveAWideDocument(t)
	t.Logf("WIDE 5,000 changed fields: median %s, second slowest %s, slowest %s (bounds: %s, %s, %s)", median, secondSlowest, slowest, walkMedianBound, walkMedianBound, walkSlowestBound)
	assert.Less(t, median, walkMedianBound)
	assert.Less(t, secondSlowest, walkMedianBound, "two slow saves are the walk; one is a busy machine")
	assert.Less(t, slowest, walkSlowestBound, "the slowest of the saves, with the room of a busy machine")
}

// saveAWideDocument saves a document of 5,000 changed fields twenty times, checks what the record of the saves holds, and says how long the saves took.
func saveAWideDocument(t *testing.T) (median, secondSlowest, slowest time.Duration) {
	t.Helper()
	db := settingChangeWorkspaceDB(t)
	mustExec(t, db, `INSERT INTO broadcasts (id, workspace_id, name, status, tags, audience, schedule, test_settings, created_at, updated_at)
		VALUES ('b1', 'wsA', 'Broadcast', 'draft', '{}', '{}', '{}', '{}', now(), now())`)
	last := settingChangeLastID(t, db)

	// the documents are made before the clock starts: what is timed is the save and the record of it
	documents := make([]string, 20)
	for i := range documents {
		fields := make([]string, 5000)
		for k := range fields {
			fields[k] = fmt.Sprintf(`"field_%d":%d`, k, k+i)
		}
		documents[i] = "{" + strings.Join(fields, ",") + "}"
	}
	median, secondSlowest, slowest = timeSaves(t, db, len(documents), func(i int) {
		asChangeUser(t, db, func(tx *sql.Tx) {
			mustExec(t, tx, `UPDATE broadcasts SET metadata = $1::jsonb WHERE id = 'b1'`, documents[i])
		})
	})

	rows := settingChangeRows(t, db, `id > $1`, last)
	require.Len(t, rows, 20)
	assert.Equal(t, 200, schema.SettingChangeMaxFields, "the number of fields a row holds, as the documentation names it")
	for i, row := range rows[1:] {
		for path, entry := range row.Changes {
			// the save i+1 moved every field by one: field_k was k+i and is k+i+1
			var k int
			_, err := fmt.Sscanf(path, "metadata.field_%d", &k)
			require.NoError(t, err, path)
			assert.JSONEq(t, fmt.Sprintf(`{"old":%d,"new":%d}`, k+i, k+i+1), mustJSON(t, entry), path)
		}
		assert.Len(t, row.Changes, schema.SettingChangeMaxFields)
		assert.Equal(t, schema.SettingChangeMaxFields+1, row.FieldsTotal, "201 means more than 200")
	}
	return median, secondSlowest, slowest
}

// A list is matched by id only when every entry of both sides has one and none comes twice; otherwise by position. No name carries a number
// to tell two entries of one id apart.
func TestSettingChanges_AListIsMatchedByIdOnlyWhenTheIdsAreSound(t *testing.T) {
	workspace := settingChangeWorkspaceDB(t)
	flow := func(nodes string) {
		mustExec(t, workspace, `INSERT INTO automations (id, workspace_id, name, status, tags, exit_on_reply, trigger_config, root_node_id, nodes)
			VALUES ('f1', 'wsA', 'Flow', 'draft', '{}', false, '{}', 'n1', $1::jsonb)`, nodes)
	}
	flow(`[{"id":"n1","type":"email","config":{"template_id":"a"}},{"id":"n1","type":"email","config":{"template_id":"b"}}]`)
	last := settingChangeLastID(t, workspace)
	asChangeUser(t, workspace, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE automations SET nodes = '[{"id":"n1","type":"email","config":{"template_id":"a"}},{"id":"n1","type":"email","config":{"template_id":"c"}}]' WHERE id = 'f1'`)
	})
	rows := settingChangeRows(t, workspace, `id > $1`, last)
	require.Len(t, rows, 1)
	assert.JSONEq(t, `{"old":"b","new":"c"}`, mustJSON(t, rows[0].Changes["nodes[#1].config.template_id"]), "two entries with one id are matched by position")
	for path := range rows[0].Changes {
		assert.NotContains(t, path, "~", "no name tells two entries of one id apart")
	}

	// one entry without an id, on either side: by position, and the entry made whole is not one line of its id
	last = settingChangeLastID(t, workspace)
	asChangeUser(t, workspace, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE automations SET nodes = '[{"id":"n1","type":"email","config":{"template_id":"a"}},{"type":"email","config":{"template_id":"c"}}]' WHERE id = 'f1'`)
	})
	rows = settingChangeRows(t, workspace, `id > $1`, last)
	require.Len(t, rows, 1)
	assert.Contains(t, rows[0].Changes, "nodes[#1].id", "the second entry has lost its id, by position")
}

// The order of the entries of a list matched by id is one line when it changed, with the ids in the old and the new order; an entry that came
// or went does not change the order of the others.
func TestSettingChanges_TheOrderOfAListMatchedByIdIsOneLine(t *testing.T) {
	system := settingChangeSystemDB(t)
	workspaceRow(t, system, `[{"id":"a","type":"email","name":"A","email_provider":{"senders":[{"id":"s1","email":"one@example.test"},{"id":"s2","email":"two@example.test"}]}},{"id":"b","type":"email","name":"B"},{"id":"c","type":"email","name":"C"}]`)
	set := func(integrations string) []settingChangeRow {
		last := settingChangeLastID(t, system)
		asChangeUser(t, system, func(tx *sql.Tx) {
			mustExec(t, tx, `UPDATE workspaces SET integrations = $1::jsonb WHERE id = 'wsA'`, integrations)
		})
		return settingChangeRows(t, system, `id > $1`, last)
	}

	// the first sender counts as the default one: another first sender is a change
	rows := set(`[{"id":"a","type":"email","name":"A","email_provider":{"senders":[{"id":"s2","email":"two@example.test"},{"id":"s1","email":"one@example.test"}]}},{"id":"b","type":"email","name":"B"},{"id":"c","type":"email","name":"C"}]`)
	require.Len(t, rows, 1)
	require.Len(t, rows[0].Changes, 1)
	assert.JSONEq(t, `{"old":["s1","s2"],"new":["s2","s1"]}`, mustJSON(t, rows[0].Changes["integrations[a].email_provider.senders[]"]))

	// the integrations in another order
	rows = set(`[{"id":"c","type":"email","name":"C"},{"id":"a","type":"email","name":"A","email_provider":{"senders":[{"id":"s2","email":"two@example.test"},{"id":"s1","email":"one@example.test"}]}},{"id":"b","type":"email","name":"B"}]`)
	require.Len(t, rows, 1)
	assert.JSONEq(t, `{"old":["a","b","c"],"new":["c","a","b"]}`, mustJSON(t, rows[0].Changes["integrations[]"]))

	// one removed: the others keep their order, and the line is the removal alone
	rows = set(`[{"id":"c","type":"email","name":"C"},{"id":"b","type":"email","name":"B"}]`)
	require.Len(t, rows, 1)
	assert.NotContains(t, rows[0].Changes, "integrations[]")
	assert.Contains(t, rows[0].Changes, "integrations[a]")
}
