package repository

// Real-PostgreSQL checks for the sender domain repository. They run only when
// NOTIFUSE_TEST_PG_DSN names a PostgreSQL server the test may create databases on (for example
// postgres://postgres@localhost:5432/postgres?sslmode=disable) and are skipped otherwise, so the
// default test run stays hermetic. Each test makes its own database, builds the real workspace
// schema in it with database.InitializeWorkspaceDatabase, and drops it afterwards.
//
// What a mocked connection cannot show is what these pin: that PostgreSQL reads a From address's
// domain the way the worker does, that the day's seed counts the places the throttle held, and
// that writers of different fields of one domain both land.

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const senderDomainPGWorkspace = "ws-sender-domains"

// newSenderDomainPG creates a scratch database with the real workspace schema and returns a
// sender domain repository wired to it.
func newSenderDomainPG(t *testing.T) (*SenderDomainRepository, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("NOTIFUSE_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("NOTIFUSE_TEST_PG_DSN is not set; skipping the real-PostgreSQL check")
	}

	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })

	name := fmt.Sprintf("sender_domain_test_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE DATABASE " + name)
	require.NoError(t, err)

	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	parsed.Path = "/" + name
	db, err := sql.Open("postgres", parsed.String())
	require.NoError(t, err)
	// Concurrent writers each hold a connection while they wait for the row's lock.
	db.SetMaxOpenConns(16)
	t.Cleanup(func() {
		_ = db.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)")
	})
	require.NoError(t, database.InitializeWorkspaceDatabase(db))

	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), gomock.Any()).Return(db, nil).AnyTimes()
	return NewSenderDomainRepository(workspaceRepo), db
}

// insertSentMessage writes one message_history row from the From address given. broadcast and
// transactional name the source the row records; a row with neither is a direct send.
func insertSentMessage(t *testing.T, db *sql.DB, from string, sentAt time.Time, broadcast, automation, transactional string, failed bool) {
	t.Helper()
	nullable := func(v string) interface{} {
		if v == "" {
			return nil
		}
		return v
	}
	var failedAt interface{}
	if failed {
		failedAt = sentAt
	}
	_, err := db.Exec(`
		INSERT INTO message_history (id, contact_email, broadcast_id, automation_id, transactional_notification_id,
			template_id, template_version, channel, message_data, channel_options, sent_at, failed_at)
		VALUES ($1, 'r@example.net', $2, $3, $4, 'tpl', 1, 'email', '{}'::jsonb, jsonb_build_object('from_address', $5::text), $6, $7)`,
		uuid.New().String(), nullable(broadcast), nullable(automation), nullable(transactional), from, sentAt, failedAt)
	require.NoError(t, err)
}

// The domain of a From address is read by one rule: after the LAST "@", lower-cased, with the
// padding trimmed. The worker applies it in Go to charge a send; the queue fetch, the page's
// counts and the restart's seed apply it in SQL. Read at the second "@" (split_part(.., '@', 2)),
// an address with a quoted local part holding an "@" gave the SQL a different domain than the one
// the worker charged: the restart counted the send under no domain, and the page showed none.
func TestSenderDomainOfSQLReadsTheAddressAsTheWorkerDoes(t *testing.T) {
	_, db := newSenderDomainPG(t)

	addresses := []string{
		"news@mail.example.com",
		"News@Mail.Example.COM",
		`"a@b"@quoted.example.com`,
		`"a@b@c"@Quoted.Example.com`,
		"a@b@chained.example.com",
		" \t padded@mail.example.com \r\n",
		`"a@b"@quoted.example.com `,
		"@bare.example.com",
		"nodomain",
		"trailing@",
		"trailing@ ",
		"",
		"   ",
	}
	for _, address := range addresses {
		var fromSQL string
		require.NoError(t, db.QueryRow(`SELECT `+senderDomainOfSQL("$1::text"), address).Scan(&fromSQL))
		assert.Equal(t, domain.SenderDomainOfEmail(address), fromSQL, "the address %q", address)
	}

	t.Run("a null address is no domain, as an empty one is", func(t *testing.T) {
		var fromSQL string
		require.NoError(t, db.QueryRow(`SELECT `+senderDomainOfSQL("NULL::text")).Scan(&fromSQL))
		assert.Equal(t, "", fromSQL)
	})
}

