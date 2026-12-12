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
// reads the day, today's limit and tomorrow's both ways, the growth the next day's step adds, the
// limit that holds the pace in plain words and a history of 14 days with the limit of each; the
// ranges are refused with a 400; and the cap the page shows is the one the engine enforces (the
// warm-up's, not daily_cap).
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

	t.Run("switching the warm-up on starts day 1 and the scale owns the cap", func(t *testing.T) {
		status, body := f.update(t, map[string]interface{}{
			"workspace_id": workspaceID, "domain": "mail.example.com",
			"warmup_enabled": true, "warmup_start_cap": 500,
			"warmup_steps": []map[string]interface{}{
				{"until_day": 5, "growth_pct": 25},
				{"until_day": 10, "growth_pct": 15},
				{"until_day": 14, "growth_pct": 10},
				{"until_day": nil, "growth_pct": 3},
			},
			"feedback_source": "delivery_events", "daily_cap": 99999,
		})
		require.Equal(t, http.StatusOK, status, body)
		record := body["sender_domain"].(map[string]interface{})
		assert.Equal(t, true, record["warmup_enabled"])
		assert.Equal(t, float64(1), record["warmup_day"])
		assert.Equal(t, "delivery_events", record["feedback_source"])

		view := f.list(t)[0]
		require.NotNil(t, view.WarmupStatus)
		assert.Equal(t, "warming", *view.WarmupStatus)

		assert.Equal(t, 500, view.TodaysCap, "daily_cap 99999 is ignored while the warm-up is on")
		assert.Equal(t, 625, view.TomorrowsCapIfClean)
		assert.Equal(t, 500, view.TomorrowsCapIfBad, "a bad day cuts the start limit no lower")
		require.NotNil(t, view.NextGrowthPct)
		assert.Equal(t, 25.0, *view.NextGrowthPct)
		assert.Equal(t, domain.SenderLimitWarmupCap, view.BindingLimit)
		assert.Equal(t, "About 500 a day today, held by the warm-up's limit (day 1)", view.BindingLimitText)
		require.Len(t, view.History, 14, "a small history of the last 14 days")
		require.NotNil(t, view.WarmupStatus)
		assert.Equal(t, "warming", *view.WarmupStatus)
		assert.Equal(t, 5.0, view.BounceStopThresholdPct)
		assert.Nil(t, view.BounceStopEnabled, "null: follow the workspace until a person says otherwise")
	})

	t.Run("a takeover names both the day and the limit", func(t *testing.T) {
		status, body := f.update(t, map[string]interface{}{
			"workspace_id": workspaceID, "domain": "mail.example.com", "warmup_enabled": true,
			"warmup_day": 6, "warmup_cap": 1403.8,
		})
		require.Equal(t, http.StatusOK, status, body)

		view := f.list(t)[0]

		assert.Equal(t, 1404, view.TodaysCap, "the exact limit rounded where it is shown")
		assert.Equal(t, 1614, view.TomorrowsCapIfClean)
		assert.Equal(t, 1053, view.TomorrowsCapIfBad)
		require.NotNil(t, view.NextGrowthPct)
		assert.Equal(t, 15.0, *view.NextGrowthPct, "day 7 is the second step of the scale")
	})

	t.Run("a value out of range is refused", func(t *testing.T) {
		for name, field := range map[string]map[string]interface{}{
			"start cap":    {"warmup_start_cap": 0},
			"cut over":     {"warmup_bad_day_cut_pct": 91},
			"min use over": {"warmup_min_use_pct": 101},
			"cap zero":     {"warmup_cap": 0},
			"steps empty":  {"warmup_steps": []map[string]interface{}{}},
			"steps from 1": {"warmup_steps": []map[string]interface{}{{"until_day": 1, "growth_pct": 10}, {"until_day": nil, "growth_pct": 3}}},
			"steps rising": {"warmup_steps": []map[string]interface{}{{"until_day": 10, "growth_pct": 10}, {"until_day": 5, "growth_pct": 3}, {"until_day": nil, "growth_pct": 3}}},
			"steps growth": {"warmup_steps": []map[string]interface{}{{"until_day": 5, "growth_pct": 101}, {"until_day": nil, "growth_pct": 3}}},
			"steps last":   {"warmup_steps": []map[string]interface{}{{"until_day": 5, "growth_pct": 10}, {"until_day": 10, "growth_pct": 10}}},
			"threshold":    {"bounce_stop_threshold_pct": 51},
			"source":       {"feedback_source": "a csv"},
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
		assert.Nil(t, view.NextGrowthPct)
	})
}
