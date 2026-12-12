package repository

// Real-PostgreSQL checks for the cancelling a release of held mail does first. They run
// only when NOTIFUSE_TEST_PG_DSN names a PostgreSQL server the test may create databases
// on, like the sender domain checks in sender_domain_pg_test.go, and each test makes its
// own database with the real workspace schema.
//
// What a mocked connection cannot show is what these pin: that the cancelling selects
// exactly the rows Ops' own script selects (the last of them runs that script, verbatim,
// on a copy of the same data and compares the numbers), that a cancelling that cannot get
// its rows fails the release and leaves the hold, and that two releases at once cancel once.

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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newCancelOnReleasePG creates a scratch database with the real workspace schema and
// returns a sender domain repository and an email queue repository wired to it.
func newCancelOnReleasePG(t *testing.T) (*SenderDomainRepository, *EmailQueueRepository, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("NOTIFUSE_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("NOTIFUSE_TEST_PG_DSN is not set; skipping the real-PostgreSQL check")
	}

	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })

	name := fmt.Sprintf("cancel_on_release_test_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE DATABASE " + name)
	require.NoError(t, err)

	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	parsed.Path = "/" + name
	db, err := sql.Open("postgres", parsed.String())
	require.NoError(t, err)
	// A blocked release and the adversary holding its rows each keep a connection.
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
	return NewSenderDomainRepository(workspaceRepo),
		NewEmailQueueRepository(workspaceRepo).(*EmailQueueRepository), db
}

// holdForRelease stores a sender domain held by a person, at a cap it can send under once
// released.
func holdForRelease(t *testing.T, db *sql.DB, name string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO sender_domains (domain, daily_cap, state, state_reason, state_since, state_by, updated_at, updated_by)
		VALUES ($1, 480, 'held_manual', 'held for the test', NOW(), 'test', NOW(), 'test')`, name)
	require.NoError(t, err, name)
}

// blockedContact stores a contact with the two flags the default rule reads. An empty
// flag is written as NULL, the shape a sync that never set it leaves behind.
func blockedContact(t *testing.T, db *sql.DB, email, selfExcluded, disabled string) {
	t.Helper()
	nullable := func(v string) interface{} {
		if v == "" {
			return nil
		}
		return v
	}
	_, err := db.Exec(`INSERT INTO contacts (email, custom_string_3, custom_string_5)
		VALUES ($1, $2, $3)`, email, nullable(selfExcluded), nullable(disabled))
	require.NoError(t, err)
}

// queuedMail stores one queue row, waiting (pending) unless another status is named, from
// the From address given.
func queuedMail(t *testing.T, db *sql.DB, id, from, to, status string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO email_queue (id, status, source_type, source_id, integration_id,
		provider_kind, contact_email, message_id, template_id, payload, max_attempts)
		VALUES ($1, $2, 'broadcast', 'bc-1', 'int-1', 'smtp', $3, $4, 'tpl-1',
			jsonb_build_object('from_address', $5::text, 'html_content', '<p>hi</p>'), 3)`,
		id, status, to, "msg-"+id, from)
	require.NoError(t, err)
}

// releaseHeld asks the repository for the release a person's button asks for.
func releaseHeld(ctx context.Context, repo *SenderDomainRepository, name string) (*domain.SenderDomain, domain.SenderDomainReleaseCounts, error) {
	state, reason := domain.SenderDomainStateActive, "the provider fixed it"
	before, after, counts, err := repo.Patch(ctx, "ws-cancel", &domain.UpdateSenderDomainRequest{
		Domain: name, State: &state, StateReason: &reason,
	}, domain.DefaultCancelOnReleaseRule(), time.Now().UTC(), "releaser")
	_ = before
	return after, counts, err
}

