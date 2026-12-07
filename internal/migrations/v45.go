package migrations

import (
	"context"
	"fmt"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
)

// V45Migration adds the automation list's classification columns to workspaces that
// already exist: category (one optional grouping, up to 64 characters) and tags (up to
// 20 lowercase labels). Both are read and written through automations.create,
// automations.update and automations.list, which also gains the filters built on them.
//
//  1. automations gains the two columns. category is nullable with no default and tags
//     carries a non-volatile default, so both ALTERs are catalog changes that rewrite no
//     table. They take ACCESS EXCLUSIVE on automations, held until commit; lock_timeout
//     makes a busy table fail the migration (retried on the next start) rather than
//     queue every write behind it.
//  2. A btree index on category and a GIN index on tags keep the new list filters fast
//     as the cross-sell flows grow.
//
// New workspaces get the columns from internal/database/init.go.
//
// No automation trigger function needs regenerating: no column is renamed or dropped,
// and trigger conditions never reference these columns (automations is not on the
// trigger-regeneration list in CLAUDE.md).
type V45Migration struct{}

func (m *V45Migration) GetMajorVersion() float64 { return 45.0 }

func (m *V45Migration) HasSystemUpdate() bool { return false }

func (m *V45Migration) HasWorkspaceUpdate() bool { return true }

func (m *V45Migration) ShouldRestartServer() bool { return false }

func (m *V45Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

// v45WorkspaceStatements is every statement the workspace update runs, in order.
func v45WorkspaceStatements() []string {
	return []string{
		`SET LOCAL lock_timeout = '5s'`,
		`ALTER TABLE automations
			ADD COLUMN IF NOT EXISTS category VARCHAR(64)`,
		`ALTER TABLE automations
			ADD COLUMN IF NOT EXISTS tags TEXT[] NOT NULL DEFAULT '{}'`,
		`CREATE INDEX IF NOT EXISTS idx_automations_category ON automations(category)`,
		`CREATE INDEX IF NOT EXISTS idx_automations_tags ON automations USING GIN (tags)`,
	}
}

func (m *V45Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	for _, statement := range v45WorkspaceStatements() {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("v45: failed to add automation category and tags for workspace %s: %w", workspace.ID, err)
		}
	}
	return nil
}

func init() {
	Register(&V45Migration{})
}
