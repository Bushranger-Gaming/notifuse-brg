package repository

// The mark of the unchecked share against a real PostgreSQL: the SQL that writes it
// (markUncheckedFirst, one query for a batch), the one that turns it off (RefreshUncheckedFirst) and
// the read of the last look (UncheckedFirstFacts) against the one definition,
// domain.IsUncheckedFirst, for every combination of check, delivery, integration that reports no
// results and left-out category.

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

type ufCheck struct {
	name    string
	contact bool
	status  string
	reason  string
}

var ufChecks = []ufCheck{
	{"no contact", false, "", ""},
	{"unchecked", true, "unchecked", ""},
	{"risky", true, "risky", "role"},
	{"invalid", true, "invalid", "mailbox_missing"},
	{"valid", true, "valid", ""},
	{"valid, accepts every address", true, "valid", "accepts_all"},
	{"valid, catch_all", true, "valid", "catch_all"},
}

type ufHistory struct {
	name        string
	integration string
	age         time.Duration
	delivered   bool
	failed      bool
	bounced     bool
	none        bool
}

const (
	ufPostal = "postal-1"
	ufSES    = "ses-1"
)

var ufHistories = []ufHistory{
	{name: "nothing sent", none: true},
	{name: "delivered", integration: ufSES, age: time.Hour, delivered: true},
	{name: "delivered through Postal, 5 days ago", integration: ufPostal, age: 5 * 24 * time.Hour, delivered: true},
	{name: "Postal, 4 days, nothing wrong", integration: ufPostal, age: 4 * 24 * time.Hour},
	{name: "Postal, 2 days", integration: ufPostal, age: 2 * 24 * time.Hour},
	{name: "Postal, 4 days, failed", integration: ufPostal, age: 4 * 24 * time.Hour, failed: true},
	{name: "Postal, 4 days, bounced", integration: ufPostal, age: 4 * 24 * time.Hour, bounced: true},
	{name: "a reporting integration, 4 days, no delivery", integration: ufSES, age: 4 * 24 * time.Hour},
	{name: "no integration named, 4 days", integration: "", age: 4 * 24 * time.Hour},
}

func ufInsertHistory(t *testing.T, db *sql.DB, id, email string, h ufHistory, now time.Time) {
	t.Helper()
	sent := now.Add(-h.age)
	options := `{"from_address":"news@example.com"}`
	if h.integration != "" {
		options = fmt.Sprintf(`{"from_address":"news@example.com","integration_id":%q}`, h.integration)
	}
	var delivered, failed, bounced interface{}
	if h.delivered {
		delivered = sent.Add(time.Minute)
	}
	if h.failed {
		failed = sent
	}
	if h.bounced {
		bounced = sent.Add(time.Minute)
	}
	_, err := db.Exec(`
		INSERT INTO message_history (id, contact_email, template_id, template_version, channel, message_data, channel_options,
			sent_at, delivered_at, failed_at, bounced_at)
		VALUES ($1, $2, 'tpl', 1, 'email', '{}'::jsonb, $3::jsonb, $4, $5, $6, $7)`,
		id, email, options, sent, delivered, failed, bounced)
	require.NoError(t, err)
}

func ufInsertContact(t *testing.T, db *sql.DB, email string, c ufCheck) {
	t.Helper()
	if !c.contact {
		return
	}
	_, err := db.Exec(`INSERT INTO contacts (email, email_check_status, email_check_reason) VALUES ($1, $2, NULLIF($3, ''))`, email, c.status, c.reason)
	require.NoError(t, err)
}

// ufWitnesses make Postal an integration that reports no results (it sent of late and nothing
// was reported delivered) and the other one a reporting integration (one delivery).
func ufWitnesses(t *testing.T, db *sql.DB, now time.Time) {
	t.Helper()
	ufInsertHistory(t, db, "witness-postal", "witness-1@example.test", ufHistory{integration: ufPostal, age: time.Hour}, now)
	ufInsertHistory(t, db, "witness-ses", "witness-2@example.test", ufHistory{integration: ufSES, age: time.Hour, delivered: true}, now)
}

