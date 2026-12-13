package service_test

// The made-up control of the "safe" answers at hotmail.com, hotmail.fr and hotmail.nl. Reacher asks a random address itself and
// says "risky, catch-all" when the server takes it, but its rules skip that for these three domains (core/src/rules.json,
// SkipCatchAll), so when Microsoft accepts everything for a while every dead mailbox there comes back "safe" and nobody notices.
// A "safe" of one of the three is believed only while a made-up address at hotmail.com was asked and refused, less than 50 checks
// of the lane and 12 hours ago. Real PostgreSQL, the real worker and a local checker. Never Microsoft.

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// hotmailBed asks every Microsoft domain by the mail server and knows nothing yet of the made-up control at hotmail.com.
func hotmailBed(t *testing.T) *evBed {
	t.Helper()
	b := newEvBedBare(t, "UTC", evMailSettings(true, true, 4))
	require.NoError(t, b.repo.RecordCanary(b.ctx, evWS, b.clock.Now(), true))
	return b
}

func hotmailControls(b *evBed) []evAsk { return b.asked(hotmailControlAsks) }

// order is what the checker was asked from now on, in order: the made-up control at hotmail.com as "hotmail control", the one at
// outlook.com as "control", the control inbox left out.
func (b *evBed) order(from int) []string {
	var out []string
	for _, e := range b.askedSince(from) {
		if e != "canary" {
			out = append(out, e)
		}
	}
	return out
}

func (b *evBed) setMadeUpHotmail(mode string) {
	b.probe.mu.Lock()
	b.probe.madeUpHotmail = mode
	b.probe.mu.Unlock()
}

// passes runs n passes of a new worker each, with no job to look at.
func (b *evBed) passes(n int) {
	b.t.Helper()
	for i := 0; i < n; i++ {
		b.restart()
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(time.Second)
	}
}

func (b *evBed) hotmailGate() domain.EmailValidationMailControl { return b.laneGate().HotmailControl }

// runPasses runs with or without a restart of the worker before every pass.
func (b *evBed) runPasses(restart bool, jobID string, passes int, step time.Duration, done func() bool) {
	b.t.Helper()
	if restart {
		b.runRestarting(jobID, passes, step, done)
		return
	}
	b.run(passes, step, done)
	b.countersAddUp(jobID)
}

func eachWorker(t *testing.T, test func(t *testing.T, restart bool)) {
	for _, restart := range []bool{false, true} {
		t.Run(map[bool]string{false: "one worker", true: "a restart before every pass"}[restart], func(t *testing.T) { test(t, restart) })
	}
}

// The domain says which three addresses need the control.
func TestHotmailControl_TheThreeDomains(t *testing.T) {
	for email, want := range map[string]bool{
		"a@hotmail.com": true, "a@hotmail.fr": true, "a@hotmail.nl": true, "a@HOTMAIL.COM": true, " a@Hotmail.Fr": true,
		"a@outlook.com": false, "a@live.com": false, "a@msn.com": false, "a@hotmail.com.au": false, "a@hotmail.de": false,
		"a@hotmail.co.uk": false, "a@nothotmail.com": false, "hotmail.com": false, "": false,
	} {
		assert.Equal(t, want, domain.EmailValidationHotmailControlDomain(email), email)
	}
}

