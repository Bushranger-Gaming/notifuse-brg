package service_test

// The numbers of the mailbox checks as settings (13 Dec 2026): mail_lane_per_minute here, the mail server's rests,
// refusals, control and second tries and what becomes of the unconfirmed in the other tests of this file.

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// threeProviders is a file of Gmail, Apple and other people, the same number of each, in turn.
func threeProviders(each int) []string {
	var out []string
	for i := 1; i <= each; i++ {
		out = append(out, fmt.Sprintf("safe%d@gmail.com", i), fmt.Sprintf("safe%d@icloud.com", i), fmt.Sprintf("risky%d@example.test", i))
	}
	return out
}

// fastProviders is settings where no provider's own pace gets in the way of the slot's: 4 a minute each.
func fastProviders(settings domain.EmailValidationSettings) domain.EmailValidationSettings {
	if settings.Groups == nil {
		settings.Groups = map[string]*domain.EmailValidationGroupSettings{}
	}
	for _, group := range []string{domain.EmailValidationGroupGmail, domain.EmailValidationGroupApple, domain.EmailValidationGroupOther} {
		settings.Groups[group] = &domain.EmailValidationGroupSettings{PacePerMinute: 4}
	}
	return settings
}

// every start of the port-25 slot, the control inbox's own included: they all take the same minute.
func slotStarts(b *evBed) []evAsk {
	var out []evAsk
	for _, a := range b.asked(nil) {
		if a.lane == "" {
			out = append(out, a)
		}
	}
	return out
}

// mail_lane_per_minute: how many checks may start in a minute on the port-25 slot, every provider and the control inbox
// together. 2 never gives a third start in a minute, with the mail-server way off and on; a value stored out of range
// reads as 4 (never as no limit, never more than 4); nothing set is 4, as before.
func TestMailLanePerMinute_ASavedValueActsOnTheSlot(t *testing.T) {
	for _, mailOn := range []bool{false, true} {
		for _, c := range []struct {
			name   string
			stored int
			most   int
		}{
			{"missing is 4", 0, 4}, {"1", 1, 1}, {"2", 2, 2}, {"3", 3, 3}, {"4", 4, 4},
			{"stored 17 reads as 4", 17, 4}, {"stored 60 reads as 4, not as no limit", 60, 4}, {"stored -3 reads as 4", -3, 4},
		} {
			t.Run(fmt.Sprintf("mail server %v, %s", mailOn, c.name), func(t *testing.T) {
				settings := fastProviders(evBrowserSettings())
				if mailOn {
					settings = fastProviders(evMailSettings(true, false, 4))
				}
				settings.MailLanePerMinute = c.stored
				b := newEvBed(t, "UTC", settings)
				file := threeProviders(40)
				if mailOn {
					file = append(file, mailFile("mmsafe", "hotmail.com", 1, 40)...)
				}
				b.upload("slot", file...)
				b.run(600, time.Second, nil)
				starts := slotStarts(b)
				require.NotEmpty(t, starts)
				assert.Equal(t, c.most, mostInAMinute(starts), "starts in the busiest minute")
				assert.GreaterOrEqual(t, len(starts), c.most*9, "and it does reach its number: %d starts in 10 minutes", len(starts))
			})
		}
	}
}

// The slot's number applies to the control inbox too: it takes its start out of the same minute.
func TestMailLanePerMinute_TheControlInboxIsOneOfTheStarts(t *testing.T) {
	settings := fastProviders(evBrowserSettings())
	settings.MailLanePerMinute = 1
	b := newEvBed(t, "UTC", settings)
	b.probe.takes = 0 // the starts are counted in the minutes of the clock, with the browser lane's check beside them: no check takes any of it here
	b.upload("control", "msinvalid1@hotmail.com", "safe1@gmail.com", "safe2@gmail.com", "safe3@gmail.com")
	b.run(300, time.Second, nil)
	asks := slotStarts(b)
	require.NotEmpty(t, asks)
	assert.Equal(t, 1, mostInAMinute(asks))
	assert.Positive(t, b.probe.askedFor(domain.EmailValidationTestAddress), "the control inbox was asked, inside the same number")
}

// The estimate reads the setting: the finish of a job of the mail server's people at 4 a minute of its own pace is
// the slot's number when that is lower, and the seconds per probe say it.
func TestMailLanePerMinute_TheEstimateUsesTheSetting(t *testing.T) {
	etaOf := func(t *testing.T, lane int) *domain.EmailValidationETA {
		t.Helper()
		settings := evMailSettings(true, true, 4)
		settings.MailLanePerMinute = lane
		b := newEvBed(t, "UTC", settings)
		res := b.upload("eta", mailFile("mmsafe", "hotmail.com", 1, 40)...)
		status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
		require.NoError(t, err)
		require.NotNil(t, status.Job.ETA)
		require.NotNil(t, status.Job.ETA.FinishAt)
		return status.Job.ETA
	}
	for _, c := range []struct {
		lane    int
		took    time.Duration
		seconds int
	}{{0, 10 * time.Minute, 15}, {4, 10 * time.Minute, 15}, {2, 20 * time.Minute, 30}, {1, 40 * time.Minute, 60}, {17, 10 * time.Minute, 15}} {
		eta := etaOf(t, c.lane)
		assert.Equal(t, c.took, eta.FinishAt.Sub(*eta.NextStartAt), "40 people with the slot at %d", c.lane)
		assert.Equal(t, c.seconds, eta.SecondsPerProbe, "seconds per probe with the slot at %d", c.lane)
	}
}

