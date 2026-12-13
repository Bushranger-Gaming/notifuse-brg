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

// 2. A first refusal that WAS confirmed is true whatever happens afterwards: a stop (by silence, by a refusal text), a pause and
// a start by hand between the first confirmation and the second ask do not forget it. After each the row is asked again, and
// one more refusal (and its confirmation) rejects it: asked twice in all, never a third time.
func TestMailAskAgain_AFirstConfirmedRefusalSurvivesWhateverHappensBeforeTheSecondAsk(t *testing.T) {
	events := map[string]func(b *evBed, jobID string){
		"a stop by silence": func(b *evBed, jobID string) {
			b.upload("silent", msSilent(1, 6)...)
			b.untilMailStopped()
		},
		"a stop by a refusal text": func(b *evBed, jobID string) {
			b.say("transient: 550 5.7.1 Service unavailable, client host blocked")
			b.upload("blocked", "mmerr1@hotmail.com")
			b.untilMailStopped()
			require.Equal(b.t, domain.EmailValidationMailStopRefused, b.laneGate().Mail.StopReason)
		},
		"a pause": func(b *evBed, jobID string) {
			// Somebody else is refused and waits (so the lane has something to forget), then Microsoft is paused.
			other := b.upload("other", "mmrefused9@hotmail.com")
			b.runRestarting(other.JobID, 100, 20*time.Second, func() bool { return b.laneGate().MailInvalidStreak == 1 })
			require.Equal(b.t, 1, b.laneGate().MailInvalidStreak)
			b.pauseMicrosoft(true)
			b.runRestarting(jobID, 3, 20*time.Second, nil)
			b.pauseMicrosoft(false)
			assert.Zero(b.t, b.laneGate().MailInvalidStreak, "the pause was seen by the lane")
		},
		"a start by hand": func(b *evBed, jobID string) {
			stop, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), domain.EmailValidationMailStopRefused, b.mailSettings().MailRestsOf())
			require.NoError(b.t, err)
			require.True(b.t, stop.Stopped)
			b.requireStillOnce(jobID, refusedFile(1, 2), "a stop")
			b.clock.Advance(time.Minute)
			require.NoError(b.t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "Microsoft answers us again", ""))
		},
	}
	for name, event := range events {
		t.Run(name, func(t *testing.T) {
			b, jobID, dead := onceBed(t)
			event(b, jobID)
			b.cancelOthers(jobID)
			b.requireStillOnce(jobID, dead, name)
			b.secondRefusalThenReject(jobID, dead, 2)
		})
	}
}

// The end of a rest (the lane started by itself) and a stop by six refusals in a row do not forget it either.
func TestMailAskAgain_TheEndOfARestAndSixRefusalsInARowKeepTheFirstRefusalToo(t *testing.T) {
	t.Run("the end of a rest", func(t *testing.T) {
		b, jobID, dead := onceBed(t)
		stop, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), domain.EmailValidationMailStopRefused, b.mailSettings().MailRestsOf())
		require.NoError(t, err)
		b.clock.t = stop.RestUntil.Add(time.Minute)
		b.runRestarting(jobID, 2, 0, nil)
		require.False(t, b.laneGate().Mail.Stopped, "it started by itself")
		b.requireStillOnce(jobID, dead, "the end of a rest")
		b.secondRefusalThenReject(jobID, dead, 2)
	})
	t.Run("six refusals in a row", func(t *testing.T) {
		b, jobID, dead := onceBed(t)
		b.upload("six", refusedFile(11, 6)...)
		b.run(400, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
		require.True(t, b.laneGate().Mail.Stopped, "%s", b.log.text())
		require.Equal(t, domain.EmailValidationMailStopRefusals, b.laneGate().Mail.StopReason)
		b.cancelOthers(jobID)
		b.requireStillOnce(jobID, dead, "six refusals in a row")
		b.secondRefusalThenReject(jobID, dead, 2)
	})
}

