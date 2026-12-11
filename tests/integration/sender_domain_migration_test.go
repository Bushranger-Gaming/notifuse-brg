//go:build integration

package integration

import (
	"context"
	"testing"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/migrations"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Day one of the sender_domains table, on a real workspace database: the migration seeds
// one row per sending domain at today's pace, touches nothing else, and changes no
// workspace's effective sending pace — the integration's own settings are exactly what
// they were.
func TestV52SenderDomainsMigrationDayOne(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()

	ctx := context.Background()
	factory := suite.DataFactory

	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	integration, err := factory.CreateMailpitSMTPIntegration(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		SMTP: &domain.SMTPSettings{Host: "localhost", Port: 1025},
		Senders: []domain.EmailSender{
			domain.NewEmailSender("news@MAIL.example.com", "News"),
			domain.NewEmailSender("info@mail.example.com", "Info"),
			domain.NewEmailSender("promo@shop.example.org", "Promo"),
		},
		Throttle: &domain.ThrottleSettings{
			Enabled:        true,
			PerDestination: true,
			MaxPerWindow:   5,
			WindowSeconds:  300,
			GroupLimits:    map[domain.DestinationGroup]int{domain.DestinationGroupGmail: 4},
		},
		RateLimitPerMinute: 30,
	}))
	require.NoError(t, err)

	// The integration's settings as the system database holds them, before and after: the
	// migration writes only the workspace database, and the pace a workspace sends at is
	// the integration's own.
	systemDB := suite.ServerManager.GetApp().GetDB()
	integrationsJSON := func() string {
		var raw string
		require.NoError(t, systemDB.QueryRowContext(ctx,
			`SELECT integrations::text FROM workspaces WHERE id = $1`, workspace.ID).Scan(&raw))
		return raw
	}
	before := integrationsJSON()

	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	asSeen := &domain.Workspace{ID: workspace.ID}
	asSeen.Integrations = domain.Integrations{*integration}
	require.NoError(t, (&migrations.V52Migration{}).UpdateWorkspace(ctx, &config.Config{}, asSeen, db))

	// One row per domain, at today's pace, warm-up and blocklist NULL.
	rows, err := db.QueryContext(ctx, `SELECT domain, daily_cap, warmup_day, warmup_status, blocklist_status FROM sender_domains ORDER BY domain`)
	require.NoError(t, err)
	defer rows.Close()
	var seeded []struct {
		domain          string
		dailyCap        int
		warmupDay       *int
		warmupStatus    *string
		blocklistStatus *string
	}
	for rows.Next() {
		var row struct {
			domain          string
			dailyCap        int
			warmupDay       *int
			warmupStatus    *string
			blocklistStatus *string
		}
		require.NoError(t, rows.Scan(&row.domain, &row.dailyCap, &row.warmupDay, &row.warmupStatus, &row.blocklistStatus))
		seeded = append(seeded, row)
	}
	require.NoError(t, rows.Err())

	require.Len(t, seeded, 2, "one row per sending domain, lower-cased, not per sender")
	assert.Equal(t, "mail.example.com", seeded[0].domain)
	assert.Equal(t, domain.SenderDomainSeedDailyCap, seeded[0].dailyCap)
	assert.Nil(t, seeded[0].warmupDay)
	assert.Nil(t, seeded[0].warmupStatus)
	assert.Nil(t, seeded[0].blocklistStatus)
	assert.Equal(t, "shop.example.org", seeded[1].domain)
	assert.Equal(t, domain.SenderDomainSeedDailyCap, seeded[1].dailyCap)

	// The integration's settings, and so the effective pace, are untouched.
	assert.Equal(t, before, integrationsJSON(), "the migration never writes the integrations")

	// And the seed is idempotent: a second run seeds nothing new and never writes over a
	// row someone has edited.
	_, err = db.ExecContext(ctx, `UPDATE sender_domains SET daily_cap = 100 WHERE domain = 'mail.example.com'`)
	require.NoError(t, err)
	require.NoError(t, (&migrations.V52Migration{}).UpdateWorkspace(ctx, &config.Config{}, asSeen, db))
	var cap int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT daily_cap FROM sender_domains WHERE domain = 'mail.example.com'`).Scan(&cap))
	assert.Equal(t, 100, cap, "the seed never overwrites an edited row")
	var count int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sender_domains`).Scan(&count))
	assert.Equal(t, 2, count)
}
