//go:build integration
// +build integration

package integration

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A revived message's history row says failed from the attempt before. The worker marks it sent just
// before it calls the provider; when the provider then refuses the message and, meanwhile, somebody
// has taken a lock on the history row, the refusal cannot be written, and the row would be left
// saying sent for an email that was not: for good, if it was the last attempt. These tests run the
// real worker against a relay that takes the lock itself at the moment it refuses, and pin that the
// queue row is then neither retried nor given up on: it is put back, out of the window, and the next
// attempt marks the history row again and writes the failure.
func TestEmailQueueFailedAttemptWhoseHistoryWriteIsLockedIsNotSettled(t *testing.T) {
	testutil.SkipIfShort(t)

	cases := []struct {
		name string
		// relay says how the relay refuses at first
		relay string
		// maxAttempts is the queue row's: one makes the first refusal the last attempt
		maxAttempts int
		// finish says what the queue row is once the failure can be written
		finish func(t *testing.T, row *domain.EmailQueueEntry)
		// after is how the relay refuses once the lock is gone
		after string
	}{
		{
			name:        "an ordinary provider failure on the last attempt",
			relay:       refuseLogin,
			maxAttempts: 1,
			after:       refuseLogin,
			finish: func(t *testing.T, row *domain.EmailQueueEntry) {
				assert.Equal(t, domain.EmailQueueStatusFailed, row.Status)
				assert.Nil(t, row.NextRetryAt, "given up on, now that its failure is on record")
			},
		},
		{
			name:        "a refusal for the sending pace",
			relay:       refusePace,
			maxAttempts: 3,
			after:       refuseLogin,
			finish: func(t *testing.T, row *domain.EmailQueueEntry) {
				assert.Equal(t, domain.EmailQueueStatusFailed, row.Status, "the second refusal is an ordinary one, retried later")
				require.NotNil(t, row.NextRetryAt)
			},
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			testutil.SetupTestEnvironment()
			defer testutil.CleanupTestEnvironment()

			suite := testutil.NewIntegrationTestSuite(t, appFactory)
			defer suite.Cleanup()
			factory := suite.DataFactory
			app := suite.ServerManager.GetApp()
			ctx := context.Background()

			user, err := factory.CreateUser()
			require.NoError(t, err)
			workspace, err := factory.CreateWorkspace()
			require.NoError(t, err)
			require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))
			db, err := factory.GetWorkspaceDB(workspace.ID)
			require.NoError(t, err)

			relay := startRefusingSMTP(t)
			relay.setMode(tc.relay)
			integration, err := factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
				Kind:               domain.EmailProviderKindSMTP,
				Senders:            resendSenders(),
				SMTP:               &domain.SMTPSettings{Host: "127.0.0.1", Port: relay.Port(), Username: "user", Password: "wrong"},
				RateLimitPerMinute: 6000,
			}))
			require.NoError(t, err)
			queueRepo := app.GetEmailQueueRepository()

			// The revived row: its history row says failed from the attempt of two days ago
			sourceID := "locked-" + testutil.GenerateRandomString(6)
			entry := testutil.CreateTestEmailQueueEntry(integration.ID, strings.ToLower("locked-"+testutil.GenerateRandomString(6))+"@example.com", sourceID, domain.EmailQueueSourceBroadcast)
			entry.MaxAttempts = tc.maxAttempts
			insertFailedHistory(t, db, entry.MessageID, entry.ContactEmail, entry.TemplateID, sourceID)
			require.NoError(t, queueRepo.Enqueue(ctx, workspace.ID, []*domain.EmailQueueEntry{entry}))

			// The relay takes the lock on the history row at the moment it refuses: the mark was written
			// before the provider was called, while the row was free
			var lock *sql.Tx
			relay.onceBeforeRefusal(func() {
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					return
				}
				if _, err := tx.Exec(`UPDATE message_history SET updated_at = updated_at WHERE id = $1`, entry.MessageID); err != nil {
					_ = tx.Rollback()
					return
				}
				lock = tx
			})
			defer func() {
				if lock != nil {
					_ = lock.Rollback()
				}
			}()

			worker := app.GetEmailQueueWorker()
			setHistoryWriteTimeout(worker, 2*time.Second)
			workerCtx, cancelWorker := context.WithCancel(context.Background())
			defer cancelWorker()
			require.NoError(t, suite.ServerManager.StartBackgroundWorkers(workerCtx))

			// 1. The refusal could not be written. The queue row is put back, due later, with its attempt
			// returned: not failed, not given up on, not given back to be sent at once.
			var got *domain.EmailQueueEntry
			deadline := time.Now().Add(40 * time.Second)
			for time.Now().Before(deadline) {
				rows, err := queueRepo.GetBySourceID(ctx, workspace.ID, domain.EmailQueueSourceBroadcast, sourceID)
				require.NoError(t, err)
				require.Len(t, rows, 1)
				got = rows[0]
				if got.Status != domain.EmailQueueStatusProcessing && relay.auths.Load() > 0 {
					break
				}
				time.Sleep(250 * time.Millisecond)
			}
			require.NotNil(t, got)
			require.NotNil(t, lock, "the relay took the lock while the provider was mid-call")
			assert.Equal(t, domain.EmailQueueStatusPending, got.Status,
				"the refusal could not be recorded, so the row waits for an attempt that can record it: it is not settled")
			require.NotNil(t, got.NextRetryAt, "due later, so the fetch passes it by")
			assert.True(t, got.NextRetryAt.After(time.Now()))
			assert.Equal(t, 0, got.Attempts, "the attempt is given back")

			// Meanwhile the history row still reads sent, from the mark: that is what the next attempt corrects
			interim := readHistoryState(t, db, entry.MessageID)
			assert.Nil(t, interim.FailedAt)

			// 2. The lock goes, the relay refuses as an ordinary one now, and the row's time comes: the
			// next attempt marks the history row again, is refused again, and this time the failure is
			// written, over a row dated at this attempt.
			require.NoError(t, lock.Rollback())
			lock = nil
			relay.setMode(tc.after)
			resumedAt := time.Now().UTC()
			_, err = db.Exec(`UPDATE email_queue SET next_retry_at = NOW() - INTERVAL '1 second' WHERE id = $1`, entry.ID)
			require.NoError(t, err)

			var final historyState
			testutil.WaitForCondition(t, func() bool {
				final = readHistoryState(t, db, entry.MessageID)
				return final.Found && final.FailedAt != nil
			}, 40*time.Second, "the failure of the second attempt to be written to the history row")
			require.NotNil(t, final.StatusInfo)
			assert.Contains(t, *final.StatusInfo, "535", "it is the refusal of the second attempt")
			assert.True(t, final.SentAt.After(resumedAt.Add(-time.Second)),
				"the row is dated at the second attempt, not at the revived row's first one")

			rows, err := queueRepo.GetBySourceID(ctx, workspace.ID, domain.EmailQueueSourceBroadcast, sourceID)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			tc.finish(t, rows[0])
		})
	}
}

