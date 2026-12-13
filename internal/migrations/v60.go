package migrations

import (
	"context"
	"fmt"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// V60Migration gives the mail-server way of Microsoft's mailbox checks (lane ms_mail) its columns (13 Dec 2026):
// its own stop and rests counted apart from the browser's (the stop's columns a second time with the prefix mail_),
// the reason a lane stopped (web_stop_reason too), the made-up control that guards Microsoft's special answer, and
// the "invalid" answers that wait for a good one.
//
// Columns on email_validation_state only, each with a default or empty; no row is written. The version before (59)
// never names them, and its inserts into the table still work through the defaults.
type V60Migration struct{}

func (m *V60Migration) GetMajorVersion() float64  { return 60.0 }
func (m *V60Migration) HasSystemUpdate() bool     { return false }
func (m *V60Migration) HasWorkspaceUpdate() bool  { return true }
func (m *V60Migration) ShouldRestartServer() bool { return false }

func (m *V60Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

func (m *V60Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	for _, statement := range schema.EmailValidationMailServerDefinitions() {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("v60: failed to add the Microsoft mail server's columns to workspace %s: %w", workspace.ID, err)
		}
	}
	return nil
}

func init() {
	Register(&V60Migration{})
}
