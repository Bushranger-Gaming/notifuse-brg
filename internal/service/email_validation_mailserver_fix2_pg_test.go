package service_test

// Fix round 2 of the mail-server lane: what the lead's review found. Real PostgreSQL, the real worker, a local checker.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// answerBy makes the checker answer the address in the way the script says: the nth time it is asked (counted from now)
// it answers as the local part the nth entry names ("" is its own answer); after the last entry the last one holds.
func (b *evBed) answerBy(email string, script ...string) {
	b.probe.mu.Lock()
	defer b.probe.mu.Unlock()
	seen := 0
	prev := b.probe.kind
	b.probe.kind = func(asked string) string {
		if asked == email {
			seen++
			return script[min(seen, len(script))-1]
		}
		if prev != nil {
			return prev(asked)
		}
		return ""
	}
}

// 1. The mailbox that passed before is refused at the end of an import: that is an answer. Three people are called
// "invalid" at 10:00 while Microsoft refuses us, the mailbox that passed is refused at 10:01, asked again an hour
// later it is safe - and the three were confirmed and rejected. Now the refusal rests the lane, nobody is confirmed by
// the safe answer that comes after, and the three are asked again before anybody is rejected.
func TestMailConfirmAsk_AProvenMailboxThatIsRefusedRestsTheLane(t *testing.T) {
	hot := "mmsafe1@hotmail.com"
	b, job, refused := confirmBed(t, []string{hot})
	b.answerBy(hot, "mmrefused", "mmsafe")
	began := b.clock.Now()

	b.runRestarting(job.id, 100, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
	gate := b.laneGate()
	require.True(t, gate.Mail.Stopped, "the refusal of the mailbox that passed rests the lane\n%s", b.log.text())
	assert.Equal(t, domain.EmailValidationMailStopRefusals, gate.Mail.StopReason)
	assert.Equal(t, 2, b.probe.askedFor(hot), "asked once more, and refused")
	assert.Contains(t, b.log.text(), domain.EmailValidationMailStopRefusals)
	for _, email := range refused {
		assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(job.id, email).Reason, "not confirmed: %s", email)
	}

	// An hour later the mailbox would be safe; the lane rests, so nobody is asked and nobody is confirmed.
	b.clock.t = began.Add(time.Hour + time.Minute)
	b.runRestarting(job.id, 5, 20*time.Second, nil)
	assert.Equal(t, 2, b.probe.askedFor(hot), "not asked while the lane rests")
	for _, email := range refused {
		d := b.detail(job.id, email)
		assert.Equal(t, domain.EmailValidationRowWaiting, d.State, email)
		assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, d.Reason, email)
	}
	assert.Zero(t, b.job(job.id).Rejected)

	// The rest is over: nobody is rejected without being asked again.
	b.clock.t = gate.Mail.RestUntil.Add(time.Minute)
	b.runRestarting(job.id, 2000, 5*time.Minute, func() bool { return b.job(job.id).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(job.id).State, "%+v\n%s", b.job(job.id).Counts(), b.log.text())
	for _, email := range refused {
		if b.rowState(job.id, email).State == domain.EmailValidationRowRejected {
			assert.GreaterOrEqual(t, b.probe.askedFor(email), 2, "rejected only after being asked again: %s", email)
		}
	}
	b.countersAddUp(job.id)
}

// 2. Only "safe", or the special answer read as "exists", shows that Microsoft answers us. Refused, refused, risky
// (catch-all: Microsoft accepts every address for a moment now and then), then nothing: nobody is confirmed, the
// refusals in a row are still two (a risky answer neither starts the count over nor is a refusal), and the risky
// person passes as risky. Then a safe answer confirms them.
func TestMailRisky_ARiskyAnswerConfirmsNobodyAndDoesNotStartTheCountOver(t *testing.T) {
	b := mailInvalidBed(t)
	refused := refusedFile(1, 2)
	risky := "mmrisky1@hotmail.com"
	res := b.upload("risky", append(append([]string{}, refused...), risky)...)
	b.runRestarting(res.JobID, 200, 20*time.Second, func() bool { return b.probe.askedFor(risky) >= 1 })
	b.runRestarting(res.JobID, 40, 20*time.Second, nil)
	assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(res.JobID, risky).State, "%s", b.log.text())
	assert.Equal(t, domain.EmailValidationResultRisky, b.rowState(res.JobID, risky).Result)
	for _, email := range refused {
		d := b.detail(res.JobID, email)
		assert.Equal(t, domain.EmailValidationRowWaiting, d.State, "a risky answer confirms nobody: %s", email)
		assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, d.Reason, email)
	}
	assert.Equal(t, 2, b.laneGate().MailInvalidStreak, "the risky answer is no refusal and does not start the count over")
	assert.Zero(t, b.job(res.JobID).Rejected)
	b.countersAddUp(res.JobID)

	// A safe answer does.
	again := b.upload("safe", "mmsafe1@hotmail.com")
	b.runRestarting(again.JobID, 200, 20*time.Second, func() bool {
		return b.rowState(res.JobID, refused[0]).State != domain.EmailValidationRowWaiting
	})
	// Confirmed by the safe answer: once, so a second check (nobody is rejected on one refusal, see rule 3).
	b.requireOnce(res.JobID, refused)
	assert.Zero(t, b.laneGate().MailInvalidStreak, "a safe answer starts the count again")
	b.countersAddUp(res.JobID)
}

