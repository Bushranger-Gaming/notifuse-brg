package service

import (
	"context"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

// A sender that only an integration too transactional for marketing owns is replaced by the
// default sender for every contact that reaches the email step, and each contact used to log
// it. The warning is logged once for each automation, template and sender, and names the
// sender it is about, whether the step chose it or the template did.
func TestEmailNodeExecutor_BlockedSenderWarning(t *testing.T) {
	const blockedMessage = "Sender is on an integration that cannot send marketing email, sending with the default sender"

	type warning struct {
		message string
		fields  map[string]interface{}
	}

	setup := func(t *testing.T, template *domain.Template) (*EmailNodeExecutor, *[]warning) {
		t.Helper()
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)

		var lastFields map[string]interface{}
		warnings := &[]warning{}
		mockLogger := pkgmocks.NewMockLogger(ctrl)
		mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().WithFields(gomock.Any()).DoAndReturn(func(fields map[string]interface{}) *pkgmocks.MockLogger {
			lastFields = fields
			return mockLogger
		}).AnyTimes()
		mockLogger.EXPECT().Warn(gomock.Any()).DoAndReturn(func(msg string) {
			*warnings = append(*warnings, warning{message: msg, fields: lastFields})
		}).AnyTimes()
		mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
		mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
		mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()

		workspace := createTestWorkspaceWithEmailProvider()
		workspace.Integrations = append(workspace.Integrations, domain.Integration{
			ID:   "mailjet-integration",
			Name: "Mailjet",
			Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{
				Kind:    domain.EmailProviderKindMailjet,
				Senders: []domain.EmailSender{{ID: "sender-mailjet", Email: "mailjet@example.com", Name: "Mailjet", IsDefault: true}},
			},
		})

		mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
		// The same workspace answers for every id, so a test can run one automation in two workspaces
		mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), gomock.Any()).Return(workspace, nil).AnyTimes()
		mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
		mockTemplateRepo.EXPECT().GetTemplateByID(gomock.Any(), gomock.Any(), "tpl123", int64(0)).Return(template, nil).AnyTimes()
		mockListRepo := mocks.NewMockListRepository(ctrl)
		mockListRepo.EXPECT().GetListByID(gomock.Any(), gomock.Any(), "list1").Return(&domain.List{ID: "list1", Name: "Test List"}, nil).AnyTimes()
		mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockEmailQueueRepo.EXPECT().Enqueue(gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, _ string, entries []*domain.EmailQueueEntry) error {
				require.Len(t, entries, 1)
				// Every contact still gets the default sender, warned about or not
				assert.Equal(t, "sender@example.com", entries[0].Payload.FromAddress)
				return nil
			}).AnyTimes()

		executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo,
			mocks.NewMockContactListRepository(ctrl), "https://api.example.com", mockLogger)
		return executor, warnings
	}

	executeIn := func(t *testing.T, executor *EmailNodeExecutor, workspaceID, automationID string, config map[string]interface{}, contactEmail string) {
		t.Helper()
		_, err := executor.Execute(context.Background(), NodeExecutionParams{
			WorkspaceID: workspaceID,
			Node:        &domain.AutomationNode{ID: "email_node1", Type: domain.NodeTypeEmail, NextNodeID: strPtr("next_node"), Config: config},
			Contact:     &domain.ContactAutomation{ID: "ca-" + contactEmail, ContactEmail: contactEmail},
			ContactData: &domain.Contact{Email: contactEmail},
			Automation:  &domain.Automation{ID: automationID, Name: "Test Automation", ListID: "list1"},
		})
		require.NoError(t, err)
	}
	execute := func(t *testing.T, executor *EmailNodeExecutor, automationID string, config map[string]interface{}, contactEmail string) {
		t.Helper()
		executeIn(t, executor, "ws1", automationID, config, contactEmail)
	}

	t.Run("a step sender is warned about once however many contacts reach the step", func(t *testing.T) {
		executor, warnings := setup(t, createTestTemplate())
		config := map[string]interface{}{"template_id": "tpl123", "sender_id": "sender-mailjet"}

		for _, contact := range []string{"one@example.com", "two@example.com", "three@example.com"} {
			execute(t, executor, "auto1", config, contact)
		}

		require.Len(t, *warnings, 1)
		got := (*warnings)[0]
		assert.Equal(t, blockedMessage, got.message)
		assert.Equal(t, "auto1", got.fields["automation_id"])
		assert.Equal(t, "ws1", got.fields["workspace_id"])
		assert.Equal(t, "tpl123", got.fields["template_id"])
		assert.Equal(t, "sender-mailjet", got.fields["sender_id"])
		assert.Equal(t, "node", got.fields["sender_source"])
		for _, value := range got.fields {
			assert.NotContains(t, value, "@example.com", "a contact's address never goes in the warning")
		}
	})

	t.Run("another automation with the same sender is warned about again", func(t *testing.T) {
		executor, warnings := setup(t, createTestTemplate())
		config := map[string]interface{}{"template_id": "tpl123", "sender_id": "sender-mailjet"}

		execute(t, executor, "auto1", config, "one@example.com")
		execute(t, executor, "auto2", config, "one@example.com")
		execute(t, executor, "auto2", config, "two@example.com")

		require.Len(t, *warnings, 2)
		assert.Equal(t, "auto1", (*warnings)[0].fields["automation_id"])
		assert.Equal(t, "auto2", (*warnings)[1].fields["automation_id"])
	})

	t.Run("the same automation id in another workspace is warned about again", func(t *testing.T) {
		executor, warnings := setup(t, createTestTemplate())
		config := map[string]interface{}{"template_id": "tpl123", "sender_id": "sender-mailjet"}

		executeIn(t, executor, "ws1", "auto1", config, "one@example.com")
		executeIn(t, executor, "ws2", "auto1", config, "one@example.com")
		executeIn(t, executor, "ws2", "auto1", config, "two@example.com")

		require.Len(t, *warnings, 2)
		assert.Equal(t, "ws1", (*warnings)[0].fields["workspace_id"])
		assert.Equal(t, "ws2", (*warnings)[1].fields["workspace_id"])
	})

	t.Run("a template sender that is the blocked one is named, once", func(t *testing.T) {
		template := createTestTemplate()
		template.Email.SenderID = "sender-mailjet"
		executor, warnings := setup(t, template)
		config := map[string]interface{}{"template_id": "tpl123"}

		execute(t, executor, "auto1", config, "one@example.com")
		execute(t, executor, "auto1", config, "two@example.com")

		require.Len(t, *warnings, 1)
		assert.Equal(t, "sender-mailjet", (*warnings)[0].fields["sender_id"])
		assert.Equal(t, "template", (*warnings)[0].fields["sender_source"])
	})

	t.Run("a sender that is not blocked logs nothing", func(t *testing.T) {
		executor, warnings := setup(t, createTestTemplate())

		execute(t, executor, "auto1", map[string]interface{}{"template_id": "tpl123", "sender_id": "sender1"}, "one@example.com")

		assert.Empty(t, *warnings)
	})
}

