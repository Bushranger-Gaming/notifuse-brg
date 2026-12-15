package service_test

// A made-up control that never gets good again does not hold the lane for ever (fix round 4). The first time a control goes bad the
// lane rests, as before; when it goes bad again after that rest without having been good in between, the lane is not stopped again
// and the answers that need the control are read for what they are worth, so that every person comes to an end:
//   - hotmail.com's control: a "safe" at hotmail.com, hotmail.fr and hotmail.nl is decided as at any server that accepts every address;
//   - outlook.com's control: Microsoft's special answer is read as an unknown like any other.
// Real PostgreSQL, the real worker, a local checker. Never Microsoft.

import (
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// each is run with a restart of the worker before every pass (or none) and the job's counters checked after every pass.
func (b *evBed) each(restart bool, jobID string, passes int, step time.Duration, done func() bool) {
	b.t.Helper()
	for i := 0; i < passes; i++ {
		if restart {
			b.restart()
		}
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.countersAddUp(jobID)
		if done != nil && done() {
			return
		}
		b.clock.Advance(step)
	}
}

// mailStops is how many times the log says the mail-server lane stopped (every reason that is no count of silent checks, and the
// hotmail control's).
func (b *evBed) mailStops() int {
	return strings.Count(b.log.text(), "stopped the Microsoft mail-server lane") + strings.Count(b.log.text(), "stopped the Microsoft lane: ")
}

// acceptsEverything: from now on every real hotmail.com address that is a "mmrefused" comes back "safe" too, as at a Microsoft that
// accepts every address (the made-up addresses at hotmail.com are taken as well).
func (b *evBed) acceptsEverything() {
	b.t.Helper()
	b.setMadeUpHotmail("safe")
	b.probe.mu.Lock()
	b.probe.kind = func(asked string) string {
		if strings.HasPrefix(asked, "mmrefused") {
			return "mmsafe"
		}
		return ""
	}
	b.probe.mu.Unlock()
}

// untilRested runs until the lane rested, and moves the clock to just after the end of the rest.
func (b *evBed) untilRested(restart bool, jobID string) {
	b.t.Helper()
	b.each(restart, jobID, 600, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
	gate := b.laneGate()
	require.True(b.t, gate.Mail.Stopped, "the lane rested\n%s", b.log.text())
	require.NotNil(b.t, gate.Mail.RestUntil)
	b.clock.t = gate.Mail.RestUntil.Add(time.Minute)
}

// intoHotmailReading takes the lane through its first rest and into the state in which a "safe" at hotmail.com is read as accepts_all:
// Microsoft takes every address at hotmail.com for ever. The job is the first person's.
func (b *evBed) intoHotmailReading(restart bool) string {
	b.t.Helper()
	b.acceptsEverything()
	res := b.upload("first", "mmsafe1@hotmail.com")
	b.untilRested(restart, res.JobID)
	require.True(b.t, b.hotmailGate().Rested)
	b.each(restart, res.JobID, 100, 20*time.Second, func() bool { return b.hotmailGate().Unreliable(b.mailSettings(), b.clock.Now()) })
	require.True(b.t, b.hotmailGate().Unreliable(b.mailSettings(), b.clock.Now()), "%s", b.log.text())
	return res.JobID
}

// Every address at hotmail.com is "safe" for ever, made-up or real, and people at outlook.com wait behind them: one stop, one rest,
// and then everybody is decided: the people at hotmail.com as risky, accepts_all, the ones at outlook.com as they are, and the job
// finishes. The lane is not stopped a second time, and the control is asked again each time its reading has run out.
func TestMailHotmailAcceptsAll_OneRestAndThenEverybodyIsDecided(t *testing.T) {
	eachWorker(t, func(t *testing.T, restart bool) {
		b := hotmailBed(t)
		b.acceptsEverything()
		// 46 at hotmail.com, under the 50 a day that the reading passes; 16 of them come after 34 at outlook.com, so the reading has run out
		// (50 checks of the lane) when they come, and begins again.
		real, dead := mailFile("mmsafe", "hotmail.com", 1, 6), refusedFile(1, 40)
		behind := specialFile("mmspecial", 1, 34)
		hotmail := append(append([]string{}, real...), dead...)
		file := append(append(append([]string{}, hotmail[:30]...), behind...), hotmail[30:]...)
		res := b.upload("accepts everything", file...)

		// The first person's "safe" waits for the control, which takes three made-up addresses in a row: the lane rests, 12 hours.
		b.untilRested(restart, res.JobID)
		gate := b.laneGate()
		assert.Equal(t, domain.EmailValidationMailStopHotmailAccepts, gate.Mail.StopReason)
		assert.Equal(t, 12, gate.Mail.RestHours)
		assert.True(t, b.hotmailGate().Rested, "the lane rested for this control")
		assert.False(t, b.hotmailGate().Unreliable(b.mailSettings(), b.clock.Now()), "nothing is read for what it is worth before the rest")
		assert.Len(t, hotmailControls(b), 3, "three taken")
		assert.Equal(t, 1, b.mailStops())
		for _, email := range hotmail {
			d := b.detail(res.JobID, email)
			assert.Equal(t, domain.EmailValidationRowWaiting, d.State, "nobody is decided on it before: %s", email)
			assert.Zero(t, d.Attempts, email)
		}

		// After the rest: the control is asked again, takes three made-up addresses again, and the lane does not stop again.
		checked := false
		b.each(restart, res.JobID, 1500, 20*time.Second, func() bool {
			if g := b.hotmailGate(); !checked && g.Unreliable(b.mailSettings(), b.clock.Now()) {
				checked = true
				status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
				require.NoError(t, err)
				require.NotNil(t, status.Validator.HotmailAnswer, "the status says so")
				assert.Equal(t, domain.EmailValidationSpecialAnswerUnconfirmed, status.Validator.HotmailAnswer.State)
				assert.Contains(t, status.Validator.HotmailAnswer.Text, domain.EmailValidationHotmailTextUnconfirmed)
				assert.Contains(t, status.Validator.HotmailAnswer.Text, "of the 50 people a day that this reading passes have been passed today", "the status says the number")
				assert.Contains(t, status.Validator.HotmailAnswer.Text, "accepts every address")
				assert.NotNil(t, status.Validator.HotmailAnswer.Since)
				assert.Contains(t, b.log.text(), "is read as at any server that accepts every address", "the log says it began")
				assert.False(t, b.laneGate().Mail.Stopped, "no second stop")
			}
			return b.job(res.JobID).State == domain.EmailValidationJobFinished
		})
		require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
		assert.True(t, checked, "the reading began")
		assert.Equal(t, 1, b.mailStops(), "one stop, one rest: never a second\n%s", b.log.text())
		gate = b.laneGate()
		assert.False(t, gate.Mail.Stopped)
		assert.Equal(t, 12, gate.Mail.RestHours, "the rest was the first, 12 hours: not 24")
		assert.GreaterOrEqual(t, strings.Count(b.log.text(), "the lane is not stopped again"), 2, "one line each time the reading begins or begins again: when it began and when it was renewed")
		assert.Equal(t, strings.Count(b.log.text(), "the lane is not stopped again"), strings.Count(b.log.text(), " people a day are passed so, "), "each says how many were passed today")

		for _, email := range hotmail {
			d := b.detail(res.JobID, email)
			assert.Equal(t, domain.EmailValidationRowPassed, d.State, email)
			assert.Equal(t, domain.EmailValidationResultRisky, d.Result, email)
			assert.Equal(t, domain.EmailValidationReasonAcceptsAll, d.Reason, email)
			assert.Equal(t, 1, d.Attempts, email)
		}
		assert.Equal(t, "This mail server accepts every address, so we can't confirm the mailbox", b.rowState(res.JobID, real[0]).Reason)
		for _, email := range behind {
			d := b.detail(res.JobID, email)
			assert.Equal(t, domain.EmailValidationRowPassed, d.State, email)
			assert.Equal(t, domain.EmailValidationResultSafe, d.Result, "the people at outlook.com are read as they are: %s", email)
		}
		job := b.job(res.JobID)
		assert.Equal(t, len(behind), job.PassedSafe)
		assert.Equal(t, len(hotmail), job.PassedRisky)
		assert.Zero(t, job.Rejected)
		assert.GreaterOrEqual(t, len(hotmailControls(b)), 9, "three before the rest, three after it, and three more when the reading ran out (50 checks of the lane): renewed, no stop")
		assert.True(t, b.hotmailGate().Rested, "no control was good in between")
	})
}

// Microsoft is honest again after the first rest: the control is refused, so it is good and the people pass as safe. Nothing is read for
// what it is worth, and the lane has rested once.
func TestMailHotmailAcceptsAll_HonestAgainAfterTheFirstRestEverybodyPassesAsSafe(t *testing.T) {
	eachWorker(t, func(t *testing.T, restart bool) {
		b := hotmailBed(t)
		b.setMadeUpHotmail("safe")
		people := mailFile("mmsafe", "hotmail.com", 1, 4)
		res := b.upload("honest", people...)
		b.untilRested(restart, res.JobID)
		require.True(t, b.hotmailGate().Rested)
		b.setMadeUpHotmail("refused")
		b.each(restart, res.JobID, 200, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())
		for _, email := range people {
			d := b.detail(res.JobID, email)
			assert.Equal(t, domain.EmailValidationRowPassed, d.State, email)
			assert.Equal(t, domain.EmailValidationResultSafe, d.Result, email)
			assert.Equal(t, 1, d.Attempts, email)
		}
		gate := b.hotmailGate()
		assert.True(t, gate.Fresh(b.mailSettings(), b.clock.Now()))
		assert.False(t, gate.Rested, "a good control forgets the rest: the next time it goes bad one rest comes first again")
		assert.Nil(t, gate.UnreliableAt)
		assert.Equal(t, 1, b.mailStops())
		assert.Len(t, hotmailControls(b), 4, "three that were taken, one that was refused")
		assert.Equal(t, 4, b.job(res.JobID).PassedSafe)
	})
}

// Microsoft is honest again later, while the state holds: nobody asks for the control then (it holds for as long as a good control would),
// and the next control after it has run out is refused, which ends it at once.
func TestMailHotmailAcceptsAll_HonestAgainLaterTheNextControlAfterItRanOutEndsIt(t *testing.T) {
	eachWorker(t, func(t *testing.T, restart bool) {
		b := hotmailBed(t)
		first := b.intoHotmailReading(restart)
		b.each(restart, first, 100, 20*time.Second, func() bool { return b.job(first).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(first).State, "%s", b.log.text())
		assert.Equal(t, domain.EmailValidationReasonAcceptsAll, b.detail(first, "mmsafe1@hotmail.com").Reason)

		// Honest now, but the reading holds: the next "safe" is read as accepts_all and the control is not asked.
		b.setMadeUpHotmail("refused")
		asks := len(hotmailControls(b))
		second := b.upload("second", "mmsafe2@hotmail.com")
		b.each(restart, second.JobID, 100, 20*time.Second, func() bool { return b.job(second.JobID).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(second.JobID).State, "%s", b.log.text())
		assert.Equal(t, domain.EmailValidationReasonAcceptsAll, b.detail(second.JobID, "mmsafe2@hotmail.com").Reason)
		assert.Len(t, hotmailControls(b), asks, "not asked while the reading holds")
		assert.True(t, b.hotmailGate().Rested)

		// It has run out (13 hours): the next "safe" waits for the control, which is refused: good, it ends the state at once.
		b.clock.Advance(13 * time.Hour)
		require.False(t, b.hotmailGate().Unreliable(b.mailSettings(), b.clock.Now()))
		third := b.upload("third", "mmsafe3@hotmail.com")
		b.each(restart, third.JobID, 100, 20*time.Second, func() bool { return b.job(third.JobID).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(third.JobID).State, "%s", b.log.text())
		d := b.detail(third.JobID, "mmsafe3@hotmail.com")
		assert.Equal(t, domain.EmailValidationResultSafe, d.Result, "believed again")
		assert.Len(t, hotmailControls(b), asks+1)
		gate := b.hotmailGate()
		assert.True(t, gate.Fresh(b.mailSettings(), b.clock.Now()))
		assert.False(t, gate.Rested)
		assert.Nil(t, gate.UnreliableAt)
		assert.Contains(t, b.log.text(), "is no longer read as at a server that accepts every address", "the log says it is over")
		assert.Equal(t, 1, b.mailStops())
		status, err := b.svc.GetJob(b.ctx, evWS, third.JobID)
		require.NoError(t, err)
		assert.Nil(t, status.Validator.HotmailAnswer)

		// And a good control forgot the rest: when Microsoft takes every address again, the lane rests first, it is not read that way at once.
		b.acceptsEverything()
		b.clock.Advance(13 * time.Hour)
		fourth := b.upload("fourth", "mmsafe4@hotmail.com")
		b.each(restart, fourth.JobID, 100, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
		assert.True(t, b.laneGate().Mail.Stopped, "one rest comes first again\n%s", b.log.text())
		assert.Equal(t, domain.EmailValidationMailStopHotmailAccepts, b.laneGate().Mail.StopReason)
		assert.Equal(t, domain.EmailValidationRowWaiting, b.detail(fourth.JobID, "mmsafe4@hotmail.com").State)
		assert.Equal(t, 2, b.mailStops())
	})
}

// While the state holds a "safe" confirms nobody's refusal, starts no count of refusals over and proves nothing: the people refused earlier
// still wait, as they do when a "safe" waits for its control.
func TestMailHotmailAcceptsAll_ASafeReadThatWayConfirmsNobodyAndStartsNoCountOver(t *testing.T) {
	b := hotmailBed(t)
	first := b.intoHotmailReading(false)
	b.each(false, first, 100, 20*time.Second, func() bool { return b.job(first).State == domain.EmailValidationJobFinished })
	b.setMadeUpHotmail("refused") // the made-up control is not asked while the reading holds, whatever it would say
	b.probe.mu.Lock()
	b.probe.kind = nil // and a refused address is refused again
	b.probe.mu.Unlock()
	refused, safe := refusedFile(1, 2), "mmsafe9@hotmail.com"
	res := b.upload("mixed", append(append([]string{}, refused...), safe)...)
	b.each(false, res.JobID, 20, 20*time.Second, func() bool { return b.rowState(res.JobID, safe).State == domain.EmailValidationRowPassed })
	d := b.detail(res.JobID, safe)
	require.Equal(t, domain.EmailValidationRowPassed, d.State, "%s", b.log.text())
	assert.Equal(t, domain.EmailValidationReasonAcceptsAll, d.Reason)
	assert.Equal(t, domain.EmailValidationResultRisky, d.Result)
	assert.Equal(t, 2, b.laneGate().MailInvalidStreak, "the count of refusals does not start over")
	b.each(false, res.JobID, 5, 20*time.Second, nil)
	for _, email := range refused {
		assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(res.JobID, email).Reason, "not confirmed by it: %s", email)
		assert.Equal(t, domain.EmailValidationRowWaiting, b.detail(res.JobID, email).State, email)
	}
	assert.Equal(t, 2, b.laneGate().MailInvalidStreak)
}

// While the reading holds nobody asks the made-up control for it, not even the mailbox that passed before and is asked again to confirm
// the refusals that wait: a "safe" of it would prove nothing.
func TestMailHotmailAcceptsAll_TheMailboxThatPassedBeforeDoesNotAskForTheControl(t *testing.T) {
	b := hotmailBed(t)
	b.hotmailControlGood()
	before := b.upload("before", "mmsafe0@hotmail.com")
	b.each(false, before.JobID, 100, 20*time.Second, func() bool { return b.job(before.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationRowPassed, b.detail(before.JobID, "mmsafe0@hotmail.com").State)
	require.Equal(t, domain.EmailValidationResultSafe, b.detail(before.JobID, "mmsafe0@hotmail.com").Result)
	b.clock.Advance(13 * time.Hour)
	first := b.intoHotmailReading(false)
	b.each(false, first, 100, 20*time.Second, func() bool { return b.job(first).State == domain.EmailValidationJobFinished })
	b.probe.mu.Lock()
	b.probe.kind = nil // a refused address is refused again
	b.probe.mu.Unlock()
	asks := len(hotmailControls(b))

	refused := refusedFile(1, 2)
	res := b.upload("waiting", refused...)
	b.each(false, res.JobID, 10, 20*time.Second, nil)
	for _, email := range refused {
		require.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(res.JobID, email).Reason, "they wait for a confirmation: %s", email)
	}
	b.clock.Advance(2 * time.Hour)
	b.each(false, res.JobID, 10, 20*time.Second, nil)
	assert.Equal(t, 0, b.probe.askedFor("mmsafe0@hotmail.com")-1, "the mailbox that passed before is not asked again: its \"safe\" would prove nothing")
	assert.Len(t, hotmailControls(b), asks, "and the control is not asked for it")
	assert.True(t, b.hotmailGate().Unreliable(b.mailSettings(), b.clock.Now()))
}

// A pause and a start by hand forget what the lane learned of the controls: one rest comes first again. The log says once that the reading
// is over.
func TestMailHotmailAcceptsAll_APauseAndAStartByHandBeginFromTheStart(t *testing.T) {
	check := func(t *testing.T, b *evBed, what string) {
		t.Helper()
		gate := b.hotmailGate()
		assert.False(t, gate.Rested, what)
		assert.Nil(t, gate.UnreliableAt, what)
		assert.Nil(t, gate.UnreliableChecks, what)
		assert.Contains(t, b.log.text(), "is no longer read as at a server that accepts every address", what)
		assert.Equal(t, 1, strings.Count(b.log.text(), "is no longer read as at a server that accepts every address"), what)
	}
	// After it the control goes bad again: the lane rests (the first time again), it is not read for what it is worth.
	again := func(t *testing.T, b *evBed, what string) {
		t.Helper()
		res := b.upload("again "+what, "mmsafe2@hotmail.com")
		b.each(false, res.JobID, 100, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
		gate := b.laneGate()
		assert.True(t, gate.Mail.Stopped, "%s: a rest comes first again\n%s", what, b.log.text())
		assert.Equal(t, domain.EmailValidationMailStopHotmailAccepts, gate.Mail.StopReason, what)
		assert.Equal(t, domain.EmailValidationRowWaiting, b.detail(res.JobID, "mmsafe2@hotmail.com").State, what)
	}
	t.Run("a pause", func(t *testing.T) {
		b := hotmailBed(t)
		b.intoHotmailReading(false)
		b.pauseMicrosoft(true)
		b.passes(2)
		b.pauseMicrosoft(false)
		check(t, b, "a pause")
		again(t, b, "a pause")
	})
	t.Run("a start by hand", func(t *testing.T) {
		b := hotmailBed(t)
		b.intoHotmailReading(false)
		_, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), domain.EmailValidationMailStopRefused, b.mailSettings().MailRestsOf())
		require.NoError(t, err)
		require.NoError(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "Microsoft answers us again", "", 0))
		check(t, b, "a start by hand")
		again(t, b, "a start by hand")
	})
	t.Run("the end of a rest does not", func(t *testing.T) {
		b := hotmailBed(t)
		b.intoHotmailReading(false)
		stop, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), domain.EmailValidationMailStopRefused, b.mailSettings().MailRestsOf())
		require.NoError(t, err)
		resumed, err := b.repo.ResumeLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, stop.RestUntil.Add(time.Minute), b.mailSettings().MailRestsOf())
		require.NoError(t, err)
		require.True(t, resumed)
		gate := b.hotmailGate()
		assert.True(t, gate.Rested, "it is remembered through a rest")
		assert.False(t, gate.Unreliable(b.mailSettings(), b.clock.Now()), "but the reading ran out: the control is asked again at the next answer that needs it")
	})
}

// The state is on the gate's row: a restart of the server forgets nothing, and a "safe" read that way needs no control.
func TestMailHotmailAcceptsAll_ItSurvivesARestartOfTheServer(t *testing.T) {
	b := hotmailBed(t)
	first := b.intoHotmailReading(true)
	b.restart()
	asks := len(hotmailControls(b))
	b.each(true, first, 100, 20*time.Second, func() bool { return b.job(first).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(first).State, "%s", b.log.text())
	assert.Equal(t, domain.EmailValidationReasonAcceptsAll, b.detail(first, "mmsafe1@hotmail.com").Reason)
	assert.Len(t, hotmailControls(b), asks)
}

// outlookBed asks every Microsoft domain by the mail server; the control inbox has answered safe.
func outlookBed(t *testing.T) *evBed { return specialBed(t) }

// The control at outlook.com says "risky" for ever, with special answers waiting: the lane rests once (16 silent or "risky" answers, as
// before), and after the rest the same number of them do not stop it again: the special answer is read as an unknown like any other, so
// the person's try is used and the group's unknown policy ends it. The control's answers are not counted in the stop windows then.
func TestMailControlFails_RiskyForEverRestsOnceAndTheSpecialAnswerIsReadAsUnknown(t *testing.T) {
	// "safe" for ever is the same as "risky" for ever.
	for _, answer := range []string{"risky", "safe"} {
		t.Run(answer, func(t *testing.T) { riskyForEver(t, answer) })
	}
}

func riskyForEver(t *testing.T, answer string) {
	eachWorker(t, func(t *testing.T, restart bool) {
		b := outlookBed(t)
		b.setMadeUp(answer)
		special, plain := specialFile("mmspecial", 1, 4), specialFile("mmsafe", 1, 3)
		res := b.upload("risky for ever", append(append([]string{}, special...), plain...)...)

		b.untilRested(restart, res.JobID)
		gate := b.laneGate()
		assert.Len(t, madeUpAsks(b), 16, "16 answers that said nothing: as before")
		assert.Equal(t, domain.EmailValidationLaneWindowB, gate.Mail.StoppedWindow)
		assert.Equal(t, 12, gate.Mail.RestHours)
		assert.True(t, gate.MailControl.Rested, "the lane rested for this control")
		assert.False(t, gate.MailControl.Unreliable(b.mailSettings(), b.clock.Now()))
		assert.Equal(t, 1, b.mailStops())
		for _, email := range special {
			assert.Equal(t, domain.EmailValidationRowWaiting, b.detail(res.JobID, email).State, email)
			assert.Zero(t, b.detail(res.JobID, email).Attempts, email)
		}

		// After the rest the same number of them begin the state, and the window b is left alone.
		asked := len(madeUpAsks(b))
		checked := false
		b.each(restart, res.JobID, 200, 20*time.Second, func() bool {
			g := b.laneGate()
			if !checked && g.MailControl.Unreliable(b.mailSettings(), b.clock.Now()) {
				checked = true
				assert.Len(t, madeUpAsks(b), asked+16, "as many as made it stop before")
				assert.False(t, g.Mail.Stopped, "and it does not stop again")
				assert.Zero(t, g.Mail.BSilent, "its silent checks are not counted into the stop windows")
				assert.Zero(t, g.MailControl.Failed)
				status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
				require.NoError(t, err)
				require.NotNil(t, status.Validator.SpecialAnswer, "the status says so")
				assert.Equal(t, domain.EmailValidationSpecialAnswerUnconfirmed, status.Validator.SpecialAnswer.State)
				assert.Equal(t, domain.EmailValidationSpecialAnswerTextUnconfirmed, status.Validator.SpecialAnswer.Text)
				assert.Contains(t, status.Validator.SpecialAnswer.Text, "read as an unknown")
				assert.Contains(t, b.log.text(), "read as an unknown, as when the setting is off", "the log says it began")
			}
			return checked
		})
		require.True(t, checked, "%s", b.log.text())

		// Everybody comes to an end: the special answer is an unknown (one try, the second ends it by the group's policy); the second check
		// is 12 hours later, when the reading has run out and the control is asked again (16 more answers, no stop).
		b.each(restart, res.JobID, 200, 20*time.Second, func() bool {
			return b.rowState(res.JobID, special[0]).State == domain.EmailValidationRowRetry
		})
		for round := 0; round < 4 && b.job(res.JobID).State != domain.EmailValidationJobFinished; round++ {
			b.clock.Advance(13 * time.Hour)
			b.each(restart, res.JobID, 300, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
		}
		require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
		assert.Equal(t, 1, b.mailStops(), "one stop, one rest: never a second\n%s", b.log.text())
		assert.False(t, b.laneGate().Mail.Stopped)
		for _, email := range special {
			d := b.detail(res.JobID, email)
			assert.Equal(t, 2, d.Attempts, "a try for each of its two checks: %s", email)
			assert.NotEqual(t, domain.EmailValidationReasonMSRegion, d.Reason, email)
			assert.Contains(t, []string{domain.EmailValidationRowPassed, domain.EmailValidationRowRejected}, d.State, "decided by the group's unknown policy: %s", email)
		}
		for _, email := range plain {
			// Round 3, C9: a plain safe at outlook.com is "this server accepts every address", not a safe.
			d := b.detail(res.JobID, email)
			assert.Equal(t, domain.EmailValidationResultRisky, d.Result, email)
			assert.Equal(t, domain.EmailValidationReasonAcceptsAll, d.Reason, email)
		}
		job := b.job(res.JobID)
		assert.Equal(t, len(plain), job.PassedRisky)
		assert.Equal(t, len(special), job.NotChecked+job.Rejected)
		assert.True(t, b.laneGate().MailControl.Rested, "no control was good in between")
		assert.GreaterOrEqual(t, len(madeUpAsks(b)), 48, "16, 16 and 16 again when the reading ran out")
	})
}

// While the special answer is read as an unknown nobody asks its control, not even the mailbox at outlook.com that passed before and is
// asked again to confirm the refusals that wait.
func TestMailControlFails_TheMailboxThatPassedBeforeDoesNotAskForTheControl(t *testing.T) {
	b := outlookBed(t)
	before := b.upload("before", "mmspecial0@outlook.com")
	b.each(false, before.JobID, 100, 20*time.Second, func() bool { return b.job(before.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationResultSafe, b.detail(before.JobID, "mmspecial0@outlook.com").Result)
	// Its control is good for 12 hours: the control has to be asked again (and be silent) before the special answers wait for it.
	b.clock.Advance(13 * time.Hour)
	askedBefore := b.probe.askedFor("mmspecial0@outlook.com") // for its own check (a special answer waits for the control and is asked again)
	b.setMadeUp("risky")
	special := b.upload("special", specialFile("mmspecial", 1, 2)...)
	b.untilRested(false, special.JobID)
	b.each(false, special.JobID, 100, 20*time.Second, func() bool { return b.laneGate().MailControl.Unreliable(b.mailSettings(), b.clock.Now()) })
	require.True(t, b.laneGate().MailControl.Unreliable(b.mailSettings(), b.clock.Now()), "%s", b.log.text())
	asks := len(madeUpAsks(b))

	refused := refusedFile(1, 2)
	res := b.upload("waiting", refused...)
	b.each(false, res.JobID, 10, 20*time.Second, nil)
	for _, email := range refused {
		require.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(res.JobID, email).Reason, "they wait for a confirmation: %s", email)
	}
	b.each(false, res.JobID, 10, 20*time.Second, nil)
	assert.Equal(t, askedBefore, b.probe.askedFor("mmspecial0@outlook.com"), "the mailbox that passed before is not asked again: its answer would be read as an unknown")
	assert.Len(t, madeUpAsks(b), asks, "and the control is not asked for it")
}

// The outlook.com control is honest again after the first rest: good, so the special answer is read as "exists" and nothing is read as an
// unknown. A good control forgets the rest.
func TestMailControlFails_HonestAgainAfterTheFirstRestTheSpecialAnswerIsRead(t *testing.T) {
	eachWorker(t, func(t *testing.T, restart bool) {
		b := outlookBed(t)
		b.setMadeUp("risky")
		special := specialFile("mmspecial", 1, 3)
		res := b.upload("honest", special...)
		b.untilRested(restart, res.JobID)
		require.True(t, b.laneGate().MailControl.Rested)
		b.setMadeUp("refused")
		b.each(restart, res.JobID, 200, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())
		for _, email := range special {
			d := b.detail(res.JobID, email)
			assert.Equal(t, domain.EmailValidationRowPassed, d.State, email)
			assert.Equal(t, domain.EmailValidationReasonMSRegion, d.Reason, email)
		}
		gate := b.laneGate().MailControl
		assert.True(t, gate.Fresh(b.mailSettings(), b.clock.Now()))
		assert.False(t, gate.Rested)
		assert.Zero(t, gate.Failed)
		assert.Equal(t, 1, b.mailStops())
	})
}

// A good control ends the state at once, also the outlook.com one; a pause begins from the start (one rest first again).
func TestMailControlFails_AGoodControlAndAPauseEndTheStateAndTheLogSaysSo(t *testing.T) {
	into := func(t *testing.T) (*evBed, string) {
		t.Helper()
		b := outlookBed(t)
		b.setMadeUp("risky")
		res := b.upload("state", specialFile("mmspecial", 1, 2)...)
		b.untilRested(false, res.JobID)
		b.each(false, res.JobID, 100, 20*time.Second, func() bool { return b.laneGate().MailControl.Unreliable(b.mailSettings(), b.clock.Now()) })
		require.True(t, b.laneGate().MailControl.Unreliable(b.mailSettings(), b.clock.Now()), "%s", b.log.text())
		return b, res.JobID
	}
	t.Run("a pause", func(t *testing.T) {
		b, _ := into(t)
		b.pauseMicrosoft(true)
		b.passes(2)
		b.pauseMicrosoft(false)
		gate := b.laneGate().MailControl
		assert.False(t, gate.Rested)
		assert.Nil(t, gate.UnreliableAt)
		assert.Zero(t, gate.Failed)
		assert.Contains(t, b.log.text(), "special answer is no longer read as an unknown")
	})
	t.Run("a good control after it ran out", func(t *testing.T) {
		b, _ := into(t)
		b.setMadeUp("refused")
		b.clock.Advance(13 * time.Hour)
		res := b.upload("later", "mmspecial9@outlook.com")
		b.each(false, res.JobID, 100, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())
		assert.Equal(t, domain.EmailValidationReasonMSRegion, b.detail(res.JobID, "mmspecial9@outlook.com").Reason)
		gate := b.laneGate().MailControl
		assert.True(t, gate.Fresh(b.mailSettings(), b.clock.Now()))
		assert.False(t, gate.Rested)
		assert.Nil(t, gate.UnreliableAt)
		assert.Contains(t, b.log.text(), "special answer is no longer read as an unknown")
		status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
		require.NoError(t, err)
		require.NotNil(t, status.Validator.SpecialAnswer)
		assert.Equal(t, domain.EmailValidationSpecialAnswerOK, status.Validator.SpecialAnswer.State)
	})
}

// The reading holds for as long as a good control would: not more than 50 checks of the lane and 12 hours.
func TestMailControl_UnreliableHoldsAsLongAsAGoodControlWould(t *testing.T) {
	at := time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)
	checks := func(n int) *int { return &n }
	c := domain.EmailValidationMailControl{UnreliableAt: &at, UnreliableChecks: checks(0)}
	assert.True(t, c.Unreliable(nil, at.Add(time.Hour)))
	assert.True(t, c.Unreliable(nil, at.Add(domain.EmailValidationMailControlMaxAge-time.Second)))
	assert.False(t, c.Unreliable(nil, at.Add(domain.EmailValidationMailControlMaxAge)), "12 hours")
	c.UnreliableChecks = checks(domain.EmailValidationMailControlEvery - 1)
	assert.True(t, c.Unreliable(nil, at.Add(time.Hour)))
	c.UnreliableChecks = checks(domain.EmailValidationMailControlEvery)
	assert.False(t, c.Unreliable(nil, at.Add(time.Hour)), "50 checks")
	c.UnreliableChecks = nil
	assert.False(t, c.Unreliable(nil, at.Add(time.Hour)), "a stop or a rest made it run out")
	assert.False(t, domain.EmailValidationMailControl{}.Unreliable(nil, at), "never begun")
}
