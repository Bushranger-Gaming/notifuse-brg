package database

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// The third reading of the record (docs/setting-changes.md): the stop rule reads a limit that is not set the way the queue does, a slowdown's end
// as Go does, and a pause by its own five fields; the text cleaner and the reasons are narrowed.

func onlyStops(t *testing.T, db *sql.DB, table, old, new string) bool {
	t.Helper()
	var ok sql.NullBool
	require.NoError(t, db.QueryRow(`SELECT setting_change_only_stops($1, $2::jsonb, $3::jsonb)`, table, old, new).Scan(&ok))
	return ok.Valid && ok.Bool
}

// F1. A limit that is not set is read by the queue as the default rate, so "lowered" is lower than that, and a limit added above it is a raise.
func TestSettingChanges_ALimitAddedIsALoweringOnlyBelowTheDefaultRate(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	rate := domain.DefaultEmailRatePerMinute
	integrations := func(provider string) string {
		return `{"integrations":[{"id":"a","email_provider":` + provider + `}]}`
	}
	limit := func(n int) string { return fmt.Sprintf(`{"rate_limit_per_minute":%d}`, n) }
	for _, notSet := range []string{`{}`, `{"rate_limit_per_minute":0}`, `{"rate_limit_per_minute":null}`} {
		assert.False(t, onlyStops(t, db, "workspaces", integrations(notSet), integrations(limit(rate*2))), "%s to %d is a raise: it was sending at %d", notSet, rate*2, rate)
		assert.False(t, onlyStops(t, db, "workspaces", integrations(notSet), integrations(limit(rate))), "%s to %d changes nothing in the sending", notSet, rate)
		assert.True(t, onlyStops(t, db, "workspaces", integrations(notSet), integrations(limit(rate/2))), "%s to %d is a lowering", notSet, rate/2)
		assert.True(t, onlyStops(t, db, "workspaces", integrations(notSet), integrations(limit(rate-1))), "%s to %d is a lowering", notSet, rate-1)
	}
	assert.True(t, onlyStops(t, db, "workspaces", integrations(limit(500)), integrations(limit(rate+1))), "a limit that was set is compared with what it was")
	assert.False(t, onlyStops(t, db, "workspaces", integrations(limit(10)), integrations(limit(rate))), "a limit that was set to 10 and is raised to the default is a raise")

	// through the trigger, for a person, a key and a change by hand
	system := settingChangeSystemDB(t)
	for _, who := range stopWhos {
		workspaceWith(t, system, `{}`, `[{"id":"a","type":"email","name":"A","email_provider":{"kind":"smtp"}}]`)
		set := func(n int) string {
			return fmt.Sprintf(`UPDATE workspaces SET integrations = jsonb_set(integrations, '{0,email_provider,rate_limit_per_minute}', '%d') WHERE id = 'wsA'`, n)
		}
		assert.False(t, goesThrough(t, system, who, set(rate*2)), "missing to %d, by %s", rate*2, who.name)
		assert.False(t, goesThrough(t, system, who, set(rate)), "missing to %d, by %s", rate, who.name)
		assert.True(t, goesThrough(t, system, who, set(rate/2)), "missing to %d, by %s", rate/2, who.name)
		mustExec(t, system, `DELETE FROM workspaces`)
		workspaceWith(t, system, `{}`, `[{"id":"a","type":"email","name":"A","email_provider":{"kind":"smtp","rate_limit_per_minute":0}}]`)
		assert.False(t, goesThrough(t, system, who, set(rate*2)), "0 to %d, by %s", rate*2, who.name)
		assert.True(t, goesThrough(t, system, who, set(rate/2)), "0 to %d, by %s", rate/2, who.name)
		mustExec(t, system, `DELETE FROM workspaces`)
	}
}

