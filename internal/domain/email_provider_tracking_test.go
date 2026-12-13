package domain

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// provider_tracking says whether the email tells UniOne or Maileroo not to track by itself. It
// changes nothing until somebody sets it, and "off" is only stored where a send can honour it.

func trackingProvider(kind EmailProviderKind, platform, tracking *string) EmailProvider {
	p := providerWithSenders(EmailSender{ID: senderID1, Email: "news@example.com", Name: "News", IsDefault: true})
	p.Kind = kind
	if kind != EmailProviderKindSMTP {
		p.SMTP = nil
		p.SES = &AmazonSESSettings{Region: "us-east-1", AccessKey: "key", SecretKey: "secret"}
		p.Kind = EmailProviderKindSES
	}
	p.Platform = platform
	p.ProviderTracking = tracking
	return p
}

func TestKnownMailPlatformsHoldUniOneAndMaileroo(t *testing.T) {
	assert.True(t, KnownMailPlatform("postal"))
	assert.True(t, KnownMailPlatform("unione"))
	assert.True(t, KnownMailPlatform("maileroo"))
	assert.False(t, KnownMailPlatform("UniOne"), "the words are exact")
	assert.False(t, KnownMailPlatform(""))
}

func TestProviderTrackingHeader(t *testing.T) {
	cases := []struct {
		name       string
		kind       EmailProviderKind
		platform   *string
		tracking   *string
		wantName   string
		wantValue  string
		wantHeader bool
	}{
		{"unione off", EmailProviderKindSMTP, strPtr("unione"), strPtr("off"), "X-UNIONE", `{"track_links":0,"track_read":0}`, true},
		{"maileroo off", EmailProviderKindSMTP, strPtr("maileroo"), strPtr("off"), "X-Maileroo-Track", "no", true},
		{"unione, not set", EmailProviderKindSMTP, strPtr("unione"), nil, "", "", false},
		{"unione, cleared", EmailProviderKindSMTP, strPtr("unione"), strPtr(""), "", "", false},
		{"maileroo, not set", EmailProviderKindSMTP, strPtr("maileroo"), nil, "", "", false},
		{"maileroo, cleared", EmailProviderKindSMTP, strPtr("maileroo"), strPtr(""), "", "", false},
		{"postal has no header", EmailProviderKindSMTP, strPtr("postal"), strPtr("off"), "", "", false},
		{"no platform", EmailProviderKindSMTP, nil, strPtr("off"), "", "", false},
		{"cleared platform", EmailProviderKindSMTP, strPtr(""), strPtr("off"), "", "", false},
		{"an unknown word", EmailProviderKindSMTP, strPtr("unione"), strPtr("on"), "", "", false},
		{"not SMTP", EmailProviderKindSES, strPtr("unione"), strPtr("off"), "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := trackingProvider(tc.kind, tc.platform, tc.tracking)
			name, value, ok := p.ProviderTrackingHeader()
			assert.Equal(t, tc.wantHeader, ok)
			assert.Equal(t, tc.wantName, name)
			assert.Equal(t, tc.wantValue, value)
		})
	}

	t.Run("the UniOne value is valid JSON", func(t *testing.T) {
		p := trackingProvider(EmailProviderKindSMTP, strPtr("unione"), strPtr("off"))
		_, value, _ := p.ProviderTrackingHeader()
		var decoded map[string]int
		require.NoError(t, json.Unmarshal([]byte(value), &decoded))
		assert.Equal(t, map[string]int{"track_links": 0, "track_read": 0}, decoded)
	})

	t.Run("a nil provider gives nothing", func(t *testing.T) {
		var p *EmailProvider
		_, _, ok := p.ProviderTrackingHeader()
		assert.False(t, ok)
	})
}

