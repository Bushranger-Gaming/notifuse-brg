package repository

// The column second of email_validation_lane_checks (v58, amended before its release): a v57 table
// gets it, running the migration twice is fine, and the insert the version before makes (it never names
// the column) still works through the default. Real PostgreSQL, as the other tests of this file's kind.

import (
	"context"
	"testing"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/migrations"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailValidationRepo_V58GivesAV57LaneChecksTableItsSecondColumn(t *testing.T) {
	_, db := newEmailValidationPG(t)
	ctx := context.Background()

	// The table as v57 left it: no column second, one stored check.
	_, err := db.Exec(`ALTER TABLE email_validation_lane_checks DROP COLUMN second`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO email_validation_lane_checks (lane, lane_window, at, answered) VALUES ('web', 'a', now(), FALSE)`)
	require.NoError(t, err)
	var has int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM information_schema.columns WHERE table_name = 'email_validation_lane_checks' AND column_name = 'second'`).Scan(&has))
	require.Zero(t, has)

	ws := &domain.Workspace{ID: "ws-1"}
	for pass := 1; pass <= 2; pass++ {
		require.NoError(t, (&migrations.V58Migration{}).UpdateWorkspace(ctx, &config.Config{}, ws, db), "pass %d: the migration runs twice", pass)
	}

	var dataType, nullable, def string
	require.NoError(t, db.QueryRow(`SELECT data_type, is_nullable, column_default FROM information_schema.columns
		WHERE table_name = 'email_validation_lane_checks' AND column_name = 'second'`).Scan(&dataType, &nullable, &def))
	assert.Equal(t, "boolean", dataType)
	assert.Equal(t, "NO", nullable)
	assert.Equal(t, "false", def)

	// The check v57 stored is a first one; the insert of v57 still works and stores a first one.
	_, err = db.Exec(`INSERT INTO email_validation_lane_checks (lane, lane_window, at, answered) VALUES ('web', 'b', now(), TRUE)`)
	require.NoError(t, err, "the version before never names the column")
	_, err = db.Exec(`INSERT INTO email_validation_lane_checks (lane, lane_window, at, answered, second) VALUES ('web', 'a', now(), FALSE, TRUE)`)
	require.NoError(t, err)
	var firsts, seconds int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FILTER (WHERE NOT second), COUNT(*) FILTER (WHERE second) FROM email_validation_lane_checks`).Scan(&firsts, &seconds))
	assert.Equal(t, 2, firsts)
	assert.Equal(t, 1, seconds)
}

// A database made new has the column, and the DDL a new database runs is the DDL the migration runs.
func TestEmailValidationRepo_ANewDatabaseHasTheSecondColumn(t *testing.T) {
	_, db := newEmailValidationPG(t)
	var def string
	require.NoError(t, db.QueryRow(`SELECT column_default FROM information_schema.columns WHERE table_name = 'email_validation_lane_checks' AND column_name = 'second'`).Scan(&def))
	assert.Equal(t, "false", def)
}
