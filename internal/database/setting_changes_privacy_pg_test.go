package database

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Nothing that can hold a secret or a person is in a row (docs/setting-changes.md): an object is never a value, a text that holds an address
// is cut to its scheme and host, a text with an email address is not kept outside a sender's own address, and the free texts of broadcasts and
// flows are their length only. Each case saves through the trigger and then looks in every column of every row for the markers.

type privacyCase struct {
	name string
	// the table, the document's column, and the old and new value of it
	table, column string
	old, new      string
	// want maps a path of the row to the entry it must have
	want map[string]string
	// absent are paths the row must not have
	absent []string
}

// lengthOnly is the entry of a text that is not recorded: it says that it changed, and how long it was and is, and no word of it.
const lengthOnly = "LENGTH ONLY"

func privacyCases() []privacyCase {
	return []privacyCase{
		{name: "a token in the path of an address", table: "automations", column: "nodes",
			old:  `[{"id":"n1","type":"webhook","config":{"url":"https://hooks.example.test/old"}}]`,
			new:  `[{"id":"n1","type":"webhook","config":{"url":"https://other.example.test/hook/MARKERPATH"}}]`,
			want: map[string]string{"nodes[n1].config.url": `{"old":"https://hooks.example.test/...","new":"https://other.example.test/..."}`}},
		{name: "a token in the query of an address", table: "automations", column: "nodes",
			old: `[{"id":"n1","type":"webhook","config":{"url":"https://hooks.example.test/a?token=MARKEROLDQUERY"}}]`,
			new: `[{"id":"n1","type":"webhook","config":{"url":"https://hooks.example.test:8443/a?token=MARKERQUERY"}}]`,
			// only the scheme and the host are kept, so the two read the same once cleaned, and the row says only that the value changed
			want: map[string]string{"nodes[n1].config.url": `{"changed":true}`}},
		{name: "a user name and a password before the host", table: "automations", column: "nodes",
			old:  `[{"id":"n1","type":"webhook","config":{"url":"https://hooks.example.test"}}]`,
			new:  `[{"id":"n1","type":"webhook","config":{"url":"https://user:MARKERPASS@hooks2.example.test"}}]`,
			want: map[string]string{"nodes[n1].config.url": `{"old":"https://hooks.example.test","new":"https://hooks2.example.test"}`}},
		{name: "an address in the middle of a text", table: "automations", column: "nodes",
			old:  `[{"id":"n1","type":"webhook","config":{"label":"call https://hooks.example.test/x?k=MARKEROLDMIDDLE now"}}]`,
			new:  `[{"id":"n1","type":"webhook","config":{"label":"call https://hooks.example.test/x?k=MARKERMIDDLE then"}}]`,
			want: map[string]string{"nodes[n1].config.label": lengthOnly}},
		{name: "a token in a header", table: "automations", column: "nodes",
			old:  `[{"id":"n1","type":"webhook","config":{"headers":[{"name":"X-Token","value":"MARKEROLDHEADER"}]}}]`,
			new:  `[{"id":"n1","type":"webhook","config":{"headers":[{"name":"X-Token","value":"MARKERHEADER"}],"custom_header":"MARKERCUSTOM"}}]`,
			want: map[string]string{"nodes[n1].config.headers": `{"changed":true}`, "nodes[n1].config.custom_header": `{"changed":true}`}},
		{name: "a token in a list inside a list", table: "broadcasts", column: "metadata",
			old:  `{"groups":[["MARKEROLDNESTED"]]}`,
			new:  `{"groups":[["MARKERNESTED","x"],["y"]]}`,
			want: map[string]string{"metadata.groups": `{"changed":true}`}},
		{name: "an object that becomes a text, and a text that becomes an object", table: "broadcasts", column: "metadata",
			old:  `{"a":{"k":"MARKEROLDOBJECT"},"b":"plain"}`,
			new:  `{"a":"text","b":{"k":"MARKEROBJECT"}}`,
			want: map[string]string{"metadata.a": lengthOnly, "metadata.b": lengthOnly}},
		{name: "a person's address in an error text", table: "broadcasts", column: "metadata",
			old:  `{"last_error":"none"}`,
			new:  `{"last_error":"could not deliver to alice.person@example.com: refused"}`,
			want: map[string]string{"metadata.last_error": lengthOnly}},
		{name: "a person's address in a list of texts", table: "broadcasts", column: "metadata",
			old:  `{"notify":["a"]}`,
			new:  `{"notify":["bob.person@example.com","c"]}`,
			want: map[string]string{"metadata.notify": lengthOnly}},
		{name: "an address in a list of texts is cut like any other", table: "broadcasts", column: "metadata",
			old:  `{"callback_url":["https://a.example.test/MARKEROLDHOOK"]}`,
			new:  `{"callback_url":["https://b.example.test/MARKERHOOK"]}`,
			want: map[string]string{"metadata.callback_url": `{"old":["https://a.example.test/..."],"new":["https://b.example.test/..."]}`}},
		{name: "the subject and the text of a flow's email are their length only", table: "automations", column: "nodes",
			old: `[{"id":"n1","type":"email","config":{"subject":"Hello MARKEROLDSUBJECT","message":"abc"}}]`,
			new: `[{"id":"n1","type":"email","config":{"subject":"Hello MARKERSUBJECT, a longer one","message":"a text MARKERMESSAGE"}}]`,
			want: map[string]string{
				"nodes[n1].config.subject": `{"changed":true,"old_length":22,"new_length":33}`,
				"nodes[n1].config.message": `{"changed":true,"old_length":3,"new_length":20}`}},
		{name: "a broadcast's free texts are their length only", table: "broadcasts", column: "test_settings",
			old:  `{"variations":[{"id":"v1","subject":"MARKEROLDVARIATION","preview":"p"}]}`,
			new:  `{"variations":[{"id":"v1","subject":"MARKERVARIATION","preview":"p"}]}`,
			want: map[string]string{"test_settings.variations[v1].subject": `{"changed":true,"old_length":18,"new_length":15}`}},
		{name: "the reason of a pause is never its value", table: "broadcasts", column: "pause_reason",
			old: `'x'`, new: `'paused for MARKERREASON by alice.person@example.com'`,
			want: map[string]string{"pause_reason": `{"changed":true,"old_length":1,"new_length":51}`}},
		{name: "what the server fetched for a feed is no setting", table: "broadcasts", column: "data_feed",
			old:  `{"enabled":true,"global_feed":{"url":"https://feed.example.test/a"},"global_feed_data":{"k":"MARKEROLDFEED"},"global_feed_fetched_at":"2026-12-01T00:00:00Z"}`,
			new:  `{"enabled":true,"global_feed":{"url":"https://feed.example.test/a"},"global_feed_data":{"k":"MARKERFEED","more":[1,2]},"global_feed_fetched_at":"2026-12-14T00:00:00Z"}`,
			want: map[string]string{}, absent: []string{"data_feed.global_feed_data", "data_feed.global_feed_fetched_at"}},
	}
}

