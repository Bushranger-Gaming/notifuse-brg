package service

import (
	"context"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Round 10, A: the service refuses, itself, every encrypted secret its caller sends on a create, whoever the caller is: the request's Validate refuses them
// too (and encrypts nothing), but a direct caller of the service never ran it. Nothing is read or written: the refusal is before the workspace is asked for.
func TestWorkspaceService_CreateEmailValidationIntegration_AnEncryptedSecretSentDirectlyIsRefused(t *testing.T) {
	for name, settings := range map[string]*domain.EmailValidationSettings{
		"server 1 at the top": {
			EndpointURL: "https://one.test", AccessClientID: "id.one", EncryptedAccessClientSecret: "deadbeef",
		},
		"server 1 at the top next to a plain secret": {
			EndpointURL: "https://one.test", AccessClientID: "id.one", AccessClientSecret: "token-one", EncryptedAccessClientSecret: "deadbeef",
		},
		"the entry of server 1": {
			EndpointURL: "https://one.test", AccessClientID: "id.one", AccessClientSecret: "token-one",
			Servers: []domain.EmailValidationServer{{ID: 1, EncryptedAccessClientSecret: "deadbeef"}},
		},
		"a server of the create": {
			EndpointURL: "https://one.test",
			Servers:     []domain.EmailValidationServer{{Name: "Two", EndpointURL: "https://two.test", AccessClientID: "id.two", EncryptedAccessClientSecret: "deadbeef"}},
		},
		"a server of other_servers, with no servers named": {
			EndpointURL: "https://one.test", AccessClientID: "id.one", AccessClientSecret: "token-one",
			OtherServers: []domain.EmailValidationServer{{ID: 2, Name: "Two", EndpointURL: "https://two.test", AccessClientID: "id.two", EncryptedAccessClientSecret: "deadbeef"}},
		},
		"a server of other_servers, with servers named": {
			EndpointURL: "https://one.test", AccessClientID: "id.one", AccessClientSecret: "token-one",
			Servers:      []domain.EmailValidationServer{{Name: "Three", EndpointURL: "https://three.test"}},
			OtherServers: []domain.EmailValidationServer{{ID: 2, Name: "Two", EndpointURL: "https://two.test", AccessClientID: "id.two", EncryptedAccessClientSecret: "deadbeef"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			svc, _, auth := newWorkspaceServiceForEmailValidation(t) // the repository has no expectation: asking it anything fails the test
			asOwner(auth)
			_, err := svc.CreateIntegration(context.Background(), domain.CreateIntegrationRequest{
				WorkspaceID: "ws1", Name: "Email validation", Type: domain.IntegrationTypeEmailValidation, EmailValidationSettings: settings,
			})
			var invalid domain.ValidationError
			require.ErrorAs(t, err, &invalid)
			assert.Contains(t, err.Error(), domain.EmailValidationSentEncryptedSecretMessage)
		})
	}
}

// A create that is sent plain secrets only is stored with every one of them encrypted, once, whichever way the caller sent them (direct, no request Validate).
func TestWorkspaceService_CreateEmailValidationIntegration_PlainSecretsSentDirectlyAreEncryptedOnce(t *testing.T) {
	svc, repo, auth := newWorkspaceServiceForEmailValidation(t)
	asOwner(auth)
	repo.EXPECT().GetByID(gomock.Any(), "ws1").Return(&domain.Workspace{ID: "ws1"}, nil)
	var got *domain.EmailValidationSettings
	repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ws *domain.Workspace) error {
		got = ws.Integrations[0].EmailValidationSettings
		return nil
	})
	_, err := svc.CreateIntegration(context.Background(), domain.CreateIntegrationRequest{
		WorkspaceID: "ws1", Name: "Email validation", Type: domain.IntegrationTypeEmailValidation,
		EmailValidationSettings: &domain.EmailValidationSettings{
			EndpointURL: "https://one.test", AccessClientID: "id.one", AccessClientSecret: "token-one",
		},
	})
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Empty(t, got.AccessClientSecret)
	assert.NotEmpty(t, got.EncryptedAccessClientSecret)
	require.NoError(t, got.DecryptSecretKeys(serversPassphrase))
	assert.Equal(t, "token-one", got.AccessClientSecret)
}
