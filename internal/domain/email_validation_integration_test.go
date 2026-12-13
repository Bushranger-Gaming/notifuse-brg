package domain

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func validEmailValidationSettings() *EmailValidationSettings {
	return &EmailValidationSettings{
		EndpointURL:        "https://validator-api.example.test/",
		AccessClientID:     "abc123.access",
		AccessClientSecret: "super-secret-token-value",
		Enabled:            true,
	}
}

func TestEmailValidationEndpointChanged(t *testing.T) {
	cases := []struct {
		name           string
		oldURL, newURL string
		changed        bool
	}{
		{"same address", "https://validator-api.example.test", "https://validator-api.example.test", false},
		{"a path difference is not a change", "https://validator-api.example.test", "https://validator-api.example.test/probe", false},
		{"a trailing slash is not a change", "https://validator-api.example.test/", "https://validator-api.example.test", false},
		{"another host is a change", "https://validator-api.example.test", "https://validator-api.other.test", true},
		{"another port is a change", "https://validator-api.example.test:8443", "https://validator-api.example.test", true},
		{"another scheme is a change", "https://validator-api.example.test", "http://validator-api.example.test", true},
		{"no stored endpoint is never a change", "", "https://validator-api.example.test", false},
		{"an unusable new endpoint is never a change (validation refuses it)", "https://validator-api.example.test", "not a url at all", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.changed, EmailValidationEndpointChanged(tc.oldURL, tc.newURL))
		})
	}
}

func TestEmailValidationSettings_Defaults(t *testing.T) {
	s := &EmailValidationSettings{}
	assert.Equal(t, 4, s.MailLanePerMinuteOf(), "the probe box is sized for four a minute")
	assert.Equal(t, 30, s.EffectiveUnknownRetryMinutes())
	assert.True(t, s.TypoSuggestionsOn(), "absent means on")
	assert.True(t, s.DisposableCheckOn(), "absent means on")
	assert.Equal(t, EmailValidationProviderReacher, s.ProviderName())
	assert.Equal(t, 4*24*60, s.DailyCapacity())
	assert.False(t, s.Ready(), "no endpoint and not enabled")

	off := false
	s = &EmailValidationSettings{PacePerMinute: 6, DailyCap: 1000, TypoSuggestions: &off, DisposableCheck: &off, Enabled: true, EndpointURL: "http://x.test"}
	assert.False(t, s.TypoSuggestionsOn())
	assert.False(t, s.DisposableCheckOn())
	assert.Equal(t, 1000, s.DailyCapacity(), "a daily cap under the lane's capacity is the capacity")
	assert.True(t, s.Ready())

	s = &EmailValidationSettings{PacePerMinute: 10, MailLanePerMinute: 1, DailyCap: 100000}
	assert.Equal(t, 1, s.MailLanePerMinuteOf())
	assert.Equal(t, 1440, s.DailyCapacity(), "a daily cap over the lane's capacity does not raise it, and the older pace does not either")
}

func TestEmailValidationSettings_Validate(t *testing.T) {
	t.Run("a complete configuration validates, trims the URL and encrypts the secret", func(t *testing.T) {
		s := validEmailValidationSettings()
		require.NoError(t, s.Validate("passphrase"))
		assert.Equal(t, "https://validator-api.example.test", s.EndpointURL)
		assert.Empty(t, s.AccessClientSecret, "the plaintext is cleared once encrypted")
		assert.NotEmpty(t, s.EncryptedAccessClientSecret)
		assert.NotContains(t, s.EncryptedAccessClientSecret, "super-secret-token-value")
	})

	t.Run("a local probe needs no token", func(t *testing.T) {
		s := &EmailValidationSettings{EndpointURL: "http://reacher:8080"}
		require.NoError(t, s.Validate("passphrase"))
		assert.Empty(t, s.EncryptedAccessClientSecret)
	})

	bad := map[string]*EmailValidationSettings{
		"no endpoint":                {},
		"not a URL":                  {EndpointURL: "validator"},
		"ftp scheme":                 {EndpointURL: "ftp://validator.test"},
		"credentials in the URL":     {EndpointURL: "https://user:pass@validator.test"},
		"a query in the URL":         {EndpointURL: "https://validator.test/?token=1"},
		"a client id without secret": {EndpointURL: "https://validator.test", AccessClientID: "id"},
		"a secret without client id": {EndpointURL: "https://validator.test", AccessClientSecret: "secret"},
		"a negative pace":            {EndpointURL: "https://validator.test", PacePerMinute: -1},
		"a pace over the maximum":    {EndpointURL: "https://validator.test", PacePerMinute: 61},
		"a negative daily cap":       {EndpointURL: "https://validator.test", DailyCap: -1},
		"a retry under 30 minutes":   {EndpointURL: "https://validator.test", UnknownRetryMinutes: 10},
		"a retry over a day":         {EndpointURL: "https://validator.test", UnknownRetryMinutes: 24*60 + 1},
		"another provider":           {EndpointURL: "https://validator.test", Provider: "zerobounce"},
	}
	for name, settings := range bad {
		t.Run("refuses "+name, func(t *testing.T) {
			assert.Error(t, settings.Validate("passphrase"))
		})
	}
}

