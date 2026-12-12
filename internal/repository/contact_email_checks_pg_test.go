package repository

// Real-PostgreSQL checks of contacts.setEmailChecks: which result stays, and that writing one starts nothing.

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

// storedCheck is the four email_check columns of a contact.
type storedCheck struct {
	Status, Reason, Source string
	At                     time.Time
}

func readCheck(t *testing.T, db *sql.DB, email string) storedCheck {
	t.Helper()
	var got storedCheck
	var reason, source sql.NullString
	var at sql.NullTime
	require.NoError(t, db.QueryRow(`SELECT email_check_status, email_check_reason, email_check_source, email_check_at FROM contacts WHERE email = $1`, email).
		Scan(&got.Status, &reason, &source, &at))
	got.Reason, got.Source, got.At = reason.String, source.String, at.Time.UTC()
	return got
}

func TestSetEmailChecksStartsNothing(t *testing.T) {
	senders, db := newSenderDomainPG(t)
	repo := NewContactRepository(senders.workspaceRepo)
	ctx := context.Background()
	const people = 25
	_, err := db.Exec(`INSERT INTO contacts (email, first_name, updated_at) SELECT 'p' || g || '@example.com', 'Old', '2026-01-01' FROM generate_series(1, $1) g`, people)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO webhook_subscriptions (id, name, url, secret, settings, enabled) VALUES ('w1', 'all', 'https://example.com', 's',
		'{"event_types": ["contact.created", "contact.updated", "contact.deleted"]}', true)`)
	require.NoError(t, err)

	// Creating them queued them for their segments: emptied, so that anything in it later is from the write under test.
	_, err = db.Exec(`DELETE FROM contact_segment_queue`)
	require.NoError(t, err)

	// What a write can start: the timeline (flows are compiled against its inserts, and its trigger queues the segments),
	// the webhook deliveries and the queue of the segments.
	started := func() map[string]int {
		counts := map[string]int{}
		for _, table := range []string{"contact_timeline", "webhook_deliveries", "contact_segment_queue"} {
			var n int
			require.NoError(t, db.QueryRow(`SELECT count(*) FROM `+table).Scan(&n))
			counts[table] = n
		}
		return counts
	}
	rest := func() string {
		var sum string
		require.NoError(t, db.QueryRow(`SELECT md5(string_agg((to_jsonb(c) - 'email_check_status' - 'email_check_reason' - 'email_check_source' - 'email_check_at')::text, '' ORDER BY email)) FROM contacts c`).Scan(&sum))
		return sum
	}

	at := time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC)
	checks := make([]domain.EmailCheckWrite, 0, people+1)
	for i := 1; i <= people; i++ {
		check := domain.EmailCheckWrite{Email: fmt.Sprintf("p%d@example.com", i), Status: "valid", Source: domain.EmailCheckSourceSMTPProbe, At: at}
		if i%5 == 0 {
			check.Status, check.Reason = "invalid", "mailbox_missing"
		}
		checks = append(checks, check)
	}
	checks = append(checks, domain.EmailCheckWrite{Email: "nobody@example.com", Status: "valid", Source: domain.EmailCheckSourceSMTPProbe, At: at})

	before, fieldsBefore := started(), rest()
	result, err := repo.SetEmailChecks(ctx, "ws1", checks)
	require.NoError(t, err)
	assert.Equal(t, &domain.SetEmailChecksResult{Checks: people + 1, Updated: people, Unknown: 1}, result)
	assert.Equal(t, before, started(), "no timeline entry, no webhook delivery, nothing queued for the segments")
	assert.Equal(t, fieldsBefore, rest(), "every other column of every contact is as it was, updated_at and db_updated_at included")
	assert.Equal(t, storedCheck{"valid", "", "smtp_probe", at}, readCheck(t, db, "p1@example.com"))
	assert.Equal(t, storedCheck{"invalid", "mailbox_missing", "smtp_probe", at}, readCheck(t, db, "p5@example.com"))
	var contacts int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM contacts`).Scan(&contacts))
	assert.Equal(t, people, contacts, "an address that is no contact does not become one")

	// The same counters do move for a change of the contact itself, so the checks above can see what they look for.
	_, err = db.Exec(`UPDATE contacts SET first_name = 'New' WHERE email = 'p1@example.com'`)
	require.NoError(t, err)
	after := started()
	for table, n := range before {
		assert.Greater(t, after[table], n, table)
	}
}

