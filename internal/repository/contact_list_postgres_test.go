package repository

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupContactListTest(t *testing.T) (*mocks.MockWorkspaceRepository, *contactListRepository, sqlmock.Sqlmock, *sql.DB, func()) {
	ctrl := gomock.NewController(t)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)

	// Create a real DB connection with sqlmock
	db, mock, err := sqlmock.New()
	require.NoError(t, err)

	repo := NewContactListRepository(mockWorkspaceRepo)

	// Set up cleanup function
	cleanup := func() {
		_ = db.Close()
		ctrl.Finish()
	}

	return mockWorkspaceRepo, repo.(*contactListRepository), mock, db, cleanup
}

func TestContactListRepository_AddContactToList(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupContactListTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace123"
	contactList := &domain.ContactList{
		Email:  "test@example.com",
		ListID: "list123",
		Status: domain.ContactListStatusActive,
	}

	t.Run("successful add", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		mock.ExpectExec(`INSERT INTO contact_lists`).
			WithArgs(contactList.Email, contactList.ListID, contactList.Status, sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))

		err := repo.AddContactToList(ctx, workspaceID, contactList)
		require.NoError(t, err)
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(nil, errors.New("connection error"))

		err := repo.AddContactToList(ctx, workspaceID, contactList)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("execution error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		mock.ExpectExec(`INSERT INTO contact_lists`).
			WithArgs(contactList.Email, contactList.ListID, contactList.Status, sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnError(errors.New("execution error"))

		err := repo.AddContactToList(ctx, workspaceID, contactList)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to add contact to list")
	})
}

func TestContactListRepository_GetContactListByIDs(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupContactListTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace123"
	email := "test@example.com"
	listID := "list123"

	t.Run("successful retrieval", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		rows := sqlmock.NewRows([]string{"email", "list_id", "status", "created_at", "updated_at", "deleted_at"}).
			AddRow(email, listID, domain.ContactListStatusActive, time.Now(), time.Now(), nil)

		mock.ExpectQuery(`SELECT email, list_id, status, created_at, updated_at, deleted_at`).
			WithArgs(email, listID).
			WillReturnRows(rows)

		result, err := repo.GetContactListByIDs(ctx, workspaceID, email, listID)
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, email, result.Email)
		require.Equal(t, listID, result.ListID)
	})

	t.Run("not found", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		mock.ExpectQuery(`SELECT email, list_id, status, created_at, updated_at, deleted_at`).
			WithArgs(email, listID).
			WillReturnError(sql.ErrNoRows)

		result, err := repo.GetContactListByIDs(ctx, workspaceID, email, listID)
		require.Error(t, err)
		require.IsType(t, &domain.ErrContactListNotFound{}, err)
		require.Nil(t, result)
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(nil, errors.New("connection error"))

		result, err := repo.GetContactListByIDs(ctx, workspaceID, email, listID)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get workspace connection")
		require.Nil(t, result)
	})

	t.Run("scan error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		rows := sqlmock.NewRows([]string{"email", "list_id", "status", "created_at", "updated_at", "deleted_at"}).
			AddRow(nil, nil, nil, nil, nil, nil) // Invalid data to cause scan error

		mock.ExpectQuery(`SELECT email, list_id, status, created_at, updated_at, deleted_at`).
			WithArgs(email, listID).
			WillReturnRows(rows)

		result, err := repo.GetContactListByIDs(ctx, workspaceID, email, listID)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get contact list")
		require.Nil(t, result)
	})
}

