//go:build integration

package integration

import (
	"net/http"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The warm-up settings through the real routes: a person switches the warm-up on and the page
// reads day N of M, today's cap and tomorrow's, the limit that holds the pace in plain words and a
// history of 14 days; the ranges are refused with a 400; and the cap the page shows is the one the
// engine enforces (the warm-up's, not daily_cap).
func TestSenderDomainWarmupRoutes(t *testing.T) {
	testutil.SkipIfShort(t)
	f := newSenderDomainRouteFixture(t)
	f.asUser()
	workspaceID := f.client.GetWorkspaceID()

	t.Run("a domain with no warm-up is held by its own limit, in plain words", func(t *testing.T) {
		status, body := f.update(t, map[string]interface{}{"workspace_id": workspaceID, "domain": "mail.example.com", "daily_cap": 480})
		require.Equal(t, http.StatusOK, status, body)

		view := f.list(t)[0]

		assert.False(t, view.WarmupEnabled)
		assert.Equal(t, 480, view.TodaysCap)
		assert.Equal(t, domain.SenderLimitDomainCap, view.BindingLimit)
		assert.Equal(t, "About 480 a day today, held by the domain's limit", view.BindingLimitText,
			"the integration sends 30 a minute: 43,200 a day, so the domain's own limit binds")
	})

	t.Run("switching the warm-up on starts day 1 and the curve owns the cap", func(t *testing.T) {
		status, body := f.update(t, map[string]interface{}{
			"workspace_id": workspaceID, "domain": "mail.example.com",
			"warmup_enabled": true, "warmup_start_cap": 500, "warmup_growth_pct": 25, "warmup_days": 14,
			"feedback_source": "unione_events", "daily_cap": 99999,
		})
		require.Equal(t, http.StatusOK, status, body)
		record := body["sender_domain"].(map[string]interface{})
		assert.Equal(t, true, record["warmup_enabled"])
		assert.Equal(t, float64(1), record["warmup_day"])
		assert.Equal(t, "warming", record["warmup_status"])
		assert.Equal(t, "unione_events", record["feedback_source"])

		view := f.list(t)[0]

		assert.Equal(t, 500, view.TodaysCap, "daily_cap 99999 is ignored while the warm-up is on")
		assert.Equal(t, 625, view.TomorrowsCapIfClean)
		require.NotNil(t, view.WarmupProgress)
		assert.Equal(t, domain.SenderWarmupProgress{Day: 1, Of: 14}, *view.WarmupProgress)
		assert.Equal(t, domain.SenderLimitWarmupCap, view.BindingLimit)
		assert.Equal(t, "About 500 a day today, held by the warm-up's limit (day 1 of 14)", view.BindingLimitText)
		assert.Len(t, view.History, 14, "a small history of the last 14 days")
		assert.Equal(t, 5.0, view.BounceStopThresholdPct)
		assert.True(t, view.BounceStopEnabled)
	})

	t.Run("a moved-in ramp names its own day", func(t *testing.T) {
		status, body := f.update(t, map[string]interface{}{"workspace_id": workspaceID, "domain": "mail.example.com", "warmup_day": 6})
		require.Equal(t, http.StatusOK, status, body)

		view := f.list(t)[0]

		assert.Equal(t, 1526, view.TodaysCap)
		assert.Equal(t, 1908, view.TomorrowsCapIfClean)
	})

	t.Run("a value out of range is refused", func(t *testing.T) {
		for name, field := range map[string]map[string]interface{}{
			"start cap":  {"warmup_start_cap": 0},
			"growth low": {"warmup_growth_pct": 0},
			"growth":     {"warmup_growth_pct": 101},
			"days":       {"warmup_days": 61},
			"threshold":  {"bounce_stop_threshold_pct": 51},
			"source":     {"feedback_source": "a csv"},
		} {
			body := map[string]interface{}{"workspace_id": workspaceID, "domain": "mail.example.com"}
			for key, value := range field {
				body[key] = value
			}
			status, _ := f.update(t, body)
			assert.Equal(t, http.StatusBadRequest, status, name)
		}
	})

	t.Run("switching it off gives the cap back to daily_cap", func(t *testing.T) {
		status, body := f.update(t, map[string]interface{}{
			"workspace_id": workspaceID, "domain": "mail.example.com", "warmup_enabled": false, "daily_cap": 480,
		})
		require.Equal(t, http.StatusOK, status, body)

		view := f.list(t)[0]

		assert.Equal(t, 480, view.TodaysCap)
		assert.Nil(t, view.WarmupProgress)
	})
}
