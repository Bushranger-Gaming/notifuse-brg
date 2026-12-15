package repository

// Real-PostgreSQL checks for the queue's own column of the mail domain of a row's From
// address (schema.EmailQueueSenderDomainColumn): that the generated column says the same
// as the reading every other place uses (senderDomainOfSQL, pinned in its turn to
// domain.SenderDomainOfEmail) over the odd addresses that tell readings apart; that the
// writers as v57 wrote them — an INSERT of its own columns, an UPDATE that changes the
// payload, one that does not — still work with the column there; and that a
// fetch over a backlog held by a domain's own night pause gives the domain that is not held
// (with the cost-tests switch, over a backlog the size of a real one, and in milliseconds instead
// of computing the domain over 10 kB of payload for every waiting row).

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedFromAddressRow inserts one due pending broadcast row whose payload carries the From
// address given: a string for an address, JSON null for nil, and no from_address key at all
// for the missing marker.
func seedFromAddressRow(t *testing.T, db *sql.DB, integrationID, id string, fromAddress interface{}) {
	t.Helper()
	payload := "{}"
	switch address := fromAddress.(type) {
	case string:
		encoded, err := json.Marshal(address)
		require.NoError(t, err)
		payload = `{"from_address": ` + string(encoded) + `}`
	case nil:
		payload = `{"from_address": null}`
	}
	_, err := db.Exec(`
		INSERT INTO email_queue
		(id, status, priority, source_type, source_id, integration_id, provider_kind,
		 contact_email, message_id, template_id, payload, attempts, max_attempts, created_at, updated_at)
		VALUES ($1, 'pending', $2, 'broadcast', 'source-1', $3, 'smtp',
		        'contact-' || $5 || '@example.com', $5, 'template-1', $4::jsonb, 0, 3, NOW(), NOW())
	`, id, domain.EmailQueuePriorityMarketing, integrationID, payload, id)
	require.NoError(t, err)
}

// The stored column says the same as the reading over the payload, and both say what the
// worker counts a send under (domain.SenderDomainOfEmail), over the odd addresses that
// tell readings apart: a display name, capitals and padding, no "@", two "@" (one of them
// inside a quoted local part, which is why the LAST one is the one that counts), an empty
// address, a JSON null and a payload without the key at all.
func TestEmailQueueSenderDomainColumn_SaysWhatTheReadingsSay(t *testing.T) {
	_, db := newEmailQueueFetchPG(t)

	addresses := []interface{}{
		"News Display <news@b.example.com>",
		"  NEWS@EXAMPLE.COM  ",
		"foo",
		"a@b@example.com",
		`"a@b"@example.com`,
		"",
		nil,
		missing,
	}
	for i, from := range addresses {
		seedFromAddressRow(t, db, "intg-1", fmt.Sprintf("row-%02d", i), from)
	}

	rows, err := db.Query(`
		SELECT id, payload->>'from_address', sender_domain,
		       ` + senderDomainOfSQL("payload->>'from_address'") + `
		FROM email_queue ORDER BY id`)
	require.NoError(t, err)
	defer rows.Close()
	read := 0
	for rows.Next() {
		var id string
		var payloadFrom, column, computed sql.NullString
		require.NoError(t, rows.Scan(&id, &payloadFrom, &column, &computed))
		goReading := domain.SenderDomainOfEmail(payloadFrom.String)
		require.True(t, column.Valid && computed.Valid, "%s: no reading may lose the domain to a NULL", id)
		assert.Equal(t, computed.String, column.String, "%s: the column says what the reading over the payload says", id)
		assert.Equal(t, goReading, column.String, "%s: the column says what the worker counts a send under", id)
		read++
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, len(addresses), read)
}

// missing is the marker of a payload with no from_address key at all.
var missing = struct{ missing bool }{true}

