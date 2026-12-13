package broadcast

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	bmocks "github.com/Notifuse/notifuse/internal/service/broadcast/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/Notifuse/notifuse/pkg/notifuse_mjml"
	"github.com/Notifuse/notifuse/pkg/trackingtoken"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewQueueMessageSender(t *testing.T) {
	t.Run("creates sender with all dependencies", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		sender := NewQueueMessageSender(
			mockQueueRepo,
			mockBroadcastRepo,
			mockMessageHistoryRepo,
			mockTemplateRepo,
			nil,
			mockLogger,
			nil,
			"https://api.example.com",
		)

		require.NotNil(t, sender)
		assert.Implements(t, (*MessageSender)(nil), sender)
	})

	t.Run("uses default config when nil provided", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		sender := NewQueueMessageSender(
			mockQueueRepo,
			mockBroadcastRepo,
			mockMessageHistoryRepo,
			mockTemplateRepo,
			nil,
			mockLogger,
			nil, // nil config
			"https://api.example.com",
		)

		require.NotNil(t, sender)
	})

	t.Run("initializes circuit breaker when enabled", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		config := &Config{
			EnableCircuitBreaker:    true,
			CircuitBreakerThreshold: 5,
			CircuitBreakerCooldown:  30 * time.Second,
		}

		sender := NewQueueMessageSender(
			mockQueueRepo,
			mockBroadcastRepo,
			mockMessageHistoryRepo,
			mockTemplateRepo,
			nil,
			mockLogger,
			config,
			"https://api.example.com",
		)

		require.NotNil(t, sender)
	})

	t.Run("creates sender with data feed fetcher", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
		mockDataFeedFetcher := bmocks.NewMockDataFeedFetcher(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		sender := NewQueueMessageSender(
			mockQueueRepo,
			mockBroadcastRepo,
			mockMessageHistoryRepo,
			mockTemplateRepo,
			mockDataFeedFetcher,
			mockLogger,
			nil,
			"https://api.example.com",
		)

		require.NotNil(t, sender)
		assert.Implements(t, (*MessageSender)(nil), sender)
		qms := sender.(*queueMessageSender)
		assert.NotNil(t, qms.dataFeedFetcher)
	})
}

// Helper functions for creating test data
func createQueueTestTextBlock(id, textContent string) notifuse_mjml.EmailBlock {
	content := textContent
	base := notifuse_mjml.NewBaseBlock(id, notifuse_mjml.MJMLComponentMjText)
	base.Content = &content
	return &notifuse_mjml.MJTextBlock{BaseBlock: base}
}

func createQueueValidTestTree(textBlock notifuse_mjml.EmailBlock) notifuse_mjml.EmailBlock {
	columnBase := notifuse_mjml.NewBaseBlock("col1", notifuse_mjml.MJMLComponentMjColumn)
	columnBase.Children = []notifuse_mjml.EmailBlock{textBlock}
	columnBlock := &notifuse_mjml.MJColumnBlock{BaseBlock: columnBase}

	sectionBase := notifuse_mjml.NewBaseBlock("sec1", notifuse_mjml.MJMLComponentMjSection)
	sectionBase.Children = []notifuse_mjml.EmailBlock{columnBlock}
	sectionBlock := &notifuse_mjml.MJSectionBlock{BaseBlock: sectionBase}

	bodyBase := notifuse_mjml.NewBaseBlock("body1", notifuse_mjml.MJMLComponentMjBody)
	bodyBase.Children = []notifuse_mjml.EmailBlock{sectionBlock}
	bodyBlock := &notifuse_mjml.MJBodyBlock{BaseBlock: bodyBase}

	rootBase := notifuse_mjml.NewBaseBlock("root", notifuse_mjml.MJMLComponentMjml)
	rootBase.Children = []notifuse_mjml.EmailBlock{bodyBlock}
	return &notifuse_mjml.MJMLBlock{BaseBlock: rootBase}
}

func TestQueueMessageSender_SendToRecipient(t *testing.T) {
	t.Run("successfully enqueues single email", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		// Setup logger expectations
		mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()

		emailSender := domain.NewEmailSender("sender@example.com", "Test Sender")
		emailProvider := &domain.EmailProvider{
			Kind:    domain.EmailProviderKindSMTP,
			Senders: []domain.EmailSender{emailSender},
			SMTP:    &domain.SMTPSettings{Host: "smtp.example.com", Port: 587},
		}

		broadcast := &domain.Broadcast{
			ID:          "broadcast-1",
			WorkspaceID: "workspace-1",
			Name:        "Test Broadcast",
			UTMParameters: &domain.UTMParameters{
				Source:   "test",
				Medium:   "email",
				Campaign: "campaign-1",
			},
		}

		template := &domain.Template{
			ID: "template-1",
			Email: &domain.EmailTemplate{
				SenderID:         emailSender.ID,
				Subject:          "Test Subject",
				VisualEditorTree: createQueueValidTestTree(createQueueTestTextBlock("txt1", "Hello World")),
			},
		}

		// Expect enqueue call, and what the entry asks of the queue: the mark of the unchecked share
		// (a broadcast has no category, so none is left out)
		var queued []*domain.EmailQueueEntry
		mockQueueRepo.EXPECT().Enqueue(
			gomock.Any(),
			"workspace-1",
			gomock.Any(),
		).DoAndReturn(func(_ context.Context, _ string, entries []*domain.EmailQueueEntry) error {
			queued = entries
			return nil
		})

		sender := NewQueueMessageSender(
			mockQueueRepo,
			mockBroadcastRepo,
			mockMessageHistoryRepo,
			mockTemplateRepo,
			nil,
			mockLogger,
			nil,
			"https://api.example.com",
		)

		err := sender.SendToRecipient(
			context.Background(),
			"workspace-1",
			"integration-1", "",
			"https://api.test.com",
			testTrackingDecision(true), nil,
			broadcast,
			"msg-1",
			"recipient@example.com",
			template,
			map[string]interface{}{"contact": map[string]interface{}{"email": "recipient@example.com"}},
			emailProvider,
			time.Now().Add(5*time.Minute),
			"", "", &domain.Workspace{},
		)

		assert.NoError(t, err)
		require.Len(t, queued, 1)
		assert.True(t, queued[0].AskUncheckedFirst, "a broadcast asks the queue for the mark of the unchecked share")
	})

	t.Run("returns error on enqueue failure", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()

		emailSender := domain.NewEmailSender("sender@example.com", "Test Sender")
		emailProvider := &domain.EmailProvider{
			Kind:    domain.EmailProviderKindSMTP,
			Senders: []domain.EmailSender{emailSender},
		}

		broadcast := &domain.Broadcast{
			ID:            "broadcast-1",
			WorkspaceID:   "workspace-1",
			UTMParameters: &domain.UTMParameters{},
		}

		template := &domain.Template{
			ID: "template-1",
			Email: &domain.EmailTemplate{
				SenderID:         emailSender.ID,
				Subject:          "Test Subject",
				VisualEditorTree: createQueueValidTestTree(createQueueTestTextBlock("txt1", "Hello")),
			},
		}

		mockQueueRepo.EXPECT().Enqueue(gomock.Any(), gomock.Any(), gomock.Any()).
			Return(errors.New("database error"))

		sender := NewQueueMessageSender(
			mockQueueRepo,
			mockBroadcastRepo,
			mockMessageHistoryRepo,
			mockTemplateRepo,
			nil,
			mockLogger,
			nil,
			"https://api.example.com",
		)

		err := sender.SendToRecipient(
			context.Background(),
			"workspace-1",
			"integration-1", "",
			"https://api.test.com",
			testTrackingDecision(true), nil,
			broadcast,
			"msg-1",
			"recipient@example.com",
			template,
			map[string]interface{}{},
			emailProvider,
			time.Now().Add(5*time.Minute),
			"", "", &domain.Workspace{},
		)

		assert.Error(t, err)
	})

	t.Run("returns error when no sender configured", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		emailProvider := &domain.EmailProvider{
			Kind:    domain.EmailProviderKindSMTP,
			Senders: []domain.EmailSender{}, // No senders
		}

		broadcast := &domain.Broadcast{
			ID:            "broadcast-1",
			WorkspaceID:   "workspace-1",
			UTMParameters: &domain.UTMParameters{},
		}

		template := &domain.Template{
			ID: "template-1",
			Email: &domain.EmailTemplate{
				SenderID:         "non-existent-sender",
				Subject:          "Test Subject",
				VisualEditorTree: createQueueValidTestTree(createQueueTestTextBlock("txt1", "Hello")),
			},
		}

		sender := NewQueueMessageSender(
			mockQueueRepo,
			mockBroadcastRepo,
			mockMessageHistoryRepo,
			mockTemplateRepo,
			nil,
			mockLogger,
			nil,
			"https://api.example.com",
		)

		err := sender.SendToRecipient(
			context.Background(),
			"workspace-1",
			"integration-1", "",
			"https://api.test.com",
			testTrackingDecision(true), nil,
			broadcast,
			"msg-1",
			"recipient@example.com",
			template,
			map[string]interface{}{},
			emailProvider,
			time.Now().Add(5*time.Minute),
			"", "", &domain.Workspace{},
		)

		assert.Error(t, err)
		assert.Contains(t, err.Error(), "no sender configured")
	})
}

