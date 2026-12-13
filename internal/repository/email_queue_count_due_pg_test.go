package repository

// A real-PostgreSQL measure of the count of waiting emails that marketingPause.set and marketingPause.get
// answer (count=1): one COUNT over email_queue, where every row carries the compiled email in its payload.
// It runs only when NOTIFUSE_TEST_PG_DSN names a server the test may create databases on.

import (
	"context"
	"database/sql"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var executionTime = regexp.MustCompile(`Execution Time: ([0-9.]+) ms`)

// explainAnalyze runs EXPLAIN (ANALYZE, BUFFERS) of the statement and answers the plan and the execution
// time PostgreSQL reports for it.
func explainAnalyze(t *testing.T, db *sql.DB, statement string) (string, time.Duration) {
	t.Helper()
	rows, err := db.Query(`EXPLAIN (ANALYZE, BUFFERS) ` + statement)
	require.NoError(t, err)
	defer rows.Close()
	plan := ""
	var executed time.Duration
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		plan += line + "\n"
		if m := executionTime.FindStringSubmatch(line); m != nil {
			ms, err := strconv.ParseFloat(m[1], 64)
			require.NoError(t, err)
			executed = time.Duration(ms * float64(time.Millisecond))
		}
	}
	require.NoError(t, rows.Err())
	return plan, executed
}

// 60,000 emails of about 20 kB each wait (a pause that lasts a day or two), and the count of the due ones is
// asked of the real table: how long it takes, and that it counts exactly the rows the worker would send.
func TestCountDue_RealPostgres_60000RowsOf20kB(t *testing.T) {
	_, queueRepo, db := newCancelOnReleasePG(t)
	ctx := context.Background()

	// The payload is stored as it comes, not squeezed: the worst case for the heap, which is never read
	// for this count anyway (the payload sits out of line, in the TOAST table).
	_, err := db.Exec(`ALTER TABLE email_queue ALTER COLUMN payload SET STORAGE EXTERNAL`)
	require.NoError(t, err)

	// 50,000 pending and due, 3,000 pending with a retry still to come, 2,000 failed whose retry is due,
	// 1,000 failed with no attempt left, 4,000 sent. Each payload is 20,000 characters of its own (500 md5 hashes).
	start := time.Now()
	_, err = db.Exec(`
		INSERT INTO email_queue (id, status, source_type, source_id, integration_id, provider_kind, contact_email,
			message_id, template_id, payload, attempts, max_attempts, next_retry_at)
		SELECT 'r' || g,
			CASE WHEN g <= 53000 THEN 'pending' WHEN g <= 56000 THEN 'failed' ELSE 'sent' END,
			'broadcast', 'bc-1', 'intg-' || (g % 2), 'smtp', 'r' || g || '@example.test', 'msg-r' || g, 'tpl-1',
			jsonb_build_object('from_address', 'news@mail.example.test',
				'html', (SELECT string_agg(md5(g::text || ':' || i::text), '') FROM generate_series(1, 625) i)),
			CASE WHEN g > 55000 AND g <= 56000 THEN 3 WHEN g > 53000 AND g <= 55000 THEN 1 ELSE 0 END, 3,
			CASE WHEN g > 50000 AND g <= 53000 THEN NOW() + interval '1 hour'
			     WHEN g > 53000 AND g <= 55000 THEN NOW() - interval '1 minute'
			     ELSE NULL END
		FROM generate_series(1, 60000) g`)
	require.NoError(t, err)
	_, err = db.Exec(`VACUUM ANALYZE email_queue`)
	require.NoError(t, err)
	t.Logf("filled 60,000 rows in %s", time.Since(start).Round(time.Millisecond))

	var rows int
	var avgPayload, tableBytes int64
	require.NoError(t, db.QueryRow(`SELECT COUNT(*), AVG(pg_column_size(payload))::bigint FROM email_queue`).Scan(&rows, &avgPayload))
	require.NoError(t, db.QueryRow(`SELECT pg_total_relation_size('email_queue')`).Scan(&tableBytes))
	t.Logf("rows %d, payload about %d bytes each, table with TOAST and indexes %d MB", rows, avgPayload, tableBytes/(1<<20))
	require.Equal(t, 60000, rows)
	require.Greater(t, avgPayload, int64(19000), "about 20 kB each")

	statement := `SELECT COUNT(*) FROM email_queue WHERE (` + emailQueueDuePending + `) OR (` + emailQueueDueRetry + `)`
	var slowest time.Duration
	for i := 1; i <= 3; i++ {
		plan, executed := explainAnalyze(t, db, statement)
		t.Logf("EXPLAIN ANALYZE, run %d: execution %s\n%s", i, executed, plan)
		if executed > slowest {
			slowest = executed
		}
	}

	// The call itself, as the answer of the switch makes it.
	began := time.Now()
	n, err := queueRepo.CountDue(ctx, "ws-cancel")
	took := time.Since(began)
	require.NoError(t, err)
	t.Logf("CountDue over 60,000 rows: %d due in %s (EXPLAIN ANALYZE, slowest of three runs: %s)", n, took.Round(time.Millisecond), slowest)
	assert.Equal(t, 52000, n, "50,000 pending and due, plus 2,000 failed whose retry is due")
	assert.Less(t, took, 2*time.Second, "the count of waiting emails is no slow answer")
}
