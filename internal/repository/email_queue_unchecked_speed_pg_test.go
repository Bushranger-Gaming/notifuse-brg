package repository

// The speed of the fetch when a sender domain's share of first emails to people without a good check is
// full and most of the queue is the marked rows that cannot go: 60,000 waiting emails of 10 kB, 40,000
// of them marked and the oldest in the queue, the fetch leaves them out as a (domain, unchecked_first)
// pair and answers in under 100 ms. The speed is asserted only with the cost-tests switch (it measures wall-clock time); what the fetch gives and the refresh changes is
// asserted every time, over a queue a hundredth of the size.

import (
	"context"
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

func TestEmailQueueFetch_UncheckedPair_AtSixtyThousandWaitingEmails(t *testing.T) {
	requireCostTests(t)
	if testing.Short() {
		t.Skip("builds a queue of 60,000 rows of 10 kB")
	}
	took, refresh := uncheckedPairFetch(t, 60000)
	t.Logf("fetch of 200 rows, 60,000 waiting of 10 kB, 40,000 marked of the full pair at the head: %v (bound: median and slowest under 100ms each)", took)
	t.Logf("the refresh of 40,000 marked rows, none of which changes: %v (bound: under 2s)", refresh)
	assert.Less(t, took[len(took)/2], 100*time.Millisecond, "the median fetch")
	assert.Less(t, took[len(took)-1], 100*time.Millisecond, "and the slowest")
	assert.Less(t, refresh, 2*time.Second)
}

// The same queue in a small size, 900 waiting emails of 10 kB, 600 of them marked and the oldest: the fetch gives 200 rows and none of the marked rows of the
// full pair, seven times, and the refresh changes none. No clock.
func TestEmailQueueFetch_UncheckedPair_Correct(t *testing.T) {
	uncheckedPairFetch(t, 900)
}

// uncheckedPairFetch queues waiting emails of 10 kB, two thirds of them marked and the oldest, fetches seven times with the marked pair of d1 full, asserts what the
// fetch gives and what the refresh changes, and answers the sorted times of the seven fetches and the time of the refresh.
func uncheckedPairFetch(t *testing.T, waiting int) (took []time.Duration, refresh time.Duration) {
	t.Helper()
	repo, db := newEmailQueueFetchPG(t)
	ctx := context.Background()
	const integrationID = "integration-unchecked"

	// Two thirds marked rows of d1 first (the oldest), then rows of d1 and d2 that are not marked.
	// Each payload is 10 kB.
	_, err := db.Exec(`
		INSERT INTO email_queue
		(id, status, priority, source_type, source_id, integration_id, provider_kind,
		 contact_email, message_id, template_id, payload, unchecked_first, attempts, max_attempts, created_at, updated_at)
		SELECT 'row-' || g, 'pending', $2, 'broadcast', 'source-1', $1, 'smtp',
		       'contact-' || g || '@example.net', 'msg-' || g, 'template-1',
		       jsonb_build_object('from_address', 'news@' || CASE WHEN g <= $3::int OR g % 3 = 0 THEN 'd1' ELSE 'd2' END || '.example.com',
		                          'html_content', repeat(md5(g::text), 320)),
		       (g <= $3::int), 0, 3,
		       NOW() - make_interval(secs => $4::int - g), NOW()
		FROM generate_series(1, $4::int) g
	`, integrationID, domain.EmailQueuePriorityMarketing, waiting*2/3, waiting)
	require.NoError(t, err)
	_, err = db.Exec(`ANALYZE email_queue`)
	require.NoError(t, err)
	var marked, size int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FILTER (WHERE unchecked_first), (AVG(length(payload::text)))::int FROM email_queue`).Scan(&marked, &size))
	require.Equal(t, waiting*2/3, marked, "the two thirds at the head are marked")
	require.GreaterOrEqual(t, size, 10000, "every payload is 10 kB")

	pairs := []domain.FullClassPair{{Domain: "d1.example.com", Class: domain.ShareClassUncheckedFirst}}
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

	// The refresh every five minutes reads every marked row's contact and history: two thirds of the queue, none
	// of which changes.
	started := time.Now()
	changed, err := refreshAll(repo, emailQueueFetchPGWorkspace, nil, 1000)
	refresh = time.Since(started)
	require.NoError(t, err)
	assert.EqualValues(t, 0, changed)
	return took, refresh
}

// The refresh and the mark at the size the live database has (13 Dec 2026: 15,000 emails waiting, most
// of them marked) over a message history ten times as large as its three days: every batch stays far
// under the five seconds it may take, and the mark adds little to an email queued on its own, as a flow
// queues it. The size of every batch is asserted only with the cost-tests switch (it measures wall-clock time); what the refresh changes is asserted every time, in a
// world a tenth of the size.
func TestUncheckedFirst_RefreshAndMarkAtLiveSize(t *testing.T) {
	requireCostTests(t)
	if testing.Short() {
		t.Skip("builds a queue of 15,000 rows of 10 kB and a history of 100,000")
	}
	slowest := refreshAndMarkAtLiveSize(t, 1)
	t.Logf("the slowest batch of the refresh at the live size: %v (bound: under 1s)", slowest)
	assert.Less(t, slowest, time.Second, "a batch may take five seconds")
}

// The refresh over a world a tenth of the live size (1,500 emails waiting, 1,200 of them marked, a history of 10,000): it turns off the 200 marked people who got a good
// check, and the queueing goes on. No clock.
func TestUncheckedFirst_RefreshAndMark_Correct(t *testing.T) {
	refreshAndMarkAtLiveSize(t, 10)
}

// refreshAndMarkAtLiveSize builds the live database's world divided by shrink (1 is the live size: 15,000 emails waiting, 12,000 of them marked, 20,000 contacts, a
// history of 100,000), runs the refresh and the queueing, asserts that the refresh turns off the people who got a good check, and answers the slowest batch of it.
func refreshAndMarkAtLiveSize(t *testing.T, shrink int) (slowest time.Duration) {
	t.Helper()
	repo, db := newEmailQueueFetchPG(t)
	ctx := context.Background()
	for _, statement := range []string{
		`INSERT INTO contacts (email, email_check_status) SELECT 'contact-' || g || '@example.net', 'unchecked' FROM generate_series(1, 20000 / $1::int) g`,
		`INSERT INTO message_history (id, contact_email, template_id, template_version, channel, channel_options, message_data, sent_at, delivered_at, created_at, updated_at)
			SELECT 'mh-' || g, 'other-' || (g % (30000 / $1::int)) || '@example.net', 't', 1, 'email', jsonb_build_object('integration_id', 'intg-' || (g % 4)), '{}'::jsonb,
				NOW() - make_interval(secs => g * 3.5), CASE WHEN g % 4 > 0 THEN NOW() END, NOW(), NOW()
			FROM generate_series(1, 100000 / $1::int) g`,
		`INSERT INTO email_queue (id, status, priority, source_type, source_id, integration_id, provider_kind,
				contact_email, message_id, template_id, payload, unchecked_first, attempts, max_attempts, created_at, updated_at)
			SELECT md5(g::text), 'pending', 5, 'broadcast', 'b', 'intg-1', 'smtp', 'contact-' || g || '@example.net', 'msg-' || g, 't',
				jsonb_build_object('from_address', 'news@d1.example.com', 'html_content', repeat(md5(g::text), 320)), g <= 12000 / $1::int, 0, 3, NOW(), NOW()
			FROM generate_series(1, 15000 / $1::int) g`,
		// 2,000 of the 12,000 marked people got a good check while they waited.
		`UPDATE contacts SET email_check_status = 'valid' WHERE email IN (SELECT 'contact-' || g * 6 || '@example.net' FROM generate_series(1, 2000 / $1::int) g)`,
	} {
		_, err := db.Exec(statement, shrink)
		require.NoError(t, err)
	}
	_, err := db.Exec(`ANALYZE`)
	require.NoError(t, err)

	tx, err := db.Begin()
	require.NoError(t, err)
	_, err = tx.Exec(`SET LOCAL jit = off`)
	require.NoError(t, err)
	rows, err := tx.Query(`EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF) `+refreshUncheckedFirstSQL, time.Now().UTC(), pq.Array([]string{"welcome"}), "", 1000)
	require.NoError(t, err)
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		t.Log(line)
	}
	require.NoError(t, rows.Close())
	require.NoError(t, tx.Rollback())

	var changed int64
	var total time.Duration
	batches, after := 0, ""
	for {
		began := time.Now()
		n, last, err := repo.RefreshUncheckedFirst(ctx, emailQueueFetchPGWorkspace, []string{"Welcome"}, after, 1000)
		took := time.Since(began)
		require.NoError(t, err)
		changed, total, batches, slowest = changed+n, total+took, batches+1, max(slowest, took)
		if last == "" {
			break
		}
		after = last
	}
	assert.EqualValues(t, 2000/shrink, changed)
	t.Logf("refresh of %d marked rows, %d turned off: %d batches, %v in all, the slowest %v", 12000/shrink, 2000/shrink, batches, total, slowest)

	// A flow queues its emails one by one, a broadcast in batches.
	queue := func(prefix, people string, n, batch int, ask bool) time.Duration {
		began := time.Now()
		for i := 0; i < n; i += batch {
			var entries []*domain.EmailQueueEntry
			for j := i; j < i+batch; j++ {
				entries = append(entries, &domain.EmailQueueEntry{ID: fmt.Sprintf("%s-%d", prefix, j), SourceType: domain.EmailQueueSourceAutomation, SourceID: "a",
					IntegrationID: "intg-1", ProviderKind: domain.EmailProviderKindSMTP, ContactEmail: fmt.Sprintf(people, 12000/shrink+4*(j%(1500/shrink))),
					MessageID: fmt.Sprintf("m-%s-%d", prefix, j), TemplateID: "t", AskUncheckedFirst: ask})
			}
			require.NoError(t, repo.Enqueue(ctx, emailQueueFetchPGWorkspace, entries))
		}
		return time.Since(began) / time.Duration(n)
	}
	const strangers, unreported = "contact-%d@example.net", "other-%d@example.net"
	plain, one, worst := queue("plain", strangers, 500, 1, false), queue("one", strangers, 500, 1, true), queue("worst", unreported, 200, 1, true)
	plainBatch, batch, worstBatch := queue("plainbatch", strangers, 5000, 500, false), queue("batch", strangers, 5000, 500, true), queue("worstbatch", unreported, 5000, 500, true)
	t.Logf("per email queued one by one: %v without the mark, %v with it, %v for people with an old email nobody reported on", plain, one, worst)
	t.Logf("per email queued in batches of 500: %v, %v, %v", plainBatch, batch, worstBatch)
	return slowest
}
