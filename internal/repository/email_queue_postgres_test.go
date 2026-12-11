package repository

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewEmailQueueRepository(t *testing.T) {
	repo := NewEmailQueueRepository(nil)
	require.NotNil(t, repo)
}

func TestNewEmailQueueRepositoryWithDB(t *testing.T) {
	db, _, cleanup := testutil.SetupMockDB(t)
	defer cleanup()

	repo := NewEmailQueueRepositoryWithDB(db)
	require.NotNil(t, repo)
}

func TestEmailQueueRepository_Enqueue(t *testing.T) {
	ctx := context.Background()

	t.Run("successfully enqueues single entry", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		entry := &domain.EmailQueueEntry{
			ID:            "entry-123",
			SourceType:    domain.EmailQueueSourceBroadcast,
			SourceID:      "broadcast-456",
			IntegrationID: "integration-789",
			ProviderKind:  domain.EmailProviderKindSMTP,
			ContactEmail:  "test@example.com",
			MessageID:     "msg-001",
			TemplateID:    "tpl-001",
			Payload: domain.EmailQueuePayload{
				FromAddress: "sender@example.com",
				Subject:     "Test Subject",
			},
		}

		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO email_queue`).
			WithArgs(
				sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
				sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
				sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
				sqlmock.AnyArg(), sqlmock.AnyArg(),
			).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		err := repo.Enqueue(ctx, "workspace-123", []*domain.EmailQueueEntry{entry})
		assert.NoError(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("handles empty entries slice", func(t *testing.T) {
		db, _, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		err := repo.Enqueue(ctx, "workspace-123", []*domain.EmailQueueEntry{})
		assert.NoError(t, err)
	})

	t.Run("returns error on begin transaction failure", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		entry := &domain.EmailQueueEntry{
			ID:         "entry-123",
			SourceType: domain.EmailQueueSourceBroadcast,
		}

		mock.ExpectBegin().WillReturnError(errors.New("connection error"))

		err := repo.Enqueue(ctx, "workspace-123", []*domain.EmailQueueEntry{entry})
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to begin transaction")
	})

	t.Run("returns error on insert failure", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		entry := &domain.EmailQueueEntry{
			ID:         "entry-123",
			SourceType: domain.EmailQueueSourceBroadcast,
		}

		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO email_queue`).
			WillReturnError(errors.New("insert error"))
		mock.ExpectRollback()

		err := repo.Enqueue(ctx, "workspace-123", []*domain.EmailQueueEntry{entry})
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to insert queue entries")
	})

	t.Run("sets default values when not provided", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		// Entry without ID, status, priority, max_attempts
		entry := &domain.EmailQueueEntry{
			SourceType:   domain.EmailQueueSourceAutomation,
			SourceID:     "automation-001",
			ContactEmail: "test@example.com",
		}

		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO email_queue`).
			WithArgs(
				sqlmock.AnyArg(), // ID should be generated
				domain.EmailQueueStatusPending,
				domain.EmailQueuePriorityMarketing,
				sqlmock.AnyArg(), sqlmock.AnyArg(),
				sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
				sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
				3, // max_attempts default
				sqlmock.AnyArg(), sqlmock.AnyArg(),
			).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		err := repo.Enqueue(ctx, "workspace-123", []*domain.EmailQueueEntry{entry})
		assert.NoError(t, err)

		// Verify defaults were set on the entry
		assert.NotEmpty(t, entry.ID)
		assert.Equal(t, domain.EmailQueueStatusPending, entry.Status)
		assert.Equal(t, domain.EmailQueuePriorityMarketing, entry.Priority)
		assert.Equal(t, 3, entry.MaxAttempts)
	})

	t.Run("successfully enqueues multiple entries batch", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		entries := []*domain.EmailQueueEntry{
			{ID: "entry-1", SourceType: domain.EmailQueueSourceBroadcast, ContactEmail: "user1@example.com"},
			{ID: "entry-2", SourceType: domain.EmailQueueSourceBroadcast, ContactEmail: "user2@example.com"},
		}

		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO email_queue`).
			WillReturnResult(sqlmock.NewResult(2, 2))
		mock.ExpectCommit()

		err := repo.Enqueue(ctx, "workspace-123", entries)
		assert.NoError(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

// emailQueueRowColumns are the columns scanEmailQueueEntry reads, in order.
var emailQueueRowColumns = []string{
	"id", "status", "priority", "source_type", "source_id", "integration_id", "provider_kind",
	"contact_email", "message_id", "template_id", "payload", "attempts", "max_attempts",
	"last_error", "next_retry_at", "created_at", "updated_at", "processed_at",
}

func TestEmailQueueRepository_FetchPendingForIntegration(t *testing.T) {
	ctx := context.Background()

	t.Run("returns the integration's due entries in query order", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		now := time.Now().UTC()
		payloadJSON, _ := json.Marshal(domain.EmailQueuePayload{FromAddress: "sender@example.com"})

		rows := sqlmock.NewRows(emailQueueRowColumns).AddRow(
			"entry-1", "pending", 1, "broadcast", "bcast-1", "integ-1", "smtp",
			"user@example.com", "msg-1", "tpl-1", payloadJSON, 0, 3,
			nil, nil, now, now, nil,
		).AddRow(
			"entry-2", "failed", 5, "automation", "auto-1", "integ-1", "smtp",
			"user2@example.com", "msg-2", "tpl-2", payloadJSON, 1, 3,
			"timeout", now, now, now, nil,
		)

		mock.ExpectQuery(`SELECT .+ FROM email_queue WHERE id IN`).
			WithArgs("integ-1", 10).
			WillReturnRows(rows)

		entries, err := repo.FetchPendingForIntegration(ctx, "workspace-123", "integ-1", 10)
		require.NoError(t, err)
		require.Len(t, entries, 2)
		assert.Equal(t, "entry-1", entries[0].ID)
		assert.Equal(t, "entry-2", entries[1].ID)
		require.NotNil(t, entries[1].LastError)
		assert.Equal(t, "timeout", *entries[1].LastError)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("filters and limits each eligibility branch on the integration, then orders and locks", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		// One ORDER BY ... LIMIT per branch is what lets each branch walk its own
		// index; ORed together the three made PostgreSQL sort the whole backlog. The
		// branches lock as they read — FOR UPDATE SKIP LOCKED above the sort, below
		// the limit — so the round is never shortened by rows another instance holds
		// at the head of the index.
		mock.ExpectQuery(`(?s)WITH due_pending AS \(`+
			`\s*SELECT id FROM email_queue\s+WHERE \(integration_id = \$1\) AND \(status = 'pending' AND attempts < max_attempts AND \(next_retry_at IS NULL OR next_retry_at <= NOW\(\)\)\)\s+ORDER BY priority ASC, created_at ASC\s+LIMIT \$2\s+FOR UPDATE SKIP LOCKED\s*\),\s*due_retry AS \(`+
			`\s*SELECT id FROM email_queue\s+WHERE \(integration_id = \$1\) AND \(status = 'failed' AND attempts < max_attempts AND next_retry_at <= NOW\(\)\)\s+ORDER BY priority ASC, created_at ASC\s+LIMIT \$2\s+FOR UPDATE SKIP LOCKED\s*\),\s*due_stuck AS \(`+
			`\s*SELECT id FROM email_queue\s+WHERE \(integration_id = \$1\) AND \(status = 'processing' AND updated_at < NOW\(\) - INTERVAL '2 minutes'\)\s+ORDER BY priority ASC, created_at ASC\s+LIMIT \$2\s+FOR UPDATE SKIP LOCKED\s*\)`+
			`\s*SELECT .+ FROM email_queue\s+WHERE id IN \(`+
			`\s*SELECT id FROM due_pending\s+UNION ALL\s*SELECT id FROM due_retry\s+UNION ALL\s*SELECT id FROM due_stuck\s*\)`+
			`\s*AND \(integration_id = \$1\) AND \(`+
			`\(status = 'pending' AND attempts < max_attempts AND \(next_retry_at IS NULL OR next_retry_at <= NOW\(\)\)\)`+
			`\s+OR \(status = 'failed' AND attempts < max_attempts AND next_retry_at <= NOW\(\)\)`+
			`\s+OR \(status = 'processing' AND updated_at < NOW\(\) - INTERVAL '2 minutes'\)\)`+
			`\s*ORDER BY priority ASC, created_at ASC\s+LIMIT \$2\s*$`).
			WithArgs("integ-1", 120).
			WillReturnRows(sqlmock.NewRows(emailQueueRowColumns))

		entries, err := repo.FetchPendingForIntegration(ctx, "workspace-123", "integ-1", 120)
		require.NoError(t, err)
		assert.Empty(t, entries)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("includes entries stuck in processing", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		stuckTime := time.Now().UTC().Add(-3 * time.Minute)
		payloadJSON, _ := json.Marshal(domain.EmailQueuePayload{FromAddress: "sender@example.com"})

		mock.ExpectQuery(`SELECT .+ FROM email_queue WHERE id IN`).
			WithArgs("integ-1", 10).
			WillReturnRows(sqlmock.NewRows(emailQueueRowColumns).AddRow(
				"stuck-entry", "processing", 1, "broadcast", "bcast-1", "integ-1", "smtp",
				"user@example.com", "msg-1", "tpl-1", payloadJSON, 1, 3,
				"previous error", nil, stuckTime, stuckTime, nil,
			))

		entries, err := repo.FetchPendingForIntegration(ctx, "workspace-123", "integ-1", 10)
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, domain.EmailQueueStatusProcessing, entries[0].Status)
	})

	t.Run("wraps a query error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`SELECT .+ FROM email_queue WHERE id IN`).
			WithArgs("integ-1", 10).
			WillReturnError(errors.New("database error"))

		entries, err := repo.FetchPendingForIntegration(ctx, "workspace-123", "integ-1", 10)
		assert.Error(t, err)
		assert.Nil(t, entries)
		assert.Contains(t, err.Error(), "failed to query pending emails")
	})

	t.Run("wraps a scan error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		now := time.Now().UTC()
		mock.ExpectQuery(`SELECT .+ FROM email_queue WHERE id IN`).
			WithArgs("integ-1", 10).
			WillReturnRows(sqlmock.NewRows(emailQueueRowColumns).AddRow(
				"entry-1", "pending", 1, "broadcast", "bcast-1", "integ-1", "smtp",
				"user@example.com", "msg-1", "tpl-1", []byte("not json"), 0, 3,
				nil, nil, now, now, nil,
			))

		entries, err := repo.FetchPendingForIntegration(ctx, "workspace-123", "integ-1", 10)
		assert.Error(t, err)
		assert.Nil(t, entries)
		assert.Contains(t, err.Error(), "failed to unmarshal payload")
	})

	t.Run("wraps an iteration error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		now := time.Now().UTC()
		payloadJSON, _ := json.Marshal(domain.EmailQueuePayload{})
		mock.ExpectQuery(`SELECT .+ FROM email_queue WHERE id IN`).
			WithArgs("integ-1", 10).
			WillReturnRows(sqlmock.NewRows(emailQueueRowColumns).AddRow(
				"entry-1", "pending", 1, "broadcast", "bcast-1", "integ-1", "smtp",
				"user@example.com", "msg-1", "tpl-1", payloadJSON, 0, 3,
				nil, nil, now, now, nil,
			).RowError(0, errors.New("connection reset")))

		entries, err := repo.FetchPendingForIntegration(ctx, "workspace-123", "integ-1", 10)
		assert.Error(t, err)
		assert.Nil(t, entries)
		assert.Contains(t, err.Error(), "error iterating rows")
	})
}

