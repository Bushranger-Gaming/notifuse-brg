//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The integration on/off switch through the real stack: the real queue and its fetch SQL, the
// real worker and its orphan pass, the real pool pick, the real route with its audit row, and
// Mailpit.

// switchIntegration flips the switch through the API and hands back the answered integration
// and waiting count.
func switchIntegration(t *testing.T, client *testutil.APIClient, workspaceID, integrationID string, enabled bool, reason string) (*domain.Integration, int64) {
	t.Helper()
	resp, err := client.Post("/api/workspaces.setIntegrationEnabled", map[string]interface{}{
		"workspace_id":   workspaceID,
		"integration_id": integrationID,
		"enabled":        enabled,
		"reason":         reason,
	})
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, "setIntegrationEnabled: %s", body)
	var answered struct {
		Integration *domain.Integration `json:"integration"`
		Waiting     int64               `json:"waiting"`
	}
	require.NoError(t, json.Unmarshal(body, &answered))
	require.NotNil(t, answered.Integration)
	return answered.Integration, answered.Waiting
}

// storedIntegration reads the integration as workspaces.get answers it.
func storedIntegration(t *testing.T, client *testutil.APIClient, workspaceID, integrationID string) map[string]interface{} {
	t.Helper()
	resp, err := client.Get("/api/workspaces.get", map[string]string{"id": workspaceID})
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, "workspaces.get: %s", body)
	var workspace struct {
		Workspace struct {
			Integrations []map[string]interface{} `json:"integrations"`
		} `json:"workspace"`
	}
	require.NoError(t, json.Unmarshal(body, &workspace))
	for _, integration := range workspace.Workspace.Integrations {
		if integration["id"] == integrationID {
			return integration
		}
	}
	t.Fatalf("integration %s not found in workspaces.get", integrationID)
	return nil
}

// switchAuditRows reads the audit rows the switch wrote from the system database.
func switchAuditRows(t *testing.T, suite *testutil.IntegrationTestSuite, workspaceID, integrationID string) []domain.AuditLog {
	t.Helper()
	db := suite.ServerManager.GetApp().GetDB()
	rows, err := db.Query(`
		SELECT id, action, target_id, changes, metadata FROM audit_logs
		WHERE workspace_id = $1 AND action = 'workspaces.setIntegrationEnabled' AND target_id = $2
		ORDER BY occurred_at`, workspaceID, integrationID)
	require.NoError(t, err)
	defer rows.Close()
	var out []domain.AuditLog
	for rows.Next() {
		var log domain.AuditLog
		var changes, metadata []byte
		require.NoError(t, rows.Scan(&log.ID, &log.Action, &log.TargetID, &changes, &metadata))
		if len(changes) > 0 {
			require.NoError(t, json.Unmarshal(changes, &log.Changes))
		}
		if len(metadata) > 0 {
			require.NoError(t, json.Unmarshal(metadata, &log.Metadata))
		}
		out = append(out, log)
	}
	require.NoError(t, rows.Err())
	return out
}

