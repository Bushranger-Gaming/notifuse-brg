package domain

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func createSettingsOf(t *testing.T, body string) *EmailValidationSettings {
	t.Helper()
	var s EmailValidationSettings
	require.NoError(t, json.Unmarshal([]byte(body), &s))
	return &s
}

// Round 10, A: the order of a create is one (PrepareCreate): encrypted secrets the caller sent are refused, server 1 is folded, the pairing is judged on the
// folded result, and nothing is encrypted until Validate does it, once.
func TestEmailValidationSettings_PrepareCreateOrder(t *testing.T) {
	t.Run("server 1 split between the top and its entry is folded before the pairing is judged", func(t *testing.T) {
		for name, body := range map[string]string{
			"id at the top":      `{"endpoint_url":"https://one.test","access_client_id":"id.one","servers":[{"id":1,"access_client_secret":"token-one"}]}`,
			"secret at the top":  `{"endpoint_url":"https://one.test","access_client_secret":"token-one","servers":[{"id":1,"access_client_id":"id.one"}]}`,
			"entry names it all": `{"servers":[{"id":1,"endpoint_url":"https://one.test","access_client_id":"id.one","access_client_secret":"token-one"}]}`,
		} {
			t.Run(name, func(t *testing.T) {
				s := createSettingsOf(t, body)
				require.NoError(t, s.PrepareCreate(0))
				assert.Equal(t, "https://one.test", s.EndpointURL)
				assert.Equal(t, "id.one", s.AccessClientID)
				assert.Equal(t, "token-one", s.AccessClientSecret, "still plain: Validate encrypts it, once")
				assert.Empty(t, s.EncryptedAccessClientSecret)
				require.NoError(t, s.Validate("key"))
				assert.Empty(t, s.AccessClientSecret)
				require.NoError(t, s.DecryptAccessClientSecret("key"))
				assert.Equal(t, "token-one", s.AccessClientSecret)
			})
		}
	})
	t.Run("two different plain secrets for server 1 are refused, each seen as sent", func(t *testing.T) {
		s := createSettingsOf(t, `{"endpoint_url":"https://one.test","access_client_id":"id.one","access_client_secret":"token-top","servers":[{"id":1,"access_client_secret":"token-entry"}]}`)
		err := s.PrepareCreate(0)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "access_client_secret")
		assert.Contains(t, err.Error(), "differ")
		assert.NotContains(t, err.Error(), "token-")
	})
	t.Run("an id without a secret is still refused, after the fold", func(t *testing.T) {
		s := createSettingsOf(t, `{"endpoint_url":"https://one.test","access_client_id":"id.one","servers":[{"id":1}]}`)
		assert.ErrorContains(t, s.PrepareCreate(0), "access client secret is required with an access client id")
	})
	t.Run("an encrypted secret is refused wherever the caller sent it", func(t *testing.T) {
		for name, s := range map[string]*EmailValidationSettings{
			"the top":         {EndpointURL: "https://one.test", AccessClientID: "id.one", EncryptedAccessClientSecret: "deadbeef"},
			"an entry":        {EndpointURL: "https://one.test", Servers: []EmailValidationServer{{Name: "Two", EndpointURL: "https://two.test", EncryptedAccessClientSecret: "deadbeef"}}},
			"the stored list": {EndpointURL: "https://one.test", OtherServers: []EmailValidationServer{{ID: 2, EndpointURL: "https://two.test", EncryptedAccessClientSecret: "deadbeef"}}},
		} {
			t.Run(name, func(t *testing.T) {
				assert.ErrorContains(t, s.PrepareCreate(0), EmailValidationSentEncryptedSecretMessage)
			})
		}
	})
	t.Run("the request's Validate changes nothing of the request and encrypts nothing", func(t *testing.T) {
		req := CreateIntegrationRequest{
			WorkspaceID: "ws", Name: "Checker", Type: IntegrationTypeEmailValidation,
			EmailValidationSettings: createSettingsOf(t, `{"endpoint_url":"https://one.test","access_client_id":"id.one","probe_ip":"203.0.113.1","servers":[{"id":1,"access_client_secret":"token-one"},{"name":"Two","endpoint_url":"https://two.test","probe_ip":"203.0.113.2"}]}`),
		}
		require.NoError(t, req.Validate("key"))
		assert.Empty(t, req.EmailValidationSettings.EncryptedAccessClientSecret, "nothing is encrypted by the request: the service does it once, when it stores")
		assert.Empty(t, req.EmailValidationSettings.AccessClientSecret, "server 1's secret is still in its entry")
		require.Len(t, req.EmailValidationSettings.Servers, 2, "the entries are the service's to fold")
		assert.Equal(t, "token-one", req.EmailValidationSettings.Servers[0].AccessClientSecret)
	})
}
