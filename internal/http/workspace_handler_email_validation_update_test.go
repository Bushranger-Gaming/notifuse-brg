package http

// Round 5, B11 (the CRM Console's live check): an update that names none of `servers`, `remove_servers` and the top fields of server 1 (only the daily
// cap, a provider's pace, the switch...) used to be refused with "endpoint URL is required". When the JSON of an update does not name endpoint_url
// (left out, or null), server 1's address, access id, secret and probe_ip stay as stored, whatever else it names, and so does every other server with its
// secret. An endpoint_url sent as "" is named, and stays refused. Through the real handler and the real WorkspaceService, as the console sends it.

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

func requireEveryServerAsStored(t *testing.T, got *domain.EmailValidationSettings) {
	t.Helper()
	assert.Equal(t, "https://one.test", got.EndpointURL, "server 1's address stays")
	assert.Equal(t, "id.one", got.AccessClientID)
	assert.Equal(t, "token-one", got.AccessClientSecret, "server 1's secret stays")
	assert.Equal(t, "203.0.113.1", got.ProbeIP)
	require.Len(t, got.OtherServers, 2)
	assert.Equal(t, "https://two.test", got.OtherServers[0].EndpointURL)
	assert.Equal(t, "id.two", got.OtherServers[0].AccessClientID)
	assert.Equal(t, "token-two", got.OtherServers[0].AccessClientSecret, "server 2's secret stays")
	assert.Equal(t, "https://three.test", got.OtherServers[1].EndpointURL)
	assert.Equal(t, "token-three", got.OtherServers[1].AccessClientSecret, "server 3's secret stays")
	assert.Equal(t, 3, got.LastServerID)
}

func TestWorkspaceHandler_UpdateIntegration_AnUpdateThatDoesNotNameTheEndpointKeepsEveryServerAsStored(t *testing.T) {
	for name, c := range map[string]struct {
		body  string
		check func(t *testing.T, got *domain.EmailValidationSettings)
	}{
		"only daily_cap": {`{"daily_cap":500}`, func(t *testing.T, got *domain.EmailValidationSettings) {
			assert.Equal(t, 500, got.DailyCap, "what it names is saved")
			assert.True(t, got.Enabled)
		}},
		"only unknown_retry_minutes": {`{"unknown_retry_minutes":45}`, func(t *testing.T, got *domain.EmailValidationSettings) {
			assert.Equal(t, 45, got.UnknownRetryMinutes)
			assert.Equal(t, 900, got.DailyCap, "and what it does not name stays")
		}},
		"only one provider's pace": {`{"groups":{"gmail":{"pace_per_minute":2}}}`, func(t *testing.T, got *domain.EmailValidationSettings) {
			require.NotNil(t, got.Groups[domain.EmailValidationGroupGmail])
			assert.Equal(t, 2, got.Groups[domain.EmailValidationGroupGmail].PacePerMinute)
			assert.Equal(t, 900, got.DailyCap)
		}},
		"only enabled=false": {`{"enabled":false}`, func(t *testing.T, got *domain.EmailValidationSettings) {
			assert.False(t, got.Enabled)
			assert.Equal(t, 900, got.DailyCap)
		}},
		"endpoint_url null is left out": {`{"endpoint_url":null,"daily_cap":500}`, func(t *testing.T, got *domain.EmailValidationSettings) {
			assert.Equal(t, 500, got.DailyCap)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newCheckerSwitchServer(t, storedChecker(t))
			got := saved(t, s, s.do("/api/workspaces.updateIntegration", settingsBody(c.body)))
			requireEveryServerAsStored(t, got)
			c.check(t, got)
			assert.Equal(t, 3, got.MailLanePerMinute, "server 1's number stays")
		})
	}
}

// An endpoint_url that is named with nothing in it is a choice and is refused as before, and the form that names the endpoint is as it was.
func TestWorkspaceHandler_UpdateIntegration_AnEmptyEndpointNamedIsStillRefused(t *testing.T) {
	s := newCheckerSwitchServer(t, storedChecker(t))
	rec := s.do("/api/workspaces.updateIntegration", settingsBody(`{"endpoint_url":"","daily_cap":500}`))
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "endpoint URL is required")
	assert.Zero(t, *s.writes, "nothing is written")

	s = newCheckerSwitchServer(t, storedChecker(t))
	got := saved(t, s, s.do("/api/workspaces.updateIntegration", settingsBody(`{"endpoint_url":"https://one.test","access_client_id":"id.one","daily_cap":500}`)))
	assert.Equal(t, 500, got.DailyCap)
	requireEveryServerAsStored(t, got)
}
