package repository

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailQueueRepository_SenderPoolPosition(t *testing.T) {
	ctx := context.Background()

	t.Run("a pool that has made no pick stands at zero", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`SELECT position FROM sender_pool_cursors WHERE scope = \$1`).
			WithArgs("broadcast:b1:tpl-a").
			WillReturnError(sql.ErrNoRows)

		position, err := repo.GetSenderPoolPosition(ctx, "workspace-123", "broadcast:b1:tpl-a")
		require.NoError(t, err)
		assert.Equal(t, int64(0), position)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a pool that has made picks stands where it stopped", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`SELECT position FROM sender_pool_cursors WHERE scope = \$1`).
			WithArgs("automation:a1:n1").
			WillReturnRows(sqlmock.NewRows([]string{"position"}).AddRow(1234))

		position, err := repo.GetSenderPoolPosition(ctx, "workspace-123", "automation:a1:n1")
		require.NoError(t, err)
		assert.Equal(t, int64(1234), position)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a failed read is an error and not a pool at zero", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`SELECT position FROM sender_pool_cursors`).WillReturnError(errors.New("connection lost"))

		_, err := repo.GetSenderPoolPosition(ctx, "workspace-123", "automation:a1:n1")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to read sender pool position")
	})

	t.Run("advancing is one atomic upsert that answers the position before it", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`(?s)INSERT INTO sender_pool_cursors.*ON CONFLICT \(scope\) DO UPDATE.*position = sender_pool_cursors\.position \+ EXCLUDED\.position.*RETURNING position - \$2::bigint`).
			WithArgs("broadcast:b1:tpl-a", int64(50)).
			WillReturnRows(sqlmock.NewRows([]string{"before"}).AddRow(200))

		before, err := repo.AdvanceSenderPoolPosition(ctx, "workspace-123", "broadcast:b1:tpl-a", 50)
		require.NoError(t, err)
		assert.Equal(t, int64(200), before, "the caller holds positions 200 to 249")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a pool never moves back", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		_, err := repo.AdvanceSenderPoolPosition(ctx, "workspace-123", "broadcast:b1:tpl-a", -1)
		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet(), "nothing was sent to the database")
	})

	t.Run("a failed advance is an error the caller can see", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`INSERT INTO sender_pool_cursors`).WillReturnError(errors.New("connection lost"))

		_, err := repo.AdvanceSenderPoolPosition(ctx, "workspace-123", "automation:a1:n1", 1)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to advance sender pool position")
	})
}

func poolQueueEntry(id string) *domain.EmailQueueEntry {
	return &domain.EmailQueueEntry{
		ID:            id,
		SourceType:    domain.EmailQueueSourceBroadcast,
		SourceID:      "broadcast-456",
		IntegrationID: "integration-789",
		ProviderKind:  domain.EmailProviderKindSMTP,
		ContactEmail:  "test@example.com",
		MessageID:     "msg-" + id,
		TemplateID:    "tpl-001",
		Payload:       domain.EmailQueuePayload{FromAddress: "sender@example.com", Subject: "Test Subject"},
	}
}

func expectPoolRowsInserted(mock sqlmock.Sqlmock) {
	mock.ExpectExec(`INSERT INTO email_queue`).
		WithArgs(
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
			sqlmock.AnyArg(), sqlmock.AnyArg(),
		).
		WillReturnResult(sqlmock.NewResult(1, 1))
}

