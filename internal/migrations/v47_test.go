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

func TestV47Migration_Metadata(t *testing.T) {
	m := &V47Migration{}
	assert.Equal(t, 47.0, m.GetMajorVersion())
	assert.False(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	assert.NoError(t, m.UpdateSystem(context.Background(), &config.Config{}, nil))
}

func TestV47Migration_IsRegistered(t *testing.T) {
	migration, ok := GetRegisteredMigration(47.0)
	require.True(t, ok)
	assert.IsType(t, &V47Migration{}, migration)
}

func TestV47Migration_IsWhatLetsTheStampReachFortySeven(t *testing.T) {
	var selected []float64
	for _, m := range GetRegisteredMigrations() {
		if v := m.GetMajorVersion(); v > 46.0 && v <= 47.0 {
			selected = append(selected, v)
		}
	}
	assert.Equal(t, []float64{47.0}, selected)
}

func TestV47Migration_VersionMatchesTheCodeVersion(t *testing.T) {
	assert.Equal(t, "47.0", config.VERSION, "the code version is the latest migration's")
}

func TestV47Migration_UpdateWorkspaceRunsEveryStatement(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	for _, statement := range v47WorkspaceStatements() {
		mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
	}

	require.NoError(t, (&V47Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestV47Migration_CreatesTheCursorTableIdempotently(t *testing.T) {
	joined := strings.Join(v47WorkspaceStatements(), "\n")
	assert.Contains(t, joined, "CREATE TABLE IF NOT EXISTS sender_pool_cursors", "the migration must be idempotent")
	assert.Contains(t, joined, "scope VARCHAR(255) PRIMARY KEY", "one row per pool, found by its scope")
	assert.Contains(t, joined, "position BIGINT NOT NULL DEFAULT 0")
	// Nothing else is touched: no existing table is altered, so no lock is taken on a busy one
	assert.NotContains(t, joined, "ALTER TABLE")
	assert.NotContains(t, joined, "CREATE TRIGGER")
	assert.NotContains(t, joined, "CREATE OR REPLACE FUNCTION")
}

func TestV47Migration_UpdateWorkspaceStopsOnError(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	statements := v47WorkspaceStatements()
	mock.ExpectExec(regexp.QuoteMeta(statements[0])).WillReturnError(errors.New("boom"))

	err = (&V47Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ws1")
	require.NoError(t, mock.ExpectationsWereMet())
}
