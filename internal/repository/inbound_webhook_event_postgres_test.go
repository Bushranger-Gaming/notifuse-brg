package repository

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInboundWebhookEventRepository_ListEvents(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	workspaceID := "ws-123"
	now := time.Now().UTC()

	// Set up the workspace connection expectation
	mockWorkspaceRepo.EXPECT().
		GetConnection(gomock.Any(), workspaceID).
		Return(db, nil)

	// Test with various filter parameters
	params := domain.InboundWebhookEventListParams{
		Limit:          10,
		EventType:      domain.EmailEventBounce,
		RecipientEmail: "test@example.com",
		MessageID:      "msg-123",
	}

	// Set up rows for the SQL query result
	rows := sqlmock.NewRows([]string{
		"id", "type", "source", "integration_id", "recipient_email",
		"message_id", "timestamp", "raw_payload",
		"bounce_type", "bounce_category", "bounce_diagnostic", "complaint_feedback_type",
		"created_at",
	}).
		AddRow(
			"evt-1", domain.EmailEventBounce, domain.WebhookSourceSES, "integration-1", "test@example.com",
			"msg-1", now, `{"key": "value1"}`,
			"hard", "unknown", "550 user unknown", "", now,
		).
		AddRow(
			"evt-2", domain.EmailEventBounce, domain.WebhookSourceSES, "integration-2", "test@example.com",
			"msg-2", now, `{"key": "value2"}`,
			"soft", "mailbox_full", "452 mailbox full", "", now,
		)

	// Expect a SQL query with filters
	mock.ExpectQuery(`SELECT .+ FROM inbound_webhook_events WHERE`).
		WillReturnRows(rows)

	// Call the method
	result, err := repo.ListEvents(ctx, workspaceID, params)
	assert.NoError(t, err)
	assert.NotNil(t, result)
	assert.Len(t, result.Events, 2)
	assert.Equal(t, "evt-1", result.Events[0].ID)
	assert.Equal(t, "evt-2", result.Events[1].ID)
	assert.Equal(t, "hard", result.Events[0].BounceType)
	assert.Equal(t, "soft", result.Events[1].BounceType)

	// Verify all expectations were met
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestInboundWebhookEventRepository_ListEvents_WithCursor(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	workspaceID := "ws-123"
	now := time.Now().UTC()

	// Create a valid cursor (base64 encoded "timestamp~id")
	cursor := "MjAyMy0xMS0xMFQxMjozNDo1NiswMDowMH5ldnQtcHJldmlvdXM=" // Example base64 encoded cursor

	// Set up the workspace connection expectation
	mockWorkspaceRepo.EXPECT().
		GetConnection(gomock.Any(), workspaceID).
		Return(db, nil)

	// Test with cursor parameter
	params := domain.InboundWebhookEventListParams{
		Limit:  10,
		Cursor: cursor,
	}

	// Set up rows for the SQL query result
	rows := sqlmock.NewRows([]string{
		"id", "type", "source", "integration_id", "recipient_email",
		"message_id", "timestamp", "raw_payload",
		"bounce_type", "bounce_category", "bounce_diagnostic", "complaint_feedback_type",
		"created_at",
	}).
		AddRow(
			"evt-3", domain.EmailEventDelivered, domain.WebhookSourceSES, "integration-3", "test3@example.com",
			"msg-3", now, `{"key": "value3"}`,
			"", "", "", "", now,
		).
		AddRow(
			"evt-4", domain.EmailEventDelivered, domain.WebhookSourceSES, "integration-4", "test4@example.com",
			"msg-4", now, `{"key": "value4"}`,
			"", "", "", "", now,
		).
		AddRow(
			"evt-5", domain.EmailEventDelivered, domain.WebhookSourceSES, "integration-5", "test5@example.com",
			"msg-5", now, `{"key": "value5"}`,
			"", "", "", "", now,
		)

	// Expect a SQL query with cursor condition
	mock.ExpectQuery(`SELECT .+ FROM inbound_webhook_events WHERE`).
		WillReturnRows(rows)

	// Call the method
	result, err := repo.ListEvents(ctx, workspaceID, params)
	assert.NoError(t, err)
	assert.NotNil(t, result)
	assert.Len(t, result.Events, 3)
	assert.False(t, result.HasMore) // With 3 results and limit 10, HasMore should be false

	// Verify all expectations were met
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestInboundWebhookEventRepository_ListEvents_InvalidCursor(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)

	ctx := context.Background()
	workspaceID := "ws-123"

	// Test cases for invalid cursors
	testCases := []struct {
		name   string
		cursor string
	}{
		{
			name:   "Invalid base64",
			cursor: "not-base64!",
		},
		{
			name:   "Invalid format",
			cursor: "aW52YWxpZC1mb3JtYXQ=", // base64 of "invalid-format"
		},
		{
			name:   "Invalid timestamp",
			cursor: "bm90LWEtdGltZXN0YW1wfmV2dC0xMjM=", // base64 of "not-a-timestamp~evt-123"
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			params := domain.InboundWebhookEventListParams{
				Limit:  10,
				Cursor: tc.cursor,
			}

			// Set up the workspace connection expectation for each test case
			mockWorkspaceRepo.EXPECT().
				GetConnection(gomock.Any(), workspaceID).
				Return(nil, errors.New("connection error"))

			_, err := repo.ListEvents(ctx, workspaceID, params)
			assert.Error(t, err)
		})
	}
}

