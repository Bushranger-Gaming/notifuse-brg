//go:build integration

package integration

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/tests/testutil"
)

// The sending day's reset through the real routes: sending_day_reset_utc is read and written with
// the other sending rules, "HH:MM" in UTC and nothing else is accepted, a change counts from the
// next reset and is recorded by the server, and senderDomains.list answers state_resumes_at (null
// when nothing stopped the domain).
func TestSendingDayResetRoutes(t *testing.T) {
	testutil.SkipIfShort(t)
	f := newSenderDomainRouteFixture(t)
	f.asUser()
	workspaceID := f.client.GetWorkspaceID()

	rules := func(t *testing.T) map[string]interface{} {
		t.Helper()
		resp, err := f.client.Get("/api/workspaces.getSendingRules?workspace_id=" + workspaceID)
		require.NoError(t, err)
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		require.Equal(t, http.StatusOK, resp.StatusCode, string(raw))
		var body struct {
			SendingRules map[string]interface{} `json:"sending_rules"`
			Defaults     map[string]interface{} `json:"defaults"`
		}
		require.NoError(t, json.Unmarshal(raw, &body))
		assert.Equal(t, "22:00", body.Defaults["sending_day_reset_utc"])
		return body.SendingRules
	}
	save := func(t *testing.T, doc map[string]interface{}) (int, string) {
		t.Helper()
		resp, err := f.client.Post("/api/workspaces.updateSendingRules", map[string]interface{}{"workspace_id": workspaceID, "sending_rules": doc})
		require.NoError(t, err)
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}

	t.Run("a workspace that never saved them runs on 22:00 UTC, 08:00 in Brisbane", func(t *testing.T) {
		current := rules(t)
		assert.Equal(t, "22:00", current["sending_day_reset_utc"])
		assert.NotContains(t, current, "sending_day_reset_change")
	})

	t.Run("a reset that is not HH:MM is a 400", func(t *testing.T) {
		for _, bad := range []string{"24:00", "6:30", "midnight", "06:30:00"} {
			status, body := save(t, map[string]interface{}{"sending_day_reset_utc": bad})
			assert.Equal(t, http.StatusBadRequest, status, bad+" "+body)
			assert.Contains(t, body, "sending_day_reset_utc")
		}
	})

	t.Run("a new reset is saved, counts from the next one, and the server records the change", func(t *testing.T) {
		before := time.Now().UTC()
		status, body := save(t, map[string]interface{}{
			"sending_day_reset_utc": "06:30",
			// A client's own record of a change is never believed.
			"sending_day_reset_change": map[string]interface{}{"previous_utc": "09:00", "effective_from": "2020-01-01T00:00:00Z"},
		})
		require.Equal(t, http.StatusOK, status, body)

		current := rules(t)
		assert.Equal(t, "06:30", current["sending_day_reset_utc"])
		change, ok := current["sending_day_reset_change"].(map[string]interface{})
		require.True(t, ok, "the server records a change that is taking over")
		assert.Equal(t, "22:00", change["previous_utc"])
		from, err := time.Parse(time.RFC3339, change["effective_from"].(string))
		require.NoError(t, err)
		assert.True(t, from.After(before), "from the next reset of the old one")
		assert.Equal(t, "22:00", from.UTC().Format("15:04"))

		// A second change waits for the first to take over.
		status, body = save(t, map[string]interface{}{"sending_day_reset_utc": "12:00"})
		assert.Equal(t, http.StatusBadRequest, status, body)
		assert.Contains(t, body, "taking over")
	})

	t.Run("the page answers state_resumes_at as null for a domain nothing stopped", func(t *testing.T) {
		resp, err := f.client.Get("/api/senderDomains.list")
		require.NoError(t, err)
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		require.Equal(t, http.StatusOK, resp.StatusCode, string(raw))
		var page struct {
			SenderDomains []map[string]interface{} `json:"sender_domains"`
		}
		require.NoError(t, json.Unmarshal(raw, &page))
		require.NotEmpty(t, page.SenderDomains)
		for _, view := range page.SenderDomains {
			value, present := view["state_resumes_at"]
			assert.True(t, present, "the key is always there")
			assert.Nil(t, value)
		}
	})
}
