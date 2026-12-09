package migrations

import (
	"context"
	"fmt"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
)

// V46Migration adds the list pages' classification columns to workspaces that
// already exist: category and tags on broadcasts and lists, tags on templates
// and transactional notifications. All are read and written through the
// entities' create, update and list endpoints, which also gain the filters
// built on them.
//
//  1. Each table gains its columns. category is nullable with no default and
//     tags carries a non-volatile default, so both ALTERs are catalog changes
//     that rewrite no table. They take ACCESS EXCLUSIVE, held until commit;
//     lock_timeout makes a busy table fail the migration (retried on the next
//     start) rather than queue every write behind it.
//  2. A btree index on each category and a GIN index on each tags column keep
//     the new list filters fast.
//
// New workspaces get the columns from internal/database/init.go.
//
// No automation trigger function needs regenerating: no column is renamed or
// dropped anywhere, and although lists is on the trigger-regeneration
// watchlist in CLAUDE.md, automation trigger conditions are compiled against
// contact_timeline columns — none reads a lists (or broadcasts, templates,
// transactional_notifications) column.
type V46Migration struct{}

func (m *V46Migration) GetMajorVersion() float64 { return 46.0 }

func (m *V46Migration) HasSystemUpdate() bool { return false }

func (m *V46Migration) HasWorkspaceUpdate() bool { return true }

func (m *V46Migration) ShouldRestartServer() bool { return false }

func (m *V46Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

// v46WorkspaceStatements is every statement the workspace update runs, in order.
func v46WorkspaceStatements() []string {
	return []string{
		`SET LOCAL lock_timeout = '5s'`,
		`ALTER TABLE broadcasts
			ADD COLUMN IF NOT EXISTS category VARCHAR(64)`,
		`ALTER TABLE broadcasts
			ADD COLUMN IF NOT EXISTS tags TEXT[] NOT NULL DEFAULT '{}'`,
		`CREATE INDEX IF NOT EXISTS idx_broadcasts_category ON broadcasts(category)`,
		`CREATE INDEX IF NOT EXISTS idx_broadcasts_tags ON broadcasts USING GIN (tags)`,
		`ALTER TABLE lists
			ADD COLUMN IF NOT EXISTS category VARCHAR(64)`,
		`ALTER TABLE lists
			ADD COLUMN IF NOT EXISTS tags TEXT[] NOT NULL DEFAULT '{}'`,
		`CREATE INDEX IF NOT EXISTS idx_lists_category ON lists(category)`,
		`CREATE INDEX IF NOT EXISTS idx_lists_tags ON lists USING GIN (tags)`,
		`ALTER TABLE templates
			ADD COLUMN IF NOT EXISTS tags TEXT[] NOT NULL DEFAULT '{}'`,
		`CREATE INDEX IF NOT EXISTS idx_templates_tags ON templates USING GIN (tags)`,
		`ALTER TABLE transactional_notifications
			ADD COLUMN IF NOT EXISTS tags TEXT[] NOT NULL DEFAULT '{}'`,
		`CREATE INDEX IF NOT EXISTS idx_transactional_notifications_tags ON transactional_notifications USING GIN (tags)`,
	}
}

func (m *V46Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	for _, statement := range v46WorkspaceStatements() {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("v46: failed to add the list page classification columns for workspace %s: %w", workspace.ID, err)
		}
	}
	return nil
}

func init() {
	Register(&V46Migration{})
}
