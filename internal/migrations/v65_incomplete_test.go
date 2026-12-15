package migrations

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// lineLog keeps what the manager wrote, with its fields.
type lineLog struct {
	mu     *sync.Mutex
	lines  *[]map[string]interface{}
	fields map[string]interface{}
}

func newLineLog() *lineLog {
	lines := []map[string]interface{}{}
	return &lineLog{mu: &sync.Mutex{}, lines: &lines, fields: map[string]interface{}{}}
}

func (l *lineLog) write(level, msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	line := map[string]interface{}{"level": level, "msg": msg}
	for k, v := range l.fields {
		line[k] = v
	}
	*l.lines = append(*l.lines, line)
}
func (l *lineLog) Debug(msg string) { l.write("debug", msg) }
func (l *lineLog) Info(msg string)  { l.write("info", msg) }
func (l *lineLog) Warn(msg string)  { l.write("warn", msg) }
func (l *lineLog) Error(msg string) { l.write("error", msg) }
func (l *lineLog) Fatal(msg string) { l.write("fatal", msg) }
func (l *lineLog) WithField(key string, value interface{}) logger.Logger {
	fields := map[string]interface{}{key: value}
	for k, v := range l.fields {
		fields[k] = v
	}
	return &lineLog{mu: l.mu, lines: l.lines, fields: fields}
}
func (l *lineLog) WithFields(fields map[string]interface{}) logger.Logger {
	next := &lineLog{mu: l.mu, lines: l.lines, fields: map[string]interface{}{}}
	for k, v := range l.fields {
		next.fields[k] = v
	}
	for k, v := range fields {
		next.fields[k] = v
	}
	return next
}
func (l *lineLog) withEvent(event string) []map[string]interface{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []map[string]interface{}
	for _, line := range *l.lines {
		if line["event"] == event {
			out = append(out, line)
		}
	}
	return out
}

