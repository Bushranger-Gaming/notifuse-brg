package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// provider_tracking ("" or "off") rides inside the provider block UpdateIntegration replaces as a
// whole, next to the platform, and the console's form knows neither. A save that leaves it out
// keeps the stored one, "" clears it, and "off" is only stored where a send can honour it: also
// when what is changed is the platform or the kind that "off" stands on.
func TestWorkspaceService_IntegrationProviderTracking(t *testing.T) {
	const workspaceID = "testworkspace"
	const integrationID = "integration123"
	const senderID = "11111111-1111-4111-8111-111111111111"

	senders := func() []domain.EmailSender {
		return []domain.EmailSender{{ID: senderID, Email: "news@example.com", Name: "News", IsDefault: true}}
	}
	str := func(s string) *string { return &s }

	newService := func(t *testing.T, ctrl *gomock.Controller, stored *domain.Workspace) (*WorkspaceService, *mocks.MockWorkspaceRepository) {
		t.Helper()
		mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mockAuthService := mocks.NewMockAuthService(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)
		mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
		mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
		service := NewWorkspaceService(
			mockRepo, mocks.NewMockUserRepository(ctrl), mocks.NewMockTaskRepository(ctrl), mockLogger,
			mocks.NewMockUserServiceInterface(ctrl), mockAuthService, pkgmocks.NewMockMailer(ctrl),
			&config.Config{RootEmail: "root@example.com"},
			mocks.NewMockContactService(ctrl), mocks.NewMockListService(ctrl), mocks.NewMockContactListService(ctrl),
			mocks.NewMockTemplateService(ctrl), mocks.NewMockWebhookRegistrationService(ctrl),
			"secret_key", &SupabaseService{}, &DNSVerificationService{}, &BlogService{}, fullyLicensedProvider(ctrl),
		)
		ctx := context.Background()
		mockAuthService.EXPECT().
			AuthenticateUserForWorkspace(ctx, workspaceID).
			Return(ctx, &domain.User{ID: "u1"}, &domain.UserWorkspace{UserID: "u1", WorkspaceID: workspaceID, Role: "owner"}, nil)
		if stored != nil {
			mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(stored, nil)
		}
		return service, mockRepo
	}

	// stored is a workspace with one SMTP integration on the given platform and setting.
	stored := func(platform, tracking *string) *domain.Workspace {
		return &domain.Workspace{
			ID: workspaceID, Name: "Test",
			Integrations: domain.Integrations{{
				ID: integrationID, Name: "Mail", Type: domain.IntegrationTypeEmail,
				EmailProvider: domain.EmailProvider{
					Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 25, Senders: senders(),
					SMTP:     &domain.SMTPSettings{Host: "smtp.example.com", Port: 587, Username: "u", EncryptedPassword: "STORED"},
					Platform: platform, ProviderTracking: tracking,
				},
			}},
		}
	}

	// smtpRequest is a save of the provider as the console's form makes it: it names the fields
	// it knows, and the platform and the tracking only when the test does.
	smtpRequest := func(platform, tracking *string) domain.UpdateIntegrationRequest {
		return domain.UpdateIntegrationRequest{
			WorkspaceID: workspaceID, IntegrationID: integrationID, Name: "Mail",
			Provider: domain.EmailProvider{
				Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 25, Senders: senders(),
				SMTP:     &domain.SMTPSettings{Host: "smtp.example.com", Port: 587, Username: "u"},
				Platform: platform, ProviderTracking: tracking,
			},
		}
	}

	save := func(t *testing.T, before *domain.Workspace, req domain.UpdateIntegrationRequest) (*domain.EmailProvider, error) {
		t.Helper()
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		service, mockRepo := newService(t, ctrl, before)
		var saved *domain.Workspace
		mockRepo.EXPECT().Update(context.Background(), gomock.Any()).AnyTimes().
			DoAndReturn(func(_ context.Context, w *domain.Workspace) error { saved = w; return nil })
		err := service.UpdateIntegration(context.Background(), req)
		if err != nil {
			return nil, err
		}
		require.NotNil(t, saved)
		return &saved.GetIntegrationByID(integrationID).EmailProvider, nil
	}

	t.Run("a save that leaves it out keeps the stored one", func(t *testing.T) {
		got, err := save(t, stored(str("unione"), str("off")), smtpRequest(nil, nil))
		require.NoError(t, err)
		require.NotNil(t, got.ProviderTracking)
		assert.Equal(t, "off", *got.ProviderTracking)
		require.NotNil(t, got.Platform)
		assert.Equal(t, "unione", *got.Platform)
	})

	t.Run("a save that names the platform again and leaves it out keeps it", func(t *testing.T) {
		got, err := save(t, stored(str("maileroo"), str("off")), smtpRequest(str("maileroo"), nil))
		require.NoError(t, err)
		require.NotNil(t, got.ProviderTracking)
		assert.Equal(t, "off", *got.ProviderTracking)
	})

	t.Run("a save with no provider at all keeps it", func(t *testing.T) {
		// Decoded from a body, as the handler gets it: only a body can say "no provider".
		var req domain.UpdateIntegrationRequest
		require.NoError(t, json.Unmarshal([]byte(`{"workspace_id":"`+workspaceID+`","integration_id":"`+integrationID+`","name":"Renamed"}`), &req))
		require.False(t, req.ProviderSpecified())
		got, err := save(t, stored(str("unione"), str("off")), req)
		require.NoError(t, err)
		require.NotNil(t, got.ProviderTracking)
		assert.Equal(t, "off", *got.ProviderTracking)
	})

	t.Run("an empty word clears it", func(t *testing.T) {
		got, err := save(t, stored(str("unione"), str("off")), smtpRequest(nil, str("")))
		require.NoError(t, err)
		require.NotNil(t, got.ProviderTracking)
		assert.Equal(t, "", *got.ProviderTracking)
		_, value, _ := got.PlatformHeader("m-1")
		assert.NotContains(t, value, "track_links", "cleared: the email says nothing about tracking")
	})

	t.Run("off is stored on the platform the integration already has", func(t *testing.T) {
		got, err := save(t, stored(str("unione"), nil), smtpRequest(nil, str("off")))
		require.NoError(t, err, "the platform is the stored one, the form did not send it")
		require.NotNil(t, got.ProviderTracking)
		assert.Equal(t, "off", *got.ProviderTracking)
	})

	t.Run("off together with the platform in one save", func(t *testing.T) {
		got, err := save(t, stored(nil, nil), smtpRequest(str("maileroo"), str("off")))
		require.NoError(t, err)
		require.NotNil(t, got.ProviderTracking)
		assert.Equal(t, "off", *got.ProviderTracking)
	})

	t.Run("off with no platform anywhere is refused", func(t *testing.T) {
		_, err := save(t, stored(nil, nil), smtpRequest(nil, str("off")))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unione or maileroo")
	})

	t.Run("off on a platform without the header is refused", func(t *testing.T) {
		_, err := save(t, stored(str("postal"), nil), smtpRequest(nil, str("off")))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unione or maileroo")
	})

	t.Run("clearing the platform while off is set is refused, with a sentence", func(t *testing.T) {
		_, err := save(t, stored(str("unione"), str("off")), smtpRequest(str(""), nil))
		require.Error(t, err)
		var validation domain.ValidationError
		require.True(t, errors.As(err, &validation), "a refusal the caller can read, not a fault")
		assert.Contains(t, validation.Message, "provider_tracking")
		assert.Contains(t, validation.Message, "unione or maileroo")
	})

	t.Run("changing the platform to one without the header while off is set is refused", func(t *testing.T) {
		_, err := save(t, stored(str("maileroo"), str("off")), smtpRequest(str("postal"), nil))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "provider_tracking")
	})

	t.Run("changing between the two platforms while off is set is fine", func(t *testing.T) {
		got, err := save(t, stored(str("maileroo"), str("off")), smtpRequest(str("unione"), nil))
		require.NoError(t, err)
		_, value, _ := got.PlatformHeader("m-1")
		assert.Contains(t, value, `"track_links":0`)
	})

	t.Run("changing the kind away from SMTP while off is set is refused", func(t *testing.T) {
		req := smtpRequest(nil, nil)
		req.Provider.Kind = domain.EmailProviderKindSES
		req.Provider.SMTP = nil
		req.Provider.SES = &domain.AmazonSESSettings{Region: "us-east-1", AccessKey: "key", SecretKey: "secret"}
		_, err := save(t, stored(str("unione"), str("off")), req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "SMTP integration")
	})

	t.Run("clearing both in one save", func(t *testing.T) {
		got, err := save(t, stored(str("unione"), str("off")), smtpRequest(str(""), str("")))
		require.NoError(t, err)
		assert.Equal(t, "", *got.Platform)
		assert.Equal(t, "", *got.ProviderTracking)
	})

	t.Run("a create stores it, and refuses it where it cannot work", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		service, mockRepo := newService(t, ctrl, &domain.Workspace{ID: workspaceID, Name: "Test"})
		var saved *domain.Workspace
		mockRepo.EXPECT().Update(context.Background(), gomock.Any()).
			DoAndReturn(func(_ context.Context, w *domain.Workspace) error { saved = w; return nil })
		req := smtpRequest(str("unione"), str("off"))
		_, err := service.CreateIntegration(context.Background(), domain.CreateIntegrationRequest{
			WorkspaceID: workspaceID, Name: "Mail", Type: domain.IntegrationTypeEmail, Provider: req.Provider,
		})
		require.NoError(t, err)
		var got *domain.Integration
		for i := range saved.Integrations {
			if saved.Integrations[i].Type == domain.IntegrationTypeEmail {
				got = &saved.Integrations[i]
			}
		}
		require.NotNil(t, got)
		require.NotNil(t, got.EmailProvider.ProviderTracking)
		assert.Equal(t, "off", *got.EmailProvider.ProviderTracking)

		ctrl2 := gomock.NewController(t)
		defer ctrl2.Finish()
		service2, _ := newService(t, ctrl2, &domain.Workspace{ID: workspaceID, Name: "Test"})
		bad := smtpRequest(nil, str("off"))
		_, err = service2.CreateIntegration(context.Background(), domain.CreateIntegrationRequest{
			WorkspaceID: workspaceID, Name: "Mail", Type: domain.IntegrationTypeEmail, Provider: bad.Provider,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unione or maileroo")
	})
}