type ufCase struct {
	email   string
	check   ufCheck
	history ufHistory
	leftOut bool
}

func ufCases(t *testing.T, db *sql.DB, now time.Time) []ufCase {
	t.Helper()
	var cases []ufCase
	for ci, check := range ufChecks {
		for hi, history := range ufHistories {
			for _, leftOut := range []bool{false, true} {
				email := fmt.Sprintf("c%d-h%d-%t@example.test", ci, hi, leftOut)
				ufInsertContact(t, db, email, check)
				if !history.none {
					ufInsertHistory(t, db, "mh-"+email, email, history, now)
				}
				cases = append(cases, ufCase{email, check, history, leftOut})
			}
		}
	}
	return cases
}

func (c ufCase) expected(now time.Time) bool {
	var sends []domain.PriorSend
	if !c.history.none {
		sent := now.Add(-c.history.age)
		send := domain.PriorSend{SentAt: sent, Silent: c.history.integration == ufPostal}
		if c.history.delivered {
			at := sent.Add(time.Minute)
			send.DeliveredAt = &at
		}
		if c.history.failed {
			send.FailedAt = &sent
		}
		if c.history.bounced {
			at := sent.Add(time.Minute)
			send.BouncedAt = &at
		}
		sends = append(sends, send)
	}
	return domain.IsUncheckedFirst(domain.EmailCheck{Status: c.check.status, Reason: c.check.reason}, domain.HasDelivery(sends, now), c.leftOut)
}

// The query that writes the mark says what the function says, for every combination of check,
// delivery, Postal and left-out category, in one batch.
func TestMarkUncheckedFirst_SaysWhatTheDefinitionSays(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)
	now := time.Now().UTC()
	ufWitnesses(t, db, now)
	cases := ufCases(t, db, now)

	entries := make([]*domain.EmailQueueEntry, len(cases))
	for i, c := range cases {
		entries[i] = &domain.EmailQueueEntry{ID: fmt.Sprintf("q-%03d", i), SourceType: domain.EmailQueueSourceBroadcast, SourceID: "b",
			IntegrationID: "intg-1", ProviderKind: domain.EmailProviderKindSMTP, ContactEmail: c.email, MessageID: fmt.Sprintf("m-%03d", i),
			TemplateID: "tpl", AskUncheckedFirst: !c.leftOut, Payload: domain.EmailQueuePayload{FromAddress: "news@example.com"}}
	}
	require.NoError(t, repo.Enqueue(context.Background(), "ws", entries))

	marked, notMarked := 0, 0
	for i, c := range cases {
		want := c.expected(now)
		assert.Equal(t, want, entries[i].UncheckedFirst, "entry: check %q, history %q, left out %t", c.check.name, c.history.name, c.leftOut)
		var stored bool
		require.NoError(t, db.QueryRow(`SELECT unchecked_first FROM email_queue WHERE id = $1`, entries[i].ID).Scan(&stored))
		assert.Equal(t, want, stored, "column: check %q, history %q, left out %t", c.check.name, c.history.name, c.leftOut)
		if want {
			marked++
		} else {
			notMarked++
		}
	}
	assert.Greater(t, marked, 0)
	assert.Greater(t, notMarked, 0)
}

// An entry that does not ask for the mark is written false, and a batch with none asking runs
// no query for it.
func TestMarkUncheckedFirst_AnEntryThatDoesNotAskIsNotMarked(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)
	entry := &domain.EmailQueueEntry{ID: "q-1", SourceType: domain.EmailQueueSourceBroadcast, SourceID: "b", IntegrationID: "intg-1",
		ProviderKind: domain.EmailProviderKindSMTP, ContactEmail: "nobody@example.test", MessageID: "m-1", TemplateID: "tpl"}
	require.NoError(t, repo.Enqueue(context.Background(), "ws", []*domain.EmailQueueEntry{entry}))
	var stored bool
	require.NoError(t, db.QueryRow(`SELECT unchecked_first FROM email_queue WHERE id = 'q-1'`).Scan(&stored))
	assert.False(t, stored)
}

