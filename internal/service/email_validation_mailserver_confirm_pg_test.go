package service_test

// The mailbox that confirms the "invalid" answers at the end of an import. The newest mailbox that passed is often a person
// at outlook.com whose "safe" was Microsoft's special answer, and that answer is read only while the made-up control is
// good and fresh. When the control is not fresh then (over 50 checks of the lane, a pause) nobody is due, so nobody would
// ask the control, and the people who wait would hang 24 hours: the control is asked first, the mailbox at the next pass.
// While the special answer is distrusted or off nobody reads it, so the mailbox asked is one at hotmail.com. Real
// PostgreSQL, the real worker, a local checker.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// confirmBed: the lane has passed the given people, then the last three of the import are invalid and nobody is due.
// The made-up control, good while they passed, is made stale (as a pause or 50 checks would) or distrusted by the
// test before the next pass. It answers "refused" (a good control).
func confirmBed(t *testing.T, passed []string) (*evBed, *domainJob, []string) {
	t.Helper()
	b := newEvBed(t, "UTC", evMailSettings(true, true, 4))
	require.NoError(t, b.repo.RecordCanary(b.ctx, evWS, b.clock.Now(), true))
	refused := refusedFile(1, 3)
	res := b.upload("end", append(append([]string{}, passed...), refused...)...)
	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool { return b.probe.askedFor(refused[2]) >= 1 })
	require.Equal(t, 1, b.probe.askedFor(refused[2]), "%s", b.log.text())
	for _, email := range passed {
		require.Equal(t, domain.EmailValidationRowPassed, b.rowState(res.JobID, email).State, "%s\n%s", email, b.log.text())
	}
	for _, email := range refused {
		require.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(res.JobID, email).Reason, email)
	}
	return b, &domainJob{id: res.JobID}, refused
}

type domainJob struct{ id string }

// order is what the checker was asked from now on, in order, the control as "control", and nothing else of the test's own.
func (b *evBed) askedSince(from int) []string {
	var out []string
	for _, a := range b.asked(nil)[from:] {
		switch {
		case evMadeUp(a.email):
			out = append(out, "control")
		case a.email == domain.EmailValidationTestAddress:
			out = append(out, "canary")
		default:
			out = append(out, a.email)
		}
	}
	return out
}

func (b *evBed) makeControlStale() {
	b.t.Helper()
	b.exec(`UPDATE email_validation_state SET mail_control_check_id = NULL`)
	require.False(b.t, b.laneGate().MailControl.Fresh(nil))
}

