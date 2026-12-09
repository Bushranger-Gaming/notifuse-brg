package domain

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDestinationGroupOf(t *testing.T) {
	cases := []struct {
		email string
		group DestinationGroup
	}{
		// Gmail
		{"jane@gmail.com", DestinationGroupGmail},
		{"jane@googlemail.com", DestinationGroupGmail},
		{"JANE@GMAIL.COM", DestinationGroupGmail},
		{"jane@Gmail.Com", DestinationGroupGmail},
		{"jane+news@gmail.com", DestinationGroupGmail},
		{" jane@gmail.com ", DestinationGroupGmail},
		{"first.last@googlemail.com", DestinationGroupGmail},
		{"quoted@name@gmail.com", DestinationGroupGmail},

		// Microsoft: the brands exist under every country domain
		{"jane@outlook.com", DestinationGroupMicrosoft},
		{"jane@outlook.com.au", DestinationGroupMicrosoft},
		{"jane@outlook.fr", DestinationGroupMicrosoft},
		{"jane@outlook.co.uk", DestinationGroupMicrosoft},
		{"jane@hotmail.com", DestinationGroupMicrosoft},
		{"jane@hotmail.co.uk", DestinationGroupMicrosoft},
		{"jane@hotmail.com.au", DestinationGroupMicrosoft},
		{"jane@hotmail.fr", DestinationGroupMicrosoft},
		{"jane@hotmail.es", DestinationGroupMicrosoft},
		{"jane@live.com", DestinationGroupMicrosoft},
		{"jane@live.com.au", DestinationGroupMicrosoft},
		{"jane@live.co.uk", DestinationGroupMicrosoft},
		{"jane@live.nl", DestinationGroupMicrosoft},
		{"jane@msn.com", DestinationGroupMicrosoft},
		{"JANE@Hotmail.CO.UK", DestinationGroupMicrosoft},

		// Yahoo
		{"jane@yahoo.com", DestinationGroupYahoo},
		{"jane@yahoo.co.uk", DestinationGroupYahoo},
		{"jane@yahoo.com.au", DestinationGroupYahoo},
		{"jane@yahoo.fr", DestinationGroupYahoo},
		{"jane@yahoo.co.jp", DestinationGroupYahoo},
		{"jane@ymail.com", DestinationGroupYahoo},
		{"jane@rocketmail.com", DestinationGroupYahoo},

		// Apple
		{"jane@icloud.com", DestinationGroupApple},
		{"jane@me.com", DestinationGroupApple},
		{"jane@mac.com", DestinationGroupApple},
		{"JANE@ICLOUD.COM", DestinationGroupApple},

		// Everything else
		{"jane@example.com", DestinationGroupOther},
		{"jane@company.io", DestinationGroupOther},
		{"jane@protonmail.com", DestinationGroupOther},
		{"jane@aol.com", DestinationGroupOther},
		{"jane@gmail.com.au", DestinationGroupOther},
		{"jane@gmail.co.uk", DestinationGroupOther},
		{"jane@gmail.net", DestinationGroupOther},
		{"jane@mail.gmail.com", DestinationGroupOther},
		{"jane@notgmail.com", DestinationGroupOther},
		{"jane@gmail.com.evil.example", DestinationGroupOther},
		{"jane@outlook.example.org", DestinationGroupOther},
		{"jane@outlook.evil.co", DestinationGroupOther},
		{"jane@hotmail.com.evil", DestinationGroupOther},
		{"jane@hotmailer.com", DestinationGroupOther},
		{"jane@xlive.com", DestinationGroupOther},
		{"jane@live", DestinationGroupOther},
		{"jane@yahoo", DestinationGroupOther},
		{"jane@icloud.co.uk", DestinationGroupOther},
		{"jane@msn.co.uk", DestinationGroupOther},
		{"jane@gmail.com.", DestinationGroupOther},
		{"jane@", DestinationGroupOther},
		{"no-at-sign.gmail.com", DestinationGroupOther},
		{"", DestinationGroupOther},
	}

	for _, tc := range cases {
		t.Run(tc.email, func(t *testing.T) {
			assert.Equal(t, tc.group, DestinationGroupOf(tc.email))
		})
	}
}

