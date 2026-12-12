//go:build integration

package integration

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The night pause API over the whole stack: one level's own setting written and read back,
// the 404 of a level the workspace has not got, and the list of what is there.
func TestNightPauseAPI(t *testing.T) {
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
	integration, err := factory.SetupWorkspaceWithSMTPProvider(workspace.ID)
	require.NoError(t, err)
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)

	// The domain one of the integration's senders is on (noreply@notifuse.test).
	require.NotEmpty(t, integration.EmailProvider.Senders)

	set := func(body map[string]interface{}) (int, map[string]interface{}) {
		resp, err := client.Post("/api/nightPause.set", body)
		require.NoError(t, err)
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		var answer map[string]interface{}
		require.NoError(t, json.Unmarshal(raw, &answer), string(raw))
		return resp.StatusCode, answer
	}

	t.Run("a sender domain's own hours are written and answered", func(t *testing.T) {
		code, answer := set(map[string]interface{}{
			"workspace_id": workspace.ID,
			"kind":         "sender",
			"id":           "Notifuse.TEST",
			"mode":         "hours",
			"from":         "01:00",
			"to":           "08:00",
		})
		require.Equal(t, http.StatusOK, code, "%v", answer)
		own := answer["night_pause"].(map[string]interface{})
		assert.Equal(t, "hours", own["mode"])
		assert.Equal(t, "01:00", own["from"])
		assert.Equal(t, "08:00", own["to"])
		for _, key := range []string{"kind", "ref", "updated_at", "updated_by"} {
			assert.NotContains(t, own, key, "night_pause answers the setting, not the table row")
		}
		inForce := answer["night_pause_in_force"].(map[string]interface{})
		assert.Equal(t, "sender", inForce["source"])
		assert.Equal(t, "hours", inForce["mode"])

		// follow deletes it: the setting answers as follow and the workspace's answer comes back.
		code, answer = set(map[string]interface{}{
			"workspace_id": workspace.ID,
			"kind":         "sender",
			"id":           "notifuse.test",
			"mode":         "follow",
		})
		require.Equal(t, http.StatusOK, code, "%v", answer)
		own = answer["night_pause"].(map[string]interface{})
		assert.Equal(t, "follow", own["mode"])
		assert.NotContains(t, own, "from", "follow carries no hours")
		inForce = answer["night_pause_in_force"].(map[string]interface{})
		assert.Equal(t, "workspace", inForce["source"])
	})

	t.Run("an unknown sender domain is a 404", func(t *testing.T) {
		code, _ := set(map[string]interface{}{
			"workspace_id": workspace.ID,
			"kind":         "sender",
			"id":           "gone.example.com",
			"mode":         "never",
		})
		assert.Equal(t, http.StatusNotFound, code)
	})

	t.Run("a deleted flow and a deleted broadcast are 404s, and one row does not fail the list", func(t *testing.T) {
		// A flow, through the API the way an owner makes one.
		resp, err := client.Post("/api/automations.create", map[string]interface{}{
			"workspace_id": workspace.ID,
			"automation": map[string]interface{}{
				"id":           "night-deleted-flow",
				"workspace_id": workspace.ID,
				"name":         "Deleted flow",
				"status":       "draft",
				"trigger":      map[string]interface{}{"event_kind": "contact.created", "frequency": "once"},
				"nodes":        []interface{}{},
			},
		})
		require.NoError(t, err)
		require.Equal(t, http.StatusCreated, resp.StatusCode)
		defer resp.Body.Close()

		show, err := factory.CreateBroadcast(workspace.ID)
		require.NoError(t, err)

		// Both get a setting of their own while they still exist.
		code, _ := set(map[string]interface{}{
			"workspace_id": workspace.ID, "kind": "automation", "id": "night-deleted-flow", "mode": "never",
		})
		require.Equal(t, http.StatusOK, code)
		code, _ = set(map[string]interface{}{
			"workspace_id": workspace.ID, "kind": "broadcast", "id": show.ID, "mode": "never",
		})
		require.Equal(t, http.StatusOK, code)

		// Both are then really deleted.
		delResp, err := client.DeleteAutomation(map[string]interface{}{
			"workspace_id": workspace.ID, "automation_id": "night-deleted-flow",
		})
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, delResp.StatusCode)
		delResp, err = client.DeleteBroadcast(map[string]interface{}{
			"workspace_id": workspace.ID, "id": show.ID,
		})
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, delResp.StatusCode)

		// A deleted flow or broadcast is a not-found, not a failed write.
		code, _ = set(map[string]interface{}{
			"workspace_id": workspace.ID, "kind": "automation", "id": "night-deleted-flow", "mode": "hours",
			"from": "01:00", "to": "08:00",
		})
		assert.Equal(t, http.StatusNotFound, code)
		code, _ = set(map[string]interface{}{
			"workspace_id": workspace.ID, "kind": "broadcast", "id": show.ID, "mode": "hours",
			"from": "01:00", "to": "08:00",
		})
		assert.Equal(t, http.StatusNotFound, code)

		// And the rows they left behind do not fail the list: it answers without them.
		listResp, err := client.Get("/api/nightPause.list", map[string]string{"workspace_id": workspace.ID})
		require.NoError(t, err)
		raw, err := io.ReadAll(listResp.Body)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, listResp.StatusCode, string(raw))
		var answer struct {
			Items []struct {
				Type string `json:"type"`
				ID   string `json:"id"`
			} `json:"items"`
		}
		require.NoError(t, json.Unmarshal(raw, &answer))
		for _, item := range answer.Items {
			assert.NotEqual(t, "automation/night-deleted-flow", item.Type+"/"+item.ID,
				"a deleted flow is not listed")
			assert.NotEqual(t, "broadcast/"+show.ID, item.Type+"/"+item.ID,
				"a deleted broadcast is not listed")
		}
	})

	t.Run("the list answers the workspace rule and the levels with their own", func(t *testing.T) {
		code, _ := set(map[string]interface{}{
			"workspace_id": workspace.ID,
			"kind":         "sender",
			"id":           "notifuse.test",
			"mode":         "never",
		})
		require.Equal(t, http.StatusOK, code)

		resp, err := client.Get("/api/nightPause.list", map[string]string{"workspace_id": workspace.ID})
		require.NoError(t, err)
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode, string(raw))

		var answer struct {
			Workspace struct {
				Rule    map[string]interface{} `json:"rule"`
				InForce map[string]interface{} `json:"in_force"`
			} `json:"workspace"`
			Items []struct {
				Type       string                 `json:"type"`
				ID         string                 `json:"id"`
				NightPause map[string]interface{} `json:"night_pause"`
			} `json:"items"`
		}
		require.NoError(t, json.Unmarshal(raw, &answer), string(raw))
		assert.Equal(t, "hours", answer.Workspace.Rule["mode"])
		assert.Equal(t, "01:00", answer.Workspace.Rule["from"])
		require.Len(t, answer.Items, 1)
		assert.Equal(t, "sender", answer.Items[0].Type)
		assert.Equal(t, "notifuse.test", answer.Items[0].ID)
		assert.Equal(t, "never", answer.Items[0].NightPause["mode"])
	})
}
