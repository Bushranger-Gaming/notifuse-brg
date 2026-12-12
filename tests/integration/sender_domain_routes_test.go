//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The sender domains routes on a real server: what the page reads, what a write records in
// the audit log, what the request's own fields refuse, and who may write the blocklist
// verdicts.

type senderDomainRouteFixture struct {
	client  *testutil.APIClient
	factory *testutil.TestDataFactory
	user    *domain.User
	apiKey  *domain.User
	// integration is the SMTP integration of the workspace, with the senders the page lists.
	integration *domain.Integration
	// userToken and apiKeyToken stand the caller's credential back up after the other
	// kind was used.
	userToken   string
	apiKeyToken string
}

func newSenderDomainRouteFixture(t *testing.T) *senderDomainRouteFixture {
	t.Helper()
	testutil.SetupTestEnvironment()
	t.Cleanup(testutil.CleanupTestEnvironment)

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	t.Cleanup(suite.Cleanup)

	f := &senderDomainRouteFixture{
		client:  suite.APIClient,
		factory: suite.DataFactory,
	}
	user, err := f.factory.CreateUser()
	require.NoError(t, err)
	workspace, err := f.factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, f.factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))
	f.user = user

	f.integration, err = f.factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		SMTP: &domain.SMTPSettings{Host: "localhost", Port: 1025},
		Senders: []domain.EmailSender{
			domain.NewEmailSender("news@mail.example.com", "News"),
			domain.NewEmailSender("promo@shop.example.org", "Promo"),
		},
		RateLimitPerMinute: 30,
	}))
	require.NoError(t, err)

	require.NoError(t, f.client.Login(user.Email, "password"))
	f.client.SetWorkspaceID(workspace.ID)
	f.userToken = f.client.GetToken()

	// An API key with the same grant the warm-up controller holds.
	apiKey, err := f.factory.CreateAPIKey(workspace.ID)
	require.NoError(t, err)
	f.apiKey = apiKey
	authService := suite.ServerManager.GetApp().GetAuthService().(*service.AuthService)
	f.apiKeyToken = authService.GenerateAPIAuthToken(apiKey)
	require.NotEmpty(t, f.apiKeyToken)

	return f
}

// asUser and asAPIKey stand the caller's credential up for one call.
func (f *senderDomainRouteFixture) asUser()   { f.client.SetToken(f.userToken) }
func (f *senderDomainRouteFixture) asAPIKey() { f.client.SetToken(f.apiKeyToken) }

func (f *senderDomainRouteFixture) list(t *testing.T) []domain.SenderDomainView {
	t.Helper()
	resp, err := f.client.Get("/api/senderDomains.list")
	require.NoError(t, err)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var page struct {
		SenderDomains []domain.SenderDomainView `json:"sender_domains"`
	}
	require.NoError(t, json.Unmarshal(body, &page))
	return page.SenderDomains
}

func (f *senderDomainRouteFixture) update(t *testing.T, body map[string]interface{}) (int, map[string]interface{}) {
	t.Helper()
	resp, err := f.client.Post("/api/senderDomains.update", body)
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var decoded map[string]interface{}
	require.NoError(t, json.Unmarshal(raw, &decoded))
	return resp.StatusCode, decoded
}

