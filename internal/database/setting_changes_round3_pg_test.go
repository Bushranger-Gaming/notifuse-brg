package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// The second reading of the record (docs/setting-changes.md): the stop rule is exact (a throttle's numbers are no stop, a slowdown is one only
// when it really slows, the whole row is compared), the paths and the texts of a row are cleaned, and what a row stores has a size.

// goesThrough breaks the record of db, makes the change as who, mends the record and says whether the change went through.
func goesThrough(t *testing.T, db *sql.DB, who stopWho, query string) bool {
	t.Helper()
	breakTheRecord(t, db, false)
	err := changeAs(db, who, query)
	mendTheRecord(t, db)
	if err != nil {
		require.True(t, isRefusedForTheRecord(err), "the refusal is the record's: %v", err)
		return false
	}
	return true
}

func timeIn(d time.Duration) string { return time.Now().UTC().Add(d).Format(time.RFC3339) }

func workspaceWith(t *testing.T, db *sql.DB, settings, integrations string) {
	t.Helper()
	mustExec(t, db, `INSERT INTO workspaces (id, name, settings, integrations, created_at, updated_at) VALUES ('wsA', 'Alpha', $1::jsonb, $2::jsonb, now(), now())`, settings, integrations)
}

// R1. The numbers of a throttle are no stop: lowering the window's total raises the share a destination inherits, and lowering a group's limit
// can change which group is the exempt largest.
func TestSettingChanges_ThrottleNumbersAreNoStop(t *testing.T) {
	system := settingChangeSystemDB(t)
	workspaceWith(t, system, `{}`, `[{"id":"a","type":"email","name":"A","email_provider":{"rate_limit_per_minute":60,
		"throttle":{"enabled":true,"per_destination":true,"max_per_window":100,"window_seconds":60,"group_limits":{"gmail":20}}}}]`)
	for i, who := range stopWhos {
		for name, set := range map[string]string{
			"the window's total, 100 to 50 with a group limit of 20 fixed": `integrations = jsonb_set(integrations, '{0,email_provider,throttle,max_per_window}', '50')`,
			"a group's limit lowered":                                      `integrations = jsonb_set(integrations, '{0,email_provider,throttle,group_limits,gmail}', '10')`,
		} {
			assert.False(t, goesThrough(t, system, who, `UPDATE workspaces SET `+set+` WHERE id = 'wsA'`), "%s, by %s, is refused", name, who.name)
		}
		// the limit per minute stays a stop
		assert.True(t, goesThrough(t, system, who, `UPDATE workspaces SET integrations = jsonb_set(integrations, '{0,email_provider,rate_limit_per_minute}', '`+fmt.Sprint(50-10*i)+`') WHERE id = 'wsA'`), who.name)
	}
}

