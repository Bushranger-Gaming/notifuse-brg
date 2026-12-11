package repository

import (
	"context"
	"database/sql/driver"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newContactCheckRepo(t *testing.T) (domain.ContactRepository, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, cleanup := setupMockDB(t)
	t.Cleanup(cleanup)
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	workspaces := mocks.NewMockWorkspaceRepository(ctrl)
	workspaces.EXPECT().GetConnection(gomock.Any(), "ws1").Return(db, nil).AnyTimes()
	return NewContactRepository(workspaces), mock
}

// The check result columns are written only through SaveEmailChecks. They are read by the two
// reads the API answers with, and they are not insert columns: an upsert never touches them, so a
// caller's contact payload cannot set them and a re-import cannot wipe them.
func TestContactColumns_TheCheckResultIsReadButNeverInserted(t *testing.T) {
	assert.Equal(t,
		[]string{"c.email_check_status", "c.email_check_reason", "c.email_check_source", "c.email_check_at"},
		contactReadColumnsWithPrefix("c")[len(contactColumns):])

	for _, column := range contactCheckColumns {
		assert.NotContains(t, contactColumns, column, "the shared column list feeds the inserts")
		assert.NotContains(t, contactInsertColumnList, column)
		assert.NotContains(t, contactInsertColumns, column)
	}

	values, err := contactInsertArgs(&domain.Contact{Email: "a@example.com", EmailCheckStatus: "valid"}, time.Now())
	require.NoError(t, err)
	assert.Len(t, values, contactInsertFieldCount, "a status on the contact struct adds no insert value")

	update, err := contactUpdateMap(&domain.Contact{Email: "a@example.com", EmailCheckStatus: "valid"})
	require.NoError(t, err)
	for _, column := range contactCheckColumns {
		assert.NotContains(t, update, column)
	}
}

func TestScanContactWithEmailCheck(t *testing.T) {
	now := time.Date(2026, 12, 10, 9, 30, 0, 0, time.UTC)
	base := func() []driver.Value { return contactRowValues("a@example.com", now) }

	t.Run("reads the four check columns after the contact", func(t *testing.T) {
		db, mock, cleanup := setupMockDB(t)
		defer cleanup()
		cols := append(append([]string{}, contactColumns...), contactCheckColumns...)
		mock.ExpectQuery(`SELECT`).WillReturnRows(sqlmock.NewRows(cols).AddRow(append(base(), "risky", "role", "import_rules", now)...))

		rows, err := db.Query(`SELECT 1`)
		require.NoError(t, err)
		defer rows.Close()
		require.True(t, rows.Next())
		contact, err := scanContactWithEmailCheck(rows)

		require.NoError(t, err)
		assert.Equal(t, "a@example.com", contact.Email)
		assert.Equal(t, "risky", contact.EmailCheckStatus)
		assert.Equal(t, "role", contact.EmailCheckReason)
		assert.Equal(t, "import_rules", contact.EmailCheckSource)
		require.NotNil(t, contact.EmailCheckAt)
		assert.True(t, now.Equal(*contact.EmailCheckAt))
	})

	t.Run("a contact never checked has the unchecked status and no reason, source or date", func(t *testing.T) {
		db, mock, cleanup := setupMockDB(t)
		defer cleanup()
		cols := append(append([]string{}, contactColumns...), contactCheckColumns...)
		mock.ExpectQuery(`SELECT`).WillReturnRows(sqlmock.NewRows(cols).AddRow(append(base(), "unchecked", nil, nil, nil)...))

		rows, err := db.Query(`SELECT 1`)
		require.NoError(t, err)
		defer rows.Close()
		require.True(t, rows.Next())
		contact, err := scanContactWithEmailCheck(rows)

		require.NoError(t, err)
		assert.Equal(t, "unchecked", contact.EmailCheckStatus)
		assert.Empty(t, contact.EmailCheckReason)
		assert.Empty(t, contact.EmailCheckSource)
		assert.Nil(t, contact.EmailCheckAt)
	})
}

func TestContactRepository_DeliveredEmails(t *testing.T) {
	ctx := context.Background()

	t.Run("asks once, with one EXISTS per address that stops at the first delivered message", func(t *testing.T) {
		repo, mock := newContactCheckRepo(t)
		mock.ExpectQuery(`SELECT e FROM unnest\(\$1::text\[\]\) AS e\s+WHERE EXISTS \(SELECT 1 FROM message_history m WHERE m\.contact_email = e AND m\.delivered_at IS NOT NULL\)`).
			WithArgs(sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"e"}).AddRow("known@example.com"))

		got, err := repo.DeliveredEmails(ctx, "ws1", []string{"known@example.com", "new@example.com"})

		require.NoError(t, err)
		assert.Equal(t, map[string]bool{"known@example.com": true}, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("no addresses asks nothing", func(t *testing.T) {
		repo, mock := newContactCheckRepo(t)

		got, err := repo.DeliveredEmails(ctx, "ws1", nil)

		require.NoError(t, err)
		assert.Empty(t, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("errors are returned", func(t *testing.T) {
		repo, mock := newContactCheckRepo(t)
		mock.ExpectQuery(`FROM unnest`).WillReturnError(errors.New("boom"))
		_, err := repo.DeliveredEmails(ctx, "ws1", []string{"a@example.com"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to read delivered addresses")

		repo, mock = newContactCheckRepo(t)
		mock.ExpectQuery(`FROM unnest`).WillReturnRows(sqlmock.NewRows([]string{"e", "x"}).AddRow("a@example.com", "x"))
		_, err = repo.DeliveredEmails(ctx, "ws1", []string{"a@example.com"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to scan delivered address")
	})
}

func TestContactRepository_SaveEmailChecks(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)

	t.Run("one statement writes every result, and a validator's result is only replaced by an invalid one", func(t *testing.T) {
		repo, mock := newContactCheckRepo(t)
		mock.ExpectExec(`UPDATE contacts c\s+SET email_check_status = v\.status,\s+email_check_reason = NULLIF\(v\.reason, ''\),\s+email_check_source = NULLIF\(v\.source, ''\),\s+email_check_at = v\.at\s+FROM unnest\(\$1::text\[\], \$2::text\[\], \$3::text\[\], \$4::text\[\], \$5::timestamptz\[\]\) AS v\(email, status, reason, source, at\)\s+WHERE c\.email = v\.email\s+AND \(v\.status = 'invalid'\s+OR c\.email_check_source IS NULL\s+OR c\.email_check_source NOT IN \('unione_validation', 'bouncezero'\)\)`).
			WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 2))

		err := repo.SaveEmailChecks(ctx, "ws1", []domain.EmailCheckWrite{
			{Email: "a@example.com", Status: "valid", Source: "delivery_history", At: at},
			{Email: "b@gmial.com", Status: "invalid", Reason: "typo_domain", Source: "import_rules", At: at},
		})

		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("nothing to save runs nothing", func(t *testing.T) {
		repo, mock := newContactCheckRepo(t)

		require.NoError(t, repo.SaveEmailChecks(ctx, "ws1", nil))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("an error is returned", func(t *testing.T) {
		repo, mock := newContactCheckRepo(t)
		mock.ExpectExec(`UPDATE contacts c`).WillReturnError(errors.New("deadlock"))

		err := repo.SaveEmailChecks(ctx, "ws1", []domain.EmailCheckWrite{{Email: "a@example.com", Status: "valid", At: at}})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to store email check results")
	})
}
