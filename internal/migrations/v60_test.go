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

func TestV60Migration_Metadata(t *testing.T) {
	m := &V60Migration{}
	assert.Equal(t, 60.0, m.GetMajorVersion())
	assert.False(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	assert.NoError(t, m.UpdateSystem(context.Background(), &config.Config{}, nil))
	migration, ok := GetRegisteredMigration(60.0)
	require.True(t, ok)
	assert.IsType(t, &V60Migration{}, migration)
}

// A minor bump above 60.0 changes no schema and must not fail this, so it pins a floor.
func TestV60Migration_IsReachableFromTheCodeVersion(t *testing.T) {
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, codeVersion, 60.0, "config.VERSION is %q: v60 is above it and never runs", config.VERSION)
}

func TestV60Migration_RunsWhatAFreshWorkspaceGets(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	statements := schema.EmailValidationMailServerDefinitions()
	require.NotEmpty(t, statements)
	for _, statement := range statements {
		assert.Regexp(t, `^ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS `, statement, "safe to run twice, and it writes no row")
		mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
	}
	require.NoError(t, (&V60Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())

	sentinel := errors.New("no room")
	mock.ExpectExec(regexp.QuoteMeta(statements[0])).WillReturnError(sentinel)
	err = (&V60Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
	require.ErrorIs(t, err, sentinel)
	assert.ErrorContains(t, err, "v60")
}

// v59's columns stay v59's: the rest of the browser lane, and nothing of the mail server's.
func TestV60Migration_LeavesV59WithItsOwnColumns(t *testing.T) {
	text := ""
	for _, statement := range schema.EmailValidationLaneRestDefinitions() {
		text += statement + "\n"
	}
	assert.NotRegexp(t, `ADD COLUMN IF NOT EXISTS mail_`, text)
	assert.NotContains(t, text, "web_stop_reason")
}

// The mail-server lane's columns are v60's: the stop's
// columns a second time with the prefix mail_, in the same statements a new database runs, each safe to run twice.
func TestV60Migration_HoldsTheMailServerLanesColumnsToo(t *testing.T) {
	statements := schema.EmailValidationMailServerDefinitions()
	text := ""
	for _, statement := range statements {
		text += statement + "\n"
		assert.Regexp(t, `^ALTER TABLE email_validation_(state|lane_checks) ADD COLUMN IF NOT EXISTS `, statement)
	}
	for _, column := range []string{"mail_stopped ", "mail_stopped_at", "mail_stopped_silent", "mail_stopped_of", "mail_stopped_window",
		"mail_a_silent", "mail_a_of", "mail_b_silent", "mail_b_of", "mail_restarted_at", "mail_restarted_by", "mail_restart_reason",
		"mail_since_check_id", "mail_rest_until", "mail_rest_hours", "mail_second_asked", "mail_second_answered", "mail_stop_reason", "web_stop_reason",
		"mail_control_at", "mail_control_state", "mail_control_since", "mail_control_check_id", "mail_control_wanted",
		"mail_invalid_streak", "mail_confirm_asked_at",
		"mail_hotmail_control_at", "mail_hotmail_control_state", "mail_hotmail_control_check_id", "mail_hotmail_control_wanted", "mail_hotmail_control_accepted",
		"mail_hotmail_control_rested", "mail_hotmail_control_unreliable_at", "mail_hotmail_control_unreliable_check_id", "mail_control_rested", "mail_control_failed",
		"mail_control_unreliable_at", "mail_control_unreliable_check_id"} {
		assert.Contains(t, text, "ADD COLUMN IF NOT EXISTS "+column, column)
	}
	assert.NotContains(t, text, "CREATE TABLE", "no new table")
	assert.NotContains(t, text, "DROP", "nothing is dropped")
	m := &V60Migration{}
	assert.Equal(t, 60.0, m.GetMajorVersion())
}
