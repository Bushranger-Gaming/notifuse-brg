package domain

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// defaultSendingRulesJSON is the document the defaults encode to. It is the contract the CRM
// sync and the console read, so a default that moves must move here on purpose.
const defaultSendingRulesJSON = `{
	"deliverability_thresholds": {
		"complaint_amber_pct": 0.1,
		"complaint_red_pct": 0.3,
		"hard_bounce_amber_pct": 2,
		"hard_bounce_red_pct": 5
	},
	"bounce_alert": {"enabled": true, "rate_pct": 3, "min_sent": 200},
	"soft_bounce_rule": {"enabled": true, "count": 3, "window_days": 30},
	"signup_alert": {"enabled": true},
	"auto_slowdown": {"enabled": true, "trigger_421_pct": 3, "factor": 0.25, "duration_minutes": 60},
	"default_integration_throttle": {
		"rate_limit_per_minute": 6,
		"throttle": {
			"enabled": true,
			"per_destination": true,
			"max_per_window": 50,
			"window_seconds": 300,
			"spread_randomly": true,
			"group_limits": {"gmail": 15, "microsoft": 20, "yahoo": 10, "apple": 20, "other": 50}
		}
	}
}`

func TestDefaultSendingRules_AreTheAgreedNumbers(t *testing.T) {
	encoded, err := json.Marshal(DefaultSendingRules())
	require.NoError(t, err)
	assert.JSONEq(t, defaultSendingRulesJSON, string(encoded))
}

func TestDefaultSendingRules_ArePassedByValidate(t *testing.T) {
	rules := DefaultSendingRules()
	assert.NoError(t, rules.Validate())
}

func TestDefaultSendingRules_SharesNothingBetweenCalls(t *testing.T) {
	first := DefaultSendingRules()
	first.DefaultIntegrationThrottle.Throttle.GroupLimits[DestinationGroupGmail] = 999

	second := DefaultSendingRules()
	assert.Equal(t, 15, second.DefaultIntegrationThrottle.Throttle.GroupLimits[DestinationGroupGmail])
}

func TestSendingRules_Clone_SharesNothingWithTheOriginal(t *testing.T) {
	original := DefaultSendingRules()
	clone := original.Clone()
	clone.DefaultIntegrationThrottle.Throttle.GroupLimits[DestinationGroupYahoo] = 1
	clone.BounceAlert.RatePct = 50

	assert.Equal(t, 10, original.DefaultIntegrationThrottle.Throttle.GroupLimits[DestinationGroupYahoo])
	assert.Equal(t, 3.0, original.BounceAlert.RatePct)
}

