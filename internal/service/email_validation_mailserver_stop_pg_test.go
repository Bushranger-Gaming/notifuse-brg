package service_test

// The stop and the rests of the mail-server lane of Microsoft (ms_mail): the rules of the browser lane apply to it
// too, counted apart. The stop's state is the mail_* columns of the gate's one row, the same code as for the
// browser's web_* columns, by prefix. Real PostgreSQL, the worker with its clock set, a local checker.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mailRestBed asks every Microsoft domain by the mail server at 4 a minute; the control inbox has answered safe.
func mailRestBed(t *testing.T) *evBed {
	t.Helper()
	b := newEvBed(t, "UTC", evMailSettings(true, true, 4))
	require.NoError(t, b.repo.RecordCanary(b.ctx, evWS, b.clock.Now(), true))
	return b
}

// A check with no answer at all is a stall of its server's port 25 (R14), and two of them within 10 minutes rest the server: the checks that have no
// answer are 11 minutes apart here, so that no server meets a rest in a test about something else.
func (b *evBed) untilMailStopped() time.Time { return b.untilMailStoppedBy(31 * time.Second) }

// untilMailStoppedBy is untilMailStopped with the time between the passes the test says (silentStep when the checks have no answer at all).
func (b *evBed) untilMailStoppedBy(step time.Duration) time.Time {
	b.t.Helper()
	b.run(400, step, func() bool { return b.laneGate().Mail.Stopped })
	gate := b.laneGate()
	require.True(b.t, gate.Mail.Stopped, "%s", b.log.text())
	return *gate.Mail.StoppedAt
}

func mailAsks(b *evBed) int { return len(b.asked(byMailServer)) }

// silentStep is the time between two passes where the checks have no answer at all: more than the 10 minutes in which two stalls rest a server (R14).
const silentStep = 11 * time.Minute