// The page's counts and the restart's seed read a domain's rows by the same rule: a quoted local
// part with an "@" is a send of the domain after the last one.
func TestSenderDomainReadsOfMessageHistoryAgreeOnTheDomainOfAQuotedAddress(t *testing.T) {
	repo, db := newSenderDomainPG(t)
	ctx := context.Background()
	now := time.Now().UTC()
	hour := now.Add(-time.Hour)

	insertSentMessage(t, db, "news@quoted.example.com", hour, "b1", "", "", false)
	insertSentMessage(t, db, `"a@b"@Quoted.Example.com`, hour, "b1", "", "", false)
	insertSentMessage(t, db, `"a@b"@other.example.org`, hour, "b1", "", "", false)

	stats, err := repo.StatsSince(ctx, senderDomainPGWorkspace, now.Add(-24*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 2, stats["quoted.example.com"].Sent, "the quoted address is a send of the domain after its last at-sign")
	assert.Equal(t, 1, stats["other.example.org"].Sent)
	assert.Len(t, stats, 2, `no domain read at the second at-sign (b" or the like)`)

	times, err := repo.SendTimesSince(ctx, senderDomainPGWorkspace, []string{"quoted.example.com"}, now.Add(-24*time.Hour))
	require.NoError(t, err)
	assert.Len(t, times["quoted.example.com"].ByGroup[domain.DestinationGroupOther], 2, "the restart counts what the page counts, and what the worker charged")
}

// What the day's seed counts after a restart: the places the throttle held, which are the
// messages of the queue, one for each, dated by their first attempt (by the send that went out, for
// a message that failed and was sent again). See SendTimesSince for where that differs from every
// attempt the throttle charged.
func TestSenderDomainSendTimesSinceCountsTheQueuesMessagesOnly(t *testing.T) {
	repo, db := newSenderDomainPG(t)
	ctx := context.Background()
	now := time.Now().UTC()
	since := now.Add(-24 * time.Hour)

	// Counted: a broadcast's, an automation's, and a queue message that failed (its attempt
	// reached the provider, which is what the throttle charged).
	insertSentMessage(t, db, "news@mail.example.com", now.Add(-1*time.Hour), "b1", "", "", false)
	insertSentMessage(t, db, "news@mail.example.com", now.Add(-2*time.Hour), "", "a1", "", false)
	insertSentMessage(t, db, "News@Mail.Example.com", now.Add(-3*time.Hour), "b2", "", "", true)
	// Not counted: a transactional send from the same domain and a direct send with no source
	// (neither went through the queue's throttle), another domain's, and one older than the day.
	insertSentMessage(t, db, "news@mail.example.com", now.Add(-4*time.Hour), "", "", "welcome", false)
	insertSentMessage(t, db, "news@mail.example.com", now.Add(-5*time.Hour), "", "", "", false)
	insertSentMessage(t, db, "news@other.example.org", now.Add(-1*time.Hour), "b1", "", "", false)
	insertSentMessage(t, db, "news@mail.example.com", now.Add(-30*time.Hour), "b1", "", "", false)

	times, err := repo.SendTimesSince(ctx, senderDomainPGWorkspace, []string{"mail.example.com", " Other.Example.org "}, since)

	require.NoError(t, err)
	// Every message went to the same recipient, so one group, the group the day's sends
	// are grouped by.
	require.Len(t, times["mail.example.com"].ByGroup, 1, "one group: the messages' own group is the reading DestinationGroupOf makes")
	day := times["mail.example.com"].ByGroup[domain.DestinationGroupOther]
	require.Len(t, day, 3, "the three queue messages of the day")
	assert.True(t, sortedAscending(day), "oldest first")
	require.Len(t, times["other.example.org"].ByGroup[domain.DestinationGroupOther], 1)

	// The page, by contrast, counts every email of the domain that went out, whatever sent it: the
	// one that failed is not among them.
	stats, err := repo.StatsSince(ctx, senderDomainPGWorkspace, since)
	require.NoError(t, err)
	assert.Equal(t, 4, stats["mail.example.com"].Sent)
}

func sortedAscending(times []time.Time) bool {
	for i := 1; i < len(times); i++ {
		if times[i].Before(times[i-1]) {
			return false
		}
	}
	return true
}

// Writers of different fields of one domain both land. The warm-up controller writes the cap and
// the day each morning, the domain check writes the blocklist verdict, a person edits the hold
// and the reason, all through the one route and at any moment. A write that read the record,
// merged in the application and wrote the whole row back put the other writers' fields back to
// their old values (the controller's morning cap lost to a person's hold, the verdict to a cap),
// and logged an audit "before" that was not what the write replaced.
func TestSenderDomainPatchOfDifferentFieldsAllLand(t *testing.T) {
	repo, db := newSenderDomainPG(t)
	ctx := context.Background()
	_, err := db.Exec(`INSERT INTO sender_domains (domain, daily_cap, updated_at, updated_by) VALUES ('mail.example.com', 480, NOW(), 'migration')`)
	require.NoError(t, err)

	day := func(v int) *int { return &v }
	text := func(v string) *string { return &v }
	flag := func(v bool) *bool { return &v }

	const rounds = 40
	for round := 1; round <= rounds; round++ {
		now := time.Now().UTC()
		requests := []domain.UpdateSenderDomainRequest{
			{DailyCap: day(1000 + round)},
			{WarmupDay: day(round)},
			{WarmupStatus: text([]string{"warming", "held"}[round%2])},
			{WarmupGatesEnabled: flag(round%2 == 0)},
			{WarmupHold: flag(round%2 == 1)},
			{LastReason: text(fmt.Sprintf("round %d", round))},
			{BlocklistStatus: text([]string{"clear", "listed"}[round%2])},
		}
		var wg sync.WaitGroup
		errs := make([]error, len(requests))
		for i := range requests {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				requests[i].Domain = "mail.example.com"
				_, _, _, errs[i] = repo.Patch(ctx, senderDomainPGWorkspace, &requests[i], domain.DefaultCancelOnReleaseRule(), now, fmt.Sprintf("writer-%d", i))
			}(i)
		}
		wg.Wait()
		for i, err := range errs {
			require.NoError(t, err, "writer %d of round %d", i, round)
		}

		record, err := repo.Get(ctx, senderDomainPGWorkspace, "mail.example.com")
		require.NoError(t, err)
		require.NotNil(t, record)
		require.Equal(t, 1000+round, record.DailyCap, "round %d: the cap", round)
		require.NotNil(t, record.WarmupDay)
		require.Equal(t, round, *record.WarmupDay, "round %d: the day", round)
		require.NotNil(t, record.WarmupStatus)
		require.Equal(t, []string{"warming", "held"}[round%2], *record.WarmupStatus, "round %d: the status", round)
		require.NotNil(t, record.WarmupGatesEnabled)
		require.Equal(t, round%2 == 0, *record.WarmupGatesEnabled, "round %d: the gates", round)
		require.NotNil(t, record.WarmupHold)
		require.Equal(t, round%2 == 1, *record.WarmupHold, "round %d: the hold", round)
		require.NotNil(t, record.LastReason)
		require.Equal(t, fmt.Sprintf("round %d", round), *record.LastReason, "round %d: the reason", round)
		require.NotNil(t, record.BlocklistStatus)
		require.Equal(t, []string{"clear", "listed"}[round%2], *record.BlocklistStatus, "round %d: the verdict", round)
	}
}

