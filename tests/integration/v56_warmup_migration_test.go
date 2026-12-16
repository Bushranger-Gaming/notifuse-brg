//go:build integration

package integration

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/migrations"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// columnsOf lists the shape of a table's columns as information_schema reports them.
func columnsOf(t *testing.T, db *sql.DB, table string) map[string]string {
	t.Helper()
	rows, err := db.Query(`SELECT column_name, data_type || '|' || is_nullable || '|' || COALESCE(column_default, '')
		FROM information_schema.columns WHERE table_name = $1`, table)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	columns := map[string]string{}
	for rows.Next() {
		var name, shape string
		require.NoError(t, rows.Scan(&name, &shape))
		columns[name] = shape
	}
	require.NoError(t, rows.Err())
	return columns
}

// Day one of v56 on a workspace that already has sender domains: the warm-up is off for
// every row, no cap changes, the new columns default as the brief says, the migration is
// idempotent, and a fresh workspace's table (init.go) is the same shape as the migrated one.
func TestV56WarmupMigrationChangesNoCap(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()
	ctx := context.Background()
	factory := suite.DataFactory

	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	// A fresh workspace's table, as init.go made it, is the shape to match.
	fresh := columnsOf(t, db, "sender_domains")
	freshLog := columnsOf(t, db, "sender_domain_log")
	require.NotEmpty(t, freshLog, "init.go creates the log of the days")

	dropSettingChangeTriggers(t, ctx, db)
	// Take the workspace back to 55: the eleven columns and the log are not there yet, and
	// the rows it has are the ones of v52 and v54 (caps 480 and 976, one mid-ramp, one held).
	for _, column := range []string{"warmup_enabled", "warmup_start_cap", "warmup_steps", "warmup_bad_day_cut_pct",
		"warmup_min_use_pct", "warmup_cap",
		"feedback_source", "bounce_stop_enabled", "bounce_stop_threshold_pct", "bounce_stop_today_rate", "bounce_stop_at"} {
		_, err := db.ExecContext(ctx, fmt.Sprintf(`ALTER TABLE sender_domains DROP COLUMN IF EXISTS %s`, column))
		require.NoError(t, err)
	}
	_, err = db.ExecContext(ctx, `DROP TABLE IF EXISTS sender_domain_log`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `DELETE FROM sender_domains`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO sender_domains (domain, daily_cap, warmup_day, warmup_status, state, state_reason, state_by)
		VALUES ('plain.example.com', 480, NULL, NULL, 'active', NULL, ''),
		       ('mid.example.com', 976, 4, 'warming', 'active', NULL, ''),
		       ('held.example.com', 480, NULL, NULL, 'held_manual', 'Bird refusing logins', 'ops')`)
	require.NoError(t, err)

	migration := &migrations.V56Migration{}
	asSeen := &domain.Workspace{ID: workspace.ID}
	require.NoError(t, migration.UpdateWorkspace(ctx, &config.Config{}, asSeen, db))
	require.NoError(t, migration.UpdateWorkspace(ctx, &config.Config{}, asSeen, db), "idempotent: a second run changes nothing")

	rows, err := db.QueryContext(ctx, `SELECT domain, daily_cap, warmup_day, warmup_enabled, warmup_start_cap,
			warmup_steps, warmup_bad_day_cut_pct::float8, warmup_min_use_pct::float8, warmup_cap,
			feedback_source, bounce_stop_enabled, bounce_stop_threshold_pct::float8, bounce_stop_today_rate, bounce_stop_at, state
		FROM sender_domains ORDER BY domain`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	caps := map[string]int{}
	for rows.Next() {
		var name, state string
		var cap, startCap int
		var day sql.NullInt64
		var steps string
		var enabled bool
		var stopEnabled sql.NullBool
		var cut, minUse, threshold float64
		var limit sql.NullFloat64
		var feedback sql.NullString
		var todayRate sql.NullFloat64
		var stopAt sql.NullTime
		require.NoError(t, rows.Scan(&name, &cap, &day, &enabled, &startCap, &steps, &cut, &minUse, &limit, &feedback, &stopEnabled, &threshold, &todayRate, &stopAt, &state))
		caps[name] = cap
		assert.False(t, enabled, "%s: the warm-up is off", name)
		assert.Equal(t, 500, startCap)
		assert.JSONEq(t, `[{"until_day":5,"growth_pct":25},{"until_day":10,"growth_pct":15},{"until_day":14,"growth_pct":10},{"until_day":null,"growth_pct":3}]`, steps)
		assert.Equal(t, 25.0, cut)
		assert.Equal(t, 50.0, minUse)
		assert.False(t, limit.Valid, "no limit of its own until the ramp begins: the start limit is the start cap")
		assert.False(t, feedback.Valid, "no feedback source until a person declares one")
		assert.False(t, stopEnabled.Valid, "%s: the migration gives no stop a value, Judge included: null follows the workspace", name)
		assert.Equal(t, 5.0, threshold)
		assert.False(t, todayRate.Valid)
		assert.False(t, stopAt.Valid)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, map[string]int{"plain.example.com": 480, "mid.example.com": 976, "held.example.com": 480}, caps,
		"no cap changed: the cap of every domain is still its daily_cap")

	var state string
	var midDay int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT state FROM sender_domains WHERE domain = 'held.example.com'`).Scan(&state))
	assert.Equal(t, "held_manual", state, "a hold is not touched")
	require.NoError(t, db.QueryRowContext(ctx, `SELECT warmup_day FROM sender_domains WHERE domain = 'mid.example.com'`).Scan(&midDay))
	assert.Equal(t, 4, midDay, "v52's warm-up day is kept")

	stopColumn := func() (sql.NullString, string) {
		var def sql.NullString
		var nullable string
		require.NoError(t, db.QueryRowContext(ctx, `SELECT column_default, is_nullable FROM information_schema.columns
			WHERE table_name = 'sender_domains' AND column_name = 'bounce_stop_enabled' AND table_schema = current_schema()`).Scan(&def, &nullable))
		return def, nullable
	}
	def, nullable := stopColumn()
	assert.False(t, def.Valid, "no default: a domain added after the migration follows the workspace")
	assert.Equal(t, "YES", nullable)

	// A database an earlier build of this migration already ran on (the column NOT NULL, default
	// true): the rows keep what they hold, the migration gives the column the new shape and
	// switches nothing on or off.
	_, err = db.ExecContext(ctx, `UPDATE sender_domains SET bounce_stop_enabled = TRUE WHERE domain = 'mid.example.com'`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE sender_domains SET bounce_stop_enabled = FALSE WHERE bounce_stop_enabled IS NULL`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `ALTER TABLE sender_domains ALTER COLUMN bounce_stop_enabled SET DEFAULT TRUE, ALTER COLUMN bounce_stop_enabled SET NOT NULL`)
	require.NoError(t, err)
	require.NoError(t, migration.UpdateWorkspace(ctx, &config.Config{}, asSeen, db))
	def, nullable = stopColumn()
	assert.False(t, def.Valid, "the earlier build's default is dropped")
	assert.Equal(t, "YES", nullable)
	var midStop bool
	require.NoError(t, db.QueryRowContext(ctx, `SELECT bounce_stop_enabled FROM sender_domains WHERE domain = 'mid.example.com'`).Scan(&midStop))
	assert.True(t, midStop, "a value a row holds is kept")

	assert.Equal(t, fresh, columnsOf(t, db, "sender_domains"), "a migrated workspace and a fresh one have the same sender_domains columns")
	assert.Equal(t, freshLog, columnsOf(t, db, "sender_domain_log"), "and the same log")

	// The feedback source is held to its three words.
	_, err = db.ExecContext(ctx, `UPDATE sender_domains SET feedback_source = 'a csv' WHERE domain = 'plain.example.com'`)
	assert.Error(t, err)
	_, err = db.ExecContext(ctx, `UPDATE sender_domains SET feedback_source = 'delivery_events' WHERE domain = 'plain.example.com'`)
	assert.NoError(t, err)
}
