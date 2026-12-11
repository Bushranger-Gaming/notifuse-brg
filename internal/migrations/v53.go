package migrations

import (
	"context"
	"fmt"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// V53Migration makes the list status a hard bounce sets class-aware, and has every
// suppression remembered by address, on workspaces that already exist.
//
// Until 53 apply_message_status_to_contact_lists() — the function the message_history
// trigger calls — set the message's own list to bounced for ANY hard bounce, whatever the
// reason said. A rejection that followed the SENDER (Gmail's DMARC 5.7.26, iCloud 4.1.8, a
// block list) or the mail's CONTENT (Gmail's "likely unsolicited mail", Microsoft's HM08) says
// nothing about the player's mailbox, yet it bounced the player's list, and the next email of
// the flow was gated out by that status: the player never got it. The flow's delay judges
// those rejections and retries from another sender, but the status it could not stop made the
// retry the only email the player would ever get.
//
// From 53 the writer says. The ingest classifies the reason it is storing (domain.ClassifyBounceEvent, the
// one home of the classes) and sets the transaction-local setting notifuse.bounce_suppresses to
// 'off' for a bounce that does not suppress; the function then changes no list status and
// writes no email_suppressions row. 'on', an absent setting and an empty one — every other
// writer — suppress, exactly as before. A bounce that suppresses, and every complaint, are now
// also written to email_suppressions (record_email_suppression()), the single home of "this
// address bounced or complained" that v51 added: before 53 only contactLists.suppress wrote it,
// so a bounce recorded on a message left the address free to be mailed again once its contact
// was deleted and re-created.
//
//  1. record_email_suppression() is installed: the SQL form of contactLists.suppress's upsert.
//  2. apply_message_status_to_contact_lists() is reinstalled class-aware, with the same
//     signature track_message_history_changes() calls.
//  3. A workspace that existed before 42 keeps message_history_status_trigger and its function
//     update_contact_lists_on_status_change(), which fires after the first and whose body (v47's)
//     bounces the list for any hard bounce: left alone it would undo the first function's
//     decision. Its body is replaced by the same rule. The trigger is neither dropped nor
//     created, since that would hold ACCESS EXCLUSIVE on message_history until the migration
//     commits; replacing a function body takes no table lock. A workspace without that function
//     is left without it.
//
// No table or column changes: contacts, contact_lists, lists, custom_events and contact_timeline
// are not altered, so no automation trigger function needs regenerating (the V38 pattern is for
// column changes those conditions reference). Rows an earlier hard bounce already set to bounced
// stay as they are: the migration cannot know which of them followed the sender, and no copy of
// the classifier lives in SQL.
type V53Migration struct{}

func (m *V53Migration) GetMajorVersion() float64 { return 53.0 }

func (m *V53Migration) HasSystemUpdate() bool { return false }

func (m *V53Migration) HasWorkspaceUpdate() bool { return true }

func (m *V53Migration) ShouldRestartServer() bool { return false }

func (m *V53Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

// v53LegacyStatusFunctionExists asks whether the pre-42 trigger function is installed.
const v53LegacyStatusFunctionExists = `SELECT EXISTS (SELECT 1 FROM pg_proc WHERE proname = 'update_contact_lists_on_status_change')`

// v53LegacyStatusFunction is update_contact_lists_on_status_change() with v47's guards and the
// writer's say: a hard bounce whose writer set notifuse.bounce_suppresses to 'off' changes no
// list. The complaint half is v47's. The address memory (email_suppressions) is written by
// apply_message_status_to_contact_lists(), which fires first; this function only keeps the
// list rows in step.
const v53LegacyStatusFunction = `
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
			-- pending row into bounced and nothing else, unless the writer said the bounce does
			-- not suppress (it followed the sender or the content, not the mailbox)
			IF NEW.bounced_at IS NOT NULL AND OLD.bounced_at IS NULL THEN
				IF NEW.list_id IS NOT NULL
					AND COALESCE(NULLIF(current_setting('notifuse.bounce_suppresses', true), ''), 'on') <> 'off' THEN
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

func (m *V53Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	if _, err := db.ExecContext(ctx, schema.RecordEmailSuppressionFunction()); err != nil {
		return fmt.Errorf("v53: failed to install record_email_suppression for workspace %s: %w", workspace.ID, err)
	}
	if _, err := db.ExecContext(ctx, schema.ApplyMessageStatusToContactListsFunction()); err != nil {
		return fmt.Errorf("v53: failed to install the class-aware status function for workspace %s: %w", workspace.ID, err)
	}

	var legacy bool
	if err := db.QueryRowContext(ctx, v53LegacyStatusFunctionExists).Scan(&legacy); err != nil {
		return fmt.Errorf("v53: failed to look for the pre-42 status function for workspace %s: %w", workspace.ID, err)
	}
	if legacy {
		if _, err := db.ExecContext(ctx, v53LegacyStatusFunction); err != nil {
			return fmt.Errorf("v53: failed to make the pre-42 status function class-aware for workspace %s: %w", workspace.ID, err)
		}
	}
	return nil
}

func init() {
	Register(&V53Migration{})
}