// The special answer read as "exists" confirms too; a risky answer of the proven mailbox does not: it is one silent check.
func TestMailRisky_TheMailboxThatPassedBeforeAnsweringRiskyConfirmsNobody(t *testing.T) {
	hot := "mmsafe1@hotmail.com"
	b, job, refused := confirmBed(t, []string{hot})
	b.answerBy(hot, "mmrisky")
	before := b.laneChecks()
	b.runRestarting(job.id, 60, 20*time.Second, nil)
	assert.Equal(t, 2, b.probe.askedFor(hot), "asked again once")
	for _, email := range refused {
		assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(job.id, email).Reason, "not confirmed: %s", email)
	}
	assert.Equal(t, before+1, b.laneChecks(), "it counts as one silent check, so it cannot go on for ever")
	assert.False(t, b.laneGate().Mail.Stopped, "and is no refusal")
	b.countersAddUp(job.id)
}

// A role name that Microsoft refused comes back "risky" with is_deliverable false (Reacher looks at the role name before
// it looks at the delivery): in the mail-server lane that is a refusal in disguise and waits exactly like "invalid".
// With a catch-all, or a full inbox, it is the risky it says. Other lanes keep it as it is: passed as risky, "role".
func TestMailRisky_ARefusedRoleNameWaitsLikeAnInvalid(t *testing.T) {
	b := mailInvalidBed(t)
	b.answerBy("info@hotmail.com", "mmrole")
	res := b.upload("role", "info@hotmail.com", "mmrisky2@hotmail.com")
	b.runRestarting(res.JobID, 100, 20*time.Second, func() bool { return b.probe.askedFor("mmrisky2@hotmail.com") >= 1 })
	b.runRestarting(res.JobID, 3, 20*time.Second, nil)
	role := b.detail(res.JobID, "info@hotmail.com")
	assert.Equal(t, domain.EmailValidationRowWaiting, role.State, "%s", b.log.text())
	assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, role.Reason)
	assert.Zero(t, role.Attempts, "no try is used, as for an invalid")
	require.NotNil(t, role.RetryAt)
	assert.True(t, role.RetryAt.After(b.clock.Now().Add(23*time.Hour)))
	assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(res.JobID, "mmrisky2@hotmail.com").State, "a catch-all risky is a risky")
	assert.Equal(t, 1, b.laneGate().MailInvalidStreak, "it is a refusal in a row")

	t.Run("another lane keeps the answer", func(t *testing.T) {
		b := newEvBed(t, "UTC", evBrowserSettings())
		require.NoError(t, b.repo.RecordCanary(b.ctx, evWS, b.clock.Now(), true))
		b.answerBy("info@example.test", "mmrole")
		res := b.upload("other", "info@example.test")
		b.untilFinished(res.JobID, 200)
		row := b.rowState(res.JobID, "info@example.test")
		assert.Equal(t, domain.EmailValidationRowPassed, row.State)
		assert.Equal(t, domain.EmailValidationResultRisky, row.Result)
		assert.Equal(t, "role", row.ReasonCode)
	})
}

// requireOnce: each of the people was confirmed once and is not rejected: a second check (state retry) due 12 hours after the
// confirmation, the first refusal remembered on the row (ms_invalid_once), the tries kept.
func (b *evBed) requireOnce(jobID string, emails []string) {
	b.t.Helper()
	for _, email := range emails {
		d := b.detail(jobID, email)
		assert.Equal(b.t, domain.EmailValidationRowRetry, d.State, "confirmed once: a second check, not rejected: %s", email)
		assert.Equal(b.t, domain.EmailValidationReasonMSInvalidOnce, d.Reason, email)
		assert.Equal(b.t, domain.EmailValidationLaneMicrosoftMail, d.Lane, email)
		assert.Zero(b.t, d.Attempts, "tries kept: %s", email)
		require.NotNil(b.t, d.RetryAt, email)
		assert.WithinDuration(b.t, b.clock.Now().Add(domain.EmailValidationMailAskAgainAfter), *d.RetryAt, 30*time.Minute, "due 12 hours after: %s", email)
	}
}