func TestSendingRules_Unmarshal(t *testing.T) {
	t.Run("an empty document is the defaults", func(t *testing.T) {
		var rules SendingRules
		require.NoError(t, json.Unmarshal([]byte(`{}`), &rules))
		assert.Equal(t, DefaultSendingRules(), rules)
	})

	t.Run("null is the defaults", func(t *testing.T) {
		var rules SendingRules
		require.NoError(t, json.Unmarshal([]byte(`null`), &rules))
		assert.Equal(t, DefaultSendingRules(), rules)
	})

	t.Run("a field the document names is taken, the others keep their default", func(t *testing.T) {
		var rules SendingRules
		require.NoError(t, json.Unmarshal([]byte(`{
			"bounce_alert": {"rate_pct": 5},
			"signup_alert": {"enabled": false}
		}`), &rules))

		expected := DefaultSendingRules()
		expected.BounceAlert.RatePct = 5
		expected.SignupAlert.Enabled = false
		assert.Equal(t, expected, rules)
		assert.True(t, rules.BounceAlert.Enabled, "enabled was not named, so it is the default")
		assert.Equal(t, 200, rules.BounceAlert.MinSent)
	})

	t.Run("a field named false or zero is taken, not mistaken for absent", func(t *testing.T) {
		var rules SendingRules
		require.NoError(t, json.Unmarshal([]byte(`{"bounce_alert": {"enabled": false, "min_sent": 0}}`), &rules))
		assert.False(t, rules.BounceAlert.Enabled)
		assert.Equal(t, 0, rules.BounceAlert.MinSent)
	})

	t.Run("group limits named in the document replace the default ones whole", func(t *testing.T) {
		var rules SendingRules
		require.NoError(t, json.Unmarshal([]byte(`{
			"default_integration_throttle": {"throttle": {"group_limits": {"gmail": 7}}}
		}`), &rules))

		throttle := rules.DefaultIntegrationThrottle.Throttle
		assert.Equal(t, map[DestinationGroup]int{DestinationGroupGmail: 7}, throttle.GroupLimits)
		assert.Equal(t, 50, throttle.MaxPerWindow, "the rest of the block is still the default")
		assert.Equal(t, 6, rules.DefaultIntegrationThrottle.RateLimitPerMinute)
	})

	t.Run("a null group_limits clears them", func(t *testing.T) {
		var rules SendingRules
		require.NoError(t, json.Unmarshal([]byte(`{"default_integration_throttle": {"throttle": {"group_limits": null}}}`), &rules))
		assert.Empty(t, rules.DefaultIntegrationThrottle.Throttle.GroupLimits)
	})

	t.Run("group limits left out keep the defaults", func(t *testing.T) {
		var rules SendingRules
		require.NoError(t, json.Unmarshal([]byte(`{"default_integration_throttle": {"rate_limit_per_minute": 9}}`), &rules))
		assert.Equal(t, DefaultSendingRules().DefaultIntegrationThrottle.Throttle.GroupLimits, rules.DefaultIntegrationThrottle.Throttle.GroupLimits)
		assert.Equal(t, 9, rules.DefaultIntegrationThrottle.RateLimitPerMinute)
	})

	t.Run("a document that is not an object is refused", func(t *testing.T) {
		var rules SendingRules
		assert.Error(t, json.Unmarshal([]byte(`[1]`), &rules))
		assert.Error(t, json.Unmarshal([]byte(`{"bounce_alert": {"rate_pct": "high"}}`), &rules))
	})
}