// F2. The end of a slowdown is one Go can read: RFC 3339, finite, in the future and not further than the limit.
func TestSettingChanges_ASlowdownEndsWhenGoCanReadIt(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	wrap := func(until string) string {
		return `{"integrations":[{"id":"a","email_provider":{"destination_slowdowns":[{"group":"gmail","factor":0.5,"until":"` + until + `"}]}}]}`
	}
	none := `{"integrations":[{"id":"a","email_provider":{}}]}`
	days := func(n int) string {
		return time.Now().UTC().Add(time.Duration(n) * 24 * time.Hour).Format(time.RFC3339)
	}

	assert.True(t, onlyStops(t, db, "workspaces", none, wrap(days(1))), "a normal end")
	assert.True(t, onlyStops(t, db, "workspaces", none, wrap(time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano))), "with fractions of a second")
	assert.True(t, onlyStops(t, db, "workspaces", none, wrap(time.Now().Add(time.Hour).In(time.FixedZone("x", 3600)).Format(time.RFC3339))), "with an offset")
	assert.True(t, onlyStops(t, db, "workspaces", none, wrap(days(schema.SettingChangeSlowdownMaxDays-1))), "just inside the limit")
	for name, until := range map[string]string{
		"infinity":                   "infinity",
		"minus infinity":             "-infinity",
		"past the limit":             days(schema.SettingChangeSlowdownMaxDays + 1),
		"a year 9999":                "9999-12-31T23:59:59Z",
		"a space, as PostgreSQL has": time.Now().UTC().Add(time.Hour).Format("2006-01-02 15:04:05+00"),
		"a date and no time":         time.Now().UTC().Add(48 * time.Hour).Format("2006-01-02"),
		"a word":                     "tomorrow",
		"an empty text":              "",
	} {
		assert.False(t, onlyStops(t, db, "workspaces", none, wrap(until)), name)
	}

	// through the trigger: what goes through loads back through the workspace's own load path, and what does not is refused
	system := settingChangeSystemDB(t)
	for _, who := range stopWhos {
		workspaceWith(t, system, `{}`, `[{"id":"a","type":"email","name":"A","email_provider":{"rate_limit_per_minute":60}}]`)
		set := func(until string) string {
			return `UPDATE workspaces SET integrations = jsonb_set(integrations, '{0,email_provider,destination_slowdowns}', '[{"group":"gmail","factor":0.5,"until":"` + until + `","reason":"x"}]') WHERE id = 'wsA'`
		}
		assert.False(t, goesThrough(t, system, who, set("infinity")), "infinity, by %s", who.name)
		assert.False(t, goesThrough(t, system, who, set(days(401))), "401 days, by %s", who.name)
		normal := time.Now().UTC().Add(5 * time.Hour).Truncate(time.Second)
		require.True(t, goesThrough(t, system, who, set(normal.Format(time.RFC3339))), "a normal end, by %s", who.name)

		var integrations domain.Integrations
		require.NoError(t, system.QueryRow(`SELECT integrations FROM workspaces WHERE id = 'wsA'`).Scan(&integrations), "the workspace loads back")
		require.Len(t, integrations, 1)
		require.Len(t, integrations[0].EmailProvider.DestinationSlowdowns, 1)
		assert.True(t, integrations[0].EmailProvider.DestinationSlowdowns[0].Until.Equal(normal), "Go reads the same time back")
		mustExec(t, system, `DELETE FROM workspaces`)
	}
}

// F3. The pause of all marketing takes its own five fields with it and nothing else: another key in it, or another rule, is a change.
func TestSettingChanges_APausePlusAnotherThingIsRefused(t *testing.T) {
	system := settingChangeSystemDB(t)
	pause := `{"on":true,"since":"2026-12-14T00:00:00Z","by":"someone","by_name":"Some One","reason":"too many bounces"}`
	for _, who := range stopWhos {
		workspaceWith(t, system, `{"sending_rules":{"bounce_alert":{"rate_pct":3}}}`, `[]`)
		for name, set := range map[string]string{
			"another key inside the pause":    `settings = jsonb_set(settings, '{sending_rules,marketing_pause}', '` + `{"on":true,"since":"2026-12-14T00:00:00Z","by":"someone","by_name":"x","reason":"y","note":"new"}` + `')`,
			"a sending rule changed with it":  `settings = jsonb_set(jsonb_set(settings, '{sending_rules,marketing_pause}', '` + pause + `'), '{sending_rules,bounce_alert,rate_pct}', '9')`,
			"a sending rule added with it":    `settings = jsonb_set(jsonb_set(settings, '{sending_rules,marketing_pause}', '` + pause + `'), '{sending_rules,decision_shadow}', '"on"')`,
			"another setting changed with it": `settings = jsonb_set(jsonb_set(settings, '{sending_rules,marketing_pause}', '` + pause + `'), '{timezone}', '"Europe/Paris"')`,
		} {
			assert.False(t, goesThrough(t, system, who, `UPDATE workspaces SET `+set+` WHERE id = 'wsA'`), "%s, by %s", name, who.name)
		}
		assert.True(t, goesThrough(t, system, who, `UPDATE workspaces SET settings = jsonb_set(settings, '{sending_rules,marketing_pause}', '`+pause+`') WHERE id = 'wsA'`), "the pause alone, by %s", who.name)
		mustExec(t, system, `DELETE FROM workspaces`)

		// a pause that was off, with a key of its own that stays, and goes on
		workspaceWith(t, system, `{"sending_rules":{"marketing_pause":{"on":false,"since":"2026-12-01T00:00:00Z","by":"a","by_name":"A","note":"kept"}}}`, `[]`)
		assert.True(t, goesThrough(t, system, who, `UPDATE workspaces SET settings = jsonb_set(settings, '{sending_rules,marketing_pause}', '{"on":true,"since":"2026-12-14T00:00:00Z","by":"b","by_name":"B","reason":"r","note":"kept"}') WHERE id = 'wsA'`),
			"a pause turned on with the same other key, by %s", who.name)
		mustExec(t, system, `DELETE FROM workspaces`)
		workspaceWith(t, system, `{"sending_rules":{"marketing_pause":{"on":false,"note":"before"}}}`, `[]`)
		assert.False(t, goesThrough(t, system, who, `UPDATE workspaces SET settings = jsonb_set(settings, '{sending_rules,marketing_pause}', '{"on":true,"note":"after"}') WHERE id = 'wsA'`),
			"a pause turned on while another key of it changes, by %s", who.name)
		mustExec(t, system, `DELETE FROM workspaces`)
	}
}