func TestSetEmailChecksKeepsTheNewestResult(t *testing.T) {
	senders, db := newSenderDomainPG(t)
	repo := NewContactRepository(senders.workspaceRepo)
	ctx := context.Background()
	old, now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)

	for i, c := range []struct {
		what   string
		stored storedCheck // a zero date is a contact never checked
		sent   domain.EmailCheckWrite
		taken  bool
	}{
		{"a contact never checked", storedCheck{Status: "unchecked"}, domain.EmailCheckWrite{Status: "valid", At: old}, true},
		{"a newer result replaces an older one", storedCheck{"valid", "", "smtp_probe", old}, domain.EmailCheckWrite{Status: "invalid", Reason: "mailbox_missing", At: now}, true},
		{"also the other way round", storedCheck{"invalid", "mailbox_missing", "smtp_probe", old}, domain.EmailCheckWrite{Status: "valid", At: now}, true},
		{"an older result does not", storedCheck{"valid", "", "smtp_probe", now}, domain.EmailCheckWrite{Status: "invalid", Reason: "mailbox_missing", At: old}, false},
		{"the same result again changes nothing", storedCheck{"valid", "", "smtp_probe", now}, domain.EmailCheckWrite{Status: "valid", At: now}, false},
		{"a delivery after the check stays", storedCheck{"valid", "", "delivery_history", now}, domain.EmailCheckWrite{Status: "invalid", Reason: "mailbox_missing", At: old}, false},
		{"a delivery before it does not", storedCheck{"valid", "", "delivery_history", old}, domain.EmailCheckWrite{Status: "invalid", Reason: "mailbox_missing", At: now}, true},
		{"what the import's rules said gives way, whatever its date", storedCheck{"risky", "mailbox_unknown", "import_rules", now}, domain.EmailCheckWrite{Status: "valid", At: old}, true},
		{"a block stays", storedCheck{"invalid", "suppressed_bounced", "import_rules", old}, domain.EmailCheckWrite{Status: "valid", At: now}, false},
		{"no answer is written where nothing is", storedCheck{Status: "unchecked"}, domain.EmailCheckWrite{Status: "unchecked", Reason: "no_answer", At: now}, true},
		{"no answer never replaces a result", storedCheck{"valid", "", "smtp_probe", old}, domain.EmailCheckWrite{Status: "unchecked", Reason: "no_answer", At: now}, false},
		{"nor what the rules found", storedCheck{"risky", "role", "import_rules", old}, domain.EmailCheckWrite{Status: "unchecked", Reason: "no_answer", At: now}, false},
		{"it does replace the rules' word for a mailbox nobody asked, whatever its date", storedCheck{"risky", "mailbox_unknown", "import_rules", now}, domain.EmailCheckWrite{Status: "unchecked", Reason: "no_answer", At: old}, true},
		{"a result replaces no answer, whatever the dates", storedCheck{"unchecked", "no_answer", "smtp_probe", now}, domain.EmailCheckWrite{Status: "valid", At: old}, true},
	} {
		t.Run(c.what, func(t *testing.T) {
			email := fmt.Sprintf("n%d@example.com", i)
			_, err := db.Exec(`INSERT INTO contacts (email, email_check_status, email_check_reason, email_check_source, email_check_at) VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), $5)`,
				email, c.stored.Status, c.stored.Reason, c.stored.Source, sql.NullTime{Time: c.stored.At, Valid: !c.stored.At.IsZero()})
			require.NoError(t, err)
			c.sent.Email, c.sent.Source = email, domain.EmailCheckSourceSMTPProbe
			result, err := repo.SetEmailChecks(ctx, "ws1", []domain.EmailCheckWrite{c.sent})
			require.NoError(t, err)
			want, updated := c.stored, 0
			if c.taken {
				want, updated = storedCheck{c.sent.Status, c.sent.Reason, "smtp_probe", c.sent.At}, 1
			}
			assert.Equal(t, &domain.SetEmailChecksResult{Checks: 1, Updated: updated}, result)
			assert.Equal(t, want, readCheck(t, db, email))
		})
	}
}