// The first "safe" at hotmail.com (or .fr, .nl) before the control was asked: the person is not decided and loses no try, the row
// keeps its place, and the control, a made-up address at hotmail.com, is asked at the next slot. Then the answer is read: the person
// passes, with the try of its second check. The control is no row, takes the lane's slot like any check, and counts in no window
// and no figure.
func TestHotmailControl_TheFirstSafeWaitsForTheControlAndIsThenRead(t *testing.T) {
	for _, host := range []string{"hotmail.com", "hotmail.fr", "hotmail.nl"} {
		t.Run(host, func(t *testing.T) {
			eachWorker(t, func(t *testing.T, restart bool) {
				b := hotmailBed(t)
				person := "mmsafe1@" + host
				res := b.upload("first", person)
				from := len(b.asked(nil))

				// The first pass: asked, safe, and waiting for the control.
				b.runPasses(restart, res.JobID, 1, 20*time.Second, nil)
				d := b.detail(res.JobID, person)
				assert.Equal(t, domain.EmailValidationRowWaiting, d.State, "not decided: %s", b.log.text())
				assert.Zero(t, d.Attempts, "no try is lost")
				assert.Equal(t, domain.EmailValidationLaneMicrosoftMail, d.Lane)
				assert.Equal(t, []string{person}, b.order(from))
				assert.True(t, b.hotmailGate().Wanted, "the control is owed")
				assert.Zero(t, b.laneChecks(), "it was no answer yet: nothing is counted for the stop")
				assert.Zero(t, b.job(res.JobID).PassedSafe)

				b.runPasses(restart, res.JobID, 6, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
				require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())
				assert.Equal(t, []string{person, "hotmail control", person}, b.order(from), "the answer, then the control, then the person again")
				d = b.detail(res.JobID, person)
				assert.Equal(t, domain.EmailValidationRowPassed, d.State)
				assert.Equal(t, domain.EmailValidationResultSafe, d.Result)
				assert.Equal(t, 1, d.Attempts, "one try, as for any person: the first answer was no try")
				assert.True(t, b.hotmailGate().Fresh(b.mailSettings(), b.clock.Now()))
				assert.False(t, b.hotmailGate().Wanted, "nothing is owed any more")
				assert.Zero(t, b.hotmailGate().Accepted)

				// The control: a made-up address at hotmail.com, by the mail server, no row, no window, no figure, no address in the log.
				controls := hotmailControls(b)
				require.Len(t, controls, 1)
				assert.Regexp(t, `^[a-z][a-z0-9]{19}@hotmail\.com$`, controls[0].email)
				assert.Equal(t, "Smtp", controls[0].hotmail)
				assert.Empty(t, controls[0].lane, "the port-25 slot like any check of the lane")
				assert.NotContains(t, b.log.text(), strings.Split(controls[0].email, "@")[0])
				assert.Equal(t, 1, b.count(`SELECT COUNT(*) FROM email_validation_rows`), "no row")
				assert.Equal(t, 1, b.laneChecks(), "the person's check is the only one counted")
				assert.Equal(t, 2, b.laneGate().ProbesToday, "the day's count is the person's two checks: the control is in no figure")
				assert.Equal(t, 1, b.job(res.JobID).PassedSafe)
				b.countersAddUp(res.JobID)
			})
		})
	}
}