// The audit logs the pair the transaction saw: concurrent writers of the SAME field each find
// what the one before them committed, so the "before" values chain from the first to the last
// with none repeated or skipped.
func TestSenderDomainPatchAuditsTheCommittedBeforeOfEachWriter(t *testing.T) {
	repo, db := newSenderDomainPG(t)
	ctx := context.Background()
	_, err := db.Exec(`INSERT INTO sender_domains (domain, daily_cap, updated_at, updated_by) VALUES ('mail.example.com', 0, NOW(), 'migration')`)
	require.NoError(t, err)

	const writers = 24
	type pair struct{ before, after int }
	pairs := make([]pair, writers)
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			cap := i + 1
			before, after, _, err := repo.Patch(ctx, senderDomainPGWorkspace,
				&domain.UpdateSenderDomainRequest{Domain: "mail.example.com", DailyCap: &cap},
				domain.DefaultCancelOnReleaseRule(), time.Now().UTC(), "w")
			if assert.NoError(t, err) {
				pairs[i] = pair{before.DailyCap, after.DailyCap}
			}
		}(i)
	}
	wg.Wait()

	// Each cap was written once; each writer's before is the cap another writer's after left
	// (0 for the first), so the befores are all different and every after but the last is one.
	afters := map[int]bool{0: true}
	befores := map[int]int{}
	for _, p := range pairs {
		afters[p.after] = true
		befores[p.before]++
	}
	for before, n := range befores {
		assert.Equal(t, 1, n, "the before %d was found by one writer only", before)
		assert.True(t, afters[before], "the before %d is something a writer committed", before)
	}
	assert.Len(t, befores, writers)
}

