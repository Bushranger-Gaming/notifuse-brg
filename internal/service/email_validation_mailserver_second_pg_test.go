package service_test

// Three ways to a wrong block in the mail-server way, and one more rule of the restart. Real PostgreSQL, the real worker (with a restart before
// every pass where the pass counts), a local checker. Never Microsoft.
//
//  1. A second confirmation made during a spell (ms_invalid_confirmed_again, not decided yet because the job is paused or the worker is held) is a
//     second check again when the spell is proven, with the first refusal remembered, as a second refusal that still waits is: wherever the notes are
//     taken back (a stop for refusals in a row, a refusal text, a refused proving mailbox). The other stops, a pause and a start by hand leave it.
//  2. The people housekeeping had rejected as invalid in the 12 hours before a proven spell are counted, said in the stop's log line and kept in
//     the status (rejected_before); a stop of another kind makes it 0.
//  3. ask_again_hours is 12 to 48.
//  4. A second check with a note is never moved earlier than its own time by a start by hand.

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// againBed: two people were refused, confirmed once (second checks), asked again after 12 hours, refused again and confirmed again by a good
// answer (ms_invalid_confirmed_again), and the job is paused before housekeeping decides them. Nobody else is in the job. They were asked twice.
func againBed(t *testing.T) (*evBed, string, []string) {
	t.Helper()
	b, jobID, dead := onceBed(t)
	b.clock.Advance(13 * time.Hour)
	b.runRestarting(jobID, 400, 20*time.Second, func() bool {
		for _, email := range dead {
			if b.detail(jobID, email).Reason != domain.EmailValidationReasonMSInvalidWaitingAgain {
				return false
			}
		}
		return true
	})
	for _, email := range dead {
		require.Equal(t, domain.EmailValidationReasonMSInvalidWaitingAgain, b.detail(jobID, email).Reason, "%s\n%s", email, b.log.text())
	}
	n, err := b.repo.ConfirmMailInvalid(b.ctx, evWS, b.clock.Now())
	require.NoError(t, err)
	require.Equal(t, len(dead), n)
	b.setJobState(jobID, "paused") // before housekeeping decides them
	b.requireConfirmedAgain(jobID, dead, "the bed")
	return b, jobID, dead
}

// requireConfirmedAgain: each is a second confirmation that waits for housekeeping, with its tries.
func (b *evBed) requireConfirmedAgain(jobID string, emails []string, what string) {
	b.t.Helper()
	for _, email := range emails {
		d := b.detail(jobID, email)
		assert.Equal(b.t, domain.EmailValidationRowWaiting, d.State, "%s: %s", what, email)
		assert.Equal(b.t, domain.EmailValidationReasonMSInvalidConfirmedAgain, d.Reason, "%s: %s", what, email)
		assert.Zero(b.t, d.Attempts, "%s: tries kept: %s", what, email)
		assert.Nil(b.t, d.RetryAt, "%s: %s", what, email)
	}
	assert.Equal(b.t, len(emails), b.job(jobID).Waiting, what)
	assert.Zero(b.t, b.job(jobID).Retry, what)
	b.countersAddUp(jobID)
}

// requireSecondChecksAgain: each is a second check again with its first refusal remembered, its tries kept, and due not before "due".
func (b *evBed) requireSecondChecksAgain(jobID string, emails []string, due time.Time, what string) {
	b.t.Helper()
	for _, email := range emails {
		d := b.detail(jobID, email)
		assert.Equal(b.t, domain.EmailValidationRowRetry, d.State, "%s: a second check again: %s", what, email)
		assert.Equal(b.t, domain.EmailValidationReasonMSInvalidOnce, d.Reason, "%s: the first refusal is remembered: %s", what, email)
		assert.Equal(b.t, domain.EmailValidationLaneMicrosoftMail, d.Lane, "%s: %s", what, email)
		assert.Zero(b.t, d.Attempts, "%s: tries kept: %s", what, email)
		require.NotNil(b.t, d.RetryAt, "%s: %s", what, email)
		assert.False(b.t, d.RetryAt.Before(due), "%s: due %s, not before %s: %s", what, d.RetryAt, due, email)
		assert.WithinDuration(b.t, due, *d.RetryAt, 10*time.Minute, "%s: and not much later: %s", what, email)
	}
	job := b.job(jobID)
	assert.Zero(b.t, job.Waiting, "%s: the counters moved with the rows", what)
	assert.Equal(b.t, len(emails), job.Retry, what)
	assert.Zero(b.t, job.Rejected, what)
	b.countersAddUp(jobID)
}