// Microsoft accepts everything from some moment on: every dead mailbox comes back "safe". The control, which was good, is stale after
// 50 checks of the lane; from then on nobody passes on a "safe" at hotmail.com until it is good again, and it is not: it is asked
// three times, takes the made-up address each time, and the lane rests with a reason of its own. Nobody was decided on those answers.
func TestHotmailControl_MicrosoftAcceptsEverythingAndTheLaneStopsBeforeMoreThanFiftyChecks(t *testing.T) {
	eachWorker(t, func(t *testing.T, restart bool) {
		b := hotmailBed(t)
		good := mailFile("mmsafe", "hotmail.com", 1, 3)
		first := b.upload("good", good...)
		b.runPasses(restart, first.JobID, 100, 20*time.Second, func() bool { return b.job(first.JobID).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(first.JobID).State, "%s", b.log.text())
		require.True(t, b.hotmailGate().Fresh(b.mailSettings(), b.clock.Now()))
		require.Len(t, hotmailControls(b), 1)
		// The control is fresh for 50 checks of the lane, counted from the moment it was asked: the people read since are part of them.
		require.NotNil(t, b.hotmailGate().ChecksSince)
		room := domain.EmailValidationMailControlEvery - *b.hotmailGate().ChecksSince

		// From now on Microsoft takes every address: a dead mailbox is "safe", and so is the made-up one.
		b.setMadeUpHotmail("safe")
		b.probe.mu.Lock()
		b.probe.kind = func(asked string) string {
			if strings.HasPrefix(asked, "mmrefused") {
				return "mmsafe"
			}
			return ""
		}
		b.probe.mu.Unlock()
		dead := refusedFile(1, 120)
		res := b.upload("dead", dead...)
		b.runPasses(restart, res.JobID, 900, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
		gate := b.laneGate()
		require.True(t, gate.Mail.Stopped, "the lane stopped\n%s", b.log.text())
		assert.Equal(t, domain.EmailValidationMailStopHotmailAccepts, gate.Mail.StopReason)
		assert.Equal(t, "Microsoft accepts every address at hotmail.com, so its answers say nothing", gate.Mail.StopReason)
		assert.Contains(t, b.log.text(), domain.EmailValidationMailStopHotmailAccepts)
		assert.Equal(t, 12, gate.Mail.RestHours, "it rests as after any stop")
		require.NotNil(t, gate.Mail.RestUntil)

		passed := b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND state IN ('passed', 'approved')`, res.JobID)
		assert.Positive(t, passed, "while the control was good they passed: that is what the control costs")
		assert.Equal(t, room, passed, "exactly the checks the control was still fresh for (50 of the lane since it was asked): not one dead mailbox after it went stale")
		// None passed after the control went stale: every check after the fiftieth since the control waits, undecided and with its tries.
		waiting := b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND state = 'waiting' AND attempts = 0`, res.JobID)
		assert.Equal(t, len(dead)-passed, waiting, "everybody else waits, no try is lost")
		assert.Equal(t, 4, len(hotmailControls(b)), "the good one, and three that were taken")
		assert.False(t, b.hotmailGate().Fresh(b.mailSettings(), b.clock.Now()))
		assert.Zero(t, b.hotmailGate().Accepted, "and the count starts over with the rest")
		assert.Zero(t, b.job(res.JobID).Rejected)
		b.countersAddUp(res.JobID)

		// Nobody is asked while it rests, and nobody passes.
		asked := mailAsks(b)
		b.runPasses(restart, res.JobID, 5, 20*time.Second, nil)
		assert.Equal(t, asked, mailAsks(b))
		assert.Equal(t, passed, b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND state IN ('passed', 'approved')`, res.JobID))
	})
}

// One "safe" for the made-up address followed by a refused one: no stop. The control is good, and the person passes.
func TestHotmailControl_OneSafeThenARefusedControlDoesNotStopTheLane(t *testing.T) {
	eachWorker(t, func(t *testing.T, restart bool) {
		b := hotmailBed(t)
		b.probe.mu.Lock()
		b.probe.madeUpHotmailSeq = []string{"safe", "refused"}
		b.probe.mu.Unlock()
		person := "mmsafe1@hotmail.com"
		res := b.upload("one", person)
		from := len(b.asked(nil))
		b.runPasses(restart, res.JobID, 1, 20*time.Second, nil)
		b.runPasses(restart, res.JobID, 1, 20*time.Second, nil)
		assert.Equal(t, 1, b.hotmailGate().Accepted, "one not refused")
		assert.True(t, b.hotmailGate().Wanted, "another is owed at the next slot")
		assert.False(t, b.hotmailGate().Fresh(b.mailSettings(), b.clock.Now()))
		assert.Equal(t, domain.EmailValidationRowWaiting, b.detail(res.JobID, person).State)

		b.runPasses(restart, res.JobID, 10, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())
		assert.Equal(t, []string{person, "hotmail control", "hotmail control", person}, b.order(from), "another made-up address at the next slot")
		assert.False(t, b.laneGate().Mail.Stopped, "no stop")
		assert.True(t, b.hotmailGate().Fresh(b.mailSettings(), b.clock.Now()))
		assert.Zero(t, b.hotmailGate().Accepted, "the refused one starts the count over")
		assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(res.JobID, person).State)
		assert.Equal(t, 1, b.detail(res.JobID, person).Attempts)
		controls := hotmailControls(b)
		require.Len(t, controls, 2)
		assert.NotEqual(t, controls[0].email, controls[1].email, "another made-up address")
	})
}

// Two made-up addresses in a row that were taken, then a refused one: no stop (single accepted ones happen: 1 of 5 asked live on
// 13 December, 1 of 34 before). CHANGED: two in a row used to stop the lane.
func TestHotmailControl_TwoNotRefusedInARowThenARefusedOneDoNotStopTheLane(t *testing.T) {
	for name, seq := range map[string][]string{"safe, safe, refused": {"safe", "safe", "refused"}, "risky, safe, refused": {"risky", "safe", "refused"}} {
		t.Run(name, func(t *testing.T) {
			eachWorker(t, func(t *testing.T, restart bool) {
				b := hotmailBed(t)
				b.probe.mu.Lock()
				b.probe.madeUpHotmailSeq = seq
				b.probe.mu.Unlock()
				person := "mmsafe1@hotmail.com"
				res := b.upload("two", person)
				b.runPasses(restart, res.JobID, 3, 20*time.Second, nil)
				assert.Equal(t, 2, b.hotmailGate().Accepted, "two not refused: not enough")
				assert.False(t, b.laneGate().Mail.Stopped, "no stop at two")
				b.runPasses(restart, res.JobID, 10, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
				require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())
				assert.False(t, b.laneGate().Mail.Stopped, "no stop")
				assert.Zero(t, b.mailStops())
				assert.True(t, b.hotmailGate().Fresh(b.mailSettings(), b.clock.Now()))
				assert.Zero(t, b.hotmailGate().Accepted, "the refused one starts the count over")
				assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(res.JobID, person).State)
				assert.Len(t, hotmailControls(b), 3)
			})
		})
	}
}

// A "risky" control is not refused either: three in a row stop the lane (a risky and a safe count alike).
// CHANGED: it said two in a row (TwoNotRefusedInARowStopTheLaneWhateverTheirWords).
func TestHotmailControl_ThreeNotRefusedInARowStopTheLaneWhateverTheirWords(t *testing.T) {
	for name, seq := range map[string][]string{"safe, risky, safe": {"safe", "risky", "safe"}, "risky, risky, risky": {"risky", "risky", "risky"}, "risky, safe, safe": {"risky", "safe", "safe"}} {
		t.Run(name, func(t *testing.T) {
			b := hotmailBed(t)
			b.probe.mu.Lock()
			b.probe.madeUpHotmailSeq = seq
			b.probe.mu.Unlock()
			res := b.upload("three", "mmsafe1@hotmail.com", "mmsafe2@hotmail.com")
			b.runRestarting(res.JobID, 8, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
			require.True(t, b.laneGate().Mail.Stopped, "%s", b.log.text())
			assert.Equal(t, domain.EmailValidationMailStopHotmailAccepts, b.laneGate().Mail.StopReason)
			assert.Len(t, hotmailControls(b), 3)
			for _, email := range []string{"mmsafe1@hotmail.com", "mmsafe2@hotmail.com"} {
				d := b.detail(res.JobID, email)
				assert.Equal(t, domain.EmailValidationRowWaiting, d.State, "nobody was decided on it: %s", email)
				assert.Zero(t, d.Attempts, email)
			}
			assert.Zero(t, b.job(res.JobID).PassedSafe)
		})
	}
}

// A good control is fresh for 12 hours: asked again after 13, not before 11 (and then the person waits for it once more).
func TestHotmailControl_AControlOfThirteenHoursAgoIsAskedAgain(t *testing.T) {
	eachWorker(t, func(t *testing.T, restart bool) {
		b := hotmailBed(t)
		first := b.upload("first", "mmsafe1@hotmail.com")
		b.runPasses(restart, first.JobID, 20, 20*time.Second, func() bool { return b.job(first.JobID).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(first.JobID).State, "%s", b.log.text())
		require.Len(t, hotmailControls(b), 1)
		good := *b.hotmailGate().At

		// 11 hours: still good, so nothing new is asked.
		b.clock.t = good.Add(11 * time.Hour)
		second := b.upload("second", "mmsafe2@hotmail.com")
		from := len(b.asked(nil))
		b.runPasses(restart, second.JobID, 20, 20*time.Second, func() bool { return b.job(second.JobID).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(second.JobID).State, "%s", b.log.text())
		assert.Equal(t, []string{"mmsafe2@hotmail.com"}, b.order(from), "at 11 hours the control is still good")
		assert.Len(t, hotmailControls(b), 1)

		// 13 hours: it is old, whatever the number of checks, and the control is asked again before the safe is believed.
		b.clock.t = good.Add(13 * time.Hour)
		require.False(t, b.hotmailGate().Fresh(b.mailSettings(), b.clock.Now()))
		require.Equal(t, domain.EmailValidationControlGood, b.hotmailGate().State, "good, only old")
		third := b.upload("third", "mmsafe3@hotmail.com")
		from = len(b.asked(nil))
		b.runPasses(restart, third.JobID, 20, 20*time.Second, func() bool { return b.job(third.JobID).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(third.JobID).State, "%s", b.log.text())
		assert.Equal(t, []string{"mmsafe3@hotmail.com", "hotmail control", "mmsafe3@hotmail.com"}, b.order(from))
		assert.Len(t, hotmailControls(b), 2)
		assert.Equal(t, 1, b.detail(third.JobID, "mmsafe3@hotmail.com").Attempts)
	})
}

// People at outlook.com only: the control at hotmail.com is never asked (the special answer's control is, as before).
func TestHotmailControl_OnlyOutlookPeopleNeverAskTheHotmailControl(t *testing.T) {
	eachWorker(t, func(t *testing.T, restart bool) {
		b := hotmailBed(t)
		people := append(append(mailFile("mmsafe", "outlook.com", 1, 4), mailFile("mmspecial", "outlook.com", 1, 2)...), mailFile("mmsafe", "live.com", 1, 2)...)
		res := b.upload("outlook", people...)
		b.runPasses(restart, res.JobID, 200, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())
		assert.Empty(t, hotmailControls(b), "never asked")
		assert.Len(t, madeUpAsks(b), 1, "the special answer's control is, once")
		assert.Equal(t, len(people), b.job(res.JobID).PassedSafe)
		assert.False(t, b.hotmailGate().Wanted)
	})
}

// A refusal needs no control, and nor does a risky: only a "safe" has to be believed.
func TestHotmailControl_ARefusalAndARiskyNeedNoControl(t *testing.T) {
	b := hotmailBed(t)
	res := b.upload("others", "mmrefused1@hotmail.com", "mmrisky1@hotmail.com", "mmrefused2@hotmail.fr")
	b.runRestarting(res.JobID, 20, 20*time.Second, nil)
	assert.Empty(t, hotmailControls(b), "no control was asked")
	for _, email := range []string{"mmrefused1@hotmail.com", "mmrefused2@hotmail.fr"} {
		d := b.detail(res.JobID, email)
		assert.Equal(t, domain.EmailValidationRowWaiting, d.State, email)
		assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, d.Reason, "a refusal waits for its confirmation as before: %s", email)
	}
	risky := b.detail(res.JobID, "mmrisky1@hotmail.com")
	assert.Equal(t, domain.EmailValidationRowPassed, risky.State)
	assert.Equal(t, domain.EmailValidationResultRisky, risky.Result)
	assert.Equal(t, 1, risky.Attempts)
}

// While the control is not good nothing is believed: a "safe" confirms nobody, so a person refused earlier is not confirmed by it,
// and the count of refusals does not start over. Then the control is asked and refused, the safe is read, and they are.
func TestHotmailControl_ASafeThatWaitsForTheControlConfirmsNobodyYet(t *testing.T) {
	b := hotmailBed(t)
	refused, good := refusedFile(1, 2), "mmsafe1@hotmail.com"
	res := b.upload("mixed", append(append([]string{}, refused...), good)...)
	b.runRestarting(res.JobID, 3, 20*time.Second, func() bool { return b.probe.askedFor(good) >= 1 })
	require.Equal(t, 1, b.probe.askedFor(good), "%s", b.log.text())
	assert.Equal(t, 2, b.laneGate().MailInvalidStreak, "the safe that waits does not start the count over")
	for _, email := range refused {
		assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(res.JobID, email).Reason, "not confirmed yet: %s", email)
	}
	b.runRestarting(res.JobID, 10, 20*time.Second, func() bool { return b.rowState(res.JobID, good).State == domain.EmailValidationRowPassed })
	require.Equal(t, domain.EmailValidationRowPassed, b.rowState(res.JobID, good).State, "%s", b.log.text())
	b.runRestarting(res.JobID, 3, 20*time.Second, nil)
	b.requireOnce(res.JobID, refused)
	assert.Zero(t, b.laneGate().MailInvalidStreak, "read at last: the count starts over")
}

// What the control may say besides "invalid" and "safe" or "risky": nothing about the mailbox. A timeout, a 5xx, an unknown, an
// "invalid" from a probe that asked no mailbox: one silent check in the window of its domain (the person is undecided and keeps its
// tries); a refusal text rests the lane at once, as for a person.
func TestHotmailControl_WhatElseTheControlMaySay(t *testing.T) {
	silent := map[string]bool{"timeout": true, "fault": true, "unknown": true, "skipped": true}
	for _, answer := range []string{"timeout", "fault", "unknown", "skipped", "blocked", "421"} {
		t.Run(answer, func(t *testing.T) {
			b := hotmailBed(t)
			b.setMadeUpHotmail(answer)
			person := "mmsafe1@hotmail.com"
			res := b.upload("else", person)
			b.runRestarting(res.JobID, 2, 20*time.Second, nil)
			require.Len(t, hotmailControls(b), 1, "%s", b.log.text())
			d := b.detail(res.JobID, person)
			assert.Equal(t, domain.EmailValidationRowWaiting, d.State, "the person is not decided")
			assert.Zero(t, d.Attempts, "and loses no try")
			assert.False(t, b.hotmailGate().Fresh(b.mailSettings(), b.clock.Now()))
			assert.Zero(t, b.hotmailGate().Accepted, "no answer is not a made-up address that was taken")
			switch {
			case silent[answer]:
				assert.Equal(t, 1, b.laneChecks(), "one silent check")
				assert.Equal(t, 1, b.laneGate().Mail.ASilent, "in the window of its domain")
				assert.Zero(t, b.laneGate().Mail.BSilent)
				assert.False(t, b.laneGate().Mail.Stopped)
				assert.True(t, b.hotmailGate().Wanted, "still owed")
			case answer == "blocked":
				assert.True(t, b.laneGate().Mail.Stopped, "a refusal text rests the lane")
				assert.Equal(t, domain.EmailValidationMailStopRefused, b.laneGate().Mail.StopReason)
			default:
				assert.False(t, b.laneGate().Mail.Stopped, "a plain 421 is silence, not a refusal")
				assert.Equal(t, 1, b.laneChecks())
			}
		})
	}
}

// Silence of the control rests the lane like any silence: asked at every slot, six of them stop it.
func TestHotmailControl_ASilentControlStopsTheLaneLikeAnySilence(t *testing.T) {
	b := hotmailBed(t)
	b.setMadeUpHotmail("unknown")
	res := b.upload("silent", "mmsafe1@hotmail.com")
	b.run(200, 31*time.Second, func() bool { return b.laneGate().Mail.Stopped })
	gate := b.laneGate()
	require.True(t, gate.Mail.Stopped, "%s", b.log.text())
	assert.Equal(t, domain.EmailValidationLaneWindowA, gate.Mail.StoppedWindow)
	assert.Empty(t, gate.Mail.StopReason, "a count of silent checks, as for any silence")
	assert.Equal(t, domain.EmailValidationRowWaiting, b.detail(res.JobID, "mmsafe1@hotmail.com").State)
	assert.Zero(t, b.detail(res.JobID, "mmsafe1@hotmail.com").Attempts)
}

// The control is stale after a stop, the end of a rest, a pause and a start by hand (and the count of made-up addresses that were
// taken starts over), but it is not distrusted: it was good, only old.
func TestHotmailControl_IsStaleAfterAStopARestAPauseAndAStartByHand(t *testing.T) {
	events := map[string]func(b *evBed){
		"a stop": func(b *evBed) {
			_, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), domain.EmailValidationMailStopRefused, b.mailSettings().MailRestsOf())
			require.NoError(b.t, err)
		},
		"the end of a rest": func(b *evBed) {
			stop, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), domain.EmailValidationMailStopRefused, b.mailSettings().MailRestsOf())
			require.NoError(b.t, err)
			b.exec(`UPDATE email_validation_state SET mail_hotmail_control_check_id = 0, mail_hotmail_control_accepted = 1`) // as if it had been good before the rest
			resumed, err := b.repo.ResumeLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, stop.RestUntil.Add(time.Minute), b.mailSettings().MailRestsOf())
			require.NoError(b.t, err)
			require.True(b.t, resumed)
		},
		"a pause": func(b *evBed) {
			b.pauseMicrosoft(true)
			b.passes(2)
			b.pauseMicrosoft(false)
		},
		"a start by hand": func(b *evBed) {
			_, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), domain.EmailValidationMailStopRefused, b.mailSettings().MailRestsOf())
			require.NoError(b.t, err)
			b.exec(`UPDATE email_validation_state SET mail_hotmail_control_check_id = 0, mail_hotmail_control_accepted = 1`)
			b.clock.Advance(time.Minute)
			require.NoError(b.t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "Microsoft answers us again", ""))
		},
		"Microsoft's method off": func(b *evBed) {
			b.mailSettings().Groups[domain.EmailValidationGroupMicrosoft].Method = domain.EmailValidationMethodOff
			b.passes(2)
			b.mailSettings().Groups[domain.EmailValidationGroupMicrosoft].Method = domain.EmailValidationMethodBrowser
		},
	}
	for name, event := range events {
		t.Run(name, func(t *testing.T) {
			b := hotmailBed(t)
			b.hotmailControlGood()
			require.True(t, b.hotmailGate().Fresh(b.mailSettings(), b.clock.Now()))
			event(b)
			gate := b.hotmailGate()
			assert.False(t, gate.Fresh(b.mailSettings(), b.clock.Now()), "stale")
			assert.Equal(t, domain.EmailValidationControlGood, gate.State, "but not distrusted")
			assert.Zero(t, gate.Accepted, "the count of made-up addresses that were taken starts over")
		})
	}
}

// A person who waited through a stop is asked again afterwards and, the control being stale, waits once more for it, loses no try.
func TestHotmailControl_AfterAStopTheNextSafeWaitsForTheControlAgain(t *testing.T) {
	b := hotmailBed(t)
	first := b.upload("first", "mmsafe1@hotmail.com")
	b.runRestarting(first.JobID, 20, 20*time.Second, func() bool { return b.job(first.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(first.JobID).State)
	stop, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), domain.EmailValidationMailStopRefused, b.mailSettings().MailRestsOf())
	require.NoError(t, err)
	b.clock.t = stop.RestUntil.Add(time.Minute)
	second := b.upload("second", "mmsafe2@hotmail.com")
	from := len(b.asked(nil))
	b.runRestarting(second.JobID, 20, 20*time.Second, func() bool { return b.job(second.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(second.JobID).State, "%s", b.log.text())
	assert.Equal(t, []string{"mmsafe2@hotmail.com", "hotmail control", "mmsafe2@hotmail.com"}, b.order(from))
	assert.Equal(t, 1, b.detail(second.JobID, "mmsafe2@hotmail.com").Attempts)
}

// The mailbox that passed before, asked again at the end of an import to confirm the refusals that wait, is a "safe" at hotmail.com
// too: it counts only while the control is good, so after 13 hours the control is asked first.
func TestHotmailControl_TheProvingMailboxCountsOnlyWhileTheControlIsGood(t *testing.T) {
	b := hotmailBed(t)
	good := "mmsafe1@hotmail.com"
	first := b.upload("first", good)
	b.runRestarting(first.JobID, 20, 20*time.Second, func() bool { return b.job(first.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(first.JobID).State, "%s", b.log.text())
	b.clock.Advance(13 * time.Hour)
	require.False(t, b.hotmailGate().Fresh(b.mailSettings(), b.clock.Now()))

	refused := refusedFile(1, 2)
	res := b.upload("dead", refused...)
	from := len(b.asked(nil))
	b.untilOnce(res.JobID, refused, 100, 20*time.Second)
	order := b.order(from)
	require.GreaterOrEqual(t, len(order), 4, "%v\n%s", order, b.log.text())
	assert.Equal(t, []string{refused[0], refused[1], "hotmail control", good}, order[:4], "the control, then the mailbox that passed before")
	assert.Equal(t, fmt.Sprint(refused), fmt.Sprint(order[:2]))
}
