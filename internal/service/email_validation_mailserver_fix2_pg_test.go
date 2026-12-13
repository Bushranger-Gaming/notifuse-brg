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
