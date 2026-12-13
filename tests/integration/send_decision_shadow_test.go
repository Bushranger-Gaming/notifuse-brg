//go:build integration

package integration

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An API key switches the comparison of the send decision on and off, on a real server: that rule and no other, with every use in the audit
// log. The same key is refused by the route of the sending rules, and a body that carries another rule changes nothing at all.
func TestSendDecisionShadow_AnAPIKeySwitchesThatRuleAndNoOther(t *testing.T) {
	f := newSenderDomainRouteFixture(t)
	workspaceID := f.client.GetWorkspaceID()
	call := func(route string, body map[string]interface{}) (int, string) {
		t.Helper()
		resp, err := f.client.Post(route, body)
		require.NoError(t, err)
		defer resp.Body.Close()
		payload, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(payload)
	}
	rules := func() map[string]interface{} {
		t.Helper()
		f.asUser()
		defer f.asAPIKey()
		resp, err := f.client.Get("/api/workspaces.getSendingRules", map[string]string{"workspace_id": workspaceID})
		require.NoError(t, err)
		defer resp.Body.Close()
		var answer map[string]interface{}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&answer))
		found, ok := answer["sending_rules"].(map[string]interface{})
		require.True(t, ok, "%v", answer)
		return found
	}
	f.asAPIKey()
	before := rules()
	require.Equal(t, "off", before["decision_shadow"])

	status, payload := call("/api/sendDecision.setShadow", map[string]interface{}{"workspace_id": workspaceID, "decision_shadow": "on", "bounce_stop_scope": "listed"})
	assert.Equal(t, http.StatusBadRequest, status, payload)
	assert.Equal(t, before, rules(), "refused whole, not half applied")

	status, payload = call("/api/workspaces.updateSendingRules", map[string]interface{}{"workspace_id": workspaceID, "sending_rules": map[string]interface{}{"bounce_stop_scope": "listed"}})
	assert.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, status, payload)
	assert.Equal(t, before, rules(), "the other rules stay with the owners")

	status, payload = call("/api/sendDecision.setShadow", map[string]interface{}{"workspace_id": workspaceID, "decision_shadow": "on"})
	require.Equal(t, http.StatusOK, status, payload)
	assert.JSONEq(t, `{"before":"off","after":"on"}`, payload)
	after := rules()
	assert.Equal(t, "on", after["decision_shadow"])
	after["decision_shadow"] = "off"
	assert.Equal(t, before, after, "that rule and no other")

	status, payload = call("/api/sendDecision.setShadow", map[string]interface{}{"workspace_id": workspaceID, "decision_shadow": "off"})
	require.Equal(t, http.StatusOK, status, payload)
	assert.Equal(t, before, rules())

	f.asUser()
	page := listAuditLogs(t, f.client, map[string]string{"workspace_id": workspaceID, "action": "sendDecision.setShadow"})
	var words []string
	for _, entry := range page.Logs {
		if entry.Action != "sendDecision.setShadow" || entry.Outcome != "success" {
			continue
		}
		assert.Equal(t, f.apiKey.ID, entry.ActorID, "who")
		assert.False(t, entry.OccurredAt.IsZero(), "when")
		encoded, _ := json.Marshal(entry.Changes)
		words = append(words, string(encoded))
	}
	require.Len(t, words, 2, "both uses that changed it: %v", page.Logs)
	assert.Contains(t, words[0]+words[1], "decision_shadow")
}