func TestSendingRules_Validate(t *testing.T) {
	mutate := func(change func(r *SendingRules)) SendingRules {
		rules := DefaultSendingRules()
		change(&rules)
		return rules
	}

	tests := []struct {
		name    string
		rules   SendingRules
		wantErr string
	}{
		{"defaults", DefaultSendingRules(), ""},

		{"complaint amber zero", mutate(func(r *SendingRules) { r.DeliverabilityThresholds.ComplaintAmberPct = 0 }),
			"deliverability_thresholds: complaint_amber_pct must be greater than 0"},
		{"complaint amber negative", mutate(func(r *SendingRules) { r.DeliverabilityThresholds.ComplaintAmberPct = -1 }),
			"deliverability_thresholds: complaint_amber_pct must be greater than 0"},
		{"complaint red equal to amber", mutate(func(r *SendingRules) { r.DeliverabilityThresholds.ComplaintRedPct = 0.1 }),
			"deliverability_thresholds: complaint_red_pct must be greater than complaint_amber_pct"},
		{"complaint red below amber", mutate(func(r *SendingRules) { r.DeliverabilityThresholds.ComplaintRedPct = 0.05 }),
			"deliverability_thresholds: complaint_red_pct must be greater than complaint_amber_pct"},
		{"complaint red above 100", mutate(func(r *SendingRules) { r.DeliverabilityThresholds.ComplaintRedPct = 100.5 }),
			"deliverability_thresholds: complaint_red_pct must be at most 100"},
		{"complaint red exactly 100", mutate(func(r *SendingRules) { r.DeliverabilityThresholds.ComplaintRedPct = 100 }), ""},
		{"hard bounce amber zero", mutate(func(r *SendingRules) { r.DeliverabilityThresholds.HardBounceAmberPct = 0 }),
			"deliverability_thresholds: hard_bounce_amber_pct must be greater than 0"},
		{"hard bounce red below amber", mutate(func(r *SendingRules) { r.DeliverabilityThresholds.HardBounceRedPct = 1 }),
			"deliverability_thresholds: hard_bounce_red_pct must be greater than hard_bounce_amber_pct"},
		{"hard bounce red above 100", mutate(func(r *SendingRules) { r.DeliverabilityThresholds.HardBounceRedPct = 101 }),
			"deliverability_thresholds: hard_bounce_red_pct must be at most 100"},

		{"bounce alert rate zero", mutate(func(r *SendingRules) { r.BounceAlert.RatePct = 0 }),
			"bounce_alert: rate_pct must be greater than 0 and at most 100"},
		{"bounce alert rate above 100", mutate(func(r *SendingRules) { r.BounceAlert.RatePct = 101 }),
			"bounce_alert: rate_pct must be greater than 0 and at most 100"},
		{"bounce alert min sent zero", mutate(func(r *SendingRules) { r.BounceAlert.MinSent = 0 }),
			"bounce_alert: min_sent must be a whole number between 1 and 10000000"},
		{"bounce alert checked while switched off", mutate(func(r *SendingRules) {
			r.BounceAlert.Enabled = false
			r.BounceAlert.RatePct = 0
		}), "bounce_alert: rate_pct must be greater than 0 and at most 100"},

		{"soft bounce count zero", mutate(func(r *SendingRules) { r.SoftBounceRule.Count = 0 }),
			"soft_bounce_rule: count must be a whole number between 1 and 100"},
		{"soft bounce window too long", mutate(func(r *SendingRules) { r.SoftBounceRule.WindowDays = 366 }),
			"soft_bounce_rule: window_days must be a whole number between 1 and 365"},

		{"slowdown trigger zero", mutate(func(r *SendingRules) { r.AutoSlowdown.Trigger421Pct = 0 }),
			"auto_slowdown: trigger_421_pct must be greater than 0 and at most 100"},
		{"slowdown factor below what the API takes", mutate(func(r *SendingRules) { r.AutoSlowdown.Factor = 0.01 }),
			"auto_slowdown: factor must be between 0.05 and 1"},
		{"slowdown factor above 1", mutate(func(r *SendingRules) { r.AutoSlowdown.Factor = 1.5 }),
			"auto_slowdown: factor must be between 0.05 and 1"},
		{"slowdown factor of exactly 1", mutate(func(r *SendingRules) { r.AutoSlowdown.Factor = 1 }), ""},
		{"slowdown longer than a day", mutate(func(r *SendingRules) { r.AutoSlowdown.DurationMinutes = 1441 }),
			"auto_slowdown: duration_minutes must be a whole number between 1 and 1440"},
		{"slowdown of a day", mutate(func(r *SendingRules) { r.AutoSlowdown.DurationMinutes = 1440 }), ""},

		{"default rate zero", mutate(func(r *SendingRules) { r.DefaultIntegrationThrottle.RateLimitPerMinute = 0 }),
			"default_integration_throttle: rate_limit_per_minute must be at least 1"},
		{"default throttle max zero while on", mutate(func(r *SendingRules) { r.DefaultIntegrationThrottle.Throttle.MaxPerWindow = 0 }),
			"default_integration_throttle: throttle: max_per_window must be at least 1"},
		{"default throttle window not offered", mutate(func(r *SendingRules) { r.DefaultIntegrationThrottle.Throttle.WindowSeconds = 120 }),
			"default_integration_throttle: throttle: window_seconds must be one of 60, 300, 900, 3600"},
		{"default throttle group limit zero", mutate(func(r *SendingRules) {
			r.DefaultIntegrationThrottle.Throttle.GroupLimits[DestinationGroupApple] = 0
		}), "default_integration_throttle: throttle: group_limits for apple must be at least 1"},
		{"default throttle unknown group", mutate(func(r *SendingRules) {
			r.DefaultIntegrationThrottle.Throttle.GroupLimits["aol"] = 5
		}), `default_integration_throttle: throttle: group_limits names an unknown group "aol": use gmail, microsoft, yahoo, apple or other`},
		{"default throttle off needs no numbers", mutate(func(r *SendingRules) {
			r.DefaultIntegrationThrottle.Throttle.Enabled = false
			r.DefaultIntegrationThrottle.Throttle.MaxPerWindow = 0
			r.DefaultIntegrationThrottle.Throttle.WindowSeconds = 0
		}), ""},
		{"default throttle off still refuses a bad group limit", mutate(func(r *SendingRules) {
			r.DefaultIntegrationThrottle.Throttle.Enabled = false
			r.DefaultIntegrationThrottle.Throttle.GroupLimits[DestinationGroupGmail] = -3
		}), "default_integration_throttle: throttle: group_limits for gmail must be at least 1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.rules.Validate()
			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Equal(t, tt.wantErr, err.Error())
		})
	}
}

