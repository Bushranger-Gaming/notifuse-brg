//go:build integration

package integration

import (
	"context"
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