// Two emails to the one address in a batch, one of a flow whose category is left out and one of a broadcast:
// the first is not marked and the second is.
func TestMarkUncheckedFirst_TheSameAddressInTwoKindsOfEmail(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)
	entry := func(id string, ask bool) *domain.EmailQueueEntry {
		return &domain.EmailQueueEntry{ID: id, SourceType: domain.EmailQueueSourceBroadcast, SourceID: "b", IntegrationID: "intg-1",
			ProviderKind: domain.EmailProviderKindSMTP, ContactEmail: "same@example.test", MessageID: "m-" + id, TemplateID: "tpl", AskUncheckedFirst: ask}
	}
	require.NoError(t, repo.Enqueue(context.Background(), "ws", []*domain.EmailQueueEntry{entry("left-out", false), entry("counted", true)}))
	marks := map[string]bool{}
	rows, err := db.Query(`SELECT id, unchecked_first FROM email_queue`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var id string
		var mark bool
		require.NoError(t, rows.Scan(&id, &mark))
		marks[id] = mark
	}
	assert.Equal(t, map[string]bool{"left-out": false, "counted": true}, marks)
}

// refreshAll runs the refresh batch by batch to its end, as the worker does.
func refreshAll(repo *EmailQueueRepository, workspaceID string, skipCategories []string, batch int) (int64, error) {
	var total int64
	after := ""
	for {
		changed, last, err := repo.RefreshUncheckedFirst(context.Background(), workspaceID, skipCategories, after, batch)
		if err != nil {
			return total, err
		}
		total += changed
		if last == "" {
			return total, nil
		}
		after = last
	}
}

// A batch looks at so many marked rows and no more, in the order of their ids, and says where the next
// one goes on; what it turned off stays off whatever happens to the next.
func TestRefreshUncheckedFirst_GoesOnBatchByBatch(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)
	ctx := context.Background()
	var entries []*domain.EmailQueueEntry
	for i := 1; i <= 5; i++ {
		id := fmt.Sprintf("q-%d", i)
		entries = append(entries, &domain.EmailQueueEntry{ID: id, SourceType: domain.EmailQueueSourceBroadcast, SourceID: "b", IntegrationID: "intg-1",
			ProviderKind: domain.EmailProviderKindSMTP, ContactEmail: id + "@example.test", MessageID: "m-" + id, TemplateID: "tpl", AskUncheckedFirst: true})
	}
	require.NoError(t, repo.Enqueue(ctx, "ws", entries))
	for _, id := range []string{"q-2", "q-3", "q-5"} {
		ufInsertContact(t, db, id+"@example.test", ufChecks[4])
	}

	for _, want := range []struct {
		after   string
		changed int64
		last    string
	}{{"", 1, "q-2"}, {"q-2", 1, "q-4"}, {"q-4", 1, ""}, {"", 0, "q-4"}, {"q-4", 0, ""}} {
		changed, last, err := repo.RefreshUncheckedFirst(ctx, "ws", nil, want.after, 2)
		require.NoError(t, err)
		assert.Equal(t, want.changed, changed, "after %q", want.after)
		assert.Equal(t, want.last, last, "after %q", want.after)
	}

	// One that is cut off says to go on from where it began.
	cut, cancel := context.WithCancel(ctx)
	cancel()
	_, last, err := repo.RefreshUncheckedFirst(cut, "ws", nil, "q-1", 2)
	require.Error(t, err)
	assert.Equal(t, "q-1", last)
}

