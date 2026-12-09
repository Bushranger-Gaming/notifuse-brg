package migrations

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
)

func TestV48Migration_Metadata(t *testing.T) {
	m := &V48Migration{}
	assert.Equal(t, 48.0, m.GetMajorVersion())
	assert.False(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	assert.NoError(t, m.UpdateSystem(context.Background(), &config.Config{}, nil))
}

func TestV48Migration_IsRegistered(t *testing.T) {
	migration, ok := GetRegisteredMigration(48.0)
	require.True(t, ok)
	assert.IsType(t, &V48Migration{}, migration)
}

func TestV48Migration_IsWhatLetsTheStampReachFortyEight(t *testing.T) {
	var selected []float64
	for _, m := range GetRegisteredMigrations() {
		if v := m.GetMajorVersion(); v > 47.0 && v <= 48.0 {
			selected = append(selected, v)
		}
	}
	assert.Equal(t, []float64{48.0}, selected)
}

// The code version has to reach v48 or the dispatcher never runs it. A minor bump above 48.0
// (48.1, 48.2, ...) changes no schema and must not fail this, so it pins a floor, not the literal.
func TestV48Migration_IsReachableFromTheCodeVersion(t *testing.T) {
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, codeVersion, 48.0, "config.VERSION is %q: v48 is above it and never runs", config.VERSION)
}

func TestV48Migration_UpdateWorkspaceRunsEveryStatement(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	for _, statement := range v48WorkspaceStatements() {
		mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
	}

	require.NoError(t, (&V48Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestV48Migration_CreatesTheCursorTableIdempotently(t *testing.T) {
	joined := strings.Join(v48WorkspaceStatements(), "\n")
	assert.Contains(t, joined, "CREATE TABLE IF NOT EXISTS sender_pool_cursors", "the migration must be idempotent")
	// TEXT, not VARCHAR(255): the scope holds a broadcast, automation or node id, which the schema lets
	// run to 255 characters or more on its own, and a longer scope would fail every send of the pool
	assert.Contains(t, joined, "scope TEXT PRIMARY KEY", "one row per pool, found by its scope")
	assert.NotContains(t, joined, "VARCHAR")
	assert.Contains(t, joined, "position BIGINT NOT NULL DEFAULT 0")
	// Nothing else is touched: no existing table is altered, so no lock is taken on a busy one
	assert.NotContains(t, joined, "ALTER TABLE")
	assert.NotContains(t, joined, "CREATE TRIGGER")
	assert.NotContains(t, joined, "CREATE OR REPLACE FUNCTION")
}

func TestV48Migration_UpdateWorkspaceStopsOnError(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	statements := v48WorkspaceStatements()
	mock.ExpectExec(regexp.QuoteMeta(statements[0])).WillReturnError(errors.New("boom"))

	err = (&V48Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ws1")
	require.NoError(t, mock.ExpectationsWereMet())
}