func TestSenderDomainRoutes(t *testing.T) {
	testutil.SkipIfShort(t)
	f := newSenderDomainRouteFixture(t)

	t.Run("the page reads every sending domain, seeded where no record holds it", func(t *testing.T) {
		views := f.list(t)
		require.Len(t, views, 2)
		assert.Equal(t, "mail.example.com", views[0].Domain)
		assert.False(t, views[0].HasRecord, "a fresh workspace has stored nothing yet")
		assert.Equal(t, 480, views[0].DailyCap)
		require.Len(t, views[0].Integrations, 1)
		assert.Equal(t, []string{"news@mail.example.com"}, views[0].Integrations[0].SenderAddresses)
		assert.Equal(t, "shop.example.org", views[1].Domain)
	})

	t.Run("a write is answered, kept and recorded in the audit log", func(t *testing.T) {
		f.asUser()
		status, body := f.update(t, map[string]interface{}{
			"workspace_id": f.client.GetWorkspaceID(),
			"domain":       "mail.example.com",
			"daily_cap":    1200,
		})
		require.Equal(t, http.StatusOK, status, fmt.Sprint(body))
		record, ok := body["sender_domain"].(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, float64(1200), record["daily_cap"])

		views := f.list(t)
		require.Len(t, views, 2)
		assert.True(t, views[0].HasRecord)
		assert.Equal(t, 1200, views[0].DailyCap)

		// The audit row: the domain as its target, the cap old and new.
		page := listAuditLogs(t, f.client, map[string]string{"workspace_id": f.client.GetWorkspaceID()})
		var row *domain.AuditLog
		for _, candidate := range page.Logs {
			if candidate.Action == "senderDomains.update" {
				row = candidate
			}
		}
		require.NotNil(t, row, "the update wrote an audit row")
		assert.Equal(t, domain.AuditTargetSenderDomain, row.TargetType)
		assert.Equal(t, "mail.example.com", row.TargetID)
		// The first write of a domain names the record coming into being and the cap it
		// landed on; there was no old cap to name.
		require.Contains(t, row.Changes, "record")
		assert.Equal(t, false, row.Changes["record"].Old)
		assert.Equal(t, true, row.Changes["record"].New)
		require.Contains(t, row.Changes, "daily_cap")
		assert.Equal(t, float64(1200), row.Changes["daily_cap"].New)

		// A second write names the cap's old and new values both.
		status, body = f.update(t, map[string]interface{}{
			"workspace_id": f.client.GetWorkspaceID(),
			"domain":       "mail.example.com",
			"daily_cap":    1300,
		})
		require.Equal(t, http.StatusOK, status, fmt.Sprint(body))
		page = listAuditLogs(t, f.client, map[string]string{"workspace_id": f.client.GetWorkspaceID()})
		row = nil
		for _, candidate := range page.Logs {
			if candidate.Action == "senderDomains.update" && candidate.Changes["daily_cap"].Old != nil {
				row = candidate
			}
		}
		require.NotNil(t, row, "the second update wrote an audit row")
		assert.Equal(t, float64(1200), row.Changes["daily_cap"].Old)
		assert.Equal(t, float64(1300), row.Changes["daily_cap"].New)
	})

	t.Run("what the request's own fields refuse is a 400", func(t *testing.T) {
		f.asUser()
		status, body := f.update(t, map[string]interface{}{
			"workspace_id": f.client.GetWorkspaceID(),
			"domain":       "mail.example.com",
			"daily_cap":    -1,
		})
		assert.Equal(t, http.StatusBadRequest, status, fmt.Sprint(body))

		status, body = f.update(t, map[string]interface{}{
			"workspace_id": f.client.GetWorkspaceID(),
			"domain":       "mail.example.com",
			"warmup_day":   -3,
		})
		assert.Equal(t, http.StatusBadRequest, status, fmt.Sprint(body))

		status, body = f.update(t, map[string]interface{}{
			"workspace_id":  f.client.GetWorkspaceID(),
			"domain":        "mail.example.com",
			"warmup_status": "fast",
		})
		assert.Equal(t, http.StatusBadRequest, status, fmt.Sprint(body))
	})

	t.Run("a cap over the warm-up target is a 400", func(t *testing.T) {
		f.asUser()
		status, body := f.update(t, map[string]interface{}{
			"workspace_id":      f.client.GetWorkspaceID(),
			"domain":            "shop.example.org",
			"warmup_status":     "warming",
			"warmup_target_cap": 9095,
			"daily_cap":         9096,
		})
		assert.Equal(t, http.StatusBadRequest, status, fmt.Sprint(body))
		assert.Contains(t, fmt.Sprint(body), "warm-up target")
	})

	t.Run("the console cannot write the blocklist fields; the domain check's key can", func(t *testing.T) {
		f.asUser()
		status, body := f.update(t, map[string]interface{}{
			"workspace_id":     f.client.GetWorkspaceID(),
			"domain":           "shop.example.org",
			"blocklist_status": "listed",
		})
		assert.Equal(t, http.StatusForbidden, status, fmt.Sprint(body))

		f.asAPIKey()
		status, body = f.update(t, map[string]interface{}{
			"workspace_id":         f.client.GetWorkspaceID(),
			"domain":               "shop.example.org",
			"blocklist_status":     "listed",
			"blocklist_checked_at": "2026-12-11T00:00:00Z",
		})
		require.Equal(t, http.StatusOK, status, fmt.Sprint(body))
		record, ok := body["sender_domain"].(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, "listed", record["blocklist_status"])

		// And the page reads the verdict back, read-only.
		views := f.list(t)
		require.NotNil(t, views[1].BlocklistStatus)
		assert.Equal(t, domain.SenderDomainBlocklistListed, *views[1].BlocklistStatus)
	})

	t.Run("the page counts the last 24 hours by the From domain, and names the pools that use a domain", func(t *testing.T) {
		f.asUser()
		workspaceID := f.client.GetWorkspaceID()
		now := time.Now().UTC()

		send := func(from string, age time.Duration, mutate func(*domain.MessageHistory)) {
			_, err := f.factory.CreateMessageHistory(workspaceID, func(m *domain.MessageHistory) {
				m.TemplateID = "tpl-" + uuid.New().String()[:8] // the column holds 32 characters, a UUID has 36
				m.ChannelOptions = &domain.ChannelOptions{FromAddress: from}
				m.SentAt = now.Add(-age)
				if mutate != nil {
					mutate(m)
				}
			})
			require.NoError(t, err)
		}
		at := func(t time.Time) *time.Time { return &t }
		text := func(s string) *string { return &s }

		// news@mail.example.com: five tried in the day, two went out: one delivered, one deferred on a 4xx
		// answer, one bounced (a bounce is not also a deferral, whatever its text says), one
		// refused on a 5xx answer and one that failed on a network error whose text holds
		// an address starting with 4 — neither of those two, nor the deferred one, went out.
		send("news@mail.example.com", time.Hour, func(m *domain.MessageHistory) { m.DeliveredAt = at(now) })
		send("News@MAIL.example.com", time.Hour, func(m *domain.MessageHistory) {
			m.FailedAt, m.StatusInfo = at(now), text("451 4.7.1 Greylisted, try again later")
		})
		send("news@mail.example.com", time.Hour, func(m *domain.MessageHistory) {
			m.FailedAt, m.BouncedAt, m.StatusInfo = at(now), at(now), text("450 4.2.2 mailbox full")
		})
		send("news@mail.example.com", time.Hour, func(m *domain.MessageHistory) {
			m.FailedAt, m.StatusInfo = at(now), text("554 5.7.1 message rejected")
		})
		send("news@mail.example.com", time.Hour, func(m *domain.MessageHistory) {
			m.FailedAt, m.StatusInfo = at(now), text("dial tcp 4.5.6.7:25: i/o timeout")
		})
		// outside the day, and another domain's.
		send("news@mail.example.com", 30*time.Hour, func(m *domain.MessageHistory) { m.DeliveredAt = at(now) })
		send("promo@shop.example.org", time.Hour, func(m *domain.MessageHistory) { m.DeliveredAt = at(now) })

		// A broadcast and an automation with a pool of both senders, and a finished broadcast
		// and a deleted automation that use the shop domain only: they use nothing now.
		news, promo := f.integration.EmailProvider.Senders[0].ID, f.integration.EmailProvider.Senders[1].ID
		pool := fmt.Sprintf(`{"mode":"sequential","senders":[{"sender_id":"%s","weight":50},{"sender_id":"%s","weight":50}]}`, news, promo)
		shopOnly := fmt.Sprintf(`{"mode":"sequential","senders":[{"sender_id":"%s","weight":100}]}`, promo)
		db, err := f.factory.GetWorkspaceDB(workspaceID)
		require.NoError(t, err)
		insertBroadcast := func(id, name, status, poolJSON string) {
			_, err := db.Exec(`INSERT INTO broadcasts (id, workspace_id, name, status, audience, schedule, test_settings, created_at, updated_at)
				VALUES ($1, $2, $3, $4, '{}', '{}', $5::jsonb, NOW(), NOW())`,
				id, workspaceID, name, status, fmt.Sprintf(`{"variations":[{"template_id":"t1","sender_pool":%s}]}`, poolJSON))
			require.NoError(t, err)
		}
		insertAutomation := func(id, name string, deleted bool, poolJSON string) {
			nodes := fmt.Sprintf(`[{"id":"n1","type":"trigger","config":{}},{"id":"n2","type":"email","config":{"sender_pool":%s}}]`, poolJSON)
			_, err := db.Exec(`INSERT INTO automations (id, workspace_id, name, status, trigger_config, nodes, deleted_at)
				VALUES ($1, $2, $3, 'live', '{}', $4::jsonb, CASE WHEN $5 THEN NOW() END)`,
				id, workspaceID, name, nodes, deleted)
			require.NoError(t, err)
		}
		insertBroadcast("bc-pool", "Newsletter", "scheduled", pool)
		insertBroadcast("bc-done", "Old promo", "processed", pool)
		insertAutomation("au-pool", "Welcome series", false, pool)
		insertAutomation("au-gone", "Retired", true, shopOnly)

		views := f.list(t)
		require.Len(t, views, 2)
		mail, shop := views[0], views[1]
		require.Equal(t, "mail.example.com", mail.Domain)

		assert.Equal(t, domain.SenderDomainStats{Sent: 2, Delivered: 1, Deferred: 1, Bounced: 1}, mail.Last24h,
			"the From domain is read case-insensitively; only what went out is sent (the delivered and the bounced one, not the three that failed); a bounce and a network error are no deferral; the old send is out")
		assert.Equal(t, domain.SenderDomainStats{Sent: 1, Delivered: 1}, shop.Last24h)

		wantPools := []domain.SenderDomainPool{
			{Kind: domain.SenderPoolKindAutomation, ID: "au-pool", Name: "Welcome series"},
			{Kind: domain.SenderPoolKindBroadcast, ID: "bc-pool", Name: "Newsletter"},
		}
		assert.ElementsMatch(t, wantPools, mail.Pools, "a pool with a sender on the domain; a finished broadcast and a deleted automation are none")
		assert.ElementsMatch(t, wantPools, shop.Pools)
	})

	t.Run("an address with an at-sign in its quoted local part is a send of the domain after the last one", func(t *testing.T) {
		f.asUser()
		before := f.list(t)[0].Last24h.Sent
		_, err := f.factory.CreateMessageHistory(f.client.GetWorkspaceID(), func(m *domain.MessageHistory) {
			m.TemplateID = "tpl-" + uuid.New().String()[:8]
			m.ChannelOptions = &domain.ChannelOptions{FromAddress: `"news@brand"@Mail.Example.com`}
			m.SentAt = time.Now().UTC().Add(-time.Hour)
		})
		require.NoError(t, err)

		views := f.list(t)

		assert.Equal(t, before+1, views[0].Last24h.Sent, "counted under mail.example.com, where the worker charged it")
	})
}

