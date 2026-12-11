package migrations

import (
	"context"
	"fmt"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
)

// V54Migration gives sender_domains the state a domain's senders are held by: whether it
// may send at all (active, or held by whoever its word names — the warm-up gate, a
// blocklist listing, a person), why, since when, and by whom (12 Dec 2026).
//
// Until 54 the caps of a domain were enforced (v52) but its holds were not: nothing in
// the database said a sender may not send, so the pool pick picked held senders and
// journeys stalled on them, holds lived in hand-made brg_* trigger tables on the box,
// and the blocklist verdict, stored since v52, meant nothing. From 54 the state is the
// one word every send path asks after (domain.CheckSenderEligibility): a pool pick
// leaves the held senders out and falls back to the pool's other senders, and a queued
// row whose sender became held waits in the queue until the domain is released. The
// words after held_ name who holds the domain, so a release is made by whoever made the
// hold: the console's Hold button writes held_manual with a reason, a blocklist
// listing writes held_blocklist through the same audited route the verdicts take, and
// the warm-up gate's word, held_gate, is reserved for its own seed (v55).
//
// state is active by the column's default, so every row that exists comes to it active
// and no workspace's pace or state changes on the day the migration runs: holds are
// seeded after the deploy by hand (the Bird senders, whose hold lives today in
// brg_bird_hold_ints on the box, are seeded held_manual through senderDomains.update in
// the deploy steps, with their reason), never by this migration — a hold the migration
// invented could not be released by the person who did not make it.
//
// No column of contacts, lists, contact_lists, custom_events or contact_timeline is
// touched, so no automation trigger function needs regenerating. New workspaces get the
// columns from internal/database/init.go.
type V54Migration struct{}

func (m *V54Migration) GetMajorVersion() float64  { return 54.0 }
func (m *V54Migration) HasSystemUpdate() bool     { return false }
func (m *V54Migration) HasWorkspaceUpdate() bool  { return true }
func (m *V54Migration) ShouldRestartServer() bool  { return false }

func (m *V54Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

// v54WorkspaceStatements is every statement the workspace update runs, in order. The
// four column adds are IF NOT EXISTS, so a workspace that already has the columns (a
// failed run retried, a manual copy) passes through untouched, and none writes a row:
// state takes its default, the reason, since and by stay NULL until the first hold. The
// CHECK keeps the column to the four states — every row that exists holds 'active', the
// default, so it takes on no workspace — and is added only when no constraint of its
// name is there, which keeps the statement idempotent the same way.
func v54WorkspaceStatements() []string {
	return []string{
		`ALTER TABLE sender_domains ADD COLUMN IF NOT EXISTS state TEXT NOT NULL DEFAULT 'active'`,
		`ALTER TABLE sender_domains ADD COLUMN IF NOT EXISTS state_reason TEXT`,
		`ALTER TABLE sender_domains ADD COLUMN IF NOT EXISTS state_since TIMESTAMPTZ`,
		`ALTER TABLE sender_domains ADD COLUMN IF NOT EXISTS state_by TEXT NOT NULL DEFAULT ''`,
		`DO $$
		BEGIN
			IF NOT EXISTS (
				SELECT 1 FROM pg_constraint
				WHERE conname = 'sender_domains_state_check'
					AND conrelid = 'sender_domains'::regclass
			) THEN
				ALTER TABLE sender_domains ADD CONSTRAINT sender_domains_state_check
					CHECK (state IN ('active', 'held_gate', 'held_blocklist', 'held_manual'));
			END IF;
		END $$`,
	}
}

func (m *V54Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	for _, statement := range v54WorkspaceStatements() {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("v54: failed to add the state columns to the sender domains of workspace %s: %w", workspace.ID, err)
		}
	}
	return nil
}

func init() {
	Register(&V54Migration{})
}