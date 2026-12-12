//go:build integration

package integration

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The warm-up on the layout the live box has: the provider's events are not in the workspace's
// database (they live in a database of the sync job), and everything the engine knows of them came
// through POST /api/messages.ingestDeliveryEvents. A deferral is stored and changes nothing else,
// and the engine judges the day by it.

type deferredFixture struct {
	t         *testing.T
	client    *testutil.APIClient
	factory   *testutil.TestDataFactory
	workspace *domain.Workspace
	db        *sql.DB
	engine    *service.SenderWarmupEngine
	baseURL   string
}

func newDeferredFixture(t *testing.T) *deferredFixture {
	t.Helper()
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	t.Cleanup(testutil.CleanupTestEnvironment)
	suite := testutil.NewIntegrationTestSuite(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	t.Cleanup(suite.Cleanup)
	f := &deferredFixture{t: t, client: suite.APIClient, factory: suite.DataFactory, baseURL: suite.ServerManager.GetURL()}
	user, err := f.factory.CreateUser()
	require.NoError(t, err)
	f.workspace, err = f.factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, f.factory.AddUserToWorkspace(user.ID, f.workspace.ID, "owner"))
	require.NoError(t, f.client.Login(user.Email, "password"))
	f.client.SetWorkspaceID(f.workspace.ID)
	f.db, err = f.factory.GetWorkspaceDB(f.workspace.ID)
	require.NoError(t, err)
	workspaces := suite.ServerManager.GetApp().GetWorkspaceRepository()
	f.engine = service.NewSenderWarmupEngine(workspaces, repository.NewSenderDomainRepository(workspaces),
		repository.NewSenderWarmupRepository(workspaces), logger.NewLogger())
	for _, table := range []string{"unione_events", "provider_events"} {
		var there bool
		require.NoError(t, f.db.QueryRow(`SELECT to_regclass($1) IS NOT NULL`, table).Scan(&there))
		require.False(t, there, "%s is not in a workspace's database", table)
	}
	return f
}

// sent writes one message of the sender to a contact of its own and answers the message id.
func (f *deferredFixture) sent(sender string, at time.Time) (messageID, email string) {
	f.t.Helper()
	email = fmt.Sprintf("player-%s@example.com", uuid.New().String()[:8])
	_, err := f.factory.CreateContact(f.workspace.ID, testutil.WithContactEmail(email))
	require.NoError(f.t, err)
	messageID = strings.ReplaceAll(uuid.New().String(), "-", "")
	_, err = f.factory.CreateMessageHistory(f.workspace.ID, testutil.WithMessageID(messageID), testutil.WithMessageContact(email),
		testutil.WithMessageTemplate("tpl"), testutil.WithMessageSentAt(at))
	require.NoError(f.t, err)
	_, err = f.db.Exec(`UPDATE message_history SET delivered_at = NULL, failed_at = NULL, bounced_at = NULL,
		channel_options = jsonb_build_object('from_address', $2::text) WHERE id = $1`, messageID, sender)
	require.NoError(f.t, err)
	return messageID, email
}

func (f *deferredFixture) ingest(events ...map[string]interface{}) domain.DeliveryEventCounts {
	f.t.Helper()
	resp, err := f.client.Post("/api/messages.ingestDeliveryEvents", map[string]interface{}{"workspace_id": f.workspace.ID, "events": events})
	require.NoError(f.t, err)
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(f.t, http.StatusOK, resp.StatusCode, string(raw))
	var counts domain.DeliveryEventCounts
	require.NoError(f.t, json.Unmarshal(raw, &counts))
	return counts
}

// tables is a fingerprint of every table of the workspace's database.
func (f *deferredFixture) tables() map[string]string {
	f.t.Helper()
	rows, err := f.db.Query(`SELECT tablename FROM pg_tables WHERE schemaname = 'public'`)
	require.NoError(f.t, err)
	var names []string
	for rows.Next() {
		var name string
		require.NoError(f.t, rows.Scan(&name))
		names = append(names, name)
	}
	require.NoError(f.t, rows.Err())
	_ = rows.Close()
	require.Contains(f.t, names, "contact_timeline")
	prints := map[string]string{}
	for _, name := range names {
		var print string
		require.NoError(f.t, f.db.QueryRow(`SELECT COUNT(*) || ' ' || coalesce(md5(string_agg(t::text, '|' ORDER BY t::text)), '') FROM "`+name+`" t`).Scan(&print))
		prints[name] = print
	}
	return prints
}

