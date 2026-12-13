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

// The route and purpose of a sender ride inside the email provider, which UpdateIntegration replaces
// as a whole. These tests run the real update path (validation, then the repository write) and check
// what is stored: the notes arrive trimmed, a sender stored without them stays without them, and a
// sender sent without them has them cleared.
func TestWorkspaceService_UpdateIntegration_StoresSenderRouteAndPurpose(t *testing.T) {
	const workspaceID = "testworkspace"
	const integrationID = "integration123"
	const promoID = "11111111-1111-4111-8111-111111111111"
	const archiveID = "22222222-2222-4222-8222-222222222222"
	const newsID = "33333333-3333-4333-8333-333333333333"
	address := func(s string) *string { return &s }

	smtp := func() *domain.SMTPSettings {
		return &domain.SMTPSettings{Host: "smtp.example.com", Port: 587, Username: "u", EncryptedPassword: "STORED"}
	}

	cases := []struct {
		name     string
		stored   []domain.EmailSender
		incoming []domain.EmailSender
		want     []domain.EmailSender
	}{
		{
			name: "notes sent with a sender are stored, trimmed",
			stored: []domain.EmailSender{
				{ID: promoID, Email: "promo@example.com", Name: "Promo", IsDefault: true},
			},
			incoming: []domain.EmailSender{
				{ID: promoID, Email: "promo@example.com", Name: "Promo", IsDefault: true, Route: "  UniOne EU1 ", Purpose: " Official domain\n"},
			},
			want: []domain.EmailSender{
				{ID: promoID, Email: "promo@example.com", Name: "Promo", IsDefault: true, Route: "UniOne EU1", Purpose: "Official domain"},
			},
		},
		{
			name: "a sender with no notes stays without them beside one that has them",
			stored: []domain.EmailSender{
				{ID: promoID, Email: "promo@example.com", Name: "Promo", IsDefault: true},
				{ID: archiveID, Email: "old@example.com", Name: "Old"},
			},
			incoming: []domain.EmailSender{
				{ID: promoID, Email: "promo@example.com", Name: "Promo", IsDefault: true, Route: "UniOne EU1"},
				{ID: archiveID, Email: "old@example.com", Name: "Old"},
			},
			want: []domain.EmailSender{
				{ID: promoID, Email: "promo@example.com", Name: "Promo", IsDefault: true, Route: "UniOne EU1"},
				{ID: archiveID, Email: "old@example.com", Name: "Old"},
			},
		},
		{
			name: "a sender sent without its notes has them cleared",
			stored: []domain.EmailSender{
				{ID: promoID, Email: "promo@example.com", Name: "Promo", IsDefault: true, Route: "UniOne EU1", Purpose: "Official domain"},
			},
			incoming: []domain.EmailSender{
				{ID: promoID, Email: "promo@example.com", Name: "Promo", IsDefault: true, Route: "  "},
			},
			want: []domain.EmailSender{
				{ID: promoID, Email: "promo@example.com", Name: "Promo", IsDefault: true},
			},
		},
		{
			name: "the reply address is kept when a save leaves it out, replaced by another and cleared by an empty one",
			stored: []domain.EmailSender{
				{ID: promoID, Email: "promo@example.com", Name: "Promo", IsDefault: true, ReplyTo: address("support@example.com")},
				{ID: archiveID, Email: "old@example.com", Name: "Old", ReplyTo: address("old-support@example.com")},
				{ID: newsID, Email: "news@example.com", Name: "News", ReplyTo: address("support@example.com")},
			},
			incoming: []domain.EmailSender{
				{ID: newsID, Email: "news@example.com", Name: "News", ReplyTo: address("")},
				{ID: promoID, Email: "promo@example.com", Name: "Promo", IsDefault: true},
				{ID: archiveID, Email: "old@example.com", Name: "Old", ReplyTo: address(" help@example.com ")},
				{Email: "new@example.com", Name: "New"},
			},
			want: []domain.EmailSender{
				{ID: newsID, Email: "news@example.com", Name: "News", ReplyTo: address("")},
				{ID: promoID, Email: "promo@example.com", Name: "Promo", IsDefault: true, ReplyTo: address("support@example.com")},
				{ID: archiveID, Email: "old@example.com", Name: "Old", ReplyTo: address("help@example.com")},
				{Email: "new@example.com", Name: "New"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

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

			mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(&domain.Workspace{
				ID:   workspaceID,
				Name: "Test",
				Integrations: domain.Integrations{{
					ID:   integrationID,
					Name: "Mail",
					Type: domain.IntegrationTypeEmail,
					EmailProvider: domain.EmailProvider{
						Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 25, Senders: tc.stored, SMTP: smtp(),
					},
				}},
			}, nil)

			var saved *domain.Workspace
			mockRepo.EXPECT().Update(ctx, gomock.Any()).
				DoAndReturn(func(_ context.Context, w *domain.Workspace) error {
					saved = w
					return nil
				})

			err := service.UpdateIntegration(ctx, domain.UpdateIntegrationRequest{
				WorkspaceID:   workspaceID,
				IntegrationID: integrationID,
				Name:          "Mail",
				Provider: domain.EmailProvider{
					Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 25, Senders: tc.incoming,
					SMTP: &domain.SMTPSettings{Host: "smtp.example.com", Port: 587, Username: "u"},
				},
			})

			require.NoError(t, err)
			require.NotNil(t, saved)
			got := saved.GetIntegrationByID(integrationID)
			require.NotNil(t, got)
			assert.Equal(t, tc.want, got.EmailProvider.Senders)
			// Saving the senders' notes must not cost the integration its credential or its rate: the
			// incoming provider carried no password, so the stored one has to be kept.
			require.NotNil(t, got.EmailProvider.SMTP)
			assert.Equal(t, "STORED", got.EmailProvider.SMTP.EncryptedPassword)
			assert.Equal(t, "smtp.example.com", got.EmailProvider.SMTP.Host)
			assert.Equal(t, 25, got.EmailProvider.RateLimitPerMinute)
		})
	}
}
