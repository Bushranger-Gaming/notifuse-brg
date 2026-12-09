package repository

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMessageHistoryRepository_GetAutomationStats(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()

	stepColumns := []string{
		"template_id", "template_name", "template_subject",
		"total_sent", "total_delivered", "total_failed", "total_opened",
		"total_clicked", "total_bounced", "total_complained", "total_unsubscribed",
		"total_opens_tracked", "total_clicks_tracked",
	}

	t.Run("groups steps by template and sums the totals", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), "workspace-123").
			Return(db, nil)

		rows := sqlmock.NewRows(stepColumns).
			AddRow("tpl-welcome", "Welcome email", "Welcome aboard",
				100, 90, 2, 50, 30, 1, 0, 1, 95, 95).
			AddRow("tpl-day3", "Day 3 nudge", "Still interested?",
				80, 72, 1, 20, 8, 0, 0, 0, nil, nil)

		mock.ExpectQuery(`SELECT .* FROM message_history mh .*WHERE mh\.automation_id = \$1`).
			WithArgs("auto-123", nil, nil).
			WillReturnRows(rows)

		result, err := repo.GetAutomationStats(ctx, "workspace-123", "auto-123", nil, nil)
		require.NoError(t, err)
		require.NotNil(t, result)

		require.Len(t, result.Steps, 2)
		assert.Equal(t, "tpl-welcome", result.Steps[0].TemplateID)
		assert.Equal(t, "Welcome email", result.Steps[0].TemplateName)
		assert.Equal(t, "Welcome aboard", result.Steps[0].TemplateSubject)
		assert.Equal(t, 100, result.Steps[0].Stats.TotalSent)
		assert.Equal(t, 50, result.Steps[0].Stats.TotalOpened)
		assert.Equal(t, 95, result.Steps[0].Stats.TotalOpensTracked)
		assert.Equal(t, "tpl-day3", result.Steps[1].TemplateID)
		// NULL tracked sums read as 0, exactly as GetBroadcastStats reads them.
		assert.Equal(t, 0, result.Steps[1].Stats.TotalOpensTracked)

		// Totals are the sum over the steps, so they agree with the broadcast totals
		// query run over the same rows.
		assert.Equal(t, 180, result.Totals.TotalSent)
		assert.Equal(t, 162, result.Totals.TotalDelivered)
		assert.Equal(t, 3, result.Totals.TotalFailed)
		assert.Equal(t, 70, result.Totals.TotalOpened)
		assert.Equal(t, 38, result.Totals.TotalClicked)
		assert.Equal(t, 1, result.Totals.TotalBounced)
		assert.Equal(t, 0, result.Totals.TotalComplained)
		assert.Equal(t, 1, result.Totals.TotalUnsubscribed)
		assert.Equal(t, 95, result.Totals.TotalOpensTracked)
		assert.Equal(t, 95, result.Totals.TotalClicksTracked)
	})

	t.Run("each workspace reads its own automation", func(t *testing.T) {
		// Two workspaces, one automation id per workspace: the stats come from the
		// workspace's own database (GetConnection) and the query binds that
		// workspace's automation_id, so the two cannot see each other's rows.
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), "workspace-a").
			Return(db, nil)
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), "workspace-b").
			Return(db, nil)

		rowsA := sqlmock.NewRows(stepColumns).
			AddRow("tpl-a", "Flow A step", "Subject A",
				10, 10, 0, 4, 2, 0, 0, 0, 10, 10)
		mock.ExpectQuery(`SELECT .* FROM message_history mh .*WHERE mh\.automation_id = \$1`).
			WithArgs("auto-a", nil, nil).
			WillReturnRows(rowsA)

		rowsB := sqlmock.NewRows(stepColumns).
			AddRow("tpl-b", "Flow B step", "Subject B",
				7, 7, 0, 1, 0, 0, 0, 0, 7, 7)
		mock.ExpectQuery(`SELECT .* FROM message_history mh .*WHERE mh\.automation_id = \$1`).
			WithArgs("auto-b", nil, nil).
			WillReturnRows(rowsB)

		resultA, err := repo.GetAutomationStats(ctx, "workspace-a", "auto-a", nil, nil)
		require.NoError(t, err)
		resultB, err := repo.GetAutomationStats(ctx, "workspace-b", "auto-b", nil, nil)
		require.NoError(t, err)

		assert.Equal(t, 10, resultA.Totals.TotalSent)
		assert.Equal(t, "tpl-a", resultA.Steps[0].TemplateID)
		assert.Equal(t, 7, resultB.Totals.TotalSent)
		assert.Equal(t, "tpl-b", resultB.Steps[0].TemplateID)
	})

	t.Run("passes the created_at range to the query", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), "workspace-123").
			Return(db, nil)

		from := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
		to := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)

		rows := sqlmock.NewRows(stepColumns).
			AddRow("tpl-welcome", "Welcome email", "Welcome aboard",
				5, 5, 0, 1, 1, 0, 0, 0, 5, 5)

		mock.ExpectQuery(`SELECT .* FROM message_history mh .*WHERE mh\.automation_id = \$1`).
			WithArgs("auto-123", from, to).
			WillReturnRows(rows)

		result, err := repo.GetAutomationStats(ctx, "workspace-123", "auto-123", &from, &to)
		require.NoError(t, err)
		require.Len(t, result.Steps, 1)
		assert.Equal(t, 5, result.Totals.TotalSent)
	})

	t.Run("deleted template keeps its step without a name", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), "workspace-123").
			Return(db, nil)

		rows := sqlmock.NewRows(stepColumns).
			AddRow("tpl-gone", nil, nil,
				0, 0, 3, nil, nil, nil, nil, nil, nil, nil)

		mock.ExpectQuery(`SELECT .* FROM message_history mh .*WHERE mh\.automation_id = \$1`).
			WithArgs("auto-123", nil, nil).
			WillReturnRows(rows)

		result, err := repo.GetAutomationStats(ctx, "workspace-123", "auto-123", nil, nil)
		require.NoError(t, err)
		require.Len(t, result.Steps, 1)
		assert.Equal(t, "tpl-gone", result.Steps[0].TemplateID)
		assert.Empty(t, result.Steps[0].TemplateName)
		assert.Empty(t, result.Steps[0].TemplateSubject)
		assert.Equal(t, 3, result.Steps[0].Stats.TotalFailed)
		assert.Equal(t, 3, result.Totals.TotalFailed)
	})

	t.Run("no messages returns empty steps and zero totals", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), "workspace-123").
			Return(db, nil)

		mock.ExpectQuery(`SELECT .* FROM message_history mh .*WHERE mh\.automation_id = \$1`).
			WithArgs("auto-123", nil, nil).
			WillReturnRows(sqlmock.NewRows(stepColumns))

		result, err := repo.GetAutomationStats(ctx, "workspace-123", "auto-123", nil, nil)
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Empty(t, result.Steps)
		assert.Equal(t, 0, result.Totals.TotalSent)
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), "workspace-123").
			Return(nil, errors.New("connection error"))

		result, err := repo.GetAutomationStats(ctx, "workspace-123", "auto-123", nil, nil)
		require.Error(t, err)
		require.Nil(t, result)
		require.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("scan error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), "workspace-123").
			Return(db, nil)

		rows := sqlmock.NewRows(stepColumns).
			AddRow("tpl-welcome", "Welcome email", "Welcome aboard",
				"not-a-number", 0, 0, 0, 0, 0, 0, 0, 0, 0)

		mock.ExpectQuery(`SELECT .* FROM message_history mh .*WHERE mh\.automation_id = \$1`).
			WithArgs("auto-123", nil, nil).
			WillReturnRows(rows)

		result, err := repo.GetAutomationStats(ctx, "workspace-123", "auto-123", nil, nil)
		require.Error(t, err)
		require.Nil(t, result)
		require.Contains(t, err.Error(), "failed to scan automation stats")
	})
}

