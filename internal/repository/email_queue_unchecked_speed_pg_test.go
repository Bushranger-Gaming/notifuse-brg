package repository

// The speed of the fetch when a sender domain's share of first emails to people without a good check is
// full and most of the queue is the marked rows that cannot go: 60,000 waiting emails of 10 kB, 40,000
// of them marked and the oldest in the queue, the fetch leaves them out as a (domain, unchecked_first)
// pair and answers in under 100 ms.

import (
	"context"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

func TestEmailQueueFetch_UncheckedPair_AtSixtyThousandWaitingEmails(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a queue of 60,000 rows of 10 kB")
	}
	repo, db := newEmailQueueFetchPG(t)
	ctx := context.Background()
	const integrationID = "integration-unchecked"

	// 40,000 marked rows of d1 first (the oldest), then 20,000 rows of d1 and d2 that are not marked.
	// Each payload is 10 kB.
	_, err := db.Exec(`
		INSERT INTO email_queue
		(id, status, priority, source_type, source_id, integration_id, provider_kind,
		 contact_email, message_id, template_id, payload, unchecked_first, attempts, max_attempts, created_at, updated_at)
		SELECT 'row-' || g, 'pending', $2, 'broadcast', 'source-1', $1, 'smtp',
		       'contact-' || g || '@example.net', 'msg-' || g, 'template-1',
		       jsonb_build_object('from_address', 'news@' || CASE WHEN g <= 40000 OR g % 3 = 0 THEN 'd1' ELSE 'd2' END || '.example.com',
		                          'html_content', repeat(md5(g::text), 320)),
		       (g <= 40000), 0, 3,
		       NOW() - make_interval(secs => 60000 - g), NOW()
		FROM generate_series(1, 60000) g
	`, integrationID, domain.EmailQueuePriorityMarketing)
	require.NoError(t, err)
	_, err = db.Exec(`ANALYZE email_queue`)
	require.NoError(t, err)
	var marked, size int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FILTER (WHERE unchecked_first), (AVG(length(payload::text)))::int FROM email_queue`).Scan(&marked, &size))
	require.Equal(t, 40000, marked, "the 40,000 at the head are marked")
	require.GreaterOrEqual(t, size, 10000, "every payload is 10 kB")

	pairs := []domain.FullClassPair{{Domain: "d1.example.com", Class: domain.ShareClassUncheckedFirst}}
	var took []time.Duration
	for i := 0; i < 7; i++ {
		started := time.Now()
		entries, err := repo.FetchPendingForIntegrationWithNightPause(ctx, emailQueueFetchPGWorkspace, integrationID, 200, nil, nil, pairs, nil)
		took = append(took, time.Since(started))
		require.NoError(t, err)
		require.Len(t, entries, 200)
		for _, entry := range entries {
			require.False(t, entry.SenderDomain == "d1.example.com" && entry.UncheckedFirst, "%s: a marked row of the full pair", entry.ID)
		}
	}
	sort.Slice(took, func(i, j int) bool { return took[i] < took[j] })
	t.Logf("fetch of 200 rows, 60,000 waiting of 10 kB, 40,000 marked of the full pair at the head: %v", took)
	assert.Less(t, took[len(took)/2], 100*time.Millisecond, "the median fetch")
	assert.Less(t, took[len(took)-1], 100*time.Millisecond, "and the slowest")

	// The refresh every five minutes reads every marked row's contact and history: 40,000 of them, none
	// of which changes.
	started := time.Now()
	changed, err := repo.RefreshUncheckedFirst(ctx, emailQueueFetchPGWorkspace, nil)
	refresh := time.Since(started)
	require.NoError(t, err)
	assert.EqualValues(t, 0, changed)
	t.Logf("the refresh of 40,000 marked rows, none of which changes: %v", refresh)
	assert.Less(t, refresh, 2*time.Second)
}