// F4. A key named "reason" is a reason only at the paths of the schema; anywhere else it is a free text, and nothing is a reason by the end of
// its name.
func TestSettingChanges_AReasonIsAReasonOnlyAtTheKnownPaths(t *testing.T) {
	workspace := settingChangeWorkspaceDB(t)
	system := settingChangeSystemDB(t)

	// anywhere else a key named reason is a free text: its length
	mustExec(t, workspace, `INSERT INTO automations (id, workspace_id, name, status, tags, exit_on_reply, trigger_config, root_node_id, nodes)
		VALUES ('f1', 'wsA', 'Flow', 'draft', '{}', false, '{}', 'n1', '[{"id":"n1","type":"webhook","config":{"reason":"old text"}}]')`)
	mustExec(t, workspace, `INSERT INTO broadcasts (id, workspace_id, name, status, tags, audience, schedule, test_settings, created_at, updated_at)
		VALUES ('b1', 'wsA', 'Broadcast', 'draft', '{}', '{}', '{}', '{}', now(), now())`)
	last := settingChangeLastID(t, workspace)
	asChangeUser(t, workspace, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE automations SET nodes = '[{"id":"n1","type":"webhook","config":{"reason":"see bob.person@example.com MARKERREASON"}}]' WHERE id = 'f1'`)
		mustExec(t, tx, `UPDATE broadcasts SET metadata = '{"reason":"for carol.person@example.com","last_reason":"MARKERLAST bob.person@example.com"}' WHERE id = 'b1'`)
	})
	for _, row := range settingChangeRows(t, workspace, `id > $1`, last) {
		for path, entry := range row.Changes {
			text := mustJSON(t, entry)
			assert.NotContains(t, text, "person@example", path)
			assert.NotContains(t, text, "MARKER", path)
			if path == "nodes[n1].config.reason" || path == "metadata.reason" {
				assert.Equal(t, true, entry["changed"], path)
				assert.Contains(t, entry, "new_length", "%s: a free text is its length", path)
			}
			if path == "metadata.last_reason" {
				assert.Equal(t, true, entry["changed"], "a key that only ends in reason is an ordinary text, and an ordinary text is only its length")
				assert.NotContains(t, entry, "new", path)
			}
		}
	}

	// at the known paths a reason is kept as a text, cleaned
	workspaceWith(t, system, `{}`, `[{"id":"a","type":"email","name":"A","email_provider":{"rate_limit_per_minute":60}}]`)
	mustExec(t, workspace, `INSERT INTO sender_domains (domain, daily_cap) VALUES ('a.example.test', 100)`)
	lastSystem, lastWorkspace := settingChangeLastID(t, system), settingChangeLastID(t, workspace)
	asChangeUser(t, system, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE workspaces SET integrations = jsonb_set(jsonb_set(integrations, '{0,enabled}', 'false'), '{0,disabled_reason}', '"asked by bob.person@example.com"'),
			settings = jsonb_build_object('sending_rules', jsonb_build_object('marketing_pause', jsonb_build_object('on', true, 'reason', 'by carol.person@example.com'))) WHERE id = 'wsA'`)
	})
	asChangeUser(t, workspace, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE sender_domains SET state = 'held_manual', state_reason = 'held by dave.person@example.com' WHERE domain = 'a.example.test'`)
	})
	rows := settingChangeRows(t, system, `id > $1`, lastSystem)
	require.Len(t, rows, 1)
	assert.JSONEq(t, `{"new":"asked by [address]"}`, mustJSON(t, rows[0].Changes["integrations[a].disabled_reason"]))
	assert.JSONEq(t, `{"new":"by [address]"}`, mustJSON(t, rows[0].Changes["settings.sending_rules.marketing_pause.reason"]))
	rows = settingChangeRows(t, workspace, `id > $1`, lastWorkspace)
	require.Len(t, rows, 1)
	assert.JSONEq(t, `{"new":"held by [address]"}`, mustJSON(t, rows[0].Changes["state_reason"]))
}

// F4. The cleaner catches a link with no scheme and an address with a quoted local part.
func TestSettingChanges_TheCleanerCatchesLinksWithNoSchemeAndQuotedAddresses(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	clean := func(text string) string {
		var out string
		require.NoError(t, db.QueryRow(`SELECT setting_changes_clean_text($1)`, text).Scan(&out))
		return out
	}
	for text, want := range map[string]string{
		`see //evil.example.test/x?t=SECRET now`:            `see [link] now`,
		`//evil.example.test/x?t=SECRET`:                    `[link]`,
		`go to (//evil.example.test/x) please`:              `go to ([link] please`, // the link ends at the space: a bracket after it goes with it
		`by "john doe"@example.test, thanks`:                `by [address], thanks`,
		`by "a@b"@example.test`:                             `by [address]`,
		`https://ok.example.test/p?t=SECRET and //x.test/y`: `https://ok.example.test and [link]`,
		`plain words and a/b and 12//34`:                    `plain words and a/b and 12//34`,
		`mail alice@example.test`:                           `mail [address]`,
	} {
		assert.Equal(t, want, clean(text), text)
	}
}

