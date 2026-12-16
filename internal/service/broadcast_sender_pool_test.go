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

func poolTestWorkspace() *domain.Workspace {
	return &domain.Workspace{
		ID:       "w1",
		Settings: domain.WorkspaceSettings{MarketingEmailProviderID: "mkt", SecretKey: "sk_test"},
		Integrations: domain.Integrations{
			{ID: "mkt", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, Senders: []domain.EmailSender{
				{ID: "sender-template", Email: "template@example.com", Name: "Template", IsDefault: true},
				{ID: "sender-marketing", Email: "marketing@example.com", Name: "Marketing"},
			}}},
			{ID: "second", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 600, Senders: []domain.EmailSender{
				{ID: "sender-second", Email: "second@example.com", Name: "Second", IsDefault: true},
			}}},
			{ID: "mailjet", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindMailjet, Senders: []domain.EmailSender{
				{ID: "sender-mailjet", Email: "mailjet@example.com", Name: "Mailjet", IsDefault: true},
			}}},
		},
	}
}

// The save-time check of a variation's sender pool: its shape is the request's to check, and each
// sender must be on an email integration of the workspace that can send marketing email.
func TestBroadcastService_VariationSenderPoolValidation(t *testing.T) {
	validPool := poolOf(domain.SenderPoolModeSequential, entry("sender-marketing", 40), entry("sender-second", 60))

	tests := []struct {
		name      string
		variation domain.BroadcastVariation
		workspace *domain.Workspace
		// reads is whether the workspace is read: a pool whose shape is wrong is refused before that
		reads   bool
		wantErr string
	}{
		{name: "a pool of senders of two integrations is accepted", variation: domain.BroadcastVariation{VariationName: "A", TemplateID: "tplA", SenderPool: validPool}, workspace: poolTestWorkspace(), reads: true},
		{name: "the pool replaces the override, which is then not checked", variation: domain.BroadcastVariation{VariationName: "A", TemplateID: "tplA", SenderID: "sender-removed-long-ago", SenderPool: validPool}, workspace: poolTestWorkspace(), reads: true},
		{
			name:      "a sender nobody owns is refused naming the sender",
			variation: domain.BroadcastVariation{VariationName: "A", TemplateID: "tplA", SenderPool: poolOf(domain.SenderPoolModeRandom, entry("sender-marketing", 50), entry("sender-gone", 50))},
			workspace: poolTestWorkspace(), reads: true, wantErr: "variation 1: sender_pool: sender not found: sender-gone",
		},
		{
			name:      "a sender only a transactional-only integration owns is refused",
			variation: domain.BroadcastVariation{VariationName: "A", TemplateID: "tplA", SenderPool: poolOf(domain.SenderPoolModeSticky, entry("sender-marketing", 50), entry("sender-mailjet", 50))},
			workspace: poolTestWorkspace(), reads: true, wantErr: "sender_pool: sender sender-mailjet is on an integration that cannot send marketing email",
		},
		{name: "no marketing provider is refused", variation: domain.BroadcastVariation{VariationName: "A", TemplateID: "tplA", SenderPool: validPool}, workspace: &domain.Workspace{ID: "w1"}, reads: true, wantErr: "no marketing email provider"},
		{
			name:      "weights that do not add up to a hundred are refused before the workspace is read",
			variation: domain.BroadcastVariation{VariationName: "A", TemplateID: "tplA", SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-marketing", 40), entry("sender-second", 50))},
			wantErr:   "variation 1: sender_pool: the weights must add up to 100, they add up to 90",
		},
		{
			name:      "a single sender is refused",
			variation: domain.BroadcastVariation{VariationName: "A", TemplateID: "tplA", SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-marketing", 100))},
			wantErr:   "between 2 and 50 senders",
		},
		{
			name:      "the same sender twice is refused",
			variation: domain.BroadcastVariation{VariationName: "A", TemplateID: "tplA", SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-marketing", 50), entry("sender-marketing", 50))},
			wantErr:   "listed twice",
		},
		{
			name:      "an unknown mode is refused",
			variation: domain.BroadcastVariation{VariationName: "A", TemplateID: "tplA", SenderPool: poolOf("shuffle", entry("sender-marketing", 50), entry("sender-second", 50))},
			wantErr:   "mode must be",
		},
	}

	for _, tt := range tests {
		variations := []domain.BroadcastVariation{tt.variation}

		t.Run("create: "+tt.name, func(t *testing.T) {
			d := setupBroadcastSvc(t)
			defer d.ctrl.Finish()

			ctx := context.Background()
			req := &domain.CreateBroadcastRequest{
				WorkspaceID:  "w1",
				Name:         "My Campaign",
				Audience:     domain.AudienceSettings{List: "list1", Segments: []string{"seg1"}},
				TestSettings: domain.BroadcastTestSettings{Variations: variations},
			}
			authOK(d.authService, ctx, req.WorkspaceID)
			if tt.reads {
				d.workspaceRepo.EXPECT().GetByID(ctx, req.WorkspaceID).Return(tt.workspace, nil)
			}
			// A refused broadcast is never stored: a CreateBroadcast here is an unexpected call
			if tt.wantErr == "" {
				d.repo.EXPECT().CreateBroadcast(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, b *domain.Broadcast) error {
					require.Len(t, b.TestSettings.Variations, 1)
					assert.Equal(t, tt.variation.SenderPool, b.TestSettings.Variations[0].SenderPool, "the pool is stored as sent")
					assert.Equal(t, "", b.TestSettings.Variations[0].SenderID, "the override the pool replaced is not kept")
					return nil
				})
			}

			created, err := d.svc.CreateBroadcast(ctx, req)
			if tt.wantErr != "" {
				var validationErr domain.ValidationError
				require.ErrorAs(t, err, &validationErr, "a bad pool is answered as a 400")
				assert.Contains(t, validationErr.Message, tt.wantErr)
				assert.Nil(t, created)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, created)
			assert.Equal(t, tt.variation.SenderPool, created.TestSettings.Variations[0].SenderPool, "the created broadcast answers with its pool")
		})

		t.Run("update: "+tt.name, func(t *testing.T) {
			d := setupBroadcastSvc(t)
			defer d.ctrl.Finish()

			ctx := context.Background()
			req := &domain.UpdateBroadcastRequest{
				WorkspaceID:  "w1",
				ID:           "b1",
				Name:         "Updated Name",
				Audience:     domain.AudienceSettings{List: "list1", Segments: []string{"seg1"}},
				Schedule:     domain.ScheduleSettings{IsScheduled: false},
				TestSettings: domain.BroadcastTestSettings{Variations: variations},
			}
			authOK(d.authService, ctx, req.WorkspaceID)
			d.repo.EXPECT().GetBroadcast(ctx, req.WorkspaceID, req.ID).Return(testBroadcast(req.WorkspaceID, req.ID), nil)
			if tt.reads {
				d.workspaceRepo.EXPECT().GetByID(ctx, req.WorkspaceID).Return(tt.workspace, nil)
			}
			if tt.wantErr == "" {
				d.repo.EXPECT().UpdateBroadcast(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, b *domain.Broadcast) error {
					require.Len(t, b.TestSettings.Variations, 1)
					assert.Equal(t, tt.variation.SenderPool, b.TestSettings.Variations[0].SenderPool)
					assert.Equal(t, "", b.TestSettings.Variations[0].SenderID, "the override the pool replaced is not kept")
					return nil
				})
			}

			updated, err := d.svc.UpdateBroadcast(ctx, req)
			if tt.wantErr != "" {
				var validationErr domain.ValidationError
				require.ErrorAs(t, err, &validationErr)
				assert.Contains(t, validationErr.Message, tt.wantErr)
				assert.Nil(t, updated)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.variation.SenderPool, updated.TestSettings.Variations[0].SenderPool)
		})
	}
}

// A test send of a variation with a pool goes out as the broadcast does: the sender the pool
// picks for the recipient, through the integration that owns it.
func TestBroadcastService_SendToIndividual_SenderPool(t *testing.T) {
	type sent struct {
		from, integration, historyFrom string
	}

	// send runs one SendToIndividual with the given variation and returns what went out. advances
	// is how the queue repository answers the next turn of a sequential pool.
	send := func(t *testing.T, variation domain.BroadcastVariation, workspace *domain.Workspace, recipient string, advance func(scope string) (int64, error)) (sent, error) {
		t.Helper()
		d := setupBroadcastSvc(t)
		defer d.ctrl.Finish()

		ctx := context.Background()
		req := &domain.SendToIndividualRequest{WorkspaceID: "w1", BroadcastID: "b1", RecipientEmail: recipient}
		authOK(d.authService, ctx, req.WorkspaceID)
		d.workspaceRepo.EXPECT().GetByID(ctx, req.WorkspaceID).Return(workspace, nil)

		b := testBroadcast(req.WorkspaceID, req.BroadcastID)
		b.TestSettings.Variations = []domain.BroadcastVariation{variation}
		d.repo.EXPECT().GetBroadcast(ctx, req.WorkspaceID, req.BroadcastID).Return(b, nil)
		d.contactRepo.EXPECT().GetContactByEmail(ctx, req.WorkspaceID, req.RecipientEmail).Return(nil, errors.New("not found")).AnyTimes()
		if advance != nil {
			// The test sends' own sequence: an advance of the broadcast's scope, "broadcast:b1:tplA", would be
			// an unexpected call and fail the test
			d.emailQueueRepo.EXPECT().AdvanceSenderPoolPosition(ctx, "w1", "broadcast-test:b1:tplA", int64(1)).
				DoAndReturn(func(_ context.Context, _, scope string, _ int64) (int64, error) { return advance(scope) }).Times(1)
		}

		template := &domain.Template{
			ID: "tplA", Name: "Template A", Channel: "email",
			Email: &domain.EmailTemplate{
				SenderID: "sender-template", Subject: "Hello", CompiledPreview: "<p>preview</p>", VisualEditorTree: createMJMLRootBlock(),
			},
			Category:  string(domain.TemplateCategoryMarketing),
			CreatedAt: time.Now(), UpdatedAt: time.Now(),
		}
		d.templateSvc.EXPECT().GetTemplateByID(ctx, req.WorkspaceID, "tplA", int64(0)).Return(template, nil)
		compiledHTML := "<html>ok</html>"
		d.templateSvc.EXPECT().CompileTemplate(ctx, gomock.Any()).Return(&domain.CompileTemplateResponse{Success: true, HTML: &compiledHTML}, nil).AnyTimes()

		var got sent
		d.emailSvc.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).DoAndReturn(
			func(_ context.Context, request domain.SendEmailProviderRequest, _ bool) error {
				got.from, got.integration = request.FromAddress, request.IntegrationID
				return nil
			},
		).AnyTimes()
		d.messageHistoryRepo.EXPECT().Create(gomock.Any(), req.WorkspaceID, gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, _, _ string, message *domain.MessageHistory) error {
				got.historyFrom = message.ChannelOptions.FromAddress
				return nil
			}).AnyTimes()

		err := d.svc.SendToIndividual(ctx, req)
		return got, err
	}

	t.Run("a sequential pool takes its next turn from the database and sends through the integration that owns the sender", func(t *testing.T) {
		pool := poolOf(domain.SenderPoolModeSequential, entry("sender-marketing", 50), entry("sender-second", 50))
		variation := domain.BroadcastVariation{VariationName: "A", TemplateID: "tplA", SenderPool: pool}

		first, err := send(t, variation, poolTestWorkspace(), "to@example.com", func(string) (int64, error) { return 0, nil })
		require.NoError(t, err)
		second, err := send(t, variation, poolTestWorkspace(), "to@example.com", func(string) (int64, error) { return 1, nil })
		require.NoError(t, err)

		// Turns 0 and 1 of an even pool go to two different senders, each through its own integration
		assert.NotEqual(t, first.from, second.from)
		byFrom := map[string]sent{first.from: first, second.from: second}
		assert.Equal(t, sent{from: "marketing@example.com", integration: "mkt", historyFrom: "marketing@example.com"}, byFrom["marketing@example.com"])
		assert.Equal(t, sent{from: "second@example.com", integration: "second", historyFrom: "second@example.com"}, byFrom["second@example.com"])
	})

	t.Run("a sticky pool sends the same recipient from the same sender every time and takes no turn", func(t *testing.T) {
		variation := domain.BroadcastVariation{VariationName: "A", TemplateID: "tplA", SenderPool: poolOf(domain.SenderPoolModeSticky, entry("sender-marketing", 50), entry("sender-second", 50))}

		seen := map[string]bool{}
		for _, recipient := range []string{"a@example.com", "b@example.com", "c@example.com", "d@example.com", "e@example.com", "f@example.com", "g@example.com", "h@example.com"} {
			one, err := send(t, variation, poolTestWorkspace(), recipient, nil)
			require.NoError(t, err)
			again, err := send(t, variation, poolTestWorkspace(), recipient, nil)
			require.NoError(t, err)
			assert.Equal(t, one, again, recipient)
			seen[one.from] = true
		}
		assert.Len(t, seen, 2, "the recipients are spread over both senders")
	})

	t.Run("a sender that vanished is skipped", func(t *testing.T) {
		variation := domain.BroadcastVariation{VariationName: "A", TemplateID: "tplA", SenderPool: poolOf(domain.SenderPoolModeRandom, entry("sender-gone", 70), entry("sender-second", 30))}

		got, err := send(t, variation, poolTestWorkspace(), "to@example.com", nil)
		require.NoError(t, err)
		assert.Equal(t, sent{from: "second@example.com", integration: "second", historyFrom: "second@example.com"}, got)
	})

	t.Run("with no sender left the test is refused: the broadcast would pause, so nothing goes out from the template's sender or the override the pool replaced", func(t *testing.T) {
		pool := poolOf(domain.SenderPoolModeSequential, entry("sender-gone", 50), entry("sender-mailjet", 50))

		for _, override := range []string{"", "sender-second"} {
			got, err := send(t, domain.BroadcastVariation{VariationName: "A", TemplateID: "tplA", SenderID: override, SenderPool: pool}, poolTestWorkspace(), "to@example.com", nil)
			require.Error(t, err, "override %q", override)
			var validationErr domain.ValidationError
			require.ErrorAs(t, err, &validationErr, "override %q: the caller can read why", override)
			assert.Contains(t, validationErr.Message, "sender pool")
			assert.Equal(t, sent{}, got, "override %q: nothing went out and no history was written", override)
		}
	})

	t.Run("the pool takes precedence over the variation's own sender", func(t *testing.T) {
		variation := domain.BroadcastVariation{VariationName: "A", TemplateID: "tplA", SenderID: "sender-marketing", SenderPool: poolOf(domain.SenderPoolModeRandom, entry("sender-second", 99), entry("sender-gone", 1))}

		got, err := send(t, variation, poolTestWorkspace(), "to@example.com", nil)
		require.NoError(t, err)
		assert.Equal(t, "second@example.com", got.from)
	})

	t.Run("a turn that cannot be taken fails the send instead of sending from a guessed sender", func(t *testing.T) {
		variation := domain.BroadcastVariation{VariationName: "A", TemplateID: "tplA", SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-marketing", 50), entry("sender-second", 50))}

		got, err := send(t, variation, poolTestWorkspace(), "to@example.com", func(string) (int64, error) { return 0, errors.New("connection lost") })
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to get sender for broadcast")
		assert.Equal(t, sent{}, got, "nothing went out")
	})

	t.Run("a variation without a pool sends exactly as before and takes no turn", func(t *testing.T) {
		got, err := send(t, domain.BroadcastVariation{VariationName: "A", TemplateID: "tplA", SenderID: "sender-second"}, poolTestWorkspace(), "to@example.com", nil)
		require.NoError(t, err)
		assert.Equal(t, sent{from: "second@example.com", integration: "second", historyFrom: "second@example.com"}, got)
	})
}
