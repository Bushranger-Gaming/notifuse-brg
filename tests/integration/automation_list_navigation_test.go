//go:build integration
// +build integration

package integration

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAutomationListNavigation exercises the automations.list filters built on v45's
// category and tags columns, and the create/update round-trip of the two fields, over
// the real HTTP stack.
func TestAutomationListNavigation(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer func() { suite.Cleanup() }()

	factory := suite.DataFactory

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))
	workspaceID := workspace.ID

	client := suite.APIClient
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspaceID)

	// Three automations covering the filter space: one with a category and two tags,
	// one with the same category and a different tag, one with neither.
	create := func(t *testing.T, id, name, category string, tags []string) {
		t.Helper()
		automation := map[string]interface{}{
			"id":           id,
			"workspace_id": workspaceID,
			"name":         name,
			"status":       "draft",
			"trigger": map[string]interface{}{
				"event_kind":        "custom_event",
				"custom_event_name": "list_nav_test",
				"frequency":         "once",
			},
			"nodes": []interface{}{},
		}
		if category != "" {
			automation["category"] = category
		}
		if tags != nil {
			automation["tags"] = tags
		}
		resp, err := client.CreateAutomation(map[string]interface{}{
			"workspace_id": workspaceID,
			"automation":   automation,
		})
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		require.Equal(t, http.StatusCreated, resp.StatusCode, "create %s: %s", id, string(body))
	}

	tag := uuid.New().String()[:8]
	crossSellA := "list-nav-" + tag + "-a"
	crossSellB := "list-nav-" + tag + "-b"
	plain := "list-nav-" + tag + "-plain"
	create(t, crossSellA, "Cross-sell BitStarz to Kanga (draft)", "Cross-sell", []string{"bitstarz", "on-hold"})
	create(t, crossSellB, "Cross-sell cold leads", "Cross-sell", []string{"cold"})
	create(t, plain, "Plain welcome flow", "", nil)

	// The workspace is this test's own, so every row the list answers is one of the
	// three automations created above.
	list := func(t *testing.T, query string) (names []string, total int, categories []map[string]interface{}) {
		t.Helper()
		resp, err := client.Get(fmt.Sprintf("/api/automations.list?workspace_id=%s&%s", workspaceID, query))
		require.NoError(t, err)
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		require.Equal(t, http.StatusOK, resp.StatusCode, "%s: %s", query, string(body))

		var parsed struct {
			Automations []struct {
				Name string `json:"name"`
			} `json:"automations"`
			Total      int                       `json:"total"`
			Categories []map[string]interface{} `json:"categories"`
		}
		require.NoError(t, json.Unmarshal(body, &parsed))
		for _, a := range parsed.Automations {
			names = append(names, a.Name)
		}
		return names, parsed.Total, parsed.Categories
	}

	t.Run("q matches a name substring case-insensitively", func(t *testing.T) {
		// The uppercase tag never appears in a name in that case.
		_, total, _ := list(t, "q=CROSS-SELL")
		assert.GreaterOrEqual(t, total, 2, "q is case-insensitive")
	})

	t.Run("q with LIKE metacharacters matches literally", func(t *testing.T) {
		// No name contains a literal %, so the escaped search matches nothing rather
		// than everything.
		_, total, _ := list(t, "q="+tag+"%25_")
		assert.Equal(t, 0, total, "a % in the search must not act as a wildcard")
	})

	t.Run("category filters exactly, and __none__ selects the uncategorised", func(t *testing.T) {
		_, total, _ := list(t, "category=Cross-sell")
		assert.Equal(t, 2, total)

		names, total, _ := list(t, "category=__none__")
		assert.Equal(t, 1, total)
		assert.Len(t, names, 1)
		assert.Contains(t, names[0], "Plain welcome")
	})

	t.Run("tags match any", func(t *testing.T) {
		_, total, _ := list(t, "tags=bitstarz")
		assert.Equal(t, 1, total)
		_, total, _ = list(t, "tags=cold")
		assert.Equal(t, 1, total)
		_, total, _ = list(t, "tags=on-hold&tags=cold")
		assert.Equal(t, 2, total, "a two-tag filter matches automations carrying either")
	})

	t.Run("sort orders by name ascending", func(t *testing.T) {
		names, _, _ := list(t, "sort=name")
		require.Len(t, names, 3)
		assert.True(t, names[0] < names[2], "expected %q before %q", names[0], names[2])
	})

	t.Run("an unknown sort is a 400", func(t *testing.T) {
		resp, err := client.Get(fmt.Sprintf("/api/automations.list?workspace_id=%s&sort=enrolled", workspaceID))
		require.NoError(t, err)
		defer resp.Body.Close()
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	})

	t.Run("categories answers every category with its count, ignoring the filters", func(t *testing.T) {
		// Narrow the rows to nothing; the categories must still report both.
		_, _, categories := list(t, "q="+tag+"-does-not-exist")
		byCategory := map[string]float64{}
		for _, c := range categories {
			category, _ := c["category"].(string)
			count, _ := c["count"].(float64)
			byCategory[category] = count
		}
		assert.Equal(t, float64(2), byCategory["Cross-sell"])
		assert.Equal(t, float64(1), byCategory[""], "the uncategorised automations are reported as the empty category")
	})

	t.Run("update round-trips category and tags, and omitting them keeps the stored values", func(t *testing.T) {
		// A full update that names both fields stores them.
		resp, err := client.Post("/api/automations.update", map[string]interface{}{
			"workspace_id": workspaceID,
			"automation": map[string]interface{}{
				"id":           crossSellA,
				"workspace_id": workspaceID,
				"name":         "Cross-sell BitStarz to Kanga (draft)",
				"status":       "draft",
				"category":     "Cross-sell",
				"tags":         []string{"bitstarz", "VIP"},
				"trigger": map[string]interface{}{
					"event_kind": "custom_event", "custom_event_name": "list_nav_test", "frequency": "once",
				},
				"nodes": []interface{}{},
			},
		})
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, string(body))

		_, total, _ := list(t, "tags=vip")
		assert.Equal(t, 1, total, "tags are lowercased on save, so VIP is stored as vip")

		// A partial update that names neither keeps them.
		resp, err = client.Post("/api/automations.update", map[string]interface{}{
			"workspace_id": workspaceID,
			"automation": map[string]interface{}{
				"id":           crossSellA,
				"workspace_id": workspaceID,
				"name":         "Cross-sell BitStarz to Kanga (renamed)",
				"status":       "draft",
				"trigger": map[string]interface{}{
					"event_kind": "custom_event", "custom_event_name": "list_nav_test", "frequency": "once",
				},
				"nodes": []interface{}{},
			},
		})
		require.NoError(t, err)
		body, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, string(body))

		_, total, _ = list(t, "tags=vip")
		assert.Equal(t, 1, total, "an update naming neither field keeps the stored tags")
		names, total, _ := list(t, "category=Cross-sell&tags=vip")
		assert.Equal(t, 1, total)
		require.Len(t, names, 1)
		assert.Contains(t, names[0], "(renamed)")
	})
}
