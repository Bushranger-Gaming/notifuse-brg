package database

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
)

// What a row may hold and what it never holds, on a real PostgreSQL (docs/setting-changes.md): the fields, the secrets, the size, and the
// rules for lists and steps.

func workspaceRow(t *testing.T, db *sql.DB, integrations string) {
	t.Helper()
	mustExec(t, db, `INSERT INTO workspaces (id, name, settings, integrations, created_at, updated_at) VALUES ('wsA', 'Alpha', '{}', $1::jsonb, now(), now())`, integrations)
}

// A secret is never in a row: a marker in every field whose name says secret, at every depth, also inside lists, steps and headers, is nowhere
// in the record, and the row says "changed" without a value.
func TestSettingChanges_ASecretIsNeverInARow(t *testing.T) {
	system := settingChangeSystemDB(t)
	workspace := settingChangeWorkspaceDB(t)

	names := []string{"password", "encrypted_password", "api_key", "apiKey", "secret_key", "encrypted_secret_key", "access_token", "refresh_token",
		"client_secret", "credentials", "encrypted_credentials", "Authorization", "private_key", "smtp_password", "webhook_secret", "headers", "custom_headers"}
	build := func(marker string) string {
		doc := map[string]any{}
		for _, name := range names {
			doc[name] = marker + "-" + name
		}
		// deeper, in a list and in a list of lists of objects
		doc["list"] = []any{map[string]any{"id": "one", "token": marker + "-in-list", "nested": []any{map[string]any{"password": marker + "-deep"}}}}
		raw, err := json.Marshal(doc)
		require.NoError(t, err)
		return string(raw)
	}

	// the workspace's integrations
	workspaceRow(t, system, `[{"id":"news","type":"email","name":"News","email_provider":`+build("OLDSECRET")+`}]`)
	asChangeUser(t, system, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE workspaces SET integrations = $1::jsonb WHERE id = 'wsA'`, `[{"id":"news","type":"email","name":"News","email_provider":`+build("NEWSECRET")+`}]`)
	})
	rows := settingChangeRows(t, system, `what = 'workspaces' AND operation = 'changed'`)
	require.Len(t, rows, 1)
	text := mustJSON(t, rows[0].Changes)
	assert.NotContains(t, text, "SECRET", "no value of a secret in the row")
	for _, name := range names {
		entry, ok := rows[0].Changes["integrations[news].email_provider."+name]
		if assert.True(t, ok, name) {
			assert.JSONEq(t, `{"changed":true}`, mustJSON(t, entry), name)
		}
	}
	entry, ok := rows[0].Changes["integrations[news].email_provider.list[one].token"]
	if assert.True(t, ok, "a secret inside a list, found by its id") {
		assert.JSONEq(t, `{"changed":true}`, mustJSON(t, entry))
	}
	var whole string
	require.NoError(t, system.QueryRow(`SELECT coalesce(string_agg(to_jsonb(c)::text, ' '), '') FROM setting_changes c`).Scan(&whole))
	assert.NotContains(t, whole, "SECRET", "no value of a secret in any column of any row")

	// a flow's steps, and the headers of a data feed
	mustExec(t, workspace, `INSERT INTO automations (id, workspace_id, name, status, tags, exit_on_reply, trigger_config, root_node_id, nodes)
		VALUES ('f1', 'wsA', 'Flow', 'draft', '{}', false, '{}', 'n1', $1::jsonb)`,
		`[{"id":"n1","type":"webhook","config":{"url":"https://hooks.example.test/a","headers":[{"name":"X-Token","value":"OLDSECRET"}],"password":"OLDSECRET"}}]`)
	asChangeUser(t, workspace, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE automations SET nodes = $1::jsonb WHERE id = 'f1'`,
			`[{"id":"n1","type":"webhook","config":{"url":"https://hooks.example.test/a","headers":[{"name":"X-Token","value":"NEWSECRET"}],"password":"NEWSECRET","template_id":"t2"}}]`)
	})
	rows = settingChangeRows(t, workspace, `what = 'automations' AND operation = 'changed'`)
	require.Len(t, rows, 1)
	assert.NotContains(t, mustJSON(t, rows[0].Changes), "SECRET")
	assert.JSONEq(t, `{"changed":true}`, mustJSON(t, rows[0].Changes["nodes[n1].config.headers"]))
	assert.JSONEq(t, `{"changed":true}`, mustJSON(t, rows[0].Changes["nodes[n1].config.password"]))
	assert.JSONEq(t, `{"new":"t2"}`, mustJSON(t, rows[0].Changes["nodes[n1].config.template_id"]))
}

