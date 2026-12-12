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

// The Yahoo rulings through the route: what a save that names a method Yahoo may not have any
// more is answered with, and what a stored smtp of v55 becomes.

// A save that names smtp or browser for the yahoo group is refused with the reason; off (the
// default) and paused are the only choices left, and every group may be paused.
func TestEmailValidationPause_YahooCannotBeNamedThroughTheRoute(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	for _, method := range []string{"smtp", "browser"} {
		status, body := e.call("/api/workspaces.createIntegration", map[string]interface{}{
			"name": "Email validation",
			"type": "email_validation",
			"email_validation_settings": emailValidationSettingsBody("https://validator-api.example.test", map[string]interface{}{
				"groups": map[string]interface{}{"yahoo": map[string]interface{}{"method": method}},
			}),
		})
		assert.Equal(t, http.StatusBadRequest, status, "%s: %v", method, body)
		if status == http.StatusBadRequest {
			assert.Contains(t, body["error"], domain.EmailValidationYahooNotCheckableMessage, method)
		}
	}

	// Microsoft paused is a save like any other.
	status, body := e.call("/api/workspaces.createIntegration", map[string]interface{}{
		"name": "Email validation",
		"type": "email_validation",
		"email_validation_settings": emailValidationSettingsBody("https://validator-api.example.test", map[string]interface{}{
			"groups": map[string]interface{}{"microsoft": map[string]interface{}{"method": "browser", "paused": true}},
		}),
	})
	require.Equal(t, http.StatusCreated, status, "%v", body)
	integrationID, _ := body["integration_id"].(string)
	require.NotEmpty(t, integrationID)

	ws, err := e.suite.ServerManager.GetApp().GetWorkspaceRepository().GetByID(context.Background(), e.ws.ID)
	require.NoError(t, err)
	settings := ws.GetIntegrationByID(integrationID).EmailValidationSettings
	require.NotNil(t, settings.Groups[domain.EmailValidationGroupMicrosoft].Paused)
	assert.True(t, *settings.Groups[domain.EmailValidationGroupMicrosoft].Paused, "what the save named is stored")

	// An update that names smtp for Yahoo is refused the same way, and changes nothing.
	status, body = e.call("/api/workspaces.updateIntegration", map[string]interface{}{
		"integration_id": integrationID,
		"name":           "Email validation",
		"email_validation_settings": emailValidationSettingsBody("https://validator-api.example.test", map[string]interface{}{
			"groups": map[string]interface{}{"yahoo": map[string]interface{}{"method": "smtp"}},
		}),
	})
	assert.Equal(t, http.StatusBadRequest, status, "%v", body)
	assert.Contains(t, body["error"], domain.EmailValidationYahooNotCheckableMessage)
}

// A stored smtp or browser of Yahoo (v55 accepted them) is written back as off by the save that
// keeps it, and reads as off everywhere meanwhile.
func TestEmailValidationPause_AStoredYahooMethodIsWrittenBackAsOff(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	status, created := e.call("/api/workspaces.createIntegration", map[string]interface{}{
		"name": "Email validation",
		"type": "email_validation",
		"email_validation_settings": emailValidationSettingsBody("https://validator-api.example.test", map[string]interface{}{
			"groups": map[string]interface{}{"yahoo": map[string]interface{}{"method": "off", "paused": true}},
		}),
	})
	require.Equal(t, http.StatusCreated, status, "%v", created)
	integrationID, _ := created["integration_id"].(string)

	// What v55 left in the database: a stored smtp for Yahoo.
	sysDB := e.suite.ServerManager.GetApp().GetDB()
	_, err := sysDB.Exec(`UPDATE workspaces SET integrations = (SELECT jsonb_agg(
			CASE WHEN item->>'id' = $1 THEN jsonb_set(item, '{email_validation_settings,groups,yahoo,method}', '"smtp"') ELSE item END)
		FROM jsonb_array_elements(integrations) item) WHERE id = $2`, integrationID, e.ws.ID)
	require.NoError(t, err)

	read := func() *domain.EmailValidationSettings {
		ws, err := e.suite.ServerManager.GetApp().GetWorkspaceRepository().GetByID(context.Background(), e.ws.ID)
		require.NoError(t, err)
		return ws.GetIntegrationByID(integrationID).EmailValidationSettings
	}
	stored := read()
	require.Equal(t, domain.EmailValidationMethodSMTP, stored.Groups[domain.EmailValidationGroupYahoo].Method, "the seed: smtp as v55 stored it")
	assert.Equal(t, domain.EmailValidationMethodOff, stored.MethodOf(domain.EmailValidationGroupYahoo), "it reads as off everywhere")

	// A save that does not name the method keeps the group's settings and writes the old value
	// back as off: it must not fail on the kept value.
	status, body := e.call("/api/workspaces.updateIntegration", map[string]interface{}{
		"integration_id": integrationID,
		"name":           "Email validation",
		"email_validation_settings": emailValidationSettingsBody("https://validator-api.example.test", map[string]interface{}{
			"pace_per_minute": 3,
			"groups":          map[string]interface{}{"yahoo": map[string]interface{}{"paused": false}},
		}),
	})
	require.Equal(t, http.StatusOK, status, "%v", body)
	after := read()
	assert.Equal(t, domain.EmailValidationMethodOff, after.Groups[domain.EmailValidationGroupYahoo].Method, "written back as off")
	assert.Equal(t, domain.EmailValidationMethodOff, after.MethodOf(domain.EmailValidationGroupYahoo))
	require.NotNil(t, after.Groups[domain.EmailValidationGroupYahoo].Paused)
	assert.False(t, *after.Groups[domain.EmailValidationGroupYahoo].Paused, "the pause the save named is kept as sent")
	assert.Equal(t, 3, after.PacePerMinute, "the rest of the save stands")
}
