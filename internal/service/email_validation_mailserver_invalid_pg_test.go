package service_test

// "Invalid" never rejects at once. When Microsoft's mail server refuses OUR server, Reacher says "invalid" with no text
// (issue #1684, testdata/ms-answers/refused.json: only is_deliverable false), exactly as for a dead mailbox. So an
// "invalid" of the mail-server lane makes the person wait undecided, and only a later good answer of the lane
// (safe, or the special answer) confirms it: a risky one does not (see TestMailRisky_*). Real PostgreSQL, a local checker with the real replies.

import (
	"fmt"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countersAddUp: the job's counters are what its rows say, and they add up to the total.
func (b *evBed) countersAddUp(jobID string) {
	b.t.Helper()
	stored := b.job(jobID)
	counted, err := b.repo.RecountJob(b.ctx, evWS, jobID)
	require.NoError(b.t, err)
	assert.Equal(b.t, counted.Staged, stored.Staged, "staged")
	assert.Equal(b.t, counted.Waiting, stored.Waiting, "waiting")
	assert.Equal(b.t, counted.Retry, stored.Retry, "retry")
	assert.Equal(b.t, counted.Approved, stored.Approved, "approved")
	assert.Equal(b.t, counted.PassedSafe, stored.PassedSafe, "passed safe")
	assert.Equal(b.t, counted.PassedRisky, stored.PassedRisky, "passed risky")
	assert.Equal(b.t, counted.NotChecked, stored.NotChecked, "not checked")
	assert.Equal(b.t, counted.Rejected, stored.Rejected, "rejected")
	assert.Equal(b.t, counted.Cancelled, stored.Cancelled, "cancelled")
	sum := stored.Staged + stored.Waiting + stored.Retry + stored.PassedSafe + stored.PassedRisky + stored.Skipped + stored.NotChecked +
		stored.Rejected + stored.AlreadyInCRM + stored.Cancelled + stored.Suppressed
	assert.Equal(b.t, stored.Total, sum, "the counters add up to the total: %+v", stored.Counts())
}

// restart is a server that starts: a new worker on the same database, which keeps nothing in memory.
func (b *evBed) restart() {
	w := service.NewEmailValidationWorker(b.svc, b.checker, b.importer, b.log)
	w.SetClock(b.clock.Now)
	b.worker = w
}

// runRestarting is run with a restart before every pass and the counters checked after it.
func (b *evBed) runRestarting(jobID string, passes int, step time.Duration, done func() bool) {
	b.t.Helper()
	for i := 0; i < passes; i++ {
		b.restart()
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.countersAddUp(jobID)
		if done != nil && done() {
			return
		}
		b.clock.Advance(step)
	}
}

func refusedFile(from, n int) []string { return mailFile("mmrefused", "hotmail.com", from, n) }

// mailInvalidBed asks hotmail.com by the mail server; the control inbox has answered safe, so a confirmed "invalid" may be acted on.
func mailInvalidBed(t *testing.T) *evBed {
	t.Helper()
	b := newEvBed(t, "UTC", evMailSettings(true, true, 4))
	require.NoError(t, b.repo.RecordCanary(b.ctx, evWS, b.clock.Now(), true))
	return b
}

// An "invalid" rejects nobody before a later good answer of Microsoft: the person waits undecided, keeping the
// tries and the place; the next good answer confirms it, and it is decided WITHOUT being asked again, through the
// whole trust guard, as rejected. The job's counters stay right after every pass, with a restart before each.
func TestMailInvalid_NobodyIsRejectedBeforeALaterGoodAnswer(t *testing.T) {
	b := mailInvalidBed(t)
	refused, good := refusedFile(1, 3), mailFile("mmsafe", "hotmail.com", 1, 10)
	res := b.upload("invalid", append(append([]string{}, refused...), good...)...)

	// The first three asked are the refused ones (the file's order): nothing is decided.
	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool { return b.probe.askedFor(refused[2]) >= 1 })
	require.Equal(t, 1, b.probe.askedFor(refused[2]), "%s", b.log.text())
	for _, email := range refused {
		d := b.detail(res.JobID, email)
		assert.Equal(t, domain.EmailValidationRowWaiting, d.State, "undecided: %s", email)
		assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, d.Reason, email)
		assert.Zero(t, d.Attempts, "no try is used: %s", email)
		assert.Equal(t, domain.EmailValidationLaneMicrosoftMail, d.Lane, email)
		require.NotNil(t, d.RetryAt, "not claimed by anybody: %s", email)
		assert.True(t, d.RetryAt.After(b.clock.Now().Add(23*time.Hour)), "far ahead: %s", email)
	}
	assert.Zero(t, b.job(res.JobID).Rejected, "nobody is rejected on an answer that may be a refusal of us")
	assert.Zero(t, b.job(res.JobID).RejectReasons[domain.EmailValidationReasonInvalid])
	assert.Equal(t, 3, b.laneGate().MailInvalidStreak, "three in a row")

	// The next good answer confirms all of them; they are decided without being asked again, through the whole
	// guard: the control inbox, which answered safe an hour ago, is asked first.
	b.exec(`UPDATE email_validation_state SET canary_at = $1`, b.clock.Now().Add(-time.Hour))
	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool { return b.probe.askedFor(good[0]) >= 1 })
	b.runRestarting(res.JobID, 2, 20*time.Second, nil)
	// Confirmed by the first good answer, but nobody is rejected on one refusal: each is a second check due in an hour.
	b.requireOnce(res.JobID, refused)
	assert.Zero(t, b.job(res.JobID).Rejected, "not rejected by the first confirmation")
	assert.Zero(t, b.probe.askedFor(good[5]), "at once, not at the end of the file")
	b.untilJobFinished(res.JobID)
	for _, email := range refused {
		row := b.rowState(res.JobID, email)
		assert.Equal(t, domain.EmailValidationRowRejected, row.State, email)
		assert.Equal(t, domain.EmailValidationReasonInvalid, row.ReasonCode, email)
		assert.Equal(t, 2, b.probe.askedFor(email), "asked once more, refused again and confirmed again, then rejected: %s", email)
		assert.Equal(t, 1, b.detail(res.JobID, email).Attempts, "the check it was asked with is its try")
	}
	job := b.job(res.JobID)
	assert.Equal(t, 3, job.Rejected)
	assert.Equal(t, map[string]int{domain.EmailValidationReasonInvalid: 3}, job.RejectReasons)
	assert.Equal(t, 10, job.PassedSafe)
	assert.Zero(t, b.laneGate().MailInvalidStreak, "a good answer starts the count again")
	b.countersAddUp(res.JobID)
	assert.GreaterOrEqual(t, b.probe.askedFor(domain.EmailValidationTestAddress), 1, "the control inbox was asked by the guard")
}