// A node that names an integration sends through it. When that integration is of a kind that
// cannot serve marketing sends the node goes out through the workspace's marketing integration
// instead, as a node that names none does, and says so once for each workspace, automation,
// template and integration rather than for every contact.
func TestEmailNodeExecutor_NodeNamesAnIntegrationThatCannotSendMarketing(t *testing.T) {
	const blockedMessage = "Email step names an integration that cannot send marketing email, sending through the marketing integration"

	type warning struct {
		message string
		fields  map[string]interface{}
	}

	type queued struct {
		integrationID string
		from          string
		senderID      string
	}

	setup := func(t *testing.T) (*EmailNodeExecutor, *[]warning, *[]queued) {
		t.Helper()
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)

		var lastFields map[string]interface{}
		warnings := &[]warning{}
		mockLogger := pkgmocks.NewMockLogger(ctrl)
		mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().WithFields(gomock.Any()).DoAndReturn(func(fields map[string]interface{}) *pkgmocks.MockLogger {
			lastFields = fields
			return mockLogger
		}).AnyTimes()
		mockLogger.EXPECT().Warn(gomock.Any()).DoAndReturn(func(msg string) {
			*warnings = append(*warnings, warning{message: msg, fields: lastFields})
		}).AnyTimes()
		mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
		mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
		mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()

		workspace := createTestWorkspaceWithEmailProvider()
		workspace.Integrations = append(workspace.Integrations, domain.Integration{
			ID:   "mailjet-integration",
			Name: "Mailjet",
			Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{
				Kind:               domain.EmailProviderKindMailjet,
				RateLimitPerMinute: 5,
				Senders:            []domain.EmailSender{{ID: "sender-mailjet", Email: "mailjet@example.com", Name: "Mailjet", IsDefault: true}},
			},
		})

		got := &[]queued{}
		mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), gomock.Any()).Return(workspace, nil).AnyTimes()
		mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
		mockTemplateRepo.EXPECT().GetTemplateByID(gomock.Any(), gomock.Any(), "tpl123", int64(0)).Return(createTestTemplate(), nil).AnyTimes()
		mockListRepo := mocks.NewMockListRepository(ctrl)
		mockListRepo.EXPECT().GetListByID(gomock.Any(), gomock.Any(), "list1").Return(&domain.List{ID: "list1", Name: "Test List"}, nil).AnyTimes()
		mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockEmailQueueRepo.EXPECT().Enqueue(gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, _ string, entries []*domain.EmailQueueEntry) error {
				require.Len(t, entries, 1)
				*got = append(*got, queued{integrationID: entries[0].IntegrationID, from: entries[0].Payload.FromAddress, senderID: entries[0].Payload.SenderID})
				return nil
			}).AnyTimes()

		executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo,
			mocks.NewMockContactListRepository(ctrl), "https://api.example.com", mockLogger)
		return executor, warnings, got
	}

	execute := func(t *testing.T, executor *EmailNodeExecutor, workspaceID, automationID string, config map[string]interface{}, contactEmail string) {
		t.Helper()
		_, err := executor.Execute(context.Background(), NodeExecutionParams{
			WorkspaceID: workspaceID,
			Node:        &domain.AutomationNode{ID: "email_node1", Type: domain.NodeTypeEmail, NextNodeID: strPtr("next_node"), Config: config},
			Contact:     &domain.ContactAutomation{ID: "ca-" + contactEmail, ContactEmail: contactEmail},
			ContactData: &domain.Contact{Email: contactEmail},
			Automation:  &domain.Automation{ID: automationID, Name: "Test Automation", ListID: "list1"},
		})
		require.NoError(t, err)
	}

	t.Run("sends through the marketing integration with its default sender, and warns once", func(t *testing.T) {
		executor, warnings, got := setup(t)
		config := map[string]interface{}{"template_id": "tpl123", "integration_id": "mailjet-integration"}

		for _, contact := range []string{"one@example.com", "two@example.com", "three@example.com"} {
			execute(t, executor, "ws1", "auto1", config, contact)
		}

		require.Len(t, *got, 3)
		for _, row := range *got {
			assert.Equal(t, "integration123", row.integrationID, "never through the integration that cannot send marketing email")
			assert.Equal(t, "sender@example.com", row.from)
		}
		require.Len(t, *warnings, 1)
		assert.Equal(t, blockedMessage, (*warnings)[0].message)
		assert.Equal(t, "ws1", (*warnings)[0].fields["workspace_id"])
		assert.Equal(t, "auto1", (*warnings)[0].fields["automation_id"])
		assert.Equal(t, "tpl123", (*warnings)[0].fields["template_id"])
		assert.Equal(t, "mailjet-integration", (*warnings)[0].fields["integration_id"])
		for _, value := range (*warnings)[0].fields {
			assert.NotContains(t, value, "@example.com", "a contact's address never goes in the warning")
		}
	})

	t.Run("a sender chosen from the blocked integration falls back to the marketing default, with the one warning", func(t *testing.T) {
		executor, warnings, got := setup(t)
		config := map[string]interface{}{"template_id": "tpl123", "integration_id": "mailjet-integration", "sender_id": "sender-mailjet"}

		execute(t, executor, "ws1", "auto1", config, "one@example.com")
		execute(t, executor, "ws1", "auto1", config, "two@example.com")

		require.Len(t, *got, 2)
		for _, row := range *got {
			assert.Equal(t, "integration123", row.integrationID)
			assert.Equal(t, "sender@example.com", row.from)
			assert.Empty(t, row.senderID, "the row carries no override the worker would check against the wrong provider")
		}
		require.Len(t, *warnings, 1, "the integration is the cause: the sender is not warned about on top of it")
		assert.Equal(t, blockedMessage, (*warnings)[0].message)
	})

	t.Run("another automation, and another workspace, are warned about again", func(t *testing.T) {
		executor, warnings, _ := setup(t)
		config := map[string]interface{}{"template_id": "tpl123", "integration_id": "mailjet-integration"}

		execute(t, executor, "ws1", "auto1", config, "one@example.com")
		execute(t, executor, "ws1", "auto2", config, "one@example.com")
		execute(t, executor, "ws2", "auto1", config, "one@example.com")
		execute(t, executor, "ws2", "auto1", config, "two@example.com")

		require.Len(t, *warnings, 3)
	})

	t.Run("an integration that can send marketing email is used and logs nothing", func(t *testing.T) {
		executor, warnings, got := setup(t)
		config := map[string]interface{}{"template_id": "tpl123", "integration_id": "integration123"}

		execute(t, executor, "ws1", "auto1", config, "one@example.com")

		require.Len(t, *got, 1)
		assert.Equal(t, "integration123", (*got)[0].integrationID)
		assert.Empty(t, *warnings)
	})
}