// A domain with no record is created by the first write, once, however many arrive together; the
// one that created it finds no record before, the others find the record the first committed.
func TestSenderDomainPatchCreatesTheRecordOnce(t *testing.T) {
	repo, db := newSenderDomainPG(t)
	ctx := context.Background()

	const writers = 12
	creators := make(chan struct{}, writers)
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			hold := i%2 == 0
			before, after, _, err := repo.Patch(ctx, senderDomainPGWorkspace,
				&domain.UpdateSenderDomainRequest{Domain: "new.example.com", WarmupHold: &hold},
				domain.DefaultCancelOnReleaseRule(), time.Now().UTC(), "w")
			if !assert.NoError(t, err) {
				return
			}
			assert.Equal(t, 480, after.DailyCap, "the seed cap, never an empty or zero one")
			if before == nil {
				creators <- struct{}{}
			}
		}(i)
	}
	wg.Wait()
	close(creators)

	assert.Len(t, creators, 1, "exactly one write found no record before it")
	var count int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM sender_domains WHERE domain = 'new.example.com'`).Scan(&count))
	assert.Equal(t, 1, count)
}

// A request the record refuses leaves nothing behind, not even the row the write created for it.
func TestSenderDomainPatchRefusedLeavesNothingBehind(t *testing.T) {
	repo, db := newSenderDomainPG(t)
	ctx := context.Background()
	over, status, target := 9096, "warming", 9095

	_, _, _, err := repo.Patch(ctx, senderDomainPGWorkspace, &domain.UpdateSenderDomainRequest{
		Domain: "fresh.example.com", DailyCap: &over, WarmupStatus: &status, WarmupTargetCap: &target,
	}, domain.DefaultCancelOnReleaseRule(), time.Now().UTC(), "w")

	var validation domain.ValidationError
	require.ErrorAs(t, err, &validation)
	var count int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM sender_domains`).Scan(&count))
	assert.Zero(t, count, "the refused request's row was rolled back")

	t.Run("and a record that is there is left as it was", func(t *testing.T) {
		_, err := db.Exec(`INSERT INTO sender_domains (domain, daily_cap, warmup_status, updated_at, updated_by) VALUES ('mail.example.com', 1200, 'warming', NOW(), 'controller')`)
		require.NoError(t, err)

		_, _, _, err = repo.Patch(ctx, senderDomainPGWorkspace, &domain.UpdateSenderDomainRequest{
			Domain: "mail.example.com", DailyCap: &over, WarmupTargetCap: &target,
		}, domain.DefaultCancelOnReleaseRule(), time.Now().UTC(), "w")

		require.ErrorAs(t, err, &validation)
		record, err := repo.Get(ctx, senderDomainPGWorkspace, "mail.example.com")
		require.NoError(t, err)
		assert.Equal(t, 1200, record.DailyCap)
		assert.Equal(t, "controller", record.UpdatedBy)
	})
}

