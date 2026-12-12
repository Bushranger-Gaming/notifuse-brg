package service_test

// A full mailbox bounces, so it is no pass with a caveat (Adrian, 12 Dec 2026): the person is
// rejected with a reason of its own. An upload also remembers the address as bounced, and the
// address of a mailbox that does not exist.

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
)

// suppressions is the block list, as "address cause source".
func (b *evBed) suppressions() []string {
	b.t.Helper()
	rows, err := b.db.Query(`SELECT email || ' ' || cause || ' ' || source FROM email_suppressions ORDER BY email`)
	require.NoError(b.t, err)
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var one string
		require.NoError(b.t, rows.Scan(&one))
		out = append(out, one)
	}
	require.NoError(b.t, rows.Err())
	return out
}

// finishFull runs the job to its end.
func (b *evBed) finishFull(jobID string) *domain.EmailValidationJob {
	b.t.Helper()
	b.run(300, 10*time.Second, func() bool { return b.job(jobID).State == domain.EmailValidationJobFinished })
	job := b.job(jobID)
	require.Equal(b.t, domain.EmailValidationJobFinished, job.State, "%+v", job.Counts())
	return job
}

func assertFullMailbox(t *testing.T, row domain.EmailValidationRowView) {
	t.Helper()
	assert.Equal(t, "rejected", row.Outcome)
	assert.Equal(t, domain.EmailValidationReasonFullMailbox, row.ReasonCode)
	assert.Equal(t, "The mailbox is full", row.Reason)
	assert.Contains(t, row.Detail, "full_inbox")
	assert.Empty(t, row.Result)
}

func TestEmailValidationWorker_AFullMailboxIsRejectedAndBlockedInAnUpload(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	res := b.upload("full", "Full1@example.test", "fullcatchall@example.test", "risky1@example.test", "safe1@gmail.com", "invalid1@example.test", "unknown1@example.test", "noaddress")

	job := b.finishFull(res.JobID)

	assertFullMailbox(t, b.rowState(res.JobID, "full1@example.test"))
	assertFullMailbox(t, b.rowState(res.JobID, "fullcatchall@example.test"))
	risky := b.rowState(res.JobID, "risky1@example.test")
	assert.Equal(t, "passed", risky.Outcome, "a server that accepts every address stays a pass with a caveat")
	assert.Equal(t, "catch_all", risky.ReasonCode)
	assert.Equal(t, 5, job.Counts().Rejected)
	assert.Equal(t, map[string]int{domain.EmailValidationReasonFullMailbox: 2, domain.EmailValidationReasonInvalid: 1,
		domain.EmailValidationReasonUnknown: 1, "syntax": 1}, job.RejectReasons, "its own line in the reasons")
	assert.Equal(t, []string{"risky1@example.test", "safe1@gmail.com"}, b.importer.emails())
	assert.Equal(t, []string{"full1@example.test bounced full_mailbox", "fullcatchall@example.test bounced full_mailbox",
		"invalid1@example.test bounced mailbox_missing"}, b.suppressions(), "and no other")
	assert.Equal(t, 1, b.probe.askedFor("full1@example.test"), "asked once")
}

func TestEmailValidationWorker_AFullMailboxInACheckBlocksNobody(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	res := b.check("full", "full1@example.test", "safe1@gmail.com", "invalid1@example.test")

	job := b.finishFull(res.JobID)

	assertFullMailbox(t, b.rowState(res.JobID, "full1@example.test"))
	assert.Equal(t, map[string]int{domain.EmailValidationReasonFullMailbox: 1, domain.EmailValidationReasonInvalid: 1}, job.RejectReasons)
	assert.Empty(t, b.suppressions())
}