func TestInboundWebhookEventRepository_ListEvents_Error(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)

	ctx := context.Background()
	workspaceID := "ws-123"
	params := domain.InboundWebhookEventListParams{Limit: 10}

	// Test case 1: Database connection error
	mockWorkspaceRepo.EXPECT().
		GetConnection(gomock.Any(), workspaceID).
		Return(nil, errors.New("connection error"))

	result, err := repo.ListEvents(ctx, workspaceID, params)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get workspace connection")
	assert.Nil(t, result)

	// Test case 2: SQL execution error
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mockWorkspaceRepo.EXPECT().
		GetConnection(gomock.Any(), workspaceID).
		Return(db, nil)

	mock.ExpectQuery("SELECT").
		WillReturnError(errors.New("database error"))

	result, err = repo.ListEvents(ctx, workspaceID, params)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to query inbound webhook events")
	assert.Nil(t, result)

	// Test case 3: Scan error
	mockWorkspaceRepo.EXPECT().
		GetConnection(gomock.Any(), workspaceID).
		Return(db, nil)

	rows := sqlmock.NewRows([]string{"id"}). // Deliberately wrong number of columns
							AddRow("evt-1")

	mock.ExpectQuery("SELECT").
		WillReturnRows(rows)

	result, err = repo.ListEvents(ctx, workspaceID, params)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to scan inbound webhook event row")
	assert.Nil(t, result)
}