// The made-up refusal by itself, with no good answer and no mailbox that passed before: six in a row count for nobody.
// The lane rests as after a stop with a reason of its own in the log and the status, and all six are asked again after
// the rest, as second checks: behind the first ones, with one try used.
func TestMailInvalid_SixInARowCountForNobodyAndTheLaneRests(t *testing.T) {
	b := mailInvalidBed(t)
	refused, tail := refusedFile(1, 6), mailFile("mmsafe", "hotmail.com", 1, 4)
	res := b.upload("six", append(append([]string{}, refused...), tail...)...)
	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
	gate := b.laneGate()
	require.True(t, gate.Mail.Stopped, "%s", b.log.text())
	assert.Equal(t, domain.EmailValidationMailStopRefusals, gate.Mail.StopReason)
	assert.Equal(t, "6 refusals in a row: Microsoft may be refusing us", gate.Mail.StopReason)
	assert.Equal(t, 12, gate.Mail.RestHours)
	assert.Zero(t, gate.MailInvalidStreak, "the count starts over")
	assert.Zero(t, gate.Mail.StoppedOf, "a stop that is no count of checks without an answer")
	assert.Contains(t, b.log.text(), "6 refusals in a row: Microsoft may be refusing us")
	assert.NotContains(t, b.log.text(), "mmrefused", "no address in the log")
	for _, email := range refused {
		d := b.detail(res.JobID, email)
		assert.Equal(t, domain.EmailValidationRowWaiting, d.State, email)
		require.NotNil(t, d.RetryAt, email)
		assert.Equal(t, gate.Mail.RestUntil.Unix(), d.RetryAt.Unix(), "freed when the rest is over: %s", email)
		assert.Zero(t, d.Attempts, email)
	}
	assert.Zero(t, b.job(res.JobID).Rejected, "nobody is rejected")
	b.countersAddUp(res.JobID)
	status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	require.NotNil(t, status.Validator.MicrosoftMailLane)
	assert.True(t, status.Validator.MicrosoftMailLane.Stopped)
	assert.Equal(t, "6 refusals in a row: Microsoft may be refusing us", status.Validator.MicrosoftMailLane.Text)
	assert.Empty(t, status.Validator.MicrosoftMailLane.StoppedBy, "no window stopped it")
	assert.Equal(t, domain.EmailValidationWaitingMicrosoftStopped, status.Job.WaitingReason)

	// After the rest all six are asked again (Microsoft answers us now), and are decided as what they are.
	asked := b.probe.count()
	b.probe.mu.Lock()
	b.probe.kind = func(email string) string {
		if email[:9] == "mmrefused" {
			return "mmsafe"
		}
		return ""
	}
	b.probe.mu.Unlock()
	b.clock.t = *gate.Mail.RestUntil
	b.restart()
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	for _, email := range refused {
		d := b.detail(res.JobID, email)
		assert.Equal(t, domain.EmailValidationRowRetry, d.State, "a second check, never confirmed: %s", email)
		assert.Equal(t, 1, d.Attempts, email)
	}
	b.runRestarting(res.JobID, 800, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
	for _, email := range refused {
		assert.Equal(t, 2, b.probe.askedFor(email), "asked again after the rest: %s", email)
		assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(res.JobID, email).State, email)
	}
	assert.Greater(t, b.probe.count(), asked)
	b.countersAddUp(res.JobID)
}