func TestEmailValidationSettings_SecretRoundTrip(t *testing.T) {
	s := validEmailValidationSettings()
	require.NoError(t, s.Validate("passphrase"))
	stored, err := json.Marshal(s)
	require.NoError(t, err)
	assert.NotContains(t, string(stored), "super-secret-token-value", "the stored form holds no plaintext")

	var loaded EmailValidationSettings
	require.NoError(t, json.Unmarshal(stored, &loaded))
	require.NoError(t, loaded.DecryptSecretKeys("passphrase"))
	assert.Equal(t, "super-secret-token-value", loaded.AccessClientSecret)

	var wrong EmailValidationSettings
	require.NoError(t, json.Unmarshal(stored, &wrong))
	assert.Error(t, wrong.DecryptSecretKeys("another passphrase"), "the secret does not decrypt under another key")
}

func TestIntegration_EmailValidation(t *testing.T) {
	t.Run("validates, saves encrypted and loads decrypted", func(t *testing.T) {
		integration := Integration{
			ID: "int1", Name: "Email validation", Type: IntegrationTypeEmailValidation,
			EmailValidationSettings: validEmailValidationSettings(),
		}
		require.NoError(t, integration.Validate("key"))
		require.NoError(t, integration.BeforeSave("key"))

		stored, err := json.Marshal(integration)
		require.NoError(t, err)
		assert.NotContains(t, string(stored), "super-secret-token-value")

		var loaded Integration
		require.NoError(t, json.Unmarshal(stored, &loaded))
		require.NoError(t, loaded.AfterLoad("key"))
		assert.Equal(t, "super-secret-token-value", loaded.EmailValidationSettings.AccessClientSecret)
		assert.Equal(t, "abc123.access", loaded.EmailValidationSettings.AccessClientID)
	})

	t.Run("refuses a record without settings", func(t *testing.T) {
		integration := Integration{ID: "int1", Name: "x", Type: IntegrationTypeEmailValidation}
		assert.ErrorContains(t, integration.Validate("key"), "email validation settings are required")
	})

	t.Run("BeforeSave encrypts a secret that Validate did not see", func(t *testing.T) {
		integration := Integration{ID: "int1", Name: "x", Type: IntegrationTypeEmailValidation, EmailValidationSettings: validEmailValidationSettings()}
		require.NoError(t, integration.BeforeSave("key"))
		assert.Empty(t, integration.EmailValidationSettings.AccessClientSecret)
		assert.NotEmpty(t, integration.EmailValidationSettings.EncryptedAccessClientSecret)
	})
}

// The console and every API reader get the workspace through Redact: the decrypted secret is
// gone, and only the hint of its last characters (to tell which token is configured) is left.
func TestIntegration_EmailValidationRedact(t *testing.T) {
	integration := Integration{
		ID: "int1", Name: "x", Type: IntegrationTypeEmailValidation,
		EmailValidationSettings: validEmailValidationSettings(),
	}
	require.NoError(t, integration.BeforeSave("key"))
	require.NoError(t, integration.AfterLoad("key"))
	require.Equal(t, "super-secret-token-value", integration.EmailValidationSettings.AccessClientSecret)

	integration.Redact()

	wire, err := json.Marshal(integration)
	require.NoError(t, err)
	assert.NotContains(t, string(wire), "super-secret-token-value", "no plaintext in a response")
	assert.Empty(t, integration.EmailValidationSettings.AccessClientSecret)
	assert.Equal(t, "abc123.access", integration.EmailValidationSettings.AccessClientID, "the id is not a secret")
	assert.NotEmpty(t, integration.EmailValidationSettings.EncryptedAccessClientSecret, "the console can show it is configured")
	hint := integration.CredentialHints["email_validation.access_client_secret"]
	assert.NotEmpty(t, hint)
	assert.True(t, strings.HasSuffix("super-secret-token-value", hint))
	assert.Less(t, len(hint), len("super-secret-token-value"))

	// A workspace served to someone who is not yet a member carries no integration at all.
	ws := &Workspace{Integrations: []Integration{{ID: "int1", Name: "x", Type: IntegrationTypeEmailValidation, EmailValidationSettings: validEmailValidationSettings()}}}
	ws.RedactForPublic()
	publicWire, err := json.Marshal(ws)
	require.NoError(t, err)
	assert.NotContains(t, string(publicWire), "super-secret-token-value")
	assert.NotContains(t, string(publicWire), "abc123.access")
}