func TestInboundWebhookEventRepository_StoreEvents(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	workspaceID := "ws-123"
	now := time.Now().UTC()

	// Create a batch of events
	msg1 := "msg-1"
	msg2 := "msg-2"
	events := []*domain.InboundWebhookEvent{
		{
			ID:                    "evt-1",
			Type:                  domain.EmailEventBounce,
			Source:                domain.WebhookSourceSES,
			IntegrationID:         "integration-1",
			RecipientEmail:        "test1@example.com",
			MessageID:             &msg1,
			Timestamp:             now,
			RawPayload:            `{"key": "value1"}`,
			BounceType:            "hard",
			BounceCategory:        "unknown",
			BounceDiagnostic:      "550 user unknown",
			ComplaintFeedbackType: "",
		},
		{
			ID:                    "evt-2",
			Type:                  domain.EmailEventDelivered,
			Source:                domain.WebhookSourceSES,
			IntegrationID:         "integration-1",
			RecipientEmail:        "test2@example.com",
			MessageID:             &msg2,
			Timestamp:             now,
			RawPayload:            `{"key": "value2"}`,
			BounceType:            "",
			BounceCategory:        "",
			BounceDiagnostic:      "",
			ComplaintFeedbackType: "",
		},
	}

	t.Run("Success - Multiple Events", func(t *testing.T) {
		// Set up the workspace connection expectation
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// We're expecting a multi-value INSERT statement
		mock.ExpectExec("(?s)INSERT INTO inbound_webhook_events.*ON CONFLICT DO NOTHING").
			WithArgs(
				events[0].ID, events[0].Type, events[0].Source, events[0].IntegrationID, events[0].RecipientEmail,
				events[0].MessageID, events[0].Timestamp, events[0].RawPayload,
				events[0].BounceType, events[0].BounceCategory, events[0].BounceDiagnostic, events[0].ComplaintFeedbackType, sqlmock.AnyArg(),
				events[1].ID, events[1].Type, events[1].Source, events[1].IntegrationID, events[1].RecipientEmail,
				events[1].MessageID, events[1].Timestamp, events[1].RawPayload,
				events[1].BounceType, events[1].BounceCategory, events[1].BounceDiagnostic, events[1].ComplaintFeedbackType, sqlmock.AnyArg(),
			).
			WillReturnResult(sqlmock.NewResult(0, 2))

		// Call the method
		err := repo.StoreEvents(ctx, workspaceID, events)
		assert.NoError(t, err)

		// Verify all expectations were met
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Success - Single Event", func(t *testing.T) {
		// Create a new mock setup
		db, mock, err = sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// Set up the workspace connection expectation
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// We're expecting a single-value INSERT statement
		mock.ExpectExec("(?s)INSERT INTO inbound_webhook_events.*ON CONFLICT DO NOTHING").
			WithArgs(
				events[0].ID, events[0].Type, events[0].Source, events[0].IntegrationID, events[0].RecipientEmail,
				events[0].MessageID, events[0].Timestamp, events[0].RawPayload,
				events[0].BounceType, events[0].BounceCategory, events[0].BounceDiagnostic, events[0].ComplaintFeedbackType, sqlmock.AnyArg(),
			).
			WillReturnResult(sqlmock.NewResult(0, 1))

		// Call the method with a single event
		err := repo.StoreEvents(ctx, workspaceID, events[:1])
		assert.NoError(t, err)

		// Verify all expectations were met
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Success - Empty Events", func(t *testing.T) {
		// No database calls should occur for empty events slice
		err := repo.StoreEvents(ctx, workspaceID, []*domain.InboundWebhookEvent{})
		assert.NoError(t, err)
	})

	t.Run("Error - Connection Failure", func(t *testing.T) {
		// Set up the workspace connection to return an error
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("connection error"))

		err := repo.StoreEvents(ctx, workspaceID, events)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("Error - SQL Execution Failure", func(t *testing.T) {
		// Create a new mock setup
		db, mock, err = sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// Set up the workspace connection expectation
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Expect the SQL query but return an error
		mock.ExpectExec("(?s)INSERT INTO inbound_webhook_events.*ON CONFLICT DO NOTHING").
			WithArgs(
				events[0].ID, events[0].Type, events[0].Source, events[0].IntegrationID, events[0].RecipientEmail,
				events[0].MessageID, events[0].Timestamp, events[0].RawPayload,
				events[0].BounceType, events[0].BounceCategory, events[0].BounceDiagnostic, events[0].ComplaintFeedbackType, sqlmock.AnyArg(),
				events[1].ID, events[1].Type, events[1].Source, events[1].IntegrationID, events[1].RecipientEmail,
				events[1].MessageID, events[1].Timestamp, events[1].RawPayload,
				events[1].BounceType, events[1].BounceCategory, events[1].BounceDiagnostic, events[1].ComplaintFeedbackType, sqlmock.AnyArg(),
			).
			WillReturnError(errors.New("database error"))

		err := repo.StoreEvents(ctx, workspaceID, events)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to store inbound webhook events batch")
	})
}

// Test StoreEvent separately - the implementation that calls StoreEvents
func TestInboundWebhookEventRepository_StoreEvent(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo).(*inboundWebhookEventRepository)

	ctx := context.Background()
	workspaceID := "ws-123"
	now := time.Now().UTC()

	// Create a single event
	msgID := "msg-1"
	event := &domain.InboundWebhookEvent{
		ID:                    "evt-1",
		Type:                  domain.EmailEventBounce,
		Source:                domain.WebhookSourceSES,
		IntegrationID:         "integration-1",
		RecipientEmail:        "test1@example.com",
		MessageID:             &msgID,
		Timestamp:             now,
		RawPayload:            `{"key": "value1"}`,
		BounceType:            "hard",
		BounceCategory:        "unknown",
		BounceDiagnostic:      "550 user unknown",
		ComplaintFeedbackType: "",
	}

	t.Run("successful store", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// Set up the workspace connection expectation
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// We're expecting a single-value INSERT statement
		mock.ExpectExec("(?s)INSERT INTO inbound_webhook_events.*ON CONFLICT DO NOTHING").
			WithArgs(
				event.ID, event.Type, event.Source, event.IntegrationID, event.RecipientEmail,
				event.MessageID, event.Timestamp, event.RawPayload,
				event.BounceType, event.BounceCategory, event.BounceDiagnostic, event.ComplaintFeedbackType, sqlmock.AnyArg(),
			).
			WillReturnResult(sqlmock.NewResult(0, 1))

		// Call the StoreEvent method
		err = repo.StoreEvent(ctx, workspaceID, event)
		assert.NoError(t, err)

		// Verify all expectations were met
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("connection error", func(t *testing.T) {
		// Set up the workspace connection to return an error
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("connection error"))

		err := repo.StoreEvent(ctx, workspaceID, event)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("execution error", func(t *testing.T) {
		// Create a new mock setup
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// Set up the workspace connection expectation
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Expect the SQL query but return an error
		mock.ExpectExec("(?s)INSERT INTO inbound_webhook_events.*ON CONFLICT DO NOTHING").
			WithArgs(
				event.ID, event.Type, event.Source, event.IntegrationID, event.RecipientEmail,
				event.MessageID, event.Timestamp, event.RawPayload,
				event.BounceType, event.BounceCategory, event.BounceDiagnostic, event.ComplaintFeedbackType, sqlmock.AnyArg(),
			).
			WillReturnError(errors.New("database error"))

		err = repo.StoreEvent(ctx, workspaceID, event)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to store inbound webhook events batch")
	})
}

func TestInboundWebhookEventRepository_DeleteForEmail(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	workspaceID := "ws-123"
	email := "test@example.com"
	redactedEmail := "DELETED_EMAIL"

	t.Run("successful redaction", func(t *testing.T) {
		// Set up the workspace connection expectation
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		mock.ExpectExec(`UPDATE inbound_webhook_events SET recipient_email = \$1, raw_payload = '\{\}' WHERE recipient_email = \$2`).
			WithArgs(redactedEmail, email).
			WillReturnResult(sqlmock.NewResult(0, 3))

		err := repo.DeleteForEmail(ctx, workspaceID, email)
		assert.NoError(t, err)

		// Verify all expectations were met
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("successful redaction with no rows affected", func(t *testing.T) {
		// Create a new mock setup
		db2, mock2, err2 := sqlmock.New()
		require.NoError(t, err2)
		defer func() { _ = db2.Close() }()

		// Set up the workspace connection expectation
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db2, nil)

		mock2.ExpectExec(`UPDATE inbound_webhook_events SET recipient_email = \$1, raw_payload = '\{\}' WHERE recipient_email = \$2`).
			WithArgs(redactedEmail, email).
			WillReturnResult(sqlmock.NewResult(0, 0))

		err := repo.DeleteForEmail(ctx, workspaceID, email)
		assert.NoError(t, err)

		// Verify all expectations were met
		assert.NoError(t, mock2.ExpectationsWereMet())
	})

	t.Run("workspace connection error", func(t *testing.T) {
		// Set up the workspace connection to return an error
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("connection error"))

		err := repo.DeleteForEmail(ctx, workspaceID, email)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("execution error", func(t *testing.T) {
		// Create a new mock setup
		db3, mock3, err3 := sqlmock.New()
		require.NoError(t, err3)
		defer func() { _ = db3.Close() }()

		// Set up the workspace connection expectation
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db3, nil)

		mock3.ExpectExec(`UPDATE inbound_webhook_events SET recipient_email = \$1, raw_payload = '\{\}' WHERE recipient_email = \$2`).
			WithArgs(redactedEmail, email).
			WillReturnError(errors.New("execution error"))

		err := repo.DeleteForEmail(ctx, workspaceID, email)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to redact email in inbound webhook events")
	})

	t.Run("rows affected error", func(t *testing.T) {
		// Create a new mock setup
		db4, mock4, err4 := sqlmock.New()
		require.NoError(t, err4)
		defer func() { _ = db4.Close() }()

		// Set up the workspace connection expectation
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db4, nil)

		mock4.ExpectExec(`UPDATE inbound_webhook_events SET recipient_email = \$1, raw_payload = '\{\}' WHERE recipient_email = \$2`).
			WithArgs(redactedEmail, email).
			WillReturnResult(sqlmock.NewErrorResult(errors.New("rows affected error")))

		err := repo.DeleteForEmail(ctx, workspaceID, email)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to get affected rows")
	})
}

// countColumns is the shape of one row the count query answers: the recipient, the
// stored bounce's own fields, the source and integration_id the provider kind is resolved
// from, and the number of events carrying that distinct reason.
var countColumns = []string{"recipient_email", "bounce_type", "bounce_category", "bounce_diagnostic", "source", "integration_id", "count"}

func TestCountConsecutiveSoftBounces_NoPriorDelivery(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	workspaceID := "ws-123"
	emails := []string{"a@example.com"}

	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)

	// Three stored bounces of one distinct reason; the query groups them into one row
	// and the count multiplies the classifier's single ruling by the three events.
	rows := sqlmock.NewRows(countColumns).
		AddRow("a@example.com", "Transient", "General", "421 temporary", "ses", "int1", 3)

	// No prior delivery row exists in message_history → LEFT JOIN yields NULL ts
	// → window is the full event history (timestamp > epoch).
	mock.ExpectQuery(`WITH last_delivery .* FROM inbound_webhook_events e\s+JOIN message_history mh .* LEFT JOIN last_delivery d`).
		WillReturnRows(rows)

	got, err := repo.CountConsecutiveSoftBounces(ctx, workspaceID, emails, 0)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"a@example.com": 3}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestCountConsecutiveSoftBounces_WithDelivery(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	workspaceID := "ws-123"
	emails := []string{"a@example.com"}

	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)

	// Single call, returns only the bounces recorded after the last delivery.
	rows := sqlmock.NewRows(countColumns).
		AddRow("a@example.com", "Transient", "General", "421 temporary", "ses", "int1", 2)

	mock.ExpectQuery(`WITH last_delivery .* e\.timestamp > COALESCE\(d\.ts, 'epoch'::timestamptz\)`).
		WillReturnRows(rows)

	got, err := repo.CountConsecutiveSoftBounces(ctx, workspaceID, emails, 0)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"a@example.com": 2}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestCountConsecutiveSoftBounces_BatchEmails(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	workspaceID := "ws-123"
	emails := []string{"a@example.com", "b@example.com", "c@example.com"}

	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)

	// One round-trip; one row per distinct reason. "c" never bounced so it isn't in the result.
	rows := sqlmock.NewRows(countColumns).
		AddRow("a@example.com", "Transient", "General", "421 temporary", "ses", "int1", 1).
		AddRow("b@example.com", "Transient", "General", "421 temporary", "ses", "int1", 5)

	mock.ExpectQuery(`WITH last_delivery`).WillReturnRows(rows)

	got, err := repo.CountConsecutiveSoftBounces(ctx, workspaceID, emails, 0)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"a@example.com": 1, "b@example.com": 5}, got)
	_, hasC := got["c@example.com"]
	assert.False(t, hasC, "emails with zero bounces should not appear in the result")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestCountConsecutiveSoftBounces_NoSQLSubtypeList pins that the query keeps no hand-kept
