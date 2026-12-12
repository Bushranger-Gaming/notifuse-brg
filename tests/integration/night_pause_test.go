//go:build integration

package integration

import (
	"context"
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

	// A test workspace runs with the pause off (the suite must pass at any hour); this test
	// is about the pause, so it switches a window on that holds whatever the clock is:
	// 00:00-23:59 UTC pauses the whole day.
	resp, err := client.Post("/api/workspaces.updateSendingRules", map[string]interface{}{
		"workspace_id": workspace.ID,
		"sending_rules": map[string]interface{}{
			"night_pause": map[string]interface{}{"mode": "hours", "from": "00:00", "to": "23:59", "time_zone": "UTC"},
		},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)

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

	t.Run("broadcasts.create and broadcasts.update write the night pause with the broadcast", func(t *testing.T) {
		mailingList, err := factory.CreateList(workspace.ID)
		require.NoError(t, err)

		create := func(body map[string]interface{}) (int, map[string]interface{}) {
			resp, err := client.Post("/api/broadcasts.create", body)
			require.NoError(t, err)
			raw, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			var answer map[string]interface{}
			require.NoError(t, json.Unmarshal(raw, &answer), string(raw))
			return resp.StatusCode, answer
		}
		update := func(body map[string]interface{}) (int, map[string]interface{}) {
			resp, err := client.Post("/api/broadcasts.update", body)
			require.NoError(t, err)
			raw, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			var answer map[string]interface{}
			require.NoError(t, json.Unmarshal(raw, &answer), string(raw))
			return resp.StatusCode, answer
		}
		listed := func() map[string]map[string]interface{} {
			resp, err := client.Get("/api/nightPause.list", map[string]string{"workspace_id": workspace.ID})
			require.NoError(t, err)
			raw, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, resp.StatusCode, string(raw))
			var answer struct {
				Items []struct {
					Type       string                 `json:"type"`
					ID         string                 `json:"id"`
					NightPause map[string]interface{} `json:"night_pause"`
				} `json:"items"`
			}
			require.NoError(t, json.Unmarshal(raw, &answer), string(raw))
			byID := map[string]map[string]interface{}{}
			for _, item := range answer.Items {
				if item.Type == "broadcast" {
					byID[item.ID] = item.NightPause
				}
			}
			return byID
		}

		// A broadcast is born with its own hours, in the same transaction.
		code, answer := create(map[string]interface{}{
			"workspace_id": workspace.ID,
			"name":         "Born at night",
			"audience":     map[string]interface{}{"list": mailingList.ID},
			"night_pause":  map[string]interface{}{"mode": "hours", "from": "02:00", "to": "05:00"},
		})
		require.Equal(t, http.StatusCreated, code, "%v", answer)
		born := answer["broadcast"].(map[string]interface{})["id"].(string)
		assert.Equal(t, map[string]interface{}{"mode": "hours", "from": "02:00", "to": "05:00"}, listed()[born])

		// An update that does not name the key keeps the setting.
		code, _ = update(map[string]interface{}{
			"workspace_id": workspace.ID, "id": born, "name": "Renamed at night",
			"audience": map[string]interface{}{"list": mailingList.ID},
		})
		require.Equal(t, http.StatusOK, code)
		assert.Equal(t, map[string]interface{}{"mode": "hours", "from": "02:00", "to": "05:00"}, listed()[born])

		// follow removes it.
		code, _ = update(map[string]interface{}{
			"workspace_id": workspace.ID, "id": born, "name": "Renamed at night",
			"audience":    map[string]interface{}{"list": mailingList.ID},
			"night_pause": map[string]interface{}{"mode": "follow"},
		})
		require.Equal(t, http.StatusOK, code)
		assert.NotContains(t, listed(), born, "follow removed the broadcast's own setting")

		// A finished broadcast is listed as long as it has emails waiting.
		code, _ = update(map[string]interface{}{
			"workspace_id": workspace.ID, "id": born, "name": "Renamed at night",
			"audience":    map[string]interface{}{"list": mailingList.ID},
			"night_pause": map[string]interface{}{"mode": "never"},
		})
		require.Equal(t, http.StatusOK, code)
		db, err := factory.GetWorkspaceDB(workspace.ID)
		require.NoError(t, err)
		_, err = db.Exec(`UPDATE broadcasts SET status = 'processed' WHERE id = $1`, born)
		require.NoError(t, err)
		assert.NotContains(t, listed(), born, "nothing of it waits any more")
		_, err = db.Exec(`INSERT INTO email_queue (id, status, source_type, source_id, integration_id, provider_kind, contact_email, message_id, template_id, payload)
			VALUES ('waits', 'pending', 'broadcast', $1, 'no-such-integration', 'smtp', 'waits@example.com', 'm-waits', 'tpl', '{}')`, born)
		require.NoError(t, err)
		assert.Contains(t, listed(), born, "one email of it waits")
		_, err = db.Exec(`DELETE FROM email_queue WHERE id = 'waits'`)
		require.NoError(t, err)
		_, err = db.Exec(`UPDATE broadcasts SET status = 'draft' WHERE id = $1`, born)
		require.NoError(t, err)
		code, _ = update(map[string]interface{}{
			"workspace_id": workspace.ID, "id": born, "name": "Renamed at night",
			"audience":    map[string]interface{}{"list": mailingList.ID},
			"night_pause": map[string]interface{}{"mode": "follow"},
		})
		require.Equal(t, http.StatusOK, code)

		// A bad night_pause writes no broadcast.
		before := listed()
		code, answer = create(map[string]interface{}{
			"workspace_id": workspace.ID,
			"name":         "Never born",
			"audience":     map[string]interface{}{"list": mailingList.ID},
			"night_pause":  map[string]interface{}{"mode": "hours", "from": "03:00", "to": "03:00"},
		})
		assert.Equal(t, http.StatusBadRequest, code, "%v", answer)
		assert.Equal(t, before, listed(), "no broadcast and no setting were written")

		// The database refuses the setting: the broadcast is not written either, new or changed.
		_, err = db.Exec(`ALTER TABLE night_pauses ADD CONSTRAINT refuse_all CHECK (false) NOT VALID`)
		require.NoError(t, err)
		defer func() {
			_, err := db.Exec(`ALTER TABLE night_pauses DROP CONSTRAINT refuse_all`)
			require.NoError(t, err)
		}()
		hours := map[string]interface{}{"mode": "hours", "from": "02:00", "to": "05:00"}
		code, _ = create(map[string]interface{}{
			"workspace_id": workspace.ID, "name": "Refused at birth",
			"audience": map[string]interface{}{"list": mailingList.ID}, "night_pause": hours,
		})
		assert.Equal(t, http.StatusInternalServerError, code)
		code, _ = update(map[string]interface{}{
			"workspace_id": workspace.ID, "id": born, "name": "Refused a change",
			"audience": map[string]interface{}{"list": mailingList.ID}, "night_pause": hours,
		})
		assert.Equal(t, http.StatusInternalServerError, code)
		var written int
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM broadcasts WHERE name LIKE 'Refused%'`).Scan(&written))
		assert.Zero(t, written, "the broadcast and its pause are written together or not at all")
	})

	t.Run("automations.create ignores a night_pause field in its body", func(t *testing.T) {
		resp, err := client.Post("/api/automations.create", map[string]interface{}{
			"workspace_id": workspace.ID,
			"automation": map[string]interface{}{
				"id":           "night-ignored-flow",
				"workspace_id": workspace.ID,
				"name":         "Ignored pause",
				"status":       "draft",
				"trigger":      map[string]interface{}{"event_kind": "contact.created", "frequency": "once"},
				"nodes":        []interface{}{},
				// The field a broadcast takes; a flow's setting is written only by
				// nightPause.set (and by the Welcome default at creation).
				"night_pause": map[string]interface{}{"mode": "never"},
			},
		})
		require.NoError(t, err)
		require.Equal(t, http.StatusCreated, resp.StatusCode)
		defer resp.Body.Close()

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
			assert.NotEqual(t, "automation/night-ignored-flow", item.Type+"/"+item.ID,
				"a flow's night pause is written only by nightPause.set")
		}
	})

	t.Run("a save of the rules that does not name the pause keeps it, and equal times are a 400", func(t *testing.T) {
		save := func(rules map[string]interface{}) int {
			resp, err := client.Post("/api/workspaces.updateSendingRules", map[string]interface{}{"workspace_id": workspace.ID, "sending_rules": rules})
			require.NoError(t, err)
			_ = resp.Body.Close()
			return resp.StatusCode
		}
		require.Equal(t, http.StatusOK, save(map[string]interface{}{"sending_day_reset_utc": "22:00"}))
		require.Equal(t, http.StatusBadRequest, save(map[string]interface{}{
			"night_pause": map[string]interface{}{"mode": "hours", "from": "03:00", "to": "03:00", "time_zone": "UTC"}}))
		stored, err := suite.ServerManager.GetApp().GetWorkspaceRepository().GetByID(context.Background(), workspace.ID)
		require.NoError(t, err)
		require.Equal(t, "23:59", stored.Settings.EffectiveSendingRules().NightPause.To)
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
		assert.Equal(t, "00:00", answer.Workspace.Rule["from"])
		assert.Equal(t, "23:59", answer.Workspace.Rule["to"])
		assert.Equal(t, true, answer.Workspace.InForce["paused_now"], "the window this test set holds at any hour")
		require.Len(t, answer.Items, 1)
		assert.Equal(t, "sender", answer.Items[0].Type)
		assert.Equal(t, "notifuse.test", answer.Items[0].ID)
		assert.Equal(t, "never", answer.Items[0].NightPause["mode"])
	})
}
