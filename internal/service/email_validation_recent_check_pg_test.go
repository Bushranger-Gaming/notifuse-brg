package service_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
)

// The clock of the bed stands at 01:00 UTC on 12 December 2026.
var recentNow = time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)

func (b *evBed) checkedContact(email, status, reason, source string, age time.Duration) {
	b.exec(fmt.Sprintf(`INSERT INTO contacts (email, email_check_status, email_check_reason, email_check_source, email_check_at)
		VALUES ('%s', '%s', NULLIF('%s', ''), '%s', '%s')`, email, status, reason, source, recentNow.Add(-age).Format(time.RFC3339Nano)))
}

func (b *evBed) storedCheck(email string) string {
	b.t.Helper()
	var out string
	require.NoError(b.t, b.db.QueryRow(`SELECT concat_ws(' ', email_check_status, email_check_reason, email_check_source, to_char(email_check_at AT TIME ZONE 'UTC', 'YYYY-MM-DD')) FROM contacts WHERE email = $1`, email).Scan(&out))
	return out
}

// Somebody of the CRM whose mailbox was asked in the last 30 days is not asked again: the upload
// takes that answer. Everybody else is asked as before.
func TestUploadDoesNotAskAMailboxCheckedRecently(t *testing.T) {
	const day = 24 * time.Hour
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.newsletter()
	b.realContacts()
	contacts := []struct {
		email, status, reason, source string
		age                           time.Duration
	}{
		{"safeworks@gmail.com", "valid", "", "smtp_probe", 10 * day},
		{"safeany@example.test", "risky", "accepts_all", "smtp_probe", 10 * day},
		{"safefull@gmail.com", "invalid", "full_mailbox", "smtp_probe", 10 * day},
		{"safeoldfull@gmail.com", "risky", "full_inbox", "smtp_probe", 10 * day},
		{"safegone@gmail.com", "invalid", "mailbox_missing", "smtp_probe", 29 * day},
		// asked again
		{"safelong@gmail.com", "invalid", "mailbox_missing", "smtp_probe", 31 * day},
		{"safesilent@gmail.com", "unchecked", "no_answer", "smtp_probe", day},
		{"saferules@gmail.com", "risky", "mailbox_unknown", "import_rules", day},
		{"safeswitched@gmail.com", "risky", "disabled", "smtp_probe", day},
		{"safeunblocked@gmail.com", "invalid", "full_mailbox", "smtp_probe", 5 * day},
		// blocked after the check: the block wins
		{"onlist1@gmail.com", "valid", "", "smtp_probe", 5 * day},
	}
	upload := []*domain.Contact{{Email: "safenew@gmail.com"}}
	for _, c := range contacts {
		b.checkedContact(c.email, c.status, c.reason, c.source, c.age)
		upload = append(upload, &domain.Contact{Email: c.email})
	}
	b.exec(`INSERT INTO email_suppressions (email, cause, source) VALUES ('onlist1@gmail.com', 'bounced', 'bounce_sync')`)
	b.exec(`INSERT INTO email_suppression_lifts (email, prior_cause, reason, lifted_at) VALUES ('safeunblocked@gmail.com', 'bounced', 'cleaned up', '2026-12-10T00:00:00Z')`)

	res := b.stage(service.VerifiedStageInput{Name: "update", ListIDs: []string{"newsletter"}, ExistingContacts: domain.ExistingContactsUpdate, Contacts: upload})
	b.run(400, 10*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	job := b.job(res.JobID)
	require.Equal(t, domain.EmailValidationJobFinished, job.State, "%+v", job.Counts())

	for email, asked := range map[string]int{"safeworks@gmail.com": 0, "safeany@example.test": 0, "safefull@gmail.com": 0, "safeoldfull@gmail.com": 0, "safegone@gmail.com": 0, "onlist1@gmail.com": 0,
		"safelong@gmail.com": 1, "safesilent@gmail.com": 1, "saferules@gmail.com": 1, "safeswitched@gmail.com": 1, "safeunblocked@gmail.com": 1, "safenew@gmail.com": 1} {
		assert.Equal(t, asked, b.probe.askedFor(email), email)
	}
	row := func(email string) string {
		r := b.rowState(res.JobID, email)
		return fmt.Sprintf("%s|%s|%s|%s|%s", r.Outcome, r.Result, r.ReasonCode, r.Stage, r.Detail)
	}
	assert.Equal(t, "passed|safe||rules|recent_check", row("safeworks@gmail.com"))
	assert.Equal(t, "passed|risky|accepts_all|rules|recent_check", row("safeany@example.test"))
	assert.Equal(t, "rejected||full_mailbox|rules|recent_check", row("safefull@gmail.com"))
	assert.Equal(t, "rejected||full_mailbox|rules|recent_check", row("safeoldfull@gmail.com"))
	assert.Equal(t, "rejected||invalid|rules|recent_check", row("safegone@gmail.com"))
	assert.Equal(t, "passed|safe||probe|", row("safelong@gmail.com"))

	// The numbers: their own line, and part of passed and rejected like any answer.
	assert.Equal(t, 5, job.CheckedRecently)
	assert.Equal(t, map[string]int{domain.EmailValidationReasonFullMailbox: 2, domain.EmailValidationReasonInvalid: 1}, job.RejectReasons, "it is no reject reason")
	counts := job.Counts()
	assert.Equal(t, counts.Total, counts.Sum())
	assert.Equal(t, 8, counts.Passed)
	assert.Equal(t, 3, counts.Rejected)
	view, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, 5, view.Job.CheckedRecently)

	// The contact keeps the check it was decided on, with its own date; one that was asked has the new one.
	assert.Equal(t, "valid smtp_probe 2026-12-02", b.storedCheck("safeworks@gmail.com"))
	assert.Equal(t, "risky accepts_all smtp_probe 2026-12-02", b.storedCheck("safeany@example.test"))
	assert.Equal(t, 1, b.count(`SELECT COUNT(*) FROM contact_lists WHERE email = 'safeworks@gmail.com' AND list_id = 'newsletter' AND status = 'active'`))
	assert.Equal(t, 0, b.count(`SELECT COUNT(*) FROM contact_lists WHERE email IN ('safegone@gmail.com', 'safefull@gmail.com')`))

	// An answer on record is none of the checker's last answers: the brake's window holds the asked ones only.
	answers, _, err := b.repo.GroupAnswerWindow(b.ctx, evWS, domain.EmailValidationGroupGmail, 50)
	require.NoError(t, err)
	assert.Equal(t, 6, answers)
}

