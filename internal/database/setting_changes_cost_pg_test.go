package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// What the record costs on a real PostgreSQL (docs/setting-changes.md): the server's own statistics never call the trigger, a version that
// does not know the record runs with the triggers in place until they are dropped, and a save is no more than a few milliseconds slower.

// The statistics a flow, a broadcast and a sender domain write all day are written by statements that name no recorded column, or name one and
// leave it as it is, and the trigger's function is not called for them: with function statistics on, a thousand rounds of such writes give no
// call, and one real change gives one.
func TestSettingChanges_StatisticsNeverCallTheTrigger(t *testing.T) {
	db, _ := settingChangeScratch(t, "ALTER DATABASE {db} SET track_functions TO 'all'")
	require.NoError(t, InitializeWorkspaceDatabase(db))
	ctx := context.Background()

	nodes := make([]map[string]any, 60)
	for i := range nodes {
		nodes[i] = map[string]any{"id": fmt.Sprintf("n%d", i), "type": "email", "config": map[string]any{"template_id": "t1"}, "position": map[string]any{"x": i, "y": i}}
	}
	nodesJSON, err := json.Marshal(nodes)
	require.NoError(t, err)
	mustExec(t, db, `INSERT INTO automations (id, workspace_id, name, status, tags, exit_on_reply, trigger_config, root_node_id, nodes, stats)
		VALUES ('f1', 'wsA', 'Flow', 'live', '{}', false, '{}', 'n0', $1::jsonb, '{}')`, string(nodesJSON))
	mustExec(t, db, `INSERT INTO broadcasts (id, workspace_id, name, status, tags, audience, schedule, test_settings, created_at, updated_at)
		VALUES ('b1', 'wsA', 'Broadcast', 'processing', '{}', '{"list":"l1"}', '{}', '{}', now(), now())`)
	mustExec(t, db, `INSERT INTO sender_domains (domain, daily_cap) VALUES ('a.example.test', 100)`)

	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	last := settingChangeLastID(t, db)

	for i := 0; i < 1000; i++ {
		_, err = conn.ExecContext(ctx, `UPDATE automations SET stats = jsonb_set(stats, '{enrolled}', to_jsonb($1::int)), updated_at = now() WHERE id = 'f1'`, i)
		require.NoError(t, err)
		// A broadcast's counts and progress, named in the statement together with recorded columns that stay as they are, as the full save does.
		_, err = conn.ExecContext(ctx, `UPDATE broadcasts SET status = status, audience = audience, test_settings = test_settings, enqueued_count = $1,
			test_phase_recipient_count = $1, started_at = now(), updated_at = now() WHERE id = 'b1'`, i)
		require.NoError(t, err)
		// A sender domain's rate of the day, and a check of the block lists that found nothing new.
		_, err = conn.ExecContext(ctx, `UPDATE sender_domains SET bounce_stop_today_rate = $1, blocklist_status = blocklist_status,
			blocklist_checked_at = now(), vendor_info = jsonb_build_object('checks', $2::int), updated_at = now() WHERE domain = 'a.example.test'`, float64(i%7), i)
		require.NoError(t, err)
	}
	assert.Equal(t, last, settingChangeLastID(t, db), "no row for any of them")

	calls := func() float64 {
		var n float64
		require.NoError(t, conn.QueryRowContext(ctx, `SELECT pg_stat_clear_snapshot()`).Scan(new(any)))
		require.NoError(t, conn.QueryRowContext(ctx, `SELECT coalesce(sum(calls), 0) FROM pg_stat_user_functions WHERE funcname = 'record_setting_change'`).Scan(&n))
		return n
	}

	// One real change, as the control that the counting works.
	who := domain.WithChangeActor(context.Background(), "user-1", "user")
	tx, err := conn.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, SetChangeWho(who, tx, "wsA", "test"))
	_, err = tx.ExecContext(ctx, `UPDATE sender_domains SET daily_cap = 200 WHERE domain = 'a.example.test'`)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())

	var seen float64
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		_, err = conn.ExecContext(ctx, `SELECT pg_stat_force_next_flush()`)
		require.NoError(t, err)
		if seen = calls(); seen >= 1 {
			break
		}
	}
	// Three calls are the inserts of the three rows above, which are recorded as made; the fourth is the one real change.
	assert.Equal(t, float64(3+1), seen, "the three inserts and the one real change called the function, and the 3,000 writes of statistics did not call it at all")
	assert.Equal(t, last+1, settingChangeLastID(t, db))
}