func TestEmailProviderValidate_ProviderTracking(t *testing.T) {
	cases := []struct {
		name     string
		kind     EmailProviderKind
		platform *string
		tracking *string
		wantErr  string
	}{
		{"absent, no platform", EmailProviderKindSMTP, nil, nil, ""},
		{"cleared, no platform", EmailProviderKindSMTP, nil, strPtr(""), ""},
		{"cleared, on postal", EmailProviderKindSMTP, strPtr("postal"), strPtr(""), ""},
		{"off on unione", EmailProviderKindSMTP, strPtr("unione"), strPtr("off"), ""},
		{"off on maileroo", EmailProviderKindSMTP, strPtr("maileroo"), strPtr("off"), ""},
		{"off without a platform", EmailProviderKindSMTP, nil, strPtr("off"), "needs an SMTP integration whose platform is unione or maileroo"},
		{"off with the platform cleared", EmailProviderKindSMTP, strPtr(""), strPtr("off"), "needs an SMTP integration whose platform is unione or maileroo"},
		{"off on postal", EmailProviderKindSMTP, strPtr("postal"), strPtr("off"), "needs an SMTP integration whose platform is unione or maileroo"},
		{"off on a provider that is not SMTP", EmailProviderKindSES, strPtr("unione"), strPtr("off"), "needs an SMTP integration whose platform is unione or maileroo"},
		{"an unknown word", EmailProviderKindSMTP, strPtr("unione"), strPtr("on"), `provider_tracking must be "off"`},
		{"capitals are not the word", EmailProviderKindSMTP, strPtr("unione"), strPtr("OFF"), `provider_tracking must be "off"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := trackingProvider(tc.kind, tc.platform, tc.tracking)
			err := p.Validate("passphrase")
			if tc.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}

	t.Run("also on a provider that is not configured", func(t *testing.T) {
		p := EmailProvider{ProviderTracking: strPtr("off"), Platform: strPtr("unione")}
		err := p.Validate("passphrase")
		require.Error(t, err, "off needs an SMTP integration, whatever else is missing")
		assert.Contains(t, err.Error(), "needs an SMTP integration")
	})
}

func TestEmailProvider_ProviderTrackingJSON(t *testing.T) {
	t.Run("absent stays nil, and is not written back", func(t *testing.T) {
		var p EmailProvider
		require.NoError(t, json.Unmarshal([]byte(`{"kind":"smtp"}`), &p))
		assert.Nil(t, p.ProviderTracking)
		out, err := json.Marshal(p)
		require.NoError(t, err)
		assert.NotContains(t, string(out), "provider_tracking")
	})
	t.Run("an empty string is not absent", func(t *testing.T) {
		var p EmailProvider
		require.NoError(t, json.Unmarshal([]byte(`{"kind":"smtp","provider_tracking":""}`), &p))
		require.NotNil(t, p.ProviderTracking)
		assert.Equal(t, "", *p.ProviderTracking)
	})
	t.Run("off round-trips", func(t *testing.T) {
		var p EmailProvider
		require.NoError(t, json.Unmarshal([]byte(`{"kind":"smtp","platform":"unione","provider_tracking":"off"}`), &p))
		out, err := json.Marshal(p)
		require.NoError(t, err)
		assert.Contains(t, string(out), `"provider_tracking":"off"`)
	})
}

// The two new words are known to the sending rule, and change nothing there until somebody
// names them in bounce_stop_skip_platforms.
func TestNewPlatformsChangeNothingInTheBounceStop(t *testing.T) {
	rules := DefaultSendingRules()
	assert.Empty(t, rules.BounceStopSkipPlatforms)
	for _, platform := range []string{MailPlatformUniOne, MailPlatformMaileroo} {
		assert.False(t, rules.SkipsPlatform(platform), platform)
	}

	unione, maileroo := MailPlatformUniOne, MailPlatformMaileroo
	workspace := &Workspace{Integrations: Integrations{
		{ID: "uni", Type: IntegrationTypeEmail, EmailProvider: EmailProvider{Platform: &unione, ProviderTracking: strPtr("off")}},
		{ID: "mro", Type: IntegrationTypeEmail, EmailProvider: EmailProvider{Platform: &maileroo}},
	}}
	assert.Empty(t, rules.SkippedIntegrations(workspace), "the default rule leaves nothing out")

	rules.BounceStopSkipPlatforms = []string{MailPlatformPostal}
	assert.Empty(t, rules.SkippedIntegrations(workspace), "naming Postal does not name them")

	rules.BounceStopSkipPlatforms = []string{MailPlatformUniOne}
	assert.Equal(t, map[string]bool{"uni": true}, rules.SkippedIntegrations(workspace), "only when somebody names the word")
}

// The update request is checked before the service has put the stored platform back, so a save
// that names "off" and leaves the platform out is not refused there: the stored platform decides,
// and the service checks it.
func TestUpdateIntegrationRequestValidate_ProviderTracking(t *testing.T) {
	request := func(platform, tracking *string) UpdateIntegrationRequest {
		return UpdateIntegrationRequest{
			WorkspaceID: "ws", IntegrationID: "int", Name: "Mail",
			Provider: trackingProvider(EmailProviderKindSMTP, platform, tracking),
		}
	}
	for _, tc := range []struct {
		name      string
		platform  *string
		tracking  *string
		wantError bool
	}{
		{"off, platform left out", nil, strPtr("off"), false},
		{"off, platform named", strPtr("maileroo"), strPtr("off"), false},
		{"off, platform postal", strPtr("postal"), strPtr("off"), true},
		{"off, platform cleared", strPtr(""), strPtr("off"), true},
		{"an unknown word", nil, strPtr("on"), true},
		{"cleared", nil, strPtr(""), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := request(tc.platform, tc.tracking)
			err := req.Validate("passphrase")
			if tc.wantError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}
