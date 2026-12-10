package integration

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	shortuuid "github.com/lithammer/shortuuid/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAutomationDelayCountsFromActualSend pins that a delay following an email step
// counts from the moment that email was handed to the provider, not from the moment
// it was queued.
//
// The workspace's integration is rate-limited to one send per minute and three
// contacts enrol at once, so the day-1 emails take two minutes to drain: while they
// do, every journey must sit on its delay node re-checking (the live bug was day-2
// mail queued before day 1 had gone out). Each contact's day-2 email may therefore
// only be sent at least the delay after their day-1 one, and the delay step's one
// logged pass must say where it counted from.
//
// Not run in this environment (needs Postgres + Mailpit): compile-checked with
// `go vet ./tests/integration/...` only.
func TestAutomationDelayCountsFromActualSend(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, func(cfg *config.Config) testutil.AppInterface {
		return app.NewApp(cfg)
	})
	defer suite.Cleanup()

	ctx := context.Background()
	err := suite.ServerManager.StartBackgroundWorkers(ctx)
	require.NoError(t, err)

	factory := suite.DataFactory
	client := suite.APIClient

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	err = factory.AddUserToWorkspace(user.ID, workspace.ID, "owner")
	require.NoError(t, err)

	// The Mailpit integration, throttled to a send a minute: three day-1 emails
	// take two minutes to leave the queue, which is exactly the window the delay
	// has to sit out.
	_, err = factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{
			domain.NewEmailSender("noreply@notifuse.test", "Notifuse Test"),
		},
		SMTP: &domain.SMTPSettings{
			Host: "localhost",
			Port: 1025,
		},
		RateLimitPerMinute: 1,
	}))
	require.NoError(t, err)

	err = client.Login(user.Email, "password")
	require.NoError(t, err)
	client.SetWorkspaceID(workspace.ID)

	list, err := factory.CreateList(workspace.ID)
	require.NoError(t, err)
	template1, err := factory.CreateTemplate(workspace.ID)
	require.NoError(t, err)
	template2, err := factory.CreateTemplate(workspace.ID)
	require.NoError(t, err)

	// email day 1 -> delay 2 minutes -> email day 2
	automationID := shortuuid.New()
	triggerNodeID := shortuuid.New()
	email1NodeID := shortuuid.New()
	delayNodeID := shortuuid.New()
	email2NodeID := shortuuid.New()

	createReq := map[string]interface{}{
		"workspace_id": workspace.ID,
		"automation": map[string]interface{}{
			"id":           automationID,
			"workspace_id": workspace.ID,
			"name":         "Delay From Sent At E2E",
			"status":       "draft",
			"list_id":      list.ID,
			"trigger": map[string]interface{}{
				"event_kind": "list.subscribed",
				"list_id":    list.ID,
				"frequency":  "once",
			},
			"root_node_id": triggerNodeID,
			"nodes": []map[string]interface{}{
				{
					"id":            triggerNodeID,
					"automation_id": automationID,
					"type":          "trigger",
					"config":        map[string]interface{}{},
					"next_node_id":  email1NodeID,
					"position":      map[string]interface{}{"x": 0, "y": 0},
				},
				{
					"id":            email1NodeID,
					"automation_id": automationID,
					"type":          "email",
					"config":        map[string]interface{}{"template_id": template1.ID},
					"next_node_id":  delayNodeID,
					"position":      map[string]interface{}{"x": 0, "y": 100},
				},
				{
					"id":            delayNodeID,
					"automation_id": automationID,
					"type":          "delay",
					"config":        map[string]interface{}{"duration": 2, "unit": "minutes"},
					"next_node_id":  email2NodeID,
					"position":      map[string]interface{}{"x": 0, "y": 200},
				},
				{
					"id":            email2NodeID,
					"automation_id": automationID,
					"type":          "email",
					"config":        map[string]interface{}{"template_id": template2.ID},
					"position":      map[string]interface{}{"x": 0, "y": 300},
				},
			},
			"stats": map[string]interface{}{"enrolled": 0, "completed": 0, "exited": 0, "failed": 0},
		},
	}

	resp, err := client.CreateAutomation(createReq)
	require.NoError(t, err)
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("CreateAutomation: expected 201, got %d: %s", resp.StatusCode, string(body))
	}
	resp.Body.Close()

	activateResp, err := client.ActivateAutomation(map[string]interface{}{
		"workspace_id":  workspace.ID,
		"automation_id": automationID,
	})
	require.NoError(t, err)
	if activateResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(activateResp.Body)
		activateResp.Body.Close()
		t.Fatalf("ActivateAutomation: expected 200, got %d: %s", activateResp.StatusCode, string(body))
	}
	activateResp.Body.Close()

	// Enrol three contacts at once. At one send a minute their day-1 emails leave
	// the queue two minutes apart in total, so a delay counted from queue time
	// would fire day 2 while day 1 was still waiting to go out.
	emails := []string{
		"delay-sent-1@example.com",
		"delay-sent-2@example.com",
		"delay-sent-3@example.com",
	}
	for _, email := range emails {
		_, err = factory.CreateContact(workspace.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID,
			testutil.WithContactListEmail(email),
			testutil.WithContactListListID(list.ID),
			testutil.WithContactListStatus(domain.ContactListStatusActive),
		)
		require.NoError(t, err)
	}

	// Six sends at one a minute, plus the two-minute delay the last contact waits
	// from its day-1 send: everything is done well inside ten minutes.
	for _, email := range emails {
		waitForAutomationComplete(t, factory, workspace.ID, automationID, email, 10*time.Minute)
	}

	// Every contact got both emails, and day 2 went out no sooner than the delay
	// after day 1 actually went out.
	messages, err := factory.GetAutomationMessages(workspace.ID, automationID)
	require.NoError(t, err)

	byContact := map[string]map[string]time.Time{}
	for _, message := range messages {
		if byContact[message.ContactEmail] == nil {
			byContact[message.ContactEmail] = map[string]time.Time{}
		}
		_, alreadySent := byContact[message.ContactEmail][message.TemplateID]
		require.False(t, alreadySent, "%s got the template %s twice", message.ContactEmail, message.TemplateID)
		byContact[message.ContactEmail][message.TemplateID] = message.SentAt
	}

	const delay = 2 * time.Minute
	for _, email := range emails {
		sent := byContact[email]
		require.Contains(t, sent, template1.ID, "%s never got the day-1 email", email)
		require.Contains(t, sent, template2.ID, "%s never got the day-2 email", email)
		day1, day2 := sent[template1.ID], sent[template2.ID]
		assert.True(t, day2.Sub(day1) >= delay,
			"%s: day 2 sent %v after day 1, want at least %v", email, day2.Sub(day1), delay)
	}

	// The delay step logged exactly one pass — the re-checks while the day-1 email
	// sat in the queue are not passes — and it says where it counted from.
	for _, email := range emails {
		ca, err := factory.GetContactAutomation(workspace.ID, automationID, email)
		require.NoError(t, err)
		executions, err := factory.GetNodeExecutions(workspace.ID, ca.ID)
		require.NoError(t, err)

		delayPasses := 0
		for _, execution := range executions {
			if execution.NodeID != delayNodeID || execution.Action != domain.NodeActionCompleted {
				continue
			}
			delayPasses++
			assert.Equal(t, "sent_at", execution.Output["delay_from"],
				"%s: the delay must say it counted from the send", email)
			assert.Contains(t, execution.Output, "sent_at",
				"%s: the delay must record the send time it counted from", email)
		}
		assert.Equal(t, 1, delayPasses,
			"%s: the delay step must log one pass, not one per re-check", email)
	}
}
