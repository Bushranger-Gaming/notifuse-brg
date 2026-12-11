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
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

func TestV51Migration_Metadata(t *testing.T) {
	m := &V51Migration{}
	assert.Equal(t, 51.0, m.GetMajorVersion())
	assert.False(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	assert.NoError(t, m.UpdateSystem(context.Background(), &config.Config{}, nil))
}

func TestV51Migration_IsRegistered(t *testing.T) {
	migration, ok := GetRegisteredMigration(51.0)
	require.True(t, ok)
	assert.IsType(t, &V51Migration{}, migration)
}

func TestV51Migration_IsWhatLetsTheStampReachFiftyOne(t *testing.T) {
	var selected []float64
	for _, m := range GetRegisteredMigrations() {
		if v := m.GetMajorVersion(); v > 50.0 && v <= 51.0 {
			selected = append(selected, v)
		}
	}
	assert.Equal(t, []float64{51.0}, selected)
}

// A minor bump above 51.0 changes no schema and must not fail this, so it pins a floor.
func TestV51Migration_IsReachableFromTheCodeVersion(t *testing.T) {
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, codeVersion, 51.0, "config.VERSION is %q: v51 is above it and never runs", config.VERSION)
}

// The migration runs the statements internal/database/init.go gives a fresh workspace: both call
// schema.EmailCheckTableDefinitions, and the workspace group in init.go is pinned from its side in
// internal/database.
func TestV51Migration_RunsTheSharedDefinitions(t *testing.T) {
	assert.Equal(t, schema.EmailCheckTableDefinitions(), v51WorkspaceStatements())
}

func TestV51Migration_UpdateWorkspaceRunsEveryStatement(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	statements := v51WorkspaceStatements()
	require.NotEmpty(t, statements)
	for _, statement := range statements {
		mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
	}

	require.NoError(t, (&V51Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestV51Migration_IsIdempotentAndTouchesNoTrigger(t *testing.T) {
	joined := strings.Join(v51WorkspaceStatements(), "\n")
	for _, statement := range v51WorkspaceStatements() {
		assert.Regexp(t, `IF NOT EXISTS`, statement, "every statement must be safe to run twice: %s", statement)
	}
	assert.Contains(t, joined, "CREATE TABLE IF NOT EXISTS email_suppressions")
	assert.Contains(t, joined, "CREATE TABLE IF NOT EXISTS email_suppression_lifts")
	for _, column := range []string{"email_check_status", "email_check_reason", "email_check_source", "email_check_at"} {
		assert.Contains(t, joined, "ADD COLUMN IF NOT EXISTS "+column)
	}
	// A constant default is added without rewriting contacts; a CHECK on the new column would scan it
	// under an exclusive lock.
	assert.Contains(t, joined, "email_check_status VARCHAR(20) NOT NULL DEFAULT 'unchecked'")
	assert.NotContains(t, joined, "ADD COLUMN IF NOT EXISTS email_check_status VARCHAR(20) NOT NULL DEFAULT 'unchecked' CHECK")
	// The partial index serves GetBySourceAndContact: its predicate is the literal the query asks for.
	assert.Contains(t, joined, "CREATE INDEX IF NOT EXISTS idx_email_queue_automation_contact ON email_queue (source_id, contact_email) WHERE source_type = 'automation'")
	// No trigger function is regenerated and no existing column is dropped or renamed.
	assert.NotContains(t, joined, "CREATE TRIGGER")
	assert.NotContains(t, joined, "CREATE OR REPLACE FUNCTION")
	assert.NotContains(t, joined, "DROP ")
	assert.NotContains(t, joined, "RENAME")
}

func TestV51Migration_UpdateWorkspaceStopsOnError(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	statements := v51WorkspaceStatements()
	mock.ExpectExec(regexp.QuoteMeta(statements[0])).WillReturnError(errors.New("boom"))

	err = (&V51Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ws1")
	require.NoError(t, mock.ExpectationsWereMet())
}
