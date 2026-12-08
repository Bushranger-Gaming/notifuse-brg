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

func TestV45Migration_Metadata(t *testing.T) {
	m := &V45Migration{}
	assert.Equal(t, 45.0, m.GetMajorVersion())
	assert.False(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	assert.NoError(t, m.UpdateSystem(context.Background(), &config.Config{}, nil))
}

func TestV45Migration_IsRegistered(t *testing.T) {
	migration, ok := GetRegisteredMigration(45.0)
	require.True(t, ok)
	assert.IsType(t, &V45Migration{}, migration)
}

func TestV45Migration_IsWhatLetsTheStampReachFortyFive(t *testing.T) {
	var selected []float64
	for _, m := range GetRegisteredMigrations() {
		if v := m.GetMajorVersion(); v > 44.0 && v <= 45.0 {
			selected = append(selected, v)
		}
	}
	assert.Equal(t, []float64{45.0}, selected)
}

func TestV45Migration_UpdateWorkspaceRunsEveryStatementInOrder(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	statements := v45WorkspaceStatements()
	for _, statement := range statements {
		mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
	}

	require.NoError(t, (&V45Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestV45Migration_StatementOrder(t *testing.T) {
	statements := v45WorkspaceStatements()
	require.NotEmpty(t, statements)

	assert.Equal(t, `SET LOCAL lock_timeout = '5s'`, statements[0], "the lock timeout must come before any lock is taken")

	joined := strings.Join(statements, "\n")
	assert.Contains(t, joined, "ADD COLUMN IF NOT EXISTS category VARCHAR(64)", "the migration must be idempotent")
	assert.Contains(t, joined, "ADD COLUMN IF NOT EXISTS tags TEXT[] NOT NULL DEFAULT '{}'")
	assert.Contains(t, joined, "CREATE INDEX IF NOT EXISTS idx_automations_category")
	assert.Contains(t, joined, "CREATE INDEX IF NOT EXISTS idx_automations_tags")
	assert.NotContains(t, joined, "CREATE TRIGGER", "reattaching a trigger would lock its table")
	// No trigger function is reinstalled either: the automation trigger conditions never
	// reference these columns, so the installed functions stay valid as they are.
	assert.NotContains(t, joined, "CREATE OR REPLACE FUNCTION")
}

func TestV45Migration_TagsDefaultIsNotVolatile(t *testing.T) {
	// A volatile default would rewrite the table under the ACCESS EXCLUSIVE lock;
	// an array literal is a non-volatile constant, so the ALTER stays a catalog change.
	for _, statement := range v45WorkspaceStatements() {
		if strings.HasPrefix(statement, "ALTER TABLE") && strings.Contains(statement, "tags") {
			assert.Contains(t, statement, "DEFAULT '{}'")
		}
	}
}

func TestV45Migration_UpdateWorkspaceStopsOnError(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	statements := v45WorkspaceStatements()
	mock.ExpectExec(regexp.QuoteMeta(statements[0])).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(statements[1])).WillReturnError(errors.New("boom"))

	err = (&V45Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ws1")
	require.NoError(t, mock.ExpectationsWereMet())
}
