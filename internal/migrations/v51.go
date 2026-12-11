package migrations

import (
	"context"
	"fmt"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// V51Migration adds the address check to workspaces that already exist: the
// email_suppressions table (the single home of "this address bounced or complained", kept
// after the contact is deleted), the email_suppression_lifts audit table, the four
// contacts.email_check_* columns, and the partial index that serves the flow delay's
// "is my email still queued" lookup on email_queue. The DDL is shared with
// internal/database/init.go through schema.EmailCheckTableDefinitions, so a fresh workspace
// and an upgraded one are identical.
//
// The contacts columns are plain additions with a constant default, which PostgreSQL adds
// without rewriting the table, and none of them is referenced by an automation trigger
// condition or by the contact timeline and webhook triggers (they compare an explicit column
// list that does not include these), so no trigger function needs regenerating.
type V51Migration struct{}

func (m *V51Migration) GetMajorVersion() float64  { return 51.0 }
func (m *V51Migration) HasSystemUpdate() bool     { return false }
func (m *V51Migration) HasWorkspaceUpdate() bool  { return true }
func (m *V51Migration) ShouldRestartServer() bool { return false }

func (m *V51Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

// v51WorkspaceStatements is every statement the workspace update runs, in order.
func v51WorkspaceStatements() []string {
	return schema.EmailCheckTableDefinitions()
}

func (m *V51Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	for _, statement := range v51WorkspaceStatements() {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("v51: failed to add the address check schema for workspace %s: %w", workspace.ID, err)
		}
	}
	return nil
}

func init() {
	Register(&V51Migration{})
}