func TestWorkspaceSettings_EffectiveSendingRules(t *testing.T) {
	t.Run("a workspace that never saved them runs on the defaults", func(t *testing.T) {
		settings := WorkspaceSettings{}
		assert.Equal(t, DefaultSendingRules(), settings.EffectiveSendingRules())
	})

	t.Run("a nil settings pointer runs on the defaults", func(t *testing.T) {
		var settings *WorkspaceSettings
		assert.Equal(t, DefaultSendingRules(), settings.EffectiveSendingRules())
	})

	t.Run("stored settings with no sending_rules key are the defaults", func(t *testing.T) {
		var settings WorkspaceSettings
		require.NoError(t, json.Unmarshal([]byte(`{"timezone": "UTC"}`), &settings))
		assert.Nil(t, settings.SendingRules)
		assert.Equal(t, DefaultSendingRules(), settings.EffectiveSendingRules())
	})

	t.Run("stored rules that lack a field read that field as its default", func(t *testing.T) {
		var settings WorkspaceSettings
		require.NoError(t, json.Unmarshal([]byte(`{"timezone": "UTC", "sending_rules": {"signup_alert": {"enabled": false}}}`), &settings))

		effective := settings.EffectiveSendingRules()
		expected := DefaultSendingRules()
		expected.SignupAlert.Enabled = false
		assert.Equal(t, expected, effective)
	})

	t.Run("the result is a copy", func(t *testing.T) {
		saved := DefaultSendingRules()
		saved.DefaultIntegrationThrottle.Throttle.GroupLimits[DestinationGroupGmail] = 11
		settings := WorkspaceSettings{SendingRules: &saved}

		effective := settings.EffectiveSendingRules()
		effective.DefaultIntegrationThrottle.Throttle.GroupLimits[DestinationGroupGmail] = 99
		effective.BounceAlert.RatePct = 42

		assert.Equal(t, 11, settings.SendingRules.DefaultIntegrationThrottle.Throttle.GroupLimits[DestinationGroupGmail])
		assert.Equal(t, 3.0, settings.SendingRules.BounceAlert.RatePct)
	})

	t.Run("saved rules survive the JSON the settings are stored as", func(t *testing.T) {
		saved := DefaultSendingRules()
		saved.BounceAlert.MinSent = 500
		saved.DefaultIntegrationThrottle.Throttle.GroupLimits = map[DestinationGroup]int{DestinationGroupOther: 5}
		stored, err := json.Marshal(WorkspaceSettings{Timezone: "UTC", SendingRules: &saved})
		require.NoError(t, err)

		var loaded WorkspaceSettings
		require.NoError(t, json.Unmarshal(stored, &loaded))
		assert.Equal(t, saved, loaded.EffectiveSendingRules())
	})

	t.Run("a workspace with no rules stores no key", func(t *testing.T) {
		stored, err := json.Marshal(WorkspaceSettings{Timezone: "UTC"})
		require.NoError(t, err)
		assert.NotContains(t, string(stored), "sending_rules")
	})
}

