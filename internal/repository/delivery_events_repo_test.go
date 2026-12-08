package repository

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMessageHistoryRepository_FindRecentMessagesSentTo(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	ws := "ws-1"
	notAfter := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	t.Run("returns the window's messages newest first", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
		rows := sqlmock.NewRows([]string{"id", "contact_email", "sent_at", "smtp_message_id"}).
			AddRow("msg-new", "player@example.com", notAfter.Add(-time.Hour), nil).
			AddRow("msg-old", "player@example.com", notAfter.Add(-30*time.Hour), "x@kanga.example")
		mock.ExpectQuery(`SELECT id, contact_email, sent_at, smtp_message_id FROM message_history`).
			WithArgs("player@example.com", "DELETED_EMAIL", notAfter, notAfter.Add(-72*time.Hour), 50).
			WillReturnRows(rows)

		messages, err := repo.FindRecentMessagesSentTo(ctx, ws, "player@example.com", notAfter, 72*time.Hour, 50)
		require.NoError(t, err)
		require.Len(t, messages, 2)
		assert.Equal(t, "msg-new", messages[0].ID)
		assert.Nil(t, messages[0].SMTPMessageID)
		assert.Equal(t, "msg-old", messages[1].ID)
		require.NotNil(t, messages[1].SMTPMessageID)
		assert.Equal(t, "x@kanga.example", *messages[1].SMTPMessageID)
	})

	t.Run("compares the address case-insensitively", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
		mock.ExpectQuery(`lower\(contact_email\) = lower\(\$1\)`).
			WithArgs("Player@Example.com", "DELETED_EMAIL", notAfter, notAfter.Add(-72*time.Hour), 50).
			WillReturnRows(sqlmock.NewRows([]string{"id", "contact_email", "sent_at", "smtp_message_id"}))

		messages, err := repo.FindRecentMessagesSentTo(ctx, ws, "Player@Example.com", notAfter, 72*time.Hour, 50)
		require.NoError(t, err)
		assert.Empty(t, messages)
	})
}

func TestInboundWebhookEventRepository_GetEventsByIDs(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	db, mock, err := sqlmock.New(sqlmock.ValueConverterOption(StringArrayConverter{}))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)
	ctx := context.Background()
	ws := "ws-1"

	ids := []string{"a", "b", "c"}
	at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
	// The marker the ingest reads back lives in the payload, not a column.
	mock.ExpectQuery(`FROM inbound_webhook_events WHERE id = ANY\(\$1\)`).
		WithArgs(`{"a","b","c"}`).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "type", "source", "integration_id", "recipient_email", "message_id", "timestamp",
			"raw_payload", "bounce_type", "bounce_category", "bounce_diagnostic", "complaint_feedback_type",
		}).AddRow("b", "delivered", "unione", "delivery-events", "player@example.com", "msg-1",
			at, `{"effects_applied": true}`, nil, nil, nil, nil))

	existing, err := repo.GetEventsByIDs(ctx, ws, ids)
	require.NoError(t, err)
	require.Len(t, existing, 1)
	event := existing["b"]
	require.NotNil(t, event)
	assert.Equal(t, domain.EmailEventDelivered, event.Type)
	assert.Equal(t, domain.WebhookSource("unione"), event.Source)
	require.NotNil(t, event.MessageID)
	assert.Equal(t, "msg-1", *event.MessageID)
	assert.Equal(t, `{"effects_applied": true}`, event.RawPayload)
}

func TestInboundWebhookEventRepository_StoreEventsReturningInserted(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)
	ctx := context.Background()
	ws := "ws-1"

	messageID := "msg-1"
	events := []*domain.InboundWebhookEvent{
		domain.NewInboundWebhookEvent("a", domain.EmailEventDelivered, "unione", "delivery-events",
			"player@example.com", &messageID, time.Now().UTC(), `{}`),
		domain.NewInboundWebhookEvent("b", domain.EmailEventBounce, "unione", "delivery-events",
			"other@example.com", &messageID, time.Now().UTC(), `{}`),
	}

	// Only the first row comes back: the second conflicted, so its effects must
	// not be applied by the caller that lost the race.
	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
	mock.ExpectQuery(`ON CONFLICT DO NOTHING RETURNING id`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("a"))

	inserted, err := repo.StoreEventsReturningInserted(ctx, ws, events)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"a": true}, inserted)
}

func TestInboundWebhookEventRepository_MarkDeliveryEventEffectsApplied(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	db, mock, err := sqlmock.New(sqlmock.ValueConverterOption(StringArrayConverter{}))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)
	ctx := context.Background()
	ws := "ws-1"

	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
	mock.ExpectExec(`jsonb_set\(raw_payload::jsonb, '\{effects_applied\}', 'true'::jsonb, true\)`).
		WithArgs(`{"a","b"}`).
		WillReturnResult(sqlmock.NewResult(0, 2))

	err = repo.MarkDeliveryEventEffectsApplied(ctx, ws, []string{"a", "b"})
	require.NoError(t, err)
}

