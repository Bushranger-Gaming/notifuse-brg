package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// TestBroadcastService_SendToIndividual_RoutesToTheIntegrationThatOwnsTheSender pins that
// the test send of a variation goes out as the broadcast does: through the email
// integration that owns the sender the send uses, with that integration's provider and
// that sender, whichever integration of the workspace it lives in.
func TestBroadcastService_SendToIndividual_RoutesToTheIntegrationThatOwnsTheSender(t *testing.T) {
	templateSender := domain.EmailSender{ID: "sender-template", Email: "template@example.com", Name: "Template", IsDefault: true}
	secondSender := domain.EmailSender{ID: "sender-second", Email: "second@example.com", Name: "Second", IsDefault: true}
	secondTemplateSender := domain.EmailSender{ID: "sender-second-template", Email: "second-template@example.com", Name: "Second Template"}
	mailjetSender := domain.EmailSender{ID: "sender-mailjet", Email: "mailjet@example.com", Name: "Mailjet", IsDefault: true}

	tests := []struct {
		name            string
		variationSender string
		templateSender  string
		wantFrom        string
		wantIntegration string
	}{
		{
			name:            "a variation sender of a second integration goes out through it",
			variationSender: secondSender.ID,
			templateSender:  templateSender.ID,
			wantFrom:        secondSender.Email,
			wantIntegration: "second",
		},
		{
			name:            "a template sender of a second integration goes out through it",
			templateSender:  secondTemplateSender.ID,
			wantFrom:        secondTemplateSender.Email,
			wantIntegration: "second",
		},
		{
			name:            "a sender of the marketing integration keeps the send there",
			templateSender:  templateSender.ID,
			wantFrom:        templateSender.Email,
			wantIntegration: "mkt",
		},
		{
			name:            "a sender only a transactional-only integration owns falls back to the marketing default sender",
			variationSender: mailjetSender.ID,
			templateSender:  templateSender.ID,
			wantFrom:        templateSender.Email,
			wantIntegration: "mkt",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := setupBroadcastSvc(t)
			defer d.ctrl.Finish()

			ctx := context.Background()
			req := &domain.SendToIndividualRequest{WorkspaceID: "w1", BroadcastID: "b1", RecipientEmail: "to@example.com"}
			authOK(d.authService, ctx, req.WorkspaceID)

			workspace := &domain.Workspace{
				ID:       "w1",
				Settings: domain.WorkspaceSettings{MarketingEmailProviderID: "mkt", SecretKey: "sk_test"},
				Integrations: domain.Integrations{
					{ID: "mkt", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, Senders: []domain.EmailSender{templateSender}}},
					{ID: "second", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 600, Senders: []domain.EmailSender{secondSender, secondTemplateSender}}},
					{ID: "mailjet", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindMailjet, Senders: []domain.EmailSender{mailjetSender}}},
				},
			}
			d.workspaceRepo.EXPECT().GetByID(ctx, req.WorkspaceID).Return(workspace, nil)

			b := testBroadcast(req.WorkspaceID, req.BroadcastID)
			b.TestSettings.Variations = []domain.BroadcastVariation{{VariationName: "A", TemplateID: "tplA", SenderID: tt.variationSender}}
			d.repo.EXPECT().GetBroadcast(ctx, req.WorkspaceID, req.BroadcastID).Return(b, nil)
			d.contactRepo.EXPECT().GetContactByEmail(ctx, req.WorkspaceID, req.RecipientEmail).Return(nil, errors.New("not found")).AnyTimes()

			template := &domain.Template{
				ID:      "tplA",
				Name:    "Template A",
				Channel: "email",
				Email: &domain.EmailTemplate{
					SenderID:         tt.templateSender,
					Subject:          "Hello",
					CompiledPreview:  "<p>preview</p>",
					VisualEditorTree: createMJMLRootBlock(),
				},
				Category:  string(domain.TemplateCategoryMarketing),
				CreatedAt: time.Now(),
				UpdatedAt: time.Now(),
			}
			d.templateSvc.EXPECT().GetTemplateByID(ctx, req.WorkspaceID, "tplA", int64(0)).Return(template, nil)

			compiledHTML := "<html>ok</html>"
			d.templateSvc.EXPECT().CompileTemplate(ctx, gomock.Any()).Return(&domain.CompileTemplateResponse{Success: true, HTML: &compiledHTML}, nil)
			d.emailSvc.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).DoAndReturn(
				func(_ context.Context, request domain.SendEmailProviderRequest, _ bool) error {
					assert.Equal(t, tt.wantFrom, request.FromAddress)
					assert.Equal(t, tt.wantIntegration, request.IntegrationID)
					integration := workspace.GetIntegrationByID(tt.wantIntegration)
					require.NotNil(t, integration)
					assert.Same(t, &integration.EmailProvider, request.Provider)
					return nil
				},
			)
			d.messageHistoryRepo.EXPECT().Create(gomock.Any(), req.WorkspaceID, gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, _, _ string, message *domain.MessageHistory) error {
					require.NotNil(t, message.ChannelOptions)
					assert.Equal(t, tt.wantFrom, message.ChannelOptions.FromAddress, "the history names the From the send used")
					return nil
				})

			require.NoError(t, d.svc.SendToIndividual(ctx, req))
		})
	}

	t.Run("a variation sender no integration has still fails the send", func(t *testing.T) {
		d := setupBroadcastSvc(t)
		defer d.ctrl.Finish()

		ctx := context.Background()
		req := &domain.SendToIndividualRequest{WorkspaceID: "w1", BroadcastID: "b1", RecipientEmail: "to@example.com"}
		authOK(d.authService, ctx, req.WorkspaceID)

		workspace := &domain.Workspace{
			ID:       "w1",
			Settings: domain.WorkspaceSettings{MarketingEmailProviderID: "mkt", SecretKey: "sk_test"},
			Integrations: domain.Integrations{
				{ID: "mkt", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, Senders: []domain.EmailSender{templateSender}}},
				{ID: "second", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, Senders: []domain.EmailSender{secondSender}}},
			},
		}
		d.workspaceRepo.EXPECT().GetByID(ctx, req.WorkspaceID).Return(workspace, nil)
		b := testBroadcast(req.WorkspaceID, req.BroadcastID)
		b.TestSettings.Variations = []domain.BroadcastVariation{{VariationName: "A", TemplateID: "tplA", SenderID: "sender-gone"}}
		d.repo.EXPECT().GetBroadcast(ctx, req.WorkspaceID, req.BroadcastID).Return(b, nil)
		d.contactRepo.EXPECT().GetContactByEmail(ctx, req.WorkspaceID, req.RecipientEmail).Return(nil, errors.New("not found")).AnyTimes()
		d.templateSvc.EXPECT().GetTemplateByID(ctx, req.WorkspaceID, "tplA", int64(0)).Return(&domain.Template{
			ID:      "tplA",
			Channel: "email",
			Email:   &domain.EmailTemplate{SenderID: templateSender.ID, Subject: "Hello", VisualEditorTree: createMJMLRootBlock()},
		}, nil)

		err := d.svc.SendToIndividual(ctx, req)
		require.Error(t, err)
		assert.ErrorIs(t, err, domain.ErrSenderNotFound)
	})
}