// list of ignored bounce subtypes: the message-level rejections the classifier ignores
// (SES's MessageTooLarge family, Postmark's MessageContent/RuleBlocked) are filtered in Go,
// by the classifier itself, so a subtype the SQL list never heard of cannot slip through.
// We can't introspect what postgres would do, but we can pin the query text so a future
// refactor that reintroduces a list is caught.
func TestCountConsecutiveSoftBounces_NoSQLSubtypeList(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	workspaceID := "ws-123"
	emails := []string{"a@example.com"}

	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)

	rows := sqlmock.NewRows(countColumns)

	// The WHERE clause runs straight from the type filter to the delivery reset — any
	// subtype list wedged between them breaks the match — and the groups are the six
	// columns the classifier's input is built from, the integration_id with them because
	// the source alone cannot say which provider kind a row is judged as.
	mock.ExpectQuery(`AND e\.type = 'bounce'\s+AND e\.timestamp > COALESCE\(d\.ts, 'epoch'::timestamptz\)\s+AND \(\$2::int <= 0 OR e\.timestamp > now\(\) - make_interval\(days => \$2::int\)\)\s+GROUP BY e\.recipient_email, e\.bounce_type, e\.bounce_category, e\.bounce_diagnostic, e\.source, e\.integration_id`).
		WillReturnRows(rows)

	got, err := repo.CountConsecutiveSoftBounces(ctx, workspaceID, emails, 0)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestCountConsecutiveSoftBounces_OnlyCountsBouncesOfEmailsSentToTheAddress(t *testing.T) {
	// A stored bounce counts only when it names an email sent to that address. Pins the
	// query text; the behaviour is proven against Postgres in tests/integration.
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), "ws-123").Return(db, nil)

	mock.ExpectQuery(`FROM inbound_webhook_events e\s+JOIN message_history mh ON mh\.id = e\.message_id AND mh\.contact_email = e\.recipient_email\s+LEFT JOIN last_delivery d`).
		WillReturnRows(sqlmock.NewRows(countColumns))

	got, err := repo.CountConsecutiveSoftBounces(context.Background(), "ws-123", []string{"a@example.com"}, 0)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestCountConsecutiveSoftBounces_CountsOnlySuppressingBounces pins the Go-side half of the
