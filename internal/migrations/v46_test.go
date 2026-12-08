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

func TestV46Migration_Metadata(t *testing.T) {
	m := &V46Migration{}
	assert.Equal(t, 46.0, m.GetMajorVersion())
	assert.False(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	assert.NoError(t, m.UpdateSystem(context.Background(), &config.Config{}, nil))
}

func TestV46Migration_IsRegistered(t *testing.T) {
	migration, ok := GetRegisteredMigration(46.0)
	require.True(t, ok)
	assert.IsType(t, &V46Migration{}, migration)
}

func TestV46Migration_IsWhatLetsTheStampReachFortySix(t *testing.T) {
	var selected []float64
	for _, m := range GetRegisteredMigrations() {
		if v := m.GetMajorVersion(); v > 45.0 && v <= 46.0 {
			selected = append(selected, v)
		}
	}
	assert.Equal(t, []float64{46.0}, selected)
}

func TestV46Migration_UpdateWorkspaceRunsEveryStatementInOrder(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	statements := v46WorkspaceStatements()
	for _, statement := range statements {
		mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
	}

	require.NoError(t, (&V46Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestV46Migration_StatementOrder(t *testing.T) {
	statements := v46WorkspaceStatements()
	require.NotEmpty(t, statements)

	assert.Equal(t, `SET LOCAL lock_timeout = '5s'`, statements[0], "the lock timeout must come before any lock is taken")

	joined := strings.Join(statements, "\n")
	for _, table := range []string{"broadcasts", "lists"} {
		assert.Contains(t, joined, "ALTER TABLE "+table+"\n\t\t\tADD COLUMN IF NOT EXISTS category VARCHAR(64)", "the migration must be idempotent")
		assert.Contains(t, joined, "CREATE INDEX IF NOT EXISTS idx_"+table+"_category")
	}
	for _, table := range []string{"broadcasts", "lists", "templates", "transactional_notifications"} {
		assert.Contains(t, joined, "ADD COLUMN IF NOT EXISTS tags TEXT[] NOT NULL DEFAULT '{}'", table+" must gain the tags column")
		assert.Contains(t, joined, "CREATE INDEX IF NOT EXISTS idx_"+table+"_tags")
	}
	// Templates get tags only: the fixed category column already exists there.
	assert.NotContains(t, joined, "ALTER TABLE templates\n\t\t\tADD COLUMN IF NOT EXISTS category", "templates must not gain a free-form category")
	assert.NotContains(t, joined, "ALTER TABLE transactional_notifications\n\t\t\tADD COLUMN IF NOT EXISTS category", "transactional notifications must not gain a category")
	assert.NotContains(t, joined, "CREATE TRIGGER", "reattaching a trigger would lock its table")
	assert.NotContains(t, joined, "CREATE OR REPLACE FUNCTION")
}

func TestV46Migration_TagsDefaultIsNotVolatile(t *testing.T) {
	// A volatile default would rewrite the table under the ACCESS EXCLUSIVE lock;
	// an array literal is a non-volatile constant, so the ALTER stays a catalog change.
	for _, statement := range v46WorkspaceStatements() {
		if strings.HasPrefix(statement, "ALTER TABLE") && strings.Contains(statement, "tags") {
			assert.Contains(t, statement, "DEFAULT '{}'")
		}
	}
}

func TestV46Migration_UpdateWorkspaceStopsOnError(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	statements := v46WorkspaceStatements()
	mock.ExpectExec(regexp.QuoteMeta(statements[0])).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(statements[1])).WillReturnError(errors.New("boom"))

	err = (&V46Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ws1")
	require.NoError(t, mock.ExpectationsWereMet())
}
