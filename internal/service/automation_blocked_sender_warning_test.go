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
		mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), "ws1").Return(workspace, nil).AnyTimes()
		mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
		mockTemplateRepo.EXPECT().GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).Return(template, nil).AnyTimes()
		mockListRepo := mocks.NewMockListRepository(ctrl)
		mockListRepo.EXPECT().GetListByID(gomock.Any(), "ws1", "list1").Return(&domain.List{ID: "list1", Name: "Test List"}, nil).AnyTimes()
		mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockEmailQueueRepo.EXPECT().Enqueue(gomock.Any(), "ws1", gomock.Any()).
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

	execute := func(t *testing.T, executor *EmailNodeExecutor, automationID string, config map[string]interface{}, contactEmail string) {
		t.Helper()
		_, err := executor.Execute(context.Background(), NodeExecutionParams{
			WorkspaceID: "ws1",
			Node:        &domain.AutomationNode{ID: "email_node1", Type: domain.NodeTypeEmail, NextNodeID: strPtr("next_node"), Config: config},
			Contact:     &domain.ContactAutomation{ID: "ca-" + contactEmail, ContactEmail: contactEmail},
			ContactData: &domain.Contact{Email: contactEmail},
			Automation:  &domain.Automation{ID: automationID, Name: "Test Automation", ListID: "list1"},
		})
		require.NoError(t, err)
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
