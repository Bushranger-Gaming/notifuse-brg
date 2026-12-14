package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// A stop never depends on the record being healthy (docs/setting-changes.md). When the record cannot be written, a change that only stops
// something goes through for a person, a key and a direct change as well, and everything else of theirs is refused. The closed list is the
// function setting_change_only_stops, and these tests are its table: each rule has a change that goes through, the opposite that is refused,
// and a save that stops and also changes something else, which is refused.

type stopCase struct {
	name  string
	table string
	// pre is a SET clause applied while the record is healthy, to reach the state the stop starts from.
	pre string
	// stop is the SET clause of the change that only stops, with the fields that go with it and a new updated_at.
	stop string
	// stopped is a SQL condition on the row that holds once the stop is in.
	stopped string
	// resume is the SET clause that goes back from the stopped state: it raises, resumes, releases or switches on, and must be refused.
	resume string
	// mixed is the stop and one more change that is no part of it: refused.
	mixed string
}

func stopCases() []stopCase {
	pause := `{"on":true,"since":"2026-12-14T00:00:00Z","by":"someone","by_name":"Some One","reason":"too many bounces"}`
	throttle := `{"enabled":true,"per_destination":true,"max_per_window":100,"window_seconds":60,"group_limits":{"gmail":80,"yahoo":60}}`
	return []stopCase{
		// workspaces
		{name: "the pause of all marketing switched on", table: "workspaces",
			stop:    `settings = jsonb_set(settings, '{sending_rules,marketing_pause}', '` + pause + `'), updated_at = now()`,
			stopped: `(settings #>> '{sending_rules,marketing_pause,on}')::boolean`,
			resume:  `settings = jsonb_set(settings, '{sending_rules,marketing_pause,on}', 'false')`,
			mixed:   `settings = jsonb_set(jsonb_set(settings, '{sending_rules,marketing_pause}', '` + pause + `'), '{timezone}', '"Europe/Paris"')`},
		{name: "the pause of all marketing, with the workspace's secret key encrypted again", table: "workspaces",
			stop:    `settings = jsonb_set(jsonb_set(settings, '{sending_rules,marketing_pause}', '` + pause + `'), '{encrypted_secret_key}', '"another ciphertext of the same key"'), updated_at = now()`,
			stopped: `(settings #>> '{sending_rules,marketing_pause,on}')::boolean`,
			resume:  `settings = jsonb_set(settings, '{sending_rules,marketing_pause,on}', 'false')`,
			mixed:   `settings = jsonb_set(jsonb_set(settings, '{sending_rules,marketing_pause}', '` + pause + `'), '{blog_enabled}', 'true')`},
		{name: "an integration's sending switched off", table: "workspaces",
			stop:    `integrations = jsonb_set(jsonb_set(jsonb_set(jsonb_set(integrations, '{0,enabled}', 'false'), '{0,disabled_reason}', '"bounces"'), '{0,disabled_by}', '"someone"'), '{0,updated_at}', '"2026-12-14T00:00:00Z"'), updated_at = now()`,
			stopped: `(integrations #>> '{0,enabled}') = 'false'`,
			resume:  `integrations = jsonb_set(integrations, '{0,enabled}', 'true')`,
			mixed:   `integrations = jsonb_set(jsonb_set(integrations, '{0,enabled}', 'false'), '{0,email_provider,rate_limit_per_minute}', '90')`},
		{name: "an integration's limit per minute lowered", table: "workspaces",
			stop:    `integrations = jsonb_set(integrations, '{0,email_provider,rate_limit_per_minute}', '30')`,
			stopped: `(integrations #>> '{0,email_provider,rate_limit_per_minute}')::int = 30`,
			resume:  `integrations = jsonb_set(integrations, '{0,email_provider,rate_limit_per_minute}', '90')`,
			mixed:   `integrations = jsonb_set(jsonb_set(integrations, '{0,email_provider,rate_limit_per_minute}', '30'), '{0,name}', '"Renamed"')`},
		{name: "a throttle's number lowered", table: "workspaces",
			pre:     `integrations = jsonb_set(integrations, '{0,email_provider,throttle}', '` + throttle + `')`,
			stop:    `integrations = jsonb_set(integrations, '{0,email_provider,throttle,max_per_window}', '50')`,
			stopped: `(integrations #>> '{0,email_provider,throttle,max_per_window}')::int = 50`,
			resume:  `integrations = jsonb_set(integrations, '{0,email_provider,throttle,max_per_window}', '200')`,
			mixed:   `integrations = jsonb_set(jsonb_set(integrations, '{0,email_provider,throttle,max_per_window}', '50'), '{0,email_provider,throttle,window_seconds}', '600')`},
		{name: "a destination group's limit lowered", table: "workspaces",
			pre:     `integrations = jsonb_set(integrations, '{0,email_provider,throttle}', '` + throttle + `')`,
			stop:    `integrations = jsonb_set(integrations, '{0,email_provider,throttle,group_limits,gmail}', '40')`,
			stopped: `(integrations #>> '{0,email_provider,throttle,group_limits,gmail}')::int = 40`,
			resume:  `integrations = jsonb_set(integrations, '{0,email_provider,throttle,group_limits,gmail}', '120')`,
			mixed:   `integrations = jsonb_set(jsonb_set(integrations, '{0,email_provider,throttle,group_limits,gmail}', '40'), '{0,email_provider,throttle,group_limits,yahoo}', '90')`},
		{name: "a destination slowed down", table: "workspaces",
			stop:    `integrations = jsonb_set(integrations, '{0,email_provider,destination_slowdowns}', '[{"group":"gmail","factor":0.5,"until":"2026-12-20T00:00:00Z","reason":"deferrals"}]')`,
			stopped: `jsonb_array_length(integrations #> '{0,email_provider,destination_slowdowns}') = 1`,
			pre:     ``,
			resume:  `integrations = jsonb_set(integrations, '{0,email_provider,destination_slowdowns}', '[{"group":"gmail","factor":0.9,"until":"2026-12-14T00:00:00Z","reason":"deferrals"}]')`,
			mixed:   `integrations = jsonb_set(jsonb_set(integrations, '{0,email_provider,destination_slowdowns}', '[{"group":"gmail","factor":0.5,"until":"2026-12-20T00:00:00Z","reason":"deferrals"}]'), '{0,email_provider,rate_limit_per_minute}', '90')`},

		// sender_domains
		{name: "a sender domain held", table: "sender_domains",
			stop:    `state = 'held_manual', state_reason = 'a person held it', state_by = 'someone', state_since = now(), updated_at = now(), updated_by = 'someone'`,
			stopped: `state = 'held_manual'`,
			resume:  `state = 'active', state_reason = NULL`,
			mixed:   `state = 'held_manual', state_reason = 'a person held it', daily_cap = 900`},
		{name: "the growth hold switched on", table: "sender_domains",
			stop:    `warmup_hold = true, updated_at = now()`,
			stopped: `warmup_hold`,
			resume:  `warmup_hold = false`,
			mixed:   `warmup_hold = true, warmup_enabled = true`},
		{name: "the daily limit lowered", table: "sender_domains",
			stop:    `daily_cap = 300, updated_at = now()`,
			stopped: `daily_cap = 300`,
			resume:  `daily_cap = 900`,
			mixed:   `daily_cap = 300, warmup_start_cap = 900`},

		// broadcasts
		{name: "a broadcast paused", table: "broadcasts",
			pre:     `status = 'sending'`,
			stop:    `status = 'paused', pause_reason = 'circuit breaker', paused_at = now(), updated_at = now()`,
			stopped: `status = 'paused'`,
			resume:  `status = 'sending'`,
			mixed:   `status = 'paused', name = 'Renamed'`},
		{name: "a broadcast cancelled", table: "broadcasts",
			pre:     `status = 'scheduled'`,
			stop:    `status = 'cancelled', cancelled_at = now(), updated_at = now()`,
			stopped: `status = 'cancelled'`,
			resume:  `status = 'scheduled'`,
			mixed:   `status = 'cancelled', audience = '{"list":"another"}'`},

		// automations
		{name: "a flow paused", table: "automations",
			pre:     `status = 'live'`,
			stop:    `status = 'paused', updated_at = now()`,
			stopped: `status = 'paused'`,
			resume:  `status = 'live'`,
			mixed:   `status = 'paused', name = 'Flow 2'`},
	}
}

