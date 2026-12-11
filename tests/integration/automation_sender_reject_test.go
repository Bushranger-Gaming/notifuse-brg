package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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

// TestAutomationSenderRejectRetry pins the live shape of the sender-side
// rejection bug, compressed to minutes: a cold flow's day-1 email goes out
// through a pool of two senders, the delay behind it counts one minute from the
// send, and the recipient's provider then rejects the mail for who sent it
// (Gmail's 550 5.7.26 unauthenticated/DMARC) — a bounce that lands minutes AFTER
// the send, which the old code never looked at, so the flow moved on and the
// player never got the email at all.
//
// On the new code the delay judges the outcome when it is due: the sender-side
// rejection sends the journey back to the day-1 step, which re-queues the same
// template from the OTHER sender of the pool, and only then does the flow move
// on. A content rejection (Gmail's unsolicited-mail block) gets the same one
// retry — the owner's ruling reads it as "our sending domain, not their
// mailbox" — and never suppresses the contact. A bad-address bounce (550 5.1.1)
// advances exactly as before: the address is suppressed, and no retry happens.
// The full content behaviour (the retry preferring a sender on another sender
// domain, and the advance after a second rejection) is pinned by the sibling
// TestAutomationContentRejectRetry.
//
// Not run in this environment (needs Postgres + Mailpit): compile-checked with
// `go vet -tags integration,licdev ./tests/integration/...` only. On the old
// code it fails twice over: the sender-rejected contact's day-1 template is sent
// once (never retried, never from the other sender) and no delay pass says
// retry_sender_reject — the bounce is simply ignored.
func TestAutomationSenderRejectRetry(t *testing.T) {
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

	// The marketing integration owns both senders of the day-1 step's pool —
	// with the exact ids the pool names, each with its own from address — and
	// both speak to Mailpit, so both sends go out and are recorded.
	_, err = factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{
			{ID: "pool-a", Email: "pool-a@notifuse.test", Name: "Pool A", IsDefault: true},
			{ID: "pool-b", Email: "pool-b@notifuse.test", Name: "Pool B"},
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

	// email day 1 (two-sender pool) -> delay 1 minute -> email day 2: the live
	// flow's shape, with the bounce landing on the day-1 email the delay waits on.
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
			"name":         "Sender Reject Retry E2E",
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
								{"sender_id": "pool-a", "weight": 50},
								{"sender_id": "pool-b", "weight": 50},
							},
						},
					},
					"next_node_id": delayNodeID,
					"position":    map[string]interface{}{"x": 0, "y": 100},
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

	// Contact A's day-1 email is rejected for who sent it; contact B's for a
	// mailbox that does not exist; contact C's as spam content.
	senderRejected := "reject-a@example.com"
	badAddress := "reject-b@example.com"
	contentRejected := "reject-c@example.com"
	for _, email := range []string{senderRejected, badAddress, contentRejected} {
		_, err = factory.CreateContact(workspace.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID,
			testutil.WithContactListEmail(email),
			testutil.WithContactListListID(list.ID),
			testutil.WithContactListStatus(domain.ContactListStatusActive),
		)
		require.NoError(t, err)
	}

	// sentDay1 waits until the contact's day-1 email has gone out (its message
	// history row, stamped at the provider handoff) and returns its id and sender.
	sentDay1 := func(email string) (messageID, from string) {
		var found bool
		testutil.WaitForCondition(t, func() bool {
			messages, err := factory.GetAutomationMessages(workspace.ID, automationID)
			if err != nil {
				return false
			}
			for _, message := range messages {
				if message.ContactEmail == email && message.TemplateID == template1.ID && !message.SentAt.IsZero() {
					messageID, from, found = message.ID, message.FromAddress, true
					return true
				}
			}
			return false
		}, 2*time.Minute, fmt.Sprintf("waiting for the day-1 email of %s to be sent", email))
		require.True(t, found)
		return messageID, from
	}

	// A day-1 row per contact, with the sender the pool chose.
	rejectedID, rejectedFrom := sentDay1(senderRejected)
	badID, _ := sentDay1(badAddress)
	contentID, contentFrom := sentDay1(contentRejected)
	require.NotEmpty(t, rejectedFrom)
	require.NotEmpty(t, contentFrom)

	// Report each bounce the way the sync job does, naming the message. The
	// sender-side one is Gmail's unauthenticated-email rejection; the other is a
	// plain user-unknown.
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

	counts := ingestBounce(senderRejected, rejectedID,
		"550 5.7.26 Unauthenticated email from domain notifuse.test: rejected by the recipient domain's DMARC policy")
	require.Equal(t, 1, counts.Matched, "the sender-side rejection must land on its message")
	counts = ingestBounce(badAddress, badID, "550 5.1.1 User unknown")
	require.Equal(t, 1, counts.Matched, "the bad-address bounce must land on its message")
	counts = ingestBounce(contentRejected, contentID,
		"550 5.7.1 Gmail has detected that this message is likely unsolicited mail and has blocked it")
	require.Equal(t, 1, counts.Matched, "the content rejection must land on its message")

	// The sender-rejected contact gets day 1 again, from the OTHER sender of the
	// pool, before the flow moves on — and so does the content-rejected one: the
	// owner's ruling reads a content rejection as "our sending domain, not their
	// mailbox", worth the same one retry.
	day1RetryFrom := func(email string) (retries int, retriedFrom string) {
		testutil.WaitForCondition(t, func() bool {
			messages, err := factory.GetAutomationMessages(workspace.ID, automationID)
			if err != nil {
				return false
			}
			retries = 0
			for _, message := range messages {
				if message.ContactEmail == email && message.TemplateID == template1.ID && !message.SentAt.IsZero() {
					retries++
					retriedFrom = message.FromAddress
				}
			}
			return retries >= 2
		}, 3*time.Minute, fmt.Sprintf("waiting for the day-1 retry of %s", email))
		return retries, retriedFrom
	}
	_, senderSideRetriedFrom := day1RetryFrom(senderRejected)
	assert.NotEqual(t, rejectedFrom, senderSideRetriedFrom,
		"the retried day-1 email must come from the other sender of the pool, not %s", rejectedFrom)
	_, contentRetriedFrom := day1RetryFrom(contentRejected)
	assert.NotEqual(t, contentFrom, contentRetriedFrom,
		"the content-rejected contact's retry must come from the other sender of the pool, not %s", contentFrom)

	// The bad-address bounce is never retried: one day-1 send, and the flow
	// moves on as before.
	badMessages, err := factory.GetAutomationMessages(workspace.ID, automationID)
	require.NoError(t, err)
	day1Sends := 0
	for _, message := range badMessages {
		if message.ContactEmail == badAddress && message.TemplateID == template1.ID {
			day1Sends++
		}
	}
	assert.Equal(t, 1, day1Sends, "a bad-address bounce is suppressed, not retried")

	// All three delays have decided by now; their logged passes say what they
	// did. Afterwards every journey reaches the day-2 step. Its marketing gate reads
	// the status the database's status function left on the message's list: a
	// rejection that followed the sender or the content leaves it active (the writer
	// says the bounce does not suppress), so the day-2 email goes out; a dead address
	// bounces the list, is remembered in email_suppressions, and exits at the gate.
	for _, email := range []string{senderRejected, badAddress, contentRejected} {
		ca, err := factory.GetContactAutomation(workspace.ID, automationID, email)
		require.NoError(t, err)
		require.NotNil(t, ca)
		testutil.WaitForCondition(t, func() bool {
			ca, err = factory.GetContactAutomation(workspace.ID, automationID, email)
			return err == nil && ca != nil && ca.Status != domain.ContactAutomationStatusActive
		}, 3*time.Minute, fmt.Sprintf("waiting for the journey of %s to settle", email))

		executions, err := factory.GetNodeExecutions(workspace.ID, ca.ID)
		require.NoError(t, err)
		retryPasses, contentRetryPasses, sentPasses := 0, 0, 0
		for _, execution := range executions {
			if execution.NodeID != delayNodeID || execution.Action != domain.NodeActionCompleted {
				continue
			}
			switch execution.Output["delay_from"] {
			case "retry_sender_reject":
				retryPasses++
				assert.Contains(t, []string{"authentication_failed", "content_rejected"},
					execution.Output["reject_reason"])
				assert.Contains(t, execution.Output, "rejected_sender_domain")
				assert.NotContains(t, execution.Output, email, "never the recipient in the output")
				if execution.Output["content_rejected"] == true {
					contentRetryPasses++
					assert.Equal(t, template1.ID, execution.Output["template_id"],
						"the mark names the template that was rejected")
				}
			case "sent_at":
				sentPasses++
			}
		}
		switch email {
		case senderRejected:
			assert.Equal(t, 1, retryPasses, "the sender-side rejection was answered with exactly one retry")
			assert.GreaterOrEqual(t, sentPasses, 1)
			assert.Zero(t, contentRetryPasses)
		case contentRejected:
			assert.Equal(t, 1, retryPasses, "the content rejection was answered with exactly one retry")
			assert.Equal(t, 1, contentRetryPasses, "the retry pass carries the content mark for a log-tier count")
			assert.GreaterOrEqual(t, sentPasses, 1, "the delay advanced as a normal send after the clean retry")
		default:
			assert.Zero(t, retryPasses, "a bad-address bounce is never retried")
			assert.GreaterOrEqual(t, sentPasses, 1, "the delay advanced as before")
			assert.Zero(t, contentRetryPasses)
		}
	}

	// The end-to-end proof the pre-v53 trigger failed: the two players whose mail was
	// rejected for who sent it or for its content are neither bounced on their list nor
	// remembered as bounced, and they get the day-2 email; the dead address is bounced,
	// remembered, and gets none.
	day2Sent := func(email string) bool {
		messages, err := factory.GetAutomationMessages(workspace.ID, automationID)
		require.NoError(t, err)
		for _, message := range messages {
			if message.ContactEmail == email && message.TemplateID == template2.ID && !message.SentAt.IsZero() {
				return true
			}
		}
		return false
	}
	for _, email := range []string{senderRejected, contentRejected} {
		testutil.WaitForCondition(t, func() bool { return day2Sent(email) }, 3*time.Minute,
			fmt.Sprintf("waiting for the day-2 email of %s (not gated out by a bounced list)", email))
		status, _, suppressed := ownListAndSuppression(t, factory, workspace.ID, list.ID, email)
		assert.Equal(t, string(domain.ContactListStatusActive), status, "%s: the list is not bounced by a rejection of the sender or the content", email)
		assert.False(t, suppressed, "%s: the address is not remembered as bounced", email)
	}
	status, cause, suppressed := ownListAndSuppression(t, factory, workspace.ID, list.ID, badAddress)
	assert.Equal(t, string(domain.ContactListStatusBounced), status, "a dead address bounces the list")
	assert.True(t, suppressed, "and is remembered in email_suppressions")
	assert.Equal(t, "bounced", cause)
	assert.False(t, day2Sent(badAddress), "and gets no day-2 email")
}
