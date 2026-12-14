package service_test

// Fix round 1 of the Microsoft lane that goes on by itself: whoever left the second checks where they are
// (a stop of the version before, a server that was down, a pause by hand), the first checks come before
// them, and while Microsoft is paused in the settings the stopped lane does not go on. Real PostgreSQL,
// the worker with its clock set, the checker a local server.

import (
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runTo makes passes, 31 seconds of the injected clock apart, until the clock has come to end.
func (b *evBed) runTo(end time.Time) {
	b.t.Helper()
	for b.clock.Now().Before(end) {
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(31 * time.Second)
	}
}

// webAskedAfter is the addresses the web lane was asked, in the order they were asked, after its first n asks.
func webAskedAfter(b *evBed, n int) []string {
	b.probe.mu.Lock()
	defer b.probe.mu.Unlock()
	var out []string
	for _, a := range b.probe.asked {
		if a.lane == "web" {
			out = append(out, a.email)
		}
	}
	if n > len(out) {
		return nil
	}
	return out[n:]
}

// retryTimes is when every one of the people is asked the second time; each must be in retry.
func retryTimes(b *evBed, jobID string, emails []string) []time.Time {
	b.t.Helper()
	out := make([]time.Time, len(emails))
	for i, email := range emails {
		state, _, _, retryAt, _ := b.rowRaw(jobID, email)
		require.Equal(b.t, domain.EmailValidationRowRetry, state, email)
		require.NotNil(b.t, retryAt, email)
		out[i] = *retryAt
	}
	return out
}

// untilAllRetry runs the worker until every one of the people is waiting for the second check.
func (b *evBed) untilAllRetry(jobID string, emails []string) {
	b.untilAllRetryBy(jobID, emails, 31*time.Second)
}

// untilAllRetryBy is untilAllRetry with the time between the passes the test says: silentStep when the checks have no answer at all (R14: two stalls
// within ten minutes rest the server).
func (b *evBed) untilAllRetryBy(jobID string, emails []string, step time.Duration) {
	b.t.Helper()
	b.run(80, step, func() bool {
		for _, email := range emails {
			if b.rowState(jobID, email).State != domain.EmailValidationRowRetry {
				return false
			}
		}
		return true
	})
	retryTimes(b, jobID, emails)
}

func pauseMicrosoft(b *evBed, paused bool) {
	b.ws.Integrations[0].EmailValidationSettings.Groups[domain.EmailValidationGroupMicrosoft].Paused = &paused
}

// firstChecksComeFirst is what has to hold after a lane went on at resume: in the first two hours
// nobody is asked a second time and everybody never asked is asked once, and then the second checks begin.
func firstChecksComeFirst(t *testing.T, b *evBed, resume time.Time, asked int, silent, fresh []string) {
	t.Helper()
	b.runTo(resume.Add(domain.EmailValidationLaneRetryAfterRest - time.Minute))
	got := webAskedAfter(b, asked)
	assert.ElementsMatch(t, fresh, got, "in the first two hours of the lane only the people never asked are asked, each once")
	for _, email := range silent {
		assert.Equal(t, 1, b.probe.askedFor(email), "no second check in the first two hours: %s", email)
	}
	b.runTo(resume.Add(domain.EmailValidationLaneRetryAfterRest + time.Minute))
	b.run(len(silent)+2, 31*time.Second, nil)
	for _, email := range silent {
		assert.Equal(t, 2, b.probe.askedFor(email), "then the second checks: %s", email)
	}
}

// A stop as the version before (57) left it: the state row says stopped and nothing else, the people it
// held back wait for 30 minutes after the stop. The rest counts from the stop, and when it is over the
// people never asked come first, whatever time the second checks carry.
func TestLaneRest_AStopOfTheVersionBeforeIsFollowedByFirstChecks(t *testing.T) {
	b := microsoftRestBed(t)
	silent, fresh := msSilent(1, 5), msFine(1, 8)
	asked := b.upload("asked before the stop", silent...)
	b.untilAllRetry(asked.JobID, silent)
	require.False(t, b.laneGate().WebStopped, "five checks without an answer do not stop the lane")
	stop := b.clock.Now()
	b.exec(`UPDATE email_validation_state SET web_stopped = TRUE, web_stopped_at = $1, web_stopped_silent = 6, web_stopped_of = 30,
		web_stopped_window = 'a', web_rest_until = NULL, web_rest_hours = 0`, stop)
	b.exec(`UPDATE email_validation_rows SET retry_at = $1, attempts = 1 WHERE state = 'retry'`, stop.Add(30*time.Minute))
	later := b.upload("never asked", fresh...)
	for _, at := range retryTimes(b, asked.JobID, silent) {
		require.Equal(t, stop.Add(30*time.Minute).Unix(), at.Unix(), "as the version before left them")
	}

	gate := b.laneGate()
	require.True(t, gate.WebStopped)
	require.NotNil(t, gate.WebRestUntil)
	rest := stop.Add(12 * time.Hour)
	assert.Equal(t, rest.Unix(), gate.WebRestUntil.Unix(), "12 hours from the stop")
	asks := webAsks(b)
	b.runTo(rest.Add(-time.Minute))
	assert.Equal(t, asks, webAsks(b), "nothing is asked during the rest")

	b.clock.t = rest
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	gate = b.laneGate()
	require.False(t, gate.WebStopped, "%s", b.log.text())
	assert.Equal(t, rest.Unix(), gate.WebRestartedAt.Unix())
	for _, at := range retryTimes(b, asked.JobID, silent) {
		assert.Equal(t, rest.Add(2*time.Hour).Unix(), at.Unix(), "the second checks come 2 hours after the resume")
	}
	firstChecksComeFirst(t, b, rest, asks, silent, fresh)
	assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(later.JobID, fresh[7]).State)

	// A stop of the version before counts as the first rest: the next one is twice as long.
	b.upload("more", msSilent(50, 6)...)
	b.untilStopped()
	assert.Equal(t, 24, b.laneGate().WebRestHours)
}

