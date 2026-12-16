package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// The record of changes on a real PostgreSQL (docs/setting-changes.md): the trigger, its who, its limits and its failures, in the system
// database and in a workspace database. These tests need NOTIFUSE_TEST_PG_DSN, like the other tests of the database layer, and skip without it.

// settingChangeScratch makes an empty database of its own, and drops it at the end.
func settingChangeScratch(t *testing.T, prepare ...string) (*sql.DB, string) {
	t.Helper()
	dsn := os.Getenv("NOTIFUSE_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("NOTIFUSE_TEST_PG_DSN is not set; skipping the real-PostgreSQL check")
	}
	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })
	name := fmt.Sprintf("setting_changes_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE DATABASE " + name)
	require.NoError(t, err)
	// Times are written into the record in the database's own zone: the same one everywhere, so a test can name them.
	prepare = append([]string{"ALTER DATABASE {db} SET timezone TO 'UTC'"}, prepare...)
	for _, statement := range prepare {
		_, err = admin.Exec(strings.ReplaceAll(statement, "{db}", name))
		require.NoError(t, err)
	}
	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	parsed.Path = "/" + name
	db, err := sql.Open("postgres", parsed.String())
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)")
	})
	return db, name
}

func settingChangeWorkspaceDB(t *testing.T, prepare ...string) *sql.DB {
	t.Helper()
	db, _ := settingChangeScratch(t, prepare...)
	require.NoError(t, InitializeWorkspaceDatabase(db))
	return db
}

func settingChangeSystemDB(t *testing.T, prepare ...string) *sql.DB {
	t.Helper()
	db, _ := settingChangeScratch(t, prepare...)
	require.NoError(t, InitializeDatabase(db, nil))
	return db
}

// asChangeUser runs fn in a transaction that says it is made by a user, the way a route does, and commits it.
func asChangeUser(t *testing.T, db *sql.DB, fn func(tx *sql.Tx)) {
	t.Helper()
	ctx := domain.WithChangeActor(domain.WithChangeWho(context.Background(), domain.ChangeWho{Route: "/api/test.change", RequestID: "req-test"}), "user-1", string(domain.UserTypeUser))
	ctx = domain.WithChangeActorName(ctx, "owner@example.test")
	require.NoError(t, InChangeTx(ctx, db, "wsA", "test", func(tx *sql.Tx) error {
		fn(tx)
		return nil
	}))
}

func mustExec(t *testing.T, e interface {
	Exec(query string, args ...any) (sql.Result, error)
}, query string, args ...any) {
	t.Helper()
	_, err := e.Exec(query, args...)
	require.NoError(t, err, query)
}

type settingChangeRow struct {
	ID          int64
	What        string
	Which       string
	Operation   string
	Changes     map[string]map[string]any
	FieldsTotal int
	Who         string
	WhoName     string
	WhoKind     string
	Route       string
	RequestID   string
	Reason      string
}

func settingChangeRows(t *testing.T, db *sql.DB, where string, args ...any) []settingChangeRow {
	t.Helper()
	query := `SELECT id, what, which, operation, changes, fields_total, who, who_name, who_kind, route, request_id, reason FROM setting_changes`
	if where != "" {
		query += " WHERE " + where
	}
	rows, err := db.Query(query+" ORDER BY id", args...)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []settingChangeRow
	for rows.Next() {
		var r settingChangeRow
		var changes []byte
		require.NoError(t, rows.Scan(&r.ID, &r.What, &r.Which, &r.Operation, &changes, &r.FieldsTotal, &r.Who, &r.WhoName, &r.WhoKind, &r.Route, &r.RequestID, &r.Reason))
		require.NoError(t, json.Unmarshal(changes, &r.Changes))
		out = append(out, r)
	}
	require.NoError(t, rows.Err())
	return out
}

