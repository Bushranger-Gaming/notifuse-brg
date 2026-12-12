package repository

// A real-PostgreSQL check of the waiting count workspaces.integrationHealth answers for each
// integration. It runs only when NOTIFUSE_TEST_PG_DSN names a server the test may create
// databases on (newCancelOnReleasePG skips otherwise), with the real workspace schema.
//
// What a mocked connection cannot show: that the grouped statement is valid against the real
// table and counts exactly what the single-integration count does, row for row, for every
// status the queue has, and that it can use idx_email_queue_integration.

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// queueRow stores one row of an integration in the given state.
func queueRow(t *testing.T, db *sql.DB, id, integrationID, status string, attempts, maxAttempts int, retryAt bool) {
	t.Helper()
	next := "NULL"
	if retryAt {
		next = "NOW() + interval '5 minutes'"
	}
	_, err := db.Exec(fmt.Sprintf(`INSERT INTO email_queue (id, status, source_type, source_id, integration_id,
		provider_kind, contact_email, message_id, template_id, payload, attempts, max_attempts, next_retry_at)
		VALUES ($1, $2, 'broadcast', 'bc-1', $3, 'smtp', $4, $5, 'tpl-1', '{}'::jsonb, $6, $7, %s)`, next),
		id, status, integrationID, id+"@example.test", "msg-"+id, attempts, maxAttempts)
	require.NoError(t, err, id)
}

func TestCountWaitingByIntegration_RealPostgres(t *testing.T) {
	_, queueRepo, db := newCancelOnReleasePG(t)
	ctx := context.Background()

	// intg-a: 2 pending with attempts left and 1 failed with a retry coming wait; the pending
	// one out of attempts, the failed one with no retry, a processing row and a sent one do not.
	queueRow(t, db, "a1", "intg-a", "pending", 0, 3, false)
	queueRow(t, db, "a2", "intg-a", "pending", 2, 3, false)
	queueRow(t, db, "a3", "intg-a", "failed", 1, 3, true)
	queueRow(t, db, "a4", "intg-a", "pending", 3, 3, false)
	queueRow(t, db, "a5", "intg-a", "failed", 3, 3, false)
	queueRow(t, db, "a6", "intg-a", "processing", 1, 3, false)
	queueRow(t, db, "a7", "intg-a", "cancelled", 0, 3, false)
	// intg-b: one waiting. intg-c: only terminal rows, so no key.
	queueRow(t, db, "b1", "intg-b", "pending", 0, 3, false)
	queueRow(t, db, "c1", "intg-c", "failed", 3, 3, false)

	counts, err := queueRepo.CountWaitingByIntegration(ctx, "ws-cancel", []string{"intg-a", "intg-b", "intg-c", "intg-none"})
	require.NoError(t, err)
	assert.Equal(t, map[string]int64{"intg-a": 3, "intg-b": 1}, counts)

	// Only the integrations asked for: intg-b is not counted when it is not named.
	onlyA, err := queueRepo.CountWaitingByIntegration(ctx, "ws-cancel", []string{"intg-a"})
	require.NoError(t, err)
	assert.Equal(t, map[string]int64{"intg-a": 3}, onlyA)

	// The same numbers as the count the switch's answer uses, integration by integration.
	for id, want := range counts {
		single, err := queueRepo.CountWaitingForIntegration(ctx, "ws-cancel", id)
		require.NoError(t, err)
		assert.Equal(t, single, want, id)
	}
	single, err := queueRepo.CountWaitingForIntegration(ctx, "ws-cancel", "intg-c")
	require.NoError(t, err)
	assert.Zero(t, single)
	assert.NotContains(t, counts, "intg-c")
}

func TestCountWaitingByIntegration_RealPostgres_EmptyQueue(t *testing.T) {
	_, queueRepo, _ := newCancelOnReleasePG(t)
	counts, err := queueRepo.CountWaitingByIntegration(context.Background(), "ws-cancel", []string{"intg-a"})
	require.NoError(t, err)
	assert.NotNil(t, counts)
	assert.Empty(t, counts)
}

// The statement reads email_queue by idx_email_queue_integration. The table is padded with rows
// of other integrations and of a status that does not wait, so that the choice is a real one.
func TestCountWaitingByIntegration_RealPostgres_UsesTheIndex(t *testing.T) {
	_, _, db := newCancelOnReleasePG(t)

	_, err := db.Exec(`INSERT INTO email_queue (id, status, source_type, source_id, integration_id,
			provider_kind, contact_email, message_id, template_id, payload, attempts, max_attempts)
		SELECT 'p' || g, CASE WHEN g % 50 = 0 THEN 'pending' ELSE 'sent' END, 'broadcast', 'bc-1', 'intg-' || (g % 3),
			'smtp', 'p' || g || '@example.test', 'msg-p' || g, 'tpl-1', '{}'::jsonb, 0, 3
		FROM generate_series(1, 60000) g`)
	require.NoError(t, err)
	_, err = db.Exec(`ANALYZE email_queue`)
	require.NoError(t, err)

	rows, err := db.Query(`EXPLAIN SELECT integration_id, COUNT(*)
		FROM email_queue
		WHERE integration_id = ANY(ARRAY['intg-0','intg-1'])
		  AND ((status = 'pending' AND attempts < max_attempts)
		       OR (status = 'failed' AND next_retry_at IS NOT NULL))
		GROUP BY integration_id`)
	require.NoError(t, err)
	defer rows.Close()
	plan := ""
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		plan += line + "\n"
	}
	t.Log(plan)
	assert.Contains(t, plan, "idx_email_queue_integration", "the plan reads the integration index")
}
