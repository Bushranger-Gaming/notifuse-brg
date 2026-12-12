package service_test

// The Microsoft lane rests and goes on by itself (Adrian, 13 Dec 2026): 12 hours, 24 and then 48 when it
// stops again before 30 checks were made, 12 again after those 30 or a start by hand. Nobody is added,
// rejected or loses the second check because of a stop, and a pause in the settings outlasts the rest.
// Real PostgreSQL, the worker with its clock set, the checker a local server.

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func msSilent(from, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("msnoanswer%d@hotmail.com", from+i)
	}
	return out
}

func msFine(from, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("msbrowser%d@hotmail.com", from+i)
	}
	return out
}

func (b *evBed) laneGate() domain.EmailValidationGate {
	b.t.Helper()
	gate, err := b.repo.GateState(b.ctx, evWS, b.clock.Now().Format("2006-01-02"))
	require.NoError(b.t, err)
	return gate
}

// untilStopped runs the worker until the lane stops, and answers when it did.
func (b *evBed) untilStopped() time.Time {
	b.t.Helper()
	b.run(400, 31*time.Second, func() bool { return b.laneGate().WebStopped })
	gate := b.laneGate()
	require.True(b.t, gate.WebStopped, "%s", b.log.text())
	return *gate.WebStoppedAt
}

func microsoftRestBed(t *testing.T) *evBed {
	settings := evBrowserSettings()
	settings.Groups[domain.EmailValidationGroupMicrosoft].UnknownPagePolicy = domain.EmailValidationUnknownPageNotChecked
	b := newEvBed(t, "UTC", settings)
	require.NoError(t, b.repo.RecordCanary(b.ctx, evWS, b.clock.Now(), true))
	return b
}

func TestLaneRest_TheLaneGoesOnByItselfAfter12Hours(t *testing.T) {
	b := microsoftRestBed(t)
	silent, next := msSilent(1, 6), msFine(1, 3)
	res := b.upload("microsoft", append(append([]string{}, silent...), next...)...)
	stoppedAt := b.untilStopped()

	gate := b.laneGate()
	require.NotNil(t, gate.WebRestUntil)
	assert.Equal(t, stoppedAt.Add(12*time.Hour).Unix(), gate.WebRestUntil.Unix())
	status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationWaitingMicrosoftStopped, status.Job.WaitingReason)
	lane := status.Validator.MicrosoftLane
	require.NotNil(t, lane.ResumesAt)
	assert.Equal(t, gate.WebRestUntil.Unix(), lane.ResumesAt.Unix())
	assert.Equal(t, 12, lane.RestHours)

	// Everybody who got no answer keeps the place, the one whose check stopped the lane included: the
	// second check comes two hours after the rest.
	for _, email := range silent {
		state, attempts, _, retryAt, _ := b.rowRaw(res.JobID, email)
		assert.Equal(t, domain.EmailValidationRowRetry, state)
		assert.Equal(t, 1, attempts)
		require.NotNil(t, retryAt)
		assert.Equal(t, gate.WebRestUntil.Add(2*time.Hour).Unix(), retryAt.Unix(), email)
	}

	// Until the last minute of the rest nothing is asked, also by a server started during it.
	asked := webAsks(b)
	again := service.NewEmailValidationWorker(b.svc, b.checker, b.importer, b.log)
	again.SetClock(b.clock.Now)
	for b.clock.Now().Before(gate.WebRestUntil.Add(-time.Minute)) {
		again.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(30 * time.Minute)
		if b.clock.Now().After(gate.WebRestUntil.Add(-time.Minute)) {
			b.clock.t = gate.WebRestUntil.Add(-time.Minute)
		}
	}
	again.ProcessWorkspace(b.ctx, b.ws)
	assert.Equal(t, asked, webAsks(b), "nothing is asked during the rest")
	assert.True(t, b.laneGate().WebStopped)

	// The rest is over: the next pass asks, and the first asked is somebody new.
	b.clock.t = *gate.WebRestUntil
	again.ProcessWorkspace(b.ctx, b.ws)
	assert.Equal(t, asked+1, webAsks(b), "the first check after the rest, without anybody doing anything")
	assert.Equal(t, 1, b.probe.askedFor(next[0]))
	gate = b.laneGate()
	assert.False(t, gate.WebStopped)
	assert.Nil(t, gate.WebRestUntil)
	assert.Equal(t, domain.EmailValidationLaneRestartedBySelf, gate.WebRestartedBy)
	assert.Equal(t, 1, gate.WebAOf, "only the checks after the rest count")
	status, err = b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.False(t, status.Validator.MicrosoftLane.Stopped)
	assert.Nil(t, status.Validator.MicrosoftLane.ResumesAt)
	assert.Zero(t, status.Validator.MicrosoftLane.RestHours)

	// Then the second checks, and only a second missing answer ends somebody, as the settings say.
	b.run(60, 31*time.Second, func() bool { return b.rowState(res.JobID, next[2]).State == domain.EmailValidationRowPassed })
	for _, email := range silent {
		assert.Equal(t, 1, b.probe.askedFor(email), "the new people come first")
		assert.Equal(t, domain.EmailValidationRowRetry, b.rowState(res.JobID, email).State, "not added, not rejected by the stop")
	}
	b.clock.Advance(2 * time.Hour)
	b.run(200, 31*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())
	gate = b.laneGate()
	assert.False(t, gate.WebStopped, "six second checks without an answer stop nothing")
	assert.Equal(t, 6, gate.WebSecondAsked)
	assert.Equal(t, 0, gate.WebSecondAnswered)
	whole, err := b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	assert.Equal(t, &domain.EmailValidationLaneSecondTries{Asked: 6}, whole.MicrosoftLane.SecondTries)
}