// A deferral writes one row of inbound_webhook_events and not one byte anywhere else: not on the
// contact, its lists or the message, no timeline entry, no outgoing webhook, no flow.
func TestDeferredDeliveryEventChangesNothingElse(t *testing.T) {
	f := newDeferredFixture(t)
	const sender = "promo@mail.example.com"

	// Something listens to everything: a webhook subscription to every kind of event there is.
	resp, err := f.client.Post("/api/webhookSubscriptions.create", map[string]interface{}{
		"workspace_id": f.workspace.ID, "name": "all", "url": "https://example.com/hook", "event_types": domain.WebhookEventTypes,
	})
	require.NoError(t, err)
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode, string(raw))

	at := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	messageID, email := f.sent(sender, at)
	_, otherEmail := f.sent(sender, at)
	byID := map[string]interface{}{"message_id": messageID, "contact_email": email, "event_time": at.Add(time.Minute).Format(time.RFC3339),
		"type": "deferred", "reason": "421 4.7.0 try again later", "provider": "unione", "provider_event_id": "ev-1"}
	byAddress := map[string]interface{}{"contact_email": otherEmail, "sent_from": sender, "event_time": at.Add(time.Minute).Format(time.RFC3339),
		"type": "deferred", "reason": "451 greylisted", "provider": "other", "provider_event_id": "ev-2"}
	before := f.tables()

	assert.Equal(t, domain.DeliveryEventCounts{Matched: 2}, f.ingest(byID, byAddress))
	assert.Equal(t, domain.DeliveryEventCounts{Duplicate: 2}, f.ingest(byID, byAddress), "a replay stores nothing twice")

	after := f.tables()
	assert.NotEqual(t, before["inbound_webhook_events"], after["inbound_webhook_events"])
	delete(before, "inbound_webhook_events")
	delete(after, "inbound_webhook_events")
	assert.Equal(t, before, after)

	var kind, diagnostic, provider string
	require.NoError(t, f.db.QueryRow(`SELECT type, bounce_diagnostic, bounce_category FROM inbound_webhook_events WHERE message_id = $1`, messageID).
		Scan(&kind, &diagnostic, &provider))
	assert.Equal(t, []string{"deferred", "421 4.7.0 try again later", "unione"}, []string{kind, diagnostic, provider})

	// The fingerprint sees what another type does, so "nothing changed" above means something.
	byID["type"], byID["provider_event_id"] = "delivered", "ev-3"
	f.ingest(byID)
	delivered := f.tables()
	assert.NotEqual(t, after["contact_timeline"], delivered["contact_timeline"])
	assert.NotEqual(t, after["message_history"], delivered["message_history"])

	// The deferral of a message does not show the message's delivery twice on the timeline.
	var body struct {
		Timeline []struct {
			EntityType string `json:"entity_type"`
		} `json:"timeline"`
	}
	list, err := f.client.Get("/api/timeline.list?workspace_id=" + f.workspace.ID + "&limit=100&email=" + email)
	require.NoError(t, err)
	raw, _ = io.ReadAll(list.Body)
	_ = list.Body.Close()
	require.Equal(t, http.StatusOK, list.StatusCode, string(raw))
	require.NoError(t, json.Unmarshal(raw, &body))
	inbound := 0
	for _, entry := range body.Timeline {
		if entry.EntityType == "inbound_webhook_event" {
			inbound++
		}
	}
	assert.Equal(t, 1, inbound, "the delivery, once")
}