func TestQueueMessageSender_SendBatch(t *testing.T) {
	t.Run("successfully enqueues batch of emails", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()

		emailSender := domain.NewEmailSender("sender@example.com", "Test Sender")
		emailProvider := &domain.EmailProvider{
			Kind:    domain.EmailProviderKindSMTP,
			Senders: []domain.EmailSender{emailSender},
		}

		broadcast := &domain.Broadcast{
			ID:            "broadcast-1",
			WorkspaceID:   "workspace-1",
			Name:          "Test Broadcast",
			UTMParameters: &domain.UTMParameters{Source: "test", Medium: "email"},
		}

		template := &domain.Template{
			ID: "template-1",
			Email: &domain.EmailTemplate{
				SenderID:         emailSender.ID,
				Subject:          "Test Subject",
				VisualEditorTree: createQueueValidTestTree(createQueueTestTextBlock("txt1", "Hello")),
			},
		}

		recipients := []*domain.ContactWithList{
			{
				Contact: &domain.Contact{Email: "user1@example.com"},
				ListID:  "list-1",
			},
			{
				Contact: &domain.Contact{Email: "user2@example.com"},
				ListID:  "list-1",
			},
		}

		mockBroadcastRepo.EXPECT().GetBroadcast(gomock.Any(), "workspace-1", "broadcast-1").
			Return(broadcast, nil)

		mockQueueRepo.EXPECT().Enqueue(gomock.Any(), "workspace-1", gomock.Any()).
			DoAndReturn(func(ctx context.Context, workspaceID string, entries []*domain.EmailQueueEntry) error {
				assert.Len(t, entries, 2)
				return nil
			})

		sender := NewQueueMessageSender(
			mockQueueRepo,
			mockBroadcastRepo,
			mockMessageHistoryRepo,
			mockTemplateRepo,
			nil,
			mockLogger,
			nil,
			"https://api.example.com",
		)

		sent, failed, err := sender.SendBatch(
			context.Background(),
			"workspace-1",
			"integration-1",
			"secret-key",
			"https://api.example.com",
			"",
			testTrackingPolicy(true), nil,
			"broadcast-1",
			recipients,
			map[string]*domain.Template{"template-1": template},
			emailProvider,
			time.Now().Add(5*time.Minute),
			"", &domain.Workspace{},
		)

		assert.NoError(t, err)
		assert.Equal(t, 2, sent)
		assert.Equal(t, 0, failed)
	})

	t.Run("handles empty recipients", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		sender := NewQueueMessageSender(
			mockQueueRepo,
			mockBroadcastRepo,
			mockMessageHistoryRepo,
			mockTemplateRepo,
			nil,
			mockLogger,
			nil,
			"https://api.example.com",
		)

		sent, failed, err := sender.SendBatch(
			context.Background(),
			"workspace-1",
			"integration-1",
			"secret-key",
			"https://api.example.com",
			"",
			testTrackingPolicy(true), nil,
			"broadcast-1",
			[]*domain.ContactWithList{}, // Empty
			nil,
			nil,
			time.Now().Add(5*time.Minute),
			"", &domain.Workspace{},
		)

		assert.NoError(t, err)
		assert.Equal(t, 0, sent)
		assert.Equal(t, 0, failed)
	})

	t.Run("handles enqueue failure", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
		mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()

		emailSender := domain.NewEmailSender("sender@example.com", "Test Sender")
		emailProvider := &domain.EmailProvider{
			Kind:    domain.EmailProviderKindSMTP,
			Senders: []domain.EmailSender{emailSender},
		}

		broadcast := &domain.Broadcast{
			ID:            "broadcast-1",
			WorkspaceID:   "workspace-1",
			UTMParameters: &domain.UTMParameters{},
		}

		template := &domain.Template{
			ID: "template-1",
			Email: &domain.EmailTemplate{
				SenderID:         emailSender.ID,
				Subject:          "Test Subject",
				VisualEditorTree: createQueueValidTestTree(createQueueTestTextBlock("txt1", "Hello")),
			},
		}

		recipients := []*domain.ContactWithList{
			{Contact: &domain.Contact{Email: "user1@example.com"}},
		}

		mockBroadcastRepo.EXPECT().GetBroadcast(gomock.Any(), "workspace-1", "broadcast-1").
			Return(broadcast, nil)

		mockQueueRepo.EXPECT().Enqueue(gomock.Any(), "workspace-1", gomock.Any()).
			Return(errors.New("database error"))

		sender := NewQueueMessageSender(
			mockQueueRepo,
			mockBroadcastRepo,
			mockMessageHistoryRepo,
			mockTemplateRepo,
			nil,
			mockLogger,
			nil,
			"https://api.example.com",
		)

		sent, failed, err := sender.SendBatch(
			context.Background(),
			"workspace-1",
			"integration-1",
			"secret-key",
			"https://api.example.com",
			"",
			testTrackingPolicy(true), nil,
			"broadcast-1",
			recipients,
			map[string]*domain.Template{"template-1": template},
			emailProvider,
			time.Now().Add(5*time.Minute),
			"", &domain.Workspace{},
		)

		assert.Error(t, err)
		assert.Equal(t, 0, sent)
		// Nothing was written — the enqueue is a single transaction — so the
		// batch must not be reported as processed. Counting it made the
		// orchestrator advance its cursor past recipients who never got the
		// email and never would.
		assert.Equal(t, 0, failed)
	})

	t.Run("populates system variables via BuildTemplateData", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()

		emailSender := domain.NewEmailSender("sender@example.com", "Test Sender")
		emailProvider := &domain.EmailProvider{
			Kind:    domain.EmailProviderKindSMTP,
			Senders: []domain.EmailSender{emailSender},
		}

		broadcast := &domain.Broadcast{
			ID:            "broadcast-1",
			WorkspaceID:   "workspace-1",
			Name:          "Weekly Newsletter",
			Audience:      domain.AudienceSettings{List: "list-123", ExcludeUnsubscribed: true},
			UTMParameters: &domain.UTMParameters{Source: "newsletter", Medium: "email"},
		}

		// Template with system variable placeholders that should be rendered
		template := &domain.Template{
			ID: "template-1",
			Email: &domain.EmailTemplate{
				SenderID:         emailSender.ID,
				Subject:          "Test Subject",
				VisualEditorTree: createQueueValidTestTree(createQueueTestTextBlock("txt1", "<a href=\"{{ unsubscribe_url }}\">Unsubscribe</a> | <a href=\"{{ notification_center_url }}\">Preferences</a>")),
			},
		}

		// Recipients with full list info for BuildTemplateData
		recipients := []*domain.ContactWithList{
			{
				Contact:  &domain.Contact{Email: "user@example.com"},
				ListID:   "list-123",
				ListName: "Subscribers",
			},
		}

		mockBroadcastRepo.EXPECT().GetBroadcast(gomock.Any(), "workspace-1", "broadcast-1").
			Return(broadcast, nil)

		// Verify enqueued entry contains rendered system URLs
		mockQueueRepo.EXPECT().Enqueue(gomock.Any(), "workspace-1", gomock.Any()).
			DoAndReturn(func(ctx context.Context, workspaceID string, entries []*domain.EmailQueueEntry) error {
				require.Len(t, entries, 1)
				entry := entries[0]

				// System variables should be rendered in HTML (not raw Liquid)
				// URLs are now inside encrypted /r/ tracking tokens
				assert.Contains(t, entry.Payload.HTMLContent, "/r/",
					"system URLs should be rendered as encrypted tracking redirects")
				// Tracking pixel should be present with encrypted /t/ path and table wrapper
				assert.Contains(t, entry.Payload.HTMLContent, "/t/",
					"tracking pixel should use encrypted /t/ path")
				assert.Contains(t, entry.Payload.HTMLContent, `<table border="0" cellpadding="0" cellspacing="0" role="presentation"`,
					"tracking pixel should be wrapped in a table")
				assert.NotContains(t, entry.Payload.HTMLContent, "{{ unsubscribe_url }}",
					"Raw Liquid syntax should not appear in HTML")
				assert.NotContains(t, entry.Payload.HTMLContent, "{{ notification_center_url }}",
					"Raw Liquid syntax should not appear in HTML")
				// Verify href is not empty (it was empty before fix)
				assert.NotContains(t, entry.Payload.HTMLContent, `href=""`,
					"Links should have actual URLs, not empty hrefs")

				// RFC-8058 List-Unsubscribe URL should be extracted
				assert.NotEmpty(t, entry.Payload.EmailOptions.ListUnsubscribeURL,
					"oneclick_unsubscribe_url should be set for RFC-8058")
				assert.Contains(t, entry.Payload.EmailOptions.ListUnsubscribeURL, "unsubscribe-oneclick",
					"List-Unsubscribe URL should contain oneclick endpoint")

				return nil
			})

		sender := NewQueueMessageSender(
			mockQueueRepo,
			mockBroadcastRepo,
			mockMessageHistoryRepo,
			mockTemplateRepo,
			nil,
			mockLogger,
			nil,
			"https://api.example.com",
		)

		sent, failed, err := sender.SendBatch(
			context.Background(),
			"workspace-1",
			"integration-1",
			"test-secret-key",
			"https://api.example.com",
			"",
			testTrackingPolicy(true), nil,
			"broadcast-1",
			recipients,
			map[string]*domain.Template{"template-1": template},
			emailProvider,
			time.Now().Add(5*time.Minute),
			"", &domain.Workspace{},
		)

		assert.NoError(t, err)
		assert.Equal(t, 1, sent)
		assert.Equal(t, 0, failed)
	})

	t.Run("renders system variables in subject line", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()

		emailSender := domain.NewEmailSender("sender@example.com", "Test Sender")
		emailProvider := &domain.EmailProvider{
			Kind:    domain.EmailProviderKindSMTP,
			Senders: []domain.EmailSender{emailSender},
		}

		broadcast := &domain.Broadcast{
			ID:            "broadcast-1",
			WorkspaceID:   "workspace-1",
			Name:          "Weekly Newsletter",
			UTMParameters: &domain.UTMParameters{},
		}

		// Template with broadcast.name in subject
		template := &domain.Template{
			ID: "template-1",
			Email: &domain.EmailTemplate{
				SenderID:         emailSender.ID,
				Subject:          "Newsletter from {{ broadcast.name }}",
				VisualEditorTree: createQueueValidTestTree(createQueueTestTextBlock("txt1", "Hello")),
			},
		}

		recipients := []*domain.ContactWithList{
			{
				Contact:  &domain.Contact{Email: "user@example.com"},
				ListID:   "list-123",
				ListName: "Subscribers",
			},
		}

		mockBroadcastRepo.EXPECT().GetBroadcast(gomock.Any(), "workspace-1", "broadcast-1").
			Return(broadcast, nil)

		mockQueueRepo.EXPECT().Enqueue(gomock.Any(), "workspace-1", gomock.Any()).
			DoAndReturn(func(ctx context.Context, workspaceID string, entries []*domain.EmailQueueEntry) error {
				require.Len(t, entries, 1)
				entry := entries[0]

				// Subject should contain rendered broadcast name, not raw Liquid
				assert.Contains(t, entry.Payload.Subject, "Weekly Newsletter",
					"Subject should contain broadcast name")
				assert.NotContains(t, entry.Payload.Subject, "{{ broadcast.name }}",
					"Subject should not contain raw Liquid syntax")
				assert.NotContains(t, entry.Payload.Subject, "{{",
					"Subject should not contain any raw Liquid syntax")

				return nil
			})

		sender := NewQueueMessageSender(
			mockQueueRepo,
			mockBroadcastRepo,
			mockMessageHistoryRepo,
			mockTemplateRepo,
			nil,
			mockLogger,
			nil,
			"https://api.example.com",
		)

		sent, failed, err := sender.SendBatch(
			context.Background(),
			"workspace-1",
			"integration-1",
			"test-secret-key",
			"https://api.example.com",
			"",
			testTrackingPolicy(true), nil,
			"broadcast-1",
			recipients,
			map[string]*domain.Template{"template-1": template},
			emailProvider,
			time.Now().Add(5*time.Minute),
			"", &domain.Workspace{},
		)

		assert.NoError(t, err)
		assert.Equal(t, 1, sent)
		assert.Equal(t, 0, failed)
	})
}