func settingChangeCount(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM setting_changes`).Scan(&n))
	return n
}

// A change case: one column of a watched table, the statement that changes it, and the paths and values the row must hold.
type settingChangeCase struct {
	table  string
	column string
	set    string
	// want maps a path to the entry it must have; a path ending in * is a prefix, for a column whose document changes in many places.
	want      map[string]string
	operation string
}

type pgExec interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func settingChangeBase(t *testing.T, db pgExec, table string) string {
	t.Helper()
	switch table {
	case "workspaces":
		mustExec(t, db, `INSERT INTO workspaces (id, name, settings, integrations, created_at, updated_at) VALUES ('wsA', 'Alpha',
			'{"timezone":"UTC","sending_rules":{"night_pause":{"from":"01:00","to":"02:00"}}}',
			'[{"id":"news","type":"email","name":"News","email_provider":{"kind":"smtp","rate_limit_per_minute":60}}]', now(), now())`)
		return "id = 'wsA'"
	case "sender_domains":
		mustExec(t, db, `INSERT INTO sender_domains (domain, daily_cap) VALUES ('mail.example.test', 500)`)
		return "domain = 'mail.example.test'"
	case "night_pauses":
		mustExec(t, db, `INSERT INTO night_pauses (kind, ref, mode, from_time, to_time) VALUES ('sender', 'mail.example.test', 'hours', '01:00', '05:00')`)
		return "kind = 'sender' AND ref = 'mail.example.test'"
	case "automations":
		mustExec(t, db, `INSERT INTO automations (id, workspace_id, name, status, tags, exit_on_reply, trigger_config, root_node_id, nodes)
			VALUES ('f1', 'wsA', 'Flow', 'draft', '{}', false, '{"event":"x"}', 'n1',
			'[{"id":"n1","type":"email","config":{"template_id":"t1"},"position":{"x":1,"y":1}}]')`)
		return "id = 'f1'"
	case "broadcasts":
		mustExec(t, db, `INSERT INTO broadcasts (id, workspace_id, name, status, tags, audience, schedule, test_settings, created_at, updated_at)
			VALUES ('b1', 'wsA', 'Broadcast', 'draft', '{}', '{"list":"l1"}', '{"is_scheduled":false}', '{"enabled":false}', now(), now())`)
		return "id = 'b1'"
	}
	t.Fatalf("no base row for %s", table)
	return ""
}

func settingChangeCases() []settingChangeCase {
	return []settingChangeCase{
		{"workspaces", "name", `name = 'Alpha 2'`, map[string]string{"name": `{"old":"Alpha","new":"Alpha 2"}`}, "changed"},
		{"workspaces", "settings", `settings = jsonb_set(settings, '{sending_rules,night_pause,from}', '"03:00"')`,
			map[string]string{"settings.sending_rules.night_pause.from": `{"old":"01:00","new":"03:00"}`}, "changed"},
		{"workspaces", "integrations", `integrations = jsonb_set(integrations, '{0,email_provider,rate_limit_per_minute}', '90')`,
			map[string]string{"integrations[news].email_provider.rate_limit_per_minute": `{"old":60,"new":90}`}, "changed"},

		{"sender_domains", "daily_cap", `daily_cap = 600`, map[string]string{"daily_cap": `{"old":500,"new":600}`}, "changed"},
		{"sender_domains", "warmup_enabled", `warmup_enabled = true`, map[string]string{"warmup_enabled": `{"old":false,"new":true}`}, "changed"},
		{"sender_domains", "warmup_start_cap", `warmup_start_cap = 700`, map[string]string{"warmup_start_cap": `{"old":500,"new":700}`}, "changed"},
		{"sender_domains", "warmup_steps", `warmup_steps = '[{"until_day":5,"growth_pct":30}]'`, map[string]string{"warmup_steps*": ``}, "changed"},
		{"sender_domains", "warmup_bad_day_cut_pct", `warmup_bad_day_cut_pct = 30`, map[string]string{"warmup_bad_day_cut_pct": `{"old":25,"new":30}`}, "changed"},
		{"sender_domains", "warmup_min_use_pct", `warmup_min_use_pct = 60`, map[string]string{"warmup_min_use_pct": `{"old":50,"new":60}`}, "changed"},
		{"sender_domains", "warmup_cap", `warmup_cap = 123.5`, map[string]string{"warmup_cap": `{"new":123.5}`}, "changed"},
		{"sender_domains", "warmup_day", `warmup_day = 3`, map[string]string{"warmup_day": `{"new":3}`}, "changed"},
		{"sender_domains", "warmup_status", `warmup_status = 'cut'`, map[string]string{"warmup_status": `{"new":"cut"}`}, "changed"},
		{"sender_domains", "warmup_gates_enabled", `warmup_gates_enabled = true`, map[string]string{"warmup_gates_enabled": `{"new":true}`}, "changed"},
		{"sender_domains", "warmup_hold", `warmup_hold = true`, map[string]string{"warmup_hold": `{"new":true}`}, "changed"},
		{"sender_domains", "warmup_start_date", `warmup_start_date = '2026-12-01T00:00:00Z'`, map[string]string{"warmup_start_date": `{"new":"2026-12-01T00:00:00+00:00"}`}, "changed"},
		{"sender_domains", "state", `state = 'held_manual'`, map[string]string{"state": `{"old":"active","new":"held_manual"}`}, "changed"},
		{"sender_domains", "state_reason", `state_reason = 'a person held it'`, map[string]string{"state_reason": `{"new":"a person held it"}`}, "changed"},
		{"sender_domains", "state_by", `state_by = 'someone'`, map[string]string{"state_by": `{"old":"","new":"someone"}`}, "changed"},
		{"sender_domains", "blocklist_status", `blocklist_status = 'listed'`, map[string]string{"blocklist_status": `{"new":"listed"}`}, "changed"},
		{"sender_domains", "blocklist_since", `blocklist_since = '2026-12-01T00:00:00Z'`, map[string]string{"blocklist_since": `{"new":"2026-12-01T00:00:00+00:00"}`}, "changed"},
		{"sender_domains", "provider_shares", `provider_shares = '{"gmail":50}'`, map[string]string{"provider_shares.gmail": `{"new":50}`}, "changed"},
		{"sender_domains", "unchecked_share_pct", `unchecked_share_pct = 7`, map[string]string{"unchecked_share_pct": `{"new":7}`}, "changed"},
		{"sender_domains", "feedback_source", `feedback_source = 'delivery_events'`, map[string]string{"feedback_source": `{"new":"delivery_events"}`}, "changed"},
		{"sender_domains", "bounce_stop_enabled", `bounce_stop_enabled = true`, map[string]string{"bounce_stop_enabled": `{"new":true}`}, "changed"},
		{"sender_domains", "bounce_stop_threshold_pct", `bounce_stop_threshold_pct = 6`, map[string]string{"bounce_stop_threshold_pct": `{"old":5,"new":6}`}, "changed"},
		{"sender_domains", "bounce_stop_reason", `bounce_stop_reason = 'too many'`, map[string]string{"bounce_stop_reason": `{"changed":true,"new_length":8}`}, "changed"},
		{"sender_domains", "bounce_stop_changed_by", `bounce_stop_changed_by = 'p'`, map[string]string{"bounce_stop_changed_by": `{"new":"p"}`}, "changed"},
		{"sender_domains", "bounce_stop_at", `bounce_stop_at = '2026-12-01T00:00:00Z'`, map[string]string{"bounce_stop_at": `{"new":"2026-12-01T00:00:00+00:00"}`}, "changed"},

		{"night_pauses", "mode", `mode = 'never', from_time = NULL, to_time = NULL`,
			map[string]string{"mode": `{"old":"hours","new":"never"}`, "from_time": `{"old":"01:00"}`, "to_time": `{"old":"05:00"}`}, "changed"},
		{"night_pauses", "from_time", `from_time = '02:00'`, map[string]string{"from_time": `{"old":"01:00","new":"02:00"}`}, "changed"},
		{"night_pauses", "to_time", `to_time = '06:00'`, map[string]string{"to_time": `{"old":"05:00","new":"06:00"}`}, "changed"},

		{"automations", "name", `name = 'Flow 2'`, map[string]string{"name": `{"changed":true,"old_length":4,"new_length":6}`}, "changed"},
		{"automations", "status", `status = 'live'`, map[string]string{"status": `{"old":"draft","new":"live"}`}, "changed"},
		{"automations", "list_id", `list_id = 'l1'`, map[string]string{"list_id": `{"new":"l1"}`}, "changed"},
		{"automations", "category", `category = 'welcome'`, map[string]string{"category": `{"new":"welcome"}`}, "changed"},
		{"automations", "tags", `tags = ARRAY['a']`, map[string]string{"tags": `{"old":[],"new":["a"]}`}, "changed"},
		{"automations", "exit_on_reply", `exit_on_reply = true`, map[string]string{"exit_on_reply": `{"old":false,"new":true}`}, "changed"},
		{"automations", "trigger_config", `trigger_config = jsonb_set(trigger_config, '{event}', '"y"')`,
			map[string]string{"trigger_config.event": `{"changed":true,"old_length":1,"new_length":1}`}, "changed"},
		{"automations", "root_node_id", `root_node_id = 'n2'`, map[string]string{"root_node_id": `{"old":"n1","new":"n2"}`}, "changed"},
		{"automations", "nodes", `nodes = jsonb_set(nodes, '{0,config,template_id}', '"t2"')`,
			map[string]string{"nodes[n1].config.template_id": `{"old":"t1","new":"t2"}`}, "changed"},
		{"automations", "deleted_at", `deleted_at = '2026-12-01T00:00:00Z'`, map[string]string{"deleted_at": `{"new":"2026-12-01T00:00:00+00:00"}`}, "deleted"},

		{"broadcasts", "name", `name = 'Broadcast 2'`, map[string]string{"name": `{"changed":true,"old_length":9,"new_length":11}`}, "changed"},
		{"broadcasts", "status", `status = 'scheduled'`, map[string]string{"status": `{"old":"draft","new":"scheduled"}`}, "changed"},
		{"broadcasts", "category", `category = 'news'`, map[string]string{"category": `{"new":"news"}`}, "changed"},
		{"broadcasts", "tags", `tags = ARRAY['a','b']`, map[string]string{"tags": `{"old":[],"new":["a","b"]}`}, "changed"},
		{"broadcasts", "audience", `audience = jsonb_set(audience, '{list}', '"l2"')`, map[string]string{"audience.list": `{"old":"l1","new":"l2"}`}, "changed"},
		{"broadcasts", "schedule", `schedule = jsonb_set(schedule, '{is_scheduled}', 'true')`, map[string]string{"schedule.is_scheduled": `{"old":false,"new":true}`}, "changed"},
		{"broadcasts", "test_settings", `test_settings = jsonb_set(test_settings, '{enabled}', 'true')`, map[string]string{"test_settings.enabled": `{"old":false,"new":true}`}, "changed"},
		{"broadcasts", "utm_parameters", `utm_parameters = '{"source":"x"}'`, map[string]string{"utm_parameters.source": `{"new":"x"}`}, "changed"},
		{"broadcasts", "metadata", `metadata = '{"k":1}'`, map[string]string{"metadata.k": `{"new":1}`}, "changed"},
		{"broadcasts", "winning_template", `winning_template = 'tpl'`, map[string]string{"winning_template": `{"new":"tpl"}`}, "changed"},
		{"broadcasts", "pause_reason", `pause_reason = 'circuit breaker'`, map[string]string{"pause_reason": `{"changed":true,"new_length":15}`}, "changed"},
		{"broadcasts", "data_feed", `data_feed = '{"enabled":true}'`, map[string]string{"data_feed.enabled": `{"new":true}`}, "changed"},
		{"broadcasts", "tracking_mode", `tracking_mode = 'no_tracking'`, map[string]string{"tracking_mode": `{"new":"no_tracking"}`}, "changed"},
	}
}

func settingChangeDBFor(table string, system, workspace *sql.DB) *sql.DB {
	if table == "workspaces" {
		return system
	}
	return workspace
}

// Every recorded column, once: a change of that column alone makes exactly one row, with the path, the old value and the new one, who made
// it and through which route; a column of a watched table that has no case here fails the test, so a new column cannot slip in unproved.
func TestSettingChanges_EveryRecordedColumnOnce(t *testing.T) {
	system := settingChangeSystemDB(t)
	workspace := settingChangeWorkspaceDB(t)

	cases := settingChangeCases()
	for _, spec := range allSettingChangeTables() {
		for _, column := range spec.Recorded {
			found := false
			for _, c := range cases {
				found = found || (c.table == spec.Name && c.column == column)
			}
			assert.True(t, found, "%s.%s is recorded and has no case in settingChangeCases", spec.Name, column)
		}
	}

	for _, c := range cases {
		c := c
		t.Run(c.table+"."+c.column, func(t *testing.T) {
			db := settingChangeDBFor(c.table, system, workspace)
			where := settingChangeBase(t, db, c.table)
			defer func() { mustExec(t, db, `DELETE FROM `+c.table+` WHERE `+where) }()
			var last int64
			require.NoError(t, db.QueryRow(`SELECT coalesce(max(id), 0) FROM setting_changes`).Scan(&last))

			asChangeUser(t, db, func(tx *sql.Tx) {
				mustExec(t, tx, `UPDATE `+c.table+` SET `+c.set+` WHERE `+where)
			})

			rows := settingChangeRows(t, db, `id > $1`, last)
			require.Len(t, rows, 1, "one change, one row")
			row := rows[0]
			assert.Equal(t, c.table, row.What)
			assert.Equal(t, c.operation, row.Operation)
			assert.Equal(t, "user", row.WhoKind)
			assert.Equal(t, "user-1", row.Who)
			assert.Equal(t, "owner@example.test", row.WhoName)
			assert.Equal(t, "/api/test.change", row.Route)
			assert.Equal(t, "req-test", row.RequestID)
			assert.Equal(t, len(row.Changes), row.FieldsTotal)
			for path, want := range c.want {
				if strings.HasSuffix(path, "*") {
					found := false
					for got := range row.Changes {
						found = found || strings.HasPrefix(got, strings.TrimSuffix(path, "*"))
					}
					assert.True(t, found, "a path that starts with %s in %v", path, row.Changes)
					continue
				}
				got, ok := row.Changes[path]
				if !assert.True(t, ok, "path %s in %v", path, row.Changes) {
					continue
				}
				gotJSON, _ := json.Marshal(got)
				assert.JSONEq(t, want, string(gotJSON), path)
			}
		})
	}
}

func allSettingChangeTables() []schema.SettingChangeTable {
	return append(append([]schema.SettingChangeTable{}, schema.SettingChangeSystemTables...), schema.SettingChangeWorkspaceTables...)
}

// A made row and a deleted row are recorded too, for every table, with the fields the row held.
func TestSettingChanges_MadeAndDeleted(t *testing.T) {
	system := settingChangeSystemDB(t)
	workspace := settingChangeWorkspaceDB(t)
	for _, spec := range allSettingChangeTables() {
		spec := spec
		t.Run(spec.Name, func(t *testing.T) {
			db := settingChangeDBFor(spec.Name, system, workspace)
			var last int64
			require.NoError(t, db.QueryRow(`SELECT coalesce(max(id), 0) FROM setting_changes`).Scan(&last))
			var where string
			asChangeUser(t, db, func(tx *sql.Tx) {
				where = settingChangeBase(t, tx, spec.Name)
			})
			asChangeUser(t, db, func(tx *sql.Tx) {
				mustExec(t, tx, `DELETE FROM `+spec.Name+` WHERE `+where)
			})
			rows := settingChangeRows(t, db, `id > $1`, last)
			require.Len(t, rows, 2)
			assert.Equal(t, "made", rows[0].Operation)
			assert.Equal(t, "deleted", rows[1].Operation)
			assert.Equal(t, rows[0].Which, rows[1].Which)
			assert.NotEmpty(t, rows[0].Which)
			assert.Equal(t, "user", rows[0].WhoKind)
			assert.NotEmpty(t, rows[0].Changes, "a made row says what the row held")
			assert.NotEmpty(t, rows[1].Changes, "a deleted row says what the row held")
		})
	}
}

// A save that changes nothing writes nothing, however many recorded columns it names.
func TestSettingChanges_ASaveThatChangesNothingWritesNothing(t *testing.T) {
	system := settingChangeSystemDB(t)
	workspace := settingChangeWorkspaceDB(t)
	for _, spec := range allSettingChangeTables() {
		db := settingChangeDBFor(spec.Name, system, workspace)
		where := settingChangeBase(t, db, spec.Name)
		var last int64
		require.NoError(t, db.QueryRow(`SELECT coalesce(max(id), 0) FROM setting_changes`).Scan(&last))

		sets := make([]string, 0, len(spec.Recorded)+1)
		for _, column := range spec.Recorded {
			sets = append(sets, column+" = "+column)
		}
		sets = append(sets, "updated_at = now()")
		asChangeUser(t, db, func(tx *sql.Tx) {
			mustExec(t, tx, `UPDATE `+spec.Name+` SET `+strings.Join(sets, ", ")+` WHERE `+where)
		})
		assert.Empty(t, settingChangeRows(t, db, `id > $1`, last), "%s: nothing changed, nothing written", spec.Name)
	}
}

func settingChangeLastID(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	var last int64
	require.NoError(t, db.QueryRow(`SELECT coalesce(max(id), 0) FROM setting_changes`).Scan(&last))
	return last
}

// Changes made at the same time, on connections of one pool, each carry the user and the route of their own request.
func TestSettingChanges_ChangesAtTheSameTimeEachSayWhoMadeThem(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	const n = 12
	for i := 0; i < n; i++ {
		mustExec(t, db, `INSERT INTO sender_domains (domain, daily_cap) VALUES ($1, 100)`, fmt.Sprintf("d%d.example.test", i))
	}
	last := settingChangeLastID(t, db)

	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx := domain.WithChangeActor(domain.WithChangeWho(context.Background(), domain.ChangeWho{Route: fmt.Sprintf("/api/route-%d", i), RequestID: fmt.Sprintf("req-%d", i)}),
				fmt.Sprintf("user-%d", i), string(domain.UserTypeUser))
			errs <- InChangeTx(ctx, db, "wsA", "test", func(tx *sql.Tx) error {
				// Held open together, so the transactions overlap.
				if _, err := tx.Exec(`SELECT pg_sleep(0.05)`); err != nil {
					return err
				}
				_, err := tx.Exec(`UPDATE sender_domains SET daily_cap = $1 WHERE domain = $2`, 1000+i, fmt.Sprintf("d%d.example.test", i))
				return err
			})
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	rows := settingChangeRows(t, db, `id > $1`, last)
	require.Len(t, rows, n)
	for _, row := range rows {
		var i int
		_, err := fmt.Sscanf(row.Which, "d%d.example.test", &i)
		require.NoError(t, err)
		assert.Equal(t, fmt.Sprintf("user-%d", i), row.Who, row.Which)
		assert.Equal(t, fmt.Sprintf("/api/route-%d", i), row.Route, row.Which)
		assert.Equal(t, fmt.Sprintf("req-%d", i), row.RequestID, row.Which)
		assert.JSONEq(t, fmt.Sprintf(`{"old":100,"new":%d}`, 1000+i), mustJSON(t, row.Changes["daily_cap"]))
	}

	// Two changes of one row in one transaction are two rows, in the order they were made.
	last = settingChangeLastID(t, db)
	asChangeUser(t, db, func(tx *sql.Tx) {
		mustExec(t, tx, `UPDATE sender_domains SET daily_cap = 1 WHERE domain = 'd0.example.test'`)
		mustExec(t, tx, `UPDATE sender_domains SET daily_cap = 2 WHERE domain = 'd0.example.test'`)
	})
	rows = settingChangeRows(t, db, `id > $1`, last)
	require.Len(t, rows, 2)
	assert.JSONEq(t, `{"old":1000,"new":1}`, mustJSON(t, rows[0].Changes["daily_cap"]))
	assert.JSONEq(t, `{"old":1,"new":2}`, mustJSON(t, rows[1].Changes["daily_cap"]))
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return string(raw)
}

// A save that fails leaves no row, whether it is rolled back or refused.
func TestSettingChanges_ASaveThatFailsLeavesNoRow(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	mustExec(t, db, `INSERT INTO sender_domains (domain, daily_cap) VALUES ('a.example.test', 100)`)
	last := settingChangeLastID(t, db)

	tx, err := db.Begin()
	require.NoError(t, err)
	require.NoError(t, SetChangeWho(domain.WithChangeActor(context.Background(), "user-1", "user"), tx, "wsA", "test"))
	mustExec(t, tx, `UPDATE sender_domains SET daily_cap = 200 WHERE domain = 'a.example.test'`)
	require.NoError(t, tx.Rollback())

	ctx := domain.WithChangeActor(context.Background(), "user-1", "user")
	err = InChangeTx(ctx, db, "wsA", "test", func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE sender_domains SET daily_cap = 300 WHERE domain = 'a.example.test'`); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE sender_domains SET state = 'not a state' WHERE domain = 'a.example.test'`)
		return err
	})
	require.Error(t, err)

	assert.Empty(t, settingChangeRows(t, db, `id > $1`, last))
	var cap int
	require.NoError(t, db.QueryRow(`SELECT daily_cap FROM sender_domains WHERE domain = 'a.example.test'`).Scan(&cap))
	assert.Equal(t, 100, cap)
}

// A change made by hand, in psql or by a version that names nobody, is recorded as "direct", with the name of the database user.
func TestSettingChanges_AChangeByHandIsRecordedAsDirect(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	mustExec(t, db, `INSERT INTO sender_domains (domain, daily_cap) VALUES ('a.example.test', 100)`)
	last := settingChangeLastID(t, db)
	var user string
	require.NoError(t, db.QueryRow(`SELECT session_user`).Scan(&user))

	mustExec(t, db, `UPDATE sender_domains SET daily_cap = 150 WHERE domain = 'a.example.test'`)

	rows := settingChangeRows(t, db, `id > $1`, last)
	require.Len(t, rows, 1)
	assert.Equal(t, "direct", rows[0].WhoKind)
	assert.Equal(t, user, rows[0].Who)
	assert.Equal(t, user, rows[0].WhoName)
	assert.Empty(t, rows[0].Route)
	assert.Empty(t, rows[0].RequestID)
}

// What a transaction said about who writes is gone when it ends: a save by a key, and then a change by hand on the same connection of the
// pool, says "direct".
func TestSettingChanges_WhoNeverOutlivesItsTransaction(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	db.SetMaxOpenConns(1)
	mustExec(t, db, `INSERT INTO sender_domains (domain, daily_cap) VALUES ('a.example.test', 100)`)
	last := settingChangeLastID(t, db)

	ctx := domain.WithChangeActor(domain.WithChangeWho(context.Background(), domain.ChangeWho{Route: "/api/by-key", RequestID: "req-key", Reason: "a reason"}), "key-1", string(domain.UserTypeAPIKey))
	require.NoError(t, InChangeTx(ctx, db, "wsA", "test", func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE sender_domains SET daily_cap = 200 WHERE domain = 'a.example.test'`)
		return err
	}))
	mustExec(t, db, `UPDATE sender_domains SET daily_cap = 300 WHERE domain = 'a.example.test'`)

	rows := settingChangeRows(t, db, `id > $1`, last)
	require.Len(t, rows, 2)
	assert.Equal(t, "key", rows[0].WhoKind)
	assert.Equal(t, "key-1", rows[0].Who)
	assert.Equal(t, "a reason", rows[0].Reason)
	assert.Equal(t, "direct", rows[1].WhoKind, "the next change on the same connection names nobody")
	assert.Empty(t, rows[1].Route)
	assert.Empty(t, rows[1].RequestID)
	assert.Empty(t, rows[1].Reason)
}

