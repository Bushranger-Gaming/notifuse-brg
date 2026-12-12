package service

import (
	"context"
	"testing"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Saving an email validation integration whose endpoint ADDRESS changed without typing the
// access secret again. The stored secret belongs to the stored address: handing it to a new
// host, scheme or port would send the token to a server that never had it. A path difference
// alone is the same server and keeps the stored secret, as before.

func newEndpointFixture(t *testing.T, stored *domain.EmailValidationSettings) (
	*WorkspaceService, *gomock.Controller, *mocks.MockWorkspaceRepository, **domain.Workspace, *int,
) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	const workspaceID = "testworkspace"
	const integrationID = "integration123"

	mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()

	svc := NewWorkspaceService(
		mockRepo,
		mocks.NewMockUserRepository(ctrl),
		mocks.NewMockTaskRepository(ctrl),
		mockLogger,
		mocks.NewMockUserServiceInterface(ctrl),
		mockAuthService,
		pkgmocks.NewMockMailer(ctrl),
		&config.Config{RootEmail: "root@example.com"},
		mocks.NewMockContactService(ctrl),
		mocks.NewMockListService(ctrl),
		mocks.NewMockContactListService(ctrl),
		mocks.NewMockTemplateService(ctrl),
		mocks.NewMockWebhookRegistrationService(ctrl),
		"secret_key",
		&SupabaseService{},
		&DNSVerificationService{},
		&BlogService{},
		fullyLicensedProvider(ctrl),
	)

	ctx := context.Background()
	mockAuthService.EXPECT().
		AuthenticateUserForWorkspace(ctx, workspaceID).
		Return(ctx, &domain.User{ID: "u1"}, &domain.UserWorkspace{
			UserID: "u1", WorkspaceID: workspaceID, Role: "owner",
		}, nil)

	mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(&domain.Workspace{
		ID:   workspaceID,
		Name: "Test",
		Integrations: domain.Integrations{{
			ID:                       integrationID,
			Name:                     "Email validation",
			Type:                     domain.IntegrationTypeEmailValidation,
			EmailValidationSettings: stored,
		}},
	}, nil)

	var saved *domain.Workspace
	updates := 0
	mockRepo.EXPECT().Update(ctx, gomock.Any()).
		DoAndReturn(func(_ context.Context, w *domain.Workspace) error {
			updates++
			saved = w
			return nil
		}).
		AnyTimes()

	return svc, ctrl, mockRepo, &saved, &updates
}

func storedEndpointSettings() *domain.EmailValidationSettings {
	return &domain.EmailValidationSettings{
		EndpointURL:                 "https://validator-api.example.test",
		AccessClientID:              "abc123.access",
		EncryptedAccessClientSecret: "STORED",
		Enabled:                     true,
	}
}

func TestUpdateIntegration_EmailValidationEndpointAddressChangedNeedsTheSecretAgain(t *testing.T) {
	t.Run("a changed host with a blank secret is refused and nothing is saved", func(t *testing.T) {
		svc, _, _, _, updates := newEndpointFixture(t, storedEndpointSettings())

		err := svc.UpdateIntegration(context.Background(), domain.UpdateIntegrationRequest{
			WorkspaceID:   "testworkspace",
			IntegrationID: "integration123",
			Name:          "Email validation",
			EmailValidationSettings: &domain.EmailValidationSettings{
				EndpointURL:    "https://validator-api.other.test",
				AccessClientID: "abc123.access",
				Enabled:        true,
			},
		})

		require.Error(t, err)
		assert.Contains(t, err.Error(), domain.EmailValidationSecretRequiredMessage)
		assert.Equal(t, 0, *updates, "the workspace must not be saved with the stored secret under a new address")
	})

	t.Run("the same address with a blank secret keeps the stored one", func(t *testing.T) {
		svc, _, _, saved, updates := newEndpointFixture(t, storedEndpointSettings())
		err := svc.UpdateIntegration(context.Background(), domain.UpdateIntegrationRequest{
			WorkspaceID:   "testworkspace",
			IntegrationID: "integration123",
			Name:          "Email validation",
			EmailValidationSettings: &domain.EmailValidationSettings{
				EndpointURL:    "https://validator-api.example.test",
				AccessClientID: "abc123.access",
				Enabled:        true,
			},
		})
		require.NoError(t, err)
		assert.Equal(t, 1, *updates)
		got := (*saved).GetIntegrationByID("integration123")
		require.NotNil(t, got)
		assert.Equal(t, "STORED", got.EmailValidationSettings.EncryptedAccessClientSecret)
	})

	t.Run("a changed path with a blank secret keeps the stored one: the server is the same", func(t *testing.T) {
		svc, _, _, saved, _ := newEndpointFixture(t, storedEndpointSettings())
		err := svc.UpdateIntegration(context.Background(), domain.UpdateIntegrationRequest{
			WorkspaceID:   "testworkspace",
			IntegrationID: "integration123",
			Name:          "Email validation",
			EmailValidationSettings: &domain.EmailValidationSettings{
				EndpointURL:    "https://validator-api.example.test/reacher",
				AccessClientID: "abc123.access",
				Enabled:        true,
			},
		})
		require.NoError(t, err)
		got := (*saved).GetIntegrationByID("integration123")
		require.NotNil(t, got)
		assert.Equal(t, "STORED", got.EmailValidationSettings.EncryptedAccessClientSecret)
		assert.Equal(t, "https://validator-api.example.test/reacher", got.EmailValidationSettings.EndpointURL)
	})

	t.Run("a changed address with the secret typed saves the new secret", func(t *testing.T) {
		svc, _, _, saved, _ := newEndpointFixture(t, storedEndpointSettings())
		err := svc.UpdateIntegration(context.Background(), domain.UpdateIntegrationRequest{
			WorkspaceID:   "testworkspace",
			IntegrationID: "integration123",
			Name:          "Email validation",
			EmailValidationSettings: &domain.EmailValidationSettings{
				EndpointURL:        "https://validator-api.other.test",
				AccessClientID:     "abc123.access",
				AccessClientSecret: "a-new-secret",
				Enabled:            true,
			},
		})
		require.NoError(t, err)
		got := (*saved).GetIntegrationByID("integration123")
		require.NotNil(t, got)
		assert.NotEqual(t, "STORED", got.EmailValidationSettings.EncryptedAccessClientSecret)
		assert.NotEmpty(t, got.EmailValidationSettings.EncryptedAccessClientSecret)
	})
}