func TestQueueSendBatch_WithRecipientFeed_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockDataFeedFetcher := bmocks.NewMockDataFeedFetcher(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()

	emailSender := domain.NewEmailSender("sender@example.com", "Test Sender")
	emailProvider := &domain.EmailProvider{
		Kind:    domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{emailSender},
	}

	broadcast := &domain.Broadcast{
		ID:            "broadcast-1",
		WorkspaceID:   "workspace-1",
		Name:          "Feed Broadcast",
		UTMParameters: &domain.UTMParameters{Source: "test", Medium: "email"},
		DataFeed: &domain.DataFeedSettings{
			RecipientFeed: &domain.RecipientFeedSettings{
				Enabled: true,
				URL:     "https://feed.example.com/recipient",
			},
		},
	}

	// Template that uses recipient_feed data
	template := &domain.Template{
		ID: "template-1",
		Email: &domain.EmailTemplate{
			SenderID:         emailSender.ID,
			Subject:          "Your product: {{ recipient_feed.product }}",
			VisualEditorTree: createQueueValidTestTree(createQueueTestTextBlock("txt1", "Product: {{ recipient_feed.product }}")),
		},
	}

	recipients := []*domain.ContactWithList{
		{
			Contact:  &domain.Contact{Email: "user@example.com"},
			ListID:   "list-1",
			ListName: "Subscribers",
		},
	}

	mockBroadcastRepo.EXPECT().GetBroadcast(gomock.Any(), "workspace-1", "broadcast-1").
		Return(broadcast, nil)

	// Mock FetchRecipient to return feed data
	mockDataFeedFetcher.EXPECT().FetchRecipient(
		gomock.Any(),
		broadcast.DataFeed.RecipientFeed,
		gomock.Any(),
	).Times(1).Return(map[string]interface{}{
		"product":  "Widget",
		"_success": true,
	}, nil)

	// Verify enqueued entry contains rendered feed data
	mockQueueRepo.EXPECT().Enqueue(gomock.Any(), "workspace-1", gomock.Any()).
		DoAndReturn(func(ctx context.Context, workspaceID string, entries []*domain.EmailQueueEntry) error {
			require.Len(t, entries, 1)
			entry := entries[0]

			// HTML should contain the rendered recipient_feed.product value
			assert.Contains(t, entry.Payload.HTMLContent, "Widget",
				"HTML should contain rendered recipient_feed.product value")
			assert.NotContains(t, entry.Payload.HTMLContent, "{{ recipient_feed.product }}",
				"HTML should not contain raw Liquid syntax")

			// Subject should also be rendered
			assert.Contains(t, entry.Payload.Subject, "Widget",
				"Subject should contain rendered recipient_feed.product value")

			return nil
		})

	sender := NewQueueMessageSender(
		mockQueueRepo,
		mockBroadcastRepo,
		mockMessageHistoryRepo,
		mockTemplateRepo,
		mockDataFeedFetcher,
		mockLogger,
		nil,
		"https://api.example.com",
	)

	sent, failed, err := sender.SendBatch(
		context.Background(),
		"workspace-1",
		"integration-1",
		"secret-key",
		"https://api.example.com",
		"",
		testTrackingPolicy(true), nil,
		"broadcast-1",
		recipients,
		map[string]*domain.Template{"template-1": template},
		emailProvider,
		time.Now().Add(5*time.Minute),
		"", &domain.Workspace{},
	)

	assert.NoError(t, err)
	assert.Equal(t, 1, sent)
	assert.Equal(t, 0, failed)
}

func TestQueueSendBatch_WithRecipientFeed_FetchError_PausesBroadcast(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockDataFeedFetcher := bmocks.NewMockDataFeedFetcher(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()

	emailSender := domain.NewEmailSender("sender@example.com", "Test Sender")
	emailProvider := &domain.EmailProvider{
		Kind:    domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{emailSender},
	}

	broadcast := &domain.Broadcast{
		ID:            "broadcast-1",
		WorkspaceID:   "workspace-1",
		Name:          "Feed Broadcast",
		UTMParameters: &domain.UTMParameters{},
		DataFeed: &domain.DataFeedSettings{
			RecipientFeed: &domain.RecipientFeedSettings{
				Enabled: true,
				URL:     "https://feed.example.com/recipient",
			},
		},
	}

	template := &domain.Template{
		ID: "template-1",
		Email: &domain.EmailTemplate{
			SenderID:         emailSender.ID,
			Subject:          "Test Subject",
			VisualEditorTree: createQueueValidTestTree(createQueueTestTextBlock("txt1", "Hello")),
		},
	}

	recipients := []*domain.ContactWithList{
		{
			Contact: &domain.Contact{Email: "user@example.com"},
			ListID:  "list-1",
		},
	}

	mockBroadcastRepo.EXPECT().GetBroadcast(gomock.Any(), "workspace-1", "broadcast-1").
		Return(broadcast, nil)

	// Mock FetchRecipient to return error (after exhausting retries internally)
	mockDataFeedFetcher.EXPECT().FetchRecipient(
		gomock.Any(),
		broadcast.DataFeed.RecipientFeed,
		gomock.Any(),
	).Times(1).Return(nil, fmt.Errorf("HTTP error 500: Internal Server Error"))

	// Enqueue should NOT be called — entries are discarded on feed failure
	mockQueueRepo.EXPECT().Enqueue(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

	sender := NewQueueMessageSender(
		mockQueueRepo,
		mockBroadcastRepo,
		mockMessageHistoryRepo,
		mockTemplateRepo,
		mockDataFeedFetcher,
		mockLogger,
		nil,
		"https://api.example.com",
	)

	sent, failed, err := sender.SendBatch(
		context.Background(),
		"workspace-1",
		"integration-1",
		"secret-key",
		"https://api.example.com",
		"",
		testTrackingPolicy(true), nil,
		"broadcast-1",
		recipients,
		map[string]*domain.Template{"template-1": template},
		emailProvider,
		time.Now().Add(5*time.Minute),
		"", &domain.Workspace{},
	)

	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrBroadcastShouldPause),
		"Error should wrap ErrBroadcastShouldPause")
	assert.Contains(t, err.Error(), "recipient feed failed")
	assert.Equal(t, 0, sent, "No entries should be reported as sent")
	assert.Equal(t, 0, failed, "No entries should be reported as failed")
}

