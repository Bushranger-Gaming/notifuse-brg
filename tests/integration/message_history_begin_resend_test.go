//go:build integration
// +build integration

package integration

import (
	"context"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMessageHistoryBeginResend pins, against PostgreSQL, the write the worker makes just before
// it sends a message again: it marks a message whose last attempt failed as sent, now, and does
// nothing to any other. The worker makes it before every provider call (it is how a message that
// failed before is told from one sent for the first time), so the statement for a message with no
// failed row is the common case, and its cost is logged.
func TestMessageHistoryBeginResend(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()
	factory := suite.DataFactory
	ctx := context.Background()

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))
	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)
	repo := suite.ServerManager.GetApp().GetMessageHistoryRepository()

	write := func(id string, at time.Time, failure string) {
		message := &domain.MessageHistory{
			ID: id, ContactEmail: "begin-resend@example.com", TemplateID: "tpl-resend", TemplateVersion: 1, Channel: "email",
			SentAt: at, CreatedAt: at, UpdatedAt: at,
		}
		if failure != "" {
			message.FailedAt = &at
			message.StatusInfo = &failure
		}
		require.NoError(t, repo.Upsert(ctx, workspace.ID, testutil.TestSecretKey, message))
	}

	longAgo := time.Now().UTC().Add(-72 * time.Hour).Truncate(time.Millisecond)
	now := time.Now().UTC().Truncate(time.Millisecond)

	t.Run("a failed message is marked as sent now, and its delivery events are kept", func(t *testing.T) {
		id := "begin-" + testutil.GenerateRandomString(8)
		write(id, longAgo, "535 refused")
		deliveredAt := longAgo.Add(time.Second)
		_, err := db.Exec(`UPDATE message_history SET delivered_at = $2 WHERE id = $1`, id, deliveredAt)
		require.NoError(t, err)

		resent, err := repo.BeginResend(ctx, workspace.ID, id, now)
		require.NoError(t, err)
		assert.True(t, resent)

		got := readHistoryState(t, db, id)
		assert.Nil(t, got.FailedAt)
		assert.Nil(t, got.StatusInfo)
		assert.WithinDuration(t, now, got.SentAt, time.Millisecond)
		var kept *time.Time
		require.NoError(t, db.QueryRow(`SELECT delivered_at FROM message_history WHERE id = $1`, id).Scan(&kept))
		require.NotNil(t, kept)
		assert.WithinDuration(t, deliveredAt, *kept, time.Millisecond)
	})

	t.Run("a message that does not say failed, or has no row, is left alone", func(t *testing.T) {
		sent := "begin-" + testutil.GenerateRandomString(8)
		write(sent, longAgo, "")
		resent, err := repo.BeginResend(ctx, workspace.ID, sent, now)
		require.NoError(t, err)
		assert.False(t, resent)
		assert.WithinDuration(t, longAgo, readHistoryState(t, db, sent).SentAt, time.Millisecond)

		resent, err = repo.BeginResend(ctx, workspace.ID, "begin-no-such-message", now)
		require.NoError(t, err)
		assert.False(t, resent)
		assert.False(t, readHistoryState(t, db, "begin-no-such-message").Found, "no row is made for a message that has none")
	})

	t.Run("a row somebody else holds makes it wait, and the deadline ends the wait", func(t *testing.T) {
		id := "begin-" + testutil.GenerateRandomString(8)
		write(id, longAgo, "535 refused")
		lock, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer lock.Rollback()
		_, err = lock.Exec(`UPDATE message_history SET updated_at = updated_at WHERE id = $1`, id)
		require.NoError(t, err)

		waitCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		defer cancel()
		started := time.Now()
		resent, err := repo.BeginResend(waitCtx, workspace.ID, id, now)
		require.Error(t, err)
		assert.False(t, resent)
		assert.Less(t, time.Since(started), 5*time.Second, "the wait ended at the deadline, not when the lock went")

		require.NoError(t, lock.Rollback())
		assert.NotNil(t, readHistoryState(t, db, id).FailedAt, "nothing was written")
	})

	t.Run("what it costs a send that is not a re-send", func(t *testing.T) {
		const calls = 300
		started := time.Now()
		for i := 0; i < calls; i++ {
			_, err := repo.BeginResend(ctx, workspace.ID, "begin-cost-"+testutil.GenerateRandomString(6), now)
			require.NoError(t, err)
		}
		t.Logf("BeginResend for a message with no failed row: %s a call over %d calls", time.Since(started)/calls, calls)
	})
}
