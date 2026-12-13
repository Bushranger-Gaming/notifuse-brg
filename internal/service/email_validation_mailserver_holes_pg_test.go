package service_test

// The last holes in the limits of the mail-server way. Real PostgreSQL, the real worker (with a restart before every pass where the
// pass counts), a local checker. Never Microsoft.
//
//  1. A refused proving mailbox takes the young notes back at that moment, not only when the next one is answered or the lane stops for refusals.
//  2. A confirmation that is no note yet (ms_invalid_confirmed) is taken back with them; the second round (...again) is a second check again.
//  3. A pending proof always ends: an answer that can't be read counts as one silent check while a first refusal is pending.
//  4. When the day's limit of the accepts-all reading stops the lane, the rest ends not before the next 00:00 UTC.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setJobState puts the bed's job in a state of its own (paused, running) without the service's side effects.
func (b *evBed) setJobState(jobID, state string) {
	b.t.Helper()
	b.exec(`UPDATE email_validation_jobs SET state = $2 WHERE id = $1`, jobID, state)
}

// 1. The first proving mailbox is refused, the next one stays silent until the lane stops for silence: the pending refusal is forgotten by that
// stop, so the young notes must already be gone by then. A note of 2 hours is gone at the moment of the refusal, a note that was due stays, and
// after the rest one more refusal rejects nobody who was a young note.
func TestMailHoles_AFirstRefusedProofTakesTheYoungNotesBackAtOnce(t *testing.T) {
	t.Parallel()
	b, people, noted := proofBed(t, 20)
	newest, next := people[19], people[18]
	young, due := noted[0], noted[1]
	notedJob := b.rowJob(young)
	// young: confirmed 2 hours ago (due in 10 hours); due: its second check was due an hour ago. The job is paused, so the worker asks nobody of it.
	b.exec(`UPDATE email_validation_rows SET retry_at = $2 WHERE job_id = $1 AND email = $3`, notedJob, b.clock.Now().Add(10*time.Hour), young)
	b.exec(`UPDATE email_validation_rows SET retry_at = $2 WHERE job_id = $1 AND email = $3`, notedJob, b.clock.Now().Add(-time.Hour), due)
	b.setJobState(notedJob, "paused")
	b.requireStillOnce(notedJob, noted, "before")

	b.answerBy(newest, "mmrefused")
	b.answerBy(next, "msnoanswer")
	dead := refusedFile(1, 8)
	res := b.upload("dead", dead...)

	// The first refusal is pending; the young note is gone at once, the due one stays.
	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool { return b.proofGate().MailProofPending })
	gate := b.proofGate()
	require.True(t, gate.MailProofPending, "%s", b.log.text())
	require.False(t, gate.Mail.Stopped, "the lane did not stop yet: %s", b.log.text())
	assert.Equal(t, domain.EmailValidationRowRetry, b.detail(notedJob, young).State)
	assert.Empty(t, b.detail(notedJob, young).Reason, "the note of 2 hours is taken back at the refusal, not later")
	assert.Equal(t, domain.EmailValidationReasonMSInvalidOnce, b.detail(notedJob, due).Reason, "a note that was due stays")
	b.countersAddUp(notedJob)

	// The next stays silent: the lane stops for silence, which forgets the pending refusal. Nothing is lost by that.
	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
	gate = b.laneGate()
	require.True(t, gate.Mail.Stopped, "%s", b.log.text())
	assert.Empty(t, gate.Mail.StopReason, "a stop by silence, no refusal text, no six refusals")
	assert.False(t, gate.MailProofPending, "the stop forgot the pending refusal")
	assert.Empty(t, b.detail(notedJob, young).Reason, "still gone after the stop")
	assert.Equal(t, domain.EmailValidationReasonMSInvalidOnce, b.detail(notedJob, due).Reason, "the due note is from before the spell")
	assert.Zero(t, b.job(res.JobID).Rejected)
	b.countersAddUp(res.JobID)
	b.countersAddUp(notedJob)

	// After the rest: the young one's next refusal is the first again, confirmed it is a note again, nobody is rejected by it; the due one's is the second.
	b.cancelOthers(notedJob)
	b.setJobState(notedJob, "running")
	b.answerBy(newest, "mmsafe")
	b.answerBy(next, "mmsafe")
	b.clock.t = gate.Mail.RestUntil.Add(time.Minute)
	b.runRestarting(notedJob, 1, 0, nil)
	require.False(t, b.laneGate().Mail.Stopped, "the lane went on by itself")
	b.clock.Advance(3 * time.Hour)
	b.runRestarting(notedJob, 200, 20*time.Second, func() bool {
		return b.detail(notedJob, young).Reason == domain.EmailValidationReasonMSInvalidWaiting && b.detail(notedJob, due).Reason == domain.EmailValidationReasonMSInvalidWaitingAgain
	})
	assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(notedJob, young).Reason, "a refusal it gets now is the first again\n%s", b.log.text())
	assert.Equal(t, domain.EmailValidationReasonMSInvalidWaitingAgain, b.detail(notedJob, due).Reason, "the due one's is the second\n%s", b.log.text())
	n, err := b.repo.ConfirmMailInvalid(b.ctx, evWS, b.clock.Now())
	require.NoError(t, err)
	require.Equal(t, 2, n)
	b.runRestarting(notedJob, 20, 20*time.Second, func() bool { return b.detail(notedJob, due).State == domain.EmailValidationRowRejected })
	assert.Equal(t, domain.EmailValidationRowRejected, b.detail(notedJob, due).State, "its second refusal confirmed")
	assert.Equal(t, domain.EmailValidationReasonMSInvalidOnce, b.detail(notedJob, young).Reason, "one refusal and its confirmation: a note, not a reject")
	assert.Equal(t, domain.EmailValidationRowRetry, b.detail(notedJob, young).State)
	assert.Equal(t, 1, b.job(notedJob).Rejected, "nobody was rejected by one refusal: only the one whose first was from before")
	b.countersAddUp(notedJob)
}