// An address in a field is recorded as its scheme and its host only: a path, a query and a user name and password may be a token.
func TestSettingChanges_AnAddressHasNoQueryAndNoUserInfo(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	mustExec(t, db, `INSERT INTO automations (id, workspace_id, name, status, tags, exit_on_reply, trigger_config, root_node_id, nodes)
		VALUES ('f1', 'wsA', 'Flow', 'draft', '{}', false, '{}', 'n1', '[{"id":"n1","type":"webhook","config":{"url":"https://hooks.example.test/old?token=OLDTOKEN"}}]')`)
	asChangeUser(t, db, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE automations SET nodes = '[{"id":"n1","type":"webhook","config":{"url":"https://user:NEWPASS@other.example.test/new/path?token=NEWTOKEN&x=1#frag"}}]' WHERE id = 'f1'`)
	})
	rows := settingChangeRows(t, db, `what = 'automations' AND operation = 'changed'`)
	require.Len(t, rows, 1)
	assert.JSONEq(t, `{"old":"https://hooks.example.test/...","new":"https://other.example.test/..."}`, mustJSON(t, rows[0].Changes["nodes[n1].config.url"]))
	assert.NotContains(t, mustJSON(t, rows[0].Changes), "TOKEN")
	assert.NotContains(t, mustJSON(t, rows[0].Changes), "PASS")
}

// What changes by itself at every save is no change: the workspace's secret key, encrypted again with a new nonce, and an integration's own
// time stamp. A save that changes nothing else writes no row; one that changes a setting writes that setting and not them.
func TestSettingChanges_WhatIsStampedAgainAtEverySaveIsNoChange(t *testing.T) {
	db := settingChangeSystemDB(t)
	mustExec(t, db, `INSERT INTO workspaces (id, name, settings, integrations, created_at, updated_at) VALUES ('wsA', 'Alpha',
		'{"encrypted_secret_key":"cipher-one","timezone":"UTC"}',
		'[{"id":"news","type":"email","name":"News","created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-01T00:00:00Z","email_provider":{"rate_limit_per_minute":60}}]', now(), now())`)
	last := settingChangeLastID(t, db)

	asChangeUser(t, db, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE workspaces SET settings = jsonb_set(settings, '{encrypted_secret_key}', '"cipher-two"'),
			integrations = jsonb_set(jsonb_set(integrations, '{0,updated_at}', '"2026-12-14T00:00:00Z"'), '{0,created_at}', '"2026-12-02T00:00:00Z"'), updated_at = now() WHERE id = 'wsA'`)
	})
	assert.Empty(t, settingChangeRows(t, db, `id > $1`, last), "a save that only stamps again changes nothing")

	asChangeUser(t, db, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE workspaces SET settings = jsonb_set(jsonb_set(settings, '{encrypted_secret_key}', '"cipher-three"'), '{timezone}', '"Europe/Paris"'),
			integrations = jsonb_set(jsonb_set(integrations, '{0,updated_at}', '"2026-12-15T00:00:00Z"'), '{0,name}', '"Renamed"') WHERE id = 'wsA'`)
	})
	rows := settingChangeRows(t, db, `id > $1`, last)
	require.Len(t, rows, 1)
	require.Len(t, rows[0].Changes, 2)
	assert.JSONEq(t, `{"old":"UTC","new":"Europe/Paris"}`, mustJSON(t, rows[0].Changes["settings.timezone"]))
	assert.JSONEq(t, `{"old":"News","new":"Renamed"}`, mustJSON(t, rows[0].Changes["integrations[news].name"]))
}

// A value over 4 kB is its length and "changed"; a row holds at most 200 fields and says how many there were.
func TestSettingChanges_TheSizeOfAFieldAndOfARow(t *testing.T) {
	db := settingChangeSystemDB(t)
	mustExec(t, db, `INSERT INTO workspaces (id, name, settings, created_at, updated_at) VALUES ('wsA', 'Alpha', '{"note":"short"}', now(), now())`)

	big := strings.Repeat("x", 5000)
	asChangeUser(t, db, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE workspaces SET settings = jsonb_set(settings, '{note}', to_jsonb($1::text)) WHERE id = 'wsA'`, big)
	})
	rows := settingChangeRows(t, db, `operation = 'changed'`)
	require.Len(t, rows, 1)
	entry := rows[0].Changes["settings.note"]
	assert.Equal(t, true, entry["changed"])
	assert.EqualValues(t, 5000, entry["new_length"], "a text that is not a known setting is its length")
	assert.NotContains(t, entry, "new")
	assert.EqualValues(t, 5, entry["old_length"])
	assert.NotContains(t, mustJSON(t, rows[0].Changes), big)

	// a long list of numbers at a field that may be told is over the size: its length, and "changed"
	beforeCounts := settingChangeLastID(t, db)
	asChangeUser(t, db, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE workspaces SET settings = settings || jsonb_build_object('counts', (SELECT jsonb_agg(g) FROM generate_series(1, 2000) AS g)) WHERE id = 'wsA'`)
	})
	rows = settingChangeRows(t, db, `id > $1`, beforeCounts)
	require.Len(t, rows, 1)
	counts := rows[0].Changes["settings.counts"]
	assert.Equal(t, true, counts["changed"])
	assert.Greater(t, counts["new_length"], float64(schema.SettingChangeMaxFieldBytes), "the length of the value")
	assert.NotContains(t, counts, "new")

	last := settingChangeLastID(t, db)
	asChangeUser(t, db, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE workspaces SET settings = settings || (SELECT jsonb_object_agg('field_' || g, g) FROM generate_series(1, 250) AS g) WHERE id = 'wsA'`)
	})
	rows = settingChangeRows(t, db, `id > $1`, last)
	require.Len(t, rows, 1)
	assert.Equal(t, schema.SettingChangeMaxFields+1, rows[0].FieldsTotal, "the walk stops after 200 fields, so 201 means more than 200")
	assert.Len(t, rows[0].Changes, schema.SettingChangeMaxFields)
}

