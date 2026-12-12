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