// The server was down until 5 hours after the rest: the second checks, which the stop had put at 2
// hours after the rest, are due when it starts. The 2 hours count from the resume.
func TestLaneRest_AServerThatWasDownResumesTheLaneWithFirstChecksFirst(t *testing.T) {
	b := microsoftRestBed(t)
	silent, fresh := msSilent(1, 6), msFine(1, 8)
	res := b.upload("microsoft", append(append([]string{}, silent...), fresh...)...)
	b.untilStopped()
	rest := *b.laneGate().WebRestUntil
	for _, at := range retryTimes(b, res.JobID, silent) {
		require.Equal(t, rest.Add(2*time.Hour).Unix(), at.Unix(), "where the stop put them")
	}
	asked := webAsks(b)

	resume := rest.Add(5 * time.Hour)
	b.clock.t = resume
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	require.False(t, b.laneGate().WebStopped, "%s", b.log.text())
	for _, at := range retryTimes(b, res.JobID, silent) {
		assert.Equal(t, resume.Add(2*time.Hour).Unix(), at.Unix(), "counted from the resume, not from the rest")
	}
	firstChecksComeFirst(t, b, resume, asked, silent, fresh)
}

// Microsoft is paused in the settings for longer than the rest: the lane says stopped, with its time, as
// long as the pause lasts; it goes on when the pause is over, and then the people never asked come first.
func TestLaneRest_APauseByHandOutlastsTheRest(t *testing.T) {
	b := microsoftRestBed(t)
	silent, fresh := msSilent(1, 6), msFine(1, 8)
	res := b.upload("microsoft", append(append([]string{}, silent...), fresh...)...)
	b.untilStopped()
	rest := *b.laneGate().WebRestUntil
	asked := webAsks(b)
	pauseMicrosoft(b, true)

	for _, at := range []time.Time{rest.Add(time.Second), rest.Add(time.Hour), rest.Add(5 * time.Hour)} {
		b.clock.t = at
		b.run(3, 31*time.Second, nil)
		gate := b.laneGate()
		assert.True(t, gate.WebStopped, "the rest is over and the pause is not: %s", at.Sub(rest))
		require.NotNil(t, gate.WebRestUntil)
		assert.Equal(t, rest.Unix(), gate.WebRestUntil.Unix(), "its time stays")
		assert.Empty(t, gate.WebRestartedBy, "nothing went on by itself")
		whole, err := b.svc.Status(b.ctx, evWS)
		require.NoError(t, err)
		assert.True(t, whole.MicrosoftLane.Stopped)
		require.NotNil(t, whole.MicrosoftLane.ResumesAt)
		assert.Equal(t, rest.Unix(), whole.MicrosoftLane.ResumesAt.Unix())
	}
	assert.Equal(t, asked, webAsks(b), "nothing is asked")

	pauseMicrosoft(b, false)
	resume := b.clock.Now()
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	gate := b.laneGate()
	require.False(t, gate.WebStopped, "it goes on in the pass that finds the pause gone")
	assert.Equal(t, domain.EmailValidationLaneRestartedBySelf, gate.WebRestartedBy)
	assert.Equal(t, resume.Unix(), gate.WebRestartedAt.Unix())
	for _, at := range retryTimes(b, res.JobID, silent) {
		assert.Equal(t, resume.Add(2*time.Hour).Unix(), at.Unix())
	}
	firstChecksComeFirst(t, b, resume, asked, silent, fresh)
}

