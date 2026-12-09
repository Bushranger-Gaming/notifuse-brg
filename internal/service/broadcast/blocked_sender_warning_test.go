package broadcast

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// loggedWarning is one Warn call: its message and the fields it was logged with.
type loggedWarning struct {
	message string
	fields  map[string]interface{}
}

// warningRecorder keeps every Warn line with the fields of the WithFields calls that led to it.
type warningRecorder struct {
	mu       *sync.Mutex
	warnings *[]loggedWarning
	fields   map[string]interface{}
}

func newWarningRecorder() *warningRecorder {
	return &warningRecorder{mu: &sync.Mutex{}, warnings: &[]loggedWarning{}}
}

func (r *warningRecorder) Warn(msg string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	*r.warnings = append(*r.warnings, loggedWarning{message: msg, fields: r.fields})
}
func (r *warningRecorder) Debug(string) {}
func (r *warningRecorder) Info(string)  {}
func (r *warningRecorder) Error(string) {}
func (r *warningRecorder) Fatal(string) {}
func (r *warningRecorder) WithField(key string, value interface{}) logger.Logger {
	return r.WithFields(map[string]interface{}{key: value})
}
func (r *warningRecorder) WithFields(fields map[string]interface{}) logger.Logger {
	merged := make(map[string]interface{}, len(r.fields)+len(fields))
	for k, v := range r.fields {
		merged[k] = v
	}
	for k, v := range fields {
		merged[k] = v
	}
	return &warningRecorder{mu: r.mu, warnings: r.warnings, fields: merged}
}

func (r *warningRecorder) recorded() []loggedWarning {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]loggedWarning(nil), *r.warnings...)
}

const blockedSenderWarning = "Sender is on an integration that cannot send marketing email, sending with the default sender"

// blockedSenderWorkspace is the marketing integration of the fixture and a Mailjet one,
// which cannot serve marketing sends, with a sender of its own.
func blockedSenderWorkspace(emailProvider *domain.EmailProvider) *domain.Workspace {
	return &domain.Workspace{
		Settings: domain.WorkspaceSettings{MarketingEmailProviderID: "integration-1"},
		Integrations: domain.Integrations{
			{ID: "integration-1", Type: domain.IntegrationTypeEmail, EmailProvider: *emailProvider},
			{ID: "integration-mailjet", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
				Kind:    domain.EmailProviderKindMailjet,
				Senders: []domain.EmailSender{{ID: "sender-mailjet", Email: "mailjet@example.com", Name: "Mailjet", IsDefault: true}},
			}},
		},
	}
}

