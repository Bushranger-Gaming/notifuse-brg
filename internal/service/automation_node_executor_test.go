package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkglogger "github.com/Notifuse/notifuse/pkg/logger"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/Notifuse/notifuse/pkg/notifuse_mjml"
	"github.com/Notifuse/notifuse/pkg/safehttpclient"
	"github.com/Notifuse/notifuse/pkg/trackingtoken"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupMockLoggerForNodeExecutor sets up a mock logger for tests
func setupMockLoggerForNodeExecutor(ctrl *gomock.Controller) *pkgmocks.MockLogger {
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	return mockLogger
}

// createTestWorkspaceWithEmailProvider creates a test workspace with email provider configured
func createTestWorkspaceWithEmailProvider() *domain.Workspace {
	integrationID := "integration123"
	return &domain.Workspace{
		ID:   "ws1",
		Name: "Test Workspace",
		Settings: domain.WorkspaceSettings{
			EmailTrackingEnabled:     true,
			MarketingEmailProviderID: integrationID,
			SecretKey:                "test-secret-key-for-automation-1234",
		},
		Integrations: []domain.Integration{
			{
				ID:   integrationID,
				Name: "Test Email Provider",
				Type: domain.IntegrationTypeEmail,
				EmailProvider: domain.EmailProvider{
					Kind:               domain.EmailProviderKindSMTP,
					RateLimitPerMinute: 60,
					Senders: []domain.EmailSender{
						{
							ID:        "sender1",
							Email:     "sender@example.com",
							Name:      "Test Sender",
							IsDefault: true,
						},
					},
					SMTP: &domain.SMTPSettings{
						Host:     "smtp.example.com",
						Port:     587,
						Username: "user",
						Password: "pass",
					},
				},
			},
		},
	}
}

// createTestTextBlock creates an mj-text block for testing
func createTestTextBlock(id, content string) notifuse_mjml.EmailBlock {
	textBase := notifuse_mjml.NewBaseBlock(id, notifuse_mjml.MJMLComponentMjText)
	textBase.Content = &content
	return &notifuse_mjml.MJTextBlock{BaseBlock: textBase}
}

// createValidMJMLTree creates a valid MJML tree for testing
func createValidMJMLTree(textBlock notifuse_mjml.EmailBlock) notifuse_mjml.EmailBlock {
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

// createTestTemplate creates a test template for email node tests
func createTestTemplate() *domain.Template {
	return &domain.Template{
		ID:      "tpl123",
		Name:    "Test Template",
		Version: 1,
		Channel: "email",
		Email: &domain.EmailTemplate{
			Subject:          "Test Subject",
			SenderID:         "sender1",
			VisualEditorTree: createValidMJMLTree(createTestTextBlock("txt1", "Test content")),
		},
	}
}

func TestDelayNodeExecutor_Execute(t *testing.T) {
	executor := NewDelayNodeExecutor(nil, nil, nil)

	t.Run("valid delay in minutes", func(t *testing.T) {
		params := NodeExecutionParams{
			WorkspaceID: "ws1",
			Node: &domain.AutomationNode{
				ID:         "node1",
				Type:       domain.NodeTypeDelay,
				NextNodeID: strPtr("node2"),
				Config: map[string]interface{}{
					"duration": 30,
					"unit":     "minutes",
				},
			},
			Contact: &domain.ContactAutomation{
				ID:           "ca1",
				ContactEmail: "test@example.com",
			},
		}

		result, err := executor.Execute(context.Background(), params)
		require.NoError(t, err)
		require.NotNil(t, result)

		assert.NotNil(t, result.NextNodeID)
		assert.Equal(t, "node2", *result.NextNodeID)
		assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
		assert.NotNil(t, result.ScheduledAt)

		// Check scheduled time is approximately 30 minutes from now
		expectedTime := time.Now().UTC().Add(30 * time.Minute)
		assert.WithinDuration(t, expectedTime, *result.ScheduledAt, time.Minute)

		// Verify node_type is included in Output
		assert.Equal(t, "delay", result.Output["node_type"])
		assert.Equal(t, 30, result.Output["delay_duration"])
		assert.Equal(t, "minutes", result.Output["delay_unit"])
	})

	t.Run("valid delay in hours", func(t *testing.T) {
		params := NodeExecutionParams{
			WorkspaceID: "ws1",
			Node: &domain.AutomationNode{
				ID:         "node1",
				Type:       domain.NodeTypeDelay,
				NextNodeID: strPtr("node2"),
				Config: map[string]interface{}{
					"duration": 2,
					"unit":     "hours",
				},
			},
		}

		result, err := executor.Execute(context.Background(), params)
		require.NoError(t, err)
		require.NotNil(t, result)

		expectedTime := time.Now().UTC().Add(2 * time.Hour)
		assert.WithinDuration(t, expectedTime, *result.ScheduledAt, time.Minute)
	})

	t.Run("valid delay in days", func(t *testing.T) {
		params := NodeExecutionParams{
			WorkspaceID: "ws1",
			Node: &domain.AutomationNode{
				ID:         "node1",
				Type:       domain.NodeTypeDelay,
				NextNodeID: strPtr("node2"),
				Config: map[string]interface{}{
					"duration": 1,
					"unit":     "days",
				},
			},
		}

		result, err := executor.Execute(context.Background(), params)
		require.NoError(t, err)
		require.NotNil(t, result)

		expectedTime := time.Now().UTC().Add(24 * time.Hour)
		assert.WithinDuration(t, expectedTime, *result.ScheduledAt, time.Minute)
	})

	t.Run("invalid unit", func(t *testing.T) {
		params := NodeExecutionParams{
			WorkspaceID: "ws1",
			Node: &domain.AutomationNode{
				ID:   "node1",
				Type: domain.NodeTypeDelay,
				Config: map[string]interface{}{
					"duration": 1,
					"unit":     "invalid",
				},
			},
		}

		result, err := executor.Execute(context.Background(), params)
		assert.Error(t, err)
		assert.Nil(t, result)
		assert.Contains(t, err.Error(), "invalid")
	})

	t.Run("invalid duration", func(t *testing.T) {
		params := NodeExecutionParams{
			WorkspaceID: "ws1",
			Node: &domain.AutomationNode{
				ID:   "node1",
				Type: domain.NodeTypeDelay,
				Config: map[string]interface{}{
					"duration": 0,
					"unit":     "minutes",
				},
			},
		}

		result, err := executor.Execute(context.Background(), params)
		assert.Error(t, err)
		assert.Nil(t, result)
	})
}

func TestDelayNodeExecutor_NodeType(t *testing.T) {
	executor := NewDelayNodeExecutor(nil, nil, nil)
	assert.Equal(t, domain.NodeTypeDelay, executor.NodeType())
}

// delayWaitsForSendParams builds the params of a delay node that follows an email
// step whose completed output (carrying the queued email's message id) is in the
// journey's reconstructed context, exactly as the executor rebuilds it.
func delayWaitsForSendParams(messageID string) NodeExecutionParams {
	return NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "delay1",
			Type:       domain.NodeTypeDelay,
			NextNodeID: strPtr("email2"),
			Config: map[string]interface{}{
				"duration": 1,
				"unit":     "days",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
		Automation: &domain.Automation{ID: "auto1"},
		ExecutionContext: map[string]interface{}{
			"email1": map[string]interface{}{
				"node_type":   "email",
				"message_id":  messageID,
				"template_id": "tpl1",
				"queued":      true,
			},
		},
	}
}

func TestDelayNodeExecutor_WaitsForActualSend(t *testing.T) {
	const messageID = "ws1_msg1"

	t.Run("email still queued stays on the node and re-checks", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockHistory := mocks.NewMockMessageHistoryRepository(ctrl)
		mockQueue := mocks.NewMockEmailQueueRepository(ctrl)
		executor := NewDelayNodeExecutor(mockHistory, mockQueue, nil)

		mockHistory.EXPECT().GetSendTimes(gomock.Any(), "ws1", []string{messageID}).
			Return(nil, nil)
		mockQueue.EXPECT().GetBySourceAndContact(gomock.Any(), "ws1",
			domain.EmailQueueSourceAutomation, "auto1", "test@example.com").
			Return([]*domain.EmailQueueEntry{{
				ID:        "q1",
				MessageID: messageID,
				Status:    domain.EmailQueueStatusPending,
				CreatedAt: time.Now().UTC().Add(-time.Minute),
			}}, nil)

		result, err := executor.Execute(context.Background(), delayWaitsForSendParams(messageID))
		require.NoError(t, err)
		require.NotNil(t, result)

		// Stays on this very node, due again shortly, and logs no pass.
		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "delay1", *result.NextNodeID)
		require.NotNil(t, result.ScheduledAt)
		assert.WithinDuration(t, time.Now().UTC().Add(5*time.Minute), *result.ScheduledAt, time.Minute)
		assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
		assert.True(t, result.SuppressLog, "a re-check must not count as a new pass on the node")
		assert.Equal(t, "waiting_for_send", result.Output["delay_from"])
	})

	t.Run("a cancelled email keeps the journey parked, on purpose", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockHistory := mocks.NewMockMessageHistoryRepository(ctrl)
		mockQueue := mocks.NewMockEmailQueueRepository(ctrl)
		executor := NewDelayNodeExecutor(mockHistory, mockQueue, nil)

		// A release cancelled the queued email (a player who self-excluded or was disabled
		// after queueing): the row is terminal, no retry will pick it up, and the delay must
		// keep waiting on it anyway — counting it as not coming would queue the flow's next
		// email for a player who is not to be mailed.
		mockHistory.EXPECT().GetSendTimes(gomock.Any(), "ws1", []string{messageID}).
			Return(nil, nil)
		mockQueue.EXPECT().GetBySourceAndContact(gomock.Any(), "ws1",
			domain.EmailQueueSourceAutomation, "auto1", "test@example.com").
			Return([]*domain.EmailQueueEntry{{
				ID:        "q1",
				MessageID: messageID,
				Status:    domain.EmailQueueStatusCancelled,
				CreatedAt: time.Now().UTC().Add(-time.Hour),
			}}, nil)

		result, err := executor.Execute(context.Background(), delayWaitsForSendParams(messageID))
		require.NoError(t, err)
		require.NotNil(t, result)

		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "delay1", *result.NextNodeID, "the journey stays on the delay node, parked")
		assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
		assert.Equal(t, "waiting_for_send", result.Output["delay_from"])
	})

	t.Run("a delay shorter than the re-check ceiling re-checks when the send could first make it due", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockHistory := mocks.NewMockMessageHistoryRepository(ctrl)
		mockQueue := mocks.NewMockEmailQueueRepository(ctrl)
		executor := NewDelayNodeExecutor(mockHistory, mockQueue, nil)

		// A two-minute delay: while the email is queued it cannot be sent before
		// now, so the delay cannot be due before now + 2 minutes — re-checking in
		// five would fire the day-2 step late for no reason.
		params := delayWaitsForSendParams(messageID)
		params.Node.Config = map[string]interface{}{"duration": 2, "unit": "minutes"}
		mockHistory.EXPECT().GetSendTimes(gomock.Any(), "ws1", []string{messageID}).
			Return(nil, nil)
		mockQueue.EXPECT().GetBySourceAndContact(gomock.Any(), "ws1",
			domain.EmailQueueSourceAutomation, "auto1", "test@example.com").
			Return([]*domain.EmailQueueEntry{{
				ID:        "q1",
				MessageID: messageID,
				Status:    domain.EmailQueueStatusPending,
				CreatedAt: time.Now().UTC().Add(-time.Minute),
			}}, nil)

		result, err := executor.Execute(context.Background(), params)
		require.NoError(t, err)
		require.NotNil(t, result)

		require.NotNil(t, result.ScheduledAt)
		assert.WithinDuration(t, time.Now().UTC().Add(2*time.Minute), *result.ScheduledAt, time.Minute)
		assert.True(t, result.ScheduledAt.Sub(time.Now().UTC()) < 5*time.Minute,
			"a delay shorter than the re-check ceiling must re-check in its own duration, not longer")
		assert.True(t, result.SuppressLog)
		assert.Equal(t, "waiting_for_send", result.Output["delay_from"])
	})

	t.Run("sent email counts the delay from its sent_at", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockHistory := mocks.NewMockMessageHistoryRepository(ctrl)
		mockQueue := mocks.NewMockEmailQueueRepository(ctrl)
		executor := NewDelayNodeExecutor(mockHistory, mockQueue, nil)

		sentAt := time.Now().UTC().Add(-2 * time.Hour)
		mockHistory.EXPECT().GetSendTimes(gomock.Any(), "ws1", []string{messageID}).
			Return([]*domain.MessageHistory{{ID: messageID, SentAt: sentAt}}, nil)
		mockQueue.EXPECT().GetBySourceAndContact(gomock.Any(), "ws1",
			domain.EmailQueueSourceAutomation, "auto1", "test@example.com").
			Return(nil, nil)

		result, err := executor.Execute(context.Background(), delayWaitsForSendParams(messageID))
		require.NoError(t, err)
		require.NotNil(t, result)

		// Not yet due (a day from a send two hours ago): the journey stays on the
		// delay node until sent_at + duration, and the waiting pass logs nothing —
		// the pass that resolves the delay, when it is due, writes the one.
		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "delay1", *result.NextNodeID)
		require.NotNil(t, result.ScheduledAt)
		assert.True(t, sentAt.Add(24*time.Hour).Equal(*result.ScheduledAt),
			"scheduled at sent_at + duration, got %v want %v", *result.ScheduledAt, sentAt.Add(24*time.Hour))
		assert.Equal(t, "waiting_until_due", result.Output["delay_from"])
		assert.True(t, sentAt.Equal(result.Output["sent_at"].(time.Time)))
		assert.True(t, result.SuppressLog)
	})

	t.Run("a delay that is not yet due stays on the node until sent_at + duration", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockHistory := mocks.NewMockMessageHistoryRepository(ctrl)
		mockQueue := mocks.NewMockEmailQueueRepository(ctrl)
		executor := NewDelayNodeExecutor(mockHistory, mockQueue, nil)

		// The normal live case: the email went out ten seconds ago and the delay
		// counts a minute from the send. The pass that resolves this delay must be
		// this node's own — scheduling the advance on the next node hands the
		// journey to it at the due time without this node ever running again, and
		// what became of the email is judged here, when the delay is due.
		params := delayWaitsForSendParams(messageID)
		params.Node.Config = map[string]interface{}{"duration": 1, "unit": "minutes"}
		sentAt := time.Now().UTC().Add(-10 * time.Second)
		mockHistory.EXPECT().GetSendTimes(gomock.Any(), "ws1", []string{messageID}).
			Return([]*domain.MessageHistory{{ID: messageID, SentAt: sentAt}}, nil)
		mockQueue.EXPECT().GetBySourceAndContact(gomock.Any(), "ws1",
			domain.EmailQueueSourceAutomation, "auto1", "test@example.com").
			Return(nil, nil)

		result, err := executor.Execute(context.Background(), params)
		require.NoError(t, err)
		require.NotNil(t, result)

		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "delay1", *result.NextNodeID, "the journey stays on the delay node until the delay is due")
		require.NotNil(t, result.ScheduledAt)
		assert.True(t, sentAt.Add(time.Minute).Equal(*result.ScheduledAt),
			"scheduled at exactly sent_at + duration, got %v want %v", *result.ScheduledAt, sentAt.Add(time.Minute))
		assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
		assert.True(t, result.SuppressLog, "the waiting pass writes no node-execution row")
		assert.Equal(t, "waiting_until_due", result.Output["delay_from"])
		assert.True(t, sentAt.Equal(result.Output["sent_at"].(time.Time)))
		assert.True(t, sentAt.Add(time.Minute).Equal(result.Output["delay_until"].(time.Time)))
		assert.NotContains(t, result.Output, "fallback_reason")
	})

	t.Run("sent_at already past the delay continues now", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockHistory := mocks.NewMockMessageHistoryRepository(ctrl)
		mockQueue := mocks.NewMockEmailQueueRepository(ctrl)
		executor := NewDelayNodeExecutor(mockHistory, mockQueue, nil)

		params := delayWaitsForSendParams(messageID)
		params.Node.Config = map[string]interface{}{"duration": 1, "unit": "hours"}
		sentAt := time.Now().UTC().Add(-2 * time.Hour)
		mockHistory.EXPECT().GetSendTimes(gomock.Any(), "ws1", []string{messageID}).
			Return([]*domain.MessageHistory{{ID: messageID, SentAt: sentAt}}, nil)
		mockQueue.EXPECT().GetBySourceAndContact(gomock.Any(), "ws1",
			domain.EmailQueueSourceAutomation, "auto1", "test@example.com").
			Return(nil, nil)

		result, err := executor.Execute(context.Background(), params)
		require.NoError(t, err)
		require.NotNil(t, result)
		require.NotNil(t, result.ScheduledAt)
		assert.WithinDuration(t, time.Now().UTC(), *result.ScheduledAt, time.Minute)
		assert.Equal(t, "sent_at", result.Output["delay_from"])
	})

	t.Run("permanently failed send progresses from now", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockHistory := mocks.NewMockMessageHistoryRepository(ctrl)
		mockQueue := mocks.NewMockEmailQueueRepository(ctrl)
		executor := NewDelayNodeExecutor(mockHistory, mockQueue, nil)

		failedAt := time.Now().UTC().Add(-time.Hour)
		mockHistory.EXPECT().GetSendTimes(gomock.Any(), "ws1", []string{messageID}).
			Return([]*domain.MessageHistory{{ID: messageID, SentAt: failedAt, FailedAt: &failedAt}}, nil)
		// Given up on: failed with no retry date, the row kept as the record.
		mockQueue.EXPECT().GetBySourceAndContact(gomock.Any(), "ws1",
			domain.EmailQueueSourceAutomation, "auto1", "test@example.com").
			Return([]*domain.EmailQueueEntry{{
				ID:        "q1",
				MessageID: messageID,
				Status:    domain.EmailQueueStatusFailed,
				CreatedAt: time.Now().UTC().Add(-2 * time.Hour),
			}}, nil)

		result, err := executor.Execute(context.Background(), delayWaitsForSendParams(messageID))
		require.NoError(t, err)
		require.NotNil(t, result)

		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "email2", *result.NextNodeID)
		require.NotNil(t, result.ScheduledAt)
		assert.WithinDuration(t, time.Now().UTC().Add(24*time.Hour), *result.ScheduledAt, time.Minute)
		assert.Equal(t, "now", result.Output["delay_from"])
		assert.Equal(t, "send_failed", result.Output["fallback_reason"])
	})

	t.Run("queue row gone with no history progresses from now", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockHistory := mocks.NewMockMessageHistoryRepository(ctrl)
		mockQueue := mocks.NewMockEmailQueueRepository(ctrl)
		executor := NewDelayNodeExecutor(mockHistory, mockQueue, nil)

		mockHistory.EXPECT().GetSendTimes(gomock.Any(), "ws1", []string{messageID}).
			Return(nil, nil)
		mockQueue.EXPECT().GetBySourceAndContact(gomock.Any(), "ws1",
			domain.EmailQueueSourceAutomation, "auto1", "test@example.com").
			Return(nil, nil)

		result, err := executor.Execute(context.Background(), delayWaitsForSendParams(messageID))
		require.NoError(t, err)
		require.NotNil(t, result)

		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "email2", *result.NextNodeID)
		require.NotNil(t, result.ScheduledAt)
		assert.WithinDuration(t, time.Now().UTC().Add(24*time.Hour), *result.ScheduledAt, time.Minute)
		assert.Equal(t, "now", result.Output["delay_from"])
		assert.Equal(t, "no_send_record", result.Output["fallback_reason"])
	})

	t.Run("a day-1 send still pending after five days keeps waiting, with no time cap", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockHistory := mocks.NewMockMessageHistoryRepository(ctrl)
		mockQueue := mocks.NewMockEmailQueueRepository(ctrl)
		executor := NewDelayNodeExecutor(mockHistory, mockQueue, nil)

		// Sending is capped at a few hundred a day per domain with a warm-up, so a
		// 10k enrolment keeps day-1 rows pending for days. The delay must keep
		// waiting as long as the row stays live — a 72 h cap would let day 2 go out
		// while day 1 is still queued, exactly the bug this fixes.
		mockHistory.EXPECT().GetSendTimes(gomock.Any(), "ws1", []string{messageID}).
			Return(nil, nil)
		mockQueue.EXPECT().GetBySourceAndContact(gomock.Any(), "ws1",
			domain.EmailQueueSourceAutomation, "auto1", "test@example.com").
			Return([]*domain.EmailQueueEntry{{
				ID:        "q1",
				MessageID: messageID,
				Status:    domain.EmailQueueStatusPending,
				CreatedAt: time.Now().UTC().Add(-5 * 24 * time.Hour),
				UpdatedAt: time.Now().UTC().Add(-time.Minute),
			}}, nil)

		result, err := executor.Execute(context.Background(), delayWaitsForSendParams(messageID))
		require.NoError(t, err)
		require.NotNil(t, result)

		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "delay1", *result.NextNodeID)
		require.NotNil(t, result.ScheduledAt)
		// Waited five days already: the re-check backs off to its 60-minute cap.
		assert.WithinDuration(t, time.Now().UTC().Add(time.Hour), *result.ScheduledAt, time.Minute)
		assert.True(t, result.SuppressLog)
		assert.Equal(t, "waiting_for_send", result.Output["delay_from"])
		assert.NotContains(t, result.Output, "fallback_reason")
	})

	t.Run("an email stuck in processing for over a day stops waiting with a warning", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockHistory := mocks.NewMockMessageHistoryRepository(ctrl)
		mockQueue := mocks.NewMockEmailQueueRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)
		executor := NewDelayNodeExecutor(mockHistory, mockQueue, mockLogger)

		// A worker that died between claiming the row and finishing it: the row
		// still says processing, but nothing has touched it for 25 hours.
		var loggedFields map[string]interface{}
		mockLogger.EXPECT().WithFields(gomock.Any()).
			DoAndReturn(func(fields map[string]interface{}) pkglogger.Logger {
				loggedFields = fields
				return mockLogger
			})
		mockLogger.EXPECT().Warn(gomock.Any())

		mockHistory.EXPECT().GetSendTimes(gomock.Any(), "ws1", []string{messageID}).
			Return(nil, nil)
		mockQueue.EXPECT().GetBySourceAndContact(gomock.Any(), "ws1",
			domain.EmailQueueSourceAutomation, "auto1", "test@example.com").
			Return([]*domain.EmailQueueEntry{{
				ID:        "q1",
				MessageID: messageID,
				Status:    domain.EmailQueueStatusProcessing,
				CreatedAt: time.Now().UTC().Add(-30 * time.Hour),
				UpdatedAt: time.Now().UTC().Add(-25 * time.Hour),
			}}, nil)

		result, err := executor.Execute(context.Background(), delayWaitsForSendParams(messageID))
		require.NoError(t, err)
		require.NotNil(t, result)

		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "email2", *result.NextNodeID)
		require.NotNil(t, result.ScheduledAt)
		assert.WithinDuration(t, time.Now().UTC().Add(24*time.Hour), *result.ScheduledAt, time.Minute)
		assert.Equal(t, "now", result.Output["delay_from"])
		assert.Equal(t, "stuck_processing", result.Output["fallback_reason"])
		// The warning names the entry and the workspace, never an address.
		require.NotNil(t, loggedFields)
		assert.Equal(t, "ws1", loggedFields["workspace_id"])
		assert.Equal(t, "q1", loggedFields["entry_id"])
		for _, v := range loggedFields {
			str, ok := v.(string)
			assert.False(t, ok && strings.Contains(str, "@"), "no address in the warning: %v", loggedFields)
		}
	})

	t.Run("an email processing normally, touched within the day, keeps waiting", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockHistory := mocks.NewMockMessageHistoryRepository(ctrl)
		mockQueue := mocks.NewMockEmailQueueRepository(ctrl)
		executor := NewDelayNodeExecutor(mockHistory, mockQueue, nil)

		mockHistory.EXPECT().GetSendTimes(gomock.Any(), "ws1", []string{messageID}).
			Return(nil, nil)
		mockQueue.EXPECT().GetBySourceAndContact(gomock.Any(), "ws1",
			domain.EmailQueueSourceAutomation, "auto1", "test@example.com").
			Return([]*domain.EmailQueueEntry{{
				ID:        "q1",
				MessageID: messageID,
				Status:    domain.EmailQueueStatusProcessing,
				CreatedAt: time.Now().UTC().Add(-25 * time.Hour),
				UpdatedAt: time.Now().UTC().Add(-30 * time.Minute),
			}}, nil)

		result, err := executor.Execute(context.Background(), delayWaitsForSendParams(messageID))
		require.NoError(t, err)
		require.NotNil(t, result)
		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "delay1", *result.NextNodeID)
		assert.Equal(t, "waiting_for_send", result.Output["delay_from"])
	})

	t.Run("a failed send still retrying keeps waiting", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockHistory := mocks.NewMockMessageHistoryRepository(ctrl)
		mockQueue := mocks.NewMockEmailQueueRepository(ctrl)
		executor := NewDelayNodeExecutor(mockHistory, mockQueue, nil)

		// First attempt failed (history row with failed_at) and the queue row
		// carries a retry date: the email may still go out.
		attemptAt := time.Now().UTC().Add(-10 * time.Minute)
		retryAt := time.Now().UTC().Add(5 * time.Minute)
		mockHistory.EXPECT().GetSendTimes(gomock.Any(), "ws1", []string{messageID}).
			Return([]*domain.MessageHistory{{ID: messageID, SentAt: attemptAt, FailedAt: &attemptAt}}, nil)
		mockQueue.EXPECT().GetBySourceAndContact(gomock.Any(), "ws1",
			domain.EmailQueueSourceAutomation, "auto1", "test@example.com").
			Return([]*domain.EmailQueueEntry{{
				ID:          "q1",
				MessageID:   messageID,
				Status:      domain.EmailQueueStatusFailed,
				NextRetryAt: &retryAt,
				CreatedAt:   time.Now().UTC().Add(-time.Hour),
			}}, nil)

		result, err := executor.Execute(context.Background(), delayWaitsForSendParams(messageID))
		require.NoError(t, err)
		require.NotNil(t, result)
		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "delay1", *result.NextNodeID)
		assert.Equal(t, "waiting_for_send", result.Output["delay_from"])
	})

	t.Run("a queue row of another journey of the same contact is ignored", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockHistory := mocks.NewMockMessageHistoryRepository(ctrl)
		mockQueue := mocks.NewMockEmailQueueRepository(ctrl)
		executor := NewDelayNodeExecutor(mockHistory, mockQueue, nil)

		// This journey's email went out; the contact's older journey still has a
		// row queued. Only this journey's messages are this delay's business.
		sentAt := time.Now().UTC().Add(-2 * time.Hour)
		mockHistory.EXPECT().GetSendTimes(gomock.Any(), "ws1", []string{messageID}).
			Return([]*domain.MessageHistory{{ID: messageID, SentAt: sentAt}}, nil)
		mockQueue.EXPECT().GetBySourceAndContact(gomock.Any(), "ws1",
			domain.EmailQueueSourceAutomation, "auto1", "test@example.com").
			Return([]*domain.EmailQueueEntry{{
				ID:        "q-old",
				MessageID: "ws1_older_journey_message",
				Status:    domain.EmailQueueStatusPending,
				CreatedAt: time.Now().UTC().Add(-time.Hour),
			}}, nil)

		result, err := executor.Execute(context.Background(), delayWaitsForSendParams(messageID))
		require.NoError(t, err)
		require.NotNil(t, result)
		require.NotNil(t, result.NextNodeID)
		// Not yet due (a day from a send two hours ago): the journey stays on the
		// delay node until it is.
		assert.Equal(t, "delay1", *result.NextNodeID)
		assert.True(t, sentAt.Add(24*time.Hour).Equal(*result.ScheduledAt))
		assert.Equal(t, "waiting_until_due", result.Output["delay_from"])
	})
}