// Microsoft is paused for hours with no stop at all, and the second checks come due in that time. After
// the pause 5 first checks come before any second one; when there is no first check left, the second ones go.
func TestLaneRest_SecondChecksWaitForFirstChecks(t *testing.T) {
	scenario := func(t *testing.T, fresh []string) (*evBed, []string) {
		b := microsoftRestBed(t)
		// This test is about the order of the checks, not about the stop: the 5 first and the 5 second
		// checks without an answer would stop the lane at the default limit (second checks count for it).
		b.ws.Integrations[0].EmailValidationSettings.WebStopMax = domain.EmailValidationMaxWebStop
		silent := msSilent(1, 5)
		first := b.upload("asked before", silent...)
		b.untilAllRetry(first.JobID, silent)
		require.False(t, b.laneGate().WebStopped)
		pauseMicrosoft(b, true)
		b.upload("never asked", fresh...)
		begin := b.clock.Now()
		b.exec(`UPDATE email_validation_rows SET retry_at = $1 WHERE state = 'retry'`, begin.Add(time.Hour))
		b.clock.t = begin.Add(6 * time.Hour)
		b.run(3, 31*time.Second, nil)
		assert.Equal(t, len(silent), webAsks(b), "paused: nobody is asked")
		for _, at := range retryTimes(b, first.JobID, silent) {
			require.True(t, at.Before(b.clock.Now()), "the second checks are due")
		}
		pauseMicrosoft(b, false)
		return b, silent
	}

	t.Run("5 first checks come before any second one", func(t *testing.T) {
		fresh := msFine(1, 8)
		b, silent := scenario(t, fresh)
		// The people of the first job are first in line, and after 5 first checks they may go.
		b.run(30, 31*time.Second, func() bool { return webAsks(b) >= len(silent)+len(fresh)+len(silent) })
		order := webAskedAfter(b, len(silent))
		require.GreaterOrEqual(t, len(order), 6, "%s", b.log.text())
		assert.ElementsMatch(t, fresh[:5], order[:5], "five first checks before any second one")
		assert.Contains(t, silent, order[5], "and then the second checks are free to go, in the order of the file")
	})

	t.Run("with no first check left the second ones go", func(t *testing.T) {
		fresh := msFine(1, 3)
		b, silent := scenario(t, fresh)
		b.run(30, 31*time.Second, func() bool { return webAsks(b) >= len(silent)+len(fresh)+len(silent) })
		order := webAskedAfter(b, len(silent))
		require.Len(t, order, len(fresh)+len(silent), "%s", b.log.text())
		assert.ElementsMatch(t, fresh, order[:3], "the three first checks go first: not 5, so the second checks wait")
		assert.ElementsMatch(t, silent, order[3:], "none is left: the second checks go")
	})

	t.Run("the repository claims the same", func(t *testing.T) {
		fresh := msFine(1, 8)
		b, silent := scenario(t, fresh)
		claim := func() string {
			var email string
			_, err := b.repo.ProcessNextProbe(b.ctx, evWS, b.clock.Now(), domain.EmailValidationLaneWeb, nil,
				func(row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
					email = row.Email
					return domain.EmailValidationDecision{LastError: "left as it was"}, nil
				})
			require.NoError(t, err)
			return email
		}
		has := func() bool {
			ok, err := b.repo.HasProbeWork(b.ctx, evWS, b.clock.Now(), domain.EmailValidationLaneWeb, nil)
			require.NoError(t, err)
			return ok
		}
		require.True(t, has())
		assert.Equal(t, fresh[0], claim(), "first checks are due, and fewer than 5 were made: a first check")
		// Five first checks in the last two hours let the second ones in; four do not.
		limits := (&domain.EmailValidationSettings{}).WebStopLimits()
		record := func() {
			_, err := b.repo.RecordLaneCheck(b.ctx, evWS, domain.EmailValidationLaneWeb, domain.EmailValidationLaneWindowA, b.clock.Now().Add(-90*time.Minute), true, false, limits)
			require.NoError(t, err)
		}
		b.exec(`DELETE FROM email_validation_lane_checks`)
		for i := 0; i < domain.EmailValidationLaneRetryProofChecks-1; i++ {
			record()
		}
		assert.NotContains(t, silent, claim(), "four first checks are not enough")
		record()
		assert.Contains(t, silent, claim(), "five are")
		assert.True(t, has())
		// First checks made long ago prove nothing.
		b.exec(`UPDATE email_validation_lane_checks SET at = $1`, b.clock.Now().Add(-3*time.Hour))
		assert.NotContains(t, silent, claim(), "checks of three hours ago are no proof")
		// Another lane is not held by any of this.
		ok, err := b.repo.ProcessNextProbe(b.ctx, evWS, b.clock.Now(), domain.EmailValidationLanePort25, nil,
			func(domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
				t.Fatal("no row of port 25 here")
				return domain.EmailValidationDecision{}, nil
			})
		require.NoError(t, err)
		assert.False(t, ok)
	})
}