func TestEmailQueueRepository_FetchPendingOrphans(t *testing.T) {
	ctx := context.Background()

	t.Run("excludes the listed integrations, sent as one array", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		now := time.Now().UTC()
		payloadJSON, _ := json.Marshal(domain.EmailQueuePayload{})

		// The same branches as a lane's fetch: ORed in one WHERE, a large backlog of a
		// deleted integration made PostgreSQL sort all of it on every pass. The
		// branches lock as they read, as a lane's do.
		mock.ExpectQuery(`(?s)WITH due_pending AS \(`+
			`\s*SELECT id FROM email_queue\s+WHERE \(integration_id <> ALL\(\$1\)\) AND \(status = 'pending' AND attempts < max_attempts AND \(next_retry_at IS NULL OR next_retry_at <= NOW\(\)\)\)\s+ORDER BY priority ASC, created_at ASC\s+LIMIT \$2\s+FOR UPDATE SKIP LOCKED\s*\),\s*due_retry AS \(`+
			`\s*SELECT id FROM email_queue\s+WHERE \(integration_id <> ALL\(\$1\)\) AND \(status = 'failed' AND attempts < max_attempts AND next_retry_at <= NOW\(\)\)\s+ORDER BY priority ASC, created_at ASC\s+LIMIT \$2\s+FOR UPDATE SKIP LOCKED\s*\),\s*due_stuck AS \(`+
			`\s*SELECT id FROM email_queue\s+WHERE \(integration_id <> ALL\(\$1\)\) AND \(status = 'processing' AND updated_at < NOW\(\) - INTERVAL '2 minutes'\)\s+ORDER BY priority ASC, created_at ASC\s+LIMIT \$2\s+FOR UPDATE SKIP LOCKED\s*\)`+
			`\s*SELECT .+ FROM email_queue\s+WHERE id IN \(`+
			`\s*SELECT id FROM due_pending\s+UNION ALL\s*SELECT id FROM due_retry\s+UNION ALL\s*SELECT id FROM due_stuck\s*\)`+
			`\s*AND \(integration_id <> ALL\(\$1\)\) AND \(`+
			`\(status = 'pending' AND attempts < max_attempts AND \(next_retry_at IS NULL OR next_retry_at <= NOW\(\)\)\)`+
			`\s+OR \(status = 'failed' AND attempts < max_attempts AND next_retry_at <= NOW\(\)\)`+
			`\s+OR \(status = 'processing' AND updated_at < NOW\(\) - INTERVAL '2 minutes'\)\)`+
			`\s*ORDER BY priority ASC, created_at ASC\s+LIMIT \$2\s*$`).
			WithArgs(`{"integ-1","integ-2"}`, 50).
			WillReturnRows(sqlmock.NewRows(emailQueueRowColumns).AddRow(
				"orphan-1", "pending", 5, "broadcast", "bcast-1", "deleted-integ", "ses",
				"user@example.com", "msg-1", "tpl-1", payloadJSON, 0, 3,
				nil, nil, now, now, nil,
			))

		entries, err := repo.FetchPendingOrphans(ctx, "workspace-123", []string{"integ-1", "integ-2"}, 50)
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, "deleted-integ", entries[0].IntegrationID)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("sends no integration as an empty array, not NULL, so every due row matches", func(t *testing.T) {
		// pq.Array(nil) is NULL, and integration_id <> ALL(NULL) matches nothing:
		// a workspace whose email integrations were all deleted would keep its
		// rows forever.
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`WHERE \(integration_id <> ALL\(\$1\)\)`).
			WithArgs(`{}`, 50).
			WillReturnRows(sqlmock.NewRows(emailQueueRowColumns))

		_, err := repo.FetchPendingOrphans(ctx, "workspace-123", nil, 50)
		require.NoError(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("wraps a query error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`WHERE \(integration_id <> ALL\(\$1\)\)`).
			WillReturnError(errors.New("database error"))

		entries, err := repo.FetchPendingOrphans(ctx, "workspace-123", []string{"integ-1"}, 50)
		assert.Error(t, err)
		assert.Nil(t, entries)
		assert.Contains(t, err.Error(), "failed to query orphaned emails")
	})
}

func TestEmailQueueRepository_MarkAsProcessing(t *testing.T) {
	ctx := context.Background()

	t.Run("successfully marks pending entry as processing", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`UPDATE email_queue SET status = 'processing'`).
			WithArgs("entry-123", "integration-1").
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := repo.MarkAsProcessing(ctx, "workspace-123", "entry-123", "integration-1")
		assert.NoError(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("returns error if entry not found", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`UPDATE email_queue SET status = 'processing'`).
			WithArgs("nonexistent", "integration-1").
			WillReturnResult(sqlmock.NewResult(0, 0))

		err := repo.MarkAsProcessing(ctx, "workspace-123", "nonexistent", "integration-1")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "email not found, already processing, not due, or no longer queued on integration-1")
	})

	t.Run("handles database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`UPDATE email_queue SET status = 'processing'`).
			WithArgs("entry-123", "integration-1").
			WillReturnError(errors.New("database error"))

		err := repo.MarkAsProcessing(ctx, "workspace-123", "entry-123", "integration-1")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to mark email as processing")
	})
}

