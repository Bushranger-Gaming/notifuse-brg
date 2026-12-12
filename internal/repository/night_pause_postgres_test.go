package repository

// Real-PostgreSQL checks for the night_pauses table: the write, the replace, the delete and
// the migration's welcome rows, on a database built the way a fresh workspace's is. They run
// only when NOTIFUSE_TEST_PG_DSN names a server the test may create databases on.

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/migrations"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newNightPausePG creates a scratch database with the real workspace schema and returns a
// night pause repository wired to it, plus the database for the raw statements of the tests.
func newNightPausePG(t *testing.T) (*NightPauseRepository, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("NOTIFUSE_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("NOTIFUSE_TEST_PG_DSN is not set; skipping the real-PostgreSQL check")
	}

	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })

	name := fmt.Sprintf("night_pauses_test_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE DATABASE " + name)
	require.NoError(t, err)
	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	parsed.Path = "/" + name
	db, err := sql.Open("postgres", parsed.String())
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)")
	})
	require.NoError(t, database.InitializeWorkspaceDatabase(db))

	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), gomock.Any()).Return(db, nil).AnyTimes()
	return NewNightPauseRepository(workspaceRepo), db
}

func TestNightPauseRepository_WriteReadReplaceDelete(t *testing.T) {
	repo, _ := newNightPausePG(t)
	ctx := context.Background()

	from, to := "01:00", "08:00"
	require.NoError(t, repo.Upsert(ctx, "ws-1", domain.NightPauseRow{
		Kind: domain.NightPauseKindSender, Ref: "mail.example.com",
		Mode: domain.NightPauseModeHours, From: &from, To: &to,
		UpdatedAt: time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC), UpdatedBy: "user-1",
	}))

	rows, err := repo.List(ctx, "ws-1")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, domain.NightPauseKindSender, rows[0].Kind)
	assert.Equal(t, "mail.example.com", rows[0].Ref)
	require.NotNil(t, rows[0].From)
	assert.Equal(t, "01:00", *rows[0].From)
	require.NotNil(t, rows[0].To)
	assert.Equal(t, "08:00", *rows[0].To)
	assert.Equal(t, "user-1", rows[0].UpdatedBy)

	// A replace keeps one row.
	require.NoError(t, repo.Upsert(ctx, "ws-1", domain.NightPauseRow{
		Kind: domain.NightPauseKindSender, Ref: "mail.example.com",
		Mode: domain.NightPauseModeNever, UpdatedBy: "user-2",
	}))
	rows, err = repo.List(ctx, "ws-1")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, domain.NightPauseModeNever, rows[0].Mode)
	assert.Nil(t, rows[0].From)
	assert.Nil(t, rows[0].To)
	assert.Equal(t, "user-2", rows[0].UpdatedBy)

	require.NoError(t, repo.Delete(ctx, "ws-1", domain.NightPauseKindSender, "mail.example.com"))
	rows, err = repo.List(ctx, "ws-1")
	require.NoError(t, err)
	assert.Empty(t, rows)

	// Deleting what is not there is not an error.
	require.NoError(t, repo.Delete(ctx, "ws-1", domain.NightPauseKindSender, "mail.example.com"))
}

// The table refuses a mode and its times apart: a row written around the API cannot be
// half a setting.
func TestNightPauseRepository_AModeAndItsTimesBelongTogether(t *testing.T) {
	repo, db := newNightPausePG(t)
	ctx := context.Background()

	from := "01:00"
	require.Error(t, repo.Upsert(ctx, "ws-1", domain.NightPauseRow{
		Kind: domain.NightPauseKindAutomation, Ref: "flow-1",
		Mode: domain.NightPauseModeHours, From: &from, To: nil,
	}))

	_, err := db.ExecContext(ctx, `INSERT INTO night_pauses (kind, ref, mode, from_time, to_time) VALUES ('broadcast', 'bc-1', 'never', '01:00', NULL)`)
	require.Error(t, err, "never with a from_time is refused by the table itself")
	_, err = db.ExecContext(ctx, `INSERT INTO night_pauses (kind, ref, mode, from_time, to_time) VALUES ('broadcast', 'bc-1', 'hours', NULL, '08:00')`)
	require.Error(t, err, "hours without both times is refused by the table itself")
}