// count: of the bounce events the query returns, only those classified SoftCount whose stored
// reason suppresses are counted — a sender-side rejection, a content rejection and a hard
// verdict never are, whatever their number — so a valid address cannot be pushed over the
// threshold by rejections that are not about its mailbox, nor by bounces the hard path owns.
func TestCountConsecutiveSoftBounces_CountsOnlySuppressingBounces(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	workspaceID := "ws-123"
	emails := []string{"a@example.com"}

	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)

	rows := sqlmock.NewRows(countColumns).
		// Three content rejections: the filter judged the mail, not the mailbox.
		AddRow("a@example.com", "hardbounce", "gmail", "550 5.7.1 This message was blocked because its content is likely unsolicited mail", "ses", "int1", 3).
		// Two sender-side rejections: the recipient refused the sender.
		AddRow("a@example.com", "hardbounce", "smtp", "554 5.7.1 Service unavailable; client host [192.0.2.7] blocked using zen.spamhaus.example", "ses", "int1", 1).
		AddRow("a@example.com", "hardbounce", "bird", "550 5.7.26 Unauthenticated email from domain example.com. This message does not pass our DMARC requirements", "ses", "int1", 1).
		// Two hard verdicts whose reasons suppress: a hard bounce is the hard path's
		// business, never a count toward the soft threshold.
		AddRow("a@example.com", "Permanent", "General", "550 5.1.1 user unknown", "ses", "int1", 2).
		// Two genuine soft bounces of the address itself.
		AddRow("a@example.com", "Transient", "General", "421 temporary", "ses", "int1", 2)

	mock.ExpectQuery(`WITH last_delivery`).WillReturnRows(rows)

	got, err := repo.CountConsecutiveSoftBounces(ctx, workspaceID, emails, 0)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"a@example.com": 2}, got, "only the two soft bounces of the address count")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestCountConsecutiveSoftBounces_JudgesAnIngestedSesBounceAsSMTP pins the ses overlap:
// "ses" is both the built-in SES webhook's source and a delivery-events sync provider, and
// the sync stores its rows under the provider's own name with its ingest's hardbounce/
// softbounce typing. A row whose integration_id is delivery-events must be judged as SMTP
// whatever its source says — otherwise an ingested ses hard bounce reads as the SES
// webhook's Transient (the SES kind has no word for hardbounce, so it falls to the safe
// SoftCount default) and pushes a dead address into the soft count.
func TestCountConsecutiveSoftBounces_JudgesAnIngestedSesBounceAsSMTP(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	workspaceID := "ws-123"
	emails := []string{"a@example.com"}

	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)

	rows := sqlmock.NewRows(countColumns).
		// Three bounces the sync ingested from ses as hardbounce: judged as SMTP, a hard
		// verdict is the hard path's business and never counts toward the soft threshold.
		AddRow("a@example.com", "hardbounce", "ses", "550 5.1.1 user unknown", "ses", domain.WebhookIntegrationDeliveryEvents, 3).
		// Two bounces the sync ingested from ses as softbounce: judged as SMTP they are
		// SoftCount and suppress, exactly as the webhook's Transient rows do.
		AddRow("a@example.com", "softbounce", "ses", "421 temporary", "ses", domain.WebhookIntegrationDeliveryEvents, 2)

	mock.ExpectQuery(`WITH last_delivery`).WillReturnRows(rows)

	got, err := repo.CountConsecutiveSoftBounces(ctx, workspaceID, emails, 0)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"a@example.com": 2}, got, "the ingested hard bounce never counts toward the soft threshold; the two ingested soft bounces do")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestCountConsecutiveSoftBounces_IgnoresPostmarkMessageLevelRejections pins the drift the