// The version before the record knows nothing of it: with the triggers in place its changes are written as "direct" and a broken record stops
// them, so the way back drops the triggers first, in the system database and in every workspace database, and then it runs as it always did.
func TestSettingChanges_TheWayBackDropsTheTriggersFirst(t *testing.T) {
	system := settingChangeSystemDB(t)
	workspace := settingChangeWorkspaceDB(t)
	mustExec(t, workspace, `INSERT INTO sender_domains (domain, daily_cap) VALUES ('a.example.test', 100)`)
	mustExec(t, system, `INSERT INTO workspaces (id, name, settings, created_at, updated_at) VALUES ('wsA', 'Alpha', '{}', now(), now())`)

	// The previous version writes with plain statements and sets no kind.
	lastW, lastS := settingChangeLastID(t, workspace), settingChangeLastID(t, system)
	mustExec(t, workspace, `UPDATE sender_domains SET daily_cap = 150 WHERE domain = 'a.example.test'`)
	mustExec(t, system, `UPDATE workspaces SET name = 'Alpha 2' WHERE id = 'wsA'`)
	for _, rows := range [][]settingChangeRow{settingChangeRows(t, workspace, `id > $1`, lastW), settingChangeRows(t, system, `id > $1`, lastS)} {
		require.Len(t, rows, 1)
		assert.Equal(t, "direct", rows[0].WhoKind)
	}

	// With the record broken, it stops the previous version's save too: this is why the triggers go first.
	breakTheRecord(t, workspace, true)
	breakTheRecord(t, system, true)
	_, err := workspace.Exec(`UPDATE sender_domains SET daily_cap = 160 WHERE domain = 'a.example.test'`)
	assert.Error(t, err)
	_, err = system.Exec(`UPDATE workspaces SET name = 'Alpha 3' WHERE id = 'wsA'`)
	assert.Error(t, err)

	// The statements the changelog names.
	for _, statement := range schema.SettingChangeDropTriggerDefinitions(schema.SettingChangeWorkspaceTables) {
		mustExec(t, workspace, statement)
	}
	for _, statement := range schema.SettingChangeDropTriggerDefinitions(schema.SettingChangeSystemTables) {
		mustExec(t, system, statement)
	}
	mustExec(t, workspace, `UPDATE sender_domains SET daily_cap = 160 WHERE domain = 'a.example.test'`)
	mustExec(t, system, `UPDATE workspaces SET name = 'Alpha 3' WHERE id = 'wsA'`)

	// They are safe to run twice, and the triggers come back with the next start.
	for _, statement := range schema.SettingChangeDropTriggerDefinitions(schema.SettingChangeWorkspaceTables) {
		mustExec(t, workspace, statement)
	}
	mendTheRecord(t, workspace)
	for _, statement := range schema.SettingChangeWorkspaceDefinitions() {
		mustExec(t, workspace, statement)
	}
	last := settingChangeLastID(t, workspace)
	mustExec(t, workspace, `UPDATE sender_domains SET daily_cap = 170 WHERE domain = 'a.example.test'`)
	assert.Equal(t, last+1, settingChangeLastID(t, workspace))
}

// timings is the wall time of each run of one kind of save.
type timings []time.Duration

