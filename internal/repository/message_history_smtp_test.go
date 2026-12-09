package repository

import (
	"context"
	"time"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

func TestMessageHistoryRepository_GetBySMTPMessageID(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	ws := "ws-1"

	t.Run("found", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
		rows := sqlmock.NewRows([]string{"id", "contact_email", "automation_id"}).
			AddRow("m1", "jane@x.com", "auto-1")
		mock.ExpectQuery("SELECT id, contact_email, automation_id FROM message_history").
			WithArgs("orig@x.com").
			WillReturnRows(rows)

		m, err := repo.GetBySMTPMessageID(ctx, ws, "orig@x.com")
		require.NoError(t, err)
		require.NotNil(t, m)
		assert.Equal(t, "m1", m.ID)
		assert.Equal(t, "jane@x.com", m.ContactEmail)
		require.NotNil(t, m.AutomationID)
		assert.Equal(t, "auto-1", *m.AutomationID)
	})

	t.Run("not found returns nil", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
		mock.ExpectQuery("SELECT id, contact_email, automation_id FROM message_history").
			WithArgs("missing@x.com").
			WillReturnRows(sqlmock.NewRows([]string{"id", "contact_email", "automation_id"}))

		m, err := repo.GetBySMTPMessageID(ctx, ws, "missing@x.com")
		require.NoError(t, err)
		assert.Nil(t, m)
	})
}

// TestMessageHistoryRepository_ListMessages_ScansSMTPMessageID pins that the value a
// send stored in smtp_message_id (set on every SMTP send, so a Postal bounce webhook
// reporting the Message-ID header matches the exact send) survives the read path
// too: ListMessages selects and scans the column, and a NULL leaves it nil.
func TestMessageHistoryRepository_ListMessages_ScansSMTPMessageID(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	ws := "ws-1"

	t.Run("a stored value is scanned back", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at", "smtp_message_id", "opens_tracked", "clicks_tracked",
		}).AddRow("msg-1", nil, "jane@x.com", nil, nil, nil, nil, "tpl-1", 1,
			"email", nil, []byte(`{}`), nil, []byte("[]"), time.Now(), nil,
			nil, nil, nil, nil, nil,
			nil, time.Now(), time.Now(), "kanga_3f2b8a4e@example.com", nil, nil)

		mock.ExpectQuery("SELECT .+ FROM message_history").
			WillReturnRows(rows)

		messages, _, err := repo.ListMessages(ctx, ws, testSecretKey, domain.MessageListParams{Limit: 10})
		require.NoError(t, err)
		require.Len(t, messages, 1)
		require.NotNil(t, messages[0].SMTPMessageID)
		assert.Equal(t, "kanga_3f2b8a4e@example.com", *messages[0].SMTPMessageID)
	})

	t.Run("a NULL stays nil", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at", "smtp_message_id", "opens_tracked", "clicks_tracked",
		}).AddRow("msg-2", nil, "jane@x.com", nil, nil, nil, nil, "tpl-1", 1,
			"email", nil, []byte(`{}`), nil, []byte("[]"), time.Now(), nil,
			nil, nil, nil, nil, nil,
			nil, time.Now(), time.Now(), nil, nil, nil)

		mock.ExpectQuery("SELECT .+ FROM message_history").
			WillReturnRows(rows)

		messages, _, err := repo.ListMessages(ctx, ws, testSecretKey, domain.MessageListParams{Limit: 10})
		require.NoError(t, err)
		require.Len(t, messages, 1)
		assert.Nil(t, messages[0].SMTPMessageID)
	})
}
