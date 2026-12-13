package service_test

// A pause counts also while the worker is blocked by a fault (a method that was not chosen): the "invalid" answers of the mail-server lane
// that wait for a good one are from before it and are released. Real PostgreSQL, the real worker, a local checker.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A pause counts also while the worker is blocked by a fault: the "invalid" answers that wait for a good one are released (they are from
// before the pause), as when nothing is blocked.
func TestMailLane_APauseDuringABlockReleasesTheWaitingAnswers(t *testing.T) {
	b := mailInvalidBed(t)
	b.pauseMicrosoft(true) // the people are staged into their lane and nobody is asked
	waiting := mailFile("mmsafe", "hotmail.com", 1, 3)
	res := b.upload("block", waiting...)
	b.run(4, time.Second, nil)
	for _, email := range waiting {
		require.Equal(t, domain.EmailValidationLaneMicrosoftMail, b.detail(res.JobID, email).Lane, email)
	}
	b.exec(`UPDATE email_validation_rows SET reason_code = $2, retry_at = $3 WHERE job_id = $1`,
		res.JobID, domain.EmailValidationReasonMSInvalidWaiting, b.clock.Now().Add(24*time.Hour))
	b.exec(`UPDATE email_validation_state SET mail_invalid_streak = 3`)
	require.NoError(t, b.repo.SetBlocked(b.ctx, evWS, "a fault that stops the worker", b.clock.Now()))
	require.NotEmpty(t, b.laneGate().BlockedReason)

	b.run(3, time.Second, nil)
	for _, email := range waiting {
		d := b.detail(res.JobID, email)
		assert.Equal(t, domain.EmailValidationRowWaiting, d.State, email)
		assert.Empty(t, d.Reason, "an ordinary waiting row again, released by the pause: %s", email)
		assert.Nil(t, d.RetryAt, email)
		assert.Zero(t, d.Attempts, email)
	}
	assert.Zero(t, b.laneGate().MailInvalidStreak)
	b.countersAddUp(res.JobID)
}

// Without a pause a block releases nothing: the worker stands still.
func TestMailLane_ABlockWithoutAPauseReleasesNothing(t *testing.T) {
	b := mailInvalidBed(t)
	b.pauseMicrosoft(true)
	waiting := mailFile("mmsafe", "hotmail.com", 1, 2)
	res := b.upload("block", waiting...)
	b.run(4, time.Second, nil)
	b.exec(`UPDATE email_validation_rows SET reason_code = $2, retry_at = $3 WHERE job_id = $1`,
		res.JobID, domain.EmailValidationReasonMSInvalidWaiting, b.clock.Now().Add(24*time.Hour))
	b.exec(`UPDATE email_validation_state SET mail_invalid_streak = 3`)
	b.pauseMicrosoft(false)
	require.NoError(t, b.repo.SetBlocked(b.ctx, evWS, "a fault that stops the worker", b.clock.Now()))
	b.run(3, time.Second, nil)
	for _, email := range waiting {
		assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(res.JobID, email).Reason, email)
	}
	assert.Equal(t, 3, b.laneGate().MailInvalidStreak)
}