// TestSendRecheckIntervalAfter pins the re-check backoff: fresh waits look often,
// long waits back off to an hourly look, and the delay's own duration always wins
// when it is shorter (a queued email cannot be sent before now, so the delay cannot
// be due before now + duration — answering it later fires the next step late).
func TestSendRecheckIntervalAfter(t *testing.T) {
	tests := []struct {
		name         string
		waited       time.Duration
		delay        time.Duration // the delay node's own duration, always set
		wantInterval time.Duration
		wantAfter    time.Duration // what the delay node actually re-checks after
	}{
		{name: "waited 0 minutes", waited: 0, delay: 24 * time.Hour, wantInterval: 5 * time.Minute, wantAfter: 5 * time.Minute},
		{name: "waited 30 minutes", waited: 30 * time.Minute, delay: 24 * time.Hour, wantInterval: 15 * time.Minute, wantAfter: 15 * time.Minute},
		{name: "waited 3 hours", waited: 3 * time.Hour, delay: 24 * time.Hour, wantInterval: time.Hour, wantAfter: time.Hour},
		{name: "waited 5 days", waited: 5 * 24 * time.Hour, delay: 24 * time.Hour, wantInterval: time.Hour, wantAfter: time.Hour},
		{name: "1-minute delay re-checks in 1 minute however long the wait", waited: 5 * 24 * time.Hour, delay: time.Minute, wantInterval: time.Hour, wantAfter: time.Minute},
		{name: "1-minute delay on a fresh wait", waited: 0, delay: time.Minute, wantInterval: 5 * time.Minute, wantAfter: time.Minute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			interval := sendRecheckIntervalAfter(tt.waited)
			assert.Equal(t, tt.wantInterval, interval, "bare interval for waited=%v", tt.waited)
			assert.Equal(t, tt.wantAfter, min(interval, tt.delay), "interval min'd with the delay's duration")
		})
	}
}

func TestTriggerNodeExecutor_Execute(t *testing.T) {
	executor := NewTriggerNodeExecutor()

	t.Run("passes through to next node", func(t *testing.T) {
		params := NodeExecutionParams{
			WorkspaceID: "ws1",
			Node: &domain.AutomationNode{
				ID:         "trigger_node",
				Type:       domain.NodeTypeTrigger,
				NextNodeID: strPtr("node2"),
				Config:     map[string]interface{}{},
			},
			Contact: &domain.ContactAutomation{
				ID:           "ca1",
				ContactEmail: "test@example.com",
			},
		}

		result, err := executor.Execute(context.Background(), params)
		require.NoError(t, err)
		require.NotNil(t, result)

		assert.NotNil(t, result.NextNodeID)
		assert.Equal(t, "node2", *result.NextNodeID)
		assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
		assert.NotNil(t, result.Output)
		assert.Equal(t, "trigger", result.Output["node_type"])
	})

	t.Run("handles terminal trigger (no next node)", func(t *testing.T) {
		params := NodeExecutionParams{
			WorkspaceID: "ws1",
			Node: &domain.AutomationNode{
				ID:     "trigger_node",
				Type:   domain.NodeTypeTrigger,
				Config: map[string]interface{}{},
				// NextNodeID is nil - terminal trigger
			},
			Contact: &domain.ContactAutomation{
				ID:           "ca1",
				ContactEmail: "test@example.com",
			},
		}

		result, err := executor.Execute(context.Background(), params)
		require.NoError(t, err)
		require.NotNil(t, result)

		assert.Nil(t, result.NextNodeID)
		assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
		// Main executor loop converts Active + nil NextNodeID to Completed
	})
}

func TestTriggerNodeExecutor_NodeType(t *testing.T) {
	executor := NewTriggerNodeExecutor()
	assert.Equal(t, domain.NodeTypeTrigger, executor.NodeType())
}

func TestParseDelayNodeConfig(t *testing.T) {
	t.Run("valid config", func(t *testing.T) {
		config := map[string]interface{}{
			"duration": 30,
			"unit":     "minutes",
		}

		c, err := parseDelayNodeConfig(config)
		require.NoError(t, err)
		assert.Equal(t, 30, c.Duration)
		assert.Equal(t, "minutes", c.Unit)
	})

	t.Run("invalid config - missing duration", func(t *testing.T) {
		config := map[string]interface{}{
			"unit": "minutes",
		}

		_, err := parseDelayNodeConfig(config)
		assert.Error(t, err)
	})

	t.Run("invalid config - invalid unit", func(t *testing.T) {
		config := map[string]interface{}{
			"duration": 30,
			"unit":     "invalid",
		}

		_, err := parseDelayNodeConfig(config)
		assert.Error(t, err)
	})
}

func TestParseEmailNodeConfig(t *testing.T) {
	t.Run("valid config", func(t *testing.T) {
		config := map[string]interface{}{
			"template_id": "tpl123",
		}

		c, err := parseEmailNodeConfig(config)
		require.NoError(t, err)
		assert.Equal(t, "tpl123", c.TemplateID)
	})

	t.Run("invalid config - missing template_id", func(t *testing.T) {
		config := map[string]interface{}{}

		_, err := parseEmailNodeConfig(config)
		assert.Error(t, err)
	})
}

func TestParseBranchNodeConfig(t *testing.T) {
	t.Run("valid config", func(t *testing.T) {
		config := map[string]interface{}{
			"paths": []interface{}{
				map[string]interface{}{
					"id":           "p1",
					"name":         "VIP",
					"next_node_id": "node_vip",
				},
				map[string]interface{}{
					"id":           "p2",
					"name":         "Regular",
					"next_node_id": "node_regular",
				},
			},
			"default_path_id": "p2",
		}

		c, err := parseBranchNodeConfig(config)
		require.NoError(t, err)
		assert.Len(t, c.Paths, 2)
		assert.Equal(t, "p2", c.DefaultPathID)
	})
}

func TestParseFilterNodeConfig(t *testing.T) {
	t.Run("valid config", func(t *testing.T) {
		config := map[string]interface{}{
			"continue_node_id": "node_continue",
			"exit_node_id":     "node_exit",
		}

		c, err := parseFilterNodeConfig(config)
		require.NoError(t, err)
		assert.Equal(t, "node_continue", c.ContinueNodeID)
		assert.Equal(t, "node_exit", c.ExitNodeID)
	})
}

func TestParseAddToListNodeConfig(t *testing.T) {
	t.Run("valid config", func(t *testing.T) {
		config := map[string]interface{}{
			"list_id": "list123",
			"status":  "active",
		}

		c, err := parseAddToListNodeConfig(config)
		require.NoError(t, err)
		assert.Equal(t, "list123", c.ListID)
		assert.Equal(t, "active", c.Status)
	})

	t.Run("invalid config - missing list_id", func(t *testing.T) {
		config := map[string]interface{}{
			"status": "active",
		}

		_, err := parseAddToListNodeConfig(config)
		assert.Error(t, err)
	})

	t.Run("invalid config - invalid status", func(t *testing.T) {
		config := map[string]interface{}{
			"list_id": "list123",
			"status":  "invalid",
		}

		_, err := parseAddToListNodeConfig(config)
		assert.Error(t, err)
	})
}

func TestParseRemoveFromListNodeConfig(t *testing.T) {
	t.Run("valid config", func(t *testing.T) {
		config := map[string]interface{}{
			"list_id": "list123",
		}

		c, err := parseRemoveFromListNodeConfig(config)
		require.NoError(t, err)
		assert.Equal(t, "list123", c.ListID)
	})

	t.Run("invalid config - missing list_id", func(t *testing.T) {
		config := map[string]interface{}{}

		_, err := parseRemoveFromListNodeConfig(config)
		assert.Error(t, err)
	})
}

func TestFindDefaultPath(t *testing.T) {
	paths := []domain.BranchPath{
		{ID: "p1", Name: "Path 1", NextNodeID: "node1"},
		{ID: "p2", Name: "Path 2", NextNodeID: "node2"},
		{ID: "p3", Name: "Path 3", NextNodeID: "node3"},
	}

	t.Run("finds matching path", func(t *testing.T) {
		result := findDefaultPath(paths, "p2")
		require.NotNil(t, result)
		assert.Equal(t, "p2", result.ID)
		assert.Equal(t, "node2", result.NextNodeID)
	})

	t.Run("returns first path if default not found", func(t *testing.T) {
		result := findDefaultPath(paths, "nonexistent")
		require.NotNil(t, result)
		assert.Equal(t, "p1", result.ID)
	})

	t.Run("returns nil for empty paths", func(t *testing.T) {
		result := findDefaultPath([]domain.BranchPath{}, "p1")
		assert.Nil(t, result)
	})
}

func TestEmailNodeExecutor_Execute_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	workspace := createTestWorkspaceWithEmailProvider()
	template := createTestTemplate()

	mockWorkspaceRepo.EXPECT().
		GetByID(gomock.Any(), "ws1").
		Return(workspace, nil)

	mockTemplateRepo.EXPECT().
		GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).
		Return(template, nil)

	mockListRepo.EXPECT().
		GetListByID(gomock.Any(), "ws1", "list1").
		Return(&domain.List{ID: "list1", Name: "Test List"}, nil)

	mockEmailQueueRepo.EXPECT().
		Enqueue(gomock.Any(), "ws1", gomock.Any()).
		Return(nil)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "email_node1",
			Type:       domain.NodeTypeEmail,
			NextNodeID: strPtr("next_node"),
			Config: map[string]interface{}{
				"template_id": "tpl123",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "recipient@example.com",
		},
		ContactData: &domain.Contact{
			Email: "recipient@example.com",
		},
		Automation: &domain.Automation{
			ID:     "auto1",
			Name:   "Test Automation",
			ListID: "list1",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)

	assert.Equal(t, "next_node", *result.NextNodeID)
	assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
	assert.Equal(t, "email", result.Output["node_type"])
	assert.Equal(t, "tpl123", result.Output["template_id"])
	assert.Equal(t, "recipient@example.com", result.Output["to"])
	assert.NotEmpty(t, result.Output["message_id"])
	assert.Equal(t, true, result.Output["queued"])
}