func TestLaneRest_TwiceAsLongWhenItStopsAgainSoon(t *testing.T) {
	b := microsoftRestBed(t)
	rest := func(want int, why string) {
		t.Helper()
		stoppedAt := b.untilStopped()
		gate := b.laneGate()
		assert.Equal(t, want, gate.WebRestHours, why)
		assert.Equal(t, stoppedAt.Add(time.Duration(want)*time.Hour).Unix(), gate.WebRestUntil.Unix(), why)
		b.clock.t = *gate.WebRestUntil
	}
	b.upload("one", msSilent(100, 6)...)
	rest(12, "the first")
	b.upload("two", msSilent(200, 6)...)
	rest(24, "again at once")
	b.upload("three", msSilent(300, 6)...)
	rest(48, "and again")
	b.upload("four", msSilent(400, 6)...)
	rest(48, "never longer")
	b.upload("five", append(msFine(500, 30), msSilent(500, 6)...)...)
	rest(12, "30 checks without a stop bring back the first rest")
	b.upload("six", msSilent(600, 6)...)
	rest(24, "again at once")
	b.upload("seven", msSilent(700, 6)...)
	b.untilStopped()
	assert.Equal(t, 48, b.laneGate().WebRestHours)
	require.NoError(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "Microsoft answers again"))
	assert.Zero(t, b.laneGate().WebRestHours)
	b.upload("eight", msSilent(800, 6)...)
	rest(12, "a start by hand brings back the first rest")
}

// An owner who starts the lane early does not leave the second checks where the long rest had put them.
func TestLaneRest_AStartByHandBringsTheSecondChecksForward(t *testing.T) {
	b := microsoftRestBed(t)
	silent := msSilent(1, 6)
	res := b.upload("microsoft", silent...)
	b.untilStopped()
	require.NoError(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "Microsoft answers again"))
	for _, email := range silent {
		_, _, _, retryAt, _ := b.rowRaw(res.JobID, email)
		assert.Equal(t, b.clock.Now().Add(12*time.Hour).Unix(), retryAt.Unix())
	}
}

