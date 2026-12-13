package repository

// Real-PostgreSQL check of the fetch that leaves out full (sender domain, class) pairs, run the way
// email_queue_night_pause_pg_test.go runs (NOTIFUSE_TEST_PG_DSN or skip). The fetch is held against a
// plain Go function that says, for each row, whether it may be fetched, over every combination of the
// things that leave rows out: full pairs, excluded sender domains, excluded groups and the night pause.

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// seedPairQueueRow inserts one due pending broadcast row of the campaign, to the recipient, from
// fromAddress ("" for none), with the mark of the unchecked share when marked.
func seedPairQueueRow(t *testing.T, db *sql.DB, id, campaign, fromAddress, to string, marked bool) {
	t.Helper()
	payload := "{}"
	if fromAddress != "" {
		payload = fmt.Sprintf(`{"from_address": %q}`, fromAddress)
	}
	_, err := db.Exec(`
		INSERT INTO email_queue
		(id, status, priority, source_type, source_id, integration_id, provider_kind,
		 contact_email, message_id, template_id, payload, unchecked_first, attempts, max_attempts, created_at, updated_at)
		VALUES ($1, 'pending', $2, 'broadcast', $3, 'intg-1', 'smtp',
		        $4, $1, 'template-1', $5::jsonb, $6, 0, 3, NOW(), NOW())
	`, id, domain.EmailQueuePriorityMarketing, campaign, to, payload, marked)
	require.NoError(t, err)
}

type pairMail struct {
	id      string
	from    string // the sender's domain as the row carries it, lower case; "" for no From
	address string // the recipient
	group   domain.DestinationGroup
	marked  bool // the mark of the unchecked share
}

