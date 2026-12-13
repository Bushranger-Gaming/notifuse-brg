package service

import (
	"net/textproto"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
)

// The header that switches the platform's own tracking off.
func TestSMTPService_SendEmail_ProviderTrackingHeader(t *testing.T) {
	str := func(s string) *string { return &s }
	cases := []struct {
		name       string
		platform   *string
		tracking   *string
		wantHeader string
		wantValue  string
	}{
		{"UniOne, not set", str("unione"), nil, "", ""},
		{"UniOne, cleared", str("unione"), str(""), "", ""},
		{"UniOne, off", str("unione"), str("off"), "X-UNIONE", `{"track_links":0,"track_read":0}`},
		{"Maileroo, not set", str("maileroo"), nil, "", ""},
		{"Maileroo, cleared", str("maileroo"), str(""), "", ""},
		{"Maileroo, off", str("maileroo"), str("off"), "X-Maileroo-Track", "no"},
		{"Postal, off (not a stored state: no header, no failure)", str("postal"), str("off"), "", ""},
		{"no platform, off (not a stored state)", nil, str("off"), "", ""},
		{"UniOne, an unknown word (not a stored state)", str("unione"), str("on"), "", ""},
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