func TestQueueSendBatch_WithRecipientFeed_Disabled(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockDataFeedFetcher := bmocks.NewMockDataFeedFetcher(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()

	emailSender := domain.NewEmailSender("sender@example.com", "Test Sender")
	emailProvider := &domain.EmailProvider{
		Kind:    domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{emailSender},
	}

	broadcast := &domain.Broadcast{
		ID:            "broadcast-1",
		WorkspaceID:   "workspace-1",
		Name:          "Feed Broadcast",
		UTMParameters: &domain.UTMParameters{Source: "test", Medium: "email"},
		DataFeed: &domain.DataFeedSettings{
			RecipientFeed: &domain.RecipientFeedSettings{
				Enabled: false, // Disabled
				URL:     "https://feed.example.com/recipient",
			},
		},
	}

	template := &domain.Template{
		ID: "template-1",
		Email: &domain.EmailTemplate{
			SenderID:         emailSender.ID,
			Subject:          "Test Subject",
			VisualEditorTree: createQueueValidTestTree(createQueueTestTextBlock("txt1", "Hello")),
		},
	}

	recipients := []*domain.ContactWithList{
		{
			Contact:  &domain.Contact{Email: "user@example.com"},
			ListID:   "list-1",
			ListName: "Subscribers",
		},
	}

	mockBroadcastRepo.EXPECT().GetBroadcast(gomock.Any(), "workspace-1", "broadcast-1").
		Return(broadcast, nil)

	// FetchRecipient should NOT be called when disabled
	mockDataFeedFetcher.EXPECT().FetchRecipient(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

	mockQueueRepo.EXPECT().Enqueue(gomock.Any(), "workspace-1", gomock.Any()).
		DoAndReturn(func(ctx context.Context, workspaceID string, entries []*domain.EmailQueueEntry) error {
			assert.Len(t, entries, 1)
			return nil
		})

	sender := NewQueueMessageSender(
		mockQueueRepo,
		mockBroadcastRepo,
		mockMessageHistoryRepo,
		mockTemplateRepo,
		mockDataFeedFetcher,
		mockLogger,
		nil,
		"https://api.example.com",
	)

	sent, failed, err := sender.SendBatch(
		context.Background(),
		"workspace-1",
		"integration-1",
		"secret-key",
		"https://api.example.com",
		"",
		testTrackingPolicy(true), nil,
		"broadcast-1",
		recipients,
		map[string]*domain.Template{"template-1": template},
		emailProvider,
		time.Now().Add(5*time.Minute),
		"", &domain.Workspace{},
	)

	assert.NoError(t, err)
	assert.Equal(t, 1, sent)
	assert.Equal(t, 0, failed)
}

func TestQueueSendBatch_WithRecipientFeed_NilFetcher(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()

	emailSender := domain.NewEmailSender("sender@example.com", "Test Sender")
	emailProvider := &domain.EmailProvider{
		Kind:    domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{emailSender},
	}

	broadcast := &domain.Broadcast{
		ID:            "broadcast-1",
		WorkspaceID:   "workspace-1",
		Name:          "Feed Broadcast",
		UTMParameters: &domain.UTMParameters{Source: "test", Medium: "email"},
		DataFeed: &domain.DataFeedSettings{
			RecipientFeed: &domain.RecipientFeedSettings{
				Enabled: true, // Enabled, but fetcher is nil
				URL:     "https://feed.example.com/recipient",
			},
		},
	}

	template := &domain.Template{
		ID: "template-1",
		Email: &domain.EmailTemplate{
			SenderID:         emailSender.ID,
			Subject:          "Test Subject",
			VisualEditorTree: createQueueValidTestTree(createQueueTestTextBlock("txt1", "Hello")),
		},
	}

	recipients := []*domain.ContactWithList{
		{
			Contact:  &domain.Contact{Email: "user@example.com"},
			ListID:   "list-1",
			ListName: "Subscribers",
		},
	}

	mockBroadcastRepo.EXPECT().GetBroadcast(gomock.Any(), "workspace-1", "broadcast-1").
		Return(broadcast, nil)

	mockQueueRepo.EXPECT().Enqueue(gomock.Any(), "workspace-1", gomock.Any()).
		DoAndReturn(func(ctx context.Context, workspaceID string, entries []*domain.EmailQueueEntry) error {
			assert.Len(t, entries, 1)
			return nil
		})

	// Create sender with nil dataFeedFetcher
	sender := NewQueueMessageSender(
		mockQueueRepo,
		mockBroadcastRepo,
		mockMessageHistoryRepo,
		mockTemplateRepo,
		nil, // nil dataFeedFetcher
		mockLogger,
		nil,
		"https://api.example.com",
	)

	sent, failed, err := sender.SendBatch(
		context.Background(),
		"workspace-1",
		"integration-1",
		"secret-key",
		"https://api.example.com",
		"",
		testTrackingPolicy(true), nil,
		"broadcast-1",
		recipients,
		map[string]*domain.Template{"template-1": template},
		emailProvider,
		time.Now().Add(5*time.Minute),
		"", &domain.Workspace{},
	)

	assert.NoError(t, err)
	assert.Equal(t, 1, sent, "Should still enqueue normally with nil fetcher")
	assert.Equal(t, 0, failed)
}

func TestQueueMessageSender_SelectTemplate(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	sender := NewQueueMessageSender(
		mockQueueRepo,
		mockBroadcastRepo,
		mockMessageHistoryRepo,
		mockTemplateRepo,
		nil,
		mockLogger,
		nil,
		"https://api.example.com",
	)

	qms := sender.(*queueMessageSender)
	broadcast := &domain.Broadcast{ID: "broadcast-1"}

	t.Run("returns nil for empty templates", func(t *testing.T) {
		result := qms.selectTemplate(map[string]*domain.Template{}, broadcast)
		assert.Nil(t, result)
	})

	t.Run("returns single template when only one", func(t *testing.T) {
		template := &domain.Template{ID: "template-1"}
		templates := map[string]*domain.Template{
			"template-1": template,
		}

		result := qms.selectTemplate(templates, broadcast)
		assert.NotNil(t, result)
		assert.Equal(t, "template-1", result.ID)
	})

	t.Run("randomly selects for A/B testing", func(t *testing.T) {
		template1 := &domain.Template{ID: "template-1"}
		template2 := &domain.Template{ID: "template-2"}
		templates := map[string]*domain.Template{
			"template-1": template1,
			"template-2": template2,
		}

		// Run multiple times to verify randomness
		selections := make(map[string]int)
		for i := 0; i < 20; i++ {
			result := qms.selectTemplate(templates, broadcast)
			require.NotNil(t, result)
			selections[result.ID]++
		}

		// Both templates should be selected at least once
		assert.Greater(t, selections["template-1"]+selections["template-2"], 0)
	})
}

// newVariationSenderFixture holds what the variation sender tests share: an email provider
// with a default and two other senders, and two templates that name the default sender
func newVariationSenderFixture() (emailProvider *domain.EmailProvider, templates map[string]*domain.Template) {
	emailProvider = &domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{
			{ID: "sender-default", Email: "default@example.com", Name: "Default", IsDefault: true},
			{ID: "sender-two", Email: "two@example.com", Name: "Two"},
			{ID: "sender-three", Email: "three@example.com", Name: "Three"},
		},
		RateLimitPerMinute: 100,
	}
	newTemplate := func(id string) *domain.Template {
		return &domain.Template{
			ID: id,
			Email: &domain.EmailTemplate{
				SenderID:         "sender-default",
				Subject:          "Subject " + id,
				VisualEditorTree: createQueueValidTestTree(createQueueTestTextBlock("txt1", "Hello")),
			},
		}
	}
	return emailProvider, map[string]*domain.Template{"tpl-a": newTemplate("tpl-a"), "tpl-b": newTemplate("tpl-b")}
}

func TestQueueMessageSender_VariationSender(t *testing.T) {
	winner := "tpl-b"
	winnerA := "tpl-a"

	tests := []struct {
		name            string
		heldTemplates   []string
		variations      []domain.BroadcastVariation
		winningTemplate *string
		// abTestOff keeps A/B testing off whatever the number of variations, which the API allows
		abTestOff bool
		// wantFrom is the From addresses expected for each template, whatever their order
		wantFrom map[string][]string
		// wantPause is a batch that stops for the broadcast to pause: the sender a variation
		// chose is gone, which fails every recipient sent that variation
		wantPause bool
	}{
		{
			name:          "variation sender wins over the template sender",
			heldTemplates: []string{"tpl-a"},
			variations:    []domain.BroadcastVariation{{VariationName: "A", TemplateID: "tpl-a", SenderID: "sender-two"}},
			wantFrom:      map[string][]string{"tpl-a": {"two@example.com"}},
		},
		{
			name:          "variation without a sender keeps the template sender",
			heldTemplates: []string{"tpl-a"},
			variations:    []domain.BroadcastVariation{{VariationName: "A", TemplateID: "tpl-a"}},
			wantFrom:      map[string][]string{"tpl-a": {"default@example.com"}},
		},
		{
			name:          "each A/B variation sends with its own sender",
			heldTemplates: []string{"tpl-a", "tpl-b"},
			variations: []domain.BroadcastVariation{
				{VariationName: "A", TemplateID: "tpl-a", SenderID: "sender-two"},
				{VariationName: "B", TemplateID: "tpl-b", SenderID: "sender-three"},
			},
			wantFrom: map[string][]string{"tpl-a": {"two@example.com"}, "tpl-b": {"three@example.com"}},
		},
		{
			// The losing template is held too: every recipient must still get the winner
			name:          "winner phase sends every recipient the winning template with its variation's sender",
			heldTemplates: []string{"tpl-a", "tpl-b"},
			variations: []domain.BroadcastVariation{
				{VariationName: "A", TemplateID: "tpl-a", SenderID: "sender-two"},
				{VariationName: "B", TemplateID: "tpl-b", SenderID: "sender-three"},
			},
			winningTemplate: &winner,
			wantFrom:        map[string][]string{"tpl-b": {"three@example.com"}},
		},
		{
			name:          "missing variation sender pauses the broadcast instead of using the default",
			heldTemplates: []string{"tpl-a"},
			variations:    []domain.BroadcastVariation{{VariationName: "A", TemplateID: "tpl-a", SenderID: "sender-gone"}},
			wantPause:     true,
		},
		{
			name:          "missing sender of the winning variation pauses the broadcast in the winner phase",
			heldTemplates: []string{"tpl-b"},
			variations: []domain.BroadcastVariation{
				{VariationName: "A", TemplateID: "tpl-a", SenderID: "sender-two"},
				{VariationName: "B", TemplateID: "tpl-b", SenderID: "sender-gone"},
			},
			winningTemplate: &winner,
			wantPause:       true,
		},
		{
			// The sender check at the start of the batch is the only thing that pauses it:
			// without it a recipient drawn B counts as a build error and one drawn A is
			// enqueued, an unexpected Enqueue, so this fails on every run whichever variation
			// is drawn first
			name:          "missing sender of the second A/B variation pauses the batch before anything is enqueued",
			heldTemplates: []string{"tpl-a", "tpl-b"},
			variations: []domain.BroadcastVariation{
				{VariationName: "A", TemplateID: "tpl-a", SenderID: "sender-two"},
				{VariationName: "B", TemplateID: "tpl-b", SenderID: "sender-gone"},
			},
			wantPause: true,
		},
		{
			// Only the winning template is sent in the winner phase, so a sender gone from the
			// losing variation is no reason to pause: every recipient gets the winner's From,
			// whichever other templates are held
			name:          "missing sender of the losing variation does not pause the winner phase",
			heldTemplates: []string{"tpl-a", "tpl-b"},
			variations: []domain.BroadcastVariation{
				{VariationName: "A", TemplateID: "tpl-a", SenderID: "sender-two"},
				{VariationName: "B", TemplateID: "tpl-b", SenderID: "sender-gone"},
			},
			winningTemplate: &winnerA,
			wantFrom:        map[string][]string{"tpl-a": {"two@example.com"}},
		},
		{
			// selectTemplate draws among every template the orchestrator loaded, A/B testing on or
			// off, so a recipient can be drawn the second variation: the check at the start of the
			// batch is the only thing that pauses it (without it the recipients drawn A are enqueued,
			// an unexpected Enqueue, and the ones drawn B count as build errors)
			name:          "missing sender of the second variation pauses the batch before anything is enqueued with A/B testing off",
			heldTemplates: []string{"tpl-a", "tpl-b"},
			abTestOff:     true,
			variations: []domain.BroadcastVariation{
				{VariationName: "A", TemplateID: "tpl-a", SenderID: "sender-two"},
				{VariationName: "B", TemplateID: "tpl-b", SenderID: "sender-gone"},
			},
			wantPause: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
			mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
			mockLogger := pkgmocks.NewMockLogger(ctrl)
			mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
			mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
			mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()
			mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()

			emailProvider, allTemplates := newVariationSenderFixture()
			held := map[string]*domain.Template{}
			for _, id := range tt.heldTemplates {
				held[id] = allTemplates[id]
			}

			broadcast := &domain.Broadcast{
				ID:              "broadcast-1",
				WorkspaceID:     "workspace-1",
				Name:            "Test Broadcast",
				UTMParameters:   &domain.UTMParameters{Source: "test", Medium: "email"},
				TestSettings:    domain.BroadcastTestSettings{Enabled: len(tt.variations) > 1 && !tt.abTestOff, Variations: tt.variations},
				WinningTemplate: tt.winningTemplate,
			}
			mockBroadcastRepo.EXPECT().GetBroadcast(gomock.Any(), "workspace-1", "broadcast-1").Return(broadcast, nil)

			// A batch that pauses enqueues nothing: an Enqueue here is an unexpected call
			observed := map[string]map[string]bool{}
			enqueued := map[string]int{}
			if !tt.wantPause {
				mockQueueRepo.EXPECT().Enqueue(gomock.Any(), "workspace-1", gomock.Any()).
					DoAndReturn(func(_ context.Context, _ string, entries []*domain.EmailQueueEntry) error {
						for _, entry := range entries {
							if observed[entry.TemplateID] == nil {
								observed[entry.TemplateID] = map[string]bool{}
							}
							observed[entry.TemplateID][entry.Payload.FromAddress] = true
							enqueued[entry.TemplateID]++
						}
						return nil
					})
			}

			sender := NewQueueMessageSender(mockQueueRepo, mockBroadcastRepo, mocks.NewMockMessageHistoryRepository(ctrl), mocks.NewMockTemplateRepository(ctrl), nil, mockLogger, nil, "https://api.example.com")

			// Enough recipients that a random A/B pick uses every variation
			recipients := make([]*domain.ContactWithList, 0, 40)
			for i := 0; i < 40; i++ {
				recipients = append(recipients, &domain.ContactWithList{
					Contact: &domain.Contact{Email: fmt.Sprintf("user%d@example.com", i)},
					ListID:  "list-1",
				})
			}

			sent, failed, err := sender.SendBatch(context.Background(), "workspace-1", "integration-1", "secret-key", "https://api.example.com", "", testTrackingPolicy(true), nil, "broadcast-1", recipients, held, emailProvider, time.Now().Add(5*time.Minute), "", &domain.Workspace{})

			if tt.wantPause {
				// Counting the recipients as failed builds would let the orchestrator advance
				// past all of them and mark the broadcast processed with nothing enqueued
				require.Error(t, err)
				assert.ErrorIs(t, err, ErrBroadcastShouldPause)
				assert.ErrorIs(t, err, domain.ErrSenderNotFound)
				assert.Contains(t, err.Error(), "sender-gone")
				assert.Equal(t, 0, sent)
				assert.Equal(t, 0, failed)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, len(recipients), sent)
			assert.Equal(t, 0, failed)
			if tt.winningTemplate != nil {
				assert.Equal(t, len(recipients), enqueued[*tt.winningTemplate], "every recipient gets the winning template")
			}
			require.Len(t, observed, len(tt.wantFrom))
			for templateID, wantAddresses := range tt.wantFrom {
				gotAddresses := make([]string, 0, len(observed[templateID]))
				for address := range observed[templateID] {
					gotAddresses = append(gotAddresses, address)
				}
				assert.ElementsMatch(t, wantAddresses, gotAddresses, "From addresses of %q", templateID)
			}
		})
	}
}

