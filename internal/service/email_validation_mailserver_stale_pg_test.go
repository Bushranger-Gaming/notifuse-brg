package service_test

// An "invalid" of the mail-server lane from before a stop is never confirmed after it. Such an "invalid" may have been
// a refusal of OUR server (it looks exactly like a dead mailbox), and Microsoft's mood of that hour says nothing about
// it twelve hours later. So every stop of the lane, whatever its reason, and a pause or a start by hand, makes the
// rows that wait for a confirmation ordinary waiting rows again (marker gone, tries and place kept), and they are
// asked again after the rest. Rows confirmed before the stop stay confirmed. Real PostgreSQL, the real worker.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// threeRefusedThen is the file of the scenario: three "invalid" first, then what the test names, then people who pass.
func staleFile(middle []string) (refused, all []string) {
	refused = refusedFile(1, 3)
	all = append(append(append([]string{}, refused...), middle...), mailFile("mmsafe", "hotmail.com", 1, 6)...)
	return refused, all
}

func (b *evBed) untilRefusedWait(jobID string, refused []string) {
	b.t.Helper()
	b.runRestarting(jobID, 400, 20*time.Second, func() bool { return b.probe.askedFor(refused[len(refused)-1]) >= 1 })
	for _, email := range refused {
		require.Equal(b.t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(jobID, email).Reason, "%s\n%s", email, b.log.text())
	}
	require.Equal(b.t, 3, b.laneGate().MailInvalidStreak)
}

// afterTheRest: nobody was decided by the stop; after the rest each of the three is asked AGAIN before anything is
// decided about it, and only then does a good answer confirm them.
func (b *evBed) afterTheRest(jobID string, refused []string) {
	b.t.Helper()
	for _, email := range refused {
		d := b.detail(jobID, email)
		assert.Equal(b.t, domain.EmailValidationRowWaiting, d.State, email)
		assert.Empty(b.t, d.Reason, "the marker is gone: %s", email)
		assert.Nil(b.t, d.RetryAt, "an ordinary waiting row: %s", email)
		assert.Zero(b.t, d.Attempts, "tries kept: %s", email)
	}
	assert.Zero(b.t, b.job(jobID).Rejected, "nobody is rejected by a stop")
	assert.Zero(b.t, b.laneGate().MailInvalidStreak)
	b.countersAddUp(jobID)
	b.untilJobFinished(jobID)
	for _, email := range refused {
		assert.Equal(b.t, 3, b.probe.askedFor(email), "asked again after the rest, not confirmed by an answer from before it, then confirmed once and asked once more: %s", email)
		assert.Equal(b.t, domain.EmailValidationRowRejected, b.rowState(jobID, email).State, "and refused again, then confirmed twice: %s", email)
	}
	b.countersAddUp(jobID)
}

func TestMailInvalid_AnAnswerFromBeforeAStopIsNeverConfirmedAfterIt(t *testing.T) {
	t.Run("a count of silent checks stops the lane", func(t *testing.T) {
		b := mailInvalidBed(t)
		silent := msSilent(1, 6)
		refused, all := staleFile(silent)
		res := b.upload("stale silent", all...)
		b.untilRefusedWait(res.JobID, refused)
		b.untilMailStopped()
		gate := b.laneGate()
		assert.Equal(t, domain.EmailValidationLaneWindowA, gate.Mail.StoppedWindow, "stopped by the count")
		b.probe.mu.Lock()
		b.probe.kind = func(email string) string {
			if len(email) > 10 && email[:10] == "msnoanswer" {
				return "mmsafe"
			}
			return ""
		}
		b.probe.mu.Unlock()
		b.clock.t = *gate.Mail.RestUntil
		b.afterTheRest(res.JobID, refused)
	})
	t.Run("a refusal text stops the lane", func(t *testing.T) {
		b := mailInvalidBed(t)
		b.say("transient: 550 5.7.1 Service unavailable, client host blocked")
		refused, all := staleFile([]string{"mmerr1@hotmail.com"})
		res := b.upload("stale text", all...)
		b.untilRefusedWait(res.JobID, refused)
		b.untilMailStopped()
		gate := b.laneGate()
		require.Equal(t, domain.EmailValidationMailStopRefused, gate.Mail.StopReason)
		b.probe.mu.Lock()
		b.probe.kind = func(email string) string {
			if email == "mmerr1@hotmail.com" {
				return "mmsafe"
			}
			return ""
		}
		b.probe.mu.Unlock()
		b.clock.t = *gate.Mail.RestUntil
		b.afterTheRest(res.JobID, refused)
	})
	t.Run("a pause of Microsoft in the settings", func(t *testing.T) {
		b := mailInvalidBed(t)
		refused, all := staleFile(nil)
		res := b.upload("stale pause", all...)
		b.untilRefusedWait(res.JobID, refused)
		b.pauseMicrosoft(true)
		b.run(3, 20*time.Second, nil)
		b.pauseMicrosoft(false)
		b.afterTheRest(res.JobID, refused)
	})
}