// The next start of a job is pushed back by the slot's number: with 2 a minute two starts spend the minute. (A person's start never uses the gate's burst, so the
// two starts are an interval apart, 31 seconds here.)
func TestMailLanePerMinute_TheNextStartWaitsForTheSlotsOwnNumber(t *testing.T) {
	nextAfterTwoStarts := func(t *testing.T, lane int) (next, first time.Time) {
		t.Helper()
		settings := evMailSettings(true, false, 4)
		settings.MailLanePerMinute = lane
		b := newEvBed(t, "UTC", settings)
		res := b.upload("next", mailFile("mmsafe", "hotmail.com", 1, 40)...)
		first = b.clock.Now()
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(31 * time.Second)
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		require.Len(t, slotStarts(b), 2)
		status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
		require.NoError(t, err)
		require.NotNil(t, status.Job.ETA)
		require.NotNil(t, status.Job.ETA.NextStartAt)
		return *status.Job.ETA.NextStartAt, first
	}
	next, first := nextAfterTwoStarts(t, 2)
	assert.GreaterOrEqual(t, next.Sub(first), time.Minute, "two starts spent the minute of 2 a minute: the next opens when the first leaves it, or later")
	next, first = nextAfterTwoStarts(t, 4)
	assert.Less(t, next.Sub(first), 55*time.Second, "at 4 a minute the slot is still open: the bucket's interval after the second start")
}

// ---- the mail-server lane's rests, second try, refusals and control ----------------------------------------------------

// mailNumbersBed asks every Microsoft domain by the mail server at 4 a minute with these numbers; the control inbox has
// answered safe.
func mailNumbersBed(t *testing.T, set func(m *domain.EmailValidationMicrosoftMailServer)) *evBed {
	t.Helper()
	settings := evMailSettings(true, true, 4)
	set(settings.MicrosoftMailServer)
	b := newEvBed(t, "UTC", settings)
	require.NoError(t, b.repo.RecordCanary(b.ctx, evWS, b.clock.Now(), true))
	return b
}

// stopAgain makes the lane rest once more: the rest of the stop before is over (the lane goes on by itself), and six new
// people get no answer.
func (b *evBed) stopAgain(round int) domain.EmailValidationLaneState {
	b.t.Helper()
	if gate := b.laneGate(); gate.Mail.Stopped {
		b.clock.t = *gate.Mail.RestUntil
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		require.False(b.t, b.laneGate().Mail.Stopped, "%s", b.log.text())
	}
	b.upload(fmt.Sprintf("silent %d", round), mailFile(fmt.Sprintf("msnoanswer%d_", round), "hotmail.com", 1, 6)...)
	b.untilMailStopped()
	return b.laneGate().Mail
}

// first_rest_hours: the first rest is what is set (2 hours is 2 hours), and the rests double from it up to
// longest_rest_hours (first 2, longest 6: 2, 4, 6, 6). With nothing set: 12, 24, 48, 48, as before.
func TestMailRests_TheFirstRestAndTheLongestAreWhatIsSet(t *testing.T) {
	for _, c := range []struct {
		name         string
		first, long  int
		wantRests    []int
		wantFirstAct time.Duration
	}{
		{"nothing set", 0, 0, []int{12, 24, 48, 48}, 12 * time.Hour},
		{"2 hours first, 6 longest", 2, 6, []int{2, 4, 6, 6}, 2 * time.Hour},
		{"1 hour, no longest: doubling up to the default 48", 1, 0, []int{1, 2, 4, 8}, time.Hour},
		{"first 10, longest 10: no doubling", 10, 10, []int{10, 10, 10}, 10 * time.Hour},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := mailNumbersBed(t, func(m *domain.EmailValidationMicrosoftMailServer) {
				m.FirstRestHours, m.LongestRestHours = c.first, c.long
			})
			for round, want := range c.wantRests {
				mail := b.stopAgain(round)
				assert.Equal(t, want, mail.RestHours, "rest number %d", round+1)
				assert.Equal(t, mail.StoppedAt.Add(time.Duration(want)*time.Hour).Unix(), mail.RestUntil.Unix(), "and the lane really rests that long")
				if round == 0 {
					assert.Equal(t, c.wantFirstAct, mail.RestUntil.Sub(*mail.StoppedAt))
					status, err := b.svc.Status(b.ctx, evWS)
					require.NoError(t, err)
					assert.Equal(t, want, status.MicrosoftMailLane.RestHours, "the status says the rest in force")
				}
			}
		})
	}
}

// The lane is not asked during a rest of 2 hours and is asked after it: the rest is as long as it was set.
func TestMailRests_ARestOfTwoHoursEndsAfterTwoHours(t *testing.T) {
	b := mailNumbersBed(t, func(m *domain.EmailValidationMicrosoftMailServer) { m.FirstRestHours = 2 })
	silent, fresh := msSilent(1, 6), mailFile("mmsafe", "hotmail.com", 1, 4)
	b.upload("two hours", append(append([]string{}, silent...), fresh...)...)
	stopped := b.untilMailStopped()
	asked := mailAsks(b)
	b.clock.t = stopped.Add(2*time.Hour - time.Minute)
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	assert.True(t, b.laneGate().Mail.Stopped)
	assert.Equal(t, asked, mailAsks(b))
	b.clock.t = stopped.Add(2 * time.Hour)
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	assert.False(t, b.laneGate().Mail.Stopped, "over after two hours")
	b.run(10, 31*time.Second, nil)
	assert.Greater(t, mailAsks(b), asked, "and asked again")
}

