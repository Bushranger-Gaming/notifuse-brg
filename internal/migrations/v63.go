package migrations

import (
	"context"
	"fmt"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// V63Migration adds the two small tables of the comparison of the send decision (14 Dec 2026, docs/send-decision-shadow.md):
// send_decision_differences, one row for each kind of disagreement between the new function and the old checks in each hour, and
// send_decision_questions, how many questions were asked in each hour. Nothing writes to them until the sending rule decision_shadow is
// switched on, and it is off by default; the queue's table is not touched and no row is written here. B1c removes both tables with the
// comparison.
//
// Every statement is idempotent. New workspaces get the tables from internal/database/init.go. The way back to v62: both tables may stay,
// v62 never names them. As for every migration, the version before does not start on a database stamped 63 until the stamp is lowered:
// UPDATE settings SET value='62' WHERE key='db_version' in the system database, with the server stopped.
type V63Migration struct{}

func (m *V63Migration) GetMajorVersion() float64  { return 63.0 }
func (m *V63Migration) HasSystemUpdate() bool     { return false }
func (m *V63Migration) HasWorkspaceUpdate() bool  { return true }
func (m *V63Migration) ShouldRestartServer() bool { return false }

func (m *V63Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

func (m *V63Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	for _, statement := range schema.SendDecisionTableDefinitions() {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("v63: failed to create the send decision tables of workspace %s: %w", workspace.ID, err)
		}
	}
	return nil
}

func init() {
	Register(&V63Migration{})
}