// Six "invalid" in a row stop the lane as before, and the rows that wait are ordinary again (the same helper).
// An answer that comes in after the stop (a check that began before it) is no confirmation either.
func TestMailInvalid_EveryWayOfLeavingTheWaitReleasesTheMarkers(t *testing.T) {
	setup := func(t *testing.T) (*evBed, string, []string, []string) {
		t.Helper()
		b := mailInvalidBed(t)
		b.pauseMicrosoft(true) // the people are staged into their lane and nobody is asked
		waiting, confirmed := mailFile("mmsafe", "hotmail.com", 1, 3), mailFile("mmsafe", "hotmail.com", 10, 2)
		res := b.upload("markers", append(append([]string{}, waiting...), confirmed...)...)
		b.run(4, time.Second, nil)
		for _, email := range append(append([]string{}, waiting...), confirmed...) {
			require.Equal(t, domain.EmailValidationLaneMicrosoftMail, b.detail(res.JobID, email).Lane, email)
		}
		b.exec(`UPDATE email_validation_rows SET reason_code = $2, retry_at = $3 WHERE job_id = $1 AND email = ANY($4)`,
			res.JobID, domain.EmailValidationReasonMSInvalidWaiting, b.clock.Now().Add(24*time.Hour), pq.Array(waiting))
		b.exec(`UPDATE email_validation_rows SET reason_code = $2 WHERE job_id = $1 AND email = ANY($3)`,
			res.JobID, domain.EmailValidationReasonMSInvalidConfirmed, pq.Array(confirmed))
		b.exec(`UPDATE email_validation_state SET mail_invalid_streak = 3`)
		return b, res.JobID, waiting, confirmed
	}
	// checkWith: spell says the stop proves a spell of refusals (a refusal text, refusals in a row): the first confirmations that are no note yet
	// (ms_invalid_confirmed) are taken back with it and are ordinary waiting rows again; at any other stop they stay confirmed.
	checkWith := func(t *testing.T, b *evBed, jobID string, waiting, confirmed []string, spell bool) {
		t.Helper()
		for _, email := range waiting {
			d := b.detail(jobID, email)
			assert.Equal(t, domain.EmailValidationRowWaiting, d.State, email)
			assert.Empty(t, d.Reason, "an ordinary waiting row again: %s", email)
			assert.Nil(t, d.RetryAt, email)
			assert.Zero(t, d.Attempts, email)
		}
		for _, email := range confirmed {
			d := b.detail(jobID, email)
			if spell {
				assert.Equal(t, domain.EmailValidationRowWaiting, d.State, "confirmed during the spell: an ordinary waiting row again: %s", email)
				assert.Empty(t, d.Reason, email)
				assert.Nil(t, d.RetryAt, email)
				assert.Zero(t, d.Attempts, email)
				continue
			}
			assert.Equal(t, domain.EmailValidationReasonMSInvalidConfirmed, d.Reason, "confirmed before: stays confirmed: %s", email)
		}
		assert.Zero(t, b.laneGate().MailInvalidStreak)
		b.countersAddUp(jobID)
	}
	check := func(t *testing.T, b *evBed, jobID string, waiting, confirmed []string) {
		checkWith(t, b, jobID, waiting, confirmed, false)
	}
	t.Run("StopLane, whatever its reason", func(t *testing.T) {
		for _, why := range []string{domain.EmailValidationMailStopRefused, ""} {
			b, jobID, waiting, confirmed := setup(t)
			_, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), why, domain.EmailValidationLaneRests{})
			require.NoError(t, err)
			checkWith(t, b, jobID, waiting, confirmed, why == domain.EmailValidationMailStopRefused)
		}
	})
	t.Run("refusals in a row: they wait for the end of the rest, when each is a second check", func(t *testing.T) {
		b, jobID, waiting, confirmed := setup(t)
		stop, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), domain.EmailValidationMailStopRefusals, domain.EmailValidationLaneRests{})
		require.NoError(t, err)
		for _, email := range waiting {
			d := b.detail(jobID, email)
			assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, d.Reason, email)
			require.NotNil(t, d.RetryAt, email)
			assert.Equal(t, stop.RestUntil.Unix(), d.RetryAt.Unix(), email)
		}
		for _, email := range confirmed {
			d := b.detail(jobID, email)
			assert.Equal(t, domain.EmailValidationRowWaiting, d.State, "confirmed during the spell: an ordinary waiting row again: %s", email)
			assert.Empty(t, d.Reason, email)
			assert.Nil(t, d.RetryAt, email)
		}
		assert.Zero(t, b.laneGate().MailInvalidStreak)
		b.countersAddUp(jobID)
	})
	t.Run("a stop by a count of silent checks", func(t *testing.T) {
		b, jobID, waiting, confirmed := setup(t)
		limits := domain.EmailValidationLaneLimits{A: 5, B: 15}
		for i := 0; i < 6; i++ {
			res, err := b.repo.RecordLaneCheck(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, domain.EmailValidationLaneWindowA, b.clock.Now(), false, false, limits)
			require.NoError(t, err)
			assert.Equal(t, i == 5, res.Stopped)
		}
		check(t, b, jobID, waiting, confirmed)
	})
	t.Run("an answer that comes in while the lane rests", func(t *testing.T) {
		b, jobID, waiting, confirmed := setup(t)
		_, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), "", domain.EmailValidationLaneRests{})
		require.NoError(t, err)
		got, err := b.repo.NoteMailInvalid(b.ctx, evWS, b.clock.Now(), domain.EmailValidationMailInvalidInARow, domain.EmailValidationLaneRests{})
		require.NoError(t, err)
		assert.True(t, got.Released, "it waits for nothing")
		check(t, b, jobID, waiting, confirmed)
	})
	t.Run("a start by hand", func(t *testing.T) {
		b, jobID, waiting, confirmed := setup(t)
		_, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), "", domain.EmailValidationLaneRests{})
		require.NoError(t, err)
		b.exec(`UPDATE email_validation_rows SET reason_code = $2, retry_at = $3 WHERE job_id = $1 AND email = ANY($4)`,
			jobID, domain.EmailValidationReasonMSInvalidWaiting, b.clock.Now().Add(24*time.Hour), pq.Array(waiting))
		require.NoError(t, b.repo.RestartLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, "owner", "Microsoft answers again", b.clock.Now(), domain.EmailValidationLaneRests{}))
		check(t, b, jobID, waiting, confirmed)
	})
	t.Run("the end of the rest", func(t *testing.T) {
		b, jobID, waiting, confirmed := setup(t)
		_, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), "", domain.EmailValidationLaneRests{})
		require.NoError(t, err)
		b.exec(`UPDATE email_validation_rows SET reason_code = $2, retry_at = $3 WHERE job_id = $1 AND email = ANY($4)`,
			jobID, domain.EmailValidationReasonMSInvalidWaiting, b.clock.Now().Add(24*time.Hour), pq.Array(waiting))
		resumed, err := b.repo.ResumeLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now().Add(13*time.Hour), domain.EmailValidationLaneRests{})
		require.NoError(t, err)
		require.True(t, resumed)
		check(t, b, jobID, waiting, confirmed)
	})
	t.Run("a pause", func(t *testing.T) {
		b, jobID, waiting, confirmed := setup(t)
		b.run(2, time.Second, nil) // Microsoft is paused: the worker's next pass
		check(t, b, jobID, waiting, confirmed)
	})
	t.Run("the browser lane's stop touches nobody of the mail lane", func(t *testing.T) {
		b, jobID, waiting, _ := setup(t)
		_, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneWeb, b.clock.Now(), "", domain.EmailValidationLaneRests{})
		require.NoError(t, err)
		for _, email := range waiting {
			assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(jobID, email).Reason, email)
		}
	})
}