func TestEmailNodeExecutor_Execute_NilContactData(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "email_node1",
			Type: domain.NodeTypeEmail,
			Config: map[string]interface{}{
				"template_id": "tpl123",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "recipient@example.com",
		},
		ContactData: nil, // Missing contact data
		Automation: &domain.Automation{
			ID:   "auto1",
			Name: "Test Automation",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "contact data is required for email node")
}

func TestEmailNodeExecutor_Execute_NilAutomation(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "email_node1",
			Type: domain.NodeTypeEmail,
			Config: map[string]interface{}{
				"template_id": "tpl123",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "recipient@example.com",
		},
		ContactData: &domain.Contact{
			Email: "recipient@example.com",
		},
		Automation: nil, // Missing automation
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "automation is required for email node")
}

func TestEmailNodeExecutor_Execute_InvalidConfig(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:     "email_node1",
			Type:   domain.NodeTypeEmail,
			Config: map[string]interface{}{
				// Missing template_id
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "recipient@example.com",
		},
		ContactData: &domain.Contact{
			Email: "recipient@example.com",
		},
		Automation: &domain.Automation{
			ID:   "auto1",
			Name: "Test Automation",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "invalid email node config")
}

func TestEmailNodeExecutor_Execute_WorkspaceNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	mockWorkspaceRepo.EXPECT().
		GetByID(gomock.Any(), "ws1").
		Return(nil, errors.New("workspace not found"))

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "email_node1",
			Type: domain.NodeTypeEmail,
			Config: map[string]interface{}{
				"template_id": "tpl123",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "recipient@example.com",
		},
		ContactData: &domain.Contact{
			Email: "recipient@example.com",
		},
		Automation: &domain.Automation{
			ID:   "auto1",
			Name: "Test Automation",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "workspace not found")
}

func TestEmailNodeExecutor_Execute_NoEmailProvider(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	// Workspace without email provider
	workspace := &domain.Workspace{
		ID:           "ws1",
		Name:         "Test Workspace",
		Integrations: []domain.Integration{},
	}

	mockWorkspaceRepo.EXPECT().
		GetByID(gomock.Any(), "ws1").
		Return(workspace, nil)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "email_node1",
			Type: domain.NodeTypeEmail,
			Config: map[string]interface{}{
				"template_id": "tpl123",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "recipient@example.com",
		},
		ContactData: &domain.Contact{
			Email: "recipient@example.com",
		},
		Automation: &domain.Automation{
			ID:   "auto1",
			Name: "Test Automation",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "no email provider configured")
}

func TestEmailNodeExecutor_Execute_EnqueueFailed(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	workspace := createTestWorkspaceWithEmailProvider()
	template := createTestTemplate()

	mockWorkspaceRepo.EXPECT().
		GetByID(gomock.Any(), "ws1").
		Return(workspace, nil)

	mockTemplateRepo.EXPECT().
		GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).
		Return(template, nil)

	mockListRepo.EXPECT().
		GetListByID(gomock.Any(), "ws1", "list1").
		Return(&domain.List{ID: "list1", Name: "Test List"}, nil)

	mockEmailQueueRepo.EXPECT().
		Enqueue(gomock.Any(), "ws1", gomock.Any()).
		Return(errors.New("database error"))

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "email_node1",
			Type: domain.NodeTypeEmail,
			Config: map[string]interface{}{
				"template_id": "tpl123",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "recipient@example.com",
		},
		ContactData: &domain.Contact{
			Email: "recipient@example.com",
		},
		Automation: &domain.Automation{
			ID:     "auto1",
			Name:   "Test Automation",
			ListID: "list1",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "failed to enqueue email")
}

func TestEmailNodeExecutor_Execute_WithCustomEndpoint(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	customEndpoint := "https://custom.endpoint.com"
	workspace := createTestWorkspaceWithEmailProvider()
	workspace.Settings.CustomEndpointURL = &customEndpoint
	template := createTestTemplate()

	mockWorkspaceRepo.EXPECT().
		GetByID(gomock.Any(), "ws1").
		Return(workspace, nil)

	mockTemplateRepo.EXPECT().
		GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).
		Return(template, nil)

	mockListRepo.EXPECT().
		GetListByID(gomock.Any(), "ws1", "list1").
		Return(&domain.List{ID: "list1", Name: "Test List"}, nil)

	mockEmailQueueRepo.EXPECT().
		Enqueue(gomock.Any(), "ws1", gomock.Any()).
		Return(nil)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "email_node1",
			Type:       domain.NodeTypeEmail,
			NextNodeID: strPtr("next_node"),
			Config: map[string]interface{}{
				"template_id": "tpl123",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "recipient@example.com",
		},
		ContactData: &domain.Contact{
			Email: "recipient@example.com",
		},
		Automation: &domain.Automation{
			ID:     "auto1",
			Name:   "Test Automation",
			ListID: "list1",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)
}

func TestEmailNodeExecutor_Execute_WithIntegrationOverride(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	overrideIntegrationID := "override_integration456"
	workspace := createTestWorkspaceWithEmailProvider()
	// Add a second email integration for override testing
	workspace.Integrations = append(workspace.Integrations, domain.Integration{
		ID:   overrideIntegrationID,
		Name: "Override Email Provider",
		Type: domain.IntegrationTypeEmail,
		EmailProvider: domain.EmailProvider{
			Kind:               domain.EmailProviderKindSMTP,
			RateLimitPerMinute: 30,
			Senders: []domain.EmailSender{
				{
					ID:        "sender2",
					Email:     "override@example.com",
					Name:      "Override Sender",
					IsDefault: true,
				},
			},
			SMTP: &domain.SMTPSettings{
				Host:     "smtp-override.example.com",
				Port:     587,
				Username: "user2",
				Password: "pass2",
			},
		},
	})

	template := createTestTemplate()

	mockWorkspaceRepo.EXPECT().
		GetByID(gomock.Any(), "ws1").
		Return(workspace, nil)

	mockTemplateRepo.EXPECT().
		GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).
		Return(template, nil)

	mockListRepo.EXPECT().
		GetListByID(gomock.Any(), "ws1", "list1").
		Return(&domain.List{ID: "list1", Name: "Test List"}, nil)

	// Capture the enqueue call to verify the correct integration ID is used
	mockEmailQueueRepo.EXPECT().
		Enqueue(gomock.Any(), "ws1", gomock.Any()).
		DoAndReturn(func(ctx context.Context, workspaceID string, entries []*domain.EmailQueueEntry) error {
			require.Len(t, entries, 1)
			assert.Equal(t, overrideIntegrationID, entries[0].IntegrationID, "should use override integration ID")
			return nil
		})

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "email_node1",
			Type:       domain.NodeTypeEmail,
			NextNodeID: strPtr("next_node"),
			Config: map[string]interface{}{
				"template_id":    "tpl123",
				"integration_id": overrideIntegrationID,
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "recipient@example.com",
		},
		ContactData: &domain.Contact{
			Email: "recipient@example.com",
		},
		Automation: &domain.Automation{
			ID:     "auto1",
			Name:   "Test Automation",
			ListID: "list1",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "next_node", *result.NextNodeID)
	assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
}

func TestEmailNodeExecutor_Execute_IntegrationOverrideNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	workspace := createTestWorkspaceWithEmailProvider()

	mockWorkspaceRepo.EXPECT().
		GetByID(gomock.Any(), "ws1").
		Return(workspace, nil)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "email_node1",
			Type: domain.NodeTypeEmail,
			Config: map[string]interface{}{
				"template_id":    "tpl123",
				"integration_id": "nonexistent_integration",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "recipient@example.com",
		},
		ContactData: &domain.Contact{
			Email: "recipient@example.com",
		},
		Automation: &domain.Automation{
			ID:   "auto1",
			Name: "Test Automation",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "integration nonexistent_integration not found in workspace")
}

func TestEmailNodeExecutor_Execute_IntegrationOverrideNotEmailType(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	workspace := createTestWorkspaceWithEmailProvider()
	// Add a non-email integration (Supabase)
	workspace.Integrations = append(workspace.Integrations, domain.Integration{
		ID:   "supabase_integration",
		Name: "Supabase",
		Type: domain.IntegrationTypeSupabase,
	})

	mockWorkspaceRepo.EXPECT().
		GetByID(gomock.Any(), "ws1").
		Return(workspace, nil)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "email_node1",
			Type: domain.NodeTypeEmail,
			Config: map[string]interface{}{
				"template_id":    "tpl123",
				"integration_id": "supabase_integration",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "recipient@example.com",
		},
		ContactData: &domain.Contact{
			Email: "recipient@example.com",
		},
		Automation: &domain.Automation{
			ID:   "auto1",
			Name: "Test Automation",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "integration supabase_integration is not an email provider")
}

func TestEmailNodeExecutor_Execute_NodeSenderOverride(t *testing.T) {
	overrideIntegrationID := "override_integration456"

	// The workspace marketing provider has the template's default sender1 and a second
	// sender; another integration has a sender of its own.
	newWorkspace := func() *domain.Workspace {
		workspace := createTestWorkspaceWithEmailProvider()
		workspace.Integrations[0].EmailProvider.Senders = append(workspace.Integrations[0].EmailProvider.Senders, domain.EmailSender{
			ID:    "sender-marketing-2",
			Email: "marketing2@example.com",
			Name:  "Marketing Two",
		})
		workspace.Integrations = append(workspace.Integrations, domain.Integration{
			ID:   overrideIntegrationID,
			Name: "Override Email Provider",
			Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{
				Kind:               domain.EmailProviderKindSMTP,
				RateLimitPerMinute: 30,
				Senders: []domain.EmailSender{
					{ID: "sender-override-default", Email: "override-default@example.com", Name: "Override Default", IsDefault: true},
					{ID: "sender-override-2", Email: "override2@example.com", Name: "Override Two"},
				},
				SMTP: &domain.SMTPSettings{Host: "smtp-override.example.com", Port: 587, Username: "user2", Password: "pass2"},
			},
		})
		return workspace
	}

	tests := []struct {
		name          string
		config        map[string]interface{}
		wantFromEmail string
		wantFromName  string
		// wantSenderID is the override the queued row carries for the worker to check
		wantSenderID string
		// wantIntegrationID is the integration the row is queued on: the one that
		// owns the sender the send resolved to
		wantIntegrationID string
		// wantRate is the rate limit of that integration, carried by the row
		wantRate      int
		wantErrNoSend bool
	}{
		{
			name:              "node sender wins over the template sender on the marketing provider",
			config:            map[string]interface{}{"template_id": "tpl123", "sender_id": "sender-marketing-2"},
			wantFromEmail:     "marketing2@example.com",
			wantFromName:      "Marketing Two",
			wantSenderID:      "sender-marketing-2",
			wantIntegrationID: "integration123",
			wantRate:          60,
		},
		{
			name:              "node sender is looked up on the integration the node names",
			config:            map[string]interface{}{"template_id": "tpl123", "integration_id": overrideIntegrationID, "sender_id": "sender-override-2"},
			wantFromEmail:     "override2@example.com",
			wantFromName:      "Override Two",
			wantSenderID:      "sender-override-2",
			wantIntegrationID: overrideIntegrationID,
			wantRate:          30,
		},
		{
			name:          "no node sender keeps the template sender",
			config:        map[string]interface{}{"template_id": "tpl123"},
			wantFromEmail: "sender@example.com",
			wantFromName:  "Test Sender",
		},
		{
			name:          "empty node sender keeps the template sender",
			config:        map[string]interface{}{"template_id": "tpl123", "sender_id": ""},
			wantFromEmail: "sender@example.com",
			wantFromName:  "Test Sender",
		},
		{
			name:          "missing node sender fails the send instead of using the default",
			config:        map[string]interface{}{"template_id": "tpl123", "sender_id": "sender-gone"},
			wantErrNoSend: true,
		},
		{
			// The routing to the integration that owns the sender starts from the
			// marketing integration alone: a node that names an integration keeps
			// resolving on it, and a sender it does not own fails the send.
			name:          "a sender of another provider is not found on the node's integration",
			config:        map[string]interface{}{"template_id": "tpl123", "integration_id": overrideIntegrationID, "sender_id": "sender-marketing-2"},
			wantErrNoSend: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
			mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
			mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
			mockListRepo := mocks.NewMockListRepository(ctrl)
			mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
			mockLogger := setupMockLoggerForNodeExecutor(ctrl)

			executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

			mockWorkspaceRepo.EXPECT().
				GetByID(gomock.Any(), "ws1").
				Return(newWorkspace(), nil)

			mockTemplateRepo.EXPECT().
				GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).
				Return(createTestTemplate(), nil)

			mockListRepo.EXPECT().
				GetListByID(gomock.Any(), "ws1", "list1").
				Return(&domain.List{ID: "list1", Name: "Test List"}, nil)

			// A failed send never reaches the queue: an Enqueue here is an unexpected call
			if !tt.wantErrNoSend {
				mockEmailQueueRepo.EXPECT().
					Enqueue(gomock.Any(), "ws1", gomock.Any()).
					DoAndReturn(func(ctx context.Context, workspaceID string, entries []*domain.EmailQueueEntry) error {
						require.Len(t, entries, 1)
						assert.Equal(t, tt.wantFromEmail, entries[0].Payload.FromAddress)
						assert.Equal(t, tt.wantFromName, entries[0].Payload.FromName)
						assert.Equal(t, tt.wantSenderID, entries[0].Payload.SenderID)
						if tt.wantIntegrationID != "" {
							assert.Equal(t, tt.wantIntegrationID, entries[0].IntegrationID)
							assert.Equal(t, tt.wantRate, entries[0].Payload.RateLimitPerMinute)
						}
						return nil
					})
			}

			result, err := executor.Execute(context.Background(), NodeExecutionParams{
				WorkspaceID: "ws1",
				Node: &domain.AutomationNode{
					ID:         "email_node1",
					Type:       domain.NodeTypeEmail,
					NextNodeID: strPtr("next_node"),
					Config:     tt.config,
				},
				Contact:     &domain.ContactAutomation{ID: "ca1", ContactEmail: "recipient@example.com"},
				ContactData: &domain.Contact{Email: "recipient@example.com"},
				Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
			})

			if tt.wantErrNoSend {
				require.Error(t, err)
				assert.Nil(t, result)
				assert.ErrorIs(t, err, domain.ErrSenderNotFound)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, result)
		})
	}
}

// TestEmailNodeExecutor_Execute_SenderInSecondIntegration covers a sender that
// lives in another email integration of the workspace: the send is queued on that
// integration — its connection, its rate limit, its lane — with the sender it
// owns. A sender only an integration too transactional for marketing owns falls
// back to the marketing integration's default sender with a warning.
func TestEmailNodeExecutor_Execute_SenderInSecondIntegration(t *testing.T) {
	secondIntegrationID := "second_integration789"

	newWorkspace := func(secondKind domain.EmailProviderKind) *domain.Workspace {
		workspace := createTestWorkspaceWithEmailProvider()
		workspace.Integrations = append(workspace.Integrations, domain.Integration{
			ID:   secondIntegrationID,
			Name: "Second Email Provider",
			Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{
				Kind:               secondKind,
				RateLimitPerMinute: 15,
				Senders: []domain.EmailSender{
					{ID: "sender-second", Email: "second@example.com", Name: "Second", IsDefault: true},
				},
			},
		})
		return workspace
	}

	tests := []struct {
		name              string
		secondKind        domain.EmailProviderKind
		config            map[string]interface{}
		wantFromEmail     string
		wantIntegrationID string
		wantRate          int
		wantSenderID      string
	}{
		{
			name:              "a node sender owned by a second integration is queued on it",
			secondKind:        domain.EmailProviderKindSMTP,
			config:            map[string]interface{}{"template_id": "tpl123", "sender_id": "sender-second"},
			wantFromEmail:     "second@example.com",
			wantIntegrationID: secondIntegrationID,
			wantRate:          15,
			wantSenderID:      "sender-second",
		},
		{
			name:              "a sender of the marketing integration keeps the send there",
			secondKind:        domain.EmailProviderKindSMTP,
			config:            map[string]interface{}{"template_id": "tpl123", "sender_id": "sender1"},
			wantFromEmail:     "sender@example.com",
			wantIntegrationID: "integration123",
			wantRate:          60,
			wantSenderID:      "sender1",
		},
		{
			name:       "a sender owned only by a transactional-only integration falls back to the marketing default",
			secondKind: domain.EmailProviderKindMailjet,
			config:     map[string]interface{}{"template_id": "tpl123", "sender_id": "sender-second"},
			// The fallback is the marketing integration's default sender, and the row
			// carries no override for the worker to check against the wrong provider
			wantFromEmail:     "sender@example.com",
			wantIntegrationID: "integration123",
			wantRate:          60,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
			mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
			mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
			mockListRepo := mocks.NewMockListRepository(ctrl)
			mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
			mockLogger := setupMockLoggerForNodeExecutor(ctrl)

			executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

			mockWorkspaceRepo.EXPECT().
				GetByID(gomock.Any(), "ws1").
				Return(newWorkspace(tt.secondKind), nil)

			mockTemplateRepo.EXPECT().
				GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).
				Return(createTestTemplate(), nil)

			mockListRepo.EXPECT().
				GetListByID(gomock.Any(), "ws1", "list1").
				Return(&domain.List{ID: "list1", Name: "Test List"}, nil)

			mockEmailQueueRepo.EXPECT().
				Enqueue(gomock.Any(), "ws1", gomock.Any()).
				DoAndReturn(func(ctx context.Context, workspaceID string, entries []*domain.EmailQueueEntry) error {
					require.Len(t, entries, 1)
					assert.Equal(t, tt.wantFromEmail, entries[0].Payload.FromAddress)
					assert.Equal(t, tt.wantIntegrationID, entries[0].IntegrationID)
					assert.Equal(t, tt.wantRate, entries[0].Payload.RateLimitPerMinute)
					assert.Equal(t, tt.wantSenderID, entries[0].Payload.SenderID)
					return nil
				})

			result, err := executor.Execute(context.Background(), NodeExecutionParams{
				WorkspaceID: "ws1",
				Node: &domain.AutomationNode{
					ID:         "email_node1",
					Type:       domain.NodeTypeEmail,
					NextNodeID: strPtr("next_node"),
					Config:     tt.config,
				},
				Contact:     &domain.ContactAutomation{ID: "ca1", ContactEmail: "recipient@example.com"},
				ContactData: &domain.Contact{Email: "recipient@example.com"},
				Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
			})

			require.NoError(t, err)
			require.NotNil(t, result)
		})
	}
}