// The patterns the queue's SQL matches with are the ones DestinationGroupOf matches with, so
// the rows the database leaves out are the rows the worker holds back.
func TestDestinationDomainPattern(t *testing.T) {
	assert.Empty(t, DestinationDomainPattern(DestinationGroupOther), "other is what no pattern claims")

	var patterns []*regexp.Regexp
	for _, group := range DestinationGroups {
		if group == DestinationGroupOther {
			continue
		}
		pattern := DestinationDomainPattern(group)
		require.NotEmpty(t, pattern, group)
		assert.True(t, strings.HasPrefix(pattern, "^") && strings.HasSuffix(pattern, "$"), "%s is anchored", group)
		patterns = append(patterns, regexp.MustCompile(pattern))
	}

	for _, mailDomain := range []string{
		"gmail.com", "googlemail.com", "outlook.com.au", "hotmail.co.uk", "live.com", "msn.com",
		"yahoo.com", "ymail.com", "icloud.com", "example.com", "gmail.com.au", "outlook.example.org", "",
	} {
		claimed := 0
		for _, pattern := range patterns {
			if pattern.MatchString(mailDomain) {
				claimed++
			}
		}
		assert.LessOrEqual(t, claimed, 1, "%q belongs to one group at most", mailDomain)

		group := DestinationGroupOf("x@" + mailDomain)
		assert.Equal(t, group == DestinationGroupOther, claimed == 0, "%q: other exactly when no pattern claims it", mailDomain)
	}
}

func TestDestinationGroup_IsValid(t *testing.T) {
	for _, group := range DestinationGroups {
		assert.True(t, group.IsValid(), group)
	}
	for _, group := range []DestinationGroup{"", "Gmail", "aol", "all"} {
		assert.False(t, group.IsValid(), group)
	}
	assert.Len(t, DestinationGroups, 5)
}

func TestThrottleSettings_Validate(t *testing.T) {
	var nilSettings *ThrottleSettings
	assert.NoError(t, nilSettings.Validate(), "an absent block is off")

	t.Run("a disabled throttle is not checked", func(t *testing.T) {
		assert.NoError(t, (&ThrottleSettings{}).Validate())
		assert.NoError(t, (&ThrottleSettings{Enabled: false, MaxPerWindow: -4, WindowSeconds: 7}).Validate())
	})

	t.Run("an enabled one needs a limit of at least one", func(t *testing.T) {
		for _, max := range []int{0, -1} {
			err := (&ThrottleSettings{Enabled: true, MaxPerWindow: max, WindowSeconds: 60}).Validate()
			require.Error(t, err)
			assert.Equal(t, "throttle: max_per_window must be at least 1", err.Error())
		}
		assert.NoError(t, (&ThrottleSettings{Enabled: true, MaxPerWindow: 1, WindowSeconds: 60}).Validate())
	})

	t.Run("and one of the four windows", func(t *testing.T) {
		for _, seconds := range []int{60, 300, 900, 3600} {
			assert.NoError(t, (&ThrottleSettings{Enabled: true, MaxPerWindow: 10, WindowSeconds: seconds}).Validate(), seconds)
		}
		for _, seconds := range []int{0, -60, 30, 61, 120, 600, 1800, 7200} {
			err := (&ThrottleSettings{Enabled: true, MaxPerWindow: 10, WindowSeconds: seconds}).Validate()
			require.Error(t, err, seconds)
			assert.Equal(t, "throttle: window_seconds must be one of 60, 300, 900, 3600", err.Error())
		}
	})

	t.Run("the window as a duration", func(t *testing.T) {
		assert.Equal(t, 15*time.Minute, (&ThrottleSettings{WindowSeconds: 900}).Window())
	})
}

// throttleFromJSON reads a throttle block the way a stored integration or a request body does.
func throttleFromJSON(t *testing.T, raw string) *ThrottleSettings {
	t.Helper()
	var throttle ThrottleSettings
	require.NoError(t, json.Unmarshal([]byte(raw), &throttle))
	return &throttle
}

