package service

import (
	"context"
	"errors"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/service/integrationhealth"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/Notifuse/notifuse/pkg/notifuse_mjml"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The sends a template makes directly (the transactional API, the double opt-in confirmation)
// report to the same recorder as the queue worker: what the provider did, once it was reached.

// templateSendWithProviderResult runs SendEmailForTemplate through a service that wires the
// recorder, the provider answering providerErr; it returns the recorder and what the call returned.
func templateSendWithProviderResult(t *testing.T, ctx context.Context, wire bool, demo bool, providerErr error) (*integrationhealth.Recorder, error) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	logger := pkgmocks.NewMockLogger(ctrl)
	logger.EXPECT().WithFields(gomock.Any()).Return(logger).AnyTimes()
	logger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(logger).AnyTimes()
	logger.EXPECT().Debug(gomock.Any()).AnyTimes()
	logger.EXPECT().Info(gomock.Any()).AnyTimes()
	logger.EXPECT().Error(gomock.Any()).AnyTimes()
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	templateService := mocks.NewMockTemplateService(ctrl)
	messageRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	ses := mocks.NewMockEmailProviderService(ctrl)

	service := &EmailService{
		logger: logger, workspaceRepo: workspaceRepo, templateService: templateService,
		messageRepo: messageRepo, sesService: ses, isDemo: demo,
	}
	recorder := integrationhealth.New()
	if wire {
		service.SetIntegrationHealth(recorder)
	}

	sender := domain.NewEmailSender("sender@example.com", "Sender")
	html := "<p>Hi</p>"
	workspaceRepo.EXPECT().GetByID(gomock.Any(), "ws-1").Return(&domain.Workspace{ID: "ws-1"}, nil)
	templateService.EXPECT().GetTemplateByID(gomock.Any(), "ws-1", "tpl-1", int64(0)).Return(&domain.Template{
		ID: "tpl-1", Email: &domain.EmailTemplate{
			Subject: "Hello", SenderID: sender.ID,
			VisualEditorTree: &notifuse_mjml.MJMLBlock{BaseBlock: notifuse_mjml.NewBaseBlock("root", notifuse_mjml.MJMLComponentMjml)},
		},
	}, nil)
	templateService.EXPECT().CompileTemplate(gomock.Any(), gomock.Any()).Return(&domain.CompileTemplateResponse{Success: true, HTML: &html}, nil)
	messageRepo.EXPECT().Create(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil)
	messageRepo.EXPECT().SetStatusesIfNotSet(gomock.Any(), "ws-1", gomock.Any()).Return(nil).AnyTimes()
	if !demo {
		ses.EXPECT().SendEmail(gomock.Any(), gomock.Any()).Return(providerErr)
	}

	err := service.SendEmailForTemplate(ctx, domain.SendEmailRequest{
		WorkspaceID: "ws-1", IntegrationID: "intg-tx", MessageID: "msg-1",
		Contact:        &domain.Contact{Email: "jane@example.com"},
		TemplateConfig: domain.ChannelTemplate{TemplateID: "tpl-1"},
		EmailProvider: &domain.EmailProvider{
			Kind: domain.EmailProviderKindSES, Senders: []domain.EmailSender{sender},
			SES: &domain.AmazonSESSettings{Region: "us-east-1", AccessKey: "a", SecretKey: "b"},
		},
	})
	return recorder, err
}

func TestEmailService_SendEmailForTemplate_ReportsToIntegrationHealth(t *testing.T) {
	health := func(r *integrationhealth.Recorder) domain.IntegrationHealth {
		return r.Health("ws-1", []string{"intg-tx"})["intg-tx"]
	}

	t.Run("an accepted send is reported", func(t *testing.T) {
		r, err := templateSendWithProviderResult(t, context.Background(), true, false, nil)
		require.NoError(t, err)
		h := health(r)
		assert.NotNil(t, h.LastSentAt)
		require.NotNil(t, h.ErrorsLastHour)
		assert.Equal(t, 0, *h.ErrorsLastHour)
	})

	t.Run("a refusal is reported with its class and without the address", func(t *testing.T) {
		r, err := templateSendWithProviderResult(t, context.Background(), true, false,
			errors.New("AccessDeniedException: status code: 403 for jane@example.com"))
		require.Error(t, err)
		h := health(r)
		require.NotNil(t, h.ErrorsLastHour)
		assert.Equal(t, 1, *h.ErrorsLastHour)
		assert.Equal(t, "provider", *h.LastErrorClass)
		assert.NotContains(t, *h.LastError, "jane")
		assert.NotContains(t, *h.LastError, "@")
	})

	t.Run("a caller that gave up is not a refusal of the provider", func(t *testing.T) {
		// The provider returns after the caller's context ended.
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r, err := templateSendWithProviderResult(t, ctx, true, false, context.Canceled)
		require.Error(t, err)
		assert.Equal(t, domain.IntegrationHealth{}, health(r))
	})

	t.Run("the demo reports nothing", func(t *testing.T) {
		r, err := templateSendWithProviderResult(t, context.Background(), true, true, nil)
		require.NoError(t, err)
		assert.Equal(t, domain.IntegrationHealth{}, health(r))
	})

	t.Run("a service without the recorder sends as ever", func(t *testing.T) {
		_, err := templateSendWithProviderResult(t, context.Background(), false, false, nil)
		require.NoError(t, err)
	})
}
