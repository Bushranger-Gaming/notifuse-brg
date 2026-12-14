package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
)

// The closing reading of the record (docs/setting-changes.md): the holds of a sender domain, the personal values, the refusal that tells the server
// how to count it, the broadcast rule and the floor of the retention.

// P1. A hold is a stop from active and from another hold, and a release is none. A hold that a listing makes carries the verdict it comes with.
func TestSettingChanges_AHoldFromAnotherHoldIsAStopAndAReleaseIsNone(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	row := func(state, reason string) string {
		return `{"domain":"a.example.test","daily_cap":480,"state":"` + state + `","state_reason":` + jsonText(reason) + `,"state_by":"x","warmup_hold":false}`
	}
	for _, c := range []struct {
		name     string
		old, new string
		stops    bool
	}{
		{"active to a person's hold", row("active", ""), row("held_manual", "a person held it"), true},
		{"active to a gate's hold", row("active", ""), row("held_gate", "the gate"), true},
		{"active to a listing's hold", row("active", ""), row("held_blocklist", "listed"), true},
		{"a gate's hold made a person's", row("held_gate", "the gate"), row("held_manual", "a person took it"), true},
		{"a listing's hold made a person's", row("held_blocklist", "listed"), row("held_manual", "a person took it"), true},
		{"a person's hold made a gate's", row("held_manual", "a person held it"), row("held_gate", "the gate"), true},
		{"a gate's hold made a listing's", row("held_gate", "the gate"), row("held_blocklist", "listed"), true},
		{"a gate's hold released", row("held_gate", "the gate"), row("active", "released"), false},
		{"a person's hold released", row("held_manual", "a person held it"), row("active", "released"), false},
		{"a listing's hold released", row("held_blocklist", "listed"), row("active", "released"), false},
		{"a hold that is the same hold, with a new reason", row("held_manual", "one"), row("held_manual", "two"), false},
		{"a hold with another thing changed", row("held_gate", "the gate"), strings.Replace(row("held_manual", "a person took it"), `"daily_cap":480`, `"daily_cap":900`, 1), false},
	} {
		assert.Equal(t, c.stops, onlyStops(t, db, "sender_domains", c.old, c.new), c.name)
	}
}

func TestSettingChanges_AHoldThatAListingMakesCarriesTheVerdict(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	row := func(state, status, since, checked, vendor string) string {
		return `{"domain":"a.example.test","daily_cap":480,"state":"` + state + `","state_reason":null,"state_by":"","blocklist_status":` + jsonText(status) +
			`,"blocklist_since":` + jsonText(since) + `,"blocklist_checked_at":` + jsonText(checked) + `,"vendor_info":` + vendor + `}`
	}
	clean := row("active", "", "", "", `null`)
	listed := row("held_blocklist", "listed", "2026-12-14T00:00:00Z", "2026-12-14T00:00:01Z", `{"vendor":"x","lists":["one"]}`)
	assert.True(t, onlyStops(t, db, "sender_domains", clean, listed), "a hold and the verdict that comes with it")
	assert.True(t, onlyStops(t, db, "sender_domains", row("held_gate", "", "", "", `null`), listed), "from a gate's hold, with the verdict")

	// the verdict goes with a listing's hold and with no other
	assert.False(t, onlyStops(t, db, "sender_domains", clean, strings.Replace(listed, `"held_blocklist"`, `"held_manual"`, 1)), "a person's hold with a verdict written beside it")
	// and nothing else goes with it
	assert.False(t, onlyStops(t, db, "sender_domains", clean, strings.Replace(listed, `"daily_cap":480`, `"daily_cap":900`, 1)), "a listing's hold and a raise")
	assert.False(t, onlyStops(t, db, "sender_domains", row("held_blocklist", "listed", "2026-12-14T00:00:00Z", "2026-12-14T00:00:01Z", `{"vendor":"x"}`),
		row("active", "", "", "", `null`)), "a delisting releases the hold: no stop")
}

