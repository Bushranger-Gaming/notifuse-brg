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
	"soft_bounce_rule": {"enabled": true, "count": 5, "window_days": 30},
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
	},
	"send_time_eligibility": {"enabled": false},
	"sending_day_reset_utc": "00:00"
}`

func TestDefaultSendingRules_AreTheAgreedNumbers(t *testing.T) {
	encoded, err := json.Marshal(DefaultSendingRules())
	require.NoError(t, err)
	assert.JSONEq(t, defaultSendingRulesJSON, string(encoded))
}

// The soft-bounce count has always been five where nothing said otherwise, and the default of the
// rule says five too, so that nothing changes silently: a workspace that saved its sending rules
// without touching the soft bounce rule runs on five, whatever else the document says, and so does
// one that saved only part of the rule. An owner lowers it on purpose, in the console.
func TestDefaultSendingRules_SoftBounceCountIsFiveAndASavedDocumentThatLeavesItOutKeepsIt(t *testing.T) {
	assert.Equal(t, 5, DefaultSendingRules().SoftBounceRule.Count)
	assert.Equal(t, DefaultSoftBounceThreshold, DefaultSendingRules().SoftBounceRule.Count,
		"one number: the counter's fallback and the rule's default")

	for name, saved := range map[string]string{
		"a document that never names the rule":    `{"signup_alert": {"enabled": false}}`,
		"a document that names only the window":   `{"soft_bounce_rule": {"window_days": 7}}`,
		"a document that names only the switch":   `{"soft_bounce_rule": {"enabled": true}}`,
		"a document of the other sections, saved": `{"bounce_alert": {"enabled": true, "rate_pct": 4, "min_sent": 300}}`,
	} {
		t.Run(name, func(t *testing.T) {
			var rules SendingRules
			require.NoError(t, json.Unmarshal([]byte(saved), &rules))
			assert.Equal(t, 5, rules.SoftBounceRule.Count)
			assert.NoError(t, rules.Validate())
		})
	}

	t.Run("an owner who lowered it keeps what was saved", func(t *testing.T) {
		var rules SendingRules
		require.NoError(t, json.Unmarshal([]byte(`{"soft_bounce_rule": {"enabled": true, "count": 3, "window_days": 30}}`), &rules))
		assert.Equal(t, 3, rules.SoftBounceRule.Count)
	})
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
		{"default throttle off is still checked: max zero", mutate(func(r *SendingRules) {
			r.DefaultIntegrationThrottle.Throttle.Enabled = false
			r.DefaultIntegrationThrottle.Throttle.MaxPerWindow = 0
		}), "default_integration_throttle: throttle: max_per_window must be at least 1"},
		{"default throttle off is still checked: max negative", mutate(func(r *SendingRules) {
			r.DefaultIntegrationThrottle.Throttle.Enabled = false
			r.DefaultIntegrationThrottle.Throttle.MaxPerWindow = -5
		}), "default_integration_throttle: throttle: max_per_window must be at least 1"},
		{"default throttle off is still checked: window zero", mutate(func(r *SendingRules) {
			r.DefaultIntegrationThrottle.Throttle.Enabled = false
			r.DefaultIntegrationThrottle.Throttle.WindowSeconds = 0
		}), "default_integration_throttle: throttle: window_seconds must be one of 60, 300, 900, 3600"},
		{"default throttle off is still checked: window not offered", mutate(func(r *SendingRules) {
			r.DefaultIntegrationThrottle.Throttle.Enabled = false
			r.DefaultIntegrationThrottle.Throttle.WindowSeconds = 999
		}), "default_integration_throttle: throttle: window_seconds must be one of 60, 300, 900, 3600"},
		{"default throttle off with good numbers", mutate(func(r *SendingRules) {
			r.DefaultIntegrationThrottle.Throttle.Enabled = false
		}), ""},
		{"default throttle not per destination still checks the limits it keeps", mutate(func(r *SendingRules) {
			r.DefaultIntegrationThrottle.Throttle.PerDestination = false
			r.DefaultIntegrationThrottle.Throttle.GroupLimits[DestinationGroupOther] = 0
		}), "default_integration_throttle: throttle: group_limits for other must be at least 1"},
		{"default throttle off still refuses a bad group limit", mutate(func(r *SendingRules) {
			r.DefaultIntegrationThrottle.Throttle.Enabled = false
			r.DefaultIntegrationThrottle.Throttle.GroupLimits[DestinationGroupGmail] = -3
		}), "default_integration_throttle: throttle: group_limits for gmail must be at least 1"},

		{"send-time eligibility on with its checks", mutate(func(r *SendingRules) {
			r.SendTimeEligibility = SendTimeEligibilityRule{
				Enabled: true,
				Sources: []EmailQueueSourceType{EmailQueueSourceBroadcast, EmailQueueSourceAutomation},
				Rules: []SendTimeEligibilityCheck{
					{Field: "custom_string_3", BlockIfEquals: []string{"true"}},
					{Field: "custom_string_4", RequireEquals: []string{"true"}},
				},
			}
		}), ""},
		{"send-time eligibility off still checked: a field the model has not", mutate(func(r *SendingRules) {
			r.SendTimeEligibility.Rules = []SendTimeEligibilityCheck{{Field: "country", BlockIfEquals: []string{"X"}}}
		}), `send_time_eligibility: rules[0].field: "country" is not a custom field of the contact model`},
		{"send-time eligibility off still checked: neither predicate", mutate(func(r *SendingRules) {
			r.SendTimeEligibility.Rules = []SendTimeEligibilityCheck{{Field: "custom_string_3"}}
		}), "send_time_eligibility: rules[0]: exactly one of block_if_equals and require_equals is required"},
		{"send-time eligibility off still checked: both predicates", mutate(func(r *SendingRules) {
			r.SendTimeEligibility.Rules = []SendTimeEligibilityCheck{{
				Field:         "custom_string_3",
				BlockIfEquals: []string{"true"},
				RequireEquals: []string{"false"},
			}}
		}), "send_time_eligibility: rules[0]: exactly one of block_if_equals and require_equals is required"},
		{"send-time eligibility off still checked: a value that is only whitespace", mutate(func(r *SendingRules) {
			r.SendTimeEligibility.Rules = []SendTimeEligibilityCheck{{Field: "custom_string_3", BlockIfEquals: []string{"  "}}}
		}), "send_time_eligibility: rules[0]: a value that is only whitespace matches nothing; entry 0"},
		{"send-time eligibility off still checked: a transactional source is refused", mutate(func(r *SendingRules) {
			r.SendTimeEligibility.Sources = []EmailQueueSourceType{"transactional"}
		}), `send_time_eligibility: sources[0]: only broadcast and automation mail may be checked, not "transactional"`},
		{"send-time eligibility on with no checks", mutate(func(r *SendingRules) {
			r.SendTimeEligibility.Enabled = true
			r.SendTimeEligibility.Sources = []EmailQueueSourceType{EmailQueueSourceBroadcast}
		}), "send_time_eligibility: at least one rule is required while the block is enabled"},
		{"send-time eligibility on with no sources", mutate(func(r *SendingRules) {
			r.SendTimeEligibility.Enabled = true
			r.SendTimeEligibility.Rules = []SendTimeEligibilityCheck{{Field: "custom_string_3", BlockIfEquals: []string{"true"}}}
		}), "send_time_eligibility: at least one source is required while the block is enabled"},
		{"send-time eligibility checks the same field twice", mutate(func(r *SendingRules) {
			r.SendTimeEligibility.Rules = []SendTimeEligibilityCheck{
				{Field: "custom_string_3", BlockIfEquals: []string{"true"}},
				{Field: "custom_string_3", RequireEquals: []string{"false"}},
			}
		}), `send_time_eligibility: rules[1].field: "custom_string_3" is checked twice; the first check already answers it`},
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

	t.Run("a provider that names no pace at all takes the default one", func(t *testing.T) {
		provider := EmailProvider{Kind: EmailProviderKindSMTP}
		provider.InheritSendingDefaults(defaults)

		assert.Equal(t, 6, provider.RateLimitPerMinute)
		require.NotNil(t, provider.Throttle)
		assert.Equal(t, defaults.Throttle, *provider.Throttle)
	})

	t.Run("a rate limit with no throttle block keeps throttling off, as it did before the rules existed", func(t *testing.T) {
		provider := EmailProvider{Kind: EmailProviderKindSMTP, RateLimitPerMinute: 60}
		provider.InheritSendingDefaults(defaults)

		assert.Equal(t, 60, provider.RateLimitPerMinute)
		assert.Nil(t, provider.Throttle, "an API client that sends a rate and no block means no throttle")
	})

	t.Run("a throttle block with no rate limit is left as sent, so it stays refused", func(t *testing.T) {
		own := &ThrottleSettings{Enabled: true, PerDestination: true, MaxPerWindow: 7, WindowSeconds: 60}
		provider := EmailProvider{Kind: EmailProviderKindSMTP, Throttle: own}
		provider.InheritSendingDefaults(defaults)

		assert.Zero(t, provider.RateLimitPerMinute, "a rate is not made up around a throttle the request named")
		assert.Same(t, own, provider.Throttle)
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

func TestCreateIntegrationRequest_Validate_NoPaceNamed(t *testing.T) {
	provider := func(rate int, throttle *ThrottleSettings) EmailProvider {
		return EmailProvider{
			Kind:               EmailProviderKindSMTP,
			RateLimitPerMinute: rate,
			Throttle:           throttle,
			SMTP:               &SMTPSettings{Host: "smtp.example.com", Port: 587, Username: "u", Password: "p", UseTLS: true},
			Senders:            []EmailSender{NewEmailSender("from@example.com", "Sender")},
		}
	}
	request := func(rate int, throttle *ThrottleSettings) *CreateIntegrationRequest {
		return &CreateIntegrationRequest{WorkspaceID: "ws1", Name: "SMTP", Type: IntegrationTypeEmail, Provider: provider(rate, throttle)}
	}
	good := &ThrottleSettings{Enabled: true, PerDestination: true, MaxPerWindow: 10, WindowSeconds: 300}

	assert.NoError(t, request(0, nil).Validate("passphrase"), "no rate and no throttle means the workspace default")
	assert.NoError(t, request(25, nil).Validate("passphrase"))
	assert.NoError(t, request(25, good).Validate("passphrase"))

	err := request(0, good).Validate("passphrase")
	require.Error(t, err, "a throttle without a rate limit is refused as it always was")
	assert.Contains(t, err.Error(), "rate limit per minute")

	err = request(-5, nil).Validate("passphrase")
	require.Error(t, err, "a rate that was named and cannot work is still refused")
	assert.Contains(t, err.Error(), "rate limit per minute")

	// Everything else about the provider is still checked when no pace is named.
	missingSender := request(0, nil)
	missingSender.Provider.Senders = nil
	err = missingSender.Validate("passphrase")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at least one sender")

	err = request(25, &ThrottleSettings{Enabled: true, MaxPerWindow: 0, WindowSeconds: 300}).Validate("passphrase")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "max_per_window")
}

// The default throttle is saved inside the workspace settings, which are marshalled with the
// group_limits key left out when no group has a limit. For an integration that is right. For the
// rules it would not be: a document with no key reads as "the default limits", so an owner who
// cleared the limits would get the defaults' five back on the next read.
func TestDefaultIntegrationThrottle_EmptyGroupLimitsSurviveTheStoredJSON(t *testing.T) {
	reload := func(t *testing.T, rules SendingRules) SendingRules {
		t.Helper()
		stored, err := json.Marshal(WorkspaceSettings{Timezone: "UTC", SendingRules: &rules})
		require.NoError(t, err)
		var loaded WorkspaceSettings
		require.NoError(t, json.Unmarshal(stored, &loaded))
		return loaded.EffectiveSendingRules()
	}

	for name, limits := range map[string]map[DestinationGroup]int{
		"an empty map": {},
		"no map":       nil,
	} {
		t.Run(name+" is still empty after a save and a reload", func(t *testing.T) {
			rules := DefaultSendingRules()
			rules.DefaultIntegrationThrottle.Throttle.MaxPerWindow = 100
			rules.DefaultIntegrationThrottle.Throttle.GroupLimits = limits

			loaded := reload(t, rules)

			assert.Empty(t, loaded.DefaultIntegrationThrottle.Throttle.GroupLimits,
				"the five default limits must not come back")
			assert.Equal(t, 100, loaded.DefaultIntegrationThrottle.Throttle.MaxPerWindow)
			assert.NoError(t, loaded.Validate())
		})
	}

	t.Run("the key is written whatever the map holds", func(t *testing.T) {
		rules := DefaultSendingRules()
		rules.DefaultIntegrationThrottle.Throttle.GroupLimits = nil
		stored, err := json.Marshal(rules)
		require.NoError(t, err)
		assert.Contains(t, string(stored), `"group_limits":{}`)
	})

	t.Run("applying the reloaded rules gives an integration no limit per group", func(t *testing.T) {
		rules := DefaultSendingRules()
		rules.DefaultIntegrationThrottle.Throttle.GroupLimits = map[DestinationGroup]int{}
		loaded := reload(t, rules)

		throttle := loaded.DefaultIntegrationThrottle.NewThrottle()
		written, err := json.Marshal(throttle)
		require.NoError(t, err)

		assert.NotContains(t, string(written), "group_limits")
		assert.Equal(t, 50, throttle.LimitFor(DestinationGroupGmail), "every group takes max_per_window")
	})

	t.Run("limits that were saved still come back as saved", func(t *testing.T) {
		rules := DefaultSendingRules()
		rules.DefaultIntegrationThrottle.Throttle.GroupLimits = map[DestinationGroup]int{DestinationGroupGmail: 7}

		loaded := reload(t, rules)

		assert.Equal(t, map[DestinationGroup]int{DestinationGroupGmail: 7}, loaded.DefaultIntegrationThrottle.Throttle.GroupLimits)
	})

	t.Run("an integration's own throttle block is not touched: it still drops an empty map", func(t *testing.T) {
		stored, err := json.Marshal(ThrottleSettings{Enabled: true, MaxPerWindow: 5, WindowSeconds: 60, GroupLimits: map[DestinationGroup]int{}})
		require.NoError(t, err)
		assert.NotContains(t, string(stored), "group_limits")
	})
}

func TestDefaultIntegrationThrottle_Matches(t *testing.T) {
	defaults := DefaultSendingRules().DefaultIntegrationThrottle
	same := defaults.NewThrottle()

	assert.True(t, defaults.Matches(6, &same))
	assert.False(t, defaults.Matches(7, &same), "another rate")
	assert.False(t, defaults.Matches(6, nil), "an absent block reads as off")

	other := defaults.NewThrottle()
	other.MaxPerWindow++
	assert.False(t, defaults.Matches(6, &other))

	// An empty group limit map and an absent one are the same block: both are stored as no key.
	bare := defaults
	bare.Throttle.GroupLimits = nil
	empty := bare.NewThrottle()
	empty.GroupLimits = map[DestinationGroup]int{}
	assert.True(t, bare.Matches(6, &empty))
}

func TestDefaultIntegrationThrottle_NewThrottleSharesNothing(t *testing.T) {
	defaults := DefaultSendingRules().DefaultIntegrationThrottle
	first := defaults.NewThrottle()
	first.GroupLimits[DestinationGroupGmail] = 1
	first.MaxPerWindow = 2

	assert.Equal(t, 15, defaults.Throttle.GroupLimits[DestinationGroupGmail])
	assert.Equal(t, 50, defaults.Throttle.MaxPerWindow)
	assert.Equal(t, 15, defaults.NewThrottle().GroupLimits[DestinationGroupGmail])
}

// casinoEligibility is the rule set the send-time check exists for: self-excluded and
// account-disabled block, marketing-allowed is required.
func casinoEligibility() SendTimeEligibilityRule {
	return SendTimeEligibilityRule{
		Enabled: true,
		Sources: []EmailQueueSourceType{EmailQueueSourceBroadcast, EmailQueueSourceAutomation},
		Rules: []SendTimeEligibilityCheck{
			{Field: "custom_string_3", BlockIfEquals: []string{"true"}},
			{Field: "custom_string_5", BlockIfEquals: []string{"true"}},
			{Field: "custom_string_4", RequireEquals: []string{"true"}},
		},
	}
}

func TestSendTimeEligibility_Decode(t *testing.T) {
	t.Run("a document that lacks the block is disabled", func(t *testing.T) {
		var rules SendingRules
		require.NoError(t, json.Unmarshal([]byte(`{}`), &rules))
		assert.False(t, rules.SendTimeEligibility.Enabled)
		assert.Empty(t, rules.SendTimeEligibility.Sources)
		assert.Empty(t, rules.SendTimeEligibility.Rules)
	})

	t.Run("a stored rules document written before the block existed keeps its behaviour", func(t *testing.T) {
		var rules SendingRules
		require.NoError(t, json.Unmarshal([]byte(`{"bounce_alert": {"rate_pct": 5}}`), &rules))
		assert.False(t, rules.SendTimeEligibility.Enabled)
	})

	t.Run("the block is decoded as it is written", func(t *testing.T) {
		var rules SendingRules
		require.NoError(t, json.Unmarshal([]byte(`{
			"send_time_eligibility": {
				"enabled": true,
				"sources": ["broadcast"],
				"rules": [{"field": "custom_string_3", "block_if_equals": ["true"]}]
			}
		}`), &rules))
		expected := SendTimeEligibilityRule{
			Enabled: true,
			Sources: []EmailQueueSourceType{EmailQueueSourceBroadcast},
			Rules:   []SendTimeEligibilityCheck{{Field: "custom_string_3", BlockIfEquals: []string{"true"}}},
		}
		assert.Equal(t, expected, rules.SendTimeEligibility)
	})
}

func TestSendTimeEligibility_Clone_SharesNothingWithTheOriginal(t *testing.T) {
	rules := SendingRules{SendTimeEligibility: casinoEligibility()}
	clone := rules.Clone()

	clone.SendTimeEligibility.Sources[0] = "mutated"
	clone.SendTimeEligibility.Rules[0].BlockIfEquals[0] = "mutated"

	assert.Equal(t, EmailQueueSourceBroadcast, rules.SendTimeEligibility.Sources[0])
	assert.Equal(t, "true", rules.SendTimeEligibility.Rules[0].BlockIfEquals[0])
}

func TestSendTimeEligibility_BlockedField(t *testing.T) {
	contact := func(mutate func(c *Contact)) *Contact {
		c := &Contact{
			CustomString3: &NullableString{String: "false"},
			CustomString4: &NullableString{String: "true"},
			CustomString5: &NullableString{String: "false"},
		}
		if mutate != nil {
			mutate(c)
		}
		return c
	}
	rules := casinoEligibility()

	t.Run("an eligible contact blocks nothing", func(t *testing.T) {
		_, blocked := rules.BlockedField(EmailQueueSourceBroadcast, contact(nil))
		assert.False(t, blocked)
	})

	t.Run("self-excluded after queueing blocks the send", func(t *testing.T) {
		field, blocked := rules.BlockedField(EmailQueueSourceBroadcast,
			contact(func(c *Contact) { c.CustomString3 = &NullableString{String: "TRUE"} }))
		assert.True(t, blocked)
		assert.Equal(t, "custom_string_3", field)
	})

	t.Run("the comparison is on trimmed strings, whatever the case", func(t *testing.T) {
		_, blocked := rules.BlockedField(EmailQueueSourceBroadcast,
			contact(func(c *Contact) { c.CustomString5 = &NullableString{String: " True "} }))
		assert.True(t, blocked)
	})

	t.Run("marketing no longer allowed blocks the send", func(t *testing.T) {
		field, blocked := rules.BlockedField(EmailQueueSourceAutomation,
			contact(func(c *Contact) { c.CustomString4 = &NullableString{String: "false"} }))
		assert.True(t, blocked)
		assert.Equal(t, "custom_string_4", field)
	})

	t.Run("a field that was never set fails require_equals: fail closed", func(t *testing.T) {
		field, blocked := rules.BlockedField(EmailQueueSourceBroadcast,
			contact(func(c *Contact) { c.CustomString4 = nil }))
		assert.True(t, blocked)
		assert.Equal(t, "custom_string_4", field)
	})

	t.Run("a field that was never set never trips block_if_equals", func(t *testing.T) {
		blockOnly := SendTimeEligibilityRule{
			Enabled: true,
			Sources: []EmailQueueSourceType{EmailQueueSourceBroadcast},
			Rules:   []SendTimeEligibilityCheck{{Field: "custom_string_3", BlockIfEquals: []string{"true"}}},
		}
		_, blocked := blockOnly.BlockedField(EmailQueueSourceBroadcast,
			contact(func(c *Contact) { c.CustomString3 = nil }))
		assert.False(t, blocked)
	})

	t.Run("the first check that fails names the field", func(t *testing.T) {
		field, _ := rules.BlockedField(EmailQueueSourceBroadcast,
			contact(func(c *Contact) {
				c.CustomString3 = &NullableString{String: "true"}
				c.CustomString4 = &NullableString{String: "false"}
			}))
		assert.Equal(t, "custom_string_3", field)
	})

	t.Run("a disabled rule set blocks nothing, whatever the flags say", func(t *testing.T) {
		off := casinoEligibility()
		off.Enabled = false
		_, blocked := off.BlockedField(EmailQueueSourceBroadcast,
			contact(func(c *Contact) { c.CustomString3 = &NullableString{String: "true"} }))
		assert.False(t, blocked)
	})

	t.Run("a source that is not named is not checked", func(t *testing.T) {
		broadcastOnly := casinoEligibility()
		broadcastOnly.Sources = []EmailQueueSourceType{EmailQueueSourceBroadcast}
		_, blocked := broadcastOnly.BlockedField(EmailQueueSourceAutomation,
			contact(func(c *Contact) { c.CustomString3 = &NullableString{String: "true"} }))
		assert.False(t, blocked)
	})
}

func TestContact_CustomFieldText(t *testing.T) {
	c := &Contact{
		CustomString1:   &NullableString{String: "plain"},
		CustomNumber2:   &NullableFloat64{Float64: 1.5},
		CustomNumber3:   &NullableFloat64{Float64: 1000000},
		CustomDatetime1: &NullableTime{Time: time.Date(2026, 12, 10, 9, 30, 0, 0, time.UTC)},
		CustomJSON1:     &NullableJSON{Data: map[string]interface{}{"a": 1}},
	}

	assert.Equal(t, "plain", c.CustomFieldText("custom_string_1"))
	assert.Equal(t, "1.5", c.CustomFieldText("custom_number_2"))
	assert.Equal(t, "1000000", c.CustomFieldText("custom_number_3"), "a number never reads as an exponent")
	assert.Equal(t, "2026-12-10T09:30:00Z", c.CustomFieldText("custom_datetime_1"))
	assert.Equal(t, `{"a":1}`, c.CustomFieldText("custom_json_1"))

	assert.Empty(t, c.CustomFieldText("custom_string_2"), "an unset field reads as empty")
	assert.Empty(t, c.CustomFieldText("email"), "a column that is not a custom field reads as empty")
	assert.Empty(t, c.CustomFieldText("custom_string_99"), "a slot the model has not reads as empty")
}