// The refresh turns a mark that is no longer true off and never turns one on: a good
// check that comes in after the queueing, or a delivery, frees the row; a check gone bad does not mark it.
func TestRefreshUncheckedFirst_OnlyTurnsTrueIntoFalse(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)
	ctx := context.Background()
	now := time.Now().UTC()
	ufWitnesses(t, db, now)

	emails := []string{"stays@example.test", "checked@example.test", "delivered@example.test", "postal@example.test", "wasgood@example.test"}
	ufInsertContact(t, db, "wasgood@example.test", ufChecks[4])
	var entries []*domain.EmailQueueEntry
	for i, email := range emails {
		entries = append(entries, &domain.EmailQueueEntry{ID: fmt.Sprintf("q-%d", i), SourceType: domain.EmailQueueSourceBroadcast, SourceID: "b",
			IntegrationID: "intg-1", ProviderKind: domain.EmailProviderKindSMTP, ContactEmail: email, MessageID: fmt.Sprintf("m-%d", i),
			TemplateID: "tpl", AskUncheckedFirst: true})
	}
	require.NoError(t, repo.Enqueue(ctx, "ws", entries))
	marks := func() map[string]bool {
		out := map[string]bool{}
		rows, err := db.Query(`SELECT contact_email, unchecked_first FROM email_queue`)
		require.NoError(t, err)
		defer rows.Close()
		for rows.Next() {
			var email string
			var mark bool
			require.NoError(t, rows.Scan(&email, &mark))
			out[email] = mark
		}
		return out
	}
	assert.Equal(t, map[string]bool{"stays@example.test": true, "checked@example.test": true, "delivered@example.test": true,
		"postal@example.test": true, "wasgood@example.test": false}, marks())

	// Nothing changed: nothing is touched.
	changed, err := refreshAll(repo, "ws", nil, 2)
	require.NoError(t, err)
	assert.EqualValues(t, 0, changed)

	ufInsertContact(t, db, "checked@example.test", ufChecks[4])
	ufInsertHistory(t, db, "mh-delivered", "delivered@example.test", ufHistory{integration: ufSES, age: time.Hour, delivered: true}, now)
	ufInsertHistory(t, db, "mh-postal", "postal@example.test", ufHistory{integration: ufPostal, age: 4 * 24 * time.Hour}, now)
	// A good check that turns bad does not mark the row that was not marked.
	_, err = db.Exec(`UPDATE contacts SET email_check_status = 'invalid' WHERE email = 'wasgood@example.test'`)
	require.NoError(t, err)

	changed, err = refreshAll(repo, "ws", nil, 2)
	require.NoError(t, err)
	assert.EqualValues(t, 3, changed)
	assert.Equal(t, map[string]bool{"stays@example.test": true, "checked@example.test": false, "delivered@example.test": false,
		"postal@example.test": false, "wasgood@example.test": false}, marks(), "false never turns into true")
}

// A row somebody else has locked doesn't hold the refresh up: it is passed over and the others are
// done, at once; the next refresh takes it. And a flow whose category was added to the left-out ones
// after its emails were queued gets them freed.
func TestRefreshUncheckedFirst_WaitsForNobodyAndFreesLeftOutFlows(t *testing.T) {
	refreshBesideSomebodysLock(t) // how long it took is ..._Timing's (the cost-tests switch)
}

// The time of the refresh beside the lock: it is done inside 3 seconds, so it did not wait for the lock. It measures wall-clock time, so it runs only with
// the cost-tests switch; that the locked row is passed over and the others are done is asserted without the clock above.
func TestRefreshUncheckedFirst_WaitsForNobodyAndFreesLeftOutFlows_Timing(t *testing.T) {
	requireCostTests(t)
	took := refreshBesideSomebodysLock(t)
	t.Logf("the refresh beside a row somebody else has locked took %s (bound: under 3s)", took)
	assert.Less(t, took, 3*time.Second, "it waits for nobody's lock")
}

