package service

import (
	"context"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/Notifuse/notifuse/pkg/notifuse_mjml"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEmailService_SendEmailForTemplate_RoutesToTheIntegrationThatOwnsTheSender covers the sends
// that name their template's sender without a broadcast or an automation step to route them: the
// double opt-in email of a list, and a transactional notification that resolves to the marketing
// integration. When the template's sender lives on another integration of the workspace, looked
// up on the one the send resolved to GetSender answered that integration's default sender, and
// the email went out from an address the template never named, through the wrong connection.
func TestEmailService_SendEmailForTemplate_RoutesToTheIntegrationThatOwnsTheSender(t *testing.T) {
	const workspaceID = "workspace-123"
	const messageID = "message-456"

	marketingSender := domain.EmailSender{ID: "sender-marketing", Email: "hello@marketing.example.com", Name: "Marketing", IsDefault: true}
	brandSender := domain.EmailSender{ID: "sender-brand", Email: "news@brand.example.com", Name: "Brand", IsDefault: true}
	mailjetSender := domain.EmailSender{ID: "sender-mailjet", Email: "alerts@mailjet.example.com", Name: "Alerts", IsDefault: true}

	marketing := domain.Integration{
		ID: "int-marketing", Name: "Marketing", Type: domain.IntegrationTypeEmail,
		EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSES, Senders: []domain.EmailSender{marketingSender},
			SES: &domain.AmazonSESSettings{Region: "us-east-1", AccessKey: "a", SecretKey: "s"}},
	}
	brand := domain.Integration{
		ID: "int-brand", Name: "Brand domain", Type: domain.IntegrationTypeEmail,
		EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, Senders: []domain.EmailSender{brandSender},
			SMTP: &domain.SMTPSettings{Host: "smtp.brand.example.com", Port: 587}},
	}
	mailjet := domain.Integration{
		ID: "int-mailjet", Name: "Mailjet", Type: domain.IntegrationTypeEmail,
		EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindMailjet, Senders: []domain.EmailSender{mailjetSender}},
	}

	// send runs one send for a template naming templateSender, resolved to resolvedTo, and returns
	// the request the provider received and the warnings logged
	send := func(t *testing.T, templateSender, resolvedTo string) (sesRequest, smtpRequest *domain.SendEmailProviderRequest, warned bool) {
		t.Helper()
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		logger := pkgmocks.NewMockLogger(ctrl)
		logger.EXPECT().WithFields(gomock.Any()).Return(logger).AnyTimes()
		logger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(logger).AnyTimes()
		logger.EXPECT().Debug(gomock.Any()).AnyTimes()
		logger.EXPECT().Info(gomock.Any()).AnyTimes()
		logger.EXPECT().Error(gomock.Any()).AnyTimes()
		logger.EXPECT().Warn(gomock.Any()).Do(func(string) { warned = true }).AnyTimes()

		workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
		templateService := mocks.NewMockTemplateService(ctrl)
		messageRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		ses := mocks.NewMockEmailProviderService(ctrl)
		smtp := mocks.NewMockEmailProviderService(ctrl)
		service := EmailService{
			logger: logger, workspaceRepo: workspaceRepo, templateService: templateService,
			messageRepo: messageRepo, sesService: ses, smtpService: smtp, apiEndpoint: "https://api.example.com",
		}

		workspace := &domain.Workspace{
			ID:           workspaceID,
			Settings:     domain.WorkspaceSettings{MarketingEmailProviderID: marketing.ID, TransactionalEmailProviderID: marketing.ID},
			Integrations: domain.Integrations{marketing, brand, mailjet},
		}
		workspaceRepo.EXPECT().GetByID(gomock.Any(), workspaceID).Return(workspace, nil)
		template := &domain.Template{
			ID: "double-optin", Name: "Confirm your subscription", Category: string(domain.TemplateCategoryOptIn),
			Email: &domain.EmailTemplate{
				Subject: "Confirm", SenderID: templateSender,
				VisualEditorTree: &notifuse_mjml.MJMLBlock{BaseBlock: notifuse_mjml.NewBaseBlock("root", notifuse_mjml.MJMLComponentMjml)},
			},
		}
		templateService.EXPECT().GetTemplateByID(gomock.Any(), workspaceID, template.ID, int64(0)).Return(template, nil)
		html := "<p>Confirm</p>"
		templateService.EXPECT().CompileTemplate(gomock.Any(), gomock.Any()).
			Return(&domain.CompileTemplateResponse{Success: true, HTML: &html}, nil)
		var history *domain.MessageHistory
		messageRepo.EXPECT().Create(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, _, _ string, m *domain.MessageHistory) error { history = m; return nil })
		ses.EXPECT().SendEmail(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, r domain.SendEmailProviderRequest) error { sesRequest = &r; return nil }).AnyTimes()
		smtp.EXPECT().SendEmail(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, r domain.SendEmailProviderRequest) error { smtpRequest = &r; return nil }).AnyTimes()

		resolved := workspace.GetIntegrationByID(resolvedTo)
		require.NotNil(t, resolved)
		require.NoError(t, service.SendEmailForTemplate(context.Background(), domain.SendEmailRequest{
			WorkspaceID: workspaceID, IntegrationID: resolvedTo, MessageID: messageID,
			Contact:        &domain.Contact{Email: "player@example.com"},
			TemplateConfig: domain.ChannelTemplate{TemplateID: template.ID},
			EmailProvider:  &resolved.EmailProvider,
			TrackingSettings: notifuse_mjml.TrackingSettings{
				Endpoint: "https://track.example.com",
			},
		}))
		if history != nil && history.ChannelOptions != nil && (sesRequest != nil || smtpRequest != nil) {
			sent := sesRequest
			if sent == nil {
				sent = smtpRequest
			}
			assert.Equal(t, sent.FromAddress, history.ChannelOptions.FromAddress, "message history records the From it went out with")
		}
		return sesRequest, smtpRequest, warned
	}

	t.Run("a sender on the marketing integration goes out through it, as before", func(t *testing.T) {
		ses, smtp, warned := send(t, marketingSender.ID, marketing.ID)

		require.NotNil(t, ses)
		assert.Nil(t, smtp)
		assert.Equal(t, marketing.ID, ses.IntegrationID)
		assert.Equal(t, "hello@marketing.example.com", ses.FromAddress)
		assert.False(t, warned)
	})

	t.Run("a sender that lives on another integration goes out from that sender, through its integration", func(t *testing.T) {
		ses, smtp, warned := send(t, brandSender.ID, marketing.ID)

		assert.Nil(t, ses, "not through the marketing integration, whose default sender it used to fall back to")
		require.NotNil(t, smtp)
		assert.Equal(t, brand.ID, smtp.IntegrationID)
		assert.Equal(t, domain.EmailProviderKindSMTP, smtp.Provider.Kind)
		assert.Equal(t, "news@brand.example.com", smtp.FromAddress, "the address the template names")
		assert.Equal(t, "Brand", smtp.FromName)
		assert.False(t, warned)
	})

	t.Run("a sender that only a transactional-only integration owns is never routed to: a warning, and the default sender", func(t *testing.T) {
		ses, smtp, warned := send(t, mailjetSender.ID, marketing.ID)

		require.NotNil(t, ses)
		assert.Nil(t, smtp)
		assert.Equal(t, marketing.ID, ses.IntegrationID)
		assert.Equal(t, "hello@marketing.example.com", ses.FromAddress)
		assert.True(t, warned, "the fallback is said, not silent")
	})

	t.Run("a sender no integration has keeps the provider's answer: its default sender", func(t *testing.T) {
		ses, smtp, warned := send(t, "sender-deleted", marketing.ID)

		require.NotNil(t, ses)
		assert.Nil(t, smtp)
		assert.Equal(t, "hello@marketing.example.com", ses.FromAddress)
		assert.False(t, warned)
	})

	t.Run("a send that resolved to another integration than the marketing one is not routed", func(t *testing.T) {
		// Only the marketing integration's sends are routed to the owner of a sender, as a broadcast's are
		ses, smtp, _ := send(t, marketingSender.ID, brand.ID)

		assert.Nil(t, ses)
		require.NotNil(t, smtp)
		assert.Equal(t, brand.ID, smtp.IntegrationID)
		assert.Equal(t, "news@brand.example.com", smtp.FromAddress, "the brand integration's default sender, as before")
	})
}
