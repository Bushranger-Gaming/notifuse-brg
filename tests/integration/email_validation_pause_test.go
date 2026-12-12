//go:build integration

package integration

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The screen is Microsoft and Yahoo, Check / Pause / Off, owners only: a member and an API key
// changing the method or the pause are refused (403) and nothing is changed.
func TestEmailValidationPause_OnlyOwnersMayChangeTheMethodOrThePause(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	status, created := e.call("/api/workspaces.createIntegration", map[string]interface{}{
		"name": "Email validation",
		"type": "email_validation",
		"email_validation_settings": emailValidationSettingsBody("https://validator-api.example.test", map[string]interface{}{
			"groups": map[string]interface{}{"microsoft": map[string]interface{}{"method": "browser"}},
		}),
	})
	require.Equal(t, http.StatusCreated, status, "%v", created)
	integrationID, _ := created["integration_id"].(string)

	read := func() *domain.EmailValidationSettings {
		ws, err := e.suite.ServerManager.GetApp().GetWorkspaceRepository().GetByID(context.Background(), e.ws.ID)
		require.NoError(t, err)
		return ws.GetIntegrationByID(integrationID).EmailValidationSettings
	}

	member, err := e.suite.DataFactory.CreateUser()
	require.NoError(t, err)
	require.NoError(t, e.suite.DataFactory.AddUserToWorkspace(member.ID, e.ws.ID, "member"))
	memberClient := testutil.NewAPIClient(e.suite.ServerManager.GetURL())
	require.NoError(t, memberClient.Login(member.Email, "password"))

	apiUser, err := e.suite.DataFactory.CreateAPIKey(e.ws.ID)
	require.NoError(t, err)
	authService := e.suite.ServerManager.GetApp().GetAuthService().(*service.AuthService)
	keyClient := testutil.NewAPIClient(e.suite.ServerManager.GetURL())
	keyClient.SetToken(authService.GenerateAPIAuthToken(apiUser))

	settingsBody := func(groups map[string]interface{}) map[string]interface{} {
		return map[string]interface{}{
			"workspace_id":   e.ws.ID,
			"integration_id": integrationID,
			"name":           "Email validation",
			"email_validation_settings": emailValidationSettingsBody("https://validator-api.example.test", map[string]interface{}{
				"groups": groups,
			}),
		}
	}
	tries := []struct {
		name   string
		client *testutil.APIClient
		groups map[string]interface{}
	}{
		{"a member pausing", memberClient, map[string]interface{}{"microsoft": map[string]interface{}{"paused": true}}},
		{"a member switching off", memberClient, map[string]interface{}{"microsoft": map[string]interface{}{"method": "off"}}},
		{"an API key pausing", keyClient, map[string]interface{}{"microsoft": map[string]interface{}{"paused": true}}},
		{"an API key switching off", keyClient, map[string]interface{}{"microsoft": map[string]interface{}{"method": "off"}}},
	}
	for _, attempt := range tries {
		resp, err := attempt.client.Post("/api/workspaces.updateIntegration", settingsBody(attempt.groups))
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusForbidden, resp.StatusCode, attempt.name)

		stored := read()
		assert.Equal(t, domain.EmailValidationMethodBrowser, stored.MethodOf(domain.EmailValidationGroupMicrosoft), "%s: the method is unchanged", attempt.name)
		assert.Nil(t, stored.Groups[domain.EmailValidationGroupMicrosoft].Paused, "%s: the pause is unchanged", attempt.name)
	}

	// The owner's save goes through.
	status, body := e.call("/api/workspaces.updateIntegration", settingsBody(map[string]interface{}{
		"microsoft": map[string]interface{}{"method": "browser", "paused": true},
	}))
	require.Equal(t, http.StatusOK, status, "%v", body)
	stored := read()
	require.NotNil(t, stored.Groups[domain.EmailValidationGroupMicrosoft].Paused)
	assert.True(t, *stored.Groups[domain.EmailValidationGroupMicrosoft].Paused)
}

// Yahoo through the real route: a save that names a check for it is refused with the reason; one stored by
// an earlier version neither makes a later save fail that does not name it, nor survives it.
func TestEmailValidationPause_YahooCanNotBeSwitchedOnThroughTheRoute(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	settings := func(extra map[string]interface{}) map[string]interface{} {
		return emailValidationSettingsBody("https://validator-api.example.test", extra)
	}
	status, created := e.call("/api/workspaces.createIntegration", map[string]interface{}{"name": "Email validation", "type": "email_validation", "email_validation_settings": settings(nil)})
	require.Equal(t, http.StatusCreated, status, "%v", created)
	integrationID, _ := created["integration_id"].(string)
	save := func(extra map[string]interface{}) (int, map[string]interface{}) {
		return e.call("/api/workspaces.updateIntegration", map[string]interface{}{"workspace_id": e.ws.ID, "integration_id": integrationID,
			"name": "Email validation", "email_validation_settings": settings(extra)})
	}
	repo := e.suite.ServerManager.GetApp().GetWorkspaceRepository()
	stored := func() *domain.EmailValidationGroupSettings {
		t.Helper()
		ws, err := repo.GetByID(context.Background(), e.ws.ID)
		require.NoError(t, err)
		return ws.GetIntegrationByID(integrationID).EmailValidationSettings.Groups[domain.EmailValidationGroupYahoo]
	}
	yahoo := func(method string) map[string]interface{} {
		return map[string]interface{}{"groups": map[string]interface{}{"yahoo": map[string]interface{}{"method": method}}}
	}

	for _, method := range []string{"smtp", "browser"} {
		status, body := save(yahoo(method))
		assert.Equal(t, http.StatusBadRequest, status, method)
		assert.Contains(t, fmt.Sprint(body["error"]), domain.EmailValidationYahooNotCheckableMessage)
		assert.Nil(t, stored(), "%s: nothing is stored", method)
	}

	ws, err := repo.GetByID(context.Background(), e.ws.ID)
	require.NoError(t, err)
	ws.GetIntegrationByID(integrationID).EmailValidationSettings.Groups = map[string]*domain.EmailValidationGroupSettings{
		domain.EmailValidationGroupYahoo: {Method: domain.EmailValidationMethodSMTP, PacePerMinute: 2}}
	require.NoError(t, repo.Update(context.Background(), ws))
	require.Equal(t, domain.EmailValidationMethodSMTP, stored().Method, "as an earlier version left it")

	status, body := save(map[string]interface{}{"daily_cap": 700})
	require.Equal(t, http.StatusOK, status, "%v", body)
	assert.Equal(t, domain.EmailValidationMethodOff, stored().Method)
}