// The writers as v57 wrote them still work with the column there: an INSERT names its
// own columns and the generation fills the domain; an UPDATE that changes the payload —
// the move to the integration that owns the sender, which jsonb_sets the payload — makes
// the generation recompute the domain of the From the row now carries; an UPDATE that
// touches nothing of the payload leaves the column as it is.
func TestEmailQueueSenderDomainColumn_V57WritersStillWork(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)
	ctx := context.Background()

	entries := []*domain.EmailQueueEntry{{
		ID: "writer-1", Status: domain.EmailQueueStatusPending, SourceType: domain.EmailQueueSourceBroadcast,
		SourceID: "source-1", IntegrationID: "intg-1", ProviderKind: domain.EmailProviderKindSMTP,
		ContactEmail: "contact@example.com", MessageID: "msg-1", TemplateID: "tpl-1",
		Payload: domain.EmailQueuePayload{FromAddress: "news@first.example.com"}, MaxAttempts: 3,
	}}
	require.NoError(t, repo.Enqueue(ctx, emailQueueFetchPGWorkspace, entries))

	var stored string
	require.NoError(t, db.QueryRow(`SELECT sender_domain FROM email_queue WHERE id = 'writer-1'`).Scan(&stored))
	assert.Equal(t, "first.example.com", stored, "the INSERT leaves the domain to the generation")

	// The payload change a move makes: a From the row did not carry when it was queued.
	_, err := db.Exec(`UPDATE email_queue
		SET payload = payload || jsonb_build_object('from_address', 'news@second.example.com')
		WHERE id = 'writer-1'`)
	require.NoError(t, err)
	require.NoError(t, db.QueryRow(`SELECT sender_domain FROM email_queue WHERE id = 'writer-1'`).Scan(&stored))
	assert.Equal(t, "second.example.com", stored, "an UPDATE that changes the payload makes the generation recompute")

	// A failure's UPDATE touches neither, and the column is still the row's own.
	_, err = db.Exec(`UPDATE email_queue SET last_error = 'x' WHERE id = 'writer-1'`)
	require.NoError(t, err)
	require.NoError(t, db.QueryRow(`SELECT sender_domain FROM email_queue WHERE id = 'writer-1'`).Scan(&stored))
	assert.Equal(t, "second.example.com", stored)
}

// The fetch over a backlog the size of a real one — 60,000 waiting rows of 10 kB, all but
// 100 held by a sender domain whose own night-pause rule pauses it — reads its batch from
// the column, not the payload: no row's 10 kB is detoasted for the WHERE. It seeds 60,000
// rows and measures wall-clock time, so it runs only with the cost-tests switch (and
// NOTIFUSE_TEST_PG_DSN); that the held rows stay held and the others go is asserted by
// TestEmailQueueSenderDomainColumn_AHeldBacklogFetchesFromTheColumn_Correct, over 600 held rows.
func TestEmailQueueSenderDomainColumn_AHeldBacklogFetchesFromTheColumn(t *testing.T) {
	requireCostTests(t)
	cold, warm := heldBacklogFetch(t, 60000)
	t.Logf("the fetch of 100 rows out of 60,000 held: %s cold, %s warm (bound of the warm one: under 100ms)", cold, warm)
	assert.Less(t, warm, 100*time.Millisecond, "the fetch holds the batch out of the row itself, not the payload: it reads in milliseconds")
}

// The same backlog with 600 held rows instead of 60,000: the fetch gives the 100 rows of the domain that is not held, twice, and none of the held domain's. No clock.
func TestEmailQueueSenderDomainColumn_AHeldBacklogFetchesFromTheColumn_Correct(t *testing.T) {
	heldBacklogFetch(t, 600)
}

// heldBacklogFetch seeds the rows of a paused sender domain (held) and 100 rows of a domain that is never paused, fetches the batch twice, asserts what it holds, and
// answers how long the first (cold) and the second (warm) fetch took.
func heldBacklogFetch(t *testing.T, held int) (cold, warm time.Duration) {
	t.Helper()
	repo, db := newEmailQueueFetchPG(t)
	const integrationID = "intg-held"
	ctx := context.Background()

	// The rows of 10 kB from the paused domain, then 100 rows of the same size from a
	// domain whose own rule never pauses it.
	seed := func(from, prefix string, n int) {
		_, err := db.Exec(`
			INSERT INTO email_queue
			(id, status, priority, source_type, source_id, integration_id, provider_kind,
			 contact_email, message_id, template_id, payload, attempts, max_attempts, created_at, updated_at)
			SELECT $3 || '-' || g, 'pending', $2, 'broadcast', 'source-1', $1, 'smtp',
			       'contact-' || g || '@example.com', 'msg-' || $3 || '-' || g, 'template-1',
			       jsonb_build_object('from_address', $4::text, 'html', repeat('x', 10000)), 0, 3,
			       NOW() - make_interval(secs => g), NOW()
			FROM generate_series(1, $5) g
		`, integrationID, domain.EmailQueuePriorityMarketing, prefix, from, n)
		require.NoError(t, err)
	}
	seed("news@paused.example.com", "paused", held)
	seed("news@never.example.com", "never", 100)
	_, err := db.Exec(`ANALYZE email_queue`)
	require.NoError(t, err)

	// The paused domain's own rule holds its rows: its own hours, in force now. The
	// never domain's own rule lets its rows go.
	filter := &domain.NightPauseFetchFilter{
		DomainsOwn:    []string{"paused.example.com", "never.example.com"},
		DomainsPaused: []string{"paused.example.com"},
	}

	entries, cold := timedFetch(t, repo, ctx, integrationID, filter)
	require.Len(t, entries, 100, "the held domain's rows stay held, the never domain's go")
	for _, entry := range entries {
		assert.Equal(t, "news@never.example.com", entry.Payload.FromAddress)
	}

	entries, warm = timedFetch(t, repo, ctx, integrationID, filter)
	require.Len(t, entries, 100)
	return cold, warm
}

