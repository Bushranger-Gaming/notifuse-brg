package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// While all marketing is paused every level answers "paused", with no end: a campaign and a sender whose
// own setting says never, at an hour no night pause holds.
func TestMarketingPause_HoldsWhateverAnyLevelSays(t *testing.T) {
	noon := time.Date(2026, 12, 13, 2, 0, 0, 0, time.UTC) // 12:00 in Brisbane
	own := map[NightPauseKey]NightPauseRow{
		{Kind: NightPauseKindAutomation, Ref: "welcome"}:  {Kind: NightPauseKindAutomation, Ref: "welcome", Mode: NightPauseModeNever},
		{Kind: NightPauseKindSender, Ref: "mail.example"}: {Kind: NightPauseKindSender, Ref: "mail.example", Mode: NightPauseModeNever},
	}
	ask := func(settings WorkspaceSettings) []NightPauseState {
		rule := settings.EffectiveSendingRules().NightPause
		return []NightPauseState{
			NightPauseInForce(noon, rule, own, NightPauseKindAutomation, "welcome", "mail.example"),
			NightPauseInForce(noon, rule, own, NightPauseKindBroadcast, "promo", "mail.example"),
			NightPauseInForce(noon, rule, own, NightPauseKindBroadcast, "promo", "other.example"),
			NightPauseInForce(noon, rule, nil, "", "", ""),
		}
	}
	rules := DefaultSendingRules()
	for _, state := range ask(WorkspaceSettings{SendingRules: &rules}) {
		assert.False(t, state.PausedNow)
	}
	rules.MarketingPause = &MarketingPause{On: true, Since: noon, By: "owner@example.test"}
	for _, state := range ask(WorkspaceSettings{SendingRules: &rules}) {
		assert.True(t, state.PausedNow)
		assert.Equal(t, NightPauseSourceAll, state.Source)
		assert.Nil(t, state.ResumesAt, "it ends when a person ends it")
	}
	rules.MarketingPause.On = false
	for _, state := range ask(WorkspaceSettings{SendingRules: &rules}) {
		assert.False(t, state.PausedNow)
	}
	assert.False(t, (&WorkspaceSettings{}).EffectiveSendingRules().MarketingPaused(), "nobody ever used it")
}

// Rules saved before the switch existed read as not paused, the flag the sending asks is never written, and
// a copy of the rules shares nothing.
func TestMarketingPause_InTheStoredRules(t *testing.T) {
	var old SendingRules
	require.NoError(t, json.Unmarshal([]byte(`{"night_pause": {"mode": "never"}}`), &old))
	assert.Nil(t, old.MarketingPause)
	encoded, err := json.Marshal(old)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "marketing_pause")

	var only SendingRules
	require.NoError(t, json.Unmarshal([]byte(`{"marketing_pause": {"on": true, "by": "a"}}`), &only))
	assert.Equal(t, DefaultSendingRules().NightPause, only.NightPause, "the other rules are the defaults")
	effective := (&WorkspaceSettings{SendingRules: &only}).EffectiveSendingRules()
	assert.True(t, effective.NightPause.AllPaused)
	encoded, err = json.Marshal(effective)
	require.NoError(t, err)
	assert.NotContains(t, strings.ToLower(string(encoded)), "allpaused")
	effective.MarketingPause.On = false
	assert.True(t, only.MarketingPause.On)
}

func TestSetMarketingPauseRequest_Validate(t *testing.T) {
	on := true
	for _, c := range []struct {
		name string
		req  SetMarketingPauseRequest
		bad  string
	}{
		{"fine", SetMarketingPauseRequest{WorkspaceID: "ws", On: &on, Reason: "  wrong price  "}, ""},
		{"no workspace", SetMarketingPauseRequest{On: &on}, "workspace_id is required"},
		{"a body without on must not resume", SetMarketingPauseRequest{WorkspaceID: "ws"}, "on is required"},
		{"two hundred characters", SetMarketingPauseRequest{WorkspaceID: "ws", On: &on, Reason: strings.Repeat("é", MarketingPauseReasonMax)}, ""},
		{"one more", SetMarketingPauseRequest{WorkspaceID: "ws", On: &on, Reason: strings.Repeat("é", MarketingPauseReasonMax+1)}, "too long"},
	} {
		err := c.req.Validate()
		if c.bad == "" {
			assert.NoError(t, err, c.name)
			continue
		}
		assert.ErrorContains(t, err, c.bad, c.name)
	}
	req := SetMarketingPauseRequest{WorkspaceID: "ws", On: &on, Reason: "  wrong price  "}
	require.NoError(t, req.Validate())
	assert.Equal(t, "wrong price", req.Reason)
}