// A change of the setting while the lane rests does not move the rest that runs; the next rest uses the new number.
func TestMailRests_AChangeWhileTheLaneRestsDoesNotMoveTheRestThatRuns(t *testing.T) {
	b := mailNumbersBed(t, func(m *domain.EmailValidationMicrosoftMailServer) { m.FirstRestHours = 2 })
	b.upload("silent", msSilent(1, 6)...)
	b.untilMailStopped()
	until := *b.laneGate().Mail.RestUntil
	b.mailSettings().MicrosoftMailServer.FirstRestHours = 30
	b.mailSettings().MicrosoftMailServer.LongestRestHours = 100
	b.run(5, 31*time.Second, nil)
	b.restart()
	b.run(5, 31*time.Second, nil)
	gate := b.laneGate()
	assert.True(t, gate.Mail.Stopped)
	assert.Equal(t, until.Unix(), gate.Mail.RestUntil.Unix(), "the rest that runs stays")
	assert.Equal(t, 2, gate.Mail.RestHours)
	status, err := b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	assert.Equal(t, until.Unix(), status.MicrosoftMailLane.ResumesAt.Unix())
	assert.Equal(t, 2, status.MicrosoftMailLane.RestHours)
	// The next rest is the new first rest at least, whatever the doubling of the old ones gives (4).
	mail := b.stopAgain(1)
	assert.Equal(t, 30, mail.RestHours, "the new first rest is the least of any rest")
}

// A value stored out of range reads as the default, and the doubling never goes below the first rest.
func TestMailRests_AValueStoredAnywayReadsAsItsDefault(t *testing.T) {
	for _, c := range []struct{ first, long, want int }{{-3, 0, 12}, {49, 0, 12}, {500, 0, 12}} {
		b := mailNumbersBed(t, func(m *domain.EmailValidationMicrosoftMailServer) {
			m.FirstRestHours, m.LongestRestHours = c.first, c.long
		})
		assert.Equal(t, c.want, b.stopAgain(0).RestHours, "first_rest_hours %d", c.first)
	}
	b := mailNumbersBed(t, func(m *domain.EmailValidationMicrosoftMailServer) { m.FirstRestHours, m.LongestRestHours = 6, 4 }) // below the first: stored anyway
	assert.Equal(t, 6, b.stopAgain(0).RestHours)
	assert.Equal(t, 12, b.stopAgain(1).RestHours, "longest below the first reads as 48: 6 doubles to 12")
}

// second_try_hours: a person whose first check got no answer waits that long for the second (default 12).
func TestMailRests_TheSecondTryWaitsAsLongAsItIsSet(t *testing.T) {
	for _, c := range []struct {
		name  string
		set   int
		hours int
	}{{"nothing set", 0, 12}, {"2", 2, 2}, {"1", 1, 1}, {"30", 30, 30}, {"stored 100 reads as 12", 100, 12}, {"stored -1 reads as 12", -1, 12}} {
		t.Run(c.name, func(t *testing.T) {
			b := mailNumbersBed(t, func(m *domain.EmailValidationMicrosoftMailServer) { m.SecondTryHours = c.set })
			res := b.upload("second", "msnoanswer1@hotmail.com")
			b.run(20, 31*time.Second, func() bool {
				return b.rowState(res.JobID, "msnoanswer1@hotmail.com").State == domain.EmailValidationRowRetry
			})
			d := b.detail(res.JobID, "msnoanswer1@hotmail.com")
			require.Equal(t, domain.EmailValidationRowRetry, d.State, "%s", b.log.text())
			asks := b.asked(byMailServer)
			require.NotEmpty(t, asks)
			assert.Equal(t, time.Duration(c.hours)*time.Hour, d.RetryAt.Sub(asks[0].at).Round(time.Minute), "the second check waits %d hours", c.hours)
		})
	}
}

// The browser lane keeps its own numbers: the mail server's rests change nothing for it.
func TestMailRests_TheBrowserLaneKeepsItsOwnNumbers(t *testing.T) {
	settings := evMailSettings(true, false, 4)
	settings.MicrosoftMailServer.FirstRestHours, settings.MicrosoftMailServer.SecondTryHours = 1, 1
	limits := settings.StopLimitsOf(domain.EmailValidationLaneWeb)
	assert.Equal(t, 12, limits.Rests.Normal().FirstHours)
	assert.Equal(t, 48, limits.Rests.Normal().LongestHours)
	assert.Equal(t, 12*time.Hour, limits.Rests.SecondTry())
	mail := settings.StopLimitsOf(domain.EmailValidationLaneMicrosoftMail)
	assert.Equal(t, 1, mail.Rests.FirstHours)
	assert.Equal(t, time.Hour, mail.Rests.SecondTry())

	b := newEvBed(t, "UTC", settings)
	require.NoError(t, b.repo.RecordCanary(b.ctx, evWS, b.clock.Now(), true))
	b.upload("browser", mailFile("msnoanswer", "live.com", 1, 6)...)
	b.run(400, 31*time.Second, func() bool { return b.laneGate().WebStopped })
	gate := b.laneGate()
	require.True(t, gate.WebStopped, "%s", b.log.text())
	assert.Equal(t, 12, gate.WebRestHours, "the browser's first rest")
	assert.False(t, gate.Mail.Stopped)
}