// hand-kept SQL subtype list had: Postmark stores its Type in both bounce_type and
// bounce_category, and its message-level rejections (MessageContent, RuleBlocked) are the
// classifier's SoftIgnore — the count must read that from the classifier, with the Postmark
// provider kind the event's source maps to, not from a list of SES subtypes.
func TestCountConsecutiveSoftBounces_IgnoresPostmarkMessageLevelRejections(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	workspaceID := "ws-123"
	emails := []string{"a@example.com"}

	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)

	rows := sqlmock.NewRows(countColumns).
		AddRow("a@example.com", "HardBounce", "HardBounce", "", "postmark", "int1", 1).
		AddRow("a@example.com", "MessageContent", "MessageContent", "The message content was rejected", "postmark", "int1", 2).
		AddRow("a@example.com", "RuleBlocked", "RuleBlocked", "A local mail rule blocked the message", "postmark", "int1", 1).
		AddRow("a@example.com", "SoftBounce", "SoftBounce", "The receive server was down", "postmark", "int1", 2)

	mock.ExpectQuery(`WITH last_delivery`).WillReturnRows(rows)

	got, err := repo.CountConsecutiveSoftBounces(ctx, workspaceID, emails, 0)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"a@example.com": 2}, got, "a hard verdict and the message-level rejections do not count; the two soft bounces do")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestCountConsecutiveSoftBounces_CountsALegacyRowWithNoBounceFields states how a bounce
