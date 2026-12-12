//go:build integration

package integration

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// contacts.import through the real route: a signed-in person never loosens what protects somebody
// already in the CRM and is told how many kept it; the sync's API key sets the same fields both ways.
func TestContactsImportProtection(t *testing.T) {
	testutil.SkipIfShort(t)
	f := newSenderDomainRouteFixture(t)
	workspaceID := f.client.GetWorkspaceID()
	db, err := f.factory.GetWorkspaceDB(workspaceID)
	require.NoError(t, err)

	importThem := func(t *testing.T, contacts ...map[string]interface{}) map[string]interface{} {
		t.Helper()
		resp, err := f.client.Post("/api/contacts.import", map[string]interface{}{"workspace_id": workspaceID, "contacts": contacts, "email_check": "mark_only"})
		require.NoError(t, err)
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		require.Equal(t, http.StatusOK, resp.StatusCode, string(raw))
		body := map[string]interface{}{}
		require.NoError(t, json.Unmarshal(raw, &body))
		return body
	}
	person := func(selfExcluded, marketing, disabled interface{}) map[string]interface{} {
		return map[string]interface{}{"email": "player@example.com", "custom_string_3": selfExcluded, "custom_string_4": marketing, "custom_string_5": disabled}
	}
	flags := func(t *testing.T) string {
		t.Helper()
		var out string
		require.NoError(t, db.QueryRow(`SELECT concat_ws(' ', custom_string_3, custom_string_4, custom_string_5) FROM contacts WHERE email = 'player@example.com'`).Scan(&out))
		return out
	}

	f.asAPIKey()
	importThem(t, person("true", "false", "true"))
	require.Equal(t, "true false true", flags(t))

	f.asUser()
	body := importThem(t, person("false", "true", "false"))
	assert.Equal(t, "true false true", flags(t))
	assert.Equal(t, float64(1), body["kept_stricter"])
	importThem(t, person(nil, nil, nil))
	assert.Equal(t, "true false true", flags(t))

	f.asAPIKey()
	body = importThem(t, person("false", "true", "false"))
	assert.Equal(t, "false true false", flags(t), "the casino's own word, through the sync")
	assert.NotContains(t, body, "kept_stricter")

	f.asUser()
	body = importThem(t, person("YES", "0", " True "), person("false", "true", "false"))
	assert.Equal(t, "true false true", flags(t), "stricter is taken, in the casino's spelling, and the strict row of two wins")
	assert.NotContains(t, body, "kept_stricter", "nothing was kept back")
}

// The same for the lists: a person's import leaves somebody who may not be mailed off them, the
// sync's import puts them on as it asks.
func TestContactsImportLeavesProtectedPeopleOffLists(t *testing.T) {
	testutil.SkipIfShort(t)
	f := newSenderDomainRouteFixture(t)
	workspaceID := f.client.GetWorkspaceID()
	db, err := f.factory.GetWorkspaceDB(workspaceID)
	require.NoError(t, err)
	list, err := f.factory.CreateList(workspaceID)
	require.NoError(t, err)
	importThem := func(t *testing.T, contacts ...map[string]interface{}) map[string]interface{} {
		t.Helper()
		resp, err := f.client.Post("/api/contacts.import", map[string]interface{}{"workspace_id": workspaceID, "contacts": contacts,
			"subscribe_to_lists": []string{list.ID}, "email_check": "mark_only"})
		require.NoError(t, err)
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		require.Equal(t, http.StatusOK, resp.StatusCode, string(raw))
		body := map[string]interface{}{}
		require.NoError(t, json.Unmarshal(raw, &body))
		return body
	}
	members := func(t *testing.T) []string {
		t.Helper()
		rows, err := db.Query(`SELECT email FROM contact_lists WHERE list_id = $1 ORDER BY email`, list.ID)
		require.NoError(t, err)
		defer rows.Close()
		out := []string{}
		for rows.Next() {
			var email string
			require.NoError(t, rows.Scan(&email))
			out = append(out, email)
		}
		return out
	}
	excluded := map[string]interface{}{"email": "a-excluded@example.com", "custom_string_3": "true"}
	free := map[string]interface{}{"email": "b-free@example.com", "custom_string_3": "false", "custom_string_4": "true"}

	f.asUser()
	body := importThem(t, excluded, free)
	assert.Equal(t, []string{"b-free@example.com"}, members(t))
	assert.Equal(t, float64(1), body["left_off_lists"])
	var there int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM contacts WHERE email = 'a-excluded@example.com' AND custom_string_3 = 'true'`).Scan(&there))
	assert.Equal(t, 1, there, "still imported")

	f.asAPIKey()
	body = importThem(t, excluded)
	assert.Equal(t, []string{"a-excluded@example.com", "b-free@example.com"}, members(t), "the sync's call is as it was")
	assert.NotContains(t, body, "left_off_lists")
}
