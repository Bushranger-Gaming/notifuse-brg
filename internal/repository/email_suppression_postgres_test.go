package repository

import (
	"context"
	"database/sql"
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

func newSuppressionRepoTest(t *testing.T) (domain.EmailSuppressionRepository, sqlmock.Sqlmock, *mocks.MockWorkspaceRepository) {
	t.Helper()
	db, mock, cleanup := setupMockDB(t)
	t.Cleanup(cleanup)
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	workspaces := mocks.NewMockWorkspaceRepository(ctrl)
	workspaces.EXPECT().GetConnection(gomock.Any(), "ws1").Return(db, nil).AnyTimes()
	return NewEmailSuppressionRepository(workspaces), mock, workspaces
}

// The send path asks for every queued email, so the lookup is one primary-key read: a single
// equality on the table's key, with no join, no scan and no other table.
func TestEmailSuppressionRepository_GetIsOnePrimaryKeyRead(t *testing.T) {
	repo, mock, _ := newSuppressionRepoTest(t)
	seen := time.Date(2026, 11, 2, 8, 30, 0, 0, time.UTC)

	mock.ExpectQuery(`^SELECT email, cause, source, first_seen, last_seen FROM email_suppressions WHERE email = \$1$`).
		WithArgs("gone@example.com").
		WillReturnRows(sqlmock.NewRows([]string{"email", "cause", "source", "first_seen", "last_seen"}).
			AddRow("gone@example.com", "complained", "bounce_sync", seen, seen.Add(time.Hour)))

	got, err := repo.Get(context.Background(), "ws1", " Gone@Example.com ")

	require.NoError(t, err)
	assert.Equal(t, "complained", got.Cause)
	assert.Equal(t, "bounce_sync", got.Source)
	assert.Equal(t, seen, got.FirstSeen)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestEmailSuppressionRepository_GetOfAnUnsuppressedAddress(t *testing.T) {
	repo, mock, _ := newSuppressionRepoTest(t)
	mock.ExpectQuery(`FROM email_suppressions WHERE email = \$1`).WithArgs("fine@example.com").WillReturnError(sql.ErrNoRows)

	got, err := repo.Get(context.Background(), "ws1", "fine@example.com")

	assert.Nil(t, got)
	assert.ErrorIs(t, err, domain.ErrEmailSuppressionNotFound)
}

func TestEmailSuppressionRepository_GetFailures(t *testing.T) {
	t.Run("a database error is not 'not found'", func(t *testing.T) {
		repo, mock, _ := newSuppressionRepoTest(t)
		mock.ExpectQuery(`FROM email_suppressions`).WillReturnError(errors.New("connection reset"))

		_, err := repo.Get(context.Background(), "ws1", "a@example.com")

		require.Error(t, err)
		assert.NotErrorIs(t, err, domain.ErrEmailSuppressionNotFound, "the send path must retry this, not send")
		assert.Contains(t, err.Error(), "failed to read email suppression")
	})

	t.Run("a workspace connection error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		workspaces := mocks.NewMockWorkspaceRepository(ctrl)
		workspaces.EXPECT().GetConnection(gomock.Any(), "ws9").Return(nil, errors.New("no pool")).Times(3)
		repo := NewEmailSuppressionRepository(workspaces)

		_, err := repo.Get(context.Background(), "ws9", "a@example.com")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to get workspace connection")

		_, err = repo.GetMany(context.Background(), "ws9", []string{"a@example.com"})
		require.Error(t, err)

		_, err = repo.Lift(context.Background(), "ws9", "a@example.com", "why", "tony", "")
		require.Error(t, err)
	})
}

func TestEmailSuppressionRepository_GetMany(t *testing.T) {
	t.Run("maps each suppressed address to its cause", func(t *testing.T) {
		repo, mock, _ := newSuppressionRepoTest(t)
		mock.ExpectQuery(`^SELECT email, cause FROM email_suppressions WHERE email = ANY\(\$1\)$`).
			WithArgs(sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"email", "cause"}).
				AddRow("a@example.com", "bounced").
				AddRow("c@example.com", "complained"))

		got, err := repo.GetMany(context.Background(), "ws1", []string{"a@example.com", "b@example.com", "c@example.com"})

		require.NoError(t, err)
		assert.Equal(t, map[string]string{"a@example.com": "bounced", "c@example.com": "complained"}, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("no addresses asks nothing", func(t *testing.T) {
		repo, mock, _ := newSuppressionRepoTest(t)

		got, err := repo.GetMany(context.Background(), "ws1", nil)

		require.NoError(t, err)
		assert.Empty(t, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a query error is returned", func(t *testing.T) {
		repo, mock, _ := newSuppressionRepoTest(t)
		mock.ExpectQuery(`FROM email_suppressions`).WillReturnError(errors.New("boom"))

		_, err := repo.GetMany(context.Background(), "ws1", []string{"a@example.com"})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to read email suppressions")
	})

	t.Run("a scan error is returned", func(t *testing.T) {
		repo, mock, _ := newSuppressionRepoTest(t)
		mock.ExpectQuery(`FROM email_suppressions`).
			WillReturnRows(sqlmock.NewRows([]string{"email"}).AddRow("a@example.com"))

		_, err := repo.GetMany(context.Background(), "ws1", []string{"a@example.com"})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to scan email suppression")
	})
}

func TestEmailSuppressionRepository_Lift(t *testing.T) {
	liftedAt := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	auditRow := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"id", "email", "prior_cause", "prior_source", "reason", "lifted_by", "lifted_at"}).
			AddRow("lift-1", "gone@example.com", "bounced", "bounce_sync", "player fixed their mailbox", "tony@example.com", liftedAt)
	}
	// The transaction opens with the address's lock and a read of the block's source under it.
	begin := func(mock sqlmock.Sqlmock, source string) {
		mock.ExpectBegin()
		mock.ExpectExec(`pg_advisory_xact_lock`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT source FROM email_suppressions WHERE email = \$1 FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"source"}).AddRow(source))
	}
	restored := func(mock sqlmock.Sqlmock) {
		mock.ExpectQuery(`WITH bounced AS`).WillReturnRows(sqlmock.NewRows([]string{"list_id", "prior"}))
	}

	t.Run("deletes the row and writes the audit in one statement, puts the lists back, then the timeline and the contact, in one transaction", func(t *testing.T) {
		repo, mock, _ := newSuppressionRepoTest(t)
		begin(mock, "bounce_sync")
		mock.ExpectQuery(`WITH removed AS \(\s*DELETE FROM email_suppressions WHERE email = \$1 RETURNING email, cause, source\s*\)\s*INSERT INTO email_suppression_lifts \(email, prior_cause, prior_source, reason, lifted_by\)\s*SELECT email, cause, source, \$2, \$3 FROM removed\s*RETURNING`).
			WithArgs("gone@example.com", "player fixed their mailbox", "tony@example.com").
			WillReturnRows(auditRow())
		// contact_lists is locked before anything is written to contact_timeline: sqlmock keeps the order
		mock.ExpectQuery(`WITH bounced AS`).WithArgs("gone@example.com", liftedAt).
			WillReturnRows(sqlmock.NewRows([]string{"list_id", "prior"}).AddRow("news", "active").AddRow("old", "").AddRow("optin", "pending"))
		mock.ExpectExec(`INSERT INTO contact_timeline .* WHERE EXISTS \(SELECT 1 FROM contacts WHERE email = \$1::text\)`).
			WithArgs("gone@example.com", "lift-1", "player fixed their mailbox", "bounced", "bounce_sync", "tony@example.com", liftedAt).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE contacts\s+SET email_check_status = 'unchecked'.*email_check_reason IN \('suppressed_bounced', 'suppressed_complained'\)`).
			WithArgs("gone@example.com").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		lift, err := repo.Lift(context.Background(), "ws1", "Gone@Example.com", "player fixed their mailbox", "tony@example.com", "")

		require.NoError(t, err)
		assert.Equal(t, "lift-1", lift.ID)
		assert.Equal(t, "bounced", lift.PriorCause)
		assert.Equal(t, "bounce_sync", lift.PriorSource)
		assert.Equal(t, "tony@example.com", lift.LiftedBy)
		assert.Equal(t, liftedAt, lift.LiftedAt)
		assert.Equal(t, []domain.LiftedList{{ListID: "news", Status: "active"}, {ListID: "optin", Status: "pending"}}, lift.RestoredLists)
		assert.Equal(t, []string{"old"}, lift.BouncedLists)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("nothing to lift writes nothing", func(t *testing.T) {
		repo, mock, _ := newSuppressionRepoTest(t)
		mock.ExpectBegin()
		mock.ExpectExec(`pg_advisory_xact_lock`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT source FROM email_suppressions`).WillReturnError(sql.ErrNoRows)
		mock.ExpectRollback()

		lift, err := repo.Lift(context.Background(), "ws1", "fine@example.com", "why", "tony", "")

		assert.Nil(t, lift)
		assert.ErrorIs(t, err, domain.ErrEmailSuppressionNotFound)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a block that vanished between the read and the delete is not found", func(t *testing.T) {
		repo, mock, _ := newSuppressionRepoTest(t)
		begin(mock, "bounce_sync")
		mock.ExpectQuery(`WITH removed AS`).WillReturnError(sql.ErrNoRows)
		mock.ExpectRollback()

		_, err := repo.Lift(context.Background(), "ws1", "fine@example.com", "why", "tony", "")

		assert.ErrorIs(t, err, domain.ErrEmailSuppressionNotFound)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a block set by hand is refused without its source, and nothing is written", func(t *testing.T) {
		for _, named := range []string{"", "Manual-owner", "manual"} {
			repo, mock, _ := newSuppressionRepoTest(t)
			begin(mock, "manual-owner")
			mock.ExpectRollback()

			lift, err := repo.Lift(context.Background(), "ws1", "gone@example.com", "why", "tony", named)

			assert.Nil(t, lift)
			var wrong *domain.EmailSuppressionSourceError
			require.ErrorAs(t, err, &wrong, "named %q", named)
			assert.True(t, wrong.ByHand)
			assert.Equal(t, "manual-owner", wrong.Source)
			assert.Equal(t, "This address was blocked by hand (manual-owner). Name that source to lift it.", err.Error())
			require.NoError(t, mock.ExpectationsWereMet())
		}
	})

	t.Run("a block set by hand is lifted when its source is named exactly", func(t *testing.T) {
		repo, mock, _ := newSuppressionRepoTest(t)
		begin(mock, "Manual-owner")
		mock.ExpectQuery(`WITH removed AS`).WillReturnRows(auditRow())
		restored(mock)
		mock.ExpectExec(`INSERT INTO contact_timeline`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`UPDATE contacts`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()

		_, err := repo.Lift(context.Background(), "ws1", "gone@example.com", "why", "tony", "Manual-owner")

		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a source named for another block must be that block's own", func(t *testing.T) {
		repo, mock, _ := newSuppressionRepoTest(t)
		begin(mock, "bounce_sync")
		mock.ExpectRollback()

		_, err := repo.Lift(context.Background(), "ws1", "gone@example.com", "why", "tony", "unione_validation")

		var wrong *domain.EmailSuppressionSourceError
		require.ErrorAs(t, err, &wrong)
		assert.False(t, wrong.ByHand)
		assert.Equal(t, "bounce_sync", wrong.Source)
		require.NoError(t, mock.ExpectationsWereMet())

		repo, mock, _ = newSuppressionRepoTest(t)
		begin(mock, "bounce_sync")
		mock.ExpectQuery(`WITH removed AS`).WillReturnRows(auditRow())
		restored(mock)
		mock.ExpectExec(`INSERT INTO contact_timeline`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`UPDATE contacts`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()
		_, err = repo.Lift(context.Background(), "ws1", "gone@example.com", "why", "tony", "bounce_sync")
		require.NoError(t, err, "its own source is fine")
	})

	t.Run("a failed timeline entry rolls the lift back", func(t *testing.T) {
		repo, mock, _ := newSuppressionRepoTest(t)
		begin(mock, "bounce_sync")
		mock.ExpectQuery(`WITH removed AS`).WillReturnRows(auditRow())
		restored(mock)
		mock.ExpectExec(`INSERT INTO contact_timeline`).WillReturnError(errors.New("deadlock"))
		mock.ExpectRollback()

		lift, err := repo.Lift(context.Background(), "ws1", "gone@example.com", "why", "tony", "")

		assert.Nil(t, lift)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to write the lift to the contact timeline")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a failed check reset rolls the lift back", func(t *testing.T) {
		repo, mock, _ := newSuppressionRepoTest(t)
		begin(mock, "bounce_sync")
		mock.ExpectQuery(`WITH removed AS`).WillReturnRows(auditRow())
		restored(mock)
		mock.ExpectExec(`INSERT INTO contact_timeline`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`UPDATE contacts`).WillReturnError(errors.New("deadlock"))
		mock.ExpectRollback()

		_, err := repo.Lift(context.Background(), "ws1", "gone@example.com", "why", "tony", "")

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to reset the contact's check result")
	})

	t.Run("lists that cannot be set back roll the lift back", func(t *testing.T) {
		repo, mock, _ := newSuppressionRepoTest(t)
		begin(mock, "bounce_sync")
		mock.ExpectQuery(`WITH removed AS`).WillReturnRows(auditRow())
		mock.ExpectQuery(`WITH bounced AS`).WillReturnError(errors.New("deadlock"))
		mock.ExpectRollback()

		_, err := repo.Lift(context.Background(), "ws1", "gone@example.com", "why", "tony", "")

		assert.ErrorContains(t, err, "failed to set the bounced lists back")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a commit error is returned", func(t *testing.T) {
		repo, mock, _ := newSuppressionRepoTest(t)
		begin(mock, "bounce_sync")
		mock.ExpectQuery(`WITH removed AS`).WillReturnRows(auditRow())
		restored(mock)
		mock.ExpectExec(`INSERT INTO contact_timeline`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`UPDATE contacts`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit().WillReturnError(errors.New("connection lost"))

		_, err := repo.Lift(context.Background(), "ws1", "gone@example.com", "why", "tony", "")

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to commit the lift")
	})

	t.Run("a begin error is returned", func(t *testing.T) {
		repo, mock, _ := newSuppressionRepoTest(t)
		mock.ExpectBegin().WillReturnError(errors.New("pool exhausted"))

		_, err := repo.Lift(context.Background(), "ws1", "gone@example.com", "why", "tony", "")

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to begin lift transaction")
	})

	t.Run("a statement error that is not 'no rows' is not 'not found'", func(t *testing.T) {
		repo, mock, _ := newSuppressionRepoTest(t)
		begin(mock, "bounce_sync")
		mock.ExpectQuery(`WITH removed AS`).WillReturnError(errors.New("relation does not exist"))
		mock.ExpectRollback()

		_, err := repo.Lift(context.Background(), "ws1", "gone@example.com", "why", "tony", "")

		require.Error(t, err)
		assert.NotErrorIs(t, err, domain.ErrEmailSuppressionNotFound)
	})
}