// stopSaying makes the mail server answer as before (no refusal text).
func (b *evBed) stopSaying() {
	b.probe.mu.Lock()
	b.probe.mailError = nil
	b.probe.mu.Unlock()
}

// goodMailboxes makes people pass at hotmail.com while the paused job waits: the newest is the mailbox that proves the lane.
func (b *evBed) goodMailboxes(n int) []string {
	b.t.Helper()
	people := mailFile("mmsafe", "hotmail.com", 1, n)
	res := b.upload("good", people...)
	b.runRestarting(res.JobID, 600, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(b.t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())
	require.Equal(b.t, n, b.job(res.JobID).PassedSafe)
	return people
}

// A spell's moment: what proves it, and when the rows are second checks again (not before) after it.
type spellMoment struct {
	name string
	// prove proves the spell and says when the second checks are due (not before): behind the rest, or two hours after the moment.
	prove func(b *evBed, jobID string) (due time.Time, restUntil time.Time)
	// proof is true for the moments of the mailbox that proves the lane: a good mailbox exists, and it confirms the people at the end of the import.
	proof bool
}

func spellMoments() []spellMoment {
	return []spellMoment{
		{name: "six refusals in a row", prove: func(b *evBed, jobID string) (time.Time, time.Time) {
			b.upload("six", refusedFile(11, 6)...)
			b.run(400, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
			gate := b.laneGate()
			require.True(b.t, gate.Mail.Stopped, "%s", b.log.text())
			require.Equal(b.t, domain.EmailValidationMailStopRefusals, gate.Mail.StopReason)
			return gate.Mail.RestUntil.Add(domain.EmailValidationLaneRetryAfterRest), *gate.Mail.RestUntil
		}},
		{name: "a refusal text", prove: func(b *evBed, jobID string) (time.Time, time.Time) {
			b.say("transient: 550 5.7.1 Service unavailable, client host blocked")
			b.upload("blocked", "mmerr1@hotmail.com")
			b.untilMailStopped()
			gate := b.laneGate()
			require.Equal(b.t, domain.EmailValidationMailStopRefused, gate.Mail.StopReason)
			return gate.Mail.RestUntil.Add(domain.EmailValidationLaneRetryAfterRest), *gate.Mail.RestUntil
		}},
		{name: "a refused proving mailbox whose next one is safe", proof: true, prove: func(b *evBed, jobID string) (time.Time, time.Time) {
			people := b.goodMailboxes(20)
			b.answerBy(people[19], "mmrefused")
			b.upload("proof", refusedFile(31, 8)...)
			at := b.clock.Now()
			b.runRestarting(jobID, 400, 20*time.Second, func() bool { return b.laneGate().MailProofRefused != "" })
			gate := b.laneGate()
			require.Equal(b.t, people[19], gate.MailProofRefused, "%s", b.log.text())
			require.False(b.t, gate.Mail.Stopped, "no stop: the next one was safe\n%s", b.log.text())
			require.False(b.t, gate.MailProofPending, "the next one answered")
			return at.Add(domain.EmailValidationLaneRetryAfterRest), time.Time{}
		}},
		{name: "both proving mailboxes refused", proof: true, prove: func(b *evBed, jobID string) (time.Time, time.Time) {
			// The first proving mailbox is refused (the notes are taken back and the second confirmations made second checks again at that
			// moment, with the first refusal pending); the next one is refused too, and the stop must not take them back a second time.
			people := b.goodMailboxes(20)
			b.answerBy(people[19], "mmrefused", "mmsafe")
			b.answerBy(people[18], "mmrefused", "mmsafe")
			b.upload("proof", refusedFile(31, 8)...)
			b.runRestarting(jobID, 400, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
			gate := b.laneGate()
			require.True(b.t, gate.Mail.Stopped, "%s", b.log.text())
			require.Equal(b.t, domain.EmailValidationMailStopRefusals, gate.Mail.StopReason)
			return gate.Mail.RestUntil.Add(domain.EmailValidationLaneRetryAfterRest), *gate.Mail.RestUntil
		}},
	}
}

// Rule 1. A second confirmation made during a spell is asked again after it is proven: a good answer passes the person, "invalid" confirmed rejects
// them. The refusal text and the six refusals rest the lane (second checks behind the rest); the refused proving mailbox does not (two hours later).
func TestMailSecond_ASecondConfirmationMadeDuringASpellIsAskedAgainAfterIt(t *testing.T) {
	t.Parallel()
	for _, moment := range spellMoments() {
		for _, outcome := range []string{"a good answer passes them", "invalid confirmed rejects them"} {
			t.Run(moment.name+"/"+outcome, func(t *testing.T) {
				t.Parallel()
				b, jobID, dead := againBed(t)
				due, rest := moment.prove(b, jobID)
				b.requireSecondChecksAgain(jobID, dead, due, "after the spell")
				for _, email := range dead {
					assert.Equal(t, 2, b.probe.askedFor(email), "asked twice before: %s", email)
				}

				// The import goes on after the rest (or at once, for the lane that never stopped); the others are no more wanted.
				b.cancelOthers(jobID)
				b.stopSaying()
				b.setJobState(jobID, "running")
				if !rest.IsZero() {
					b.clock.t = rest.Add(time.Minute)
					b.runRestarting(jobID, 1, 0, nil)
					require.False(t, b.laneGate().Mail.Stopped, "the lane went on by itself")
				}
				b.clock.t = due.Add(time.Hour)
				if outcome == "a good answer passes them" {
					for _, email := range dead {
						b.answerBy(email, "mmsafe")
					}
					b.untilJobFinished(jobID)
					for _, email := range dead {
						row := b.rowState(jobID, email)
						assert.Equal(t, domain.EmailValidationRowPassed, row.State, "a good answer passes them: %s\n%s", email, b.log.text())
						assert.GreaterOrEqual(t, b.probe.askedFor(email), 3, "asked again (a safe at hotmail.com waits for its control first, so it may be asked more than once): %s", email)
					}
					assert.Zero(t, b.job(jobID).Rejected)
					b.countersAddUp(jobID)
					return
				}
				if moment.proof {
					// A good mailbox exists: it confirms them at the end of the import, and only then are they rejected.
					b.untilJobFinished(jobID)
				} else {
					b.secondRefusalThenReject(jobID, dead, 3)
				}
				for _, email := range dead {
					row := b.rowState(jobID, email)
					assert.Equal(t, domain.EmailValidationRowRejected, row.State, "invalid, confirmed, rejects them: %s\n%s", email, b.log.text())
					assert.Equal(t, domain.EmailValidationReasonInvalid, row.ReasonCode, email)
					assert.GreaterOrEqual(t, b.probe.askedFor(email), 3, "asked again: %s", email)
				}
				assert.Equal(t, len(dead), b.job(jobID).Rejected)
				b.countersAddUp(jobID)
			})
		}
	}
}

// Rule 1, at the repository: where takeBackYoungNotes runs, and the counters move with the rows, in the same transaction, by job.
func TestMailSecond_TheCountersMoveWithTheRowsInEveryJob(t *testing.T) {
	t.Parallel()
	b, firstJob, first := againBed(t)
	// A second job with the same kind of people: asked twice, refused twice and confirmed, paused too.
	second := refusedFile(41, 2)
	res := b.upload("second", second...)
	b.runRestarting(res.JobID, 100, 20*time.Second, func() bool { return b.laneGate().MailInvalidStreak == 2 })
	n, err := b.repo.ConfirmMailInvalid(b.ctx, evWS, b.clock.Now())
	require.NoError(t, err)
	require.Equal(t, 2, n)
	b.setJobState(res.JobID, "paused")
	b.exec(`UPDATE email_validation_rows SET reason_code = $2 WHERE job_id = $1`, res.JobID, domain.EmailValidationReasonMSInvalidConfirmedAgain)
	b.requireConfirmedAgain(res.JobID, second, "the second job")

	require.NoError(t, b.repo.NoteMailProofRefused(b.ctx, evWS, "mmsafe1@hotmail.com", b.clock.Now()))
	due := b.clock.Now().Add(domain.EmailValidationLaneRetryAfterRest)
	b.requireSecondChecksAgain(firstJob, first, due, "the first job")
	b.requireSecondChecksAgain(res.JobID, second, due, "the second job")
}

// Rule 1: the other stops, a pause and a start by hand leave a second confirmation as it is: housekeeping decides it when the job goes on.
func TestMailSecond_TheOtherEventsLeaveASecondConfirmation(t *testing.T) {
	t.Parallel()
	events := map[string]func(b *evBed, jobID string){
		"a stop by silence": func(b *evBed, jobID string) {
			b.upload("silent", msSilent(1, 6)...)
			b.untilMailStopped()
			require.Empty(b.t, b.laneGate().Mail.StopReason)
		},
		"a stop by the control at hotmail.com": func(b *evBed, jobID string) {
			b.exec(`UPDATE email_validation_state SET mail_hotmail_control_check_id = NULL`)
			b.setMadeUpHotmail("safe")
			b.upload("accepts", "mmsafe1@hotmail.com")
			b.untilMailStopped()
			require.Equal(b.t, domain.EmailValidationMailStopHotmailAccepts, b.laneGate().Mail.StopReason)
		},
		"the day's limit of the accepts-all reading": func(b *evBed, jobID string) {
			stop, err := b.repo.PassAcceptsAll(b.ctx, evWS, b.clock.Now(), "2026-12-13", 0, b.mailSettings().MailRestsOf())
			require.NoError(b.t, err)
			require.True(b.t, stop.Stopped)
		},
		"a pause": func(b *evBed, jobID string) {
			b.pauseMicrosoft(true)
			b.runRestarting(jobID, 3, 20*time.Second, nil)
			b.pauseMicrosoft(false)
		},
		"a start by hand": func(b *evBed, jobID string) {
			_, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), domain.EmailValidationMailStopHotmailAccepts, b.mailSettings().MailRestsOf())
			require.NoError(b.t, err)
			b.clock.Advance(time.Minute)
			require.NoError(b.t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "Microsoft answers us again", "", 0))
		},
		"the end of a rest": func(b *evBed, jobID string) {
			stop, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), domain.EmailValidationMailStopHotmailAccepts, b.mailSettings().MailRestsOf())
			require.NoError(b.t, err)
			b.clock.t = stop.RestUntil.Add(time.Minute)
			b.runRestarting(jobID, 2, 0, nil)
			require.False(b.t, b.laneGate().Mail.Stopped)
		},
	}
	for name, event := range events {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b, jobID, dead := againBed(t)
			event(b, jobID)
			b.cancelOthers(jobID)
			b.requireConfirmedAgain(jobID, dead, name)
		})
	}
}

