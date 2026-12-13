package repository

import (
	"context"
	"encoding/json"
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

// The queue is read lowest priority number first, then oldest first. An automation email from a
// high priority step carries domain.EmailQueuePriorityHigh, so it comes ahead of a backlog of
// marketing rows however much newer it is. That ordering lives in the fetch statements: these
// tests pin it in all of them.

const emailQueueOrder = `ORDER BY priority ASC, created_at ASC`

func TestEmailQueueFetchSQL_OrdersByPriorityThenAge(t *testing.T) {
	excludedFilter, _ := excludedGroupsFilter([]domain.DestinationGroup{domain.DestinationGroupGmail})

	statements := map[string]string{
		"integration":                    fetchPendingForIntegrationSQL,
		"integration, groups left out":   dueRowsSQL(excludedFilter),
		"orphans of deleted integration": fetchPendingOrphansSQL,
	}

	for name, sql := range statements {
		t.Run(name, func(t *testing.T) {
			// One ORDER BY in each of the three eligibility branches, and one on the outer
			// select that its limit applies to.
			assert.Equal(t, 4, strings.Count(sql, emailQueueOrder), "priority first, then age, in every branch and the outer select")
			assert.Equal(t, 4, strings.Count(sql, "ORDER BY"), "no ordering by anything else")
			assert.NotContains(t, sql, "created_at ASC, priority", "age must not come before priority")
			assert.NotContains(t, sql, "priority DESC")
			outer := sql[strings.LastIndex(sql, "ORDER BY"):]
			assert.Regexp(t, `^`+regexp.QuoteMeta(emailQueueOrder)+`\s+LIMIT \$2\s*$`, outer, "the limit takes the first rows of that order")
			// The lock is taken on the candidate scan itself: in each branch, FOR UPDATE
			// SKIP LOCKED sits above the sort and below the limit, so a branch skips the
			// rows another instance holds at the head of its index and keeps reading
			// until it has its limit of unlocked rows. The outer select locks nothing
			// — the branches already hold its rows.
			assert.Equal(t, 3, strings.Count(sql, "FOR UPDATE SKIP LOCKED"), "each of the three branches locks its candidate scan")
			assert.NotContains(t, outer, "FOR UPDATE", "the outer select locks nothing: the branches hold the rows it returns")
		})
	}
}

func TestEmailQueueRepository_Enqueue_KeepsTheHighPriority(t *testing.T) {
	ctx := context.Background()

	for _, tt := range []struct {
		name     string
		priority int
		want     int
	}{
		{"a high priority row is stored as high", domain.EmailQueuePriorityHigh, domain.EmailQueuePriorityHigh},
		{"a marketing row is stored as marketing", domain.EmailQueuePriorityMarketing, domain.EmailQueuePriorityMarketing},
		{"a row with no priority is stored as marketing", 0, domain.EmailQueuePriorityMarketing},
		{"a recency band row is stored as the band it was queued with", domain.RecencyPriorityNormalBase + 2, domain.RecencyPriorityNormalBase + 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, cleanup := testutil.SetupMockDB(t)
			defer cleanup()
			repo := NewEmailQueueRepositoryWithDB(db)

			entry := &domain.EmailQueueEntry{
				ID:           "entry-1",
				Priority:     tt.priority,
				SourceType:   domain.EmailQueueSourceAutomation,
				SourceID:     "automation-001",
				ContactEmail: "welcome@example.com",
			}

			mock.ExpectBegin()
			mock.ExpectExec(`INSERT INTO email_queue`).
				WithArgs(
					"entry-1",
					domain.EmailQueueStatusPending,
					tt.want,
					sqlmock.AnyArg(), sqlmock.AnyArg(),
					sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
					sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
					sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
				).
				WillReturnResult(sqlmock.NewResult(1, 1))
			mock.ExpectCommit()

			require.NoError(t, repo.Enqueue(ctx, "workspace-123", []*domain.EmailQueueEntry{entry}))
			assert.Equal(t, tt.want, entry.Priority)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// A newer high priority row stands before older marketing rows in what the database answers, and
// the fetch hands the rows back in that order with their priorities, for the worker to send in
// that order.
func TestEmailQueueRepository_FetchPendingForIntegration_HighBeforeOlderMarketing(t *testing.T) {
	ctx := context.Background()
	db, mock, cleanup := testutil.SetupMockDB(t)
	defer cleanup()
	repo := NewEmailQueueRepositoryWithDB(db)

	now := time.Now().UTC()
	payloadJSON, _ := json.Marshal(domain.EmailQueuePayload{FromAddress: "sender@example.com"})
	mock.ExpectQuery(`(?s)SELECT .+ FROM due_pending`).
		WithArgs("integ-1", 3).
		WillReturnRows(sqlmock.NewRows(emailQueueRowColumns).
			AddRow("welcome", "pending", domain.EmailQueuePriorityHigh, "automation", "auto-1", "integ-1", "smtp",
				"new@example.com", "msg-3", "tpl-1", payloadJSON, "", false, 0, 3, nil, nil, now, now, nil).
			AddRow("cold-1", "pending", domain.EmailQueuePriorityMarketing, "automation", "auto-2", "integ-1", "smtp",
				"cold1@example.com", "msg-1", "tpl-2", payloadJSON, "", false, 0, 3, nil, nil, now.Add(-2*time.Hour), now, nil).
			AddRow("cold-2", "pending", domain.EmailQueuePriorityMarketing, "automation", "auto-2", "integ-1", "smtp",
				"cold2@example.com", "msg-2", "tpl-2", payloadJSON, "", false, 0, 3, nil, nil, now.Add(-time.Hour), now, nil))

	entries, err := repo.FetchPendingForIntegration(ctx, "workspace-123", "integ-1", 3)

	require.NoError(t, err)
	require.Len(t, entries, 3)
	assert.Equal(t, []string{"welcome", "cold-1", "cold-2"}, []string{entries[0].ID, entries[1].ID, entries[2].ID})
	assert.Equal(t, []int{domain.EmailQueuePriorityHigh, domain.EmailQueuePriorityMarketing, domain.EmailQueuePriorityMarketing},
		[]int{entries[0].Priority, entries[1].Priority, entries[2].Priority})
	assert.True(t, entries[0].CreatedAt.After(entries[1].CreatedAt), "the high priority row is the newest")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// A step with a recency setting queues its rows across the priority numbers of its band
// (a normal step with two tiers writes 5, 6 and 7). The fetch hands them back in that
// order with their priorities: the same ORDER BY the numbers above pin, on the numbers
// the band spells.
func TestEmailQueueRepository_FetchPendingForIntegration_RecencyBandsInOrder(t *testing.T) {
	ctx := context.Background()
	db, mock, cleanup := testutil.SetupMockDB(t)
	defer cleanup()
	repo := NewEmailQueueRepositoryWithDB(db)

	now := time.Now().UTC()
	payloadJSON, _ := json.Marshal(domain.EmailQueuePayload{FromAddress: "sender@example.com"})
	active := domain.RecencyPriorityNormalBase
	dormant := domain.RecencyPriorityNormalBase + 1
	archive := domain.RecencyPriorityNormalBase + 2
	mock.ExpectQuery(`(?s)SELECT .+ FROM due_pending`).
		WithArgs("integ-1", 3).
		WillReturnRows(sqlmock.NewRows(emailQueueRowColumns).
			AddRow("active-1", "pending", active, "automation", "auto-1", "integ-1", "smtp",
				"active@example.com", "msg-3", "tpl-1", payloadJSON, "", false, 0, 3, nil, nil, now, now, nil).
			AddRow("dormant-1", "pending", dormant, "automation", "auto-1", "integ-1", "smtp",
				"dormant@example.com", "msg-2", "tpl-1", payloadJSON, "", false, 0, 3, nil, nil, now.Add(-2*time.Hour), now, nil).
			AddRow("archive-1", "pending", archive, "automation", "auto-1", "integ-1", "smtp",
				"archive@example.com", "msg-1", "tpl-1", payloadJSON, "", false, 0, 3, nil, nil, now.Add(-3*time.Hour), now, nil))

	entries, err := repo.FetchPendingForIntegration(ctx, "workspace-123", "integ-1", 3)

	require.NoError(t, err)
	require.Len(t, entries, 3)
	assert.Equal(t, []string{"active-1", "dormant-1", "archive-1"}, []string{entries[0].ID, entries[1].ID, entries[2].ID})
	assert.Equal(t, []int{active, dormant, archive},
		[]int{entries[0].Priority, entries[1].Priority, entries[2].Priority})
	assert.True(t, entries[0].CreatedAt.After(entries[1].CreatedAt), "the freshest band's row is the newest")
	assert.NoError(t, mock.ExpectationsWereMet())
}
