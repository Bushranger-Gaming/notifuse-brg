package migrations

import (
	"context"
	"fmt"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// V47Migration stops a hard bounce or a complaint recorded on a message from overwriting a
// contact's opt-out, on workspaces that already exist.
//
// Until 47 the message_history trigger functions set contact_lists.status = 'bounced' on
// every row that was not already complained or bounced, and 'complained' on every row that
// was not already complained. An 'unsubscribed' row became 'bounced' and lost what it said;
// re-enabling the bounce on the Deliverability page then made the contact 'active' again, and
// the same happened to a 'pending' row (a double opt-in never confirmed). From 47 a hard
// bounce turns an 'active' or a 'pending' row into 'bounced' (the dead address must stop
// being mailed; re-enable returns a pending row to pending, from its timeline) and never an
// 'unsubscribed' one, and a complaint turns anything but an 'unsubscribed' row into
// 'complained'.
//
//  1. apply_message_status_to_contact_lists(), which track_message_history_changes() calls
//     and which a workspace created at 42 or later has as its only status writer, is
//     reinstalled with the guards.
//  2. A workspace that existed before 42 keeps message_history_status_trigger and
//     its function update_contact_lists_on_status_change(), which fires after the first and
//     whose body (v17's) has the old guards: left alone it would bounce the 'unsubscribed'
//     row the first function declined to touch. Its body is replaced by the same
//     rule. The trigger is neither dropped nor created, since that would hold ACCESS
//     EXCLUSIVE on message_history until the migration commits; replacing a function body
//     takes no table lock. A workspace without that function (created at 42 or later) is left
//     without it.
//
// Rows that were already overwritten stay as they are: the migration cannot know what they
// were. deliverability.reenable no longer trusts them (see DeliverabilityRepository).
type V47Migration struct{}

func (m *V47Migration) GetMajorVersion() float64 { return 47.0 }

func (m *V47Migration) HasSystemUpdate() bool { return false }

func (m *V47Migration) HasWorkspaceUpdate() bool { return true }

func (m *V47Migration) ShouldRestartServer() bool { return false }

func (m *V47Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

// v47LegacyStatusFunctionExists asks whether the pre-42 trigger function is installed.
const v47LegacyStatusFunctionExists = `SELECT EXISTS (SELECT 1 FROM pg_proc WHERE proname = 'update_contact_lists_on_status_change')`

// v47LegacyStatusFunction is update_contact_lists_on_status_change() with the guards of
// apply_message_status_to_contact_lists(): the body v17 gave it, which only updates an
// existing row, with the 47 rule for which statuses a complaint and a hard bounce replace.
const v47LegacyStatusFunction = `
		CREATE OR REPLACE FUNCTION update_contact_lists_on_status_change()
		RETURNS TRIGGER AS $$
		BEGIN
			-- Complaint: replaces an active, pending or bounced status; an unsubscribed
			-- row keeps the opt-out it already records
			IF NEW.complained_at IS NOT NULL AND OLD.complained_at IS NULL THEN
				IF NEW.list_id IS NOT NULL THEN
					UPDATE contact_lists
					SET status = 'complained',
						updated_at = NEW.complained_at
					WHERE email = NEW.contact_email
					AND list_id = NEW.list_id
					AND status NOT IN ('complained', 'unsubscribed');
				END IF;
			END IF;

			-- Hard bounce (the application sets bounced_at only for those): turns an active or
			-- pending row into bounced and nothing else
			IF NEW.bounced_at IS NOT NULL AND OLD.bounced_at IS NULL THEN
				IF NEW.list_id IS NOT NULL THEN
					UPDATE contact_lists
					SET status = 'bounced',
						updated_at = NEW.bounced_at
					WHERE email = NEW.contact_email
					AND list_id = NEW.list_id
					AND status IN ('active', 'pending');
				END IF;
			END IF;

			RETURN NEW;
		END;
		$$ LANGUAGE plpgsql
	`

func (m *V47Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	if _, err := db.ExecContext(ctx, schema.ApplyMessageStatusToContactListsFunction()); err != nil {
		return fmt.Errorf("v47: failed to install the guarded status function for workspace %s: %w", workspace.ID, err)
	}

	var legacy bool
	if err := db.QueryRowContext(ctx, v47LegacyStatusFunctionExists).Scan(&legacy); err != nil {
		return fmt.Errorf("v47: failed to look for the pre-42 status function for workspace %s: %w", workspace.ID, err)
	}
	if legacy {
		if _, err := db.ExecContext(ctx, v47LegacyStatusFunction); err != nil {
			return fmt.Errorf("v47: failed to guard the pre-42 status function for workspace %s: %w", workspace.ID, err)
		}
	}
	return nil
}

func init() {
	Register(&V47Migration{})
}