// timedFetch runs the held-backlog fetch once and answers its rows and how long it took.
func timedFetch(t *testing.T, repo *EmailQueueRepository, ctx context.Context, integrationID string, night *domain.NightPauseFetchFilter) ([]*domain.EmailQueueEntry, time.Duration) {
	t.Helper()
	started := time.Now()
	entries, err := repo.FetchPendingForIntegrationWithNightPause(ctx, emailQueueFetchPGWorkspace, integrationID, 100, nil, nil, nil, night)
	require.NoError(t, err)
	return entries, time.Since(started)
}

// The way back to v57: the statements v57 ran on email_queue, word for word, still run with the
// column there. The INSERT names its fifteen columns and no more; the UPDATEs name the columns they
// set. The statements of the repository that move a row (the claim, the settle, the retry) are run
// too, since they are the UPDATEs a v57 build ran.
func TestEmailQueueSenderDomainColumn_V57StatementsRunAsTheyWere(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)
	ctx := context.Background()

	const v57Insert = `
		INSERT INTO email_queue
		(id, status, priority, source_type, source_id, integration_id, provider_kind,
		 contact_email, message_id, template_id, payload, attempts, max_attempts, created_at, updated_at)
		VALUES ($1, 'pending', 100, 'broadcast', 'b1', 'intg-1', 'smtp',
		        'to@example.com', $1, 'tpl', $2::jsonb, 0, 3, NOW(), NOW())`
	_, err := db.Exec(v57Insert, "v57-1", `{"from_address": "News@Old.Example.com"}`)
	require.NoError(t, err, "a v57 INSERT, with no sender_domain in it")
	_, err = db.Exec(v57Insert, "v57-2", `{}`)
	require.NoError(t, err, "and one whose payload has no From")

	const v57Update = `UPDATE email_queue SET status = 'processing', attempts = attempts + 1, updated_at = NOW() WHERE id = $1`
	_, err = db.Exec(v57Update, "v57-1")
	require.NoError(t, err, "a v57 UPDATE of the row's state")

	var one, none string
	require.NoError(t, db.QueryRow(`SELECT sender_domain FROM email_queue WHERE id = 'v57-1'`).Scan(&one))
	require.NoError(t, db.QueryRow(`SELECT sender_domain FROM email_queue WHERE id = 'v57-2'`).Scan(&none))
	assert.Equal(t, "old.example.com", one)
	assert.Equal(t, "", none)

	// The repository's own moves of a row.
	require.NoError(t, repo.MarkAsFailed(ctx, emailQueueFetchPGWorkspace, "v57-1", "boom", nil))
	require.NoError(t, repo.MarkAsProcessing(ctx, emailQueueFetchPGWorkspace, "v57-2", "intg-1"))
	require.NoError(t, repo.MarkAsSent(ctx, emailQueueFetchPGWorkspace, "v57-2"))
	require.NoError(t, db.QueryRow(`SELECT sender_domain FROM email_queue WHERE id = 'v57-1'`).Scan(&one))
	assert.Equal(t, "old.example.com", one, "a settle does not touch the domain")

	// The column cannot be written by hand, in either direction: the generation is the only writer.
	_, err = db.Exec(`UPDATE email_queue SET sender_domain = 'x' WHERE id = 'v57-1'`)
	require.Error(t, err)
}