func TestLaneRest_APauseByHandOutlastsTheRest(t *testing.T) {
	b := microsoftRestBed(t)
	b.upload("microsoft", append(msSilent(1, 6), msFine(1, 2)...)...)
	b.untilStopped()
	asked := webAsks(b)
	paused := true
	b.ws.Integrations[0].EmailValidationSettings.Groups[domain.EmailValidationGroupMicrosoft].Paused = &paused
	b.clock.t = b.laneGate().WebRestUntil.Add(time.Hour)
	b.run(20, 31*time.Second, func() bool { return false })
	assert.Equal(t, asked, webAsks(b), "the rest is over and the pause is not")
	paused = false
	b.run(20, 31*time.Second, func() bool { return webAsks(b) > asked })
	assert.Equal(t, asked+1, webAsks(b), "the pause was taken away")
}

func TestLaneRest_TwoWorkersStartTheLaneOnce(t *testing.T) {
	b := microsoftRestBed(t)
	b.upload("microsoft", append(msSilent(1, 6), msFine(1, 5)...)...)
	b.untilStopped()
	until := *b.laneGate().WebRestUntil
	resumed, err := b.repo.ResumeLane(b.ctx, evWS, domain.EmailValidationLaneWeb, until.Add(-time.Second))
	require.NoError(t, err)
	assert.False(t, resumed, "not a second early")

	b.clock.t = until
	var wg sync.WaitGroup
	results := make([]bool, 8)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], _ = b.repo.ResumeLane(b.ctx, evWS, domain.EmailValidationLaneWeb, until)
		}(i)
	}
	wg.Wait()
	started := 0
	for _, r := range results {
		if r {
			started++
		}
	}
	assert.Equal(t, 1, started)
}

// A lane that stopped before there were rests has none stored: 12 hours from its stop.
func TestLaneRest_AStopFromBeforeGoesOnToo(t *testing.T) {
	b := microsoftRestBed(t)
	b.upload("microsoft", append(msSilent(1, 6), msFine(1, 2)...)...)
	stoppedAt := b.untilStopped()
	b.exec(`UPDATE email_validation_state SET web_rest_until = NULL, web_rest_hours = 0`)
	gate := b.laneGate()
	require.NotNil(t, gate.WebRestUntil)
	assert.Equal(t, stoppedAt.Add(12*time.Hour).Unix(), gate.WebRestUntil.Unix())
	whole, err := b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	assert.Equal(t, 12, whole.MicrosoftLane.RestHours)
	b.clock.t = *gate.WebRestUntil
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	assert.False(t, b.laneGate().WebStopped)
	b.upload("more", msSilent(50, 6)...)
	b.untilStopped()
	assert.Equal(t, 24, b.laneGate().WebRestHours, "it counts as the first rest")
}

// The first missing answer waits 12 hours on the Microsoft lane only; a second check that is answered is
// counted and ends like a first one.
func TestLaneRest_TheSecondCheckComes12HoursLater(t *testing.T) {
	b := microsoftRestBed(t)
	res := b.upload("both lanes", "msnoanswer1@hotmail.com", "noanswer1@example.test")
	b.run(60, 31*time.Second, func() bool {
		return b.rowState(res.JobID, "msnoanswer1@hotmail.com").State == domain.EmailValidationRowRetry &&
			b.rowState(res.JobID, "noanswer1@example.test").State != domain.EmailValidationRowWaiting
	})
	_, _, _, microsoft, _ := b.rowRaw(res.JobID, "msnoanswer1@hotmail.com")
	_, _, _, other, _ := b.rowRaw(res.JobID, "noanswer1@example.test")
	require.NotNil(t, microsoft)
	require.NotNil(t, other)
	assert.Greater(t, microsoft.Sub(b.clock.Now()), 11*time.Hour)
	assert.Less(t, other.Sub(b.clock.Now()), time.Hour)

	require.NoError(t, b.repo.RecordLaneSecondTry(b.ctx, evWS, true))
	require.NoError(t, b.repo.RecordLaneSecondTry(b.ctx, evWS, false))
	gate := b.laneGate()
	assert.Equal(t, 2, gate.WebSecondAsked)
	assert.Equal(t, 1, gate.WebSecondAnswered)
	assert.Equal(t, 1, gate.WebAOf, "no part of the windows")
}
