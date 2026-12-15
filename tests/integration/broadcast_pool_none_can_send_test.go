//go:build integration

package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A broadcast variation with a sender pool, through the real stack (the real pick, the real route, the
// real queue and worker, PostgreSQL and Mailpit): when nobody of the pool can send, because its senders
// were removed from their integration, the broadcast pauses with a reason that says so. Nothing is
// queued or sent from the template's sender or from the default sender of the integration, and once a
// sender of the pool is back, resuming the broadcast sends the audience through the pool.

func TestBroadcastPoolNoneCanSendPauses(t *testing.T) {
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

	// The marketing integration owns the template's sender and, apart from it, the default sender of the
	// workspace: the two the broadcast must never fall back to, and told apart by the control below. The
	// pool lives on a second integration. The pool's senders carry UUIDs: a save of the integration
	// keeps a sender's ID only when it is one, and the pool names its senders by ID, so the senders put
	// back below are the same senders.
	defaultSender := domain.EmailSender{ID: "bcast-none-default", Email: "default@marketing.example.test", Name: "Default", IsDefault: true}
	marketingSender := domain.EmailSender{ID: "bcast-none-mkt", Email: "mkt@marketing.example.test", Name: "Marketing"}
	poolA := domain.EmailSender{ID: uuid.New().String(), Email: "pool-a@pool.example.test", Name: "Pool A"}
	poolB := domain.EmailSender{ID: uuid.New().String(), Email: "pool-b@pool.example.test", Name: "Pool B"}
	keeper := domain.EmailSender{ID: uuid.New().String(), Email: "keeper@pool.example.test", Name: "Keeper", IsDefault: true}
	_, err = factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind:               domain.EmailProviderKindSMTP,
		Senders:            []domain.EmailSender{defaultSender, marketingSender},
		SMTP:               &domain.SMTPSettings{Host: testutil.TestSMTPHost(), Port: testutil.TestSMTPPort()},
		RateLimitPerMinute: 2000,
	}))
	require.NoError(t, err)
	poolIntegration, err := factory.CreateMailpitSMTPIntegration(workspace.ID,
		testutil.WithIntegrationName("Integration of the pool"),
		testutil.WithIntegrationEmailProvider(domain.EmailProvider{
			Kind:               domain.EmailProviderKindSMTP,
			Senders:            []domain.EmailSender{keeper, poolA, poolB},
			SMTP:               &domain.SMTPSettings{Host: testutil.TestSMTPHost(), Port: testutil.TestSMTPPort()},
			RateLimitPerMinute: 2000,
		}))
	require.NoError(t, err)

	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()
	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(workerCtx))
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)
	require.NoError(t, testutil.ClearMailpitMessages(t))

	const subject = "Broadcast pool none"
	template, err := factory.CreateTemplate(workspace.ID,
		testutil.WithTemplateName("Broadcast pool none"), testutil.WithTemplateSubject(subject),
		withTemplateSender(marketingSender))
	require.NoError(t, err)
	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	poolSettings := map[string]interface{}{
		"enabled":           false,
		"sample_percentage": 100,
		"variations": []map[string]interface{}{{
			"variation_name": "Default",
			"template_id":    template.ID,
			"sender_pool": map[string]interface{}{"mode": "random", "senders": []map[string]interface{}{
				{"sender_id": poolA.ID, "weight": 50}, {"sender_id": poolB.ID, "weight": 50},
			}},
		}},
	}
	poolFroms := []string{poolA.Email, poolB.Email}
	// receivedBy lists the senders the audience was sent from, by recipient
	receivedFrom := func(t *testing.T, emails []string) map[string]string {
		t.Helper()
		got := map[string]string{}
		for _, email := range emails {
			msg, err := waitForEmailByRecipientAddr(t, email, 60*time.Second)
			require.NoError(t, err, "%s should have received the broadcast", email)
			got[email] = msg.From.Address
		}
		return got
	}

	t.Run("a pool that can send sends through its own senders", func(t *testing.T) {
		listID, emails := senderOverrideAudience(t, factory, workspace.ID, "pool-ok", 4)
		broadcastID := createSenderOverrideBroadcast(t, client, workspace.ID, "Pool that can send", listID, poolSettings)
		sendSenderOverrideBroadcast(t, client, workspace.ID, broadcastID, "processed", "completed")
		for email, from := range receivedFrom(t, emails) {
			assert.Contains(t, poolFroms, from, "%s: sent from a sender of the pool", email)
		}
	})

	t.Run("every sender of the pool removed from its integration: the broadcast pauses and nothing is sent from another sender", func(t *testing.T) {
		listID, emails := senderOverrideAudience(t, factory, workspace.ID, "pool-none", 5)
		broadcastID := createSenderOverrideBroadcast(t, client, workspace.ID, "Pool with nobody to send", listID, poolSettings)

		// The pool's senders were valid when the broadcast was saved; now they are gone, as settings do
		// when someone deletes them
		setIntegrationSenders(t, client, workspace.ID, poolIntegration.ID, []domain.EmailSender{keeper})
		require.NoError(t, testutil.ClearMailpitMessages(t))

		resp, err := client.ScheduleBroadcast(map[string]interface{}{"workspace_id": workspace.ID, "id": broadcastID, "send_now": true})
		require.NoError(t, err)
		body, _ := client.ReadBody(resp)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, "schedule broadcast: %s", body)

		status, err := testutil.WaitForBroadcastStatusWithExecution(t, client, broadcastID, []string{"paused"}, 90*time.Second)
		require.NoError(t, err, "a broadcast whose pool has nobody to send must pause, not send from the template's sender, run on or fail")
		assert.Equal(t, "paused", status)

		stored := getSenderOverrideBroadcast(t, client, broadcastID)
		assert.Equal(t, "paused", stored.Status)
		assert.True(t, strings.HasPrefix(stored.PauseReason, "Sender pool has no sender that can send marketing email"), "pause reason: %q", stored.PauseReason)
		assert.Contains(t, stored.PauseReason, template.ID, "the reason names the variation")

		// Give the queue worker time to send anything that had been enqueued
		time.Sleep(5 * time.Second)
		byRecipient, err := testutil.GetMailpitMessagesByRecipient(t, subject)
		require.NoError(t, err)
		for _, email := range emails {
			assert.Empty(t, byRecipient[email], "%s: nothing was sent: not from the template's sender, not from the default sender, not from the integration's remaining sender", email)
		}
		var queued int
		require.NoError(t, db.QueryRow(`SELECT count(*) FROM email_queue WHERE source_id = $1`, broadcastID).Scan(&queued))
		assert.Zero(t, queued, "nothing was queued for the broadcast either")

		// Resumed while nobody of the pool can send, it pauses again and still sends nothing
		resume := func() {
			resumeResp, err := client.ResumeBroadcast(map[string]interface{}{"workspace_id": workspace.ID, "id": broadcastID})
			require.NoError(t, err)
			resumeBody, _ := client.ReadBody(resumeResp)
			_ = resumeResp.Body.Close()
			require.Equal(t, http.StatusOK, resumeResp.StatusCode, "resume broadcast: %s", resumeBody)
		}
		resume()
		_, err = testutil.WaitForBroadcastStatusWithExecution(t, client, broadcastID, []string{"paused"}, 90*time.Second)
		require.NoError(t, err)
		time.Sleep(3 * time.Second)
		byRecipient, err = testutil.GetMailpitMessagesByRecipient(t, subject)
		require.NoError(t, err)
		for _, email := range emails {
			assert.Empty(t, byRecipient[email], "%s: a resume with nobody to send sends nothing either", email)
		}
		require.NoError(t, db.QueryRow(`SELECT count(*) FROM email_queue WHERE source_id = $1`, broadcastID).Scan(&queued))
		assert.Zero(t, queued, "and queues nothing")

		// The senders are back: the resume sends the whole audience through the pool
		setIntegrationSenders(t, client, workspace.ID, poolIntegration.ID, []domain.EmailSender{keeper, poolA, poolB})
		resume()
		_, err = testutil.WaitForBroadcastStatusWithExecution(t, client, broadcastID, []string{"processed", "completed"}, 90*time.Second)
		require.NoError(t, err, "with a sender of the pool back, the resumed broadcast runs to its end")
		for email, from := range receivedFrom(t, emails) {
			assert.Contains(t, poolFroms, from, "%s: sent from a sender of the pool", email)
		}
		// Let anything that would be sent twice arrive (the broadcast's queue drains: a row leaves it when
		// it is sent), then count: one email for each person, no more
		testutil.WaitForCondition(t, func() bool {
			require.NoError(t, db.QueryRow(`SELECT count(*) FROM email_queue WHERE source_id = $1`, broadcastID).Scan(&queued))
			return queued == 0
		}, 60*time.Second, "waiting for the broadcast's queue to drain")
		time.Sleep(2 * time.Second)
		byRecipient, err = testutil.GetMailpitMessagesByRecipient(t, subject)
		require.NoError(t, err)
		for _, email := range emails {
			assert.Len(t, byRecipient[email], 1, "%s: sent the broadcast once", email)
		}
		after := getSenderOverrideBroadcast(t, client, broadcastID)
		assert.NotEqual(t, "paused", after.Status)
	})

	t.Run("a broadcast without a pool sends from the template's sender as before", func(t *testing.T) {
		listID, emails := senderOverrideAudience(t, factory, workspace.ID, "no-pool", 2)
		broadcastID := createSenderOverrideBroadcast(t, client, workspace.ID, "No pool", listID, singleVariationSettings(template.ID, ""))
		sendSenderOverrideBroadcast(t, client, workspace.ID, broadcastID, "processed", "completed")
		for email, from := range receivedFrom(t, emails) {
			assert.Equal(t, marketingSender.Email, from, "%s: the template's own sender, not the default sender of the integration (%s)", email, defaultSender.Email)
		}
	})
}