func TestLaneRest_TwoWorkersStartTheLaneOnce(t *testing.T) {
	b := microsoftRestBed(t)
	silent := msSilent(1, 6)
	res := b.upload("microsoft", append(append([]string{}, silent...), msFine(1, 5)...)...)
	b.untilStopped()
	until := *b.laneGate().WebRestUntil
	before := retryTimes(b, res.JobID, silent)
	resumed, err := b.repo.ResumeLane(b.ctx, evWS, domain.EmailValidationLaneWeb, until.Add(-time.Second), domain.EmailValidationLaneRests{})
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
			results[i], errs[i] = b.repo.ResumeLane(b.ctx, evWS, domain.EmailValidationLaneWeb, at, domain.EmailValidationLaneRests{})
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
}

// An owner who starts the lane early does not leave the second checks where the long rest had put them:
// they come between 2 and 12 hours from now, later ones sooner, earlier ones later.
func TestLaneRest_AStartByHandBringsTheSecondChecksIntoTwoToTwelveHours(t *testing.T) {
	b := microsoftRestBed(t)
	silent := msSilent(1, 6)
	res := b.upload("microsoft", silent...)
	b.untilStopped()
	now := b.clock.Now()
	for i, offset := range []time.Duration{30 * time.Minute, 5 * time.Hour, 30 * time.Hour, 2 * time.Hour, 12 * time.Hour, time.Hour} {
		b.exec(`UPDATE email_validation_rows SET retry_at = $1 WHERE job_id = $2 AND email = $3`, now.Add(offset), res.JobID, silent[i])
	}
	require.NoError(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "Microsoft answers again", "", 0))
	want := []time.Duration{2 * time.Hour, 5 * time.Hour, 12 * time.Hour, 2 * time.Hour, 12 * time.Hour, 2 * time.Hour}
	for i, got := range retryTimes(b, res.JobID, silent) {
		assert.Equal(t, now.Add(want[i]).Unix(), got.Unix(), silent[i])
	}
}
