package service_test

// Microsoft's special answer and the made-up control that guards it. The special answer (an unknown whose error
// text holds 4.5.3 and the words of the setting) came for 37 real people and for 0 of 113 dead or made-up addresses
// on 13 Dec 2026; it is read as "exists" only for the domains of "others", with the setting on, and while a made-up
// address at outlook.com has been asked, was not given it, and was asked less than 50 checks of the lane ago. Real
// PostgreSQL, the real worker and a local checker with the real replies.

import (
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// specialBed asks every Microsoft domain by the mail server with the special answer read as "exists".
func specialBed(t *testing.T) *evBed {
	t.Helper()
	b := newEvBed(t, "UTC", evMailSettings(true, true, 4))
	require.NoError(t, b.repo.RecordCanary(b.ctx, evWS, b.clock.Now(), true))
	return b
}

func madeUpAsks(b *evBed) []evAsk { return b.asked(specialControlAsks) }

func specialFile(prefix string, from, n int) []string {
	return mailFile(prefix, "outlook.com", from, n)
}

func (b *evBed) setMadeUp(mode string) {
	b.probe.mu.Lock()
	b.probe.madeUp = mode
	b.probe.mu.Unlock()
}

// laneChecks is how many checks the mail lane has stored: the windows' own count.
func (b *evBed) laneChecks() int {
	return b.count(`SELECT COUNT(*) FROM email_validation_lane_checks WHERE lane = 'ms_mail'`)
}

// The special answer before the control was asked: the person is not decided and loses no try, the row keeps its
// place, and the control is asked at the next slot. Then the answer is read: safe, with its reason, and the check
// is an answer for the stop. The control is no row and counts in no window and no figure.
func TestMailSpecial_TheControlIsAskedBeforeTheAnswerIsRead(t *testing.T) {
	b := specialBed(t)
	res := b.upload("special", "mmspecial1@outlook.com")
	b.runRestarting(res.JobID, 100, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())

	asks := b.asked(nil)
	var order []string
	for _, a := range asks {
		if evMadeUp(a.email) {
			order = append(order, "control")
		} else if a.email != domain.EmailValidationTestAddress {
			order = append(order, a.email)
		}
	}
	assert.Equal(t, []string{"mmspecial1@outlook.com", "control", "mmspecial1@outlook.com"}, order, "the answer, then the control, then the person again")
	d := b.detail(res.JobID, "mmspecial1@outlook.com")
	assert.Equal(t, domain.EmailValidationRowPassed, d.State)
	assert.Equal(t, domain.EmailValidationResultSafe, d.Result)
	assert.Equal(t, domain.EmailValidationReasonMSRegion, d.Reason, "so it can be counted")
	assert.Equal(t, 1, d.Attempts, "the first answer lost no try: this is the only one")
	assert.Equal(t, 1, b.laneChecks(), "one check of the lane: the undecided one and the control are in no window")
	gate := b.laneGate()
	assert.Equal(t, 1, gate.Mail.BOf, "it counts as an answer for the stop, in the window of outlook.com")
	assert.Zero(t, gate.Mail.BSilent)
	assert.Equal(t, domain.EmailValidationControlGood, gate.MailControl.State)
	assert.False(t, gate.MailControl.Wanted)
	assert.Equal(t, 1, b.job(res.JobID).PassedSafe)
	assert.Equal(t, 1, b.job(res.JobID).Total, "the control is no row")
	b.countersAddUp(res.JobID)
	// The made-up address is 20 letters and digits at outlook.com and is in no log line.
	require.Len(t, madeUpAsks(b), 1)
	assert.Regexp(t, `^[a-z][a-z0-9]{19}@outlook\.com$`, madeUpAsks(b)[0].email)
	assert.NotContains(t, b.log.text(), strings.Split(madeUpAsks(b)[0].email, "@")[0])
	assert.Equal(t, "Smtp", madeUpAsks(b)[0].hotmail, "by the mail server")
	status, err := b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	require.NotNil(t, status.SpecialAnswer)
	assert.Equal(t, domain.EmailValidationSpecialAnswerOK, status.SpecialAnswer.State)
}

// A control that is good stays fresh for 50 checks of the lane and is asked again after them.
func TestMailSpecial_TheControlIsFreshFor50ChecksAndAskedAgainAfterThem(t *testing.T) {
	b := specialBed(t)
	res := b.upload("fifty", specialFile("mmspecial", 1, 60)...)
	b.run(1500, 5*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
	assert.Equal(t, 60, b.job(res.JobID).PassedSafe)
	controls := madeUpAsks(b)
	require.Len(t, controls, 2, "at the first need, and again after 50 checks")
	assert.NotEqual(t, controls[0].email, controls[1].email, "a new made-up address each time")
	// The second control came after exactly 50 people were decided by an answer read: the 51st person was asked, and
	// was not decided, because the control was not fresh any more.
	seen := map[string]bool{}
	for _, a := range b.asked(nil) {
		if a.email == controls[1].email {
			break
		}
		if strings.HasPrefix(a.email, "mmspecial") {
			seen[a.email] = true
		}
	}
	assert.Len(t, seen, 51, "50 decided, and the 51st waited for the control")
	assert.Equal(t, 60, b.laneChecks(), "the controls are in no window")
	b.countersAddUp(res.JobID)
}

// A real answer about a mailbox (refused, risky, safe) is a good control; any other answer, and no answer at all, is
// not, and it is asked again at the next slot.
func TestMailSpecial_WhatMakesTheControlGoodAndWhatDoesNot(t *testing.T) {
	// Only "invalid" from a mailbox that was really asked is good: "safe" distrusts the special answer and "risky" proves
	// nothing (see TestMailControl_*).
	for _, mode := range []string{"refused"} {
		t.Run("good: "+mode, func(t *testing.T) {
			b := specialBed(t)
			b.setMadeUp(mode)
			res := b.upload("good", "mmspecial1@outlook.com")
			b.run(100, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
			assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(res.JobID, "mmspecial1@outlook.com").State, "%s", b.log.text())
			assert.Equal(t, domain.EmailValidationControlGood, b.laneGate().MailControl.State)
			assert.Len(t, madeUpAsks(b), 1)
		})
	}
	for _, mode := range []string{"timeout", "fault", "unknown", "421", "skipped", "risky"} {
		t.Run("no answer at all: "+mode, func(t *testing.T) {
			b := specialBed(t)
			b.setMadeUp(mode)
			res := b.upload("none", "mmspecial1@outlook.com", "mmspecial2@outlook.com")
			step := 20 * time.Second
			if mode == "timeout" {
				step = silentStep // no answer at all is a stall (R14): two within 10 minutes rest the server, so the controls are 11 minutes apart here
			}
			b.run(12, step, nil) // fewer than 16 checks without an answer: the lane has not stopped yet
			gate := b.laneGate()
			assert.False(t, gate.Mail.Stopped)
			assert.NotEqual(t, domain.EmailValidationControlGood, gate.MailControl.State, "not fresh")
			assert.True(t, gate.MailControl.Wanted, "asked again at the next slot")
			assert.Greater(t, len(madeUpAsks(b)), 3, "and again, and again")
			for _, email := range []string{"mmspecial1@outlook.com", "mmspecial2@outlook.com"} {
				d := b.detail(res.JobID, email)
				assert.Equal(t, domain.EmailValidationRowWaiting, d.State, "not decided: %s", email)
				assert.Zero(t, d.Attempts, "no try is lost: %s", email)
			}
			assert.Zero(t, b.job(res.JobID).PassedSafe+b.job(res.JobID).Rejected+b.job(res.JobID).NotChecked)
			// The checker answers again: the next control is good, and the people are decided.
			b.setMadeUp("refused")
			b.run(100, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
			assert.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())
			assert.Equal(t, 2, b.job(res.JobID).PassedSafe)
			b.countersAddUp(res.JobID)
		})
	}
}

// The made-up control is answered with a refusal text ("5.7.1 ... blocked"): that is no answer about a mailbox. The lane
// rests at once as for a person, the control is not good, and the special answer of nobody is read. A plain 421 is
// no good control either, but it rests nobody: it is still owed.
func TestMailSpecial_AControlAnsweredWithARefusalRestsTheLaneAndIsNotGood(t *testing.T) {
	b := specialBed(t)
	b.setMadeUp("blocked")
	res := b.upload("blocked", "mmspecial1@outlook.com", "mmspecial2@outlook.com")
	b.run(40, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
	gate := b.laneGate()
	require.True(t, gate.Mail.Stopped, "%s", b.log.text())
	assert.Equal(t, domain.EmailValidationMailStopRefused, gate.Mail.StopReason)
	assert.Equal(t, 12, gate.Mail.RestHours)
	assert.NotEqual(t, domain.EmailValidationControlGood, gate.MailControl.State)
	assert.False(t, gate.MailControl.Fresh(b.mailSettings(), b.clock.Now()))
	assert.Len(t, madeUpAsks(b), 1, "asked once, then the lane rests")
	assert.Contains(t, b.log.text(), "refused a check")
	assert.NotContains(t, b.log.text(), strings.Split(madeUpAsks(b)[0].email, "@")[0], "no address in the log")
	b.run(10, 20*time.Second, nil)
	assert.Len(t, madeUpAsks(b), 1, "nothing is asked during the rest")
	for _, email := range []string{"mmspecial1@outlook.com", "mmspecial2@outlook.com"} {
		d := b.detail(res.JobID, email)
		assert.Equal(t, domain.EmailValidationRowWaiting, d.State, "nobody's special answer is read: %s", email)
		assert.Zero(t, d.Attempts, "no try is lost: %s", email)
	}
	assert.Zero(t, b.job(res.JobID).PassedSafe+b.job(res.JobID).Rejected+b.job(res.JobID).NotChecked)
	b.countersAddUp(res.JobID)
}

func TestMailSpecial_AControlAnsweredWith421IsStillOwed(t *testing.T) {
	b := specialBed(t)
	b.setMadeUp("421")
	res := b.upload("421", "mmspecial1@outlook.com")
	b.run(5, 20*time.Second, nil)
	gate := b.laneGate()
	assert.False(t, gate.Mail.Stopped, "a 421 is no refusal text")
	assert.NotEqual(t, domain.EmailValidationControlGood, gate.MailControl.State)
	assert.True(t, gate.MailControl.Wanted, "still owed")
	assert.Greater(t, len(madeUpAsks(b)), 1, "asked again at the next slot")
	assert.Equal(t, domain.EmailValidationRowWaiting, b.detail(res.JobID, "mmspecial1@outlook.com").State)
}

// Only people at outlook.com wait and the made-up control never gets an answer: it is asked at every slot while it is owed
// and nobody else is, so a silent Microsoft would never stop the lane and nobody would be asked again. A control check
// without an answer counts as one silent check in the lane's window b: after 16 of them the lane stops and rests 12 hours
// like any silent lane. Nobody loses a try or the place, and after the rest the control is owed again.
func TestMailSpecial_AControlThatNeverAnswersStopsTheLaneAndRestsIt(t *testing.T) {
	for _, mode := range []string{"timeout", "fault", "unknown", "421", "risky"} {
		t.Run(mode, func(t *testing.T) {
			b := specialBed(t)
			b.setMadeUp(mode)
			people := specialFile("mmspecial", 1, 3)
			res := b.upload("never", people...)
			step := 20 * time.Second
			if mode == "timeout" {
				step = silentStep // no answer at all is a stall (R14): two within 10 minutes rest the server, so the controls are 11 minutes apart here
			}
			b.run(400, step, func() bool { return b.laneGate().Mail.Stopped })
			gate := b.laneGate()
			require.True(t, gate.Mail.Stopped, "%s", b.log.text())
			assert.Equal(t, domain.EmailValidationLaneWindowB, gate.Mail.StoppedWindow, "the control is an address at outlook.com")
			assert.Equal(t, 16, gate.Mail.StoppedSilent, "more than 15 of the window b")
			assert.Equal(t, 16, gate.Mail.StoppedOf)
			assert.Empty(t, gate.Mail.StopReason, "a count of silent checks")
			assert.Equal(t, 12, gate.Mail.RestHours)
			require.NotNil(t, gate.Mail.RestUntil)
			assert.Equal(t, gate.Mail.StoppedAt.Add(12*time.Hour).Unix(), gate.Mail.RestUntil.Unix())
			assert.Len(t, madeUpAsks(b), 16)
			assert.Equal(t, 16, b.laneChecks(), "only the controls: nobody was asked")
			assert.False(t, gate.WebStopped)
			assert.Contains(t, b.log.text(), "stopped the Microsoft lane")
			for _, email := range people {
				d := b.detail(res.JobID, email)
				assert.Equal(t, domain.EmailValidationRowWaiting, d.State, email)
				assert.Zero(t, d.Attempts, "no try is lost: %s", email)
				assert.Equal(t, domain.EmailValidationLaneMicrosoftMail, d.Lane, email)
			}
			assert.Zero(t, b.job(res.JobID).PassedSafe+b.job(res.JobID).Rejected+b.job(res.JobID).NotChecked)
			b.countersAddUp(res.JobID)

			// It rests: nothing is asked.
			b.run(20, 20*time.Second, nil)
			assert.Len(t, madeUpAsks(b), 16)
			assert.True(t, b.laneGate().Mail.Stopped)

			// After the rest it goes on and the control is owed again.
			b.clock.t = *gate.Mail.RestUntil
			b.run(1, 20*time.Second, nil)
			after := b.laneGate()
			assert.False(t, after.Mail.Stopped)
			assert.True(t, after.MailControl.Wanted, "still owed")
			assert.Len(t, madeUpAsks(b), 17, "asked again")
			for _, email := range people {
				assert.Zero(t, b.detail(res.JobID, email).Attempts, "no try is lost: %s", email)
			}
		})
	}
}

// A checker that is down is not a Microsoft that stays silent: the control inbox is asked between two control checks, and
// while it does not answer, or the checker cannot be reached, the lane is not stopped and does not rest 12 hours.
func TestMailSpecial_ACheckerThatIsDownNeverStopsTheLane(t *testing.T) {
	for _, down := range []string{"every check answers 500", "nobody answers the connection"} {
		t.Run(down, func(t *testing.T) {
			b := specialBed(t)
			res := b.upload("down", "mmspecial1@outlook.com")
			b.run(40, 20*time.Second, func() bool { return b.laneGate().MailControl.Wanted })
			require.True(t, b.laneGate().MailControl.Wanted, "%s", b.log.text())
			if down == "every check answers 500" {
				b.probe.mu.Lock()
				b.probe.allFault = true
				b.probe.mu.Unlock()
			} else {
				b.probe.server.Close()
			}
			b.run(200, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
			assert.False(t, b.laneGate().Mail.Stopped, "%s", b.log.text())
			assert.LessOrEqual(t, b.laneChecks(), 1, "at most the first failure is counted as silence")
			assert.True(t, b.laneGate().MailControl.Wanted, "still owed")
			d := b.detail(res.JobID, "mmspecial1@outlook.com")
			assert.Equal(t, domain.EmailValidationRowWaiting, d.State)
			assert.Zero(t, d.Attempts)
		})
	}
}

// A control that gets the special answer: from then on nobody passes by it. It is logged as an error without the
// address, the status says it, and an owner who switches the setting off and on again brings it back.
func TestMailSpecial_AControlThatGetsTheSpecialAnswerDistrustsItForEverybodyUntilSwitchedOffAndOn(t *testing.T) {
	b := specialBed(t)
	b.setMadeUp("special")
	res := b.upload("distrust", specialFile("mmspecial", 1, 5)...)
	b.runRestarting(res.JobID, 60, 31*time.Second, nil)
	gate := b.laneGate()
	assert.Equal(t, domain.EmailValidationControlDistrusted, gate.MailControl.State)
	require.NotNil(t, gate.MailControl.Since)
	assert.True(t, gate.MailControl.Distrusted(b.mailSettings()))
	assert.Len(t, madeUpAsks(b), 1, "it is not asked again: there is no point")
	logText := b.log.text()
	assert.Contains(t, logText, "special answer came back for a made-up address")
	assert.NotContains(t, logText, "@outlook.com", "no address in the log")
	assert.NotContains(t, logText, strings.Split(madeUpAsks(b)[0].email, "@")[0])

	// Nobody passed by it: the people with the special answer are unknown like any other (asked once more, then the
	// group's policy), never "exists".
	job := b.job(res.JobID)
	assert.Zero(t, job.PassedSafe, "nobody passes by a distrusted answer")
	for _, email := range specialFile("mmspecial", 1, 5) {
		d := b.detail(res.JobID, email)
		assert.NotEqual(t, domain.EmailValidationReasonMSRegion, d.Reason, email)
		assert.Equal(t, domain.EmailValidationRowRetry, d.State, "an unknown like any other: %s", email)
	}
	status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	require.NotNil(t, status.Validator.SpecialAnswer)
	assert.Equal(t, domain.EmailValidationSpecialAnswerDistrusted, status.Validator.SpecialAnswer.State)
	require.NotNil(t, status.Validator.SpecialAnswer.Since)
	assert.True(t, status.Validator.SpecialAnswer.Since.Equal(*gate.MailControl.Since))
	b.countersAddUp(res.JobID)

	// Switched off and on again: a save from false to true stamps the moment (the server's own rule), which ends the distrust.
	b.clock.Advance(time.Minute)
	stored := *b.mailSettings()
	storedMail := *stored.MicrosoftMailServer
	b.mailSettings().MicrosoftMailServer.SpecialAnswerExists = true
	stored.MicrosoftMailServer = &storedMail
	stored.MicrosoftMailServer.SpecialAnswerExists = false
	b.mailSettings().MicrosoftMailServer.Others = true
	b.mailSettings().NoteSpecialAnswerSwitch(&stored, b.clock.Now())
	require.NotNil(t, b.mailSettings().SpecialAnswerOnSince())
	assert.False(t, b.laneGate().MailControl.Distrusted(b.mailSettings()), "ended by the switch")
	whole, err := b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationSpecialAnswerOK, whole.SpecialAnswer.State)
	// The control is asked afresh, and now it is refused: the special answer is read again.
	b.setMadeUp("refused")
	b.clock.Advance(13 * time.Hour)
	b.run(300, 31*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
	assert.Len(t, madeUpAsks(b), 2, "asked again after the switch")
	assert.Equal(t, domain.EmailValidationControlGood, b.laneGate().MailControl.State)
	assert.Equal(t, 5, b.job(res.JobID).PassedSafe, "the special answer is read again")
}

// After every rest, every pause and every start by hand the control is asked again before the special answer is read.
func TestMailSpecial_ARestAPauseAndAStartByHandMakeTheControlStale(t *testing.T) {
	prepare := func(t *testing.T) (*evBed, *domain.EmailValidationStageResult) {
		b := specialBed(t)
		res := b.upload("stale", specialFile("mmspecial", 1, 2)...)
		b.run(100, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())
		require.True(t, b.laneGate().MailControl.Fresh(b.mailSettings(), b.clock.Now()))
		require.Len(t, madeUpAsks(b), 1)
		return b, res
	}
	then := func(t *testing.T, b *evBed) {
		t.Helper()
		assert.False(t, b.laneGate().MailControl.Fresh(b.mailSettings(), b.clock.Now()), "stale")
		assert.Equal(t, domain.EmailValidationControlGood, b.laneGate().MailControl.State, "but not distrusted")
		again := b.upload("again", "mmspecial9@outlook.com")
		b.run(100, 20*time.Second, func() bool { return b.job(again.JobID).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(again.JobID).State, "%s", b.log.text())
		assert.Len(t, madeUpAsks(b), 2, "asked again before the answer was read")
		assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(again.JobID, "mmspecial9@outlook.com").State)
	}
	t.Run("a rest", func(t *testing.T) {
		b, _ := prepare(t)
		b.upload("silent", msSilent(1, 6)...)
		b.untilMailStopped()
		assert.False(t, b.laneGate().MailControl.Fresh(b.mailSettings(), b.clock.Now()), "the stop made it stale")
		b.clock.t = *b.laneGate().Mail.RestUntil
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		then(t, b)
	})
	t.Run("a pause", func(t *testing.T) {
		b, _ := prepare(t)
		b.pauseMicrosoft(true)
		b.run(2, time.Second, nil)
		b.pauseMicrosoft(false)
		then(t, b)
	})
	t.Run("a start by hand", func(t *testing.T) {
		b, _ := prepare(t)
		b.upload("silent", msSilent(1, 6)...)
		b.untilMailStopped()
		require.NoError(t, b.repo.RestartLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, "owner", "Microsoft answers again", b.clock.Now(), domain.EmailValidationLaneRests{}))
		then(t, b)
	})
}

// "In every other case the same text is an unknown like any other": hotmail.com, words that are not the setting's,
// text without 4.5.3, another text of the setting, any case.
func TestMailSpecial_InEveryOtherCaseTheSameTextIsAnUnknownLikeAnyOther(t *testing.T) {
	unknownLikeAnyOther := func(t *testing.T, b *evBed, email string) {
		t.Helper()
		res := b.upload("other", email)
		b.run(40, 20*time.Second, func() bool { return b.rowState(res.JobID, email).State == domain.EmailValidationRowRetry })
		d := b.detail(res.JobID, email)
		assert.Equal(t, domain.EmailValidationRowRetry, d.State, "%s: %s", email, b.log.text())
		assert.Equal(t, 1, d.Attempts, email)
		assert.NotEqual(t, domain.EmailValidationReasonMSRegion, d.Reason, email)
	}
	t.Run("hotmail.com is not one of others", func(t *testing.T) {
		b := specialBed(t)
		unknownLikeAnyOther(t, b, "mmspecial1@hotmail.com")
		assert.Empty(t, madeUpAsks(b), "and no control is asked for it")
	})
	t.Run("the words are not the setting's", func(t *testing.T) {
		b := specialBed(t)
		b.say("transient: 4.5.3 Recipients belong to some other places")
		unknownLikeAnyOther(t, b, "mmerr1@outlook.com")
	})
	t.Run("no 4.5.3", func(t *testing.T) {
		b := specialBed(t)
		b.say("transient: 4.7.0 Recipients belong to multiple regions")
		unknownLikeAnyOther(t, b, "mmerr1@outlook.com")
	})
	t.Run("a text of the setting's own, and the default words no longer count", func(t *testing.T) {
		b := specialBed(t)
		b.mailSettings().MicrosoftMailServer.SpecialAnswerText = "  my own special words "
		b.say("transient: 4.5.3 Recipients belong to multiple regions")
		unknownLikeAnyOther(t, b, "mmerr1@outlook.com")
		b.say("transient: 4.5.3 these are MY OWN SPECIAL WORDS, in capitals")
		res := b.upload("own", "mmerr2@outlook.com")
		b.run(100, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
		assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(res.JobID, "mmerr2@outlook.com").State, "%s", b.log.text())
		assert.Equal(t, domain.EmailValidationReasonMSRegion, b.detail(res.JobID, "mmerr2@outlook.com").Reason, "case does not matter")
	})
	t.Run("the default words in any case", func(t *testing.T) {
		b := specialBed(t)
		b.say("transient: 4.5.3 RECIPIENTS BELONG TO MULTIPLE REGIONS attr38")
		res := b.upload("case", "mmerr1@outlook.com")
		b.run(100, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
		assert.Equal(t, domain.EmailValidationReasonMSRegion, b.detail(res.JobID, "mmerr1@outlook.com").Reason, "%s", b.log.text())
	})
}

// The special answer is a good answer for the people who wait for a confirmation only while the control is good and fresh;
// the control itself confirms nothing; a distrusted special answer confirms nobody.
func TestMailSpecial_ConfirmsTheWaitingInvalidAnswersOnlyWhileTheControlIsGood(t *testing.T) {
	t.Run("good and fresh", func(t *testing.T) {
		b := specialBed(t)
		file := append(mailFile("mmrefused", "outlook.com", 1, 3), "mmspecial1@outlook.com")
		res := b.upload("confirm", file...)
		stages := 0
		b.runRestarting(res.JobID, 200, 20*time.Second, func() bool {
			// After the control was asked and before the special answer was read again, the refused are still waiting.
			if len(madeUpAsks(b)) == 1 && b.probe.askedFor("mmspecial1@outlook.com") == 1 && stages == 0 {
				stages++
				for _, email := range []string{"mmrefused1@outlook.com", "mmrefused2@outlook.com", "mmrefused3@outlook.com"} {
					d := b.detail(res.JobID, email)
					assert.Equal(t, domain.EmailValidationRowWaiting, d.State, "the control confirms nothing: %s", email)
					assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, d.Reason, "still waiting for a good answer, not confirmed: %s", email)
				}
			}
			return b.detail(res.JobID, "mmrefused3@outlook.com").Reason == domain.EmailValidationReasonMSInvalidOnce
		})
		// The special answer, read, confirmed them: once, so nobody is rejected on it.
		b.requireOnce(res.JobID, []string{"mmrefused1@outlook.com", "mmrefused2@outlook.com", "mmrefused3@outlook.com"})
		assert.Zero(t, b.job(res.JobID).Rejected)
		assert.Equal(t, 2, b.probe.askedFor("mmspecial1@outlook.com"), "by the special answer itself, not by a mailbox asked again at the end")
		assert.Equal(t, 1, stages, "the moment between the control and the answer was seen")
		// Asked once more and refused again, they are confirmed the second time by the mailbox asked again at the end.
		b.untilJobFinished(res.JobID)
		assert.Equal(t, 3, b.job(res.JobID).Rejected)
		assert.Equal(t, 3, b.probe.askedFor("mmspecial1@outlook.com"), "the mailbox asked again at the end")
		assert.Equal(t, 1, b.job(res.JobID).PassedSafe)
	})
	t.Run("distrusted", func(t *testing.T) {
		b := specialBed(t)
		b.setMadeUp("special")
		file := append(mailFile("mmrefused", "outlook.com", 1, 2), "mmspecial1@outlook.com")
		res := b.upload("distrusted", file...)
		b.runRestarting(res.JobID, 60, 31*time.Second, nil)
		assert.Equal(t, domain.EmailValidationControlDistrusted, b.laneGate().MailControl.State)
		for _, email := range []string{"mmrefused1@outlook.com", "mmrefused2@outlook.com"} {
			assert.Equal(t, domain.EmailValidationRowWaiting, b.detail(res.JobID, email).State, "nobody is confirmed by a special answer that says nothing: %s", email)
		}
		assert.Zero(t, b.job(res.JobID).Rejected)
		b.countersAddUp(res.JobID)
	})
}

// With the special answer not read (the setting off, stored with "others" anyway), the people of the other Microsoft domains
// stay with the browser; and the same words from another provider's mail server, or from a domain asked by the mail
// server that is not one of "others", are an unknown like any other.
func TestMailSpecial_WithTheSwitchOffOrForAnotherProviderThereIsNoAnswerRead(t *testing.T) {
	t.Run("the switch off: the others stay with the browser", func(t *testing.T) {
		settings := evMailSettings(true, true, 2)
		settings.MicrosoftMailServer.SpecialAnswerExists = false // stored anyway: a save would refuse it
		b := newEvBed(t, "UTC", settings)
		res := b.upload("off", "msbrowser1@outlook.com", "mmsafe1@hotmail.com")
		b.untilFinished(res.JobID, 400)
		assert.Equal(t, domain.EmailValidationLaneWeb, b.detail(res.JobID, "msbrowser1@outlook.com").Lane, "by the browser")
		assert.Equal(t, domain.EmailValidationLaneMicrosoftMail, b.detail(res.JobID, "mmsafe1@hotmail.com").Lane)
		assert.Empty(t, madeUpAsks(b), "no control: nothing reads the special answer")
	})
	t.Run("another provider", func(t *testing.T) {
		b := specialBed(t)
		b.say("transient: 4.5.3 Recipients belong to multiple regions ATTR38")
		res := b.upload("gmail", "mmerr1@gmail.com")
		b.run(60, 31*time.Second, func() bool { return b.rowState(res.JobID, "mmerr1@gmail.com").State == domain.EmailValidationRowRetry })
		d := b.detail(res.JobID, "mmerr1@gmail.com")
		assert.Equal(t, domain.EmailValidationRowRetry, d.State, "an unknown like any other: %s", b.log.text())
		assert.NotEqual(t, domain.EmailValidationReasonMSRegion, d.Reason)
		assert.Empty(t, madeUpAsks(b))
	})
}