func TestEmailNodeExecutor_NodeType(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)
	assert.Equal(t, domain.NodeTypeEmail, executor.NodeType())
}

// parseFirstClickToken finds the first /r/{token} link under endpoint in html and parses
// the token the way the click route does.
func parseFirstClickToken(t *testing.T, html, endpoint string) trackingtoken.Token {
	t.Helper()
	m := regexp.MustCompile(regexp.QuoteMeta(endpoint) + `/r/([A-Za-z0-9_-]+)`).FindStringSubmatch(html)
	require.NotNil(t, m, "expected a /r/{token} tracking link, got: %s", html)
	tok, err := trackingtoken.Parse(m[1], trackingtoken.PurposeClick)
	require.NoError(t, err)
	return tok
}

// TestEmailNodeExecutor_Execute_SignsTrackedLinks pins that an automation email's
// tracked links are signed with the workspace's tracking key.
func TestEmailNodeExecutor_Execute_SignsTrackedLinks(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	workspace := createTestWorkspaceWithEmailProvider()
	require.True(t, workspace.Settings.EmailTrackingEnabled)
	key := domain.TrackingSigningKey(workspace.Settings.SecretKey)
	require.NotEmpty(t, key)

	template := createTestTemplate()
	template.Email.VisualEditorTree = createValidMJMLTree(createTestTextBlock("txt1", `Visit <a href="https://example.com/promo">our shop</a>`))

	mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), "ws1").Return(workspace, nil)
	mockTemplateRepo.EXPECT().GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).Return(template, nil)

	var html string
	mockEmailQueueRepo.EXPECT().
		Enqueue(gomock.Any(), "ws1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, entries []*domain.EmailQueueEntry) error {
			require.Len(t, entries, 1)
			html = entries[0].Payload.HTMLContent
			return nil
		})

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "email_node1",
			Type:       domain.NodeTypeEmail,
			NextNodeID: strPtr("next_node"),
			Config:     map[string]interface{}{"template_id": "tpl123"},
		},
		Contact:     &domain.ContactAutomation{ID: "ca1", ContactEmail: "recipient@example.com"},
		ContactData: &domain.Contact{Email: "recipient@example.com"},
		Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation"},
	}

	_, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)

	tok := parseFirstClickToken(t, html, "https://api.example.com")
	assert.Equal(t, "ws1", tok.WorkspaceID)
	assert.NotEmpty(t, tok.Tag, "the tracked link must carry a signature")
	assert.True(t, tok.Verify(key, trackingtoken.PurposeClick), "the tracked link must verify under the workspace's tracking key")
}

func TestEmailNodeExecutor_Execute_PreservesReplyTo(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	workspace := createTestWorkspaceWithEmailProvider()

	// Create template with ReplyTo set
	templateWithReplyTo := &domain.Template{
		ID:      "tpl123",
		Name:    "Test Template",
		Version: 1,
		Channel: "email",
		Email: &domain.EmailTemplate{
			Subject:          "Test Subject",
			SenderID:         "sender1",
			ReplyTo:          "support@example.com", // ReplyTo is set
			VisualEditorTree: createValidMJMLTree(createTestTextBlock("txt1", "Test content")),
		},
	}

	mockWorkspaceRepo.EXPECT().
		GetByID(gomock.Any(), "ws1").
		Return(workspace, nil)

	mockTemplateRepo.EXPECT().
		GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).
		Return(templateWithReplyTo, nil)

	mockListRepo.EXPECT().
		GetListByID(gomock.Any(), "ws1", "list1").
		Return(&domain.List{ID: "list1", Name: "Test List"}, nil)

	// Verify that the enqueued entry has ReplyTo set correctly
	mockEmailQueueRepo.EXPECT().
		Enqueue(gomock.Any(), "ws1", gomock.Any()).
		DoAndReturn(func(ctx context.Context, workspaceID string, entries []*domain.EmailQueueEntry) error {
			require.Len(t, entries, 1)
			entry := entries[0]

			// This assertion should FAIL before the fix
			assert.Equal(t, "support@example.com", entry.Payload.EmailOptions.ReplyTo,
				"ReplyTo from template should be preserved in queue entry")

			return nil
		})

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "email_node1",
			Type:       domain.NodeTypeEmail,
			NextNodeID: strPtr("next_node"),
			Config: map[string]interface{}{
				"template_id": "tpl123",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "recipient@example.com",
		},
		ContactData: &domain.Contact{
			Email: "recipient@example.com",
		},
		Automation: &domain.Automation{
			ID:     "auto1",
			Name:   "Test Automation",
			ListID: "list1",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)
}

func TestEmailNodeExecutor_Execute_GeneratesTemplateURLs(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	workspace := createTestWorkspaceWithEmailProvider()
	template := createTestTemplate()

	mockWorkspaceRepo.EXPECT().
		GetByID(gomock.Any(), "ws1").
		Return(workspace, nil)

	mockTemplateRepo.EXPECT().
		GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).
		Return(template, nil)

	mockListRepo.EXPECT().
		GetListByID(gomock.Any(), "ws1", "list1").
		Return(&domain.List{ID: "list1", Name: "Test List"}, nil)

	// Capture the enqueue call to verify List-Unsubscribe URL is set
	mockEmailQueueRepo.EXPECT().
		Enqueue(gomock.Any(), "ws1", gomock.Any()).
		DoAndReturn(func(ctx context.Context, workspaceID string, entries []*domain.EmailQueueEntry) error {
			require.Len(t, entries, 1)
			entry := entries[0]

			assert.NotEmpty(t, entry.Payload.EmailOptions.ListUnsubscribeURL,
				"ListUnsubscribeURL should be set from oneclick_unsubscribe_url")
			assert.Contains(t, entry.Payload.EmailOptions.ListUnsubscribeURL, "unsubscribe-oneclick",
				"ListUnsubscribeURL should contain unsubscribe-oneclick path")
			assert.Contains(t, entry.Payload.EmailOptions.ListUnsubscribeURL, "lids=list1",
				"ListUnsubscribeURL should contain the list ID")
			// The worker copies Payload.ListID into message_history.list_id, which the
			// complaint/bounce trigger needs to record the status on the list.
			assert.Equal(t, "list1", entry.Payload.ListID,
				"automation entry must carry the automation's list")

			return nil
		})

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "email_node1",
			Type:       domain.NodeTypeEmail,
			NextNodeID: strPtr("next_node"),
			Config: map[string]interface{}{
				"template_id": "tpl123",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "recipient@example.com",
		},
		ContactData: &domain.Contact{
			Email: "recipient@example.com",
		},
		Automation: &domain.Automation{
			ID:     "auto1",
			Name:   "Test Automation",
			ListID: "list1",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)
}

func TestEmailNodeExecutor_Execute_NoListID_StillWorks(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	workspace := createTestWorkspaceWithEmailProvider()
	template := createTestTemplate()

	mockWorkspaceRepo.EXPECT().
		GetByID(gomock.Any(), "ws1").
		Return(workspace, nil)

	mockTemplateRepo.EXPECT().
		GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).
		Return(template, nil)

	// No GetListByID call expected since ListID is empty

	mockEmailQueueRepo.EXPECT().
		Enqueue(gomock.Any(), "ws1", gomock.Any()).
		DoAndReturn(func(ctx context.Context, workspaceID string, entries []*domain.EmailQueueEntry) error {
			require.Len(t, entries, 1)
			assert.Empty(t, entries[0].Payload.ListID, "an automation without a list sends for no list")
			return nil
		})

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "email_node1",
			Type:       domain.NodeTypeEmail,
			NextNodeID: strPtr("next_node"),
			Config: map[string]interface{}{
				"template_id": "tpl123",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "recipient@example.com",
		},
		ContactData: &domain.Contact{
			Email: "recipient@example.com",
		},
		Automation: &domain.Automation{
			ID:     "auto1",
			Name:   "Test Automation",
			ListID: "", // No list ID
		},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "next_node", *result.NextNodeID)
}

func TestEmailNodeExecutor_Execute_ListRepoError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	workspace := createTestWorkspaceWithEmailProvider()
	template := createTestTemplate()

	mockWorkspaceRepo.EXPECT().
		GetByID(gomock.Any(), "ws1").
		Return(workspace, nil)

	mockTemplateRepo.EXPECT().
		GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).
		Return(template, nil)

	mockListRepo.EXPECT().
		GetListByID(gomock.Any(), "ws1", "list1").
		Return(nil, errors.New("list not found"))

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "email_node1",
			Type:       domain.NodeTypeEmail,
			NextNodeID: strPtr("next_node"),
			Config: map[string]interface{}{
				"template_id": "tpl123",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "recipient@example.com",
		},
		ContactData: &domain.Contact{
			Email: "recipient@example.com",
		},
		Automation: &domain.Automation{
			ID:     "auto1",
			Name:   "Test Automation",
			ListID: "list1",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "failed to get list")
}

// createTestTemplateWithCategory creates a test template with a specific category
func createTestTemplateWithCategory(category string) *domain.Template {
	t := createTestTemplate()
	t.Category = category
	return t
}

func TestIsSubscriptionSensitiveCategory(t *testing.T) {
	tests := []struct {
		category string
		expected bool
	}{
		{"marketing", true},
		{"blog", true},
		{"transactional", false},
		{"unsubscribe", false},
		{"welcome", false},
		{"opt_in", false},
		{"bounce", false},
		{"blocklist", false},
		{"other", false},
		{"", false},
	}

	for _, tc := range tests {
		t.Run(tc.category, func(t *testing.T) {
			assert.Equal(t, tc.expected, isSubscriptionSensitiveCategory(tc.category))
		})
	}
}

func TestEmailNodeExecutor_Execute_MarketingEmail_UnsubscribedContact(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	workspace := createTestWorkspaceWithEmailProvider()
	template := createTestTemplateWithCategory("marketing")

	mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), "ws1").Return(workspace, nil)
	mockTemplateRepo.EXPECT().GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).Return(template, nil)
	mockContactListRepo.EXPECT().
		GetContactListIncludingRemoved(gomock.Any(), "ws1", "recipient@example.com", "list1").
		Return(&domain.ContactList{
			Email:  "recipient@example.com",
			ListID: "list1",
			Status: domain.ContactListStatusUnsubscribed,
		}, nil)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "email_node1",
			Type:       domain.NodeTypeEmail,
			NextNodeID: strPtr("next_node"),
			Config:     map[string]interface{}{"template_id": "tpl123"},
		},
		Contact:     &domain.ContactAutomation{ID: "ca1", ContactEmail: "recipient@example.com"},
		ContactData: &domain.Contact{Email: "recipient@example.com"},
		Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Nil(t, result.NextNodeID)
	assert.Equal(t, domain.ContactAutomationStatusExited, result.Status)
	require.NotNil(t, result.ExitReason)
	assert.Equal(t, "unsubscribed", *result.ExitReason)
	assert.Equal(t, true, result.Output["skipped"])
	assert.Equal(t, "unsubscribed", result.Output["skip_reason"])
}

func TestEmailNodeExecutor_Execute_MarketingEmail_BouncedContact(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	workspace := createTestWorkspaceWithEmailProvider()
	template := createTestTemplateWithCategory("marketing")

	mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), "ws1").Return(workspace, nil)
	mockTemplateRepo.EXPECT().GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).Return(template, nil)
	mockContactListRepo.EXPECT().
		GetContactListIncludingRemoved(gomock.Any(), "ws1", "recipient@example.com", "list1").
		Return(&domain.ContactList{
			Email:  "recipient@example.com",
			ListID: "list1",
			Status: domain.ContactListStatusBounced,
		}, nil)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "email_node1",
			Type:       domain.NodeTypeEmail,
			NextNodeID: strPtr("next_node"),
			Config:     map[string]interface{}{"template_id": "tpl123"},
		},
		Contact:     &domain.ContactAutomation{ID: "ca1", ContactEmail: "recipient@example.com"},
		ContactData: &domain.Contact{Email: "recipient@example.com"},
		Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, domain.ContactAutomationStatusExited, result.Status)
	require.NotNil(t, result.ExitReason)
	assert.Equal(t, "bounced", *result.ExitReason)
}

func TestEmailNodeExecutor_Execute_MarketingEmail_ComplainedContact(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	workspace := createTestWorkspaceWithEmailProvider()
	template := createTestTemplateWithCategory("marketing")

	mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), "ws1").Return(workspace, nil)
	mockTemplateRepo.EXPECT().GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).Return(template, nil)
	mockContactListRepo.EXPECT().
		GetContactListIncludingRemoved(gomock.Any(), "ws1", "recipient@example.com", "list1").
		Return(&domain.ContactList{
			Email:  "recipient@example.com",
			ListID: "list1",
			Status: domain.ContactListStatusComplained,
		}, nil)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "email_node1",
			Type:       domain.NodeTypeEmail,
			NextNodeID: strPtr("next_node"),
			Config:     map[string]interface{}{"template_id": "tpl123"},
		},
		Contact:     &domain.ContactAutomation{ID: "ca1", ContactEmail: "recipient@example.com"},
		ContactData: &domain.Contact{Email: "recipient@example.com"},
		Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, domain.ContactAutomationStatusExited, result.Status)
	require.NotNil(t, result.ExitReason)
	assert.Equal(t, "complained", *result.ExitReason)
}

func TestEmailNodeExecutor_Execute_MarketingEmail_ActiveContact(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	workspace := createTestWorkspaceWithEmailProvider()
	template := createTestTemplateWithCategory("marketing")

	mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), "ws1").Return(workspace, nil)
	mockTemplateRepo.EXPECT().GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).Return(template, nil)
	mockContactListRepo.EXPECT().
		GetContactListIncludingRemoved(gomock.Any(), "ws1", "recipient@example.com", "list1").
		Return(&domain.ContactList{
			Email:  "recipient@example.com",
			ListID: "list1",
			Status: domain.ContactListStatusActive,
		}, nil)
	mockListRepo.EXPECT().GetListByID(gomock.Any(), "ws1", "list1").
		Return(&domain.List{ID: "list1", Name: "Test List"}, nil)
	mockEmailQueueRepo.EXPECT().Enqueue(gomock.Any(), "ws1", gomock.Any()).Return(nil)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "email_node1",
			Type:       domain.NodeTypeEmail,
			NextNodeID: strPtr("next_node"),
			Config:     map[string]interface{}{"template_id": "tpl123"},
		},
		Contact:     &domain.ContactAutomation{ID: "ca1", ContactEmail: "recipient@example.com"},
		ContactData: &domain.Contact{Email: "recipient@example.com"},
		Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "next_node", *result.NextNodeID)
	assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
	assert.Nil(t, result.ExitReason)
	assert.Equal(t, true, result.Output["queued"])
}

func TestEmailNodeExecutor_Execute_MarketingEmail_ContactNotInList(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	workspace := createTestWorkspaceWithEmailProvider()
	template := createTestTemplateWithCategory("marketing")

	mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), "ws1").Return(workspace, nil)
	mockTemplateRepo.EXPECT().GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).Return(template, nil)
	mockContactListRepo.EXPECT().
		GetContactListIncludingRemoved(gomock.Any(), "ws1", "recipient@example.com", "list1").
		Return(nil, &domain.ErrContactListNotFound{Message: "not found"})
	mockListRepo.EXPECT().GetListByID(gomock.Any(), "ws1", "list1").
		Return(&domain.List{ID: "list1", Name: "Test List"}, nil)
	mockEmailQueueRepo.EXPECT().Enqueue(gomock.Any(), "ws1", gomock.Any()).Return(nil)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "email_node1",
			Type:       domain.NodeTypeEmail,
			NextNodeID: strPtr("next_node"),
			Config:     map[string]interface{}{"template_id": "tpl123"},
		},
		Contact:     &domain.ContactAutomation{ID: "ca1", ContactEmail: "recipient@example.com"},
		ContactData: &domain.Contact{Email: "recipient@example.com"},
		Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "next_node", *result.NextNodeID)
	assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
	assert.Equal(t, true, result.Output["queued"])
}

// A contact removed from the automation's list is a non-member, and non-members receive
// its emails by design. A removal ends membership, though, not the opt-out, bounce or
// complaint recorded on the row: those still stop the email, as they do for a member.
// GetContactListByIDs hides removed rows, so the gate must read the row itself.
func TestEmailNodeExecutor_Execute_MarketingEmail_RemovedContact(t *testing.T) {
	removedAt := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		status   domain.ContactListStatus
		skipped  bool
		category string
	}{
		{domain.ContactListStatusComplained, true, "marketing"},
		{domain.ContactListStatusBounced, true, "marketing"},
		{domain.ContactListStatusUnsubscribed, true, "marketing"},
		{domain.ContactListStatusComplained, true, "blog"},
		// Removed while subscribed: a non-member like any other
		{domain.ContactListStatusActive, false, "marketing"},
		{domain.ContactListStatusPending, false, "marketing"},
	}

	for _, tc := range cases {
		t.Run(tc.category+" email, removed "+string(tc.status)+" row", func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
			mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
			mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
			mockListRepo := mocks.NewMockListRepository(ctrl)
			mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
			mockLogger := setupMockLoggerForNodeExecutor(ctrl)

			executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

			mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), "ws1").Return(createTestWorkspaceWithEmailProvider(), nil)
			mockTemplateRepo.EXPECT().GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).
				Return(createTestTemplateWithCategory(tc.category), nil)
			mockContactListRepo.EXPECT().
				GetContactListIncludingRemoved(gomock.Any(), "ws1", "recipient@example.com", "list1").
				Return(&domain.ContactList{
					Email:     "recipient@example.com",
					ListID:    "list1",
					Status:    tc.status,
					DeletedAt: &removedAt,
				}, nil)
			if !tc.skipped {
				mockListRepo.EXPECT().GetListByID(gomock.Any(), "ws1", "list1").
					Return(&domain.List{ID: "list1", Name: "Test List"}, nil)
				mockEmailQueueRepo.EXPECT().Enqueue(gomock.Any(), "ws1", gomock.Any()).Return(nil)
			}
			// Otherwise no Enqueue expectation: gomock fails the test if the email is queued

			params := NodeExecutionParams{
				WorkspaceID: "ws1",
				Node: &domain.AutomationNode{
					ID:         "email_node1",
					Type:       domain.NodeTypeEmail,
					NextNodeID: strPtr("next_node"),
					Config:     map[string]interface{}{"template_id": "tpl123"},
				},
				Contact:     &domain.ContactAutomation{ID: "ca1", ContactEmail: "recipient@example.com"},
				ContactData: &domain.Contact{Email: "recipient@example.com"},
				Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
			}

			result, err := executor.Execute(context.Background(), params)
			require.NoError(t, err)
			require.NotNil(t, result)
			if tc.skipped {
				assert.Nil(t, result.NextNodeID)
				assert.Equal(t, domain.ContactAutomationStatusExited, result.Status)
				require.NotNil(t, result.ExitReason)
				assert.Equal(t, string(tc.status), *result.ExitReason)
				assert.Equal(t, true, result.Output["skipped"])
				assert.Equal(t, string(tc.status), result.Output["skip_reason"])
			} else {
				require.NotNil(t, result.NextNodeID)
				assert.Equal(t, "next_node", *result.NextNodeID)
				assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
				assert.Equal(t, true, result.Output["queued"])
			}
		})
	}
}