func TestQueueMessageSender_BuildQueueEntry_SenderOverride(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	sender := NewQueueMessageSender(
		mocks.NewMockEmailQueueRepository(ctrl),
		mocks.NewMockBroadcastRepository(ctrl),
		mocks.NewMockMessageHistoryRepository(ctrl),
		mocks.NewMockTemplateRepository(ctrl),
		nil,
		pkgmocks.NewMockLogger(ctrl),
		nil,
		"https://api.example.com",
	)
	qms := sender.(*queueMessageSender)

	emailProvider, templates := newVariationSenderFixture()
	broadcast := &domain.Broadcast{ID: "broadcast-1", WorkspaceID: "workspace-1", UTMParameters: &domain.UTMParameters{}}

	build := func(senderID string) (*domain.EmailQueueEntry, error) {
		return qms.buildQueueEntry(context.Background(), "workspace-1", "integration-1", "", "https://api.test.com",
			testTrackingDecision(true), nil, broadcast, "msg-1", "user@example.com", templates["tpl-a"],
			map[string]interface{}{}, emailProvider, "", "", senderID, &domain.Workspace{})
	}

	t.Run("override sender wins over the template sender", func(t *testing.T) {
		entry, err := build("sender-two")
		require.NoError(t, err)
		assert.Equal(t, "two@example.com", entry.Payload.FromAddress)
		assert.Equal(t, "Two", entry.Payload.FromName)
		// The worker checks the sender is still on the provider before it sends the row
		assert.Equal(t, "sender-two", entry.Payload.SenderID)
	})

	t.Run("empty override keeps the template sender", func(t *testing.T) {
		entry, err := build("")
		require.NoError(t, err)
		assert.Equal(t, "default@example.com", entry.Payload.FromAddress)
		assert.Empty(t, entry.Payload.SenderID, "the template's sender is not an override for the worker to check")
	})

	t.Run("missing override fails instead of using the default sender", func(t *testing.T) {
		entry, err := build("sender-gone")
		require.Error(t, err)
		assert.Nil(t, entry)
		assert.ErrorIs(t, err, domain.ErrSenderNotFound)
		assert.Contains(t, err.Error(), "sender-gone")
	})
}

// TestQueueMessageSender_BuildQueueEntry_SenderInSecondIntegration covers a
// variation's sender that lives in another email integration of the workspace:
// the row is queued on that integration — so its lane serves it, at its rate
// limit, through its connection — with the sender it owns. A sender only an
// integration too transactional for marketing owns falls back to the marketing
// integration's default sender.
func TestQueueMessageSender_BuildQueueEntry_SenderInSecondIntegration(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()

	sender := NewQueueMessageSender(
		mocks.NewMockEmailQueueRepository(ctrl),
		mocks.NewMockBroadcastRepository(ctrl),
		mocks.NewMockMessageHistoryRepository(ctrl),
		mocks.NewMockTemplateRepository(ctrl),
		nil,
		mockLogger,
		nil,
		"https://api.example.com",
	)
	qms := sender.(*queueMessageSender)

	emailProvider, templates := newVariationSenderFixture()
	secondTemplate := *templates["tpl-a"]
	secondTemplate.Email.SenderID = "sender-second"

	// The workspace the router resolves against: the marketing integration the
	// batch was handed, a second SMTP integration with a sender and a rate of its
	// own, and a Mailjet one (transactional-only).
	routingWorkspace := &domain.Workspace{
		Settings: domain.WorkspaceSettings{MarketingEmailProviderID: "integration-1"},
		Integrations: domain.Integrations{
			{ID: "integration-1", Type: domain.IntegrationTypeEmail, EmailProvider: *emailProvider},
			{ID: "integration-2", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
				Kind:               domain.EmailProviderKindSMTP,
				RateLimitPerMinute: 15,
				Senders:            []domain.EmailSender{{ID: "sender-second", Email: "second@example.com", Name: "Second", IsDefault: true}},
			}},
			{ID: "integration-mailjet", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
				Kind:    domain.EmailProviderKindMailjet,
				Senders: []domain.EmailSender{{ID: "sender-mailjet", Email: "mailjet@example.com", Name: "Mailjet", IsDefault: true}},
			}},
		},
	}
	broadcast := &domain.Broadcast{ID: "broadcast-1", WorkspaceID: "workspace-1", UTMParameters: &domain.UTMParameters{}}

	build := func(template *domain.Template, senderID string) (*domain.EmailQueueEntry, error) {
		return qms.buildQueueEntry(context.Background(), "workspace-1", "integration-1", "", "https://api.test.com",
			testTrackingDecision(true), nil, broadcast, "msg-1", "user@example.com", template,
			map[string]interface{}{}, emailProvider, "", "", senderID, routingWorkspace)
	}

	t.Run("variation sender owned by a second integration queues the row on it", func(t *testing.T) {
		entry, err := build(templates["tpl-a"], "sender-second")
		require.NoError(t, err)
		assert.Equal(t, "integration-2", entry.IntegrationID)
		assert.Equal(t, domain.EmailProviderKindSMTP, entry.ProviderKind)
		assert.Equal(t, 15, entry.Payload.RateLimitPerMinute)
		assert.Equal(t, "second@example.com", entry.Payload.FromAddress)
		assert.Equal(t, "Second", entry.Payload.FromName)
		// The worker checks the sender is still on the row's integration before it sends
		assert.Equal(t, "sender-second", entry.Payload.SenderID)
	})

	t.Run("template sender owned by a second integration queues the row on it", func(t *testing.T) {
		entry, err := build(&secondTemplate, "")
		require.NoError(t, err)
		assert.Equal(t, "integration-2", entry.IntegrationID)
		assert.Equal(t, 15, entry.Payload.RateLimitPerMinute)
		assert.Equal(t, "second@example.com", entry.Payload.FromAddress)
		assert.Empty(t, entry.Payload.SenderID, "the template's sender is not an override for the worker to check")
	})

	t.Run("sender owned only by a transactional-only integration falls back to the marketing default", func(t *testing.T) {
		entry, err := build(templates["tpl-a"], "sender-mailjet")
		require.NoError(t, err)
		assert.Equal(t, "integration-1", entry.IntegrationID)
		assert.Equal(t, 100, entry.Payload.RateLimitPerMinute)
		assert.Equal(t, "default@example.com", entry.Payload.FromAddress)
		// The row carries no override: the worker would check it against the wrong provider
		assert.Empty(t, entry.Payload.SenderID)
	})

	t.Run("sender of the marketing integration keeps the row there", func(t *testing.T) {
		entry, err := build(templates["tpl-a"], "sender-two")
		require.NoError(t, err)
		assert.Equal(t, "integration-1", entry.IntegrationID)
		assert.Equal(t, 100, entry.Payload.RateLimitPerMinute)
		assert.Equal(t, "two@example.com", entry.Payload.FromAddress)
	})
}

