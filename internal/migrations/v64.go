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

// V64Migration prepares the email checker for several checker servers (any number) that check one upload at once (13 Dec 2026): the
// check on email_validation_state allows the ids 1 and up (row 1 is the server there always was, the others are made by the code when a
// server is used), and the pace starts, the checks of a lane and the rows carry the server they belong to (server, default 1), the rows
// also the server whose refusal became the note ms_invalid_once (first_server, null). It also holds the numbers of a day per checker
// server (the table email_validation_server_days: starts, answers and noes per server, day and provider group), the asking counts of a
// person (rows.asked) and what a stop for refusals in a row came from (state.mail_refusal_people). Version 63 belongs to another branch
// and is not used.
//
// No row is written and no table is rewritten: a column with a constant default is only kept in the catalog on this PostgreSQL. The way
// back to v62 is in the changelog under [64.0]: the old build reads row 1 only, but has no server in its filters. Every statement is
// idempotent. New workspaces get the same from internal/database/init.go.
type V64Migration struct{}

func (m *V64Migration) GetMajorVersion() float64  { return 64.0 }
func (m *V64Migration) HasSystemUpdate() bool     { return false }
func (m *V64Migration) HasWorkspaceUpdate() bool  { return true }
func (m *V64Migration) ShouldRestartServer() bool { return false }

func (m *V64Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

// v64WorkspaceStatements is the statements of the workspace update, in order. Every worker locks the gate's rows, and changing the
// table takes its lock: somebody else's open transaction on it would keep the server from starting without a word, so after 20 seconds
// the migration fails and says so.
func v64WorkspaceStatements() []string {
	statements := []string{`SET LOCAL lock_timeout = '20s'`}
	statements = append(statements, schema.EmailValidationServersDefinitions()...)
	return append(statements, `SET LOCAL lock_timeout TO DEFAULT`)
}

func (m *V64Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	for _, statement := range v64WorkspaceStatements() {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			var pgErr *pq.Error
			if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
				return fmt.Errorf("v64: failed to prepare the email checker of workspace %s for more than one server: another connection has held one of its tables for 20 seconds; nothing was changed. End its transaction (pg_stat_activity shows it) and start the server again: %w", workspace.ID, err)
			}
			return fmt.Errorf("v64: failed to prepare the email checker of workspace %s for more than one server: %w", workspace.ID, err)
		}
	}
	return nil
}

func init() {
	Register(&V64Migration{})
}