// A message that failed and is sent again is a place the throttle holds on the day of the send that
// went out, and the restart's seed counts it there: the history row is dated at that send (the
// upsert moves sent_at over a failed row, and the worker marks the row just before the provider
// call), not at the attempt that failed days before. A message sent for the first time, or that
// failed and was never sent again, keeps the date of its first attempt.
func TestSenderDomainSendTimesSinceCountsAReSentMessageOnItsReSendDay(t *testing.T) {
	repo, db := newSenderDomainPG(t)
	ctx := context.Background()
	now := time.Now().UTC()
	since := now.Add(-24 * time.Hour)

	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), gomock.Any()).Return(db, nil).AnyTimes()
	history := NewMessageHistoryRepository(workspaceRepo)

	write := func(id string, at time.Time, failure string) {
		broadcast := "b1"
		message := &domain.MessageHistory{
			ID: id, ContactEmail: "r@example.net", BroadcastID: &broadcast, TemplateID: "tpl", TemplateVersion: 1, Channel: "email",
			ChannelOptions: &domain.ChannelOptions{FromAddress: "news@mail.example.com"},
			SentAt:         at, CreatedAt: at, UpdatedAt: at,
		}
		if failure != "" {
			message.FailedAt = &at
			message.StatusInfo = &failure
		}
		require.NoError(t, history.Upsert(ctx, senderDomainPGWorkspace, "secret", message))
	}
	counted := func() int {
		times, err := repo.SendTimesSince(ctx, senderDomainPGWorkspace, []string{"mail.example.com"}, since)
		require.NoError(t, err)
		day := times["mail.example.com"].ByGroup[domain.DestinationGroupOther]
		return len(day)
	}

	// Failed three days ago: not on today's day
	write("resent", now.Add(-72*time.Hour), "535 refused")
	write("never-resent", now.Add(-72*time.Hour), "535 refused")
	write("first-send", now.Add(-time.Hour), "")
	assert.Equal(t, 1, counted(), "a failure of three days ago is not on today's day")

	// Sent again through the upsert: the send that went out is today's
	write("resent", now.Add(-time.Minute), "")
	assert.Equal(t, 2, counted(), "the re-sent message is on its re-send day")

	// Sent again through the mark the worker writes first, and the send's own write after it
	write("marked", now.Add(-72*time.Hour), "535 refused")
	resent, err := history.BeginResend(ctx, senderDomainPGWorkspace, "marked", now.Add(-30*time.Second), &domain.ChannelOptions{FromAddress: "news@mail.example.com"})
	require.NoError(t, err)
	require.True(t, resent)
	assert.Equal(t, 3, counted(), "marked as sent again, it is on the day of the mark")
	write("marked", now.Add(-20*time.Second), "")
	assert.Equal(t, 3, counted(), "and the write after the send does not count it twice or move it out of the day")
}

