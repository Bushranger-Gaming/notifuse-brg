package repository

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The lock statements are what puts every writer of several addresses in one global order:
// the keys are distinct and sorted ascending, and the lock function runs on the sorted rows
// (it is in the select list, the order is on the key). A change that dropped the ORDER BY
// would leave each writer locking in the order it happened to meet the rows.
func TestLockEmailAddressesQueries_TakeTheKeysInAscendingOrder(t *testing.T) {
	for name, query := range map[string]string{
		"by address": lockEmailAddressesQuery,
		"by message": lockEmailAddressesOfMessagesQuery,
	} {
		t.Run(name, func(t *testing.T) {
			q := strings.Join(strings.Fields(query), " ")
			assert.Contains(t, q, "SELECT pg_advisory_xact_lock($1::integer, k)")
			assert.Contains(t, q, "SELECT DISTINCT hashtext(lower(", "one lock for each distinct key, whatever the case of the address")
			assert.True(t, strings.HasSuffix(q, "ORDER BY k"), "ascending key order is the global order")
			assert.NotContains(t, q, "pg_advisory_lock(", "a transaction-scoped lock: released with the transaction, never left behind")
		})
	}
}

func TestLockEmailAddresses_RunsInTheCallersTransactionAndNamesTheFailure(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.ValueConverterOption(StringArrayConverter{}))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	t.Run("nothing to lock, nothing sent", func(t *testing.T) {
		require.NoError(t, lockEmailAddresses(context.Background(), db, nil))
		require.NoError(t, lockEmailAddressesOfMessages(context.Background(), db, nil))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a failed lock is an error", func(t *testing.T) {
		sentinel := errors.New("boom")
		mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WillReturnError(sentinel)
		err := lockEmailAddresses(context.Background(), db, []string{"b@example.com", "a@example.com"})
		require.ErrorIs(t, err, sentinel)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