// ---- rule 2 -----------------------------------------------------------------------------------------------

// rejectedBed: n people were rejected as invalid a moment ago (refused, confirmed, asked again, refused and confirmed again), and the lane is
// quiet. They are the rows of a job that is finished.
func rejectedBed(t *testing.T, n int) (*evBed, string, []string) {
	t.Helper()
	b := mailInvalidBed(t)
	early := refusedFile(51, n)
	res := b.upload("early", early...)
	b.runRestarting(res.JobID, 100, 20*time.Second, func() bool { return b.laneGate().MailInvalidStreak == n })
	require.Equal(t, n, b.laneGate().MailInvalidStreak, "%s", b.log.text())
	c, err := b.repo.ConfirmMailInvalid(b.ctx, evWS, b.clock.Now())
	require.NoError(t, err)
	require.Equal(t, n, c)
	b.untilOnce(res.JobID, early, 10, 20*time.Second)
	b.secondRefusalThenReject(res.JobID, early, 2)
	require.Equal(t, n, b.job(res.JobID).Rejected)
	return b, res.JobID, early
}

const rejectedBeforeSaid = "people were rejected on a second confirmation in the 12 hours before; look at them"

// Rule 2: counted at the three moments, said in the log line of each, kept in the status.
func TestMailSecond_ThePeopleRejectedBeforeASpellAreCountedAndSaid(t *testing.T) {
	t.Parallel()
	for _, moment := range spellMoments() {
		t.Run(moment.name, func(t *testing.T) {
			t.Parallel()
			b, earlyJob, _ := rejectedBed(t, 3)
			// Where the spell is proven there is a person on a second confirmation or none: the job of the bed.
			dead := refusedFile(61, 2)
			res := b.upload("dead", dead...)
			b.setJobState(res.JobID, "paused")
			_, _ = moment.prove(b, res.JobID)
			require.Equal(t, 3, b.job(earlyJob).Rejected)

			gate := b.laneGate()
			assert.Equal(t, 3, gate.Mail.RejectedBefore, "the three rejected people of the 12 hours before: %s", b.log.text())
			assert.Contains(t, b.log.text(), "3 "+rejectedBeforeSaid)
			assert.NotContains(t, b.log.text(), "email", "no address in it")
			assert.NotContains(t, b.log.text(), "@", "no address in it")
			status, err := b.svc.Status(b.ctx, evWS)
			require.NoError(t, err)
			require.NotNil(t, status.MicrosoftMailLane)
			assert.Equal(t, 3, status.MicrosoftMailLane.RejectedBefore)
			raw, err := json.Marshal(status.MicrosoftMailLane)
			require.NoError(t, err)
			assert.Contains(t, string(raw), `"rejected_before":3`)
			assert.NotContains(t, string(raw), "@", "no address in the status")
		})
	}
}

