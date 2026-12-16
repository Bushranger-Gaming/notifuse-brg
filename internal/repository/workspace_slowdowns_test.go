package repository

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// UpdateIntegrationDestinationSlowdowns writes one field of one integration under a lock on
// the workspace row. The races it exists to avoid return if it ever rewrites the whole
// integrations array, so these tests pin the shape of the write as well as the contract.

const storedIntegrations = `[
	{"id":"other","type":"supabase","email_provider":{}},
	{"id":"intg-1","type":"email","email_provider":{"kind":"smtp","rate_limit_per_minute":25,
		"destination_slowdowns":[{"group":"gmail","factor":0.5,"until":"2026-12-09T12:00:00Z","reason":"421"}]}}
]`

func expectLockedRead(mock sqlmock.Sqlmock, integrations string) {
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT integrations FROM workspaces WHERE id = $1 FOR UPDATE`)).
		WithArgs("ws-1").
		WillReturnRows(sqlmock.NewRows([]string{"integrations"}).AddRow([]byte(integrations)))
}

func TestWorkspaceRepository_UpdateIntegrationDestinationSlowdowns(t *testing.T) {
	ctx := context.Background()
	until := time.Date(2026, 12, 9, 13, 0, 0, 0, time.UTC)

	t.Run("hands the stored slowdowns to the change and writes back only that key", func(t *testing.T) {
		repo, mock := newSESPatchRepo(t)
		expectLockedRead(mock, storedIntegrations)
		expectChangeWho(mock)
		mock.ExpectExec(regexp.QuoteMeta(`SET integrations = jsonb_set(integrations, ARRAY[$2::text, 'email_provider', 'destination_slowdowns'], $3::jsonb, true)`)).
			WithArgs("ws-1", "1", []byte(`[{"group":"yahoo","factor":0.2,"until":"2026-12-09T13:00:00Z","reason":"slow"}]`), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		var seen []domain.DestinationSlowdown
		got, err := repo.UpdateIntegrationDestinationSlowdowns(ctx, "ws-1", "intg-1",
			func(current []domain.DestinationSlowdown) ([]domain.DestinationSlowdown, error) {
				seen = current
				return []domain.DestinationSlowdown{{Group: domain.DestinationGroupYahoo, Factor: 0.2, Until: until, Reason: "slow"}}, nil
			})

		require.NoError(t, err)
		require.Len(t, seen, 1)
		assert.Equal(t, domain.DestinationGroupGmail, seen[0].Group)
		assert.Equal(t, 0.5, seen[0].Factor)
		assert.Equal(t, "421", seen[0].Reason)
		assert.Equal(t, []domain.DestinationSlowdown{{Group: domain.DestinationGroupYahoo, Factor: 0.2, Until: until, Reason: "slow"}}, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("an empty result removes the key instead of storing an empty list", func(t *testing.T) {
		repo, mock := newSESPatchRepo(t)
		expectLockedRead(mock, storedIntegrations)
		expectChangeWho(mock)
		mock.ExpectExec(regexp.QuoteMeta(`SET integrations = integrations #- ARRAY[$2::text, 'email_provider', 'destination_slowdowns']`)).
			WithArgs("ws-1", "1", sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		got, err := repo.UpdateIntegrationDestinationSlowdowns(ctx, "ws-1", "intg-1",
			func([]domain.DestinationSlowdown) ([]domain.DestinationSlowdown, error) { return nil, nil })

		require.NoError(t, err)
		assert.Equal(t, []domain.DestinationSlowdown{}, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("an integration with no slowdown yet is handed an empty list", func(t *testing.T) {
		repo, mock := newSESPatchRepo(t)
		expectLockedRead(mock, `[{"id":"intg-1","type":"email","email_provider":{"kind":"smtp"}}]`)
		expectChangeWho(mock)
		mock.ExpectExec(regexp.QuoteMeta(`jsonb_set`)).
			WithArgs("ws-1", "0", sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		_, err := repo.UpdateIntegrationDestinationSlowdowns(ctx, "ws-1", "intg-1",
			func(current []domain.DestinationSlowdown) ([]domain.DestinationSlowdown, error) {
				assert.Empty(t, current)
				return []domain.DestinationSlowdown{{Group: domain.DestinationGroupApple, Factor: 1, Until: until}}, nil
			})

		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("an integration that is not there is reported, and nothing is written", func(t *testing.T) {
		repo, mock := newSESPatchRepo(t)
		expectLockedRead(mock, storedIntegrations)
		mock.ExpectRollback()

		_, err := repo.UpdateIntegrationDestinationSlowdowns(ctx, "ws-1", "ghost",
			func(current []domain.DestinationSlowdown) ([]domain.DestinationSlowdown, error) {
				t.Fatal("the change must not run")
				return nil, nil
			})

		assert.ErrorIs(t, err, domain.ErrIntegrationNotFound)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("an integration of another workspace is not found in this one", func(t *testing.T) {
		repo, mock := newSESPatchRepo(t)
		// The statement reads the row of the workspace asked for, and only that one.
		expectLockedRead(mock, `[{"id":"someone-elses","type":"email","email_provider":{}}]`)
		mock.ExpectRollback()

		_, err := repo.UpdateIntegrationDestinationSlowdowns(ctx, "ws-1", "intg-1",
			func(current []domain.DestinationSlowdown) ([]domain.DestinationSlowdown, error) { return current, nil })

		assert.ErrorIs(t, err, domain.ErrIntegrationNotFound)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("an integration that is not an email provider is refused", func(t *testing.T) {
		repo, mock := newSESPatchRepo(t)
		expectLockedRead(mock, storedIntegrations)
		mock.ExpectRollback()

		_, err := repo.UpdateIntegrationDestinationSlowdowns(ctx, "ws-1", "other",
			func(current []domain.DestinationSlowdown) ([]domain.DestinationSlowdown, error) { return current, nil })

		assert.ErrorIs(t, err, domain.ErrNotEmailIntegration)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a workspace that is not there", func(t *testing.T) {
		repo, mock := newSESPatchRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`FOR UPDATE`)).WithArgs("ws-9").WillReturnRows(sqlmock.NewRows([]string{"integrations"}))
		mock.ExpectRollback()

		_, err := repo.UpdateIntegrationDestinationSlowdowns(ctx, "ws-9", "intg-1",
			func(current []domain.DestinationSlowdown) ([]domain.DestinationSlowdown, error) { return current, nil })

		var notFound *domain.ErrWorkspaceNotFound
		assert.ErrorAs(t, err, &notFound)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("an error from the change rolls back", func(t *testing.T) {
		repo, mock := newSESPatchRepo(t)
		expectLockedRead(mock, storedIntegrations)
		mock.ExpectRollback()
		sentinel := errors.New("refused")

		_, err := repo.UpdateIntegrationDestinationSlowdowns(ctx, "ws-1", "intg-1",
			func([]domain.DestinationSlowdown) ([]domain.DestinationSlowdown, error) { return nil, sentinel })

		assert.ErrorIs(t, err, sentinel)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a failed write rolls back and is wrapped", func(t *testing.T) {
		repo, mock := newSESPatchRepo(t)
		expectLockedRead(mock, storedIntegrations)
		sentinel := errors.New("jsonb path exploded")
		expectChangeWho(mock)
		mock.ExpectExec(regexp.QuoteMeta(`jsonb_set`)).WillReturnError(sentinel)
		mock.ExpectRollback()

		_, err := repo.UpdateIntegrationDestinationSlowdowns(ctx, "ws-1", "intg-1",
			func(current []domain.DestinationSlowdown) ([]domain.DestinationSlowdown, error) { return current, nil })

		assert.ErrorContains(t, err, "failed to write destination slowdowns")
		assert.ErrorIs(t, err, sentinel)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a failed read, begin and unreadable integrations are wrapped", func(t *testing.T) {
		repo, mock := newSESPatchRepo(t)
		sentinel := errors.New("no connection")
		mock.ExpectBegin().WillReturnError(sentinel)
		_, err := repo.UpdateIntegrationDestinationSlowdowns(ctx, "ws-1", "intg-1", nil)
		assert.ErrorIs(t, err, sentinel)

		repo, mock = newSESPatchRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`FOR UPDATE`)).WillReturnError(sentinel)
		mock.ExpectRollback()
		_, err = repo.UpdateIntegrationDestinationSlowdowns(ctx, "ws-1", "intg-1", nil)
		assert.ErrorContains(t, err, "failed to read integrations")

		repo, mock = newSESPatchRepo(t)
		expectLockedRead(mock, `not json`)
		mock.ExpectRollback()
		_, err = repo.UpdateIntegrationDestinationSlowdowns(ctx, "ws-1", "intg-1", nil)
		assert.ErrorContains(t, err, "failed to decode integrations")
	})

	t.Run("a failed commit is reported", func(t *testing.T) {
		repo, mock := newSESPatchRepo(t)
		expectLockedRead(mock, storedIntegrations)
		expectChangeWho(mock)
		mock.ExpectExec(regexp.QuoteMeta(`jsonb_set`)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit().WillReturnError(errors.New("commit failed"))

		_, err := repo.UpdateIntegrationDestinationSlowdowns(ctx, "ws-1", "intg-1",
			func(current []domain.DestinationSlowdown) ([]domain.DestinationSlowdown, error) { return current, nil })

		assert.ErrorContains(t, err, "failed to commit destination slowdowns")
	})
}
