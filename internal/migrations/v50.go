package migrations

import (
	"context"
	"fmt"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
)

// V50Migration adds the index that serves fair automation scheduling to workspaces that already exist. Since 50.0
// the automation scheduler takes each live automation's oldest due contacts through a per-automation top-N (a LATERAL
// subquery), so one automation's backlog can no longer starve another (10 Dec 2026: new signups waited hours at the
// welcome flow's trigger behind ~70,000 due rows of the cold and cross-sell flows). idx_contact_automations_auto_sched
// (automation_id, scheduled_at, id) WHERE status = 'active' makes that top-N an index range read: ~12 ms on the live
// data, against ~4.9 s for ranking every due row. A plain CREATE INDEX IF NOT EXISTS on contact_automations; no
// column of contacts, lists, contact_lists, custom_events or contact_timeline is touched, so no trigger function needs
// regenerating. New workspaces get it from internal/database/init.go.
type V50Migration struct{}

func (m *V50Migration) GetMajorVersion() float64 { return 50.0 }
func (m *V50Migration) HasSystemUpdate() bool    { return false }
func (m *V50Migration) HasWorkspaceUpdate() bool { return true }
func (m *V50Migration) ShouldRestartServer() bool { return false }

func (m *V50Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

// v50WorkspaceStatements is every statement the workspace update runs, in order.
func v50WorkspaceStatements() []string {
	return []string{
		`CREATE INDEX IF NOT EXISTS idx_contact_automations_auto_sched ON contact_automations(automation_id, scheduled_at, id) WHERE status = 'active'`,
	}
}

func (m *V50Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	for _, statement := range v50WorkspaceStatements() {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("v50: failed to create the fair-scheduling index for workspace %s: %w", workspace.ID, err)
		}
	}
	return nil
}

func init() {
	Register(&V50Migration{})
}