// The engine and a migration name themselves, and the part or the version is the name.
func TestSettingChanges_TheEngineAndAMigrationNameThemselves(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	mustExec(t, db, `INSERT INTO sender_domains (domain, daily_cap) VALUES ('a.example.test', 100)`)
	last := settingChangeLastID(t, db)

	require.NoError(t, InChangeTx(context.Background(), db, "wsA", domain.ChangePartWarmupJudging, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE sender_domains SET warmup_day = 2, warmup_cap = 640 WHERE domain = 'a.example.test'`)
		return err
	}))
	tx, err := db.Begin()
	require.NoError(t, err)
	require.NoError(t, SetMigrationWho(context.Background(), tx, 7.0))
	mustExec(t, tx, `UPDATE sender_domains SET daily_cap = 120 WHERE domain = 'a.example.test'`)
	require.NoError(t, tx.Commit())

	rows := settingChangeRows(t, db, `id > $1`, last)
	require.Len(t, rows, 2)
	assert.Equal(t, "engine", rows[0].WhoKind)
	assert.Equal(t, domain.ChangePartWarmupJudging, rows[0].Who)
	assert.Empty(t, rows[0].WhoName)
	assert.JSONEq(t, `{"new":640}`, mustJSON(t, rows[0].Changes["warmup_cap"]))
	assert.Equal(t, "migration", rows[1].WhoKind)
	assert.Equal(t, "v7", rows[1].Who)
}

// A route or a reason with bytes the database refuses must not be the reason a save fails.
func TestSettingChanges_AWhoWithOddBytesStillSaves(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	mustExec(t, db, `INSERT INTO sender_domains (domain, daily_cap) VALUES ('a.example.test', 100)`)
	last := settingChangeLastID(t, db)
	odd := "/api/x\x00\xff\xfe" + strings.Repeat("é", 400)
	ctx := domain.WithChangeActor(domain.WithChangeWho(context.Background(), domain.ChangeWho{Route: odd, RequestID: odd, Reason: odd}), "user-1", "user")
	require.NoError(t, InChangeTx(ctx, db, "wsA", "test", func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE sender_domains SET daily_cap = 200 WHERE domain = 'a.example.test'`)
		return err
	}))
	rows := settingChangeRows(t, db, `id > $1`, last)
	require.Len(t, rows, 1)
	assert.Equal(t, "user", rows[0].WhoKind)
	assert.LessOrEqual(t, len([]rune(rows[0].Route)), 200)
	assert.LessOrEqual(t, len([]rune(rows[0].Reason)), 500)
}