// privacyBase makes the row the case starts from without the record seeing it (the triggers do not fire in the replica role): the old value
// of a case holds markers of its own, and only what the change under test writes may be looked at.
func privacyBase(t *testing.T, db *sql.DB, c privacyCase) string {
	t.Helper()
	tx, err := db.Begin()
	require.NoError(t, err)
	mustExec(t, tx, `SET LOCAL session_replication_role = replica`)
	var where string
	switch c.table {
	case "automations":
		mustExec(t, tx, `INSERT INTO automations (id, workspace_id, name, status, tags, exit_on_reply, trigger_config, root_node_id, nodes)
			VALUES ('f1', 'wsA', 'Flow', 'draft', '{}', false, '{}', 'n1', '[{"id":"n1","type":"email","config":{}}]')`)
		mustExec(t, tx, `UPDATE automations SET nodes = $1::jsonb WHERE id = 'f1'`, c.old)
		where = "id = 'f1'"
	default:
		mustExec(t, tx, `INSERT INTO broadcasts (id, workspace_id, name, status, tags, audience, schedule, test_settings, created_at, updated_at)
			VALUES ('b1', 'wsA', 'Broadcast', 'draft', '{}', '{"list":"l1"}', '{"is_scheduled":false}', '{"enabled":false}', now(), now())`)
		if c.column == "pause_reason" {
			mustExec(t, tx, `UPDATE broadcasts SET pause_reason = `+c.old+` WHERE id = 'b1'`)
		} else {
			mustExec(t, tx, `UPDATE broadcasts SET `+c.column+` = $1::jsonb WHERE id = 'b1'`, c.old)
		}
		where = "id = 'b1'"
	}
	require.NoError(t, tx.Commit())
	return where
}

