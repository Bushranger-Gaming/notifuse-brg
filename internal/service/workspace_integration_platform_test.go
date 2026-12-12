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

// The mail platform of an email integration (EmailProvider.Platform, "postal") rides inside the
// provider block UpdateIntegration replaces as a whole, and the console's form does not know the
// field. These tests run the real update and create paths: a save that leaves the platform out
// keeps the stored one, "" clears it, an unknown word is refused, and a create stores it.
func TestWorkspaceService_IntegrationPlatform(t *testing.T) {
	const workspaceID = "testworkspace"
	const integrationID = "integration123"

	smtp := func() *domain.SMTPSettings {
		return &domain.SMTPSettings{Host: "smtp.example.com", Port: 587, Username: "u", EncryptedPassword: "STORED"}
	}

	newService := func(t *testing.T, ctrl *gomock.Controller, stored *domain.Workspace) (*WorkspaceService, *mocks.MockWorkspaceRepository) {
		t.Helper()
		mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mockAuthService := mocks.NewMockAuthService(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)
		mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
		mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
		service := NewWorkspaceService(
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
		if stored != nil {
			mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(stored, nil)
		}
		return service, mockRepo
	}

	providerOf := func(platform *string) domain.EmailProvider {
		return domain.EmailProvider{
			Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 25,
			Senders:  []domain.EmailSender{{ID: "11111111-1111-4111-8111-111111111111", Email: "news@example.com", Name: "News", IsDefault: true}},
			SMTP:     &domain.SMTPSettings{Host: "smtp.example.com", Port: 587, Username: "u"},
			Platform: platform,
		}
	}

	t.Run("a save that leaves the platform out keeps the stored one", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		postal := domain.MailPlatformPostal
		service, mockRepo := newService(t, ctrl, &domain.Workspace{
			ID: workspaceID, Name: "Test",
			Integrations: domain.Integrations{{
				ID: integrationID, Name: "Mail", Type: domain.IntegrationTypeEmail,
				EmailProvider: domain.EmailProvider{
					Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 25, SMTP: smtp(),
					Senders:  []domain.EmailSender{{ID: "11111111-1111-4111-8111-111111111111", Email: "news@example.com", Name: "News", IsDefault: true}},
					Platform: &postal,
				},
			}},
		})
		var saved *domain.Workspace
		mockRepo.EXPECT().Update(context.Background(), gomock.Any()).
			DoAndReturn(func(_ context.Context, w *domain.Workspace) error { saved = w; return nil })

		err := service.UpdateIntegration(context.Background(), domain.UpdateIntegrationRequest{
			WorkspaceID: workspaceID, IntegrationID: integrationID, Name: "Mail",
			// The console's form does not know the field: the provider it sends names no platform.
			Provider: providerOf(nil),
		})

		require.NoError(t, err)
		got := saved.GetIntegrationByID(integrationID)
		require.NotNil(t, got.EmailProvider.Platform)
		assert.Equal(t, domain.MailPlatformPostal, *got.EmailProvider.Platform)
	})

	t.Run("an empty word clears it", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		postal := domain.MailPlatformPostal
		clear := ""
		service, mockRepo := newService(t, ctrl, &domain.Workspace{
			ID: workspaceID, Name: "Test",
			Integrations: domain.Integrations{{
				ID: integrationID, Name: "Mail", Type: domain.IntegrationTypeEmail,
				EmailProvider: domain.EmailProvider{
					Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 25, SMTP: smtp(),
					Senders:  []domain.EmailSender{{ID: "11111111-1111-4111-8111-111111111111", Email: "news@example.com", Name: "News", IsDefault: true}},
					Platform: &postal,
				},
			}},
		})
		var saved *domain.Workspace
		mockRepo.EXPECT().Update(context.Background(), gomock.Any()).
			DoAndReturn(func(_ context.Context, w *domain.Workspace) error { saved = w; return nil })

		err := service.UpdateIntegration(context.Background(), domain.UpdateIntegrationRequest{
			WorkspaceID: workspaceID, IntegrationID: integrationID, Name: "Mail",
			Provider: providerOf(&clear),
		})

		require.NoError(t, err)
		got := saved.GetIntegrationByID(integrationID)
		require.NotNil(t, got.EmailProvider.Platform)
		assert.Equal(t, "", *got.EmailProvider.Platform)
	})

	t.Run("an unknown word is refused", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		unknown := "mailgun-via-postal"
		service, _ := newService(t, ctrl, &domain.Workspace{
			ID: workspaceID, Name: "Test",
			Integrations: domain.Integrations{{
				ID: integrationID, Name: "Mail", Type: domain.IntegrationTypeEmail,
				EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 25, SMTP: smtp()},
			}},
		})

		err := service.UpdateIntegration(context.Background(), domain.UpdateIntegrationRequest{
			WorkspaceID: workspaceID, IntegrationID: integrationID, Name: "Mail",
			Provider: providerOf(&unknown),
		})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "platform")
	})

	t.Run("a create stores the platform it is given", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		service, mockRepo := newService(t, ctrl, &domain.Workspace{ID: workspaceID, Name: "Test"})
		var saved *domain.Workspace
		mockRepo.EXPECT().Update(context.Background(), gomock.Any()).
			DoAndReturn(func(_ context.Context, w *domain.Workspace) error { saved = w; return nil })

		postal := domain.MailPlatformPostal
		_, err := service.CreateIntegration(context.Background(), domain.CreateIntegrationRequest{
			WorkspaceID: workspaceID, Name: "Mail", Type: domain.IntegrationTypeEmail,
			Provider: providerOf(&postal),
		})

		require.NoError(t, err)
		var stored *domain.Integration
		for i := range saved.Integrations {
			if saved.Integrations[i].Type == domain.IntegrationTypeEmail {
				stored = &saved.Integrations[i]
			}
		}
		require.NotNil(t, stored)
		require.NotNil(t, stored.EmailProvider.Platform)
		assert.Equal(t, domain.MailPlatformPostal, *stored.EmailProvider.Platform)
	})

	t.Run("a create with an unknown word is refused", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		service, _ := newService(t, ctrl, &domain.Workspace{ID: workspaceID, Name: "Test"})

		unknown := "ses-via-postal"
		_, err := service.CreateIntegration(context.Background(), domain.CreateIntegrationRequest{
			WorkspaceID: workspaceID, Name: "Mail", Type: domain.IntegrationTypeEmail,
			Provider: providerOf(&unknown),
		})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "platform")
	})
}