func TestCreateAndUpdateIntegrationRequests_EmailValidation(t *testing.T) {
	create := CreateIntegrationRequest{
		WorkspaceID: "ws", Name: "Email validation", Type: IntegrationTypeEmailValidation,
		EmailValidationSettings: validEmailValidationSettings(),
	}
	require.NoError(t, create.Validate("key"))

	missing := CreateIntegrationRequest{WorkspaceID: "ws", Name: "x", Type: IntegrationTypeEmailValidation}
	assert.ErrorContains(t, missing.Validate("key"), "email validation settings are required")

	// An update that leaves the secret blank keeps the stored one: the request alone is valid.
	update := UpdateIntegrationRequest{
		WorkspaceID: "ws", IntegrationID: "i", Name: "x",
		EmailValidationSettings: &EmailValidationSettings{EndpointURL: "https://validator.test", AccessClientID: "abc.access"},
	}
	assert.NoError(t, update.Validate("key"))
	update.EmailValidationSettings.PacePerMinute = 500
	assert.Error(t, update.Validate("key"))
}

// D18: the unknown page policy of a provider group is no_answer unless saved otherwise, also for
// settings saved before the field existed, and only the two values are accepted.
func TestEmailValidationSettings_UnknownPagePolicy(t *testing.T) {
	old := validEmailValidationSettings()
	require.NoError(t, json.Unmarshal([]byte(`{"endpoint_url":"https://v.example.test","groups":{"microsoft":{"method":"browser","unknown_policy":"not_checked"}}}`), old))
	for _, group := range EmailValidationGroupsInOrder {
		assert.Equal(t, EmailValidationUnknownPageNoAnswer, old.UnknownPagePolicyOf(group), "default for %s on settings saved before it existed", group)
	}
	assert.Equal(t, EmailValidationUnknownPageNoAnswer, (*EmailValidationSettings)(nil).UnknownPagePolicyOf(EmailValidationGroupMicrosoft))

	set := validEmailValidationSettings()
	set.Groups = map[string]*EmailValidationGroupSettings{EmailValidationGroupMicrosoft: {UnknownPagePolicy: EmailValidationUnknownPageNotChecked}}
	require.NoError(t, set.ValidateForUpdate())
	assert.Equal(t, EmailValidationUnknownPageNotChecked, set.UnknownPagePolicyOf(EmailValidationGroupMicrosoft))
	assert.Equal(t, EmailValidationUnknownPageNoAnswer, set.UnknownPagePolicyOf(EmailValidationGroupGmail), "per group")
	raw, err := json.Marshal(set)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"unknown_page_policy":"not_checked"`)

	set.Groups[EmailValidationGroupMicrosoft].UnknownPagePolicy = "reject"
	assert.Error(t, set.ValidateForUpdate(), "a value that is not no_answer or not_checked is refused")
	set.Groups[EmailValidationGroupMicrosoft].UnknownPagePolicy = ""
	assert.NoError(t, set.ValidateForUpdate(), "left out is the default")
}

// D19: the two limits of the Microsoft lane's stop are validated settings, 1 to 29, with their defaults
// (5 and 15) when absent, and are round-tripped.
func TestEmailValidationSettings_WebStopLimits(t *testing.T) {
	set := validEmailValidationSettings()
	assert.Equal(t, EmailValidationLaneLimits{A: 5, B: 15}, set.WebStopLimits(), "the defaults, also for settings saved before they existed")
	assert.Equal(t, EmailValidationLaneLimits{A: 5, B: 15}, (*EmailValidationSettings)(nil).WebStopLimits())
	set.WebStopMax, set.WebStopOutlookMax = 8, 20
	require.NoError(t, set.ValidateForUpdate())
	assert.Equal(t, EmailValidationLaneLimits{A: 8, B: 20}, set.WebStopLimits())
	raw, err := json.Marshal(set)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"web_stop_max":8`)
	assert.Contains(t, string(raw), `"web_stop_outlook_max":20`)
	for _, bad := range []int{-1, 30, 100} {
		set := validEmailValidationSettings()
		set.WebStopMax = bad
		assert.Error(t, set.ValidateForUpdate(), "web_stop_max %d", bad)
		set = validEmailValidationSettings()
		set.WebStopOutlookMax = bad
		assert.Error(t, set.ValidateForUpdate(), "web_stop_outlook_max %d", bad)
	}
	for _, good := range []int{1, 29} {
		set := validEmailValidationSettings()
		set.WebStopMax, set.WebStopOutlookMax = good, good
		assert.NoError(t, set.ValidateForUpdate())
	}
}

