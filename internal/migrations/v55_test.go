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

func TestV55Migration_Metadata(t *testing.T) {
	m := &V55Migration{}
	assert.Equal(t, 55.0, m.GetMajorVersion())
	assert.False(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	assert.NoError(t, m.UpdateSystem(context.Background(), &config.Config{}, nil))
}

func TestV55Migration_IsRegistered(t *testing.T) {
	migration, ok := GetRegisteredMigration(55.0)
	require.True(t, ok)
	assert.IsType(t, &V55Migration{}, migration)
}

// A minor bump above 55.0 changes no schema and must not fail this, so it pins a floor.
func TestV55Migration_IsReachableFromTheCodeVersion(t *testing.T) {
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, codeVersion, 55.0, "config.VERSION is %q: v55 is above it and never runs", config.VERSION)
}

// The migration runs the statements internal/database/init.go gives a fresh workspace.
func TestV55Migration_RunsTheSharedDefinitions(t *testing.T) {
	assert.Equal(t, schema.EmailValidationTableDefinitions(), v55WorkspaceStatements())
}

func TestV55Migration_UpdateWorkspaceRunsEveryStatement(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	statements := v55WorkspaceStatements()
	require.NotEmpty(t, statements)
	for _, statement := range statements {
		mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
	}

	require.NoError(t, (&V55Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestV55Migration_IsIdempotentAndTouchesNothingThatExists(t *testing.T) {
	statements := v55WorkspaceStatements()
	joined := strings.Join(statements, "\n")
	for _, statement := range statements {
		assert.Regexp(t, `IF NOT EXISTS|IF EXISTS|ON CONFLICT`, statement, "every statement must be safe to run twice: %s", statement)
	}
	for _, table := range []string{"email_validation_jobs", "email_validation_rows", "email_validation_state", "email_validation_daily"} {
		assert.Contains(t, joined, "CREATE TABLE IF NOT EXISTS "+table)
	}
	// The polled queries rest on these partial indexes: the claims of each kind of work, the live
	// feed and the duplicate check.
	for _, index := range []string{"idx_email_validation_rows_staged_order", "idx_email_validation_rows_probe_order", "idx_email_validation_rows_approved_order", "idx_email_validation_rows_job_order", "idx_email_validation_rows_feed", "idx_email_validation_rows_hold", "idx_email_validation_rows_answers"} {
		assert.Contains(t, joined, "CREATE INDEX IF NOT EXISTS "+index)
	}
	// No table that existed before v55 is touched, and no trigger function is regenerated: an
	// ALTER may only add a column of the pipeline's OWN tables (v55 never shipped, so its
	// columns are part of v55 itself, added this way so an earlier state of this branch and a
	// fresh install end identical).
	// The one thing v55 drops is its own earlier id-ordered indexes (replaced by file-order ones).
	assert.NotContains(t, joined, "CREATE TRIGGER")
	assert.NotContains(t, joined, "CREATE OR REPLACE FUNCTION")
	for _, statement := range statements {
		if strings.HasPrefix(statement, "DO $$") {
			// The one guarded block replaces the rows' own state CHECK of an earlier state of this branch.
			assert.Regexp(t, `^DO \$\$ BEGIN\s+IF EXISTS \(SELECT 1 FROM pg_constraint WHERE conname = 'email_validation_rows_state_check'`, statement)
			assert.NotContains(t, statement, "DROP TABLE")
			continue
		}
		if strings.Contains(statement, "DROP ") {
			assert.Regexp(t, `^DROP INDEX IF EXISTS idx_email_validation_rows_(staged|probe|approved|email|email_held|email_hold|decided)$`, statement, "only an earlier index of the pipeline's own rows may be dropped")
		}
	}
	for _, statement := range statements {
		if strings.HasPrefix(statement, "ALTER TABLE ") {
			assert.Regexp(t, `^ALTER TABLE email_validation_(rows|jobs|state|lane_checks) ADD COLUMN IF NOT EXISTS`, statement,
				"only the pipeline's own tables gain columns, additively: %s", statement)
		}
	}
}

func TestV55Migration_UpdateWorkspaceStopsOnError(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	statements := v55WorkspaceStatements()
	mock.ExpectExec(regexp.QuoteMeta(statements[0])).WillReturnError(errors.New("boom"))

	err = (&V55Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ws1")
	require.NoError(t, mock.ExpectationsWereMet())
}
