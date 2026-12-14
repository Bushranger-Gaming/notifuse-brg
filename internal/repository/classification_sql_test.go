package repository

import (
	"context"
	"database/sql/driver"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The statements below were changed to carry the classification columns. Each
// test pins the FULL text of the statement and the FULL argument list, and then
// checks that the statement uses exactly the placeholders the code binds. A
// placeholder/argument drift (the template update once bound 15 arguments to 14
// placeholders) passes a substring match and a Go-side argument check and only
// fails on a real PostgreSQL.

// updateTemplateSQL is the statement UpdateTemplate must execute.
const updateTemplateSQL = `
		WITH curr AS (
			SELECT COALESCE(MAX(version), 0) AS max_v
			FROM templates
			WHERE id = $1
		)
		INSERT INTO templates (
			id, name, version, channel, email, web, category, tags,
			template_macro_id, integration_id, test_data, settings, translations,
			created_at, updated_at
		)
		SELECT
			$1, $2, curr.max_v + 1, $3, $4, $5, $6, $7,
			$8, $9, $10, $11, $12,
			$13, $14
		FROM curr
		WHERE $15 = 0 OR curr.max_v = $15
		RETURNING version
	`

func TestTemplateRepository_UpdateTemplate_PinsFullStatementAndArgs(t *testing.T) {
	ctx := context.Background()
	db, mockSQL, recorder := newArityDB(t)
	mockWorkspaceRepo := new(MockWorkspaceRepository)
	mockWorkspaceRepo.On("GetConnection", ctx, "ws-1").Return(db, nil).Once()
	repo := NewTemplateRepository(mockWorkspaceRepo)

	tpl := createTestTemplate()
	tpl.Tags = []string{"welcome", "vip"}

	args := []driver.Value{
		tpl.ID, tpl.Name, tpl.Channel, mustMarshal(t, tpl.Email), nil, // $1..$5
		tpl.Category, pq.Array([]string{"welcome", "vip"}), // $6, $7: the tags travel with the new version
		nil, tpl.IntegrationID, mustMarshal(t, tpl.TestData), mustMarshal(t, tpl.Settings), // $8..$11
		sqlmock.AnyArg(), tpl.CreatedAt, sqlmock.AnyArg(), // $12..$14: translations, created_at, updated_at
		int64(2), // $15: base_version
	}
	mockSQL.ExpectQuery(updateTemplateSQL).
		WithArgs(args...).
		WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(int64(3)))

	require.NoError(t, repo.UpdateTemplate(ctx, "ws-1", tpl, 2))
	assert.Equal(t, int64(3), tpl.Version)
	require.NoError(t, mockSQL.ExpectationsWereMet())
	recorder.requireArity(t, 0, len(args))
}

func TestTemplateRepository_UpdateTemplate_NilTagsStoreAnEmptyArray(t *testing.T) {
	ctx := context.Background()
	db, mockSQL, recorder := newArityDB(t)
	mockWorkspaceRepo := new(MockWorkspaceRepository)
	mockWorkspaceRepo.On("GetConnection", ctx, "ws-1").Return(db, nil).Once()
	repo := NewTemplateRepository(mockWorkspaceRepo)

	tpl := createTestTemplate()
	tpl.Tags = nil

	args := []driver.Value{
		tpl.ID, tpl.Name, tpl.Channel, mustMarshal(t, tpl.Email), nil,
		tpl.Category, pq.Array([]string{}), // the column is NOT NULL
		nil, tpl.IntegrationID, mustMarshal(t, tpl.TestData), mustMarshal(t, tpl.Settings),
		sqlmock.AnyArg(), tpl.CreatedAt, sqlmock.AnyArg(),
		int64(0),
	}
	mockSQL.ExpectQuery(updateTemplateSQL).
		WithArgs(args...).
		WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(int64(1)))

	require.NoError(t, repo.UpdateTemplate(ctx, "ws-1", tpl, 0))
	require.NoError(t, mockSQL.ExpectationsWereMet())
	recorder.requireArity(t, 0, len(args))
}

// createTemplateSQL is the statement CreateTemplate must execute.
const createTemplateSQL = `
		INSERT INTO templates (
			id,
			name,
			version,
			channel,
			email,
			web,
			category,
			tags,
			template_macro_id,
			integration_id,
			test_data,
			settings,
			translations,
			created_at,
			updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
	`