// GetContactListIncludingRemoved reads the row whatever deleted_at says: removing a
// contact from a list ends their membership, not the unsubscribe, bounce or complaint
// recorded on it, which the automation email gate and the unsubscribe must still see.
func TestContactListRepository_GetContactListIncludingRemoved(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupContactListTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace123"
	email := "test@example.com"
	listID := "list123"
	// Anchored, so a deleted_at filter added to the query fails the test
	query := `^SELECT email, list_id, status, created_at, updated_at, deleted_at FROM contact_lists WHERE email = \$1 AND list_id = \$2$`

	t.Run("a removed row is returned with its removal", func(t *testing.T) {
		removedAt := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
		mockWorkspaceRepo.EXPECT().GetConnection(ctx, workspaceID).Return(db, nil)
		mock.ExpectQuery(query).
			WithArgs(email, listID).
			WillReturnRows(sqlmock.NewRows([]string{"email", "list_id", "status", "created_at", "updated_at", "deleted_at"}).
				AddRow(email, listID, domain.ContactListStatusComplained, time.Now(), time.Now(), removedAt))

		result, err := repo.GetContactListIncludingRemoved(ctx, workspaceID, email, listID)
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, email, result.Email)
		assert.Equal(t, listID, result.ListID)
		assert.Equal(t, domain.ContactListStatusComplained, result.Status)
		require.NotNil(t, result.DeletedAt)
		assert.True(t, removedAt.Equal(*result.DeletedAt))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a row on the list is returned without one", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(ctx, workspaceID).Return(db, nil)
		mock.ExpectQuery(query).
			WithArgs(email, listID).
			WillReturnRows(sqlmock.NewRows([]string{"email", "list_id", "status", "created_at", "updated_at", "deleted_at"}).
				AddRow(email, listID, domain.ContactListStatusActive, time.Now(), time.Now(), nil))

		result, err := repo.GetContactListIncludingRemoved(ctx, workspaceID, email, listID)
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, domain.ContactListStatusActive, result.Status)
		assert.Nil(t, result.DeletedAt)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("no row", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(ctx, workspaceID).Return(db, nil)
		mock.ExpectQuery(query).WithArgs(email, listID).WillReturnError(sql.ErrNoRows)

		result, err := repo.GetContactListIncludingRemoved(ctx, workspaceID, email, listID)
		require.Error(t, err)
		assert.IsType(t, &domain.ErrContactListNotFound{}, err)
		assert.Nil(t, result)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("query error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(ctx, workspaceID).Return(db, nil)
		mock.ExpectQuery(query).WithArgs(email, listID).WillReturnError(errors.New("connection reset"))

		result, err := repo.GetContactListIncludingRemoved(ctx, workspaceID, email, listID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to get contact list")
		assert.Contains(t, err.Error(), "connection reset")
		assert.Nil(t, result)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(ctx, workspaceID).Return(nil, errors.New("connection error"))

		result, err := repo.GetContactListIncludingRemoved(ctx, workspaceID, email, listID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to get workspace connection")
		assert.Nil(t, result)
	})
}

func TestContactListRepository_GetContactsByListID(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupContactListTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace123"
	listID := "list123"

	t.Run("successful retrieval", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		rows := sqlmock.NewRows([]string{"email", "list_id", "status", "created_at", "updated_at", "deleted_at"}).
			AddRow("test@example.com", listID, domain.ContactListStatusActive, time.Now(), time.Now(), nil)

		mock.ExpectQuery(`SELECT email, list_id, status, created_at, updated_at, deleted_at`).
			WithArgs(listID).
			WillReturnRows(rows)

		results, err := repo.GetContactsByListID(ctx, workspaceID, listID)
		require.NoError(t, err)
		require.Len(t, results, 1)
		require.Equal(t, listID, results[0].ListID)
	})

	t.Run("query error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		mock.ExpectQuery(`SELECT email, list_id, status, created_at, updated_at, deleted_at`).
			WithArgs(listID).
			WillReturnError(errors.New("query error"))

		results, err := repo.GetContactsByListID(ctx, workspaceID, listID)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get contacts for list")
		require.Nil(t, results)
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(nil, errors.New("connection error"))

		results, err := repo.GetContactsByListID(ctx, workspaceID, listID)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get workspace connection")
		require.Nil(t, results)
	})

	t.Run("empty result set", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		rows := sqlmock.NewRows([]string{"email", "list_id", "status", "created_at", "updated_at", "deleted_at"})

		mock.ExpectQuery(`SELECT email, list_id, status, created_at, updated_at, deleted_at`).
			WithArgs(listID).
			WillReturnRows(rows)

		results, err := repo.GetContactsByListID(ctx, workspaceID, listID)
		require.NoError(t, err)
		require.Empty(t, results)
	})

	t.Run("scan error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		rows := sqlmock.NewRows([]string{"email", "list_id", "status", "created_at", "updated_at", "deleted_at"}).
			AddRow(nil, nil, nil, nil, nil, nil) // Invalid data to cause scan error

		mock.ExpectQuery(`SELECT email, list_id, status, created_at, updated_at, deleted_at`).
			WithArgs(listID).
			WillReturnRows(rows)

		results, err := repo.GetContactsByListID(ctx, workspaceID, listID)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to scan contact list")
		require.Nil(t, results)
	})
}