// A stop by six refusals in a row while the SECOND refusals wait: they are not confirmed, they end with the rest as a wait of
// 24 hours does (one try used) and are second checks again, with the first refusal remembered.
func TestMailAskAgain_TheEndOfARestAfterRefusalsInARowKeepsTheMemoryOfTheSecondRound(t *testing.T) {
	b, jobID, dead := onceBed(t)
	b.clock.t = b.clock.Now().Add(13 * time.Hour)
	b.runRestarting(jobID, 50, 20*time.Second, func() bool {
		return b.detail(jobID, dead[0]).Reason == domain.EmailValidationReasonMSInvalidWaitingAgain && b.detail(jobID, dead[1]).Reason == domain.EmailValidationReasonMSInvalidWaitingAgain
	})
	require.Equal(t, domain.EmailValidationReasonMSInvalidWaitingAgain, b.detail(jobID, dead[1]).Reason, "%s", b.log.text())
	stop, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), domain.EmailValidationMailStopRefusals, b.mailSettings().MailRestsOf())
	require.NoError(t, err)
	for _, email := range dead {
		assert.Equal(t, domain.EmailValidationReasonMSInvalidWaitingAgain, b.detail(jobID, email).Reason, "kept as they are until the rest is over: %s", email)
	}
	b.clock.t = stop.RestUntil.Add(time.Minute)
	b.runRestarting(jobID, 3, 0, nil)
	for _, email := range dead {
		d := b.detail(jobID, email)
		assert.Equal(t, domain.EmailValidationRowRetry, d.State, email)
		assert.Equal(t, domain.EmailValidationReasonMSInvalidOnce, d.Reason, "the first refusal is remembered through the end of the rest: %s", email)
		assert.Equal(t, 1, d.Attempts, "one try used, as after a wait of 24 hours: %s", email)
	}
	assert.Zero(t, b.job(jobID).Rejected)
	b.countersAddUp(jobID)
}

// 2b. A stop while the SECOND refusal waits: the second refusals were not confirmed, so they are forgotten as answers that wait,
// but the first refusal was, and stays: each is a second check again, with the first refusal remembered. A later good answer
// rejects nobody (there is nothing waiting for it), they are asked again after the rest, refused again, and only the
// confirmation of that rejects them: asked three times in all.
func TestMailAskAgain_AStopWhileTheSecondRefusalWaitsMakesASecondCheckAgain(t *testing.T) {
	stops := map[string]func(b *evBed, jobID string){
		"a stop": func(b *evBed, jobID string) {
			stop, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), domain.EmailValidationMailStopRefused, b.mailSettings().MailRestsOf())
			require.NoError(b.t, err)
			require.True(b.t, stop.Stopped)
			require.True(b.t, stop.RestUntil.After(b.clock.Now().Add(11*time.Hour)))
		},
		"a pause": func(b *evBed, jobID string) {
			b.pauseMicrosoft(true)
			b.runRestarting(jobID, 3, 20*time.Second, nil)
			b.pauseMicrosoft(false)
		},
	}
	for name, stop := range stops {
		t.Run(name, func(t *testing.T) {
			b, jobID, dead := onceBed(t)
			// The second ask: refused again, and the second refusal waits for its confirmation.
			b.clock.t = b.clock.Now().Add(13 * time.Hour)
			b.runRestarting(jobID, 50, 20*time.Second, func() bool {
				return b.detail(jobID, dead[0]).Reason == domain.EmailValidationReasonMSInvalidWaitingAgain && b.detail(jobID, dead[1]).Reason == domain.EmailValidationReasonMSInvalidWaitingAgain
			})
			for _, email := range dead {
				require.Equal(t, domain.EmailValidationReasonMSInvalidWaitingAgain, b.detail(jobID, email).Reason, "%s\n%s", email, b.log.text())
				require.Equal(t, 2, b.probe.askedFor(email))
			}
			require.Equal(t, 2, b.job(jobID).Waiting)

			stop(b, jobID)

			// Forgotten as answers that wait; the first refusal stays: a second check, tries kept, the counters moved with them.
			b.requireStillOnce(jobID, dead, name+" while the second refusal waits")
			assert.Zero(t, b.job(jobID).Waiting)
			for _, email := range dead {
				assert.Equal(t, domain.EmailValidationLaneMicrosoftMail, b.detail(jobID, email).Lane, email)
			}
			// A later good answer rejects nobody: the answers from before the stop are not confirmed by it.
			n, err := b.repo.ConfirmMailInvalid(b.ctx, evWS, b.clock.Now())
			require.NoError(t, err)
			assert.Zero(t, n)
			b.runRestarting(jobID, 3, 20*time.Second, nil)
			assert.Zero(t, b.job(jobID).Rejected, "not rejected by a good answer after the stop")

			// Asked again (after the rest, behind the first checks), refused, and only then, once confirmed, rejected.
			b.secondRefusalThenReject(jobID, dead, 3)
		})
	}
}