// How many times a row has been moved aside is on the row, so a worker that starts later finds it
// where the last one left it. The first row has been moved aside six times by workers that are gone:
// the next time is its seventh, and it is given up on. The second has never been: it is moved aside
// and the count, one, is on its payload. A retry that revives the given-up row starts the count
// again.
func TestEmailQueueMovedAsideCountIsOnTheRow(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()
	factory := suite.DataFactory
	app := suite.ServerManager.GetApp()
	ctx := context.Background()

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))
	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	integration, err := factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind:               domain.EmailProviderKindSMTP,
		Senders:            resendSenders(),
		SMTP:               &domain.SMTPSettings{Host: testutil.TestSMTPHost(), Port: testutil.TestSMTPPort()},
		RateLimitPerMinute: 6000,
	}))
	require.NoError(t, err)
	queueRepo := app.GetEmailQueueRepository()

	sourceID := "aside-" + testutil.GenerateRandomString(6)
	subject := "Moved aside " + testutil.GenerateRandomString(8)
	var rows []*domain.EmailQueueEntry
	for i := 0; i < 2; i++ {
		entry := testutil.CreateTestEmailQueueEntry(integration.ID, fmt.Sprintf("aside-%d-%s@example.com", i, strings.ToLower(testutil.GenerateRandomString(5))), sourceID, domain.EmailQueueSourceBroadcast)
		entry.Payload.Subject = subject
		insertFailedHistory(t, db, entry.MessageID, entry.ContactEmail, entry.TemplateID, sourceID)
		rows = append(rows, entry)
		time.Sleep(20 * time.Millisecond)
	}
	require.NoError(t, queueRepo.Enqueue(ctx, workspace.ID, rows))
	spent, fresh := rows[0], rows[1]

	// What workers that are gone left on the first row
	_, err = db.Exec(`UPDATE email_queue SET payload = jsonb_set(payload, '{moved_aside}', '6'::jsonb) WHERE id = $1`, spent.ID)
	require.NoError(t, err)

	// Somebody else holds both history rows
	lock, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	released := false
	release := func() {
		if !released {
			released = true
			_ = lock.Rollback()
		}
	}
	defer release()
	_, err = lock.Exec(`UPDATE message_history SET updated_at = updated_at WHERE id = ANY($1)`, pq.Array([]string{spent.MessageID, fresh.MessageID}))
	require.NoError(t, err)

	worker := app.GetEmailQueueWorker()
	setHistoryWriteTimeout(worker, 1*time.Second)
	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()
	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(workerCtx))

	var spentRow, freshRow *domain.EmailQueueEntry
	deadline := time.Now().Add(40 * time.Second)
	for time.Now().Before(deadline) {
		got, err := queueRepo.GetBySourceID(ctx, workspace.ID, domain.EmailQueueSourceBroadcast, sourceID)
		require.NoError(t, err)
		spentRow, freshRow = nil, nil
		for _, row := range got {
			if row.ID == spent.ID {
				spentRow = row
			} else {
				freshRow = row
			}
		}
		if spentRow != nil && freshRow != nil && spentRow.Status == domain.EmailQueueStatusFailed && freshRow.Status == domain.EmailQueueStatusPending && freshRow.NextRetryAt != nil {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	require.NotNil(t, spentRow)
	require.NotNil(t, freshRow)

	assert.Equal(t, domain.EmailQueueStatusFailed, spentRow.Status, "the seventh time is the last: the count the earlier workers left is on the row")
	assert.Nil(t, spentRow.NextRetryAt, "given up on, not waiting for a retry")
	require.NotNil(t, spentRow.LastError)
	assert.Contains(t, *spentRow.LastError, "given up after 7 tries")

	assert.Equal(t, domain.EmailQueueStatusPending, freshRow.Status)
	require.NotNil(t, freshRow.NextRetryAt)
	var count sql.NullString
	require.NoError(t, db.QueryRow(`SELECT payload->>'moved_aside' FROM email_queue WHERE id = $1`, fresh.ID).Scan(&count))
	assert.Equal(t, "1", count.String, "the first time is on the row, where a worker that starts later finds it")

	// A retry that revives the given-up row starts its count again
	release()
	routes, err := queueRepo.ListTerminallyFailedRoutes(ctx, workspace.ID, domain.EmailQueueSourceBroadcast, sourceID)
	require.NoError(t, err)
	require.Len(t, routes, 1)
	routes[0].TargetIntegrationID = integration.ID
	routes[0].TargetProviderKind = domain.EmailProviderKindSMTP
	routes[0].TargetRateLimitPerMinute = 6000
	// the worker is stopped while the row is revived, so that it is read as the retry left it
	cancelWorker()
	time.Sleep(500 * time.Millisecond)
	requeued, err := queueRepo.ResetTerminallyFailedBySource(ctx, workspace.ID, domain.EmailQueueSourceBroadcast, sourceID, routes)
	require.NoError(t, err)
	require.Equal(t, int64(1), requeued)
	var has bool
	require.NoError(t, db.QueryRow(`SELECT jsonb_exists(payload, 'moved_aside') FROM email_queue WHERE id = $1`, spent.ID).Scan(&has))
	assert.False(t, has, "a revived row has a budget of its own again")
}
