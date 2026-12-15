package domain

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Round 3, point 10: what the API answers about the servers is `servers`; the stored shape (other_servers, last_server_id, server_name, server_off)
// never leaves, and no secret of any server, plain or encrypted, leaves with it.
func TestRedactServers_TheStoredShapeNeverLeavesTheAPI(t *testing.T) {
	off := false
	settings := &EmailValidationSettings{
		EndpointURL: "https://one.test", AccessClientID: "id.one", EncryptedAccessClientSecret: "enc-one", ServerName: "Main", ServerOff: true, LastServerID: 3,
		OtherServers: []EmailValidationServer{
			{ID: 2, Name: "Two", EndpointURL: "https://two.test", AccessClientID: "id.two", EncryptedAccessClientSecret: "enc-two", ProbeIP: "203.0.113.2", Enabled: &off, ChecksPerMinute: 2},
		},
	}
	integration := &Integration{ID: "i", Type: IntegrationTypeEmailValidation, EmailValidationSettings: settings}
	integration.Redact()
	raw, err := json.Marshal(integration.EmailValidationSettings)
	require.NoError(t, err)
	var answered map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &answered))
	for _, key := range []string{"other_servers", "last_server_id", "server_name", "server_off", "remove_servers"} {
		assert.NotContains(t, answered, key, "the API never answers %s", key)
	}
	require.Contains(t, answered, "servers")
	var servers []EmailValidationServer
	require.NoError(t, json.Unmarshal(answered["servers"], &servers))
	require.Len(t, servers, 2)
	assert.Equal(t, "Main", servers[0].Name, "server 1's name is in its entry")
	assert.False(t, servers[0].On(), "and its switch")
	assert.Equal(t, "Two", servers[1].Name)
	assert.NotContains(t, string(raw), "enc-two", "no secret of another server")
	// The stored settings themselves were not touched by the answer being made.
	assert.Equal(t, "Main", settings.ServerName)
	assert.Len(t, settings.OtherServers, 1)
}

// A save never takes the four keys.
func TestIgnoreStoredShape(t *testing.T) {
	var s EmailValidationSettings
	require.NoError(t, json.Unmarshal([]byte(`{"endpoint_url":"https://one.test","other_servers":[{"id":2}],"last_server_id":9,"server_name":"x","server_off":true}`), &s))
	require.Len(t, s.OtherServers, 1, "decoded: the stored shape is how the settings are read back from the database")
	s.IgnoreStoredShape()
	assert.Empty(t, s.OtherServers)
	assert.Zero(t, s.LastServerID)
	assert.Empty(t, s.ServerName)
	assert.False(t, s.ServerOff)
	assert.Equal(t, "https://one.test", s.EndpointURL)
	var none *EmailValidationSettings
	none.IgnoreStoredShape() // no panic
}