// Fields, not documents: an entry of a list is found by its id, so a list in another order is no change; a step only moved on the canvas is no
// change; an integration made or deleted whole is one line with its id, type and name.
func TestSettingChanges_FieldsAreMatchedByIdAndPositionIsNoChange(t *testing.T) {
	system := settingChangeSystemDB(t)
	workspaceRow(t, system, `[{"id":"a","type":"email","name":"A","email_provider":{"kind":"smtp","rate_limit_per_minute":10}},{"id":"b","type":"email","name":"B","email_provider":{"kind":"ses","rate_limit_per_minute":20}}]`)
	last := settingChangeLastID(t, system)

	// The same integrations in another order: no field differs, but the first sender counts as the default one, so the order is one line.
	asChangeUser(t, system, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE workspaces SET integrations = '[{"id":"b","type":"email","name":"B","email_provider":{"kind":"ses","rate_limit_per_minute":20}},{"id":"a","type":"email","name":"A","email_provider":{"kind":"smtp","rate_limit_per_minute":10}}]' WHERE id = 'wsA'`)
	})
	rows := settingChangeRows(t, system, `id > $1`, last)
	require.Len(t, rows, 1)
	require.Len(t, rows[0].Changes, 1)
	assert.JSONEq(t, `{"old":["a","b"],"new":["b","a"]}`, mustJSON(t, rows[0].Changes["integrations[]"]))

	// An entry gone, one made and one changed, the rest in the order they were.
	last = settingChangeLastID(t, system)
	asChangeUser(t, system, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE workspaces SET integrations = '[{"id":"b","type":"email","name":"B","email_provider":{"kind":"ses","rate_limit_per_minute":25}},{"id":"c","type":"sms","name":"C","sms_provider":{"password":"NEWSECRET"}}]' WHERE id = 'wsA'`)
	})
	rows = settingChangeRows(t, system, `id > $1`, last)
	require.Len(t, rows, 1)
	assert.Len(t, rows[0].Changes, 3)
	assert.JSONEq(t, `{"old":20,"new":25}`, mustJSON(t, rows[0].Changes["integrations[b].email_provider.rate_limit_per_minute"]))
	assert.JSONEq(t, `{"old":{"id":"a","type":"email","name":"A"}}`, mustJSON(t, rows[0].Changes["integrations[a]"]))
	assert.JSONEq(t, `{"new":{"id":"c","type":"sms","name":"C"}}`, mustJSON(t, rows[0].Changes["integrations[c]"]))
	assert.NotContains(t, mustJSON(t, rows[0].Changes), "SECRET")

	workspace := settingChangeWorkspaceDB(t)
	mustExec(t, workspace, `INSERT INTO automations (id, workspace_id, name, status, tags, exit_on_reply, trigger_config, root_node_id, nodes)
		VALUES ('f1', 'wsA', 'Flow', 'draft', '{}', false, '{}', 'n1',
		'[{"id":"n1","type":"email","config":{"template_id":"t1"},"position":{"x":1,"y":1},"created_at":"2026-12-01T00:00:00Z"}]')`)
	last = settingChangeLastID(t, workspace)
	asChangeUser(t, workspace, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE automations SET nodes = '[{"id":"n1","type":"email","config":{"template_id":"t1"},"position":{"x":400,"y":9},"created_at":"2026-12-14T00:00:00Z"}]' WHERE id = 'f1'`)
	})
	assert.Empty(t, settingChangeRows(t, workspace, `id > $1`, last), "a step moved on the canvas, or stamped again, is no change of a setting")

	// A list with no ids is matched by position.
	mustExec(t, workspace, `INSERT INTO sender_domains (domain, daily_cap) VALUES ('a.example.test', 100)`)
	last = settingChangeLastID(t, workspace)
	asChangeUser(t, workspace, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE sender_domains SET warmup_steps = '[{"until_day":5,"growth_pct":25},{"until_day":10,"growth_pct":20},{"until_day":14,"growth_pct":10},{"until_day":null,"growth_pct":3}]' WHERE domain = 'a.example.test'`)
	})
	rows = settingChangeRows(t, workspace, `id > $1`, last)
	require.Len(t, rows, 1)
	assert.Len(t, rows[0].Changes, 1)
	assert.JSONEq(t, `{"old":15,"new":20}`, mustJSON(t, rows[0].Changes["warmup_steps[#1].growth_pct"]))
}