// The second check of a person refused once whose answer comes in while the lane rests (the check began before the stop) is a
// second check again with the first refusal remembered, behind the rest, as the others are: not an ordinary waiting row.
func TestMailAskAgain_ASecondCheckThatIsRefusedWhileTheLaneStartsToRestIsASecondCheckAgain(t *testing.T) {
	b, jobID, dead := onceBed(t)
	b.clock.t = b.clock.Now().Add(13 * time.Hour)
	var rest time.Time
	b.probe.mu.Lock()
	seen := 0
	b.probe.kind = func(asked string) string {
		if asked == dead[0] {
			seen++
			if seen == 1 {
				// The lane stops while this check is on its way: its answer comes in after the stop.
				stop, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), domain.EmailValidationMailStopRefused, b.mailSettings().MailRestsOf())
				assert.NoError(t, err)
				rest = stop.RestUntil
			}
		}
		return ""
	}
	b.probe.mu.Unlock()
	b.runRestarting(jobID, 50, 20*time.Second, func() bool { return b.probe.askedFor(dead[0]) >= 2 })
	require.Equal(t, 2, b.probe.askedFor(dead[0]), "%s", b.log.text())
	require.False(t, rest.IsZero(), "the lane stopped during the check")
	d := b.detail(jobID, dead[0])
	assert.Equal(t, domain.EmailValidationRowRetry, d.State, "a second check again")
	assert.Equal(t, domain.EmailValidationReasonMSInvalidOnce, d.Reason, "the first refusal remembered")
	assert.Zero(t, d.Attempts, "no try used")
	require.NotNil(t, d.RetryAt)
	assert.False(t, d.RetryAt.Before(rest.Add(2*time.Hour)), "behind the rest like the others: %s, the rest is over at %s", d.RetryAt, rest)
	b.countersAddUp(jobID)
}

// A row moved to the browser lane (the setting changed) is decided there by the browser's answer alone: the remembered first
// refusal goes with the move (the simpler of the two readings: the browser lane knows no such memory), and the row is an ordinary
// second check of that lane. Here the browser says the mailbox is not there, and that rejects it, once.
func TestMailAskAgain_ARowMovedToTheBrowserIsDecidedByTheBrowserAlone(t *testing.T) {
	b, jobID, _ := onceBed(t)
	for _, email := range refusedFile(1, 2) {
		require.Equal(t, domain.EmailValidationReasonMSInvalidOnce, b.detail(jobID, email).Reason)
	}
	b.setMail(false, false, 4) // hotmail.com goes back to the browser
	b.probe.mu.Lock()
	b.probe.kind = func(asked string) string {
		if len(asked) > 9 && asked[:9] == "mmrefused" {
			return "msinvalid"
		}
		return ""
	}
	b.probe.mu.Unlock()
	b.runRestarting(jobID, 3, 20*time.Second, nil)
	for _, email := range refusedFile(1, 2) {
		d := b.detail(jobID, email)
		assert.Equal(t, domain.EmailValidationLaneWeb, d.Lane, email)
		assert.Empty(t, d.Reason, "the remembered refusal goes with the move: %s", email)
		assert.Equal(t, domain.EmailValidationRowRetry, d.State, email)
	}
	b.countersAddUp(jobID)
	b.clock.Advance(domain.EmailValidationMailAskAgainAfter + time.Hour)
	b.runRestarting(jobID, 200, 20*time.Second, func() bool { return b.job(jobID).State == domain.EmailValidationJobFinished })
	for _, email := range refusedFile(1, 2) {
		row := b.rowState(jobID, email)
		assert.Equal(t, domain.EmailValidationRowRejected, row.State, "the browser's answer decides: %s\n%s", email, b.log.text())
		assert.Equal(t, 2, b.probe.askedFor(email), email)
	}
	b.countersAddUp(jobID)
}