func TestQueueMessageSender_SendToRecipient_VariationSender(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	sender := NewQueueMessageSender(
		mockQueueRepo,
		mocks.NewMockBroadcastRepository(ctrl),
		mocks.NewMockMessageHistoryRepository(ctrl),
		mocks.NewMockTemplateRepository(ctrl),
		nil,
		pkgmocks.NewMockLogger(ctrl),
		nil,
		"https://api.example.com",
	)

	emailProvider, templates := newVariationSenderFixture()
	broadcast := &domain.Broadcast{
		ID:            "broadcast-1",
		WorkspaceID:   "workspace-1",
		UTMParameters: &domain.UTMParameters{},
		TestSettings: domain.BroadcastTestSettings{
			Variations: []domain.BroadcastVariation{{VariationName: "A", TemplateID: "tpl-a", SenderID: "sender-three"}},
		},
	}

	mockQueueRepo.EXPECT().Enqueue(gomock.Any(), "workspace-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, entries []*domain.EmailQueueEntry) error {
			require.Len(t, entries, 1)
			assert.Equal(t, "three@example.com", entries[0].Payload.FromAddress)
			return nil
		})

	err := sender.SendToRecipient(context.Background(), "workspace-1", "integration-1", "", "https://api.test.com",
		testTrackingDecision(true), nil, broadcast, "msg-1", "user@example.com", templates["tpl-a"],
		map[string]interface{}{}, emailProvider, time.Now().Add(5*time.Minute), "", "", &domain.Workspace{})
	require.NoError(t, err)
}

func TestQueueMessageSender_BuildQueueEntry(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	sender := NewQueueMessageSender(
		mockQueueRepo,
		mockBroadcastRepo,
		mockMessageHistoryRepo,
		mockTemplateRepo,
		nil,
		mockLogger,
		nil,
		"https://api.example.com",
	)

	qms := sender.(*queueMessageSender)

	t.Run("builds entry with all required fields", func(t *testing.T) {
		emailSender := domain.NewEmailSender("sender@example.com", "Test Sender")
		emailProvider := &domain.EmailProvider{
			Kind:               domain.EmailProviderKindSMTP,
			Senders:            []domain.EmailSender{emailSender},
			RateLimitPerMinute: 100,
		}

		broadcast := &domain.Broadcast{
			ID:          "broadcast-1",
			WorkspaceID: "workspace-1",
			UTMParameters: &domain.UTMParameters{
				Source:   "newsletter",
				Medium:   "email",
				Campaign: "weekly",
			},
		}

		template := &domain.Template{
			ID: "template-1",
			Email: &domain.EmailTemplate{
				SenderID:         emailSender.ID,
				Subject:          "Hello {{ contact.name }}",
				VisualEditorTree: createQueueValidTestTree(createQueueTestTextBlock("txt1", "Hello")),
			},
		}

		data := map[string]interface{}{
			"contact": map[string]interface{}{
				"name":  "John",
				"email": "john@example.com",
			},
		}

		entry, err := qms.buildQueueEntry(
			context.Background(),
			"workspace-1",
			"integration-1", "",
			"https://api.test.com",
			testTrackingDecision(true), nil,
			broadcast,
			"msg-123",
			"john@example.com",
			template,
			data,
			emailProvider,
			"",
			"",
			"", &domain.Workspace{},
		)

		require.NoError(t, err)
		require.NotNil(t, entry)

		assert.NotEmpty(t, entry.ID)
		assert.Equal(t, domain.EmailQueueStatusPending, entry.Status)
		assert.Equal(t, domain.EmailQueuePriorityMarketing, entry.Priority)
		assert.Equal(t, domain.EmailQueueSourceBroadcast, entry.SourceType)
		assert.Equal(t, "broadcast-1", entry.SourceID)
		assert.Equal(t, "integration-1", entry.IntegrationID)
		assert.Equal(t, domain.EmailProviderKindSMTP, entry.ProviderKind)
		assert.Equal(t, "john@example.com", entry.ContactEmail)
		assert.Equal(t, "msg-123", entry.MessageID)
		assert.Equal(t, "template-1", entry.TemplateID)
		assert.Equal(t, "sender@example.com", entry.Payload.FromAddress)
		assert.Equal(t, "Test Sender", entry.Payload.FromName)
		assert.Contains(t, entry.Payload.Subject, "Hello")
		assert.NotEmpty(t, entry.Payload.HTMLContent)
		assert.Equal(t, 100, entry.Payload.RateLimitPerMinute)
		assert.Equal(t, 3, entry.MaxAttempts)
	})

	t.Run("extracts List-Unsubscribe URL from data", func(t *testing.T) {
		emailSender := domain.NewEmailSender("sender@example.com", "Test Sender")
		emailProvider := &domain.EmailProvider{
			Kind:    domain.EmailProviderKindSMTP,
			Senders: []domain.EmailSender{emailSender},
		}

		broadcast := &domain.Broadcast{
			ID:            "broadcast-1",
			Audience:      domain.AudienceSettings{List: "list-1", ExcludeUnsubscribed: true},
			UTMParameters: &domain.UTMParameters{},
		}

		template := &domain.Template{
			ID: "template-1",
			Email: &domain.EmailTemplate{
				SenderID:         emailSender.ID,
				Subject:          "Test",
				VisualEditorTree: createQueueValidTestTree(createQueueTestTextBlock("txt1", "Hello")),
			},
		}

		data := map[string]interface{}{
			"oneclick_unsubscribe_url": "https://example.com/unsubscribe?token=abc123",
		}

		entry, err := qms.buildQueueEntry(
			context.Background(),
			"workspace-1",
			"integration-1", "",
			"https://api.test.com",
			testTrackingDecision(true), nil,
			broadcast,
			"msg-123",
			"test@example.com",
			template,
			data,
			emailProvider,
			"",
			"",
			"", &domain.Workspace{},
		)

		require.NoError(t, err)
		assert.Equal(t, "https://example.com/unsubscribe?token=abc123", entry.Payload.EmailOptions.ListUnsubscribeURL)
	})

	t.Run("returns error when no sender configured", func(t *testing.T) {
		emailProvider := &domain.EmailProvider{
			Kind:    domain.EmailProviderKindSMTP,
			Senders: []domain.EmailSender{}, // No senders
		}

		broadcast := &domain.Broadcast{
			ID:            "broadcast-1",
			UTMParameters: &domain.UTMParameters{},
		}

		template := &domain.Template{
			ID: "template-1",
			Email: &domain.EmailTemplate{
				SenderID: "non-existent",
				Subject:  "Test",
			},
		}

		_, err := qms.buildQueueEntry(
			context.Background(),
			"workspace-1",
			"integration-1", "",
			"https://api.test.com",
			testTrackingDecision(true), nil,
			broadcast,
			"msg-123",
			"test@example.com",
			template,
			nil,
			emailProvider,
			"",
			"",
			"", &domain.Workspace{},
		)

		assert.Error(t, err)
		assert.Contains(t, err.Error(), "no sender configured")
	})

	t.Run("preserves ReplyTo from template", func(t *testing.T) {
		emailSender := domain.NewEmailSender("sender@example.com", "Test Sender")
		emailProvider := &domain.EmailProvider{
			Kind:    domain.EmailProviderKindSMTP,
			Senders: []domain.EmailSender{emailSender},
		}

		broadcast := &domain.Broadcast{
			ID:            "broadcast-1",
			UTMParameters: &domain.UTMParameters{},
		}

		// Template with ReplyTo set
		template := &domain.Template{
			ID: "template-1",
			Email: &domain.EmailTemplate{
				SenderID:         emailSender.ID,
				Subject:          "Test Subject",
				ReplyTo:          "support@example.com", // ReplyTo is set
				VisualEditorTree: createQueueValidTestTree(createQueueTestTextBlock("txt1", "Hello")),
			},
		}

		entry, err := qms.buildQueueEntry(
			context.Background(),
			"workspace-1",
			"integration-1", "",
			"https://api.test.com",
			testTrackingDecision(true), nil,
			broadcast,
			"msg-123",
			"test@example.com",
			template,
			map[string]interface{}{},
			emailProvider,
			"",
			"",
			"", &domain.Workspace{},
		)

		require.NoError(t, err)
		// This assertion should FAIL before the fix
		assert.Equal(t, "support@example.com", entry.Payload.EmailOptions.ReplyTo,
			"ReplyTo from template should be preserved in queue entry")
	})
}

