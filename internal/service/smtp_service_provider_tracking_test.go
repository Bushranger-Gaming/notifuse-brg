package service

import (
	"net/textproto"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
)

// The header for the mail platform: our message id for UniOne, and its tracking switched off where the
// integration says so.
func TestSMTPService_SendEmail_PlatformHeader(t *testing.T) {
	str := func(s string) *string { return &s }
	cases := []struct {
		name       string
		platform   *string
		tracking   *string
		wantHeader string
		wantValue  string
	}{
		{"UniOne, not set", str("unione"), nil, "X-UNIONE", `{"global_metadata":{"notifuse_message_id":"kanga_6f1d8c1e-3a5b-4a39-9a57-0d7a6b3b9c10"}}`},
		{"UniOne, cleared", str("unione"), str(""), "X-UNIONE", `{"global_metadata":{"notifuse_message_id":"kanga_6f1d8c1e-3a5b-4a39-9a57-0d7a6b3b9c10"}}`},
		{"UniOne, off", str("unione"), str("off"), "X-UNIONE",
			`{"global_metadata":{"notifuse_message_id":"kanga_6f1d8c1e-3a5b-4a39-9a57-0d7a6b3b9c10"},"track_links":0,"track_read":0}`},
		{"Maileroo, not set", str("maileroo"), nil, "", ""},
		{"Maileroo, cleared", str("maileroo"), str(""), "", ""},
		{"Maileroo, off", str("maileroo"), str("off"), "X-Maileroo-Track", "no"},
		{"Postal, off (not a stored state: no header, no failure)", str("postal"), str("off"), "", ""},
		{"no platform, off (not a stored state)", nil, str("off"), "", ""},
		{"UniOne, an unknown word (not a stored state)", str("unione"), str("on"), "X-UNIONE", `{"global_metadata":{"notifuse_message_id":"kanga_6f1d8c1e-3a5b-4a39-9a57-0d7a6b3b9c10"}}`},
		{"nothing set at all", nil, nil, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provider := &domain.EmailProvider{Platform: tc.platform, ProviderTracking: tc.tracking}
			msg := sendThroughMock(t, provider, nil)
			for _, header := range []string{"X-UNIONE", "X-Maileroo-Track"} {
				if header == tc.wantHeader {
					assert.Equal(t, tc.wantValue, msg.header.Get(header))
					continue
				}
				assert.Empty(t, textproto.MIMEHeader(msg.header).Values(header), "%s must not be sent", header)
			}
		})
	}
}
