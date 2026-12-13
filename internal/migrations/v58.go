package migrations

import (
	"context"
	"errors"
	"fmt"

	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// V58Migration adds the two columns of the limit per mail provider (13 Dec 2026).
//
// email_queue.sender_domain is the mail domain of the From address of a queued row, GENERATED
// ALWAYS from the payload and STORED, so every writer and every later change of the From is
// covered and a fetch that holds a sender domain out reads the row's own column instead of a
// regular expression over its payload (the whole email, about 10 kB), which cost 1.3 s at
// 60,000 waiting rows each round for each integration. Adding it rewrites the table and holds
// its exclusive lock while it does; the writers of the queue (every one names its columns)
// wait that long, and the numbers are in the changelog.
//
// sender_domains.provider_shares is a warming domain's own share of its day per destination
// group, in percent ({"microsoft": 40}), NULL for none: a group the domain does not name takes
// the integration's own ratio.
//
// Both statements are idempotent. New workspaces get the columns from internal/database/init.go.
// The way back to v57: both columns may stay, v57 names every column it writes and reads.
type V58Migration struct{}

func (m *V58Migration) GetMajorVersion() float64  { return 58.0 }
func (m *V58Migration) HasSystemUpdate() bool     { return false }
func (m *V58Migration) HasWorkspaceUpdate() bool  { return true }
func (m *V58Migration) ShouldRestartServer() bool { return false }

func (m *V58Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

// v58WorkspaceStatements is every statement the workspace update runs, in order.
func v58WorkspaceStatements() []string {
	return []string{
		// The queue's table is locked while it is rewritten. Somebody else's open transaction on
		// it would keep the server from starting without a word: after this long it fails and says so.
		`SET LOCAL lock_timeout = '20s'`,
		`ALTER TABLE email_queue ADD COLUMN IF NOT EXISTS ` + schema.EmailQueueSenderDomainColumn,
		`ALTER TABLE sender_domains ADD COLUMN IF NOT EXISTS provider_shares JSONB`,
		`SET LOCAL lock_timeout TO DEFAULT`,
	}
}

func (m *V58Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	for _, statement := range v58WorkspaceStatements() {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			var pgErr *pq.Error
			if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
				return fmt.Errorf("v58: failed to add the provider limit's columns to workspace %s: another connection has held email_queue or sender_domains for 20 seconds; nothing was changed. End its transaction (pg_stat_activity shows it) and start the server again: %w", workspace.ID, err)
			}
			return fmt.Errorf("v58: failed to add the provider limit's columns to workspace %s: %w", workspace.ID, err)
		}
	}
	return nil
}

func init() {
	Register(&V58Migration{})
}
