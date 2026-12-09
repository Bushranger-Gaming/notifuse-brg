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

// TestEmailQueueRowWhoseSenderMoved splits a workspace's one email integration in two while
// rows are queued on it, as an operator does to give each sending domain its own integration
// and rate limit. A row carries the From of the sender it was queued with, and only the
// integration that owns that address may send as it. A row whose sender moved to the other
// integration used to be failed for good by the worker; it is now handed to the integration
// that owns the sender and sent from there. A row whose From nobody owns is still refused.
func TestEmailQueueRowWhoseSenderMoved(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()

	factory := suite.DataFactory
	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))

	// "old" is the marketing integration; "new" owns the sender that moved to it
	old, err := factory.SetupWorkspaceWithSMTPProvider(workspace.ID)
	require.NoError(t, err)
	moved := domain.NewEmailSender("moved@notifuse.test", "Moved Domain")
	moved.ID = "sender-moved"
	owner, err := factory.CreateMailpitSMTPIntegration(workspace.ID,
		testutil.WithIntegrationName("Moved domain"),
		testutil.WithIntegrationEmailProvider(domain.EmailProvider{
			Kind:               domain.EmailProviderKindSMTP,
			Senders:            []domain.EmailSender{moved},
			SMTP:               &domain.SMTPSettings{Host: "localhost", Port: 1025},
			RateLimitPerMinute: 6000,
		}))
	require.NoError(t, err)
	require.NotEqual(t, old.ID, owner.ID)

	queueRepo := suite.ServerManager.GetApp().GetEmailQueueRepository()
	ctx := context.Background()

	t.Run("the repository moves a claimed row, with the owner's kind and rate, and gives back the attempt", func(t *testing.T) {
		entry := testutil.CreateTestEmailQueueEntry(old.ID, "repo-move@example.com", "broadcast-repo", domain.EmailQueueSourceBroadcast)
		entry.Payload.FromAddress = "moved@notifuse.test"
		entry.Payload.RateLimitPerMinute = 25
		require.NoError(t, queueRepo.Enqueue(ctx, workspace.ID, []*domain.EmailQueueEntry{entry}))
		require.NoError(t, queueRepo.MarkAsProcessing(ctx, workspace.ID, entry.ID))

		// Not the integration it was claimed on: nothing moves
		changed, err := queueRepo.RebindToIntegration(ctx, workspace.ID, entry.ID, "someone-else", owner.ID, domain.EmailProviderKindSES, 77)
		require.NoError(t, err)
		assert.False(t, changed)

		changed, err = queueRepo.RebindToIntegration(ctx, workspace.ID, entry.ID, old.ID, owner.ID, domain.EmailProviderKindSES, 77)
		require.NoError(t, err)
		require.True(t, changed)

		rows, err := queueRepo.GetBySourceID(ctx, workspace.ID, domain.EmailQueueSourceBroadcast, "broadcast-repo")
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, domain.EmailQueueStatusPending, rows[0].Status)
		assert.Equal(t, owner.ID, rows[0].IntegrationID)
		assert.Equal(t, domain.EmailProviderKindSES, rows[0].ProviderKind)
		assert.Equal(t, 77, rows[0].Payload.RateLimitPerMinute)
		assert.Equal(t, 0, rows[0].Attempts, "the claim counted one attempt, and it is given back")
		assert.Equal(t, "moved@notifuse.test", rows[0].Payload.FromAddress, "the From is the one it was queued with")

		// It is no longer claimed: a second move changes nothing
		changed, err = queueRepo.RebindToIntegration(ctx, workspace.ID, entry.ID, old.ID, owner.ID, domain.EmailProviderKindSES, 77)
		require.NoError(t, err)
		assert.False(t, changed)
		require.NoError(t, queueRepo.Delete(ctx, workspace.ID, entry.ID))
	})

	t.Run("a retry takes the target's provider kind and rate limit with the rows it requeues", func(t *testing.T) {
		entry := testutil.CreateTestEmailQueueEntry(old.ID, "retry-move@example.com", "broadcast-retry", domain.EmailQueueSourceBroadcast)
		entry.Payload.FromAddress = "moved@notifuse.test"
		require.NoError(t, queueRepo.Enqueue(ctx, workspace.ID, []*domain.EmailQueueEntry{entry}))
		require.NoError(t, queueRepo.MarkAsProcessing(ctx, workspace.ID, entry.ID))
		require.NoError(t, queueRepo.MarkAsPermanentlyFailed(ctx, workspace.ID, entry.ID, "from address moved@notifuse.test is not a sender of integration "+old.ID))

		routes, err := queueRepo.ListTerminallyFailedRoutes(ctx, workspace.ID, domain.EmailQueueSourceBroadcast, "broadcast-retry")
		require.NoError(t, err)
		require.Len(t, routes, 1)
		routes[0].TargetIntegrationID = owner.ID
		routes[0].TargetProviderKind = domain.EmailProviderKindSES
		routes[0].TargetRateLimitPerMinute = 6000

		requeued, err := queueRepo.ResetTerminallyFailedBySource(ctx, workspace.ID, domain.EmailQueueSourceBroadcast, "broadcast-retry", routes)
		require.NoError(t, err)
		require.Equal(t, int64(1), requeued)

		rows, err := queueRepo.GetBySourceID(ctx, workspace.ID, domain.EmailQueueSourceBroadcast, "broadcast-retry")
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, owner.ID, rows[0].IntegrationID)
		assert.Equal(t, domain.EmailProviderKindSES, rows[0].ProviderKind)
		assert.Equal(t, 6000, rows[0].Payload.RateLimitPerMinute)
		assert.Equal(t, domain.EmailQueueStatusPending, rows[0].Status)
		require.NoError(t, queueRepo.Delete(ctx, workspace.ID, entry.ID))
	})

	// The real worker, the real queue and Mailpit
	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()
	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(workerCtx))
	require.NoError(t, testutil.ClearMailpitMessages(t))

	subject := "Sender moved " + testutil.GenerateRandomString(8)
	row := func(to, from, senderID string) *domain.EmailQueueEntry {
		entry := testutil.CreateTestEmailQueueEntry(old.ID, to, "broadcast-moved", domain.EmailQueueSourceBroadcast)
		entry.Payload.Subject = subject
		entry.Payload.FromAddress = from
		entry.Payload.SenderID = senderID
		entry.Payload.ResolvedSenderID = senderID
		return entry
	}
	movedRow := row("moved-owner@example.com", "moved@notifuse.test", "sender-moved")
	ownRow := row("still-old@example.com", "noreply@notifuse.test", "")
	ghostRow := row("ghost-sender@example.com", "ghost@notifuse.test", "")
	require.NoError(t, queueRepo.Enqueue(ctx, workspace.ID, []*domain.EmailQueueEntry{movedRow, ownRow, ghostRow}))

	t.Run("a row whose sender moved is sent from the sender's address, through the integration that owns it", func(t *testing.T) {
		results, err := testutil.CheckMailpitForRecipients(t, subject,
			[]string{"moved-owner@example.com", "still-old@example.com"}, 40*time.Second)
		require.NoError(t, err)
		assert.True(t, results["moved-owner@example.com"], "the moved row is delivered")
		assert.True(t, results["still-old@example.com"], "a row the old integration still owns is delivered as before")

		// From the delivered email: the address the row was queued with
		msg, err := waitForEmailAndGetMessage(t, "moved-owner@example.com", 10*time.Second)
		require.NoError(t, err)
		assert.Equal(t, "moved@notifuse.test", msg.From.Address)
	})

	t.Run("a row whose From nobody owns is refused for good, and nothing is sent for it", func(t *testing.T) {
		require.NoError(t, testutil.WaitForQueueEmpty(t, queueRepo, workspace.ID, 30*time.Second))

		rows, err := queueRepo.GetBySourceID(ctx, workspace.ID, domain.EmailQueueSourceBroadcast, "broadcast-moved")
		require.NoError(t, err)
		require.Len(t, rows, 1, "only the refused row is left: the other two were sent and removed")
		assert.Equal(t, ghostRow.ID, rows[0].ID)
		assert.Equal(t, domain.EmailQueueStatusFailed, rows[0].Status)
		assert.Nil(t, rows[0].NextRetryAt, "given up on, not waiting for a retry")
		require.NotNil(t, rows[0].LastError)
		assert.Contains(t, *rows[0].LastError, "ghost@notifuse.test")

		results, err := testutil.CheckMailpitForRecipients(t, subject, []string{"ghost-sender@example.com"}, 3*time.Second)
		require.NoError(t, err)
		assert.False(t, results["ghost-sender@example.com"])
	})
}