// R2. A list of slowdowns is a stop only when it really slows: decided on the function, in every direction.
func TestSettingChanges_ASlowdownIsAStopOnlyWhenItReallySlows(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	future, later, past := timeIn(time.Hour), timeIn(2*time.Hour), timeIn(-time.Hour)
	entry := func(group string, factor interface{}, until string) string {
		parts := []string{fmt.Sprintf(`"group":%q`, group)}
		if factor != "absent" {
			value, _ := json.Marshal(factor)
			parts = append(parts, `"factor":`+string(value))
		}
		if until != "" {
			parts = append(parts, fmt.Sprintf(`"until":%q`, until))
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
	list := func(entries ...string) string { return "[" + strings.Join(entries, ",") + "]" }
	stop := func(old, new string) bool {
		var ok sql.NullBool
		wrap := func(slowdowns string) string {
			return `{"integrations":[{"id":"a","email_provider":{"destination_slowdowns":` + slowdowns + `}}]}`
		}
		require.NoError(t, db.QueryRow(`SELECT setting_change_only_stops('workspaces', $1::jsonb, $2::jsonb)`, wrap(old), wrap(new)).Scan(&ok))
		return ok.Valid && ok.Bool
	}

	cases := []struct {
		name     string
		old, new string
		want     bool
	}{
		{"a new slowdown", list(), list(entry("gmail", 0.5, future)), true},
		{"a missing factor", list(), list(entry("gmail", "absent", future)), false},
		{"a factor that is null", list(), list(entry("gmail", nil, future)), false},
		{"a factor of 0 (the sending never goes under 1: it is not 'send nothing')", list(), list(entry("gmail", 0, future)), false},
		{"a factor of 1", list(), list(entry("gmail", 1, future)), false},
		{"a factor over 1", list(), list(entry("gmail", 1.5, future)), false},
		{"a negative factor", list(), list(entry("gmail", -0.5, future)), false},
		{"a factor that is a text", list(), list(entry("gmail", "0.5", future)), false},
		{"no until", list(), list(entry("gmail", 0.5, "")), false},
		{"an until that has passed", list(), list(entry("gmail", 0.5, past)), false},
		{"a group twice in the new list", list(), list(entry("gmail", 0.5, future), entry("gmail", 0.4, later)), false},
		{"a group twice in the old list", list(entry("gmail", 0.5, future), entry("gmail", 0.4, later)), list(entry("gmail", 0.3, later)), false},
		{"an entry with no group", list(), list(`{"factor":0.5,"until":"` + future + `"}`), false},
		{"a stronger slowdown, the same end", list(entry("gmail", 0.5, future)), list(entry("gmail", 0.4, future)), true},
		{"a stronger and longer slowdown", list(entry("gmail", 0.5, future)), list(entry("gmail", 0.4, later)), true},
		{"an active .5 made .4 that has already expired", list(entry("gmail", 0.5, future)), list(entry("gmail", 0.4, past)), false},
		{"a weaker slowdown", list(entry("gmail", 0.5, future)), list(entry("gmail", 0.6, later)), false},
		{"a shorter slowdown", list(entry("gmail", 0.5, later)), list(entry("gmail", 0.5, future)), false},
		{"an active slowdown gone", list(entry("gmail", 0.5, future)), list(), false},
		{"an active slowdown gone while another is made", list(entry("gmail", 0.5, future)), list(entry("yahoo", 0.5, future)), false},
		{"an expired entry pruned while a new one is made", list(entry("yahoo", 0.5, past)), list(entry("gmail", 0.5, future)), true},
		{"an expired entry pruned alone: the same slowdowns are in force", list(entry("yahoo", 0.5, past)), list(), true},
		{"an expired entry that stays while a new one is made", list(entry("yahoo", 0.5, past)), list(entry("yahoo", 0.5, past), entry("gmail", 0.5, future)), true},
		{"an expired entry changed (it is a new slowdown, and it is not in force)", list(entry("yahoo", 0.5, past)), list(entry("yahoo", 0.4, past)), false},
		{"an active entry kept and another added", list(entry("gmail", 0.5, future)), list(entry("gmail", 0.5, future), entry("yahoo", 0.3, future)), true},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, stop(c.old, c.new), c.name)
	}

	// and through the trigger, by a person, a key and by hand: a new slowdown with no factor is refused, a real one goes through
	system := settingChangeSystemDB(t)
	workspaceWith(t, system, `{}`, `[{"id":"a","type":"email","name":"A","email_provider":{"rate_limit_per_minute":60}}]`)
	for _, who := range stopWhos {
		set := func(slowdowns string) string {
			return `UPDATE workspaces SET integrations = jsonb_set(integrations, '{0,email_provider,destination_slowdowns}', '` + slowdowns + `'::jsonb) WHERE id = 'wsA'`
		}
		assert.False(t, goesThrough(t, system, who, set(list(entry("gmail", "absent", later)))), "no factor, by %s", who.name)
		assert.False(t, goesThrough(t, system, who, set(list(entry("gmail", nil, later)))), "factor null, by %s", who.name)
		assert.True(t, goesThrough(t, system, who, set(list(entry("gmail", 0.5, later)))), "a real slowdown, by %s", who.name)
		mustExec(t, system, `UPDATE workspaces SET integrations = jsonb_set(integrations, '{0,email_provider}', '{"rate_limit_per_minute":60}')`)
	}
}

// R3. The whole row is compared: the key, the ids and what the server fetched must be equal on both sides, and only time stamps and who saved
// may differ.
func TestSettingChanges_AStopComparesTheWholeRow(t *testing.T) {
	workspace := settingChangeWorkspaceDB(t)
	system := settingChangeSystemDB(t)
	for _, who := range stopWhos {
		mustExec(t, workspace, `INSERT INTO sender_domains (domain, daily_cap, state, vendor_info, last_reason) VALUES ('held.example.test', 800, 'held_manual', '{"checks":1}', 'a reason')`)
		for name, set := range map[string]string{
			"a held domain renamed while its limit is lowered":                      `domain = 'renamed.example.test', daily_cap = 100`,
			"a stop and a change of what the block lists said (vendor_info)":        `daily_cap = 100, vendor_info = '{"checks":2}'`,
			"a stop and a change of the engine's text of a day (last_reason)":       `daily_cap = 100, last_reason = 'another'`,
			"a stop and a change of the time of the last check of the block lists":  `daily_cap = 100, blocklist_checked_at = now()`,
			"a stop and a change of a recorded setting that is no part of the stop": `daily_cap = 100, warmup_start_cap = 900`,
		} {
			assert.False(t, goesThrough(t, workspace, who, `UPDATE sender_domains SET `+set+` WHERE domain = 'held.example.test'`), "%s, by %s", name, who.name)
		}
		// the stamps that go with a stop may differ
		assert.True(t, goesThrough(t, workspace, who, `UPDATE sender_domains SET daily_cap = 100, updated_at = now(), updated_by = 'someone', state_since = now() WHERE domain = 'held.example.test'`), who.name)
		mustExec(t, workspace, `DELETE FROM sender_domains`)

		workspaceWith(t, system, `{}`, `[]`)
		assert.False(t, goesThrough(t, system, who, `UPDATE workspaces SET id = 'wsB', settings = '{"sending_rules":{"marketing_pause":{"on":true}}}' WHERE id = 'wsA'`), "a pause and a change of the key, by %s", who.name)
		assert.False(t, goesThrough(t, system, who, `UPDATE workspaces SET name = 'Renamed', settings = '{"sending_rules":{"marketing_pause":{"on":true}}}' WHERE id = 'wsA'`), "a pause and a rename, by %s", who.name)
		// the workspace's key encrypted again at every full save is a change of a field of the row: a stop made through the whole form is refused
		assert.False(t, goesThrough(t, system, who, `UPDATE workspaces SET settings = '{"encrypted_secret_key":"another","sending_rules":{"marketing_pause":{"on":true}}}' WHERE id = 'wsA'`), "a pause and the key encrypted again, by %s", who.name)
		mustExec(t, system, `DELETE FROM workspaces`)
	}
}

// R4. Real stops that were refused: a limit added where there was none, a pause on a workspace whose rules are null. And what stays outside.
func TestSettingChanges_RealStopsThatWereRefused(t *testing.T) {
	system := settingChangeSystemDB(t)
	workspace := settingChangeWorkspaceDB(t)
	pause := `{"on":true,"since":"2026-12-14T00:00:00Z","by":"someone","by_name":"Some One","reason":"too many bounces"}`
	for _, who := range stopWhos {
		for _, before := range []string{`{"kind":"smtp"}`, `{"kind":"smtp","rate_limit_per_minute":0}`, `{"kind":"smtp","rate_limit_per_minute":null}`} {
			workspaceWith(t, system, `{}`, `[{"id":"a","type":"email","name":"A","email_provider":`+before+`}]`)
			assert.True(t, goesThrough(t, system, who, `UPDATE workspaces SET integrations = jsonb_set(integrations, '{0,email_provider,rate_limit_per_minute}', '30') WHERE id = 'wsA'`),
				"a limit added to %s, by %s", before, who.name)
			assert.False(t, goesThrough(t, system, who, `UPDATE workspaces SET integrations = jsonb_set(integrations, '{0,email_provider,rate_limit_per_minute}', '0') WHERE id = 'wsA'`),
				"a limit of 0 is none, by %s", who.name)
			mustExec(t, system, `DELETE FROM workspaces`)
		}
		for name, settings := range map[string]string{"null": `{"sending_rules":null}`, "an empty object": `{"sending_rules":{}}`, "missing": `{}`} {
			workspaceWith(t, system, settings, `[]`)
			assert.True(t, goesThrough(t, system, who, `UPDATE workspaces SET settings = settings || jsonb_build_object('sending_rules', jsonb_build_object('marketing_pause', '`+pause+`'::jsonb)) WHERE id = 'wsA'`),
				"a pause on a workspace whose sending_rules is %s, by %s", name, who.name)
			mustExec(t, system, `DELETE FROM workspaces`)
		}

		// the night pause from "never" to "hours" is not on the settled list, so it is refused while the record is broken
		mustExec(t, workspace, `INSERT INTO night_pauses (kind, ref, mode) VALUES ('sender', 'mail.example.test', 'never')`)
		assert.False(t, goesThrough(t, workspace, who, `UPDATE night_pauses SET mode = 'hours', from_time = '01:00', to_time = '05:00' WHERE ref = 'mail.example.test'`), "the night pause, by %s", who.name)
		mustExec(t, workspace, `DELETE FROM night_pauses`)
	}
}

// R5. A key or an id goes into a path only when it may; nothing of it shows otherwise, and no key can look like the sender's path.
func TestSettingChanges_APathHoldsOnlyWhatMayBeInAPath(t *testing.T) {
	workspace := settingChangeWorkspaceDB(t)
	system := settingChangeSystemDB(t)
	node := func(id, template string) string {
		return fmt.Sprintf(`[{"id":%q,"type":"email","config":{"template_id":%q}}]`, id, template)
	}
	flow := func(nodes string) {
		mustExec(t, workspace, `INSERT INTO automations (id, workspace_id, name, status, tags, exit_on_reply, trigger_config, root_node_id, nodes)
			VALUES ('f1', 'wsA', 'Flow', 'draft', '{}', false, '{}', 'n1', $1::jsonb)`, nodes)
	}
	whole := func(db *sql.DB) string {
		var text string
		require.NoError(t, db.QueryRow(`SELECT coalesce(string_agg(to_jsonb(c)::text, ' '), '') FROM setting_changes c`).Scan(&text))
		return text
	}

	for _, id := range []string{"alice.person@example.test", "https://example.test/p?token=MARKERTOKEN", "a b", "x[0].email", strings.Repeat("l", 65), "ok@@"} {
		mustExec(t, workspace, `DELETE FROM automations`)
		flow(node(id, "t1"))
		last := settingChangeLastID(t, workspace)
		asChangeUser(t, workspace, func(tx *sql.Tx) {
			mustExec(t, tx, `UPDATE automations SET nodes = $1::jsonb WHERE id = 'f1'`, node(id, "t2"))
		})
		rows := settingChangeRows(t, workspace, `id > $1`, last)
		require.Len(t, rows, 1, id)
		assert.JSONEq(t, `{"old":"t1","new":"t2"}`, mustJSON(t, rows[0].Changes["nodes[#0].config.template_id"]), "an id that may not be in a path is the position: %q", id)
		text := whole(workspace)
		for _, bad := range []string{"person@example", "MARKERTOKEN", "example.test/p"} {
			assert.NotContains(t, text, bad, id)
		}
		assert.NotContains(t, mustJSON(t, rows[0].Changes), id)
	}

	// an entry made whole whose id may not be told: its type and name only
	mustExec(t, workspace, `DELETE FROM automations`)
	last := settingChangeLastID(t, workspace)
	flow(node("alice.person@example.test", "t1"))
	rows := settingChangeRows(t, workspace, `id > $1`, last)
	require.Len(t, rows, 1)
	assert.NotContains(t, mustJSON(t, rows[0].Changes), "person@example")

	// an object key that may not be in a path: one "changed" at its parent, and nothing of the key or of what it holds
	workspaceWith(t, system, `{}`, `[{"id":"news","type":"email","name":"News","email_provider":{"kind":"smtp"}}]`)
	last = settingChangeLastID(t, system)
	asChangeUser(t, system, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE workspaces SET integrations = '[{"id":"news","type":"email","name":"News","email_provider":{"kind":"smtp","senders[0].email":"forged.person@example.test","another one":"MARKERVALUE"}}]' WHERE id = 'wsA'`)
	})
	rows = settingChangeRows(t, system, `id > $1`, last)
	require.Len(t, rows, 1)
	assert.JSONEq(t, `{"changed":true}`, mustJSON(t, rows[0].Changes["integrations[news].email_provider"]))
	assert.Len(t, rows[0].Changes, 1)
	assert.NotContains(t, whole(system), "forged.person")
	assert.NotContains(t, whole(system), "MARKERVALUE")

	// a key with dots that reads like the sender's own path is not the sender's path: the dots are written %2E, and its address is not kept,
	// while the real sender's address is
	asChangeUser(t, system, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE workspaces SET integrations = '[{"id":"news","type":"email","name":"News","email_provider":{"kind":"smtp","senders":[{"id":"s1","email":"real.sender@example.test"}]},"email_provider.senders":[{"id":"s1","email":"forged.person@example.test"}]}]' WHERE id = 'wsA'`)
	})
	last = settingChangeLastID(t, system)
	asChangeUser(t, system, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE workspaces SET integrations = '[{"id":"news","type":"email","name":"News","email_provider":{"kind":"smtp","senders":[{"id":"s1","email":"real.sender2@example.test"}]},"email_provider.senders":[{"id":"s1","email":"forged.person2@example.test"}]}]' WHERE id = 'wsA'`)
	})
	rows = settingChangeRows(t, system, `id > $1`, last)
	require.Len(t, rows, 1)
	assert.JSONEq(t, `{"old":"real.sender@example.test","new":"real.sender2@example.test"}`, mustJSON(t, rows[0].Changes["integrations[news].email_provider.senders[s1].email"]), "the sender's own address is kept")
	forged := rows[0].Changes["integrations[news].email_provider%2Esenders[s1].email"]
	assert.Equal(t, true, forged["changed"], "the address under a key that only looks like the sender's path is not kept")
	assert.NotContains(t, forged, "new")
	assert.NotContains(t, whole(system), "forged.person")
}

// R6. A link whose authority is not one we trust is only "changed".
func TestSettingChanges_ALinkWithAnAuthorityWeDoNotTrustIsOnlyChanged(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	url := func(u string) string { return fmt.Sprintf(`[{"id":"n1","type":"webhook","config":{"url":%q}}]`, u) }
	for _, u := range []string{`https://example.com\secret/path`, `https://example.com\@evil.test/x`, `https://exa_mple.com/x`, `https://exämple.com/x`, `https://[::1]/x`, `https://ex%61mple.com/x`} {
		mustExec(t, db, `DELETE FROM automations`)
		mustExec(t, db, `INSERT INTO automations (id, workspace_id, name, status, tags, exit_on_reply, trigger_config, root_node_id, nodes)
			VALUES ('f1', 'wsA', 'Flow', 'draft', '{}', false, '{}', 'n1', $1::jsonb)`, url("https://old.example.test/a"))
		last := settingChangeLastID(t, db)
		asChangeUser(t, db, func(tx *sql.Tx) {
			mustExec(t, tx, `UPDATE automations SET nodes = $1::jsonb WHERE id = 'f1'`, url(u))
		})
		rows := settingChangeRows(t, db, `id > $1`, last)
		require.Len(t, rows, 1, u)
		entry := rows[0].Changes["nodes[n1].config.url"]
		assert.Equal(t, true, entry["changed"], u)
		assert.NotContains(t, mustJSON(t, rows[0].Changes), "secret", u)
		assert.NotContains(t, mustJSON(t, rows[0].Changes), "evil", u)
	}
}

