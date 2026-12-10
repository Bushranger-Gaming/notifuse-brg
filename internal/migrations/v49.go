package migrations

import (
	"context"
	"fmt"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
)

// V49Migration adds the index that serves the message statistics ranging on sent_at, to
// workspaces that already exist. Since 49.0 every period filter over message_history — the
// dashboard's email metrics chart, the live flows table and the flow stats drawer it opens —
// puts a message in a period by when it was sent (sent_at), not by when its row was recorded
// (created_at), so the range conditions the summary, the per-flow stats and the per-flow link
// stats all filter on sent_at. idx_message_history_sent_at_id covers exactly those bounds,
// mirroring the created_at index the same statements used to lean on.
//
// The index is a plain CREATE INDEX IF NOT EXISTS: no table is altered, no lock is taken
// beyond the index build on message_history. New workspaces get it from
// internal/database/init.go. No automation trigger function needs regenerating: no column of
// contacts, lists, contact_lists, custom_events or contact_timeline is touched.
type V49Migration struct{}

func (m *V49Migration) GetMajorVersion() float64 { return 49.0 }
func (m *V49Migration) HasSystemUpdate() bool    { return false }
func (m *V49Migration) HasWorkspaceUpdate() bool { return true }
func (m *V49Migration) ShouldRestartServer() bool { return false }

func (m *V49Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

// v49WorkspaceStatements is every statement the workspace update runs, in order.
func v49WorkspaceStatements() []string {
	return []string{
		`CREATE INDEX IF NOT EXISTS idx_message_history_sent_at_id ON message_history(sent_at DESC, id DESC)`,
	}
}

func (m *V49Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	for _, statement := range v49WorkspaceStatements() {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("v49: failed to create the sent_at index for workspace %s: %w", workspace.ID, err)
		}
	}
	return nil
}

func init() {
	Register(&V49Migration{})
}