// refusals_in_a_row: 4 stops after the fourth (nobody is rejected, the log and the status say 4); with a mailbox that
// passed before, it is asked before the fourth and the lane goes on; 10 stops after the tenth.
func TestMailRefusals_TheNumberInARowIsWhatIsSet(t *testing.T) {
	for _, n := range []int{3, 4, 10, 20} {
		t.Run(fmt.Sprintf("%d in a row", n), func(t *testing.T) {
			b := mailNumbersBed(t, func(m *domain.EmailValidationMicrosoftMailServer) { m.RefusalsInARow = n })
			refused := refusedFile(1, n+3)
			res := b.upload("refused", refused...)
			b.runRestarting(res.JobID, 3000, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
			gate := b.laneGate()
			require.True(t, gate.Mail.Stopped, "%s", b.log.text())
			text := fmt.Sprintf("%d refusals in a row: Microsoft may be refusing us", n)
			assert.Equal(t, text, gate.Mail.StopReason)
			assert.Contains(t, b.log.text(), text)
			assert.Zero(t, b.probe.askedFor(refused[n]), "nobody after the %dth is asked", n)
			assert.Equal(t, 1, b.probe.askedFor(refused[n-1]), "the %dth was", n)
			assert.Zero(t, b.job(res.JobID).Rejected, "nobody is rejected")
			status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
			require.NoError(t, err)
			assert.Equal(t, text, status.Validator.MicrosoftMailLane.Text)
			b.countersAddUp(res.JobID)
		})
	}
}

// The proof by a mailbox that passed before comes one before refusals_in_a_row: with 4, after the third dead one.
func TestMailRefusals_TheMailboxThatPassedBeforeIsAskedOneBeforeTheNumberInARow(t *testing.T) {
	for _, n := range []int{3, 4, 10} {
		t.Run(fmt.Sprintf("%d in a row", n), func(t *testing.T) {
			b := mailNumbersBed(t, func(m *domain.EmailValidationMicrosoftMailServer) { m.RefusalsInARow = n })
			good, dead := mailFile("mmsafe", "hotmail.com", 1, 20), refusedFile(1, 12)
			res := b.upload("proof", append(append([]string{}, good...), dead...)...)
			deadAskedWhenProven := -1
			// Nobody is rejected on one refusal (the first confirmation makes a second check after ask_again_hours, 12 by default), so the
			// job ends after the second round: the pass is a minute a step, as the other tests of the second round do.
			b.runRestarting(res.JobID, 3000, time.Minute, func() bool {
				require.False(t, b.laneGate().Mail.Stopped, "%s", b.log.text())
				if deadAskedWhenProven < 0 && b.probe.askedFor(good[19]) == 2 {
					deadAskedWhenProven = 0
					for _, email := range dead {
						deadAskedWhenProven += b.probe.askedFor(email)
					}
				}
				return b.job(res.JobID).State == domain.EmailValidationJobFinished
			})
			require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
			assert.Equal(t, 12, b.job(res.JobID).Rejected, "the dead ones are confirmed and rejected")
			assert.Equal(t, n-1, deadAskedWhenProven, "the mailbox that passed before was asked after %d dead ones: one before the %dth", n-1, n)
			b.countersAddUp(res.JobID)
		})
	}
}

// control_every: a good control is asked again after that many checks of the lane (default 50). 10 asks it after ten.
func TestMailControl_IsAskedAgainAfterTheNumberOfChecksThatIsSet(t *testing.T) {
	for _, c := range []struct {
		every, people, controls, waited int
	}{{10, 25, 3, 11}, {0, 60, 2, 51}, {200, 60, 1, 0}, {5, 60, 2, 51}} {
		t.Run(fmt.Sprintf("every %d", c.every), func(t *testing.T) {
			b := mailNumbersBed(t, func(m *domain.EmailValidationMicrosoftMailServer) { m.ControlEvery = c.every })
			res := b.upload("control", specialFile("mmspecial", 1, c.people)...)
			b.run(1500, 5*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
			require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
			controls := madeUpAsks(b)
			require.Len(t, controls, c.controls, "controls asked")
			if c.waited > 0 {
				seen := map[string]bool{}
				for _, a := range b.asked(nil) {
					if a.email == controls[1].email {
						break
					}
					if strings.HasPrefix(a.email, "mmspecial") {
						seen[a.email] = true
					}
				}
				assert.Len(t, seen, c.waited, "the person after the %d-th waited for the control", c.waited-1)
			}
			b.countersAddUp(res.JobID)
		})
	}
}

// A start by hand brings the second checks that wait longer than second_try_hours forward to it (12 hours by default).
func TestMailRests_AStartByHandBringsSecondChecksForwardToTheSecondTry(t *testing.T) {
	for _, c := range []struct {
		name  string
		set   domain.EmailValidationLaneRests
		hours int
	}{{"the default", domain.EmailValidationLaneRests{}, 12}, {"3 hours", domain.EmailValidationLaneRests{FirstHours: 12, LongestHours: 48, SecondTryHours: 3}, 3}} {
		t.Run(c.name, func(t *testing.T) {
			b := mailNumbersBed(t, func(m *domain.EmailValidationMicrosoftMailServer) {})
			silent := msSilent(1, 6)
			res := b.upload("by hand", silent...)
			b.untilMailStopped()
			now := b.clock.Now()
			require.NoError(t, b.repo.RestartLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, "owner", "Microsoft answers again", now, c.set))
			for _, at := range retryTimes(b, res.JobID, silent) {
				assert.Equal(t, now.Add(time.Duration(c.hours)*time.Hour).Unix(), at.Unix(), "the rest put them at 14 hours: brought forward to the second try")
			}
		})
	}
}

// The mailbox that passed before is refused too: the lane rests after the third dead one, and says 4 (the setting), not 6.
func TestMailRefusals_AProofThatIsRefusedRestsTheLaneAndSaysTheRealNumber(t *testing.T) {
	b := mailNumbersBed(t, func(m *domain.EmailValidationMicrosoftMailServer) { m.RefusalsInARow = 4 })
	good, dead := mailFile("mmsafe", "hotmail.com", 1, 1), refusedFile(1, 8)
	seen := 0
	b.probe.mu.Lock()
	b.probe.kind = func(email string) string {
		if email == good[0] {
			if seen++; seen > 1 {
				return "mmrefused"
			}
		}
		return ""
	}
	b.probe.mu.Unlock()
	res := b.upload("refused", append(append([]string{}, good...), dead...)...)
	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
	gate := b.laneGate()
	require.True(t, gate.Mail.Stopped, "%s", b.log.text())
	assert.Equal(t, "4 refusals in a row: Microsoft may be refusing us", gate.Mail.StopReason)
	assert.Contains(t, b.log.text(), "4 refusals in a row: Microsoft may be refusing us")
	assert.Zero(t, b.probe.askedFor(dead[3]), "the fourth person is not asked")
	assert.Zero(t, b.job(res.JobID).Rejected)
	b.countersAddUp(res.JobID)
}

// A lane that a version before this one stopped (it kept no rest) is shown with the first rest in force.
func TestMailRests_AStopThatKeptNoRestIsShownWithTheFirstRestInForce(t *testing.T) {
	for _, c := range []struct{ set, want int }{{0, 12}, {2, 2}, {30, 30}} {
		b := mailNumbersBed(t, func(m *domain.EmailValidationMicrosoftMailServer) { m.FirstRestHours = c.set })
		b.exec(`INSERT INTO email_validation_state (id) VALUES (1) ON CONFLICT (id) DO NOTHING`)
		b.exec(`UPDATE email_validation_state SET mail_stopped = TRUE, mail_stopped_at = $1, mail_rest_hours = 0, mail_rest_until = $2`, b.clock.Now(), b.clock.Now().Add(time.Hour))
		status, err := b.svc.Status(b.ctx, evWS)
		require.NoError(t, err)
		require.NotNil(t, status.MicrosoftMailLane)
		assert.Equal(t, c.want, status.MicrosoftMailLane.RestHours, "first_rest_hours %d", c.set)
	}
}

// ... and when its rest is over and it goes on, the next stop doubles from the first rest in force, not from 12.
func TestMailRests_AResumeOfAStopThatKeptNoRestStartsFromTheFirstRestInForce(t *testing.T) {
	b := mailNumbersBed(t, func(m *domain.EmailValidationMicrosoftMailServer) { m.FirstRestHours = 2 })
	b.exec(`INSERT INTO email_validation_state (id) VALUES (1) ON CONFLICT (id) DO NOTHING`)
	b.exec(`UPDATE email_validation_state SET mail_stopped = TRUE, mail_stopped_at = $1, mail_rest_hours = 0, mail_rest_until = $2`, b.clock.Now(), b.clock.Now().Add(time.Hour))
	resumed, err := b.repo.ResumeLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now().Add(time.Hour), b.mailSettings().MailRestsOf())
	require.NoError(t, err)
	require.True(t, resumed)
	assert.Equal(t, 2, b.laneGate().Mail.RestHours)
}

