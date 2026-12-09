package repository

// Real-PostgreSQL checks for GetLiveAutomationsSummary. They run only when
// NOTIFUSE_TEST_PG_DSN names a PostgreSQL server the test may create databases on
// (for example postgres://postgres@localhost:5432/postgres?sslmode=disable) and are
// skipped otherwise, so the default test run stays hermetic. Each test makes its own
// database, builds the real workspace schema in it with database.InitializeWorkspaceDatabase,
// and drops it afterwards.
//
// NOTIFUSE_TEST_PG_EXPLAIN=1 additionally runs the 200,000-row plan and timing check,
// which logs the EXPLAIN (ANALYZE, BUFFERS) output (go test -v to read it).

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const summaryTestWorkspace = "ws-summary"

// newSummaryTestDB creates a scratch database with the real workspace schema and returns
// a repository wired to it.
func newSummaryTestDB(t *testing.T) (*MessageHistoryRepository, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("NOTIFUSE_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("NOTIFUSE_TEST_PG_DSN is not set; skipping the real-PostgreSQL check")
	}

	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })

	name := fmt.Sprintf("summary_test_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE DATABASE " + name)
	require.NoError(t, err)

	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	parsed.Path = "/" + name
	db, err := sql.Open("postgres", parsed.String())
	require.NoError(t, err)

	t.Cleanup(func() {
		_ = db.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)")
	})

	require.NoError(t, database.InitializeWorkspaceDatabase(db))

	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), gomock.Any()).Return(db, nil).AnyTimes()

	return NewMessageHistoryRepository(workspaceRepo), db
}

// insertSummaryAutomation inserts one automation row. deleted marks it soft-deleted.
func insertSummaryAutomation(t *testing.T, db *sql.DB, id, workspaceID, status string, deleted bool) {
	t.Helper()
	deletedAt := "NULL"
	if deleted {
		deletedAt = "NOW()"
	}
	_, err := db.Exec(fmt.Sprintf(
		`INSERT INTO automations (id, workspace_id, name, status, trigger_config, deleted_at)
		 VALUES ($1, $2, $3, $4, '{}'::jsonb, %s)`, deletedAt),
		id, workspaceID, "Flow "+id, status)
	require.NoError(t, err)
}

type summaryMessage struct {
	id           string
	automationID string
	sentAt       time.Time
	delivered    bool
	failed       bool
	opened       bool
	clicked      bool
	bounced      bool
	complained   bool
	unsubscribed bool
	opensTracked sql.NullBool
	clicksTrack  sql.NullBool
}

func insertSummaryMessage(t *testing.T, db *sql.DB, m summaryMessage) {
	t.Helper()
	at := func(on bool) interface{} {
		if !on {
			return nil
		}
		return m.sentAt.Add(time.Minute)
	}
	_, err := db.Exec(`
		INSERT INTO message_history (id, contact_email, automation_id, template_id, template_version,
			channel, message_data, sent_at, delivered_at, failed_at, opened_at, clicked_at,
			bounced_at, complained_at, unsubscribed_at, opens_tracked, clicks_tracked)
		VALUES ($1, $2, $3, 'tpl-one', 1, 'email', '{}'::jsonb, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		m.id, m.id+"@example.com", m.automationID, m.sentAt,
		at(m.delivered), at(m.failed), at(m.opened), at(m.clicked),
		at(m.bounced), at(m.complained), at(m.unsubscribed), m.opensTracked, m.clicksTrack)
	require.NoError(t, err)
}

func insertSummaryTemplate(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO templates (id, name, version, channel, email, category)
		VALUES ($1, $2, 1, 'email', '{"subject":"Hello"}'::jsonb, 'marketing')`, id, "Template "+id)
	require.NoError(t, err)
}

func summaryByID(list []domain.AutomationMessageSummary) map[string]domain.MessageHistoryStatusSum {
	out := make(map[string]domain.MessageHistoryStatusSum, len(list))
	for _, s := range list {
		out[s.AutomationID] = s.Stats
	}
	return out
}

