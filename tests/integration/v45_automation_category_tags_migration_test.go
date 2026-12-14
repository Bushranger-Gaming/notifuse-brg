//go:build integration
// +build integration

package integration

import (
	"context"
	"testing"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/migrations"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestV45AutomationCategoryTagsMigration puts a workspace back in its pre-45 state —
// no category or tags columns on automations — with a live automation running, then
// runs v45 the way the manager does, twice, and checks the workspace behaves as a
// fresh one: the columns appear, existing rows get NULL and '{}', and the live
// automation's trigger still enrols contacts afterwards.
func TestV45AutomationCategoryTagsMigration(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer func() { suite.Cleanup() }()

	factory := suite.DataFactory
	bg := context.Background()

	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	_, err = factory.SetupWorkspaceWithSMTPProvider(workspace.ID)
	require.NoError(t, err)
	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	// A live automation, installed and firing, that must keep firing across the
	// migration: that is the one thing a broken v45 would take down silently.
	list, err := factory.CreateList(workspace.ID, testutil.WithListName("V45 Migration List"))
	require.NoError(t, err)
	template, err := factory.CreateTemplate(workspace.ID, testutil.WithTemplateName("V45 Migration Email"))
	require.NoError(t, err)
	automation, err := factory.CreateAutomation(workspace.ID,
		testutil.WithAutomationName("V45 Migration Automation"),
		testutil.WithAutomationListID(list.ID),
		testutil.WithAutomationTrigger(&domain.TimelineTriggerConfig{
			EventKind: "list.subscribed",
			ListID:    &list.ID,
			Frequency: domain.TriggerFrequencyEveryTime,
		}),
	)
	require.NoError(t, err)
	triggerNode, err := factory.CreateAutomationNode(workspace.ID,
		testutil.WithNodeAutomationID(automation.ID),
		testutil.WithNodeType(domain.NodeTypeTrigger),
		testutil.WithNodeConfig(map[string]interface{}{}),
	)
	require.NoError(t, err)
	emailNode, err := factory.CreateAutomationNode(workspace.ID,
		testutil.WithNodeAutomationID(automation.ID),
		testutil.WithNodeType(domain.NodeTypeEmail),
		testutil.WithNodeConfig(map[string]interface{}{"template_id": template.ID}),
	)
	require.NoError(t, err)
	require.NoError(t, factory.UpdateAutomationNodeNextNodeID(workspace.ID, automation.ID, triggerNode.ID, emailNode.ID))
	require.NoError(t, factory.UpdateAutomationRootNode(workspace.ID, automation.ID, triggerNode.ID))
	require.NoError(t, factory.ActivateAutomation(workspace.ID, automation.ID))

	enroll := func(t *testing.T, email string) {
		t.Helper()
		contact, err := factory.CreateContact(workspace.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID,
			testutil.WithContactListEmail(contact.Email),
			testutil.WithContactListListID(list.ID),
			testutil.WithContactListStatus(domain.ContactListStatusActive),
		)
		require.NoError(t, err)
		ca, err := factory.GetContactAutomation(workspace.ID, automation.ID, email)
		require.NoError(t, err, "the live automation's trigger must enrol the contact")
		require.NotNil(t, ca, "the live automation's trigger must enrol the contact")
	}

	enroll(t, "v45-before@example.com")

	dropSettingChangeTriggers(t, bg, db)
	// --- pre-45 state ----------------------------------------------------------------
	for _, statement := range []string{
		`DROP INDEX IF EXISTS idx_automations_category`,
		`DROP INDEX IF EXISTS idx_automations_tags`,
		`ALTER TABLE automations DROP COLUMN IF EXISTS category, DROP COLUMN IF EXISTS tags`,
	} {
		_, err := db.ExecContext(bg, statement)
		require.NoError(t, err)
	}

	runV45 := func(t *testing.T) {
		t.Helper()
		tx, err := db.BeginTx(bg, nil)
		require.NoError(t, err)
		if mErr := (&migrations.V45Migration{}).UpdateWorkspace(bg, &config.Config{}, workspace, tx); mErr != nil {
			_ = tx.Rollback()
			t.Fatalf("v45 UpdateWorkspace failed: %v", mErr)
		}
		require.NoError(t, tx.Commit())
	}
	runV45(t)
	runV45(t) // idempotent

	t.Run("the columns exist with the planned shapes", func(t *testing.T) {
		rows, err := db.QueryContext(bg, `
			SELECT column_name, is_nullable, data_type, coalesce(column_default, '')
			FROM information_schema.columns
			WHERE table_name = 'automations' AND column_name IN ('category', 'tags')`)
		require.NoError(t, err)
		defer rows.Close()
		got := map[string][3]string{}
		for rows.Next() {
			var name, nullable, dataType, defaultValue string
			require.NoError(t, rows.Scan(&name, &nullable, &dataType, &defaultValue))
			got[name] = [3]string{nullable, dataType, defaultValue}
		}
		require.NoError(t, rows.Err())
		require.Contains(t, got, "category")
		assert.Equal(t, "YES", got["category"][0], "category is nullable: NULL means no category")
		assert.Equal(t, "character varying", got["category"][1])
		require.Contains(t, got, "tags")
		assert.Equal(t, "NO", got["tags"][0])
		assert.Equal(t, "ARRAY", got["tags"][1])
		assert.Equal(t, "'{}'::text[]", got["tags"][2], "an automation with no tags stores an empty array")
	})

	t.Run("existing rows get category NULL and tags '{}'", func(t *testing.T) {
		var noCategory bool
		var tags pq.StringArray
		require.NoError(t, db.QueryRowContext(bg,
			`SELECT category IS NULL, tags FROM automations WHERE id = $1`, automation.ID).Scan(&noCategory, &tags))
		assert.True(t, noCategory)
		assert.Empty(t, tags)
	})

	t.Run("a live automation's trigger still enrols after the migration", func(t *testing.T) {
		enroll(t, "v45-after@example.com")
	})

	t.Run("the indexes exist", func(t *testing.T) {
		for _, index := range []string{"idx_automations_category", "idx_automations_tags"} {
			var exists bool
			require.NoError(t, db.QueryRowContext(bg,
				`SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE indexname = $1)`, index).Scan(&exists))
			assert.True(t, exists, index)
		}
	})
}