// A sender that only an integration too transactional for marketing owns is replaced by the
// default sender on every recipient, and each recipient used to log it: a broadcast to a
// hundred thousand recipients logged a hundred thousand identical lines. The warning is
// logged once for each broadcast, template and sender, and names the sender it is about,
// whether a variation chose it or the template did.
func TestBlockedSenderWarning_QueueSender(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	log := newWarningRecorder()
	qms := NewQueueMessageSender(
		mocks.NewMockEmailQueueRepository(ctrl),
		mocks.NewMockBroadcastRepository(ctrl),
		mocks.NewMockMessageHistoryRepository(ctrl),
		mocks.NewMockTemplateRepository(ctrl),
		nil, log, nil, "https://api.example.com",
	).(*queueMessageSender)

	emailProvider, templates := newVariationSenderFixture()
	workspace := blockedSenderWorkspace(emailProvider)
	blockedTemplate := *templates["tpl-a"]
	blockedTemplateEmail := *templates["tpl-a"].Email
	blockedTemplateEmail.SenderID = "sender-mailjet"
	blockedTemplate.Email = &blockedTemplateEmail

	build := func(broadcastID string, template *domain.Template, overrideSenderID, email string) {
		t.Helper()
		broadcast := &domain.Broadcast{ID: broadcastID, WorkspaceID: "workspace-1", UTMParameters: &domain.UTMParameters{}}
		entry, err := qms.buildQueueEntry(context.Background(), "workspace-1", "integration-1", "", "https://api.test.com",
			testTrackingDecision(true), nil, broadcast, "msg-1", email, template,
			map[string]interface{}{}, emailProvider, "", "", overrideSenderID, workspace)
		require.NoError(t, err)
		// Every recipient still gets the default sender, warned about or not
		assert.Equal(t, "default@example.com", entry.Payload.FromAddress)
	}

	t.Run("a variation sender is warned about once however many recipients it is sent to", func(t *testing.T) {
		before := len(log.recorded())
		for _, recipient := range []string{"one@example.com", "two@example.com", "three@example.com"} {
			build("broadcast-1", templates["tpl-a"], "sender-mailjet", recipient)
		}

		warnings := log.recorded()[before:]
		require.Len(t, warnings, 1)
		assert.Equal(t, blockedSenderWarning, warnings[0].message)
		assert.Equal(t, "broadcast-1", warnings[0].fields["broadcast_id"])
		assert.Equal(t, "workspace-1", warnings[0].fields["workspace_id"])
		assert.Equal(t, "tpl-a", warnings[0].fields["template_id"])
		assert.Equal(t, "sender-mailjet", warnings[0].fields["sender_id"])
		assert.Equal(t, "variation", warnings[0].fields["sender_source"])
		for _, value := range warnings[0].fields {
			assert.NotContains(t, value, "@example.com", "a recipient's address never goes in the warning")
		}
	})

	t.Run("another broadcast with the same sender is warned about again", func(t *testing.T) {
		before := len(log.recorded())
		build("broadcast-2", templates["tpl-a"], "sender-mailjet", "one@example.com")
		build("broadcast-2", templates["tpl-a"], "sender-mailjet", "two@example.com")

		warnings := log.recorded()[before:]
		require.Len(t, warnings, 1)
		assert.Equal(t, "broadcast-2", warnings[0].fields["broadcast_id"])
	})

	t.Run("the same broadcast id in another workspace is warned about again", func(t *testing.T) {
		before := len(log.recorded())
		broadcast := &domain.Broadcast{ID: "broadcast-1", WorkspaceID: "workspace-2", UTMParameters: &domain.UTMParameters{}}
		_, err := qms.buildQueueEntry(context.Background(), "workspace-2", "integration-1", "", "https://api.test.com",
			testTrackingDecision(true), nil, broadcast, "msg-1", "one@example.com", templates["tpl-a"],
			map[string]interface{}{}, emailProvider, "", "", "sender-mailjet", workspace)
		require.NoError(t, err)

		warnings := log.recorded()[before:]
		require.Len(t, warnings, 1)
		assert.Equal(t, "workspace-2", warnings[0].fields["workspace_id"])
		assert.Equal(t, "broadcast-1", warnings[0].fields["broadcast_id"])
	})

	t.Run("another variation of the same broadcast is warned about again", func(t *testing.T) {
		before := len(log.recorded())
		build("broadcast-1", templates["tpl-b"], "sender-mailjet", "one@example.com")

		warnings := log.recorded()[before:]
		require.Len(t, warnings, 1)
		assert.Equal(t, "tpl-b", warnings[0].fields["template_id"])
	})

	t.Run("a template sender that is the blocked one is named, once", func(t *testing.T) {
		before := len(log.recorded())
		build("broadcast-3", &blockedTemplate, "", "one@example.com")
		build("broadcast-3", &blockedTemplate, "", "two@example.com")

		warnings := log.recorded()[before:]
		require.Len(t, warnings, 1)
		assert.Equal(t, "sender-mailjet", warnings[0].fields["sender_id"])
		assert.Equal(t, "template", warnings[0].fields["sender_source"])
	})

	t.Run("a sender that is not blocked logs nothing", func(t *testing.T) {
		before := len(log.recorded())
		build2 := func() {
			broadcast := &domain.Broadcast{ID: "broadcast-4", WorkspaceID: "workspace-1", UTMParameters: &domain.UTMParameters{}}
			_, err := qms.buildQueueEntry(context.Background(), "workspace-1", "integration-1", "", "https://api.test.com",
				testTrackingDecision(true), nil, broadcast, "msg-1", "one@example.com", templates["tpl-a"],
				map[string]interface{}{}, emailProvider, "", "", "sender-two", workspace)
			require.NoError(t, err)
		}
		build2()

		assert.Empty(t, log.recorded()[before:])
	})
}

