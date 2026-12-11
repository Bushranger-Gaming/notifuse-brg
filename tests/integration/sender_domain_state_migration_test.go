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

// Day one of the sender domain state, on a real workspace database: v54 adds the four
// columns, every existing row comes through them active, and nothing else about a
// workspace changes — holds are seeded by hand after the deploy, never by the migration,
// because a hold the migration invented could not be released by the person who did not
// make it.
func TestV54SenderDomainStateMigrationDayOne(t *testing.T) {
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
			domain.NewEmailSender("news@mail.example.com", "News"),
		},
		RateLimitPerMinute: 30,
	}))
	require.NoError(t, err)

	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	// The table as v52 left it, seeded with the sending domain: v52's statements are
	// idempotent, so this seeds a row even where the table came from init.go (as the
	// suite's own startup makes it, with v54's columns already on it).
	asSeen := &domain.Workspace{ID: workspace.ID}
	asSeen.Integrations = domain.Integrations{*integration}
	require.NoError(t, (&migrations.V52Migration{}).UpdateWorkspace(ctx, &config.Config{}, asSeen, db))

	// A workspace at 53 has none of the columns yet: a database that never ran them is
	// what the migration's day one is about, and its shape is pinned by the unit tests
	// (manager_runwindow_test.go runs the newest migration against a mock). Here, the
	// suite's own startup has already run every migration to 54, so the day one the
	// migration makes is the columns' default: the seed row comes through them active,
	// and running the migration again changes nothing.
	require.NoError(t, (&migrations.V54Migration{}).UpdateWorkspace(ctx, &config.Config{}, asSeen, db))

	var state, by string
	var reason, since *string
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT state, state_reason, state_since, state_by FROM sender_domains WHERE domain = 'mail.example.com'`).
		Scan(&state, &reason, &since, &by))
	assert.Equal(t, "active", state, "the column's default, for every row the migration found")
	assert.Nil(t, reason, "no reason until the first hold")
	assert.Nil(t, since, "no since until the first hold")
	assert.Empty(t, by, "no by until the first hold")

	// The seed the migration never makes: a row someone wrote stays as they wrote it.
	_, err = db.ExecContext(ctx,
		`UPDATE sender_domains SET state = 'held_manual', state_reason = 'Bird refusing logins, 11 Dec',
			state_by = 'ops' WHERE domain = 'mail.example.com'`)
	require.NoError(t, err)
	require.NoError(t, (&migrations.V54Migration{}).UpdateWorkspace(ctx, &config.Config{}, asSeen, db))
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT state, state_reason FROM sender_domains WHERE domain = 'mail.example.com'`).Scan(&state, &reason))
	assert.Equal(t, "held_manual", state, "a second run writes nothing, not even a row someone wrote before it")
	assert.Equal(t, "Bird refusing logins, 11 Dec", *reason)

	// A fresh workspace gets the columns from init.go, not from the migration: the
	// suite's own database was built by it, and its sender_domains table has them.
	fresh, err := factory.CreateWorkspace()
	require.NoError(t, err)
	_, err = factory.CreateMailpitSMTPIntegration(fresh.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		SMTP: &domain.SMTPSettings{Host: "localhost", Port: 1025},
		Senders: []domain.EmailSender{
			domain.NewEmailSender("news@fresh.example.com", "News"),
		},
	}))
	require.NoError(t, err)
	freshDB, err := factory.GetWorkspaceDB(fresh.ID)
	require.NoError(t, err)
	_, err = freshDB.ExecContext(ctx, `INSERT INTO sender_domains (domain, daily_cap) VALUES ('fresh.example.com', 480)`)
	require.NoError(t, err, "a fresh workspace's table carries the state columns from day one")
	var freshState string
	require.NoError(t, freshDB.QueryRowContext(ctx,
		`SELECT state FROM sender_domains WHERE domain = 'fresh.example.com'`).Scan(&freshState))
	assert.Equal(t, "active", freshState)
}