func TestSettingChanges_NothingThatCanHoldASecretOrAPersonIsStored(t *testing.T) {
	for _, c := range privacyCases() {
		c := c
		t.Run(c.name, func(t *testing.T) {
			db := settingChangeWorkspaceDB(t)
			where := privacyBase(t, db, c)
			last := settingChangeLastID(t, db)
			asChangeUser(t, db, func(tx *sql.Tx) {
				if c.column == "pause_reason" {
					mustExec(t, tx, `UPDATE `+c.table+` SET pause_reason = `+c.new+` WHERE `+where)
				} else {
					mustExec(t, tx, `UPDATE `+c.table+` SET `+c.column+` = $1::jsonb WHERE `+where, c.new)
				}
			})
			rows := settingChangeRows(t, db, `id > $1`, last)
			if len(c.want) == 0 {
				assert.Empty(t, rows, "only data the server fetched changed: no row at all")
			} else {
				require.Len(t, rows, 1)
				for path, want := range c.want {
					got, ok := rows[0].Changes[path]
					if !assert.True(t, ok, "path %s in %v", path, rows[0].Changes) {
						continue
					}
					if want == lengthOnly {
						assert.Equal(t, true, got["changed"], path)
						assert.NotContains(t, got, "old", path)
						assert.NotContains(t, got, "new", path)
						continue
					}
					assert.JSONEq(t, want, mustJSON(t, got), path)
				}
				for _, path := range c.absent {
					assert.NotContains(t, rows[0].Changes, path)
				}
			}
			// not in any column of any row of the table, the made and the deleted ones included
			var whole string
			require.NoError(t, db.QueryRow(`SELECT coalesce(string_agg(to_jsonb(c)::text, ' '), '') FROM setting_changes c`).Scan(&whole))
			assert.NotContains(t, whole, "MARKER", "no marker anywhere in the record")
			assert.NotContains(t, strings.ToLower(whole), "person@example.com", "no person's address anywhere in the record")
		})
	}
}

