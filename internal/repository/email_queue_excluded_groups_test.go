package repository

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository/testutil"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExcludedGroupsFilter(t *testing.T) {
	const recipient = `COALESCE(lower(substring(btrim(contact_email) from '@([^@]*)$')), '')`
	gmail := domain.DestinationDomainPattern(domain.DestinationGroupGmail)
	microsoft := domain.DestinationDomainPattern(domain.DestinationGroupMicrosoft)
	yahoo := domain.DestinationDomainPattern(domain.DestinationGroupYahoo)
	apple := domain.DestinationDomainPattern(domain.DestinationGroupApple)

	t.Run("one group is one pattern, bound as $3", func(t *testing.T) {
		filter, args := excludedGroupsFilter([]domain.DestinationGroup{domain.DestinationGroupGmail})

		assert.Equal(t, `integration_id = $1 AND NOT (`+recipient+` ~ $3)`, filter)
		assert.Equal(t, []interface{}{gmail}, args)
	})

	t.Run("several groups are ORed, each with its own parameter in group order", func(t *testing.T) {
		filter, args := excludedGroupsFilter([]domain.DestinationGroup{domain.DestinationGroupYahoo, domain.DestinationGroupGmail})

		assert.Equal(t, `integration_id = $1 AND NOT (`+recipient+` ~ $3 OR `+recipient+` ~ $4)`, filter)
		assert.Equal(t, []interface{}{gmail, yahoo}, args, "the parameters follow the group order, whatever order they were named in")
	})

	t.Run("other is every row no other group claims", func(t *testing.T) {
		filter, args := excludedGroupsFilter([]domain.DestinationGroup{domain.DestinationGroupOther})

		assert.Equal(t, `integration_id = $1 AND NOT (NOT (`+
			recipient+` ~ $3 OR `+recipient+` ~ $4 OR `+recipient+` ~ $5 OR `+recipient+` ~ $6))`, filter)
		assert.Equal(t, []interface{}{gmail, microsoft, yahoo, apple}, args)
	})

	t.Run("other together with a group binds each pattern once", func(t *testing.T) {
		filter, args := excludedGroupsFilter([]domain.DestinationGroup{domain.DestinationGroupApple, domain.DestinationGroupOther})

		assert.Equal(t, `integration_id = $1 AND NOT (`+recipient+` ~ $6 OR NOT (`+
			recipient+` ~ $3 OR `+recipient+` ~ $4 OR `+recipient+` ~ $5 OR `+recipient+` ~ $6))`, filter)
		assert.Equal(t, []interface{}{gmail, microsoft, yahoo, apple}, args)
	})

	t.Run("nothing to leave out is the plain filter", func(t *testing.T) {
		for _, excluded := range [][]domain.DestinationGroup{nil, {}, {"aol"}} {
			filter, args := excludedGroupsFilter(excluded)
			assert.Equal(t, `integration_id = $1`, filter)
			assert.Empty(t, args)
		}
	})

	// The filter is SQL and cannot run here, but it is built from the patterns the worker
	// groups with. Read as the database would, the patterns leave out the rows
	// DestinationGroupOf says belong to the excluded groups.
	t.Run("the patterns leave out exactly the rows of the excluded groups", func(t *testing.T) {
		emails := []string{
			"a@gmail.com", "a@GMAIL.com", "a@googlemail.com", "a@outlook.com.au", "a@hotmail.co.uk", "a@live.com", "a@msn.com",
			"a@yahoo.com", "a@yahoo.co.uk", "a@ymail.com", "a@icloud.com", "a@me.com", "a@example.com", "a@gmail.com.au",
			"a@outlook.example.org", "a@b@gmail.com", "nodomain", "",
		}
		for _, excluded := range [][]domain.DestinationGroup{
			{domain.DestinationGroupGmail},
			{domain.DestinationGroupMicrosoft, domain.DestinationGroupApple},
			{domain.DestinationGroupOther},
			{domain.DestinationGroupYahoo, domain.DestinationGroupOther},
		} {
			_, args := excludedGroupsFilter(excluded)
			var patterns []*regexp.Regexp
			for _, arg := range args {
				patterns = append(patterns, regexp.MustCompile(arg.(string)))
			}
			for _, email := range emails {
				// The recipient domain as recipientDomainSQL reads it.
				mailDomain := ""
				if match := regexp.MustCompile(`@([^@]*)$`).FindStringSubmatch(email); match != nil {
					mailDomain = match[1]
				}
				mailDomain = lower(mailDomain)

				matched := map[string]bool{}
				for i, pattern := range patterns {
					matched[argGroup(t, args[i])] = pattern.MatchString(mailDomain)
				}
				anyMatch := false
				for _, m := range matched {
					anyMatch = anyMatch || m
				}

				left := false
				for _, group := range excluded {
					if group == domain.DestinationGroupOther {
						left = left || !anyMatch
					} else {
						left = left || matched[string(group)]
					}
				}
				want := false
				for _, group := range excluded {
					want = want || domain.DestinationGroupOf(email) == group
				}
				assert.Equal(t, want, left, "%q with %v excluded", email, excluded)
			}
		}
	})
}