// The table is written by the trigger and kept by the cleaning function: no one else updates, deletes or truncates a row.
func TestSettingChanges_RowsCannotBeChangedExceptByTheCleaning(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	mustExec(t, db, `INSERT INTO sender_domains (domain, daily_cap) VALUES ('a.example.test', 100)`)
	require.Equal(t, 1, settingChangeCount(t, db))

	for _, statement := range []string{
		`UPDATE setting_changes SET who = 'someone'`,
		`DELETE FROM setting_changes`,
		`TRUNCATE setting_changes`,
		`UPDATE setting_change_failures SET failures = 0 WHERE false`,
	} {
		_, err := db.Exec(statement)
		if strings.Contains(statement, "setting_change_failures") {
			assert.NoError(t, err, "the counter is the trigger's to write")
			continue
		}
		assert.Error(t, err, statement)
	}
	assert.Equal(t, 1, settingChangeCount(t, db))

	// The cleaning keeps what is newer than its days and deletes what is older; it will not run with no days.
	mustExec(t, db, `INSERT INTO setting_changes (at, what, which, operation, who_kind) VALUES
		(now() - interval '401 days', 'sender_domains', 'old.example.test', 'changed', 'user'),
		(now() - interval '399 days', 'sender_domains', 'newer.example.test', 'changed', 'user')`)
	var deleted int
	require.NoError(t, db.QueryRow(`SELECT clean_setting_changes(400)`).Scan(&deleted))
	assert.Equal(t, 1, deleted)
	assert.Equal(t, 2, settingChangeCount(t, db))
	_, err := db.Exec(`SELECT clean_setting_changes(0)`)
	assert.Error(t, err)
	_, err = db.Exec(`DELETE FROM setting_changes`)
	assert.Error(t, err, "the cleaning's permission is gone when it ends")
	assert.Equal(t, 2, settingChangeCount(t, db))
}

// Nobody but the owner reads the record: a role the reports use, which was given every table by default privileges, has no right on the two
// tables once the definitions have run, and still has its right on the others.
func TestSettingChanges_ReportsUsersGetNoRight(t *testing.T) {
	role := fmt.Sprintf("sc_reports_%d", time.Now().UnixNano())
	db, _ := settingChangeScratch(t)
	require.NoError(t, InitializeWorkspaceDatabase(db))
	admin := db
	mustExec(t, admin, `CREATE ROLE `+role)
	t.Cleanup(func() { _, _ = admin.Exec(`DROP OWNED BY ` + role); _, _ = admin.Exec(`DROP ROLE IF EXISTS ` + role) })
	mustExec(t, admin, `GRANT SELECT ON ALL TABLES IN SCHEMA public TO `+role)
	mustExec(t, admin, `GRANT SELECT ON setting_changes, setting_change_failures TO PUBLIC`)

	can := func(table string) bool {
		var ok bool
		require.NoError(t, db.QueryRow(`SELECT has_table_privilege($1, $2, 'SELECT')`, role, table).Scan(&ok))
		return ok
	}
	require.True(t, can("setting_changes"), "the grant took")
	require.True(t, can("contacts"))

	// the migration, or the next start, runs the definitions again
	require.NoError(t, InitializeWorkspaceDatabase(db))
	assert.False(t, can("setting_changes"))
	assert.False(t, can("setting_change_failures"))
	assert.True(t, can("contacts"), "the other tables keep their grants")
}