func TestMailConfirmAsk_TheMailboxAtOutlookNeedsAFreshControlFirst(t *testing.T) {
	special := "mmspecial1@outlook.com"
	b, job, refused := confirmBed(t, []string{special})
	require.Equal(t, domain.EmailValidationReasonMSRegion, b.rowState(job.id, special).ReasonCode, "its safe was the special answer")
	require.True(t, b.laneGate().MailControl.Fresh(nil))
	b.makeControlStale() // a pause, or over 50 checks
	from, began := len(b.asked(nil)), b.clock.Now()

	b.runRestarting(job.id, 600, 20*time.Second, func() bool { return b.job(job.id).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(job.id).State, "%+v\n%s", b.job(job.id).Counts(), b.log.text())
	var order []string
	for _, e := range b.askedSince(from) {
		if e != "canary" {
			order = append(order, e)
		}
	}
	assert.Equal(t, []string{"control", special}, order, "the control, then the mailbox, and nobody else is asked")
	for _, email := range refused {
		assert.Equal(t, domain.EmailValidationRowRejected, b.rowState(job.id, email).State, "rejected, not after 24 hours: %s", email)
		assert.Equal(t, 1, b.probe.askedFor(email), "decided without being asked again: %s", email)
	}
	assert.Equal(t, 3, b.job(job.id).Rejected)
	assert.Less(t, b.clock.Now().Sub(began), 2*time.Hour, "nobody hung for 24 hours")
	assert.Equal(t, 1, b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND email = $2`, job.id, special), "the mailbox asked again is no row")
	b.countersAddUp(job.id)
}

// With the special answer distrusted nobody reads it: the mailbox asked is the newest one at hotmail.com, and no control is asked.
func TestMailConfirmAsk_WhileTheSpecialAnswerIsDistrustedAMailboxAtHotmailIsAsked(t *testing.T) {
	hot, special := "mmsafe1@hotmail.com", "mmspecial1@outlook.com"
	b, job, refused := confirmBed(t, []string{hot, special})
	require.Equal(t, domain.EmailValidationReasonMSRegion, b.rowState(job.id, special).ReasonCode)
	b.exec(`UPDATE email_validation_state SET mail_control_state = $1, mail_control_since = $2, mail_control_check_id = NULL`, domain.EmailValidationControlDistrusted, b.clock.Now())
	require.True(t, b.laneGate().MailControl.Distrusted(b.mailSettings()))
	from := len(b.asked(nil))

	b.runRestarting(job.id, 600, 20*time.Second, func() bool { return b.job(job.id).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(job.id).State, "%+v\n%s", b.job(job.id).Counts(), b.log.text())
	var order []string
	for _, e := range b.askedSince(from) {
		if e != "canary" {
			order = append(order, e)
		}
	}
	assert.Equal(t, []string{hot}, order, "the hotmail.com mailbox, never the one at outlook.com, and no control")
	for _, email := range refused {
		assert.Equal(t, domain.EmailValidationRowRejected, b.rowState(job.id, email).State, email)
	}
	b.countersAddUp(job.id)
}

// The same with the special answer switched off after the people at outlook.com passed: only a hotmail.com mailbox is asked.
func TestMailConfirmAsk_WithTheSpecialAnswerOffOnlyAMailboxAtHotmailIsAsked(t *testing.T) {
	hot, special := "mmsafe1@hotmail.com", "mmspecial1@outlook.com"
	b, job, refused := confirmBed(t, []string{hot, special})
	b.setMail(true, false, 4)
	require.False(t, b.mailSettings().SpecialAnswerOn())
	from := len(b.asked(nil))
	b.runRestarting(job.id, 600, 20*time.Second, func() bool { return b.job(job.id).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(job.id).State, "%+v\n%s", b.job(job.id).Counts(), b.log.text())
	var order []string
	for _, e := range b.askedSince(from) {
		if e != "canary" {
			order = append(order, e)
		}
	}
	assert.Equal(t, []string{hot}, order, "the mailbox at hotmail.com, though the one at outlook.com is newer, and no control")
	for _, email := range refused {
		assert.Equal(t, domain.EmailValidationRowRejected, b.rowState(job.id, email).State, email)
	}
}

// With no mailbox at hotmail.com that passed (while the special answer is distrusted) nobody is asked: the people wait their 24 hours.
func TestMailConfirmAsk_WithNoMailboxAtHotmailNobodyIsAsked(t *testing.T) {
	special := "mmspecial1@outlook.com"
	b, job, refused := confirmBed(t, []string{special})
	b.exec(`UPDATE email_validation_state SET mail_control_state = $1, mail_control_since = $2, mail_control_check_id = NULL`, domain.EmailValidationControlDistrusted, b.clock.Now())
	from := len(b.asked(nil))
	b.runRestarting(job.id, 30, 20*time.Second, nil)
	var order []string
	for _, e := range b.askedSince(from) {
		if e != "canary" {
			order = append(order, e)
		}
	}
	assert.Empty(t, order, "none to ask: not the mailbox at outlook.com, whose safe nobody reads now, and no control")
	require.NotNil(t, b.laneGate().MailConfirmAskedAt, "the hour's mark is set: it is not looked for at every pass")
	for _, email := range refused {
		assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(job.id, email).Reason, email)
	}
	assert.Zero(t, b.job(job.id).Rejected)
	b.countersAddUp(job.id)
}