func TestEmailNodeExecutor_Execute_MarketingEmail_NoListID(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	workspace := createTestWorkspaceWithEmailProvider()
	template := createTestTemplateWithCategory("marketing")

	mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), "ws1").Return(workspace, nil)
	mockTemplateRepo.EXPECT().GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).Return(template, nil)
	// No contactListRepo expectation — check should be skipped when ListID is empty
	mockEmailQueueRepo.EXPECT().Enqueue(gomock.Any(), "ws1", gomock.Any()).Return(nil)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "email_node1",
			Type:       domain.NodeTypeEmail,
			NextNodeID: strPtr("next_node"),
			Config:     map[string]interface{}{"template_id": "tpl123"},
		},
		Contact:     &domain.ContactAutomation{ID: "ca1", ContactEmail: "recipient@example.com"},
		ContactData: &domain.Contact{Email: "recipient@example.com"},
		Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: ""},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "next_node", *result.NextNodeID)
	assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
}

func TestEmailNodeExecutor_Execute_TransactionalEmail_UnsubscribedContact(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	workspace := createTestWorkspaceWithEmailProvider()
	template := createTestTemplateWithCategory("transactional")

	mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), "ws1").Return(workspace, nil)
	mockTemplateRepo.EXPECT().GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).Return(template, nil)
	// No contactListRepo expectation — transactional emails bypass subscription check
	mockListRepo.EXPECT().GetListByID(gomock.Any(), "ws1", "list1").
		Return(&domain.List{ID: "list1", Name: "Test List"}, nil)
	mockEmailQueueRepo.EXPECT().Enqueue(gomock.Any(), "ws1", gomock.Any()).Return(nil)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "email_node1",
			Type:       domain.NodeTypeEmail,
			NextNodeID: strPtr("next_node"),
			Config:     map[string]interface{}{"template_id": "tpl123"},
		},
		Contact:     &domain.ContactAutomation{ID: "ca1", ContactEmail: "recipient@example.com"},
		ContactData: &domain.Contact{Email: "recipient@example.com"},
		Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "next_node", *result.NextNodeID)
	assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
	assert.Equal(t, true, result.Output["queued"])
}

func TestEmailNodeExecutor_Execute_UnsubscribeCategoryEmail_UnsubscribedContact(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	workspace := createTestWorkspaceWithEmailProvider()
	template := createTestTemplateWithCategory("unsubscribe")

	mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), "ws1").Return(workspace, nil)
	mockTemplateRepo.EXPECT().GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).Return(template, nil)
	// No contactListRepo expectation — unsubscribe category bypasses check
	mockListRepo.EXPECT().GetListByID(gomock.Any(), "ws1", "list1").
		Return(&domain.List{ID: "list1", Name: "Test List"}, nil)
	mockEmailQueueRepo.EXPECT().Enqueue(gomock.Any(), "ws1", gomock.Any()).Return(nil)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "email_node1",
			Type:       domain.NodeTypeEmail,
			NextNodeID: strPtr("next_node"),
			Config:     map[string]interface{}{"template_id": "tpl123"},
		},
		Contact:     &domain.ContactAutomation{ID: "ca1", ContactEmail: "recipient@example.com"},
		ContactData: &domain.Contact{Email: "recipient@example.com"},
		Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "next_node", *result.NextNodeID)
	assert.Equal(t, true, result.Output["queued"])
}

func TestEmailNodeExecutor_Execute_BlogEmail_UnsubscribedContact(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	workspace := createTestWorkspaceWithEmailProvider()
	template := createTestTemplateWithCategory("blog")

	mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), "ws1").Return(workspace, nil)
	mockTemplateRepo.EXPECT().GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).Return(template, nil)
	mockContactListRepo.EXPECT().
		GetContactListIncludingRemoved(gomock.Any(), "ws1", "recipient@example.com", "list1").
		Return(&domain.ContactList{
			Email:  "recipient@example.com",
			ListID: "list1",
			Status: domain.ContactListStatusUnsubscribed,
		}, nil)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "email_node1",
			Type:       domain.NodeTypeEmail,
			NextNodeID: strPtr("next_node"),
			Config:     map[string]interface{}{"template_id": "tpl123"},
		},
		Contact:     &domain.ContactAutomation{ID: "ca1", ContactEmail: "recipient@example.com"},
		ContactData: &domain.Contact{Email: "recipient@example.com"},
		Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, domain.ContactAutomationStatusExited, result.Status)
	require.NotNil(t, result.ExitReason)
	assert.Equal(t, "unsubscribed", *result.ExitReason)
}

func TestEmailNodeExecutor_Execute_MarketingEmail_ContactListRepoError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	workspace := createTestWorkspaceWithEmailProvider()
	template := createTestTemplateWithCategory("marketing")

	mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), "ws1").Return(workspace, nil)
	mockTemplateRepo.EXPECT().GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).Return(template, nil)
	mockContactListRepo.EXPECT().
		GetContactListIncludingRemoved(gomock.Any(), "ws1", "recipient@example.com", "list1").
		Return(nil, errors.New("database connection error"))

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "email_node1",
			Type:       domain.NodeTypeEmail,
			NextNodeID: strPtr("next_node"),
			Config:     map[string]interface{}{"template_id": "tpl123"},
		},
		Contact:     &domain.ContactAutomation{ID: "ca1", ContactEmail: "recipient@example.com"},
		ContactData: &domain.Contact{Email: "recipient@example.com"},
		Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "failed to check contact subscription status")
}

// buildSimpleCondition creates a simple TreeNode condition for testing
func buildSimpleCondition() *domain.TreeNode {
	return &domain.TreeNode{
		Kind: "leaf",
		Leaf: &domain.TreeNodeLeaf{
			Source: "contacts",
			Contact: &domain.ContactCondition{
				Filters: []*domain.DimensionFilter{
					{
						FieldName:    "email",
						FieldType:    "string",
						Operator:     "equals",
						StringValues: []string{"test@example.com"},
					},
				},
			},
		},
	}
}

func TestBranchNodeExecutor_Execute_FirstPathMatches(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	// Create mock DB
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	// Mock workspace repo
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockWorkspaceRepo.EXPECT().
		GetConnection(gomock.Any(), "ws1").
		Return(db, nil)

	// Mock SQL query - first path matches
	mock.ExpectQuery("SELECT EXISTS").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))

	executor := NewBranchNodeExecutor(NewQueryBuilder(), mockWorkspaceRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "branch1",
			Type: domain.NodeTypeBranch,
			Config: map[string]interface{}{
				"paths": []interface{}{
					map[string]interface{}{
						"id":           "p1",
						"name":         "VIP Path",
						"next_node_id": "vip_node",
						"conditions":   buildSimpleConditionMap(),
					},
					map[string]interface{}{
						"id":           "p2",
						"name":         "Regular Path",
						"next_node_id": "regular_node",
					},
				},
				"default_path_id": "p2",
			},
		},
		ContactData: &domain.Contact{Email: "test@example.com"},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)

	assert.Equal(t, "vip_node", *result.NextNodeID)
	assert.Equal(t, "branch", result.Output["node_type"])
	assert.Equal(t, "p1", result.Output["path_taken"])
	assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
}

// buildSimpleConditionMap creates a simple condition map for testing branch/filter nodes
// This matches the actual TreeNode schema used by the codebase
func buildSimpleConditionMap() map[string]interface{} {
	return map[string]interface{}{
		"kind": "leaf",
		"leaf": map[string]interface{}{
			"source": "contacts",
			"contact": map[string]interface{}{
				"filters": []interface{}{
					map[string]interface{}{
						"field_name":    "email",
						"field_type":    "string",
						"operator":      "equals",
						"string_values": []interface{}{"test@example.com"},
					},
				},
			},
		},
	}
}

func TestBranchNodeExecutor_Execute_SecondPathMatches(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	// GetConnection is called once at the start
	mockWorkspaceRepo.EXPECT().
		GetConnection(gomock.Any(), "ws1").
		Return(db, nil)

	// First path doesn't match
	mock.ExpectQuery("SELECT EXISTS").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))

	// Second path matches
	mock.ExpectQuery("SELECT EXISTS").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))

	executor := NewBranchNodeExecutor(NewQueryBuilder(), mockWorkspaceRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "branch1",
			Type: domain.NodeTypeBranch,
			Config: map[string]interface{}{
				"paths": []interface{}{
					map[string]interface{}{
						"id":           "p1",
						"name":         "VIP Path",
						"next_node_id": "vip_node",
						"conditions":   buildSimpleConditionMap(),
					},
					map[string]interface{}{
						"id":           "p2",
						"name":         "Regular Path",
						"next_node_id": "regular_node",
						"conditions":   buildSimpleConditionMap(),
					},
				},
				"default_path_id": "p1",
			},
		},
		ContactData: &domain.Contact{Email: "other@example.com"},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)

	assert.Equal(t, "regular_node", *result.NextNodeID)
	assert.Equal(t, "p2", result.Output["path_taken"])
}

func TestBranchNodeExecutor_Execute_DefaultPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockWorkspaceRepo.EXPECT().
		GetConnection(gomock.Any(), "ws1").
		Return(db, nil)

	// Path doesn't match
	mock.ExpectQuery("SELECT EXISTS").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))

	executor := NewBranchNodeExecutor(NewQueryBuilder(), mockWorkspaceRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "branch1",
			Type: domain.NodeTypeBranch,
			Config: map[string]interface{}{
				"paths": []interface{}{
					map[string]interface{}{
						"id":           "p1",
						"name":         "VIP Path",
						"next_node_id": "vip_node",
						"conditions":   buildSimpleConditionMap(),
					},
					map[string]interface{}{
						"id":           "p2",
						"name":         "Default Path",
						"next_node_id": "default_node",
					},
				},
				"default_path_id": "p2",
			},
		},
		ContactData: &domain.Contact{Email: "other@example.com"},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)

	assert.Equal(t, "default_node", *result.NextNodeID)
	assert.Equal(t, "default", result.Output["path_taken"])
}

func TestBranchNodeExecutor_Execute_NilConditionsSkipped(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	db, _, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	// GetConnection is still called even when no conditions need evaluation
	mockWorkspaceRepo.EXPECT().
		GetConnection(gomock.Any(), "ws1").
		Return(db, nil)

	executor := NewBranchNodeExecutor(NewQueryBuilder(), mockWorkspaceRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "branch1",
			Type: domain.NodeTypeBranch,
			Config: map[string]interface{}{
				"paths": []interface{}{
					map[string]interface{}{
						"id":           "p1",
						"name":         "Path without conditions",
						"next_node_id": "some_node",
						// No conditions - should be skipped
					},
					map[string]interface{}{
						"id":           "p2",
						"name":         "Default Path",
						"next_node_id": "default_node",
					},
				},
				"default_path_id": "p2",
			},
		},
		ContactData: &domain.Contact{Email: "test@example.com"},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)

	// Should fall through to default
	assert.Equal(t, "default_node", *result.NextNodeID)
	assert.Equal(t, "default", result.Output["path_taken"])
}

func TestBranchNodeExecutor_Execute_DBConnectionError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockWorkspaceRepo.EXPECT().
		GetConnection(gomock.Any(), "ws1").
		Return(nil, errors.New("database connection error"))

	executor := NewBranchNodeExecutor(NewQueryBuilder(), mockWorkspaceRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "branch1",
			Type: domain.NodeTypeBranch,
			Config: map[string]interface{}{
				"paths": []interface{}{
					map[string]interface{}{
						"id":           "p1",
						"name":         "VIP Path",
						"next_node_id": "vip_node",
						"conditions":   buildSimpleConditionMap(),
					},
				},
				"default_path_id": "p1",
			},
		},
		ContactData: &domain.Contact{Email: "test@example.com"},
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "failed to get db connection")
}

func TestBranchNodeExecutor_Execute_QueryError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockWorkspaceRepo.EXPECT().
		GetConnection(gomock.Any(), "ws1").
		Return(db, nil)

	// Query fails
	mock.ExpectQuery("SELECT EXISTS").
		WillReturnError(sql.ErrConnDone)

	executor := NewBranchNodeExecutor(NewQueryBuilder(), mockWorkspaceRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "branch1",
			Type: domain.NodeTypeBranch,
			Config: map[string]interface{}{
				"paths": []interface{}{
					map[string]interface{}{
						"id":           "p1",
						"name":         "VIP Path",
						"next_node_id": "vip_node",
						"conditions":   buildSimpleConditionMap(),
					},
				},
				"default_path_id": "p1",
			},
		},
		ContactData: &domain.Contact{Email: "test@example.com"},
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "failed to evaluate path")
}

func TestBranchNodeExecutor_Execute_NoPathsCompletes(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	db, _, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	// GetConnection is always called
	mockWorkspaceRepo.EXPECT().
		GetConnection(gomock.Any(), "ws1").
		Return(db, nil)

	executor := NewBranchNodeExecutor(NewQueryBuilder(), mockWorkspaceRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "branch1",
			Type: domain.NodeTypeBranch,
			Config: map[string]interface{}{
				"paths":           []interface{}{},
				"default_path_id": "nonexistent",
			},
		},
		ContactData: &domain.Contact{Email: "test@example.com"},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)

	assert.Nil(t, result.NextNodeID)
	assert.Equal(t, domain.ContactAutomationStatusCompleted, result.Status)
	assert.Equal(t, "none", result.Output["path_taken"])
}

func TestBranchNodeExecutor_NodeType(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	executor := NewBranchNodeExecutor(NewQueryBuilder(), mockWorkspaceRepo)
	assert.Equal(t, domain.NodeTypeBranch, executor.NodeType())
}

func TestFilterNodeExecutor_Execute_PassesFilter(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockWorkspaceRepo.EXPECT().
		GetConnection(gomock.Any(), "ws1").
		Return(db, nil)

	// Contact matches filter
	mock.ExpectQuery("SELECT EXISTS").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))

	executor := NewFilterNodeExecutor(NewQueryBuilder(), mockWorkspaceRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "filter1",
			Type: domain.NodeTypeFilter,
			Config: map[string]interface{}{
				"continue_node_id": "continue_node",
				"exit_node_id":     "exit_node",
				"conditions":       buildSimpleConditionMap(),
			},
		},
		ContactData: &domain.Contact{Email: "test@example.com"},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)

	assert.Equal(t, "continue_node", *result.NextNodeID)
	assert.Equal(t, "filter", result.Output["node_type"])
	assert.Equal(t, true, result.Output["filter_passed"])
	assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
}

func TestFilterNodeExecutor_Execute_FailsFilter(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockWorkspaceRepo.EXPECT().
		GetConnection(gomock.Any(), "ws1").
		Return(db, nil)

	// Contact doesn't match filter
	mock.ExpectQuery("SELECT EXISTS").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))

	executor := NewFilterNodeExecutor(NewQueryBuilder(), mockWorkspaceRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "filter1",
			Type: domain.NodeTypeFilter,
			Config: map[string]interface{}{
				"continue_node_id": "continue_node",
				"exit_node_id":     "exit_node",
				"conditions":       buildSimpleConditionMap(),
			},
		},
		ContactData: &domain.Contact{Email: "other@example.com"},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)

	assert.Equal(t, "exit_node", *result.NextNodeID)
	assert.Equal(t, false, result.Output["filter_passed"])
	assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
}

func TestFilterNodeExecutor_Execute_DBConnectionError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockWorkspaceRepo.EXPECT().
		GetConnection(gomock.Any(), "ws1").
		Return(nil, errors.New("database connection error"))

	executor := NewFilterNodeExecutor(NewQueryBuilder(), mockWorkspaceRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "filter1",
			Type: domain.NodeTypeFilter,
			Config: map[string]interface{}{
				"continue_node_id": "continue_node",
				"exit_node_id":     "exit_node",
				"conditions":       buildSimpleConditionMap(),
			},
		},
		ContactData: &domain.Contact{Email: "test@example.com"},
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "failed to get db connection")
}

func TestFilterNodeExecutor_Execute_QueryError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockWorkspaceRepo.EXPECT().
		GetConnection(gomock.Any(), "ws1").
		Return(db, nil)

	// Query fails
	mock.ExpectQuery("SELECT EXISTS").
		WillReturnError(sql.ErrConnDone)

	executor := NewFilterNodeExecutor(NewQueryBuilder(), mockWorkspaceRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "filter1",
			Type: domain.NodeTypeFilter,
			Config: map[string]interface{}{
				"continue_node_id": "continue_node",
				"exit_node_id":     "exit_node",
				"conditions":       buildSimpleConditionMap(),
			},
		},
		ContactData: &domain.Contact{Email: "test@example.com"},
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "failed to evaluate filter")
}

func TestFilterNodeExecutor_NodeType(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	executor := NewFilterNodeExecutor(NewQueryBuilder(), mockWorkspaceRepo)
	assert.Equal(t, domain.NodeTypeFilter, executor.NodeType())
}

func TestAddToListNodeExecutor_Execute_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockContactListRepo.EXPECT().
		AddContactToList(gomock.Any(), "ws1", gomock.Any()).
		Return(nil)

	executor := NewAddToListNodeExecutor(mockContactListRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "add_to_list1",
			Type:       domain.NodeTypeAddToList,
			NextNodeID: strPtr("next_node"),
			Config: map[string]interface{}{
				"list_id": "list123",
				"status":  "active",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)

	assert.Equal(t, "next_node", *result.NextNodeID)
	assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
	assert.Equal(t, "add_to_list", result.Output["node_type"])
	assert.Equal(t, "list123", result.Output["list_id"])
	assert.Equal(t, "active", result.Output["status"])
	assert.NotContains(t, result.Output, "error")
}

