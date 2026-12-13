//go:build integration

package integration

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	shortuuid "github.com/lithammer/shortuuid/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A flow's marketing email waits in the queue (its integration is switched off), the person
// unsubscribes through the one-click link, and sending goes on: nothing reaches that person, the
// message history says why and the queue row is gone. A second person on the same list, who did
// not unsubscribe, gets theirs. The list status is read when the email is queued; before the
// worker looked again right before sending, the first person was mailed anyway.
func TestUnsubscribedWhileTheEmailWaits(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(ctx))

	client := suite.APIClient
	factory := suite.DataFactory

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))
	integration, err := factory.SetupWorkspaceWithSMTPProvider(workspace.ID)
	require.NoError(t, err)
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)
	require.NoError(t, factory.SetWorkspaceCustomEndpointURL(workspace.ID, suite.ServerManager.GetURL()))
	require.NoError(t, testutil.ClearMailpitMessages(t))

	workspaceDB, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)
	count := func(query string, args ...interface{}) int {
		var n int
		require.NoError(t, workspaceDB.QueryRowContext(context.Background(), query, args...).Scan(&n))
		return n
	}

	// A flow on a list: a custom event, then a marketing email.
	list, err := factory.CreateList(workspace.ID)
	require.NoError(t, err)
	template, err := factory.CreateTemplate(workspace.ID,
		testutil.WithTemplateEmailContent(`Hello! <a href="{{ unsubscribe_url }}">Unsubscribe</a>`))
	require.NoError(t, err)
	require.Equal(t, "marketing", template.Category)
	automationID := shortuuid.New()
	eventName := "unsub_while_waiting_" + uuid.New().String()[:8]
	triggerNodeID, emailNodeID := shortuuid.New(), shortuuid.New()
	resp, err := client.CreateAutomation(map[string]interface{}{
		"workspace_id": workspace.ID,
		"automation": map[string]interface{}{
			"id":           automationID,
			"workspace_id": workspace.ID,
			"name":         "Unsubscribed while waiting",
			"status":       "draft",
			"list_id":      list.ID,
			"trigger": map[string]interface{}{
				"event_kind":        "custom_event",
				"custom_event_name": eventName,
				"frequency":         "every_time",
			},
			"root_node_id": triggerNodeID,
			"nodes": []map[string]interface{}{
				{
					"id": triggerNodeID, "automation_id": automationID, "type": "trigger",
					"config": map[string]interface{}{}, "next_node_id": emailNodeID,
					"position": map[string]interface{}{"x": 0, "y": 0},
				},
				{
					"id": emailNodeID, "automation_id": automationID, "type": "email",
					"config":   map[string]interface{}{"template_id": template.ID},
					"position": map[string]interface{}{"x": 0, "y": 100},
				},
			},
			"stats": map[string]interface{}{"enrolled": 0, "completed": 0, "exited": 0, "failed": 0},
		},
	})
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode, "create automation: %s", body)
	resp, err = client.ActivateAutomation(map[string]interface{}{"workspace_id": workspace.ID, "automation_id": automationID})
	require.NoError(t, err)
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, "activate automation: %s", body)

	// Sending is switched off: whatever the flow queues now waits.
	switchIntegration(t, client, workspace.ID, integration.ID, false, "hold the queue while a person unsubscribes")

	leaver := fmt.Sprintf("leaver-%s@example.com", uuid.New().String()[:8])
	stayer := fmt.Sprintf("stayer-%s@example.com", uuid.New().String()[:8])
	for _, email := range []string{leaver, stayer} {
		_, err = factory.CreateContact(workspace.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID,
			testutil.WithContactListEmail(email),
			testutil.WithContactListListID(list.ID),
			testutil.WithContactListStatus(domain.ContactListStatusActive))
		require.NoError(t, err)
		require.NoError(t, factory.CreateCustomEvent(workspace.ID, email, eventName, map[string]interface{}{}))
	}

	// Both emails are queued, and they stay there.
	testutil.WaitForCondition(t, func() bool {
		return count(`SELECT COUNT(*) FROM email_queue WHERE contact_email IN ($1, $2)`, leaver, stayer) == 2
	}, 30*time.Second, "waiting for the flow to queue both emails")
	time.Sleep(5 * time.Second)
	require.Equal(t, 2, count(`SELECT COUNT(*) FROM email_queue WHERE status = 'pending' AND contact_email IN ($1, $2)`, leaver, stayer),
		"nothing was claimed while sending was off")
	require.Zero(t, deliveredCountTo(t, leaver)+deliveredCountTo(t, stayer))

	// The leaver unsubscribes with the one-click link their email carries. The email is still in
	// the queue, so the link is read from its row, as the header it would have gone out with.
	var oneClick string
	require.NoError(t, workspaceDB.QueryRowContext(context.Background(),
		`SELECT payload->'email_options'->>'list_unsubscribe_url' FROM email_queue WHERE contact_email = $1`, leaver).Scan(&oneClick))
	require.NotEmpty(t, oneClick, "a marketing email of a flow carries the one-click link")
	u, err := url.Parse(oneClick)
	require.NoError(t, err)
	unsub := requestListUnsubscribeURL(t, http.MethodPost, u, "application/x-www-form-urlencoded", strings.NewReader("List-Unsubscribe=One-Click"))
	require.Equal(t, http.StatusOK, unsub.StatusCode)
	var status string
	require.NoError(t, workspaceDB.QueryRowContext(context.Background(),
		`SELECT status FROM contact_lists WHERE email = $1 AND list_id = $2`, leaver, list.ID).Scan(&status))
	require.Equal(t, string(domain.ContactListStatusUnsubscribed), status)
	require.Equal(t, 2, count(`SELECT COUNT(*) FROM email_queue WHERE contact_email IN ($1, $2)`, leaver, stayer),
		"both emails are still waiting")

	// Sending goes on.
	switchIntegration(t, client, workspace.ID, integration.ID, true, "the person has unsubscribed")

	stayerMail, err := waitForEmailAndGetMessage(t, stayer, 90*time.Second)
	require.NoError(t, err, "the person who did not unsubscribe gets their email")
	assert.Contains(t, stayerMail.HTML, "Hello!")
	testutil.WaitForCondition(t, func() bool {
		return count(`SELECT COUNT(*) FROM email_queue WHERE contact_email IN ($1, $2)`, leaver, stayer) == 0
	}, 60*time.Second, "waiting for the queue to be empty")

	assert.Zero(t, deliveredCountTo(t, leaver), "nothing arrives for the person who unsubscribed")
	assert.Equal(t, 1, deliveredCountTo(t, stayer))
	var statusInfo string
	require.NoError(t, workspaceDB.QueryRowContext(context.Background(),
		`SELECT status_info FROM message_history WHERE contact_email = $1`, leaver).Scan(&statusInfo))
	assert.True(t, strings.HasPrefix(statusInfo, domain.MessageSkippedPrefix), "the message history says why: %q", statusInfo)
	assert.Contains(t, statusInfo, "unsubscribed")
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM message_history WHERE contact_email = $1 AND failed_at IS NOT NULL`, leaver),
		"the skip reads as not sent")
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM message_history WHERE contact_email = $1 AND failed_at IS NULL AND status_info IS NULL`, stayer),
		"the person who stayed has a sent message")
}
