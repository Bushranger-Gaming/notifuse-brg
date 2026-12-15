package service_test

// Round 3, C9: a plain "safe" at outlook.com and the other Microsoft names proves nothing in the mail-server lane (9 of 27 invented outlook.com
// addresses were taken for a moment on 13 December, on both checkers; a real mailbox there answers with the special answer). It is read as "this mail
// server accepts every address": passed as risky, reason accepts_all, it confirms nobody who waits and does not start the count of refusals over.
// The three hotmail names, the special answer and the browser lane are as they were. Real PostgreSQL, the real worker, a fake checker.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (b *evBed) plain(jobID, email string) (state, result, reason string) {
	b.t.Helper()
	d := b.detail(jobID, email)
	return d.State, d.Result, d.Reason
}

// Such a person ends accepts_all, with one server as with several; and it counts in no limit of the 50 a day (that is for the reading at hotmail.com).
func TestMailPlainSafe_APlainSafeAtOutlookEndsAcceptsAll(t *testing.T) {
	b := mailInvalidBed(t)
	people := mailFile("mmsafe", "outlook.com", 1, 3)
	res := b.upload("plain safe", people...)
	b.untilFinished(res.JobID, 80)
	for _, p := range people {
		state, result, reason := b.plain(res.JobID, p)
		assert.Equal(t, domain.EmailValidationRowPassed, state, p)
		assert.Equal(t, domain.EmailValidationResultRisky, result, p+": passed as risky, not as safe")
		assert.Equal(t, domain.EmailValidationReasonAcceptsAll, reason, p)
	}
	assert.Zero(t, b.count(`SELECT COALESCE(SUM(mail_accepts_all_passed), 0) FROM email_validation_state`), "it is not counted in the 50 a day")
	// The three hotmail names are as they were (their control is good here): a plain safe there is a safe.
	b2 := mailInvalidBed(t)
	res2 := b2.upload("hotmail", mailFile("mmsafe", "hotmail.com", 1, 2)...)
	b2.untilFinished(res2.JobID, 80)
	state, result, reason := b2.plain(res2.JobID, "mmsafe1@hotmail.com")
	assert.Equal(t, domain.EmailValidationRowPassed, state)
	assert.Equal(t, domain.EmailValidationResultSafe, result)
	assert.Empty(t, reason)
}

// Five refusals wait, a plain safe at outlook.com comes: nobody is confirmed and the count goes on, so the sixth refusal stops the lane. (A good answer
// would have confirmed the five and started the count over.)
func TestMailPlainSafe_ItConfirmsNobodyAndTheCountOfRefusalsGoesOn(t *testing.T) {
	b := mailInvalidBed(t)
	refused, plain := refusedFile(1, 5), mailFile("mmsafe", "outlook.com", 1, 2)
	sixth := refusedFile(6, 1)
	people := append(append(append([]string{}, refused...), plain...), sixth...)
	res := b.upload("plain safe between refusals", people...)
	b.run(300, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
	require.True(t, b.laneGate().Mail.Stopped, "the sixth refusal in a row stopped the lane: the plain safe did not start the count over\n%s", b.log.text())
	assert.True(t, domain.EmailValidationMailStopIsRefusals(b.laneGate().Mail.StopReason), b.laneGate().Mail.StopReason)
	for _, p := range append(append([]string{}, refused...), sixth...) {
		d := b.detail(res.JobID, p)
		assert.NotEqual(t, domain.EmailValidationRowRejected, d.State, "nobody is rejected on refusals that nothing confirmed: "+p)
		assert.Equal(t, domain.EmailValidationRowWaiting, d.State, p)
	}
	for _, p := range plain {
		state, result, reason := b.plain(res.JobID, p)
		assert.Equal(t, domain.EmailValidationRowPassed, state, p)
		assert.Equal(t, domain.EmailValidationResultRisky, result, p)
		assert.Equal(t, domain.EmailValidationReasonAcceptsAll, reason, p)
	}
}