// who makes a change: a person, a key, or nobody (by hand in the database).
type stopWho struct {
	name string
	kind domain.ChangeKind
}

var stopWhos = []stopWho{{"a person", domain.ChangeKindUser}, {"a key", domain.ChangeKindKey}, {"a direct change", ""}}

// A change that waits for a lock it should not wait for is cut at eight seconds, so a test that fails says so and does not hang.
const changeWithin = 8 * time.Second

func changeAs(db *sql.DB, who stopWho, query string) error {
	ctx, cancel := context.WithTimeout(context.Background(), changeWithin)
	defer cancel()
	if who.kind == "" {
		_, err := db.ExecContext(ctx, query)
		return err
	}
	ctx = domain.WithChangeWho(ctx, domain.ChangeWho{ID: "who-1", Kind: who.kind, Route: "/api/x"})
	return InChangeTx(ctx, db, "wsA", "", func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, query)
		return err
	})
}

func isRefusedForTheRecord(err error) bool {
	var pgErr *pq.Error
	return errors.As(err, &pgErr) && pgErr.Code == pq.ErrorCode(schema.SettingChangeFailureState)
}

// Each rule of the closed list, for a person, a key and a direct change, with the record broken (its table renamed away): the stop goes
// through and is counted with who and which, and the opposite, and a save that also changes something else, are refused.
func TestSettingChanges_AStopGoesThroughABrokenRecord(t *testing.T) {
	system := settingChangeSystemDB(t)
	workspace := settingChangeWorkspaceDB(t)

	for _, c := range stopCases() {
		for _, who := range stopWhos {
			c, who := c, who
			t.Run(c.name+"/"+who.name, func(t *testing.T) {
				db := settingChangeDBFor(c.table, system, workspace)
				// the state the stop starts from, made while the record is healthy
				where := settingChangeBase(t, db, c.table)
				defer func() {
					mendTheRecord(t, db)
					mustExec(t, db, `DELETE FROM `+c.table+` WHERE `+where)
					mustExec(t, db, `DELETE FROM setting_change_failures`)
				}()
				if c.pre != "" {
					mustExec(t, db, `UPDATE `+c.table+` SET `+c.pre+` WHERE `+where)
				}
				which := settingChangeLastWhich(t, db)
				breakTheRecord(t, db, false)

				// the stop goes through, whatever the broken record
				before := stopRowText(t, db, c.table, where)
				require.NoError(t, changeAs(db, who, `UPDATE `+c.table+` SET `+c.stop+` WHERE `+where), "the stop of %s", who.name)
				var stopped bool
				require.NoError(t, db.QueryRow(`SELECT `+c.stopped+` FROM `+c.table+` WHERE `+where).Scan(&stopped))
				assert.True(t, stopped, "the row is stopped")
				assert.NotEqual(t, before, stopRowText(t, db, c.table, where))

				// it is counted, with whose change it was and which row: ids only
				var failures int
				var sqlstate, kind, whoID, whichRow string
				require.NoError(t, db.QueryRow(`SELECT failures, last_sqlstate, last_who_kind, last_who, last_which FROM setting_change_failures WHERE table_name = $1`, c.table).
					Scan(&failures, &sqlstate, &kind, &whoID, &whichRow))
				assert.Equal(t, 1, failures)
				assert.Equal(t, "42P01", sqlstate)
				assert.NotEmpty(t, whichRow)
				assert.Equal(t, which, whichRow)
				if who.kind == "" {
					assert.Equal(t, "direct", kind)
				} else {
					assert.Equal(t, string(who.kind), kind)
					assert.Equal(t, "who-1", whoID)
				}

				// the opposite is refused: from the stopped state, going back is a raise, a resume or a release
				err := changeAs(db, who, `UPDATE `+c.table+` SET `+c.resume+` WHERE `+where)
				require.Error(t, err, "%s: the opposite of the stop", who.name)
				assert.True(t, isRefusedForTheRecord(err), "%v", err)
				require.NoError(t, db.QueryRow(`SELECT `+c.stopped+` FROM `+c.table+` WHERE `+where).Scan(&stopped))
				assert.True(t, stopped, "the row is still stopped")
			})
		}
	}
}