func breakTheRecord(t *testing.T, db *sql.DB, failuresToo bool) {
	t.Helper()
	mustExec(t, db, `ALTER TABLE setting_changes RENAME TO setting_changes_away`)
	if failuresToo {
		mustExec(t, db, `ALTER TABLE setting_change_failures RENAME TO setting_change_failures_away`)
	}
}

func mendTheRecord(t *testing.T, db *sql.DB) {
	t.Helper()
	mustExec(t, db, `ALTER TABLE IF EXISTS setting_changes_away RENAME TO setting_changes`)
	mustExec(t, db, `ALTER TABLE IF EXISTS setting_change_failures_away RENAME TO setting_change_failures`)
}

// A record that cannot be written stops the save of a person, a key and a direct change with a clear error, and lets the engine's own
// safety actions and a migration go through with the failure counted: with the record's table gone, and with its counter gone as well.
func TestSettingChanges_ABrokenRecordStopsAPersonAndNotTheEngine(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	mustExec(t, db, `INSERT INTO sender_domains (domain, daily_cap) VALUES ('a.example.test', 100)`)
	capOf := func() int {
		var cap int
		require.NoError(t, db.QueryRow(`SELECT daily_cap FROM sender_domains WHERE domain = 'a.example.test'`).Scan(&cap))
		return cap
	}
	asKind := func(kind domain.ChangeKind, part string, value int) error {
		ctx := domain.WithChangeWho(context.Background(), domain.ChangeWho{ID: "who-1", Kind: kind, Route: "/api/x"})
		return InChangeTx(ctx, db, "wsA", part, func(tx *sql.Tx) error {
			_, err := tx.Exec(`UPDATE sender_domains SET daily_cap = $1 WHERE domain = 'a.example.test'`, value)
			return err
		})
	}

	for _, both := range []bool{false, true} {
		breakTheRecord(t, db, both)

		// an owner's save, and a key's
		for _, kind := range []domain.ChangeKind{domain.ChangeKindUser, domain.ChangeKindKey} {
			err := asKind(kind, "", 555)
			var pgErr *pq.Error
			require.True(t, errors.As(err, &pgErr), "%s: %v", kind, err)
			assert.Equal(t, pq.ErrorCode(schema.SettingChangeFailureState), pgErr.Code)
			assert.Contains(t, pgErr.Message, "The change was not saved")
			assert.Equal(t, 100, capOf(), "nothing changed")
		}
		// a change by hand
		_, err := db.Exec(`UPDATE sender_domains SET daily_cap = 555 WHERE domain = 'a.example.test'`)
		require.Error(t, err)
		assert.Equal(t, 100, capOf())

		// the 5% stop, the judging of a day, a migration
		require.NoError(t, asKind(domain.ChangeKindEngine, domain.ChangePartBounceStop, 0))
		assert.Equal(t, 0, capOf(), "the engine's stop goes through")
		tx, err := db.Begin()
		require.NoError(t, err)
		require.NoError(t, SetMigrationWho(context.Background(), tx, 8.0))
		mustExec(t, tx, `UPDATE sender_domains SET daily_cap = 100 WHERE domain = 'a.example.test'`)
		require.NoError(t, tx.Commit())
		assert.Equal(t, 100, capOf(), "a migration goes through")

		mendTheRecord(t, db)
	}

	// With its counter there, the failure of the engine is counted, and the refused save of a person is not.
	failuresOf := func() int {
		var failures int
		err := db.QueryRow(`SELECT failures FROM setting_change_failures WHERE table_name = 'sender_domains'`).Scan(&failures)
		if errors.Is(err, sql.ErrNoRows) {
			return 0
		}
		require.NoError(t, err)
		return failures
	}
	before := failuresOf()
	breakTheRecord(t, db, false)
	require.NoError(t, asKind(domain.ChangeKindEngine, domain.ChangePartBounceStop, 0))
	require.Error(t, asKind(domain.ChangeKindUser, "", 555))
	var state string
	require.NoError(t, db.QueryRow(`SELECT last_sqlstate FROM setting_change_failures WHERE table_name = 'sender_domains'`).Scan(&state))
	assert.Equal(t, before+1, failuresOf())
	assert.Equal(t, "42P01", state)
	mendTheRecord(t, db)

	// Mended, the record is written again.
	last := settingChangeLastID(t, db)
	require.NoError(t, asKind(domain.ChangeKindUser, "", 777))
	assert.Len(t, settingChangeRows(t, db, `id > $1`, last), 1)
}