func TestMessageHistoryRepository_GetLiveAutomationsSummary_RealPostgres(t *testing.T) {
	repo, db := newSummaryTestDB(t)
	ctx := context.Background()
	base := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	yes := sql.NullBool{Bool: true, Valid: true}
	no := sql.NullBool{Bool: false, Valid: true}

	insertSummaryTemplate(t, db, "tpl-one")

	// Three live flows (one with no message at all), a paused one, a draft, a deleted one
	// that still says live, and a live row that belongs to another workspace.
	insertSummaryAutomation(t, db, "auto-welcome", summaryTestWorkspace, "live", false)
	insertSummaryAutomation(t, db, "auto-winback", summaryTestWorkspace, "live", false)
	insertSummaryAutomation(t, db, "auto-quiet", summaryTestWorkspace, "live", false)
	insertSummaryAutomation(t, db, "auto-paused", summaryTestWorkspace, "paused", false)
	insertSummaryAutomation(t, db, "auto-draft", summaryTestWorkspace, "draft", false)
	insertSummaryAutomation(t, db, "auto-deleted", summaryTestWorkspace, "live", true)
	insertSummaryAutomation(t, db, "auto-other-ws", "ws-other", "live", false)

	// auto-welcome: six hand-counted rows.
	//   m1 sent, delivered, opened, clicked              (tracked: NULL = old row, counts as tracked)
	//   m2 sent, delivered, opened                       (tracked)
	//   m3 sent, bounced                                 (tracked)
	//   m4 sent, delivered, complained, unsubscribed     (opens and clicks NOT tracked)
	//   m5 sent, then failed                             (counts as failed, not sent)
	//   m6 sent, no feedback at all                      (tracked)
	// sent       = 5 (m1,m2,m3,m4,m6)    delivered = 3 (m1,m2,m4)    failed = 1 (m5)
	// opened     = 2 (m1,m2)             clicked   = 1 (m1)
	// bounced    = 1 (m3)                complained = 1 (m4)         unsubscribed = 1 (m4)
	// opens_tracked = clicks_tracked = 4 (sent rows m1,m2,m3,m6; m4 is untracked, m5 failed)
	rows := []summaryMessage{
		{id: "m1", automationID: "auto-welcome", sentAt: base, delivered: true, opened: true, clicked: true},
		{id: "m2", automationID: "auto-welcome", sentAt: base.Add(time.Hour), delivered: true, opened: true, opensTracked: yes, clicksTrack: yes},
		{id: "m3", automationID: "auto-welcome", sentAt: base.Add(2 * time.Hour), bounced: true},
		{id: "m4", automationID: "auto-welcome", sentAt: base.Add(24 * time.Hour), delivered: true, complained: true, unsubscribed: true, opensTracked: no, clicksTrack: no},
		{id: "m5", automationID: "auto-welcome", sentAt: base.Add(25 * time.Hour), failed: true},
		{id: "m6", automationID: "auto-welcome", sentAt: base.Add(48 * time.Hour)},
		// auto-winback: two rows.
		{id: "w1", automationID: "auto-winback", sentAt: base, delivered: true, opened: true},
		{id: "w2", automationID: "auto-winback", sentAt: base.Add(72 * time.Hour), delivered: true, clicked: true, opensTracked: yes},
		// Rows of flows that must not appear.
		{id: "p1", automationID: "auto-paused", sentAt: base, delivered: true},
		{id: "d1", automationID: "auto-draft", sentAt: base, delivered: true},
		{id: "x1", automationID: "auto-deleted", sentAt: base, delivered: true},
		{id: "o1", automationID: "auto-other-ws", sentAt: base, delivered: true},
	}
	for _, m := range rows {
		insertSummaryMessage(t, db, m)
	}

	t.Run("returns exactly the live flows of the workspace, hand-counted", func(t *testing.T) {
		got, err := repo.GetLiveAutomationsSummary(ctx, summaryTestWorkspace, nil, nil)
		require.NoError(t, err)

		ids := make([]string, 0, len(got))
		for _, s := range got {
			ids = append(ids, s.AutomationID)
		}
		// Ordered by id; paused, draft, deleted and other-workspace flows are absent;
		// the live flow with no message is present.
		assert.Equal(t, []string{"auto-quiet", "auto-welcome", "auto-winback"}, ids)

		byID := summaryByID(got)
		assert.Equal(t, domain.MessageHistoryStatusSum{
			TotalSent: 5, TotalDelivered: 3, TotalFailed: 1, TotalOpened: 2, TotalClicked: 1,
			TotalBounced: 1, TotalComplained: 1, TotalUnsubscribed: 1,
			TotalOpensTracked: 4, TotalClicksTracked: 4,
		}, byID["auto-welcome"])
		assert.Equal(t, domain.MessageHistoryStatusSum{
			TotalSent: 2, TotalDelivered: 2, TotalOpened: 1, TotalClicked: 1,
			TotalOpensTracked: 2, TotalClicksTracked: 2,
		}, byID["auto-winback"])
		assert.Equal(t, domain.MessageHistoryStatusSum{}, byID["auto-quiet"])
	})

	t.Run("every entry equals the per-flow stats totals over the same rows", func(t *testing.T) {
		ranges := []struct {
			name     string
			from, to *time.Time
		}{
			{"no range", nil, nil},
			{"from only", ptrTime(base.Add(time.Hour)), nil},
			{"to only", nil, ptrTime(base.Add(24 * time.Hour))},
			{"both", ptrTime(base.Add(time.Hour)), ptrTime(base.Add(48 * time.Hour))},
			{"empty window", ptrTime(base.Add(1000 * time.Hour)), ptrTime(base.Add(2000 * time.Hour))},
		}
		for _, r := range ranges {
			got, err := repo.GetLiveAutomationsSummary(ctx, summaryTestWorkspace, r.from, r.to)
			require.NoError(t, err, r.name)
			require.Len(t, got, 3, "%s: every live flow has an entry, messages or not", r.name)
			for _, s := range got {
				single, err := repo.GetAutomationStats(ctx, summaryTestWorkspace, s.AutomationID, r.from, r.to)
				require.NoError(t, err, r.name)
				assert.Equal(t, single.Totals, s.Stats, "%s / %s", r.name, s.AutomationID)
			}
		}
	})

	t.Run("the range narrows the messages but never drops a live flow", func(t *testing.T) {
		from, to := base.Add(24*time.Hour), base.Add(48*time.Hour)
		got, err := repo.GetLiveAutomationsSummary(ctx, summaryTestWorkspace, &from, &to)
		require.NoError(t, err)
		byID := summaryByID(got)
		require.Len(t, byID, 3)
		// Inclusive at both ends: m4 (at from), m5, m6 (at to).
		assert.Equal(t, 2, byID["auto-welcome"].TotalSent)
		assert.Equal(t, 1, byID["auto-welcome"].TotalFailed)
		assert.Equal(t, domain.MessageHistoryStatusSum{}, byID["auto-winback"])
		assert.Equal(t, domain.MessageHistoryStatusSum{}, byID["auto-quiet"])
	})

	t.Run("a workspace with no live flow answers an empty list", func(t *testing.T) {
		got, err := repo.GetLiveAutomationsSummary(ctx, "ws-nobody", nil, nil)
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Empty(t, got)
	})
}