// The whole way of the live box: events posted through the route, the day judged by them, and the
// page telling what arrived.
func TestWarmupIsJudgedByEventsFromTheRoute(t *testing.T) {
	f := newDeferredFixture(t)
	today := domain.DefaultSendingRules().SendingDay().DayStart(time.Now())
	noon := today.Add(-12 * time.Hour)

	// Three domains on 120 a day, all of it used: one clean, one with a third put off, one nobody reports on.
	domains := map[string]int{"clean.example.com": 1, "deferred.example.com": 40, "silent.example.com": 0}
	for name, deferred := range domains {
		resp, err := f.client.Post("/api/senderDomains.update", map[string]interface{}{"workspace_id": f.workspace.ID, "domain": name,
			"warmup_enabled": true, "warmup_start_cap": 100, "warmup_day": 3, "warmup_cap": 120})
		require.NoError(t, err)
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, string(raw))
		var events []map[string]interface{}
		for i := 0; i < 120; i++ {
			id, _ := f.sent("news@"+name, noon.Add(time.Duration(i)*time.Second))
			if name == "silent.example.com" {
				continue
			}
			event := map[string]interface{}{"message_id": id, "event_time": noon.Add(time.Hour).Format(time.RFC3339), "type": "delivered",
				"provider": "unione", "provider_event_id": id}
			if i < deferred {
				event["type"], event["reason"] = "deferred", "421 4.7.0 try again later"
			}
			events = append(events, event)
		}
		if len(events) > 0 {
			require.Equal(t, 120, f.ingest(events...).Matched)
		}
	}
	_, err := f.db.Exec(`UPDATE sender_domains SET warmup_start_date = $1`, today.Add(-72*time.Hour))
	require.NoError(t, err)

	require.NoError(t, f.engine.RunWorkspace(context.Background(), f.workspace.ID, today.Add(5*time.Minute)))

	resp, err := f.client.Get("/api/senderDomains.list?workspace_id=" + f.workspace.ID)
	require.NoError(t, err)
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, string(raw))
	var body struct {
		SenderDomains []domain.SenderDomainView `json:"sender_domains"`
	}
	require.NoError(t, json.Unmarshal(raw, &body))
	seen := map[string]domain.SenderDomainView{}
	for _, view := range body.SenderDomains {
		seen[view.Domain] = view
	}

	assert.Equal(t, 150, seen["clean.example.com"].TodaysCap, "grown a quarter")
	assert.Equal(t, 100, seen["deferred.example.com"].TodaysCap, "a bad day: cut, and never under the start limit")
	assert.Contains(t, *seen["deferred.example.com"].LastReason, "33.3% deferrals")
	assert.Equal(t, 120, seen["silent.example.com"].TodaysCap, "no news: held")
	assert.Contains(t, *seen["silent.example.com"].LastReason, "no delivery feedback arrived for 120 sends")

	require.NotNil(t, seen["deferred.example.com"].Feedback)
	assert.Equal(t, 120, seen["deferred.example.com"].Feedback.Reported)
	assert.Equal(t, 40, seen["deferred.example.com"].Feedback.Deferred)
	assert.False(t, seen["deferred.example.com"].FeedbackMissing)
	assert.True(t, seen["silent.example.com"].FeedbackMissing)

	// The check before a release says the same, and fails on the domain nobody reports on.
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 here: scripts/warmup_preflight.py was not run")
	}
	preflight := func(names ...string) (string, int) {
		command := exec.Command(python, append([]string{"../../scripts/warmup_preflight.py", f.baseURL, f.workspace.ID}, names...)...)
		command.Env = append(os.Environ(), "NOTIFUSE_API_KEY="+f.client.GetToken())
		out, _ := command.CombinedOutput()
		return string(out), command.ProcessState.ExitCode()
	}
	out, code := preflight()
	assert.Equal(t, 1, code, out)
	assert.Contains(t, out, "1 of 3 failed")
	assert.Regexp(t, `silent\.example\.com .*FAIL: sent mail and not one delivery event arrived`, out)
	out, code = preflight("clean.example.com", "deferred.example.com")
	assert.Equal(t, 0, code, out)
	assert.Regexp(t, `deferred\.example\.com +120 +120 +80 +0 +40  ok`, out)
	out, code = preflight("unknown.example.com")
	assert.Equal(t, 1, code, out)
	_, err = f.db.Exec(`UPDATE inbound_webhook_events SET timestamp = timestamp - INTERVAL '30 hours'`)
	require.NoError(t, err)
	out, code = preflight("clean.example.com")
	assert.Equal(t, 1, code, out)
	assert.Contains(t, out, "FAIL: delivery events stopped on")
}