// 1, at the repository: the refusal takes back what the stop would, in one transaction with the gate's row; a note that was due stays and the
// state is pending.
func TestMailHoles_NoteMailProofRefusedTakesBackInOneTransaction(t *testing.T) {
	t.Parallel()
	b, _, noted := proofBed(t, 3)
	notedJob := b.rowJob(noted[0])
	b.exec(`UPDATE email_validation_rows SET retry_at = $2 WHERE job_id = $1 AND email = $3`, notedJob, b.clock.Now().Add(-time.Minute), noted[1])
	require.NoError(t, b.repo.NoteMailProofRefused(b.ctx, evWS, "mmsafe1@hotmail.com", b.clock.Now()))
	gate := b.laneGate()
	assert.True(t, gate.MailProofPending)
	assert.Equal(t, "mmsafe1@hotmail.com", gate.MailProofRefused)
	assert.Empty(t, b.detail(notedJob, noted[0]).Reason)
	assert.Equal(t, domain.EmailValidationReasonMSInvalidOnce, b.detail(notedJob, noted[1]).Reason)
	b.countersAddUp(notedJob)
}

// 2. A confirmation that is no note yet: the job is paused before housekeeping makes the note, a refusal text stops the lane, and the marker is
// gone with the stop (an ordinary waiting row, tries and place kept, the counters right). After the rest the next "invalid" is the first again.
// The second round (ms_invalid_confirmed_again) is a second check again with its first refusal remembered, behind the rest; the whole pass
// is in email_validation_mailserver_second_pg_test.go.
func TestMailHoles_AConfirmationThatIsNoNoteYetIsTakenBackToo(t *testing.T) {
	t.Parallel()
	b := mailInvalidBed(t)
	dead := refusedFile(1, 3)
	res := b.upload("dead", dead...)
	b.runRestarting(res.JobID, 100, 20*time.Second, func() bool { return b.laneGate().MailInvalidStreak == 3 })
	require.Equal(t, 3, b.laneGate().MailInvalidStreak, "%s", b.log.text())
	n, err := b.repo.ConfirmMailInvalid(b.ctx, evWS, b.clock.Now())
	require.NoError(t, err)
	require.Equal(t, 3, n)
	// One of them is of the second round: its first refusal was confirmed before (what housekeeping does not touch).
	b.exec(`UPDATE email_validation_rows SET reason_code = $3 WHERE job_id = $1 AND email = $2`, res.JobID, dead[2], domain.EmailValidationReasonMSInvalidConfirmedAgain)
	b.setJobState(res.JobID, "paused") // before housekeeping decides them
	for _, email := range dead[:2] {
		d := b.detail(res.JobID, email)
		require.Equal(t, domain.EmailValidationReasonMSInvalidConfirmed, d.Reason, email)
		require.Equal(t, domain.EmailValidationRowWaiting, d.State, email)
	}

	b.say("transient: 550 5.7.1 Service unavailable, client host blocked")
	stopper := b.upload("blocked", "mmerr1@hotmail.com")
	b.untilMailStopped()
	gate := b.laneGate()
	require.Equal(t, domain.EmailValidationMailStopRefused, gate.Mail.StopReason, "%s", b.log.text())
	for _, email := range dead[:2] {
		d := b.detail(res.JobID, email)
		assert.Equal(t, domain.EmailValidationRowWaiting, d.State, "an ordinary waiting row again: %s", email)
		assert.Empty(t, d.Reason, "the marker is gone: %s", email)
		assert.Nil(t, d.RetryAt, "and the time: %s", email)
		assert.Zero(t, d.Attempts, "tries kept: %s", email)
	}
	d := b.detail(res.JobID, dead[2])
	assert.Equal(t, domain.EmailValidationReasonMSInvalidOnce, d.Reason, "the second round is a second check again: its first refusal is remembered")
	assert.Equal(t, domain.EmailValidationRowRetry, d.State)
	require.NotNil(t, d.RetryAt)
	assert.False(t, d.RetryAt.Before(gate.Mail.RestUntil.Add(domain.EmailValidationLaneRetryAfterRest)), "behind the rest")
	b.countersAddUp(res.JobID)

	// The job goes on after the rest: the next "invalid" of the two is the first again, no note began after the stop.
	b.cancelOthers(res.JobID)
	b.say("")
	b.probe.mu.Lock()
	b.probe.mailError = nil
	b.probe.mu.Unlock()
	_ = stopper
	b.setJobState(res.JobID, "running")
	b.clock.t = gate.Mail.RestUntil.Add(time.Minute)
	b.runRestarting(res.JobID, 1, 0, nil)
	require.False(t, b.laneGate().Mail.Stopped, "the lane went on by itself")
	b.runRestarting(res.JobID, 200, 20*time.Second, func() bool {
		return b.detail(res.JobID, dead[0]).Reason == domain.EmailValidationReasonMSInvalidWaiting && b.detail(res.JobID, dead[1]).Reason == domain.EmailValidationReasonMSInvalidWaiting
	})
	for _, email := range dead[:2] {
		d := b.detail(res.JobID, email)
		assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, d.Reason, "the first refusal again, not a second: %s\n%s", email, b.log.text())
		assert.Equal(t, domain.EmailValidationRowWaiting, d.State, email)
	}
	assert.Zero(t, b.job(res.JobID).Rejected, "the one of the second round is asked again, not rejected without a question")
	assert.Equal(t, domain.EmailValidationRowRetry, b.detail(res.JobID, dead[2]).State, "its second check is not due yet")
	b.countersAddUp(res.JobID)
}