// untilJobFinished runs a minute at a time until the job is finished (the second round of a refusal takes hours).
func (b *evBed) untilJobFinished(jobID string) {
	b.t.Helper()
	b.runRestarting(jobID, 3000, time.Minute, func() bool { return b.job(jobID).State == domain.EmailValidationJobFinished })
	require.Equal(b.t, domain.EmailValidationJobFinished, b.job(jobID).State, "%+v\n%s", b.job(jobID).Counts(), b.log.text())
}

// untilOnce runs until all of the people were confirmed once (state retry, ms_invalid_once).
func (b *evBed) untilOnce(jobID string, emails []string, passes int, step time.Duration) {
	b.t.Helper()
	b.runRestarting(jobID, passes, step, func() bool {
		for _, email := range emails {
			if b.detail(jobID, email).Reason != domain.EmailValidationReasonMSInvalidOnce {
				return false
			}
		}
		return true
	})
	b.requireOnce(jobID, emails)
}

// 3. Nobody is rejected on one refusal. A spell of refusals shorter than five checks can't be seen, so a confirmed "invalid"
// is asked once more: the first confirmation makes a second check due 12 hours later, the second "invalid" has to be
// confirmed too, and only then is the row rejected.
func TestMailAskAgain_ADeadMailboxIsAskedTwiceAndRejectedAfterTheSecondConfirmation(t *testing.T) {
	for _, restart := range []bool{false, true} {
		name := map[bool]string{false: "one worker", true: "a restart before every pass"}[restart]
		t.Run(name, func(t *testing.T) {
			b := mailInvalidBed(t)
			dead, good := refusedFile(1, 2), mailFile("mmsafe", "hotmail.com", 1, 6)
			res := b.upload("dead", append(append([]string{}, dead...), good...)...)
			run := func(passes int, step time.Duration, done func() bool) {
				if restart {
					b.runRestarting(res.JobID, passes, step, done)
				} else {
					b.run(passes, step, done)
				}
			}
			run(400, 20*time.Second, func() bool { return b.probe.askedFor(good[0]) >= 1 })
			run(2, 20*time.Second, nil)
			// The first confirmation: a second check, 12 hours on, the first refusal remembered.
			b.requireOnce(res.JobID, dead)
			assert.Zero(t, b.job(res.JobID).Rejected)
			assert.Equal(t, 2, b.job(res.JobID).Retry, "they count as waiting for their second check")
			for _, email := range dead {
				assert.Equal(t, 1, b.probe.askedFor(email), email)
			}
			// Not before the 12 hours.
			run(30, 20*time.Second, nil)
			for _, email := range dead {
				assert.Equal(t, 1, b.probe.askedFor(email), "not asked before its 12 hours: %s", email)
			}
			// The second check: "invalid" again. It waits for a later good answer as the first did, remembered as the second.
			b.clock.Advance(domain.EmailValidationMailAskAgainAfter)
			run(60, 20*time.Second, func() bool {
				return b.detail(res.JobID, dead[0]).Reason == domain.EmailValidationReasonMSInvalidWaitingAgain && b.detail(res.JobID, dead[1]).Reason == domain.EmailValidationReasonMSInvalidWaitingAgain
			})
			for _, email := range dead {
				d := b.detail(res.JobID, email)
				assert.Equal(t, domain.EmailValidationReasonMSInvalidWaitingAgain, d.Reason, "%s\n%s", email, b.log.text())
				assert.Equal(t, domain.EmailValidationRowWaiting, d.State, email)
				assert.Zero(t, d.Attempts, "tries still kept: %s", email)
				assert.Equal(t, 2, b.probe.askedFor(email), email)
			}
			assert.Zero(t, b.job(res.JobID).Rejected, "still nobody")
			// The later good answer (the mailbox that passed before, asked again at the end) confirms them: rejected now.
			b.runRestarting(res.JobID, 3000, time.Minute, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
			require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
			for _, email := range dead {
				row := b.rowState(res.JobID, email)
				assert.Equal(t, domain.EmailValidationRowRejected, row.State, email)
				assert.Equal(t, domain.EmailValidationReasonInvalid, row.ReasonCode, email)
				assert.Equal(t, 2, b.probe.askedFor(email), "asked twice: %s", email)
			}
			assert.Equal(t, 2, b.job(res.JobID).Rejected)
			b.countersAddUp(res.JobID)
		})
	}
}

// A real person refused during a short spell: refused once, a later good answer confirms it, and at the second check
// (12 hours on) Microsoft answers: it passes, and the remembered refusal is gone. The same with a restart of the worker
// before every pass.
func TestMailAskAgain_ARealPersonRefusedOnceDuringAShortSpellPassesAtTheSecondCheck(t *testing.T) {
	for _, restart := range []bool{false, true} {
		name := map[bool]string{false: "one worker", true: "a restart before every pass"}[restart]
		t.Run(name, func(t *testing.T) {
			b := mailInvalidBed(t)
			person, good := "mmrefused1@hotmail.com", mailFile("mmsafe", "hotmail.com", 1, 6)
			b.answerBy(person, "mmrefused", "mmsafe")
			res := b.upload("spell", append([]string{person}, good...)...)
			run := func(passes int, step time.Duration, done func() bool) {
				if restart {
					b.runRestarting(res.JobID, passes, step, done)
				} else {
					b.run(passes, step, done)
				}
			}
			run(400, 20*time.Second, func() bool { return b.detail(res.JobID, person).Reason == domain.EmailValidationReasonMSInvalidOnce })
			b.requireOnce(res.JobID, []string{person})
			run(40, 20*time.Second, nil)
			assert.Equal(t, 1, b.probe.askedFor(person))
			b.clock.Advance(domain.EmailValidationMailAskAgainAfter)
			run(200, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
			require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
			row := b.rowState(res.JobID, person)
			assert.Equal(t, domain.EmailValidationRowPassed, row.State, "passes at the second check")
			assert.Equal(t, domain.EmailValidationResultSafe, row.Result)
			assert.Empty(t, row.ReasonCode, "the remembered refusal is gone")
			assert.Equal(t, 2, b.probe.askedFor(person))
			assert.Zero(t, b.job(res.JobID).Rejected)
			assert.Equal(t, 7, b.job(res.JobID).PassedSafe)
			b.countersAddUp(res.JobID)
		})
	}
}

// Anything but "invalid" at the second check decides the row on that answer, and the remembered refusal is gone.
func TestMailAskAgain_AnyOtherAnswerAtTheSecondCheckDecidesTheRow(t *testing.T) {
	for answer, want := range map[string]string{"mmrisky": domain.EmailValidationRowPassed, "mmsafe": domain.EmailValidationRowPassed, "mmspecial": domain.EmailValidationRowRetry} {
		t.Run(answer, func(t *testing.T) {
			b := mailInvalidBed(t)
			person, good := "mmrefused1@hotmail.com", mailFile("mmsafe", "hotmail.com", 1, 4)
			b.answerBy(person, "mmrefused", answer)
			res := b.upload("other", append([]string{person}, good...)...)
			b.runRestarting(res.JobID, 400, 20*time.Second, func() bool { return b.detail(res.JobID, person).Reason == domain.EmailValidationReasonMSInvalidOnce })
			b.requireOnce(res.JobID, []string{person})
			b.clock.Advance(domain.EmailValidationMailAskAgainAfter)
			b.runRestarting(res.JobID, 200, 20*time.Second, func() bool { return b.probe.askedFor(person) >= 2 })
			b.runRestarting(res.JobID, 3, 20*time.Second, nil)
			d := b.detail(res.JobID, person)
			assert.Equal(t, want, d.State, "%s", b.log.text())
			assert.NotEqual(t, domain.EmailValidationReasonMSInvalidOnce, d.Reason, "the remembered refusal is gone")
			assert.NotEqual(t, domain.EmailValidationReasonMSInvalidWaitingAgain, d.Reason)
			b.countersAddUp(res.JobID)
		})
	}
}

// A stop between the two refusals forgets the first: the row is an ordinary second check, and an "invalid" it gets then is
// a first refusal again (it waits as the first round, not the second).
func TestMailAskAgain_AStopBetweenTheTwoRefusalsForgetsTheFirst(t *testing.T) {
	b := mailInvalidBed(t)
	dead, good := refusedFile(1, 2), mailFile("mmsafe", "hotmail.com", 1, 5)
	res := b.upload("stop", append(append([]string{}, dead...), good...)...)
	b.untilOnce(res.JobID, dead, 400, 20*time.Second)
	stop, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), domain.EmailValidationMailStopRefused)
	require.NoError(t, err)
	require.True(t, stop.Stopped)
	for _, email := range dead {
		d := b.detail(res.JobID, email)
		assert.Equal(t, domain.EmailValidationRowRetry, d.State, email)
		assert.Empty(t, d.Reason, "forgotten by the stop: %s", email)
		assert.Zero(t, d.Attempts, "tries kept: %s", email)
	}
	b.countersAddUp(res.JobID)
	// After the rest they are asked, refused again: that is a first refusal again.
	b.clock.t = stop.RestUntil.Add(time.Hour)
	b.runRestarting(res.JobID, 600, time.Minute, func() bool {
		return b.detail(res.JobID, dead[0]).Reason == domain.EmailValidationReasonMSInvalidWaiting && b.detail(res.JobID, dead[1]).Reason == domain.EmailValidationReasonMSInvalidWaiting
	})
	for _, email := range dead {
		assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(res.JobID, email).Reason, "the first round again: %s\n%s", email, b.log.text())
	}
	assert.Zero(t, b.job(res.JobID).Rejected)
	b.countersAddUp(res.JobID)
	b.untilJobFinished(res.JobID)
	for _, email := range dead {
		assert.Equal(t, domain.EmailValidationRowRejected, b.rowState(res.JobID, email).State, email)
		assert.Equal(t, 3, b.probe.askedFor(email), "refused, refused after the rest (a first refusal again), refused once more: never rejected on one: %s", email)
	}
}