func (d timings) median() time.Duration {
	sorted := append(timings{}, d...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	return sorted[len(sorted)/2]
}

func (d timings) slowest() time.Duration {
	var m time.Duration
	for _, x := range d {
		if x > m {
			m = x
		}
	}
	return m
}

const costRuns = 200

// measureSave runs one save costRuns times, in a transaction as the server does it: with the record's own statement that says who when
// withWho is set, and without it for the same save before the record. run gets the number of the run, so every run changes something.
func measureSave(t *testing.T, db *sql.DB, withWho bool, run func(tx *sql.Tx, i int) error) timings {
	t.Helper()
	ctx := domain.WithChangeActor(context.Background(), "user-1", "user")
	var out timings
	for i := 0; i < costRuns+10; i++ {
		started := time.Now()
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		if withWho {
			require.NoError(t, SetChangeWho(ctx, tx, "wsA", "test"))
		}
		require.NoError(t, run(tx, i))
		require.NoError(t, tx.Commit())
		if i >= 10 { // the first runs warm the plans and the cache
			out = append(out, time.Since(started))
		}
	}
	return out
}

func buildBigWorkspace() (settings, integrations string) {
	fields := map[string]any{"timezone": "UTC", "sending_rules": map[string]any{"night_pause": map[string]any{"from": "01:00", "to": "06:00"}}}
	for i := 0; i < 400; i++ {
		fields[fmt.Sprintf("field_%03d", i)] = strings.Repeat("v", 30)
	}
	for i := 0; i < 11; i++ {
		fields[fmt.Sprintf("document_%02d", i)] = strings.Repeat("d", 4000)
	}
	var list []map[string]any
	for i := 0; i < 12; i++ {
		senders := make([]map[string]any, 0, 4)
		for j := 0; j < 4; j++ {
			if i*4+j < 40 {
				senders = append(senders, map[string]any{"id": fmt.Sprintf("s%d-%d", i, j), "email": fmt.Sprintf("news%d@example.test", i*4+j), "name": "Sender"})
			}
		}
		list = append(list, map[string]any{
			"id": fmt.Sprintf("i%d", i), "type": "email", "name": fmt.Sprintf("Integration %d", i),
			"email_provider": map[string]any{
				"kind": "smtp", "rate_limit_per_minute": 60, "senders": senders,
				"throttle": map[string]any{"max_per_window": 6, "window_seconds": 60},
				"smtp":     map[string]any{"host": "smtp.example.test", "port": 587, "username": "user", "encrypted_password": strings.Repeat("e", 80)},
			},
		})
	}
	a, _ := json.Marshal(fields)
	b, _ := json.Marshal(list)
	return string(a), string(b)
}

// A save costs one more statement and the work of the trigger: for the biggest workspace row we have in mind (12 integrations, 40 senders,
// 60 kB of settings), a flow of 60 steps and a broadcast, the median of 200 saves with the record is under 5 ms above the one without it.
func TestSettingChanges_Cost(t *testing.T) {
	system := settingChangeSystemDB(t)
	workspace := settingChangeWorkspaceDB(t)

	settings, integrations := buildBigWorkspace()
	mustExec(t, system, `INSERT INTO workspaces (id, name, settings, integrations, created_at, updated_at) VALUES ('wsA', 'Alpha', $1::jsonb, $2::jsonb, now(), now())`, settings, integrations)

	steps := func(templateID string) string {
		nodes := make([]map[string]any, 60)
		for i := range nodes {
			nodes[i] = map[string]any{"id": fmt.Sprintf("n%d", i), "type": "email", "next_node_id": fmt.Sprintf("n%d", i+1),
				"config":   map[string]any{"template_id": templateID, "subject": "Welcome", "from": map[string]any{"name": "News", "email": "news@example.test"}, "tracking": true, "delay": map[string]any{"value": 1, "unit": "days"}},
				"position": map[string]any{"x": i * 10, "y": i * 20}, "created_at": "2026-12-01T00:00:00Z"}
		}
		raw, _ := json.Marshal(nodes)
		return string(raw)
	}
	mustExec(t, workspace, `INSERT INTO automations (id, workspace_id, name, status, tags, exit_on_reply, trigger_config, root_node_id, nodes, stats)
		VALUES ('f1', 'wsA', 'Flow', 'live', '{}', false, '{}', 'n0', $1::jsonb, '{}')`, steps("t0"))
	mustExec(t, workspace, `INSERT INTO broadcasts (id, workspace_id, name, status, tags, audience, schedule, test_settings, created_at, updated_at)
		VALUES ('b1', 'wsA', 'Broadcast', 'processing', '{}', '{"list":"l1"}', '{}', '{"enabled":false}', now(), now())`)
	mustExec(t, workspace, `INSERT INTO sender_domains (domain, daily_cap) VALUES ('a.example.test', 100)`)
	// Contacts for the enrolments.
	mustExec(t, workspace, `INSERT INTO contacts (email) SELECT 'p' || g || '@example.test' FROM generate_series(1, 1000) AS g`)

	// says is whether the server's own writer says who it is before it writes (the statistics it writes all day do not, for they are not recorded);
	// gate is whether the added time is held to the 5 ms of the gate.
	type scenario struct {
		name string
		db   *sql.DB
		says bool
		gate bool
		run  func(tx *sql.Tx, i int) error
	}
	exec := func(query string, args ...func(i int) any) func(tx *sql.Tx, i int) error {
		return func(tx *sql.Tx, i int) error {
			values := make([]any, len(args))
			for k, a := range args {
				values[k] = a(i)
			}
			_, err := tx.Exec(query, values...)
			return err
		}
	}
	number := func(base int) func(i int) any { return func(i int) any { return base + i%2 } }
	index := func(i int) any { return i }
	email := func(i int) any { return fmt.Sprintf("p%d@example.test", 1+i) }
	alternating := func(a, b string) func(i int) any {
		return func(i int) any {
			if i%2 == 0 {
				return a
			}
			return b
		}
	}
	scenarios := []scenario{
		{"workspace: one throttle field of 12 integrations", system, true, true,
			exec(`UPDATE workspaces SET integrations = jsonb_set(integrations, '{3,email_provider,throttle,max_per_window}', to_jsonb($1::int)), updated_at = now() WHERE id = 'wsA'`, number(7))},
		{"workspace: one sending rule of 60 kB of settings", system, true, true,
			exec(`UPDATE workspaces SET settings = jsonb_set(settings, '{sending_rules,night_pause,from}', to_jsonb($1::text)), updated_at = now() WHERE id = 'wsA'`, alternating("02:00", "01:00"))},
		{"flow of 60 steps: one step's template", workspace, true, true,
			exec(`UPDATE automations SET nodes = jsonb_set(nodes, '{30,config,template_id}', to_jsonb($1::text)), updated_at = now() WHERE id = 'f1'`, alternating("t1", "t2"))},
		{"broadcast: status", workspace, true, true,
			exec(`UPDATE broadcasts SET status = $1, updated_at = now() WHERE id = 'b1'`, alternating("paused", "processing"))},
		{"broadcast: progress only (counts)", workspace, true, false,
			exec(`UPDATE broadcasts SET status = status, audience = audience, test_settings = test_settings, enqueued_count = $1, updated_at = now() WHERE id = 'b1'`, index)},
		{"flow: statistics only", workspace, false, false,
			exec(`UPDATE automations SET stats = jsonb_set(stats, '{enrolled}', to_jsonb($1::int)), updated_at = now() WHERE id = 'f1'`, index)},
		{"flow: one person enrolled", workspace, false, false,
			exec(`SELECT automation_enroll_contact('f1', $1, 'n0', 'every_time')`, email)},
		{"sender domain: today's bounce rate", workspace, false, false,
			exec(`UPDATE sender_domains SET bounce_stop_today_rate = $1, updated_at = now() WHERE domain = 'a.example.test'`, index)},
		{"sender domain: the daily limit", workspace, true, true,
			exec(`UPDATE sender_domains SET daily_cap = $1, updated_at = now() WHERE domain = 'a.example.test'`, number(101))},
	}

	setTriggers := func(on bool) {
		for _, db := range []*sql.DB{system, workspace} {
			tables := schema.SettingChangeWorkspaceTables
			definitions := schema.SettingChangeWorkspaceDefinitions()
			if db == system {
				tables, definitions = schema.SettingChangeSystemTables, schema.SettingChangeSystemDefinitions()
			}
			if on {
				for _, statement := range definitions {
					mustExec(t, db, statement)
				}
				continue
			}
			for _, statement := range schema.SettingChangeDropTriggerDefinitions(tables) {
				mustExec(t, db, statement)
			}
		}
	}

	before := map[string]timings{}
	after := map[string]timings{}
	setTriggers(false)
	for _, s := range scenarios {
		before[s.name] = measureSave(t, s.db, false, s.run)
	}
	setTriggers(true)
	for _, s := range scenarios {
		after[s.name] = measureSave(t, s.db, s.says, s.run)
	}

	t.Logf("COST %-52s %12s %12s %12s %12s %12s", "save", "before median", "after median", "added", "before slowest", "after slowest")
	for _, s := range scenarios {
		b, a := before[s.name], after[s.name]
		added := a.median() - b.median()
		t.Logf("COST %-52s %12s %12s %12s %12s %12s", s.name, b.median(), a.median(), added, b.slowest(), a.slowest())
		if s.gate {
			assert.Less(t, added, 5*time.Millisecond, "%s: the record adds under 5 ms", s.name)
		}
	}
}
