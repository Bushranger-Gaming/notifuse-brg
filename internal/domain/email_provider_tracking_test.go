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

func TestPlatformHeader(t *testing.T) {
	const id = "kanga_0b0c"
	cases := []struct {
		name      string
		kind      EmailProviderKind
		platform  *string
		tracking  *string
		wantName  string
		wantValue string
	}{
		{"unione, not set: our id alone", EmailProviderKindSMTP, strPtr("unione"), nil, "X-UNIONE", `{"global_metadata":{"notifuse_message_id":"kanga_0b0c"}}`},
		{"unione, cleared: our id alone", EmailProviderKindSMTP, strPtr("unione"), strPtr(""), "X-UNIONE", `{"global_metadata":{"notifuse_message_id":"kanga_0b0c"}}`},
		{"unione, an unknown word: our id alone", EmailProviderKindSMTP, strPtr("unione"), strPtr("on"), "X-UNIONE", `{"global_metadata":{"notifuse_message_id":"kanga_0b0c"}}`},
		{"unione off: both in one header", EmailProviderKindSMTP, strPtr("unione"), strPtr("off"), "X-UNIONE",
			`{"global_metadata":{"notifuse_message_id":"kanga_0b0c"},"track_links":0,"track_read":0}`},
		{"maileroo off", EmailProviderKindSMTP, strPtr("maileroo"), strPtr("off"), "X-Maileroo-Track", "no"},
		{"maileroo, not set", EmailProviderKindSMTP, strPtr("maileroo"), nil, "", ""},
		{"maileroo, cleared", EmailProviderKindSMTP, strPtr("maileroo"), strPtr(""), "", ""},
		{"postal has no header", EmailProviderKindSMTP, strPtr("postal"), strPtr("off"), "", ""},
		{"no platform", EmailProviderKindSMTP, nil, strPtr("off"), "", ""},
		{"cleared platform", EmailProviderKindSMTP, strPtr(""), strPtr("off"), "", ""},
		{"not SMTP", EmailProviderKindSES, strPtr("unione"), strPtr("off"), "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := trackingProvider(tc.kind, tc.platform, tc.tracking)
			name, value, ok := p.PlatformHeader(id)
			assert.Equal(t, tc.wantName != "", ok)
			assert.Equal(t, tc.wantName, name)
			assert.Equal(t, tc.wantValue, value)
		})
	}

	t.Run("an id with marks of JSON in it stays one value, on one line", func(t *testing.T) {
		const odd = "a\"b\\c\nd}"
		p := trackingProvider(EmailProviderKindSMTP, strPtr("unione"), nil)
		_, value, ok := p.PlatformHeader(odd)
		require.True(t, ok)
		assert.NotContains(t, value, "\n")
		var decoded struct {
			Metadata map[string]string `json:"global_metadata"`
		}
		require.NoError(t, json.Unmarshal([]byte(value), &decoded))
		assert.Equal(t, map[string]string{UniOneMessageIDKey: odd}, decoded.Metadata)
	})

	t.Run("without an id UniOne gets the tracking fields or nothing", func(t *testing.T) {
		p := trackingProvider(EmailProviderKindSMTP, strPtr("unione"), strPtr("off"))
		_, value, _ := p.PlatformHeader("")
		assert.Equal(t, `{"track_links":0,"track_read":0}`, value)
		p.ProviderTracking = nil
		_, _, ok := p.PlatformHeader("")
		assert.False(t, ok)
	})

	t.Run("a nil provider gives nothing", func(t *testing.T) {
		var p *EmailProvider
		_, _, ok := p.PlatformHeader(id)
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

// The two new words are never the bounce stop's business: the cold mail that goes through them is what
// the stop is for, so the rule that leaves a platform out refuses them.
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

	for _, platform := range []string{MailPlatformUniOne, MailPlatformMaileroo} {
		rules.BounceStopSkipPlatforms = []string{platform}
		err := rules.Validate()
		require.Error(t, err, platform)
		assert.Contains(t, err.Error(), "bounce_stop_skip_platforms: the 5% stop can't leave out")
	}
	rules.BounceStopSkipPlatforms = []string{MailPlatformPostal}
	assert.NoError(t, rules.Validate())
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
