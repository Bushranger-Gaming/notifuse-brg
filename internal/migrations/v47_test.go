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

func TestV47Migration_Metadata(t *testing.T) {
	m := &V47Migration{}
	assert.Equal(t, 47.0, m.GetMajorVersion())
	assert.False(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	assert.NoError(t, m.UpdateSystem(context.Background(), &config.Config{}, nil))
}

func TestV47Migration_IsRegistered(t *testing.T) {
	migration, ok := GetRegisteredMigration(47.0)
	require.True(t, ok)
	assert.IsType(t, &V47Migration{}, migration)
}

// A workspace that existed before 42 still has message_history_status_trigger and its
// function, which fires after apply_message_status_to_contact_lists(): the migration
// guards both, or the second would bounce the opt-out the first declined to touch.
func TestV47Migration_GuardsBothStatusFunctionsOfAnOlderWorkspace(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mock.ExpectExec(regexp.QuoteMeta(schema.ApplyMessageStatusToContactListsFunction())).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta(v47LegacyStatusFunctionExists)).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectExec(regexp.QuoteMeta(v47LegacyStatusFunction)).WillReturnResult(sqlmock.NewResult(0, 0))

	require.NoError(t, (&V47Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())
}

// A workspace created at 42 or later never had the old function; the migration must not
// create an orphan next to it.
func TestV47Migration_DoesNotCreateTheOldFunctionOnANewerWorkspace(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mock.ExpectExec(regexp.QuoteMeta(schema.ApplyMessageStatusToContactListsFunction())).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta(v47LegacyStatusFunctionExists)).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))

	require.NoError(t, (&V47Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestV47Migration_NamesTheWorkspaceOnError(t *testing.T) {
	sentinel := errors.New("boom")

	t.Run("status function", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()
		mock.ExpectExec("CREATE OR REPLACE FUNCTION apply_message_status_to_contact_lists").WillReturnError(sentinel)

		err = (&V47Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
		require.ErrorIs(t, err, sentinel)
		assert.Contains(t, err.Error(), "ws1")
	})

	t.Run("existence check", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()
		mock.ExpectExec("CREATE OR REPLACE FUNCTION apply_message_status_to_contact_lists").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery("FROM pg_proc").WillReturnError(sentinel)

		err = (&V47Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
		require.ErrorIs(t, err, sentinel)
		assert.Contains(t, err.Error(), "ws1")
	})

	t.Run("old function", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()
		mock.ExpectExec("CREATE OR REPLACE FUNCTION apply_message_status_to_contact_lists").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery("FROM pg_proc").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectExec("CREATE OR REPLACE FUNCTION update_contact_lists_on_status_change").WillReturnError(sentinel)

		err = (&V47Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
		require.ErrorIs(t, err, sentinel)
		assert.Contains(t, err.Error(), "ws1")
	})
}

// The old function keeps v17's shape (it only updates an existing row, on the message's
// list) and takes the 47 rule: a bounce turns an active or a pending row into bounced, a
// complaint leaves an unsubscribed row alone. A trigger is neither dropped nor created.
func TestV47Migration_OldFunctionFollowsTheNewRule(t *testing.T) {
	body := strings.Join(strings.Fields(v47LegacyStatusFunction), " ")

	assert.Contains(t, body, "SET status = 'bounced', updated_at = NEW.bounced_at WHERE email = NEW.contact_email AND list_id = NEW.list_id AND status IN ('active', 'pending');")
	assert.Contains(t, body, "SET status = 'complained', updated_at = NEW.complained_at WHERE email = NEW.contact_email AND list_id = NEW.list_id AND status NOT IN ('complained', 'unsubscribed');")
	assert.NotContains(t, body, "status NOT IN ('complained', 'bounced')", "the v17 guard let a bounce overwrite an opt-out")
	assert.NotContains(t, body, "INSERT", "the old function only updates an existing row")
	assert.NotContains(t, body, "CREATE TRIGGER")
	assert.NotContains(t, body, "DROP TRIGGER")
}
