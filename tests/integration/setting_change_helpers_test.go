package integration

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
)

// dropSettingChangeTriggers takes the triggers of the record of changes off a workspace database. A test that takes the database back to a
// version before the migration of the record of changes, by dropping the columns the triggers name, starts from the state of that version, which has none; the migration puts
// them back.
func dropSettingChangeTriggers(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	for _, statement := range schema.SettingChangeDropTriggerDefinitions(schema.SettingChangeWorkspaceTables) {
		_, err := db.ExecContext(ctx, statement)
		require.NoError(t, err)
	}
}
