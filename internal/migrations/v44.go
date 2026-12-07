package migrations

import (
	"context"
	"fmt"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// V44Migration adds ten more custom string, number and datetime fields to
// contacts, on workspaces that already exist: custom_string_6..15,
// custom_number_6..15 and custom_datetime_6..15. custom_json stays at five.
//
//  1. contacts gains the thirty columns. All are nullable with no default, so
//     ADD COLUMN is a catalog change and rewrites no table. The ALTER takes
//     ACCESS EXCLUSIVE on contacts, held until commit; lock_timeout makes a
//     busy table fail the migration (retried on the next start) rather than
//     queue every write behind it.
//  2. track_contact_changes() and webhook_contacts_trigger() are reinstalled
//     from the shared schema package, whose column lists now include the new
//     fields: a change of one writes a contact.updated timeline row and sends
//     a contact.updated webhook. The triggers stay attached: replacing a
//     function body takes no table lock.
//
// New workspaces get the columns from internal/database/init.go, which builds
// its contacts table from the same domain column list.
//
// No automation trigger function needs regenerating: no column is renamed or
// dropped, and none of them can reference a column that did not exist.
type V44Migration struct{}

func (m *V44Migration) GetMajorVersion() float64 { return 44.0 }

func (m *V44Migration) HasSystemUpdate() bool { return false }

func (m *V44Migration) HasWorkspaceUpdate() bool { return true }

func (m *V44Migration) ShouldRestartServer() bool { return false }

func (m *V44Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

// v44CustomColumnDefs pairs each new custom column with its type, matching the
// types the original five of each family carry.
var v44CustomColumnDefs = []struct {
	column   string
	typeName string
}{
	{"custom_string", "VARCHAR(255)"},
	{"custom_number", "DECIMAL"},
	{"custom_datetime", "TIMESTAMP WITH TIME ZONE"},
}

// v44WorkspaceStatements is every statement the workspace update runs, in order.
func v44WorkspaceStatements() []string {
	statements := []string{
		`SET LOCAL lock_timeout = '5s'`,
		schema.TrackContactChangesFunction(),
		schema.WebhookContactsTriggerFunction(),
	}
	for _, family := range v44CustomColumnDefs {
		var alter string
		for i := 6; i <= 15; i++ {
			column := fmt.Sprintf("%s_%d", family.column, i)
			if alter != "" {
				alter += ",\n\t\t\t"
			}
			alter += fmt.Sprintf("ADD COLUMN IF NOT EXISTS %s %s", column, family.typeName)
		}
		statements = append(statements, "ALTER TABLE contacts\n\t\t\t"+alter)
	}
	return statements
}

func (m *V44Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	for _, statement := range v44WorkspaceStatements() {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("v44: failed to add custom fields for workspace %s: %w", workspace.ID, err)
		}
	}
	return nil
}

func init() {
	Register(&V44Migration{})
}