// F4. The sender exception keeps a value only when the whole value is one address.
func TestSettingChanges_ASendersAddressIsKeptOnlyWhenItIsTheWholeValue(t *testing.T) {
	system := settingChangeSystemDB(t)
	workspaceWith(t, system, `{}`, `[{"id":"news","type":"email","name":"News","email_provider":{"senders":[{"id":"s1","email":"one@example.test","reply_to":"a@example.test"}]}}]`)
	for value, kept := range map[string]bool{
		"two@example.test":                      true,
		"Some One <two@example.test>":           false,
		"two@example.test, three@example.test":  false,
		`"quoted local"@example.test`:           false,
		"write to two@example.test":             false,
		"two@example.test https://x.test/a?t=1": false,
	} {
		last := settingChangeLastID(t, system)
		asChangeUser(t, system, func(tx *sql.Tx) {
			mustExec(t, tx, `UPDATE workspaces SET integrations = jsonb_set(integrations, '{0,email_provider,senders,0,email}', to_jsonb($1::text)) WHERE id = 'wsA'`, value)
		})
		rows := settingChangeRows(t, system, `id > $1`, last)
		require.Len(t, rows, 1, value)
		entry := mustJSON(t, rows[0].Changes["integrations[news].email_provider.senders[s1].email"])
		if kept {
			assert.JSONEq(t, `{"old":"one@example.test","new":"`+value+`"}`, entry, value)
		} else {
			assert.JSONEq(t, `{"changed":true}`, entry, value)
			assert.NotContains(t, mustJSON(t, rows[0].Changes), "two@example")
		}
		mustExec(t, system, `UPDATE workspaces SET integrations = jsonb_set(integrations, '{0,email_provider,senders,0,email}', '"one@example.test"')`)
	}
}

// F4. The request id of an engine's, a migration's or a direct change goes through the cleaner; a person's and a key's is ours and does not.
func TestSettingChanges_TheRequestIdIsCleanedWhereItIsNotOurs(t *testing.T) {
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
	odd := "alice.person@example.com"
	engine := change(domain.WithChangeWho(context.Background(), domain.ChangeWho{ID: "bounce_stop", Kind: domain.ChangeKindEngine, RequestID: odd}), 101)
	assert.Equal(t, "[address]", engine.RequestID, "an engine's request id is cleaned")
	user := change(domain.WithChangeWho(context.Background(), domain.ChangeWho{ID: "user-1", Kind: domain.ChangeKindUser, RequestID: "req-0001"}), 102)
	assert.Equal(t, "req-0001", user.RequestID, "a person's is ours")
	key := change(domain.WithChangeWho(context.Background(), domain.ChangeWho{ID: "key-1", Kind: domain.ChangeKindKey, RequestID: "req-0002"}), 103)
	assert.Equal(t, "req-0002", key.RequestID)

	tx, err := db.Begin()
	require.NoError(t, err)
	require.NoError(t, execChangeWho(context.Background(), tx, "", domain.ChangeWho{ID: "v7", Kind: domain.ChangeKindMigration, RequestID: "https://x.example.test/p?t=SECRET"}))
	last := settingChangeLastID(t, db)
	mustExec(t, tx, `UPDATE sender_domains SET daily_cap = 104 WHERE domain = 'a.example.test'`)
	require.NoError(t, tx.Commit())
	rows := settingChangeRows(t, db, `id > $1`, last)
	require.Len(t, rows, 1)
	assert.Equal(t, "migration", rows[0].WhoKind)
	assert.Equal(t, "https://x.example.test", rows[0].RequestID, "a migration's is cleaned too")
}
