package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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

// expectedAutomationsSummarySQL is the whole statement GetLiveAutomationsSummary sends,
// written out here rather than built from the production constants: a change to the
// join, the range placement, the filters or any sum has to be made in two places, on
// purpose. Whitespace is normalised before the comparison, nothing else is.
const expectedAutomationsSummarySQL = `
	SELECT a.id,
	SUM(CASE WHEN sent_at IS NOT NULL AND failed_at IS NULL THEN 1 ELSE 0 END) as total_sent,
	SUM(CASE WHEN delivered_at IS NOT NULL THEN 1 ELSE 0 END) as total_delivered,
	SUM(CASE WHEN failed_at IS NOT NULL THEN 1 ELSE 0 END) as total_failed,
	SUM(CASE WHEN opened_at IS NOT NULL THEN 1 ELSE 0 END) as total_opened,
	SUM(CASE WHEN clicked_at IS NOT NULL THEN 1 ELSE 0 END) as total_clicked,
	SUM(CASE WHEN bounced_at IS NOT NULL THEN 1 ELSE 0 END) as total_bounced,
	SUM(CASE WHEN complained_at IS NOT NULL THEN 1 ELSE 0 END) as total_complained,
	SUM(CASE WHEN unsubscribed_at IS NOT NULL THEN 1 ELSE 0 END) as total_unsubscribed,
	SUM(CASE WHEN sent_at IS NOT NULL AND failed_at IS NULL AND opens_tracked IS NOT FALSE THEN 1 ELSE 0 END) as total_opens_tracked,
	SUM(CASE WHEN sent_at IS NOT NULL AND failed_at IS NULL AND clicks_tracked IS NOT FALSE THEN 1 ELSE 0 END) as total_clicks_tracked
	FROM automations a
	LEFT JOIN message_history mh ON mh.automation_id = a.id
		AND ($1::timestamptz IS NULL OR mh.sent_at >= $1)
		AND ($2::timestamptz IS NULL OR mh.sent_at <= $2)
	WHERE a.workspace_id = $3
	  AND a.status = $4
	  AND a.deleted_at IS NULL
	GROUP BY a.id
	ORDER BY a.id
`

// sqlEqualMatcher accepts a query only when it equals the expected text, up to
// whitespace. sqlmock's default matcher is a regexp, which would let a changed WHERE
// clause through.
var sqlEqualMatcher = sqlmock.QueryMatcherFunc(func(expected, actual string) error {
	if normalizeSQL(expected) != normalizeSQL(actual) {
		return fmt.Errorf("query text differs.\nexpected: %s\nactual:   %s", normalizeSQL(expected), normalizeSQL(actual))
	}
	return nil
})

var automationsSummaryColumns = []string{
	"id",
	"total_sent", "total_delivered", "total_failed", "total_opened",
	"total_clicked", "total_bounced", "total_complained", "total_unsubscribed",
	"total_opens_tracked", "total_clicks_tracked",
}

func setupAutomationsSummaryTest(t *testing.T) (*mocks.MockWorkspaceRepository, *MessageHistoryRepository, sqlmock.Sqlmock, *sql.DB) {
	t.Helper()
	ctrl := gomock.NewController(t)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlEqualMatcher))
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Close()
		ctrl.Finish()
	})

	return mockWorkspaceRepo, NewMessageHistoryRepository(mockWorkspaceRepo), mock, db
}