// More than 5 of the last 30 checks without an answer stop the mail lane, which rests 12 hours; while it rests
// Gmail and everybody else go on, and the people of the lane keep their place; the browser lane is not touched.
func TestMailLaneStop_SixSilentChecksStopItAndEverybodyElseGoesOn(t *testing.T) {
	b := mailRestBed(t)
	silent, next, gmail := msSilent(1, 6), mailFile("mmsafe", "hotmail.com", 1, 3), mailFile("safe", "gmail.com", 1, 8)
	res := b.upload("stop", append(append(append([]string{}, silent...), next...), gmail...)...)
	stoppedAt := b.untilMailStopped()

	gate := b.laneGate()
	assert.False(t, gate.WebStopped, "the browser lane is not the mail lane")
	assert.Zero(t, gate.WebAOf+gate.WebBOf, "and it saw none of these checks")
	assert.Equal(t, 6, gate.Mail.StoppedSilent)
	assert.Equal(t, 6, gate.Mail.StoppedOf)
	assert.Equal(t, domain.EmailValidationLaneWindowA, gate.Mail.StoppedWindow)
	assert.Equal(t, 6, gate.Mail.ASilent)
	assert.Equal(t, 12, gate.Mail.RestHours)
	require.NotNil(t, gate.Mail.RestUntil)
	assert.Equal(t, stoppedAt.Add(12*time.Hour).Unix(), gate.Mail.RestUntil.Unix())
	assert.Equal(t, gate.Mail.StoppedAt.Add(12*time.Hour).Unix(), gate.Mail.RestUntil.Unix())

	// Everybody who got no answer keeps the place: the second check comes two hours after the rest.
	for _, email := range silent {
		state, attempts, _, retryAt, _ := b.rowRaw(res.JobID, email)
		assert.Equal(t, domain.EmailValidationRowRetry, state, email)
		assert.Equal(t, 1, attempts, email)
		require.NotNil(t, retryAt, email)
		assert.Equal(t, gate.Mail.RestUntil.Add(2*time.Hour).Unix(), retryAt.Unix(), email)
	}

	// Gmail goes on during the rest, the people of the mail lane wait and nothing about them is decided.
	asked := mailAsks(b)
	b.run(400, 31*time.Second, func() bool {
		for _, email := range gmail {
			if b.rowState(res.JobID, email).State != domain.EmailValidationRowPassed {
				return false
			}
		}
		return true
	})
	for _, email := range gmail {
		assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(res.JobID, email).State, "Gmail goes on: %s", email)
	}
	assert.Equal(t, asked, mailAsks(b), "nothing of the mail lane is asked during its rest")
	for _, email := range next {
		assert.Equal(t, domain.EmailValidationRowWaiting, b.rowState(res.JobID, email).State, "nobody is decided by a stop: %s", email)
		assert.Zero(t, b.probe.askedFor(email), email)
	}
	assert.True(t, b.laneGate().Mail.Stopped)

	// The status: the mail lane's own brake, with its time; the browser's brake says nothing is wrong there.
	status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationWaitingMicrosoftStopped, status.Job.WaitingReason, "everybody who is left waits for the stopped lane")
	lane := status.Validator.MicrosoftMailLane
	require.NotNil(t, lane)
	assert.True(t, lane.Stopped)
	assert.Equal(t, 12, lane.RestHours)
	require.NotNil(t, lane.ResumesAt)
	assert.Equal(t, gate.Mail.RestUntil.Unix(), lane.ResumesAt.Unix())
	assert.Equal(t, "window_a", lane.StoppedBy)
	assert.Equal(t, "6 of the last 6 checks got no answer", lane.Text)
	assert.Equal(t, &domain.EmailValidationLaneWindowCount{Silent: 6, Of: 6, Max: 5}, lane.WindowA)
	assert.Equal(t, &domain.EmailValidationLaneWindowCount{Max: 15}, lane.WindowB)
	if web := status.Validator.MicrosoftLane; web != nil {
		assert.False(t, web.Stopped)
	}

	// A server that starts during the rest changes nothing, nor does the last minute of it.
	again := service.NewEmailValidationWorker(b.svc, b.checker, b.importer, b.log)
	again.SetClock(b.clock.Now)
	for b.clock.Now().Before(gate.Mail.RestUntil.Add(-time.Minute)) {
		again.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(30 * time.Minute)
		if b.clock.Now().After(gate.Mail.RestUntil.Add(-time.Minute)) {
			b.clock.t = gate.Mail.RestUntil.Add(-time.Minute)
		}
	}
	again.ProcessWorkspace(b.ctx, b.ws)
	assert.Equal(t, asked, mailAsks(b), "nothing is asked until the last minute of the rest")
	assert.True(t, b.laneGate().Mail.Stopped)

	// The rest is over: it goes on by itself, and the first asked is somebody new.
	b.clock.t = *gate.Mail.RestUntil
	again.ProcessWorkspace(b.ctx, b.ws)
	gate = b.laneGate()
	assert.False(t, gate.Mail.Stopped)
	assert.Nil(t, gate.Mail.RestUntil)
	assert.Equal(t, domain.EmailValidationLaneRestartedBySelf, gate.Mail.RestartedBy)
	assert.Zero(t, gate.Mail.AOf, "only the checks after the rest count: the safe of the first one waits for the made-up control at hotmail.com, which the rest made stale, so it is no answer yet")
	assert.Equal(t, asked+1, mailAsks(b))
	assert.Equal(t, 1, b.probe.askedFor(next[0]), "somebody never asked comes first")
	// The control is asked at the next slot, then the person again: that check is the first that counts after the rest.
	b.clock.Advance(31 * time.Second)
	again.ProcessWorkspace(b.ctx, b.ws)
	b.clock.Advance(31 * time.Second)
	again.ProcessWorkspace(b.ctx, b.ws)
	assert.Equal(t, 2, b.probe.askedFor(next[0]), "asked again once the control was good")
	assert.Equal(t, 1, b.laneGate().Mail.AOf, "and now it counts")
	status, err = b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.False(t, status.Validator.MicrosoftMailLane.Stopped)
	assert.Nil(t, status.Validator.MicrosoftMailLane.ResumesAt)
}