// What the server repairs by itself with a person's request in its hand is the engine's row, not the person's: the part is the name, the
// person and their name are gone, and the route and the request id stay.
func TestSettingChanges_ARepairWithARequestInHandIsTheEngines(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	mustExec(t, db, `INSERT INTO automations (id, workspace_id, name, status, tags, exit_on_reply, trigger_config, root_node_id, nodes)
		VALUES ('f1', 'wsA', 'Flow', 'live', '{}', false, '{}', 'n1', '[]')`)
	last := settingChangeLastID(t, db)

	ctx := domain.WithChangeActorName(domain.WithChangeActor(domain.WithChangeWho(context.Background(),
		domain.ChangeWho{Route: "/api/automations.update", RequestID: "req-owner"}), "user-1", "user"), "owner@example.test")
	require.NoError(t, InChangeTx(AsEngine(ctx, domain.ChangePartFlowRestore), db, "wsA", domain.ChangePartAutomation, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE automations SET status = 'paused' WHERE id = 'f1'`)
		return err
	}))
	// the owner's own save in the same request is the owner's
	require.NoError(t, InChangeTx(ctx, db, "wsA", domain.ChangePartAutomation, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE automations SET name = 'Flow 2' WHERE id = 'f1'`)
		return err
	}))

	rows := settingChangeRows(t, db, `id > $1`, last)
	require.Len(t, rows, 2)
	assert.Equal(t, "engine", rows[0].WhoKind)
	assert.Equal(t, domain.ChangePartFlowRestore, rows[0].Who)
	assert.Empty(t, rows[0].WhoName)
	assert.Equal(t, "/api/automations.update", rows[0].Route)
	assert.Equal(t, "req-owner", rows[0].RequestID)
	assert.Equal(t, "user", rows[1].WhoKind)
	assert.Equal(t, "user-1", rows[1].Who)
	assert.Equal(t, "owner@example.test", rows[1].WhoName)
}