// A save that stops and also changes something that is no part of the stop is refused, whole: nothing of it is saved.
func TestSettingChanges_AStopWithAnotherChangeIsRefused(t *testing.T) {
	system := settingChangeSystemDB(t)
	workspace := settingChangeWorkspaceDB(t)

	for _, c := range stopCases() {
		for _, who := range stopWhos {
			c, who := c, who
			t.Run(c.name+"/"+who.name, func(t *testing.T) {
				db := settingChangeDBFor(c.table, system, workspace)
				where := settingChangeBase(t, db, c.table)
				defer func() {
					mendTheRecord(t, db)
					mustExec(t, db, `DELETE FROM `+c.table+` WHERE `+where)
					mustExec(t, db, `DELETE FROM setting_change_failures`)
				}()
				if c.pre != "" {
					mustExec(t, db, `UPDATE `+c.table+` SET `+c.pre+` WHERE `+where)
				}
				before := stopRowText(t, db, c.table, where)
				breakTheRecord(t, db, false)

				err := changeAs(db, who, `UPDATE `+c.table+` SET `+c.mixed+` WHERE `+where)
				require.Error(t, err)
				assert.True(t, isRefusedForTheRecord(err), "%v", err)
				assert.Equal(t, before, stopRowText(t, db, c.table, where), "nothing of the save is kept")
				var failures int
				err = db.QueryRow(`SELECT failures FROM setting_change_failures WHERE table_name = $1`, c.table).Scan(&failures)
				assert.True(t, errors.Is(err, sql.ErrNoRows), "a refused save is not counted as one that went through")
			})
		}
	}
}