func ptrTime(t time.Time) *time.Time { return &t }

// seedSummaryVolume fills the workspace with n synthetic messages across 15 flows (12
// live, 3 paused) in one INSERT ... SELECT generate_series statement. The status mix is
// arithmetic on the row number so the counts are reproducible.
func seedSummaryVolume(t *testing.T, db *sql.DB, n int) {
	t.Helper()
	insertSummaryTemplate(t, db, "tpl-one")
	insertSummaryTemplate(t, db, "tpl-two")
	insertSummaryTemplate(t, db, "tpl-three")
	for i := 0; i < 15; i++ {
		status := "live"
		if i >= 12 {
			status = "paused"
		}
		insertSummaryAutomation(t, db, fmt.Sprintf("auto-%02d", i), summaryTestWorkspace, status, false)
	}
	// The bulk insert runs on one connection with triggers off (the timeline and webhook
	// triggers add a row of their own per message, which is not what is being measured).
	conn, err := db.Conn(context.Background())
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	_, err = conn.ExecContext(context.Background(), `SET session_replication_role = replica`)
	require.NoError(t, err)
	_, err = conn.ExecContext(context.Background(), `
		INSERT INTO message_history (id, contact_email, automation_id, template_id, template_version,
			channel, message_data, sent_at, delivered_at, failed_at, opened_at, clicked_at,
			bounced_at, complained_at, unsubscribed_at, opens_tracked, clicks_tracked)
		SELECT 'msg-' || g,
		       'user' || g || '@example.com',
		       'auto-' || lpad((g % 15)::text, 2, '0'),
		       CASE g % 3 WHEN 0 THEN 'tpl-one' WHEN 1 THEN 'tpl-two' ELSE 'tpl-three' END,
		       0,
		       'email',
		       '{}'::jsonb,
		       TIMESTAMPTZ '2026-01-01 00:00:00+00' + (g % 90) * INTERVAL '1 day' + (g % 24) * INTERVAL '1 hour',
		       CASE WHEN g % 20 <> 0 AND g % 10 < 9 THEN TIMESTAMPTZ '2026-01-01 00:00:00+00' + (g % 90) * INTERVAL '1 day' END,
		       CASE WHEN g % 20 = 0 THEN TIMESTAMPTZ '2026-01-01 00:00:00+00' + (g % 90) * INTERVAL '1 day' END,
		       CASE WHEN g % 3 = 0 AND g % 20 <> 0 THEN TIMESTAMPTZ '2026-01-02 00:00:00+00' END,
		       CASE WHEN g % 9 = 0 AND g % 20 <> 0 THEN TIMESTAMPTZ '2026-01-02 00:00:00+00' END,
		       CASE WHEN g % 50 = 0 AND g % 20 <> 0 THEN TIMESTAMPTZ '2026-01-02 00:00:00+00' END,
		       CASE WHEN g % 1000 = 0 THEN TIMESTAMPTZ '2026-01-02 00:00:00+00' END,
		       CASE WHEN g % 400 = 0 THEN TIMESTAMPTZ '2026-01-02 00:00:00+00' END,
		       CASE WHEN g % 7 = 0 THEN NULL WHEN g % 11 = 0 THEN FALSE ELSE TRUE END,
		       CASE WHEN g % 13 = 0 THEN NULL WHEN g % 17 = 0 THEN FALSE ELSE TRUE END
		FROM generate_series(1, $1) AS g`, n)
	require.NoError(t, err)
	_, err = db.Exec(`ANALYZE message_history`)
	require.NoError(t, err)
	_, err = db.Exec(`ANALYZE automations`)
	require.NoError(t, err)
}

