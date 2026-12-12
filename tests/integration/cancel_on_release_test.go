//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The release's cancelling through the real stack: the real API route, the real
// transaction, the real queue, and the real worker afterwards — the blocked players'
// queued emails are cancelled before any of the held mail goes out, everyone else's go
// out, and the cancelled ones are never sent.

// updateSenderDomain posts senderDomains.update and answers the record and the release
// numbers the route returned.
func updateSenderDomain(t *testing.T, client *testutil.APIClient, body map[string]interface{}) (*domain.SenderDomain, domain.SenderDomainReleaseCounts) {
	t.Helper()
	resp, err := client.Post("/api/senderDomains.update", body)
	require.NoError(t, err)
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, string(raw))
	var answer struct {
		SenderDomain *domain.SenderDomain             `json:"sender_domain"`
		Release      domain.SenderDomainReleaseCounts `json:"release"`
	}
	require.NoError(t, json.Unmarshal(raw, &answer))
	require.NotNil(t, answer.SenderDomain)
	return answer.SenderDomain, answer.Release
}

func TestReleaseCancelsBlockedPlayersQueuedEmailsThroughTheAPI(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()
	factory := suite.DataFactory
	client := suite.APIClient

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))
	integration, err := factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind:    domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{domain.NewEmailSender("news@held.example.test", "News")},
		SMTP:    &domain.SMTPSettings{Host: "localhost", Port: 1025},
	}))
	require.NoError(t, err)

	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)
	holdSenderDomain(t, db, "held.example.test")

	// The players: one self-excluded, one disabled, one clean.
	flagContact := func(email, selfExcluded, disabled string) {
		t.Helper()
		_, err := factory.CreateContact(workspace.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		_, err = db.Exec(`UPDATE contacts SET custom_string_3 = NULLIF($1, ''), custom_string_5 = NULLIF($2, '') WHERE email = $3`,
			selfExcluded, disabled, email)
		require.NoError(t, err)
	}
	flagContact("excluded@example.test", "true", "")
	flagContact("disabled@example.test", "", "true")
	flagContact("clean@example.test", "", "")

	require.NoError(t, testutil.ClearMailpitMessages(t))
	subject := "Cancel on release " + testutil.GenerateRandomString(8)
	queueRepo := suite.ServerManager.GetApp().GetEmailQueueRepository()
	ctx := context.Background()
	require.NoError(t, queueRepo.Enqueue(ctx, workspace.ID, []*domain.EmailQueueEntry{
		queueRow(integration.ID, "bc-cancel", "news@held.example.test", "excluded@example.test", subject),
		queueRow(integration.ID, "bc-cancel", "news@held.example.test", "disabled@example.test", subject),
		queueRow(integration.ID, "bc-cancel", "news@held.example.test", "clean@example.test", subject),
	}))

	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)

	queueStatuses := func() map[string]domain.EmailQueueStatus {
		rows, err := queueRepo.GetBySourceID(ctx, workspace.ID, domain.EmailQueueSourceBroadcast, "bc-cancel")
		require.NoError(t, err)
		byEmail := map[string]domain.EmailQueueStatus{}
		for _, row := range rows {
			byEmail[row.ContactEmail] = row.Status
		}
		return byEmail
	}

	t.Run("the preview answers the numbers and changes nothing", func(t *testing.T) {
		record, release := updateSenderDomain(t, client, map[string]interface{}{
			"workspace_id": workspace.ID,
			"domain":       "held.example.test",
			"state":        "active",
			"preview":      true,
		})
		assert.Equal(t, domain.SenderDomainStateActive, record.State,
			"the preview answers the record the request would make, not the one that stands")
		assert.Equal(t, domain.SenderDomainReleaseCounts{
			ReleasedWaiting:       1, // clean
			Cancelled:             2,
			CancelledSelfExcluded: 1, // excluded
			CancelledDisabled:     1, // disabled
		}, release)

		var stillHeld string
		require.NoError(t, db.QueryRow(`SELECT state FROM sender_domains WHERE domain = 'held.example.test'`).Scan(&stillHeld))
		assert.Equal(t, domain.SenderDomainStateHeldManual, stillHeld, "the hold stands after a preview")
		for email, status := range queueStatuses() {
			assert.Equal(t, domain.EmailQueueStatusPending, status, "%s is still waiting", email)
		}
	})

	t.Run("the release cancels the blocked players' mail first, and answers the same numbers", func(t *testing.T) {
		record, release := updateSenderDomain(t, client, map[string]interface{}{
			"workspace_id": workspace.ID,
			"domain":       "held.example.test",
			"state":        "active",
			"state_reason": "the provider fixed it",
		})
		assert.Equal(t, domain.SenderDomainStateActive, record.State)
		assert.Equal(t, domain.SenderDomainReleaseCounts{
			ReleasedWaiting:       1,
			Cancelled:             2,
			CancelledSelfExcluded: 1,
			CancelledDisabled:     1,
		}, release, "numbers only, in the answer as in the preview")

		statuses := queueStatuses()
		assert.Equal(t, domain.EmailQueueStatusCancelled, statuses["excluded@example.test"])
		assert.Equal(t, domain.EmailQueueStatusCancelled, statuses["disabled@example.test"])
	})

	t.Run("the worker sends what was released and never what was cancelled", func(t *testing.T) {
		workerCtx, cancelWorker := context.WithCancel(context.Background())
		defer cancelWorker()
		require.NoError(t, suite.ServerManager.StartBackgroundWorkers(workerCtx))

		testutil.WaitForCondition(t, func() bool {
			delivered, err := testutil.GetMailpitMessagesByRecipient(t, subject)
			return err == nil && len(delivered["clean@example.test"]) == 1
		}, 60*time.Second, "waiting for the released email")

		time.Sleep(5 * time.Second)
		delivered, err := testutil.GetMailpitMessagesByRecipient(t, subject)
		require.NoError(t, err)
		assert.Len(t, delivered["clean@example.test"], 1, "the unblocked player was mailed")
		assert.Empty(t, delivered["excluded@example.test"], "the self-excluded player was never mailed")
		assert.Empty(t, delivered["disabled@example.test"], "the disabled player was never mailed")

		var lastError string
		require.NoError(t, db.QueryRow(`SELECT last_error FROM email_queue WHERE contact_email = 'excluded@example.test'`).
			Scan(&lastError))
		assert.Equal(t, domain.EmailQueueCancelExcludedReason, lastError)
		var cancelled int
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM email_queue WHERE status = 'cancelled'`).Scan(&cancelled))
		assert.Equal(t, 2, cancelled, "the two cancelled rows are kept, not deleted: each is the record of who was not reached")
	})

	t.Run("raising the cap from 0 releases too, through the same route", func(t *testing.T) {
		_, err := db.Exec(`UPDATE sender_domains SET daily_cap = 0, state = 'active' WHERE domain = 'held.example.test'`)
		require.NoError(t, err)
		flagContact("late@example.test", "true", "")
		require.NoError(t, queueRepo.Enqueue(ctx, workspace.ID, []*domain.EmailQueueEntry{
			queueRow(integration.ID, "bc-cancel-2", "news@held.example.test", "late@example.test", subject),
		}))

		_, release := updateSenderDomain(t, client, map[string]interface{}{
			"workspace_id": workspace.ID,
			"domain":       "held.example.test",
			"daily_cap":    480,
		})
		assert.EqualValues(t, 1, release.CancelledSelfExcluded,
			fmt.Sprintf("the cap raised from 0 is a release, and its numbers are answered: %+v", release))
		row, err := queueRepo.GetBySourceAndContact(ctx, workspace.ID, domain.EmailQueueSourceBroadcast, "bc-cancel-2", "late@example.test")
		require.NoError(t, err)
		require.Len(t, row, 1)
		assert.Equal(t, domain.EmailQueueStatusCancelled, row[0].Status)
	})
}
