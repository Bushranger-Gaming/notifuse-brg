package repository

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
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
