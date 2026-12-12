package migrations

import (
	"context"
	"fmt"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
)

// V56Migration gives sender_domains the settings of its warm-up and of its bounce stop, and a
// log of what happened to a domain on each day (12 Dec 2026).
//
// Until 56 the warm-up lived outside the engine: a controller on the CRM box judged each
// integration's day and rewrote its throttle (max_per_window and group_limits), and a
// second script held a domain through the blocklist trigger tables. From 56 the engine owns
// both. While `warmup_enabled` is on the domain's limit is `warmup_cap` (the start limit
// `warmup_start_cap` when it is NULL), moved one judged day at a time along the growth scale
// `warmup_steps` (25% for days 2-5, 15% for 6-10, 10% for 11-14, 3% forever after), with a
// bad day cutting it by `warmup_bad_day_cut_pct` never below the start limit, and a clean day
// that sent less than `warmup_min_use_pct` of its limit holding it where it is; `daily_cap`
// is ignored. The domain's day is judged once a day on the day before from the feedback
// source the domain declares (`feedback_source`); and a domain whose hard bounces of the day
// reach `bounce_stop_threshold_pct` stops for the rest of the day (`held_gate`, v54's state,
// with the reason in plain words) and is sending again when the day turns.
// `bounce_stop_today_rate` and `bounce_stop_at` are the engine's own writes.
//
// Every column is added IF NOT EXISTS with a default, and none writes a row's cap: the
// warm-up is off for every row that exists (`warmup_enabled` false), so `daily_cap` stays the
// cap of every domain on the day the migration runs. The bounce stop is switched on nowhere
// by the migration (`bounce_stop_enabled` is nullable with no default, and no existing row
// is given a value, Judge's included): null follows the workspace's sending rule
// `bounce_stop_scope` ("all", the default, stops every domain that is not set to false;
// "listed" stops only the domains set to true), and the deploy notes name the domains to set
// to true to match the box's own gate. `bounce_stop_reason`, `bounce_stop_changed_by` and
// `bounce_stop_changed_at` say why, by whom and when a person last changed it. Once on it
// changes no cap; it holds a domain only on a day whose bounces reach the threshold.
//
// `sender_domain_log` holds one row for each thing that happened to a domain on a day: its
// judgement, its stop, its resume. (domain, day, kind) is the key, so a day's judgement is
// claimed by the first worker that inserts it and never made twice, and the page's small
// history reads what happened from it.
//
// No column of contacts, lists, contact_lists, custom_events or contact_timeline is touched, so
// no automation trigger function needs regenerating. New workspaces get the columns and the
// table from internal/database/init.go.
type V56Migration struct{}

func (m *V56Migration) GetMajorVersion() float64  { return 56.0 }
func (m *V56Migration) HasSystemUpdate() bool     { return false }
func (m *V56Migration) HasWorkspaceUpdate() bool  { return true }
func (m *V56Migration) ShouldRestartServer() bool { return false }