func TestUpdateSendingRulesRequest_Validate(t *testing.T) {
	valid := DefaultSendingRules()

	t.Run("needs a workspace", func(t *testing.T) {
		err := (&UpdateSendingRulesRequest{SendingRules: &valid}).Validate()
		require.Error(t, err)
		assert.Equal(t, "workspace_id is required", err.Error())
	})

	t.Run("needs the rules", func(t *testing.T) {
		var req UpdateSendingRulesRequest
		require.NoError(t, json.Unmarshal([]byte(`{"workspace_id": "ws1"}`), &req))
		err := req.Validate()
		require.Error(t, err)
		assert.Equal(t, "sending_rules is required", err.Error())
	})

	t.Run("refuses rules that cannot work", func(t *testing.T) {
		var req UpdateSendingRulesRequest
		require.NoError(t, json.Unmarshal([]byte(`{
			"workspace_id": "ws1",
			"sending_rules": {"deliverability_thresholds": {"complaint_amber_pct": 0.5, "complaint_red_pct": 0.2}}
		}`), &req))
		err := req.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "complaint_red_pct must be greater than complaint_amber_pct")
	})

	t.Run("a partial document is the defaults plus what it names", func(t *testing.T) {
		var req UpdateSendingRulesRequest
		require.NoError(t, json.Unmarshal([]byte(`{"workspace_id": "ws1", "sending_rules": {"bounce_alert": {"rate_pct": 4}}}`), &req))
		require.NoError(t, req.Validate())
		assert.Equal(t, 4.0, req.SendingRules.BounceAlert.RatePct)
		assert.Equal(t, 200, req.SendingRules.BounceAlert.MinSent)
	})
}

func TestApplyDefaultThrottleRequest_Validate(t *testing.T) {
	assert.Error(t, (&ApplyDefaultThrottleRequest{}).Validate())
	assert.NoError(t, (&ApplyDefaultThrottleRequest{WorkspaceID: "ws1"}).Validate())
}

func TestEmailProvider_InheritSendingDefaults(t *testing.T) {
	defaults := DefaultSendingRules().DefaultIntegrationThrottle

	t.Run("a provider that left both out takes both", func(t *testing.T) {
		provider := EmailProvider{Kind: EmailProviderKindSMTP}
		provider.InheritSendingDefaults(defaults)

		assert.Equal(t, 6, provider.RateLimitPerMinute)
		require.NotNil(t, provider.Throttle)
		assert.Equal(t, defaults.Throttle, *provider.Throttle)
	})

	t.Run("what the request named stays", func(t *testing.T) {
		own := &ThrottleSettings{Enabled: true, PerDestination: false, MaxPerWindow: 7, WindowSeconds: 60}
		provider := EmailProvider{Kind: EmailProviderKindSMTP, RateLimitPerMinute: 40, Throttle: own}
		provider.InheritSendingDefaults(defaults)

		assert.Equal(t, 40, provider.RateLimitPerMinute)
		assert.Same(t, own, provider.Throttle)
		assert.Equal(t, 7, provider.Throttle.MaxPerWindow)
	})

	t.Run("a throttle named as off is not switched on", func(t *testing.T) {
		provider := EmailProvider{Kind: EmailProviderKindSMTP, RateLimitPerMinute: 25, Throttle: &ThrottleSettings{Enabled: false}}
		provider.InheritSendingDefaults(defaults)

		assert.False(t, provider.Throttle.Enabled)
	})

	t.Run("a rate named but no throttle takes the throttle only", func(t *testing.T) {
		provider := EmailProvider{Kind: EmailProviderKindSMTP, RateLimitPerMinute: 25}
		provider.InheritSendingDefaults(defaults)

		assert.Equal(t, 25, provider.RateLimitPerMinute)
		require.NotNil(t, provider.Throttle)
		assert.True(t, provider.Throttle.Enabled)
	})

	t.Run("an integration with no provider kind is not configured and stays empty", func(t *testing.T) {
		provider := EmailProvider{}
		provider.InheritSendingDefaults(defaults)

		assert.Zero(t, provider.RateLimitPerMinute)
		assert.Nil(t, provider.Throttle)
	})

	t.Run("each integration gets a block of its own", func(t *testing.T) {
		first := EmailProvider{Kind: EmailProviderKindSMTP}
		second := EmailProvider{Kind: EmailProviderKindSMTP}
		first.InheritSendingDefaults(defaults)
		second.InheritSendingDefaults(defaults)

		first.Throttle.GroupLimits[DestinationGroupGmail] = 1
		first.Throttle.MaxPerWindow = 2

		assert.Equal(t, 15, second.Throttle.GroupLimits[DestinationGroupGmail])
		assert.Equal(t, 50, second.Throttle.MaxPerWindow)
		assert.Equal(t, 15, defaults.Throttle.GroupLimits[DestinationGroupGmail])
	})
}

