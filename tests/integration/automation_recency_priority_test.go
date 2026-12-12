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

// TestAutomationRecencyPriorityOrder pins that an email step with a recency setting
// sends its recently active contacts first: the step reads each contact's freshest
// timestamp, and the queue's own priority order (fresh band first) decides which row
// the worker takes while the integration's rate limit lets only one send a minute
// through. Three contacts enrol at once — active 10 days ago, dormant 400 days ago,
// and one with no timestamp at all — and Mailpit must receive them in that order.
func TestAutomationRecencyPriorityOrder(t *testing.T) {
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

	// One integration throttled to a send a minute: whichever row stands first is the
	// one that leaves, so the order Mailpit receives is the order the queue chose.
	slowIntegration, err := factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{
			domain.NewEmailSender("recency@notifuse.test", "Recency Slow"),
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
	template, err := factory.CreateTemplate(workspace.ID)
	require.NoError(t, err)

	automationID := shortuuid.New()
	triggerNodeID := shortuuid.New()
	emailNodeID := shortuuid.New()

	createReq := map[string]interface{}{
		"workspace_id": workspace.ID,
		"automation": map[string]interface{}{
			"id":           automationID,
			"workspace_id": workspace.ID,
			"name":         "Recency Priority E2E",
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
					"next_node_id":  emailNodeID,
					"position":      map[string]interface{}{"x": 0, "y": 0},
				},
				{
					"id":            emailNodeID,
					"automation_id": automationID,
					"type":          "email",
					"config": map[string]interface{}{
						"template_id":    template.ID,
						"integration_id": slowIntegration.ID,
						"recency_priority": map[string]interface{}{
							"fields":     []interface{}{"custom_datetime_3"},
							"tiers_days": []interface{}{180, 730},
						},
					},
					"position": map[string]interface{}{"x": 0, "y": 100},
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

	// The three contacts of the bands: active within 180 days, dormant within 730, and
	// one with no timestamp on the field at all, which lands in the last band.
	now := time.Now().UTC()
	enrolled := []struct {
		email  string
		active time.Time // zero: no timestamp
	}{
		{"recency-archive@example.com", time.Time{}},
		{"recency-dormant@example.com", now.AddDate(0, 0, -400)},
		{"recency-active@example.com", now.AddDate(0, 0, -10)},
	}
	enrol := func(email string, active time.Time) {
		opts := []testutil.ContactOption{testutil.WithContactEmail(email)}
		if !active.IsZero() {
			opts = append(opts, testutil.WithContactCustomDatetime3(active))
		}
		_, err := factory.CreateContact(workspace.ID, opts...)
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID,
			testutil.WithContactListEmail(email),
			testutil.WithContactListListID(list.ID),
			testutil.WithContactListStatus(domain.ContactListStatusActive),
		)
		require.NoError(t, err)
	}

	// The workers are already running, so the first contact created would be sent at once if the
	// other two were a moment late on a busy machine, and the queue would never have had a choice to
	// make. An opener takes this minute's one send first: the three below then have until the next
	// minute to be queued together, and the order they leave in is the queue's.
	const opener = "recency-opener@example.com"
	enrol(opener, now)
	testutil.WaitForCondition(t, func() bool {
		sent, err := factory.GetAutomationMessages(workspace.ID, automationID)
		return err == nil && len(sent) == 1
	}, time.Minute, "waiting for the opener's email to be sent")

	// The contacts are created in the reverse of the expected order, so that neither
	// the creation order nor the queue's age tiebreak can produce the right answer on
	// its own: only the computed priority can.
	for _, contact := range enrolled {
		enrol(contact.email, contact.active)
	}

	for _, contact := range enrolled {
		waitForAutomationComplete(t, factory, workspace.ID, automationID, contact.email, 5*time.Minute)
	}

	// A journey completes when its email is queued, not when it is sent, so wait until
	// every contact's email has reached the provider before reading the send times.
	var messages []testutil.AutomationMessageResult
	testutil.WaitForCondition(t, func() bool {
		var err error
		messages, err = factory.GetAutomationMessages(workspace.ID, automationID)
		if err != nil {
			return false
		}
		got := map[string]int{}
		for _, message := range messages {
			got[message.ContactEmail]++
		}
		for _, contact := range enrolled {
			if got[contact.email] < 1 {
				return false
			}
		}
		return true
	}, 3*time.Minute, "waiting for every contact's email to be sent")

	sentAt := map[string]time.Time{}
	for _, message := range messages {
		require.NotContains(t, sentAt, message.ContactEmail, "%s got the email twice", message.ContactEmail)
		sentAt[message.ContactEmail] = message.SentAt
	}

	// At one send a minute the queue's order is the order Mailpit receives: the active
	// contact first, the dormant one a minute later, the archive one last.
	assert.True(t, sentAt["recency-active@example.com"].Before(sentAt["recency-dormant@example.com"]),
		"the active contact must be sent before the dormant one")
	assert.True(t, sentAt["recency-dormant@example.com"].Before(sentAt["recency-archive@example.com"]),
		"the dormant contact must be sent before the one with no timestamp")
	// sent_at is stamped a moment after the limiter lets a send go, and that moment varies: a minute
	// has been measured as 59.9995 seconds. The second allowed is for the stamps, not for the pace.
	gap := sentAt["recency-dormant@example.com"].Sub(sentAt["recency-active@example.com"])
	assert.GreaterOrEqual(t, gap, time.Minute-time.Second,
		"the integration sends one a minute, so a later send is a minute later")
}
