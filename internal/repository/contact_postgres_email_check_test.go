package repository

import (
	"context"
	"database/sql"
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

// The check result columns are written only with the contact, by the checked upserts. They are read by the two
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

// checkUpdateStatement is the one statement that stores check results; the checked upserts run it
// in the transaction of the contacts, after them and before the commit.
const checkUpdateStatement = `UPDATE contacts c\s+SET email_check_status = v\.status,\s+email_check_reason = NULLIF\(v\.reason, ''\),\s+email_check_source = NULLIF\(v\.source, ''\),\s+email_check_at = v\.at\s+FROM unnest\(\$1::text\[\], \$2::text\[\], \$3::text\[\], \$4::text\[\], \$5::timestamptz\[\]\) AS v\(email, status, reason, source, at\)\s+WHERE c\.email = v\.email\s+AND \(v\.status = 'invalid'\s+OR c\.email_check_source IS NULL\s+OR c\.email_check_source NOT IN \('unione_validation', 'bouncezero', 'smtp_probe'\)\s+OR \(v\.source = 'smtp_probe' AND v\.status <> 'unchecked' AND c\.email_check_source = 'smtp_probe' AND c\.email_check_at < v\.at\)\s+OR \(c\.email_check_status = 'unchecked' AND v\.status = 'valid'\)\)`

func TestContactRepository_BulkUpsertContactsChecked(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	contacts := []*domain.Contact{{Email: "a@example.com"}, {Email: "b@gmial.com"}}
	checks := []domain.EmailCheckWrite{
		{Email: "a@example.com", Status: "valid", Source: "delivery_history", At: at},
		{Email: "b@gmial.com", Status: "invalid", Reason: "typo_domain", Source: "import_rules", At: at},
	}
	inserted := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"email", "is_new"}).AddRow("a@example.com", true).AddRow("b@gmial.com", true)
	}

	t.Run("the contacts and their results are one transaction: insert, one result statement, commit", func(t *testing.T) {
		repo, mock := newContactCheckRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`INSERT INTO contacts`).WillReturnRows(inserted())
		mock.ExpectExec(checkUpdateStatement).
			WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectCommit()

		results, err := repo.BulkUpsertContactsChecked(ctx, "ws1", contacts, checks)

		require.NoError(t, err)
		assert.Len(t, results, 2)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a result that cannot be stored rolls the contacts back and commits nothing", func(t *testing.T) {
		repo, mock := newContactCheckRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`INSERT INTO contacts`).WillReturnRows(inserted())
		mock.ExpectExec(`UPDATE contacts c`).WillReturnError(errors.New("deadlock"))
		mock.ExpectRollback()

		results, err := repo.BulkUpsertContactsChecked(ctx, "ws1", contacts, checks)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to store email check results")
		assert.Nil(t, results, "the caller is told nothing was written")
		require.NoError(t, mock.ExpectationsWereMet(), "the transaction was rolled back, never committed")
	})

	t.Run("a failed contact write stores no result", func(t *testing.T) {
		repo, mock := newContactCheckRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`INSERT INTO contacts`).WillReturnError(errors.New("connection reset"))
		mock.ExpectRollback()

		_, err := repo.BulkUpsertContactsChecked(ctx, "ws1", contacts, checks)

		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("the unchecked bulk upsert runs no result statement", func(t *testing.T) {
		repo, mock := newContactCheckRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`INSERT INTO contacts`).WillReturnRows(inserted())
		mock.ExpectCommit()

		_, err := repo.BulkUpsertContacts(ctx, "ws1", contacts)

		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestContactRepository_UpsertContactChecked(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	contact := &domain.Contact{Email: "a@example.com"}
	check := domain.EmailCheckWrite{Email: "a@example.com", Status: "risky", Reason: "role", Source: "import_rules", At: at}
	selectForUpdate := `SELECT ` + contactColumnsPattern + ` FROM contacts c WHERE c\.email = \$1 FOR UPDATE`

	t.Run("the contact and its result are one transaction: insert, result statement, commit", func(t *testing.T) {
		repo, mock := newContactCheckRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(selectForUpdate).WithArgs("a@example.com").WillReturnError(sql.ErrNoRows)
		mock.ExpectExec(`INSERT INTO contacts`).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(checkUpdateStatement).
			WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		isNew, err := repo.UpsertContactChecked(ctx, "ws1", contact, check)

		require.NoError(t, err)
		assert.True(t, isNew)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a result that cannot be stored rolls the contact back and commits nothing", func(t *testing.T) {
		repo, mock := newContactCheckRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(selectForUpdate).WithArgs("a@example.com").WillReturnError(sql.ErrNoRows)
		mock.ExpectExec(`INSERT INTO contacts`).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(`UPDATE contacts c`).WillReturnError(errors.New("deadlock"))
		mock.ExpectRollback()

		isNew, err := repo.UpsertContactChecked(ctx, "ws1", contact, check)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to store email check results")
		assert.False(t, isNew)
		require.NoError(t, mock.ExpectationsWereMet(), "the transaction was rolled back, never committed")
	})

	t.Run("the unchecked upsert runs no result statement", func(t *testing.T) {
		repo, mock := newContactCheckRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(selectForUpdate).WithArgs("a@example.com").WillReturnError(sql.ErrNoRows)
		mock.ExpectExec(`INSERT INTO contacts`).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		_, err := repo.UpsertContact(ctx, "ws1", contact)

		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
