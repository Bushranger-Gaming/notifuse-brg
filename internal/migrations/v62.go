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

// V62Migration gives the mail-server way of Microsoft's mailbox checks (lane ms_mail) the columns of its limits (13 Dec 2026): the silent
// answers of the made-up control at hotmail.com since the lane rested for it, how many people the reading "Microsoft accepts every address at
// hotmail.com" passed on a day (so that a whole import can not pass like that), and the mailbox that passed before and was refused as
// proof (not asked again as proof for 30 days if another exists; whether it was the first refusal), and how many people housekeeping had
// rejected as invalid in the 12 hours before the last spell of refusals was proven (the seventh column, mail_rejected_before).
//
// Columns on email_validation_state only, each with a default or empty; no row is written. The way back to v61: the columns may stay, v61
// names every column it writes and reads. Every statement is idempotent. New workspaces get the columns from internal/database/init.go.
type V62Migration struct{}

func (m *V62Migration) GetMajorVersion() float64  { return 62.0 }
func (m *V62Migration) HasSystemUpdate() bool     { return false }
func (m *V62Migration) HasWorkspaceUpdate() bool  { return true }
func (m *V62Migration) ShouldRestartServer() bool { return false }

func (m *V62Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

// v62WorkspaceStatements is the statements of the workspace update, in order. Every worker locks the gate's one row, and adding a column
// takes the table's lock: somebody else's open transaction on it would keep the server from starting without a word, so after 20
// seconds the migration fails and says so.
func v62WorkspaceStatements() []string {
	statements := []string{`SET LOCAL lock_timeout = '20s'`}
	statements = append(statements, schema.EmailValidationMailLimitsDefinitions()...)
	return append(statements, `SET LOCAL lock_timeout TO DEFAULT`)
}

func (m *V62Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	for _, statement := range v62WorkspaceStatements() {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			var pgErr *pq.Error
			if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
				return fmt.Errorf("v62: failed to add the Microsoft mail server's limits to workspace %s: another connection has held email_validation_state for 20 seconds; nothing was changed. End its transaction (pg_stat_activity shows it) and start the server again: %w", workspace.ID, err)
			}
			return fmt.Errorf("v62: failed to add the Microsoft mail server's limits to workspace %s: %w", workspace.ID, err)
		}
	}
	return nil
}

func init() {
	Register(&V62Migration{})
}