// A switched-off integration's queued rows are not fetched, claimed, failed or counted as an
// attempt — the orphan pass leaves them alone too, an integration that is off being not
// missing — keep their attempts and have no history row, and are sent once it is switched
// back on.
func TestIntegrationSwitchHoldsQueuedRowsAndReleasesThem(t *testing.T) {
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
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)

	integration, err := factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{
			domain.NewEmailSender("news@switch.example.test", "Switch"),
		},
		SMTP:               &domain.SMTPSettings{Host: "localhost", Port: 1025},
		RateLimitPerMinute: 6000,
	}))
	require.NoError(t, err)

	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	require.NoError(t, testutil.ClearMailpitMessages(t))
	subject := "Switch held " + testutil.GenerateRandomString(8)
	to := []string{"switch-1@example.test", "switch-2@example.test", "switch-3@example.test"}
	var rows []*domain.EmailQueueEntry
	ids := make([]string, 0, len(to))
	for _, recipient := range to {
		row := queueRow(integration.ID, "bc-switch", "news@switch.example.test", recipient, subject)
		ids = append(ids, row.MessageID)
		rows = append(rows, row)
	}
	queueRepo := suite.ServerManager.GetApp().GetEmailQueueRepository()
	ctx := context.Background()
	require.NoError(t, queueRepo.Enqueue(ctx, workspace.ID, rows))

	// The switch goes off with mail already waiting: the answer says how much.
	answered, waiting := switchIntegration(t, client, workspace.ID, integration.ID, false, "Bird rejecting the API, 12 Dec")
	require.NotNil(t, answered.Enabled)
	require.False(t, *answered.Enabled)
	assert.Equal(t, "Bird rejecting the API, 12 Dec", answered.DisabledReason)
	assert.NotNil(t, answered.DisabledAt)
	assert.NotEmpty(t, answered.DisabledBy)
	assert.EqualValues(t, len(to), waiting, "the answer counts the rows waiting for the integration")

	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()
	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(workerCtx))

	// Long enough for the orphan pass to have run at least once with the integration off:
	// its rows are not orphans to fail or rebind, whatever the pass makes of a missing one.
	time.Sleep(75 * time.Second)

	held, err := queueRepo.GetBySourceID(ctx, workspace.ID, domain.EmailQueueSourceBroadcast, "bc-switch")
	require.NoError(t, err)
	require.Len(t, held, len(to), "every row is still in the queue, none sent or failed")
	for _, row := range held {
		assert.Equal(t, domain.EmailQueueStatusPending, row.Status, row.ContactEmail)
		assert.Equal(t, 0, row.Attempts, "%s was never claimed, so no attempt of it was spent", row.ContactEmail)
		assert.Nil(t, row.NextRetryAt, "%s is due, as it always was", row.ContactEmail)
		assert.Nil(t, row.LastError, row.ContactEmail)
	}
	var histories int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM message_history WHERE id = ANY($1)`, pq.Array(ids)).Scan(&histories))
	assert.Zero(t, histories, "a row that waits has no history row: it was not sent, not failed")
	delivered := deliveredTo(t, subject)
	assert.Empty(t, delivered, "nothing was sent while the integration was off")
	stats, err := queueRepo.GetStats(ctx, workspace.ID)
	require.NoError(t, err)
	assert.EqualValues(t, len(to), stats.Pending)
	assert.EqualValues(t, 0, stats.Failed, "the orphan pass did not fail the rows of an integration that is off")

	// A player excludes themselves while their email waits: switching back on is a release, so
	// their email is cancelled before anything goes.
	const excluded = "switch-excluded@example.test"
	_, err = factory.CreateContact(workspace.ID, testutil.WithContactEmail(excluded))
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE contacts SET custom_string_3 = 'true' WHERE email = $1`, excluded)
	require.NoError(t, err)
	require.NoError(t, queueRepo.Enqueue(ctx, workspace.ID, []*domain.EmailQueueEntry{
		queueRow(integration.ID, "bc-switch-excluded", "news@switch.example.test", excluded, subject)}))

	// The preview says what switching on will do, and does none of it.
	resp, err := client.Post("/api/workspaces.setIntegrationEnabled", map[string]interface{}{
		"workspace_id": workspace.ID, "integration_id": integration.ID, "enabled": true, "preview": true})
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var preview struct {
		Waiting int64                            `json:"waiting"`
		Release domain.SenderDomainReleaseCounts `json:"release"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&preview))
	assert.EqualValues(t, len(to), preview.Waiting)
	assert.Equal(t, domain.SenderDomainReleaseCounts{ReleasedWaiting: int64(len(to)), Cancelled: 1, CancelledSelfExcluded: 1}, preview.Release)
	assert.Equal(t, false, storedIntegration(t, client, workspace.ID, integration.ID)["enabled"], "still off after a preview")

	// The switch goes back on: the very next rounds send them.
	_, waiting = switchIntegration(t, client, workspace.ID, integration.ID, true, "Bird relented")
	assert.EqualValues(t, len(to), waiting, "what waits once the excluded player's email is cancelled")
	var excludedStatus string
	require.NoError(t, db.QueryRow(`SELECT status FROM email_queue WHERE contact_email = $1`, excluded).Scan(&excludedStatus))
	assert.Equal(t, "cancelled", excludedStatus)
	testutil.WaitForCondition(t, func() bool {
		delivered := deliveredTo(t, subject)
		for _, recipient := range to {
			if delivered[recipient] != 1 {
				return false
			}
		}
		return true
	}, 90*time.Second, "waiting for the mail after the switch went back on")
	require.NoError(t, testutil.WaitForQueueEmpty(t, queueRepo, workspace.ID, 30*time.Second))
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM message_history WHERE id = ANY($1)`, pq.Array(ids)).Scan(&histories))
	assert.Equal(t, len(ids), histories, "each released row was sent once, and its history says so")
	assert.Zero(t, deliveredTo(t, subject)[excluded], "the excluded player was not mailed")
}