// R7. The columns that say who and why go through the same cleaner as the texts: an address is "[address]" and a link is cut or is "[link]".
func TestSettingChanges_TheColumnsThatSayWhyAreCleanedToo(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	mustExec(t, db, `INSERT INTO sender_domains (domain, daily_cap) VALUES ('a.example.test', 100)`)
	change := func(ctx context.Context, cap int) settingChangeRow {
		last := settingChangeLastID(t, db)
		require.NoError(t, InChangeTx(ctx, db, "wsA", "test", func(tx *sql.Tx) error {
			_, err := tx.Exec(`UPDATE sender_domains SET daily_cap = $1 WHERE domain = 'a.example.test'`, cap)
			return err
		}))
		rows := settingChangeRows(t, db, `id > $1`, last)
		require.Len(t, rows, 1)
		return rows[0]
	}
	base := domain.WithChangeActorName(domain.WithChangeActor(domain.WithChangeWho(context.Background(),
		domain.ChangeWho{Route: "/api/x https://r.example.test/x?k=MARKERROUTE", RequestID: "req-1"}), "user-1", "user"), "owner@example.test")

	row := change(domain.WithChangeReason(base, "because alice.person@example.com said so, see https://h.example.test:8080/path?token=MARKERREASON#frag and https://bad.example.test\\secret/x"), 101)
	assert.Equal(t, "because [address] said so, see https://h.example.test and [link]", row.Reason)
	assert.Equal(t, "/api/x https://r.example.test", row.Route)
	assert.Equal(t, "owner@example.test", row.WhoName, "the email of the person who made the change is what the record is for")

	// an engine's or a direct change's name goes through the cleaner as well
	row = change(AsEngine(domain.WithChangeReason(base, "x"), "alice.person@example.com"), 102)
	assert.Equal(t, "engine", row.WhoKind)
	assert.Equal(t, "[address]", row.Who)
	var whole string
	require.NoError(t, db.QueryRow(`SELECT string_agg(to_jsonb(c)::text, ' ') FROM setting_changes c`).Scan(&whole))
	for _, bad := range []string{"person@example", "MARKER"} {
		assert.NotContains(t, whole, bad)
	}

	// the reasons that are fields of a row: a switch off and a pause
	system := settingChangeSystemDB(t)
	workspaceWith(t, system, `{}`, `[{"id":"a","type":"email","name":"A","email_provider":{"rate_limit_per_minute":60}}]`)
	last := settingChangeLastID(t, system)
	asChangeUser(t, system, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE workspaces SET integrations = jsonb_set(jsonb_set(integrations, '{0,enabled}', 'false'), '{0,disabled_reason}', '"asked by alice.person@example.com, see https://h.example.test/x?token=MARKERDISABLE"'),
			settings = jsonb_build_object('sending_rules', jsonb_build_object('marketing_pause', jsonb_build_object('on', true, 'reason', 'by bob.person@example.com https://p.example.test\\y')))
			WHERE id = 'wsA'`)
	})
	rows := settingChangeRows(t, system, `id > $1`, last)
	require.Len(t, rows, 1)
	assert.JSONEq(t, `{"new":"asked by [address], see https://h.example.test"}`, mustJSON(t, rows[0].Changes["integrations[a].disabled_reason"]))
	assert.JSONEq(t, `{"new":"by [address] [link]"}`, mustJSON(t, rows[0].Changes["settings.sending_rules.marketing_pause.reason"]))
	require.NoError(t, system.QueryRow(`SELECT string_agg(to_jsonb(c)::text, ' ') FROM setting_changes c`).Scan(&whole))
	for _, bad := range []string{"person@example", "MARKER"} {
		assert.NotContains(t, whole, bad)
	}
}

// R8. A flow's message node keeps its title out of the row as well: the length only.
func TestSettingChanges_TheTitleOfAMessageIsItsLengthOnly(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	node := func(title, body string) string {
		return fmt.Sprintf(`[{"id":"n1","type":"novu_message","config":{"workflow_id":"welcome","title":%q,"body":%q}}]`, title, body)
	}
	mustExec(t, db, `INSERT INTO automations (id, workspace_id, name, status, tags, exit_on_reply, trigger_config, root_node_id, nodes)
		VALUES ('f1', 'wsA', 'Flow', 'draft', '{}', false, '{}', 'n1', $1::jsonb)`, node("Hello MARKEROLDTITLE", "body"))
	last := settingChangeLastID(t, db)
	asChangeUser(t, db, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE automations SET nodes = $1::jsonb WHERE id = 'f1'`, node("Hello MARKERTITLE, longer", "body, too MARKERBODY"))
	})
	rows := settingChangeRows(t, db, `id > $1`, last)
	require.Len(t, rows, 1)
	assert.JSONEq(t, `{"changed":true,"old_length":20,"new_length":25}`, mustJSON(t, rows[0].Changes["nodes[n1].config.title"]))
	assert.JSONEq(t, `{"changed":true,"old_length":4,"new_length":20}`, mustJSON(t, rows[0].Changes["nodes[n1].config.body"]))
	assert.NotContains(t, mustJSON(t, rows[0].Changes), "MARKER")
	assert.Equal(t, "welcome", func() string {
		var v string
		require.NoError(t, db.QueryRow(`SELECT nodes -> 0 -> 'config' ->> 'workflow_id' FROM automations WHERE id = 'f1'`).Scan(&v))
		return v
	}(), "the workflow id is not a text of a message, and is kept")
}

