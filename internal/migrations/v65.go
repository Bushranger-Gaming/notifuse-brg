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

// V65Migration adds the numbers of a day per checker server and the asking counts of a person (part 2 of several checker servers, 13 Dec 2026):
// the table email_validation_server_days (starts, answers, noes per server, day and provider group: the status shows the split of the checks of
// today per provider and server on starts, the answers beside them, and the final noes per server and day so that bounces can be split by server
// later), asked on email_validation_rows (how often a person was asked, per server, written with the decision), and mail_refusal_people on
// email_validation_state (at a stop for refusals in a row, how many different people they came from). Nothing is rewritten; no row is written.
// New workspaces get the same from internal/database/init.go.
type V65Migration struct{}

func (m *V65Migration) GetMajorVersion() float64  { return 65.0 }
func (m *V65Migration) HasSystemUpdate() bool     { return false }
func (m *V65Migration) HasWorkspaceUpdate() bool  { return true }
func (m *V65Migration) ShouldRestartServer() bool { return false }

func (m *V65Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

// v65WorkspaceStatements is the statements of the workspace update, in order. The lock timeout is the one of v62 and v64: somebody else's open
// transaction on the rows would keep the server from starting without a word, so after 20 seconds the migration fails and says so.
func v65WorkspaceStatements() []string {
	statements := []string{`SET LOCAL lock_timeout = '20s'`}
	statements = append(statements, schema.EmailValidationServerDayDefinitions()...)
	return append(statements, `SET LOCAL lock_timeout TO DEFAULT`)
}

func (m *V65Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	for _, statement := range v65WorkspaceStatements() {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			var pgErr *pq.Error
			if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
				return fmt.Errorf("v65: failed to add the day counts of the checker servers of workspace %s: another connection has held one of its tables for 20 seconds; nothing was changed. End its transaction (pg_stat_activity shows it) and start the server again: %w", workspace.ID, err)
			}
			return fmt.Errorf("v65: failed to add the day counts of the checker servers of workspace %s: %w", workspace.ID, err)
		}
	}
	return nil
}

func init() {
	Register(&V65Migration{})
}