// The rows of a batch and the turns it took are one transaction, so a batch is queued if and only if
// its turns are stored. The moves come first, so that a batch that finds a pool moved fails on the
// cursor row before it has written its rows, and a pool is only ever moved from the position the batch
// read: a row that is gone is not a pool at 0 to start over.
func TestEmailQueueRepository_EnqueueAdvancingSenderPools(t *testing.T) {
	ctx := context.Background()
	// A pool the batch read at 40, and one it read at 0
	moves := []domain.SenderPoolMove{
		{Scope: "broadcast:b1:tpl-a", From: 40, By: 12},
		{Scope: "broadcast:b1:tpl-b", From: 0, By: 5},
	}
	const fromPosition = `(?s)UPDATE sender_pool_cursors.*SET position = position \+ \$3::bigint, updated_at = NOW\(\).*WHERE scope = \$1 AND position = \$2::bigint`
	const fromZero = `(?s)INSERT INTO sender_pool_cursors.*VALUES \(\$1, \$2::bigint, NOW\(\)\).*ON CONFLICT \(scope\) DO UPDATE.*position = sender_pool_cursors\.position \+ EXCLUDED\.position.*WHERE sender_pool_cursors\.position = 0`

	t.Run("the moves are made before the rows are inserted, in one transaction", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		// sqlmock keeps the order: a row insert before a move would fail the test
		mock.ExpectBegin()
		mock.ExpectExec(fromPosition).WithArgs("broadcast:b1:tpl-a", int64(40), int64(12)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(fromZero).WithArgs("broadcast:b1:tpl-b", int64(5)).WillReturnResult(sqlmock.NewResult(0, 1))
		expectPoolRowsInserted(mock)
		mock.ExpectCommit()

		require.NoError(t, repo.EnqueueAdvancingSenderPools(ctx, "workspace-123", []*domain.EmailQueueEntry{poolQueueEntry("1")}, moves))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a pool that is no longer where the batch read it refuses the batch before any row is written", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectBegin()
		// The update finds the pool elsewhere: no row is changed. No insert of the emails is expected.
		mock.ExpectExec(fromPosition).WithArgs("broadcast:b1:tpl-a", int64(40), int64(12)).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectRollback()

		err := repo.EnqueueAdvancingSenderPools(ctx, "workspace-123", []*domain.EmailQueueEntry{poolQueueEntry("1")}, moves)
		require.Error(t, err)
		assert.ErrorIs(t, err, domain.ErrSenderPoolPositionMoved)
		assert.Contains(t, err.Error(), "broadcast:b1:tpl-a")
		require.NoError(t, mock.ExpectationsWereMet(), "no row insert, no commit")
	})

	t.Run("a pool read above zero whose row is gone is refused, never started over", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		// An UPDATE of a row that does not exist changes nothing; an INSERT here would have set the
		// pool to the batch's own turns, as if it had been at 0
		mock.ExpectBegin()
		mock.ExpectExec(fromPosition).WithArgs("broadcast:b1:tpl-a", int64(40), int64(12)).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectRollback()

		err := repo.EnqueueAdvancingSenderPools(ctx, "workspace-123", []*domain.EmailQueueEntry{poolQueueEntry("1")}, moves[:1])
		require.ErrorIs(t, err, domain.ErrSenderPoolPositionMoved)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a pool read at zero is inserted when it has no row, and refused when it is no longer at zero", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectBegin()
		mock.ExpectExec(fromZero).WithArgs("broadcast:b1:tpl-b", int64(5)).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectRollback()

		err := repo.EnqueueAdvancingSenderPools(ctx, "workspace-123", []*domain.EmailQueueEntry{poolQueueEntry("1")}, moves[1:])
		require.ErrorIs(t, err, domain.ErrSenderPoolPositionMoved)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a move that fails rolls back before the rows are tried", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectBegin()
		mock.ExpectExec(fromPosition).WillReturnError(errors.New("connection lost"))
		mock.ExpectRollback()

		err := repo.EnqueueAdvancingSenderPools(ctx, "workspace-123", []*domain.EmailQueueEntry{poolQueueEntry("1")}, moves)
		require.Error(t, err)
		assert.NotErrorIs(t, err, domain.ErrSenderPoolPositionMoved)
		assert.Contains(t, err.Error(), "failed to advance sender pool position")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rows that fail to insert roll the moves back", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectBegin()
		mock.ExpectExec(fromPosition).WithArgs("broadcast:b1:tpl-a", int64(40), int64(12)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO email_queue`).WillReturnError(errors.New("disk full"))
		mock.ExpectRollback()

		require.Error(t, repo.EnqueueAdvancingSenderPools(ctx, "workspace-123", []*domain.EmailQueueEntry{poolQueueEntry("1")}, moves[:1]))
		require.NoError(t, mock.ExpectationsWereMet(), "the transaction was rolled back, so the move is not kept")
	})

	t.Run("a position below zero is refused without touching the database", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectBegin()
		mock.ExpectRollback()

		err := repo.EnqueueAdvancingSenderPools(ctx, "workspace-123", []*domain.EmailQueueEntry{poolQueueEntry("1")}, []domain.SenderPoolMove{{Scope: "s", From: -1, By: 1}})
		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("without moves it is a plain enqueue", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectBegin()
		expectPoolRowsInserted(mock)
		mock.ExpectCommit()

		require.NoError(t, repo.EnqueueAdvancingSenderPools(ctx, "workspace-123", []*domain.EmailQueueEntry{poolQueueEntry("1")}, nil))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
