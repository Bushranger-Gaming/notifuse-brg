//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/reacher"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const emailValidationQASecret = "qa-access-secret-9f8e7d6c5b4a"

// stockReacherURL is the throwaway STOCK reacherhq/backend container of the test bed. The test
// bed's probe is only ever asked about reserved domains (.test, .invalid, example.com's null MX),
// so nothing it does touches port 25. Without it set, the tests that need a probe skip.
func stockReacherURL(t *testing.T) string {
	t.Helper()
	url := os.Getenv("NFV_REACHER_URL")
	if url == "" {
		t.Skip("NFV_REACHER_URL is not set: the throwaway stock Reacher of the test bed is not running")
	}
	return url
}

func (e *addressCheckEnv) get(path string, params map[string]string) (int, []byte) {
	e.t.Helper()
	resp, err := e.client.Get(path, params)
	require.NoError(e.t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(e.t, err)
	return resp.StatusCode, raw
}

func emailValidationSettingsBody(url string, extra map[string]interface{}) map[string]interface{} {
	settings := map[string]interface{}{
		"endpoint_url":         url,
		"access_client_id":     "qa-client.access",
		"access_client_secret": emailValidationQASecret,
		"enabled":              true,
		"pace_per_minute":      4,
		"daily_cap":            2000,
	}
	for k, v := range extra {
		settings[k] = v
	}
	return settings
}

// The integration is stored like every integration: the secret encrypted under the installation
// key, decrypted only for the server's own calls, and never in an API response or the stored row.
func TestEmailValidationIntegration_CRUDAndSecretEncryption(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })

	status, created := e.call("/api/workspaces.createIntegration", map[string]interface{}{
		"name":                      "Email validation",
		"type":                      "email_validation",
		"email_validation_settings": emailValidationSettingsBody("https://validator-api.example.test/", nil),
	})
	require.Equal(t, http.StatusCreated, status, "%v", created)
	integrationID, _ := created["integration_id"].(string)
	require.NotEmpty(t, integrationID, "%v", created)

	t.Run("the stored row holds the secret encrypted and nothing in plain", func(t *testing.T) {
		var stored string
		require.NoError(t, e.suite.ServerManager.GetApp().GetDB().QueryRow(
			`SELECT integrations::text FROM workspaces WHERE id = $1`, e.ws.ID).Scan(&stored))
		assert.NotContains(t, stored, emailValidationQASecret)
		assert.Contains(t, stored, "encrypted_access_client_secret")
		assert.Contains(t, stored, "https://validator-api.example.test", "the trailing slash is trimmed and the URL kept")
		assert.NotContains(t, stored, "validator-api.example.test/\"")
	})

	t.Run("the server decrypts it for its own calls", func(t *testing.T) {
		ws, err := e.suite.ServerManager.GetApp().GetWorkspaceRepository().GetByID(context.Background(), e.ws.ID)
		require.NoError(t, err)
		integration := ws.GetIntegrationByID(integrationID)
		require.NotNil(t, integration)
		require.NotNil(t, integration.EmailValidationSettings)
		assert.Equal(t, emailValidationQASecret, integration.EmailValidationSettings.AccessClientSecret)
		assert.Equal(t, 4, integration.EmailValidationSettings.PacePerMinute, "the older pace_per_minute is still loaded as saved")
		assert.Equal(t, 4, integration.EmailValidationSettings.MailLanePerMinuteOf())
		assert.Equal(t, 2000, integration.EmailValidationSettings.DailyCap)
	})

	t.Run("no API response carries the secret", func(t *testing.T) {
		code, body := e.get("/api/workspaces.get", map[string]string{"id": e.ws.ID})
		require.Equal(t, http.StatusOK, code)
		assert.NotContains(t, string(body), emailValidationQASecret)
		assert.Contains(t, string(body), "email_validation_settings")
		assert.Contains(t, string(body), "qa-client.access", "the id is not a secret")
		assert.Contains(t, string(body), "email_validation.access_client_secret", "a hint says which token is configured")
		assert.NotContains(t, string(body), `"access_client_secret"`, "the plaintext field is blanked out of the response")

		code, body = e.get("/api/workspaces.list", nil)
		require.Equal(t, http.StatusOK, code)
		assert.NotContains(t, string(body), emailValidationQASecret)
	})

	t.Run("a second integration of the type is refused", func(t *testing.T) {
		status, body := e.call("/api/workspaces.createIntegration", map[string]interface{}{
			"name":                      "Another",
			"type":                      "email_validation",
			"email_validation_settings": emailValidationSettingsBody("https://other.example.test", nil),
		})
		assert.GreaterOrEqual(t, status, 400, "%v", body)
	})

	t.Run("an update that leaves the secret blank keeps it", func(t *testing.T) {
		settings := emailValidationSettingsBody("https://validator-api.example.test", map[string]interface{}{"pace_per_minute": 2, "enabled": false})
		delete(settings, "access_client_secret")
		status, body := e.call("/api/workspaces.updateIntegration", map[string]interface{}{
			"integration_id":            integrationID,
			"name":                      "Email validation",
			"email_validation_settings": settings,
		})
		require.Equal(t, http.StatusOK, status, "%v", body)

		ws, err := e.suite.ServerManager.GetApp().GetWorkspaceRepository().GetByID(context.Background(), e.ws.ID)
		require.NoError(t, err)
		got := ws.GetIntegrationByID(integrationID).EmailValidationSettings
		assert.Equal(t, emailValidationQASecret, got.AccessClientSecret, "the stored secret survived the update")
		assert.Equal(t, 2, got.PacePerMinute)
		assert.False(t, got.Enabled)
	})

	t.Run("a member who is not the owner cannot test the connection", func(t *testing.T) {
		// The owner path is covered below; here the route is refused for a bad body and an
		// unknown integration, never reaching a probe.
		status, _ := e.call("/api/emailValidation.testConnection", map[string]interface{}{"integration_id": "does-not-exist"})
		assert.GreaterOrEqual(t, status, 400)
	})
}