// P5. The record of changes is there and incomplete (the triggers taken off as first aid while the version stays): the server starts, because
// sending must not wait for the record, and says so in one loud line, and the counter shows it. Only a database whose version says the record was
// made and whose table setting_changes is not there at all is refused: told apart by to_regclass('setting_changes').
func TestRecordMigration_AStartOnAnIncompleteRecordGoesOnAndSaysSo(t *testing.T) {
	ctx := context.Background()
	version := recordMigration().GetMajorVersion()
	counter := func(t *testing.T, db *sql.DB) (failures int, which string) {
		t.Helper()
		err := db.QueryRow(`SELECT failures, last_which FROM setting_change_failures WHERE table_name = $1`, RecordOfChangesIncompleteCounter).Scan(&failures, &which)
		if err == sql.ErrNoRows {
			return 0, ""
		}
		require.NoError(t, err)
		return failures, which
	}
	newDatabase := func(t *testing.T) (*sql.DB, *Manager, *lineLog) {
		db := settingChangeScratchDatabase(t)
		require.NoError(t, database.InitializeDatabase(db, nil))
		log := newLineLog()
		return db, NewManager(log), log
	}

	t.Run("the triggers are off and the table is there: it starts, with one loud line and a count", func(t *testing.T) {
		db, manager, log := newDatabase(t)
		for _, statement := range schema.SettingChangeDropTriggerDefinitions(schema.SettingChangeSystemTables) {
			_, err := db.Exec(statement)
			require.NoError(t, err)
		}
		require.NoError(t, manager.SetCurrentDBVersion(ctx, db, version))

		require.NoError(t, manager.RunMigrations(ctx, &config.Config{}, db), "the server starts")
		lines := log.withEvent(RecordOfChangesIncompleteEvent)
		require.Len(t, lines, 1, "one loud line")
		assert.Equal(t, "error", lines[0]["level"])
		assert.Contains(t, fmt.Sprint(lines[0]["missing"]), "the triggers of the table workspaces (0 of 3)")
		assert.Contains(t, fmt.Sprint(lines[0]["msg"]), "NOT recorded")
		failures, which := counter(t, db)
		assert.Equal(t, 1, failures, "the counter shows it")
		assert.Contains(t, which, "the triggers of the table workspaces")
		stamped, err, _ := manager.GetCurrentDBVersion(ctx, db)
		require.NoError(t, err)
		assert.Equal(t, version, stamped, "the version is not touched")

		// the next start says it again, and the count grows, so the keeper's alert on change tells it
		require.NoError(t, manager.RunMigrations(ctx, &config.Config{}, db))
		failures, _ = counter(t, db)
		assert.Equal(t, 2, failures)
	})

	t.Run("the function is gone with the triggers and the table is there: it starts", func(t *testing.T) {
		db, manager, log := newDatabase(t)
		_, err := db.Exec(`DROP FUNCTION record_setting_change() CASCADE`)
		require.NoError(t, err)
		require.NoError(t, manager.SetCurrentDBVersion(ctx, db, version))
		require.NoError(t, manager.RunMigrations(ctx, &config.Config{}, db))
		require.Len(t, log.withEvent(RecordOfChangesIncompleteEvent), 1)
	})

	t.Run("a first start that finds the table and no triggers goes on and stamps its version", func(t *testing.T) {
		db, manager, log := newDatabase(t)
		for _, statement := range schema.SettingChangeDropTriggerDefinitions(schema.SettingChangeSystemTables) {
			_, err := db.Exec(statement)
			require.NoError(t, err)
		}
		_, err := db.Exec(`DELETE FROM settings WHERE key = 'db_version'`)
		require.NoError(t, err)
		require.NoError(t, manager.RunMigrations(ctx, &config.Config{}, db))
		require.Len(t, log.withEvent(RecordOfChangesIncompleteEvent), 1)
		_, _, found := manager.GetCurrentDBVersion(ctx, db)
		assert.True(t, found)
	})

	// The start holds the migration lock while it counts the incomplete record, so a counter row that somebody else holds must not hold the start:
	// the count has a bound of its own, and a count that fails is one error line, and the server starts.
	t.Run("a counter row held by another connection does not hold up the start", func(t *testing.T) {
		db, manager, log := newDatabase(t)
		for _, statement := range schema.SettingChangeDropTriggerDefinitions(schema.SettingChangeSystemTables) {
			_, err := db.Exec(statement)
			require.NoError(t, err)
		}
		require.NoError(t, manager.SetCurrentDBVersion(ctx, db, version))
		_, err := db.Exec(`INSERT INTO setting_change_failures (table_name, failures) VALUES ($1, 1)`, RecordOfChangesIncompleteCounter)
		require.NoError(t, err)
		holder, err := db.Begin()
		require.NoError(t, err)
		defer func() { _ = holder.Rollback() }()
		_, err = holder.Exec(`UPDATE setting_change_failures SET failures = failures WHERE table_name = $1`, RecordOfChangesIncompleteCounter)
		require.NoError(t, err)

		started := time.Now()
		done := make(chan error, 1)
		go func() { done <- manager.RunMigrations(ctx, &config.Config{}, db) }()
		select {
		case err := <-done:
			require.NoError(t, err, "the server starts")
			assert.Less(t, time.Since(started), 8*time.Second, "within the bound of the count and not at the end of the other connection's lock")
		case <-time.After(15 * time.Second):
			_ = holder.Rollback() // let the start finish, so the test ends
			<-done
			t.Fatal("the start waited for the counter row that another connection holds")
		}
		require.Len(t, log.withEvent(RecordOfChangesIncompleteEvent), 1, "the loud line is written before the count")
		var uncounted int
		for _, line := range *log.lines {
			if line["level"] == "error" && strings.Contains(fmt.Sprint(line["msg"]), "could not be counted") {
				uncounted++
			}
		}
		assert.Equal(t, 1, uncounted, "one error line says that it could not be counted")

		require.NoError(t, holder.Rollback())
		failures, _ := counter(t, db)
		assert.Equal(t, 1, failures, "the held row was not counted")
	})

	t.Run("the table is not there at all: refused, as it was, and nothing is counted", func(t *testing.T) {
		db, manager, log := newDatabase(t)
		_, err := db.Exec(`DROP TABLE setting_changes`)
		require.NoError(t, err)
		require.NoError(t, manager.SetCurrentDBVersion(ctx, db, version))
		err = manager.RunMigrations(ctx, &config.Config{}, db)
		require.ErrorIs(t, err, ErrRecordOfChangesMissing)
		assert.Empty(t, log.withEvent(RecordOfChangesIncompleteEvent), "a refusal is not a loud start")
		failures, _ := counter(t, db)
		assert.Zero(t, failures)
	})

	t.Run("the counter table is gone too: it still starts, with the line and no count", func(t *testing.T) {
		db, manager, log := newDatabase(t)
		for _, statement := range schema.SettingChangeDropTriggerDefinitions(schema.SettingChangeSystemTables) {
			_, err := db.Exec(statement)
			require.NoError(t, err)
		}
		_, err := db.Exec(`DROP TABLE setting_change_failures`)
		require.NoError(t, err)
		require.NoError(t, manager.SetCurrentDBVersion(ctx, db, version))
		require.NoError(t, manager.RunMigrations(ctx, &config.Config{}, db))
		lines := log.withEvent(RecordOfChangesIncompleteEvent)
		require.Len(t, lines, 1)
		assert.Contains(t, fmt.Sprint(lines[0]["missing"]), "the table setting_change_failures")
	})
}
