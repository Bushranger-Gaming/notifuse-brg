package integration

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The console block of the workspace settings (which optional menu sections the console lists, and
// where its Help menu leads) goes through the real HTTP + Postgres stack: an owner saves it with
// workspaces.update, it reads back, an update that leaves the key out keeps it, a null resets it,
// and a help link that is not an http(s) address is refused. No migration: the block lives in the
// workspace's existing settings JSON.
func TestWorkspaceConsoleSettings(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()

	client := suite.APIClient
	token := testutil.NewTokenCache(client).GetOrCreate(t, "test@example.com")
	workspaceID := createTestWorkspaceWithToken(t, client, token, "Console Settings WS")
	client.SetToken(token)

	readConsole := func(t *testing.T) *domain.ConsoleSettings {
		t.Helper()
		resp, err := client.Get("/api/workspaces.get", map[string]string{"id": workspaceID})
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var body struct {
			Workspace domain.Workspace `json:"workspace"`
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
		return body.Workspace.Settings.Console
	}

	baseSettings := func() map[string]interface{} {
		return map[string]interface{}{
			"timezone":         "UTC",
			"default_language": "en",
			"languages":        []string{"en"},
		}
	}
	update := func(t *testing.T, settings map[string]interface{}) *http.Response {
		t.Helper()
		resp, err := client.Post("/api/workspaces.update", map[string]interface{}{
			"id":       workspaceID,
			"name":     "Console Settings WS",
			"settings": settings,
		})
		require.NoError(t, err)
		return resp
	}

	t.Run("a workspace that never saved the block carries none: every optional section is hidden by default", func(t *testing.T) {
		assert.Nil(t, readConsole(t))
	})

	t.Run("an owner saves the block and it reads back", func(t *testing.T) {
		settings := baseSettings()
		settings["console"] = map[string]interface{}{
			"show_blog": true, "show_web_analytics": false, "show_smtp_bridge": false,
			"help_url": "https://wiki.example.invalid/crm-help",
		}
		resp := update(t, settings)
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		got := readConsole(t)
		require.NotNil(t, got)
		assert.True(t, got.ShowBlog)
		assert.False(t, got.ShowWebAnalytics)
		assert.False(t, got.ShowSMTPBridge)
		assert.Equal(t, "https://wiki.example.invalid/crm-help", got.HelpURL)
	})

	t.Run("an update that leaves the key out keeps the stored block", func(t *testing.T) {
		resp := update(t, baseSettings())
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		got := readConsole(t)
		require.NotNil(t, got, "an older client that resends no console key must not wipe it")
		assert.True(t, got.ShowBlog)
		assert.Equal(t, "https://wiki.example.invalid/crm-help", got.HelpURL)
	})

	t.Run("a help link that is not an http or https address is refused, and nothing is stored", func(t *testing.T) {
		settings := baseSettings()
		settings["console"] = map[string]interface{}{
			"show_blog": false, "show_web_analytics": true, "show_smtp_bridge": false,
			"help_url": "javascript:alert(1)",
		}
		resp := update(t, settings)
		defer func() { _ = resp.Body.Close() }()
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

		got := readConsole(t)
		require.NotNil(t, got)
		assert.False(t, got.ShowWebAnalytics, "the refused update must not have stored its flags")
		assert.Equal(t, "https://wiki.example.invalid/crm-help", got.HelpURL)
	})

	t.Run("an emptied help link clears, and null puts the block back to the defaults", func(t *testing.T) {
		settings := baseSettings()
		settings["console"] = map[string]interface{}{
			"show_blog": true, "show_web_analytics": true, "show_smtp_bridge": true, "help_url": "",
		}
		resp := update(t, settings)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		got := readConsole(t)
		require.NotNil(t, got)
		assert.Empty(t, got.HelpURL)
		assert.True(t, got.ShowSMTPBridge)

		settings = baseSettings()
		settings["console"] = nil
		resp = update(t, settings)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Nil(t, readConsole(t))
	})
}
