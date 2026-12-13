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
	for _, email := range refused {
		assert.NotEqual(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(res.JobID, email).Reason, "confirmed by the safe answer: %s", email)
		assert.NotEqual(t, domain.EmailValidationRowWaiting, b.detail(res.JobID, email).State, email)
	}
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