// Ten in a row and never a good answer: the lane stops, and stops again after its rest, but the import comes to its end:
// nobody is asked more than twice, and everybody ends in doubt, never as invalid and never added without a check.
func TestMailInvalid_TenInARowAndNeverAGoodOneEndInDoubt(t *testing.T) {
	b := mailInvalidBed(t)
	refused := refusedFile(1, 10)
	res := b.upload("ten", refused...)
	done := func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished }
	stops := 0
	for cycle := 0; cycle < 8 && !done(); cycle++ {
		b.runRestarting(res.JobID, 5000, time.Minute, func() bool { return done() || b.laneGate().Mail.Stopped })
		assert.Zero(t, b.job(res.JobID).RejectReasons[domain.EmailValidationReasonInvalid], "cycle %d: nobody is rejected as invalid", cycle)
		if gate := b.laneGate(); gate.Mail.Stopped {
			stops++
			require.Equal(t, domain.EmailValidationMailStopRefusals, gate.Mail.StopReason)
			b.clock.t = *gate.Mail.RestUntil
		}
	}
	require.True(t, done(), "the import ends: %+v\n%s", b.job(res.JobID).Counts(), b.log.text())
	assert.Greater(t, stops, 1)
	job := b.job(res.JobID)
	assert.Equal(t, map[string]int{domain.EmailValidationReasonInDoubt: 10}, job.RejectReasons)
	assert.Zero(t, job.NotChecked+job.PassedSafe+job.PassedRisky)
	for _, email := range refused {
		assert.LessOrEqual(t, b.probe.askedFor(email), 2, email)
	}
	b.countersAddUp(res.JobID)
}

// Eight dead mailboxes in a row in a file, after twenty that passed: before the sixth the newest that passed is asked again. It
// answers, so the dead ones are confirmed and the lane never stops.
func TestMailInvalid_DeadMailboxesInARowAreProvenByOneThatPassedBefore(t *testing.T) {
	b := mailInvalidBed(t)
	good, dead, tail := mailFile("mmsafe", "hotmail.com", 1, 20), refusedFile(1, 8), mailFile("mmsafe", "hotmail.com", 21, 2)
	res := b.upload("dead", append(append(append([]string{}, good...), dead...), tail...)...)
	// A minute at a time: the second check of a person refused once comes after 12 hours.
	b.runRestarting(res.JobID, 3000, time.Minute, func() bool {
		require.False(t, b.laneGate().Mail.Stopped, "%s", b.log.text())
		return b.job(res.JobID).State == domain.EmailValidationJobFinished
	})
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
	assert.Equal(t, 8, b.job(res.JobID).Rejected)
	assert.Equal(t, 22, b.job(res.JobID).PassedSafe)
	assert.Equal(t, 2, b.probe.askedFor(good[19]), "the newest that passed is asked again once, before the sixth")
	for _, email := range dead {
		assert.Equal(t, 2, b.probe.askedFor(email), "asked once more before it was rejected: %s", email)
	}
	b.countersAddUp(res.JobID)
}

// The same file while Microsoft refuses us: the mailbox that passed before is refused too (or the text says it), so the
// lane rests after the fifth, and nobody is rejected.
func TestMailInvalid_TheMailboxThatPassedBeforeShowsThatMicrosoftRefusesUs(t *testing.T) {
	for answer, reason := range map[string]string{"mmrefused": domain.EmailValidationMailStopRefusals, "mmerr": domain.EmailValidationMailStopRefused} {
		t.Run(answer, func(t *testing.T) {
			b := mailInvalidBed(t)
			b.say("transient: 550 5.7.1 Service unavailable, client host blocked")
			good, dead := mailFile("mmsafe", "hotmail.com", 1, 1), refusedFile(1, 8)
			seen := 0
			b.probe.mu.Lock()
			b.probe.kind = func(email string) string {
				if email == good[0] {
					if seen++; seen > 1 {
						return answer
					}
				}
				return ""
			}
			b.probe.mu.Unlock()
			res := b.upload("refused", append(append([]string{}, good...), dead...)...)
			b.runRestarting(res.JobID, 400, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
			gate := b.laneGate()
			require.True(t, gate.Mail.Stopped, "%s", b.log.text())
			assert.Equal(t, reason, gate.Mail.StopReason)
			assert.Zero(t, b.probe.askedFor(dead[5]), "the sixth person is not asked")
			assert.Zero(t, b.job(res.JobID).Rejected)
			assert.NotContains(t, b.log.text(), "mmsafe", "no address in the log")
			b.countersAddUp(res.JobID)
		})
	}
}

// The mailbox that is asked again is the newest that passed AND is still a contact nobody blocked: a deleted contact is never
// sent to the checker again, and one that bounced since would be refused and rest the lane. Then the next newest is taken.
func TestMailInvalid_OnlySomebodyWhoIsStillAContactIsAskedAgain(t *testing.T) {
	b := mailInvalidBed(t)
	people := append(mailFile("mmsafe", "hotmail.com", 1, 3), mailFile("mmspecial", "outlook.com", 4, 3)...)
	res := b.upload("proof", people...)
	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, 6, b.job(res.JobID).PassedSafe, "%s", b.log.text())
	expect := func(any, hotmail string) {
		t.Helper()
		got, ok, err := b.repo.NewestMailSafe(b.ctx, evWS, "")
		require.NoError(t, err)
		assert.Equal(t, any, got)
		assert.Equal(t, any != "", ok)
		got, ok, err = b.repo.NewestHotmailSafe(b.ctx, evWS, "")
		require.NoError(t, err)
		assert.Equal(t, hotmail, got)
		assert.Equal(t, hotmail != "", ok)
	}
	expect(people[5], people[2])
	b.exec(`DELETE FROM contacts WHERE email = ANY($1)`, pq.Array([]string{people[5], people[2]}))
	expect(people[4], people[1])
	b.exec(`INSERT INTO email_suppressions (email, cause) SELECT unnest($1::text[]), 'bounced'`, pq.Array([]string{people[4], people[1]}))
	expect(people[3], people[0])
	b.exec(`DELETE FROM contacts`)
	expect("", "")
}