// A contact the sync is writing is passed over, never waited for: two writers that wait for each other would end with
// one thrown out.
func TestSetEmailChecksWaitsForNobody(t *testing.T) {
	senders, db := newSenderDomainPG(t)
	repo := NewContactRepository(senders.workspaceRepo)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := db.Exec(`INSERT INTO contacts (email) VALUES ('free@example.com'), ('busy@example.com')`)
	require.NoError(t, err)
	tx, err := db.Begin()
	require.NoError(t, err)
	_, err = tx.Exec(`UPDATE contacts SET first_name = 'Sync' WHERE email = 'busy@example.com'`)
	require.NoError(t, err)

	at := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	checks := []domain.EmailCheckWrite{
		{Email: "busy@example.com", Status: "valid", Source: "smtp_probe", At: at}, {Email: "free@example.com", Status: "valid", Source: "smtp_probe", At: at},
	}
	result, err := repo.SetEmailChecks(ctx, "ws1", checks)
	require.NoError(t, err, "it does not wait for the other writer")
	assert.Equal(t, &domain.SetEmailChecksResult{Checks: 2, Updated: 1}, result)
	assert.Equal(t, "valid", readCheck(t, db, "free@example.com").Status)
	require.NoError(t, tx.Commit())

	result, err = repo.SetEmailChecks(ctx, "ws1", checks)
	require.NoError(t, err)
	assert.Equal(t, 1, result.Updated, "sent again, the passed over one takes it")
	assert.Equal(t, "valid", readCheck(t, db, "busy@example.com").Status)
}

// The results that come with an import (saveEmailChecks): a newer mailbox check replaces an older one there too.
func TestAnImportRefreshesAnOlderMailboxCheck(t *testing.T) {
	senders, db := newSenderDomainPG(t)
	repo := NewContactRepository(senders.workspaceRepo)
	old, now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	for i, c := range []struct {
		what   string
		stored storedCheck
		check  domain.EmailCheckWrite
		taken  bool
	}{
		{"a newer mailbox check", storedCheck{"risky", "accepts_all", "smtp_probe", old}, domain.EmailCheckWrite{Status: "valid", Source: "smtp_probe", At: now}, true},
		{"not an older one", storedCheck{"valid", "", "smtp_probe", now}, domain.EmailCheckWrite{Status: "risky", Reason: "accepts_all", Source: "smtp_probe", At: old}, false},
		{"not one without an answer", storedCheck{"valid", "", "smtp_probe", old}, domain.EmailCheckWrite{Status: "unchecked", Reason: "not_checked", Source: "smtp_probe", At: now}, false},
		{"not the rules of an import", storedCheck{"valid", "", "smtp_probe", old}, domain.EmailCheckWrite{Status: "risky", Reason: "mailbox_unknown", Source: "import_rules", At: now}, false},
		{"a delivery where the check got no answer", storedCheck{"unchecked", "no_answer", "smtp_probe", old}, domain.EmailCheckWrite{Status: "valid", Source: "delivery_history", At: now}, true},
		{"the rules say nothing more there", storedCheck{"unchecked", "no_answer", "smtp_probe", old}, domain.EmailCheckWrite{Status: "risky", Reason: "mailbox_unknown", Source: "import_rules", At: now}, false},
	} {
		t.Run(c.what, func(t *testing.T) {
			email := fmt.Sprintf("i%d@example.com", i)
			_, err := db.Exec(`INSERT INTO contacts (email, email_check_status, email_check_reason, email_check_source, email_check_at) VALUES ($1, $2, NULLIF($3, ''), $4, $5)`,
				email, c.stored.Status, c.stored.Reason, c.stored.Source, c.stored.At)
			require.NoError(t, err)
			c.check.Email = email
			_, err = repo.BulkUpsertContactsChecked(context.Background(), "ws1", []*domain.Contact{{Email: email}}, []domain.EmailCheckWrite{c.check})
			require.NoError(t, err)
			want := c.stored
			if c.taken {
				want = storedCheck{c.check.Status, c.check.Reason, c.check.Source, c.check.At}
			}
			assert.Equal(t, want, readCheck(t, db, email))
		})
	}
}
