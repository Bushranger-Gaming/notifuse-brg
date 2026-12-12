package service_test

// A full mailbox bounces, so it is no pass with a caveat (Adrian, 12 Dec 2026): the person is
// rejected with a reason of its own, and an upload also remembers the address as bounced.

import (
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
	res := b.upload("full", "Full1@example.test", "fullcatchall@example.test", "risky1@example.test", "safe1@gmail.com", "invalid1@example.test")

	job := b.finishFull(res.JobID)

	assertFullMailbox(t, b.rowState(res.JobID, "full1@example.test"))
	assertFullMailbox(t, b.rowState(res.JobID, "fullcatchall@example.test"))
	risky := b.rowState(res.JobID, "risky1@example.test")
	assert.Equal(t, "passed", risky.Outcome, "a server that accepts every address stays a pass with a caveat")
	assert.Equal(t, "catch_all", risky.ReasonCode)
	assert.Equal(t, 3, job.Counts().Rejected)
	assert.Equal(t, map[string]int{domain.EmailValidationReasonFullMailbox: 2, domain.EmailValidationReasonInvalid: 1}, job.RejectReasons, "its own line in the reasons")
	assert.Equal(t, []string{"risky1@example.test", "safe1@gmail.com"}, b.importer.emails())
	assert.Equal(t, []string{"full1@example.test bounced full_mailbox", "fullcatchall@example.test bounced full_mailbox"}, b.suppressions(),
		"the mailbox that does not exist is rejected and not blocked, as before")
	assert.Equal(t, 1, b.probe.askedFor("full1@example.test"), "asked once")
}

func TestEmailValidationWorker_AFullMailboxInACheckBlocksNobody(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	res := b.check("full", "full1@example.test", "safe1@gmail.com")

	job := b.finishFull(res.JobID)

	assertFullMailbox(t, b.rowState(res.JobID, "full1@example.test"))
	assert.Equal(t, map[string]int{domain.EmailValidationReasonFullMailbox: 1}, job.RejectReasons)
	assert.Empty(t, b.suppressions())
}

// An upload that updates existing contacts also checks them: one whose mailbox is full is treated as
// one that hard bounced, blocked and off every list, and nobody else is touched.
func TestEmailValidationWorker_AFullMailboxOfAContactLeavesItsLists(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	for _, statement := range []string{
		`INSERT INTO lists (id, name, is_double_optin, is_public, created_at, updated_at) VALUES ('newsletter', 'News', false, false, now(), now()), ('vip', 'VIP', false, false, now(), now())`,
		`INSERT INTO contacts (email, first_name, created_at, updated_at) VALUES ('full1@example.test', 'Kept', now(), now()), ('other@example.test', 'Other', now(), now())`,
		`INSERT INTO contact_lists (email, list_id, status, created_at, updated_at) VALUES ('full1@example.test', 'newsletter', 'active', now(), now()),
			('full1@example.test', 'vip', 'unsubscribed', now(), now()), ('other@example.test', 'newsletter', 'active', now(), now())`,
	} {
		_, err := b.db.Exec(statement)
		require.NoError(t, err)
	}
	res, err := b.svc.StageAuthorized(b.ctx, evWS, service.VerifiedStageInput{Kind: domain.EmailValidationJobUpload, Name: "update",
		ListIDs: []string{"newsletter"}, ExistingContacts: domain.ExistingContactsUpdate, Contacts: []*domain.Contact{{Email: "full1@example.test"}}})
	require.NoError(t, err)

	b.finishFull(res.JobID)

	assertFullMailbox(t, b.rowState(res.JobID, "full1@example.test"))
	assert.Equal(t, []string{"full1@example.test bounced full_mailbox"}, b.suppressions())
	status := func(email, list string) string {
		var status string
		require.NoError(t, b.db.QueryRow(`SELECT status FROM contact_lists WHERE email = $1 AND list_id = $2`, email, list).Scan(&status))
		return status
	}
	assert.Equal(t, "bounced", status("full1@example.test", "newsletter"))
	assert.Equal(t, "unsubscribed", status("full1@example.test", "vip"), "an opt-out is never lost to a bounce")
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
