package migrations

import (
	"context"
	"fmt"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// V55Migration adds the verified (cold) upload pipeline to workspaces that already exist
// (12 Dec 2026): the staging tables of contacts.import in "verified" mode and of the "check a
// list" page.
//
//   - email_validation_jobs: one upload or check, with its progress counters kept on the row
//     (staged, waiting, retrying, passed safe or risky, skipped as already delivered, rejected,
//     rejected by reason), so a page polls a few small rows and never counts a job's rows.
//   - email_validation_rows: one address of a job and what became of it. The staged contact is
//     kept until the address is decided and inserted. Partial indexes serve the worker's claims,
//     the live feed and the duplicate check at staging.
//   - email_validation_state: the one row that is the pace gate every job and every check share:
//     the probe in flight (a lease), when the last probe started and how many started today.
//   - email_validation_daily: the day-by-day roll-up of the 30-day totals.
//
// The tables are new and reference nothing that exists, so nothing is rewritten. No column of
// contacts, lists, contact_lists, custom_events or contact_timeline is touched, so no automation
// trigger function needs regenerating. The DDL is shared with internal/database/init.go through
// schema.EmailValidationTableDefinitions, so a fresh workspace and an upgraded one are identical.
//
// The email validation integration itself is an entry of the workspace's integrations JSON
// (type email_validation), a new type of a document that already holds any type: no system
// database change.
type V55Migration struct{}

func (m *V55Migration) GetMajorVersion() float64  { return 55.0 }
func (m *V55Migration) HasSystemUpdate() bool     { return false }
func (m *V55Migration) HasWorkspaceUpdate() bool  { return true }
func (m *V55Migration) ShouldRestartServer() bool { return false }

func (m *V55Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

// v55WorkspaceStatements is every statement the workspace update runs, in order.
func v55WorkspaceStatements() []string {
	return schema.EmailValidationTableDefinitions()
}

func (m *V55Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	for _, statement := range v55WorkspaceStatements() {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("v55: failed to add the email validation schema for workspace %s: %w", workspace.ID, err)
		}
	}
	return nil
}

func init() {
	Register(&V55Migration{})
}