// stored before the bounce columns existed counts: its empty fields classify as SoftCount
// (the classifier's safe default) and its empty reason as unknown — suppressing — so it
// counts, exactly as it did when the count read only the reason.
func TestCountConsecutiveSoftBounces_CountsALegacyRowWithNoBounceFields(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	workspaceID := "ws-123"
	emails := []string{"a@example.com"}

	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)

	rows := sqlmock.NewRows(countColumns).
		AddRow("a@example.com", "", "", "", "ses", "int1", 2)

	mock.ExpectQuery(`WITH last_delivery`).WillReturnRows(rows)

	got, err := repo.CountConsecutiveSoftBounces(ctx, workspaceID, emails, 0)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"a@example.com": 2}, got, "unknown -> suppressing -> counts")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestCountConsecutiveSoftBounces_EmptyEmailsShortCircuits(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)

	// No GetConnection expectation — we must not even hit the DB.
	got, err := repo.CountConsecutiveSoftBounces(context.Background(), "ws-123", nil, 0)
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestCountConsecutiveSoftBounces_WorkspaceConnectionError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)

	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), "ws-123").Return(nil, errors.New("boom"))

	_, err := repo.CountConsecutiveSoftBounces(context.Background(), "ws-123", []string{"a@example.com"}, 0)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get workspace connection")
}

// TestInboundWebhookEventRepository_ListEvents_CursorSubSecondPrecision guards the
// webhook events log against the same truncation as the broadcast log: providers
// deliver events in bursts that land inside one wall-clock second, so the emitted
// cursor must keep the sub-second part of the timestamp.
func TestInboundWebhookEventRepository_ListEvents_CursorSubSecondPrecision(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	workspaceID := "ws-123"

	first := time.Date(2026, 8, 6, 20, 53, 20, 903753000, time.UTC)
	second := time.Date(2026, 8, 6, 20, 53, 20, 760394000, time.UTC)

	mockWorkspaceRepo.EXPECT().
		GetConnection(gomock.Any(), workspaceID).
		Return(db, nil)

	rows := sqlmock.NewRows([]string{
		"id", "type", "source", "integration_id", "recipient_email",
		"message_id", "timestamp", "raw_payload",
		"bounce_type", "bounce_category", "bounce_diagnostic", "complaint_feedback_type",
		"created_at",
	}).
		AddRow("evt-a", domain.EmailEventDelivered, domain.WebhookSourceSES, "integration-1", "a@example.com",
			"msg-a", first, `{"key": "a"}`, "", "", "", "", first).
		AddRow("evt-b", domain.EmailEventDelivered, domain.WebhookSourceSES, "integration-1", "b@example.com",
			"msg-b", second, `{"key": "b"}`, "", "", "", "", second)

	mock.ExpectQuery(`SELECT .+ FROM inbound_webhook_events`).
		WillReturnRows(rows)

	result, err := repo.ListEvents(ctx, workspaceID, domain.InboundWebhookEventListParams{Limit: 1})
	require.NoError(t, err)
	require.Len(t, result.Events, 1)
	require.True(t, result.HasMore)
	require.NotEmpty(t, result.NextCursor)

	decoded, err := base64.StdEncoding.DecodeString(result.NextCursor)
	require.NoError(t, err)
	parts := strings.Split(string(decoded), "~")
	require.Len(t, parts, 2)
	assert.Equal(t, "evt-a", parts[1])

	cursorTime, err := time.Parse(time.RFC3339Nano, parts[0])
	require.NoError(t, err)
	assert.True(t, cursorTime.Equal(first),
		"cursor must preserve sub-second precision: encoded %q, want %s", parts[0], first.Format(time.RFC3339Nano))
	assert.True(t, second.Before(cursorTime),
		"event at %s would be skipped by the next page's WHERE timestamp < %s",
		second.Format(time.RFC3339Nano), cursorTime.Format(time.RFC3339Nano))
}