func TestAddToListNodeExecutor_Execute_AlreadyInList(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	// Returns error (contact already in list) but executor should not fail
	mockContactListRepo.EXPECT().
		AddContactToList(gomock.Any(), "ws1", gomock.Any()).
		Return(errors.New("contact already exists in list"))

	executor := NewAddToListNodeExecutor(mockContactListRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "add_to_list1",
			Type:       domain.NodeTypeAddToList,
			NextNodeID: strPtr("next_node"),
			Config: map[string]interface{}{
				"list_id": "list123",
				"status":  "active",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err) // Should not return error
	require.NotNil(t, result)

	assert.Equal(t, "next_node", *result.NextNodeID)
	assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
	assert.Equal(t, "list123", result.Output["list_id"])
	assert.Contains(t, result.Output, "error") // Error logged in output
}

func TestAddToListNodeExecutor_Execute_InvalidConfig(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)

	executor := NewAddToListNodeExecutor(mockContactListRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "add_to_list1",
			Type: domain.NodeTypeAddToList,
			Config: map[string]interface{}{
				// Missing list_id
				"status": "active",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "invalid add-to-list node config")
}

func TestAddToListNodeExecutor_NodeType(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	executor := NewAddToListNodeExecutor(mockContactListRepo)
	assert.Equal(t, domain.NodeTypeAddToList, executor.NodeType())
}

func TestRemoveFromListNodeExecutor_Execute_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockContactListRepo.EXPECT().
		RemoveContactFromList(gomock.Any(), "ws1", "test@example.com", "list123").
		Return(nil)

	executor := NewRemoveFromListNodeExecutor(mockContactListRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "remove_from_list1",
			Type:       domain.NodeTypeRemoveFromList,
			NextNodeID: strPtr("next_node"),
			Config: map[string]interface{}{
				"list_id": "list123",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)

	assert.Equal(t, "next_node", *result.NextNodeID)
	assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
	assert.Equal(t, "remove_from_list", result.Output["node_type"])
	assert.Equal(t, "list123", result.Output["list_id"])
	assert.NotContains(t, result.Output, "error")
}

func TestRemoveFromListNodeExecutor_Execute_NotInList(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	// Returns error (contact not in list) but executor should not fail
	mockContactListRepo.EXPECT().
		RemoveContactFromList(gomock.Any(), "ws1", "test@example.com", "list123").
		Return(errors.New("contact not found in list"))

	executor := NewRemoveFromListNodeExecutor(mockContactListRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "remove_from_list1",
			Type:       domain.NodeTypeRemoveFromList,
			NextNodeID: strPtr("next_node"),
			Config: map[string]interface{}{
				"list_id": "list123",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err) // Should not return error
	require.NotNil(t, result)

	assert.Equal(t, "next_node", *result.NextNodeID)
	assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
	assert.Equal(t, "list123", result.Output["list_id"])
	assert.Contains(t, result.Output, "error") // Error logged in output
}

func TestRemoveFromListNodeExecutor_Execute_InvalidConfig(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)

	executor := NewRemoveFromListNodeExecutor(mockContactListRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:     "remove_from_list1",
			Type:   domain.NodeTypeRemoveFromList,
			Config: map[string]interface{}{
				// Missing list_id
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "invalid remove-from-list node config")
}

func TestRemoveFromListNodeExecutor_NodeType(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	executor := NewRemoveFromListNodeExecutor(mockContactListRepo)
	assert.Equal(t, domain.NodeTypeRemoveFromList, executor.NodeType())
}

// ListStatusBranchNodeExecutor tests

func TestListStatusBranchNodeExecutor_NodeType(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	executor := NewListStatusBranchNodeExecutor(mockContactListRepo)
	assert.Equal(t, domain.NodeTypeListStatusBranch, executor.NodeType())
}

func TestParseListStatusBranchNodeConfig(t *testing.T) {
	t.Run("valid config", func(t *testing.T) {
		config := map[string]interface{}{
			"list_id":             "list123",
			"not_in_list_node_id": "node1",
			"active_node_id":      "node2",
			"non_active_node_id":  "node3",
		}

		c, err := parseListStatusBranchNodeConfig(config)
		require.NoError(t, err)
		assert.Equal(t, "list123", c.ListID)
		assert.Equal(t, "node1", c.NotInListNodeID)
		assert.Equal(t, "node2", c.ActiveNodeID)
		assert.Equal(t, "node3", c.NonActiveNodeID)
	})

	t.Run("missing list_id", func(t *testing.T) {
		config := map[string]interface{}{
			"not_in_list_node_id": "node1",
		}

		_, err := parseListStatusBranchNodeConfig(config)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "list_id is required")
	})

	t.Run("no branch targets", func(t *testing.T) {
		config := map[string]interface{}{
			"list_id": "list123",
		}

		_, err := parseListStatusBranchNodeConfig(config)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "at least one branch must have a target node")
	})
}

func TestListStatusBranchNodeExecutor_Execute_NotInList(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockContactListRepo.EXPECT().
		GetContactListByIDs(gomock.Any(), "ws1", "test@example.com", "list123").
		Return(nil, &domain.ErrContactListNotFound{Message: "not found"})

	executor := NewListStatusBranchNodeExecutor(mockContactListRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "list_status_branch1",
			Type: domain.NodeTypeListStatusBranch,
			Config: map[string]interface{}{
				"list_id":             "list123",
				"not_in_list_node_id": "node_not_in_list",
				"active_node_id":      "node_active",
				"non_active_node_id":  "node_non_active",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)

	assert.Equal(t, "node_not_in_list", *result.NextNodeID)
	assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
	assert.Equal(t, "list_status_branch", result.Output["node_type"])
	assert.Equal(t, "list123", result.Output["list_id"])
	assert.Equal(t, "not_in_list", result.Output["branch_taken"])
	assert.Equal(t, "not_found", result.Output["contact_status"])
}

func TestListStatusBranchNodeExecutor_Execute_ActiveStatus(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockContactListRepo.EXPECT().
		GetContactListByIDs(gomock.Any(), "ws1", "test@example.com", "list123").
		Return(&domain.ContactList{
			Email:  "test@example.com",
			ListID: "list123",
			Status: domain.ContactListStatusActive,
		}, nil)

	executor := NewListStatusBranchNodeExecutor(mockContactListRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "list_status_branch1",
			Type: domain.NodeTypeListStatusBranch,
			Config: map[string]interface{}{
				"list_id":             "list123",
				"not_in_list_node_id": "node_not_in_list",
				"active_node_id":      "node_active",
				"non_active_node_id":  "node_non_active",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)

	assert.Equal(t, "node_active", *result.NextNodeID)
	assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
	assert.Equal(t, "active", result.Output["branch_taken"])
	assert.Equal(t, "active", result.Output["contact_status"])
}

func TestListStatusBranchNodeExecutor_Execute_NonActiveStatuses(t *testing.T) {
	nonActiveStatuses := []domain.ContactListStatus{
		domain.ContactListStatusPending,
		domain.ContactListStatusUnsubscribed,
		domain.ContactListStatusBounced,
		domain.ContactListStatusComplained,
	}

	for _, status := range nonActiveStatuses {
		t.Run(string(status), func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
			mockContactListRepo.EXPECT().
				GetContactListByIDs(gomock.Any(), "ws1", "test@example.com", "list123").
				Return(&domain.ContactList{
					Email:  "test@example.com",
					ListID: "list123",
					Status: status,
				}, nil)

			executor := NewListStatusBranchNodeExecutor(mockContactListRepo)

			params := NodeExecutionParams{
				WorkspaceID: "ws1",
				Node: &domain.AutomationNode{
					ID:   "list_status_branch1",
					Type: domain.NodeTypeListStatusBranch,
					Config: map[string]interface{}{
						"list_id":             "list123",
						"not_in_list_node_id": "node_not_in_list",
						"active_node_id":      "node_active",
						"non_active_node_id":  "node_non_active",
					},
				},
				Contact: &domain.ContactAutomation{
					ID:           "ca1",
					ContactEmail: "test@example.com",
				},
			}

			result, err := executor.Execute(context.Background(), params)
			require.NoError(t, err)
			require.NotNil(t, result)

			assert.Equal(t, "node_non_active", *result.NextNodeID)
			assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
			assert.Equal(t, "non_active", result.Output["branch_taken"])
			assert.Equal(t, string(status), result.Output["contact_status"])
		})
	}
}

func TestListStatusBranchNodeExecutor_Execute_RepositoryError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockContactListRepo.EXPECT().
		GetContactListByIDs(gomock.Any(), "ws1", "test@example.com", "list123").
		Return(nil, errors.New("database connection error"))

	executor := NewListStatusBranchNodeExecutor(mockContactListRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "list_status_branch1",
			Type: domain.NodeTypeListStatusBranch,
			Config: map[string]interface{}{
				"list_id":             "list123",
				"not_in_list_node_id": "node_not_in_list",
				"active_node_id":      "node_active",
				"non_active_node_id":  "node_non_active",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "failed to check contact list status")
}

func TestListStatusBranchNodeExecutor_Execute_InvalidConfig(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)

	executor := NewListStatusBranchNodeExecutor(mockContactListRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:     "list_status_branch1",
			Type:   domain.NodeTypeListStatusBranch,
			Config: map[string]interface{}{
				// Missing list_id
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "invalid list_status_branch node config")
}

func TestListStatusBranchNodeExecutor_Execute_EmptyBranchCompletes(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockContactListRepo.EXPECT().
		GetContactListByIDs(gomock.Any(), "ws1", "test@example.com", "list123").
		Return(nil, &domain.ErrContactListNotFound{Message: "not found"})

	executor := NewListStatusBranchNodeExecutor(mockContactListRepo)

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "list_status_branch1",
			Type: domain.NodeTypeListStatusBranch,
			Config: map[string]interface{}{
				"list_id":             "list123",
				"not_in_list_node_id": "", // Empty - should complete
				"active_node_id":      "node_active",
				"non_active_node_id":  "node_non_active",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)

	assert.Nil(t, result.NextNodeID)
	assert.Equal(t, domain.ContactAutomationStatusCompleted, result.Status)
	assert.Equal(t, "not_in_list", result.Output["branch_taken"])
}

// ABTestNodeExecutor tests

func TestABTestNodeExecutor_NodeType(t *testing.T) {
	executor := NewABTestNodeExecutor()
	assert.Equal(t, domain.NodeTypeABTest, executor.NodeType())
}

func TestParseABTestNodeConfig(t *testing.T) {
	t.Run("valid config", func(t *testing.T) {
		config := map[string]interface{}{
			"variants": []map[string]interface{}{
				{
					"id":           "A",
					"name":         "Control",
					"weight":       50,
					"next_node_id": "node_a",
				},
				{
					"id":           "B",
					"name":         "Variant B",
					"weight":       50,
					"next_node_id": "node_b",
				},
			},
		}

		c, err := parseABTestNodeConfig(config)
		require.NoError(t, err)
		assert.Len(t, c.Variants, 2)
		assert.Equal(t, "A", c.Variants[0].ID)
		assert.Equal(t, "Control", c.Variants[0].Name)
		assert.Equal(t, 50, c.Variants[0].Weight)
		assert.Equal(t, "node_a", c.Variants[0].NextNodeID)
	})

	t.Run("invalid config - less than 2 variants", func(t *testing.T) {
		config := map[string]interface{}{
			"variants": []map[string]interface{}{
				{
					"id":           "A",
					"name":         "Control",
					"weight":       100,
					"next_node_id": "node_a",
				},
			},
		}

		_, err := parseABTestNodeConfig(config)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "at least 2 variants are required")
	})

	t.Run("invalid config - weights don't sum to 100", func(t *testing.T) {
		config := map[string]interface{}{
			"variants": []map[string]interface{}{
				{
					"id":           "A",
					"name":         "Control",
					"weight":       40,
					"next_node_id": "node_a",
				},
				{
					"id":           "B",
					"name":         "Variant B",
					"weight":       40,
					"next_node_id": "node_b",
				},
			},
		}

		_, err := parseABTestNodeConfig(config)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "weights must sum to 100")
	})
}

func TestABTestNodeExecutor_Execute_DeterministicAssignment(t *testing.T) {
	executor := NewABTestNodeExecutor()

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "ab_test_node",
			Type: domain.NodeTypeABTest,
			Config: map[string]interface{}{
				"variants": []map[string]interface{}{
					{
						"id":           "A",
						"name":         "Control",
						"weight":       50,
						"next_node_id": "node_a",
					},
					{
						"id":           "B",
						"name":         "Variant B",
						"weight":       50,
						"next_node_id": "node_b",
					},
				},
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
	}

	// Execute multiple times - should always get the same result
	result1, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result1)

	result2, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result2)

	// Same email + same nodeID should always give same variant
	assert.Equal(t, *result1.NextNodeID, *result2.NextNodeID)
	assert.Equal(t, result1.Output["variant_id"], result2.Output["variant_id"])
}

func TestABTestNodeExecutor_Execute_DifferentEmails(t *testing.T) {
	executor := NewABTestNodeExecutor()

	// Track distribution for statistical verification
	variantCounts := make(map[string]int)
	totalEmails := 1000

	for i := 0; i < totalEmails; i++ {
		params := NodeExecutionParams{
			WorkspaceID: "ws1",
			Node: &domain.AutomationNode{
				ID:   "ab_test_node",
				Type: domain.NodeTypeABTest,
				Config: map[string]interface{}{
					"variants": []map[string]interface{}{
						{
							"id":           "A",
							"name":         "Control",
							"weight":       90,
							"next_node_id": "node_a",
						},
						{
							"id":           "B",
							"name":         "Variant B",
							"weight":       10,
							"next_node_id": "node_b",
						},
					},
				},
			},
			Contact: &domain.ContactAutomation{
				ID:           "ca1",
				ContactEmail: fmt.Sprintf("user%d@example.com", i),
			},
		}

		result, err := executor.Execute(context.Background(), params)
		require.NoError(t, err)
		variantCounts[result.Output["variant_id"].(string)]++
	}

	// With 90/10 split, expect A to have significantly more than B
	// Allow for some variance (A should be 75-98% approximately)
	aPercent := float64(variantCounts["A"]) / float64(totalEmails) * 100
	assert.Greater(t, aPercent, 75.0, "Variant A should have more than 75% of contacts")
	assert.Less(t, aPercent, 98.0, "Variant A should have less than 98% of contacts")
}

func TestABTestNodeExecutor_Execute_OutputContainsVariantInfo(t *testing.T) {
	executor := NewABTestNodeExecutor()

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "ab_test_node",
			Type: domain.NodeTypeABTest,
			Config: map[string]interface{}{
				"variants": []map[string]interface{}{
					{
						"id":           "A",
						"name":         "Control",
						"weight":       50,
						"next_node_id": "node_a",
					},
					{
						"id":           "B",
						"name":         "Variant B",
						"weight":       50,
						"next_node_id": "node_b",
					},
				},
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)

	// Verify output structure
	assert.Equal(t, "ab_test", result.Output["node_type"])
	assert.NotEmpty(t, result.Output["variant_id"])
	assert.NotEmpty(t, result.Output["variant_name"])
	assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
	assert.NotNil(t, result.NextNodeID)
}

func TestABTestNodeExecutor_Execute_InvalidConfig(t *testing.T) {
	executor := NewABTestNodeExecutor()

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:     "ab_test_node",
			Type:   domain.NodeTypeABTest,
			Config: map[string]interface{}{}, // Missing variants
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "invalid ab_test node config")
}

func TestABTestNodeExecutor_Execute_DifferentNodeID(t *testing.T) {
	executor := NewABTestNodeExecutor()

	// Same email but different node IDs may give different variants
	// (depending on hash distribution)
	params1 := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "ab_test_node_1",
			Type: domain.NodeTypeABTest,
			Config: map[string]interface{}{
				"variants": []map[string]interface{}{
					{
						"id":           "A",
						"name":         "Control",
						"weight":       50,
						"next_node_id": "node_a",
					},
					{
						"id":           "B",
						"name":         "Variant B",
						"weight":       50,
						"next_node_id": "node_b",
					},
				},
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
	}

	params2 := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "ab_test_node_2", // Different node ID
			Type: domain.NodeTypeABTest,
			Config: map[string]interface{}{
				"variants": []map[string]interface{}{
					{
						"id":           "A",
						"name":         "Control",
						"weight":       50,
						"next_node_id": "node_a",
					},
					{
						"id":           "B",
						"name":         "Variant B",
						"weight":       50,
						"next_node_id": "node_b",
					},
				},
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
	}

	result1, err := executor.Execute(context.Background(), params1)
	require.NoError(t, err)
	require.NotNil(t, result1)

	result2, err := executor.Execute(context.Background(), params2)
	require.NoError(t, err)
	require.NotNil(t, result2)

	// Both should complete successfully - we're not asserting they're different
	// just that different node IDs produce valid results
	assert.NotNil(t, result1.NextNodeID)
	assert.NotNil(t, result2.NextNodeID)
}

// WebhookNodeExecutor tests

// permissiveWebhookClient is what WEBHOOK_DELIVERY_ALLOW_PRIVATE_HOSTS builds: no
// address guard, so the executor can reach an httptest server on 127.0.0.1. The
// tests that need the production guard construct safehttpclient.New() themselves.
func permissiveWebhookClient() *http.Client {
	return &http.Client{Timeout: 5 * time.Second}
}

func TestWebhookNodeExecutor_NodeType(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockLogger := setupMockLoggerForNodeExecutor(ctrl)
	executor := NewWebhookNodeExecutor(mockLogger, permissiveWebhookClient())
	assert.Equal(t, domain.NodeTypeWebhook, executor.NodeType())
}

func TestParseWebhookNodeConfig(t *testing.T) {
	t.Run("valid config with URL only", func(t *testing.T) {
		config := map[string]interface{}{
			"url": "https://example.com/webhook",
		}

		c, err := parseWebhookNodeConfig(config)
		require.NoError(t, err)
		assert.Equal(t, "https://example.com/webhook", c.URL)
		assert.Nil(t, c.Secret)
	})

	t.Run("valid config with URL and secret", func(t *testing.T) {
		config := map[string]interface{}{
			"url":    "https://example.com/webhook",
			"secret": "my-secret-token",
		}

		c, err := parseWebhookNodeConfig(config)
		require.NoError(t, err)
		assert.Equal(t, "https://example.com/webhook", c.URL)
		require.NotNil(t, c.Secret)
		assert.Equal(t, "my-secret-token", *c.Secret)
	})

	t.Run("invalid config - missing URL", func(t *testing.T) {
		config := map[string]interface{}{
			"secret": "my-secret",
		}

		_, err := parseWebhookNodeConfig(config)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "url is required")
	})

	t.Run("invalid config - invalid URL scheme", func(t *testing.T) {
		config := map[string]interface{}{
			"url": "ftp://example.com/webhook",
		}

		_, err := parseWebhookNodeConfig(config)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "url must start with http")
	})
}

