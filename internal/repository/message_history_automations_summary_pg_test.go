package repository

// Real-PostgreSQL checks for GetLiveAutomationsSummary. They run only when
// NOTIFUSE_TEST_PG_DSN names a PostgreSQL server the test may create databases on
// (for example postgres://postgres@localhost:5432/postgres?sslmode=disable) and are
// skipped otherwise, so the default test run stays hermetic. Each test makes its own
// database, builds the real workspace schema in it with database.InitializeWorkspaceDatabase,
// and drops it afterwards.
//
// NOTIFUSE_TEST_PG_EXPLAIN=1 additionally runs the plan and timing check on a production-
// shaped table (1.2 million rows of about 1.1 KB over 180 days, a 14-day range), which logs
// the EXPLAIN (ANALYZE, BUFFERS) output (go test -v to read it) and fails if the range
// statement stops using the sent_at index.

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"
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
	// createdAt is when the row was recorded; the zero value means the same moment as sentAt.
	createdAt    time.Time
	delivered    bool
	failed       bool
	opened       bool
	clicked      bool
	bounced      bool
	complained   bool
	unsubscribed bool
	opensTracked sql.NullBool
	clicksTrack  sql.NullBool
	// clickedLinks is the clicked_links JSON, or "" for none.
	clickedLinks string
}