// The provider shares of a record: a write that names them stores the object and the read
// answers it, a write that names null stores NULL and the read answers none, and a write
// that leaves the field out keeps whatever is there. One domain, three writes, one read
// after each.
func TestSenderDomainPatchOfProviderShares(t *testing.T) {
	repo, db := newSenderDomainPG(t)
	ctx := context.Background()
	_, err := db.Exec(`INSERT INTO sender_domains (domain, daily_cap, updated_at, updated_by) VALUES ('warm.example.com', 480, NOW(), 'migration')`)
	require.NoError(t, err)

	named := domain.UpdateSenderDomainRequest{Domain: "warm.example.com"}
	named.ProviderShares = domain.SettableProviderShares{Named: true,
		Shares: map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 40, domain.DestinationGroupGmail: 0}}
	_, after, _, err := repo.Patch(ctx, senderDomainPGWorkspace, &named, domain.DefaultCancelOnReleaseRule(), time.Now().UTC(), "user-1")
	require.NoError(t, err)
	require.NotNil(t, after)
	assert.Equal(t, map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 40, domain.DestinationGroupGmail: 0}, after.ProviderShares,
		"the object named is stored, 0 like any other share")
	var stored []byte
	require.NoError(t, db.QueryRow(`SELECT provider_shares FROM sender_domains WHERE domain = 'warm.example.com'`).Scan(&stored))
	assert.JSONEq(t, `{"microsoft": 40, "gmail": 0}`, string(stored), "stored as the object, group names as keys")

	reset := domain.UpdateSenderDomainRequest{Domain: "warm.example.com"}
	reset.ProviderShares = domain.SettableProviderShares{Named: true}
	_, after, _, err = repo.Patch(ctx, senderDomainPGWorkspace, &reset, domain.DefaultCancelOnReleaseRule(), time.Now().UTC(), "user-1")
	require.NoError(t, err)
	require.NotNil(t, after)
	assert.Nil(t, after.ProviderShares, "null is stored: every group takes the integration's own ratio again")
	require.NoError(t, db.QueryRow(`SELECT provider_shares FROM sender_domains WHERE domain = 'warm.example.com'`).Scan(&stored))
	assert.Nil(t, stored, "the column itself is NULL")

	cap976 := 976
	absent := domain.UpdateSenderDomainRequest{Domain: "warm.example.com", DailyCap: &cap976}
	_, after, _, err = repo.Patch(ctx, senderDomainPGWorkspace, &absent, domain.DefaultCancelOnReleaseRule(), time.Now().UTC(), "user-1")
	require.NoError(t, err)
	require.NotNil(t, after)
	assert.Nil(t, after.ProviderShares, "a field left out changes nothing")
}

// The domain's own share of first emails to people without a good check round-trips through
// the column: left out is unchanged, 0 and 100 are written, null goes back to the default (NULL).
func TestSenderDomainUncheckedSharePctRoundTrip(t *testing.T) {
	repo, db := newSenderDomainPG(t)
	ctx := context.Background()
	now := time.Now().UTC()
	pct := func(n int) *int { return &n }
	patch := func(share domain.SettableUncheckedSharePct, cap *int) *domain.SenderDomain {
		t.Helper()
		_, record, _, err := repo.Patch(ctx, senderDomainPGWorkspace, &domain.UpdateSenderDomainRequest{WorkspaceID: senderDomainPGWorkspace,
			Domain: "mail.example.com", UncheckedSharePct: share, DailyCap: cap, ByAPIKey: true}, domain.DefaultCancelOnReleaseRule(), now, "test")
		require.NoError(t, err)
		return record
	}
	stored := func() (value sql.NullInt64) {
		require.NoError(t, db.QueryRow(`SELECT unchecked_share_pct FROM sender_domains WHERE domain = 'mail.example.com'`).Scan(&value))
		return value
	}
	cap := 500

	patch(domain.SettableUncheckedSharePct{}, &cap)
	assert.False(t, stored().Valid, "a new record has no share of its own: the default")

	record := patch(domain.SettableUncheckedSharePct{Named: true, Pct: pct(0)}, nil)
	assert.EqualValues(t, 0, stored().Int64)
	require.True(t, stored().Valid, "0 is a share of its own")
	require.NotNil(t, record.UncheckedSharePct)

	patch(domain.SettableUncheckedSharePct{Named: true, Pct: pct(100)}, nil)
	assert.EqualValues(t, 100, stored().Int64)

	cap = 600
	patch(domain.SettableUncheckedSharePct{}, &cap)
	assert.EqualValues(t, 100, stored().Int64, "left out: unchanged")

	patch(domain.SettableUncheckedSharePct{Named: true}, nil)
	assert.False(t, stored().Valid, "null: back to the default")

	got, err := repo.Get(ctx, senderDomainPGWorkspace, "mail.example.com")
	require.NoError(t, err)
	assert.Nil(t, got.UncheckedSharePct)
}