// R9. No stored value is over 4 KiB: the order of a long list, the summary of an entry made whole, and an entry of two long values.
func TestSettingChanges_NoStoredValueIsOver4KiB(t *testing.T) {
	system := settingChangeSystemDB(t)
	entries := func(n int, reversed bool) string {
		parts := make([]string, n)
		for i := 0; i < n; i++ {
			k := i
			if reversed {
				k = n - 1 - i
			}
			parts[i] = fmt.Sprintf(`{"id":"%s%03d","type":"email","name":"N"}`, strings.Repeat("i", 58), k)
		}
		return "[" + strings.Join(parts, ",") + "]"
	}
	workspaceWith(t, system, `{}`, entries(300, false))
	last := settingChangeLastID(t, system)
	asChangeUser(t, system, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE workspaces SET integrations = $1::jsonb WHERE id = 'wsA'`, entries(300, true))
	})
	rows := settingChangeRows(t, system, `id > $1`, last)
	require.Len(t, rows, 1)
	order := rows[0].Changes["integrations[]"]
	assert.Equal(t, true, order["changed"])
	assert.Greater(t, order["length"], float64(schema.SettingChangeMaxFieldBytes), "the reorder of 300 ids of 61 characters is told by its length")
	assert.NotContains(t, order, "old")

	// an entry made whole with a name of 5,000 characters, and a value of two long texts
	last = settingChangeLastID(t, system)
	asChangeUser(t, system, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE workspaces SET integrations = $1::jsonb, settings = jsonb_build_object('note', $2::text) WHERE id = 'wsA'`,
			`[{"id":"big","type":"email","name":"`+strings.Repeat("n", 5000)+`"}]`, strings.Repeat("a", 3000))
	})
	asChangeUser(t, system, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE workspaces SET settings = jsonb_build_object('note', $1::text) WHERE id = 'wsA'`, strings.Repeat("b", 3000))
	})
	rows = settingChangeRows(t, system, `id > $1`, last)
	require.Len(t, rows, 2)
	made := rows[0].Changes["integrations[big]"]
	assert.Equal(t, true, made["changed"])
	assert.Greater(t, made["length"], float64(schema.SettingChangeMaxFieldBytes))
	both := rows[1].Changes["settings.note"]
	assert.Equal(t, true, both["changed"], "two texts of 3,000 characters are not recorded")
	assert.EqualValues(t, 3000, both["old_length"], "a text that is not a known setting is its length")
	assert.EqualValues(t, 3000, both["new_length"])
	assert.NotContains(t, both, "new")

	var biggest int
	require.NoError(t, system.QueryRow(`SELECT coalesce(max(octet_length(v::text)), 0) FROM setting_changes, jsonb_each(changes) AS e(k, v)`).Scan(&biggest))
	assert.LessOrEqual(t, biggest, schema.SettingChangeMaxFieldBytes, "no entry is over its size")
}

// R16. Below the depth a scalar leaf is "changed" as well: the value of a field that deep is not told.
func TestSettingChanges_AScalarBelowTheDepthIsChanged(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	mustExec(t, db, `INSERT INTO broadcasts (id, workspace_id, name, status, tags, audience, schedule, test_settings, created_at, updated_at)
		VALUES ('b1', 'wsA', 'Broadcast', 'draft', '{}', '{}', '{}', '{}', now(), now())`)
	// the column is depth 0 and each key one more: a leaf in the object at depth n is at depth n+1
	nested := func(levels int, leaf string) string {
		return strings.Repeat(`{"status":`, levels) + `"` + leaf + `"` + strings.Repeat(`}`, levels)
	}
	for levels, wantChanged := range map[int]bool{schema.SettingChangeMaxDepth - 1: false, schema.SettingChangeMaxDepth: false, schema.SettingChangeMaxDepth + 1: true} {
		mustExec(t, db, `UPDATE broadcasts SET metadata = $1::jsonb WHERE id = 'b1'`, nested(levels, "first"))
		last := settingChangeLastID(t, db)
		asChangeUser(t, db, func(tx *sql.Tx) {
			mustExec(t, tx, `UPDATE broadcasts SET metadata = $1::jsonb WHERE id = 'b1'`, nested(levels, "second"))
		})
		rows := settingChangeRows(t, db, `id > $1`, last)
		require.Len(t, rows, 1, "levels %d", levels)
		require.Len(t, rows[0].Changes, 1)
		for _, entry := range rows[0].Changes {
			if wantChanged {
				assert.JSONEq(t, `{"changed":true}`, mustJSON(t, entry), "levels %d: the leaf is below the depth", levels)
			} else {
				assert.JSONEq(t, `{"old":"first","new":"second"}`, mustJSON(t, entry), "levels %d: the leaf is at the depth or above it", levels)
			}
		}
	}
}
