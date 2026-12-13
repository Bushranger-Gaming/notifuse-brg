package migrations

import (
	"context"
	"fmt"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// V59Migration gives the stopped Microsoft lane of the mailbox checks its rest (13 Dec 2026): until
// when it rests, how long, and the count of second checks. Until 59 only a workspace owner could
// start the lane again.
//
// Four columns on email_validation_state and one on email_validation_lane_checks (second: whether the
// stored check was a second one, so second checks count for the stop but are no proof of an answering
// Microsoft), each with a default or empty; no row is written. The version before (58) never names the
// column, and its inserts into the table still work through the default. A lane that
// is stopped when the migration runs has no rest stored: it is read as 12 hours from its stop, so it
// goes on by itself like any other.
type V59Migration struct{}

func (m *V59Migration) GetMajorVersion() float64  { return 59.0 }
func (m *V59Migration) HasSystemUpdate() bool     { return false }
func (m *V59Migration) HasWorkspaceUpdate() bool  { return true }
func (m *V59Migration) ShouldRestartServer() bool { return false }

func (m *V59Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

func (m *V59Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	for _, statement := range schema.EmailValidationLaneRestDefinitions() {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("v59: failed to add the rest of the Microsoft checks to workspace %s: %w", workspace.ID, err)
		}
	}
	return nil
}

func init() {
	Register(&V59Migration{})
}
