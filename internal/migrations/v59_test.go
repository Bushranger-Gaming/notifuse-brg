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

func TestV59Migration_Metadata(t *testing.T) {
	m := &V59Migration{}
	assert.Equal(t, 59.0, m.GetMajorVersion())
	assert.False(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	assert.NoError(t, m.UpdateSystem(context.Background(), &config.Config{}, nil))
	migration, ok := GetRegisteredMigration(59.0)
	require.True(t, ok)
	assert.IsType(t, &V59Migration{}, migration)
}

// A minor bump above 59.0 changes no schema and must not fail this, so it pins a floor.
func TestV59Migration_IsReachableFromTheCodeVersion(t *testing.T) {
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, codeVersion, 59.0, "config.VERSION is %q: v59 is above it and never runs", config.VERSION)
}

func TestV59Migration_RunsWhatAFreshWorkspaceGets(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	statements := schema.EmailValidationLaneRestDefinitions()
	require.NotEmpty(t, statements)
	for _, statement := range statements {
		assert.Regexp(t, `^ALTER TABLE email_validation_(state|lane_checks) ADD COLUMN IF NOT EXISTS `, statement, "safe to run twice, and it writes no row")
		mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
	}
	require.NoError(t, (&V59Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())

	sentinel := errors.New("no room")
	mock.ExpectExec(regexp.QuoteMeta(statements[0])).WillReturnError(sentinel)
	err = (&V59Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
	require.ErrorIs(t, err, sentinel)
	assert.ErrorContains(t, err, "v59")
}

// The mail-server lane's columns are part of v58 itself (not released yet, both go out in one release): the stop's
// columns a second time with the prefix mail_, in the same statements a new database runs, each safe to run twice.
func TestV58Migration_HoldsTheMailServerLanesColumnsToo(t *testing.T) {
	statements := schema.EmailValidationLaneRestDefinitions()
	text := ""
	for _, statement := range statements {
		text += statement + "\n"
		assert.Regexp(t, `^ALTER TABLE email_validation_(state|lane_checks) ADD COLUMN IF NOT EXISTS `, statement)
	}
	for _, column := range []string{"mail_stopped ", "mail_stopped_at", "mail_stopped_silent", "mail_stopped_of", "mail_stopped_window",
		"mail_a_silent", "mail_a_of", "mail_b_silent", "mail_b_of", "mail_restarted_at", "mail_restarted_by", "mail_restart_reason",
		"mail_since_check_id", "mail_rest_until", "mail_rest_hours", "mail_second_asked", "mail_second_answered", "mail_stop_reason", "web_stop_reason",
		"mail_control_at", "mail_control_state", "mail_control_since", "mail_control_check_id", "mail_control_wanted",
		"mail_invalid_streak", "mail_confirm_asked_at"} {
		assert.Contains(t, text, "ADD COLUMN IF NOT EXISTS "+column, column)
	}
	assert.NotContains(t, text, "CREATE TABLE", "no new table")
	assert.NotContains(t, text, "DROP", "nothing is dropped")
	m := &V58Migration{}
	assert.Equal(t, 58.0, m.GetMajorVersion(), "no new version")
}
