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

func TestV53Migration_Metadata(t *testing.T) {
	m := &V53Migration{}
	assert.Equal(t, 53.0, m.GetMajorVersion())
	assert.False(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	assert.NoError(t, m.UpdateSystem(context.Background(), &config.Config{}, nil))
}

func TestV53Migration_IsRegistered(t *testing.T) {
	migration, ok := GetRegisteredMigration(53.0)
	require.True(t, ok)
	assert.IsType(t, &V53Migration{}, migration)
}

// Nothing else may claim a version above 52 and up to 53: a second claim on either would
// silently overwrite in the registry's map.
func TestV53Migration_IsTheOnlyClaimAboveFiftyTwo(t *testing.T) {
	var selected []float64
	for _, m := range GetRegisteredMigrations() {
		if v := m.GetMajorVersion(); v > 52.0 && v <= 53.0 {
			selected = append(selected, v)
		}
	}
	assert.Equal(t, []float64{53.0}, selected)
}

// The code version has to reach v53 or the dispatcher never runs it; a minor bump above
// 53.0 changes no schema and must not fail this, so it pins a floor, not the literal.
func TestV53Migration_IsReachableFromTheCodeVersion(t *testing.T) {
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, codeVersion, 53.0, "config.VERSION is %q: v53 is above it and never runs", config.VERSION)
}

// A workspace that existed before 42 still has message_history_status_trigger and its
// function, which fires after apply_message_status_to_contact_lists(): the migration makes
// both class-aware, or the second would bounce the list the first declined to touch. The
// helper function is installed before the function that calls it.
func TestV53Migration_MakesBothStatusFunctionsClassAwareOnAnOlderWorkspace(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mock.ExpectExec(regexp.QuoteMeta(schema.RecordEmailSuppressionFunction())).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(schema.ApplyMessageStatusToContactListsFunction())).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta(v53LegacyStatusFunctionExists)).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectExec(regexp.QuoteMeta(v53LegacyStatusFunction)).WillReturnResult(sqlmock.NewResult(0, 0))

	require.NoError(t, (&V53Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())
}

// A workspace created at 42 or later never had the old function; the migration must not
// create an orphan next to it.
func TestV53Migration_DoesNotCreateTheOldFunctionOnANewerWorkspace(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mock.ExpectExec(regexp.QuoteMeta(schema.RecordEmailSuppressionFunction())).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(schema.ApplyMessageStatusToContactListsFunction())).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta(v53LegacyStatusFunctionExists)).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))

	require.NoError(t, (&V53Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestV53Migration_NamesTheWorkspaceOnError(t *testing.T) {
	sentinel := errors.New("boom")

	t.Run("helper function", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()
		mock.ExpectExec("CREATE OR REPLACE FUNCTION record_email_suppression").WillReturnError(sentinel)

		err = (&V53Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
		require.ErrorIs(t, err, sentinel)
		assert.Contains(t, err.Error(), "ws1")
	})

	t.Run("status function", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()
		mock.ExpectExec("CREATE OR REPLACE FUNCTION record_email_suppression").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec("CREATE OR REPLACE FUNCTION apply_message_status_to_contact_lists").WillReturnError(sentinel)

		err = (&V53Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
		require.ErrorIs(t, err, sentinel)
		assert.Contains(t, err.Error(), "ws1")
	})

	t.Run("existence check", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()
		mock.ExpectExec("CREATE OR REPLACE FUNCTION record_email_suppression").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec("CREATE OR REPLACE FUNCTION apply_message_status_to_contact_lists").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery("FROM pg_proc").WillReturnError(sentinel)

		err = (&V53Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
		require.ErrorIs(t, err, sentinel)
		assert.Contains(t, err.Error(), "ws1")
	})

	t.Run("old function", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()
		mock.ExpectExec("CREATE OR REPLACE FUNCTION record_email_suppression").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec("CREATE OR REPLACE FUNCTION apply_message_status_to_contact_lists").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery("FROM pg_proc").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectExec("CREATE OR REPLACE FUNCTION update_contact_lists_on_status_change").WillReturnError(sentinel)

		err = (&V53Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
		require.ErrorIs(t, err, sentinel)
		assert.Contains(t, err.Error(), "ws1")
	})
}

// The old function keeps v47's shape (it only updates an existing row, on the message's
// list, with the 47 guards) and takes the writer's say for a hard bounce: with the setting
// 'off' it changes no list. A trigger is neither dropped nor created.
func TestV53Migration_OldFunctionReadsTheWritersSay(t *testing.T) {
	body := strings.Join(strings.Fields(v53LegacyStatusFunction), " ")

	assert.Contains(t, body, "COALESCE(NULLIF(current_setting('notifuse.bounce_suppresses', true), ''), 'on') <> 'off'")
	assert.Contains(t, body, "SET status = 'bounced', updated_at = NEW.bounced_at WHERE email = NEW.contact_email AND list_id = NEW.list_id AND status IN ('active', 'pending');")
	assert.Contains(t, body, "SET status = 'complained', updated_at = NEW.complained_at WHERE email = NEW.contact_email AND list_id = NEW.list_id AND status NOT IN ('complained', 'unsubscribed');")
	assert.NotContains(t, body, "INSERT", "the old function only updates an existing row")
	assert.NotContains(t, body, "CREATE TRIGGER")
	assert.NotContains(t, body, "DROP TRIGGER")

	// The setting is checked on the bounce half only: a complaint always suppresses.
	complaint := strings.Index(body, "IF NEW.complained_at IS NOT NULL")
	bounce := strings.Index(body, "IF NEW.bounced_at IS NOT NULL")
	setting := strings.Index(body, "notifuse.bounce_suppresses")
	require.NotEqual(t, -1, complaint)
	require.NotEqual(t, -1, bounce)
	assert.Less(t, bounce, setting, "the setting is read in the bounce half")
	assert.Less(t, complaint, bounce)
}