func TestEmailQueueRepository_MarkAsSent(t *testing.T) {
	ctx := context.Background()

	t.Run("successfully deletes entry after send", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`DELETE FROM email_queue WHERE id = \$1`).
			WithArgs("entry-123").
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := repo.MarkAsSent(ctx, "workspace-123", "entry-123")
		assert.NoError(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("handles database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`DELETE FROM email_queue WHERE id = \$1`).
			WithArgs("entry-123").
			WillReturnError(errors.New("database error"))

		err := repo.MarkAsSent(ctx, "workspace-123", "entry-123")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to delete sent email")
	})
}

func TestEmailQueueRepository_MarkAsFailed(t *testing.T) {
	ctx := context.Background()

	t.Run("marks as failed with error message and retry time", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		nextRetry := time.Now().Add(time.Minute)

		mock.ExpectExec(`UPDATE email_queue SET status = 'failed'`).
			WithArgs("entry-123", sqlmock.AnyArg(), "send failed", &nextRetry).
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := repo.MarkAsFailed(ctx, "workspace-123", "entry-123", "send failed", &nextRetry)
		assert.NoError(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("handles nil nextRetryAt", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`UPDATE email_queue SET status = 'failed'`).
			WithArgs("entry-123", sqlmock.AnyArg(), "permanent failure", nil).
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := repo.MarkAsFailed(ctx, "workspace-123", "entry-123", "permanent failure", nil)
		assert.NoError(t, err)
	})

	t.Run("handles database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`UPDATE email_queue SET status = 'failed'`).
			WillReturnError(errors.New("database error"))

		err := repo.MarkAsFailed(ctx, "workspace-123", "entry-123", "error", nil)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to mark email as failed")
	})
}