// A pool whose senders sit on two integrations: the switched-off integration's senders are
// left out and the others carry the volume; with every integration off the step waits hourly
// with skip_reason integration_off, and it is sent once an integration is switched back on.
func TestIntegrationSwitchPoolFallsBackAndAllOffWaits(t *testing.T) {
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

	marketingSender := domain.EmailSender{ID: "switch-mkt", Email: "mkt@marketing.example.test", Name: "Marketing", IsDefault: true}
	otherSender := domain.EmailSender{ID: "switch-other", Email: "news@other.example.test", Name: "Other"}
	marketing, err := factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind:               domain.EmailProviderKindSMTP,
		Senders:            []domain.EmailSender{marketingSender},
		SMTP:               &domain.SMTPSettings{Host: "localhost", Port: 1025},
		RateLimitPerMinute: 2000,
	}))
	require.NoError(t, err)
	other, err := factory.CreateMailpitSMTPIntegration(workspace.ID,
		testutil.WithIntegrationName("Second integration of the pool"),
		testutil.WithIntegrationEmailProvider(domain.EmailProvider{
			Kind:               domain.EmailProviderKindSMTP,
			Senders:            []domain.EmailSender{otherSender},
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
		testutil.WithTemplateName("Switch pool"), testutil.WithTemplateSubject("Switch pool"),
		withTemplateSender(marketingSender))
	require.NoError(t, err)
	list, err := factory.CreateList(workspace.ID)
	require.NoError(t, err)
	automation := newStateAutomation()
	poolConfig := map[string]interface{}{
		"template_id": template.ID,
		"sender_pool": map[string]interface{}{
			"mode": "random",
			"senders": []map[string]interface{}{
				{"sender_id": marketingSender.ID, "weight": 50},
				{"sender_id": otherSender.ID, "weight": 50},
			},
		},
	}
	createAndActivate(t, client, workspace.ID, []map[string]interface{}{
		{"id": automation.trigger, "automation_id": automation.id, "type": "trigger", "config": map[string]interface{}{},
			"next_node_id": automation.email, "position": map[string]interface{}{"x": 0, "y": 0}},
		{"id": automation.email, "automation_id": automation.id, "type": "email",
			"config": poolConfig, "position": map[string]interface{}{"x": 0, "y": 100}},
	}, automation, list.ID)

	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	t.Run("the switched-off integration's sender is left out and the other carries the volume", func(t *testing.T) {
		switchIntegration(t, client, workspace.ID, other.ID, false, "the second provider's quota is spent for today")

		fellBack := "switch-fallback-" + uuid.New().String()[:8] + "@example.test"
		subscribeSenderOverrideContact(t, factory, workspace.ID, list.ID, fellBack)
		msg, err := waitForEmailByRecipientAddr(t, fellBack, 60*time.Second)
		require.NoError(t, err, "the pool fell back to the marketing integration's sender")
		assert.Equal(t, marketingSender.Email, msg.From.Address, "the send went out from the integration that is on")
	})

	t.Run("every integration off: the step waits hourly with skip_reason integration_off", func(t *testing.T) {
		switchIntegration(t, client, workspace.ID, marketing.ID, false, "the whole provider stops for the night")
		require.NoError(t, testutil.ClearMailpitMessages(t))

		stuck := "switch-stuck-" + uuid.New().String()[:8] + "@example.test"
		subscribeSenderOverrideContact(t, factory, workspace.ID, list.ID, stuck)

		var journey *domain.ContactAutomation
		testutil.WaitForCondition(t, func() bool {
			journey, err = factory.GetContactAutomation(workspace.ID, automation.id, stuck)
			return err == nil && journey != nil &&
				skipReasonOf(t, factory, workspace.ID, journey.ID, automation.email) == "integration_off"
		}, 60*time.Second, "waiting for the journey to wait with the integration off")
		assert.Equal(t, domain.ContactAutomationStatusActive, journey.Status, "held, never failed")
		require.NotNil(t, journey.CurrentNodeID)
		assert.Equal(t, automation.email, *journey.CurrentNodeID, "it waits on the email step")
		require.NotNil(t, journey.ScheduledAt)
		assert.True(t, journey.ScheduledAt.After(time.Now().Add(30*time.Minute)), "looked at again in an hour")

		time.Sleep(5 * time.Second)
		byRecipient, err := testutil.GetMailpitMessagesByRecipient(t, "Switch pool")
		require.NoError(t, err)
		assert.Empty(t, byRecipient[stuck], "nothing was sent by another provider instead")
	})

	t.Run("switched back on: the waiting step is sent", func(t *testing.T) {
		switchIntegration(t, client, workspace.ID, marketing.ID, true, "the night is over")
		// The hourly re-check brought forward, as the sender state test does.
		_, err = db.Exec(`UPDATE contact_automations SET scheduled_at = NOW() WHERE automation_id = $1 AND status = 'active'`, automation.id)
		require.NoError(t, err)

		stuck := "switch-sent-" + uuid.New().String()[:8] + "@example.test"
		subscribeSenderOverrideContact(t, factory, workspace.ID, list.ID, stuck)
		msg, err := waitForEmailByRecipientAddr(t, stuck, 60*time.Second)
		require.NoError(t, err, "a step of an integration that is on sends")
		assert.Equal(t, marketingSender.Email, msg.From.Address, "only the integration that is on sends")
	})
}

// The route's own contract: the reason is required both ways, other integration types are
// refused, a no-op changes and audits nothing, workspaces.updateIntegration keeps the stored
// switch whatever its body says, and an integration stored before the switch existed reads
// as on.
func TestIntegrationSwitchRouteContract(t *testing.T) {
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
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)

	integration, err := factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind:               domain.EmailProviderKindSMTP,
		Senders:            []domain.EmailSender{domain.NewEmailSender("route@switch.example.test", "Route")},
		SMTP:               &domain.SMTPSettings{Host: "localhost", Port: 1025},
		RateLimitPerMinute: 6000,
	}))
	require.NoError(t, err)

	post := func(body map[string]interface{}) (int, string) {
		resp, err := client.Post("/api/workspaces.setIntegrationEnabled", body)
		require.NoError(t, err)
		raw, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.NoError(t, err)
		return resp.StatusCode, string(raw)
	}
	switchBody := func(mutate func(map[string]interface{})) map[string]interface{} {
		body := map[string]interface{}{
			"workspace_id":   workspace.ID,
			"integration_id": integration.ID,
			"enabled":        false,
			"reason":         "the monthly clean",
		}
		if mutate != nil {
			mutate(body)
		}
		return body
	}

	t.Run("the reason is required both ways and the switch itself must be named", func(t *testing.T) {
		status, body := post(switchBody(func(b map[string]interface{}) { delete(b, "reason") }))
		assert.Equal(t, http.StatusBadRequest, status, body)
		assert.Contains(t, body, "reason is required")

		status, body2 := post(switchBody(func(b map[string]interface{}) { delete(b, "reason"); b["enabled"] = true }))
		assert.Equal(t, http.StatusBadRequest, status, "a switch back on needs its reason too: %s", body2)
		assert.Contains(t, body2, "reason is required")

		status, body = post(switchBody(func(b map[string]interface{}) { delete(b, "enabled") }))
		assert.Equal(t, http.StatusBadRequest, status, body)
		assert.Contains(t, body, "enabled is required")

		status, body = post(switchBody(func(b map[string]interface{}) { b["reason"] = strings.Repeat("x", 501) }))
		assert.Equal(t, http.StatusBadRequest, status, body)
		assert.Contains(t, body, "at most 500")

		status, body = post(map[string]interface{}{"workspace_id": workspace.ID, "integration_id": "nope", "enabled": false, "reason": "r"})
		assert.Equal(t, http.StatusBadRequest, status, body)
	})

	t.Run("a member who is not an owner is refused", func(t *testing.T) {
		member, err := factory.CreateUser()
		require.NoError(t, err)
		require.NoError(t, factory.AddUserToWorkspace(member.ID, workspace.ID, "member"))
		token := performCompleteSignInFlow(t, client, member.Email)
		defer client.SetWorkspaceID(workspace.ID)

		status, body := post(switchBody(nil))
		assert.Equal(t, http.StatusOK, status, body)
		client.SetToken(token)
		status, body = post(switchBody(func(b map[string]interface{}) { b["enabled"] = true; b["reason"] = "let me in" }))
		assert.Equal(t, http.StatusForbidden, status, body)
		client.SetToken("") // restore the owner below by signing in again
		ownerToken := performCompleteSignInFlow(t, client, user.Email)
		client.SetToken(ownerToken)
		switchIntegration(t, client, workspace.ID, integration.ID, true, "back on for the rest of the test")
	})

	t.Run("an email validation integration is refused: its own enabled lives in its settings", func(t *testing.T) {
		resp, err := client.Post("/api/workspaces.createIntegration", map[string]interface{}{
			"workspace_id": workspace.ID,
			"name":         "Probe",
			"type":         string(domain.IntegrationTypeEmailValidation),
			"email_validation_settings": map[string]interface{}{
				"endpoint_url": "https://validator-api.example.test/",
				"enabled":      true,
			},
		})
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusCreated, resp.StatusCode, "createIntegration: %s", body)
		var created struct {
			IntegrationID string `json:"integration_id"`
		}
		require.NoError(t, json.Unmarshal(body, &created))

		status, refusal := post(map[string]interface{}{
			"workspace_id": workspace.ID, "integration_id": created.IntegrationID, "enabled": false, "reason": "stop the probe",
		})
		assert.Equal(t, http.StatusBadRequest, status, refusal)
		assert.Contains(t, refusal, "email integrations")
	})

	t.Run("the switch is audited with its reason, and a no-op audits nothing", func(t *testing.T) {
		rows := switchAuditRows(t, suite, workspace.ID, integration.ID)
		// One row so far: the switch back on of the member subtest (the member's own
		// refused attempt wrote none, being a 403 the middleware still records — see below).
		offReason := "the monthly clean, again"
		switchIntegration(t, client, workspace.ID, integration.ID, false, offReason)

		rows = switchAuditRows(t, suite, workspace.ID, integration.ID)
		require.NotEmpty(t, rows)
		last := rows[len(rows)-1]
		assert.Equal(t, "workspaces.setIntegrationEnabled", last.Action)
		enabledChange, ok := last.Changes["enabled"]
		require.True(t, ok, "the audit row carries the switch's old and new value: %v", last.Changes)
		assert.Equal(t, true, enabledChange.Old)
		assert.Equal(t, false, enabledChange.New)
		assert.Equal(t, offReason, last.Metadata["state_change_reason"], "the reason is in the row")

		// Setting what is already set: a 200 that changes and audits nothing.
		before := len(switchAuditRows(t, suite, workspace.ID, integration.ID))
		answered, waiting := switchIntegration(t, client, workspace.ID, integration.ID, false, "saying it again")
		require.NotNil(t, answered.Enabled)
		assert.False(t, *answered.Enabled)
		assert.EqualValues(t, 0, waiting)
		assert.Len(t, switchAuditRows(t, suite, workspace.ID, integration.ID), before, "the no-op wrote no audit row")
		stored := storedIntegration(t, client, workspace.ID, integration.ID)
		assert.Equal(t, offReason, stored["disabled_reason"], "the no-op did not rewrite the reason either")
	})

	t.Run("workspaces.updateIntegration keeps the stored switch whatever its body says", func(t *testing.T) {
		// The console sends the whole provider back; this body also says enabled: true,
		// which the update must ignore.
		stored := storedIntegration(t, client, workspace.ID, integration.ID)
		provider, ok := stored["email_provider"].(map[string]interface{})
		require.True(t, ok)
		update := map[string]interface{}{
			"workspace_id":   workspace.ID,
			"integration_id": integration.ID,
			"name":           "Renamed while off",
			"provider":       provider,
			"enabled":        true,
			"reason":         "the console would not say this",
		}
		resp, err := client.Post("/api/workspaces.updateIntegration", update)
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, "updateIntegration: %s", body)

		after := storedIntegration(t, client, workspace.ID, integration.ID)
		assert.Equal(t, "Renamed while off", after["name"], "the rename went through")
		assert.Equal(t, false, after["enabled"], "the switch stayed off")
		assert.Equal(t, "the monthly clean, again", after["disabled_reason"], "and so did its reason")
		assert.NotNil(t, after["disabled_at"])
		assert.NotEmpty(t, after["disabled_by"])
	})

	t.Run("an integration stored before the switch existed reads as on", func(t *testing.T) {
		// Old JSON: the stored integrations column with no enabled key anywhere, as every
		// installation's is until someone flips a switch.
		db := suite.DBManager.GetDB()
		_, err := db.Exec(`UPDATE workspaces
			SET integrations = (SELECT jsonb_agg(elem - 'enabled' - 'disabled_reason' - 'disabled_at' - 'disabled_by')
			                    FROM jsonb_array_elements(integrations) elem)
			WHERE id = $1`, workspace.ID)
		require.NoError(t, err)

		stored := storedIntegration(t, client, workspace.ID, integration.ID)
		_, hasSwitch := stored["enabled"]
		assert.False(t, hasSwitch, "the stored JSON names no switch")

		// Absent reads as on: switching it off is a change from on.
		switchIntegration(t, client, workspace.ID, integration.ID, false, "the first switch of an old integration")
		rows := switchAuditRows(t, suite, workspace.ID, integration.ID)
		require.NotEmpty(t, rows)
		last := rows[len(rows)-1]
		enabledChange, ok := last.Changes["enabled"]
		require.True(t, ok)
		assert.Equal(t, true, enabledChange.Old, "absent reads as on, so the old value of the first switch is on")
		assert.Equal(t, false, enabledChange.New)
	})
}

