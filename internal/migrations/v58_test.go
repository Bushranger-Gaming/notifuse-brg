package migrations

import (
	"context"
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

func TestV58Migration_Metadata(t *testing.T) {
	m := &V58Migration{}
	assert.Equal(t, 58.0, m.GetMajorVersion())
	assert.False(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	assert.NoError(t, m.UpdateSystem(context.Background(), &config.Config{}, nil))
	migration, ok := GetRegisteredMigration(58.0)
	require.True(t, ok)
	assert.IsType(t, &V58Migration{}, migration)
}

// A minor bump above 58.0 changes no schema and must not fail this, so it pins a floor.
func TestV58Migration_IsReachableFromTheCodeVersion(t *testing.T) {
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, codeVersion, 58.0, "config.VERSION is %q: v58 is above it and never runs", config.VERSION)
}

func TestV58Migration_RunsWhatAFreshWorkspaceGets(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	statements := schema.EmailValidationLaneRestDefinitions()
	require.NotEmpty(t, statements)
	for _, statement := range statements {
		assert.Regexp(t, `^ALTER TABLE email_validation_(state|lane_checks) ADD COLUMN IF NOT EXISTS `, statement, "safe to run twice, and it writes no row")
		mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
	}
	require.NoError(t, (&V58Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())

	sentinel := errors.New("no room")
	mock.ExpectExec(regexp.QuoteMeta(statements[0])).WillReturnError(sentinel)
	err = (&V58Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
	require.ErrorIs(t, err, sentinel)
	assert.ErrorContains(t, err, "v58")
}
