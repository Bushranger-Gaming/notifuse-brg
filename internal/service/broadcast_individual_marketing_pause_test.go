package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/golang/mock/gomock"
)

// While all marketing is paused a person cannot send a broadcast to one address either: it would go
// straight through the provider, past the queue the pause holds. The refusal comes before anything is
// read, written or sent (the mocks have no expectation for the broadcast, the provider or the history, so
// any such call fails the test), says so in words, and the same request goes after the resume.
func TestBroadcastService_SendToIndividual_RefusedWhileAllMarketingIsPaused(t *testing.T) {
	d := setupBroadcastSvc(t)
	defer d.ctrl.Finish()

	ctx := context.Background()
	req := &domain.SendToIndividualRequest{WorkspaceID: "w1", BroadcastID: "b1", RecipientEmail: "to@example.com"}
	authOK(d.authService, ctx, req.WorkspaceID)
	authOK(d.authService, ctx, req.WorkspaceID) // the call after the resume

	sender := domain.NewEmailSender("from@example.com", "From")
	rules := domain.DefaultSendingRules()
	rules.MarketingPause = &domain.MarketingPause{On: true}
	workspace := &domain.Workspace{
		ID:       "w1",
		Settings: domain.WorkspaceSettings{MarketingEmailProviderID: "mkt", SecretKey: "sk_test", SendingRules: &rules},
		Integrations: domain.Integrations{
			{ID: "mkt", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, Senders: []domain.EmailSender{sender}}},
		},
	}
	d.workspaceRepo.EXPECT().GetByID(ctx, req.WorkspaceID).Return(workspace, nil).Times(2)

	err := d.svc.SendToIndividual(ctx, req)
	var paused *domain.MarketingPausedError
	require.ErrorAs(t, err, &paused)
	assert.Equal(t, "All marketing is paused. Resume it to send this broadcast.", paused.Message)

	// The resume: the same request goes out, once.
	rules.MarketingPause.On = false
	b := testBroadcast(req.WorkspaceID, req.BroadcastID)
	b.TestSettings.Variations = []domain.BroadcastVariation{{VariationName: "A", TemplateID: "tplA"}}
	d.repo.EXPECT().GetBroadcast(ctx, req.WorkspaceID, req.BroadcastID).Return(b, nil)
	d.contactRepo.EXPECT().GetContactByEmail(ctx, req.WorkspaceID, req.RecipientEmail).Return(nil, errors.New("not found")).AnyTimes()
	d.templateSvc.EXPECT().GetTemplateByID(ctx, req.WorkspaceID, "tplA", int64(0)).Return(&domain.Template{
		ID: "tplA", Name: "Template A", Channel: "email",
		Email:    &domain.EmailTemplate{SenderID: sender.ID, Subject: "Hello", CompiledPreview: "<p>preview</p>", VisualEditorTree: createMJMLRootBlock()},
		Category: string(domain.TemplateCategoryMarketing), CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}, nil)
	html := "<html>ok</html>"
	d.templateSvc.EXPECT().CompileTemplate(ctx, gomock.Any()).Return(&domain.CompileTemplateResponse{Success: true, HTML: &html}, nil)
	d.emailSvc.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)
	d.messageHistoryRepo.EXPECT().Create(gomock.Any(), req.WorkspaceID, gomock.Any(), gomock.Any()).Return(nil)

	require.NoError(t, d.svc.SendToIndividual(ctx, req))
}