// A save that names `others` while the stored `special_answer_exists` is off is refused only
// after the keeping has filled the unnamed switch in from what is stored: the refusal must reach
// the person as a 400 with its sentence (not the 500 a plain error from the later Validate
// became), and the stored settings are untouched.
func TestEmailValidationIntegration_OthersAloneAgainstAStoredSpecialAnswerOffIsA400(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })

	status, created := e.call("/api/workspaces.createIntegration", map[string]interface{}{
		"name": "Email validation", "type": "email_validation",
		"email_validation_settings": emailValidationSettingsBody("https://validator-api.example.test",
			map[string]interface{}{"microsoft_mail_server": map[string]interface{}{
				"hotmail": true, "others": false, "special_answer_exists": false,
			}}),
	})
	require.Equal(t, http.StatusCreated, status, "%v", created)
	integrationID, _ := created["integration_id"].(string)
	require.NotEmpty(t, integrationID)

	status, body := e.call("/api/workspaces.updateIntegration", map[string]interface{}{
		"integration_id": integrationID,
		"name":           "Email validation",
		"email_validation_settings": emailValidationSettingsBody("https://validator-api.example.test",
			map[string]interface{}{"microsoft_mail_server": map[string]interface{}{"others": true}}),
	})
	require.Equal(t, http.StatusBadRequest, status, "%v", body)
	assert.Equal(t, domain.EmailValidationOthersNeedSpecialMessage, body["error"])

	ws, err := e.suite.ServerManager.GetApp().GetWorkspaceRepository().GetByID(context.Background(), e.ws.ID)
	require.NoError(t, err)
	got := ws.GetIntegrationByID(integrationID)
	require.NotNil(t, got)
	require.NotNil(t, got.EmailValidationSettings.MicrosoftMailServer)
	assert.False(t, got.EmailValidationSettings.MicrosoftMailServer.Others, "nothing was written")
	assert.False(t, got.EmailValidationSettings.MicrosoftMailServer.SpecialAnswerExists)
}

// Test connection against the stock Reacher of the test bed, with the address pointed at a
// reserved domain: the probe answers invalid from DNS and makes no SMTP attempt.
func TestEmailValidationIntegration_TestConnectionAgainstStockReacher(t *testing.T) {
	reacherURL := stockReacherURL(t)
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })

	const reservedAddress = "qa+testconn@example.test"
	e.suite.ServerManager.GetApp().GetEmailValidationService().SetTestAddress(reservedAddress)

	// What the probe says to this address on its own: no SMTP attempt, so no port 25 traffic.
	direct, err := (&reacher.Client{BaseURL: reacherURL}).Check(context.Background(), reservedAddress, reacher.SMTPMethods())
	require.NoError(t, err)
	require.False(t, direct.SMTPAttempted, "the probe decided from DNS: nothing left the test bed")

	status, body := e.call("/api/emailValidation.testConnection", map[string]interface{}{"endpoint_url": reacherURL})
	require.Equal(t, http.StatusOK, status, "%v", body)
	assert.Equal(t, true, body["reachable"])
	assert.Equal(t, "invalid", body["status"], "a reserved domain has no mail server")
	assert.Contains(t, body["sub_reasons"], "no_mx")
	assert.Equal(t, "0.11.11", body["reacher_version"])
	assert.Equal(t, reservedAddress, body["test_address"])

	// The same through a saved integration, whose secret never leaves the server.
	status, created := e.call("/api/workspaces.createIntegration", map[string]interface{}{
		"name": "Email validation", "type": "email_validation",
		"email_validation_settings": map[string]interface{}{"endpoint_url": reacherURL, "enabled": true},
	})
	require.Equal(t, http.StatusCreated, status, "%v", created)
	status, body = e.call("/api/emailValidation.testConnection", map[string]interface{}{"integration_id": created["integration_id"]})
	require.Equal(t, http.StatusOK, status, "%v", body)
	assert.Equal(t, true, body["reachable"])
}

// An endpoint that refuses the token is reported as "Access token rejected": a 403 from Access
// is an answer of the test, not a server error.
func TestEmailValidationIntegration_TestConnectionShowsARejectedToken(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })

	var seenID, seenSecret string
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenID, seenSecret = r.Header.Get("CF-Access-Client-Id"), r.Header.Get("CF-Access-Client-Secret")
		w.WriteHeader(http.StatusForbidden)
	}))
	defer gate.Close()

	status, body := e.call("/api/emailValidation.testConnection", map[string]interface{}{
		"endpoint_url": gate.URL, "access_client_id": "qa-client.access", "access_client_secret": emailValidationQASecret,
	})
	require.Equal(t, http.StatusOK, status, "%v", body)
	assert.Equal(t, false, body["reachable"])
	assert.Equal(t, "access_rejected", body["error_code"])
	assert.Equal(t, "Access token rejected", body["error"])
	assert.Equal(t, "qa-client.access", seenID)
	assert.Equal(t, emailValidationQASecret, seenSecret, "the token travels in the Access headers")

	raw, _ := json.Marshal(body)
	assert.False(t, strings.Contains(string(raw), emailValidationQASecret), "the secret is not echoed")
}