// Every queue row records the sender it was queued with, so a retry-style decision knows who owned
// its From even when the step chose no sender and the row carries the template's. SenderID, the
// override the worker holds the row to, is unchanged.
func TestEmailNodeExecutor_RecordsTheSenderTheRowWasQueuedWith(t *testing.T) {
	tests := []struct {
		name         string
		templateSend string
		config       map[string]interface{}
		wantResolved string
		wantOverride string
		wantFrom     string
		wantIntegr   string
	}{
		{"a step's sender", "sender1", map[string]interface{}{"template_id": "tpl123", "sender_id": "sender-second"}, "sender-second", "sender-second", "second@example.com", "second-integration"},
		{"the template's sender, with no override", "sender-second", map[string]interface{}{"template_id": "tpl123"}, "sender-second", "", "second@example.com", "second-integration"},
		{"the template's sender of the marketing integration", "sender1", map[string]interface{}{"template_id": "tpl123"}, "sender1", "", "sender@example.com", "integration123"},
		{"the default sender, when the template names none", "", map[string]interface{}{"template_id": "tpl123"}, "sender1", "", "sender@example.com", "integration123"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			workspace := createTestWorkspaceWithEmailProvider()
			workspace.Integrations = append(workspace.Integrations, domain.Integration{
				ID: "second-integration", Name: "Second", Type: domain.IntegrationTypeEmail,
				EmailProvider: domain.EmailProvider{
					Kind:    domain.EmailProviderKindSMTP,
					Senders: []domain.EmailSender{{ID: "sender-second", Email: "second@example.com", Name: "Second", IsDefault: true}},
				},
			})
			template := createTestTemplate()
			template.Email.SenderID = tt.templateSend

			mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
			mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), "ws1").Return(workspace, nil)
			mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
			mockTemplateRepo.EXPECT().GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).Return(template, nil)
			mockListRepo := mocks.NewMockListRepository(ctrl)
			mockListRepo.EXPECT().GetListByID(gomock.Any(), "ws1", "list1").Return(&domain.List{ID: "list1", Name: "Test List"}, nil)
			mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
			mockEmailQueueRepo.EXPECT().Enqueue(gomock.Any(), "ws1", gomock.Any()).
				DoAndReturn(func(_ context.Context, _ string, entries []*domain.EmailQueueEntry) error {
					require.Len(t, entries, 1)
					assert.Equal(t, tt.wantResolved, entries[0].Payload.ResolvedSenderID)
					assert.Equal(t, tt.wantOverride, entries[0].Payload.SenderID)
					assert.Equal(t, tt.wantFrom, entries[0].Payload.FromAddress)
					assert.Equal(t, tt.wantIntegr, entries[0].IntegrationID)
					return nil
				})

			executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo,
				mocks.NewMockContactListRepository(ctrl), "https://api.example.com", setupMockLoggerForNodeExecutor(ctrl))

			_, err := executor.Execute(context.Background(), NodeExecutionParams{
				WorkspaceID: "ws1",
				Node:        &domain.AutomationNode{ID: "email_node1", Type: domain.NodeTypeEmail, NextNodeID: strPtr("next_node"), Config: tt.config},
				Contact:     &domain.ContactAutomation{ID: "ca1", ContactEmail: "recipient@example.com"},
				ContactData: &domain.Contact{Email: "recipient@example.com"},
				Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
			})
			require.NoError(t, err)
		})
	}
}