// The release itself: the queued emails of players the rule blocks are cancelled —
// self-excluded (custom_string_3) and disabled (custom_string_5) alike, in any case, on
// mixed-case addresses, across every domain's rows — while everyone else's wait on; a
// mid-send row is left alone and counted; the numbers answer what happened; and the worker
// never fetches what was cancelled.
func TestReleaseCancelsTheQueuedEmailsOfBlockedContacts(t *testing.T) {
	repo, queueRepo, db := newCancelOnReleasePG(t)
	ctx := context.Background()
	holdForRelease(t, db, "mail.example.com")

	blockedContact(t, db, "excluded@example.test", "true", "")
	blockedContact(t, db, "disabled@example.test", "", "TRUE")
	blockedContact(t, db, "Mixed@Example.test", "True", "")
	blockedContact(t, db, "clean@example.test", "", "")
	blockedContact(t, db, "emptyflag@example.test", "", "")
	blockedContact(t, db, "both@example.test", "true", "true")

	queuedMail(t, db, "q-excluded", "news@mail.example.com", "excluded@example.test", "pending")
	queuedMail(t, db, "q-disabled", "news@mail.example.com", "disabled@example.test", "pending")
	queuedMail(t, db, "q-mixed", "news@mail.example.com", "mixed@example.test", "failed")
	queuedMail(t, db, "q-clean", "news@mail.example.com", "clean@example.test", "pending")
	queuedMail(t, db, "q-empty", "news@mail.example.com", "emptyflag@example.test", "pending")
	queuedMail(t, db, "q-both", "news@mail.example.com", "both@example.test", "pending")
	// The whole queue is cancelled, not only the released domain's rows.
	queuedMail(t, db, "q-other-domain", "promo@shop.example.org", "excluded@example.test", "pending")
	// Mid-send when the release came: left alone, and the answer says so.
	queuedMail(t, db, "q-going-out", "news@mail.example.com", "excluded@example.test", "processing")

	after, counts, err := releaseHeld(ctx, repo, "mail.example.com")

	require.NoError(t, err)
	require.NotNil(t, after)
	assert.Equal(t, domain.SenderDomainStateActive, after.State)
	assert.Equal(t, domain.SenderDomainReleaseCounts{
		ReleasedWaiting:       2, // clean and emptyflag, this domain's, unblocked
		Cancelled:             5, // each row once, whatever it matched
		CancelledSelfExcluded: 4, // excluded, mixed (any case), both, and excluded's row of the other domain
		CancelledDisabled:     2, // disabled (TRUE), both
		AlreadyGoingOut:       1, // excluded's processing row
	}, counts, "numbers only: what may go, what was cancelled per check, what was mid-send")

	status := func(id string) (string, *string) {
		var state string
		var lastError *string
		require.NoError(t, db.QueryRow(`SELECT status, last_error FROM email_queue WHERE id = $1`, id).Scan(&state, &lastError))
		return state, lastError
	}
	for _, id := range []string{"q-excluded", "q-disabled", "q-mixed", "q-both", "q-other-domain"} {
		state, lastError := status(id)
		assert.Equal(t, "cancelled", state, id)
		require.NotNil(t, lastError, id)
		assert.Equal(t, domain.EmailQueueCancelExcludedReason, *lastError, id)
	}
	for _, id := range []string{"q-clean", "q-empty"} {
		state, lastError := status(id)
		assert.Equal(t, "pending", state, id)
		assert.Nil(t, lastError, id)
	}
	state, _ := status("q-going-out")
	assert.Equal(t, "processing", state, "a mid-send row is never touched")

	// The worker's fetch never returns what was cancelled: only the waiting, unblocked rows
	// of the integration are due.
	fetched, err := queueRepo.FetchPendingForIntegration(ctx, "ws-cancel", "int-1", 100)
	require.NoError(t, err)
	fetchedIDs := map[string]bool{}
	for _, entry := range fetched {
		fetchedIDs[entry.ID] = true
	}
	assert.True(t, fetchedIDs["q-clean"], "the released domain's waiting rows are due again")
	assert.False(t, fetchedIDs["q-excluded"], "a cancelled row is never fetched")
	assert.False(t, fetchedIDs["q-going-out"], "a mid-send row is not due")
}