// Rule 2: nothing is said when none was rejected (the sentence is not in the line, the status omits the number).
func TestMailSecond_WithNoOneRejectedBeforeNothingIsSaid(t *testing.T) {
	t.Parallel()
	for _, moment := range spellMoments() {
		t.Run(moment.name, func(t *testing.T) {
			t.Parallel()
			b, jobID, _ := againBed(t)
			_, _ = moment.prove(b, jobID)
			assert.Zero(t, b.laneGate().Mail.RejectedBefore)
			assert.NotContains(t, b.log.text(), "rejected on a second confirmation")
			status, err := b.svc.Status(b.ctx, evWS)
			require.NoError(t, err)
			require.NotNil(t, status.MicrosoftMailLane)
			raw, err := json.Marshal(status.MicrosoftMailLane)
			require.NoError(t, err)
			assert.NotContains(t, string(raw), "rejected_before", "omitted at 0")
		})
	}
}

// Rule 2: what is counted. The lane's rows rejected as invalid with checked_at in the 12 hours before the spell; not older ones, not another lane's, not another
// reason's (in_doubt). A stop of another kind sets it to 0; the next proven spell writes it anew.
func TestMailSecond_OnlyTheLanesInvalidRejectsOfTheLast12HoursAreCounted(t *testing.T) {
	t.Parallel()
	b, jobID, early := rejectedBed(t, 5)
	set := func(email, what string, args ...any) {
		b.exec(`UPDATE email_validation_rows SET `+what+` WHERE job_id = $1 AND email = $2`, append([]any{jobID, email}, args...)...)
	}
	now := b.clock.Now()
	set(early[0], `checked_at = $3`, now.Add(-11*time.Hour))
	set(early[1], `checked_at = $3`, now.Add(-time.Minute))
	set(early[2], `checked_at = $3`, now.Add(-13*time.Hour)) // too old
	set(early[3], `lane = 'web'`)                            // another lane
	set(early[4], `reason_code = 'in_doubt'`)                // another reason

	stop, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, now, domain.EmailValidationMailStopRefusalsText(6), b.mailSettings().MailRestsOf())
	require.NoError(t, err)
	require.True(t, stop.Stopped)
	assert.Equal(t, 2, stop.RejectedBefore, "the two of the last 12 hours")
	assert.Equal(t, 2, b.laneGate().Mail.RejectedBefore)

	// A stop of another kind: 0.
	require.NoError(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "Microsoft answers us again", "", 0))
	other, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, now, domain.EmailValidationMailStopHotmailAccepts, b.mailSettings().MailRestsOf())
	require.NoError(t, err)
	require.True(t, other.Stopped)
	assert.Zero(t, other.RejectedBefore)
	assert.Zero(t, b.laneGate().Mail.RejectedBefore, "a stop of another kind makes it 0")
	status, err := b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	raw, err := json.Marshal(status.MicrosoftMailLane)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "rejected_before")

	// The next proven spell writes it anew.
	require.NoError(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "Microsoft answers us again", "", 0))
	set(early[2], `checked_at = $3`, now.Add(-time.Hour))
	again, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, now, domain.EmailValidationMailStopRefused, b.mailSettings().MailRestsOf())
	require.NoError(t, err)
	require.True(t, again.Stopped)
	assert.Equal(t, 3, again.RejectedBefore)
	assert.Equal(t, 3, b.laneGate().Mail.RejectedBefore)
	b.countersAddUp(jobID)
}