// 3. A pending proof always ends. The first proving mailbox is refused and the second answers, for ever, with the special answer's shape (which
// can't be read for a mailbox at hotmail.com): each answer counts as one silent check, so the lane stops for silence and rests after the usual
// number, and after the rest the import ends. With nothing pending that answer counts nowhere (as before).
func TestMailHoles_APendingProofEndsWhenTheSecondAnswersWithTheSpecialShapeForEver(t *testing.T) {
	t.Parallel()
	b, people, _ := proofBed(t, 20)
	newest, next := people[19], people[18]
	b.answerBy(newest, "mmrefused")
	b.answerBy(next, "mmspecial")
	dead := refusedFile(1, 8)
	res := b.upload("dead", dead...)

	b.runRestarting(res.JobID, 600, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
	gate := b.laneGate()
	require.True(t, gate.Mail.Stopped, "the pending proof ends in a rest\n%s", b.log.text())
	assert.Empty(t, gate.Mail.StopReason, "silence: the usual count")
	assert.False(t, gate.MailProofPending, "the stop ended it")
	assert.Equal(t, 6, gate.Mail.StoppedSilent, "after the usual number of silent checks")
	assert.Equal(t, 2, b.probe.askedFor(newest), "the refused one is asked once as proof (once more than when it passed)")
	assert.Zero(t, b.job(res.JobID).Rejected)
	b.countersAddUp(res.JobID)

	// After the rest nobody is stuck: the import ends, whatever the second still answers.
	b.clock.t = gate.Mail.RestUntil.Add(time.Minute)
	b.runRestarting(res.JobID, 5000, 30*time.Minute, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
	b.countersAddUp(res.JobID)
}

// 3, the other side: with no first refusal pending an answer of that shape counts nowhere, as it did.
func TestMailHoles_WithNothingPendingTheSpecialShapeCountsNowhere(t *testing.T) {
	t.Parallel()
	b, people, _ := proofBed(t, 20)
	b.answerBy(people[19], "mmspecial")
	res := b.upload("dead", refusedFile(1, 8)...)
	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool { return b.probe.askedFor(people[19]) >= 2 })
	require.GreaterOrEqual(t, b.probe.askedFor(people[19]), 2, "asked as proof: %s", b.log.text())
	gate := b.laneGate()
	assert.False(t, gate.MailProofPending)
	assert.False(t, gate.Mail.Stopped, "%s", b.log.text())
	assert.Zero(t, gate.Mail.ASilent, "no silent check counted for it")
}

// 4. The day's limit of 50 stops the lane at about 02:15 UTC: the rest is 12 hours, which would end the same day, so it ends at 00:00 UTC, when the
// count starts anew. One stop for that day, 50 more pass the next day, and the import ends. The hours stay 12.
func TestMailHoles_TheRestOfTheDaysLimitEndsNotBeforeTheNextMidnight(t *testing.T) {
	t.Parallel()
	eachWorker(t, func(t *testing.T, restart bool) {
		b := hotmailBed(t)
		first := b.intoHotmailReading(restart)
		b.each(restart, first, 100, 20*time.Second, func() bool { return b.job(first).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(first).State, "%s", b.log.text())
		stopsBefore := b.mailStops()

		// Early on the 13th. The reading ran out in the night; the day's count is of the 13th and starts from none.
		b.clock.t = time.Date(2026, 12, 13, 2, 0, 0, 0, time.UTC)
		people := mailFile("mmsafe", "hotmail.com", 101, 100)
		res := b.upload("two days", people...)
		done := func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished }
		b.each(restart, res.JobID, 3000, 20*time.Second, func() bool { return done() || b.laneGate().Mail.Stopped })
		gate := b.laneGate()
		require.True(t, gate.Mail.Stopped, "the limit stopped the lane\n%s", b.log.text())
		assert.Equal(t, domain.EmailValidationMailStopHotmailAccepts, gate.Mail.StopReason)
		assert.Equal(t, 50, gate.AcceptsAllPassedOn("2026-12-13"))
		assert.Equal(t, 12, gate.Mail.RestHours, "the hours are still 12: only the end moves")
		require.NotNil(t, gate.Mail.StoppedAt)
		assert.Equal(t, 2, gate.Mail.StoppedAt.UTC().Hour(), "the limit was reached at 02:xx UTC")
		midnight := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
		require.NotNil(t, gate.Mail.RestUntil)
		assert.Equal(t, midnight, gate.Mail.RestUntil.UTC(), "a rest that would end the same day ends at 00:00 UTC")
		assert.Contains(t, b.log.text(), "goes on by itself at "+midnight.Format(time.RFC3339), "the line says the real end")
		assert.Equal(t, stopsBefore+1, b.mailStops())

		// Not before: a minute before midnight nothing goes on. Then 50 more pass, the lane does not stop for the same day's limit again.
		b.clock.t = midnight.Add(-time.Minute)
		b.passes(3)
		assert.True(t, b.laneGate().Mail.Stopped, "still resting a minute before")
		assert.Equal(t, 50, b.acceptsAllByDay()["2026-12-13"])
		b.clock.t = midnight.Add(time.Minute)
		b.each(restart, res.JobID, 3000, 20*time.Second, func() bool { return done() || b.laneGate().Mail.Stopped })
		require.True(t, done(), "the import ends: %+v\n%s", b.job(res.JobID).Counts(), b.log.text())
		assert.Equal(t, stopsBefore+1, b.mailStops(), "one stop for the day's limit: never a second for the same day\n%s", b.log.text())
		byDay := b.acceptsAllByDay()
		assert.Equal(t, 50, byDay["2026-12-13"])
		assert.Equal(t, 50, byDay["2026-12-14"], "50 more pass the next day: %v", byDay)
		assert.Equal(t, 100, b.job(res.JobID).PassedRisky)
		b.countersAddUp(res.JobID)
	})
}
