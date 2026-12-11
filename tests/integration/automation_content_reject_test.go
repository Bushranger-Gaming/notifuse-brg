package integration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	shortuuid "github.com/lithammer/shortuuid/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAutomationContentRejectRetry pins the owner's ruling on content
// rejections end to end: kp1's Gmail 5.7.1 "unsolicited" and Microsoft HM08
// rejections are domain-driven — the SAME template lands in the inbox from kp2
// — so a first contact to a new email that failed for something to do with our
// sending domain is tried once more from a sender on ANOTHER sender domain of
// the pool, and a second content rejection ADVANCES the flow: no hold, and no
// contact-wide suppression (the contact stays active on its other lists).
//
// The flow's FIRST node is the pooled email step, directly after the trigger
// (day 1): the delay behind it routes the retry back to that step by node id
// alone, so day 1 needs no path of its own — this test is the proof.
//
// The player's own list stays active and nothing is remembered in
// email_suppressions (the v53 status function reads the writer's say), and the
// flow's NEXT email is not gated out: the day-2 email goes out. Before v53 the
// database's bounce trigger set the list to bounced for any hard bounce, and the
// day-2 email was skipped.
//
// Run on Postgres 17 + Mailpit (the micasa test bed); also compile-checked with
// `go vet -tags integration,licdev ./tests/integration/...`. On the round-5 code
// it fails at the first wait: the content-rejected contact's day-1 template is
// never retried (one send, not two). Past that point the witness-list assertion
// guards the ingest: a hard bounce whose class does not suppress must not mark
// the contact bounced on every list it is on. On the v52 tree (before the v53
// status function) it fails at the day-2 wait: the player's own list was set to
// bounced by the trigger and the email was skipped.
func TestAutomationContentRejectRetry(t *testing.T) {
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

	// The owner's pool shape: two kp1-like senders on domain A and one kp2-like
	// sender on domain B, all speaking to Mailpit so every send goes out.
	_, err = factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{
			{ID: "kp1a", Email: "kp1a@domain-a.example", Name: "Kanga One A", IsDefault: true},
			{ID: "kp1b", Email: "kp1b@domain-a.example", Name: "Kanga One B"},
			{ID: "kp2", Email: "kp2@domain-b.example", Name: "Kanga Two"},
		},
		SMTP: &domain.SMTPSettings{Host: "localhost", Port: 1025},
	}))
	require.NoError(t, err)

	err = client.Login(user.Email, "password")
	require.NoError(t, err)
	client.SetWorkspaceID(workspace.ID)

	list, err := factory.CreateList(workspace.ID)
	require.NoError(t, err)
	// A second list the candidates are active on, which no automation reads: the
	// witness that a content rejection no longer marks the contact bounced on
	// every list it is on.
	otherList, err := factory.CreateList(workspace.ID)
	require.NoError(t, err)
	template1, err := factory.CreateTemplate(workspace.ID)
	require.NoError(t, err)
	template2, err := factory.CreateTemplate(workspace.ID)
	require.NoError(t, err)

	// trigger -> email day 1 (the pooled step, the flow's FIRST node) -> delay
	// 1 minute -> email day 2: the live cold flow's shape, with both content
	// rejections landing on the day-1 email the delay waits on.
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
			"name":         "Content Reject Retry E2E",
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
					"config": map[string]interface{}{
						"template_id": template1.ID,
						"sender_pool": map[string]interface{}{
							"mode": "random",
							"senders": []map[string]interface{}{
								{"sender_id": "kp1a", "weight": 40},
								{"sender_id": "kp1b", "weight": 20},
								{"sender_id": "kp2", "weight": 40},
							},
						},
					},
					"next_node_id": delayNodeID,
					"position":     map[string]interface{}{"x": 0, "y": 100},
				},
				{
					"id":            delayNodeID,
					"automation_id": automationID,
					"type":          "delay",
					"config":        map[string]interface{}{"duration": 1, "unit": "minutes"},
					"next_node_id":  email2NodeID,
					"position":      map[string]interface{}{"x": 0, "y": 200},
				},
				{
					"id":            email2NodeID,
					"automation_id": automationID,
					"type":          "email",
					"config": map[string]interface{}{
						"template_id": template2.ID,
					},
					"position": map[string]interface{}{"x": 0, "y": 300},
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

	// The pool is random, so several candidates run the day-1 step and the one
	// whose email a domain-A sender sent is the victim of the content
	// rejection; the others simply run the flow out.
	candidates := []string{
		"content-a@example.com", "content-b@example.com", "content-c@example.com",
		"content-d@example.com", "content-e@example.com", "content-f@example.com",
		"content-g@example.com",
	}
	for _, email := range candidates {
		_, err = factory.CreateContact(workspace.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID,
			testutil.WithContactListEmail(email),
			testutil.WithContactListListID(list.ID),
			testutil.WithContactListStatus(domain.ContactListStatusActive),
		)
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID,
			testutil.WithContactListEmail(email),
			testutil.WithContactListListID(otherList.ID),
			testutil.WithContactListStatus(domain.ContactListStatusActive),
		)
		require.NoError(t, err)
	}

	// day1Send returns the contact's sent day-1 email's id and From address.
	day1Send := func(email string) (messageID, from string, sent bool) {
		messages, err := factory.GetAutomationMessages(workspace.ID, automationID)
		if err != nil {
			return "", "", false
		}
		for _, message := range messages {
			if message.ContactEmail == email && message.TemplateID == template1.ID && !message.SentAt.IsZero() {
				return message.ID, message.FromAddress, true
			}
		}
		return "", "", false
	}
	victim, victimID, victimFrom := "", "", ""
	testutil.WaitForCondition(t, func() bool {
		for _, email := range candidates {
			id, from, sent := day1Send(email)
			if !sent {
				continue
			}
			if strings.HasSuffix(from, "@domain-a.example") {
				victim, victimID, victimFrom = email, id, from
				return true
			}
		}
		return false
	}, 2*time.Minute, "waiting for a day-1 email sent from a domain-A sender")
	require.NotEmpty(t, victim, "one of the candidates must be sent day 1 from a domain-A sender")

	ingestBounce := func(email, messageID, reason string) domain.DeliveryEventCounts {
		resp, err := client.Post("/api/messages.ingestDeliveryEvents", map[string]interface{}{
			"workspace_id": workspace.ID,
			"events": []map[string]interface{}{{
				"contact_email":     email,
				"message_id":        messageID,
				"event_time":        time.Now().UTC().Format(time.RFC3339Nano),
				"type":              string(domain.DeliveryEventBounceHard),
				"provider":          "other", // as the sync reports Bird events (the ingest takes unione, postal, ses, smtp, other)
				"provider_event_id": uuid.New().String(),
				"reason":            reason,
			}},
		})
		require.NoError(t, err)
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, string(raw))
		var counts domain.DeliveryEventCounts
		require.NoError(t, json.Unmarshal(raw, &counts))
		return counts
	}

	// (1) A content rejection from a domain-A sender retries from the domain-B
	// sender of the pool.
	counts := ingestBounce(victim, victimID,
		"550 5.7.1 [192.0.2.13 12] Gmail has detected that this message is likely unsolicited mail. To reduce the amount of spam sent to Gmail, this message has been blocked")
	require.Equal(t, 1, counts.Matched, "the content rejection must land on its message")

	var retryID, retryFrom string
	testutil.WaitForCondition(t, func() bool {
		messages, err := factory.GetAutomationMessages(workspace.ID, automationID)
		if err != nil {
			return false
		}
		sends := 0
		for _, message := range messages {
			if message.ContactEmail == victim && message.TemplateID == template1.ID && !message.SentAt.IsZero() {
				sends++
				retryID, retryFrom = message.ID, message.FromAddress
			}
		}
		return sends >= 2
	}, 3*time.Minute, "waiting for the day-1 content retry of the victim")
	assert.NotEqual(t, victimID, retryID, "the retry is a new send")
	assert.Equal(t, "kp2@domain-b.example", retryFrom,
		"the content retry must come from the sender on the other sender domain, not a same-domain sender like the one behind %s", victimFrom)

	// (2) A second content rejection ADVANCES: no hold, no suppression.
	counts = ingestBounce(victim, retryID,
		"554 5.7.1 [HM08] Message rejected due to local policy. Please visit <url>")
	require.Equal(t, 1, counts.Matched, "the second content rejection must land on its message")

	ca, err := factory.GetContactAutomation(workspace.ID, automationID, victim)
	require.NoError(t, err)
	require.NotNil(t, ca)
	var executions []*domain.NodeExecution
	testutil.WaitForCondition(t, func() bool {
		ca, err = factory.GetContactAutomation(workspace.ID, automationID, victim)
		if err != nil || ca == nil {
			return false
		}
		executions, err = factory.GetNodeExecutions(workspace.ID, ca.ID)
		if err != nil {
			return false
		}
		for _, execution := range executions {
			if execution.NodeID == delayNodeID && execution.Action == domain.NodeActionCompleted &&
				execution.Output["delay_from"] == "sent_at" && execution.Output["content_rejected"] == true {
				return true
			}
		}
		return false
	}, 3*time.Minute, "waiting for the delay to advance past the second content rejection with the mark")

	retryPasses, holdPasses, advancingMarkedPasses := 0, 0, 0
	for _, execution := range executions {
		if execution.NodeID != delayNodeID || execution.Action != domain.NodeActionCompleted {
			continue
		}
		switch execution.Output["delay_from"] {
		case "retry_sender_reject":
			retryPasses++
			assert.Equal(t, "content_rejected", execution.Output["reject_reason"])
		case "held_sender_reject":
			holdPasses++
		case "sent_at":
			if execution.Output["content_rejected"] == true {
				advancingMarkedPasses++
				assert.Equal(t, template1.ID, execution.Output["template_id"],
					"the advancing mark names the template that was rejected")
			}
		}
	}
	assert.Equal(t, 1, retryPasses, "the first content rejection was answered with exactly one retry")
	assert.Zero(t, holdPasses, "a content rejection never holds the journey")
	assert.Equal(t, 1, advancingMarkedPasses, "the second content rejection advanced with the mark")

	// The end-to-end proof the pre-v53 trigger failed: a content rejection judged the mail,
	// not the address, so the player's own list stays active and no email_suppressions row
	// is written — and the NEXT email of the flow is not gated out by a bounced status: the
	// day-2 email goes out.
	testutil.WaitForCondition(t, func() bool {
		messages, err := factory.GetAutomationMessages(workspace.ID, automationID)
		if err != nil {
			return false
		}
		for _, message := range messages {
			if message.ContactEmail == victim && message.TemplateID == template2.ID && !message.SentAt.IsZero() {
				return true
			}
		}
		return false
	}, 3*time.Minute, "waiting for the day-2 email of the twice-content-rejected contact")

	status, _, suppressed := ownListAndSuppression(t, factory, workspace.ID, list.ID, victim)
	assert.Equal(t, string(domain.ContactListStatusActive), status,
		"the player's own list is not bounced by a rejection that followed the mail's content")
	assert.False(t, suppressed, "and the address is not remembered as bounced")
	otherStatus, _, _ := ownListAndSuppression(t, factory, workspace.ID, otherList.ID, victim)
	assert.Equal(t, string(domain.ContactListStatusActive), otherStatus,
		"nor is the contact bounced on its other lists")
}

