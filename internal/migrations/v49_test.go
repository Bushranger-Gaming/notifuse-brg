package migrations

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
)

func TestV49Migration_Metadata(t *testing.T) {
	m := &V49Migration{}
	assert.Equal(t, 49.0, m.GetMajorVersion())
	assert.False(t, m.HasSystemUpdate())
	assert.True(t, m.HasWorkspaceUpdate())
	assert.False(t, m.ShouldRestartServer())
	assert.NoError(t, m.UpdateSystem(context.Background(), &config.Config{}, nil))
}

func TestV49Migration_IsRegistered(t *testing.T) {
	migration, ok := GetRegisteredMigration(49.0)
	require.True(t, ok)
	assert.IsType(t, &V49Migration{}, migration)
}

func TestV49Migration_IsWhatLetsTheStampReachFortyNine(t *testing.T) {
	var selected []float64
	for _, m := range GetRegisteredMigrations() {
		if v := m.GetMajorVersion(); v > 48.0 && v <= 49.0 {
			selected = append(selected, v)
		}
	}
	assert.Equal(t, []float64{49.0}, selected)
}

// The code version has to reach v49 or the dispatcher never runs it. A minor bump above 49.0
// (49.1, 49.2, ...) changes no schema and must not fail this, so it pins a floor, not the literal.
func TestV49Migration_IsReachableFromTheCodeVersion(t *testing.T) {
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, codeVersion, 49.0, "config.VERSION is %q: v49 is above it and never runs", config.VERSION)
}

// v49QueryRegex matches the candidate select, whatever its parameters.
var v49QueryRegex = regexp.MustCompile(regexp.QuoteMeta(`FROM inbound_webhook_events`))

var v49UpdateSQL = `UPDATE inbound_webhook_events SET type = 'deferred' WHERE id = ANY($1)`

// TestV49Migration_ReclassifiesOnlyTheThrottlingDeferrals: a batch holding one
// Gmail 421 deferral and one mailbox-full soft bounce rewrites only the deferral,
// and a short batch ends the run after it.
func TestV49Migration_ReclassifiesOnlyTheThrottlingDeferrals(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	rows := sqlmock.NewRows([]string{"id", "bounce_diagnostic"}).
		AddRow("evt-a", "421 4.7.0 Our system has detected an unusual rate of unsolicited mail originating from your IP address. To protect our users, please try again later").
		AddRow("evt-b", "4.2.2 mailbox full")
	mock.ExpectQuery(v49QueryRegex.String()).
		WithArgs(v49ReclassifyBatch, "00000000-0000-0000-0000-000000000000").
		WillReturnRows(rows)
	mock.ExpectExec(regexp.QuoteMeta(v49UpdateSQL)).
		WithArgs(sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, (&V49Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestV49Migration_PagesPastRowsItKeeps: a row that is not a deferral keeps
// matching the candidate query, so the run must move past it on id. A full first
// batch of ordinary soft bounces is followed by one more read, which finds the
// deferral behind it and rewrites it.
func TestV49Migration_PagesPastRowsItKeeps(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	first := sqlmock.NewRows([]string{"id", "bounce_diagnostic"})
	for i := 0; i < v49ReclassifyBatch; i++ {
		first.AddRow(fmt.Sprintf("evt-%04d", i), "4.2.2 mailbox full")
	}
	mock.ExpectQuery(v49QueryRegex.String()).
		WithArgs(v49ReclassifyBatch, "00000000-0000-0000-0000-000000000000").
		WillReturnRows(first)
	mock.ExpectQuery(v49QueryRegex.String()).
		WithArgs(v49ReclassifyBatch, fmt.Sprintf("evt-%04d", v49ReclassifyBatch-1)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "bounce_diagnostic"}).
			AddRow("evt-last", "throttling: too much mail"))
	mock.ExpectExec(regexp.QuoteMeta(v49UpdateSQL)).
		WithArgs(sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, (&V49Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestV49Migration_WorkspaceWithNoIngestedBounces writes nothing: one read, no
// update, done.
func TestV49Migration_WorkspaceWithNoIngestedBounces(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mock.ExpectQuery(v49QueryRegex.String()).
		WithArgs(v49ReclassifyBatch, "00000000-0000-0000-0000-000000000000").
		WillReturnRows(sqlmock.NewRows([]string{"id", "bounce_diagnostic"}))

	require.NoError(t, (&V49Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestV49Migration_UpdateWorkspaceStopsOnError(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mock.ExpectQuery(v49QueryRegex.String()).
		WithArgs(v49ReclassifyBatch, "00000000-0000-0000-0000-000000000000").
		WillReturnError(fmt.Errorf("boom"))

	err = (&V49Migration{}).UpdateWorkspace(context.Background(), &config.Config{}, &domain.Workspace{ID: "ws1"}, db)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ws1")
	require.NoError(t, mock.ExpectationsWereMet())
}