func TestCreateIntegrationRequest_Validate_RateLimitLeftOut(t *testing.T) {
	provider := func(rate int) EmailProvider {
		return EmailProvider{
			Kind:               EmailProviderKindSMTP,
			RateLimitPerMinute: rate,
			SMTP:               &SMTPSettings{Host: "smtp.example.com", Port: 587, Username: "u", Password: "p", UseTLS: true},
			Senders:            []EmailSender{NewEmailSender("from@example.com", "Sender")},
		}
	}
	request := func(rate int) *CreateIntegrationRequest {
		return &CreateIntegrationRequest{WorkspaceID: "ws1", Name: "SMTP", Type: IntegrationTypeEmail, Provider: provider(rate)}
	}

	assert.NoError(t, request(0).Validate("passphrase"), "no rate limit means the workspace default")
	assert.NoError(t, request(25).Validate("passphrase"))

	err := request(-5).Validate("passphrase")
	require.Error(t, err, "a rate that was named and cannot work is still refused")
	assert.Contains(t, err.Error(), "rate limit per minute")

	// Everything else about the provider is still checked when the rate is left out.
	missingSender := request(0)
	missingSender.Provider.Senders = nil
	err = missingSender.Validate("passphrase")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at least one sender")

	badThrottle := request(0)
	badThrottle.Provider.Throttle = &ThrottleSettings{Enabled: true, MaxPerWindow: 0, WindowSeconds: 300}
	err = badThrottle.Validate("passphrase")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "max_per_window")
}