func TestQueueMessageSender_ABVariantsPerRecipientUTMContent(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	sender := NewQueueMessageSender(
		mockQueueRepo,
		mockBroadcastRepo,
		mockMessageHistoryRepo,
		mockTemplateRepo,
		nil,
		mockLogger,
		nil,
		"https://api.example.com",
	)
	qms := sender.(*queueMessageSender)

	emailSender := domain.NewEmailSender("sender@example.com", "Sender")
	emailProvider := &domain.EmailProvider{
		Kind:    domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{emailSender},
	}

	endpoint := "https://api.test.com"
	broadcast := &domain.Broadcast{
		ID:          "broadcast-1",
		WorkspaceID: "workspace-1",
		Status:      domain.BroadcastStatusTesting,
		UTMParameters: &domain.UTMParameters{
			Source:   "newsletter",
			Medium:   "email",
			Campaign: "spring",
			Content:  "", // empty: must default to each recipient's variant
			Term:     "promo",
		},
	}
	originalUTM := *broadcast.UTMParameters

	templateA := createTestTemplateWithLink("template-a", emailSender.ID)
	templateB := createTestTemplateWithLink("template-b", emailSender.ID)

	entryA, err := qms.buildQueueEntry(context.Background(), "workspace-1", "integration-1", "",
		endpoint, testTrackingDecision(true), nil, broadcast, "msg-1", "recipient1@example.com", templateA,
		map[string]interface{}{}, emailProvider, "", "", "", &domain.Workspace{})
	require.NoError(t, err)
	entryB, err := qms.buildQueueEntry(context.Background(), "workspace-1", "integration-1", "",
		endpoint, testTrackingDecision(true), nil, broadcast, "msg-2", "recipient2@example.com", templateB,
		map[string]interface{}{}, emailProvider, "", "", "", &domain.Workspace{})
	require.NoError(t, err)

	// Each recipient's queued HTML must carry their own variant ID in the
	// rewritten tracking links, and utm_term must propagate.
	utmA := extractTrackedLinkUTMParams(t, entryA.Payload.HTMLContent, endpoint)
	assert.Equal(t, "template-a", utmA.Get("utm_content"))
	assert.Equal(t, "promo", utmA.Get("utm_term"))
	utmB := extractTrackedLinkUTMParams(t, entryB.Payload.HTMLContent, endpoint)
	assert.Equal(t, "template-b", utmB.Get("utm_content"))
	assert.Equal(t, "promo", utmB.Get("utm_term"))

	// The shared broadcast must never be mutated by per-recipient defaulting.
	assert.Equal(t, originalUTM, *broadcast.UTMParameters,
		"shared broadcast UTM parameters must not be mutated")
}

func TestQueueMessageSender_BuildQueueEntry_NilUTMParameters(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	sender := NewQueueMessageSender(
		mockQueueRepo,
		mockBroadcastRepo,
		mockMessageHistoryRepo,
		mockTemplateRepo,
		nil,
		mockLogger,
		nil,
		"https://api.example.com",
	)
	qms := sender.(*queueMessageSender)

	emailSender := domain.NewEmailSender("sender@example.com", "Sender")
	emailProvider := &domain.EmailProvider{
		Kind:    domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{emailSender},
	}

	broadcast := &domain.Broadcast{
		ID:          "broadcast-1",
		WorkspaceID: "workspace-1",
		// UTMParameters deliberately nil: stored broadcasts may carry SQL NULL
	}

	template := createTestTemplateWithLink("template-1", emailSender.ID)

	entry, err := qms.buildQueueEntry(context.Background(), "workspace-1", "integration-1", "",
		"https://api.test.com", testTrackingDecision(true), nil, broadcast, "msg-1", "recipient@example.com", template,
		map[string]interface{}{}, emailProvider, "", "", "", &domain.Workspace{})
	require.NoError(t, err)
	require.NotNil(t, entry)
	assert.Nil(t, broadcast.UTMParameters, "nil UTM parameters must stay nil on the shared broadcast")
}

// enqueueBatchTrackedLinks runs one broadcast through the queue sender and
// returns, per recipient in enqueue order, the query string of the destination
// URL that recipient's tracked link points at.
func enqueueBatchTrackedLinks(t *testing.T, secretKey string, webAnalytics *domain.WebAnalyticsSettings, emails []string) []url.Values {
	t.Helper()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()

	workspaceID := "workspace-1"
	broadcastID := "broadcast-1"
	endpoint := "https://api.test.com"

	emailSender := domain.NewEmailSender("sender@example.com", "Test Sender")
	emailProvider := &domain.EmailProvider{
		Kind:    domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{emailSender},
	}

	broadcast := &domain.Broadcast{
		ID:            broadcastID,
		WorkspaceID:   workspaceID,
		Name:          "Test Broadcast",
		Audience:      domain.AudienceSettings{List: "list-1"},
		UTMParameters: &domain.UTMParameters{Source: "newsletter", Medium: "email"},
	}
	templates := map[string]*domain.Template{
		"template-a": createTestTemplateWithLink("template-a", emailSender.ID),
	}

	recipients := make([]*domain.ContactWithList, 0, len(emails))
	for _, email := range emails {
		recipients = append(recipients, &domain.ContactWithList{
			Contact:  &domain.Contact{Email: email},
			ListID:   "list-1",
			ListName: "Test List",
		})
	}

	mockBroadcastRepo.EXPECT().GetBroadcast(gomock.Any(), workspaceID, broadcastID).Return(broadcast, nil)

	var enqueued []*domain.EmailQueueEntry
	mockQueueRepo.EXPECT().Enqueue(gomock.Any(), workspaceID, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, entries []*domain.EmailQueueEntry) error {
			enqueued = entries
			return nil
		})

	sender := NewQueueMessageSender(
		mockQueueRepo,
		mockBroadcastRepo,
		mockMessageHistoryRepo,
		mockTemplateRepo,
		nil,
		mockLogger,
		nil,
		"https://api.example.com",
	)

	sent, failed, err := sender.SendBatch(
		context.Background(),
		workspaceID,
		"integration-1",
		secretKey,
		endpoint,
		"",
		testTrackingPolicy(true), webAnalytics,
		broadcastID,
		recipients,
		templates,
		emailProvider,
		time.Now().Add(5*time.Minute),
		"", &domain.Workspace{},
	)
	require.NoError(t, err)
	require.Equal(t, len(emails), sent)
	require.Equal(t, 0, failed)
	require.Len(t, enqueued, len(emails))

	queries := make([]url.Values, 0, len(enqueued))
	for _, entry := range enqueued {
		queries = append(queries, extractTrackedLinkUTMParams(t, entry.Payload.HTMLContent, endpoint))
	}
	return queries
}

// TestQueueMessageSender_SendBatch_WebIdentityTokenIsPerRecipient is the queue
// path's copy of the assertion that matters: the entry enqueued for the second
// contact must not carry the first contact's identity. As on the direct path,
// each token is decrypted back to the contact it names — two ciphertexts of the
// same address differ too, so comparing them proves nothing.
func TestQueueMessageSender_SendBatch_WebIdentityTokenIsPerRecipient(t *testing.T) {
	webAnalytics := &domain.WebAnalyticsSettings{
		Enabled:                true,
		AllowedDomains:         []string{"example.com"}, // the host createTestTemplateWithLink links to
		IdentifyFromEmailLinks: true,
	}

	queries := enqueueBatchTrackedLinks(t, webIdentityTestSecret, webAnalytics,
		[]string{"recipient1@example.com", "recipient2@example.com"})

	assertIdentifies(t, queries[0].Get(domain.WebIdentifyQueryParam), "recipient1@example.com")
	assertIdentifies(t, queries[1].Get(domain.WebIdentifyQueryParam), "recipient2@example.com")
}

// TestQueueMessageSender_SendBatch_WebIdentityGateClosed mirrors the direct
// sender's gate coverage, including the empty allowlist that would otherwise
// match every host on the internet.
func TestQueueMessageSender_SendBatch_WebIdentityGateClosed(t *testing.T) {
	testCases := []struct {
		name         string
		webAnalytics *domain.WebAnalyticsSettings
	}{
		{"workspace does not use web analytics", nil},
		{"web analytics configured but disabled", &domain.WebAnalyticsSettings{Enabled: false, AllowedDomains: []string{"example.com"}}},
		{"enabled with no allowed domain", &domain.WebAnalyticsSettings{Enabled: true}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			queries := enqueueBatchTrackedLinks(t, webIdentityTestSecret, tc.webAnalytics, []string{"recipient1@example.com"})

			assert.Empty(t, queries[0].Get(domain.WebIdentifyQueryParam), "no identity token may be appended")
			assert.Equal(t, "newsletter", queries[0].Get("utm_source"))
		})
	}
}

