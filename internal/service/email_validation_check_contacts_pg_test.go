package service_test

// "Check a list" leaves its results on the people it checked, as an import does. Real PostgreSQL, the real worker, a local
// checker.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stored is what the contact says about its mailbox: "status reason source", "" for a contact that says nothing.
func (b *evBed) stored(email string) string {
	b.t.Helper()
	var out string
	require.NoError(b.t, b.db.QueryRow(`SELECT CONCAT_WS(' ', email_check_status, email_check_reason, email_check_source) FROM contacts WHERE email = $1`, email).Scan(&out))
	if out == "unchecked" {
		return ""
	}
	return out
}

func TestCheckAList_TheResultsAreOnTheContacts(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	for _, email := range []string{"safe1@gmail.com", "risky1@example.test", "invalid1@example.test", "full1@example.test", "noanswer1@example.test", "safe2@gmail.com"} {
		b.seedContact(email, "Person")
	}
	b.exec(`INSERT INTO lists (id, name, is_double_optin, is_public, created_at, updated_at) VALUES ('newsletter', 'News', false, false, now(), now())`)
	b.exec(`INSERT INTO contact_lists (email, list_id, status) VALUES ('invalid1@example.test', 'newsletter', 'active')`)
	events := b.count(`SELECT COUNT(*) FROM contact_timeline`)

	// A newer result than this check's stays.
	later := b.clock.Now().Add(48 * time.Hour)
	b.exec(`UPDATE contacts SET email_check_status = 'risky', email_check_reason = 'accepts_all', email_check_source = 'smtp_probe', email_check_at = $1 WHERE email = 'safe2@gmail.com'`, later)

	res := b.check("a list", "safe1@gmail.com", "risky1@example.test", "invalid1@example.test", "full1@example.test", "noanswer1@example.test", "safe2@gmail.com", "safe3@gmail.com")
	b.run(400, 30*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())

	assert.Equal(t, "valid smtp_probe", b.stored("safe1@gmail.com"))
	assert.Equal(t, "risky "+b.rowState(res.JobID, "risky1@example.test").ReasonCode+" smtp_probe", b.stored("risky1@example.test"))
	assert.Equal(t, "invalid mailbox_missing smtp_probe", b.stored("invalid1@example.test"))
	assert.Equal(t, "invalid full_mailbox smtp_probe", b.stored("full1@example.test"))
	assert.Equal(t, "unchecked no_answer smtp_probe", b.stored("noanswer1@example.test"), "tried, without a result")
	assert.Equal(t, "risky accepts_all smtp_probe", b.stored("safe2@gmail.com"), "the newer result stays")
	var at time.Time
	require.NoError(t, b.db.QueryRow(`SELECT email_check_at FROM contacts WHERE email = 'safe1@gmail.com'`).Scan(&at))
	assert.WithinDuration(t, *b.rowState(res.JobID, "safe1@gmail.com").CheckedAt, at, time.Second, "when the mailbox was asked")

	// Nothing else happens to anybody: nobody is added, blocked, or taken off a list, and nothing starts from it.
	assert.Zero(t, b.count(`SELECT COUNT(*) FROM contacts WHERE email = 'safe3@gmail.com'`), "no contact before, none now")
	assert.Empty(t, b.suppressions())
	assert.Equal(t, 1, b.count(`SELECT COUNT(*) FROM contact_lists WHERE email = 'invalid1@example.test' AND status = 'active'`))
	assert.Equal(t, events, b.count(`SELECT COUNT(*) FROM contact_timeline`))
}

// A contact that somebody else is writing when its answer comes is not waited for; the end of the job stores its result.
func TestCheckAList_AContactThatWasBusyGetsItsResultAtTheEnd(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.seedContact("safe1@gmail.com", "Busy")
	res := b.check("a list", "safe1@gmail.com", "safe2@gmail.com")
	tx, err := b.db.Begin()
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.Exec(`SELECT 1 FROM contacts WHERE email = 'safe1@gmail.com' FOR UPDATE`)
	require.NoError(t, err)
	b.run(20, 30*time.Second, func() bool { return b.rowState(res.JobID, "safe1@gmail.com").Outcome == "passed" })
	require.Equal(t, "passed", b.rowState(res.JobID, "safe1@gmail.com").Outcome, "the check was not held up")
	assert.Empty(t, b.stored("safe1@gmail.com"))
	require.NoError(t, tx.Rollback())
	b.run(40, 30*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	assert.Equal(t, "valid smtp_probe", b.stored("safe1@gmail.com"))
}