func TestDeliverabilityRepository_DailyStats(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	db, mock, err := sqlmock.New(sqlmock.ValueConverterOption(StringArrayConverter{}))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewDeliverabilityRepository(mockWorkspaceRepo)

	ctx := context.Background()
	ws := "ws-1"
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)

	// sent/delivered/hard/complaint from message_history by UTC send date, soft
	// bounces from the bounce events of messages that never hard-bounced.
	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
	rows := sqlmock.NewRows([]string{"day", "sent", "delivered", "bounce_hard", "bounce_soft", "complaint"}).
		AddRow("2026-12-07", 100, 90, 5, 3, 2)
	mock.ExpectQuery(`WITH days AS`).
		WithArgs(from, to).
		WillReturnRows(rows)

	days, err := repo.DailyStats(ctx, ws, domain.DeliverabilityStatsParams{From: from, To: to})
	require.NoError(t, err)
	require.Len(t, days, 1)
	assert.Equal(t, domain.DeliverabilityDay{
		Date: "2026-12-07", Sent: 100, Delivered: 90, BounceHard: 5, BounceSoft: 3, Complaint: 2,
	}, days[0])
}

func TestDeliverabilityRepository_TopBounceReasons(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	db, mock, err := sqlmock.New(sqlmock.ValueConverterOption(StringArrayConverter{}))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewDeliverabilityRepository(mockWorkspaceRepo)

	ctx := context.Background()
	ws := "ws-1"
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)

	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
	rows := sqlmock.NewRows([]string{"reason", "count"}).
		AddRow("5.1.1 mailbox not found", 12).
		AddRow("unknown", 3)
	// The range is [from, to+1d): the last day's events belong to it whole.
	mock.ExpectQuery(`SELECT COALESCE\(NULLIF\(trim\(e\.bounce_diagnostic\), ''\), 'unknown'\)`).
		WithArgs(from, to.AddDate(0, 0, 1), 10).
		WillReturnRows(rows)

	reasons, err := repo.TopBounceReasons(ctx, ws, domain.DeliverabilityStatsParams{From: from, To: to}, 10)
	require.NoError(t, err)
	assert.Equal(t, []domain.BounceReasonCount{
		{Reason: "5.1.1 mailbox not found", Count: 12},
		{Reason: "unknown", Count: 3},
	}, reasons)
}

func TestDeliverabilityRepository_ListSuppressed(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	db, mock, err := sqlmock.New(sqlmock.ValueConverterOption(StringArrayConverter{}))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewDeliverabilityRepository(mockWorkspaceRepo)

	ctx := context.Background()
	ws := "ws-1"
	suppressedAt := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)

	t.Run("lists bounced and complained rows with the recorded reason", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
		rows := sqlmock.NewRows([]string{"email", "list_id", "name", "status", "updated_at", "reason"}).
			AddRow("player@example.com", "l1", "VIPs", "bounced", suppressedAt, "hardbounce unione 5.1.1 mailbox not found")
		mock.ExpectQuery(`FROM contact_lists cl`).
			WithArgs(`{"bounced","complained"}`, 21).
			WillReturnRows(rows)

		result, err := repo.ListSuppressed(ctx, ws, domain.SuppressedListParams{Status: "suppressed", Limit: 20})
		require.NoError(t, err)
		require.Len(t, result.Contacts, 1)
		contact := result.Contacts[0]
		assert.Equal(t, "player@example.com", contact.Email)
		assert.Equal(t, "l1", contact.ListID)
		assert.Equal(t, "VIPs", contact.ListName)
		assert.Equal(t, "bounced", contact.Status)
		assert.Equal(t, "hardbounce unione 5.1.1 mailbox not found", contact.Reason)
		require.NotNil(t, contact.Date)
		assert.Equal(t, suppressedAt, *contact.Date)
		assert.False(t, result.HasMore)
	})

	t.Run("the unsubscribed tab reads the unsubscribed rows", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
		mock.ExpectQuery(`cl\.status = ANY\(\$1\)`).
			WithArgs(`{"unsubscribed"}`, 21).
			WillReturnRows(sqlmock.NewRows([]string{"email", "list_id", "name", "status", "updated_at", "reason"}).
				AddRow("player@example.com", "l1", nil, "unsubscribed", suppressedAt, nil))

		result, err := repo.ListSuppressed(ctx, ws, domain.SuppressedListParams{Status: "unsubscribed", Limit: 20})
		require.NoError(t, err)
		require.Len(t, result.Contacts, 1)
		assert.Equal(t, "unsubscribed", result.Contacts[0].Status)
		assert.Empty(t, result.Contacts[0].ListName)
		assert.Empty(t, result.Contacts[0].Reason)
	})

	t.Run("search filters by address and a page past the cursor follows it", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
		mock.ExpectQuery(`cl\.email ILIKE \$2`).
			WithArgs(`{"bounced","complained"}`, "%kanga%", 21).
			WillReturnRows(sqlmock.NewRows([]string{"email", "list_id", "name", "status", "updated_at", "reason"}))

		result, err := repo.ListSuppressed(ctx, ws, domain.SuppressedListParams{Status: "suppressed", Search: "kanga", Limit: 20})
		require.NoError(t, err)
		assert.Empty(t, result.Contacts)
	})
}