func TestContactListRepository_GetListsByEmail(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupContactListTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace123"
	email := "test@example.com"

	t.Run("successful retrieval", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		rows := sqlmock.NewRows([]string{"email", "list_id", "status", "created_at", "updated_at", "deleted_at"}).
			AddRow(email, "list123", domain.ContactListStatusActive, time.Now(), time.Now(), nil)

		mock.ExpectQuery(`SELECT email, list_id, status, created_at, updated_at, deleted_at`).
			WithArgs(email).
			WillReturnRows(rows)

		results, err := repo.GetListsByEmail(ctx, workspaceID, email)
		require.NoError(t, err)
		require.Len(t, results, 1)
		require.Equal(t, email, results[0].Email)
	})

	t.Run("query error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		mock.ExpectQuery(`SELECT email, list_id, status, created_at, updated_at, deleted_at`).
			WithArgs(email).
			WillReturnError(errors.New("query error"))

		results, err := repo.GetListsByEmail(ctx, workspaceID, email)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get lists for contact")
		require.Nil(t, results)
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(nil, errors.New("connection error"))

		results, err := repo.GetListsByEmail(ctx, workspaceID, email)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get workspace connection")
		require.Nil(t, results)
	})

	t.Run("empty result set", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		rows := sqlmock.NewRows([]string{"email", "list_id", "status", "created_at", "updated_at", "deleted_at"})

		mock.ExpectQuery(`SELECT email, list_id, status, created_at, updated_at, deleted_at`).
			WithArgs(email).
			WillReturnRows(rows)

		results, err := repo.GetListsByEmail(ctx, workspaceID, email)
		require.NoError(t, err)
		require.Empty(t, results)
	})

	t.Run("scan error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		rows := sqlmock.NewRows([]string{"email", "list_id", "status", "created_at", "updated_at", "deleted_at"}).
			AddRow(nil, nil, nil, nil, nil, nil) // Invalid data to cause scan error

		mock.ExpectQuery(`SELECT email, list_id, status, created_at, updated_at, deleted_at`).
			WithArgs(email).
			WillReturnRows(rows)

		results, err := repo.GetListsByEmail(ctx, workspaceID, email)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to scan contact list")
		require.Nil(t, results)
	})
}

func TestContactListRepository_UpdateContactListStatus(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupContactListTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace123"
	email := "test@example.com"
	listID := "list123"
	status := domain.ContactListStatusActive

	t.Run("successful update", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		mock.ExpectExec(`UPDATE contact_lists`).
			WithArgs(status, sqlmock.AnyArg(), email, listID).
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := repo.UpdateContactListStatus(ctx, workspaceID, email, listID, status)
		require.NoError(t, err)
	})

	t.Run("not found", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		mock.ExpectExec(`UPDATE contact_lists`).
			WithArgs(status, sqlmock.AnyArg(), email, listID).
			WillReturnResult(sqlmock.NewResult(0, 0))

		err := repo.UpdateContactListStatus(ctx, workspaceID, email, listID, status)
		require.Error(t, err)
		require.IsType(t, &domain.ErrContactListNotFound{}, err)
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(nil, errors.New("connection error"))

		err := repo.UpdateContactListStatus(ctx, workspaceID, email, listID, status)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("execution error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		mock.ExpectExec(`UPDATE contact_lists`).
			WithArgs(status, sqlmock.AnyArg(), email, listID).
			WillReturnError(errors.New("execution error"))

		err := repo.UpdateContactListStatus(ctx, workspaceID, email, listID, status)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to update contact list status")
	})

	t.Run("rows affected error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		mock.ExpectExec(`UPDATE contact_lists`).
			WithArgs(status, sqlmock.AnyArg(), email, listID).
			WillReturnResult(sqlmock.NewErrorResult(errors.New("rows affected error")))

		err := repo.UpdateContactListStatus(ctx, workspaceID, email, listID, status)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get affected rows")
	})
}