// The pairs fetch says what the Go function says, for every combination of: which of five pairs
// are full (a's Microsoft and "other", b's Gmail, and the unchecked class of each domain, which holds
// the marked rows of the domain whatever group they go to), which of the two sender domains are excluded, which
// of three groups are excluded (Microsoft, other, Gmail), and the night pause: none, the workspace's,
// a sender's own rule that never pauses, and a sender's own rule that holds. The rows have a From of
// each of two domains (one in capitals) or none, and a recipient of each group, Microsoft with two
// spellings and "other" with two.
func TestEmailQueueFetch_FullPairs_SayWhatTheFunctionSays(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)
	ctx := context.Background()

	froms := map[string]string{"a.example.com": "News@A.Example.COM", "b.example.com": "news@b.example.com", "": ""}
	recipients := []string{"g@GMAIL.com", "m@outlook.com", "m2@Hotmail.com", "y@yahoo.com", "a@icloud.com", "o@example.net", "o2@corp.example.org", "bare"}
	var mails []pairMail
	for _, from := range []string{"a.example.com", "b.example.com", ""} {
		for _, to := range recipients {
			for _, marked := range []bool{false, true} {
				id := fmt.Sprintf("row-%02d", len(mails))
				mails = append(mails, pairMail{id: id, from: from, address: to, group: domain.DestinationGroupOf(to), marked: marked})
				seedPairQueueRow(t, db, id, "bc-1", froms[from], to, marked)
			}
		}
	}
	// The recipients cover every group, so that no combination below is empty by luck.
	seen := map[domain.DestinationGroup]bool{}
	for _, mail := range mails {
		seen[mail.group] = true
	}
	require.Len(t, seen, len(domain.DestinationGroups))

	pairChoices := []domain.FullClassPair{
		{Domain: " A.Example.COM ", Class: domain.ShareClassOf(domain.DestinationGroupMicrosoft)},
		{Domain: "a.example.com", Class: domain.ShareClassOf(domain.DestinationGroupOther)},
		{Domain: "b.example.com", Class: domain.ShareClassOf(domain.DestinationGroupGmail)},
		// The unchecked class is a pair of its own: a domain's marked rows, to every group.
		{Domain: " A.Example.COM ", Class: domain.ShareClassUncheckedFirst},
		{Domain: "b.example.com", Class: domain.ShareClassUncheckedFirst},
	}
	domainChoices := []string{"a.example.com", " B.example.com"}
	groupChoices := []domain.DestinationGroup{domain.DestinationGroupMicrosoft, domain.DestinationGroupOther, domain.DestinationGroupGmail}

	workspaceRule := domain.DefaultNightPauseRule()
	brisbaneNight := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC) // 04:00 in Brisbane: the workspace's pause holds
	brisbaneDay := time.Date(2026, 12, 13, 2, 0, 0, 0, time.UTC)    // 12:00: it does not
	never := domain.NightPauseRow{Kind: domain.NightPauseKindSender, Ref: "a.example.com", Mode: domain.NightPauseModeNever}
	holding := domain.NightPauseRow{Kind: domain.NightPauseKindSender, Ref: "b.example.com", Mode: domain.NightPauseModeHours, From: strPtr("00:00"), To: strPtr("23:59")}
	nights := []struct {
		name string
		now  time.Time
		rows []domain.NightPauseRow
		off  bool // no filter at all
	}{
		{name: "no pause", off: true},
		{name: "the workspace's pause holds", now: brisbaneNight},
		{name: "a sender that never pauses, under the workspace's pause", now: brisbaneNight, rows: []domain.NightPauseRow{never}},
		{name: "a sender's own hours hold", now: brisbaneDay, rows: []domain.NightPauseRow{holding}},
	}

	fetchedBy := func(pairs []domain.FullClassPair, domains []string, groups []domain.DestinationGroup, filter *domain.NightPauseFetchFilter) map[string]bool {
		entries, err := repo.FetchPendingForIntegrationWithNightPause(ctx, emailQueueFetchPGWorkspace, "intg-1", 1000, groups, domains, pairs, filter)
		require.NoError(t, err)
		fetched := map[string]bool{}
		for _, entry := range entries {
			fetched[entry.ID] = true
		}
		return fetched
	}
	pick := func(set int, n int) (picked []int) {
		for i := 0; i < n; i++ {
			if set&(1<<i) != 0 {
				picked = append(picked, i)
			}
		}
		return picked
	}

	combinations, leftOut := 0, 0
	for _, night := range nights {
		var filter *domain.NightPauseFetchFilter
		own := map[domain.NightPauseKey]domain.NightPauseRow{}
		if !night.off {
			filter = nightFilter(night.now, night.rows...)
			for _, row := range night.rows {
				own[row.Key()] = row
			}
		}
		for pairSet := 0; pairSet < 1<<len(pairChoices); pairSet++ {
			var pairs []domain.FullClassPair
			for _, i := range pick(pairSet, len(pairChoices)) {
				pairs = append(pairs, pairChoices[i])
			}
			for domainSet := 0; domainSet < 1<<len(domainChoices); domainSet++ {
				var domains []string
				for _, i := range pick(domainSet, len(domainChoices)) {
					domains = append(domains, domainChoices[i])
				}
				for groupSet := 0; groupSet < 1<<len(groupChoices); groupSet++ {
					var groups []domain.DestinationGroup
					for _, i := range pick(groupSet, len(groupChoices)) {
						groups = append(groups, groupChoices[i])
					}
					fetched := fetchedBy(pairs, domains, groups, filter)
					for _, mail := range mails {
						want := mayBeFetched(mail, pairs, domains, groups, night.off, night.now, workspaceRule, own)
						combinations++
						if !want {
							leftOut++
						}
						require.Equal(t, want, fetched[mail.id],
							"%s; pairs %v; excluded domains %v; excluded groups %v; the row from %q to %q (%s)",
							night.name, pairs, domains, groups, mail.from, mail.address, mail.group)
					}
				}
			}
		}
	}
	t.Logf("%d rows judged, %d of them left out", combinations, leftOut)
	assert.Greater(t, leftOut, combinations/4, "a good part of the combinations leave rows out")
}

// mayBeFetched is the rule, plain: a row is left out when its group is excluded, when its sender
// domain is excluded, when it is in a full (domain, class) pair, or when the night pause holds it.
// The pause's own rule about a row with no From address: the SQL cannot see the domain the sender
// resolves to, so such a row is left to the worker when any sender has a rule of its own.
func mayBeFetched(mail pairMail, pairs []domain.FullClassPair, excludedDomains []string, excludedGroups []domain.DestinationGroup,
	noPause bool, now time.Time, workspaceRule domain.NightPauseRule, own map[domain.NightPauseKey]domain.NightPauseRow) bool {
	for _, group := range excludedGroups {
		if mail.group == group {
			return false
		}
	}
	for _, name := range excludedDomains {
		if mail.from != "" && domain.NormalizeSenderDomain(name) == mail.from {
			return false
		}
	}
	for _, pair := range pairs {
		if mail.from == "" || domain.NormalizeSenderDomain(pair.Domain) != mail.from {
			continue
		}
		if pair.Class == domain.ShareClassUncheckedFirst && mail.marked {
			return false
		}
		if pair.Class == domain.ShareClassOf(mail.group) {
			return false
		}
	}
	if noPause {
		return true
	}
	state := domain.NightPauseInForce(now, workspaceRule, own, domain.NightPauseKindBroadcast, "bc-1", mail.from)
	if !state.PausedNow {
		return true
	}
	if mail.from == "" && len(own) > 0 {
		return true
	}
	return false
}

