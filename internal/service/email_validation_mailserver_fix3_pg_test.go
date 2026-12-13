package service_test

// Fix round 3 of the mail-server lane: the second ask comes after 12 hours, and a first refusal that was confirmed survives
// a stop, a pause and a start by hand. Real PostgreSQL, the real worker, a local checker.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// onceBed is a bed with two people confirmed once (refused, then a good answer confirmed them): second checks, due 12 hours
// after the confirmation, the first refusal remembered, nobody else in the job (so no first check is due).
func onceBed(t *testing.T) (*evBed, string, []string) {
	t.Helper()
	b := mailInvalidBed(t)
	dead := refusedFile(1, 2)
	res := b.upload("dead", dead...)
	b.runRestarting(res.JobID, 100, 20*time.Second, func() bool { return b.laneGate().MailInvalidStreak == 2 })
	require.Equal(t, 2, b.laneGate().MailInvalidStreak, "%s", b.log.text())
	n, err := b.repo.ConfirmMailInvalid(b.ctx, evWS, b.clock.Now())
	require.NoError(t, err)
	require.Equal(t, 2, n)
	b.untilOnce(res.JobID, dead, 10, 20*time.Second)
	return b, res.JobID, dead
}

// requireStillOnce: the first refusal is remembered and the row is a second check with its tries kept.
func (b *evBed) requireStillOnce(jobID string, emails []string, what string) {
	b.t.Helper()
	for _, email := range emails {
		d := b.detail(jobID, email)
		assert.Equal(b.t, domain.EmailValidationRowRetry, d.State, "%s: a second check: %s", what, email)
		assert.Equal(b.t, domain.EmailValidationReasonMSInvalidOnce, d.Reason, "%s: the first refusal was confirmed and stays true: %s", what, email)
		assert.Zero(b.t, d.Attempts, "%s: tries kept: %s", what, email)
		assert.NotNil(b.t, d.RetryAt, "%s: %s", what, email)
	}
	assert.Equal(b.t, len(emails), b.job(jobID).Retry, what)
	b.countersAddUp(jobID)
}

// cancelOthers cancels every job but the one named: what was uploaded to cause an event is no more wanted.
func (b *evBed) cancelOthers(keep string) {
	b.t.Helper()
	var ids []string
	rows, err := b.db.Query(`SELECT id FROM email_validation_jobs WHERE id <> $1 AND state IN ('running', 'paused')`, keep)
	require.NoError(b.t, err)
	for rows.Next() {
		var id string
		require.NoError(b.t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.NoError(b.t, rows.Close())
	for _, id := range ids {
		require.NoError(b.t, b.repo.CancelJob(b.ctx, evWS, id, b.clock.Now()))
	}
}

// secondRefusalThenReject takes the rows (second checks that remember a first refusal) through what is left: the second check
// is asked, refused again (that is the second round: ms_invalid_waiting_again, not the first), a later good answer confirms
// it and only then is it rejected. Each was asked exactly asks times in all.
func (b *evBed) secondRefusalThenReject(jobID string, emails []string, asks int) {
	b.t.Helper()
	b.clock.t = b.clock.Now().Add(15 * time.Hour)
	b.runRestarting(jobID, 400, 5*time.Minute, func() bool {
		for _, email := range emails {
			if b.detail(jobID, email).Reason != domain.EmailValidationReasonMSInvalidWaitingAgain {
				return false
			}
		}
		return true
	})
	for _, email := range emails {
		d := b.detail(jobID, email)
		assert.Equal(b.t, domain.EmailValidationReasonMSInvalidWaitingAgain, d.Reason, "needs only one more refusal: the second round at once: %s\n%s", email, b.log.text())
		assert.Equal(b.t, domain.EmailValidationRowWaiting, d.State, email)
		assert.Zero(b.t, d.Attempts, "tries kept: %s", email)
	}
	assert.Zero(b.t, b.job(jobID).Rejected, "not rejected before its confirmation")
	n, err := b.repo.ConfirmMailInvalid(b.ctx, evWS, b.clock.Now())
	require.NoError(b.t, err)
	require.Equal(b.t, len(emails), n)
	b.untilJobFinished(jobID)
	for _, email := range emails {
		row := b.rowState(jobID, email)
		assert.Equal(b.t, domain.EmailValidationRowRejected, row.State, email)
		assert.Equal(b.t, domain.EmailValidationReasonInvalid, row.ReasonCode, email)
		assert.Equal(b.t, asks, b.probe.askedFor(email), "asked %d times in all: %s", asks, email)
	}
	b.countersAddUp(jobID)
}

// 1. The second ask comes after 12 hours: not at 11:59, at 12:01 when no first check is due.
func TestMailAskAgain_TheSecondAskComesAfter12Hours(t *testing.T) {
	assert.Equal(t, 12*time.Hour, domain.EmailValidationMailAskAgainAfter)
	b, jobID, dead := onceBed(t)
	confirmed := b.clock.Now() // the pass that made the first confirmation: the clock stands still until the next one
	assert.WithinDuration(t, confirmed.Add(12*time.Hour), *b.detail(jobID, dead[0]).RetryAt, time.Minute, "12 hours after the confirmation")

	b.clock.t = confirmed.Add(11*time.Hour + 59*time.Minute)
	b.runRestarting(jobID, 5, 0, nil)
	for _, email := range dead {
		assert.Equal(t, 1, b.probe.askedFor(email), "not asked at 11:59: %s", email)
	}
	b.requireStillOnce(jobID, dead, "at 11:59")

	b.clock.t = confirmed.Add(12*time.Hour + time.Minute)
	b.runRestarting(jobID, 10, 20*time.Second, func() bool { return b.probe.askedFor(dead[0]) >= 2 && b.probe.askedFor(dead[1]) >= 2 })
	for _, email := range dead {
		assert.Equal(t, 2, b.probe.askedFor(email), "asked at 12:01, no first check being due: %s\n%s", email, b.log.text())
	}
}