// refreshBesideSomebodysLock runs the refresh while a transaction of somebody else holds a row of the queue locked, and answers how long the first refresh took.
func refreshBesideSomebodysLock(t *testing.T) time.Duration {
	t.Helper()
	repo, db := newEmailQueueFetchPG(t)
	ctx := context.Background()
	_, err := db.Exec(`INSERT INTO automations (id, workspace_id, name, status, category, trigger_config, root_node_id, created_at, updated_at)
		SELECT v.id, 'ws', v.id, 'live', v.category, '{}'::jsonb, 'n', NOW(), NOW() FROM (VALUES ('hello', ' WELCOME '), ('cold', 'Cold')) AS v(id, category)`)
	require.NoError(t, err)
	var entries []*domain.EmailQueueEntry
	for _, id := range []string{"hello", "cold", "locked", "free"} {
		source, kind := id, domain.EmailQueueSourceAutomation
		if id == "locked" || id == "free" {
			source, kind = "b", domain.EmailQueueSourceBroadcast
		}
		entries = append(entries, &domain.EmailQueueEntry{ID: id, SourceType: kind, SourceID: source, IntegrationID: "intg-1",
			ProviderKind: domain.EmailProviderKindSMTP, ContactEmail: id + "@example.test", MessageID: "m-" + id, TemplateID: "tpl", AskUncheckedFirst: true})
	}
	require.NoError(t, repo.Enqueue(ctx, "ws", entries))
	marked := func() (ids []string) {
		rows, err := db.Query(`SELECT id FROM email_queue WHERE unchecked_first ORDER BY id`)
		require.NoError(t, err)
		defer rows.Close()
		for rows.Next() {
			var id string
			require.NoError(t, rows.Scan(&id))
			ids = append(ids, id)
		}
		return ids
	}
	require.Equal(t, []string{"cold", "free", "hello", "locked"}, marked())
	ufInsertContact(t, db, "locked@example.test", ufChecks[4])
	ufInsertContact(t, db, "free@example.test", ufChecks[4])

	somebody, err := db.Begin()
	require.NoError(t, err)
	_, err = somebody.Exec(`UPDATE email_queue SET updated_at = NOW() WHERE id = 'locked'`)
	require.NoError(t, err)
	began := time.Now()
	changed, err := refreshAll(repo, "ws", []string{"Welcome"}, 2)
	took := time.Since(began)
	require.NoError(t, err)
	assert.EqualValues(t, 2, changed)
	assert.Equal(t, []string{"cold", "locked"}, marked())

	require.NoError(t, somebody.Rollback())
	changed, err = refreshAll(repo, "ws", []string{"Welcome"}, 2)
	require.NoError(t, err)
	assert.EqualValues(t, 1, changed)
	assert.Equal(t, []string{"cold"}, marked())
	return took
}

// The last look reads the check and the history, and the function decides: the same answer as
// the one that marked, for every combination.
func TestUncheckedFirstFacts_FeedTheDefinition(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)
	now := time.Now().UTC()
	ufWitnesses(t, db, now)
	for _, c := range ufCases(t, db, now) {
		if c.leftOut {
			continue
		}
		check, sends, err := repo.UncheckedFirstFacts(context.Background(), "ws", c.email)
		require.NoError(t, err)
		got := domain.IsUncheckedFirst(check, domain.HasDelivery(sends, time.Now().UTC()), false)
		assert.Equal(t, c.expected(now), got, "check %q, history %q", c.check.name, c.history.name)
	}
}

func TestClearUncheckedFirst(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)
	entry := &domain.EmailQueueEntry{ID: "q-1", SourceType: domain.EmailQueueSourceBroadcast, SourceID: "b", IntegrationID: "intg-1",
		ProviderKind: domain.EmailProviderKindSMTP, ContactEmail: "x@example.test", MessageID: "m-1", TemplateID: "tpl", AskUncheckedFirst: true}
	require.NoError(t, repo.Enqueue(context.Background(), "ws", []*domain.EmailQueueEntry{entry}))
	require.True(t, entry.UncheckedFirst)
	require.NoError(t, repo.ClearUncheckedFirst(context.Background(), "ws", "q-1"))
	var stored bool
	require.NoError(t, db.QueryRow(`SELECT unchecked_first FROM email_queue WHERE id = 'q-1'`).Scan(&stored))
	assert.False(t, stored)
}