// The pause setting of a provider group: absent means false everywhere, a save that leaves it out
// keeps the stored value, and false sent is a value that is kept as sent.
func TestEmailValidationSettings_GroupPaused(t *testing.T) {
	yes := true
	set := validEmailValidationSettings()
	for _, group := range EmailValidationGroupsInOrder {
		assert.False(t, set.PausedOf(group), "absent means false for %s", group)
	}
	assert.False(t, (*EmailValidationSettings)(nil).PausedOf(EmailValidationGroupGmail))

	set.Groups = map[string]*EmailValidationGroupSettings{
		EmailValidationGroupGmail: {Paused: &yes},
		EmailValidationGroupYahoo: {Paused: &yes, Method: EmailValidationMethodOff},
	}
	require.NoError(t, set.ValidateForUpdate(), "every group may be paused, also with the method on")
	assert.True(t, set.PausedOf(EmailValidationGroupGmail))
	assert.True(t, set.PausedOf(EmailValidationGroupYahoo))
	raw, err := json.Marshal(set)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"paused":true`)

	// A save that does not name the field keeps it; false sent is kept as sent.
	stored := set
	keep := validEmailValidationSettings()
	keep.Groups = map[string]*EmailValidationGroupSettings{EmailValidationGroupGmail: {PacePerMinute: 3}}
	keep.KeepUnnamedFrom(stored)
	require.NotNil(t, keep.Groups[EmailValidationGroupGmail].Paused)
	assert.True(t, *keep.Groups[EmailValidationGroupGmail].Paused, "a save without the field keeps it")
	require.NotNil(t, keep.Groups[EmailValidationGroupYahoo].Paused, "a group the save leaves out entirely is kept as it is")
	assert.True(t, *keep.Groups[EmailValidationGroupYahoo].Paused)

	no := false
	unpause := validEmailValidationSettings()
	unpause.Groups = map[string]*EmailValidationGroupSettings{EmailValidationGroupGmail: {Paused: &no}}
	unpause.KeepUnnamedFrom(stored)
	require.NotNil(t, unpause.Groups[EmailValidationGroupGmail].Paused)
	assert.False(t, *unpause.Groups[EmailValidationGroupGmail].Paused, "false is a value and is kept as sent")
}

// Yahoo cannot be checked, for good: a save that names smtp or browser for it is refused with the
// reason, whatever else it names; off (the default) and paused are the only choices left. A stored
// smtp or browser of v55 reads as off everywhere.
func TestEmailValidationSettings_YahooCannotBeAsked(t *testing.T) {
	yes := true
	for _, method := range []string{EmailValidationMethodSMTP, EmailValidationMethodBrowser} {
		set := validEmailValidationSettings()
		set.Groups = map[string]*EmailValidationGroupSettings{EmailValidationGroupYahoo: {Method: method}}
		err := set.ValidateForUpdate()
		require.Error(t, err, "yahoo by %s", method)
		assert.Equal(t, EmailValidationYahooNotCheckableMessage, err.Error())
	}
	off := validEmailValidationSettings()
	off.Groups = map[string]*EmailValidationGroupSettings{EmailValidationGroupYahoo: {Method: EmailValidationMethodOff, Paused: &yes}}
	assert.NoError(t, off.ValidateForUpdate())

	old := validEmailValidationSettings()
	require.NoError(t, json.Unmarshal([]byte(`{"endpoint_url":"https://v.example.test","groups":{"yahoo":{"method":"smtp"}}}`), old))
	assert.Equal(t, EmailValidationMethodOff, old.MethodOf(EmailValidationGroupYahoo), "a stored smtp of v55 reads as off everywhere")
}