func TestEmailQueueRepository_ReleaseThrottled(t *testing.T) {
	ctx := context.Background()

	t.Run("puts a processing row back to pending and gives back its attempt", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(regexp.QuoteMeta(releaseThrottledSQL)).
			WithArgs("entry-123", "SES error: Throttling: Maximum sending rate exceeded.").
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := repo.ReleaseThrottled(ctx, "workspace-123", "entry-123", "SES error: Throttling: Maximum sending rate exceeded.")
		assert.NoError(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a row no longer processing is left alone without an error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(regexp.QuoteMeta(releaseThrottledSQL)).
			WithArgs("entry-123", "throttled").
			WillReturnResult(sqlmock.NewResult(0, 0))

		assert.NoError(t, repo.ReleaseThrottled(ctx, "workspace-123", "entry-123", "throttled"))
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("handles database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(regexp.QuoteMeta(releaseThrottledSQL)).
			WillReturnError(errors.New("database error"))

		err := repo.ReleaseThrottled(ctx, "workspace-123", "entry-123", "throttled")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to release throttled email")
	})
}

func TestEmailQueueRepository_RebindToIntegration(t *testing.T) {
	ctx := context.Background()

	t.Run("moves a claimed row to the owner's integration, kind and rate, and gives back its attempt", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(regexp.QuoteMeta(rebindToIntegrationSQL)).
			WithArgs("entry-123", "integration-old", "integration-new", domain.EmailProviderKindSES, 40, "sender-new").
			WillReturnResult(sqlmock.NewResult(0, 1))

		moved, err := repo.RebindToIntegration(ctx, "workspace-123", "entry-123", "integration-old", "integration-new", domain.EmailProviderKindSES, 40, "sender-new")
		require.NoError(t, err)
		assert.True(t, moved)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("the statement leaves the row pending and due, returns the attempt, and changes only a claimed row on the old integration", func(t *testing.T) {
		sql := strings.Join(strings.Fields(rebindToIntegrationSQL), " ")
		assert.Contains(t, sql, "SET status = 'pending'")
		assert.Contains(t, sql, "attempts = LEAST(GREATEST(attempts - 1, 0), GREATEST(max_attempts - 1, 0))")
		assert.Contains(t, sql, "next_retry_at = NULL")
		assert.Contains(t, sql, "integration_id = $3, provider_kind = $4")
		assert.Contains(t, sql, "jsonb_set(payload, '{rate_limit_per_minute}', to_jsonb($5::int))")
		// the sender the row names becomes one the target has, when the row names one at all
		assert.Contains(t, sql, "jsonb_build_object('resolved_sender_id', $6::text)")
		assert.Contains(t, sql, "COALESCE(payload->>'sender_id', '') <> '' THEN jsonb_build_object('sender_id', $6::text)")
		assert.Contains(t, sql, "WHERE id = $1 AND status = 'processing' AND integration_id = $2")
	})

	t.Run("a row that is no longer processing there is left alone: nothing moved, no error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(regexp.QuoteMeta(rebindToIntegrationSQL)).
			WithArgs("entry-123", "integration-old", "integration-new", domain.EmailProviderKindSMTP, 0, "").
			WillReturnResult(sqlmock.NewResult(0, 0))

		moved, err := repo.RebindToIntegration(ctx, "workspace-123", "entry-123", "integration-old", "integration-new", domain.EmailProviderKindSMTP, 0, "")
		require.NoError(t, err)
		assert.False(t, moved)
	})

	t.Run("handles database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(regexp.QuoteMeta(rebindToIntegrationSQL)).WillReturnError(errors.New("database error"))

		moved, err := repo.RebindToIntegration(ctx, "workspace-123", "entry-123", "integration-old", "integration-new", domain.EmailProviderKindSMTP, 25, "")
		require.Error(t, err)
		assert.False(t, moved)
		assert.Contains(t, err.Error(), "failed to rebind email")
	})
}

// A claimed row the worker will not send goes back to pending with its attempt, but only while it
// is still the claim of the integration that took it.
func TestEmailQueueRepository_ReleaseClaim(t *testing.T) {
	ctx := context.Background()

	t.Run("puts the row back for the integration that holds the claim", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		// No retry time: the row is due at once (the fourth argument is NULL).
		mock.ExpectExec(regexp.QuoteMeta(releaseClaimSQL)).
			WithArgs("entry-123", "integration-old", "claim released", nil).
			WillReturnResult(sqlmock.NewResult(0, 1))

		require.NoError(t, repo.ReleaseClaim(ctx, "workspace-123", "entry-123", "integration-old", "claim released"))
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("until a time, the row is due then and not before", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)
		retryAt := time.Date(2026, 12, 11, 9, 1, 0, 0, time.UTC)

		mock.ExpectExec(regexp.QuoteMeta(releaseClaimSQL)).
			WithArgs("entry-123", "integration-old", "claim released", retryAt).
			WillReturnResult(sqlmock.NewResult(0, 1))

		require.NoError(t, repo.ReleaseClaimUntil(ctx, "workspace-123", "entry-123", "integration-old", "claim released", retryAt))
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("the statement is pending, gives back the attempt, is due at the given time, and touches only that integration's claim", func(t *testing.T) {
		sql := strings.Join(strings.Fields(releaseClaimSQL), " ")
		assert.Contains(t, sql, "SET status = 'pending'")
		assert.Contains(t, sql, "attempts = LEAST(GREATEST(attempts - 1, 0), GREATEST(max_attempts - 1, 0))")
		assert.Contains(t, sql, "next_retry_at = $4::timestamptz")
		assert.Contains(t, sql, "WHERE id = $1 AND status = 'processing' AND integration_id = $2")
	})

	t.Run("handles database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(regexp.QuoteMeta(releaseClaimSQL)).WillReturnError(errors.New("database error"))

		err := repo.ReleaseClaim(ctx, "workspace-123", "entry-123", "integration-old", "x")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to release claimed email")

		mock.ExpectExec(regexp.QuoteMeta(releaseClaimSQL)).WillReturnError(errors.New("database error"))
		err = repo.ReleaseClaimUntil(ctx, "workspace-123", "entry-123", "integration-old", "x", time.Now())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to release claimed email")
	})
}

func TestEmailQueueRepository_Delete(t *testing.T) {
	ctx := context.Background()

	t.Run("successfully deletes entry", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`DELETE FROM email_queue WHERE id = \$1`).
			WithArgs("entry-123").
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := repo.Delete(ctx, "workspace-123", "entry-123")
		assert.NoError(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("handles database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`DELETE FROM email_queue WHERE id = \$1`).
			WithArgs("entry-123").
			WillReturnError(errors.New("database error"))

		err := repo.Delete(ctx, "workspace-123", "entry-123")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to delete queue entry")
	})
}

func TestEmailQueueRepository_GetStats(t *testing.T) {
	ctx := context.Background()

	t.Run("returns correct counts by status", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		// Queue stats (no "sent" column - sent entries are deleted immediately)
		mock.ExpectQuery(`SELECT .+ FROM email_queue`).
			WillReturnRows(sqlmock.NewRows([]string{"pending", "processing", "failed"}).
				AddRow(10, 5, 3))

		stats, err := repo.GetStats(ctx, "workspace-123")
		require.NoError(t, err)
		assert.Equal(t, int64(10), stats.Pending)
		assert.Equal(t, int64(5), stats.Processing)
		assert.Equal(t, int64(3), stats.Failed)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("handles database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`SELECT .+ FROM email_queue`).
			WillReturnError(errors.New("database error"))

		stats, err := repo.GetStats(ctx, "workspace-123")
		assert.Error(t, err)
		assert.Nil(t, stats)
	})
}

