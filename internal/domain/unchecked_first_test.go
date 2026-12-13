package domain

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsUncheckedFirst_Definition(t *testing.T) {
	cases := []struct {
		name      string
		check     EmailCheck
		delivered bool
		leftOut   bool
		want      bool
	}{
		{"no contact, first", EmailCheck{}, false, false, true},
		{"unchecked, first", EmailCheck{Status: "unchecked"}, false, false, true},
		{"risky, first", EmailCheck{Status: "risky", Reason: "role"}, false, false, true},
		{"invalid, first", EmailCheck{Status: "invalid"}, false, false, true},
		{"valid but the server accepts every address, first", EmailCheck{Status: "valid", Reason: "accepts_all"}, false, false, true},
		{"valid with the probe's catch_all caveat, first", EmailCheck{Status: "valid", Reason: "catch_all"}, false, false, true},
		{"valid, reason in capitals and padded", EmailCheck{Status: "valid", Reason: " Accepts_All "}, false, false, true},
		{"valid, first", EmailCheck{Status: "valid"}, false, false, false},
		{"valid with another reason, first", EmailCheck{Status: "valid", Reason: "role"}, false, false, false},
		{"unchecked, delivered before", EmailCheck{Status: "unchecked"}, true, false, false},
		{"no contact, delivered before", EmailCheck{}, true, false, false},
		{"risky, delivered before", EmailCheck{Status: "risky"}, true, false, false},
		{"valid, delivered before", EmailCheck{Status: "valid"}, true, false, false},
		{"no good check, first, left-out category", EmailCheck{Status: "unchecked"}, false, true, false},
		{"no contact, first, left-out category", EmailCheck{}, false, true, false},
		{"no good check, delivered, left-out category", EmailCheck{Status: "risky"}, true, true, false},
		{"good check, first, left-out category", EmailCheck{Status: "valid"}, false, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, IsUncheckedFirst(tc.check, tc.delivered, tc.leftOut))
		})
	}
}

func TestHasDelivery(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { v := now.Add(-d); return &v }
	old, recent := 4*24*time.Hour, 2*24*time.Hour

	assert.False(t, HasDelivery(nil, now), "nothing sent")
	assert.True(t, HasDelivery([]PriorSend{{SentAt: now.Add(-time.Hour), DeliveredAt: at(time.Minute)}}, now), "delivered_at")
	assert.True(t, HasDelivery([]PriorSend{{SentAt: now.Add(-time.Hour), DeliveredAt: at(time.Minute), Silent: true}}, now), "delivered through a silent integration too")
	assert.False(t, HasDelivery([]PriorSend{{SentAt: now.Add(-old)}}, now), "an integration that reports: no delivered_at, no delivery, however old")
	assert.True(t, HasDelivery([]PriorSend{{SentAt: now.Add(-old), Silent: true}}, now), "silent integration, more than 3 days ago")
	assert.False(t, HasDelivery([]PriorSend{{SentAt: now.Add(-recent), Silent: true}}, now), "silent integration, less than 3 days ago")
	assert.False(t, HasDelivery([]PriorSend{{SentAt: now.Add(-SilentDeliveryAfter), Silent: true}}, now), "exactly 3 days is not more than 3 days")
	assert.False(t, HasDelivery([]PriorSend{{SentAt: now.Add(-old), Silent: true, FailedAt: at(old)}}, now), "silent, failed")
	assert.False(t, HasDelivery([]PriorSend{{SentAt: now.Add(-old), Silent: true, BouncedAt: at(old)}}, now), "silent, bounced")
}

func TestUncheckedShareSkipCategories(t *testing.T) {
	t.Run("the default is Welcome, compared trimmed and without capitals", func(t *testing.T) {
		rules := DefaultSendingRules()
		assert.Equal(t, []string{"Welcome"}, rules.UncheckedShareSkipCategories)
		assert.True(t, rules.UncheckedShareLeavesOut("Welcome"))
		assert.True(t, rules.UncheckedShareLeavesOut("  welcome "))
		assert.True(t, rules.UncheckedShareLeavesOut("WELCOME"))
		assert.False(t, rules.UncheckedShareLeavesOut("Newsletter"))
		assert.False(t, rules.UncheckedShareLeavesOut(""), "a broadcast has no category")
	})
	t.Run("a stored document without the key runs on the default", func(t *testing.T) {
		var rules SendingRules
		require.NoError(t, json.Unmarshal([]byte(`{"bounce_stop_scope":"all"}`), &rules))
		assert.Equal(t, []string{"Welcome"}, rules.UncheckedShareSkipCategories)
	})
	t.Run("an empty list is allowed and stays empty", func(t *testing.T) {
		var rules SendingRules
		require.NoError(t, json.Unmarshal([]byte(`{"unchecked_share_skip_categories":[]}`), &rules))
		assert.Empty(t, rules.UncheckedShareSkipCategories)
		require.NoError(t, rules.Validate())
		assert.False(t, rules.UncheckedShareLeavesOut("Welcome"))
		settings := &WorkspaceSettings{SendingRules: &rules}
		effective := settings.EffectiveSendingRules()
		assert.NotNil(t, effective.UncheckedShareSkipCategories, "answered as a list")
		assert.Empty(t, effective.UncheckedShareSkipCategories)
		encoded, err := json.Marshal(effective)
		require.NoError(t, err)
		assert.Contains(t, string(encoded), `"unchecked_share_skip_categories":[]`)
	})
	t.Run("the list the owners name replaces the default", func(t *testing.T) {
		var rules SendingRules
		require.NoError(t, json.Unmarshal([]byte(`{"unchecked_share_skip_categories":["Onboarding"]}`), &rules))
		assert.True(t, rules.UncheckedShareLeavesOut("onboarding"))
		assert.False(t, rules.UncheckedShareLeavesOut("Welcome"))
	})
	t.Run("a blank entry is refused", func(t *testing.T) {
		rules := DefaultSendingRules()
		rules.UncheckedShareSkipCategories = []string{"Welcome", "  "}
		assert.ErrorContains(t, rules.Validate(), "unchecked_share_skip_categories")
	})
	t.Run("an update that leaves the rule out keeps the stored list", func(t *testing.T) {
		var req UpdateSendingRulesRequest
		require.NoError(t, json.Unmarshal([]byte(`{"workspace_id":"w","sending_rules":{"bounce_stop_scope":"all"}}`), &req))
		stored := DefaultSendingRules()
		stored.UncheckedShareSkipCategories = []string{}
		req.SendingRules.PreserveOmitted(stored)
		assert.Empty(t, req.SendingRules.UncheckedShareSkipCategories)
	})
}
