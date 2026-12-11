package integration

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The queue's SQL that leaves destination groups out of a fetch matches recipient domains with
// the patterns the worker groups them with, but PostgreSQL reads a regular expression its own
// way: the unit tests read the same patterns in Go. These run the SQL on the database.

// groupSubsets lists every non-empty set of destination groups.
func groupSubsets() [][]domain.DestinationGroup {
	var subsets [][]domain.DestinationGroup
	for mask := 1; mask < 1<<len(domain.DestinationGroups); mask++ {
		var subset []domain.DestinationGroup
		for i, group := range domain.DestinationGroups {
			if mask&(1<<i) != 0 {
				subset = append(subset, group)
			}
		}
		subsets = append(subsets, subset)
	}
	return subsets
}

func TestEmailQueueFetchExcludingGroupsOnPostgres(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()

	workspace, err := suite.DataFactory.CreateWorkspace()
	require.NoError(t, err)
	queueRepo := suite.ServerManager.GetApp().GetEmailQueueRepository()
	ctx := context.Background()

	// enqueue queues the emails one after the other, so that their order in the queue is
	// the order given.
	enqueue := func(t *testing.T, integrationID string, emails ...string) {
		t.Helper()
		for _, email := range emails {
			entry := testutil.CreateTestEmailQueueEntry(integrationID, email, "destination-sql", domain.EmailQueueSourceBroadcast)
			require.NoError(t, queueRepo.Enqueue(ctx, workspace.ID, []*domain.EmailQueueEntry{entry}))
		}
	}
	emailsOf := func(entries []*domain.EmailQueueEntry) []string {
		emails := make([]string, len(entries))
		for i, entry := range entries {
			emails[i] = entry.ContactEmail
		}
		return emails
	}

	t.Run("leaves out the rows the worker puts in the excluded groups, and only those", func(t *testing.T) {
		// Every shape of address the patterns have to tell apart: a brand under a country
		// domain, a brand under somebody's own domain, the last of several "@", capitals,
		// padding, and no domain at all.
		emails := []string{
			"a@gmail.com", "b@GMAIL.COM", "c@googlemail.com", "d@gmail.com.au", "e@outlook.com", "f@outlook.com.au",
			"g@hotmail.com", "h@hotmail.co.uk", "i@live.com", "j@live.com.au", "k@msn.com", "l@yahoo.com",
			"m@yahoo.co.uk", "n@ymail.com", "o@rocketmail.com", "p@icloud.com", "q@me.com", "r@mac.com",
			"s@example.com", "t@outlook.example.org", "u@b@gmail.com", " v@gmail.com ", "nodomain", "w@hotmail.fr",
			"x@yahoo.com.au", "y@live.co.uk", "z@Outlook.COM", "aa@outlook.", "ab@gmail.com.", "ac@icloud.com.au",
		}
		const integrationID = "intg-pattern-check"
		enqueue(t, integrationID, emails...)

		for _, excluded := range groupSubsets() {
			skipped := map[domain.DestinationGroup]bool{}
			for _, group := range excluded {
				skipped[group] = true
			}
			// An empty list, not nil: with every group excluded nothing is left, and emailsOf
			// answers an empty list for no rows.
			want := []string{}
			for _, email := range emails {
				if !skipped[domain.DestinationGroupOf(email)] {
					want = append(want, email)
				}
			}

			entries, err := queueRepo.FetchPendingForIntegrationExcludingGroups(ctx, workspace.ID, integrationID, 1000, excluded)

			require.NoError(t, err, "%v excluded", excluded)
			assert.Equal(t, want, emailsOf(entries), "%v excluded", excluded)
		}
	})

	t.Run("with nothing excluded it is the plain fetch", func(t *testing.T) {
		const integrationID = "intg-nothing-excluded"
		enqueue(t, integrationID, "a@gmail.com", "b@outlook.com", "c@example.com")

		excludingNone, err := queueRepo.FetchPendingForIntegrationExcludingGroups(ctx, workspace.ID, integrationID, 10, nil)
		require.NoError(t, err)
		plain, err := queueRepo.FetchPendingForIntegration(ctx, workspace.ID, integrationID, 10)
		require.NoError(t, err)

		assert.Equal(t, []string{"a@gmail.com", "b@outlook.com", "c@example.com"}, emailsOf(excludingNone))
		assert.Equal(t, emailsOf(plain), emailsOf(excludingNone))
	})

	t.Run("the limit counts the rows left, so a backlog of an excluded group cannot fill it", func(t *testing.T) {
		const integrationID = "intg-backlog"
		var backlog []string
		for i := 0; i < 40; i++ {
			backlog = append(backlog, fmt.Sprintf("g%02d@gmail.com", i))
		}
		enqueue(t, integrationID, backlog...)
		enqueue(t, integrationID, "o1@outlook.com", "o2@outlook.com", "o3@outlook.com")

		entries, err := queueRepo.FetchPendingForIntegrationExcludingGroups(ctx, workspace.ID, integrationID, 2,
			[]domain.DestinationGroup{domain.DestinationGroupGmail})

		require.NoError(t, err)
		assert.Equal(t, []string{"o1@outlook.com", "o2@outlook.com"}, emailsOf(entries))
	})

	t.Run("rows of other integrations are never returned", func(t *testing.T) {
		enqueue(t, "intg-mine", "a@outlook.com")
		enqueue(t, "intg-theirs", "b@outlook.com")

		entries, err := queueRepo.FetchPendingForIntegrationExcludingGroups(ctx, workspace.ID, "intg-mine", 10,
			[]domain.DestinationGroup{domain.DestinationGroupGmail})

		require.NoError(t, err)
		assert.Equal(t, []string{"a@outlook.com"}, emailsOf(entries))
	})

	t.Run("rows that are not due yet are left out as they are in the plain fetch", func(t *testing.T) {
		const integrationID = "intg-not-due"
		enqueue(t, integrationID, "due@outlook.com", "later@outlook.com")
		db, err := suite.DataFactory.GetWorkspaceDB(workspace.ID)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `UPDATE email_queue SET next_retry_at = $1 WHERE integration_id = $2 AND contact_email = 'later@outlook.com'`,
			time.Now().Add(time.Hour), integrationID)
		require.NoError(t, err)

		entries, err := queueRepo.FetchPendingForIntegrationExcludingGroups(ctx, workspace.ID, integrationID, 10,
			[]domain.DestinationGroup{domain.DestinationGroupGmail})

		require.NoError(t, err)
		assert.Equal(t, []string{"due@outlook.com"}, emailsOf(entries))
	})

	t.Run("leaves out the rows sent from a spent sender domain, and only those", func(t *testing.T) {
		const integrationID = "intg-sender-domains"
		// A backlog of the spent domain's mail, oldest in the queue, then another domain's, then
		// a row with no From address at all, which no domain can claim.
		var spentFirst []*domain.EmailQueueEntry
		for i := 0; i < 30; i++ {
			entry := testutil.CreateTestEmailQueueEntry(integrationID, fmt.Sprintf("s%02d@outlook.com", i), "domain-sql", domain.EmailQueueSourceBroadcast)
			entry.Payload.FromAddress = "News@Spent.Example.com"
			spentFirst = append(spentFirst, entry)
		}
		live := testutil.CreateTestEmailQueueEntry(integrationID, "live@outlook.com", "domain-sql", domain.EmailQueueSourceBroadcast)
		live.Payload.FromAddress = "news@live.example.com"
		bare := testutil.CreateTestEmailQueueEntry(integrationID, "bare@outlook.com", "domain-sql", domain.EmailQueueSourceBroadcast)
		bare.Payload.FromAddress = ""
		gmailSpent := testutil.CreateTestEmailQueueEntry(integrationID, "g@gmail.com", "domain-sql", domain.EmailQueueSourceBroadcast)
		gmailSpent.Payload.FromAddress = "news@live.example.com"
		for _, entry := range append(spentFirst, live, bare, gmailSpent) {
			require.NoError(t, queueRepo.Enqueue(ctx, workspace.ID, []*domain.EmailQueueEntry{entry}))
		}

		entries, err := queueRepo.FetchPendingForIntegrationExcludingSenderDomains(ctx, workspace.ID, integrationID, 3, nil,
			[]string{"spent.example.com"})
		require.NoError(t, err)
		assert.Equal(t, []string{"live@outlook.com", "bare@outlook.com", "g@gmail.com"}, emailsOf(entries),
			"the limit counts the rows left, the domain is read case-insensitively, a row with no From stays")

		entries, err = queueRepo.FetchPendingForIntegrationExcludingSenderDomains(ctx, workspace.ID, integrationID, 3,
			[]domain.DestinationGroup{domain.DestinationGroupGmail}, []string{"spent.example.com", "live.example.com"})
		require.NoError(t, err)
		assert.Equal(t, []string{"bare@outlook.com"}, emailsOf(entries), "the groups and the domains both apply")

		entries, err = queueRepo.FetchPendingForIntegrationExcludingSenderDomains(ctx, workspace.ID, integrationID, 2, nil, nil)
		require.NoError(t, err)
		assert.Equal(t, []string{"s00@outlook.com", "s01@outlook.com"}, emailsOf(entries), "with nothing excluded it is the plain fetch")
	})
}