// When the counter of failures is broken too, the stop still goes through, with a warning only.
func TestSettingChanges_AStopGoesThroughWhenTheCounterIsBrokenToo(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	mustExec(t, db, `INSERT INTO sender_domains (domain, daily_cap) VALUES ('a.example.test', 800)`)
	breakTheRecord(t, db, true)
	for _, who := range stopWhos {
		require.NoError(t, changeAs(db, who, `UPDATE sender_domains SET daily_cap = daily_cap - 100 WHERE domain = 'a.example.test'`), who.name)
	}
	mendTheRecord(t, db)
	var cap int
	require.NoError(t, db.QueryRow(`SELECT daily_cap FROM sender_domains WHERE domain = 'a.example.test'`).Scan(&cap))
	assert.Equal(t, 500, cap)
}

// The function decides from the two rows and nothing else; what it cannot read is a refusal, not a stop.
func TestSettingChanges_TheListOfStopsIsClosed(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	only := func(table, old, new string) (bool, error) {
		var ok sql.NullBool
		err := db.QueryRow(`SELECT setting_change_only_stops($1, $2::jsonb, $3::jsonb)`, table, old, new).Scan(&ok)
		return ok.Valid && ok.Bool, err
	}
	ok, err := only("sender_domains", `{"daily_cap":500}`, `{"daily_cap":400}`)
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = only("sender_domains", `{"daily_cap":500}`, `{"daily_cap":600}`)
	require.NoError(t, err)
	assert.False(t, ok, "a raise")

	// the sending reads 0 as "no limit": an integration's number set to 0 is a raise, while a sender domain's daily limit of 0 is the stop itself
	ok, err = only("sender_domains", `{"daily_cap":500}`, `{"daily_cap":0}`)
	require.NoError(t, err)
	assert.True(t, ok, "a daily limit of 0 stops the domain")
	for _, path := range []string{`"email_provider":{"rate_limit_per_minute":%d}`, `"email_provider":{"throttle":{"max_per_window":%d}}`} {
		ok, err = only("workspaces", `{"integrations":[{"id":"a",`+fmt.Sprintf(path, 30)+`}]}`, `{"integrations":[{"id":"a",`+fmt.Sprintf(path, 0)+`}]}`)
		require.NoError(t, err)
		assert.False(t, ok, "%s: set to 0 is no limit at all, which is no stop", path)
		ok, err = only("workspaces", `{"integrations":[{"id":"a",`+fmt.Sprintf(path, 30)+`}]}`, `{"integrations":[{"id":"a",`+fmt.Sprintf(path, 10)+`}]}`)
		require.NoError(t, err)
		assert.True(t, ok, "%s: lowered but not to 0", path)
	}

	// a table that is not on the list, no row, a row that is not what it should be
	for _, args := range [][3]string{
		{"contacts", `{"a":1}`, `{"a":0}`},
		{"sender_domains", `null`, `{"daily_cap":400}`},
		{"sender_domains", `{"daily_cap":"x"}`, `{"daily_cap":"y"}`},
		{"workspaces", `{"integrations":"x","settings":5}`, `{"integrations":"y","settings":6}`},
		{"workspaces", `{"integrations":[{"id":"a","email_provider":{"rate_limit_per_minute":"many"}}]}`, `{"integrations":[{"id":"a","email_provider":{"rate_limit_per_minute":"few"}}]}`},
	} {
		ok, _ := only(args[0], args[1], args[2])
		assert.False(t, ok, "%v is no stop", args)
	}
}