// A job that is paused when refusals stop the lane and goes on only after the rest: its people are second checks then too.
func TestMailInvalid_APausedJobsPeopleAreSecondChecksAfterTheRestToo(t *testing.T) {
	b := mailInvalidBed(t)
	refused := refusedFile(1, 6)
	res := b.upload("paused", refused...)
	b.run(400, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
	until := *b.laneGate().Mail.RestUntil
	b.exec(`UPDATE email_validation_jobs SET state = 'paused' WHERE id = $1`, res.JobID)
	b.clock.t = until.Add(time.Hour)
	b.run(3, 20*time.Second, nil)
	require.False(t, b.laneGate().Mail.Stopped)
	n, err := b.repo.ConfirmMailInvalid(b.ctx, evWS, b.clock.Now())
	require.NoError(t, err)
	assert.Zero(t, n, "a good answer after the rest confirms none of them")
	b.exec(`UPDATE email_validation_jobs SET state = 'running' WHERE id = $1`, res.JobID)
	b.run(1, time.Second, nil)
	for _, email := range refused {
		assert.Equal(t, 1, b.detail(res.JobID, email).Attempts, email)
	}
	b.countersAddUp(res.JobID)
}

// While the lane rests a good answer confirms nobody: the check is from before the stop.
func TestMailInvalid_AGoodAnswerWhileTheLaneRestsConfirmsNobody(t *testing.T) {
	b := mailInvalidBed(t)
	refused := refusedFile(1, 6)
	res := b.upload("resting", refused...)
	b.run(400, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
	n, err := b.repo.ConfirmMailInvalid(b.ctx, evWS, b.clock.Now())
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(res.JobID, refused[0]).Reason)
}

// The checker is down for a day at the end of an import, while somebody waits for a confirmation: the hourly asking counts as
// one silent check at most, and the lane does not stop for it.
func TestMailInvalid_ACheckerThatIsDownForADayIsNotASilentMicrosoft(t *testing.T) {
	b := mailInvalidBed(t)
	res := b.upload("down", append(mailFile("mmsafe", "hotmail.com", 1, 2), refusedFile(1, 2)...)...)
	b.run(400, 20*time.Second, func() bool {
		return b.detail(res.JobID, "mmrefused2@hotmail.com").Reason == domain.EmailValidationReasonMSInvalidWaiting
	})
	before := b.laneChecks()
	b.probe.mu.Lock()
	b.probe.allFault = true
	b.probe.mu.Unlock()
	b.run(130, 10*time.Minute, nil)
	assert.False(t, b.laneGate().Mail.Stopped, "%s", b.log.text())
	assert.LessOrEqual(t, b.laneChecks()-before, 1)
	assert.Zero(t, b.job(res.JobID).Rejected)
}

// The checker hangs right after the control inbox answered: one person's check is counted as silence, then the inbox is asked
// afresh, and the lane does not rest for it.
func TestMailServer_ACheckerThatHangsDoesNotRestTheLane(t *testing.T) {
	b := mailInvalidBed(t)
	b.probe.mu.Lock()
	b.probe.allCut = true
	b.probe.mu.Unlock()
	b.upload("hangs", mailFile("mmsafe", "hotmail.com", 1, 12)...)
	b.run(60, 15*time.Second, nil)
	assert.False(t, b.laneGate().Mail.Stopped, "%s", b.log.text())
	assert.LessOrEqual(t, b.laneChecks(), 1)
}

// A good answer confirms only what came in before its check began.
func TestMailInvalid_AGoodAnswerConfirmsNothingThatCameAfterIt(t *testing.T) {
	b := mailInvalidBed(t)
	refused := refusedFile(1, 2)
	res := b.upload("later", refused...)
	b.runRestarting(res.JobID, 100, 20*time.Second, func() bool {
		return b.detail(res.JobID, refused[1]).Reason == domain.EmailValidationReasonMSInvalidWaiting
	})
	second := b.detail(res.JobID, refused[1]).RetryAt.Add(-domain.EmailValidationMailInvalidWait)
	n, err := b.repo.ConfirmMailInvalid(b.ctx, evWS, second.Add(-time.Second))
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, domain.EmailValidationReasonMSInvalidConfirmed, b.detail(res.JobID, refused[0]).Reason)
	assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(res.JobID, refused[1]).Reason)
}