// The 24 hours without a confirmation stay as they are for either refusal: after the second refusal the person waits at
// most 24 hours; then it is an ordinary row again with one try used.
func TestMailAskAgain_TheSecondRefusalWaitsAtMost24Hours(t *testing.T) {
	b := mailInvalidBed(t)
	dead := refusedFile(1, 2)
	res := b.upload("24h", dead...)
	b.runRestarting(res.JobID, 100, 20*time.Second, func() bool { return b.laneGate().MailInvalidStreak == 2 })
	n, err := b.repo.ConfirmMailInvalid(b.ctx, evWS, b.clock.Now())
	require.NoError(t, err)
	require.Equal(t, 2, n)
	b.untilOnce(res.JobID, dead, 10, 20*time.Second)
	b.clock.Advance(domain.EmailValidationMailAskAgainAfter + time.Minute)
	b.runRestarting(res.JobID, 100, 20*time.Second, func() bool {
		return b.detail(res.JobID, dead[0]).Reason == domain.EmailValidationReasonMSInvalidWaitingAgain && b.detail(res.JobID, dead[1]).Reason == domain.EmailValidationReasonMSInvalidWaitingAgain
	})
	waiting := b.detail(res.JobID, dead[0])
	require.Equal(t, domain.EmailValidationReasonMSInvalidWaitingAgain, waiting.Reason, "%s", b.log.text())
	started := b.clock.Now()
	b.clock.t = started.Add(23 * time.Hour)
	b.runRestarting(res.JobID, 5, 20*time.Second, nil)
	assert.Equal(t, domain.EmailValidationReasonMSInvalidWaitingAgain, b.detail(res.JobID, dead[0]).Reason, "still waiting after 23 hours")
	b.clock.t = started.Add(24*time.Hour + time.Minute)
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	for _, email := range dead {
		// The first pass released it (an ordinary row, one try used), the second asked it as a second check (no first check
		// is due) and it was refused: a first refusal again, not the second.
		d := b.detail(res.JobID, email)
		assert.Equal(t, 1, d.Attempts, "one try used: %s", email)
		assert.Equal(t, 3, b.probe.askedFor(email), email)
		assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, d.Reason, "the memory of the first refusal is gone: %s", email)
	}
	assert.Zero(t, b.job(res.JobID).Rejected)
	b.countersAddUp(res.JobID)
}