// ---- unconfirmed: what becomes of a person the mail server refused twice while nothing confirmed that it answers us honestly ----

// neverConfirmed runs a file of ten refused people (and no mailbox that passed before) until the import is over: the lane
// rests after every six, and each person is asked twice at most.
func neverConfirmed(t *testing.T, unconfirmed string) (*evBed, *domain.EmailValidationStageResult, []string) {
	t.Helper()
	b := mailNumbersBed(t, func(m *domain.EmailValidationMicrosoftMailServer) { m.Unconfirmed = unconfirmed })
	refused := refusedFile(1, 10)
	res := b.upload("ten", refused...)
	done := func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished }
	for cycle := 0; cycle < 8 && !done(); cycle++ {
		b.runRestarting(res.JobID, 5000, time.Minute, func() bool { return done() || b.laneGate().Mail.Stopped })
		if gate := b.laneGate(); gate.Mail.Stopped {
			b.clock.t = *gate.Mail.RestUntil
		}
	}
	require.True(t, done(), "the import ends: %+v\n%s", b.job(res.JobID).Counts(), b.log.text())
	return b, res, refused
}

func TestMailUnconfirmed_LeaveOutIsWhatItWasAndTheDefault(t *testing.T) {
	for _, set := range []string{"", "leave_out", "nonsense"} { // nonsense is stored anyway: it reads as leave_out
		t.Run("set "+set, func(t *testing.T) {
			b, res, refused := neverConfirmed(t, set)
			job := b.job(res.JobID)
			assert.Equal(t, map[string]int{domain.EmailValidationReasonInDoubt: 10}, job.RejectReasons)
			assert.Zero(t, job.NotChecked+job.PassedSafe+job.PassedRisky)
			assert.Empty(t, b.importer.emails(), "nobody joins a list")
			for _, email := range refused {
				assert.LessOrEqual(t, b.probe.askedFor(email), 2, email)
			}
			b.countersAddUp(res.JobID)
		})
	}
}

// add_unchecked: the same people pass with result not_checked and its reason, in the job's counters of people without a
// check, and join the lists as any person added without a check; nobody is rejected as in_doubt or as invalid.
func TestMailUnconfirmed_AddUncheckedPassesThemWithoutACheck(t *testing.T) {
	b, res, refused := neverConfirmed(t, domain.EmailValidationUnconfirmedAddUnchecked)
	job := b.job(res.JobID)
	assert.Equal(t, 10, job.NotChecked, "added without a check")
	assert.Empty(t, job.RejectReasons, "nobody is rejected: not in doubt, not invalid")
	assert.Zero(t, job.Rejected)
	assert.Zero(t, job.PassedSafe+job.PassedRisky, "and none of them is called checked")
	for _, email := range refused {
		d := b.detail(res.JobID, email)
		assert.Equal(t, domain.EmailValidationResultNotChecked, d.Result, email)
		assert.Equal(t, domain.EmailValidationReasonNotChecked, d.Reason, email)
		assert.LessOrEqual(t, b.probe.askedFor(email), 2, "asked twice at most: %s", email)
		assert.Equal(t, 2, d.Attempts, email)
		row := b.rowState(res.JobID, email)
		assert.Contains(t, row.Reason, "added without a check", email)
	}
	assert.ElementsMatch(t, refused, b.importer.emails(), "they join the lists, as any person added without a check")
	b.countersAddUp(res.JobID)
}