// A lock is a failure too: with the record's table, its counter or both held by another connection, the 5% stop goes through in under five
// seconds (the lock timeout of the function, and the same for the counter), and an owner's raise is refused. Without the timeout the stop
// would wait for the lock for as long as it is held. A lock on the counter alone changes nothing while the record can be written, so there
// the record is broken as well (its table renamed away), and the count of the failure is what waits.
func TestSettingChanges_ALockedRecordDoesNotHoldUpAStop(t *testing.T) {
	cases := []struct {
		name   string
		locked []string
		broken bool
	}{
		{"the record's table", []string{"setting_changes"}, false},
		{"the counter of failures, with the record broken", []string{"setting_change_failures"}, true},
		{"the record's table and its counter", []string{"setting_changes", "setting_change_failures"}, false},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			db := settingChangeWorkspaceDB(t)
			mustExec(t, db, `INSERT INTO sender_domains (domain, daily_cap) VALUES ('a.example.test', 800)`)
			db.SetMaxOpenConns(4)
			if c.broken {
				breakTheRecord(t, db, false)
			}

			holder, err := db.Begin()
			require.NoError(t, err)
			for _, table := range c.locked {
				mustExec(t, holder, `LOCK TABLE `+table+` IN ACCESS EXCLUSIVE MODE`)
			}
			released := false
			release := func() {
				if !released {
					released = true
					require.NoError(t, holder.Rollback())
				}
			}
			defer release()

			// the engine's 5% stop
			started := time.Now()
			require.NoError(t, changeAsEngine(db, domain.ChangePartBounceStop, `UPDATE sender_domains SET daily_cap = 400 WHERE domain = 'a.example.test'`))
			assert.Less(t, time.Since(started), 5*time.Second, "the stop does not wait for the lock")

			// a person's lowering of the limit is a stop as well
			started = time.Now()
			require.NoError(t, changeAs(db, stopWhos[0], `UPDATE sender_domains SET daily_cap = 300 WHERE domain = 'a.example.test'`))
			assert.Less(t, time.Since(started), 5*time.Second)

			// an owner's raise is refused, in the same time
			started = time.Now()
			err = changeAs(db, stopWhos[0], `UPDATE sender_domains SET daily_cap = 900 WHERE domain = 'a.example.test'`)
			require.Error(t, err)
			assert.True(t, isRefusedForTheRecord(err), "%v", err)
			assert.Less(t, time.Since(started), 5*time.Second)

			release()
			var cap int
			require.NoError(t, db.QueryRow(`SELECT daily_cap FROM sender_domains WHERE domain = 'a.example.test'`).Scan(&cap))
			assert.Equal(t, 300, cap, "the raise was refused, the stops stand")
		})
	}
}

func changeAsEngine(db *sql.DB, part, query string) error {
	ctx, cancel := context.WithTimeout(context.Background(), changeWithin)
	defer cancel()
	return InChangeTx(ctx, db, "wsA", part, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, query)
		return err
	})
}

func stopRowText(t *testing.T, db *sql.DB, table, where string) string {
	t.Helper()
	var text string
	require.NoError(t, db.QueryRow(fmt.Sprintf(`SELECT to_jsonb(t)::text FROM %s t WHERE %s`, table, where)).Scan(&text))
	return text
}

// settingChangeLastWhich is the "which" of the newest row of the record: the key of the row a test just made or changed.
func settingChangeLastWhich(t *testing.T, db *sql.DB) string {
	t.Helper()
	var which string
	require.NoError(t, db.QueryRow(`SELECT which FROM setting_changes ORDER BY id DESC LIMIT 1`).Scan(&which))
	return which
}

// A start never waits for a lock on a table of an existing database: the record is made there by the migration, which has a lock timeout, and
// not by the function that runs at every start. A transaction that holds the workspaces table does not hold the start up.
func TestSettingChanges_AStartDoesNotWaitForALockOnAnExistingDatabase(t *testing.T) {
	db := settingChangeSystemDB(t)
	mustExec(t, db, `INSERT INTO workspaces (id, name, settings, created_at, updated_at) VALUES ('wsA', 'Alpha', '{}', now(), now())`)
	// the database as it was before the record: no triggers on the table
	for _, statement := range schema.SettingChangeDropTriggerDefinitions(schema.SettingChangeSystemTables) {
		mustExec(t, db, statement)
	}
	db.SetMaxOpenConns(4)

	holder, err := db.Begin()
	require.NoError(t, err)
	mustExec(t, holder, `UPDATE workspaces SET name = 'Alpha, being saved' WHERE id = 'wsA'`)
	released := false
	release := func() {
		if !released {
			released = true
			require.NoError(t, holder.Rollback())
		}
	}
	defer release()

	started := make(chan error, 1)
	begin := time.Now()
	go func() { started <- InitializeDatabase(db, nil) }()
	select {
	case err := <-started:
		require.NoError(t, err)
		assert.Less(t, time.Since(begin), 5*time.Second)
	case <-time.After(10 * time.Second):
		release()
		t.Fatal("the start waited for the lock on workspaces: it made the record's triggers itself")
	}

	var triggers int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM pg_trigger WHERE tgrelid = 'workspaces'::regclass AND tgname LIKE 'setting\_change%'`).Scan(&triggers))
	assert.Zero(t, triggers, "an existing database gets the record's triggers from its migration, not from a start")
}