func lower(s string) string {
	out := []rune(s)
	for i, r := range out {
		if r >= 'A' && r <= 'Z' {
			out[i] = r + 32
		}
	}
	return string(out)
}

// argGroup names the group a bound pattern belongs to.
func argGroup(t *testing.T, arg interface{}) string {
	t.Helper()
	for _, group := range domain.DestinationGroups {
		if group != domain.DestinationGroupOther && domain.DestinationDomainPattern(group) == arg {
			return string(group)
		}
	}
	t.Fatalf("pattern %v belongs to no group", arg)
	return ""
}

func TestEmailQueueRepository_FetchPendingForIntegrationExcludingGroups(t *testing.T) {
	ctx := context.Background()
	gmail := domain.DestinationDomainPattern(domain.DestinationGroupGmail)

	t.Run("filters the integration's rows on the excluded groups in every eligibility branch", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		now := time.Now().UTC()
		payloadJSON, _ := json.Marshal(domain.EmailQueuePayload{FromAddress: "sender@example.com"})

		// The filter stands in each of the three branches and in the outer recheck, before the
		// eligibility conditions, so the walk of each index skips the excluded rows and the
		// limit counts the rows that are left. The branches lock as they read (SKIP LOCKED
		// above the sort, below the limit), so the walk passes the excluded rows' locked
		// neighbours too.
		filter := regexp.QuoteMeta(`integration_id = $1 AND NOT (COALESCE(lower(substring(btrim(contact_email) from '@([^@]*)$')), '') ~ $3)`)
		mock.ExpectQuery(`(?s)WITH due_pending AS \(\s*SELECT id FROM email_queue\s+WHERE \(` + filter + `\) AND \(status = 'pending'.*?FOR UPDATE SKIP LOCKED\s*\),\s*due_retry AS \(`+
			`\s*SELECT id FROM email_queue\s+WHERE \(` + filter + `\) AND \(status = 'failed'.*?FOR UPDATE SKIP LOCKED\s*\),\s*due_stuck AS \(`+
			`\s*SELECT id FROM email_queue\s+WHERE \(` + filter + `\) AND \(status = 'processing'.*?FOR UPDATE SKIP LOCKED\s*\)`+
			`\s*SELECT .+ FROM email_queue\s+WHERE id IN \(\s*SELECT id FROM due_pending\s+UNION ALL\s*SELECT id FROM due_retry\s+UNION ALL\s*SELECT id FROM due_stuck\s*\)`+
			`\s*AND \(` + filter + `\) AND .*LIMIT \$2\s*$`).
			WithArgs("integ-1", 7, gmail).
			WillReturnRows(sqlmock.NewRows(emailQueueRowColumns).AddRow(
				"entry-1", "pending", 1, "broadcast", "bcast-1", "integ-1", "smtp",
				"user@outlook.com", "msg-1", "tpl-1", payloadJSON, 0, 3,
				nil, nil, now, now, nil,
			))

		entries, err := repo.FetchPendingForIntegrationExcludingGroups(ctx, "workspace-123", "integ-1", 7,
			[]domain.DestinationGroup{domain.DestinationGroupGmail})

		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, "user@outlook.com", entries[0].ContactEmail)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("with nothing to leave out it is the plain fetch", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`SELECT .+ FROM email_queue WHERE id IN`).
			WithArgs("integ-1", 7).
			WillReturnRows(sqlmock.NewRows(emailQueueRowColumns))

		entries, err := repo.FetchPendingForIntegrationExcludingGroups(ctx, "workspace-123", "integ-1", 7, nil)

		require.NoError(t, err)
		assert.Empty(t, entries)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("wraps a query error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`SELECT .+ FROM email_queue WHERE id IN`).
			WithArgs("integ-1", 7, gmail).
			WillReturnError(errors.New("database error"))

		entries, err := repo.FetchPendingForIntegrationExcludingGroups(ctx, "workspace-123", "integ-1", 7,
			[]domain.DestinationGroup{domain.DestinationGroupGmail})

		assert.Nil(t, entries)
		assert.ErrorContains(t, err, "failed to query pending emails")
	})
}