func TestTemplateRepository_CreateTemplate_PinsFullStatementAndArgs(t *testing.T) {
	ctx := context.Background()
	db, mockSQL, recorder := newArityDB(t)
	mockWorkspaceRepo := new(MockWorkspaceRepository)
	mockWorkspaceRepo.On("GetConnection", ctx, "ws-1").Return(db, nil).Once()
	repo := NewTemplateRepository(mockWorkspaceRepo)

	tpl := createTestTemplate()
	tpl.Tags = []string{"welcome"}

	args := []driver.Value{
		tpl.ID, tpl.Name, int64(1), tpl.Channel, mustMarshal(t, tpl.Email), nil, // $1..$6
		tpl.Category, pq.Array([]string{"welcome"}), // $7, $8
		nil, tpl.IntegrationID, mustMarshal(t, tpl.TestData), mustMarshal(t, tpl.Settings), // $9..$12
		sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), // $13..$15: translations, created_at, updated_at
	}
	mockSQL.ExpectExec(createTemplateSQL).
		WithArgs(args...).
		WillReturnResult(sqlmock.NewResult(1, 1))

	require.NoError(t, repo.CreateTemplate(ctx, "ws-1", tpl))
	require.NoError(t, mockSQL.ExpectationsWereMet())
	recorder.requireArity(t, 0, len(args))
}

// The transactional notification statements.
func TestTransactionalNotificationRepository_WriteStatementsArePinned(t *testing.T) {
	ctx := context.Background()

	t.Run("create", func(t *testing.T) {
		mockWorkspaceRepo, repo, _, _, cleanup := setupTransactionalTest(t)
		defer cleanup()
		db, mockSQL, recorder := newArityDB(t)
		mockWorkspaceRepo.EXPECT().GetConnection(ctx, "ws-1").Return(db, nil)

		n := createSampleTransactionalNotification()
		args := []driver.Value{
			n.ID, n.Name, n.Description,
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), // channels, tracking_settings, metadata
			n.IntegrationID, pq.Array([]string{"onboarding"}),
			sqlmock.AnyArg(), sqlmock.AnyArg(), // created_at, updated_at
		}
		mockSQL.ExpectExec(`
		INSERT INTO transactional_notifications (
			id, name, description, channels, tracking_settings, metadata, integration_id, tags, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10
		)
	`).WithArgs(args...).WillReturnResult(sqlmock.NewResult(1, 1))

		require.NoError(t, repo.Create(ctx, "ws-1", n))
		require.NoError(t, mockSQL.ExpectationsWereMet())
		recorder.requireArity(t, 0, len(args))
	})

	t.Run("update", func(t *testing.T) {
		mockWorkspaceRepo, repo, _, _, cleanup := setupTransactionalTest(t)
		defer cleanup()
		db, mockSQL, recorder := newArityDB(t)
		mockWorkspaceRepo.EXPECT().GetConnection(ctx, "ws-1").Return(db, nil)

		n := createSampleTransactionalNotification()
		args := []driver.Value{
			n.Name, n.Description,
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), // channels, tracking_settings, metadata
			n.IntegrationID, pq.Array([]string{"onboarding"}),
			sqlmock.AnyArg(), // updated_at
			n.ID,
		}
		mockSQL.ExpectExec(`
		UPDATE transactional_notifications SET
			name = $1,
			description = $2,
			channels = $3,
			tracking_settings = $4,
			metadata = $5,
			integration_id = $6,
			tags = $7,
			updated_at = $8
		WHERE id = $9 AND deleted_at IS NULL
	`).WithArgs(args...).WillReturnResult(sqlmock.NewResult(1, 1))

		require.NoError(t, repo.Update(ctx, "ws-1", n))
		require.NoError(t, mockSQL.ExpectationsWereMet())
		recorder.requireArity(t, 0, len(args))
	})
}

// The transactional list: search and tags together bind two parameters.
func TestTransactionalNotificationRepository_ListFilterPlaceholdersMatchArgs(t *testing.T) {
	ctx := context.Background()
	mockWorkspaceRepo, repo, _, _, cleanup := setupTransactionalTest(t)
	defer cleanup()
	db, mockSQL, recorder := newArityDB(t)
	mockWorkspaceRepo.EXPECT().GetConnection(ctx, "ws-1").Return(db, nil)

	filter := map[string]interface{}{"search": "wel_come", "tags": []string{"auth", "security"}}
	searchArg := `%wel\_come%`
	tagsArg := pq.Array([]string{"auth", "security"})

	mockSQL.ExpectQuery("").WithArgs(searchArg, tagsArg).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mockSQL.ExpectQuery("").WithArgs(searchArg, tagsArg).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "name", "description", "channels", "tracking_settings",
			"metadata", "integration_id", "tags", "created_at", "updated_at", "deleted_at",
		}))

	_, _, err := repo.List(ctx, "ws-1", filter, 10, 20)
	require.NoError(t, err)
	require.NoError(t, mockSQL.ExpectationsWereMet())
	recorder.requireArity(t, 0, 2) // count
	recorder.requireArity(t, 1, 2) // page: LIMIT and OFFSET are inlined, not bound
	assert.Contains(t, collapseSpace(recorder.statements[0]), "(name ILIKE $1 OR id ILIKE $1) AND tags && $2")
}

