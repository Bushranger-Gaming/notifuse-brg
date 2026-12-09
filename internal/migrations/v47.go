package migrations

import (
	"context"
	"fmt"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
)

// V47Migration adds the table that keeps the position of each sequential sender pool, to
// workspaces that already exist. An email can spread its recipients across several senders
// (a sender pool on a broadcast variation or an automation email step); in its sequential mode
// the senders take turns in proportion to their weights, and the turns must carry on where they
// were after a restart and between workers that send at once.
//
// The position is one row per pool, advanced by one atomic upsert (EmailQueueRepository.
// AdvanceSenderPoolPosition). It cannot live in the pool's own configuration: that sits in the
// broadcasts and automations rows, which whole-row writes (a pause, an edit, the stats) replace
// from a copy read earlier, so a counter kept there is lost to whichever write comes second. It
// cannot be derived from the rows already queued either: they say which template and automation
// they belong to but not which email step, and a sent row leaves the queue.
//
// The table has no relation to any other: a row whose broadcast or automation is gone is a few
// bytes nobody reads. New workspaces get it from internal/database/init.go. No automation trigger
// function needs regenerating: no column of contacts, lists, contact_lists, custom_events or
// contact_timeline is touched.
type V47Migration struct{}

func (m *V47Migration) GetMajorVersion() float64 { return 47.0 }

func (m *V47Migration) HasSystemUpdate() bool { return false }

func (m *V47Migration) HasWorkspaceUpdate() bool { return true }

func (m *V47Migration) ShouldRestartServer() bool { return false }

func (m *V47Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

// v47WorkspaceStatements is every statement the workspace update runs, in order.
func v47WorkspaceStatements() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS sender_pool_cursors (
			scope VARCHAR(255) PRIMARY KEY,
			position BIGINT NOT NULL DEFAULT 0,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
	}
}

func (m *V47Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	for _, statement := range v47WorkspaceStatements() {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("v47: failed to create the sender pool positions table for workspace %s: %w", workspace.ID, err)
		}
	}
	return nil
}

func init() {
	Register(&V47Migration{})
}