func TestWorkspace_ApplyDefaultIntegrationThrottle(t *testing.T) {
	defaults := DefaultSendingRules().DefaultIntegrationThrottle
	future := time.Date(2999, 1, 1, 0, 0, 0, 0, time.UTC)
	slowdown := DestinationSlowdown{Group: DestinationGroupGmail, Factor: 0.5, Until: future, Reason: "421"}

	email := func(id string, rate int, throttle *ThrottleSettings, slowdowns ...DestinationSlowdown) Integration {
		return Integration{
			ID: id, Name: id, Type: IntegrationTypeEmail,
			EmailProvider: EmailProvider{
				Kind:                 EmailProviderKindSMTP,
				SMTP:                 &SMTPSettings{Host: "smtp.example.com", Port: 587},
				Senders:              []EmailSender{{ID: "s-" + id, Email: id + "@example.com", Name: id, IsDefault: true}},
				RateLimitPerMinute:   rate,
				Throttle:             throttle,
				DestinationSlowdowns: slowdowns,
			},
		}
	}

	t.Run("every email integration takes the default pace and nothing else of it changes", func(t *testing.T) {
		workspace := &Workspace{Integrations: Integrations{
			email("a", 25, nil, slowdown),
			email("b", 100, &ThrottleSettings{Enabled: true, MaxPerWindow: 3, WindowSeconds: 60}),
		}}

		changed := workspace.ApplyDefaultIntegrationThrottle(defaults)

		assert.Equal(t, []string{"a", "b"}, changed)
		for _, integration := range workspace.Integrations {
			assert.Equal(t, 6, integration.EmailProvider.RateLimitPerMinute, integration.ID)
			require.NotNil(t, integration.EmailProvider.Throttle, integration.ID)
			assert.Equal(t, defaults.Throttle, *integration.EmailProvider.Throttle, integration.ID)
			assert.Equal(t, EmailProviderKindSMTP, integration.EmailProvider.Kind)
			assert.Equal(t, "smtp.example.com", integration.EmailProvider.SMTP.Host)
			require.Len(t, integration.EmailProvider.Senders, 1)
			assert.Equal(t, "s-"+integration.ID, integration.EmailProvider.Senders[0].ID)
		}
		assert.Equal(t, []DestinationSlowdown{slowdown}, workspace.Integrations[0].EmailProvider.DestinationSlowdowns,
			"the slowdowns of an integration are not this action's to touch")
	})

	t.Run("integrations that are not email are left alone", func(t *testing.T) {
		llm := Integration{ID: "llm", Name: "LLM", Type: IntegrationTypeLLM}
		workspace := &Workspace{Integrations: Integrations{llm, email("a", 25, nil)}}

		changed := workspace.ApplyDefaultIntegrationThrottle(defaults)

		assert.Equal(t, []string{"a"}, changed)
		assert.Equal(t, llm, workspace.Integrations[0])
		assert.Equal(t, 1, workspace.CountEmailIntegrations())
	})

	t.Run("an email integration that is not configured is left alone", func(t *testing.T) {
		blank := Integration{ID: "blank", Name: "blank", Type: IntegrationTypeEmail}
		workspace := &Workspace{Integrations: Integrations{blank}}

		assert.Empty(t, workspace.ApplyDefaultIntegrationThrottle(defaults))
		assert.Zero(t, workspace.Integrations[0].EmailProvider.RateLimitPerMinute)
		assert.Zero(t, workspace.CountEmailIntegrations())
	})

	t.Run("an integration that already has the default pace is not reported as changed", func(t *testing.T) {
		own := cloneThrottle(defaults.Throttle)
		workspace := &Workspace{Integrations: Integrations{email("same", 6, &own), email("other", 25, nil)}}

		changed := workspace.ApplyDefaultIntegrationThrottle(defaults)

		assert.Equal(t, []string{"other"}, changed)
		assert.Equal(t, 2, workspace.CountEmailIntegrations())
	})

	t.Run("applying twice changes nothing the second time", func(t *testing.T) {
		workspace := &Workspace{Integrations: Integrations{email("a", 25, nil)}}
		require.Equal(t, []string{"a"}, workspace.ApplyDefaultIntegrationThrottle(defaults))
		assert.Empty(t, workspace.ApplyDefaultIntegrationThrottle(defaults))
	})

	t.Run("a workspace with no integrations changes nothing", func(t *testing.T) {
		workspace := &Workspace{}
		changed := workspace.ApplyDefaultIntegrationThrottle(defaults)
		assert.NotNil(t, changed, "an empty list, so it encodes as [] and not null")
		assert.Empty(t, changed)
	})

	t.Run("each integration gets a block of its own", func(t *testing.T) {
		workspace := &Workspace{Integrations: Integrations{email("a", 25, nil), email("b", 25, nil)}}
		workspace.ApplyDefaultIntegrationThrottle(defaults)

		workspace.Integrations[0].EmailProvider.Throttle.GroupLimits[DestinationGroupGmail] = 1

		assert.Equal(t, 15, workspace.Integrations[1].EmailProvider.Throttle.GroupLimits[DestinationGroupGmail])
		assert.Equal(t, 15, defaults.Throttle.GroupLimits[DestinationGroupGmail])
	})

	t.Run("an empty and an absent group limit map are the same block", func(t *testing.T) {
		bare := defaults
		bare.Throttle.GroupLimits = nil
		stored := cloneThrottle(bare.Throttle)
		stored.GroupLimits = map[DestinationGroup]int{}
		workspace := &Workspace{Integrations: Integrations{email("a", 6, &stored)}}

		assert.Empty(t, workspace.ApplyDefaultIntegrationThrottle(bare))
	})
}