// The sqlmock aggregates above are fabricated rows, so they cannot catch a wrong
// join or aggregation in the SQL itself. These tests pin the query text: the
// version-resolution join (automation queue sends record template_version 0, which
// must resolve to the newest non-deleted version), the automation filter that
// scopes every row, the created_at range bounds, and the unique-link counting
// expression. The behaviour on real Kanga data is checked after deploy.
func TestMessageHistoryRepository_GetAutomationStatsSQLShape(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()

	stepColumns := []string{
		"template_id", "template_name", "template_subject",
		"total_sent", "total_delivered", "total_failed", "total_opened",
		"total_clicked", "total_bounced", "total_complained", "total_unsubscribed",
		"total_opens_tracked", "total_clicks_tracked",
	}

	expectConnection := func() {
		// The workspace filter: every query goes through its own workspace database.
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), "workspace-123").
			Return(db, nil)
	}

	t.Run("joins the recorded version when template_version is set", func(t *testing.T) {
		expectConnection()

		mock.ExpectQuery(
			`LEFT JOIN templates t ON t\.id = mh\.template_id` +
				`[\s\S]*WHEN COALESCE\(mh\.template_version, 0\) > 0 THEN mh\.template_version` +
				`[\s\S]*WHERE mh\.automation_id = \$1` +
				`[\s\S]*GROUP BY mh\.template_id`,
		).
			WithArgs("auto-123", nil, nil).
			WillReturnRows(sqlmock.NewRows(stepColumns))

		result, err := repo.GetAutomationStats(ctx, "workspace-123", "auto-123", nil, nil)
		require.NoError(t, err)
		require.Empty(t, result.Steps)
	})

	t.Run("resolves template_version 0 to the newest non-deleted version", func(t *testing.T) {
		expectConnection()

		mock.ExpectQuery(
			`ELSE \(` +
				`[\s\S]*SELECT MAX\(v\.version\) FROM templates v` +
				`[\s\S]*WHERE v\.id = mh\.template_id AND v\.deleted_at IS NULL` +
				`[\s\S]*WHERE mh\.automation_id = \$1`,
		).
			WithArgs("auto-123", nil, nil).
			WillReturnRows(sqlmock.NewRows(stepColumns))

		result, err := repo.GetAutomationStats(ctx, "workspace-123", "auto-123", nil, nil)
		require.NoError(t, err)
		require.Empty(t, result.Steps)
	})

	t.Run("bounds the range on created_at in date order, to exclusive", func(t *testing.T) {
		expectConnection()

		from := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
		to := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)

		mock.ExpectQuery(
			`WHERE mh\.automation_id = \$1` +
				`[\s\S]*mh\.created_at >= \$2` +
				`[\s\S]*mh\.created_at < \$3`,
		).
			WithArgs("auto-123", &from, &to).
			WillReturnRows(sqlmock.NewRows(stepColumns))

		_, err := repo.GetAutomationStats(ctx, "workspace-123", "auto-123", &from, &to)
		require.NoError(t, err)
	})
}

