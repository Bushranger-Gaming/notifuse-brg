package migrations

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

func TestV44Migration_Metadata(t *testing.T) {
	m := &V44Migration{}
	assert.Equal(t, 44.0, m.GetMajorVersion())
	assert.False(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	assert.NoError(t, m.UpdateSystem(context.Background(), &config.Config{}, nil))
}

func TestV44Migration_IsRegistered(t *testing.T) {
	migration, ok := GetRegisteredMigration(44.0)
	require.True(t, ok)
	assert.IsType(t, &V44Migration{}, migration)
}

func TestV44Migration_IsWhatLetsTheStampReachFortyFour(t *testing.T) {
	var selected []float64
	for _, m := range GetRegisteredMigrations() {
		if v := m.GetMajorVersion(); v > 43.0 && v <= 44.0 {
			selected = append(selected, v)
		}
	}
	assert.Equal(t, []float64{44.0}, selected)
}

func TestV44Migration_UpdateWorkspaceRunsEveryStatementInOrder(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	statements := v44WorkspaceStatements()
	for _, statement := range statements {
		mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
	}

	require.NoError(t, (&V44Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestV44Migration_StatementOrder(t *testing.T) {
	statements := v44WorkspaceStatements()
	require.NotEmpty(t, statements)

	assert.Equal(t, `SET LOCAL lock_timeout = '5s'`, statements[0], "the lock timeout must come before any lock is taken")
	assert.Contains(t, statements, schema.TrackContactChangesFunction())
	assert.Contains(t, statements, schema.WebhookContactsTriggerFunction())

	added := map[string]bool{}
	for _, s := range statements {
		if !strings.HasPrefix(s, "ALTER TABLE") {
			continue
		}
		assert.NotContains(t, s, "DEFAULT", "a default would rewrite the table")
		assert.NotContains(t, s, "NOT NULL")
		assert.Equal(t, strings.Count(s, "ADD COLUMN"), strings.Count(s, "ADD COLUMN IF NOT EXISTS"), "the migration must be idempotent")
		for _, column := range strings.Split(s, "ADD COLUMN IF NOT EXISTS ") {
			cleaned := strings.TrimRight(strings.TrimSpace(column), ",")
			name := strings.SplitN(cleaned, " ", 2)[0]
			if !strings.HasPrefix(name, "custom_") {
				continue
			}
			assert.False(t, added[name], "column %s added twice", name)
			added[name] = true
		}
	}
	assert.NotContains(t, strings.Join(statements, "\n"), "CREATE TRIGGER", "reattaching a trigger would lock its table")
}

func TestV44Migration_AddsEveryNewColumnOfEveryFamily(t *testing.T) {
	added := map[string]bool{}
	for _, s := range v44WorkspaceStatements() {
		if !strings.HasPrefix(s, "ALTER TABLE") {
			continue
		}
		for _, column := range strings.Split(s, "ADD COLUMN IF NOT EXISTS ") {
			cleaned := strings.TrimRight(strings.TrimSpace(column), ",")
			name := strings.SplitN(cleaned, " ", 2)[0]
			if strings.HasPrefix(name, "custom_") {
				added[name] = true
			}
		}
	}
	for _, family := range []string{"custom_string", "custom_number", "custom_datetime"} {
		for i := 6; i <= 15; i++ {
			assert.True(t, added[fmt.Sprintf("%s_%d", family, i)], "missing %s_%d", family, i)
		}
		for i := 1; i <= 5; i++ {
			assert.False(t, added[fmt.Sprintf("%s_%d", family, i)],
				"the existing five are already on every workspace")
		}
	}
	assert.Len(t, added, 30)
	for i := 1; i <= domain.CustomJSONSlotCount; i++ {
		assert.False(t, added[fmt.Sprintf("custom_json_%d", i)], "the JSON family stays at five")
	}
}

func TestV44Migration_UpdateWorkspaceStopsOnError(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	statements := v44WorkspaceStatements()
	mock.ExpectExec(regexp.QuoteMeta(statements[0])).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(statements[1])).WillReturnError(errors.New("boom"))

	err = (&V44Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ws1")
	require.NoError(t, mock.ExpectationsWereMet())
}