// 4. The made-up control has an age. A good control that made no check for 13 hours is not fresh: a special answer is not read
// before it is asked again (at 11 hours it still is).
func TestMailControl_AGoodControlOlderThan12HoursIsAskedAgainBeforeTheSpecialAnswerIsRead(t *testing.T) {
	b := specialBed(t)
	first := b.upload("first", "mmspecial1@outlook.com")
	b.runRestarting(first.JobID, 100, 20*time.Second, func() bool { return b.job(first.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(first.JobID).State, "%s", b.log.text())
	require.Len(t, madeUpAsks(b), 1)
	require.True(t, b.laneGate().MailControl.Fresh(b.clock.Now()))
	good := *b.laneGate().MailControl.At

	// 11 hours without a check: still fresh, nothing new is asked.
	b.clock.t = good.Add(11 * time.Hour)
	require.True(t, b.laneGate().MailControl.Fresh(b.clock.Now()))
	second := b.upload("second", "mmspecial2@outlook.com")
	b.runRestarting(second.JobID, 100, 20*time.Second, func() bool { return b.job(second.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(second.JobID).State, "%s", b.log.text())
	assert.Len(t, madeUpAsks(b), 1, "the control is 11 hours old: still good")
	assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(second.JobID, "mmspecial2@outlook.com").State)

	// 13 hours: it is not fresh, and the control is asked first.
	b.clock.t = good.Add(13 * time.Hour)
	require.False(t, b.laneGate().MailControl.Fresh(b.clock.Now()))
	require.Equal(t, domain.EmailValidationControlGood, b.laneGate().MailControl.State, "good, only old")
	from := len(b.asked(nil))
	third := b.upload("third", "mmspecial3@outlook.com")
	b.runRestarting(third.JobID, 100, 20*time.Second, func() bool { return b.job(third.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(third.JobID).State, "%s", b.log.text())
	assert.Equal(t, []string{"mmspecial3@outlook.com", "control", "mmspecial3@outlook.com"}, askedWithoutCanary(b, from),
		"the special answer came, was not read, the control was asked, then the person again")
	assert.Len(t, madeUpAsks(b), 2)
	assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(third.JobID, "mmspecial3@outlook.com").State)
	assert.Equal(t, domain.EmailValidationReasonMSRegion, b.rowState(third.JobID, "mmspecial3@outlook.com").ReasonCode)
}

func askedWithoutCanary(b *evBed, from int) []string {
	var out []string
	for _, e := range b.askedSince(from) {
		if e != "canary" {
			out = append(out, e)
		}
	}
	return out
}

// 5. What the made-up address may say. "Invalid" from a mailbox that was really asked is good (TestMailSpecial_WhatMakesTheControlGood...).
// "Safe": Microsoft accepts everything, so its special answer is distrusted from then on exactly as when the control gets
// the special answer, with a log line and a status text that say why; an owner switches it off and on again.
func TestMailControl_ASafeAnswerForTheMadeUpAddressDistrustsTheSpecialAnswer(t *testing.T) {
	b := specialBed(t)
	b.setMadeUp("safe")
	people := specialFile("mmspecial", 1, 3)
	res := b.upload("accepts", people...)
	b.runRestarting(res.JobID, 60, 31*time.Second, nil)
	gate := b.laneGate()
	assert.Equal(t, domain.EmailValidationControlDistrustedSafe, gate.MailControl.State)
	assert.True(t, gate.MailControl.Distrusted(b.mailSettings()))
	assert.False(t, gate.MailControl.Fresh(b.clock.Now()))
	assert.Len(t, madeUpAsks(b), 1, "not asked again: there is no point")
	logText := b.log.text()
	assert.Contains(t, logText, "accepts every address", "the log says why")
	assert.Contains(t, logText, "special_answer_exists is switched off and on again")
	assert.NotContains(t, logText, "@outlook.com", "no address in the log")
	assert.Zero(t, b.job(res.JobID).PassedSafe, "nobody passes by a distrusted answer")
	for _, email := range people {
		d := b.detail(res.JobID, email)
		assert.NotEqual(t, domain.EmailValidationReasonMSRegion, d.Reason, email)
		assert.Equal(t, domain.EmailValidationRowRetry, d.State, "an unknown like any other: %s", email)
	}
	status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	require.NotNil(t, status.Validator.SpecialAnswer)
	assert.Equal(t, domain.EmailValidationSpecialAnswerDistrusted, status.Validator.SpecialAnswer.State)
	assert.Equal(t, domain.EmailValidationSpecialAnswerTextDistrustedSafe, status.Validator.SpecialAnswer.Text, "the status says why")
	assert.Contains(t, status.Validator.SpecialAnswer.Text, "accepts every address")
	b.countersAddUp(res.JobID)

	// Switched off and on again ends it.
	b.clock.Advance(time.Minute)
	stored := *b.mailSettings()
	storedMail := *stored.MicrosoftMailServer
	stored.MicrosoftMailServer = &storedMail
	stored.MicrosoftMailServer.SpecialAnswerExists = false
	b.mailSettings().NoteSpecialAnswerSwitch(&stored, b.clock.Now())
	assert.False(t, b.laneGate().MailControl.Distrusted(b.mailSettings()), "ended by the switch")
}

// "Risky" for the made-up address proves nothing (Microsoft accepts every address for a moment now and then): not good, not
// distrusted, asked again at the next slot, and one silent check each time, so that it can't go on for ever.
func TestMailControl_ARiskyAnswerForTheMadeUpAddressProvesNothingAndIsCountedAsSilence(t *testing.T) {
	b := specialBed(t)
	b.setMadeUp("risky")
	res := b.upload("risky", specialFile("mmspecial", 1, 3)...)
	b.run(8, 20*time.Second, nil)
	gate := b.laneGate()
	assert.NotEqual(t, domain.EmailValidationControlGood, gate.MailControl.State, "not good")
	assert.False(t, gate.MailControl.Distrusted(b.mailSettings()), "not distrusted")
	assert.True(t, gate.MailControl.Wanted, "asked again at the next slot")
	assert.Greater(t, len(madeUpAsks(b)), 3, "and again, and again")
	assert.Equal(t, len(madeUpAsks(b)), b.laneChecks(), "each one is one silent check")
	assert.Zero(t, b.job(res.JobID).PassedSafe, "nobody was decided by a special answer")
	b.run(400, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
	assert.True(t, b.laneGate().Mail.Stopped, "it does not go on for ever: the lane rests like any silent lane\n%s", b.log.text())
	assert.Len(t, madeUpAsks(b), 16)
}

// 6. An owner can start the mail-server lane by hand: the call takes an optional lane ("web" or "ms_mail", anything else is
// refused); without it every stopped Microsoft lane is started, and "not stopped" is answered only when none is. The log line
// and the stored who, when and why are per lane.
func TestMailRestart_AnOwnerStartsTheLanesByHand(t *testing.T) {
	stop := func(t *testing.T, b *evBed, lanes ...string) {
		t.Helper()
		for _, lane := range lanes {
			res, err := b.repo.StopLane(b.ctx, evWS, lane, b.clock.Now(), domain.EmailValidationMailStopRefused)
			require.NoError(t, err)
			require.True(t, res.Stopped, lane)
		}
	}
	t.Run("only the mail lane is stopped: no lane named starts it", func(t *testing.T) {
		b := mailInvalidBed(t)
		stop(t, b, domain.EmailValidationLaneMicrosoftMail)
		require.NoError(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "Microsoft answers us again", ""))
		gate := b.laneGate()
		assert.False(t, gate.Mail.Stopped)
		assert.Equal(t, "owner@example.test", gate.Mail.RestartedBy)
		assert.Equal(t, "Microsoft answers us again", gate.Mail.RestartReason)
		require.NotNil(t, gate.Mail.RestartedAt)
		assert.Empty(t, gate.WebRestartReason, "the browser lane has no record: it never stopped")
		assert.Nil(t, gate.WebRestartedAt)
		assert.Contains(t, b.log.text(), "lane=ms_mail")
		assert.NotContains(t, b.log.text(), "lane=web")
		assert.ErrorIs(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "Microsoft answers us again", ""), domain.ErrEmailValidationLaneNotStopped, "none is stopped now")
	})
	t.Run("only the browser lane is stopped: as before", func(t *testing.T) {
		b := mailInvalidBed(t)
		stop(t, b, domain.EmailValidationLaneWeb)
		require.NoError(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "the browser answers again", ""))
		gate := b.laneGate()
		assert.False(t, gate.WebStopped)
		assert.Equal(t, "the browser answers again", gate.WebRestartReason)
		assert.Nil(t, gate.Mail.RestartedAt)
	})
	t.Run("both are stopped: no lane named starts both", func(t *testing.T) {
		b := mailInvalidBed(t)
		stop(t, b, domain.EmailValidationLaneWeb, domain.EmailValidationLaneMicrosoftMail)
		require.NoError(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "both answer again", ""))
		gate := b.laneGate()
		assert.False(t, gate.WebStopped)
		assert.False(t, gate.Mail.Stopped)
		assert.Equal(t, "both answer again", gate.WebRestartReason)
		assert.Equal(t, "both answer again", gate.Mail.RestartReason)
		assert.Contains(t, b.log.text(), "lane=ms_mail")
		assert.Contains(t, b.log.text(), "lane=web")
	})
	t.Run("each by name, with its own who, when and why", func(t *testing.T) {
		b := mailInvalidBed(t)
		stop(t, b, domain.EmailValidationLaneWeb, domain.EmailValidationLaneMicrosoftMail)
		require.NoError(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "only the mail server", domain.EmailValidationLaneMicrosoftMail))
		gate := b.laneGate()
		assert.False(t, gate.Mail.Stopped)
		assert.True(t, gate.WebStopped, "the browser lane stays stopped")
		assert.Equal(t, "only the mail server", gate.Mail.RestartReason)
		assert.Empty(t, gate.WebRestartReason)
		assert.ErrorIs(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "the mail server again", domain.EmailValidationLaneMicrosoftMail), domain.ErrEmailValidationLaneNotStopped,
			"the lane named is not stopped, though the other is")
		assert.True(t, b.laneGate().WebStopped)
		b.clock.Advance(time.Minute)
		require.NoError(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "only the browser", domain.EmailValidationLaneWeb))
		gate = b.laneGate()
		assert.False(t, gate.WebStopped)
		assert.Equal(t, "only the browser", gate.WebRestartReason)
		assert.Equal(t, "only the mail server", gate.Mail.RestartReason, "the other record is not touched")
		require.NotNil(t, gate.WebRestartedAt)
		require.NotNil(t, gate.Mail.RestartedAt)
		assert.True(t, gate.WebRestartedAt.After(*gate.Mail.RestartedAt))
	})
	t.Run("any other lane is refused and nothing is started", func(t *testing.T) {
		b := mailInvalidBed(t)
		stop(t, b, domain.EmailValidationLaneWeb, domain.EmailValidationLaneMicrosoftMail)
		for _, lane := range []string{"gmail", "port25", "WEB", "ms_mail_confirmed", " "} {
			err := b.svc.RestartMicrosoftLane(b.ctx, evWS, "a lane that is none", lane)
			require.Error(t, err, lane)
			assert.NotErrorIs(t, err, domain.ErrEmailValidationLaneNotStopped, lane)
		}
		gate := b.laneGate()
		assert.True(t, gate.WebStopped)
		assert.True(t, gate.Mail.Stopped)
	})
}