func TestEmailQueueRepository_GetBySourceID(t *testing.T) {
	ctx := context.Background()

	t.Run("returns entries for broadcast source", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		now := time.Now().UTC()
		payload := domain.EmailQueuePayload{FromAddress: "sender@example.com"}
		payloadJSON, _ := json.Marshal(payload)

		rows := sqlmock.NewRows([]string{
			"id", "status", "priority", "source_type", "source_id", "integration_id", "provider_kind",
			"contact_email", "message_id", "template_id", "payload", "attempts", "max_attempts",
			"last_error", "next_retry_at", "created_at", "updated_at", "processed_at",
		}).AddRow(
			"entry-1", "pending", 5, "broadcast", "bcast-123", "integ-1", "smtp",
			"user@example.com", "msg-1", "tpl-1", payloadJSON, 0, 3,
			nil, nil, now, now, nil,
		)

		mock.ExpectQuery(`SELECT .+ FROM email_queue WHERE source_type = \$1 AND source_id = \$2`).
			WithArgs(domain.EmailQueueSourceBroadcast, "bcast-123").
			WillReturnRows(rows)

		entries, err := repo.GetBySourceID(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "bcast-123")
		require.NoError(t, err)
		assert.Len(t, entries, 1)
		assert.Equal(t, "entry-1", entries[0].ID)
	})

	t.Run("returns empty for unknown source", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		rows := sqlmock.NewRows([]string{
			"id", "status", "priority", "source_type", "source_id", "integration_id", "provider_kind",
			"contact_email", "message_id", "template_id", "payload", "attempts", "max_attempts",
			"last_error", "next_retry_at", "created_at", "updated_at", "processed_at",
		})

		mock.ExpectQuery(`SELECT .+ FROM email_queue WHERE source_type = \$1 AND source_id = \$2`).
			WithArgs(domain.EmailQueueSourceBroadcast, "nonexistent").
			WillReturnRows(rows)

		entries, err := repo.GetBySourceID(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "nonexistent")
		require.NoError(t, err)
		assert.Empty(t, entries)
	})
}

func TestEmailQueueRepository_GetBySourceAndContact(t *testing.T) {
	ctx := context.Background()

	t.Run("returns only the source's rows addressed to the contact", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		now := time.Now().UTC()
		retryAt := now.Add(time.Minute)
		payload := domain.EmailQueuePayload{FromAddress: "sender@example.com"}
		payloadJSON, _ := json.Marshal(payload)

		rows := sqlmock.NewRows(emailQueueRowColumns).
			AddRow("entry-1", "pending", 5, "automation", "auto-1", "integ-1", "smtp",
				"user@example.com", "msg-1", "tpl-1", payloadJSON, 0, 3,
				nil, nil, now, now, nil).
			AddRow("entry-2", "failed", 5, "automation", "auto-1", "integ-1", "smtp",
				"user@example.com", "msg-2", "tpl-1", payloadJSON, 1, 3,
				"boom", retryAt, now, now, nil)

		mock.ExpectQuery(`SELECT .+ FROM email_queue WHERE source_type = \$1 AND source_id = \$2 AND contact_email = \$3`).
			WithArgs(domain.EmailQueueSourceAutomation, "auto-1", "user@example.com").
			WillReturnRows(rows)

		entries, err := repo.GetBySourceAndContact(ctx, "workspace-123", domain.EmailQueueSourceAutomation, "auto-1", "user@example.com")
		require.NoError(t, err)
		require.Len(t, entries, 2)
		assert.Equal(t, "msg-1", entries[0].MessageID)
		assert.Equal(t, domain.EmailQueueStatusPending, entries[0].Status)
		assert.Equal(t, domain.EmailQueueStatusFailed, entries[1].Status)
		require.NotNil(t, entries[1].NextRetryAt)
		assert.True(t, retryAt.Equal(*entries[1].NextRetryAt))
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("returns empty when the contact has nothing queued", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`SELECT .+ FROM email_queue WHERE source_type = \$1 AND source_id = \$2 AND contact_email = \$3`).
			WithArgs(domain.EmailQueueSourceAutomation, "auto-1", "user@example.com").
			WillReturnRows(sqlmock.NewRows(emailQueueRowColumns))

		entries, err := repo.GetBySourceAndContact(ctx, "workspace-123", domain.EmailQueueSourceAutomation, "auto-1", "user@example.com")
		require.NoError(t, err)
		assert.Empty(t, entries)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("wraps a query error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`SELECT .+ FROM email_queue`).
			WillReturnError(errors.New("connection reset"))

		entries, err := repo.GetBySourceAndContact(ctx, "workspace-123", domain.EmailQueueSourceAutomation, "auto-1", "user@example.com")
		require.Error(t, err)
		assert.Nil(t, entries)
		assert.Contains(t, err.Error(), "failed to query by source and contact")
	})
}