// A person who gets no answer at all is not touched by the setting: the group's unknown policy decides, as before.
func TestMailUnconfirmed_APersonWithNoAnswerIsLeftToTheUnknownPolicy(t *testing.T) {
	for _, policy := range []string{domain.EmailValidationUnknownRejectAfterRetry, domain.EmailValidationUnknownNotChecked} {
		t.Run(policy, func(t *testing.T) {
			b := mailNumbersBed(t, func(m *domain.EmailValidationMicrosoftMailServer) {
				m.Unconfirmed = domain.EmailValidationUnconfirmedAddUnchecked
			})
			b.mailSettings().Groups[domain.EmailValidationGroupMicrosoft].UnknownPolicy = policy
			res := b.upload("no answer", "msnoanswer1@hotmail.com", "mmsafe1@hotmail.com")
			b.run(60, time.Hour, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
			require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
			job := b.job(res.JobID)
			if policy == domain.EmailValidationUnknownNotChecked {
				assert.Equal(t, 1, job.NotChecked)
				assert.Zero(t, job.Rejected)
			} else {
				assert.Equal(t, map[string]int{domain.EmailValidationReasonNoAnswer: 1}, job.RejectReasons, "rejected as no answer, not added")
				assert.Zero(t, job.NotChecked)
			}
			b.countersAddUp(res.JobID)
		})
	}
}

// People added without a check this way are mixed in like any other: while people who need a check wait, they join at the
// pace of the checked ones and show as "ready" until then (the job's ready_unchecked), never all at once.
func TestMailUnconfirmed_AddedPeopleAreMixedInWithTheCheckedOnes(t *testing.T) {
	settings := evMailSettings(true, true, 4)
	settings.MicrosoftMailServer.Unconfirmed = domain.EmailValidationUnconfirmedAddUnchecked
	hour := 3600
	settings.Groups[domain.EmailValidationGroupGmail] = &domain.EmailValidationGroupSettings{SecondsBetweenChecks: &hour} // one an hour
	b := newEvBed(t, "UTC", settings)
	require.NoError(t, b.repo.RecordCanary(b.ctx, evWS, b.clock.Now(), true))
	refused, gmail := refusedFile(1, 10), mailFile("safe", "gmail.com", 1, 200)
	res := b.upload("mixed", append(append([]string{}, refused...), gmail...)...)
	seen := false
	for i := 0; i < 20000 && b.job(res.JobID).State != domain.EmailValidationJobFinished; i++ {
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		if gate := b.laneGate(); gate.Mail.Stopped {
			b.clock.t = *gate.Mail.RestUntil
		}
		job := b.job(res.JobID)
		if job.NotChecked == 10 && job.Waiting+job.Retry > 0 && !seen {
			seen = true
			joined := 0
			for _, email := range b.importer.emails() {
				if slices.Contains(refused, email) {
					joined++
				}
			}
			assert.Equal(t, 10, joined+job.ReadyUnchecked, "every unconfirmed person is either in a list or ready: %+v", job.Counts())
			assert.Less(t, joined, 10, "the checked people who still wait hold back the rest, as for any person without a check")
			assert.Positive(t, job.ReadyUnchecked)
		}
		b.clock.Advance(15 * time.Minute)
	}
	require.True(t, seen, "the unconfirmed people were added while Gmail was still being checked")
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
	for _, email := range refused {
		assert.Contains(t, b.importer.emails(), email)
	}
	b.countersAddUp(res.JobID)
}

// The mailbox that proves the lane at the end of an import is an outlook.com one that passed by the special answer: that
// answer is read only while the made-up control is fresh, so with control_every 10 and 14 checks since it, the control is
// asked before the mailbox; with the default 50 it is still fresh and the mailbox is asked at once.
func TestMailControl_TheProofAtTheEndOfAnImportAsksTheControlFirstWhenItIsStaleBySetting(t *testing.T) {
	for _, c := range []struct {
		every         int
		before, after int
	}{{0, 1, 1}, {10, 2, 3}} {
		t.Run(fmt.Sprintf("every %d", c.every), func(t *testing.T) {
			b := mailNumbersBed(t, func(m *domain.EmailValidationMicrosoftMailServer) { m.ControlEvery = c.every })
			special := b.upload("special", specialFile("mmspecial", 1, 12)...)
			b.run(400, 5*time.Second, func() bool { return b.job(special.JobID).State == domain.EmailValidationJobFinished })
			require.Equal(t, domain.EmailValidationJobFinished, b.job(special.JobID).State, "%s", b.log.text())
			require.Len(t, madeUpAsks(b), c.before, "at the first need, and after ten of them with control_every 10")
			for i := 0; i < 12; i++ { // twelve more checks of the lane (people of hotmail.com, say) since the control
				b.exec(`INSERT INTO email_validation_lane_checks (lane, lane_window, at, answered) VALUES ('ms_mail', 'a', $1, TRUE)`, b.clock.Now())
			}
			refused := refusedFile(1, 2)
			res := b.upload("end", refused...)
			// Nobody is rejected on one refusal: the mailbox asked again confirms them once, and each is a second check (ms_invalid_once).
			b.untilOnce(res.JobID, refused, 400, 20*time.Second)
			assert.Zero(t, b.job(res.JobID).Rejected, "confirmed once by the mailbox asked again: nobody is rejected on one refusal")
			assert.Len(t, madeUpAsks(b), c.after, "controls asked: a stale one is asked before the mailbox")
		})
	}
}

// ask_again_hours: a person whose first refusal was confirmed is asked once more that long after (default 12). A change acts on
// the next confirmation: the people who already wait keep their time.
func TestMailAskAgain_TheSecondAskComesAfterTheHoursThatAreSet(t *testing.T) {
	for _, c := range []struct {
		name  string
		set   int
		hours int
	}{{"nothing set", 0, 12}, {"stored 2 reads as 12", 2, 12}, {"stored 1 reads as 12", 1, 12}, {"13", 13, 13}, {"30", 30, 30}, {"stored 100 reads as 12", 100, 12}, {"stored -1 reads as 12", -1, 12}} {
		t.Run(c.name, func(t *testing.T) {
			b := mailNumbersBed(t, func(m *domain.EmailValidationMicrosoftMailServer) { m.AskAgainHours = c.set })
			dead, good := refusedFile(1, 2), mailFile("mmsafe", "hotmail.com", 1, 6)
			res := b.upload("dead", append(append([]string{}, dead...), good...)...)
			b.run(400, 20*time.Second, func() bool { return b.probe.askedFor(good[0]) >= 1 })
			b.run(2, 20*time.Second, nil)
			for _, email := range dead {
				d := b.detail(res.JobID, email)
				require.Equal(t, domain.EmailValidationReasonMSInvalidOnce, d.Reason, "%s\n%s", email, b.log.text())
				require.NotNil(t, d.RetryAt, email)
				assert.WithinDuration(t, b.clock.Now().Add(time.Duration(c.hours)*time.Hour), *d.RetryAt, 10*time.Minute, "asked again after %d hours: %s", c.hours, email)
			}
		})
	}
}

func TestMailAskAgain_AChangeActsOnTheNextConfirmationAndThoseWhoWaitKeepTheirTime(t *testing.T) {
	b := mailNumbersBed(t, func(m *domain.EmailValidationMicrosoftMailServer) { m.AskAgainHours = 13 })
	first, good := refusedFile(1, 2), mailFile("mmsafe", "hotmail.com", 1, 6)
	res := b.upload("first", append(append([]string{}, first...), good...)...)
	b.run(400, 20*time.Second, func() bool { return b.probe.askedFor(good[0]) >= 1 })
	b.run(2, 20*time.Second, nil)
	var kept [2]time.Time
	for i, email := range first {
		d := b.detail(res.JobID, email)
		require.Equal(t, domain.EmailValidationReasonMSInvalidOnce, d.Reason, "%s\n%s", email, b.log.text())
		require.NotNil(t, d.RetryAt)
		kept[i] = *d.RetryAt
		assert.WithinDuration(t, b.clock.Now().Add(13*time.Hour), *d.RetryAt, 10*time.Minute)
	}

	b.mailSettings().MicrosoftMailServer.AskAgainHours = 30
	b.run(5, 20*time.Second, nil)
	for i, email := range first {
		assert.True(t, kept[i].Equal(*b.detail(res.JobID, email).RetryAt), "the people who already wait keep their time: %s", email)
	}

	second := refusedFile(11, 2)
	res2 := b.upload("second", append(append([]string{}, second...), mailFile("mmsafe", "hotmail.com", 11, 6)...)...)
	b.run(400, 20*time.Second, func() bool { return b.probe.askedFor(mailFile("mmsafe", "hotmail.com", 11, 1)[0]) >= 1 })
	b.run(2, 20*time.Second, nil)
	for _, email := range second {
		d := b.detail(res2.JobID, email)
		require.Equal(t, domain.EmailValidationReasonMSInvalidOnce, d.Reason, "%s\n%s", email, b.log.text())
		assert.WithinDuration(t, b.clock.Now().Add(30*time.Hour), *d.RetryAt, 10*time.Minute, "the next confirmation takes the new number: %s", email)
	}
}

// The control at hotmail.com is fresh for control_every checks too (10 here, not 50), and the lane that three made-up addresses
// there stopped rests first_rest_hours (2 here, not 12): every stop takes the rests in force, the control at hotmail.com included.
func TestHotmailControl_FollowsControlEveryAndTheRestsOfTheSettings(t *testing.T) {
	settings := evMailSettings(true, true, 4)
	settings.MicrosoftMailServer.ControlEvery, settings.MicrosoftMailServer.FirstRestHours = 10, 2
	b := newEvBedBare(t, "UTC", settings)
	require.NoError(t, b.repo.RecordCanary(b.ctx, evWS, b.clock.Now(), true))
	first := b.upload("good", mailFile("mmsafe", "hotmail.com", 1, 3)...)
	b.run(100, 20*time.Second, func() bool { return b.job(first.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(first.JobID).State, "%s", b.log.text())
	require.True(t, b.hotmailGate().Fresh(b.mailSettings(), b.clock.Now()))
	require.NotNil(t, b.hotmailGate().ChecksSince)
	room := 10 - *b.hotmailGate().ChecksSince

	b.setMadeUpHotmail("safe")
	b.probe.mu.Lock()
	b.probe.kind = func(asked string) string {
		if strings.HasPrefix(asked, "mmrefused") {
			return "mmsafe"
		}
		return ""
	}
	b.probe.mu.Unlock()
	dead := refusedFile(1, 40)
	res := b.upload("dead", dead...)
	b.run(900, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
	gate := b.laneGate()
	require.True(t, gate.Mail.Stopped, "the lane stopped\n%s", b.log.text())
	assert.Equal(t, domain.EmailValidationMailStopHotmailAccepts, gate.Mail.StopReason)
	assert.Equal(t, 2, gate.Mail.RestHours, "it rests the first rest in force, not 12")
	require.NotNil(t, gate.Mail.RestUntil)
	assert.WithinDuration(t, b.clock.Now().Add(2*time.Hour), *gate.Mail.RestUntil, 5*time.Minute)
	passed := b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND state IN ('passed', 'approved')`, res.JobID)
	assert.Equal(t, room, passed, "exactly the checks the control was fresh for under control_every: 10 of the lane since it was asked")
}

// A start by hand takes the rests of the settings for the mail-server lane (second_try_hours 3), and the browser's own for the
// browser lane (12), whoever asks: through the service, as an owner does.
func TestMailRests_AStartByHandThroughTheServiceGivesEachLaneItsOwnRests(t *testing.T) {
	t.Run("the mail-server lane", func(t *testing.T) {
		b := mailNumbersBed(t, func(m *domain.EmailValidationMicrosoftMailServer) { m.SecondTryHours = 3 })
		silent := msSilent(1, 6)
		res := b.upload("by hand", silent...)
		b.untilMailStopped()
		now := b.clock.Now()
		require.NoError(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "Microsoft answers again", domain.EmailValidationLaneMicrosoftMail, 0))
		for _, at := range retryTimes(b, res.JobID, silent) {
			assert.Equal(t, now.Add(3*time.Hour).Unix(), at.Unix(), "brought forward to the second try of the settings")
		}
	})
	t.Run("the browser lane keeps its own", func(t *testing.T) {
		settings := evMailSettings(true, false, 4)
		settings.MicrosoftMailServer.SecondTryHours = 3
		b := newEvBed(t, "UTC", settings)
		require.NoError(t, b.repo.RecordCanary(b.ctx, evWS, b.clock.Now(), true))
		people := mailFile("msnoanswer", "live.com", 1, 6)
		res := b.upload("browser", people...)
		b.run(400, 31*time.Second, func() bool { return b.laneGate().WebStopped })
		require.True(t, b.laneGate().WebStopped, "%s", b.log.text())
		now := b.clock.Now()
		require.NoError(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "the browser answers again", domain.EmailValidationLaneWeb, 0))
		for _, at := range retryTimes(b, res.JobID, people) {
			assert.Equal(t, now.Add(12*time.Hour).Unix(), at.Unix(), "the browser's second try is 12 hours, whatever the mail server's setting")
		}
	})
}

// With several checker servers the slot's number goes up to 16: the estimate, the seconds per probe (a whole number of
// seconds, never 0) and the slot itself follow the number, and the mail server's pace is capped by it.
func TestMailLanePerMinute_UpToSixteenTheEstimateAndTheSlotFollow(t *testing.T) {
	for _, c := range []struct {
		lane, mailChecks int
		took             time.Duration
		seconds          int
	}{
		{16, 16, 150 * time.Second, 3}, // 60/16 = 3.75: 3 whole seconds
		{7, 16, 40 * time.Minute / 7, 8},
		{16, 4, 10 * time.Minute, 3}, // the way's own 4 is its pace, the slot's 16 only the room; the seconds are the slot's
		{8, 16, 5 * time.Minute, 7},
	} {
		t.Run(fmt.Sprintf("slot %d, mail server %d", c.lane, c.mailChecks), func(t *testing.T) {
			settings := evMailSettings(true, true, c.mailChecks)
			settings.MailLanePerMinute = c.lane
			b := newEvBed(t, "UTC", settings)
			res := b.upload("eta", mailFile("mmsafe", "hotmail.com", 1, 40)...)
			status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
			require.NoError(t, err)
			require.NotNil(t, status.Job.ETA)
			require.NotNil(t, status.Job.ETA.FinishAt)
			assert.Equal(t, c.took, status.Job.ETA.FinishAt.Sub(*status.Job.ETA.NextStartAt))
			assert.Equal(t, c.seconds, status.Job.ETA.SecondsPerProbe)
			assert.Positive(t, status.Job.ETA.SecondsPerProbe, "never 0")
			assert.Equal(t, min(c.lane, c.mailChecks), status.Job.ETA.PacePerGroup[domain.EmailValidationGroupMicrosoft])
		})
	}
}

// The slot really gives 8 starts in a minute and not 9 to the checks of everybody together, and 16 to the mail server's way.
func TestMailLanePerMinute_UpToSixteenTheSlotActs(t *testing.T) {
	// A person can no longer use the gate's burst: at 16 a minute each start is 3.75 s after the one before, which the bed's passes (a second and a check of a
	// second) make 4 s, so 15 in the busiest minute; the 16th of the old count was the second start of the opening pair. At 8 it is still 8.
	for _, c := range []struct{ lane, most int }{{8, 8}, {16, 15}} {
		t.Run(fmt.Sprintf("%d", c.lane), func(t *testing.T) {
			settings := fastProviders(evMailSettings(true, false, 16))
			for _, g := range []string{domain.EmailValidationGroupGmail, domain.EmailValidationGroupApple, domain.EmailValidationGroupOther} {
				settings.Groups[g].PacePerMinute = 16
			}
			settings.MailLanePerMinute = c.lane
			b := newEvBed(t, "UTC", settings)
			b.upload("slot", append(threeProviders(40), mailFile("mmsafe", "hotmail.com", 1, 40)...)...)
			b.run(400, time.Second, nil)
			starts := slotStarts(b)
			require.NotEmpty(t, starts)
			assert.Equal(t, c.most, mostInAMinute(starts), "starts in the busiest minute")
		})
	}
}