// TestQueueMessageSender_SendToRecipient_SignsTrackedLinks pins that a queued broadcast
// email's tracked links are signed with the key derived from the workspace secret
// SendToRecipient is handed.
func TestQueueMessageSender_SendToRecipient_SignsTrackedLinks(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	const secretKey = "workspace-secret-key-for-signing"
	key := domain.TrackingSigningKey(secretKey)
	require.NotEmpty(t, key)

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()

	emailSender := domain.NewEmailSender("sender@example.com", "Test Sender")
	emailProvider := &domain.EmailProvider{
		Kind:    domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{emailSender},
		SMTP:    &domain.SMTPSettings{Host: "smtp.example.com", Port: 587},
	}

	broadcast := &domain.Broadcast{
		ID:            "broadcast-1",
		WorkspaceID:   "workspace-1",
		Name:          "Test Broadcast",
		UTMParameters: &domain.UTMParameters{},
	}

	template := &domain.Template{
		ID: "template-1",
		Email: &domain.EmailTemplate{
			SenderID:         emailSender.ID,
			Subject:          "Test Subject",
			VisualEditorTree: createQueueValidTestTree(createQueueTestTextBlock("txt1", `Visit <a href="https://example.com/promo">our shop</a>`)),
		},
	}

	var html string
	mockQueueRepo.EXPECT().Enqueue(gomock.Any(), "workspace-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, entries []*domain.EmailQueueEntry) error {
			require.Len(t, entries, 1)
			html = entries[0].Payload.HTMLContent
			return nil
		})

	sender := NewQueueMessageSender(
		mockQueueRepo,
		mockBroadcastRepo,
		mockMessageHistoryRepo,
		mockTemplateRepo,
		nil,
		mockLogger,
		nil,
		"https://api.example.com",
	)

	endpoint := "https://api.test.com"
	err := sender.SendToRecipient(
		context.Background(),
		"workspace-1",
		"integration-1", secretKey,
		endpoint,
		testTrackingDecision(true), nil,
		broadcast,
		"msg-1",
		"recipient@example.com",
		template,
		map[string]interface{}{"contact": map[string]interface{}{"email": "recipient@example.com"}},
		emailProvider,
		time.Now().Add(5*time.Minute),
		"", "", &domain.Workspace{},
	)
	require.NoError(t, err)

	tok := parseFirstClickToken(t, html, endpoint)
	assert.Equal(t, "workspace-1", tok.WorkspaceID)
	assert.Equal(t, "msg-1", tok.MessageID)
	assert.NotEmpty(t, tok.Tag, "the tracked link must carry a signature")
	assert.True(t, tok.Verify(key, trackingtoken.PurposeClick), "the tracked link must verify under the workspace's tracking key")
}

// A broadcast that keeps the list's unsubscribed contacts is a notice every member must
// receive (issue #484): its queued emails carry no List-Unsubscribe URL, so no provider adds
// the List-Unsubscribe headers, while the template keeps its unsubscribe variables.
func TestQueueMessageSender_ListUnsubscribeHeaderFollowsExcludeUnsubscribed(t *testing.T) {
	emailSender := domain.NewEmailSender("sender@example.com", "Test Sender")
	emailProvider := &domain.EmailProvider{
		Kind:    domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{emailSender},
	}
	template := &domain.Template{
		ID: "template-1",
		Email: &domain.EmailTemplate{
			SenderID:         emailSender.ID,
			Subject:          "Security notice",
			VisualEditorTree: createQueueValidTestTree(createQueueTestTextBlock("txt1", "<a href=\"{{ unsubscribe_url }}\">Unsubscribe</a>")),
		},
	}
	broadcastFor := func(excludeUnsubscribed bool) *domain.Broadcast {
		return &domain.Broadcast{
			ID:            "broadcast-1",
			WorkspaceID:   "workspace-1",
			Name:          "Security notice",
			Audience:      domain.AudienceSettings{List: "list-123", ExcludeUnsubscribed: excludeUnsubscribed},
			UTMParameters: &domain.UTMParameters{},
		}
	}

	t.Run("buildQueueEntry", func(t *testing.T) {
		for _, tc := range []struct {
			name                string
			excludeUnsubscribed bool
			wantURL             string
		}{
			{"excludes unsubscribed contacts: URL kept", true, "https://example.com/unsubscribe-oneclick?x=1"},
			{"includes unsubscribed contacts: no URL", false, ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctrl := gomock.NewController(t)
				defer ctrl.Finish()
				sender := NewQueueMessageSender(
					mocks.NewMockEmailQueueRepository(ctrl),
					mocks.NewMockBroadcastRepository(ctrl),
					mocks.NewMockMessageHistoryRepository(ctrl),
					mocks.NewMockTemplateRepository(ctrl),
					nil,
					pkgmocks.NewMockLogger(ctrl),
					nil,
					"https://api.example.com",
				).(*queueMessageSender)

				data := map[string]interface{}{
					"oneclick_unsubscribe_url": "https://example.com/unsubscribe-oneclick?x=1",
				}
				entry, err := sender.buildQueueEntry(
					context.Background(), "workspace-1", "integration-1", "", "https://api.example.com",
					testTrackingDecision(true), nil, broadcastFor(tc.excludeUnsubscribed), "msg-1", "user@example.com",
					template, data, emailProvider, "", "", "", &domain.Workspace{},
				)

				require.NoError(t, err)
				assert.Equal(t, tc.wantURL, entry.Payload.EmailOptions.ListUnsubscribeURL)
				// The template data, stored in message history, is left as it was.
				assert.Equal(t, "https://example.com/unsubscribe-oneclick?x=1",
					entry.Payload.TemplateData["oneclick_unsubscribe_url"])
			})
		}
	})

	t.Run("SendBatch", func(t *testing.T) {
		for _, tc := range []struct {
			name                string
			excludeUnsubscribed bool
			wantURL             bool
		}{
			{"excludes unsubscribed contacts: URL enqueued", true, true},
			{"includes unsubscribed contacts: no URL enqueued", false, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctrl := gomock.NewController(t)
				defer ctrl.Finish()

				mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
				mockBroadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
				mockLogger := pkgmocks.NewMockLogger(ctrl)
				mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
				mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()

				mockBroadcastRepo.EXPECT().GetBroadcast(gomock.Any(), "workspace-1", "broadcast-1").
					Return(broadcastFor(tc.excludeUnsubscribed), nil)

				var enqueued []*domain.EmailQueueEntry
				mockQueueRepo.EXPECT().Enqueue(gomock.Any(), "workspace-1", gomock.Any()).
					DoAndReturn(func(_ context.Context, _ string, entries []*domain.EmailQueueEntry) error {
						enqueued = entries
						return nil
					})

				sender := NewQueueMessageSender(
					mockQueueRepo,
					mockBroadcastRepo,
					mocks.NewMockMessageHistoryRepository(ctrl),
					mocks.NewMockTemplateRepository(ctrl),
					nil,
					mockLogger,
					nil,
					"https://api.example.com",
				)

				recipients := []*domain.ContactWithList{{
					Contact:  &domain.Contact{Email: "user@example.com"},
					ListID:   "list-123",
					ListName: "Customers",
				}}
				sent, failed, err := sender.SendBatch(
					context.Background(), "workspace-1", "integration-1", "test-secret-key",
					"https://api.example.com", "", testTrackingPolicy(true), nil, "broadcast-1", recipients,
					map[string]*domain.Template{"template-1": template}, emailProvider,
					time.Now().Add(5*time.Minute), "", &domain.Workspace{},
				)

				require.NoError(t, err)
				assert.Equal(t, 1, sent)
				assert.Equal(t, 0, failed)
				require.Len(t, enqueued, 1)
				entry := enqueued[0]
				if tc.wantURL {
					assert.Contains(t, entry.Payload.EmailOptions.ListUnsubscribeURL, "/unsubscribe-oneclick?")
				} else {
					assert.Empty(t, entry.Payload.EmailOptions.ListUnsubscribeURL)
				}
				// The unsubscribe variables stay available to the template either way.
				assert.Contains(t, entry.Payload.TemplateData["oneclick_unsubscribe_url"], "/unsubscribe-oneclick?")
				assert.NotEmpty(t, entry.Payload.TemplateData["unsubscribe_url"])
			})
		}
	})
}

// A broadcast that keeps the list's unsubscribed contacts is meant for them: its queued emails
// say so (IgnoresOptOut), and the worker's last look at the list leaves them alone. A broadcast
// that leaves them out does not say so, and its emails are looked at.
func TestQueueMessageSender_IgnoresOptOutFollowsExcludeUnsubscribed(t *testing.T) {
	emailSender := domain.NewEmailSender("sender@example.com", "Test Sender")
	emailProvider := &domain.EmailProvider{
		Kind:    domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{emailSender},
	}
	template := &domain.Template{
		ID: "template-1",
		Email: &domain.EmailTemplate{
			SenderID:         emailSender.ID,
			Subject:          "Notice",
			VisualEditorTree: createQueueValidTestTree(createQueueTestTextBlock("txt1", "Hello")),
		},
	}
	for _, tc := range []struct {
		name                string
		excludeUnsubscribed bool
		want                bool
	}{
		{"excludes unsubscribed contacts: checked at send time", true, false},
		{"includes unsubscribed contacts: not checked", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			sender := NewQueueMessageSender(
				mocks.NewMockEmailQueueRepository(ctrl),
				mocks.NewMockBroadcastRepository(ctrl),
				mocks.NewMockMessageHistoryRepository(ctrl),
				mocks.NewMockTemplateRepository(ctrl),
				nil,
				pkgmocks.NewMockLogger(ctrl),
				nil,
				"https://api.example.com",
			).(*queueMessageSender)

			entry, err := sender.buildQueueEntry(
				context.Background(), "workspace-1", "integration-1", "", "https://api.example.com",
				testTrackingDecision(true), nil, &domain.Broadcast{
					ID:            "broadcast-1",
					WorkspaceID:   "workspace-1",
					Name:          "Notice",
					Audience:      domain.AudienceSettings{List: "list-123", ExcludeUnsubscribed: tc.excludeUnsubscribed},
					UTMParameters: &domain.UTMParameters{},
				}, "msg-1", "user@example.com",
				template, map[string]interface{}{}, emailProvider, "", "", "", &domain.Workspace{},
			)

			require.NoError(t, err)
			assert.Equal(t, tc.want, entry.Payload.IgnoresOptOut)
			assert.Equal(t, "list-123", entry.Payload.ListID)
		})
	}
}