// The direct sender, unused while the queue sender is on, warns the same way.
func TestBlockedSenderWarning_DirectSender(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	log := newWarningRecorder()
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil).Times(3)
	sender := NewMessageSender(
		mocks.NewMockBroadcastRepository(ctrl),
		mocks.NewMockMessageHistoryRepository(ctrl),
		mocks.NewMockTemplateRepository(ctrl),
		mockEmailService, nil, log, TestConfig(), "",
	)

	emailProvider := &domain.EmailProvider{
		Kind:    domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{{ID: "sender-default", Email: "default@example.com", Name: "Default", IsDefault: true}},
		SMTP:    &domain.SMTPSettings{Host: "smtp.example.com", Port: 587, Username: "user", Password: "pass", UseTLS: true},
	}
	workspace := blockedSenderWorkspace(emailProvider)
	template := &domain.Template{
		ID: "tpl-a",
		Email: &domain.EmailTemplate{
			SenderID:         "sender-default",
			Subject:          "Subject A",
			VisualEditorTree: createValidTestTree(createTestTextBlock("txt1", "Test content")),
		},
	}
	broadcast := &domain.Broadcast{
		ID:            "broadcast-123",
		WorkspaceID:   "workspace-123",
		UTMParameters: &domain.UTMParameters{Source: "test", Medium: "email", Campaign: "unit-test"},
		TestSettings: domain.BroadcastTestSettings{
			Variations: []domain.BroadcastVariation{{VariationName: "A", TemplateID: "tpl-a", SenderID: "sender-mailjet"}},
		},
	}

	for _, recipient := range []string{"one@example.com", "two@example.com", "three@example.com"} {
		err := sender.SendToRecipient(context.Background(), "workspace-123", "integration-1", "", "https://api.test.com", testTrackingDecision(true), nil,
			broadcast, "message-123", recipient, template, map[string]interface{}{}, emailProvider, time.Now().Add(30*time.Second), "", "", workspace)
		require.NoError(t, err)
	}

	warnings := log.recorded()
	require.Len(t, warnings, 1)
	assert.Equal(t, blockedSenderWarning, warnings[0].message)
	assert.Equal(t, "broadcast-123", warnings[0].fields["broadcast_id"])
	assert.Equal(t, "sender-mailjet", warnings[0].fields["sender_id"])
	assert.Equal(t, "variation", warnings[0].fields["sender_source"])
	for _, value := range warnings[0].fields {
		assert.NotContains(t, value, "@example.com", "a recipient's address never goes in the warning")
	}
}

// Every queue row records the sender it was queued with, so a retry knows who owned its From even
// when no variation chose a sender and the row carries the template's. The worker still holds only
// an override to the sender check: SenderID is unchanged.
func TestQueueMessageSender_RecordsTheSenderTheRowWasQueuedWith(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	qms := NewQueueMessageSender(
		mocks.NewMockEmailQueueRepository(ctrl),
		mocks.NewMockBroadcastRepository(ctrl),
		mocks.NewMockMessageHistoryRepository(ctrl),
		mocks.NewMockTemplateRepository(ctrl),
		nil, newWarningRecorder(), nil, "https://api.example.com",
	).(*queueMessageSender)

	emailProvider, templates := newVariationSenderFixture()
	workspace := blockedSenderWorkspace(emailProvider)
	workspace.Integrations = append(workspace.Integrations, domain.Integration{
		ID: "integration-2", Type: domain.IntegrationTypeEmail,
		EmailProvider: domain.EmailProvider{
			Kind:    domain.EmailProviderKindSMTP,
			Senders: []domain.EmailSender{{ID: "sender-second", Email: "second@example.com", Name: "Second", IsDefault: true}},
		},
	})
	secondTemplate := *templates["tpl-a"]
	secondTemplateEmail := *templates["tpl-a"].Email
	secondTemplateEmail.SenderID = "sender-second"
	secondTemplate.Email = &secondTemplateEmail
	noSenderTemplate := *templates["tpl-a"]
	noSenderTemplateEmail := *templates["tpl-a"].Email
	noSenderTemplateEmail.SenderID = ""
	noSenderTemplate.Email = &noSenderTemplateEmail

	build := func(template *domain.Template, overrideSenderID string) *domain.EmailQueueEntry {
		t.Helper()
		broadcast := &domain.Broadcast{ID: "broadcast-1", WorkspaceID: "workspace-1", UTMParameters: &domain.UTMParameters{}}
		entry, err := qms.buildQueueEntry(context.Background(), "workspace-1", "integration-1", "", "https://api.test.com",
			testTrackingDecision(true), nil, broadcast, "msg-1", "user@example.com", template,
			map[string]interface{}{}, emailProvider, "", "", overrideSenderID, workspace)
		require.NoError(t, err)
		return entry
	}

	tests := []struct {
		name         string
		template     *domain.Template
		override     string
		wantResolved string
		wantOverride string
		wantFrom     string
		wantIntegr   string
	}{
		{"a variation's sender", templates["tpl-a"], "sender-two", "sender-two", "sender-two", "two@example.com", "integration-1"},
		{"the template's sender, with no override", templates["tpl-a"], "", "sender-default", "", "default@example.com", "integration-1"},
		{"the template's sender of a second integration, with no override", &secondTemplate, "", "sender-second", "", "second@example.com", "integration-2"},
		{"the default sender of the provider, when nothing names one", &noSenderTemplate, "", "sender-default", "", "default@example.com", "integration-1"},
		{"the default sender a blocked override fell back to", templates["tpl-a"], "sender-mailjet", "sender-default", "", "default@example.com", "integration-1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entry := build(tt.template, tt.override)

			assert.Equal(t, tt.wantResolved, entry.Payload.ResolvedSenderID)
			assert.Equal(t, tt.wantOverride, entry.Payload.SenderID)
			assert.Equal(t, tt.wantFrom, entry.Payload.FromAddress)
			assert.Equal(t, tt.wantIntegr, entry.IntegrationID)
		})
	}
}