// Writers of different fields of one domain both land. The warm-up controller writes the cap and
// the day, the domain check the blocklist verdict, a person the hold and the reason, through the
// one route and at any moment. The route read the record, merged what the request named into it
// and wrote the whole row back: the writer that read first wrote the other's fields back to
// their old values, and its audit row named a "before" the write had not replaced.
func TestSenderDomainRoutesWritersOfDifferentFieldsAllLand(t *testing.T) {
	testutil.SkipIfShort(t)
	f := newSenderDomainRouteFixture(t)
	f.asAPIKey()
	workspaceID := f.client.GetWorkspaceID()

	// The record exists first, as it does once the migration has seeded it.
	status, body := f.update(t, map[string]interface{}{"workspace_id": workspaceID, "domain": "mail.example.com", "daily_cap": 480})
	require.Equal(t, http.StatusOK, status, fmt.Sprint(body))

	const rounds = 15
	for round := 1; round <= rounds; round++ {
		statuses := []string{"warming", "held"}
		verdicts := []string{"clear", "listed"}
		requests := []map[string]interface{}{
			{"daily_cap": 1000 + round},
			{"warmup_day": round},
			{"warmup_status": statuses[round%2]},
			{"warmup_gates_enabled": round%2 == 0},
			{"warmup_hold": round%2 == 1},
			{"last_reason": fmt.Sprintf("round %d", round)},
			{"blocklist_status": verdicts[round%2]},
		}
		var wg sync.WaitGroup
		statuses2 := make([]int, len(requests))
		for i := range requests {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				request := map[string]interface{}{"workspace_id": workspaceID, "domain": "mail.example.com"}
				for key, value := range requests[i] {
					request[key] = value
				}
				resp, err := f.client.Post("/api/senderDomains.update", request)
				if err != nil {
					return
				}
				statuses2[i] = resp.StatusCode
				resp.Body.Close()
			}(i)
		}
		wg.Wait()
		for i, code := range statuses2 {
			require.Equal(t, http.StatusOK, code, "writer %d of round %d", i, round)
		}

		record := f.list(t)[0]
		require.Equal(t, 1000+round, record.DailyCap, "round %d: the cap", round)
		require.NotNil(t, record.WarmupDay, "round %d: the day", round)
		require.Equal(t, round, *record.WarmupDay, "round %d: the day", round)
		require.NotNil(t, record.WarmupStatus, "round %d: the status", round)
		require.Equal(t, statuses[round%2], *record.WarmupStatus, "round %d: the status", round)
		require.NotNil(t, record.WarmupGatesEnabled, "round %d: the gates", round)
		require.Equal(t, round%2 == 0, *record.WarmupGatesEnabled, "round %d: the gates", round)
		require.NotNil(t, record.WarmupHold, "round %d: the hold", round)
		require.Equal(t, round%2 == 1, *record.WarmupHold, "round %d: the hold", round)
		require.NotNil(t, record.LastReason, "round %d: the reason", round)
		require.Equal(t, fmt.Sprintf("round %d", round), *record.LastReason, "round %d: the reason", round)
		require.NotNil(t, record.BlocklistStatus, "round %d: the verdict", round)
		require.Equal(t, verdicts[round%2], *record.BlocklistStatus, "round %d: the verdict", round)
	}
}