// Each lane's stop is its own: six silent checks of the browser stop the browser, and the mail server goes on; six of the
// mail server stop the mail server, and the browser goes on. Each one counts only its own checks.
func TestMailLaneStop_TheBrowserAndTheMailServerCountApart(t *testing.T) {
	t.Run("the mail server stops, the browser goes on", func(t *testing.T) {
		settings := evMailSettings(true, false, 4)
		settings.Groups[domain.EmailValidationGroupMicrosoft].UnknownPagePolicy = domain.EmailValidationUnknownPageNotChecked
		b := newEvBed(t, "UTC", settings)
		require.NoError(t, b.repo.RecordCanary(b.ctx, evWS, b.clock.Now(), true))
		browser := mailFile("msbrowser", "outlook.com", 1, 6)
		res := b.upload("both", append(append([]string{}, msSilent(1, 6)...), browser...)...)
		b.untilMailStopped()
		b.run(120, 31*time.Second, func() bool {
			for _, email := range browser {
				if b.rowState(res.JobID, email).State != domain.EmailValidationRowPassed {
					return false
				}
			}
			return true
		})
		for _, email := range browser {
			assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(res.JobID, email).State, "the browser goes on: %s", email)
		}
		gate := b.laneGate()
		assert.True(t, gate.Mail.Stopped)
		assert.False(t, gate.WebStopped)
		assert.Equal(t, 6, gate.WebBOf, "the browser counted its own six (outlook.com, window b)")
		assert.Zero(t, gate.WebBSilent)
		assert.Equal(t, 0, gate.Mail.BOf)
	})
	t.Run("the browser stops, the mail server goes on", func(t *testing.T) {
		b := newEvBed(t, "UTC", evMailSettings(true, false, 4))
		settings := b.mailSettings()
		settings.Groups[domain.EmailValidationGroupMicrosoft].UnknownPagePolicy = domain.EmailValidationUnknownPageNotChecked
		require.NoError(t, b.repo.RecordCanary(b.ctx, evWS, b.clock.Now(), true))
		silentBrowser := make([]string, 6)
		for i := range silentBrowser {
			silentBrowser[i] = mailFile("msnoanswer", "hotmail.com.au", 1+i, 1)[0] // window a, asked by the browser
		}
		fine := mailFile("mmsafe", "hotmail.com", 1, 6)
		res := b.upload("both", append(append([]string{}, silentBrowser...), fine...)...)
		b.untilStopped()
		b.run(120, 31*time.Second, func() bool {
			for _, email := range fine {
				if b.rowState(res.JobID, email).State != domain.EmailValidationRowPassed {
					return false
				}
			}
			return true
		})
		for _, email := range fine {
			assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(res.JobID, email).State, "the mail server goes on: %s", email)
		}
		gate := b.laneGate()
		assert.True(t, gate.WebStopped)
		assert.False(t, gate.Mail.Stopped)
		assert.Equal(t, 6, gate.Mail.AOf)
		assert.Zero(t, gate.Mail.ASilent)
	})
}

// Rests of 12, 24 and 48 hours when it stops again before 30 checks were made, 12 after 30 or a start by hand.
func TestMailLaneStop_RestsOf12And24And48Hours(t *testing.T) {
	b := mailRestBed(t)
	rest := func(want int, why string) {
		t.Helper()
		stoppedAt := b.untilMailStopped()
		gate := b.laneGate()
		assert.Equal(t, want, gate.Mail.RestHours, why)
		assert.Equal(t, stoppedAt.Add(time.Duration(want)*time.Hour).Unix(), gate.Mail.RestUntil.Unix(), why)
		b.clock.t = *gate.Mail.RestUntil
	}
	b.upload("one", msSilent(100, 6)...)
	rest(12, "the first")
	b.upload("two", msSilent(200, 6)...)
	rest(24, "again at once")
	b.upload("three", msSilent(300, 6)...)
	rest(48, "and again")
	b.upload("four", msSilent(400, 6)...)
	rest(48, "never longer")
	b.upload("five", append(mailFile("mmsafe", "hotmail.com", 500, 30), msSilent(500, 6)...)...)
	rest(12, "30 checks without a stop bring back the first rest")
	b.upload("six", msSilent(600, 6)...)
	rest(24, "again at once")
	b.upload("seven", msSilent(700, 6)...)
	b.untilMailStopped()
	assert.Equal(t, 48, b.laneGate().Mail.RestHours)
	require.NoError(t, b.repo.RestartLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, "owner", "Microsoft answers again", b.clock.Now(), domain.EmailValidationLaneRests{}))
	gate := b.laneGate()
	assert.Zero(t, gate.Mail.RestHours, "a start by hand brings back the first rest")
	assert.Equal(t, "owner", gate.Mail.RestartedBy)
	assert.Equal(t, "Microsoft answers again", gate.Mail.RestartReason)
	assert.False(t, gate.Mail.Stopped)
	b.upload("eight", msSilent(800, 6)...)
	rest(12, "a start by hand brings back the first rest")
	assert.False(t, b.laneGate().WebStopped, "the browser lane never moved")
	assert.Zero(t, b.laneGate().WebRestHours)
}
