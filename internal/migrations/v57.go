package migrations

import (
	"context"
	"fmt"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// V57Migration creates the table of the night pause's own settings (12 Dec 2026).
//
// Marketing mail (flows and broadcasts) stops at night inside the hours its owners named.
// Three levels carry a setting of their own — a sender domain, a flow, a broadcast — and
// the most specific wins; every level without a row follows the level above, whose own
// setting is the sending rule "night_pause" (hours 01:00-08:00 Australia/Brisbane by
// default). `night_pauses` is that table: one row per level, (kind, ref) the key, mode
// "hours" (with from_time and to_time, "HH:MM") or "never" (both NULL).
//
// The migration also writes the one setting the decision names: every flow whose trimmed
// lower-case category is "welcome" and that is not deleted starts as "never" — a welcome
// email is waited for, whatever the clock says. ON CONFLICT DO NOTHING, so a flow that
// already carries a setting keeps it. A flow CREATED in that category gets the same row in
// the same transaction as its creation (the automation repository does that); changing the
// category later changes nothing.
//
// No column of contacts, lists, contact_lists, custom_events or contact_timeline is
// touched, so no automation trigger function needs regenerating. New workspaces get the
// table from internal/database/init.go.
type V57Migration struct{}

func (m *V57Migration) GetMajorVersion() float64  { return 57.0 }
func (m *V57Migration) HasSystemUpdate() bool     { return false }
func (m *V57Migration) HasWorkspaceUpdate() bool  { return true }
func (m *V57Migration) ShouldRestartServer() bool { return false }

func (m *V57Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

// v57WorkspaceStatements is every statement the workspace update runs, in order: the table
// itself, then the welcome rows. All are idempotent.
func v57WorkspaceStatements() []string {
	return append(schema.NightPausesTableDefinitions(), schema.NightPauseWelcomeFlowsSQL)
}

func (m *V57Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	for _, statement := range v57WorkspaceStatements() {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("v57: failed to create the night pause settings of workspace %s: %w", workspace.ID, err)
		}
	}
	return nil
}

func init() {
	Register(&V57Migration{})
}