func TestExcludedFilter(t *testing.T) {
	sender := senderDomainSQL
	gmail := domain.DestinationDomainPattern(domain.DestinationGroupGmail)

	t.Run("with no sender domains it is the groups' filter", func(t *testing.T) {
		filter, args := excludedFilter([]domain.DestinationGroup{domain.DestinationGroupGmail}, nil)
		groupFilter, groupArgs := excludedGroupsFilter([]domain.DestinationGroup{domain.DestinationGroupGmail})

		assert.Equal(t, groupFilter, filter)
		assert.Equal(t, groupArgs, args)
	})

	t.Run("the sender domains are one array, bound after the group patterns", func(t *testing.T) {
		filter, args := excludedFilter([]domain.DestinationGroup{domain.DestinationGroupGmail}, []string{"Spent.Example.com ", "b.example.com"})

		assert.Equal(t, `integration_id = $1 AND NOT (COALESCE(lower(substring(btrim(contact_email) from '@([^@]*)$')), '') ~ $3) AND `+sender+` <> ALL($4)`, filter)
		require.Len(t, args, 2)
		assert.Equal(t, gmail, args[0])
		assert.Equal(t, pq.Array([]string{"spent.example.com", "b.example.com"}), args[1], "trimmed and lower-cased, as the worker keys them")
	})

	t.Run("with no group left out the array is the first bound value", func(t *testing.T) {
		filter, args := excludedFilter(nil, []string{"spent.example.com"})

		assert.Equal(t, `integration_id = $1 AND `+sender+` <> ALL($3)`, filter)
		assert.Equal(t, []interface{}{pq.Array([]string{"spent.example.com"})}, args)
	})
}

func TestEmailQueueRepository_FetchPendingForIntegrationExcludingSenderDomains(t *testing.T) {
	ctx := context.Background()

	t.Run("filters the integration's rows on the excluded sender domains in every eligibility branch", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		now := time.Now().UTC()
		payloadJSON, _ := json.Marshal(domain.EmailQueuePayload{FromAddress: "news@live.example.com"})

		filter := regexp.QuoteMeta(`integration_id = $1 AND ` + senderDomainSQL + ` <> ALL($3)`)
		mock.ExpectQuery(`(?s)WITH due_pending AS \(\s*SELECT id FROM email_queue\s+WHERE \(` + filter + `\) AND \(status = 'pending'.*?FOR UPDATE SKIP LOCKED\s*\),\s*due_retry AS \(`+
			`\s*SELECT id FROM email_queue\s+WHERE \(` + filter + `\) AND \(status = 'failed'.*?FOR UPDATE SKIP LOCKED\s*\),\s*due_stuck AS \(`+
			`\s*SELECT id FROM email_queue\s+WHERE \(` + filter + `\) AND \(status = 'processing'.*?FOR UPDATE SKIP LOCKED\s*\)`+
			`\s*SELECT .+ FROM email_queue\s+WHERE id IN \(\s*SELECT id FROM due_pending\s+UNION ALL\s*SELECT id FROM due_retry\s+UNION ALL\s*SELECT id FROM due_stuck\s*\)`+
			`\s*AND \(` + filter + `\) AND .*LIMIT \$2\s*$`).
			WithArgs("integ-1", 7, pq.Array([]string{"spent.example.com"})).
			WillReturnRows(sqlmock.NewRows(emailQueueRowColumns).AddRow(
				"entry-1", "pending", 1, "broadcast", "bcast-1", "integ-1", "smtp",
				"user@outlook.com", "msg-1", "tpl-1", payloadJSON, 0, 3,
				nil, nil, now, now, nil,
			))

		entries, err := repo.FetchPendingForIntegrationExcludingSenderDomains(ctx, "workspace-123", "integ-1", 7, nil, []string{"spent.example.com"})

		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("with no sender domain to leave out it is the groups' fetch", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`SELECT .+ FROM email_queue WHERE id IN`).
			WithArgs("integ-1", 7).
			WillReturnRows(sqlmock.NewRows(emailQueueRowColumns))

		entries, err := repo.FetchPendingForIntegrationExcludingSenderDomains(ctx, "workspace-123", "integ-1", 7, nil, nil)

		require.NoError(t, err)
		assert.Empty(t, entries)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("wraps a query error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()
		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`SELECT .+ FROM email_queue WHERE id IN`).
			WillReturnError(errors.New("database error"))

		entries, err := repo.FetchPendingForIntegrationExcludingSenderDomains(ctx, "workspace-123", "integ-1", 7, nil, []string{"spent.example.com"})

		assert.Nil(t, entries)
		assert.ErrorContains(t, err, "failed to query pending emails")
	})
}