// The broadcast write statements: 24 placeholders on create, 23 on update.
func TestBroadcastRepository_WriteStatementsPlaceholdersMatchArgs(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	b := &domain.Broadcast{
		ID: "bc-1", WorkspaceID: "ws-1", Name: "Promo", Status: domain.BroadcastStatusDraft,
		Category: "promo", Tags: []string{"q4"}, CreatedAt: now, UpdatedAt: now,
	}

	anyArgs := func(n int) []driver.Value {
		out := make([]driver.Value, n)
		for i := range out {
			out[i] = sqlmock.AnyArg()
		}
		return out
	}

	t.Run("create", func(t *testing.T) {
		db, mockSQL, recorder := newArityDB(t)
		mockWorkspaceRepo := new(MockWorkspaceRepository)
		mockWorkspaceRepo.On("GetConnection", ctx, "ws-1").Return(db, nil)
		repo := NewBroadcastRepository(mockWorkspaceRepo)

		// id, workspace_id, name, status, category, tags, then 18 more.
		args := append([]driver.Value{"bc-1", "ws-1", "Promo", domain.BroadcastStatusDraft, "promo", pq.Array([]string{"q4"})}, anyArgs(18)...)
		mockSQL.ExpectBegin()
		expectChangeWhoAnyText(mockSQL)
		mockSQL.ExpectExec("").WithArgs(args...).WillReturnResult(sqlmock.NewResult(1, 1))
		mockSQL.ExpectCommit()

		require.NoError(t, repo.CreateBroadcast(ctx, b))
		require.NoError(t, mockSQL.ExpectationsWereMet())
		recorder.requireArity(t, 1, len(args)) // the first statement says who writes
		assert.Contains(t, collapseSpace(recorder.statements[1]), "$1, $2, $3, $4, NULLIF($5, ''), $6, $7")
		assert.Contains(t, collapseSpace(recorder.statements[1]), "$23, NULLIF($24, '')")
	})

	t.Run("update", func(t *testing.T) {
		db, mockSQL, recorder := newArityDB(t)
		mockWorkspaceRepo := new(MockWorkspaceRepository)
		mockWorkspaceRepo.On("GetConnection", ctx, "ws-1").Return(db, nil)
		repo := NewBroadcastRepository(mockWorkspaceRepo)

		args := append([]driver.Value{"bc-1", "ws-1", "Promo", domain.BroadcastStatusDraft, "promo", pq.Array([]string{"q4"})}, anyArgs(17)...)
		mockSQL.ExpectBegin()
		expectChangeWhoAnyText(mockSQL)
		mockSQL.ExpectExec("").WithArgs(args...).WillReturnResult(sqlmock.NewResult(1, 1))
		mockSQL.ExpectCommit()

		require.NoError(t, repo.UpdateBroadcast(ctx, b))
		require.NoError(t, mockSQL.ExpectationsWereMet())
		recorder.requireArity(t, 1, len(args)) // the first statement says who writes
		assert.Contains(t, collapseSpace(recorder.statements[1]), "category = NULLIF($5, ''), tags = $6, audience = $7")
		assert.Contains(t, collapseSpace(recorder.statements[1]), "data_feed = $22, tracking_mode = NULLIF($23, '')")
	})
}

