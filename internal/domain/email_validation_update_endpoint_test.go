package domain

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Round 5, B11: the JSON of an update that does not name endpoint_url keeps server 1's address, access id and probe_ip as stored (MergeServers); a create,
// which has nothing stored, still needs an address.
func TestEmailValidationSettings_MergeServersKeepsTheFirstServerWhenTheEndpointIsNotNamed(t *testing.T) {
	stored := &EmailValidationSettings{EndpointURL: "https://one.test", AccessClientID: "id.one", EncryptedAccessClientSecret: "sealed", ProbeIP: "203.0.113.1", Enabled: true}
	var update EmailValidationSettings
	require.NoError(t, json.Unmarshal([]byte(`{"daily_cap":5}`), &update))
	require.NoError(t, update.MergeServers(stored, 0))
	assert.Equal(t, "https://one.test", update.EndpointURL)
	assert.Equal(t, "id.one", update.AccessClientID)

	var named EmailValidationSettings
	require.NoError(t, json.Unmarshal([]byte(`{"endpoint_url":"","daily_cap":5}`), &named))
	require.NoError(t, named.MergeServers(stored, 0))
	assert.Empty(t, named.EndpointURL, "an empty address that is named is not filled in")
	require.Error(t, ValidateEmailValidationEndpoint(named.EndpointURL))

	var create EmailValidationSettings
	require.NoError(t, json.Unmarshal([]byte(`{"daily_cap":5}`), &create))
	require.NoError(t, create.MergeServers(nil, 0))
	assert.Empty(t, create.EndpointURL, "a create has nothing stored to keep: it still needs an address")
}

// The request's own judgement (before the stored settings are put back) lets an update that does not name endpoint_url pass, and refuses one that names
// it empty; a create is judged whole and still needs an address.
func TestEmailValidationSettings_ValidateForUpdateLetsAnUnnamedEndpointPass(t *testing.T) {
	var left, null, empty, create EmailValidationSettings
	require.NoError(t, json.Unmarshal([]byte(`{"daily_cap":5}`), &left))
	require.NoError(t, json.Unmarshal([]byte(`{"endpoint_url":null,"daily_cap":5}`), &null))
	require.NoError(t, json.Unmarshal([]byte(`{"endpoint_url":"","daily_cap":5}`), &empty))
	require.NoError(t, json.Unmarshal([]byte(`{"daily_cap":5}`), &create))
	assert.NoError(t, left.ValidateForUpdate())
	assert.NoError(t, null.ValidateForUpdate())
	assert.EqualError(t, empty.ValidateForUpdate(), "endpoint URL is required")
	assert.EqualError(t, create.Validate("pass"), "endpoint URL is required")
}

// B5: an encrypted secret that a save sends is the stored one (as left out) or refused; never stored from outside.
func TestEmailValidationSettings_TakeSentEncryptedSecrets(t *testing.T) {
	stored := &EmailValidationSettings{EndpointURL: "https://one.test", EncryptedAccessClientSecret: "seal-one", OtherServers: []EmailValidationServer{
		{ID: 2, EndpointURL: "https://two.test", EncryptedAccessClientSecret: "seal-two"}}}
	same := &EmailValidationSettings{EncryptedAccessClientSecret: "seal-one", Servers: []EmailValidationServer{{ID: 2, EncryptedAccessClientSecret: "seal-two"}, {ID: 1, EncryptedAccessClientSecret: "seal-one"}}}
	require.NoError(t, same.TakeSentEncryptedSecrets(stored))
	assert.Empty(t, same.EncryptedAccessClientSecret, "as left out")
	for _, e := range same.Servers {
		assert.Empty(t, e.EncryptedAccessClientSecret)
	}
	for name, s := range map[string]*EmailValidationSettings{
		"another value for server 1":            {EncryptedAccessClientSecret: "x"},
		"server 2's seal for server 1":          {EncryptedAccessClientSecret: "seal-two"},
		"another value in server 2's entry":     {Servers: []EmailValidationServer{{ID: 2, EncryptedAccessClientSecret: "x"}}},
		"server 1's seal in server 2's entry":   {Servers: []EmailValidationServer{{ID: 2, EncryptedAccessClientSecret: "seal-one"}}},
		"a seal in an entry with no id":         {Servers: []EmailValidationServer{{EncryptedAccessClientSecret: "seal-two"}}},
		"a seal in an entry of a server not in": {Servers: []EmailValidationServer{{ID: 9, EncryptedAccessClientSecret: "seal-two"}}},
	} {
		assert.EqualError(t, s.TakeSentEncryptedSecrets(stored), EmailValidationSentEncryptedSecretMessage, name)
	}
	assert.EqualError(t, (&EmailValidationSettings{EncryptedAccessClientSecret: "seal-one"}).TakeSentEncryptedSecrets(nil), EmailValidationSentEncryptedSecretMessage, "on a create every seal is another")
	assert.NoError(t, (&EmailValidationSettings{AccessClientSecret: "plain"}).TakeSentEncryptedSecrets(nil), "a plain secret is the way to change it")
}