// A job that is paused while the way of asking changes is moved with the others: after it goes on its people are asked
// the new way, and nobody stays in a lane that no one works.
func TestMailServer_APausedJobsPeopleAreMovedToo(t *testing.T) {
	b := mailInvalidBed(t)
	people := mailFile("msbrowser", "hotmail.com", 1, 3)
	b.pauseMicrosoft(true)
	res := b.upload("paused", people...)
	b.run(4, time.Second, nil)
	require.Equal(t, domain.EmailValidationLaneMicrosoftMail, b.detail(res.JobID, people[0]).Lane)
	b.exec(`UPDATE email_validation_jobs SET state = 'paused' WHERE id = $1`, res.JobID)
	b.pauseMicrosoft(false)
	b.setMail(false, false, 4)
	b.run(4, 20*time.Second, nil)
	b.exec(`UPDATE email_validation_jobs SET state = 'running' WHERE id = $1`, res.JobID)
	b.run(60, 31*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	assert.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s\n%s", b.detail(res.JobID, people[0]).Lane, b.log.text())
}

// The end of an import: the last five are invalid and nobody is left to ask. One mailbox that passed as safe before
// (the newest) is asked again, and a good answer confirms them.
func TestMailInvalid_TheEndOfAnImportAsksAMailboxThatPassedBefore(t *testing.T) {
	b := mailInvalidBed(t)
	good, refused := mailFile("mmsafe", "hotmail.com", 1, 12), refusedFile(1, 5)
	res := b.upload("end", append(append([]string{}, good...), refused...)...)
	b.runRestarting(res.JobID, 3000, time.Minute, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
	for _, email := range refused {
		assert.Equal(t, domain.EmailValidationRowRejected, b.rowState(res.JobID, email).State, email)
		assert.Equal(t, 2, b.probe.askedFor(email), "asked once more, not rejected on one refusal: %s", email)
	}
	// Exactly one of the ones that passed was asked again, and it is the newest of them: once for the first confirmation, once
	// for the second (an hour or more later, after the five were asked once more and refused again).
	var again []string
	for _, email := range good {
		if b.probe.askedFor(email) > 1 {
			again = append(again, email)
			assert.Equal(t, 3, b.probe.askedFor(email), email)
		}
	}
	assert.Equal(t, []string{good[len(good)-1]}, again, "the newest one that passed")
	gate := b.laneGate()
	require.NotNil(t, gate.MailConfirmAskedAt)
	assert.Zero(t, b.laneGate().MailInvalidStreak)
	assert.Equal(t, 12, b.job(res.JobID).PassedSafe, "the one asked again is no row: no figure moved")
	assert.Equal(t, 5, b.job(res.JobID).Rejected)
	b.countersAddUp(res.JobID)
	var checks int
	require.NoError(t, b.db.QueryRow(`SELECT COUNT(*) FROM email_validation_lane_checks WHERE lane = 'ms_mail'`).Scan(&checks))
	assert.Equal(t, 22, checks, "and in no window: 12 + 5 + 5 checks of people, none of the mailbox asked again")
}

// Nobody passed before, or the mailbox asked again gives no good answer: they are ordinary again after 24 hours, with
// one try used; the second time they end in doubt - never as invalid, never added without a check.
func TestMailInvalid_WithNobodyToConfirmThemTheyAreOrdinaryAgainAfter24Hours(t *testing.T) {
	run := func(t *testing.T, b *evBed, refused []string, jobID string) {
		t.Helper()
		b.runRestarting(jobID, 200, 20*time.Second, func() bool {
			for _, email := range refused {
				if b.detail(jobID, email).Reason != domain.EmailValidationReasonMSInvalidWaiting {
					return false
				}
			}
			return true
		})
		for _, email := range refused {
			require.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(jobID, email).Reason, "%s\n%s", email, b.log.text())
		}
		asked := b.probe.count()
		started := b.clock.Now()
		// Nothing is decided for hours.
		b.clock.Advance(23 * time.Hour)
		b.runRestarting(jobID, 5, 20*time.Second, nil)
		for _, email := range refused {
			assert.Equal(t, domain.EmailValidationRowWaiting, b.detail(jobID, email).State, "still waiting after 23 hours: %s", email)
		}
		assert.Zero(t, b.job(jobID).Rejected)
		_ = asked

		// After 24 hours the first release makes each an ordinary row again with one try used: a second check,
		// asked in the same pass (no first check is due), refused again, so each waits once more.
		b.clock.t = started.Add(24*time.Hour + time.Minute)
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		// A person can no longer use the gate's burst: the first person's check and the control that confirms his refusal leave the bucket full, so the second
		// person's start comes 30.4 seconds on (only one of the two is asked in the two passes above, 2 asks and 1). One more pass 31 seconds on asks him, and
		// what follows is as it was.
		b.clock.Advance(31 * time.Second)
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		for _, email := range refused {
			d := b.detail(jobID, email)
			assert.Equal(t, 1, d.Attempts, "one try used by the release, none by waiting again: %s", email)
			assert.Equal(t, 2, b.probe.askedFor(email), "asked again as a second check: %s", email)
			assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, d.Reason, "undecided again: %s\n%s", email, b.log.text())
		}
		assert.Zero(t, b.job(jobID).Rejected, "never rejected")
		b.countersAddUp(jobID)

		again := b.clock.Now()
		b.clock.t = again.Add(24*time.Hour + time.Minute)
		b.runRestarting(jobID, 10, 20*time.Second, func() bool { return b.job(jobID).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(jobID).State, "%+v\n%s", b.job(jobID).Counts(), b.log.text())
		for _, email := range refused {
			row := b.rowState(jobID, email)
			assert.Equal(t, domain.EmailValidationRowRejected, row.State, email)
			assert.Equal(t, domain.EmailValidationReasonInDoubt, row.ReasonCode, "in doubt, never invalid: %s", email)
			assert.Equal(t, 2, b.probe.askedFor(email), "asked twice, never decided on an answer: %s", email)
		}
		assert.Equal(t, map[string]int{domain.EmailValidationReasonInDoubt: len(refused)}, b.job(jobID).RejectReasons)
		assert.Zero(t, b.job(jobID).NotChecked)
		b.countersAddUp(jobID)
	}
	t.Run("nobody passed before", func(t *testing.T) {
		b := mailInvalidBed(t)
		refused := refusedFile(1, 2)
		res := b.upload("none", refused...)
		run(t, b, refused, res.JobID)
	})
	t.Run("the mailbox asked again gives no good answer", func(t *testing.T) {
		b := mailInvalidBed(t)
		good, refused := mailFile("mmsafe", "hotmail.com", 1, 8), refusedFile(1, 2)
		// The checker answers a refusal to the one that is asked a second time, and is good again from the third time on.
		seen := map[string]int{}
		b.probe.mu.Lock()
		b.probe.kind = func(email string) string {
			seen[email]++
			if seen[email] == 2 && email[:6] == "mmsafe" {
				return "mmrefused"
			}
			return ""
		}
		b.probe.mu.Unlock()
		res := b.upload("no good", append(append([]string{}, good...), refused...)...)
		b.runRestarting(res.JobID, 400, 20*time.Second, func() bool {
			return b.detail(res.JobID, refused[1]).Reason == domain.EmailValidationReasonMSInvalidWaiting
		})
		// The newest that passed was asked again and refused: nobody is confirmed.
		b.run(30, 20*time.Second, nil)
		for _, email := range refused {
			assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(res.JobID, email).Reason, email)
		}
		assert.Equal(t, 2, b.probe.askedFor(good[7]), "the newest that passed was asked again, once")
		assert.Zero(t, b.job(res.JobID).Rejected)
		assert.True(t, b.laneGate().Mail.Stopped, "its refusal is an answer: the lane rests")
		b.countersAddUp(res.JobID)

		// It goes on until the later good answer: the mailbox is good again after the rest, and nobody is rejected
		// without having been asked again.
		b.clock.t = b.laneGate().Mail.RestUntil.Add(time.Minute)
		b.runRestarting(res.JobID, 2000, 5*time.Minute, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
		for _, email := range refused {
			assert.Equal(t, domain.EmailValidationRowRejected, b.rowState(res.JobID, email).State, email)
			assert.GreaterOrEqual(t, b.probe.askedFor(email), 2, "asked again before it was rejected: %s", email)
		}
		b.countersAddUp(res.JobID)
	})
}

// An "invalid" for which no mailbox was asked (the checker found no mail server, or could not parse the address)
// stays as before: it is no answer about the address, the row's try.
func TestMailInvalid_SkippedStaysAsToday(t *testing.T) {
	b := mailInvalidBed(t)
	res := b.upload("skipped", "invalidskipped@hotmail.com")
	b.run(60, 20*time.Second, func() bool {
		return b.detail(res.JobID, "invalidskipped@hotmail.com").State == domain.EmailValidationRowRetry
	})
	d := b.detail(res.JobID, "invalidskipped@hotmail.com")
	assert.Equal(t, domain.EmailValidationRowRetry, d.State, "the row's try: %s", b.log.text())
	assert.Equal(t, 1, d.Attempts)
	assert.NotEqual(t, domain.EmailValidationReasonMSInvalidWaiting, d.Reason)
	assert.Zero(t, b.laneGate().MailInvalidStreak, "not counted as a refusal in a row")
}

// The rejection of a row confirmed the second time is the trust guard's, as for any "invalid": while the probe's IP is listed
// on the block list nothing is decided (and nothing new is asked); when it lets go the rows are rejected. The first
// confirmation rejects nobody, so the guard has nothing to say to it; the second check is a new check and is not asked
// while the IP is listed.
func TestMailInvalid_AConfirmedRowStillGoesThroughTheTrustGuard(t *testing.T) {
	b := mailInvalidBed(t)
	refused, good := refusedFile(1, 2), mailFile("mmsafe", "hotmail.com", 1, 10)
	res := b.upload("guard", append(append([]string{}, refused...), good...)...)
	b.run(400, 20*time.Second, func() bool { return b.probe.askedFor(good[0]) >= 1 })
	require.Equal(t, 1, b.probe.askedFor(good[0]))
	b.untilOnce(res.JobID, refused, 20, 20*time.Second)

	// The list lists the probe's IP: the second checks are not asked while it does.
	listed := evResolver{
		"2.0.0.127.zen.spamhaus.org":    {"127.0.0.2"},
		"238.64.7.187.zen.spamhaus.org": {"127.0.0.4"},
	}
	b.svc.SetDNSBLResolver(listed)
	b.clock.Advance(domain.EmailValidationMailAskAgainAfter + time.Hour)
	asked := b.probe.count()
	b.run(10, 20*time.Second, nil)
	assert.Equal(t, asked, b.probe.count(), "nothing new is asked while it is listed")
	for _, email := range refused {
		assert.Equal(t, domain.EmailValidationRowRetry, b.rowState(res.JobID, email).State, email)
	}
	b.svc.SetDNSBLResolver(&evDNSBL{})
	b.clock.Advance(6 * time.Minute)
	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool {
		return b.detail(res.JobID, refused[0]).Reason == domain.EmailValidationReasonMSInvalidWaitingAgain && b.detail(res.JobID, refused[1]).Reason == domain.EmailValidationReasonMSInvalidWaitingAgain
	})
	for _, email := range refused {
		d := b.detail(res.JobID, email)
		require.Equal(t, domain.EmailValidationReasonMSInvalidWaitingAgain, d.Reason, "%s\n%s", email, b.log.text())
		assert.Equal(t, domain.EmailValidationRowWaiting, d.State, email)
	}

	// The second confirmation comes while the list lists the IP again: the confirmed rows are not rejected.
	b.svc.SetDNSBLResolver(listed)
	b.clock.Advance(6 * time.Minute)
	n, err := b.repo.ConfirmMailInvalid(b.ctx, evWS, b.clock.Now())
	require.NoError(t, err)
	require.Equal(t, 2, n)
	for _, email := range refused {
		assert.Equal(t, domain.EmailValidationReasonMSInvalidConfirmedAgain, b.detail(res.JobID, email).Reason, email)
	}
	asked = b.probe.count()
	b.run(10, 20*time.Second, nil)
	for _, email := range refused {
		assert.NotEqual(t, domain.EmailValidationRowRejected, b.rowState(res.JobID, email).State, "listed IP: not rejected: %s", email)
	}
	assert.Equal(t, asked, b.probe.count(), "nothing new is asked while it is listed")
	b.countersAddUp(res.JobID)

	b.svc.SetDNSBLResolver(&evDNSBL{})
	b.clock.Advance(6 * time.Minute)
	b.run(400, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
	for _, email := range refused {
		assert.Equal(t, domain.EmailValidationRowRejected, b.rowState(res.JobID, email).State, email)
		assert.Equal(t, 2, b.probe.askedFor(email), email)
	}
	b.countersAddUp(res.JobID)
}

// A restart of the server at every waiting state changes nothing: the marker, the count, the time of the
// confirmation are all in the database (the other tests of this file restart before every pass); here the ordinary
// worker and a restarting one are put side by side on the same file and must end at the same rows.
func TestMailInvalid_ARestartChangesNothing(t *testing.T) {
	end := func(restart bool) map[string]string {
		b := mailInvalidBed(t)
		file := append(append(refusedFile(1, 3), mailFile("mmsafe", "hotmail.com", 1, 8)...), refusedFile(4, 2)...)
		res := b.upload("same", file...)
		done := func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished }
		if restart {
			b.runRestarting(res.JobID, 3000, time.Minute, done)
		} else {
			b.run(3000, time.Minute, done)
		}
		require.True(t, done(), "restart=%v\n%s", restart, b.log.text())
		out := map[string]string{}
		for _, email := range file {
			d := b.detail(res.JobID, email)
			out[email] = fmt.Sprintf("%s/%s/%s/%d/%d", d.State, d.Result, d.Reason, d.Attempts, b.probe.askedFor(email))
		}
		return out
	}
	assert.Equal(t, end(false), end(true))
}