// The state a sender domain's mail is held by, through the route that writes it: a
// person's hold and release, with the reason they gave and an audit row each; the
// blocklist verdict that holds the domain and releases only the hold it made; and the
// words only the controllers may write.
func TestSenderDomainRoutesState(t *testing.T) {
	testutil.SkipIfShort(t)
	f := newSenderDomainRouteFixture(t)
	workspaceID := f.client.GetWorkspaceID()

	auditRow := func(matches func(*domain.AuditLog) bool) *domain.AuditLog {
		page := listAuditLogs(t, f.client, map[string]string{"workspace_id": workspaceID})
		var found *domain.AuditLog
		for i := range page.Logs {
			// The last row that matches is the newest write, whatever order the page
			// lists its rows in.
			if page.Logs[i].Action == "senderDomains.update" && matches(page.Logs[i]) {
				found = page.Logs[i]
			}
		}
		return found
	}

	t.Run("a person holds a domain, with a reason, and the audit row names the hold", func(t *testing.T) {
		f.asUser()
		status, body := f.update(t, map[string]interface{}{
			"workspace_id": workspaceID,
			"domain":       "mail.example.com",
			"state":        "held_manual",
			"state_reason": "Bird refusing logins, 11 Dec",
		})
		require.Equal(t, http.StatusOK, status, fmt.Sprint(body))
		record := body["sender_domain"].(map[string]interface{})
		assert.Equal(t, "held_manual", record["state"])
		assert.Equal(t, "Bird refusing logins, 11 Dec", record["state_reason"])
		require.NotNil(t, record["state_since"])
		assert.Equal(t, f.user.ID, record["state_by"])

		// The hold's audit row, found by what it changed: the first write of a domain
		// brings the record into being, so there is no old state to name — the hold
		// itself is what the row answers.
		row := auditRow(func(r *domain.AuditLog) bool {
			change, ok := r.Changes["state"]
			return ok && change.New == "held_manual"
		})
		require.NotNil(t, row, "the hold wrote an audit row")
		assert.Nil(t, row.Changes["state"].Old, "the record came into being with the hold")
		assert.Equal(t, "held_manual", row.Changes["state"].New)

		// The page reads the hold back with everything about it.
		views := f.list(t)
		require.Equal(t, "held_manual", views[0].State)
		require.NotNil(t, views[0].StateReason)
		assert.Equal(t, "Bird refusing logins, 11 Dec", *views[0].StateReason)
		assert.Equal(t, f.user.ID, views[0].StateBy)
	})

	t.Run("a release says why, drops the manual hold, and is audited with its reason", func(t *testing.T) {
		f.asUser()
		// A release without a reason is refused: the hold's reason is dropped with it, so the
		// release's own is the only record of why the domain was let go.
		status, body := f.update(t, map[string]interface{}{
			"workspace_id": workspaceID,
			"domain":       "mail.example.com",
			"state":        "active",
		})
		require.Equal(t, http.StatusBadRequest, status, fmt.Sprint(body))
		assert.Contains(t, fmt.Sprint(body), "state_reason is required to release")
		require.Equal(t, "held_manual", f.list(t)[0].State, "a refused release changes nothing")

		status, body = f.update(t, map[string]interface{}{
			"workspace_id": workspaceID,
			"domain":       "mail.example.com",
			"state":        "active",
			"state_reason": "Bird accepted the logins again, checked 12 Dec",
		})
		require.Equal(t, http.StatusOK, status, fmt.Sprint(body))
		views := f.list(t)
		require.Equal(t, "active", views[0].State)
		assert.Nil(t, views[0].StateReason, "an active domain carries no hold reason")

		row := auditRow(func(r *domain.AuditLog) bool {
			change, ok := r.Changes["state"]
			return ok && change.New == "active"
		})
		require.NotNil(t, row, "the release wrote an audit row")
		assert.Equal(t, "held_manual", row.Changes["state"].Old)
		assert.Equal(t, "active", row.Changes["state"].New)
		assert.Equal(t, "Bird accepted the logins again, checked 12 Dec", row.Metadata["state_change_reason"],
			"the audit row carries the reason the release gave")
	})

	t.Run("a person's own manual hold is theirs to overwrite", func(t *testing.T) {
		f.asUser()
		for _, reason := range []string{"first reason", "second reason"} {
			status, body := f.update(t, map[string]interface{}{
				"workspace_id": workspaceID,
				"domain":       "other.example.com",
				"state":        "held_manual",
				"state_reason": reason,
			})
			require.Equal(t, http.StatusOK, status, fmt.Sprint(body))
		}
		views := f.list(t)
		for _, view := range views {
			if view.Domain == "other.example.com" {
				require.NotNil(t, view.StateReason)
				assert.Equal(t, "second reason", *view.StateReason)
			}
		}
	})

	t.Run("the controllers' holds are changed by API keys only: a person is refused with a plain reason", func(t *testing.T) {
		f.asAPIKey()
		for _, hold := range []struct{ state, holder string }{
			{"held_gate", "warm-up gate"},
			{"held_blocklist", "blocklist listing"},
		} {
			status, body := f.update(t, map[string]interface{}{
				"workspace_id": workspaceID,
				"domain":       "shop.example.org",
				"state":        hold.state,
				"state_reason": "the controller's own words",
			})
			require.Equal(t, http.StatusOK, status, fmt.Sprint(body))

			// The console may neither release it nor overwrite it with a hold of its own
			f.asUser()
			for _, attempt := range []map[string]interface{}{
				{"state": "active", "state_reason": "I think it is fine"},
				{"state": "held_manual", "state_reason": "mine now"},
			} {
				attempt["workspace_id"] = workspaceID
				attempt["domain"] = "shop.example.org"
				status, body = f.update(t, attempt)
				assert.Equal(t, http.StatusForbidden, status, hold.state+" "+fmt.Sprint(attempt["state"])+": "+fmt.Sprint(body))
				assert.Contains(t, fmt.Sprint(body), hold.holder, "the refusal says who holds it")
				assert.Contains(t, fmt.Sprint(body), "Only an API key")
			}
			views := f.list(t)
			for _, view := range views {
				if view.Domain == "shop.example.org" {
					require.Equal(t, hold.state, view.State, "nothing changed")
				}
			}

			// Other fields of the record are still the console's to write: only the state is guarded
			status, body = f.update(t, map[string]interface{}{
				"workspace_id": workspaceID,
				"domain":       "shop.example.org",
				"daily_cap":    300,
			})
			require.Equal(t, http.StatusOK, status, fmt.Sprint(body))

			// The key releases it, with a reason like anyone
			f.asAPIKey()
			status, body = f.update(t, map[string]interface{}{
				"workspace_id": workspaceID,
				"domain":       "shop.example.org",
				"state":        "active",
			})
			require.Equal(t, http.StatusBadRequest, status, "the controller says why too: "+fmt.Sprint(body))
			status, body = f.update(t, map[string]interface{}{
				"workspace_id": workspaceID,
				"domain":       "shop.example.org",
				"state":        "active",
				"state_reason": "the controller lets go",
			})
			require.Equal(t, http.StatusOK, status, fmt.Sprint(body))
			f.asAPIKey()
		}
	})

	t.Run("a hold without a reason is a 400: nobody could release it", func(t *testing.T) {
		f.asUser()
		status, body := f.update(t, map[string]interface{}{
			"workspace_id": workspaceID,
			"domain":       "mail.example.com",
			"state":        "held_manual",
		})
		assert.Equal(t, http.StatusBadRequest, status, fmt.Sprint(body))
		assert.Contains(t, fmt.Sprint(body), "state_reason is required")
	})

	t.Run("the console cannot write the gate or the blocklist hold: they are the controllers'", func(t *testing.T) {
		f.asUser()
		status, body := f.update(t, map[string]interface{}{
			"workspace_id": workspaceID,
			"domain":       "mail.example.com",
			"state":        "held_gate",
			"state_reason": "the gate's own words",
		})
		assert.Equal(t, http.StatusForbidden, status, fmt.Sprint(body))

		status, body = f.update(t, map[string]interface{}{
			"workspace_id": workspaceID,
			"domain":       "mail.example.com",
			"state":        "held_blocklist",
		})
		assert.Equal(t, http.StatusForbidden, status, fmt.Sprint(body))

		// The controller's key may: the gate is v55's, but its word is the route's to
		// write when it does.
		f.asAPIKey()
		status, body = f.update(t, map[string]interface{}{
			"workspace_id": workspaceID,
			"domain":       "mail.example.com",
			"state":        "held_gate",
			"state_reason": "the gate's own words",
		})
		require.Equal(t, http.StatusOK, status, fmt.Sprint(body))
		views := f.list(t)
		require.Equal(t, "held_gate", views[0].State)
	})

	t.Run("a listing of a big mail provider's domain is recorded and never holds it", func(t *testing.T) {
		f.asAPIKey()
		status, body := f.update(t, map[string]interface{}{
			"workspace_id":     workspaceID,
			"domain":           "gmail.com",
			"blocklist_status": "listed",
			"blocklist_since":  "2026-12-11T09:00:00Z",
		})
		require.Equal(t, http.StatusOK, status, fmt.Sprint(body))

		db, err := f.factory.GetWorkspaceDB(workspaceID)
		require.NoError(t, err)
		var state, verdict string
		require.NoError(t, db.QueryRow(
			`SELECT state, blocklist_status FROM sender_domains WHERE domain = 'gmail.com'`).Scan(&state, &verdict))
		require.Equal(t, "active", state)
		require.Equal(t, "listed", verdict)
		_, err = db.Exec(`DELETE FROM sender_domains WHERE domain = 'gmail.com'`)
		require.NoError(t, err)
	})

	t.Run("a listing holds the domain through the same route; a delisting releases the hold the listing made, never a hold it did not", func(t *testing.T) {
		// A gate's hold, written by the controller's key, that neither a listing nor a
		// delisting may touch: the listing never made it.
		f.asAPIKey()
		status, body := f.update(t, map[string]interface{}{
			"workspace_id": workspaceID,
			"domain":       "mail.example.com",
			"state":        "held_gate",
			"state_reason": "the gate's own words",
		})
		require.Equal(t, http.StatusOK, status, fmt.Sprint(body))

		// A delisting, with no listing before it: the gate's hold is not the listing's,
		// and it survives.
		status, body = f.update(t, map[string]interface{}{
			"workspace_id":         workspaceID,
			"domain":               "mail.example.com",
			"blocklist_status":     "clear",
			"blocklist_checked_at": "2026-12-11T10:00:00Z",
		})
		require.Equal(t, http.StatusOK, status, fmt.Sprint(body))
		views := f.list(t)
		require.Equal(t, "held_gate", views[0].State, "the delisting does not override a hold it did not make")

		// A listing does not overwrite the gate's hold either: the domain is held
		// either way while the listing stands, and the hold stays whose it was.
		status, body = f.update(t, map[string]interface{}{
			"workspace_id":     workspaceID,
			"domain":           "mail.example.com",
			"blocklist_status": "listed",
			"blocklist_since":  "2026-12-11T09:00:00Z",
		})
		require.Equal(t, http.StatusOK, status, fmt.Sprint(body))
		views = f.list(t)
		require.Equal(t, "held_gate", views[0].State, "a listing never lifts another holder's hand")
		require.NotNil(t, views[0].StateReason)
		assert.Equal(t, "the gate's own words", *views[0].StateReason)

		// The gate letting go while the verdict still says listed: the domain goes to
		// held_blocklist, not active — a listed domain does not send.
		status, body = f.update(t, map[string]interface{}{
			"workspace_id": workspaceID,
			"domain":       "mail.example.com",
			"state":        "active",
			"state_reason": "the gate lets go",
		})
		require.Equal(t, http.StatusOK, status, fmt.Sprint(body))
		views = f.list(t)
		require.Equal(t, "held_blocklist", views[0].State, "the release lands in the listing's hold")
		require.NotNil(t, views[0].StateReason)
		assert.Equal(t, "listed on a domain blocklist", *views[0].StateReason)

		// A repeated listed write moves nothing: the since, by and reason of the hold
		// the first listing made stay as they are.
		since := views[0].StateSince
		by := views[0].StateBy
		require.NotNil(t, since)
		status, body = f.update(t, map[string]interface{}{
			"workspace_id":     workspaceID,
			"domain":           "mail.example.com",
			"blocklist_status": "listed",
			"blocklist_since":  "2026-12-11T09:30:00Z",
		})
		require.Equal(t, http.StatusOK, status, fmt.Sprint(body))
		views = f.list(t)
		require.Equal(t, "held_blocklist", views[0].State)
		assert.Equal(t, since, views[0].StateSince, "a repeated listing does not move state_since")
		assert.Equal(t, by, views[0].StateBy)

		// The delisting releases the hold the listing made, to active.
		status, body = f.update(t, map[string]interface{}{
			"workspace_id":         workspaceID,
			"domain":               "mail.example.com",
			"blocklist_status":     "clear",
			"blocklist_checked_at": "2026-12-11T10:30:00Z",
		})
		require.Equal(t, http.StatusOK, status, fmt.Sprint(body))
		views = f.list(t)
		require.Equal(t, "active", views[0].State, "the hold the listing made is gone with it")

		// A manual hold survives a listing and a delisting the same way: written after
		// the last listing, a clear verdict leaves it exactly where it was, and its
		// release while a later verdict says listed lands in held_blocklist.
		f.asUser()
		status, body = f.update(t, map[string]interface{}{
			"workspace_id": workspaceID,
			"domain":       "mail.example.com",
			"state":        "held_manual",
			"state_reason": "manual hold: the domain's owner asked",
		})
		require.Equal(t, http.StatusOK, status, fmt.Sprint(body))
		f.asAPIKey()
		status, body = f.update(t, map[string]interface{}{
			"workspace_id":         workspaceID,
			"domain":               "mail.example.com",
			"blocklist_status":     "clear",
			"blocklist_checked_at": "2026-12-11T11:00:00Z",
		})
		require.Equal(t, http.StatusOK, status, fmt.Sprint(body))
		views = f.list(t)
		require.Equal(t, "held_manual", views[0].State, "the manual hold is exactly where it was")
		require.NotNil(t, views[0].StateReason)
		assert.Equal(t, "manual hold: the domain's owner asked", *views[0].StateReason)

		// A manual hold written while the verdict says listed, then released: the
		// domain goes back to held_blocklist, not active.
		status, body = f.update(t, map[string]interface{}{
			"workspace_id":     workspaceID,
			"domain":           "mail.example.com",
			"blocklist_status": "listed",
			"blocklist_since":  "2026-12-11T11:30:00Z",
		})
		require.Equal(t, http.StatusOK, status, fmt.Sprint(body))
		views = f.list(t)
		require.Equal(t, "held_manual", views[0].State, "the manual hold rides the listing out")
		f.asUser()
		status, body = f.update(t, map[string]interface{}{
			"workspace_id": workspaceID,
			"domain":       "mail.example.com",
			"state":        "active",
			"state_reason": "owner agreed",
		})
		require.Equal(t, http.StatusOK, status, fmt.Sprint(body))
		views = f.list(t)
		require.Equal(t, "held_blocklist", views[0].State, "the verdict still says listed, so the domain does not send")
	})

	t.Run("an unknown state is a 400", func(t *testing.T) {
		f.asUser()
		status, body := f.update(t, map[string]interface{}{
			"workspace_id": workspaceID,
			"domain":       "mail.example.com",
			"state":        "paused",
		})
		assert.Equal(t, http.StatusBadRequest, status, fmt.Sprint(body))
	})
}
