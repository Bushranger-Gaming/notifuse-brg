package migrations

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

func TestV57Migration_Metadata(t *testing.T) {
	m := &V57Migration{}
	assert.Equal(t, 57.0, m.GetMajorVersion())
	assert.False(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	assert.NoError(t, m.UpdateSystem(context.Background(), &config.Config{}, nil))
}

func TestV57Migration_IsRegistered(t *testing.T) {
	migration, ok := GetRegisteredMigration(57.0)
	require.True(t, ok)
	assert.IsType(t, &V57Migration{}, migration)
}

// A minor bump above 57.0 changes no schema and must not fail this, so it pins a floor.
func TestV57Migration_IsReachableFromTheCodeVersion(t *testing.T) {
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, codeVersion, 57.0, "config.VERSION is %q: v57 is above it and never runs", config.VERSION)
}

// The table the migration creates is the one a fresh workspace gets.
func TestV57Migration_RunsTheSharedDefinitions(t *testing.T) {
	assert.Equal(t, append(schema.NightPausesTableDefinitions(), schema.NightPauseWelcomeFlowsSQL), v57WorkspaceStatements())
}

func TestV57Migration_UpdateWorkspaceRunsEveryStatement(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	statements := v57WorkspaceStatements()
	require.NotEmpty(t, statements)
	for _, statement := range statements {
		mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
	}

	require.NoError(t, (&V57Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestV57Migration_IsIdempotent(t *testing.T) {
	for _, statement := range v57WorkspaceStatements() {
		assert.Regexp(t, `IF NOT EXISTS|ON CONFLICT`, statement, "every statement must be safe to run twice: %s", statement)
	}
	joined := strings.Join(v57WorkspaceStatements(), "\n")
	assert.Contains(t, joined, "CREATE TABLE IF NOT EXISTS night_pauses")
}

// The welcome rows read the automations of the workspace itself: not deleted, and the
// category compared trimmed and in lower case, so 'Welcome', ' welcome ' and 'WELCOME' all
// match and nothing else does.
func TestV57Migration_WelcomeFlowsAreTheTrimmedLowerCaseCategory(t *testing.T) {
	assert.Contains(t, schema.NightPauseWelcomeFlowsSQL, "LOWER(BTRIM(COALESCE(category, ''))) = 'welcome'")
	assert.Contains(t, schema.NightPauseWelcomeFlowsSQL, "deleted_at IS NULL")
	assert.Contains(t, schema.NightPauseWelcomeFlowsSQL, "ON CONFLICT DO NOTHING")
}