func TestMessageHistoryRepository_GetLiveAutomationsSummary(t *testing.T) {
	ctx := context.Background()

	t.Run("sends one statement with the pinned text and arguments, no range", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db := setupAutomationsSummaryTest(t)
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), "workspace-123").Return(db, nil)

		// Exactly one ExpectQuery: a second query for any automation would fail with
		// "all expectations were already fulfilled", so this also pins "never N queries".
		mock.ExpectQuery(expectedAutomationsSummarySQL).
			WithArgs(nil, nil, "workspace-123", "live").
			WillReturnRows(sqlmock.NewRows(automationsSummaryColumns).
				AddRow("auto-a", 100, 90, 2, 50, 30, 1, 0, 1, 95, 90).
				AddRow("auto-b", 80, 0, 0, 20, 8, 0, 0, 0, 80, 80))

		got, err := repo.GetLiveAutomationsSummary(ctx, "workspace-123", nil, nil)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())

		require.Len(t, got, 2)
		assert.Equal(t, "auto-a", got[0].AutomationID)
		assert.Equal(t, domain.MessageHistoryStatusSum{
			TotalSent: 100, TotalDelivered: 90, TotalFailed: 2, TotalOpened: 50,
			TotalClicked: 30, TotalBounced: 1, TotalComplained: 0, TotalUnsubscribed: 1,
			TotalOpensTracked: 95, TotalClicksTracked: 90,
		}, got[0].Stats)
		assert.Equal(t, "auto-b", got[1].AutomationID)
		assert.Equal(t, 80, got[1].Stats.TotalSent)
		assert.Equal(t, 80, got[1].Stats.TotalClicksTracked)
	})

	t.Run("passes the sent_at range as the first two arguments", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db := setupAutomationsSummaryTest(t)
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), "workspace-123").Return(db, nil)

		from := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
		to := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
		mock.ExpectQuery(expectedAutomationsSummarySQL).
			WithArgs(from, to, "workspace-123", "live").
			WillReturnRows(sqlmock.NewRows(automationsSummaryColumns).
				AddRow("auto-a", 5, 5, 0, 1, 1, 0, 0, 0, 5, 5))

		got, err := repo.GetLiveAutomationsSummary(ctx, "workspace-123", &from, &to)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
		require.Len(t, got, 1)
		assert.Equal(t, 5, got[0].Stats.TotalSent)
	})

	t.Run("a live flow with no messages arrives as zeros", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db := setupAutomationsSummaryTest(t)
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), "workspace-123").Return(db, nil)

		// The LEFT JOIN's null-extended row sums to 0 in every column; a NULL sum (a
		// driver answering NULL) reads as 0 as well, the way GetAutomationStats reads it.
		mock.ExpectQuery(expectedAutomationsSummarySQL).
			WithArgs(nil, nil, "workspace-123", "live").
			WillReturnRows(sqlmock.NewRows(automationsSummaryColumns).
				AddRow("auto-quiet", 0, 0, 0, 0, 0, 0, 0, 0, 0, 0).
				AddRow("auto-null", nil, nil, nil, nil, nil, nil, nil, nil, nil, nil))

		got, err := repo.GetLiveAutomationsSummary(ctx, "workspace-123", nil, nil)
		require.NoError(t, err)
		require.Len(t, got, 2)
		assert.Equal(t, domain.MessageHistoryStatusSum{}, got[0].Stats)
		assert.Equal(t, domain.MessageHistoryStatusSum{}, got[1].Stats)
	})

	t.Run("no live flow answers an empty, non-nil list", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db := setupAutomationsSummaryTest(t)
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), "workspace-123").Return(db, nil)
		mock.ExpectQuery(expectedAutomationsSummarySQL).
			WithArgs(nil, nil, "workspace-123", "live").
			WillReturnRows(sqlmock.NewRows(automationsSummaryColumns))

		got, err := repo.GetLiveAutomationsSummary(ctx, "workspace-123", nil, nil)
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Empty(t, got)
	})

	t.Run("each workspace binds its own id and reads its own connection", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db := setupAutomationsSummaryTest(t)
		dbB, mockB, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlEqualMatcher))
		require.NoError(t, err)
		defer func() { _ = dbB.Close() }()

		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), "workspace-a").Return(db, nil)
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), "workspace-b").Return(dbB, nil)

		mock.ExpectQuery(expectedAutomationsSummarySQL).
			WithArgs(nil, nil, "workspace-a", "live").
			WillReturnRows(sqlmock.NewRows(automationsSummaryColumns).
				AddRow("auto-a", 10, 10, 0, 4, 2, 0, 0, 0, 10, 10))
		mockB.ExpectQuery(expectedAutomationsSummarySQL).
			WithArgs(nil, nil, "workspace-b", "live").
			WillReturnRows(sqlmock.NewRows(automationsSummaryColumns).
				AddRow("auto-b", 7, 7, 0, 1, 0, 0, 0, 0, 7, 7))

		gotA, err := repo.GetLiveAutomationsSummary(ctx, "workspace-a", nil, nil)
		require.NoError(t, err)
		gotB, err := repo.GetLiveAutomationsSummary(ctx, "workspace-b", nil, nil)
		require.NoError(t, err)

		require.NoError(t, mock.ExpectationsWereMet())
		require.NoError(t, mockB.ExpectationsWereMet())
		require.Len(t, gotA, 1)
		require.Len(t, gotB, 1)
		assert.Equal(t, "auto-a", gotA[0].AutomationID)
		assert.Equal(t, 10, gotA[0].Stats.TotalSent)
		assert.Equal(t, "auto-b", gotB[0].AutomationID)
		assert.Equal(t, 7, gotB[0].Stats.TotalSent)
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo, repo, _, _ := setupAutomationsSummaryTest(t)
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), "workspace-123").Return(nil, errors.New("connection error"))

		got, err := repo.GetLiveAutomationsSummary(ctx, "workspace-123", nil, nil)
		require.Error(t, err)
		assert.Nil(t, got)
		assert.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("query error", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db := setupAutomationsSummaryTest(t)
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), "workspace-123").Return(db, nil)
		mock.ExpectQuery(expectedAutomationsSummarySQL).
			WithArgs(nil, nil, "workspace-123", "live").
			WillReturnError(errors.New("boom"))

		got, err := repo.GetLiveAutomationsSummary(ctx, "workspace-123", nil, nil)
		require.Error(t, err)
		assert.Nil(t, got)
		assert.Contains(t, err.Error(), "failed to get automations summary")
	})

	t.Run("scan error", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db := setupAutomationsSummaryTest(t)
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), "workspace-123").Return(db, nil)
		mock.ExpectQuery(expectedAutomationsSummarySQL).
			WithArgs(nil, nil, "workspace-123", "live").
			WillReturnRows(sqlmock.NewRows(automationsSummaryColumns).
				AddRow("auto-a", "not-a-number", 0, 0, 0, 0, 0, 0, 0, 0, 0))

		got, err := repo.GetLiveAutomationsSummary(ctx, "workspace-123", nil, nil)
		require.Error(t, err)
		assert.Nil(t, got)
		assert.Contains(t, err.Error(), "failed to scan automations summary")
	})

	t.Run("row iteration error", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db := setupAutomationsSummaryTest(t)
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), "workspace-123").Return(db, nil)
		mock.ExpectQuery(expectedAutomationsSummarySQL).
			WithArgs(nil, nil, "workspace-123", "live").
			WillReturnRows(sqlmock.NewRows(automationsSummaryColumns).
				AddRow("auto-a", 1, 1, 0, 0, 0, 0, 0, 0, 1, 1).
				RowError(0, errors.New("connection reset")))

		got, err := repo.GetLiveAutomationsSummary(ctx, "workspace-123", nil, nil)
		require.Error(t, err)
		assert.Nil(t, got)
		assert.Contains(t, err.Error(), "failed to iterate automations summary")
	})

	t.Run("the pinned text really rejects a different statement", func(t *testing.T) {
		// Guards the guard: a matcher that accepted anything would make every case
		// above vacuous. An inner JOIN (which drops the live flows with no message) and a
		// dropped workspace filter must not match, the real statement must.
		production := liveAutomationsSummaryQuery
		require.NoError(t, sqlEqualMatcher(expectedAutomationsSummarySQL, production))

		innerJoin := strings.Replace(expectedAutomationsSummarySQL, "LEFT JOIN", "JOIN", 1)
		require.NotEqual(t, expectedAutomationsSummarySQL, innerJoin)
		assert.Error(t, sqlEqualMatcher(innerJoin, production))

		noWorkspace := strings.Replace(expectedAutomationsSummarySQL, "a.workspace_id = $3", "TRUE", 1)
		require.NotEqual(t, expectedAutomationsSummarySQL, noWorkspace)
		assert.Error(t, sqlEqualMatcher(noWorkspace, production))
	})
}
