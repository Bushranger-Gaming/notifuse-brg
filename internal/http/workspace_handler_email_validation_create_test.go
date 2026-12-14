package http

// Point 1 of round 9: a create of an email validation integration through the REAL route (the handler runs the request's Validate, which encrypts the plain
// secret, and then the real WorkspaceService). The service refused every encrypted secret on a create, so every create with a secret came back 400: the
// refusal belongs to what the CALLER sent, before the request's Validate encrypts the plain secret into the same field. The service tests of the create
// built the request without Validate (TestWorkspaceService_CreateEmailValidationIntegration and the create of TestServers_ACreateNeverReusesAnIdOfAnOldStateRow),
// so they never met the encrypted secret that the request's Validate leaves.

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

func createBodyOf(settings string) string {
	return `{"workspace_id":"ws-1","name":"Checker","type":"email_validation","email_validation_settings":` + settings + `}`
}

func TestWorkspaceHandler_CreateIntegration_AnEmailValidationWithAPlainSecretIsCreated(t *testing.T) {
	s := newCheckerSwitchServer(t, nil)
	rec := s.do("/api/workspaces.createIntegration", createBodyOf(`{"endpoint_url":"https://one.test","access_client_id":"id.one","access_client_secret":"token-one",`+
		`"enabled":true,"probe_ip":"203.0.113.1","servers":[{"name":"Two","endpoint_url":"https://two.test","access_client_id":"id.two","access_client_secret":"token-two","probe_ip":"203.0.113.2"}]}`))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.Equal(t, 1, *s.writes)
	got := (*s.saved).Integrations[0].EmailValidationSettings
	require.NotNil(t, got)
	assert.Empty(t, got.AccessClientSecret, "no plain secret is written")
	assert.NotEmpty(t, got.EncryptedAccessClientSecret, "server 1's secret is written encrypted")
	require.Len(t, got.OtherServers, 1, "the server of the create is in the list")
	assert.Equal(t, 2, got.OtherServers[0].ID)
	assert.Empty(t, got.OtherServers[0].AccessClientSecret)
	assert.NotEmpty(t, got.OtherServers[0].EncryptedAccessClientSecret, "and so is its secret")
	require.NoError(t, got.DecryptSecretKeys(serversPassphrase))
	assert.Equal(t, "token-one", got.AccessClientSecret)
	assert.Equal(t, "token-two", got.OtherServers[0].AccessClientSecret)
}

// An encrypted secret is never stored from outside: what the caller sends is refused, at the top and in an entry of servers, with the sentence, and nothing is written.
func TestWorkspaceHandler_CreateIntegration_AnEncryptedSecretSentByTheCallerIsRefused(t *testing.T) {
	for name, body := range map[string]string{
		"server 1, alone":            `{"endpoint_url":"https://one.test","access_client_id":"id.one","encrypted_access_client_secret":"deadbeef"}`,
		"server 1, with a plain one": `{"endpoint_url":"https://one.test","access_client_id":"id.one","access_client_secret":"token-one","encrypted_access_client_secret":"deadbeef"}`,
		"a server of the create":     `{"endpoint_url":"https://one.test","servers":[{"name":"Two","endpoint_url":"https://two.test","access_client_id":"id.two","encrypted_access_client_secret":"deadbeef"}]}`,
		"a server next to a plain one": `{"endpoint_url":"https://one.test","access_client_id":"id.one","access_client_secret":"token-one",` +
			`"servers":[{"name":"Two","endpoint_url":"https://two.test","access_client_id":"id.two","access_client_secret":"token-two","encrypted_access_client_secret":"deadbeef"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			s := newCheckerSwitchServer(t, nil)
			rec := s.do("/api/workspaces.createIntegration", createBodyOf(body))
			assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), domain.EmailValidationSentEncryptedSecretMessage)
			assert.Zero(t, *s.writes, "nothing is written")
		})
	}
}