// A check of a list was started to ask its mailboxes: it asks them all.
func TestCheckOfAListAsksEverybody(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.checkedContact("safeworks@gmail.com", "valid", "", "smtp_probe", time.Hour)
	res := b.check("list", "safeworks@gmail.com")
	b.run(60, 10*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	assert.Equal(t, 1, b.probe.askedFor("safeworks@gmail.com"))
	assert.Zero(t, b.job(res.JobID).CheckedRecently)
}

// Paused or off, a provider's people with an answer on record need no check and wait for nothing.
func TestAPausedProviderHoldsNobodyCheckedRecently(t *testing.T) {
	settings, paused := defaultEvSettings(), true
	settings.Groups = map[string]*domain.EmailValidationGroupSettings{domain.EmailValidationGroupGmail: {Paused: &paused}}
	b := newEvBed(t, "UTC", settings)
	b.newsletter()
	b.realContacts()
	b.checkedContact("safeworks@gmail.com", "valid", "", "smtp_probe", time.Hour)
	res := b.stage(service.VerifiedStageInput{Name: "paused", ListIDs: []string{"newsletter"}, ExistingContacts: domain.ExistingContactsUpdate, Contacts: []*domain.Contact{{Email: "safeworks@gmail.com"}}})
	b.run(10, 10*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	assert.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State)
	assert.Equal(t, 1, b.job(res.JobID).Counts().Inserted)
}
