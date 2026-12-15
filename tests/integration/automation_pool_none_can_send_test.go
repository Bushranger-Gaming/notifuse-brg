//go:build integration

package integration

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A flow step with a sender pool, through the real stack (the real pick, the real route, the real
// queue and worker, PostgreSQL and Mailpit): when nobody of the pool can send, because its senders were
// removed from their integration, the step waits with sender_pool_none_can_send. It does not send from
// the template's sender or from the default sender of the integration, and when a pool sender is back
// the next look sends through it.

// setIntegrationSenders replaces the senders of an integration through the API, as the console does by
// saving the whole provider back.
func setIntegrationSenders(t *testing.T, client *testutil.APIClient, workspaceID, integrationID string, senders []domain.EmailSender) {
	t.Helper()
	stored := storedIntegration(t, client, workspaceID, integrationID)
	provider, ok := stored["email_provider"].(map[string]interface{})
	require.True(t, ok)
	provider["senders"] = senders
	resp, err := client.Post("/api/workspaces.updateIntegration", map[string]interface{}{
		"workspace_id": workspaceID, "integration_id": integrationID, "name": stored["name"], "provider": provider,
	})
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, "updateIntegration: %s", body)
}

func TestAutomationPoolNoneCanSendWaits(t *testing.T) {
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

	// The marketing integration owns the template's sender and the default sender of the workspace: the
	// two the step must never fall back to. The pool lives on a second integration.
	// The pool's senders carry UUIDs: a save of the integration keeps a sender's ID only when it is one
	// (EmailProvider.Validate gives any other a new one), and the pool names its senders by ID, so the
	// senders put back below are the same senders only with IDs the save keeps.
	marketingSender := domain.EmailSender{ID: "none-mkt", Email: "mkt@marketing.example.test", Name: "Marketing", IsDefault: true}
	poolA := domain.EmailSender{ID: uuid.New().String(), Email: "pool-a@pool.example.test", Name: "Pool A"}
	poolB := domain.EmailSender{ID: uuid.New().String(), Email: "pool-b@pool.example.test", Name: "Pool B"}
	keeper := domain.EmailSender{ID: uuid.New().String(), Email: "keeper@pool.example.test", Name: "Keeper", IsDefault: true}
	_, err = factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind:               domain.EmailProviderKindSMTP,
		Senders:            []domain.EmailSender{marketingSender},
		SMTP:               &domain.SMTPSettings{Host: "localhost", Port: 1025},
		RateLimitPerMinute: 2000,
	}))
	require.NoError(t, err)
	poolIntegration, err := factory.CreateMailpitSMTPIntegration(workspace.ID,
		testutil.WithIntegrationName("Integration of the pool"),
		testutil.WithIntegrationEmailProvider(domain.EmailProvider{
			Kind:               domain.EmailProviderKindSMTP,
			Senders:            []domain.EmailSender{keeper, poolA, poolB},
			SMTP:               &domain.SMTPSettings{Host: "localhost", Port: 1025},
			RateLimitPerMinute: 2000,
		}))
	require.NoError(t, err)

	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()
	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(workerCtx))
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)
	require.NoError(t, testutil.ClearMailpitMessages(t))

	template, err := factory.CreateTemplate(workspace.ID,
		testutil.WithTemplateName("Pool none"), testutil.WithTemplateSubject("Pool none"),
		withTemplateSender(marketingSender))
	require.NoError(t, err)
	list, err := factory.CreateList(workspace.ID)
	require.NoError(t, err)
	automation := newStateAutomation()
	createAndActivate(t, client, workspace.ID, []map[string]interface{}{
		{"id": automation.trigger, "automation_id": automation.id, "type": "trigger", "config": map[string]interface{}{},
			"next_node_id": automation.email, "position": map[string]interface{}{"x": 0, "y": 0}},
		{"id": automation.email, "automation_id": automation.id, "type": "email",
			"config": map[string]interface{}{
				"template_id": template.ID,
				"sender_pool": map[string]interface{}{"mode": "random", "senders": []map[string]interface{}{
					{"sender_id": poolA.ID, "weight": 50}, {"sender_id": poolB.ID, "weight": 50},
				}},
			}, "position": map[string]interface{}{"x": 0, "y": 100}},
	}, automation, list.ID)

	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)
	poolFroms := []string{poolA.Email, poolB.Email}
	stuck := "pool-none-" + uuid.New().String()[:8] + "@example.test"

	t.Run("a pool that can send sends through its own senders", func(t *testing.T) {
		person := "pool-ok-" + uuid.New().String()[:8] + "@example.test"
		subscribeSenderOverrideContact(t, factory, workspace.ID, list.ID, person)
		msg, err := waitForEmailByRecipientAddr(t, person, 60*time.Second)
		require.NoError(t, err)
		assert.Contains(t, poolFroms, msg.From.Address, "sent from a sender of the pool")
	})

	t.Run("every sender of the pool removed from its integration: the step waits, nothing is sent from another sender", func(t *testing.T) {
		setIntegrationSenders(t, client, workspace.ID, poolIntegration.ID, []domain.EmailSender{keeper})
		require.NoError(t, testutil.ClearMailpitMessages(t))

		subscribeSenderOverrideContact(t, factory, workspace.ID, list.ID, stuck)

		var journey *domain.ContactAutomation
		testutil.WaitForCondition(t, func() bool {
			journey, err = factory.GetContactAutomation(workspace.ID, automation.id, stuck)
			return err == nil && journey != nil &&
				skipReasonOf(t, factory, workspace.ID, journey.ID, automation.email) == "sender_pool_none_can_send"
		}, 60*time.Second, "waiting for the journey to wait for a pool nobody of which can send")
		assert.Equal(t, domain.ContactAutomationStatusActive, journey.Status, "held, never failed")
		require.NotNil(t, journey.CurrentNodeID)
		assert.Equal(t, automation.email, *journey.CurrentNodeID, "it waits on the email step")
		require.NotNil(t, journey.ScheduledAt)
		assert.True(t, journey.ScheduledAt.After(time.Now().Add(30*time.Minute)), "looked at again in an hour")

		time.Sleep(5 * time.Second)
		byRecipient, err := testutil.GetMailpitMessagesByRecipient(t, "Pool none")
		require.NoError(t, err)
		assert.Empty(t, byRecipient[stuck], "nothing was sent: not from the template's sender, not from the default sender of the integration, not from the integration's remaining sender")
		var queued int
		require.NoError(t, db.QueryRow(`SELECT count(*) FROM email_queue WHERE contact_email = $1`, stuck).Scan(&queued))
		assert.Zero(t, queued, "nothing was queued for the waiting contact either: the step waits before the queue, not in it")
	})

	t.Run("a pool sender is back: the next look sends through it", func(t *testing.T) {
		setIntegrationSenders(t, client, workspace.ID, poolIntegration.ID, []domain.EmailSender{keeper, poolA, poolB})
		// The hourly look brought forward, as the sender state tests do.
		_, err = db.Exec(`UPDATE contact_automations SET scheduled_at = NOW() WHERE automation_id = $1 AND status = 'active'`, automation.id)
		require.NoError(t, err)

		msg, err := waitForEmailByRecipientAddr(t, stuck, 60*time.Second)
		require.NoError(t, err, "the journey that waited is sent by a pool that has a sender again")
		assert.Contains(t, poolFroms, msg.From.Address, "through a sender of the pool")
	})
}