func TestBuildWebhookPayload(t *testing.T) {
	t.Run("builds payload with contact and automation", func(t *testing.T) {
		firstName := &domain.NullableString{String: "John", IsNull: false}
		contact := &domain.Contact{
			Email:     "john@example.com",
			FirstName: firstName,
		}

		automation := &domain.Automation{
			ID:   "auto123",
			Name: "Test Automation",
		}

		payload := buildWebhookPayload(contact, automation, "node123")

		assert.Equal(t, "john@example.com", payload["email"])
		assert.Equal(t, "auto123", payload["automation_id"])
		assert.Equal(t, "Test Automation", payload["automation_name"])
		assert.Equal(t, "node123", payload["node_id"])
		assert.NotEmpty(t, payload["timestamp"])
		assert.NotNil(t, payload["contact"])
	})

	t.Run("handles nil contact", func(t *testing.T) {
		automation := &domain.Automation{
			ID:   "auto123",
			Name: "Test Automation",
		}

		payload := buildWebhookPayload(nil, automation, "node123")

		assert.NotContains(t, payload, "email")
		assert.NotContains(t, payload, "contact")
		assert.Equal(t, "auto123", payload["automation_id"])
	})

	t.Run("handles nil automation", func(t *testing.T) {
		contact := &domain.Contact{
			Email: "john@example.com",
		}

		payload := buildWebhookPayload(contact, nil, "node123")

		assert.Equal(t, "john@example.com", payload["email"])
		assert.NotContains(t, payload, "automation_id")
	})
}

func TestWebhookNodeExecutor_Execute_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	// Create test server
	responseData := map[string]interface{}{
		"success": true,
		"id":      "webhook_123",
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "POST", r.Method)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(responseData)
	}))
	defer server.Close()

	executor := NewWebhookNodeExecutor(mockLogger, permissiveWebhookClient())

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "webhook_node1",
			Type:       domain.NodeTypeWebhook,
			NextNodeID: strPtr("next_node"),
			Config: map[string]interface{}{
				"url": server.URL,
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
		ContactData: &domain.Contact{
			Email: "test@example.com",
		},
		Automation: &domain.Automation{
			ID:   "auto1",
			Name: "Test Automation",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)

	assert.Equal(t, "next_node", *result.NextNodeID)
	assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
	assert.Equal(t, "webhook", result.Output["node_type"])
	assert.Equal(t, server.URL, result.Output["url"])
	assert.Equal(t, 200, result.Output["status_code"])
	assert.NotNil(t, result.Output["response"])
}

func TestWebhookNodeExecutor_Execute_WithSecret(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	// Create test server that verifies the Authorization header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer my-secret-token", r.Header.Get("Authorization"))

		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"ok": true}`))
	}))
	defer server.Close()

	executor := NewWebhookNodeExecutor(mockLogger, permissiveWebhookClient())

	secret := "my-secret-token"
	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "webhook_node1",
			Type:       domain.NodeTypeWebhook,
			NextNodeID: strPtr("next_node"),
			Config: map[string]interface{}{
				"url":    server.URL,
				"secret": secret,
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
		ContactData: &domain.Contact{
			Email: "test@example.com",
		},
		Automation: &domain.Automation{
			ID:   "auto1",
			Name: "Test Automation",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, 200, result.Output["status_code"])
}

func TestWebhookNodeExecutor_Execute_4xxError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	// Create test server that returns 400
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error": "bad request"}`))
	}))
	defer server.Close()

	executor := NewWebhookNodeExecutor(mockLogger, permissiveWebhookClient())

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "webhook_node1",
			Type: domain.NodeTypeWebhook,
			Config: map[string]interface{}{
				"url": server.URL,
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
		ContactData: &domain.Contact{
			Email: "test@example.com",
		},
		Automation: &domain.Automation{
			ID:   "auto1",
			Name: "Test Automation",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "webhook returned client error")
	assert.Contains(t, err.Error(), "400")
}

