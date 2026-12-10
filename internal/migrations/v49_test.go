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

func TestV49Migration_Metadata(t *testing.T) {
	m := &V49Migration{}
	assert.Equal(t, 49.0, m.GetMajorVersion())
	assert.False(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	assert.NoError(t, m.UpdateSystem(context.Background(), &config.Config{}, nil))
}

func TestV49Migration_IsRegistered(t *testing.T) {
	migration, ok := GetRegisteredMigration(49.0)
	require.True(t, ok)
	assert.IsType(t, &V49Migration{}, migration)
}

func TestV49Migration_IsWhatLetsTheStampReachFortyNine(t *testing.T) {
	var selected []float64
	for _, m := range GetRegisteredMigrations() {
		if v := m.GetMajorVersion(); v > 48.0 && v <= 49.0 {
			selected = append(selected, v)
		}
	}
	assert.Equal(t, []float64{49.0}, selected)
}

// The code version has to reach v49 or the dispatcher never runs it. A minor bump above 49.0
// (49.1, 49.2, ...) changes no schema and must not fail this, so it pins a floor, not the literal.
func TestV49Migration_IsReachableFromTheCodeVersion(t *testing.T) {
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, codeVersion, 49.0, "config.VERSION is %q: v49 is above it and never runs", config.VERSION)
}

// The statement the migration runs is the one internal/database/init.go gives a fresh
// workspace: TestInitializeWorkspaceDatabase_MessageHistorySentAtIndex in internal/database
// pins the same literal from the other side, so the two cannot drift apart.
func TestV49Migration_MatchesTheFreshInstallStatement(t *testing.T) {
	require.Len(t, v49WorkspaceStatements(), 1)
	assert.Equal(t,
		"CREATE INDEX IF NOT EXISTS idx_message_history_sent_at_id ON message_history(sent_at DESC, id DESC)",
		v49WorkspaceStatements()[0])
}

func TestV49Migration_UpdateWorkspaceRunsEveryStatement(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	for _, statement := range v49WorkspaceStatements() {
		mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
	}

	require.NoError(t, (&V49Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestV49Migration_CreatesTheIndexIdempotently(t *testing.T) {
	joined := strings.Join(v49WorkspaceStatements(), "\n")
	assert.Contains(t, joined, "CREATE INDEX IF NOT EXISTS idx_message_history_sent_at_id", "the migration must be idempotent")
	assert.Contains(t, joined, "ON message_history(sent_at DESC, id DESC)", "the index covers the sent_at range bounds in the order the statements filter them")
	// Nothing else is touched: no existing table is altered, so no lock is taken on a busy one
	assert.NotContains(t, joined, "ALTER TABLE")
	assert.NotContains(t, joined, "CREATE TRIGGER")
	assert.NotContains(t, joined, "CREATE OR REPLACE FUNCTION")
}

func TestV49Migration_UpdateWorkspaceStopsOnError(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	statements := v49WorkspaceStatements()
	mock.ExpectExec(regexp.QuoteMeta(statements[0])).WillReturnError(errors.New("boom"))

	err = (&V49Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ws1")
	require.NoError(t, mock.ExpectationsWereMet())
}