// An upload that updates existing contacts also checks them: one whose mailbox is full or does not
// exist is treated as one that hard bounced, blocked and off every list, and nobody else is touched.
func TestEmailValidationWorker_AContactWhoseMailboxBouncesLeavesItsLists(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	for _, statement := range []string{
		`INSERT INTO lists (id, name, is_double_optin, is_public, created_at, updated_at) VALUES ('newsletter', 'News', false, false, now(), now()), ('vip', 'VIP', false, false, now(), now())`,
		`INSERT INTO contacts (email, first_name, created_at, updated_at) VALUES ('full1@example.test', 'Kept', now(), now()), ('other@example.test', 'Other', now(), now()), ('invalid1@example.test', 'Gone', now(), now())`,
		`INSERT INTO contact_lists (email, list_id, status, created_at, updated_at) VALUES ('full1@example.test', 'newsletter', 'active', now(), now()),
			('full1@example.test', 'vip', 'unsubscribed', now(), now()), ('other@example.test', 'newsletter', 'active', now(), now()),
			('invalid1@example.test', 'vip', 'active', now(), now())`,
	} {
		_, err := b.db.Exec(statement)
		require.NoError(t, err)
	}
	res, err := b.svc.StageAuthorized(b.ctx, evWS, service.VerifiedStageInput{Kind: domain.EmailValidationJobUpload, Name: "update",
		ListIDs: []string{"newsletter"}, ExistingContacts: domain.ExistingContactsUpdate, Contacts: []*domain.Contact{{Email: "full1@example.test"}, {Email: "invalid1@example.test"}}})
	require.NoError(t, err)

	b.finishFull(res.JobID)

	assertFullMailbox(t, b.rowState(res.JobID, "full1@example.test"))
	assert.Equal(t, []string{"full1@example.test bounced full_mailbox", "invalid1@example.test bounced mailbox_missing"}, b.suppressions())
	status := func(email, list string) string {
		var status string
		require.NoError(t, b.db.QueryRow(`SELECT status FROM contact_lists WHERE email = $1 AND list_id = $2`, email, list).Scan(&status))
		return status
	}
	assert.Equal(t, "bounced", status("full1@example.test", "newsletter"))
	assert.Equal(t, "unsubscribed", status("full1@example.test", "vip"), "an opt-out is never lost to a bounce")
	assert.Equal(t, "bounced", status("invalid1@example.test", "vip"), "off a list the upload does not name, too")
	assert.Equal(t, "active", status("other@example.test", "newsletter"))
}

// A complaint is the stronger word and stays, with the source that reported it.
func TestEmailValidationWorker_AFullMailboxNeverWeakensAComplaint(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	res := b.upload("full", "full1@example.test")
	_, err := b.db.Exec(`INSERT INTO email_suppressions (email, cause, source, first_seen, last_seen) VALUES ('full1@example.test', 'complained', 'unione', now(), now())`)
	require.NoError(t, err)

	b.run(300, 10*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })

	assert.Equal(t, []string{"full1@example.test complained unione"}, b.suppressions())
}

// An "invalid" the trust guard does not let through is no proof: it ends in doubt, or is asked again,
// and nobody is blocked for it.
func TestEmailValidationWorker_AnInvalidInDoubtBlocksNobody(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	emails := make([]string, 40)
	for i := range emails {
		emails[i] = fmt.Sprintf("invalid%d@example.test", i)
	}
	res := b.upload("mostly invalid", emails...)

	b.run(600, 10*time.Minute, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })

	job := b.job(res.JobID)
	require.Equal(t, domain.EmailValidationJobFinished, job.State, "%+v", job.Counts())
	require.Positive(t, job.RejectReasons[domain.EmailValidationReasonInDoubt], "%v", job.RejectReasons)
	assert.Len(t, b.suppressions(), job.RejectReasons[domain.EmailValidationReasonInvalid], "only those rejected as invalid")
}

// A person somebody blocked by hand is told so in the upload, whatever cause it was stored under.
func TestEmailValidationService_AnAddressBlockedByHandSaysSo(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	_, err := b.db.Exec(`INSERT INTO email_suppressions (email, cause, source, first_seen, last_seen) VALUES
		('hand@example.test', 'complained', 'manual, 12 Dec', now(), now()), ('complained@example.test', 'complained', 'unione', now(), now())`)
	require.NoError(t, err)

	res := b.upload("known", "hand@example.test", "complained@example.test")

	hand := b.rowState(res.JobID, "hand@example.test")
	assert.Equal(t, domain.EmailValidationReasonSuppressed, hand.ReasonCode)
	assert.Equal(t, "This address was blocked by hand", hand.Reason)
	assert.Equal(t, "This address complained about our email and stays suppressed", b.rowState(res.JobID, "complained@example.test").Reason)
}
