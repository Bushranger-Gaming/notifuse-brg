package migrations

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
)

func TestV52Migration_Metadata(t *testing.T) {
	m := &V52Migration{}
	assert.Equal(t, 52.0, m.GetMajorVersion())
	assert.False(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	assert.NoError(t, m.UpdateSystem(context.Background(), &config.Config{}, nil))
}

func TestV52Migration_IsRegistered(t *testing.T) {
	migration, ok := GetRegisteredMigration(52.0)
	require.True(t, ok)
	assert.IsType(t, &V52Migration{}, migration)
}

// Nothing else may claim a version above 51 and up to 52: v51 is another PR's number and
// v52 is this one's, and a second claim on either would silently overwrite in the
// registry's map.
func TestV52Migration_IsTheOnlyClaimAboveFiftyOne(t *testing.T) {
	var selected []float64
	for _, m := range GetRegisteredMigrations() {
		if v := m.GetMajorVersion(); v > 51.0 && v <= 52.0 {
			selected = append(selected, v)
		}
	}
	assert.Equal(t, []float64{52.0}, selected)
}

// The code version has to reach v52 or the dispatcher never runs it; a minor bump above
// 52.0 changes no schema and must not fail this, so it pins a floor, not the literal.
func TestV52Migration_IsReachableFromTheCodeVersion(t *testing.T) {
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, codeVersion, 52.0, "config.VERSION is %q: v52 is above it and never runs", config.VERSION)
}

// The statement the migration runs is the one internal/database/init.go gives a fresh
// workspace: TestInitializeWorkspaceDatabase_SenderDomains in internal/database pins the
// same literal from the other side, so the two cannot drift apart.
func TestV52Migration_MatchesTheFreshInstallStatement(t *testing.T) {
	require.Len(t, v52WorkspaceStatements(), 1)
	assert.True(t, strings.HasPrefix(v52WorkspaceStatements()[0], "CREATE TABLE IF NOT EXISTS sender_domains"),
		"the migration creates the sender_domains table")
}

func TestV52Migration_UpdateWorkspaceCreatesTheTableIdempotently(t *testing.T) {
	joined := strings.Join(v52WorkspaceStatements(), "\n")
	assert.Contains(t, joined, "CREATE TABLE IF NOT EXISTS sender_domains", "the migration must be idempotent")
	assert.NotContains(t, joined, "ALTER TABLE")
	assert.NotContains(t, joined, "CREATE TRIGGER")
	assert.NotContains(t, joined, "CREATE OR REPLACE FUNCTION")
}

func TestV52Migration_SeedsEverySendingDomainOnce(t *testing.T) {
	workspace := &domain.Workspace{ID: "ws1"}
	provider := func(addresses ...string) domain.EmailProvider {
		senders := make([]domain.EmailSender, 0, len(addresses))
		for _, address := range addresses {
			senders = append(senders, domain.NewEmailSender(address, "Sender"))
		}
		return domain.EmailProvider{Senders: senders}
	}
	workspace.Integrations = domain.Integrations{
		{ID: "smtp", Type: domain.IntegrationTypeEmail, EmailProvider: provider("news@MAIL.example.com", "info@mail.example.com", "broken")},
		{ID: "other", Type: domain.IntegrationTypeEmail, EmailProvider: provider("promo@shop.example.org")},
		{ID: "not-email", Type: "supabase"},
	}

	assert.Equal(t, []string{"mail.example.com", "shop.example.org"}, v52SendingDomains(workspace),
		"one row per domain, lower-cased, no address without one")
}

func TestV52Migration_UpdateWorkspaceRunsTheSeed(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	workspace := &domain.Workspace{ID: "ws1"}
	workspace.Integrations = domain.Integrations{
		{ID: "smtp", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
			Senders: []domain.EmailSender{domain.NewEmailSender("news@mail.example.com", "Sender")},
		}},
	}

	for _, statement := range v52WorkspaceStatements() {
		mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
	}
	mock.ExpectExec(regexp.QuoteMeta(
		`INSERT INTO sender_domains (domain, daily_cap, updated_at, updated_by)
				VALUES ($1, $2, NOW(), 'migration')
				ON CONFLICT (domain) DO NOTHING`),
	).WithArgs("mail.example.com", domain.SenderDomainSeedDailyCap).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, (&V52Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, workspace, db))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestV52Migration_UpdateWorkspaceStopsOnError(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	workspace := &domain.Workspace{ID: "ws1"}
	workspace.Integrations = domain.Integrations{
		{ID: "smtp", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
			Senders: []domain.EmailSender{domain.NewEmailSender("news@mail.example.com", "Sender")},
		}},
	}

	for _, statement := range v52WorkspaceStatements() {
		mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
	}
	mock.ExpectExec(regexp.QuoteMeta(
		`INSERT INTO sender_domains (domain, daily_cap, updated_at, updated_by)
				VALUES ($1, $2, NOW(), 'migration')
				ON CONFLICT (domain) DO NOTHING`),
	).WithArgs("mail.example.com", domain.SenderDomainSeedDailyCap).
		WillReturnError(errors.New("boom"))

	err = (&V52Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, workspace, db)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ws1")
	require.NoError(t, mock.ExpectationsWereMet())
}