func TestWebhookNodeExecutor_Execute_5xxError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	// Create test server that returns 500
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"error": "internal server error"}`))
	}))
	defer server.Close()

	executor := NewWebhookNodeExecutor(mockLogger, permissiveWebhookClient())

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:   "webhook_node1",
			Type: domain.NodeTypeWebhook,
			Config: map[string]interface{}{
				"url": server.URL,
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
		ContactData: &domain.Contact{
			Email: "test@example.com",
		},
		Automation: &domain.Automation{
			ID:   "auto1",
			Name: "Test Automation",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "webhook returned server error")
	assert.Contains(t, err.Error(), "500")
}

func TestWebhookNodeExecutor_Execute_NonJSONResponse(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	// Create test server that returns plain text
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK - webhook received"))
	}))
	defer server.Close()

	executor := NewWebhookNodeExecutor(mockLogger, permissiveWebhookClient())

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "webhook_node1",
			Type:       domain.NodeTypeWebhook,
			NextNodeID: strPtr("next_node"),
			Config: map[string]interface{}{
				"url": server.URL,
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
		ContactData: &domain.Contact{
			Email: "test@example.com",
		},
		Automation: &domain.Automation{
			ID:   "auto1",
			Name: "Test Automation",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)

	// Response should be stored as raw string
	response := result.Output["response"].(map[string]interface{})
	assert.Equal(t, "OK - webhook received", response["raw"])
}

func TestWebhookNodeExecutor_Execute_InvalidConfig(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockLogger := setupMockLoggerForNodeExecutor(ctrl)
	executor := NewWebhookNodeExecutor(mockLogger, permissiveWebhookClient())

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:     "webhook_node1",
			Type:   domain.NodeTypeWebhook,
			Config: map[string]interface{}{
				// Missing URL
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
		ContactData: &domain.Contact{
			Email: "test@example.com",
		},
		Automation: &domain.Automation{
			ID:   "auto1",
			Name: "Test Automation",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "invalid webhook node config")
}

func TestWebhookNodeExecutor_Execute_EmptyResponse(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	// Create test server that returns 204 No Content
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	executor := NewWebhookNodeExecutor(mockLogger, permissiveWebhookClient())

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "webhook_node1",
			Type:       domain.NodeTypeWebhook,
			NextNodeID: strPtr("next_node"),
			Config: map[string]interface{}{
				"url": server.URL,
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
		ContactData: &domain.Contact{
			Email: "test@example.com",
		},
		Automation: &domain.Automation{
			ID:   "auto1",
			Name: "Test Automation",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)

	assert.Equal(t, 204, result.Output["status_code"])
	// Empty response should result in nil map
	assert.Nil(t, result.Output["response"])
}

// createTestTemplateWithLink builds a template whose body carries a single
// anchor to the given destination — the only thing the identity pass has to
// write onto.
func createTestTemplateWithLink(href string) *domain.Template {
	template := createTestTemplate()
	template.Email.VisualEditorTree = createValidMJMLTree(
		createTestTextBlock("txt1", fmt.Sprintf(`<a href="%s">Shop</a>`, href)),
	)
	return template
}

// automationIdentifyTokenPattern reads the minted credential back out of the
// compiled email. The token is hex, so it survives both URL and HTML-attribute
// encoding of the surrounding query string.
var automationIdentifyTokenPattern = regexp.MustCompile(`nf_id=([0-9a-fA-F]+)`)

// assertNoIdentityOnLink states a negative together with its control: the link
// must be there and must carry no identity. Without the control, "no nf_id in
// this HTML" would hold just as well for HTML that compiled to nothing at all,
// which is the failure mode that would hide a broken send behind a green test.
func assertNoIdentityOnLink(t *testing.T, html string, linkHref string) {
	t.Helper()

	require.Contains(t, html, linkHref, "the compiled body must still carry the link the identity pass declined to write on")
	assert.NotContains(t, html, "nf_id")
}

// enqueueAutomationEmail runs one email node against a workspace carrying the
// given web analytics settings and returns the HTML that was queued for sending.
// The automation path compiles in-process, so the queued body is where the
// identity token is observable.
func enqueueAutomationEmail(t *testing.T, webAnalytics *domain.WebAnalyticsSettings, contactEmail string, linkHref string) string {
	t.Helper()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger := setupMockLoggerForNodeExecutor(ctrl)

	executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

	workspace := createTestWorkspaceWithEmailProvider()
	workspace.Settings.WebAnalytics = webAnalytics
	// Click tracking off keeps the destination URL — and the nf_id written onto
	// it — readable in the HTML instead of encrypted inside a redirect token.
	// A workspace running web analytics with click tracking off is a supported
	// combination, not a test-only one.
	workspace.Settings.EmailTrackingEnabled = false

	mockWorkspaceRepo.EXPECT().
		GetByID(gomock.Any(), "ws1").
		Return(workspace, nil)
	mockTemplateRepo.EXPECT().
		GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).
		Return(createTestTemplateWithLink(linkHref), nil)

	var queuedHTML string
	mockEmailQueueRepo.EXPECT().
		Enqueue(gomock.Any(), "ws1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, entries []*domain.EmailQueueEntry) error {
			require.Len(t, entries, 1)
			queuedHTML = entries[0].Payload.HTMLContent
			return nil
		})

	params := NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "email_node1",
			Type:       domain.NodeTypeEmail,
			NextNodeID: strPtr("next_node"),
			Config: map[string]interface{}{
				"template_id": "tpl123",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: contactEmail,
		},
		ContactData: &domain.Contact{Email: contactEmail},
		Automation: &domain.Automation{
			ID:   "auto1",
			Name: "Test Automation",
		},
	}

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)

	return queuedHTML
}

// webhookNodeTestParams is a webhook node with the given config, entered by one
// contact of one automation.
func webhookNodeTestParams(config map[string]interface{}) NodeExecutionParams {
	return NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "webhook_node1",
			Type:       domain.NodeTypeWebhook,
			NextNodeID: strPtr("next_node"),
			Config:     config,
		},
		Contact:     &domain.ContactAutomation{ID: "ca1", ContactEmail: "test@example.com"},
		ContactData: &domain.Contact{Email: "test@example.com"},
		Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation"},
	}
}

// recordingTransport answers every request itself, so a test sees exactly what
// the executor sent without anything leaving the process.
type recordingTransport struct {
	requests []*http.Request
}

func (rt *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.requests = append(rt.requests, req)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
		Request:    req,
	}, nil
}

// publicFirstHop stands in for a public host: it answers the first hop itself
// with a redirect into the private network, and hands every other hop to the
// SSRF-safe transport, which is where the refusal has to happen.
type publicFirstHop struct {
	host     string
	location string
	next     http.RoundTripper
}

func (p *publicFirstHop) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host == p.host {
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": {p.location}},
			Body:       io.NopCloser(strings.NewReader("")),
			Request:    req,
		}, nil
	}
	return p.next.RoundTrip(req)
}

func TestWebhookNodeExecutor_Execute_SendsThroughTheInjectedClient(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	transport := &recordingTransport{}
	executor := NewWebhookNodeExecutor(setupMockLoggerForNodeExecutor(ctrl), &http.Client{Transport: transport})

	// .invalid never resolves (RFC 6761): an executor that built its own client
	// instead of using this one fails here on DNS, without reaching any network.
	result, err := executor.Execute(context.Background(), webhookNodeTestParams(map[string]interface{}{
		"url":    "https://receiver.invalid/hook",
		"secret": "s3cret",
	}))
	require.NoError(t, err)
	require.NotNil(t, result)

	require.Len(t, transport.requests, 1)
	sent := transport.requests[0]
	assert.Equal(t, http.MethodPost, sent.Method)
	assert.Equal(t, "https://receiver.invalid/hook", sent.URL.String())
	assert.Equal(t, "Bearer s3cret", sent.Header.Get("Authorization"))
	assert.Equal(t, "application/json", sent.Header.Get("Content-Type"))

	assert.Equal(t, 200, result.Output["status_code"])
	assert.Equal(t, map[string]interface{}{"ok": true}, result.Output["response"])
}

func TestWebhookNodeExecutor_Execute_RefusesAPrivateTarget(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write([]byte(`{"secret":"SHOULD NEVER BE READ"}`))
	}))
	defer server.Close()

	executor := NewWebhookNodeExecutor(setupMockLoggerForNodeExecutor(ctrl), safehttpclient.New())

	result, err := executor.Execute(context.Background(), webhookNodeTestParams(map[string]interface{}{"url": server.URL}))
	require.Error(t, err)
	assert.Nil(t, result)
	assert.ErrorIs(t, err, safehttpclient.ErrPrivateIP)
	assert.Contains(t, err.Error(), server.URL)
	assert.Contains(t, err.Error(), "WEBHOOK_DELIVERY_ALLOW_PRIVATE_HOSTS", "the refusal must say how to opt out")
	assert.Equal(t, int32(0), atomic.LoadInt32(&hits), "a refused target must never be contacted")
}

// The headline attack: a public URL answering 302 with the metadata endpoint.
// The client downgrades the POST to a GET and follows, so the refusal has to
// happen on the redirect hop, and the message must not blame the public URL
// for resolving privately when it was the redirect that did.
func TestWebhookNodeExecutor_Execute_RefusesARedirectIntoThePrivateNetwork(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	var hits int32
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write([]byte(`{"AccessKeyId":"SHOULD NEVER BE READ"}`))
	}))
	defer internal.Close()

	safe := safehttpclient.New()
	client := &http.Client{
		Timeout:       safe.Timeout,
		CheckRedirect: safe.CheckRedirect,
		Transport: &publicFirstHop{
			host:     "public.example",
			location: internal.URL + "/latest/meta-data/iam/security-credentials/",
			next:     safe.Transport,
		},
	}
	executor := NewWebhookNodeExecutor(setupMockLoggerForNodeExecutor(ctrl), client)

	// .example is reserved (RFC 2606): an executor that built its own client
	// instead of using this one fails on DNS, which is not ErrPrivateIP.
	result, err := executor.Execute(context.Background(), webhookNodeTestParams(map[string]interface{}{"url": "http://public.example/hook"}))
	require.Error(t, err)
	assert.Nil(t, result)
	assert.ErrorIs(t, err, safehttpclient.ErrPrivateIP)
	assert.Contains(t, err.Error(), "or a redirect from it")
	assert.Equal(t, int32(0), atomic.LoadInt32(&hits), "the redirect target must never be contacted")
}

func TestNewWebhookNodeExecutor_NilClientFailsClosed(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	executor := NewWebhookNodeExecutor(setupMockLoggerForNodeExecutor(ctrl), nil)
	assert.Equal(t, 30*time.Second, executor.httpClient.Timeout, "the node's timeout is unchanged")

	_, err := executor.Execute(context.Background(), webhookNodeTestParams(map[string]interface{}{"url": server.URL}))
	assert.ErrorIs(t, err, safehttpclient.ErrPrivateIP, "a caller that passes no client gets the guarded one")
	assert.Equal(t, int32(0), atomic.LoadInt32(&hits))
}

// TestEmailNodeExecutor_Execute_WebIdentity covers the "identified with no code"
// path for automation sends: without a per-contact token on the tracked links,
// the recipient lands on the customer's site anonymously.
func TestEmailNodeExecutor_Execute_WebIdentity(t *testing.T) {
	const allowedLink = "https://shop.example.com/product"
	const secretKey = "test-secret-key-for-automation-1234" // as set by createTestWorkspaceWithEmailProvider

	t.Run("Writes the contact's token onto a link to a declared domain", func(t *testing.T) {
		html := enqueueAutomationEmail(t, &domain.WebAnalyticsSettings{
			Enabled:                true,
			IdentifyFromEmailLinks: true,
			AllowedDomains:         []string{"shop.example.com"},
		}, "recipient@example.com", allowedLink)

		match := automationIdentifyTokenPattern.FindStringSubmatch(html)
		require.NotNil(t, match, "the tracked link must carry an nf_id parameter:\n%s", html)

		resolved, ok := domain.ResolveWebIdentity(
			&domain.WebTrackPayload{IdentifyToken: &match[1]}, secretKey, time.Now())
		require.True(t, ok, "the token must resolve against the workspace secret")
		assert.Equal(t, "recipient@example.com", resolved)
	})

	t.Run("Leaves a link to an undeclared domain untouched", func(t *testing.T) {
		// Same send, different destination: the credential is for the workspace's
		// own sites, never for whatever third-party link the email contains.
		const partnerLink = "https://partner.example.net/offer"
		html := enqueueAutomationEmail(t, &domain.WebAnalyticsSettings{
			Enabled:                true,
			IdentifyFromEmailLinks: true,
			AllowedDomains:         []string{"shop.example.com"},
		}, "recipient@example.com", partnerLink)

		assertNoIdentityOnLink(t, html, partnerLink)
	})

	t.Run("Writes nothing when the workspace has no web analytics settings", func(t *testing.T) {
		html := enqueueAutomationEmail(t, nil, "recipient@example.com", allowedLink)

		assertNoIdentityOnLink(t, html, allowedLink)
	})

	t.Run("Writes nothing when web analytics is configured but disabled", func(t *testing.T) {
		html := enqueueAutomationEmail(t, &domain.WebAnalyticsSettings{
			Enabled:                false,
			IdentifyFromEmailLinks: true,
			AllowedDomains:         []string{"shop.example.com"},
		}, "recipient@example.com", allowedLink)

		assertNoIdentityOnLink(t, html, allowedLink)
	})

	t.Run("Writes nothing when no destination domain is declared", func(t *testing.T) {
		// An empty allowlist means "accept beats from any host" to the tracker.
		// Read the same way here, it would append a bearer identity for the
		// contact to every link in the email, wherever it points.
		//
		// This subtest cannot pin the executor's own emptiness check, because
		// applyIdentityParam declines an empty host list too and the HTML comes
		// out identical either way. That gate is pinned on the settings struct,
		// in TestEmailNodeExecutor_buildTrackingSettings_WebIdentityGate.
		html := enqueueAutomationEmail(t, &domain.WebAnalyticsSettings{
			Enabled:        true,
			AllowedDomains: nil,
		}, "recipient@example.com", allowedLink)

		assertNoIdentityOnLink(t, html, allowedLink)
	})

	t.Run("Each enrolled contact gets their own token", func(t *testing.T) {
		// Decrypting both tokens is the check. Comparing the two ciphertexts
		// would not be: EncryptString draws a fresh nonce per call, so even two
		// mints of the same address come out different.
		webAnalytics := &domain.WebAnalyticsSettings{
			Enabled:                true,
			IdentifyFromEmailLinks: true,
			AllowedDomains:         []string{"shop.example.com"},
		}

		aliceMatch := automationIdentifyTokenPattern.FindStringSubmatch(
			enqueueAutomationEmail(t, webAnalytics, "alice@example.com", allowedLink))
		bobMatch := automationIdentifyTokenPattern.FindStringSubmatch(
			enqueueAutomationEmail(t, webAnalytics, "bob@example.com", allowedLink))
		require.NotNil(t, aliceMatch)
		require.NotNil(t, bobMatch)

		alice, ok := domain.ResolveWebIdentity(
			&domain.WebTrackPayload{IdentifyToken: &aliceMatch[1]}, secretKey, time.Now())
		require.True(t, ok)
		assert.Equal(t, "alice@example.com", alice)

		bob, ok := domain.ResolveWebIdentity(
			&domain.WebTrackPayload{IdentifyToken: &bobMatch[1]}, secretKey, time.Now())
		require.True(t, ok)
		assert.Equal(t, "bob@example.com", bob)
	})
}

// TestEmailNodeExecutor_buildTrackingSettings_WebIdentityGate pins the mint gate
// on the settings the executor builds instead of on the compiled email, because
// the compiled email cannot see it: drop the "at least one allowed domain"
// condition and a token is minted for the contact, yet applyIdentityParam still
// writes nothing, since it returns early on an empty host list as well. The HTML
// is byte-identical either way. What changed is what these settings carry into
// the compiler — a live bearer credential for the contact, held one host check
// away from every link in the email.
func TestEmailNodeExecutor_buildTrackingSettings_WebIdentityGate(t *testing.T) {
	const secretKey = "test-secret-key-for-automation-1234" // as set by createTestWorkspaceWithEmailProvider

	build := func(t *testing.T, webAnalytics *domain.WebAnalyticsSettings) notifuse_mjml.TrackingSettings {
		t.Helper()

		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		executor := NewEmailNodeExecutor(nil, nil, nil, nil, nil, "https://api.example.com", setupMockLoggerForNodeExecutor(ctrl))

		workspace := createTestWorkspaceWithEmailProvider()
		workspace.Settings.WebAnalytics = webAnalytics

		settings, _ := executor.buildTrackingSettings(NodeExecutionParams{
			WorkspaceID: "ws1",
			ContactData: &domain.Contact{Email: "recipient@example.com"},
			Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation"},
		}, workspace, "tpl123", "msg1")
		return settings
	}

	// assertBuiltWithoutIdentity is the control every closed-gate case shares:
	// the rest of the settings must still be assembled, so an empty
	// IdentifyToken cannot be an empty struct returned by some earlier bail-out.
	assertBuiltWithoutIdentity := func(t *testing.T, settings notifuse_mjml.TrackingSettings) {
		t.Helper()

		assert.Empty(t, settings.IdentifyToken, "no identity may be minted while the gate is closed")
		assert.Empty(t, settings.IdentifyAllowedHosts, "hosts without a token would let a later token be handed out")

		assert.Equal(t, "https://api.example.com", settings.Endpoint)
		assert.Equal(t, "automation", settings.UTMSource)
		assert.Equal(t, "Test Automation", settings.UTMCampaign)
		assert.Equal(t, "tpl123", settings.UTMContent)
		assert.Equal(t, "msg1", settings.MessageID)
	}

	t.Run("mints nothing until the workspace asks for email-link identification", func(t *testing.T) {
		// The gate was enforced on the broadcast sender alone for a while, which
		// left this path and the transactional one identifying every recipient
		// regardless of the setting — so each path carries its own case.
		settings := build(t, &domain.WebAnalyticsSettings{
			Enabled:        true,
			AllowedDomains: []string{"shop.example.com"},
		})

		assert.Empty(t, settings.IdentifyToken)
		assert.Empty(t, settings.IdentifyAllowedHosts)
	})

	t.Run("declared destinations mint this contact's identity", func(t *testing.T) {
		settings := build(t, &domain.WebAnalyticsSettings{
			Enabled:                true,
			IdentifyFromEmailLinks: true,
			AllowedDomains:         []string{"shop.example.com", "*.eu.example.com"},
		})

		require.NotEmpty(t, settings.IdentifyToken)
		resolved, ok := domain.ResolveWebIdentity(
			&domain.WebTrackPayload{IdentifyToken: &settings.IdentifyToken}, secretKey, time.Now())
		require.True(t, ok, "the minted token must resolve against the workspace secret")
		assert.Equal(t, "recipient@example.com", resolved)

		// The token travels with the hosts it may be handed to, and only those.
		assert.Equal(t, []string{"shop.example.com", "*.eu.example.com"}, settings.IdentifyAllowedHosts)
	})

	t.Run("enabled with an empty allowlist mints nothing", func(t *testing.T) {
		// The condition this case exists for. An empty allowlist means "accept
		// beats from any host" at the workspace level; read the same way here,
		// an enabled workspace that declared no domain would have a bearer
		// identity for the contact minted into the settings of a send whose
		// links may point anywhere.
		assertBuiltWithoutIdentity(t, build(t, &domain.WebAnalyticsSettings{Enabled: true}))
	})

	t.Run("configured but disabled mints nothing", func(t *testing.T) {
		assertBuiltWithoutIdentity(t, build(t, &domain.WebAnalyticsSettings{
			Enabled:                false,
			IdentifyFromEmailLinks: true,
			AllowedDomains:         []string{"shop.example.com"},
		}))
	})

	t.Run("no web analytics settings mint nothing", func(t *testing.T) {
		assertBuiltWithoutIdentity(t, build(t, nil))
	})
}

func TestEmailNodeExecutor_buildTrackingSettings_FollowsTrackingConsent(t *testing.T) {
	webAnalytics := &domain.WebAnalyticsSettings{
		Enabled:                true,
		IdentifyFromEmailLinks: true,
		AllowedDomains:         []string{"shop.example.com"},
	}

	build := func(t *testing.T, contact *domain.Contact, tracking *domain.EmailTrackingSettings) (notifuse_mjml.TrackingSettings, domain.EmailTrackingDecision) {
		t.Helper()
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		executor := NewEmailNodeExecutor(nil, nil, nil, nil, nil, "https://api.example.com", setupMockLoggerForNodeExecutor(ctrl))
		workspace := createTestWorkspaceWithEmailProvider()
		workspace.Settings.EmailTrackingEnabled = true
		workspace.Settings.EmailTracking = tracking
		workspace.Settings.WebAnalytics = webAnalytics

		return executor.buildTrackingSettings(NodeExecutionParams{
			WorkspaceID: "ws1",
			ContactData: contact,
			Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation"},
		}, workspace, "tpl123", "msg1")
	}

	t.Run("denied clicks suppress clicks and the identity token", func(t *testing.T) {
		settings, decision := build(t, &domain.Contact{
			Email:                 "recipient@example.com",
			TrackingClicksConsent: &domain.NullableString{String: domain.TrackingConsentDenied},
		}, domain.DefaultEmailTrackingSettings())

		assert.True(t, decision.Opens)
		assert.False(t, decision.Clicks)
		assert.True(t, settings.EnableTracking)
		assert.False(t, settings.SuppressOpens)
		assert.True(t, settings.SuppressClicks)
		assert.True(t, settings.SuppressIdentify)
		assert.Empty(t, settings.IdentifyToken)
	})

	t.Run("unknown consent with no_track tracks nothing", func(t *testing.T) {
		settings, decision := build(t, &domain.Contact{Email: "recipient@example.com"},
			&domain.EmailTrackingSettings{OpensEnabled: true, ClicksEnabled: true, UnknownConsent: domain.UnknownConsentNoTrack})

		assert.Equal(t, domain.EmailTrackingDecision{UTM: true}, decision)
		assert.False(t, settings.EnableTracking)
		assert.Empty(t, settings.IdentifyToken)
		assert.Equal(t, "automation", settings.UTMSource, "UTM tagging is not tracking and stays")
	})

	t.Run("granted consent tracks and identifies", func(t *testing.T) {
		granted := &domain.NullableString{String: domain.TrackingConsentGranted}
		settings, decision := build(t, &domain.Contact{Email: "recipient@example.com", TrackingOpensConsent: granted, TrackingClicksConsent: granted},
			&domain.EmailTrackingSettings{OpensEnabled: true, ClicksEnabled: true, UnknownConsent: domain.UnknownConsentNoTrack})

		assert.True(t, decision.Opens)
		assert.True(t, decision.Clicks)
		assert.True(t, settings.EnableTracking)
		assert.NotEmpty(t, settings.IdentifyToken)
	})
}

// The email step's priority decides where its row stands in the queue: the worker takes the
// lowest number first, so a high priority step is what lets a welcome email go ahead of a
// campaign's backlog.
func TestEmailNodeExecutor_Execute_QueuePriority(t *testing.T) {
	run := func(t *testing.T, config map[string]interface{}) (*domain.EmailQueueEntry, error) {
		t.Helper()
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
		mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mockListRepo := mocks.NewMockListRepository(ctrl)
		mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
		mockLogger := setupMockLoggerForNodeExecutor(ctrl)

		executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

		mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), "ws1").Return(createTestWorkspaceWithEmailProvider(), nil).AnyTimes()
		mockTemplateRepo.EXPECT().GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).Return(createTestTemplate(), nil).AnyTimes()
		mockListRepo.EXPECT().GetListByID(gomock.Any(), "ws1", "list1").Return(&domain.List{ID: "list1", Name: "Test List"}, nil).AnyTimes()

		var queued []*domain.EmailQueueEntry
		mockEmailQueueRepo.EXPECT().
			Enqueue(gomock.Any(), "ws1", gomock.Any()).
			DoAndReturn(func(_ context.Context, _ string, entries []*domain.EmailQueueEntry) error {
				queued = append(queued, entries...)
				return nil
			}).AnyTimes()

		_, err := executor.Execute(context.Background(), NodeExecutionParams{
			WorkspaceID: "ws1",
			Node: &domain.AutomationNode{
				ID:         "email_node1",
				Type:       domain.NodeTypeEmail,
				NextNodeID: strPtr("next_node"),
				Config:     config,
			},
			Contact:     &domain.ContactAutomation{ID: "ca1", ContactEmail: "recipient@example.com"},
			ContactData: &domain.Contact{Email: "recipient@example.com"},
			Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
		})
		if err != nil {
			return nil, err
		}
		require.Len(t, queued, 1)
		return queued[0], nil
	}

	t.Run("a high priority step queues its email with the high priority", func(t *testing.T) {
		entry, err := run(t, map[string]interface{}{"template_id": "tpl123", "priority": "high"})
		require.NoError(t, err)
		assert.Equal(t, domain.EmailQueuePriorityHigh, entry.Priority)
		assert.Less(t, entry.Priority, domain.EmailQueuePriorityMarketing, "a smaller number is taken first")
		assert.Equal(t, domain.EmailQueueSourceAutomation, entry.SourceType, "still an automation row")
		assert.Equal(t, domain.EmailQueueStatusPending, entry.Status)
	})

	t.Run("a step without a priority queues as it always did", func(t *testing.T) {
		entry, err := run(t, map[string]interface{}{"template_id": "tpl123"})
		require.NoError(t, err)
		assert.Equal(t, domain.EmailQueuePriorityMarketing, entry.Priority)
	})

	t.Run("a step marked normal queues as it always did", func(t *testing.T) {
		entry, err := run(t, map[string]interface{}{"template_id": "tpl123", "priority": "normal"})
		require.NoError(t, err)
		assert.Equal(t, domain.EmailQueuePriorityMarketing, entry.Priority)
	})

	t.Run("a step whose stored priority is not one the console writes queues nothing", func(t *testing.T) {
		_, err := run(t, map[string]interface{}{"template_id": "tpl123", "priority": "urgent"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid email node priority")
	})
}

// A step with a recency setting queues each contact by the band its freshest timestamp
// falls in, within the priority of the step (normal 5..7, high 1..3 at two tiers): the
// enqueued entry carries the computed priority, read off the contact the node already
// loaded, so the queue's own priority order does the sorting from there.
func TestEmailNodeExecutor_Execute_QueuePriorityRecency(t *testing.T) {
	recencyConfig := func(high bool) map[string]interface{} {
		config := map[string]interface{}{
			"template_id": "tpl123",
			"recency_priority": map[string]interface{}{
				"fields":     []interface{}{"custom_datetime_3", "custom_json_2.last_play_at"},
				"tiers_days": []interface{}{180, 730},
			},
		}
		if high {
			config["priority"] = "high"
		}
		return config
	}

	run := func(t *testing.T, config map[string]interface{}, contact *domain.Contact) (int, error) {
		t.Helper()
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
		mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mockListRepo := mocks.NewMockListRepository(ctrl)
		mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
		mockLogger := setupMockLoggerForNodeExecutor(ctrl)

		executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

		mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), "ws1").Return(createTestWorkspaceWithEmailProvider(), nil).AnyTimes()
		mockTemplateRepo.EXPECT().GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).Return(createTestTemplate(), nil).AnyTimes()
		mockListRepo.EXPECT().GetListByID(gomock.Any(), "ws1", "list1").Return(&domain.List{ID: "list1", Name: "Test List"}, nil).AnyTimes()

		var queued []*domain.EmailQueueEntry
		mockEmailQueueRepo.EXPECT().
			Enqueue(gomock.Any(), "ws1", gomock.Any()).
			DoAndReturn(func(_ context.Context, _ string, entries []*domain.EmailQueueEntry) error {
				queued = append(queued, entries...)
				return nil
			}).AnyTimes()

		_, err := executor.Execute(context.Background(), NodeExecutionParams{
			WorkspaceID: "ws1",
			Node: &domain.AutomationNode{
				ID:         "email_node1",
				Type:       domain.NodeTypeEmail,
				NextNodeID: strPtr("next_node"),
				Config:     config,
			},
			Contact:     &domain.ContactAutomation{ID: "ca1", ContactEmail: contact.Email},
			ContactData: contact,
			Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
		})
		if err != nil {
			return 0, err
		}
		require.Len(t, queued, 1)
		return queued[0].Priority, nil
	}

	now := time.Now().UTC()
	active := &domain.Contact{
		Email:          "active@example.com",
		CustomDatetime3: &domain.NullableTime{Time: now.AddDate(0, 0, -10), IsNull: false},
	}
	dormant := &domain.Contact{
		Email:          "dormant@example.com",
		CustomDatetime3: &domain.NullableTime{Time: now.AddDate(0, 0, -400), IsNull: false},
	}
	// Its datetime column is unset, but a JSON key carries its last play.
	occasional := &domain.Contact{
		Email:      "occasional@example.com",
		CustomJSON2: &domain.NullableJSON{Data: map[string]interface{}{"last_play_at": now.AddDate(0, 0, -400).Format(time.RFC3339)}, IsNull: false},
	}
	archive := &domain.Contact{Email: "archive@example.com"}

	for _, step := range []struct {
		high  bool
		bands []int
	}{
		{high: false, bands: []int{domain.RecencyPriorityNormalBase, domain.RecencyPriorityNormalBase + 1, domain.RecencyPriorityNormalBase + 1, domain.RecencyPriorityNormalBase + 2}},
		{high: true, bands: []int{domain.RecencyPriorityHighBase, domain.RecencyPriorityHighBase + 1, domain.RecencyPriorityHighBase + 1, domain.RecencyPriorityHighBase + 2}},
	} {
		name := "a normal step queues its bands by recency"
		if step.high {
			name = "a high step queues its bands by recency"
		}
		t.Run(name, func(t *testing.T) {
			config := recencyConfig(step.high)
			priority, err := run(t, config, active)
			require.NoError(t, err)
			assert.Equal(t, step.bands[0], priority, "active within the first tier")
			priority, err = run(t, config, dormant)
			require.NoError(t, err)
			assert.Equal(t, step.bands[1], priority, "dormant within the second tier")
			priority, err = run(t, config, occasional)
			require.NoError(t, err)
			assert.Equal(t, step.bands[2], priority, "a recency read off a JSON key lands in the same band")
			priority, err = run(t, config, archive)
			require.NoError(t, err)
			assert.Equal(t, step.bands[3], priority, "a contact with no timestamp lands in the last band")
		})
	}

	t.Run("a step whose stored recency setting cannot be read queues nothing", func(t *testing.T) {
		_, err := run(t, map[string]interface{}{
			"template_id":      "tpl123",
			"recency_priority": map[string]interface{}{"fields": []interface{}{"not_a_field"}, "tiers_days": []interface{}{180}},
		}, active)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "recency_priority")
	})
}

func TestParseEmailNodeConfig_Priority(t *testing.T) {
	c, err := parseEmailNodeConfig(map[string]interface{}{"template_id": "tpl123", "priority": "high"})
	require.NoError(t, err)
	assert.Equal(t, domain.EmailNodePriorityHigh, c.Priority)

	c, err = parseEmailNodeConfig(map[string]interface{}{"template_id": "tpl123"})
	require.NoError(t, err)
	assert.Empty(t, c.Priority)

	_, err = parseEmailNodeConfig(map[string]interface{}{"template_id": "tpl123", "priority": 1})
	assert.Error(t, err, "a number cannot be read as a priority")
}

// The email a flow queues says whether it goes to unsubscribed people on purpose: a template
// that is not marketing or blog does, and the worker's last look at the list leaves it alone.
func TestEmailNodeExecutor_Execute_SetsIgnoresOptOutByCategory(t *testing.T) {
	for _, tc := range []struct {
		category string
		want     bool
	}{
		{"marketing", false},
		{"blog", false},
		{"transactional", true},
		{"welcome", true},
		{"opt_in", true},
		{"other", true},
		{"", true},
	} {
		t.Run("category "+tc.category, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
			mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
			mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
			mockListRepo := mocks.NewMockListRepository(ctrl)
			mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
			mockLogger := setupMockLoggerForNodeExecutor(ctrl)
			executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

			mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), "ws1").Return(createTestWorkspaceWithEmailProvider(), nil)
			mockTemplateRepo.EXPECT().GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).Return(createTestTemplateWithCategory(tc.category), nil)
			if isSubscriptionSensitiveCategory(tc.category) {
				mockContactListRepo.EXPECT().
					GetContactListIncludingRemoved(gomock.Any(), "ws1", "recipient@example.com", "list1").
					Return(&domain.ContactList{Email: "recipient@example.com", ListID: "list1", Status: domain.ContactListStatusActive}, nil)
			}
			mockListRepo.EXPECT().GetListByID(gomock.Any(), "ws1", "list1").Return(&domain.List{ID: "list1", Name: "Test List"}, nil)

			var queued *domain.EmailQueueEntry
			mockEmailQueueRepo.EXPECT().Enqueue(gomock.Any(), "ws1", gomock.Any()).
				DoAndReturn(func(_ context.Context, _ string, entries []*domain.EmailQueueEntry) error {
					require.Len(t, entries, 1)
					queued = entries[0]
					return nil
				})

			_, err := executor.Execute(context.Background(), NodeExecutionParams{
				WorkspaceID: "ws1",
				Node: &domain.AutomationNode{
					ID:         "email_node1",
					Type:       domain.NodeTypeEmail,
					NextNodeID: strPtr("next_node"),
					Config:     map[string]interface{}{"template_id": "tpl123"},
				},
				Contact:     &domain.ContactAutomation{ID: "ca1", ContactEmail: "recipient@example.com"},
				ContactData: &domain.Contact{Email: "recipient@example.com"},
				Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
			})
			require.NoError(t, err)
			require.NotNil(t, queued)
			assert.Equal(t, tc.want, queued.Payload.IgnoresOptOut)
		})
	}
}
