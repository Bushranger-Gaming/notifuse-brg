package repository

import (
	"context"
	"errors"
	"testing"

	"github.com/Notifuse/notifuse/internal/repository/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/lib/pq"
)

// TestEmailQueueRepository_CountWaitingForIntegration pins the split the switch's answer
// rests on: the rows waiting for an integration are the pending ones that still have
// attempts and the failed ones that still have a retry coming — not the terminal failures,
// which nothing will pick up, and not the rows mid-send.
func TestEmailQueueRepository_CountWaitingForIntegration(t *testing.T) {
	ctx := context.Background()

	t.Run("counts pending with attempts left and failed with a retry coming", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`SELECT COUNT\(\*\)
			FROM email_queue
			WHERE integration_id = \$1
			  AND \(\(status = 'pending' AND attempts < max_attempts\)
			       OR \(status = 'failed' AND next_retry_at IS NOT NULL\)\)`).
			WithArgs("intg-1").
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(41))

		count, err := repo.CountWaitingForIntegration(ctx, "workspace-123", "intg-1")
		require.NoError(t, err)
		assert.Equal(t, int64(41), count)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("handles database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`FROM email_queue`).
			WillReturnError(errors.New("db down"))

		_, err := repo.CountWaitingForIntegration(ctx, "workspace-123", "intg-1")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to count waiting entries for integration")
	})
}

// TestEmailQueueRepository_CountWaitingByIntegration is the same split as above for every
// integration at once, in one grouped statement.
func TestEmailQueueRepository_CountWaitingByIntegration(t *testing.T) {
	ctx := context.Background()

	t.Run("one grouped count, a key for each integration that has something waiting", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`SELECT integration_id, COUNT\(\*\)
			FROM email_queue
			WHERE integration_id = ANY\(\$1\)
			  AND \(\(status = 'pending' AND attempts < max_attempts\)
			       OR \(status = 'failed' AND next_retry_at IS NOT NULL\)\)
			GROUP BY integration_id`).
			WithArgs(pq.Array([]string{"intg-1", "intg-2", "intg-3"})).
			WillReturnRows(sqlmock.NewRows([]string{"integration_id", "count"}).AddRow("intg-1", 41).AddRow("intg-2", 3))

		counts, err := repo.CountWaitingByIntegration(ctx, "workspace-123", []string{"intg-1", "intg-2", "intg-3"})
		require.NoError(t, err)
		assert.Equal(t, map[string]int64{"intg-1": 41, "intg-2": 3}, counts)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("nothing waiting is an empty map, not nil", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`FROM email_queue`).WillReturnRows(sqlmock.NewRows([]string{"integration_id", "count"}))

		counts, err := repo.CountWaitingByIntegration(ctx, "workspace-123", []string{"intg-1"})
		require.NoError(t, err)
		assert.NotNil(t, counts)
		assert.Empty(t, counts)
	})

	t.Run("no integration asked for is no query at all", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		counts, err := repo.CountWaitingByIntegration(ctx, "workspace-123", nil)
		require.NoError(t, err)
		assert.NotNil(t, counts)
		assert.Empty(t, counts)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("handles database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`FROM email_queue`).WillReturnError(errors.New("db down"))

		_, err := repo.CountWaitingByIntegration(ctx, "workspace-123", []string{"intg-1"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to count waiting entries by integration")
	})
}
