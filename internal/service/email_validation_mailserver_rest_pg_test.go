package service_test

// The rests of the mail-server lane, the scenarios of the browser lane's (email_validation_lane_rest_pg_test.go,
// ..._lane_retry_..., ..._lane_second_...) once more for ms_mail: a server that was down, a pause that outlasts
// the rest, second checks that wait for first ones and count for the stop, one worker that resumes it.

import (
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mailAskedAfter is the Microsoft addresses asked by the mail server in the order they were asked, after the first n.
func mailAskedAfter(b *evBed, n int) []string {
	out := emailsOf(b.asked(byMailServer))
	if n > len(out) {
		return nil
	}
	return out[n:]
}

// mailFirstChecksComeFirst: in the two hours after a resume only people never asked are asked, then the second checks.
func mailFirstChecksComeFirst(t *testing.T, b *evBed, resume time.Time, asked int, silent, fresh []string) {
	t.Helper()
	b.runTo(resume.Add(domain.EmailValidationLaneRetryAfterRest - time.Minute))
	// Each once, except the first: its safe at hotmail.com waits for the made-up control there, which a rest or a pause made stale.
	assert.ElementsMatch(t, append([]string{fresh[0]}, fresh...), mailAskedAfter(b, asked), "in the first two hours only the people never asked are asked, each once")
	for _, email := range silent {
		assert.Equal(t, 1, b.probe.askedFor(email), "no second check in the first two hours: %s", email)
	}
	// The second checks come due: they have no answer at all, so each is 11 minutes after the one before it (R14: two stalls within ten minutes rest the
	// server and the person whose check began the rest is asked again), not the 31 seconds of runTo.
	b.clock.t = resume.Add(domain.EmailValidationLaneRetryAfterRest + time.Minute)
	// A person can no longer use the gate's burst: every silent check wants the control inbox, which is asked first in the pass (it uses the burst) and the
	// person's start follows one pass later, so each second check takes two passes: 2 for each of them, and 2 to spare.
	b.run(2*len(silent)+2, silentStep, nil)
	for _, email := range silent {
		assert.Equal(t, 2, b.probe.askedFor(email), "then the second checks: %s", email)
	}
}

// The server was down until 5 hours after the rest: the second checks, which the stop had put at 2 hours after
// the rest, are due when it starts. The 2 hours count from the resume.
func TestMailLaneRest_AServerThatWasDownResumesTheLaneWithFirstChecksFirst(t *testing.T) {
	b := mailRestBed(t)
	silent, fresh := msSilent(1, 6), mailFile("mmsafe", "hotmail.com", 1, 8)
	res := b.upload("microsoft", append(append([]string{}, silent...), fresh...)...)
	b.untilMailStoppedBy(silentStep)
	rest := *b.laneGate().Mail.RestUntil
	for _, at := range retryTimes(b, res.JobID, silent) {
		require.Equal(t, rest.Add(2*time.Hour).Unix(), at.Unix(), "where the stop put them")
	}
	asked := mailAsks(b)

	resume := rest.Add(5 * time.Hour)
	b.clock.t = resume
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	require.False(t, b.laneGate().Mail.Stopped, "%s", b.log.text())
	for _, at := range retryTimes(b, res.JobID, silent) {
		assert.Equal(t, resume.Add(2*time.Hour).Unix(), at.Unix(), "counted from the resume, not from the rest")
	}
	mailFirstChecksComeFirst(t, b, resume, asked, silent, fresh)
}

// Microsoft is paused in the settings for longer than the rest: the lane says stopped, with its time, as long as
// the pause lasts; it goes on when the pause is over, and then the people never asked come first.
func TestMailLaneRest_APauseByHandOutlastsTheRest(t *testing.T) {
	b := mailRestBed(t)
	silent, fresh := msSilent(1, 6), mailFile("mmsafe", "hotmail.com", 1, 8)
	res := b.upload("microsoft", append(append([]string{}, silent...), fresh...)...)
	b.untilMailStoppedBy(silentStep)
	rest := *b.laneGate().Mail.RestUntil
	asked := mailAsks(b)
	b.pauseMicrosoft(true)

	for _, at := range []time.Time{rest.Add(time.Second), rest.Add(time.Hour), rest.Add(5 * time.Hour)} {
		b.clock.t = at
		b.run(3, 31*time.Second, nil)
		gate := b.laneGate()
		assert.True(t, gate.Mail.Stopped, "the rest is over and the pause is not: %s", at.Sub(rest))
		require.NotNil(t, gate.Mail.RestUntil)
		assert.Equal(t, rest.Unix(), gate.Mail.RestUntil.Unix(), "its time stays")
		assert.Empty(t, gate.Mail.RestartedBy, "nothing went on by itself")
		whole, err := b.svc.Status(b.ctx, evWS)
		require.NoError(t, err)
		require.NotNil(t, whole.MicrosoftMailLane)
		assert.True(t, whole.MicrosoftMailLane.Stopped)
		assert.Equal(t, rest.Unix(), whole.MicrosoftMailLane.ResumesAt.Unix())
	}
	assert.Equal(t, asked, mailAsks(b), "nothing is asked")

	b.pauseMicrosoft(false)
	resume := b.clock.Now()
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	gate := b.laneGate()
	require.False(t, gate.Mail.Stopped, "it goes on in the pass that finds the pause gone")
	assert.Equal(t, domain.EmailValidationLaneRestartedBySelf, gate.Mail.RestartedBy)
	assert.Equal(t, resume.Unix(), gate.Mail.RestartedAt.Unix())
	for _, at := range retryTimes(b, res.JobID, silent) {
		assert.Equal(t, resume.Add(2*time.Hour).Unix(), at.Unix())
	}
	mailFirstChecksComeFirst(t, b, resume, asked, silent, fresh)
}

// A person of the mail lane whose first check got no answer waits 12 hours for the second; a second check is counted
// and ends like a first one; the other lane's people wait their own time.
func TestMailLaneRest_TheSecondCheckComes12HoursLater(t *testing.T) {
	b := mailRestBed(t)
	res := b.upload("lanes", "msnoanswer1@hotmail.com", "noanswer1@example.test")
	b.run(60, 31*time.Second, func() bool {
		return b.rowState(res.JobID, "msnoanswer1@hotmail.com").State == domain.EmailValidationRowRetry &&
			b.rowState(res.JobID, "noanswer1@example.test").State != domain.EmailValidationRowWaiting
	})
	_, _, _, mail, _ := b.rowRaw(res.JobID, "msnoanswer1@hotmail.com")
	_, _, _, other, _ := b.rowRaw(res.JobID, "noanswer1@example.test")
	require.NotNil(t, mail)
	require.NotNil(t, other)
	assert.GreaterOrEqual(t, mail.Sub(b.clock.Now()), 11*time.Hour)
	assert.Less(t, other.Sub(b.clock.Now()), time.Hour)

	require.NoError(t, b.repo.RecordLaneSecondTry(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, true))
	require.NoError(t, b.repo.RecordLaneSecondTry(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, false))
	gate := b.laneGate()
	assert.Equal(t, 2, gate.Mail.SecondAsked)
	assert.Equal(t, 1, gate.Mail.SecondAnswered)
	assert.Zero(t, gate.WebSecondAsked, "the browser's count is its own")
	assert.Equal(t, 1, gate.Mail.AOf, "the counter alone writes no check")
}

// Only second checks are left and Microsoft is silent: the lane stops after the 6th silent one, rests 12 hours,
// and the others keep their second check. The sixth stops it, and they count in the status.
func TestMailLaneStop_SecondChecksCountAndStopTheLane(t *testing.T) {
	b := mailRestBed(t)
	silent := msSilent(1, 14)
	res := b.upload("asked once", silent[:5]...)
	b.untilAllRetryBy(res.JobID, silent[:5], silentStep)
	res2 := b.upload("more", silent[5:]...)
	b.run(80, silentStep, func() bool {
		return b.rowState(res2.JobID, silent[13]).State == domain.EmailValidationRowRetry || b.laneGate().Mail.Stopped
	})
	// 14 first checks without an answer stop the lane on the sixth: the first checks are the first rest.
	require.True(t, b.laneGate().Mail.Stopped)
	// Leave it as a resume leaves it: running, the windows empty, every second check due.
	until := *b.laneGate().Mail.RestUntil
	b.clock.t = until
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	require.False(t, b.laneGate().Mail.Stopped)
	b.exec(`UPDATE email_validation_rows SET retry_at = $1 WHERE state = 'retry'`, b.clock.Now())
	b.exec(`UPDATE email_validation_rows SET state = 'retry', attempts = 1, retry_at = $1 WHERE state = 'waiting' AND lane = 'ms_mail'`, b.clock.Now())
	b.exec(`UPDATE email_validation_jobs j SET n_retry = (SELECT COUNT(*) FROM email_validation_rows r WHERE r.job_id = j.id AND r.state = 'retry'),
		n_waiting = (SELECT COUNT(*) FROM email_validation_rows r WHERE r.job_id = j.id AND r.state = 'waiting')`)
	b.exec(`UPDATE email_validation_state SET mail_since_check_id = (SELECT COALESCE(MAX(id), 0) FROM email_validation_lane_checks)`)
	asked := mailAsks(b)

	b.run(80, silentStep, func() bool { return b.laneGate().Mail.Stopped })
	gate := b.laneGate()
	require.True(t, gate.Mail.Stopped, "the sixth second check without an answer stops the lane: %s", b.log.text())
	assert.Equal(t, 6, mailAsks(b)-asked, "exactly six second checks, not one every few minutes until everybody has used up the chance")
	assert.Equal(t, 6, gate.Mail.StoppedSilent)
	assert.Equal(t, 6, gate.Mail.SecondAsked, "the lane counts them")
	assert.Zero(t, gate.Mail.SecondAnswered)
	second := 0
	require.NoError(t, b.db.QueryRow(`SELECT COUNT(*) FILTER (WHERE second) FROM email_validation_lane_checks WHERE lane = 'ms_mail'`).Scan(&second))
	assert.Equal(t, 6, second, "stored as second checks")
	assert.Equal(t, 24, gate.Mail.RestHours, "it stopped before 30 checks were made since the last rest: twice as long")
	status, err := b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	assert.Equal(t, &domain.EmailValidationLaneSecondTries{Asked: 6}, status.MicrosoftMailLane.SecondTries)
	assert.Zero(t, gate.WebSecondAsked)
}

// Second checks wait for proof as in the browser lane: 5 first checks in the last two hours, or no first check due.
func TestMailLaneRest_SecondChecksWaitForFirstChecks(t *testing.T) {
	scenario := func(t *testing.T, fresh []string) (*evBed, []string) {
		b := mailRestBed(t)
		silent := msSilent(1, 5)
		first := b.upload("asked before", silent...)
		b.untilAllRetryBy(first.JobID, silent, silentStep)
		require.False(t, b.laneGate().Mail.Stopped)
		// Only the checks after this count for the stop: this test is about the order, not about the stop.
		b.exec(`UPDATE email_validation_state SET mail_since_check_id = (SELECT COALESCE(MAX(id), 0) FROM email_validation_lane_checks)`)
		b.pauseMicrosoft(true)
		b.upload("never asked", fresh...)
		begin := b.clock.Now()
		b.exec(`UPDATE email_validation_rows SET retry_at = $1 WHERE state = 'retry'`, begin.Add(time.Hour))
		b.clock.t = begin.Add(6 * time.Hour)
		b.run(3, 31*time.Second, nil)
		assert.Equal(t, len(silent), mailAsks(b), "paused: nobody is asked")
		b.pauseMicrosoft(false)
		b.hotmailControlGood() // the pause made the made-up control at hotmail.com stale; it was asked again meanwhile
		return b, silent
	}
	t.Run("5 first checks come before any second one", func(t *testing.T) {
		fresh := mailFile("mmsafe", "hotmail.com", 1, 8)
		b, silent := scenario(t, fresh)
		b.run(60, silentStep, func() bool { return mailAsks(b) >= len(silent)+len(fresh)+len(silent) })
		order := mailAskedAfter(b, len(silent))
		require.GreaterOrEqual(t, len(order), 6, "%s", b.log.text())
		assert.ElementsMatch(t, fresh[:5], order[:5], "five first checks before any second one")
		assert.Contains(t, silent, order[5], "and then the second checks are free to go")
	})
	t.Run("with no first check left the second ones go", func(t *testing.T) {
		fresh := mailFile("mmsafe", "hotmail.com", 1, 3)
		b, silent := scenario(t, fresh)
		b.run(60, silentStep, func() bool { return mailAsks(b) >= len(silent)+len(fresh)+len(silent) })
		order := mailAskedAfter(b, len(silent))
		require.Len(t, order, len(fresh)+len(silent), "%s", b.log.text())
		assert.ElementsMatch(t, fresh, order[:3], "the three first checks go first: not 5, so the second checks wait")
		assert.ElementsMatch(t, silent, order[3:], "none is left: the second checks go")
	})
	t.Run("the repository claims the same", func(t *testing.T) {
		fresh := mailFile("mmsafe", "hotmail.com", 1, 8)
		b, silent := scenario(t, fresh)
		claim := func() string {
			var email string
			_, err := b.repo.ProcessNextProbe(b.ctx, evWS, b.clock.Now(), domain.EmailValidationLaneMicrosoftMail, nil,
				func(row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
					email = row.Email
					return domain.EmailValidationDecision{LastError: "left as it was"}, nil
				})
			require.NoError(t, err)
			return email
		}
		has := func() bool {
			ok, err := b.repo.HasProbeWork(b.ctx, evWS, b.clock.Now(), domain.EmailValidationLaneMicrosoftMail, nil)
			require.NoError(t, err)
			return ok
		}
		require.True(t, has())
		assert.Equal(t, fresh[0], claim(), "first checks are due, and fewer than 5 were made: a first check")
		limits := (&domain.EmailValidationSettings{}).MailStopLimits()
		record := func() {
			_, err := b.repo.RecordLaneCheck(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, domain.EmailValidationLaneWindowA, b.clock.Now().Add(-90*time.Minute), true, false, limits)
			require.NoError(t, err)
		}
		b.exec(`DELETE FROM email_validation_lane_checks`)
		for i := 0; i < domain.EmailValidationLaneRetryProofChecks-1; i++ {
			record()
		}
		assert.NotContains(t, silent, claim(), "four first checks are not enough")
		record()
		assert.Contains(t, silent, claim(), "five are")
		b.exec(`UPDATE email_validation_lane_checks SET at = $1`, b.clock.Now().Add(-3*time.Hour))
		assert.NotContains(t, silent, claim(), "checks of three hours ago are no proof")
		// The proof is the lane's own: five first checks of the BROWSER lane prove nothing for the mail lane.
		b.exec(`UPDATE email_validation_lane_checks SET lane = 'web', at = $1`, b.clock.Now().Add(-time.Minute))
		assert.NotContains(t, silent, claim(), "the browser's first checks are no proof of the mail server")
	})
}

// Two workers at once resume the mail lane once, and a second early does nothing; its second checks move behind it.
func TestMailLaneRest_TwoWorkersStartTheLaneOnce(t *testing.T) {
	b := mailRestBed(t)
	silent := msSilent(1, 6)
	res := b.upload("microsoft", append(append([]string{}, silent...), mailFile("mmsafe", "hotmail.com", 1, 5)...)...)
	b.untilMailStopped()
	until := *b.laneGate().Mail.RestUntil
	before := retryTimes(b, res.JobID, silent)
	resumed, err := b.repo.ResumeLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, until.Add(-time.Second), domain.EmailValidationLaneRests{})
	require.NoError(t, err)
	assert.False(t, resumed, "not a second early")
	assert.Equal(t, before, retryTimes(b, res.JobID, silent), "and nothing moved")

	at := until.Add(3 * time.Hour)
	b.clock.t = at
	var wg sync.WaitGroup
	results := make([]bool, 8)
	errs := make([]error, len(results))
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = b.repo.ResumeLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, at, domain.EmailValidationLaneRests{})
		}(i)
	}
	wg.Wait()
	started := 0
	for i, r := range results {
		require.NoError(t, errs[i])
		if r {
			started++
		}
	}
	assert.Equal(t, 1, started)
	for _, got := range retryTimes(b, res.JobID, silent) {
		assert.Equal(t, at.Add(2*time.Hour).Unix(), got.Unix())
	}
	assert.False(t, b.laneGate().WebStopped, "only the mail lane's columns moved")
}