// The repository claims a marked row only its own way: a row that waits for a good answer is asked by nobody, however
// due its time is; one that has its confirmation is decided without being asked (and without a slot) by its own claim;
// one that waited 24 hours is released by its own claim; and an ordinary row is asked as before.
func TestMailInvalid_TheRepositoryClaimsMarkedRowsOnlyTheirOwnWay(t *testing.T) {
	b := mailInvalidBed(t)
	b.mailSettings().DailyCap = 1
	b.exec(`INSERT INTO email_validation_state (id, day, probes_today) VALUES (1, $1, 5) ON CONFLICT (id) DO UPDATE SET day = $1, probes_today = 5`, b.clock.Now().Format("2006-01-02"))
	emails := mailFile("mmsafe", "hotmail.com", 1, 4)
	res := b.upload("claims", emails...)
	b.run(3, time.Second, nil)
	now := b.clock.Now()
	b.exec(`UPDATE email_validation_rows SET reason_code = 'ms_invalid_waiting', retry_at = $2 WHERE job_id = $1 AND email = $3`, res.JobID, now.Add(-time.Hour), emails[0])
	b.exec(`UPDATE email_validation_rows SET reason_code = 'ms_invalid_confirmed', retry_at = NULL WHERE job_id = $1 AND email = $2`, res.JobID, emails[1])
	b.exec(`UPDATE email_validation_rows SET reason_code = 'ms_invalid_waiting', retry_at = $2 WHERE job_id = $1 AND email = $3`, res.JobID, now.Add(time.Hour), emails[2])

	claim := func(lane string) []string {
		t.Helper()
		var got []string
		for i := 0; i < 6; i++ {
			var email string
			found, err := b.repo.ProcessNextProbe(b.ctx, evWS, now, lane, nil, func(row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
				email = row.Email
				return domain.EmailValidationDecision{LastError: "left as it was"}, nil
			})
			require.NoError(t, err)
			if !found {
				break
			}
			got = append(got, email)
			if len(got) > 0 && got[len(got)-1] == email && i > 0 && got[0] == email {
				break // the same row again: it was left as it was
			}
		}
		return got
	}
	// Asked: only the ordinary row, though the waiting one's time is long past.
	assert.Equal(t, []string{emails[3]}, claim(domain.EmailValidationLaneMicrosoftMail)[:1])
	has, err := b.repo.HasProbeWork(b.ctx, evWS, now, domain.EmailValidationLaneMicrosoftMail, nil)
	require.NoError(t, err)
	assert.True(t, has)
	b.exec(`UPDATE email_validation_rows SET state = 'approved' WHERE job_id = $1 AND email = $2`, res.JobID, emails[3])
	has, err = b.repo.HasProbeWork(b.ctx, evWS, now, domain.EmailValidationLaneMicrosoftMail, nil)
	require.NoError(t, err)
	assert.False(t, has, "nothing is left to ask: the marked rows are asked by nobody")
	// Confirmed: its own claim, and only that row. A decision on it that names no reason code drops the marker.
	found, err := b.repo.ProcessNextProbe(b.ctx, evWS, now, domain.EmailValidationLaneMailConfirmed, nil, func(row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
		assert.Equal(t, emails[1], row.Email)
		assert.Equal(t, domain.EmailValidationReasonMSInvalidConfirmed, row.ReasonCode)
		return domain.EmailValidationDecision{State: domain.EmailValidationRowApproved, Result: domain.EmailValidationResultSafe, Stage: domain.EmailValidationStageProbe,
			Attempts: 1, CheckedAt: now, Day: "2026-12-12", ProviderGroup: domain.EmailValidationGroupMicrosoft, Lane: domain.EmailValidationLaneMicrosoftMail}, nil
	})
	require.NoError(t, err)
	require.True(t, found)
	decided := b.detail(res.JobID, emails[1])
	assert.Equal(t, domain.EmailValidationRowApproved, decided.State)
	assert.Empty(t, decided.Reason, "a row that is decided carries no marker of a waiting answer")
	b.exec(`UPDATE email_validation_rows SET state = 'waiting', reason_code = 'ms_invalid_confirmed' WHERE job_id = $1 AND email = $2`, res.JobID, emails[1])
	b.exec(`UPDATE email_validation_jobs SET n_approved = n_approved - 1, n_passed_safe = n_passed_safe - 1, n_waiting = n_waiting + 1 WHERE id = $1`, res.JobID)
	assert.Equal(t, emails[1], claim(domain.EmailValidationLaneMailConfirmed)[0])
	// Released: its own claim, only the one whose time is past.
	assert.Equal(t, emails[0], claim(domain.EmailValidationLaneMailReleased)[0])
	has, err = b.repo.HasProbeWork(b.ctx, evWS, now.Add(2*time.Hour), domain.EmailValidationLaneMailReleased, nil)
	require.NoError(t, err)
	assert.True(t, has, "an hour on, the other one is due too")
	has, err = b.repo.HasProbeWork(b.ctx, evWS, now, domain.EmailValidationLaneMailReleased, nil)
	require.NoError(t, err)
	assert.True(t, has)
	// The port-25 lane has none of them.
	port, err := b.repo.HasProbeWork(b.ctx, evWS, now, domain.EmailValidationLanePort25, nil)
	require.NoError(t, err)
	assert.False(t, port)
}
