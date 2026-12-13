package migrations

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// V61Migration adds the two columns of the unchecked share (13 Dec 2026): of a sender domain's day,
// at most a share may be first emails to people without a good mailbox check.
//
// email_queue.unchecked_first is the mark on a waiting email: it is a first email to somebody without a
// good check (domain.IsUncheckedFirst). It is a column of its own, so that it can be turned off without
// rewriting the row's 10 kB, written when the email is queued and refreshed every five minutes. The
// emails already waiting get their mark here, by one UPDATE that reads the same rule the queue's write
// reads (schema.UncheckedFirstSQL), and leaves out the flows of the categories the workspace leaves out
// of the share (sending_rules.unchecked_share_skip_categories, "Welcome" until changed). A constant
// default adds the column without rewriting the table.
//
// sender_domains.unchecked_share_pct is a domain's own share, 0 to 100 percent, NULL for the default (5).
//
// Every statement is idempotent. New workspaces get the columns from internal/database/init.go. The way
// back to v60: both columns may stay, v60 names every column it writes and reads.
type V61Migration struct{}

func (m *V61Migration) GetMajorVersion() float64  { return 61.0 }
func (m *V61Migration) HasSystemUpdate() bool     { return false }
func (m *V61Migration) HasWorkspaceUpdate() bool  { return true }
func (m *V61Migration) ShouldRestartServer() bool { return false }

func (m *V61Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

// v61WorkspaceStatements is the statements of the workspace update that take no argument, in order.
func v61WorkspaceStatements() []string {
	return []string{
		// The queue's table is locked while the column is added. Somebody else's open transaction on it
		// would keep the server from starting without a word: after this long it fails and says so.
		`SET LOCAL lock_timeout = '20s'`,
		`ALTER TABLE email_queue ADD COLUMN IF NOT EXISTS ` + schema.EmailQueueUncheckedFirstColumn,
		`ALTER TABLE sender_domains ADD COLUMN IF NOT EXISTS unchecked_share_pct SMALLINT`,
		`SET LOCAL lock_timeout TO DEFAULT`,
	}
}

// v61MarkWaitingSQL marks the emails already waiting: $1 is now, $2 the lower-cased categories the
// share leaves out. A flow's email of such a category is not marked; a broadcast's always can be.
var v61MarkWaitingSQL = `
	WITH ` + schema.UncheckedFirstSilentCTE("$1") + `
	UPDATE email_queue q
	SET unchecked_first = true
	WHERE NOT q.unchecked_first
		AND NOT (q.status = 'failed' AND q.attempts >= q.max_attempts)
		AND NOT (q.source_type = 'automation' AND EXISTS (
			SELECT 1 FROM automations a
			WHERE a.id = q.source_id AND lower(btrim(COALESCE(a.category, ''))) = ANY($2::text[])
		))
		AND ` + schema.UncheckedFirstSQL("q.contact_email", "$1")

func (m *V61Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	for _, statement := range v61WorkspaceStatements() {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			var pgErr *pq.Error
			if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
				return fmt.Errorf("v61: failed to add the unchecked share's columns to workspace %s: another connection has held email_queue or sender_domains for 20 seconds; nothing was changed. End its transaction (pg_stat_activity shows it) and start the server again: %w", workspace.ID, err)
			}
			return fmt.Errorf("v61: failed to add the unchecked share's columns to workspace %s: %w", workspace.ID, err)
		}
	}
	skipped := []string{}
	for _, category := range workspace.Settings.EffectiveSendingRules().UncheckedShareSkipCategories {
		skipped = append(skipped, domain.NormalizeUncheckedShareCategory(category))
	}
	if _, err := db.ExecContext(ctx, v61MarkWaitingSQL, time.Now().UTC(), pq.Array(skipped)); err != nil {
		return fmt.Errorf("v61: failed to mark the waiting emails of workspace %s that are first emails to people without a good check: %w", workspace.ID, err)
	}
	return nil
}

func init() {
	Register(&V61Migration{})
}
