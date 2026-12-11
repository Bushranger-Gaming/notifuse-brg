package migrations

import (
	"context"
	"fmt"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
)

// V52Migration adds the sender_domains table to workspaces that already exist, and seeds
// one row per sending domain of the workspace's email integrations (11 Dec 2026). A
// sender domain's record is the one home of the numbers that were until now written into
// the integrations from outside or kept in the CRM's own tables: the daily cap its sends
// are held to (enforced on the queue's existing destination throttle, a 24-hour sliding
// window), the warm-up state that moves that cap day by day (day, status, gates, hold,
// start date, last reason), the blocklist verdicts of the domain checkers, and the
// provider's own view of the domain. The rows are seeded with daily_cap 480, today's
// effective per-domain pace, and every warm-up and blocklist field NULL: the CRM's
// controllers copy their state in later through the audited senderDomains.update route,
// which is a separate PR. A domain with no row sends as it always did. New workspaces get
// the table from internal/database/init.go. No column of contacts, lists, contact_lists,
// custom_events or contact_timeline is touched, so no automation trigger function needs
// regenerating.
type V52Migration struct{}

func (m *V52Migration) GetMajorVersion() float64  { return 52.0 }
func (m *V52Migration) HasSystemUpdate() bool     { return false }
func (m *V52Migration) HasWorkspaceUpdate() bool  { return true }
func (m *V52Migration) ShouldRestartServer() bool { return false }

func (m *V52Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

// v52WorkspaceStatements is every statement the workspace update runs, in order.
func v52WorkspaceStatements() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS sender_domains (
			domain TEXT PRIMARY KEY,
			daily_cap INTEGER NOT NULL,
			warmup_day INTEGER,
			warmup_status TEXT,
			warmup_gates_enabled BOOLEAN,
			warmup_hold BOOLEAN,
			warmup_start_date TIMESTAMPTZ,
			last_reason TEXT,
			blocklist_status TEXT,
			blocklist_since TIMESTAMPTZ,
			blocklist_checked_at TIMESTAMPTZ,
			vendor_info JSONB,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_by TEXT NOT NULL DEFAULT ''
		)`,
	}
}

// v52SendingDomains lists every domain the workspace's email integrations send from, in
// the order they are first met.
func v52SendingDomains(workspace *domain.Workspace) []string {
	seen := make(map[string]struct{})
	var domains []string
	for _, integration := range workspace.Integrations {
		if integration.Type != domain.IntegrationTypeEmail {
			continue
		}
		for _, sender := range integration.EmailProvider.Senders {
			name := domain.SenderDomainOfEmail(sender.Email)
			if name == "" {
				continue
			}
			if _, ok := seen[name]; ok {
				continue
			}
			seen[name] = struct{}{}
			domains = append(domains, name)
		}
	}
	return domains
}

func (m *V52Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	for _, statement := range v52WorkspaceStatements() {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("v52: failed to create the sender domains table for workspace %s: %w", workspace.ID, err)
		}
	}

	// One row per sending domain, at today's effective pace, warm-up and blocklist NULL.
	// ON CONFLICT DO NOTHING keeps the seed idempotent and never over a row someone wrote.
	for _, name := range v52SendingDomains(workspace) {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO sender_domains (domain, daily_cap, updated_at, updated_by)
				VALUES ($1, $2, NOW(), 'migration')
				ON CONFLICT (domain) DO NOTHING`,
			name, domain.SenderDomainSeedDailyCap,
		); err != nil {
			return fmt.Errorf("v52: failed to seed the sender domain %s of workspace %s: %w", name, workspace.ID, err)
		}
	}
	return nil
}

func init() {
	Register(&V52Migration{})
}