func TestEmailQueueRepository_CountBySourceAndStatus(t *testing.T) {
	ctx := context.Background()

	t.Run("counts correctly by source and status", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM email_queue WHERE source_type = \$1 AND source_id = \$2 AND status = \$3`).
			WithArgs(domain.EmailQueueSourceBroadcast, "bcast-123", domain.EmailQueueStatusPending).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(42))

		count, err := repo.CountBySourceAndStatus(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "bcast-123", domain.EmailQueueStatusPending)
		require.NoError(t, err)
		assert.Equal(t, int64(42), count)
	})

	t.Run("handles database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`SELECT COUNT\(\*\)`).
			WillReturnError(errors.New("database error"))

		count, err := repo.CountBySourceAndStatus(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "bcast-123", domain.EmailQueueStatusPending)
		assert.Error(t, err)
		assert.Equal(t, int64(0), count)
	})
}

// Note: CleanupSent test removed - sent entries are now deleted immediately
// so there's no need for a cleanup operation

func TestEmailQueueRepository_EnqueueTx(t *testing.T) {
	ctx := context.Background()

	t.Run("enqueues within existing transaction", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db).(*EmailQueueRepository)

		entry := &domain.EmailQueueEntry{
			ID:           "entry-123",
			SourceType:   domain.EmailQueueSourceAutomation,
			ContactEmail: "test@example.com",
		}

		mock.ExpectBegin()
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)

		mock.ExpectExec(`INSERT INTO email_queue`).
			WillReturnResult(sqlmock.NewResult(1, 1))

		err = repo.EnqueueTx(ctx, tx, []*domain.EmailQueueEntry{entry})
		assert.NoError(t, err)
	})

	t.Run("handles empty entries in transaction", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db).(*EmailQueueRepository)

		mock.ExpectBegin()
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)

		err = repo.EnqueueTx(ctx, tx, []*domain.EmailQueueEntry{})
		assert.NoError(t, err)
	})
}

func TestEmailQueueRepository_MarkAsProcessing_StuckRecovery(t *testing.T) {
	ctx := context.Background()

	t.Run("marks stuck processing entry as processing again", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		// The claim takes a row only while the fetch would return it: due pending or
		// failed rows, and processing rows stuck for over two minutes.
		mock.ExpectExec(`UPDATE email_queue SET status = 'processing'.+ WHERE id = \$1 AND integration_id = \$2 AND \(`+
			`\(status = 'pending' AND attempts < max_attempts AND \(next_retry_at IS NULL OR next_retry_at <= NOW\(\)\)\)`+
			` OR \(status = 'failed' AND attempts < max_attempts AND next_retry_at <= NOW\(\)\)`+
			` OR \(status = 'processing' AND updated_at < NOW\(\) - INTERVAL '2 minutes'\)\)`).
			WithArgs("stuck-entry", "integration-1").
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := repo.MarkAsProcessing(ctx, "workspace-123", "stuck-entry", "integration-1")
		require.NoError(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("returns error when entry not found or recently processing", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		// No rows affected - entry is either not found or recently processing
		mock.ExpectExec(`UPDATE email_queue`).
			WithArgs("recent-processing-entry", "integration-1").
			WillReturnResult(sqlmock.NewResult(0, 0))

		err := repo.MarkAsProcessing(ctx, "workspace-123", "recent-processing-entry", "integration-1")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "not found, already processing, not due")
	})
}

func TestEmailQueueRepository_PauseBySource(t *testing.T) {
	ctx := context.Background()

	t.Run("pauses pending and failed entries for broadcast", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`UPDATE email_queue\s+SET status = 'paused', updated_at = NOW\(\)\s+WHERE source_type = \$1 AND source_id = \$2\s+AND status IN \('pending', 'failed'\)`).
			WithArgs(domain.EmailQueueSourceBroadcast, "broadcast-1").
			WillReturnResult(sqlmock.NewResult(0, 5))

		n, err := repo.PauseBySource(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "broadcast-1")
		require.NoError(t, err)
		assert.Equal(t, int64(5), n)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("returns zero when no rows match", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`UPDATE email_queue`).
			WithArgs(domain.EmailQueueSourceBroadcast, "broadcast-1").
			WillReturnResult(sqlmock.NewResult(0, 0))

		n, err := repo.PauseBySource(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "broadcast-1")
		require.NoError(t, err)
		assert.Equal(t, int64(0), n)
	})

	t.Run("wraps database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`UPDATE email_queue`).
			WillReturnError(errors.New("db down"))

		_, err := repo.PauseBySource(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "broadcast-1")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to pause queue entries by source")
	})
}

func TestEmailQueueRepository_PauseBySourceTx(t *testing.T) {
	ctx := context.Background()

	t.Run("pauses within existing transaction", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db).(*EmailQueueRepository)

		mock.ExpectBegin()
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)

		mock.ExpectExec(`UPDATE email_queue\s+SET status = 'paused'`).
			WithArgs(domain.EmailQueueSourceBroadcast, "broadcast-1").
			WillReturnResult(sqlmock.NewResult(0, 3))

		n, err := repo.PauseBySourceTx(ctx, tx, domain.EmailQueueSourceBroadcast, "broadcast-1")
		require.NoError(t, err)
		assert.Equal(t, int64(3), n)
	})
}

func TestEmailQueueRepository_ResumeBySource(t *testing.T) {
	ctx := context.Background()

	t.Run("flips paused to pending and clears next_retry_at", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`UPDATE email_queue\s+SET status = 'pending', next_retry_at = NULL, updated_at = NOW\(\)\s+WHERE source_type = \$1 AND source_id = \$2\s+AND status = 'paused'`).
			WithArgs(domain.EmailQueueSourceBroadcast, "broadcast-1").
			WillReturnResult(sqlmock.NewResult(0, 4))

		n, err := repo.ResumeBySource(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "broadcast-1")
		require.NoError(t, err)
		assert.Equal(t, int64(4), n)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("wraps database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`UPDATE email_queue`).
			WillReturnError(errors.New("db down"))

		_, err := repo.ResumeBySource(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "broadcast-1")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to resume queue entries by source")
	})
}

func TestEmailQueueRepository_ResumeBySourceTx(t *testing.T) {
	ctx := context.Background()

	t.Run("resumes within existing transaction", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db).(*EmailQueueRepository)

		mock.ExpectBegin()
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)

		mock.ExpectExec(`UPDATE email_queue\s+SET status = 'pending', next_retry_at = NULL`).
			WithArgs(domain.EmailQueueSourceBroadcast, "broadcast-1").
			WillReturnResult(sqlmock.NewResult(0, 2))

		n, err := repo.ResumeBySourceTx(ctx, tx, domain.EmailQueueSourceBroadcast, "broadcast-1")
		require.NoError(t, err)
		assert.Equal(t, int64(2), n)
	})
}

func TestEmailQueueRepository_DeleteBySource(t *testing.T) {
	ctx := context.Background()

	t.Run("deletes pending, failed, and paused; excludes processing", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`DELETE FROM email_queue\s+WHERE source_type = \$1 AND source_id = \$2\s+AND status IN \('pending', 'failed', 'paused'\)`).
			WithArgs(domain.EmailQueueSourceBroadcast, "broadcast-1").
			WillReturnResult(sqlmock.NewResult(0, 7))

		n, err := repo.DeleteBySource(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "broadcast-1")
		require.NoError(t, err)
		assert.Equal(t, int64(7), n)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("wraps database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`DELETE FROM email_queue`).
			WillReturnError(errors.New("db down"))

		_, err := repo.DeleteBySource(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "broadcast-1")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to delete queue entries by source")
	})
}

func TestEmailQueueRepository_DeleteBySourceTx(t *testing.T) {
	ctx := context.Background()

	t.Run("deletes within existing transaction", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db).(*EmailQueueRepository)

		mock.ExpectBegin()
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)

		mock.ExpectExec(`DELETE FROM email_queue\s+WHERE source_type = \$1 AND source_id = \$2\s+AND status IN \('pending', 'failed', 'paused'\)`).
			WithArgs(domain.EmailQueueSourceBroadcast, "broadcast-1").
			WillReturnResult(sqlmock.NewResult(0, 6))

		n, err := repo.DeleteBySourceTx(ctx, tx, domain.EmailQueueSourceBroadcast, "broadcast-1")
		require.NoError(t, err)
		assert.Equal(t, int64(6), n)
	})
}

func TestEmailQueueRepository_DeleteForEmail(t *testing.T) {
	ctx := context.Background()

	t.Run("deletes every queued email for the address, whatever its status", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		// Deliberately unfiltered by status, unlike DeleteBySource. A 'processing'
		// row left behind is reclaimed by the worker's stuck-entry clause after
		// two minutes and sent to the address we were asked to erase.
		mock.ExpectExec(`DELETE FROM email_queue\s+WHERE contact_email = \$1`).
			WithArgs("deleted@example.com").
			WillReturnResult(sqlmock.NewResult(0, 3))

		n, err := repo.DeleteForEmail(ctx, "workspace-123", "deleted@example.com")
		require.NoError(t, err)
		assert.Equal(t, int64(3), n)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("reports zero when the contact had nothing queued", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`DELETE FROM email_queue`).
			WithArgs("nobody@example.com").
			WillReturnResult(sqlmock.NewResult(0, 0))

		n, err := repo.DeleteForEmail(ctx, "workspace-123", "nobody@example.com")
		require.NoError(t, err)
		assert.Equal(t, int64(0), n)
	})

	t.Run("wraps database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`DELETE FROM email_queue`).
			WillReturnError(errors.New("db down"))

		_, err := repo.DeleteForEmail(ctx, "workspace-123", "deleted@example.com")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to delete queue entries for contact")
	})
}

// TestEmailQueueRepository_GetSourceCounts pins the split that the completion badge
// rests on. What matters and cannot rot silently is the boundary inside 'failed':
// a row with attempts left is still coming back on its own, a row without is inert
// until something revives it deliberately, and only the second kind means a campaign
// gave up on someone. sqlmock does not execute the SQL, so the arithmetic is proved
// by the integration test; this pins the shape and the scan order.
func TestEmailQueueRepository_GetSourceCounts(t *testing.T) {
	ctx := context.Background()

	t.Run("splits failed rows on the attempt budget", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`next_retry_at IS NOT NULL.*next_retry_at IS NULL`).
			WithArgs(domain.EmailQueueSourceBroadcast, "bcast-123").
			WillReturnRows(sqlmock.NewRows([]string{
				"pending", "processing", "paused", "failed_retrying", "failed_terminal",
			}).AddRow(5, 1, 0, 2, 23))

		counts, err := repo.GetSourceCounts(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "bcast-123")
		require.NoError(t, err)
		assert.Equal(t, int64(5), counts.Pending)
		assert.Equal(t, int64(1), counts.Processing)
		assert.Equal(t, int64(0), counts.Paused)
		assert.Equal(t, int64(2), counts.FailedRetrying)
		assert.Equal(t, int64(23), counts.FailedTerminal)
		assert.Equal(t, int64(8), counts.InFlight(), "a row still retrying has not been given up on")
	})

	t.Run("a source with no rows is finished, not unknown", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`FROM email_queue`).
			WillReturnRows(sqlmock.NewRows([]string{
				"pending", "processing", "paused", "failed_retrying", "failed_terminal",
			}).AddRow(0, 0, 0, 0, 0))

		counts, err := repo.GetSourceCounts(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "bcast-123")
		require.NoError(t, err)
		assert.Equal(t, int64(0), counts.InFlight())
		assert.Equal(t, int64(0), counts.FailedTerminal)
	})

	t.Run("handles database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`FROM email_queue`).WillReturnError(errors.New("database error"))

		counts, err := repo.GetSourceCounts(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "bcast-123")
		assert.Error(t, err)
		assert.Nil(t, counts)
	})
}

// TestEmailQueueRepository_TerminalRowsSurvive covers the rows that used to be deleted
// the moment their attempts ran out, taking the recipient's only trace with them.
// Keeping them is what makes a retry possible, but it also arms a trap: pausing a
// broadcast sweeps 'pending' and 'failed' without looking at attempts, and the pending
// branch of the worker's fetch had no attempt guard at all. Both were harmless while a
// terminal row was deleted. Without the guards below, pausing and resuming a broadcast
// would quietly revive every abandoned recipient, and the count behind
// "Completed — N failed" would fall to zero on its own.
func TestEmailQueueRepository_TerminalRowsSurvive(t *testing.T) {
	ctx := context.Background()

	t.Run("MarkAsPermanentlyFailed leaves nothing that would fetch it again", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		// next_retry_at must be cleared, or the row keeps a date that reads as due.
		// processed_at records when it was given up on, which is what the retention
		// sweep filters on.
		mock.ExpectExec(`UPDATE email_queue.*next_retry_at = NULL.*processed_at = NOW\(\)`).
			WithArgs("entry-1", "message rejected with code 452: quota exceeded").
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := repo.MarkAsPermanentlyFailed(ctx, "workspace-123", "entry-1",
			"message rejected with code 452: quota exceeded")
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("PauseBySource leaves a terminal row alone", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`UPDATE email_queue.*NOT .status = 'failed' AND next_retry_at IS NULL.`).
			WithArgs(domain.EmailQueueSourceBroadcast, "bcast-123").
			WillReturnResult(sqlmock.NewResult(0, 7))

		paused, err := repo.PauseBySource(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "bcast-123")
		require.NoError(t, err)
		assert.Equal(t, int64(7), paused)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("both fetches guard the pending branch on attempts too", func(t *testing.T) {
		// The backstop. A terminal row should never reach 'pending', but if anything
		// ever puts it there — a resume, a hand-written UPDATE — the worker must not
		// pick it up and send to someone the campaign already reported as failed.
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`status = 'pending' AND attempts < max_attempts`).
			WithArgs("integ-1", 10).
			WillReturnRows(sqlmock.NewRows(emailQueueRowColumns))
		mock.ExpectQuery(`status = 'pending' AND attempts < max_attempts`).
			WithArgs(`{"integ-1"}`, 10).
			WillReturnRows(sqlmock.NewRows(emailQueueRowColumns))

		_, err := repo.FetchPendingForIntegration(ctx, "workspace-123", "integ-1", 10)
		require.NoError(t, err)
		_, err = repo.FetchPendingOrphans(ctx, "workspace-123", []string{"integ-1"}, 10)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("ListTerminallyFailedRoutes groups what was given up on by how it was queued", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		// Only abandoned rows (failed, no retry date) of the source, grouped; the payload is
		// read for its fields only, never as the compiled email
		mock.ExpectQuery(`SELECT integration_id,.*payload->>'resolved_sender_id'.*payload->>'sender_id'.*template_id.*payload->>'from_address'.*COUNT\(\*\).*status = 'failed' AND next_retry_at IS NULL.*GROUP BY`).
			WithArgs(domain.EmailQueueSourceBroadcast, "bcast-123").
			WillReturnRows(sqlmock.NewRows([]string{"integration_id", "resolved_sender_id", "sender_id", "template_id", "from_address", "count"}).
				AddRow("integration-1", "sender-a", "", "tpl-1", "a@example.com", 20).
				AddRow("integration-2", "sender-b", "sender-b", "tpl-1", "b@example.com", 3))

		routes, err := repo.ListTerminallyFailedRoutes(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "bcast-123")
		require.NoError(t, err)
		assert.Equal(t, []domain.EmailQueueRetryRoute{
			{IntegrationID: "integration-1", ResolvedSenderID: "sender-a", TemplateID: "tpl-1", FromAddress: "a@example.com", Count: 20},
			{IntegrationID: "integration-2", ResolvedSenderID: "sender-b", SenderID: "sender-b", TemplateID: "tpl-1", FromAddress: "b@example.com", Count: 3},
		}, routes)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("ListTerminallyFailedRoutes reports a query failure", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)
		mock.ExpectQuery(`SELECT integration_id`).WillReturnError(errors.New("boom"))

		_, err := repo.ListTerminallyFailedRoutes(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "bcast-123")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to list terminally failed routes")
	})

	t.Run("ResetTerminallyFailedBySource revives only what was given up on, in the groups that have a target", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		// A row still retrying is on its way back by itself; requeueing it would reset an
		// attempt counter mid-flight. A row joins a group on all five of its fields, and a group
		// with no target is not handed to the database at all.
		mock.ExpectExec(`UPDATE email_queue AS q.*attempts = 0.*integration_id = r.target_integration_id.*FROM jsonb_to_recordset\(\$3::jsonb\).*q.status = 'failed' AND q.next_retry_at IS NULL.*q.integration_id = r.integration_id.*payload->>'resolved_sender_id'.*= r.resolved_sender_id.*payload->>'sender_id'.*= r.sender_id.*q.template_id = r.template_id.*payload->>'from_address'.*= r.from_address.*r.target_integration_id <> ''`).
			WithArgs(domain.EmailQueueSourceBroadcast, "bcast-123",
				`[{"integration_id":"integration-1","resolved_sender_id":"sender-a","sender_id":"","template_id":"tpl-1","from_address":"a@example.com","count":20,"target_integration_id":"integration-1","target_provider_kind":"","target_rate_limit_per_minute":0,"target_sender_id":""},`+
					`{"integration_id":"integration-2","resolved_sender_id":"sender-b","sender_id":"sender-b","template_id":"tpl-1","from_address":"b@example.com","count":3,"target_integration_id":"integration-3","target_provider_kind":"ses","target_rate_limit_per_minute":40,"target_sender_id":"sender-b-new"}]`).
			WillReturnResult(sqlmock.NewResult(0, 23))

		requeued, err := repo.ResetTerminallyFailedBySource(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "bcast-123", []domain.EmailQueueRetryRoute{
			{IntegrationID: "integration-1", ResolvedSenderID: "sender-a", TemplateID: "tpl-1", FromAddress: "a@example.com", Count: 20, TargetIntegrationID: "integration-1"},
			{IntegrationID: "integration-gone", TemplateID: "tpl-1", FromAddress: "nobody@example.com", Count: 9},
			{IntegrationID: "integration-2", ResolvedSenderID: "sender-b", SenderID: "sender-b", TemplateID: "tpl-1", FromAddress: "b@example.com", Count: 3, TargetIntegrationID: "integration-3",
				TargetProviderKind: domain.EmailProviderKindSES, TargetRateLimitPerMinute: 40, TargetSenderID: "sender-b-new"},
		})
		require.NoError(t, err)
		assert.Equal(t, int64(23), requeued)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	// The rows describe the integration they are queued on: a retry that moves a group takes the
	// target's provider kind and rate limit along, and leaves them alone when the caller did not
	// say (rows of a caller that predates the fields).
	t.Run("ResetTerminallyFailedBySource takes the target's provider kind and rate limit with the rows", func(t *testing.T) {
		assert.Contains(t, strings.Join(strings.Fields(resetTerminallyFailedBySourceSQL), " "),
			"provider_kind = CASE WHEN r.target_provider_kind <> '' THEN r.target_provider_kind ELSE q.provider_kind END")
		assert.Contains(t, strings.Join(strings.Fields(resetTerminallyFailedBySourceSQL), " "),
			"jsonb_set(q.payload, '{rate_limit_per_minute}', to_jsonb(r.target_rate_limit_per_minute))")
		// the rows that name a sender take the target's
		assert.Contains(t, strings.Join(strings.Fields(resetTerminallyFailedBySourceSQL), " "),
			"jsonb_build_object('resolved_sender_id', r.target_sender_id)")
		assert.Contains(t, strings.Join(strings.Fields(resetTerminallyFailedBySourceSQL), " "),
			"COALESCE(q.payload->>'sender_id', '') <> '' THEN jsonb_build_object('sender_id', r.target_sender_id)")
	})

	t.Run("ResetTerminallyFailedBySource with no group that has a target does not touch the queue", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		requeued, err := repo.ResetTerminallyFailedBySource(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "bcast-123", []domain.EmailQueueRetryRoute{
			{IntegrationID: "integration-gone", FromAddress: "nobody@example.com", Count: 9},
		})
		require.NoError(t, err)
		assert.Equal(t, int64(0), requeued)
		// No expectation was set: sqlmock fails on any statement
		require.NoError(t, mock.ExpectationsWereMet())

		requeued, err = repo.ResetTerminallyFailedBySource(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "bcast-123", nil)
		require.NoError(t, err)
		assert.Equal(t, int64(0), requeued)
	})

	t.Run("DeleteTerminallyFailedOlderThan spares recent and non-terminal rows", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`DELETE FROM email_queue.*next_retry_at IS NULL.*processed_at <`).
			WillReturnResult(sqlmock.NewResult(0, 4))

		deleted, err := repo.DeleteTerminallyFailedOlderThan(ctx, "workspace-123", 7)
		require.NoError(t, err)
		assert.Equal(t, int64(4), deleted)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// MoveAside is ReleaseClaimUntil that also writes how many times the row has been moved aside into
// its payload, in the same statement, so the count lives on the row and survives a restart.
func TestEmailQueueRepository_MoveAside(t *testing.T) {
	ctx := context.Background()

	t.Run("gives the row back, due at the given time, with the count on its payload", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		retryAt := time.Date(2026, 12, 11, 17, 0, 0, 0, time.UTC)
		mock.ExpectExec(regexp.QuoteMeta(moveAsideSQL)).
			WithArgs("entry-123", "integration-old", "claim released: history", retryAt, 3).
			WillReturnResult(sqlmock.NewResult(0, 1))

		require.NoError(t, repo.MoveAside(ctx, "workspace-123", "entry-123", "integration-old", "claim released: history", retryAt, 3))
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("the statement is a release that also writes the count, and touches only that integration's claim", func(t *testing.T) {
		sql := strings.Join(strings.Fields(moveAsideSQL), " ")
		assert.Contains(t, sql, "SET status = 'pending'")
		assert.Contains(t, sql, "attempts = LEAST(GREATEST(attempts - 1, 0), GREATEST(max_attempts - 1, 0))")
		assert.Contains(t, sql, "next_retry_at = $4::timestamptz")
		assert.Contains(t, sql, "payload = jsonb_set(payload, '{moved_aside}', to_jsonb($5::int))")
		assert.Contains(t, sql, "WHERE id = $1 AND status = 'processing' AND integration_id = $2")
	})

	t.Run("a revived row starts its count again", func(t *testing.T) {
		assert.Contains(t, strings.Join(strings.Fields(resetTerminallyFailedBySourceSQL), " "), ") - 'moved_aside',")
	})

	t.Run("handles database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(regexp.QuoteMeta(moveAsideSQL)).WillReturnError(errors.New("database error"))
		err := repo.MoveAside(ctx, "workspace-123", "entry-123", "integration-old", "x", time.Now(), 1)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to move the email aside")
	})
}
