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
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
			sqlmock.AnyArg(), sqlmock.AnyArg(),
		).
		WillReturnResult(sqlmock.NewResult(1, 1))
}

// The rows of a batch and the turns it took are one transaction, so a batch is queued if and only if
// its turns are stored, and a move that finds the pool somewhere other than where the batch read it
// refuses the batch before anything is kept.
func TestEmailQueueRepository_EnqueueAdvancingSenderPools(t *testing.T) {
	ctx := context.Background()
	moves := []domain.SenderPoolMove{
		{Scope: "broadcast:b1:tpl-a", From: 40, By: 12},
		{Scope: "broadcast:b1:tpl-b", From: 0, By: 5},
	}
	const advance = `(?s)INSERT INTO sender_pool_cursors.*VALUES \(\$1, \$3::bigint, NOW\(\)\).*ON CONFLICT \(scope\) DO UPDATE.*position = sender_pool_cursors\.position \+ EXCLUDED\.position.*WHERE sender_pool_cursors\.position = \$2::bigint`

	t.Run("the rows and the moves are written in one transaction", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectBegin()
		expectPoolRowsInserted(mock)
		mock.ExpectExec(advance).WithArgs("broadcast:b1:tpl-a", int64(40), int64(12)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(advance).WithArgs("broadcast:b1:tpl-b", int64(0), int64(5)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		require.NoError(t, repo.EnqueueAdvancingSenderPools(ctx, "workspace-123", []*domain.EmailQueueEntry{poolQueueEntry("1")}, moves))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a pool that is no longer where the batch read it refuses the batch and rolls everything back", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectBegin()
		expectPoolRowsInserted(mock)
		// The upsert's WHERE finds the pool elsewhere: no row is changed
		mock.ExpectExec(advance).WithArgs("broadcast:b1:tpl-a", int64(40), int64(12)).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectRollback()

		err := repo.EnqueueAdvancingSenderPools(ctx, "workspace-123", []*domain.EmailQueueEntry{poolQueueEntry("1")}, moves)
		require.Error(t, err)
		assert.ErrorIs(t, err, domain.ErrSenderPoolPositionMoved)
		assert.Contains(t, err.Error(), "broadcast:b1:tpl-a")
		require.NoError(t, mock.ExpectationsWereMet(), "no commit, so the rows are not kept")
	})

	t.Run("a move that fails rolls the rows back", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectBegin()
		expectPoolRowsInserted(mock)
		mock.ExpectExec(advance).WillReturnError(errors.New("connection lost"))
		mock.ExpectRollback()

		err := repo.EnqueueAdvancingSenderPools(ctx, "workspace-123", []*domain.EmailQueueEntry{poolQueueEntry("1")}, moves)
		require.Error(t, err)
		assert.NotErrorIs(t, err, domain.ErrSenderPoolPositionMoved)
		assert.Contains(t, err.Error(), "failed to advance sender pool position")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rows that fail to insert keep the turns where they were", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO email_queue`).WillReturnError(errors.New("disk full"))
		mock.ExpectRollback()

		require.Error(t, repo.EnqueueAdvancingSenderPools(ctx, "workspace-123", []*domain.EmailQueueEntry{poolQueueEntry("1")}, moves))
		require.NoError(t, mock.ExpectationsWereMet(), "the moves were not even tried")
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