func TestThrottleSettings_GroupLimits(t *testing.T) {
	const researched = `{"enabled": true, "per_destination": true, "max_per_window": 30, "window_seconds": 300, "spread_randomly": false,
		"group_limits": {"gmail": 15, "microsoft": 20, "yahoo": 10, "apple": 20, "other": 50}}`

	t.Run("a limit for each of the five groups is valid", func(t *testing.T) {
		assert.NoError(t, throttleFromJSON(t, researched).Validate())
	})

	t.Run("a limit for some of the groups is valid", func(t *testing.T) {
		assert.NoError(t, throttleFromJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 30, "window_seconds": 300,
			"group_limits": {"gmail": 15}}`).Validate())
	})

	t.Run("an empty map is the same as none", func(t *testing.T) {
		assert.NoError(t, throttleFromJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 30, "window_seconds": 300,
			"group_limits": {}}`).Validate())
	})

	t.Run("a group nobody knows is refused, by name", func(t *testing.T) {
		for _, key := range []string{"gmal", "Gmail", "outlook", "", "*"} {
			err := throttleFromJSON(t, fmt.Sprintf(`{"enabled": true, "per_destination": true, "max_per_window": 30, "window_seconds": 300,
				"group_limits": {%q: 5}}`, key)).Validate()
			require.Error(t, err, key)
			assert.Equal(t, fmt.Sprintf("throttle: group_limits names an unknown group %q: use gmail, microsoft, yahoo, apple or other", key), err.Error())
		}
	})

	t.Run("a limit below one is refused, by group", func(t *testing.T) {
		for _, limit := range []int{0, -1, -50} {
			err := throttleFromJSON(t, fmt.Sprintf(`{"enabled": true, "per_destination": true, "max_per_window": 30, "window_seconds": 300,
				"group_limits": {"gmail": 15, "yahoo": %d}}`, limit)).Validate()
			require.Error(t, err, limit)
			assert.Equal(t, "throttle: group_limits for yahoo must be at least 1", err.Error())
		}
	})

	t.Run("a non-integer limit does not decode", func(t *testing.T) {
		var throttle ThrottleSettings
		assert.Error(t, json.Unmarshal([]byte(`{"enabled": true, "max_per_window": 30, "window_seconds": 300, "group_limits": {"gmail": 1.5}}`), &throttle))
		assert.Error(t, json.Unmarshal([]byte(`{"enabled": true, "max_per_window": 30, "window_seconds": 300, "group_limits": {"gmail": "15"}}`), &throttle))
	})

	t.Run("the other rules still come first", func(t *testing.T) {
		err := throttleFromJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 0, "window_seconds": 300,
			"group_limits": {"gmal": 5}}`).Validate()
		assert.EqualError(t, err, "throttle: max_per_window must be at least 1")
		err = throttleFromJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 30, "window_seconds": 45,
			"group_limits": {"gmal": 5}}`).Validate()
		assert.EqualError(t, err, "throttle: window_seconds must be one of 60, 300, 900, 3600")
	})

	t.Run("a disabled throttle is not checked", func(t *testing.T) {
		assert.NoError(t, throttleFromJSON(t, `{"enabled": false, "per_destination": true, "max_per_window": 30, "window_seconds": 300,
			"group_limits": {"gmal": 0}}`).Validate())
	})

	t.Run("group limits of a throttle that is not per destination are kept and read by nobody", func(t *testing.T) {
		throttle := throttleFromJSON(t, `{"enabled": true, "per_destination": false, "max_per_window": 30, "window_seconds": 300,
			"group_limits": {"gmail": 15}}`)

		assert.NoError(t, throttle.Validate(), "so that switching per destination off and on again loses no number")
		assert.Equal(t, 30, throttle.LimitFor(DestinationGroupGmail), "the shared limit is the only one")
	})

	t.Run("the limit of a group", func(t *testing.T) {
		throttle := throttleFromJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 30, "window_seconds": 300,
			"group_limits": {"gmail": 15, "other": 50}}`)

		assert.Equal(t, 15, throttle.LimitFor(DestinationGroupGmail))
		assert.Equal(t, 50, throttle.LimitFor(DestinationGroupOther))
		assert.Equal(t, 30, throttle.LimitFor(DestinationGroupYahoo), "a group without its own takes max_per_window")
		assert.Equal(t, 30, throttle.LimitFor(DestinationGroupMicrosoft))
		assert.Equal(t, 30, throttle.LimitFor(DestinationGroup("nobody")))
	})

	t.Run("a throttle without any behaves as before", func(t *testing.T) {
		throttle := throttleFromJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 30, "window_seconds": 300}`)

		assert.NoError(t, throttle.Validate())
		for _, group := range DestinationGroups {
			assert.Equal(t, 30, throttle.LimitFor(group), group)
		}
	})

	t.Run("on the wire", func(t *testing.T) {
		throttle := throttleFromJSON(t, researched)
		encoded, err := json.Marshal(throttle)
		require.NoError(t, err)
		assert.JSONEq(t, researched, string(encoded), "the keys of the contract are the group names")

		bare, err := json.Marshal(throttleFromJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 30, "window_seconds": 300, "spread_randomly": false}`))
		require.NoError(t, err)
		assert.NotContains(t, string(bare), "group_limits", "absent stays absent")
	})
}

func throttledProvider() EmailProvider {
	return EmailProvider{
		Kind:               EmailProviderKindMailgun,
		RateLimitPerMinute: 25,
		Senders:            []EmailSender{NewEmailSender("sender@example.com", "Sender")},
		Mailgun:            &MailgunSettings{Domain: "example.com", APIKey: "key", Region: "US"},
	}
}

func TestEmailProvider_ValidateThrottle(t *testing.T) {
	t.Run("a provider without a throttle validates as before", func(t *testing.T) {
		provider := throttledProvider()
		assert.NoError(t, provider.Validate("pass"))
	})

	t.Run("a valid throttle passes", func(t *testing.T) {
		provider := throttledProvider()
		provider.Throttle = &ThrottleSettings{Enabled: true, PerDestination: true, MaxPerWindow: 100, WindowSeconds: 300, SpreadRandomly: true}
		assert.NoError(t, provider.Validate("pass"))
	})

	t.Run("an invalid one is refused with its own message", func(t *testing.T) {
		provider := throttledProvider()
		provider.Throttle = &ThrottleSettings{Enabled: true, MaxPerWindow: 0, WindowSeconds: 300}
		assert.EqualError(t, provider.Validate("pass"), "throttle: max_per_window must be at least 1")

		provider = throttledProvider()
		provider.Throttle = &ThrottleSettings{Enabled: true, MaxPerWindow: 10, WindowSeconds: 45}
		assert.EqualError(t, provider.Validate("pass"), "throttle: window_seconds must be one of 60, 300, 900, 3600")
	})

	t.Run("a disabled one with leftover values passes", func(t *testing.T) {
		provider := throttledProvider()
		provider.Throttle = &ThrottleSettings{Enabled: false, MaxPerWindow: 0, WindowSeconds: 0}
		assert.NoError(t, provider.Validate("pass"))
	})
}

// The wire format is a contract with the console.
func TestEmailProvider_ThrottleJSON(t *testing.T) {
	t.Run("an integration without a throttle or a slowdown stores the JSON it always did", func(t *testing.T) {
		provider := throttledProvider()
		encoded, err := json.Marshal(provider)
		require.NoError(t, err)

		var keys map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(encoded, &keys))
		assert.NotContains(t, keys, "throttle")
		assert.NotContains(t, keys, "destination_slowdowns")
	})

	t.Run("the keys of the contract", func(t *testing.T) {
		until := time.Date(2026, 12, 9, 10, 30, 0, 0, time.UTC)
		provider := throttledProvider()
		provider.Throttle = &ThrottleSettings{Enabled: true, PerDestination: true, MaxPerWindow: 100, WindowSeconds: 300, SpreadRandomly: true}
		provider.DestinationSlowdowns = []DestinationSlowdown{{Group: DestinationGroupGmail, Factor: 0.5, Until: until, Reason: "421 4.7.28"}}

		encoded, err := json.Marshal(provider)
		require.NoError(t, err)

		var wire struct {
			Throttle             map[string]interface{}   `json:"throttle"`
			DestinationSlowdowns []map[string]interface{} `json:"destination_slowdowns"`
		}
		require.NoError(t, json.Unmarshal(encoded, &wire))
		assert.Equal(t, map[string]interface{}{
			"enabled": true, "per_destination": true, "max_per_window": float64(100), "window_seconds": float64(300), "spread_randomly": true,
		}, wire.Throttle)
		assert.Equal(t, []map[string]interface{}{
			{"group": "gmail", "factor": 0.5, "until": "2026-12-09T10:30:00Z", "reason": "421 4.7.28"},
		}, wire.DestinationSlowdowns)

		var decoded EmailProvider
		require.NoError(t, json.Unmarshal(encoded, &decoded))
		assert.Equal(t, provider.Throttle, decoded.Throttle)
		assert.Equal(t, provider.DestinationSlowdowns, decoded.DestinationSlowdowns)
	})
}

func TestDestinationSlowdown_ScaledLimit(t *testing.T) {
	cases := []struct {
		limit  int
		factor float64
		want   int
	}{
		{10, 0.5, 5},
		{7, 0.5, 4},
		{10, 1.0, 10},
		{10, 0.05, 1},
		{1, 0.05, 1},
		{1, 0.5, 1},
		{100, 0.05, 5},
		{20, 0.35, 7},
		{10, 0.3, 3},
		{3, 0.34, 2},
		{0, 0.5, 1},
	}
	for _, tc := range cases {
		got := DestinationSlowdown{Factor: tc.factor}.ScaledLimit(tc.limit)
		assert.Equal(t, tc.want, got, "ceil(%d * %v)", tc.limit, tc.factor)
	}
}

func TestDestinationSlowdowns_ActiveSetAndClear(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	gmail := DestinationSlowdown{Group: DestinationGroupGmail, Factor: 0.5, Until: now.Add(time.Hour), Reason: "gmail"}
	yahooExpired := DestinationSlowdown{Group: DestinationGroupYahoo, Factor: 0.2, Until: now.Add(-time.Second)}
	yahooEnding := DestinationSlowdown{Group: DestinationGroupYahoo, Factor: 0.2, Until: now}
	apple := DestinationSlowdown{Group: DestinationGroupApple, Factor: 0.1, Until: now.Add(time.Minute)}

	t.Run("active means not yet until", func(t *testing.T) {
		assert.True(t, gmail.Active(now))
		assert.False(t, yahooExpired.Active(now))
		assert.False(t, yahooEnding.Active(now), "the moment it runs out it is over")
	})

	t.Run("the active ones, in group order, one per group", func(t *testing.T) {
		newer := gmail
		newer.Factor = 0.25
		active := ActiveDestinationSlowdowns([]DestinationSlowdown{apple, yahooExpired, gmail, newer, {Group: "aol", Factor: 0.5, Until: now.Add(time.Hour)}}, now)

		assert.Equal(t, []DestinationSlowdown{newer, apple}, active)
		assert.NotNil(t, ActiveDestinationSlowdowns(nil, now))
		assert.Empty(t, ActiveDestinationSlowdowns([]DestinationSlowdown{yahooExpired}, now))
	})

	t.Run("setting replaces the group's entry, drops the expired and keeps the others", func(t *testing.T) {
		replacement := DestinationSlowdown{Group: DestinationGroupGmail, Factor: 0.1, Until: now.Add(2 * time.Hour), Reason: "again"}

		got := WithDestinationSlowdown([]DestinationSlowdown{apple, yahooExpired, gmail}, replacement, now)

		assert.Equal(t, []DestinationSlowdown{replacement, apple}, got)
	})

	t.Run("setting a new group adds it", func(t *testing.T) {
		got := WithDestinationSlowdown([]DestinationSlowdown{apple}, gmail, now)
		assert.Equal(t, []DestinationSlowdown{gmail, apple}, got)
		assert.Equal(t, []DestinationSlowdown{gmail}, WithDestinationSlowdown(nil, gmail, now))
	})

	t.Run("clearing removes the group's entry and the expired ones", func(t *testing.T) {
		got := WithoutDestinationSlowdown([]DestinationSlowdown{gmail, yahooExpired, apple}, DestinationGroupGmail, now)
		assert.Equal(t, []DestinationSlowdown{apple}, got)

		assert.Equal(t, []DestinationSlowdown{gmail, apple}, WithoutDestinationSlowdown([]DestinationSlowdown{gmail, yahooExpired, apple}, DestinationGroupOther, now),
			"a group with none is not an error")
		assert.Empty(t, WithoutDestinationSlowdown(nil, DestinationGroupGmail, now))
	})
}

func TestSetDestinationSlowdownRequest_Validate(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	valid := func() SetDestinationSlowdownRequest {
		return SetDestinationSlowdownRequest{
			WorkspaceID:   "ws-1",
			IntegrationID: "intg-1",
			Group:         DestinationGroupGmail,
			Factor:        0.5,
			Until:         now.Add(time.Hour),
			Reason:        "SMTP 421 4.7.28",
		}
	}

	t.Run("a valid request", func(t *testing.T) {
		req := valid()
		assert.NoError(t, req.ValidateAt(now))
		assert.Equal(t, DestinationSlowdown{Group: DestinationGroupGmail, Factor: 0.5, Until: now.Add(time.Hour), Reason: "SMTP 421 4.7.28"}, req.Slowdown())
	})

	cases := []struct {
		name   string
		change func(*SetDestinationSlowdownRequest)
		errMsg string // empty when the request is valid
	}{
		{"no workspace", func(r *SetDestinationSlowdownRequest) { r.WorkspaceID = "" }, "workspace_id is required"},
		{"no integration", func(r *SetDestinationSlowdownRequest) { r.IntegrationID = "" }, "integration_id is required"},
		{"no group", func(r *SetDestinationSlowdownRequest) { r.Group = "" }, "group must be one of gmail, microsoft, yahoo, apple, other"},
		{"an unknown group", func(r *SetDestinationSlowdownRequest) { r.Group = "aol" }, "group must be one of gmail, microsoft, yahoo, apple, other"},
		{"every group is accepted: other", func(r *SetDestinationSlowdownRequest) { r.Group = DestinationGroupOther }, ""},
		{"the lowest factor", func(r *SetDestinationSlowdownRequest) { r.Factor = 0.05 }, ""},
		{"just under the lowest factor", func(r *SetDestinationSlowdownRequest) { r.Factor = 0.049 }, "factor must be between 0.05 and 1"},
		{"a factor of nothing", func(r *SetDestinationSlowdownRequest) { r.Factor = 0 }, "factor must be between 0.05 and 1"},
		{"a negative factor", func(r *SetDestinationSlowdownRequest) { r.Factor = -0.5 }, "factor must be between 0.05 and 1"},
		{"the highest factor", func(r *SetDestinationSlowdownRequest) { r.Factor = 1 }, ""},
		{"just over the highest factor", func(r *SetDestinationSlowdownRequest) { r.Factor = 1.01 }, "factor must be between 0.05 and 1"},
		{"a factor that is not a number", func(r *SetDestinationSlowdownRequest) { r.Factor = math.NaN() }, "factor must be between 0.05 and 1"},
		{"an infinite factor", func(r *SetDestinationSlowdownRequest) { r.Factor = math.Inf(1) }, "factor must be between 0.05 and 1"},
		{"no until", func(r *SetDestinationSlowdownRequest) { r.Until = time.Time{} }, "until is required"},
		{"until in the past", func(r *SetDestinationSlowdownRequest) { r.Until = now.Add(-time.Minute) }, "until must be in the future"},
		{"until now", func(r *SetDestinationSlowdownRequest) { r.Until = now }, "until must be in the future"},
		{"until a second ahead", func(r *SetDestinationSlowdownRequest) { r.Until = now.Add(time.Second) }, ""},
		{"until 24 hours ahead", func(r *SetDestinationSlowdownRequest) { r.Until = now.Add(24 * time.Hour) }, ""},
		{"until a second over 24 hours ahead", func(r *SetDestinationSlowdownRequest) { r.Until = now.Add(24*time.Hour + time.Second) }, "until must be at most 24 hours ahead"},
		{"until a week ahead", func(r *SetDestinationSlowdownRequest) { r.Until = now.Add(7 * 24 * time.Hour) }, "until must be at most 24 hours ahead"},
		{"no reason", func(r *SetDestinationSlowdownRequest) { r.Reason = "" }, ""},
		{"a reason of 200 characters", func(r *SetDestinationSlowdownRequest) { r.Reason = strings.Repeat("a", 200) }, ""},
		{"a reason of 201 characters", func(r *SetDestinationSlowdownRequest) { r.Reason = strings.Repeat("a", 201) }, "reason must be at most 200 characters"},
		{"200 characters that take more than 200 bytes", func(r *SetDestinationSlowdownRequest) { r.Reason = strings.Repeat("é", 200) }, ""},
		{"201 such characters", func(r *SetDestinationSlowdownRequest) { r.Reason = strings.Repeat("é", 201) }, "reason must be at most 200 characters"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := valid()
			tc.change(&req)
			err := req.ValidateAt(now)
			if tc.errMsg == "" {
				assert.NoError(t, err)
				return
			}
			assert.EqualError(t, err, tc.errMsg)
		})
	}

	t.Run("Validate reads the clock", func(t *testing.T) {
		req := valid()
		req.Until = time.Now().Add(time.Hour)
		assert.NoError(t, req.Validate())
		req.Until = time.Now().Add(-time.Hour)
		assert.Error(t, req.Validate())
	})

	t.Run("until is stored in UTC", func(t *testing.T) {
		req := valid()
		req.Until = now.Add(time.Hour).In(time.FixedZone("AEDT", 11*3600))
		assert.Equal(t, time.UTC, req.Slowdown().Until.Location())
		assert.True(t, req.Slowdown().Until.Equal(now.Add(time.Hour)))
	})

	t.Run("it reads from the wire", func(t *testing.T) {
		var req SetDestinationSlowdownRequest
		body := `{"workspace_id":"ws-1","integration_id":"intg-1","group":"yahoo","factor":0.25,"until":"2026-12-09T12:30:00+11:00","reason":"x"}`
		require.NoError(t, json.Unmarshal([]byte(body), &req))

		assert.Equal(t, DestinationGroupYahoo, req.Group)
		assert.Equal(t, 0.25, req.Factor)
		assert.True(t, req.Until.Equal(time.Date(2026, 12, 9, 1, 30, 0, 0, time.UTC)))
		assert.Error(t, json.Unmarshal([]byte(`{"until":"tomorrow"}`), &req))
	})
}

func TestClearDestinationSlowdownRequest_Validate(t *testing.T) {
	valid := ClearDestinationSlowdownRequest{WorkspaceID: "ws-1", IntegrationID: "intg-1", Group: DestinationGroupApple}
	assert.NoError(t, valid.Validate())

	req := valid
	req.WorkspaceID = ""
	assert.EqualError(t, req.Validate(), "workspace_id is required")
	req = valid
	req.IntegrationID = ""
	assert.EqualError(t, req.Validate(), "integration_id is required")
	req = valid
	req.Group = "aol"
	assert.EqualError(t, req.Validate(), "group must be one of gmail, microsoft, yahoo, apple, other")
	req = valid
	req.Group = ""
	assert.Error(t, req.Validate())
}

// What a client is shown of an integration's slowdowns is the ones in force.
func TestWorkspaceRedact_ShowsOnlyTheSlowdownsInForce(t *testing.T) {
	running := DestinationSlowdown{Group: DestinationGroupGmail, Factor: 0.5, Until: time.Now().Add(time.Hour), Reason: "421"}
	ended := DestinationSlowdown{Group: DestinationGroupYahoo, Factor: 0.2, Until: time.Now().Add(-time.Minute)}
	provider := throttledProvider()
	provider.DestinationSlowdowns = []DestinationSlowdown{running, ended}
	workspace := &Workspace{Integrations: []Integration{
		{ID: "intg-1", Type: IntegrationTypeEmail, EmailProvider: provider},
		{ID: "intg-2", Type: IntegrationTypeEmail, EmailProvider: throttledProvider()},
	}}

	workspace.Redact()

	assert.Equal(t, []DestinationSlowdown{running}, workspace.Integrations[0].EmailProvider.DestinationSlowdowns)
	assert.Nil(t, workspace.Integrations[1].EmailProvider.DestinationSlowdowns, "an integration with none is left as it was")

	encoded, err := json.Marshal(workspace.Integrations[0].EmailProvider)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), `"group":"yahoo"`)

	provider.DestinationSlowdowns = []DestinationSlowdown{ended}
	only := &Workspace{Integrations: []Integration{{ID: "intg-1", Type: IntegrationTypeEmail, EmailProvider: provider}}}
	only.Redact()
	encoded, err = json.Marshal(only.Integrations[0].EmailProvider)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "destination_slowdowns", "none in force serialises as none")
}