func (m *V56Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

// v56DefaultSteps is the growth scale every row starts on: days 2-5 grow 25%, 6-10 15%,
// 11-14 10%, and 15 onwards 3% a day forever.
const v56DefaultSteps = `[{"until_day":5,"growth_pct":25},{"until_day":10,"growth_pct":15},{"until_day":14,"growth_pct":10},{"until_day":null,"growth_pct":3}]`

// v56WorkspaceStatements is every statement the workspace update runs, in order. All are
// idempotent, and none writes a row.
func v56WorkspaceStatements() []string {
	return []string{
		`ALTER TABLE sender_domains ADD COLUMN IF NOT EXISTS warmup_enabled BOOLEAN NOT NULL DEFAULT false`,
		`ALTER TABLE sender_domains ADD COLUMN IF NOT EXISTS warmup_start_cap INTEGER NOT NULL DEFAULT 500`,
		`ALTER TABLE sender_domains ADD COLUMN IF NOT EXISTS warmup_steps JSONB NOT NULL DEFAULT '` + v56DefaultSteps + `'`,
		`ALTER TABLE sender_domains ADD COLUMN IF NOT EXISTS warmup_bad_day_cut_pct NUMERIC NOT NULL DEFAULT 25`,
		`ALTER TABLE sender_domains ADD COLUMN IF NOT EXISTS warmup_min_use_pct NUMERIC NOT NULL DEFAULT 50`,
		`ALTER TABLE sender_domains ADD COLUMN IF NOT EXISTS warmup_cap NUMERIC`,
		`ALTER TABLE sender_domains ADD COLUMN IF NOT EXISTS feedback_source TEXT`,
		`ALTER TABLE sender_domains ADD COLUMN IF NOT EXISTS bounce_stop_enabled BOOLEAN`,
		// A column an earlier build of this migration added NOT NULL with a default keeps its
		// rows as they are and becomes nullable with none: the migration switches nothing on.
		`ALTER TABLE sender_domains ALTER COLUMN bounce_stop_enabled DROP NOT NULL`,
		`ALTER TABLE sender_domains ALTER COLUMN bounce_stop_enabled DROP DEFAULT`,
		`ALTER TABLE sender_domains ADD COLUMN IF NOT EXISTS bounce_stop_reason TEXT`,
		`ALTER TABLE sender_domains ADD COLUMN IF NOT EXISTS bounce_stop_changed_by TEXT`,
		`ALTER TABLE sender_domains ADD COLUMN IF NOT EXISTS bounce_stop_changed_at TIMESTAMPTZ`,
		`ALTER TABLE sender_domains ADD COLUMN IF NOT EXISTS bounce_stop_threshold_pct NUMERIC NOT NULL DEFAULT 5`,
		`ALTER TABLE sender_domains ADD COLUMN IF NOT EXISTS bounce_stop_today_rate NUMERIC`,
		`ALTER TABLE sender_domains ADD COLUMN IF NOT EXISTS bounce_stop_at TIMESTAMPTZ`,
		`DO $$
		BEGIN
			IF NOT EXISTS (
				SELECT 1 FROM pg_constraint
				WHERE conname = 'sender_domains_feedback_source_check'
					AND conrelid = 'sender_domains'::regclass
			) THEN
				ALTER TABLE sender_domains ADD CONSTRAINT sender_domains_feedback_source_check
					CHECK (feedback_source IS NULL OR feedback_source IN ('unione_events', 'provider_events', 'message_history'));
			END IF;
		END $$`,
		v56SenderDomainLogDDL,
		// A log table an earlier build of this migration made holds the three kinds only: the
		// engine's choice of a feedback source is logged as a fourth.
		`DO $$
		BEGIN
			IF EXISTS (
				SELECT 1 FROM pg_constraint
				WHERE conname = 'sender_domain_log_kind_check'
					AND conrelid = 'sender_domain_log'::regclass
					AND pg_get_constraintdef(oid) NOT LIKE '%feedback_source%'
			) THEN
				ALTER TABLE sender_domain_log DROP CONSTRAINT sender_domain_log_kind_check;
				ALTER TABLE sender_domain_log ADD CONSTRAINT sender_domain_log_kind_check
					CHECK (kind IN ('judgement', 'stop', 'resume', 'feedback_source'));
			END IF;
		END $$`,
	}
}

// v56SenderDomainLogDDL creates the log of what happened to a sender domain on a day. It is the
// statement internal/database/init.go runs too, so a fresh workspace and a migrated one get the
// same table.
const v56SenderDomainLogDDL = `CREATE TABLE IF NOT EXISTS sender_domain_log (
			domain TEXT NOT NULL,
			day DATE NOT NULL,
			kind TEXT NOT NULL CHECK (kind IN ('judgement', 'stop', 'resume', 'feedback_source')),
			outcome TEXT NOT NULL DEFAULT '',
			detail TEXT NOT NULL DEFAULT '',
			day_before INTEGER,
			day_after INTEGER,
			cap_after INTEGER,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			PRIMARY KEY (domain, day, kind)
		)`

func (m *V56Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	for _, statement := range v56WorkspaceStatements() {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("v56: failed to add the warm-up settings to the sender domains of workspace %s: %w", workspace.ID, err)
		}
	}
	return nil
}

func init() {
	Register(&V56Migration{})
}
