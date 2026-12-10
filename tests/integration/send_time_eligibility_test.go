//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBroadcast_SendTimeEligibility is the responsible-gambling end-to-end: a workspace
// with the send-time eligibility rules on, three eligible contacts, a broadcast queued to
// all of them — and one contact self-excludes (custom_string_3 flips to "true") AFTER the
// mail is queued and BEFORE the worker runs. Exactly two emails must reach Mailpit, and
// the third must settle as skipped, with the reason on its message_history row.
//
// The window between queueing and sending is held open on purpose: the workers are not
// started until the flip has landed, because a worker that had already dispatched the row
// would make the test prove nothing about the send-time check.
//
// NOT RUN in this environment (no Postgres, no Mailpit): compiles under
// `go vet -tags integration,licdev ./tests/integration/...`.
func TestBroadcast_SendTimeEligibility(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, func(cfg *config.Config) testutil.AppInterface {
		return app.NewApp(cfg)
	})
	defer suite.Cleanup()

	client := suite.APIClient
	factory := suite.DataFactory

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))

	_, err = factory.SetupWorkspaceWithSMTPProvider(workspace.ID,
		testutil.WithIntegrationEmailProvider(domain.EmailProvider{
			Kind:    domain.EmailProviderKindSMTP,
			Senders: []domain.EmailSender{domain.NewEmailSender("noreply@notifuse.test", "Eligibility Test")},
			SMTP: &domain.SMTPSettings{
				Host:   "localhost",
				Port:   1025,
				UseTLS: false,
			},
			RateLimitPerMinute: 2000,
		}))
	require.NoError(t, err)

	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)

	// The rules on: self-excluded and account-disabled block, marketing-allowed is
	// required, both queued sources are checked. The rest of the document is whatever the
	// workspace already runs on, read back and patched, so only the new block is named.
	var currentRules struct {
		SendingRules json.RawMessage `json:"sending_rules"`
	}
	require.NoError(t, client.GetJSON("/api/workspaces.getSendingRules?workspace_id="+workspace.ID, &currentRules))
	var rules map[string]interface{}
	require.NoError(t, json.Unmarshal(currentRules.SendingRules, &rules))
	rules["send_time_eligibility"] = map[string]interface{}{
		"enabled": true,
		"sources": []string{"broadcast", "automation"},
		"rules": []map[string]interface{}{
			{"field": "custom_string_3", "block_if_equals": []string{"true"}},
			{"field": "custom_string_5", "block_if_equals": []string{"true"}},
			{"field": "custom_string_4", "require_equals": []string{"true"}},
		},
	}
	updateRulesResp, err := client.Post("/api/workspaces.updateSendingRules", map[string]interface{}{
		"workspace_id":  workspace.ID,
		"sending_rules": rules,
	}, nil)
	require.NoError(t, err)
	defer updateRulesResp.Body.Close()
	require.Equal(t, http.StatusOK, updateRulesResp.StatusCode, "the eligibility block must pass validation")

	list, err := factory.CreateList(workspace.ID, testutil.WithListName("Eligibility List"))
	require.NoError(t, err)

	uniqueTag := uuid.New().String()[:8]
	emails := make([]string, 3)
	for i := range emails {
		emails[i] = fmt.Sprintf("elig-%s-%d@example.com", uniqueTag, i)
		resp, err := client.Post("/api/contacts.upsert", map[string]interface{}{
			"workspace_id": workspace.ID,
			"contact": map[string]interface{}{
				"email":           emails[i],
				"custom_string_3": "false",
				"custom_string_4": "true",
				"custom_string_5": "false",
			},
		}, nil)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		_, err = factory.CreateContactList(workspace.ID,
			testutil.WithContactListEmail(emails[i]),
			testutil.WithContactListListID(list.ID),
			testutil.WithContactListStatus(domain.ContactListStatusActive))
		require.NoError(t, err)
	}

	subject := fmt.Sprintf("Eligibility %s", uniqueTag)
	template, err := factory.CreateTemplate(workspace.ID,
		testutil.WithTemplateName("Eligibility Template"),
		testutil.WithTemplateSubject(subject))
	require.NoError(t, err)

	broadcast, err := factory.CreateBroadcast(workspace.ID,
		testutil.WithBroadcastName("Eligibility Broadcast"),
		testutil.WithBroadcastAudience(domain.AudienceSettings{
			List:                list.ID,
			ExcludeUnsubscribed: true,
		}))
	require.NoError(t, err)

	broadcast.TestSettings.Variations[0].TemplateID = template.ID
	updateResp, err := client.UpdateBroadcast(map[string]interface{}{
		"workspace_id":  workspace.ID,
		"id":            broadcast.ID,
		"name":          broadcast.Name,
		"audience":      broadcast.Audience,
		"schedule":      broadcast.Schedule,
		"test_settings": broadcast.TestSettings,
	})
	require.NoError(t, err)
	updateResp.Body.Close()

	scheduleResp, err := client.ScheduleBroadcast(map[string]interface{}{
		"workspace_id": workspace.ID,
		"id":           broadcast.ID,
		"send_now":     true,
	})
	require.NoError(t, err)
	defer scheduleResp.Body.Close()
	require.Equal(t, http.StatusOK, scheduleResp.StatusCode)

	// Queue the broadcast with the workers off: the task is executed on demand, the queue
	// fills, and nothing sends until the flip below has landed.
	appInstance := suite.ServerManager.GetApp()
	queueRepo := appInstance.GetEmailQueueRepository()
	ctx := context.Background()

	require.Eventually(t, func() bool {
		execResp, err := client.ExecutePendingTasks(10)
		if err == nil {
			execResp.Body.Close()
		}
		counts, err := queueRepo.GetSourceCounts(ctx, workspace.ID, domain.EmailQueueSourceBroadcast, broadcast.ID)
		return err == nil && counts.Pending == 3
	}, 30*time.Second, time.Second, "all three recipients should be queued before the worker runs")

	// The self-exclusion lands after queueing and before sending — the whole point.
	flipResp, err := client.Post("/api/contacts.upsert", map[string]interface{}{
		"workspace_id": workspace.ID,
		"contact": map[string]interface{}{
			"email":           emails[1],
			"custom_string_3": "true",
		},
	}, nil)
	require.NoError(t, err)
	flipResp.Body.Close()
	require.Equal(t, http.StatusOK, flipResp.StatusCode)

	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(context.Background()))

	require.NoError(t,
		testutil.WaitForQueueEmpty(t, queueRepo, workspace.ID, 60*time.Second),
		"the queue should settle: two sent, one skipped")

	// Exactly two delivered; the skipped one never reaches a provider.
	require.NoError(t, testutil.WaitForMailpitMessages(t, subject, 2, 30*time.Second))
	delivered, err := testutil.GetMailpitMessageCount(t, subject)
	require.NoError(t, err)
	assert.Equal(t, 2, delivered, "the self-excluded player must not be mailed")

	// The third settled as skipped, and the reason says which check refused it.
	messageHistoryRepo := appInstance.GetMessageHistoryRepository()
	require.Eventually(t, func() bool {
		stats, err := messageHistoryRepo.GetBroadcastStats(ctx, workspace.ID, broadcast.ID)
		return err == nil && stats != nil && stats.TotalSent == 2 && stats.TotalFailed == 1
	}, 30*time.Second, time.Second, "two sent, one recorded as not sent")

	messages, _, err := messageHistoryRepo.ListMessages(ctx, workspace.ID, workspace.Settings.SecretKey,
		domain.MessageListParams{BroadcastID: broadcast.ID, Limit: 100})
	require.NoError(t, err)

	skipped := 0
	for _, m := range messages {
		if m.ContactEmail == emails[1] {
			skipped++
			require.NotNil(t, m.FailedAt, "the skipped message reads as not sent")
			require.NotNil(t, m.StatusInfo, "the skip reason is on the row")
			assert.Contains(t, *m.StatusInfo, "skipped: not eligible at send time (custom_string_3)")
		}
	}
	assert.Equal(t, 1, skipped, "the self-excluded contact's message_history row carries the reason")
}