// Every filter of broadcasts.list at once: the count and the page queries each
// bind exactly the parameters the code hands them, and the two aggregates bind
// the workspace.
func TestBroadcastRepository_ListAllFiltersPlaceholdersMatchArgs(t *testing.T) {
	ctx := context.Background()
	db, mockSQL, recorder := newArityDB(t)
	mockWorkspaceRepo := new(MockWorkspaceRepository)
	mockWorkspaceRepo.On("GetConnection", ctx, "ws-1").Return(db, nil)
	repo := NewBroadcastRepository(mockWorkspaceRepo)

	filterArgs := []driver.Value{
		"ws-1",
		domain.BroadcastStatusDraft, domain.BroadcastStatusScheduled, // status IN ($2, $3)
		"%promo%",                // $4: name and subject search
		"promo",                  // $5: category
		pq.Array([]string{"q4"}), // $6: tags
		"sender-1",               // $7: sender
	}
	pageArgs := append(append([]driver.Value{}, filterArgs...), 25, 0)

	mockSQL.ExpectBegin()
	mockSQL.ExpectQuery("").WithArgs(filterArgs...).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mockSQL.ExpectQuery("").WithArgs(pageArgs...).
		WillReturnRows(sqlmock.NewRows(broadcastListColumnNames))
	mockSQL.ExpectQuery("").WithArgs("ws-1").
		WillReturnRows(sqlmock.NewRows([]string{"category", "count"}))
	mockSQL.ExpectQuery("").WithArgs("ws-1").
		WillReturnRows(sqlmock.NewRows([]string{"tag", "count"}))
	mockSQL.ExpectCommit()

	_, err := repo.ListBroadcasts(ctx, domain.ListBroadcastsParams{
		WorkspaceID: "ws-1",
		Status:      "",
		Statuses:    []domain.BroadcastStatus{domain.BroadcastStatusDraft, domain.BroadcastStatusScheduled},
		Search:      "promo",
		Category:    "promo",
		Tags:        []string{"q4"},
		Sender:      "sender-1",
		Limit:       25,
	})
	require.NoError(t, err)
	require.NoError(t, mockSQL.ExpectationsWereMet())
	recorder.requireArity(t, 0, len(filterArgs))
	recorder.requireArity(t, 1, len(pageArgs))
	recorder.requireArity(t, 2, 1)
	recorder.requireArity(t, 3, 1)
}

// The tag filters bind the normalised form (trimmed, lowercase), whoever built the
// parameters: the stored tags are lowercase, and the overlap operator compares exactly.
func TestTagFilters_BindTheNormalisedForm(t *testing.T) {
	ctx := context.Background()

	t.Run("broadcasts.list", func(t *testing.T) {
		db, mockSQL, _ := newArityDB(t)
		mockWorkspaceRepo := new(MockWorkspaceRepository)
		mockWorkspaceRepo.On("GetConnection", ctx, "ws-1").Return(db, nil)
		repo := NewBroadcastRepository(mockWorkspaceRepo)

		want := pq.Array([]string{"vip", "q4"})
		mockSQL.ExpectBegin()
		mockSQL.ExpectQuery("").WithArgs("ws-1", want).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mockSQL.ExpectQuery("").WithArgs("ws-1", want, 10, 0).WillReturnRows(sqlmock.NewRows(broadcastListColumnNames))
		mockSQL.ExpectQuery("").WithArgs("ws-1").WillReturnRows(sqlmock.NewRows([]string{"category", "count"}))
		mockSQL.ExpectQuery("").WithArgs("ws-1").WillReturnRows(sqlmock.NewRows([]string{"tag", "count"}))
		mockSQL.ExpectCommit()

		_, err := repo.ListBroadcasts(ctx, domain.ListBroadcastsParams{
			WorkspaceID: "ws-1",
			Tags:        []string{"VIP", " Q4 ", "vip"},
			Limit:       10,
		})
		require.NoError(t, err)
		require.NoError(t, mockSQL.ExpectationsWereMet())
	})

	t.Run("transactional.list", func(t *testing.T) {
		mockWorkspaceRepo, repo, _, _, cleanup := setupTransactionalTest(t)
		defer cleanup()
		db, mockSQL, _ := newArityDB(t)
		mockWorkspaceRepo.EXPECT().GetConnection(ctx, "ws-1").Return(db, nil)

		want := pq.Array([]string{"auth", "security"})
		mockSQL.ExpectQuery("").WithArgs(want).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mockSQL.ExpectQuery("").WithArgs(want).WillReturnRows(sqlmock.NewRows([]string{
			"id", "name", "description", "channels", "tracking_settings",
			"metadata", "integration_id", "tags", "created_at", "updated_at", "deleted_at",
		}))

		_, _, err := repo.List(ctx, "ws-1", map[string]interface{}{"tags": []string{"AUTH", " Security "}}, 0, 0)
		require.NoError(t, err)
		require.NoError(t, mockSQL.ExpectationsWereMet())
	})
}