// A test send through a switched-off integration is refused at once, with the reason the switch
// carries, and nothing is sent through another one.
func TestBroadcastService_SendToIndividual_RefusedWhileTheIntegrationIsOff(t *testing.T) {
	d := setupBroadcastSvc(t)
	defer d.ctrl.Finish()

	ctx := context.Background()
	req := &domain.SendToIndividualRequest{WorkspaceID: "w1", BroadcastID: "b1", RecipientEmail: "to@example.com"}
	authOK(d.authService, ctx, req.WorkspaceID)
	off := false
	marketing := domain.EmailSender{ID: "sender-mkt", Email: "mkt@example.com", Name: "Marketing", IsDefault: true}
	second := domain.EmailSender{ID: "sender-second", Email: "second@example.com", Name: "Second", IsDefault: true}
	d.workspaceRepo.EXPECT().GetByID(ctx, req.WorkspaceID).Return(&domain.Workspace{
		ID:       "w1",
		Settings: domain.WorkspaceSettings{MarketingEmailProviderID: "mkt", SecretKey: "sk_test"},
		Integrations: domain.Integrations{
			{ID: "mkt", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, Senders: []domain.EmailSender{marketing}}},
			{ID: "second", Type: domain.IntegrationTypeEmail, Enabled: &off, DisabledReason: "login refused", EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, Senders: []domain.EmailSender{second}}},
		},
	}, nil)
	b := testBroadcast(req.WorkspaceID, req.BroadcastID)
	b.TestSettings.Variations = []domain.BroadcastVariation{{VariationName: "A", TemplateID: "tplA", SenderID: second.ID}}
	d.repo.EXPECT().GetBroadcast(ctx, req.WorkspaceID, req.BroadcastID).Return(b, nil)
	d.contactRepo.EXPECT().GetContactByEmail(ctx, req.WorkspaceID, req.RecipientEmail).Return(nil, errors.New("not found")).AnyTimes()
	d.templateSvc.EXPECT().GetTemplateByID(ctx, req.WorkspaceID, "tplA", int64(0)).Return(&domain.Template{
		ID: "tplA", Name: "Template A", Channel: "email",
		Email:    &domain.EmailTemplate{SenderID: marketing.ID, Subject: "Hello", CompiledPreview: "<p>preview</p>", VisualEditorTree: createMJMLRootBlock()},
		Category: string(domain.TemplateCategoryMarketing), CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}, nil)
	// No SendEmail expectation: gomock fails the test if anything is sent.

	err := d.svc.SendToIndividual(ctx, req)
	var refusal domain.ValidationError
	require.ErrorAs(t, err, &refusal)
	assert.Contains(t, refusal.Message, "switched off: login refused")
}