// The numbers a release answers are the numbers Ops' own script reports on the same data:
// the script (scripts/server/cancel_excluded.sql, brg-crm #84, head 83a1516f) runs here
// verbatim, on a second database seeded the same way, and the two are compared.
func TestReleaseAnswersTheNumbersOfTheOpsCancelScript(t *testing.T) {
	seed := func(t *testing.T, db *sql.DB) {
		holdForRelease(t, db, "mail.example.com")
		blockedContact(t, db, "excluded@example.test", "true", "")
		blockedContact(t, db, "disabled@example.test", "", "true")
		blockedContact(t, db, "both@example.test", "true", "true")
		blockedContact(t, db, "clean@example.test", "", "")
		queuedMail(t, db, "o-1", "news@mail.example.com", "excluded@example.test", "pending")
		queuedMail(t, db, "o-2", "news@mail.example.com", "excluded@example.test", "failed")
		queuedMail(t, db, "o-3", "news@mail.example.com", "disabled@example.test", "pending")
		queuedMail(t, db, "o-4", "news@mail.example.com", "both@example.test", "pending")
		queuedMail(t, db, "o-5", "news@mail.example.com", "both@example.test", "processing")
		queuedMail(t, db, "o-6", "news@mail.example.com", "clean@example.test", "pending")
		queuedMail(t, db, "o-7", "promo@shop.example.org", "excluded@example.test", "pending")
	}

	releaseRepo, _, releaseDB := newCancelOnReleasePG(t)
	seed(t, releaseDB)
	_, releaseCounts, err := releaseHeld(context.Background(), releaseRepo, "mail.example.com")
	require.NoError(t, err)

	_, _, opsDB := newCancelOnReleasePG(t)
	seed(t, opsDB)
	opsCounts := runOpsCancelScript(t, opsDB)

	assert.Equal(t, opsCounts.selfExcluded, releaseCounts.CancelledSelfExcluded, "the self-excluded count is the script's")
	assert.Equal(t, opsCounts.disabled, releaseCounts.CancelledDisabled, "the disabled count is the script's")
	assert.Equal(t, opsCounts.cancelled, releaseCounts.Cancelled, "the total is the script's")
	assert.Equal(t, opsCounts.leftInQueue, releaseCounts.AlreadyGoingOut,
		"what the script leaves in the queue for flagged players is the mid-send rows the release counts")
	assert.LessOrEqual(t, releaseCounts.CancelledSelfExcluded+releaseCounts.CancelledDisabled, opsCounts.cancelled*2,
		"a row both flags block is counted by each side the same way: once per flag")
}

// opsCancelCounts is what the script's own selects answer.
type opsCancelCounts struct {
	cancelled    int64
	selfExcluded int64
	disabled     int64
	leftInQueue  int64
}

// runOpsCancelScript runs the script's statements as they are, in one transaction the way
// the script wraps them, and reads the counts its selects answer.
func runOpsCancelScript(t *testing.T, db *sql.DB) opsCancelCounts {
	t.Helper()
	tx, err := db.Begin()
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.Exec(`SET LOCAL lock_timeout='5s'`)
	require.NoError(t, err)
	// The script's temp table and update, verbatim.
	_, err = tx.Exec(`CREATE TEMP TABLE x ON COMMIT DROP AS select q.id,
		lower(coalesce(c.custom_string_3,''))='true' se, lower(coalesce(c.custom_string_5,''))='true' dis
		from email_queue q join contacts c on lower(c.email)=lower(q.contact_email)
		where q.status in ('pending','failed') and (lower(c.custom_string_3)='true' or lower(c.custom_string_5)='true') for update of q`)
	require.NoError(t, err)
	_, err = tx.Exec(`UPDATE email_queue q SET status='cancelled',
		last_error='player self-excluded or disabled after queueing', updated_at=now()
		FROM x WHERE q.id=x.id AND q.status IN ('pending','failed')`)
	require.NoError(t, err)
	var counts opsCancelCounts
	require.NoError(t, tx.QueryRow(`SELECT count(*), count(*) FILTER (WHERE se), count(*) FILTER (WHERE dis) FROM x`).
		Scan(&counts.cancelled, &counts.selfExcluded, &counts.disabled))
	require.NoError(t, tx.QueryRow(`SELECT count(*) FROM email_queue q
		JOIN contacts c ON lower(c.email)=lower(q.contact_email)
		WHERE q.status IN ('pending','failed','processing')
			AND (lower(c.custom_string_3)='true' OR lower(c.custom_string_5)='true')`).
		Scan(&counts.leftInQueue))
	require.NoError(t, tx.Commit())
	return counts
}