func TestContactListRepository_MarkContactListUnsubscribed(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupContactListTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace123"
	email := "test@example.com"
	listID := "list123"
	// Anchored: one statement that never writes deleted_at, so a removed contact stays
	// removed, and whose own WHERE keeps a bounce or complaint, so one saved concurrently
	// is never overwritten by a read-then-write
	query := `^UPDATE contact_lists SET status = 'unsubscribed', updated_at = \$1 WHERE email = \$2 AND list_id = \$3 AND status NOT IN \('bounced', 'complained'\)$`

	t.Run("a row takes the opt-out", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(ctx, workspaceID).Return(db, nil)
		mock.ExpectExec(query).
			WithArgs(sqlmock.AnyArg(), email, listID).
			WillReturnResult(sqlmock.NewResult(0, 1))

		updated, err := repo.MarkContactListUnsubscribed(ctx, workspaceID, email, listID)
		require.NoError(t, err)
		assert.True(t, updated)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("no row updated: a bounced or complained row, or none", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(ctx, workspaceID).Return(db, nil)
		mock.ExpectExec(query).
			WithArgs(sqlmock.AnyArg(), email, listID).
			WillReturnResult(sqlmock.NewResult(0, 0))

		updated, err := repo.MarkContactListUnsubscribed(ctx, workspaceID, email, listID)
		require.NoError(t, err, "the caller reads the row to tell the two apart")
		assert.False(t, updated)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("execution error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(ctx, workspaceID).Return(db, nil)
		mock.ExpectExec(query).
			WithArgs(sqlmock.AnyArg(), email, listID).
			WillReturnError(errors.New("connection reset"))

		updated, err := repo.MarkContactListUnsubscribed(ctx, workspaceID, email, listID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to unsubscribe contact from list")
		assert.Contains(t, err.Error(), "connection reset")
		assert.False(t, updated)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rows affected error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(ctx, workspaceID).Return(db, nil)
		mock.ExpectExec(query).
			WithArgs(sqlmock.AnyArg(), email, listID).
			WillReturnResult(sqlmock.NewErrorResult(errors.New("rows affected error")))

		updated, err := repo.MarkContactListUnsubscribed(ctx, workspaceID, email, listID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to get affected rows")
		assert.False(t, updated)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(ctx, workspaceID).Return(nil, errors.New("connection error"))

		updated, err := repo.MarkContactListUnsubscribed(ctx, workspaceID, email, listID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to get workspace connection")
		assert.False(t, updated)
	})
}

// The suppression statement is anchored per status, so the test pins the exact
// predicates: the guard keeps an opt-out (no 'unsubscribed' in the IN list, so a
// bounced write can never take it) and a removal (deleted_at IS NULL), an
// unsubscribed write takes a bounced row (an opt-out wins over a bounce) but never a
// complained one, and the full match means deleted_at is absent from the SET clause —
// a suppression never revives a removed membership the way UpdateContactListStatus does.
//
// A bounced or complained write also remembers the addresses in email_suppressions, in the
// same transaction and before the list update; an unsubscribe does not (it is a list matter,
// not a suppression of the address).
func TestContactListRepository_SuppressEmails(t *testing.T) {
	ctx := context.Background()
	workspaceID := "workspace123"
	emails := []string{"test1@example.com", "test2@example.com"}

	bouncedQuery := `^UPDATE contact_lists\s+SET status = \$1, updated_at = \$2\s+WHERE lower\(email\) = ANY\(\$3\)\s+AND status IN \('active', 'pending'\)\s+AND deleted_at IS NULL$`
	complainedQuery := `^UPDATE contact_lists\s+SET status = \$1, updated_at = \$2\s+WHERE lower\(email\) = ANY\(\$3\)\s+AND status IN \('active', 'pending', 'bounced'\)\s+AND deleted_at IS NULL$`
	unsubscribedQuery := `^UPDATE contact_lists\s+SET status = \$1, updated_at = \$2\s+WHERE lower\(email\) = ANY\(\$3\)\s+AND status IN \('active', 'pending', 'bounced'\)\s+AND deleted_at IS NULL$`
	upsertQuery := `INSERT INTO email_suppressions \(email, cause, source, first_seen, last_seen\)`
	// Every address is locked first, in one global order, before anything else is written.
	lockQuery := `SELECT pg_advisory_xact_lock`

	t.Run("bounced guards active and pending only, and remembers the addresses", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupContactListTest(t)
		defer cleanup()

		mockWorkspaceRepo.EXPECT().GetConnection(ctx, workspaceID).Return(db, nil)
		mock.ExpectBegin()
		mock.ExpectExec(lockQuery).WithArgs(emailAddressLockClass, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(upsertQuery).
			WithArgs(sqlmock.AnyArg(), "bounced", "", sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(bouncedQuery).
			WithArgs(domain.ContactListStatusBounced, sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 3))
		mock.ExpectCommit()

		result, err := repo.SuppressEmails(ctx, workspaceID, emails, domain.ContactListStatusBounced)
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, int64(3), result.Updated)
		assert.Equal(t, 2, result.Emails)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("complained also escalates a bounced row, and remembers the addresses", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupContactListTest(t)
		defer cleanup()

		mockWorkspaceRepo.EXPECT().GetConnection(ctx, workspaceID).Return(db, nil)
		mock.ExpectBegin()
		mock.ExpectExec(lockQuery).WithArgs(emailAddressLockClass, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(upsertQuery).
			WithArgs(sqlmock.AnyArg(), "complained", "", sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(complainedQuery).
			WithArgs(domain.ContactListStatusComplained, sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		result, err := repo.SuppressEmails(ctx, workspaceID, emails, domain.ContactListStatusComplained)
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, int64(1), result.Updated)
		assert.Equal(t, 2, result.Emails)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("unsubscribed takes active, pending and bounced rows and remembers nothing", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupContactListTest(t)
		defer cleanup()

		mockWorkspaceRepo.EXPECT().GetConnection(ctx, workspaceID).Return(db, nil)
		mock.ExpectBegin()
		mock.ExpectExec(lockQuery).WithArgs(emailAddressLockClass, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(unsubscribedQuery).
			WithArgs(domain.ContactListStatusUnsubscribed, sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 4))
		mock.ExpectCommit()

		result, err := repo.SuppressEmails(ctx, workspaceID, emails, domain.ContactListStatusUnsubscribed)
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, int64(4), result.Updated)
		assert.Equal(t, 2, result.Emails)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("the source and the date of the event reach the suppression", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupContactListTest(t)
		defer cleanup()

		seen := time.Date(2026, 11, 2, 8, 30, 0, 0, time.UTC)
		mockWorkspaceRepo.EXPECT().GetConnection(ctx, workspaceID).Return(db, nil)
		mock.ExpectBegin()
		mock.ExpectExec(lockQuery).WithArgs(emailAddressLockClass, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(upsertQuery).
			WithArgs(sqlmock.AnyArg(), "bounced", "bounce_sync", seen).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(bouncedQuery).
			WithArgs(domain.ContactListStatusBounced, sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()

		_, err := repo.SuppressEmails(ctx, workspaceID, emails, domain.ContactListStatusBounced,
			domain.SuppressionMeta{Source: "bounce_sync", SeenAt: seen})
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("the upsert keeps the stronger cause and the earliest date", func(t *testing.T) {
		// The statement itself decides this, so its clauses are pinned: a complaint outranks a bounce
		// (and brings its source), first_seen only moves earlier, last_seen only later.
		assert.Contains(t, upsertEmailSuppressionsQuery, "ON CONFLICT (email) DO UPDATE")
		assert.Contains(t, upsertEmailSuppressionsQuery, "WHEN email_suppressions.cause = 'complained' OR EXCLUDED.cause = 'complained' THEN 'complained' ELSE 'bounced'")
		assert.Contains(t, upsertEmailSuppressionsQuery, "first_seen = LEAST(email_suppressions.first_seen, EXCLUDED.first_seen)")
		assert.Contains(t, upsertEmailSuppressionsQuery, "last_seen = GREATEST(email_suppressions.last_seen, EXCLUDED.last_seen)")
		assert.Contains(t, upsertEmailSuppressionsQuery, "unnest($1::text[])", "an address with no contact and no list row is remembered too")
	})

	t.Run("no row is not an error", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupContactListTest(t)
		defer cleanup()

		mockWorkspaceRepo.EXPECT().GetConnection(ctx, workspaceID).Return(db, nil)
		mock.ExpectBegin()
		mock.ExpectExec(lockQuery).WithArgs(emailAddressLockClass, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(upsertQuery).WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(bouncedQuery).
			WithArgs(domain.ContactListStatusBounced, sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()

		result, err := repo.SuppressEmails(ctx, workspaceID, emails, domain.ContactListStatusBounced)
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, int64(0), result.Updated)
		assert.Equal(t, 2, result.Emails)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a failed list update rolls the suppression back", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupContactListTest(t)
		defer cleanup()

		mockWorkspaceRepo.EXPECT().GetConnection(ctx, workspaceID).Return(db, nil)
		mock.ExpectBegin()
		mock.ExpectExec(lockQuery).WithArgs(emailAddressLockClass, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(upsertQuery).WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(bouncedQuery).
			WithArgs(domain.ContactListStatusBounced, sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnError(errors.New("execution error"))
		mock.ExpectRollback()

		result, err := repo.SuppressEmails(ctx, workspaceID, emails, domain.ContactListStatusBounced)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to suppress emails")
		assert.Nil(t, result)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a failed suppression write stops before the list update", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupContactListTest(t)
		defer cleanup()

		mockWorkspaceRepo.EXPECT().GetConnection(ctx, workspaceID).Return(db, nil)
		mock.ExpectBegin()
		mock.ExpectExec(lockQuery).WithArgs(emailAddressLockClass, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(upsertQuery).WillReturnError(errors.New("no table"))
		mock.ExpectRollback()

		result, err := repo.SuppressEmails(ctx, workspaceID, emails, domain.ContactListStatusBounced)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to record email suppressions")
		assert.Nil(t, result)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rows affected error", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupContactListTest(t)
		defer cleanup()

		mockWorkspaceRepo.EXPECT().GetConnection(ctx, workspaceID).Return(db, nil)
		mock.ExpectBegin()
		mock.ExpectExec(lockQuery).WithArgs(emailAddressLockClass, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(upsertQuery).WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(bouncedQuery).
			WithArgs(domain.ContactListStatusBounced, sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewErrorResult(errors.New("rows affected error")))
		mock.ExpectRollback()

		result, err := repo.SuppressEmails(ctx, workspaceID, emails, domain.ContactListStatusBounced)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to get affected rows")
		assert.Nil(t, result)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("commit error", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupContactListTest(t)
		defer cleanup()

		mockWorkspaceRepo.EXPECT().GetConnection(ctx, workspaceID).Return(db, nil)
		mock.ExpectBegin()
		mock.ExpectExec(lockQuery).WithArgs(emailAddressLockClass, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(upsertQuery).WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(bouncedQuery).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit().WillReturnError(errors.New("connection lost"))

		result, err := repo.SuppressEmails(ctx, workspaceID, emails, domain.ContactListStatusBounced)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to commit suppression")
		assert.Nil(t, result)
	})

	t.Run("begin error", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupContactListTest(t)
		defer cleanup()

		mockWorkspaceRepo.EXPECT().GetConnection(ctx, workspaceID).Return(db, nil)
		mock.ExpectBegin().WillReturnError(errors.New("pool exhausted"))

		result, err := repo.SuppressEmails(ctx, workspaceID, emails, domain.ContactListStatusBounced)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to begin suppression transaction")
		assert.Nil(t, result)
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo, repo, _, _, cleanup := setupContactListTest(t)
		defer cleanup()

		mockWorkspaceRepo.EXPECT().GetConnection(ctx, workspaceID).Return(nil, errors.New("connection error"))

		result, err := repo.SuppressEmails(ctx, workspaceID, emails, domain.ContactListStatusBounced)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to get workspace connection")
		assert.Nil(t, result)
	})
}

func TestContactListRepository_RemoveContactFromList(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupContactListTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace123"
	email := "test@example.com"
	listID := "list123"

	t.Run("successful removal", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		mock.ExpectExec(`UPDATE contact_lists SET deleted_at = (.+) WHERE email = (.+) AND list_id = (.+)`).
			WithArgs(sqlmock.AnyArg(), email, listID).
			WillReturnResult(sqlmock.NewResult(1, 1))

		err := repo.RemoveContactFromList(ctx, workspaceID, email, listID)
		require.NoError(t, err)
	})

	t.Run("not found", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		mock.ExpectExec(`UPDATE contact_lists SET deleted_at = (.+) WHERE email = (.+) AND list_id = (.+)`).
			WithArgs(sqlmock.AnyArg(), email, listID).
			WillReturnResult(sqlmock.NewResult(0, 0))

		err := repo.RemoveContactFromList(ctx, workspaceID, email, listID)
		require.Error(t, err)
		require.IsType(t, &domain.ErrContactListNotFound{}, err)
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(nil, errors.New("connection error"))

		err := repo.RemoveContactFromList(ctx, workspaceID, email, listID)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("execution error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		mock.ExpectExec(`UPDATE contact_lists SET deleted_at = (.+) WHERE email = (.+) AND list_id = (.+)`).
			WithArgs(sqlmock.AnyArg(), email, listID).
			WillReturnError(errors.New("execution error"))

		err := repo.RemoveContactFromList(ctx, workspaceID, email, listID)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to remove contact from list")
	})

	t.Run("rows affected error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		result := sqlmock.NewErrorResult(errors.New("rows affected error"))
		mock.ExpectExec(`UPDATE contact_lists SET deleted_at = (.+) WHERE email = (.+) AND list_id = (.+)`).
			WithArgs(sqlmock.AnyArg(), email, listID).
			WillReturnResult(result)

		err := repo.RemoveContactFromList(ctx, workspaceID, email, listID)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get affected rows")
	})
}

func TestContactListRepository_DeleteForEmail(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupContactListTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace123"
	email := "test@example.com"

	t.Run("successful deletion", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		mock.ExpectExec(`DELETE FROM contact_lists WHERE email = \$1`).
			WithArgs(email).
			WillReturnResult(sqlmock.NewResult(0, 2))

		err := repo.DeleteForEmail(ctx, workspaceID, email)
		require.NoError(t, err)
	})

	t.Run("successful deletion with no rows affected", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		mock.ExpectExec(`DELETE FROM contact_lists WHERE email = \$1`).
			WithArgs(email).
			WillReturnResult(sqlmock.NewResult(0, 0))

		err := repo.DeleteForEmail(ctx, workspaceID, email)
		require.NoError(t, err)
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(nil, errors.New("connection error"))

		err := repo.DeleteForEmail(ctx, workspaceID, email)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("execution error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		mock.ExpectExec(`DELETE FROM contact_lists WHERE email = \$1`).
			WithArgs(email).
			WillReturnError(errors.New("execution error"))

		err := repo.DeleteForEmail(ctx, workspaceID, email)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to delete contact list relationships")
	})

	t.Run("rows affected error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		mock.ExpectExec(`DELETE FROM contact_lists WHERE email = \$1`).
			WithArgs(email).
			WillReturnResult(sqlmock.NewErrorResult(errors.New("rows affected error")))

		err := repo.DeleteForEmail(ctx, workspaceID, email)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get affected rows")
	})
}

func TestContactListRepository_BulkAddContactsToLists(t *testing.T) {
	// Test contactListRepository.BulkAddContactsToLists - this was at 0% coverage
	mockWorkspaceRepo, repo, mock, db, cleanup := setupContactListTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace123"
	emails := []string{"test1@example.com", "test2@example.com"}
	listIDs := []string{"list1", "list2"}
	status := domain.ContactListStatusActive

	t.Run("Success - Bulk add", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		// Expect INSERT with cross-product (2 emails * 2 lists = 4 rows)
		// Note: deleted_at is NULL in SQL, not a parameter, so only 5 args per row
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO contact_lists (email, list_id, status, created_at, updated_at, deleted_at) VALUES`)).
			WithArgs(
				emails[0], listIDs[0], status, sqlmock.AnyArg(), sqlmock.AnyArg(),
				emails[0], listIDs[1], status, sqlmock.AnyArg(), sqlmock.AnyArg(),
				emails[1], listIDs[0], status, sqlmock.AnyArg(), sqlmock.AnyArg(),
				emails[1], listIDs[1], status, sqlmock.AnyArg(), sqlmock.AnyArg(),
			).
			WillReturnResult(sqlmock.NewResult(4, 4))

		err := repo.BulkAddContactsToLists(ctx, workspaceID, emails, listIDs, status)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Success - Empty emails", func(t *testing.T) {
		err := repo.BulkAddContactsToLists(ctx, workspaceID, []string{}, listIDs, status)
		require.NoError(t, err)
	})

	t.Run("Success - Empty listIDs", func(t *testing.T) {
		err := repo.BulkAddContactsToLists(ctx, workspaceID, emails, []string{}, status)
		require.NoError(t, err)
	})

	t.Run("Error - Connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(nil, errors.New("connection error"))

		err := repo.BulkAddContactsToLists(ctx, workspaceID, emails, listIDs, status)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("Error - Execution error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(ctx, workspaceID).
			Return(db, nil)

		mock.ExpectExec(`INSERT INTO contact_lists`).
			WillReturnError(errors.New("execution error"))

		err := repo.BulkAddContactsToLists(ctx, workspaceID, emails, listIDs, status)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to bulk add contacts to lists")
	})
}