// Transactional sends and test emails through a switched-off integration are refused at once
// with a 4xx that names the switch and its reason: there is no queue for them to wait in,
// and nothing is sent by another provider instead.
func TestIntegrationSwitchTransactionalRefused(t *testing.T) {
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
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)

	integration, err := factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind:               domain.EmailProviderKindSMTP,
		Senders:            []domain.EmailSender{domain.NewEmailSender("tx@switch.example.test", "Tx")},
		SMTP:               &domain.SMTPSettings{Host: "localhost", Port: 1025},
		RateLimitPerMinute: 6000,
	}))
	require.NoError(t, err)
	template, err := factory.CreateTemplate(workspace.ID,
		testutil.WithTemplateName("Switch transactional"), testutil.WithTemplateSubject("Switch transactional"))
	require.NoError(t, err)
	notification, err := factory.CreateTransactionalNotification(workspace.ID,
		testutil.WithTransactionalNotificationChannels(domain.ChannelTemplates{
			domain.TransactionalChannelEmail: domain.ChannelTemplate{TemplateID: template.ID, Settings: map[string]interface{}{}},
		}))
	require.NoError(t, err)

	require.NoError(t, testutil.ClearMailpitMessages(t))
	switchIntegration(t, client, workspace.ID, integration.ID, false, "the provider is being re-keyed")

	recipient := "tx-switch-" + uuid.New().String()[:8] + "@example.test"

	t.Run("transactional.send is refused with a 400 that names the switch and its reason", func(t *testing.T) {
		resp, err := client.SendTransactionalNotification(map[string]interface{}{
			"id":       notification.ID,
			"contact":  map[string]interface{}{"email": recipient},
			"channels": []string{"email"},
		})
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode, "refused, not a 500: %s", body)
		assert.Contains(t, string(body), "This integration is switched off: the provider is being re-keyed")
	})

	t.Run("transactional.testTemplate is refused the same way", func(t *testing.T) {
		resp, err := client.Post("/api/transactional.testTemplate", map[string]interface{}{
			"workspace_id":    workspace.ID,
			"template_id":     template.ID,
			"integration_id":  integration.ID,
			"sender_id":       integration.EmailProvider.Senders[0].ID,
			"recipient_email": recipient,
		})
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode, "refused, not a failed test: %s", body)
		assert.Contains(t, string(body), "This integration is switched off: the provider is being re-keyed")
	})

	time.Sleep(3 * time.Second)
	byRecipient, err := testutil.GetMailpitMessagesByRecipient(t, "Switch transactional")
	require.NoError(t, err)
	assert.Empty(t, byRecipient[recipient], "nothing was sent by another provider instead")

	t.Run("switched back on, the same send goes out", func(t *testing.T) {
		switchIntegration(t, client, workspace.ID, integration.ID, true, "re-keyed")
		resp, err := client.Post("/api/transactional.testTemplate", map[string]interface{}{
			"workspace_id":    workspace.ID,
			"template_id":     template.ID,
			"integration_id":  integration.ID,
			"sender_id":       integration.EmailProvider.Senders[0].ID,
			"recipient_email": recipient,
		})
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusOK, resp.StatusCode, string(body))
		_, err = waitForEmailByRecipientAddr(t, recipient, 30*time.Second)
		require.NoError(t, err, "the send went out once the integration was back on")
	})
}