// A made or deleted row holds markers in every place at once: the record of it says what it was, without any of them.
func TestSettingChanges_AMadeOrDeletedEntryHoldsNoMarker(t *testing.T) {
	system := settingChangeSystemDB(t)
	workspace := settingChangeWorkspaceDB(t)
	whole := func(db *sql.DB) string {
		var text string
		require.NoError(t, db.QueryRow(`SELECT coalesce(string_agg(to_jsonb(c)::text, ' '), '') FROM setting_changes c`).Scan(&text))
		return text
	}

	// a flow made and deleted, its step holding markers in a path, a query, a header, a list of lists and an object
	asChangeUser(t, workspace, func(tx *sql.Tx) {
		mustExec(t, tx, `INSERT INTO automations (id, workspace_id, name, status, tags, exit_on_reply, trigger_config, root_node_id, nodes)
			VALUES ('f1', 'wsA', 'Flow', 'draft', '{}', false, '{"event":"https://hooks.example.test/MARKERTRIGGER"}', 'n1',
			'[{"id":"n1","type":"webhook","config":{"url":"https://u:MARKERUSER@hooks.example.test/MARKERPATH?token=MARKERQUERY","headers":[{"name":"X","value":"MARKERHEADER"}],"groups":[["MARKERNESTED"]],"to":"bob.person@example.com","object":{"k":"MARKEROBJECT"}}}]')`)
	})
	asChangeUser(t, workspace, func(tx *sql.Tx) {
		mustExec(t, tx, `DELETE FROM automations WHERE id = 'f1'`)
	})
	rows := settingChangeRows(t, workspace, `what = 'automations'`)
	require.Len(t, rows, 2)
	assert.NotContains(t, whole(workspace), "MARKER")
	assert.NotContains(t, whole(workspace), "person@example.com")

	// an integration made and deleted whole: its id, type and name, and nothing of what it holds
	integration := `[{"id":"news","type":"email","name":"News","email_provider":{"kind":"smtp","smtp":{"host":"smtp.example.test","username":"MARKERUSERNAME","password":"MARKERPASSWORD"},
		"senders":[{"id":"s1","email":"news@example.test","name":"News","is_default":true}],"headers":{"X-Key":"MARKERHEADER"},"webhook_url":"https://u:MARKERUSER@hooks.example.test/MARKERHOOK?k=MARKERQ"}}]`
	asChangeUser(t, system, func(tx *sql.Tx) {
		mustExec(t, tx, `INSERT INTO workspaces (id, name, settings, integrations, created_at, updated_at) VALUES ('wsA', 'Alpha', '{}', $1::jsonb, now(), now())`, integration)
	})
	asChangeUser(t, system, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE workspaces SET integrations = '[]' WHERE id = 'wsA'`)
	})
	rows = settingChangeRows(t, system, `what = 'workspaces' AND operation = 'changed'`)
	require.Len(t, rows, 1)
	assert.JSONEq(t, `{"old":{"id":"news","type":"email","name":"News"}}`, mustJSON(t, rows[0].Changes["integrations[news]"]))
	assert.NotContains(t, whole(system), "MARKER")
}

// A sender's own address and its reply address are kept as they are: they are what the owner chose to send from, and the list says which.
func TestSettingChanges_ASendersAddressIsKeptAndNoOtherAddressIs(t *testing.T) {
	system := settingChangeSystemDB(t)
	workspaceRow(t, system, `[{"id":"news","type":"email","name":"News","email_provider":{"kind":"smtp","senders":[{"id":"s1","email":"news@example.test","reply_to":"reply@example.test","name":"News"}],"last_error":"x"}}]`)
	last := settingChangeLastID(t, system)
	asChangeUser(t, system, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE workspaces SET integrations = '[{"id":"news","type":"email","name":"News","email_provider":{"kind":"smtp","senders":[{"id":"s1","email":"offers@example.test","reply_to":"help@example.test","name":"News"}],"last_error":"refused for carol.person@example.test"}}]' WHERE id = 'wsA'`)
	})
	rows := settingChangeRows(t, system, `id > $1`, last)
	require.Len(t, rows, 1)
	assert.JSONEq(t, `{"old":"news@example.test","new":"offers@example.test"}`, mustJSON(t, rows[0].Changes["integrations[news].email_provider.senders[s1].email"]))
	assert.JSONEq(t, `{"old":"reply@example.test","new":"help@example.test"}`, mustJSON(t, rows[0].Changes["integrations[news].email_provider.senders[s1].reply_to"]))
	lastError := rows[0].Changes["integrations[news].email_provider.last_error"]
	assert.Equal(t, true, lastError["changed"], "an address that is no sender's is not kept, nor any word of the text around it")
	assert.NotContains(t, lastError, "new")
	assert.NotContains(t, mustJSON(t, rows[0].Changes), "carol")
}