// TestMessageHistoryRepository_GetLiveAutomationsSummary_Volume agrees with the per-flow
// query on a large table, and with NOTIFUSE_TEST_PG_EXPLAIN=1 logs the plan and timing.
func TestMessageHistoryRepository_GetLiveAutomationsSummary_Volume(t *testing.T) {
	repo, db := newSummaryTestDB(t)
	ctx := context.Background()
	const n = 200000
	seedSummaryVolume(t, db, n)

	summary, err := repo.GetLiveAutomationsSummary(ctx, summaryTestWorkspace, nil, nil)
	require.NoError(t, err)
	require.Len(t, summary, 12, "the 12 live flows, not the 3 paused ones")

	totalSent := 0
	for _, s := range summary {
		single, err := repo.GetAutomationStats(ctx, summaryTestWorkspace, s.AutomationID, nil, nil)
		require.NoError(t, err)
		assert.Equal(t, single.Totals, s.Stats, s.AutomationID)
		totalSent += s.Stats.TotalSent
	}
	assert.Positive(t, totalSent)

	from := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	ranged, err := repo.GetLiveAutomationsSummary(ctx, summaryTestWorkspace, &from, &to)
	require.NoError(t, err)
	require.Len(t, ranged, 12)
	for _, s := range ranged {
		single, err := repo.GetAutomationStats(ctx, summaryTestWorkspace, s.AutomationID, &from, &to)
		require.NoError(t, err)
		assert.Equal(t, single.Totals, s.Stats, "ranged "+s.AutomationID)
	}

	if os.Getenv("NOTIFUSE_TEST_PG_EXPLAIN") != "1" {
		return
	}

	explain := func(label, query string, args ...interface{}) {
		rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, SETTINGS) "+query, args...)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		out := "\n== " + label + " ==\n"
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			out += line + "\n"
		}
		require.NoError(t, rows.Err())
		t.Log(out)
	}
	explain("summary, no range", liveAutomationsSummaryQuery, nil, nil, summaryTestWorkspace, "live")
	explain("summary, Feb 2026", liveAutomationsSummaryQuery, from, to, summaryTestWorkspace, "live")

	// Wall-clock, repository call to repository call, best of five: the one-query summary
	// against what a per-flow loop (one GetAutomationStats round trip per live flow) costs.
	best := func(f func()) time.Duration {
		min := time.Duration(1<<62 - 1)
		for i := 0; i < 5; i++ {
			start := time.Now()
			f()
			if d := time.Since(start); d < min {
				min = d
			}
		}
		return min
	}
	timing := func(label string) {
		live, err := repo.GetLiveAutomationsSummary(ctx, summaryTestWorkspace, nil, nil)
		require.NoError(t, err)
		oneQuery := best(func() {
			_, err := repo.GetLiveAutomationsSummary(ctx, summaryTestWorkspace, nil, nil)
			require.NoError(t, err)
		})
		perFlow := best(func() {
			for _, s := range live {
				_, err := repo.GetAutomationStats(ctx, summaryTestWorkspace, s.AutomationID, nil, nil)
				require.NoError(t, err)
			}
		})
		var rowCount int
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM message_history`).Scan(&rowCount))
		t.Logf("%s: message_history rows=%d, live flows=%d; GetLiveAutomationsSummary (1 query)=%s; %d x GetAutomationStats=%s",
			label, rowCount, len(live), oneQuery, len(live), perFlow)
	}
	timing("A (12 of 15 flows live)")

	// B: only 3 of the 15 flows are live, so the live flows hold a fifth of the table.
	_, err = db.Exec(`UPDATE automations SET status = 'paused' WHERE id >= 'auto-03' AND id < 'auto-12'`)
	require.NoError(t, err)
	_, err = db.Exec(`ANALYZE automations`)
	require.NoError(t, err)
	explain("summary, 3 live flows of 15, 200k flow rows", liveAutomationsSummaryQuery, nil, nil, summaryTestWorkspace, "live")
	timing("B (3 of 15 flows live)")

	// C: back to 12 live flows, with 600k broadcast-style rows (automation_id NULL) beside
	// the 200k flow rows, the shape of a workspace that mostly sends broadcasts.
	_, err = db.Exec(`UPDATE automations SET status = 'live' WHERE id < 'auto-12'`)
	require.NoError(t, err)
	_, err = db.Exec(`ANALYZE automations`)
	require.NoError(t, err)
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	_, err = conn.ExecContext(ctx, `SET session_replication_role = replica`)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx, `
		INSERT INTO message_history (id, contact_email, broadcast_id, template_id, template_version,
			channel, message_data, sent_at, delivered_at, opens_tracked, clicks_tracked)
		SELECT 'bc-' || g, 'bc' || g || '@example.com', 'broadcast-' || (g % 20), 'tpl-one', 1, 'email', '{}'::jsonb,
		       TIMESTAMPTZ '2026-01-01 00:00:00+00' + (g % 90) * INTERVAL '1 day',
		       TIMESTAMPTZ '2026-01-01 00:00:00+00' + (g % 90) * INTERVAL '1 day', TRUE, TRUE
		FROM generate_series(1, 600000) AS g`)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx, `ANALYZE message_history`)
	require.NoError(t, err)
	explain("summary, 12 live flows, 200k flow rows + 600k broadcast rows", liveAutomationsSummaryQuery, nil, nil, summaryTestWorkspace, "live")
	timing("C (12 live flows, 600k broadcast rows beside)")
}