// The migration writes the never row of every welcome flow, twice over it does not change,
// and it leaves every other category alone. v56 runs on the migrated database too.
func TestNightPauseMigration_WelcomeFlows(t *testing.T) {
	repo, db := newNightPausePG(t)
	ctx := context.Background()

	seed := func(id, category string, deleted bool) {
		_, err := db.ExecContext(ctx, `
			INSERT INTO automations (id, workspace_id, name, trigger_config, category, deleted_at)
			VALUES ($1, 'ws-1', $2, '{}'::jsonb, NULLIF($3, ''), $4)
		`, id, id, category, deletedAt(deleted))
		require.NoError(t, err)
	}
	seed("flow-welcome", "Welcome", false)
	seed("flow-spaced", "  WELCOME  ", false)
	seed("flow-news", "news", false)
	seed("flow-none", "", false)
	seed("flow-deleted", "welcome", true)

	ws := &domain.Workspace{ID: "ws-1"}
	require.NoError(t, (&migrations.V57Migration{}).UpdateWorkspace(ctx, &config.Config{}, ws, db))
	require.NoError(t, (&migrations.V57Migration{}).UpdateWorkspace(ctx, &config.Config{}, ws, db), "the migration runs twice")

	rows, err := repo.List(ctx, "ws-1")
	require.NoError(t, err)
	refs := make([]string, 0, len(rows))
	for _, row := range rows {
		refs = append(refs, row.Ref)
		assert.Equal(t, domain.NightPauseModeNever, row.Mode)
		assert.Equal(t, "migration", row.UpdatedBy)
	}
	assert.ElementsMatch(t, []string{"flow-welcome", "flow-spaced"}, refs)

	// A flow that already carries a setting keeps it.
	require.NoError(t, repo.Upsert(ctx, "ws-1", domain.NightPauseRow{Kind: domain.NightPauseKindAutomation, Ref: "flow-welcome", Mode: domain.NightPauseModeHours, From: strPtr("01:00"), To: strPtr("08:00")}))
	require.NoError(t, (&migrations.V57Migration{}).UpdateWorkspace(ctx, &config.Config{}, ws, db))
	rows, err = repo.List(ctx, "ws-1")
	require.NoError(t, err)
	for _, row := range rows {
		if row.Ref == "flow-welcome" {
			assert.Equal(t, domain.NightPauseModeHours, row.Mode, "the migration never overwrites a setting that is there")
		}
	}

	// v56 still runs on the migrated database: nothing it touches was taken away.
	require.NoError(t, (&migrations.V56Migration{}).UpdateWorkspace(ctx, &config.Config{}, ws, db))
}

// A flow's creation writes its own welcome row in the same transaction, the statement the
// automation repository runs.
func TestNightPauseWelcomeFlowSQL_ATCreation(t *testing.T) {
	_, db := newNightPausePG(t)

	_, err := db.Exec(schema.NightPauseWelcomeFlowSQL, "flow-new", "welcome")
	require.NoError(t, err)
	_, err = db.Exec(schema.NightPauseWelcomeFlowSQL, "flow-other", "news")
	require.NoError(t, err)

	var mode string
	err = db.QueryRow(`SELECT mode FROM night_pauses WHERE kind = 'automation' AND ref = $1`, "flow-new").Scan(&mode)
	require.NoError(t, err)
	assert.Equal(t, "never", mode)

	var count int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM night_pauses WHERE ref = 'flow-other'`).Scan(&count))
	assert.Zero(t, count, "a flow of another category starts with no row of its own")
}

// deletedAt is NULL or the moment given, for the seeds of the migration test.
func deletedAt(deleted bool) interface{} {
	if !deleted {
		return nil
	}
	return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
}