func TestMessageHistoryRepository_GetAutomationLinkStatsSQLShape(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()

	t.Run("counts unique clicks per message and sums the per-URL totals", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), "workspace-123").
			Return(db, nil)

		mock.ExpectQuery(
			`COALESCE\(SUM\(\(e\.value->>'count'\)::int\), 0\) AS total_clicks` +
				`[\s\S]*COUNT\(\*\) AS unique_clicks` +
				`[\s\S]*WHERE automation_id = \$1` +
				`[\s\S]*LIMIT 200`,
		).
			WithArgs("auto-123", "", nil, nil).
			WillReturnRows(sqlmock.NewRows([]string{"url", "total_clicks", "unique_clicks"}))

		stats, err := repo.GetAutomationLinkStats(ctx, "workspace-123", "auto-123", "", nil, nil)
		require.NoError(t, err)
		require.Empty(t, stats)
	})
}

func TestMessageHistoryRepository_GetAutomationLinkStats(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	automationID := "auto-123"

	t.Run("whole flow when no template is given", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		rows := sqlmock.NewRows([]string{"url", "total_clicks", "unique_clicks"}).
			AddRow("https://example.com/promo", int64(9), int64(6)).
			AddRow("https://example.com/help", int64(1), int64(1))

		mock.ExpectQuery(`SELECT .* FROM message_history .*WHERE automation_id = \$1`).
			WithArgs(automationID, "", nil, nil).
			WillReturnRows(rows)

		stats, err := repo.GetAutomationLinkStats(ctx, workspaceID, automationID, "", nil, nil)
		require.NoError(t, err)
		require.Len(t, stats, 2)
		assert.Equal(t, domain.LinkClickStats{URL: "https://example.com/promo", TotalClicks: 9, UniqueClicks: 6}, stats[0])
		assert.Equal(t, domain.LinkClickStats{URL: "https://example.com/help", TotalClicks: 1, UniqueClicks: 1}, stats[1])
	})

	t.Run("scopes to one step and range when given", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		from := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
		to := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)

		rows := sqlmock.NewRows([]string{"url", "total_clicks", "unique_clicks"}).
			AddRow("https://example.com/promo", int64(4), int64(2))

		mock.ExpectQuery(`SELECT .* FROM message_history .*WHERE automation_id = \$1`).
			WithArgs(automationID, "tpl-welcome", &from, &to).
			WillReturnRows(rows)

		stats, err := repo.GetAutomationLinkStats(ctx, workspaceID, automationID, "tpl-welcome", &from, &to)
		require.NoError(t, err)
		require.Len(t, stats, 1)
		assert.Equal(t, domain.LinkClickStats{URL: "https://example.com/promo", TotalClicks: 4, UniqueClicks: 2}, stats[0])
	})

	t.Run("no clicked links returns empty slice", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		mock.ExpectQuery(`SELECT .* FROM message_history .*WHERE automation_id = \$1`).
			WithArgs(automationID, "", nil, nil).
			WillReturnRows(sqlmock.NewRows([]string{"url", "total_clicks", "unique_clicks"}))

		stats, err := repo.GetAutomationLinkStats(ctx, workspaceID, automationID, "", nil, nil)
		require.NoError(t, err)
		require.NotNil(t, stats)
		require.Empty(t, stats)
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("connection error"))

		stats, err := repo.GetAutomationLinkStats(ctx, workspaceID, automationID, "", nil, nil)
		require.Error(t, err)
		require.Nil(t, stats)
		require.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("query error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		mock.ExpectQuery(`SELECT .* FROM message_history .*WHERE automation_id = \$1`).
			WithArgs(automationID, "", nil, nil).
			WillReturnError(errors.New("query error"))

		stats, err := repo.GetAutomationLinkStats(ctx, workspaceID, automationID, "", nil, nil)
		require.Error(t, err)
		require.Nil(t, stats)
		require.Contains(t, err.Error(), "failed to get automation link stats")
	})
}
