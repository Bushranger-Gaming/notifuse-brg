package migrations

import (
	"context"
	"errors"
	"fmt"

	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// V64Migration adds the record of changes (docs/setting-changes.md, issue #126): in the system database and in every workspace database,
// the tables setting_changes and setting_change_failures, their functions, and a trigger on each of the tables that decide what is sent or
// checked (workspaces in the system database; sender_domains, night_pauses, automations and broadcasts in the workspace databases). The
// trigger writes one row in the same transaction for each change. No row is written here, and no row of the watched tables is touched.
//
// Every statement is idempotent. New databases get the same statements from internal/database/init.go. The way back to v63: the version
// before this one knows nothing of the record, so its changes would be written as "direct" and a broken record would stop them; take the
// triggers off first (docs/setting-changes.md, the changelog's section for 64.0 names the statements), then put the version back.
type V64Migration struct{}

func (m *V64Migration) GetMajorVersion() float64  { return 64.0 }
func (m *V64Migration) HasSystemUpdate() bool     { return true }
func (m *V64Migration) HasWorkspaceUpdate() bool  { return true }
func (m *V64Migration) ShouldRestartServer() bool { return false }

// v64Statements is every statement of a database's update, in order. A trigger needs a lock on its table that a write waits for:
// somebody else's open transaction on it would keep the server from starting without a word, so after this long it fails and says so.
func v64Statements(definitions []string) []string {
	statements := []string{`SET LOCAL lock_timeout = '20s'`}
	statements = append(statements, definitions...)
	return append(statements, `SET LOCAL lock_timeout TO DEFAULT`)
}

func runV64(ctx context.Context, db DBExecutor, definitions []string, where string) error {
	for _, statement := range v64Statements(definitions) {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			var pgErr *pq.Error
			if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
				return fmt.Errorf("v64: failed to add the record of changes to %s: another connection has held one of its tables for 20 seconds; nothing was changed. End its transaction (pg_stat_activity shows it) and start the server again: %w", where, err)
			}
			return fmt.Errorf("v64: failed to add the record of changes to %s: %w", where, err)
		}
	}
	return nil
}

func (m *V64Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return runV64(ctx, db, schema.SettingChangeSystemDefinitions(), "the system database")
}

func (m *V64Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	return runV64(ctx, db, schema.SettingChangeWorkspaceDefinitions(), "workspace "+workspace.ID)
}

func init() {
	Register(&V64Migration{})
}