// A cap of 0 holds mail the way a hold does, and raising it is a release: the cancelling
// runs. Raising a cap that was never 0 is a pace change, not a release: nothing is cancelled.
func TestACapRaisedFromZeroIsAReleaseAndACapRaiseIsNot(t *testing.T) {
	repo, _, db := newCancelOnReleasePG(t)
	ctx := context.Background()

	_, err := db.Exec(`INSERT INTO sender_domains (domain, daily_cap, state, updated_at, updated_by)
		VALUES ('mail.example.com', 0, 'active', NOW(), 'test')`)
	require.NoError(t, err)
	blockedContact(t, db, "excluded@example.test", "true", "")
	queuedMail(t, db, "q-1", "news@mail.example.com", "excluded@example.test", "pending")

	cap := 200
	_, after, counts, err := repo.Patch(ctx, "ws-cancel", &domain.UpdateSenderDomainRequest{
		Domain: "mail.example.com", DailyCap: &cap,
	}, domain.DefaultCancelOnReleaseRule(), time.Now().UTC(), "controller")
	require.NoError(t, err)
	assert.Equal(t, 200, after.DailyCap)
	assert.EqualValues(t, 1, counts.CancelledSelfExcluded, "the cap raised from 0 let the waiting mail go, so the cancelling ran first")

	var status string
	require.NoError(t, db.QueryRow(`SELECT status FROM email_queue WHERE id = 'q-1'`).Scan(&status))
	assert.Equal(t, "cancelled", status)

	t.Run("a cap raised from 100 to 200 cancels nothing", func(t *testing.T) {
		cap := 200
		_, _, counts, err := repo.Patch(ctx, "ws-cancel", &domain.UpdateSenderDomainRequest{
			Domain: "mail.example.com", DailyCap: &cap,
		}, domain.DefaultCancelOnReleaseRule(), time.Now().UTC(), "controller")
		require.NoError(t, err)
		assert.Equal(t, domain.SenderDomainReleaseCounts{}, counts, "the mail could already go: no release, no numbers")
	})
}

