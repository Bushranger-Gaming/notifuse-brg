package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Round 3, point 5: a save that names server 1 only in `servers`, or names no server 1 at all (only another entry, or only remove_servers), passes
// without endpoint_url, access id or any other field of today at the top; the stored ones stay (the secret too). Through the real UpdateIntegration
// with the body of a request (the HTTP handler's twin of this is in internal/http).

func requireServerOneIsAsStored(t *testing.T, got *domain.EmailValidationSettings) {
	t.Helper()
	assert.Equal(t, "https://one.test", got.EndpointURL, "server 1's address stays")
	assert.Equal(t, "id.one", got.AccessClientID, "server 1's token id stays")
	assert.Equal(t, "203.0.113.1", got.ProbeIP)
	assert.Equal(t, 3, got.MailLanePerMinute)
	assert.Equal(t, 900, got.DailyCap)
	assert.True(t, got.Enabled)
	require.NoError(t, got.DecryptSecretKeys(serversPassphrase))
	assert.Equal(t, "token-one", got.AccessClientSecret, "server 1's secret stays")
}

func TestServers_ASaveThatNamesServerOneOnlyInServersKeepsTheFieldsOfToday(t *testing.T) {
	got, err := saveBody(t, storedServers(t), `{"servers":[{"id":1,"name":"First, renamed"}]}`, 0)
	require.NoError(t, err)
	assert.Equal(t, "First, renamed", serverOf(t, got, 1).Name)
	requireServerOneIsAsStored(t, got)
	assert.Equal(t, "token-two", serverOf(t, got, 2).AccessClientSecret)
	assert.Equal(t, "token-three", serverOf(t, got, 3).AccessClientSecret)
}

func TestServers_ASaveThatNamesNoServerOneKeepsTheFieldsOfToday(t *testing.T) {
	for name, c := range map[string]struct {
		body  string
		check func(t *testing.T, got *domain.EmailValidationSettings)
	}{
		"only another entry": {`{"servers":[{"id":2,"name":"Two, renamed","checks_per_minute":1}]}`, func(t *testing.T, got *domain.EmailValidationSettings) {
			assert.Equal(t, "Two, renamed", serverOf(t, got, 2).Name)
			assert.Equal(t, 1, serverOf(t, got, 2).ChecksPerMinute)
			assert.Equal(t, "Three", serverOf(t, got, 3).Name)
		}},
		"only another entry switched off": {`{"servers":[{"id":3,"enabled":false}]}`, func(t *testing.T, got *domain.EmailValidationSettings) {
			assert.False(t, serverOf(t, got, 3).On())
			assert.True(t, serverOf(t, got, 2).On())
		}},
		"only remove_servers": {`{"remove_servers":[3]}`, func(t *testing.T, got *domain.EmailValidationSettings) {
			assert.Equal(t, 2, got.ServerCount())
			_, there := got.ServerEntry(3)
			assert.False(t, there)
			assert.Equal(t, "token-two", serverOf(t, got, 2).AccessClientSecret)
		}},
		"another entry and a removal": {`{"servers":[{"id":2,"name":"Two, renamed"}],"remove_servers":[3]}`, func(t *testing.T, got *domain.EmailValidationSettings) {
			assert.Equal(t, 2, got.ServerCount())
			assert.Equal(t, "Two, renamed", serverOf(t, got, 2).Name)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := saveBody(t, storedServers(t), c.body, 0)
			require.NoError(t, err)
			requireServerOneIsAsStored(t, got)
			c.check(t, got)
			assert.Equal(t, "https://two.test", serverOf(t, got, 2).EndpointURL, "the others keep their addresses")
		})
	}
}