// Two parallel writes never lose one another: the switch and a whole-provider save of the
// same integration land both, and the switches of two integrations land both.
func TestIntegrationSwitchParallelWrites(t *testing.T) {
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
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)

	provider := domain.EmailProvider{
		Kind:               domain.EmailProviderKindSMTP,
		Senders:            []domain.EmailSender{domain.NewEmailSender("race@switch.example.test", "Race")},
		SMTP:               &domain.SMTPSettings{Host: "localhost", Port: 1025},
		RateLimitPerMinute: 6000,
	}
	first, err := factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(provider))
	require.NoError(t, err)
	second, err := factory.CreateMailpitSMTPIntegration(workspace.ID,
		testutil.WithIntegrationName("Second racer"),
		testutil.WithIntegrationEmailProvider(provider))
	require.NoError(t, err)

	t.Run("a switch and a whole-provider save of the same integration never lose one another", func(t *testing.T) {
		for i := 0; i < 5; i++ {
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				switchIntegration(t, client, workspace.ID, first.ID, false, fmt.Sprintf("parallel off %d", i))
			}()
			go func() {
				defer wg.Done()
				resp, err := client.Post("/api/workspaces.updateIntegration", map[string]interface{}{
					"workspace_id":   workspace.ID,
					"integration_id": first.ID,
					"name":           fmt.Sprintf("Racer renamed %d", i),
					"provider": map[string]interface{}{
						"kind":                  string(provider.Kind),
						"rate_limit_per_minute": provider.RateLimitPerMinute,
						"senders": []map[string]interface{}{
							{"id": provider.Senders[0].ID, "email": provider.Senders[0].Email, "name": provider.Senders[0].Name},
						},
						"smtp": map[string]interface{}{"host": "localhost", "port": 1025},
					},
				})
				require.NoError(t, err)
				body, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				require.Equal(t, http.StatusOK, resp.StatusCode, "updateIntegration: %s", body)
			}()
			wg.Wait()

			stored := storedIntegration(t, client, workspace.ID, first.ID)
			assert.Equal(t, false, stored["enabled"], "round %d: the switch survived the concurrent save", i)
			assert.Equal(t, fmt.Sprintf("Racer renamed %d", i), stored["name"], "round %d: the rename survived the concurrent switch", i)
			switchIntegration(t, client, workspace.ID, first.ID, true, fmt.Sprintf("parallel on %d", i))
		}
	})

	t.Run("what changes while the cancelling runs is still there afterwards", func(t *testing.T) {
		switchIntegration(t, client, workspace.ID, first.ID, false, "off for the race")
		workspaceDB, err := factory.GetWorkspaceDB(workspace.ID)
		require.NoError(t, err)
		const excluded = "race-excluded@example.test"
		_, err = factory.CreateContact(workspace.ID, testutil.WithContactEmail(excluded))
		require.NoError(t, err)
		_, err = workspaceDB.Exec(`UPDATE contacts SET custom_string_3 = 'true' WHERE email = $1`, excluded)
		require.NoError(t, err)
		require.NoError(t, suite.ServerManager.GetApp().GetEmailQueueRepository().Enqueue(context.Background(), workspace.ID,
			[]*domain.EmailQueueEntry{queueRow(first.ID, "bc-race", provider.Senders[0].Email, excluded, "race")}))

		// Somebody holds the queue row, so the cancelling waits for it.
		holder, err := workspaceDB.Begin()
		require.NoError(t, err)
		defer func() { _ = holder.Rollback() }()
		_, err = holder.Exec(`SELECT id FROM email_queue WHERE contact_email = $1 FOR UPDATE`, excluded)
		require.NoError(t, err)

		done := make(chan struct{})
		go func() {
			defer close(done)
			switchIntegration(t, client, workspace.ID, first.ID, true, "back on")
		}()
		testutil.WaitForCondition(t, func() bool {
			var waiting int
			err := workspaceDB.QueryRow(`SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting)
			return err == nil && waiting > 0
		}, 4*time.Second, "waiting for the cancelling to wait on the row")

		// Meanwhile a setting changes, and the box's script writes a throttle straight into the row.
		systemDB := suite.DBManager.GetDB()
		_, err = systemDB.Exec(`UPDATE workspaces SET settings = jsonb_set(settings, '{website_url}', '"https://changed.example.test"'),
			integrations = (SELECT jsonb_agg(CASE WHEN one ->> 'id' = $2 THEN jsonb_set(one, '{email_provider,rate_limit_per_minute}', '77') ELSE one END)
			                FROM jsonb_array_elements(integrations) one)
			WHERE id = $1`, workspace.ID, first.ID)
		require.NoError(t, err)
		require.NoError(t, holder.Commit())
		<-done

		var website string
		require.NoError(t, systemDB.QueryRow(`SELECT settings ->> 'website_url' FROM workspaces WHERE id = $1`, workspace.ID).Scan(&website))
		assert.Equal(t, "https://changed.example.test", website, "the setting changed during the cancelling stands")
		stored := storedIntegration(t, client, workspace.ID, first.ID)
		assert.Equal(t, true, stored["enabled"])
		assert.EqualValues(t, 77, stored["email_provider"].(map[string]interface{})["rate_limit_per_minute"], "and so does the throttle written by hand")
	})

	t.Run("the switches of two integrations of one workspace land both", func(t *testing.T) {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); switchIntegration(t, client, workspace.ID, first.ID, false, "first off") }()
		go func() { defer wg.Done(); switchIntegration(t, client, workspace.ID, second.ID, false, "second off") }()
		wg.Wait()

		assert.Equal(t, false, storedIntegration(t, client, workspace.ID, first.ID)["enabled"])
		assert.Equal(t, false, storedIntegration(t, client, workspace.ID, second.ID)["enabled"])
	})
}