func jsonText(value string) string {
	if value == "" {
		return "null"
	}
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

// P1. A domain with no row yet is made by an insert before the hold, the growth hold or the lowering of its limit that the request is for. With
// the record broken, that insert goes through when it is the row the product makes for a domain it sees first or differs from it by stops only.
func TestSettingChanges_ADomainWithNoRowYetIsMadeAndStoppedUnderABrokenRecord(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	for _, who := range stopWhos {
		for _, c := range []struct {
			name   string
			insert string
			made   bool
		}{
			{"the seed row", `INSERT INTO sender_domains (domain, daily_cap, updated_at, updated_by) VALUES ('a.example.test', 480, now(), 'someone')`, true},
			{"a row that is held", `INSERT INTO sender_domains (domain, daily_cap, state, state_reason, state_by) VALUES ('a.example.test', 480, 'held_manual', 'a person held it', 'someone')`, true},
			{"a row with the growth hold", `INSERT INTO sender_domains (domain, daily_cap, warmup_hold) VALUES ('a.example.test', 480, true)`, true},
			{"a row with a lowered limit", `INSERT INTO sender_domains (domain, daily_cap) VALUES ('a.example.test', 300)`, true},
			{"a row with a limit of nothing", `INSERT INTO sender_domains (domain, daily_cap) VALUES ('a.example.test', 0)`, true},
			{"a row held and lowered", `INSERT INTO sender_domains (domain, daily_cap, state) VALUES ('a.example.test', 100, 'held_gate')`, true},
			{"a row with a raised limit", `INSERT INTO sender_domains (domain, daily_cap) VALUES ('a.example.test', 900)`, false},
			{"a row with the warm-up on", `INSERT INTO sender_domains (domain, daily_cap, warmup_enabled) VALUES ('a.example.test', 480, true)`, false},
			{"a held row with a raised limit", `INSERT INTO sender_domains (domain, daily_cap, state) VALUES ('a.example.test', 900, 'held_manual')`, false},
			{"a held row with another setting changed", `INSERT INTO sender_domains (domain, daily_cap, state, bounce_stop_threshold_pct) VALUES ('a.example.test', 480, 'held_manual', 9)`, false},
		} {
			assert.Equal(t, c.made, goesThrough(t, db, who, c.insert), "%s, by %s", c.name, who.name)
			mustExec(t, db, `DELETE FROM sender_domains`)
		}
	}

	// the table is not touched by what is not a sender domain's insert: a flow or a broadcast made while the record is broken is refused
	system := settingChangeSystemDB(t)
	assert.False(t, goesThrough(t, system, stopWho{"a person", "user"}, `INSERT INTO workspaces (id, name, settings, integrations, created_at, updated_at) VALUES ('wsB', 'B', '{}', '[]', now(), now())`),
		"a workspace made while the record is broken")
}

// P1 and the S3 one-liner. A broadcast is paused from the statuses the pause route takes (processing, processed) and from scheduled; a draft, a
// failed one or one that is paused already is not a pause, and a cancel is a stop from any status but cancelled.
func TestSettingChanges_ABroadcastIsPausedOnlyFromWhatTheProductPauses(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	row := func(status string) string {
		return `{"id":"b1","workspace_id":"wsA","name":"B","status":"` + status + `","paused_at":null,"cancelled_at":null}`
	}
	for status, stops := range map[string]bool{
		"scheduled": true, "processing": true, "processed": true,
		"draft": false, "failed": false, "testing": false, "test_completed": false, "winner_selected": false, "paused": false, "cancelled": false,
	} {
		assert.Equal(t, stops, onlyStops(t, db, "broadcasts", row(status), row("paused")), "%s to paused", status)
	}
	for status, stops := range map[string]bool{"draft": true, "scheduled": true, "processing": true, "paused": true, "processed": true, "failed": true, "cancelled": false} {
		assert.Equal(t, stops, onlyStops(t, db, "broadcasts", row(status), row("cancelled")), "%s to cancelled", status)
	}
	assert.False(t, onlyStops(t, db, "broadcasts", row("paused"), row("processing")), "a resume is no stop")
}

// The retention has a floor: the function refuses to delete rows younger than it, and a setting below it is raised to it.
func TestSettingChanges_TheRetentionHasAFloor(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	for _, days := range []int{0, 1, 7, schema.SettingChangeKeepDaysFloor - 1} {
		_, err := db.Exec(`SELECT clean_setting_changes($1)`, days)
		require.Error(t, err, "%d days", days)
		assert.ErrorContains(t, err, "at least 30")
	}
	for _, days := range []int{schema.SettingChangeKeepDaysFloor, 400} {
		var deleted int64
		require.NoError(t, db.QueryRow(`SELECT clean_setting_changes($1)`, days).Scan(&deleted), "%d days", days)
	}
}

// S2-3. A value somebody typed is never in the table: what stays readable is the known setting fields, and any other string is a length.
func TestSettingChanges_APersonalValueIsOnlyALength(t *testing.T) {
	system := settingChangeSystemDB(t)
	workspace := settingChangeWorkspaceDB(t)

	changes := func(db *sql.DB, what string) map[string]string {
		t.Helper()
		out := map[string]string{}
		rows, err := db.Query(`SELECT path, entry::text FROM setting_changes c, jsonb_each(c.changes) AS e(path, entry) WHERE c.what = $1 ORDER BY c.id DESC`, what)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var path, entry string
			require.NoError(t, rows.Scan(&path, &entry))
			// compact, as the row is read by the list
			var decoded any
			require.NoError(t, json.Unmarshal([]byte(entry), &decoded))
			compact, err := json.Marshal(decoded)
			require.NoError(t, err)
			if _, seen := out[path]; !seen {
				out[path] = string(compact)
			}
		}
		require.NoError(t, rows.Err())
		return out
	}
	everything := func(db *sql.DB) string {
		var all string
		require.NoError(t, db.QueryRow(`SELECT coalesce(string_agg(changes::text, ' '), '') FROM setting_changes`).Scan(&all))
		return all
	}
	personal := []string{"Smith", "Nguyen", "0400123456", "0400 123 456", "61400123456", "Jane", "Some One"}

	// the conditions of a flow: a trigger and a filter step, with a surname and a phone number as string and as number values
	settingChangeBase(t, workspace, "automations")
	asChangeUser(t, workspace, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE automations SET name = 'Winback for Jane Smith', trigger_config = $1::jsonb, nodes = $2::jsonb WHERE id = 'f1'`,
			`{"event_kind":"custom_event","conditions":{"kind":"branch","branch":{"operator":"and","leaves":[
				{"kind":"leaf","leaf":{"table":"contacts","contact":{"filters":[
					{"field_name":"last_name","field_type":"string","operator":"equals","string_values":["Smith","Nguyen"]},
					{"field_name":"phone","field_type":"number","operator":"equals","number_values":[61400123456]}]}}},
				{"kind":"leaf","leaf":{"table":"custom_events_goals","custom_events_goal":{"goal_type":"purchase","aggregate_operator":"sum","operator":"gte","value":50,"value_2":90}}}]}}}`,
			`[{"id":"n1","type":"filter","config":{"conditions":{"kind":"leaf","leaf":{"table":"contacts","contact":{"filters":[
				{"field_name":"phone","field_type":"string","operator":"equals","string_values":["0400123456","0400 123 456"]}]}}},"continue_node_id":"n2"},"position":{"x":1,"y":1}}]`)
	})
	flow := changes(workspace, "automations")
	for path, entry := range flow {
		for _, value := range personal {
			assert.NotContains(t, entry, value, "%s", path)
		}
	}
	assert.JSONEq(t, `{"changed":true,"old_length":4,"new_length":22}`, flow["name"], "a flow's name is a length")
	assert.Contains(t, flow["trigger_config.conditions.branch.leaves[#0].leaf.contact.filters[#0].string_values"], `"changed":true`)
	require.Contains(t, flow, "trigger_config.conditions.branch.leaves[#0].leaf.contact.filters[#1].number_values")
	assert.Contains(t, flow["trigger_config.conditions.branch.leaves[#0].leaf.contact.filters[#1].number_values"], `"changed":true`)
	assert.NotContains(t, flow["trigger_config.conditions.branch.leaves[#1].leaf.custom_events_goal.value"], "50", "a number a condition compares with is a length too")
	// what is in the filter step is a length as well, and the setting around it stays readable
	filterStep := false
	for path, entry := range flow {
		if strings.HasPrefix(path, "nodes[n1].config.conditions") && strings.HasSuffix(path, "string_values") {
			filterStep = true
			assert.Contains(t, entry, `"changed":true`, path)
		}
	}
	assert.True(t, filterStep, "the filter step's values are in the row, as a length: %v", flow)

	// a broadcast's name
	settingChangeBase(t, workspace, "broadcasts")
	asChangeUser(t, workspace, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE broadcasts SET name = 'For Jane Smith 0400123456', status = 'scheduled', tags = '{vip,winback}' WHERE id = 'b1'`)
	})
	broadcast := changes(workspace, "broadcasts")
	assert.JSONEq(t, `{"changed":true,"old_length":9,"new_length":25}`, broadcast["name"], "a broadcast's name is a length")
	assert.JSONEq(t, `{"old":"draft","new":"scheduled"}`, broadcast["status"], "an enum stays readable")

	// the workspace's settings and integrations: a prompt, a text, a template's blocks and the name of the person who paused all marketing
	settingChangeBase(t, system, "workspaces")
	asChangeUser(t, system, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE workspaces SET
			settings = jsonb_set(settings || jsonb_build_object(
					'ai', jsonb_build_object('system_prompt', 'Always call Jane Smith on 0400123456', 'special_answer_text', 'Ask for Nguyen'),
					'template_blocks', '[{"id":"b","name":"Footer","block":{"type":"text","content":"Smith"}}]'::jsonb),
				'{sending_rules,marketing_pause}', '{"on":true,"since":"2026-12-14T00:00:00Z","by":"u1","by_name":"Some One","reason":"too many bounces"}'),
			integrations = jsonb_set(jsonb_set(integrations, '{0,email_provider,senders}', '[{"id":"s1","name":"Support","email":"jane@example.test"}]'),
				'{0,email_provider,rate_limit_per_minute}', '30')
			WHERE id = 'wsA'`)
	})
	settings := changes(system, "workspaces")
	for path, entry := range settings {
		for _, value := range personal {
			assert.NotContains(t, entry, value, "%s", path)
		}
	}
	assert.Contains(t, settings["settings.ai.system_prompt"], `"changed":true`)
	assert.Contains(t, settings["settings.ai.special_answer_text"], `"changed":true`)
	assert.Contains(t, settings["settings.sending_rules.marketing_pause.by_name"], `"changed":true`, "the name of the person who paused")
	assert.JSONEq(t, `{"new":"u1"}`, settings["settings.sending_rules.marketing_pause.by"], "the id of the person stays readable")
	assert.JSONEq(t, `{"new":"too many bounces"}`, settings["settings.sending_rules.marketing_pause.reason"], "a reason stays readable, cleaned")
	assert.JSONEq(t, `{"old":60,"new":30}`, settings["integrations[news].email_provider.rate_limit_per_minute"], "a number stays readable")
	assert.Contains(t, everything(system), "too many bounces")
	assert.NotContains(t, everything(system), "jane@example.test", "a sender added whole is an id, a type and a name: no address")

	// a timezone, a language, an id and a flag are known fields and stay readable
	asChangeUser(t, system, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE workspaces SET settings = jsonb_set(jsonb_set(settings, '{timezone}', '"Europe/Paris"'), '{default_language}', '"fr"') WHERE id = 'wsA'`)
	})
	readable := changes(system, "workspaces")
	assert.JSONEq(t, `{"old":"UTC","new":"Europe/Paris"}`, readable["settings.timezone"])
	assert.JSONEq(t, `{"new":"fr"}`, readable["settings.default_language"])

	// a long text is a length, whatever the name of the field it is in
	asChangeUser(t, system, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE workspaces SET settings = jsonb_set(settings, '{default_language}', to_jsonb(repeat('Smith ', 40))) WHERE id = 'wsA'`)
	})
	long := changes(system, "workspaces")
	assert.JSONEq(t, `{"changed":true,"old_length":2,"new_length":240}`, long["settings.default_language"], "a text over the length of a setting is a length")
}

// P4. A refused save says what the server needs to count it: the table, the workspace, who and which row, as the detail of its error.
func TestSettingChanges_ARefusalSaysWhatTheServerNeedsToCountIt(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	settingChangeBase(t, db, "broadcasts")
	breakTheRecord(t, db, false)
	defer mendTheRecord(t, db)

	err := changeAs(db, stopWho{"a person", "user"}, `UPDATE broadcasts SET name = 'Renamed' WHERE id = 'b1'`)
	require.Error(t, err)
	var pgErr *pq.Error
	require.True(t, errors.As(err, &pgErr), "%v", err)
	assert.Equal(t, pq.ErrorCode(schema.SettingChangeFailureState), pgErr.Code)
	assert.Equal(t, "broadcasts", pgErr.Table)
	var said map[string]string
	require.NoError(t, json.Unmarshal([]byte(pgErr.Detail), &said), pgErr.Detail)
	assert.Equal(t, "broadcasts", said["table"])
	assert.Equal(t, "wsA", said["workspace"])
	assert.Equal(t, "user", said["who_kind"])
	assert.Equal(t, "who-1", said["who"])
	assert.Equal(t, "b1", said["which"])
	assert.Equal(t, "42P01", said["sqlstate"])
	assert.NotContains(t, pgErr.Detail, "Renamed", "the detail says nothing of the change")
}