// The direct sender records the From of the message in its history. With senders spread over
// several integrations that is the From of the integration the send actually went through, which
// the marketing provider alone cannot say: asked for a template sender it does not have, it would
// answer with its own default.
func TestSendBatch_RecordsTheFromOfTheIntegrationTheSendWentThrough(t *testing.T) {
	marketingDefault := domain.EmailSender{ID: "sender-default", Email: "default@example.com", Name: "Default", IsDefault: true}
	emailProvider := &domain.EmailProvider{
		Kind:    domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{marketingDefault},
		SMTP:    &domain.SMTPSettings{Host: "smtp.example.com", Port: 587, Username: "user", Password: "pass", UseTLS: true},
	}
	workspace := &domain.Workspace{
		Settings: domain.WorkspaceSettings{MarketingEmailProviderID: "integration-1"},
		Integrations: domain.Integrations{
			{ID: "integration-1", Type: domain.IntegrationTypeEmail, EmailProvider: *emailProvider},
			{ID: "integration-2", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
				Kind: domain.EmailProviderKindSMTP,
				Senders: []domain.EmailSender{
					{ID: "sender-second", Email: "second@example.com", Name: "Second", IsDefault: true},
					{ID: "sender-offers", Email: "offers@example.com", Name: "Offers"},
				},
			}},
			{ID: "integration-mailjet", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
				Kind:    domain.EmailProviderKindMailjet,
				Senders: []domain.EmailSender{{ID: "sender-mailjet", Email: "mailjet@example.com", Name: "Mailjet", IsDefault: true}},
			}},
		},
	}

	tests := []struct {
		name           string
		templateSender string
		variationSend  string
		wantFrom       string
		wantIntegr     string
	}{
		{"a template sender of a second integration", "sender-second", "", "second@example.com", "integration-2"},
		{"a variation sender of a second integration", "sender-default", "sender-offers", "offers@example.com", "integration-2"},
		{"a sender of the marketing integration", "sender-default", "", "default@example.com", "integration-1"},
		{"a sender only an integration that cannot send marketing has", "sender-default", "sender-mailjet", "default@example.com", "integration-1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
			mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
			mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).
				DoAndReturn(func(_ context.Context, request domain.SendEmailProviderRequest, _ bool) error {
					assert.Equal(t, tt.wantFrom, request.FromAddress)
					assert.Equal(t, tt.wantIntegr, request.IntegrationID)
					return nil
				})
			mockMessageHistoryRepo.EXPECT().Create(gomock.Any(), "workspace-123", gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, _, _ string, msg *domain.MessageHistory) error {
					require.NotNil(t, msg.ChannelOptions)
					assert.Equal(t, tt.wantFrom, msg.ChannelOptions.FromAddress, "the history names the From the send used")
					return nil
				})
			template := &domain.Template{
				ID: "tpl-a",
				Email: &domain.EmailTemplate{
					SenderID:         tt.templateSender,
					Subject:          "Subject",
					VisualEditorTree: createValidTestTree(createTestTextBlock("txt1", "Test content")),
				},
			}
			broadcast := &domain.Broadcast{
				ID:            "broadcast-123",
				WorkspaceID:   "workspace-123",
				Audience:      domain.AudienceSettings{List: "list-1"},
				UTMParameters: &domain.UTMParameters{Source: "test", Medium: "email", Campaign: "unit-test"},
				TestSettings: domain.BroadcastTestSettings{
					Variations: []domain.BroadcastVariation{{VariationName: "A", TemplateID: "tpl-a", SenderID: tt.variationSend}},
				},
			}
			recipients := []*domain.ContactWithList{{Contact: &domain.Contact{Email: "recipient@example.com"}, ListID: "list-1", ListName: "Test List"}}
			mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
			mockBroadcastRepo.EXPECT().GetBroadcast(gomock.Any(), "workspace-123", "broadcast-123").Return(broadcast, nil)
			sender := NewMessageSender(mockBroadcastRepo, mockMessageHistoryRepo, mocks.NewMockTemplateRepository(ctrl),
				mockEmailService, nil, newWarningRecorder(), TestConfig(), "")

			sent, failed, err := sender.SendBatch(context.Background(), "workspace-123", "integration-1", "secret-key-123", "https://api.example.com", "",
				testTrackingPolicy(true), nil, "broadcast-123", recipients, map[string]*domain.Template{"tpl-a": template}, emailProvider,
				time.Now().Add(30*time.Second), "", workspace)

			require.NoError(t, err)
			assert.Equal(t, 1, sent)
			assert.Equal(t, 0, failed)
		})
	}
}