// 7. Switched off is like paused. When Microsoft's method is off, or the mail-server way is not in use any more, the "invalid"
// answers that wait for a good one are released (they are from before it) and the made-up control is stale, exactly as for a
// pause: method off and on again within an hour, and the earlier refusals are not confirmed by the next good answer.
func TestMailSwitchedOff_IsLikePaused(t *testing.T) {
	ways := map[string]struct{ off, on func(b *evBed) }{
		"Microsoft's method is off": {
			off: func(b *evBed) { b.mailSettings().Groups[domain.EmailValidationGroupMicrosoft].Method = domain.EmailValidationMethodOff },
			on:  func(b *evBed) { b.mailSettings().Groups[domain.EmailValidationGroupMicrosoft].Method = domain.EmailValidationMethodBrowser },
		},
		"the mail-server way is not in use": {
			off: func(b *evBed) { b.setMail(false, false, 4) },
			on:  func(b *evBed) { b.setMail(true, true, 4) },
		},
		"Microsoft is paused (as before)": {
			off: func(b *evBed) { b.pauseMicrosoft(true) },
			on:  func(b *evBed) { b.pauseMicrosoft(false) },
		},
	}
	for name, way := range ways {
		t.Run(name, func(t *testing.T) {
			b := specialBed(t)
			refused := mailFile("mmrefused", "outlook.com", 1, 2)
			res := b.upload("off", append([]string{"mmspecial1@outlook.com"}, refused...)...)
			b.runRestarting(res.JobID, 200, 20*time.Second, func() bool {
				return b.detail(res.JobID, refused[1]).Reason == domain.EmailValidationReasonMSInvalidWaiting
			})
			for _, email := range refused {
				require.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(res.JobID, email).Reason, "%s\n%s", email, b.log.text())
			}
			require.True(t, b.laneGate().MailControl.Fresh(b.clock.Now()), "the control was good")
			require.Equal(t, 2, b.laneGate().MailInvalidStreak)

			way.off(b)
			b.runRestarting(res.JobID, 3, 20*time.Second, nil)
			gate := b.laneGate()
			assert.False(t, gate.MailControl.Fresh(b.clock.Now()), "the control is stale")
			assert.Equal(t, domain.EmailValidationControlGood, gate.MailControl.State, "but not distrusted")
			assert.Zero(t, gate.MailInvalidStreak)
			for _, email := range refused {
				d := b.detail(res.JobID, email)
				assert.Empty(t, d.Reason, "released: an ordinary row again: %s", email)
				assert.Nil(t, d.RetryAt, email)
				assert.Zero(t, d.Attempts, email)
			}

			// On again within the hour: a good answer now confirms none of them.
			way.on(b)
			b.clock.Advance(10 * time.Minute)
			n, err := b.repo.ConfirmMailInvalid(b.ctx, evWS, b.clock.Now())
			require.NoError(t, err)
			assert.Zero(t, n, "the refusals from before are not confirmed by the next good answer")
			for _, email := range refused {
				assert.NotEqual(t, domain.EmailValidationReasonMSInvalidConfirmed, b.detail(res.JobID, email).Reason, email)
			}
			assert.Zero(t, b.job(res.JobID).Rejected)
			b.countersAddUp(res.JobID)
		})
	}
}