// ---- rule 4 -----------------------------------------------------------------------------------------------

// Rule 4: ask_again_hours 48 and second_try_hours 12. A note made at T, a stop for silence, a start by hand at T+3h: the note's second question comes at
// T+48h, not before, and it does come then (the second "invalid" is the second round of the wait). A second check without a note (its time T+40h, beyond
// the upper bound) is moved as now: to the start + 12 hours.
func TestMailSecond_AStartByHandNeverMovesANoteEarlierThanItsOwnTime(t *testing.T) {
	t.Parallel()
	b := mailNumbersBed(t, func(m *domain.EmailValidationMicrosoftMailServer) { m.AskAgainHours, m.SecondTryHours = 48, 12 })
	dead, good := refusedFile(1, 2), mailFile("mmsafe", "hotmail.com", 1, 6)
	res := b.upload("dead", append(append([]string{}, dead...), good...)...)
	b.run(400, 20*time.Second, func() bool { return b.probe.askedFor(good[0]) >= 1 })
	b.run(2, 20*time.Second, nil)
	made := b.clock.Now() // T
	for _, email := range dead {
		d := b.detail(res.JobID, email)
		require.Equal(t, domain.EmailValidationReasonMSInvalidOnce, d.Reason, "%s\n%s", email, b.log.text())
		require.NotNil(t, d.RetryAt)
		require.WithinDuration(t, made.Add(48*time.Hour), *d.RetryAt, 10*time.Minute, email)
	}
	noted := map[string]time.Time{}
	for _, email := range dead {
		noted[email] = *b.detail(res.JobID, email).RetryAt
	}
	// A second check without a note, due at T+40h: beyond restart + second_try_hours.
	plain := msSilent(1, 1)[0]
	other := b.upload("plain", plain)
	b.run(10, 20*time.Second, func() bool { return b.detail(other.JobID, plain).State == domain.EmailValidationRowRetry })
	require.Equal(t, domain.EmailValidationRowRetry, b.detail(other.JobID, plain).State, "%s", b.log.text())
	b.exec(`UPDATE email_validation_rows SET retry_at = $3 WHERE job_id = $1 AND email = $2`, other.JobID, plain, made.Add(40*time.Hour))

	// A stop for silence, and the start by hand at T+3h.
	_, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, made.Add(time.Hour), "", b.mailSettings().MailRestsOf())
	require.NoError(t, err)
	restart := made.Add(3 * time.Hour)
	b.clock.t = restart
	require.NoError(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "Microsoft answers us again", "", 0))

	for _, email := range dead {
		d := b.detail(res.JobID, email)
		assert.Equal(t, domain.EmailValidationReasonMSInvalidOnce, d.Reason, email)
		require.NotNil(t, d.RetryAt, email)
		assert.True(t, noted[email].Equal(*d.RetryAt), "asked at T+48h, not before: %s is %s, was %s", email, d.RetryAt, noted[email])
	}
	p := b.detail(other.JobID, plain)
	require.NotNil(t, p.RetryAt)
	assert.True(t, p.RetryAt.Equal(restart.Add(12*time.Hour)), "a second check without a note is moved as now: %s", p.RetryAt)
	b.countersAddUp(res.JobID)
	b.countersAddUp(other.JobID)

	// Nobody asks the notes before T+48h.
	b.clock.t = made.Add(47 * time.Hour)
	b.runRestarting(res.JobID, 5, 20*time.Second, nil)
	for _, email := range dead {
		assert.Equal(t, 1, b.probe.askedFor(email), "not asked before T+48h: %s", email)
	}

	// Soon after T+48h the note's own time is there and they are asked. "Invalid" again is the second round of the
	// wait: nobody is rejected, they wait for a later good answer as before.
	b.clock.t = made.Add(48*time.Hour + time.Minute)
	b.runRestarting(res.JobID, 200, 20*time.Second, func() bool {
		for _, email := range dead {
			if b.probe.askedFor(email) < 2 {
				return false
			}
		}
		return true
	})
	for _, email := range dead {
		assert.Equal(t, 2, b.probe.askedFor(email), "asked after T+48h: %s", email)
		d := b.detail(res.JobID, email)
		assert.Equal(t, domain.EmailValidationRowWaiting, d.State, "%s\n%s", email, b.log.text())
		assert.Equal(t, domain.EmailValidationReasonMSInvalidWaitingAgain, d.Reason, "the second round of the wait: %s\n%s", email, b.log.text())
	}
	job := b.job(res.JobID)
	assert.Equal(t, len(dead), job.Waiting, "the counters say the second round: they wait again")
	assert.Zero(t, job.Retry)
	assert.Zero(t, job.Rejected, "still nobody")
	b.countersAddUp(res.JobID)
}