// A preview answers a release's numbers and writes nothing: no row is cancelled, the hold
// stands, and a domain without a record is not created by the asking.
func TestAPreviewAnswersTheNumbersAndWritesNothing(t *testing.T) {
	repo, _, db := newCancelOnReleasePG(t)
	ctx := context.Background()
	holdForRelease(t, db, "mail.example.com")
	blockedContact(t, db, "excluded@example.test", "true", "")
	blockedContact(t, db, "clean@example.test", "", "")
	queuedMail(t, db, "q-excluded", "news@mail.example.com", "excluded@example.test", "pending")
	queuedMail(t, db, "q-clean", "news@mail.example.com", "clean@example.test", "pending")

	// No reason yet: the console asks for the numbers before the person has typed one.
	state := domain.SenderDomainStateActive
	before, previewed, previewCounts, err := repo.Patch(ctx, "ws-cancel", &domain.UpdateSenderDomainRequest{
		Domain: "mail.example.com", State: &state, Preview: true,
	}, domain.DefaultCancelOnReleaseRule(), time.Now().UTC(), "releaser")
	require.NoError(t, err)
	require.NotNil(t, before)
	assert.Equal(t, domain.SenderDomainStateActive, previewed.State, "the preview answers the record the request would make")

	var held string
	require.NoError(t, db.QueryRow(`SELECT state FROM sender_domains WHERE domain = 'mail.example.com'`).Scan(&held))
	assert.Equal(t, domain.SenderDomainStateHeldManual, held, "the hold stands after a preview")
	for _, id := range []string{"q-excluded", "q-clean"} {
		var status string
		require.NoError(t, db.QueryRow(`SELECT status FROM email_queue WHERE id = $1`, id).Scan(&status))
		assert.Equal(t, "pending", status, id)
	}

	// The release itself answers the same numbers the preview did.
	_, releaseCounts, err := releaseHeld(ctx, repo, "mail.example.com")
	require.NoError(t, err)
	assert.Equal(t, releaseCounts, previewCounts)

	t.Run("a preview of a domain with no record creates nothing", func(t *testing.T) {
		_, after, counts, err := repo.Patch(ctx, "ws-cancel", &domain.UpdateSenderDomainRequest{
			Domain: "fresh.example.com", Preview: true,
		}, domain.DefaultCancelOnReleaseRule(), time.Now().UTC(), "releaser")
		require.NoError(t, err)
		assert.Equal(t, domain.SenderDomainSeedDailyCap, after.DailyCap)
		assert.Equal(t, domain.SenderDomainReleaseCounts{}, counts, "a first record holds no mail: nothing to release")
		var records int
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM sender_domains WHERE domain = 'fresh.example.com'`).Scan(&records))
		assert.Zero(t, records, "the preview wrote no record")
	})
}

// A cancelling that cannot get its rows fails, and with it the release that asked for it:
// the hold stays as it was, the blocked mail stays queued as it was. The queue rows are
// locked by someone else, and the cancelling waits on them only as long as its lock
// timeout — the 5 seconds Ops' own script sets.
func TestACancellingThatCannotGetItsRowsFailsTheReleaseAndTheHoldStands(t *testing.T) {
	repo, _, db := newCancelOnReleasePG(t)
	ctx := context.Background()
	holdForRelease(t, db, "mail.example.com")
	blockedContact(t, db, "excluded@example.test", "true", "")
	queuedMail(t, db, "q-excluded", "news@mail.example.com", "excluded@example.test", "pending")

	adversary, err := db.Begin()
	require.NoError(t, err)
	_, err = adversary.Exec(`SELECT id FROM email_queue WHERE id = 'q-excluded' FOR UPDATE`)
	require.NoError(t, err)

	_, _, err = releaseHeld(ctx, repo, "mail.example.com")
	require.Error(t, err, "the cancelling could not lock its rows, so the release does not happen")
	assert.Contains(t, err.Error(), "cancel")

	require.NoError(t, adversary.Rollback())
	var state, status string
	require.NoError(t, db.QueryRow(`SELECT state FROM sender_domains WHERE domain = 'mail.example.com'`).Scan(&state))
	assert.Equal(t, domain.SenderDomainStateHeldManual, state, "the hold stands")
	require.NoError(t, db.QueryRow(`SELECT status FROM email_queue WHERE id = 'q-excluded'`).Scan(&status))
	assert.Equal(t, "pending", status, "nothing was cancelled by a release that did not happen")

	// With the rows free, the same release goes through.
	_, counts, err := releaseHeld(ctx, repo, "mail.example.com")
	require.NoError(t, err)
	assert.EqualValues(t, 1, counts.CancelledSelfExcluded)
}

// Two releases at once: the sender domain's row lock makes the second a write of a record
// that is already active, so the cancelling runs once and the second release answers
// zeroes for it.
func TestTwoReleasesAtOnceCancelOnce(t *testing.T) {
	repo, _, db := newCancelOnReleasePG(t)
	ctx := context.Background()
	holdForRelease(t, db, "mail.example.com")
	blockedContact(t, db, "excluded@example.test", "true", "")
	blockedContact(t, db, "disabled@example.test", "", "true")
	queuedMail(t, db, "q-1", "news@mail.example.com", "excluded@example.test", "pending")
	queuedMail(t, db, "q-2", "news@mail.example.com", "disabled@example.test", "pending")

	var wg sync.WaitGroup
	counts := make([]domain.SenderDomainReleaseCounts, 2)
	errs := make([]error, 2)
	for i := range counts {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, counts[i], errs[i] = releaseHeld(ctx, repo, "mail.example.com")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		require.NoError(t, err, "release %d", i)
	}
	cancelled := counts[0].CancelledSelfExcluded + counts[0].CancelledDisabled +
		counts[1].CancelledSelfExcluded + counts[1].CancelledDisabled
	assert.EqualValues(t, 2, cancelled, "the two blocked rows were cancelled once between them, not once per release")
	for i, count := range counts {
		assert.LessOrEqual(t, count.CancelledSelfExcluded+count.CancelledDisabled, int64(2), "release %d cancelled no row twice", i)
	}
	var cancelledRows, waiting int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM email_queue WHERE status = 'cancelled'`).Scan(&cancelledRows))
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM email_queue WHERE status = 'pending'`).Scan(&waiting))
	assert.Zero(t, waiting)
	assert.EqualValues(t, 2, cancelledRows)
}