// What the restart seeds the unchecked class from, and what the page shows of it, in one read each.
func TestSenderDomainUncheckedShareCountsAndSeed(t *testing.T) {
	repo, db := newSenderDomainPG(t)
	ctx := context.Background()
	now := time.Now().UTC()
	insert := func(from string, sentAt time.Time, unchecked interface{}) {
		t.Helper()
		options := `{"from_address":"` + from + `"}`
		if unchecked != nil {
			options = fmt.Sprintf(`{"from_address":"%s","unchecked_first":%v}`, from, unchecked)
		}
		_, err := db.Exec(`
			INSERT INTO message_history (id, contact_email, broadcast_id, template_id, template_version, channel, message_data, channel_options, sent_at)
			VALUES ($1, 'r@example.net', 'b1', 'tpl', 1, 'email', '{}'::jsonb, $2::jsonb, $3)`, uuid.New().String(), options, sentAt)
		require.NoError(t, err)
	}
	insert("news@mail.example.com", now.Add(-1*time.Hour), true)
	insert("news@mail.example.com", now.Add(-2*time.Hour), true)
	insert("news@mail.example.com", now.Add(-3*time.Hour), false)
	insert("news@mail.example.com", now.Add(-4*time.Hour), nil)
	insert("news@mail.example.com", now.Add(-30*time.Hour), true)
	insert("news@other.example.org", now.Add(-1*time.Hour), nil)
	for i, status := range []string{"pending", "pending", "failed", "processing"} {
		var retry interface{}
		if status == "failed" {
			retry = now.Add(time.Hour)
		}
		_, err := db.Exec(`
			INSERT INTO email_queue (id, status, priority, source_type, source_id, integration_id, provider_kind, contact_email, message_id, template_id,
				payload, unchecked_first, attempts, max_attempts, next_retry_at, created_at, updated_at)
			VALUES ($1, $2, 5, 'broadcast', 'b1', 'intg', 'smtp', $3, $1, 'tpl', '{"from_address":"news@mail.example.com"}'::jsonb, $4, 0, 3, $5, NOW(), NOW())`,
			fmt.Sprintf("q-%d", i), status, fmt.Sprintf("p%d@example.net", i), i != 1, retry)
		require.NoError(t, err)
	}

	sends, err := repo.SendTimesSince(ctx, senderDomainPGWorkspace, []string{"mail.example.com"}, now.Add(-24*time.Hour))
	require.NoError(t, err)
	assert.Len(t, sends["mail.example.com"].ByGroup[domain.DestinationGroupOther], 4, "every send of the day is in its group")
	assert.Len(t, sends["mail.example.com"].UncheckedFirst, 2, "the ones written as unchecked first, counted again")
	assert.True(t, sortedAscending(sends["mail.example.com"].UncheckedFirst))

	counts, err := repo.UncheckedShareCounts(ctx, senderDomainPGWorkspace, now.Add(-24*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, domain.UncheckedShareCounts{Sent24h: 4, Unchecked24h: 2, Waiting: 2}, counts["mail.example.com"],
		"the waiting are the marked rows that are pending or failed with a retry to come: one pending, one failed")
	assert.Equal(t, domain.UncheckedShareCounts{Sent24h: 1}, counts["other.example.org"])
}