func insertSummaryMessage(t *testing.T, db *sql.DB, m summaryMessage) {
	t.Helper()
	at := func(on bool) interface{} {
		if !on {
			return nil
		}
		return m.sentAt.Add(time.Minute)
	}
	createdAt := m.createdAt
	if createdAt.IsZero() {
		createdAt = m.sentAt
	}
	var clickedLinks interface{}
	if m.clickedLinks != "" {
		clickedLinks = m.clickedLinks
	}
	_, err := db.Exec(`
		INSERT INTO message_history (id, contact_email, automation_id, template_id, template_version,
			channel, message_data, clicked_links, sent_at, delivered_at, failed_at, opened_at, clicked_at,
			bounced_at, complained_at, unsubscribed_at, opens_tracked, clicks_tracked, created_at)
		VALUES ($1, $2, $3, 'tpl-one', 1, 'email', '{}'::jsonb, $4::jsonb, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
		m.id, m.id+"@example.com", m.automationID, clickedLinks, m.sentAt,
		at(m.delivered), at(m.failed), at(m.opened), at(m.clicked),
		at(m.bounced), at(m.complained), at(m.unsubscribed), m.opensTracked, m.clicksTrack, createdAt)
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

func ptrTime(t time.Time) *time.Time { return &t }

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
			{"from equals to", ptrTime(base.Add(time.Hour)), ptrTime(base.Add(time.Hour))},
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

	t.Run("the range is half-open: from inclusive, to exclusive, and never drops a live flow", func(t *testing.T) {
		from, to := base.Add(24*time.Hour), base.Add(48*time.Hour)
		got, err := repo.GetLiveAutomationsSummary(ctx, summaryTestWorkspace, &from, &to)
		require.NoError(t, err)
		byID := summaryByID(got)
		require.Len(t, byID, 3)
		// m4 sits exactly at from (counted), m5 inside, m6 exactly at to (not counted).
		assert.Equal(t, 1, byID["auto-welcome"].TotalSent, "m4 only: m6 is at the exclusive end")
		assert.Equal(t, 1, byID["auto-welcome"].TotalFailed)
		assert.Equal(t, 1, byID["auto-welcome"].TotalUnsubscribed)
		assert.Equal(t, domain.MessageHistoryStatusSum{}, byID["auto-winback"])
		assert.Equal(t, domain.MessageHistoryStatusSum{}, byID["auto-quiet"])

		// One more nanosecond-free step: moving to past m6 brings it in.
		later := to.Add(time.Microsecond)
		got, err = repo.GetLiveAutomationsSummary(ctx, summaryTestWorkspace, &from, &later)
		require.NoError(t, err)
		assert.Equal(t, 2, summaryByID(got)["auto-welcome"].TotalSent)
	})

	t.Run("a workspace with no live flow answers an empty list", func(t *testing.T) {
		got, err := repo.GetLiveAutomationsSummary(ctx, "ws-nobody", nil, nil)
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Empty(t, got)
	})
}

// The range is on sent_at: the column the dashboard's chart filters on and the one its
// index covers. A message stamped sent inside the window but recorded outside it counts; one
// recorded inside but stamped sent outside does not (and a message never sent, whose sent_at
// is NULL, is outside every window). The summary, the per-flow stats and the per-flow link
// stats all agree on that.
func TestMessageHistoryRepository_AutomationRangeIsOnSentAt_RealPostgres(t *testing.T) {
	repo, db := newSummaryTestDB(t)
	ctx := context.Background()
	base := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

	insertSummaryTemplate(t, db, "tpl-one")
	insertSummaryAutomation(t, db, "auto-skew", summaryTestWorkspace, "live", false)

	from, to := base, base.Add(24*time.Hour)
	for _, m := range []summaryMessage{
		// recorded inside [from, to), stamped sent two days before
		{id: "in", automationID: "auto-skew", sentAt: base.Add(-48 * time.Hour), createdAt: base.Add(time.Hour),
			delivered: true, clicked: true, clickedLinks: `{"https://example.com/in":{"count":3}}`},
		// stamped sent inside, recorded two days before
		{id: "out", automationID: "auto-skew", sentAt: base.Add(time.Hour), createdAt: base.Add(-48 * time.Hour),
			bounced: true, clickedLinks: `{"https://example.com/out":{"count":5}}`},
		// stamped sent exactly at the exclusive end
		{id: "edge", automationID: "auto-skew", sentAt: to, createdAt: to, delivered: true,
			clicked: true, clickedLinks: `{"https://example.com/edge":{"count":7}}`},
	} {
		insertSummaryMessage(t, db, m)
	}

	summary, err := repo.GetLiveAutomationsSummary(ctx, summaryTestWorkspace, &from, &to)
	require.NoError(t, err)
	require.Len(t, summary, 1)
	// "out" only bounced, "in" was delivered and clicked: the counts say which row was read.
	assert.Equal(t, 1, summary[0].Stats.TotalSent, "only the row sent in the window")
	assert.Equal(t, 0, summary[0].Stats.TotalDelivered)
	assert.Equal(t, 0, summary[0].Stats.TotalClicked)
	assert.Equal(t, 1, summary[0].Stats.TotalBounced)

	single, err := repo.GetAutomationStats(ctx, summaryTestWorkspace, "auto-skew", &from, &to)
	require.NoError(t, err)
	assert.Equal(t, summary[0].Stats, single.Totals, "the drawer's totals match the table row")

	links, err := repo.GetAutomationLinkStats(ctx, summaryTestWorkspace, "auto-skew", "", &from, &to)
	require.NoError(t, err)
	require.Len(t, links, 1, "the drawer's per-link counts follow the same window")
	assert.Equal(t, "https://example.com/out", links[0].URL)
	assert.Equal(t, int64(5), links[0].TotalClicks)

	// With no range everything counts, so the three checks above are about the range.
	all, err := repo.GetLiveAutomationsSummary(ctx, summaryTestWorkspace, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, 3, all[0].Stats.TotalSent)
}

// seedSummaryVolume fills the workspace with n synthetic messages across 15 flows (12 live,
// 3 paused) in one INSERT ... SELECT generate_series statement: 5 rows in every 12 belong
// to a flow, the rest are broadcast-style rows (automation_id NULL).
// created_at (and sent_at, a second later) grows with the row number over `days` days
// ending 2026-12-09, as it does in a real table, which is what makes a created_at range a
// physically compact slice. payloadRepeat sizes message_data: each repeat is 32 characters,
// so 30 gives a row of about 1.1 KB. The status mix is arithmetic on the row number so the
// counts are reproducible.
func seedSummaryVolume(t *testing.T, db *sql.DB, n, days, payloadRepeat int) {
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
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	_, err = conn.ExecContext(ctx, `SET session_replication_role = replica`)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx, fmt.Sprintf(`
		INSERT INTO message_history (id, contact_email, automation_id, broadcast_id, template_id, template_version,
			channel, message_data, sent_at, delivered_at, failed_at, opened_at, clicked_at,
			bounced_at, complained_at, unsubscribed_at, opens_tracked, clicks_tracked, created_at, updated_at)
		SELECT 'msg-' || g,
		       'user' || g || '@example.com',
		       CASE WHEN g %% 12 < 5 THEN 'auto-' || lpad(((g / 12) %% 15)::text, 2, '0') END,
		       CASE WHEN g %% 12 >= 5 THEN 'broadcast-' || (g %% 20) END,
		       CASE g %% 3 WHEN 0 THEN 'tpl-one' WHEN 1 THEN 'tpl-two' ELSE 'tpl-three' END,
		       0,
		       'email',
		       jsonb_build_object('subject', 'Subject ' || g, 'body', repeat(md5(g::text), %d)),
		       tt.ts + INTERVAL '1 second',
		       CASE WHEN g %% 20 <> 0 AND g %% 10 < 9 THEN tt.ts + INTERVAL '1 minute' END,
		       CASE WHEN g %% 20 = 0 THEN tt.ts + INTERVAL '1 second' END,
		       CASE WHEN g %% 3 = 0 AND g %% 20 <> 0 THEN tt.ts + INTERVAL '1 hour' END,
		       CASE WHEN g %% 9 = 0 AND g %% 20 <> 0 THEN tt.ts + INTERVAL '1 hour' END,
		       CASE WHEN g %% 50 = 0 AND g %% 20 <> 0 THEN tt.ts + INTERVAL '2 minutes' END,
		       CASE WHEN g %% 1000 = 0 THEN tt.ts + INTERVAL '2 minutes' END,
		       CASE WHEN g %% 400 = 0 THEN tt.ts + INTERVAL '1 hour' END,
		       CASE WHEN g %% 7 = 0 THEN NULL WHEN g %% 11 = 0 THEN FALSE ELSE TRUE END,
		       CASE WHEN g %% 13 = 0 THEN NULL WHEN g %% 17 = 0 THEN FALSE ELSE TRUE END,
		       tt.ts,
		       tt.ts
		FROM generate_series(1, $1::int) AS g,
		LATERAL (SELECT TIMESTAMPTZ '2026-12-09 00:00:00+00' - $2::float8 * INTERVAL '1 day'
		                + (g::float8 / $1::float8) * $2::float8 * INTERVAL '1 day' AS ts) AS tt`, payloadRepeat), n, days)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx, `ANALYZE message_history`)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx, `ANALYZE automations`)
	require.NoError(t, err)
}

// The summary agrees with the per-flow query on a large table, over the whole table and
// over a range.
func TestMessageHistoryRepository_GetLiveAutomationsSummary_Volume(t *testing.T) {
	repo, db := newSummaryTestDB(t)
	ctx := context.Background()
	seedSummaryVolume(t, db, 200000, 90, 1)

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

	from := time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)
	ranged, err := repo.GetLiveAutomationsSummary(ctx, summaryTestWorkspace, &from, &to)
	require.NoError(t, err)
	require.Len(t, ranged, 12)
	rangedSent := 0
	for _, s := range ranged {
		single, err := repo.GetAutomationStats(ctx, summaryTestWorkspace, s.AutomationID, &from, &to)
		require.NoError(t, err)
		assert.Equal(t, single.Totals, s.Stats, "ranged "+s.AutomationID)
		rangedSent += s.Stats.TotalSent
	}
	assert.Positive(t, rangedSent)
	assert.Less(t, rangedSent, totalSent, "the range narrows the count")
}

// TestMessageHistoryRepository_GetLiveAutomationsSummary_Explain runs the dashboard's
// statement (a 14-day range) on a production-shaped table and logs EXPLAIN (ANALYZE,
// BUFFERS) and timings. It fails if the plan stops using the sent_at index or reads the
// whole table. Opt-in: NOTIFUSE_TEST_PG_EXPLAIN=1 (and NOTIFUSE_TEST_PG_DSN); it inserts
// 1.2 million rows of about 1.1 KB, so it needs a couple of GB of disk and a minute or two.
func TestMessageHistoryRepository_GetLiveAutomationsSummary_Explain(t *testing.T) {
	if os.Getenv("NOTIFUSE_TEST_PG_EXPLAIN") != "1" {
		t.Skip("NOTIFUSE_TEST_PG_EXPLAIN=1 is not set; skipping the production-shaped plan check")
	}
	repo, db := newSummaryTestDB(t)
	ctx := context.Background()

	const rowsTotal, days, payloadRepeat = 1200000, 180, 30
	started := time.Now()
	seedSummaryVolume(t, db, rowsTotal, days, payloadRepeat)
	t.Logf("seeded %d rows in %s", rowsTotal, time.Since(started).Round(time.Second))

	var tableBytes, indexBytes int64
	require.NoError(t, db.QueryRow(`SELECT pg_table_size('message_history'), pg_indexes_size('message_history')`).Scan(&tableBytes, &indexBytes))
	var avgRow float64
	require.NoError(t, db.QueryRow(`SELECT avg(pg_column_size(m.*)) FROM (SELECT * FROM message_history LIMIT 20000) m`).Scan(&avgRow))
	t.Logf("message_history: table %d MB, indexes %d MB, average row %.0f bytes", tableBytes>>20, indexBytes>>20, avgRow)

	// The dashboard's 14D period: the last 14 days up to the end of 2026-12-09.
	from := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

	explainQuery := func(label, query string, args []interface{}) string {
		rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, SETTINGS) "+query, args...)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		var plan strings.Builder
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			plan.WriteString(line + "\n")
		}
		require.NoError(t, rows.Err())
		t.Logf("\n== %s ==\n%s", label, plan.String())
		return plan.String()
	}
	explain := func(label string, from, to *time.Time) string {
		query, args := liveAutomationsSummaryQuery(summaryTestWorkspace, from, to)
		return explainQuery(label, query, args)
	}

	// First execution is the cold one: the table is much larger than shared_buffers.
	coldStart := time.Now()
	ranged, err := repo.GetLiveAutomationsSummary(ctx, summaryTestWorkspace, &from, &to)
	require.NoError(t, err)
	t.Logf("first (cold) GetLiveAutomationsSummary, 14-day range: %s", time.Since(coldStart))
	require.Len(t, ranged, 12)

	plan := explain("summary, 14-day range (the dashboard's statement)", &from, &to)
	assert.Contains(t, plan, "idx_message_history_sent_at_id", "the 14-day range must be served by the sent_at index")
	assert.NotContains(t, plan, "Seq Scan on message_history", "the 14-day range must not read the whole table")
	explain("summary, no range (all time, for comparison)", nil, nil)

	// For comparison only: the statement this one replaced filtered the same range on
	// created_at, whose index no longer serves this shape of range.
	oldQuery, oldArgs := liveAutomationsSummaryQuery(summaryTestWorkspace, &from, &to)
	oldQuery = strings.ReplaceAll(oldQuery, "mh.sent_at", "mh.created_at")
	explainQuery("for comparison: the same 14-day range on created_at (its index does not serve this statement anymore)", oldQuery, oldArgs)

	best := func(runs int, f func()) time.Duration {
		min := time.Duration(1<<62 - 1)
		for i := 0; i < runs; i++ {
			start := time.Now()
			f()
			if d := time.Since(start); d < min {
				min = d
			}
		}
		return min
	}
	oneQuery := best(5, func() {
		_, err := repo.GetLiveAutomationsSummary(ctx, summaryTestWorkspace, &from, &to)
		require.NoError(t, err)
	})
	perFlow := best(3, func() {
		for _, s := range ranged {
			_, err := repo.GetAutomationStats(ctx, summaryTestWorkspace, s.AutomationID, &from, &to)
			require.NoError(t, err)
		}
	})
	allTime := best(3, func() {
		_, err := repo.GetLiveAutomationsSummary(ctx, summaryTestWorkspace, nil, nil)
		require.NoError(t, err)
	})
	t.Logf("14-day range, best of runs: GetLiveAutomationsSummary (1 query) = %s; 12 x GetAutomationStats = %s; all-time summary = %s",
		oneQuery, perFlow, allTime)

	// The numbers still match the per-flow query on this table.
	for _, s := range ranged[:3] {
		single, err := repo.GetAutomationStats(ctx, summaryTestWorkspace, s.AutomationID, &from, &to)
		require.NoError(t, err)
		assert.Equal(t, single.Totals, s.Stats, s.AutomationID)
	}
}
