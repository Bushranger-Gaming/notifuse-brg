//go:build integration

package integration

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What the pool pick asks of a sender domain's day is how many, never when: SendCountsSince is
// SendTimesSince as one grouped COUNT. This pins that the two read the same messages (the queue's
// messages only, by the domain of the From address, across integrations, padding and capitals
// included) on a table of 100,000 rows, and — with SENDER_DOMAIN_EXPLAIN=1 — prints the plan of
// each (EXPLAIN (ANALYZE, BUFFERS)) for the record.
func TestSenderDomainSendCountsAgreeWithTheRowsOf100kMessages(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()
	factory := suite.DataFactory

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))
	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	// 100,000 messages: the first 12,000 sent in the last 23 hours (24 domains at their cap of
	// 480 is 11,520 a day, so this is a busy day), the rest in the 30 days before. A fifth of
	// them are transactional (no broadcast, no automation), which neither reading counts; the From
	// is spread over 24 domains, a tenth of the addresses padded or in capitals.
	_, err = db.Exec(`
		INSERT INTO message_history (id, contact_email, broadcast_id, automation_id, template_id, template_version,
			channel, message_data, channel_options, sent_at)
		SELECT 'counts-' || g, 'c' || g || '@example.test',
			CASE WHEN g % 5 = 0 THEN NULL WHEN g % 2 = 0 THEN 'bc-1' ELSE NULL END,
			CASE WHEN g % 5 <> 0 AND g % 2 = 1 THEN 'auto-1' ELSE NULL END,
			'tpl', 1, 'email', '{}'::jsonb,
			jsonb_build_object('from_address',
				CASE WHEN g % 10 = 0 THEN ' News@D' || (g % 24) || '.EXAMPLE.test '
				ELSE 'news@d' || (g % 24) || '.example.test' END),
			CASE WHEN g <= 12000 THEN NOW() - (random() * INTERVAL '23 hours')
				ELSE NOW() - INTERVAL '2 days' - (random() * INTERVAL '30 days') END
		FROM generate_series(1, 100000) AS g`)
	require.NoError(t, err)
	_, err = db.Exec(`ANALYZE message_history`)
	require.NoError(t, err)

	names := make([]string, 0, 24)
	for i := 0; i < 24; i++ {
		names = append(names, "d"+strconv.Itoa(i)+".example.test")
	}
	since := time.Now().Add(-domain.SenderDomainCapWindow)
	repo := repository.NewSenderDomainRepository(suite.ServerManager.GetApp().GetWorkspaceRepository())
	ctx := context.Background()

	times, err := repo.SendTimesSince(ctx, workspace.ID, names, since)
	require.NoError(t, err)
	counts, err := repo.SendCountsSince(ctx, workspace.ID, names, since)
	require.NoError(t, err)

	total := 0
	for _, name := range names {
		assert.Equal(t, sendsOf(times[name]), counts[name], "%s: the count is the rows' length", name)
		total += counts[name]
	}
	assert.Greater(t, total, 5000, "the busy day has its sends counted")
	assert.Less(t, total, 12000, "transactional mail and the older rows are not")

	t.Run("a domain that sent nothing is absent and a padded name is asked as the sends are read", func(t *testing.T) {
		counts, err := repo.SendCountsSince(ctx, workspace.ID, []string{" D3.Example.TEST ", "silent.example.test"}, since)
		require.NoError(t, err)
		assert.Equal(t, sendsOf(times["d3.example.test"]), counts["d3.example.test"])
		assert.Contains(t, counts, "d3.example.test")
		assert.NotContains(t, counts, "silent.example.test")
		empty, err := repo.SendCountsSince(ctx, workspace.ID, nil, since)
		require.NoError(t, err)
		assert.Empty(t, empty)
	})

	if os.Getenv("SENDER_DOMAIN_EXPLAIN") == "" {
		return
	}
	// The plans, for the record: the rows SendTimesSince reads against the grouped count that
	// SendCountsSince reads, on the same 100,000 rows.
	const from = `channel_options->>'from_address'`
	domainOf := `COALESCE(lower(substring(btrim(` + from + `, E' \t\r\n\v\f') from '@([^@]*)$')), '')`
	explain := func(label, query string, args ...interface{}) {
		rows, err := db.Query(`EXPLAIN (ANALYZE, BUFFERS) `+query, args...)
		require.NoError(t, err)
		defer rows.Close()
		var plan []string
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			plan = append(plan, line)
		}
		t.Logf("EXPLAIN (ANALYZE, BUFFERS) %s\n%s", label, strings.Join(plan, "\n"))
	}
	explain("BEFORE: SendTimesSince, one row per message (what the pick read)", `
		SELECT `+domainOf+` AS sender_domain, sent_at
		FROM message_history
		WHERE sent_at >= $1
			AND channel = 'email'
			AND (broadcast_id IS NOT NULL OR automation_id IS NOT NULL)
			AND `+domainOf+` = ANY($2)
		ORDER BY sent_at`, since, pq.Array(names))
	explain("AFTER: SendCountsSince, one COUNT per domain (what the pick reads now)", `
		SELECT sender_domain, COUNT(*)
		FROM (
			SELECT `+domainOf+` AS sender_domain
			FROM message_history
			WHERE sent_at >= $1
				AND channel = 'email'
				AND (broadcast_id IS NOT NULL OR automation_id IS NOT NULL)
			OFFSET 0
		) sends
		WHERE sender_domain = ANY($2)
		GROUP BY sender_domain`, since, pq.Array(names))
}

// sendsOf is how many sends SendTimesSince answers for a domain, over every destination group.
func sendsOf(byGroup map[domain.DestinationGroup][]time.Time) int {
	total := 0
	for _, times := range byGroup {
		total += len(times)
	}
	return total
}
