package integration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// "Pause all marketing" over the whole stack, with real mail: a broadcast's and a flow's email wait in the
// queue while it is on, a transactional one goes out, a save of the sending rules does not undo it, and
// after the resume the two go, each once.
func TestMarketingPause_HoldsMarketingOnly(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()
	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()
	client, factory := suite.APIClient, suite.DataFactory

	owner, err := factory.CreateUser()
	require.NoError(t, err)
	member, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(owner.ID, workspace.ID, "owner"))
	require.NoError(t, factory.AddUserToWorkspace(member.ID, workspace.ID, "member"))
	integration, err := factory.SetupWorkspaceWithSMTPProvider(workspace.ID)
	require.NoError(t, err)
	client.SetWorkspaceID(workspace.ID)

	answer := func(resp *http.Response, err error) (int, domain.MarketingPauseAnswer) {
		t.Helper()
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		var out domain.MarketingPauseAnswer
		if resp.StatusCode == http.StatusOK {
			require.NoError(t, json.Unmarshal(raw, &out), string(raw))
		}
		return resp.StatusCode, out
	}
	set := func(on bool) (int, domain.MarketingPauseAnswer) {
		t.Helper()
		return answer(client.Post("/api/marketingPause.set", map[string]interface{}{"workspace_id": workspace.ID, "on": on, "reason": "wrong price"}))
	}

	// A member reads it and may not press it.
	require.NoError(t, client.Login(member.Email, "password"))
	code, _ := set(true)
	assert.Equal(t, http.StatusForbidden, code)
	code, state := answer(client.Get("/api/marketingPause.get", map[string]string{"workspace_id": workspace.ID}))
	assert.Equal(t, http.StatusOK, code)
	assert.False(t, state.On)

	require.NoError(t, client.Login(owner.Email, "password"))
	code, state = set(true)
	require.Equal(t, http.StatusOK, code)
	assert.True(t, state.On)
	assert.Equal(t, owner.Email, state.By)
	assert.Equal(t, "wrong price", state.Reason)

	require.NoError(t, testutil.ClearMailpitMessages(t))
	queueRepo := suite.ServerManager.GetApp().GetEmailQueueRepository()
	require.NoError(t, queueRepo.Enqueue(context.Background(), workspace.ID, []*domain.EmailQueueEntry{
		testutil.CreateTestEmailQueueEntry(integration.ID, "paused-broadcast@example.com", "bc-paused", domain.EmailQueueSourceBroadcast),
		testutil.CreateTestEmailQueueEntry(integration.ID, "paused-welcome@example.com", "welcome", domain.EmailQueueSourceAutomation),
	}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(ctx))

	// A page opened before the switch saves the sending rules: the pause stays.
	resp, err := client.Post("/api/workspaces.updateSendingRules", map[string]interface{}{
		"workspace_id": workspace.ID, "sending_rules": map[string]interface{}{"marketing_pause": map[string]interface{}{"on": false}, "bounce_alert": map[string]interface{}{"rate_pct": 4}},
	})
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	template, err := factory.CreateTemplate(workspace.ID, testutil.WithTemplateName("Code"), testutil.WithTemplateSubject("Your code"))
	require.NoError(t, err)
	code6, err := factory.CreateTransactionalNotification(workspace.ID, testutil.WithTransactionalNotificationID("signup-code"),
		testutil.WithTransactionalNotificationChannels(domain.ChannelTemplates{domain.TransactionalChannelEmail: domain.ChannelTemplate{TemplateID: template.ID, Settings: map[string]interface{}{}}}))
	require.NoError(t, err)
	resp, err = client.SendTransactionalNotification(map[string]interface{}{
		"id": code6.ID, "contact": map[string]interface{}{"email": "code@example.com"}, "channels": []string{"email"},
	})
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	arrived := func(address string) int {
		t.Helper()
		resp, err := http.Get(testutil.MailpitAPIURL() + "/api/v1/messages?limit=200")
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		var list testutil.MailpitMessagesResponse
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&list))
		n := 0
		for _, message := range list.Messages {
			for _, to := range message.To {
				if to.Address == address {
					n++
				}
			}
		}
		return n
	}
	require.Eventually(t, func() bool { return arrived("code@example.com") == 1 }, 30*time.Second, 500*time.Millisecond, "a sign-up code goes on")
	time.Sleep(8 * time.Second) // four rounds of the worker
	assert.Zero(t, arrived("paused-broadcast@example.com"))
	assert.Zero(t, arrived("paused-welcome@example.com"))
	_, state = answer(client.Get("/api/marketingPause.get", map[string]string{"workspace_id": workspace.ID, "count": "1"}))
	assert.True(t, state.On, "the saved form did not undo it")
	require.NotNil(t, state.Waiting)
	assert.Equal(t, 2, *state.Waiting)

	// A broadcast sent to one address goes straight through the provider, past the queue: refused with a 409
	// while the pause is on, nothing sent.
	list, err := factory.CreateList(workspace.ID)
	require.NoError(t, err)
	recipient, err := factory.CreateContact(workspace.ID)
	require.NoError(t, err)
	_, err = factory.CreateContactList(workspace.ID, testutil.WithContactListEmail(recipient.Email),
		testutil.WithContactListListID(list.ID), testutil.WithContactListStatus(domain.ContactListStatusActive))
	require.NoError(t, err)
	template1, err := factory.CreateTemplate(workspace.ID)
	require.NoError(t, err)
	template2, err := factory.CreateTemplate(workspace.ID)
	require.NoError(t, err)
	broadcast, err := factory.CreateBroadcast(workspace.ID, testutil.WithBroadcastABTesting([]string{template1.ID, template2.ID}),
		testutil.WithBroadcastAudience(domain.AudienceSettings{List: list.ID, ExcludeUnsubscribed: true}))
	require.NoError(t, err)
	sendToOne := func() (int, map[string]interface{}) {
		t.Helper()
		resp, err := client.SendBroadcastToIndividual(map[string]interface{}{
			"workspace_id": workspace.ID, "broadcast_id": broadcast.ID, "recipient_email": recipient.Email, "template_id": template1.ID,
		})
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		var body map[string]interface{}
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return resp.StatusCode, body
	}
	code, body := sendToOne()
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, "All marketing is paused. Resume it to send this broadcast.", body["error"])
	assert.Zero(t, arrived(recipient.Email), "nothing was sent")

	code, state = set(false)
	require.Equal(t, http.StatusOK, code)
	assert.False(t, state.On)
	code, _ = sendToOne()
	assert.Equal(t, http.StatusOK, code, "the same request goes after the resume")
	require.Eventually(t, func() bool { return arrived(recipient.Email) == 1 }, 30*time.Second, 500*time.Millisecond)
	require.Eventually(t, func() bool {
		return arrived("paused-broadcast@example.com") == 1 && arrived("paused-welcome@example.com") == 1
	}, 30*time.Second, 500*time.Millisecond, "both go after the resume")
	time.Sleep(4 * time.Second)
	assert.Equal(t, 1, arrived("paused-broadcast@example.com"), "once")
	assert.Equal(t, 1, arrived("paused-welcome@example.com"), "once")
}