// The fetch with two full pairs on a backlog the size of a real one: 400,000 due rows of about 1 kB
// from five sender domains to a mix of groups, the oldest 50,000 of them the very rows of the two
// full pairs (d1's Microsoft and d2's "other"), which the fetch must skip without reading the
// queue's pages. Opt-in, as the other plan checks are: NOTIFUSE_TEST_PG_EXPLAIN=1 with
// NOTIFUSE_TEST_PG_DSN. It prints the plan and the time with -v for the record.
func TestEmailQueueFetch_FullPairs_ExplainOnARealBacklog(t *testing.T) {
	if os.Getenv("NOTIFUSE_TEST_PG_EXPLAIN") != "1" {
		t.Skip("NOTIFUSE_TEST_PG_EXPLAIN=1 is not set; skipping the production-shaped plan check")
	}
	repo, db := newEmailQueueFetchPG(t)
	const integrationID = "integration-pairs"
	ctx := context.Background()

	_, err := db.Exec(`
		INSERT INTO email_queue
		(id, status, priority, source_type, source_id, integration_id, provider_kind,
		 contact_email, message_id, template_id, payload, attempts, max_attempts, created_at, updated_at)
		SELECT 'row-' || g, 'pending', $2, 'broadcast', 'source-1', $1, 'smtp',
		       'contact-' || g || CASE WHEN g % 10 < 4 THEN '@outlook.com' WHEN g % 10 < 6 THEN '@gmail.com' ELSE '@example.net' END,
		       'msg-' || g, 'template-1',
		       jsonb_build_object('from_address', 'news@d' || (1 + (g % 5)) || '.example.com', 'html', repeat(md5(g::text), 30)), 0, 3,
		       NOW() - make_interval(secs => 400000 - g), NOW()
		FROM generate_series(1, 400000) g
	`, integrationID, domain.EmailQueuePriorityMarketing)
	require.NoError(t, err)
	// The oldest 50,000 rows are the full pairs' rows: d1's to Microsoft and d2's to "other".
	_, err = db.Exec(`
		UPDATE email_queue SET
		  payload = jsonb_set(payload, '{from_address}', to_jsonb(CASE WHEN split_part(id, '-', 2)::int % 2 = 0 THEN 'news@d1.example.com' ELSE 'news@d2.example.com' END)),
		  contact_email = CASE WHEN split_part(id, '-', 2)::int % 2 = 0 THEN 'x' || id || '@outlook.com' ELSE 'x' || id || '@example.net' END
		WHERE split_part(id, '-', 2)::int <= 50000`)
	require.NoError(t, err)
	_, err = db.Exec(`ANALYZE email_queue`)
	require.NoError(t, err)

	pairs := []domain.FullClassPair{
		{Domain: "d1.example.com", Class: domain.ShareClassOf(domain.DestinationGroupMicrosoft)},
		{Domain: "d2.example.com", Class: domain.ShareClassOf(domain.DestinationGroupOther)},
	}
	filter, args := excludedFilter(nil, nil)
	filter, args = classPairsExclusion(pairs, filter, args)
	explained, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+dueRowsSQL(filter), append([]interface{}{integrationID, 200}, args...)...)
	require.NoError(t, err)
	var plan []string
	for explained.Next() {
		var line string
		require.NoError(t, explained.Scan(&line))
		plan = append(plan, line)
	}
	require.NoError(t, explained.Err())
	require.NoError(t, explained.Close())
	t.Log("the fetch's plan, 400,000 due rows, two full pairs:\n" + strings.Join(plan, "\n"))
	for _, line := range plan {
		assert.NotContains(t, line, "Seq Scan on email_queue", "no branch of the fetch may read the queue table sequentially")
	}

	for i := 0; i < 3; i++ {
		started := time.Now()
		entries, err := repo.FetchPendingForIntegrationWithNightPause(ctx, emailQueueFetchPGWorkspace, integrationID, 200, nil, nil, pairs, nil)
		took := time.Since(started)
		require.NoError(t, err)
		require.Len(t, entries, 200)
		for _, entry := range entries {
			group := domain.DestinationGroupOf(entry.ContactEmail)
			require.False(t, entry.SenderDomain == "d1.example.com" && group == domain.DestinationGroupMicrosoft, "%s", entry.ID)
			require.False(t, entry.SenderDomain == "d2.example.com" && group == domain.DestinationGroupOther, "%s", entry.ID)
		}
		t.Logf("fetch %d of 200 rows with the pairs out: %s", i+1, took)
	}
}
