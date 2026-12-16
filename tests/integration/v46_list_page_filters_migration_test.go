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

// TestV46ListPageFiltersMigration puts a workspace back in its pre-46 state — no
// category or tags columns on broadcasts, lists, templates and transactional
// notifications — with live data on each table, then runs v46 the way the manager
// does, twice, and checks the workspace behaves as a fresh one: the columns
// appear, existing rows get NULL and '{}', and the automations that read those
// tables keep running.
func TestV46ListPageFiltersMigration(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer func() { suite.Cleanup() }()

	factory := suite.DataFactory
	bg := context.Background()

	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	// Live rows on every table the migration touches. The list is the one that
	// matters most: its deletion is what a broken v46 would corrupt, and a live
	// automation on it must keep firing across the migration.
	list, err := factory.CreateList(workspace.ID, testutil.WithListName("V46 Migration List"))
	require.NoError(t, err)
	template, err := factory.CreateTemplate(workspace.ID, testutil.WithTemplateName("V46 Migration Email"))
	require.NoError(t, err)
	broadcast, err := factory.CreateBroadcast(workspace.ID,
		testutil.WithBroadcastName("V46 Migration Broadcast"),
		testutil.WithBroadcastTemplateID(template.ID),
	)
	require.NoError(t, err)
	notification, err := factory.CreateTransactionalNotification(workspace.ID,
		testutil.WithTransactionalNotificationChannels(domain.ChannelTemplates{
			domain.TransactionalChannelEmail: domain.ChannelTemplate{
				TemplateID: template.ID,
				Settings:   map[string]interface{}{},
			},
		}),
	)
	require.NoError(t, err)

	automation, err := factory.CreateAutomation(workspace.ID,
		testutil.WithAutomationName("V46 Migration Automation"),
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

	enroll(t, "v46-before@example.com")

	dropSettingChangeTriggers(t, bg, db)
	// --- pre-46 state ----------------------------------------------------------------
	for _, statement := range []string{
		`DROP INDEX IF EXISTS idx_broadcasts_category`,
		`DROP INDEX IF EXISTS idx_broadcasts_tags`,
		`DROP INDEX IF EXISTS idx_lists_category`,
		`DROP INDEX IF EXISTS idx_lists_tags`,
		`DROP INDEX IF EXISTS idx_templates_tags`,
		`DROP INDEX IF EXISTS idx_transactional_notifications_tags`,
		`ALTER TABLE broadcasts DROP COLUMN IF EXISTS category, DROP COLUMN IF EXISTS tags`,
		`ALTER TABLE lists DROP COLUMN IF EXISTS category, DROP COLUMN IF EXISTS tags`,
		`ALTER TABLE templates DROP COLUMN IF EXISTS tags`,
		`ALTER TABLE transactional_notifications DROP COLUMN IF EXISTS tags`,
	} {
		_, err := db.ExecContext(bg, statement)
		require.NoError(t, err)
	}

	runV46 := func(t *testing.T) {
		t.Helper()
		tx, err := db.BeginTx(bg, nil)
		require.NoError(t, err)
		if mErr := (&migrations.V46Migration{}).UpdateWorkspace(bg, &config.Config{}, workspace, tx); mErr != nil {
			_ = tx.Rollback()
			t.Fatalf("v46 UpdateWorkspace failed: %v", mErr)
		}
		require.NoError(t, tx.Commit())
	}
	runV46(t)
	runV46(t) // idempotent

	columns := func(t *testing.T, table string) map[string][3]string {
		t.Helper()
		rows, err := db.QueryContext(bg, `
			SELECT column_name, is_nullable, data_type, coalesce(column_default, '')
			FROM information_schema.columns
			WHERE table_name = $1 AND column_name IN ('category', 'tags')`, table)
		require.NoError(t, err)
		defer rows.Close()
		got := map[string][3]string{}
		for rows.Next() {
			var name, nullable, dataType, defaultValue string
			require.NoError(t, rows.Scan(&name, &nullable, &dataType, &defaultValue))
			got[name] = [3]string{nullable, dataType, defaultValue}
		}
		require.NoError(t, rows.Err())
		return got
	}

	for _, table := range []string{"broadcasts", "lists"} {
		t.Run("the columns exist on "+table+" with the planned shapes", func(t *testing.T) {
			got := columns(t, table)
			require.Contains(t, got, "category")
			assert.Equal(t, "YES", got["category"][0], "category is nullable: NULL means no category")
			assert.Equal(t, "character varying", got["category"][1])
			require.Contains(t, got, "tags")
			assert.Equal(t, "NO", got["tags"][0])
			assert.Equal(t, "ARRAY", got["tags"][1])
			assert.Equal(t, "'{}'::text[]", got["tags"][2], "an item with no tags stores an empty array")
		})
	}

	// Templates already carry their fixed category column; v46 adds tags only.
	// (The templates check cannot assert "no category column" — the fixed one is
	// there by design — only the tags shape.)
	t.Run("the tags column exists on templates with the planned shape", func(t *testing.T) {
		got := columns(t, "templates")
		require.Contains(t, got, "tags")
		assert.Equal(t, "NO", got["tags"][0])
		assert.Equal(t, "'{}'::text[]", got["tags"][2])
	})

	t.Run("the tags column exists on transactional_notifications and no category was added", func(t *testing.T) {
		got := columns(t, "transactional_notifications")
		assert.NotContains(t, got, "category", "transactional notifications classify by tags only")
		require.Contains(t, got, "tags")
		assert.Equal(t, "NO", got["tags"][0])
		assert.Equal(t, "'{}'::text[]", got["tags"][2])
	})

	t.Run("existing rows keep their data and get empty classification", func(t *testing.T) {
		var broadcastCategoryIsNull bool
		var broadcastTags pq.StringArray
		require.NoError(t, db.QueryRowContext(bg,
			`SELECT category IS NULL, tags FROM broadcasts WHERE id = $1`, broadcast.ID).Scan(&broadcastCategoryIsNull, &broadcastTags))
		assert.True(t, broadcastCategoryIsNull)
		assert.Empty(t, broadcastTags)

		var listName string
		var listCategoryIsNull bool
		var listTags pq.StringArray
		require.NoError(t, db.QueryRowContext(bg,
			`SELECT name, category IS NULL, tags FROM lists WHERE id = $1`, list.ID).Scan(&listName, &listCategoryIsNull, &listTags))
		assert.Equal(t, "V46 Migration List", listName)
		assert.True(t, listCategoryIsNull)
		assert.Empty(t, listTags)

		var templateTags pq.StringArray
		require.NoError(t, db.QueryRowContext(bg,
			`SELECT tags FROM templates WHERE id = $1 AND version = (SELECT MAX(version) FROM templates WHERE id = $1)`, template.ID).Scan(&templateTags))
		assert.Empty(t, templateTags)

		var notificationTags pq.StringArray
		require.NoError(t, db.QueryRowContext(bg,
			`SELECT tags FROM transactional_notifications WHERE id = $1`, notification.ID).Scan(&notificationTags))
		assert.Empty(t, notificationTags)
	})

	t.Run("a live automation's trigger still enrols after the migration", func(t *testing.T) {
		enroll(t, "v46-after@example.com")
	})

	t.Run("the indexes exist", func(t *testing.T) {
		for _, index := range []string{
			"idx_broadcasts_category", "idx_broadcasts_tags",
			"idx_lists_category", "idx_lists_tags",
			"idx_templates_tags", "idx_transactional_notifications_tags",
		} {
			var exists bool
			require.NoError(t, db.QueryRowContext(bg,
				`SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE indexname = $1)`, index).Scan(&exists))
			assert.True(t, exists, index)
		}
	})
}