// A second check of a person refused once waits for proof by first checks as every second check of the lane does: at least five
// first checks answered in the last two hours, or no first check due. While thirty people wait for their first check and
// the last ones were more than two hours ago, the second check comes after five of them.
func TestMailAskAgain_TheSecondCheckWaitsForProofByFirstChecks(t *testing.T) {
	b := mailInvalidBed(t)
	dead, good := refusedFile(1, 2), mailFile("mmsafe", "hotmail.com", 1, 4)
	res := b.upload("proof", append(append([]string{}, dead...), good...)...)
	b.untilOnce(res.JobID, dead, 400, 20*time.Second)
	b.clock.Advance(domain.EmailValidationMailAskAgainAfter + time.Hour) // the second checks are due, and the answers that made the first confirmation are old
	more := mailFile("mmsafe", "hotmail.com", 11, 30)
	b.upload("more", more...)
	from := len(b.asked(nil))
	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool { return b.probe.askedFor(dead[0]) >= 2 })
	var order []string
	for _, e := range b.askedSince(from) {
		if e != "canary" {
			order = append(order, e)
		}
	}
	require.Equal(t, 2, b.probe.askedFor(dead[0]), "asked at last: %s", b.log.text())
	position := -1
	for i, e := range order {
		if e == dead[0] {
			position = i
		}
	}
	assert.GreaterOrEqual(t, position, domain.EmailValidationLaneRetryProofChecks, "after %d first checks that were answered, not before: %v", domain.EmailValidationLaneRetryProofChecks, order)
	assert.Less(t, position, len(more), "and before the first checks are all done: they are no reason to wait for ever")
}
