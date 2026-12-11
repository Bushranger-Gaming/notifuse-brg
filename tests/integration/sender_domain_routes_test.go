//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/tests/testutil"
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

	_, err = f.factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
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
		assert.Equal(t, domain.SenderDomainSeedDailyCap, views[0].DailyCap)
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
}