// A start by hand: the second checks come between 2 and 12 hours from now, the rest begins again at 12, and
// the browser lane's stop is not touched. Starting a lane that is not stopped is refused.
func TestMailLaneRest_AStartByHandMovesTheSecondChecksAndIsRefusedWhenNotStopped(t *testing.T) {
	b := mailRestBed(t)
	silent := msSilent(1, 6)
	res := b.upload("microsoft", silent...)
	b.untilMailStopped()
	require.Error(t, b.repo.RestartLane(b.ctx, evWS, domain.EmailValidationLaneWeb, "owner", "the browser is not stopped", b.clock.Now(), domain.EmailValidationLaneRests{}), "the browser lane is not stopped")
	assert.True(t, b.laneGate().Mail.Stopped, "and asking for it changed nothing of the mail lane")
	now := b.clock.Now()
	// One is planned for a week away, one for the next minute.
	b.exec(`UPDATE email_validation_rows SET retry_at = $2 WHERE job_id = $1 AND email = $3`, res.JobID, now.Add(7*24*time.Hour), silent[0])
	b.exec(`UPDATE email_validation_rows SET retry_at = $2 WHERE job_id = $1 AND email = $3`, res.JobID, now.Add(time.Minute), silent[1])
	require.NoError(t, b.repo.RestartLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, "owner", "Microsoft answers again", now, domain.EmailValidationLaneRests{}))
	_, _, _, far, _ := b.rowRaw(res.JobID, silent[0])
	_, _, _, near, _ := b.rowRaw(res.JobID, silent[1])
	assert.Equal(t, now.Add(12*time.Hour).Unix(), far.Unix(), "the late one comes forward to 12 hours")
	assert.Equal(t, now.Add(2*time.Hour).Unix(), near.Unix(), "the early one is moved to 2 hours")
	assert.ErrorIs(t, b.repo.RestartLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, "owner", "twice", now, domain.EmailValidationLaneRests{}), domain.ErrEmailValidationLaneNotStopped)
}