// TestAutomationContentRejectSingleSenderPool pins the content class's "never
// hold" when the pool has nothing to retry from: the step's pool names two
// senders (a pool needs two) that share ONE From address, so once the rejected
// address is excluded none is left. A content rejection sends the journey back to
// the step (the step has a pool), the step finds no other sender and — unlike a
// sender-side retry, which holds the journey hourly — moves on; the delay behind
// it finds the one retry spent and advances with the content mark. Exactly one
// day-1 send, no hold, no hourly re-check of the step.
//
// Run on Postgres 17 + Mailpit like its sibling. On the round-6 code the step
// held the journey (`skip_reason: sender_reject_no_other_sender`) and the delay
// never advanced.
func TestAutomationContentRejectSingleSenderPool(t *testing.T) {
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

	_, err = factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{
			{ID: "kp1a", Email: "kp1a@domain-a.example", Name: "Kanga One A", IsDefault: true},
			{ID: "kp1a-alias", Email: "kp1a@domain-a.example", Name: "Kanga One A (alias)"},
		},
		SMTP: &domain.SMTPSettings{Host: "localhost", Port: 1025},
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

	// trigger -> email day 1 (pool with ONE usable From address) -> delay 1 minute -> email day 2.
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
			"name":         "Content Reject Single Sender Pool E2E",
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
					"config": map[string]interface{}{
						"template_id": template1.ID,
						"sender_pool": map[string]interface{}{
							"mode": "random",
							// The pool needs two entries; both are the same From address, so
							// once that address is excluded nothing is left to retry from.
							"senders": []map[string]interface{}{
								{"sender_id": "kp1a", "weight": 50},
								{"sender_id": "kp1a-alias", "weight": 50},
							},
						},
					},
					"next_node_id": delayNodeID,
					"position":     map[string]interface{}{"x": 0, "y": 100},
				},
				{
					"id":            delayNodeID,
					"automation_id": automationID,
					"type":          "delay",
					"config":        map[string]interface{}{"duration": 1, "unit": "minutes"},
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

	victim := "single-pool@example.com"
	_, err = factory.CreateContact(workspace.ID, testutil.WithContactEmail(victim))
	require.NoError(t, err)
	_, err = factory.CreateContactList(workspace.ID,
		testutil.WithContactListEmail(victim),
		testutil.WithContactListListID(list.ID),
		testutil.WithContactListStatus(domain.ContactListStatusActive),
	)
	require.NoError(t, err)

	var day1ID, day1From string
	testutil.WaitForCondition(t, func() bool {
		messages, err := factory.GetAutomationMessages(workspace.ID, automationID)
		if err != nil {
			return false
		}
		for _, message := range messages {
			if message.ContactEmail == victim && message.TemplateID == template1.ID && !message.SentAt.IsZero() {
				day1ID, day1From = message.ID, message.FromAddress
				return true
			}
		}
		return false
	}, 2*time.Minute, "waiting for the day-1 email of the single-sender pool")
	require.Equal(t, "kp1a@domain-a.example", day1From)

	ingestResp, err := client.Post("/api/messages.ingestDeliveryEvents", map[string]interface{}{
		"workspace_id": workspace.ID,
		"events": []map[string]interface{}{{
			"contact_email":     victim,
			"message_id":        day1ID,
			"event_time":        time.Now().UTC().Format(time.RFC3339Nano),
			"type":              string(domain.DeliveryEventBounceHard),
			"provider":          "other",
			"provider_event_id": uuid.New().String(),
			"reason":            "550 5.7.1 [192.0.2.13 12] Gmail has detected that this message is likely unsolicited mail. To reduce the amount of spam sent to Gmail, this message has been blocked",
		}},
	})
	require.NoError(t, err)
	raw, _ := io.ReadAll(ingestResp.Body)
	_ = ingestResp.Body.Close()
	require.Equal(t, http.StatusOK, ingestResp.StatusCode, string(raw))
	var counts domain.DeliveryEventCounts
	require.NoError(t, json.Unmarshal(raw, &counts))
	require.Equal(t, 1, counts.Matched, "the content rejection must land on its message")

	// The delay answers the rejection with its one retry; the step has no other
	// sender and moves on; the delay then advances with the content mark.
	ca, err := factory.GetContactAutomation(workspace.ID, automationID, victim)
	require.NoError(t, err)
	require.NotNil(t, ca)
	var executions []*domain.NodeExecution
	testutil.WaitForCondition(t, func() bool {
		executions, err = factory.GetNodeExecutions(workspace.ID, ca.ID)
		if err != nil {
			return false
		}
		for _, execution := range executions {
			if execution.NodeID == delayNodeID && execution.Action == domain.NodeActionCompleted &&
				execution.Output["delay_from"] == "sent_at" && execution.Output["content_rejected"] == true {
				return true
			}
		}
		return false
	}, 4*time.Minute, "waiting for the delay to advance past the content rejection of a single-sender pool")

	retryPasses, holdPasses, stepAdvances, stepHolds := 0, 0, 0, 0
	for _, execution := range executions {
		if execution.Action != domain.NodeActionCompleted {
			continue
		}
		switch {
		case execution.NodeID == delayNodeID && execution.Output["delay_from"] == "retry_sender_reject":
			retryPasses++
		case execution.NodeID == delayNodeID && execution.Output["delay_from"] == "held_sender_reject":
			holdPasses++
		case execution.NodeID == email1NodeID && execution.Output["skip_reason"] == "sender_reject_content_no_other_sender":
			stepAdvances++
		case execution.NodeID == email1NodeID && execution.Output["skip_reason"] == "sender_reject_no_other_sender":
			stepHolds++
		}
	}
	assert.Equal(t, 1, retryPasses, "the content rejection was answered with exactly one trip back to the step")
	assert.Equal(t, 1, stepAdvances, "the step, with no other sender, moved the journey on")
	assert.Zero(t, stepHolds, "the step never held the journey for a content retry")
	assert.Zero(t, holdPasses, "and neither did the delay")

	messages, err := factory.GetAutomationMessages(workspace.ID, automationID)
	require.NoError(t, err)
	day1Sends := 0
	for _, message := range messages {
		if message.ContactEmail == victim && message.TemplateID == template1.ID {
			day1Sends++
		}
	}
	assert.Equal(t, 1, day1Sends, "there was no other sender: nothing was re-sent")

	// The journey is not gated out afterwards: the player's list is active, nothing is
	// remembered as bounced, and the day-2 email goes out.
	testutil.WaitForCondition(t, func() bool {
		sent, err := factory.GetAutomationMessages(workspace.ID, automationID)
		if err != nil {
			return false
		}
		for _, message := range sent {
			if message.ContactEmail == victim && message.TemplateID == template2.ID && !message.SentAt.IsZero() {
				return true
			}
		}
		return false
	}, 3*time.Minute, "waiting for the day-2 email of the content-rejected single-sender-pool contact")
	status, _, suppressed := ownListAndSuppression(t, factory, workspace.ID, list.ID, victim)
	assert.Equal(t, string(domain.ContactListStatusActive), status)
	assert.False(t, suppressed)
}
