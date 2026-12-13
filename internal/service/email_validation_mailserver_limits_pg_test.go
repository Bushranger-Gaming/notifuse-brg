package service_test

// The limits of the made-up control at hotmail.com and of what it makes the lane read. Real PostgreSQL, the real worker with a restart before every
// pass (and without), a local checker. Never Microsoft.
//
//   - The control that stays silent or unknown ends as the one that accepts every address does: the first time its silence stops the lane the
//     lane is marked as rested for it; after that rest the same number of silent answers, or the accepted ones in a row, begin the reading
//     "Microsoft accepts every address at hotmail.com" instead of a stop.
//   - That reading passes at most 50 people a day; a person beyond that is not decided and the lane rests as the first time.

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The made-up address at hotmail.com is never answered (an unknown with no text), the real ones are "safe", and people at outlook.com wait behind
// them: one rest, and then everybody is decided, the people at hotmail.com as risky (accepts_all), the ones at outlook.com as they are.
func TestMailHotmailControlSilent_OneRestAndThenEverybodyIsDecided(t *testing.T) {
	eachWorker(t, func(t *testing.T, restart bool) {
		b := hotmailBed(t)
		b.setMadeUpHotmail("unknown")
		hotmail, behind := mailFile("mmsafe", "hotmail.com", 1, 6), append(specialFile("mmspecial", 1, 4), specialFile("mmsafe", 1, 4)...)
		res := b.upload("silent", append(append([]string{}, hotmail...), behind...)...)

		// Six answers that said nothing stop the lane, once, and mark it as rested for this control.
		b.untilRested(restart, res.JobID)
		gate := b.laneGate()
		assert.Equal(t, domain.EmailValidationLaneWindowA, gate.Mail.StoppedWindow)
		assert.Empty(t, gate.Mail.StopReason, "a count of silent checks")
		assert.Equal(t, 12, gate.Mail.RestHours)
		assert.True(t, b.hotmailGate().Rested, "the lane rested for this control")
		assert.False(t, b.hotmailGate().Unreliable(b.mailSettings(), b.clock.Now()))
		assert.Len(t, hotmailControls(b), 6)
		assert.Equal(t, 1, b.mailStops())
		for _, email := range hotmail {
			d := b.detail(res.JobID, email)
			assert.Equal(t, domain.EmailValidationRowWaiting, d.State, "nobody is decided before: %s", email)
			assert.Zero(t, d.Attempts, email)
		}
		assert.Zero(t, b.probe.askedFor(behind[0]), "the people at outlook.com wait behind")

		// After the rest as many silent answers begin the reading, not a second stop.
		began := false
		b.each(restart, res.JobID, 1500, 20*time.Second, func() bool {
			if g := b.hotmailGate(); !began && g.Unreliable(b.mailSettings(), b.clock.Now()) {
				began = true
				assert.Len(t, hotmailControls(b), 12, "as many as made it stop before")
				assert.False(t, b.laneGate().Mail.Stopped, "no second stop")
				assert.Zero(t, g.Failed, "counted from the start again")
				status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
				require.NoError(t, err)
				require.NotNil(t, status.Validator.HotmailAnswer, "the status says so")
				assert.Contains(t, status.Validator.HotmailAnswer.Text, "0 of the 50 people a day")
			}
			return b.job(res.JobID).State == domain.EmailValidationJobFinished
		})
		require.True(t, began, "%s", b.log.text())
		require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
		assert.Equal(t, 1, b.mailStops(), "one stop, one rest: never a second\n%s", b.log.text())
		for _, email := range hotmail {
			d := b.detail(res.JobID, email)
			assert.Equal(t, domain.EmailValidationRowPassed, d.State, email)
			assert.Equal(t, domain.EmailValidationResultRisky, d.Result, email)
			assert.Equal(t, domain.EmailValidationReasonAcceptsAll, d.Reason, email)
		}
		for _, email := range behind {
			d := b.detail(res.JobID, email)
			assert.Equal(t, domain.EmailValidationRowPassed, d.State, "the people at outlook.com were asked: %s", email)
			assert.Equal(t, domain.EmailValidationResultSafe, d.Result, email)
		}
		assert.Equal(t, len(behind), b.job(res.JobID).PassedSafe)
		assert.Equal(t, len(hotmail), b.job(res.JobID).PassedRisky)
		assert.Zero(t, b.job(res.JobID).Rejected)
		assert.True(t, b.hotmailGate().Rested, "no control was good in between")
	})
}

// The two ways a control goes bad are one: silent first and accepted after the rest, or accepted first and silent after it.
func TestMailHotmailControlSilent_SilentAndAcceptedCountTheSameAfterTheRest(t *testing.T) {
	for name, modes := range map[string][2]string{
		"silent, then accepted": {"unknown", "safe"},
		"accepted, then silent": {"safe", "unknown"},
		"silent, then risky":    {"unknown", "risky"},
	} {
		t.Run(name, func(t *testing.T) {
			eachWorker(t, func(t *testing.T, restart bool) {
				b := hotmailBed(t)
				b.setMadeUpHotmail(modes[0])
				res := b.upload("both ways", mailFile("mmsafe", "hotmail.com", 1, 4)...)
				b.untilRested(restart, res.JobID)
				require.True(t, b.hotmailGate().Rested, "%s", b.log.text())
				require.Equal(t, 1, b.mailStops())
				first := len(hotmailControls(b))

				b.setMadeUpHotmail(modes[1])
				b.each(restart, res.JobID, 1500, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
				require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
				assert.Equal(t, 1, b.mailStops(), "the reading began instead of a second stop\n%s", b.log.text())
				assert.Equal(t, 4, b.job(res.JobID).PassedRisky)
				assert.Equal(t, domain.EmailValidationReasonAcceptsAll, b.detail(res.JobID, "mmsafe1@hotmail.com").Reason)
				if modes[1] == "unknown" {
					assert.Equal(t, 6, len(hotmailControls(b))-first, "as many silent answers as made it stop before")
				} else {
					assert.Equal(t, 3, len(hotmailControls(b))-first, "three that were accepted in a row")
				}
			})
		})
	}
}

// days is how many people the reading passed, by the day they were decided.
func (b *evBed) acceptsAllByDay() map[string]int {
	b.t.Helper()
	rows, err := b.db.Query(`SELECT to_char(checked_at, 'YYYY-MM-DD'), COUNT(*) FROM email_validation_rows WHERE reason_code = $1 GROUP BY 1 ORDER BY 1`, domain.EmailValidationReasonAcceptsAll)
	require.NoError(b.t, err)
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var day string
		var n int
		require.NoError(b.t, rows.Scan(&day, &n))
		out[day] = n
	}
	require.NoError(b.t, rows.Err())
	return out
}

// 120 people at hotmail.com while Microsoft accepts everything: the lane rests once for the control, then the reading passes 50 people on the
// first day, the lane rests as the first time, 50 on the next day and the last 20 on the third, and the import ends. The count is on the gate's
// row, so a restart of the worker before every pass changes nothing. A person beyond the limit is not decided, keeps her try and her place.
func TestMailAcceptsAll_NoMoreThan50APassADay(t *testing.T) {
	eachWorker(t, func(t *testing.T, restart bool) {
		b := hotmailBed(t)
		b.acceptsEverything()
		people := mailFile("mmsafe", "hotmail.com", 1, 120)
		res := b.upload("accepts all", people...)
		done := func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished }

		stops := 0
		for cycle := 0; cycle < 12 && !done(); cycle++ {
			b.each(restart, res.JobID, 3000, 20*time.Second, func() bool { return done() || b.laneGate().Mail.Stopped })
			gate := b.laneGate()
			if !gate.Mail.Stopped {
				break
			}
			stops++
			assert.Equal(t, domain.EmailValidationMailStopHotmailAccepts, gate.Mail.StopReason, "the same reason each time")
			day := b.clock.Now().UTC().Format("2006-01-02")
			passed := gate.AcceptsAllPassedOn(day)
			byDay := b.acceptsAllByDay()
			for d, n := range byDay {
				assert.LessOrEqual(t, n, 50, "at most 50 a day, %s: %v", d, byDay)
			}
			if passed >= 50 {
				// The limit stopped it: the next person is not decided, she keeps her try and her place.
				assert.Equal(t, 50, passed)
				assert.Equal(t, 50, byDay[day], "the count on the gate is the people decided that day")
				next := people[len(people)-1]
				for _, email := range people {
					if b.detail(res.JobID, email).State == domain.EmailValidationRowWaiting {
						next = email
						break
					}
				}
				d := b.detail(res.JobID, next)
				assert.Equal(t, domain.EmailValidationRowWaiting, d.State, next)
				assert.Zero(t, d.Attempts, "keeps her try: %s", next)
			}
			b.clock.t = gate.Mail.RestUntil.Add(time.Minute)
		}
		require.True(t, done(), "the import ends: %+v\n%s", b.job(res.JobID).Counts(), b.log.text())
		byDay := b.acceptsAllByDay()
		assert.Equal(t, map[string]int{"2026-12-12": 50, "2026-12-13": 50, "2026-12-14": 20}, byDay, "50 the first day, the rest on the next days\n%s", b.log.text())
		job := b.job(res.JobID)
		assert.Equal(t, 120, job.PassedRisky)
		assert.Zero(t, job.Rejected)
		for _, email := range people {
			d := b.detail(res.JobID, email)
			assert.Equal(t, domain.EmailValidationRowPassed, d.State, email)
			assert.Equal(t, 1, d.Attempts, "one try each: the person beyond the limit lost none: %s", email)
		}
		assert.GreaterOrEqual(t, stops, 3, "the control, then the day's limit twice or more")
		// One warning each time the reading begins, with how many were passed that day; the log has no address.
		lines := 0
		for _, line := range strings.Split(b.log.text(), "\n") {
			if strings.HasPrefix(line, "warn ") && strings.Contains(line, " people a day are passed so, ") {
				lines++
				assert.Regexp(t, `\d+ today`, line)
			}
		}
		assert.GreaterOrEqual(t, lines, 3, "%s", b.log.text())
		assert.Contains(t, b.log.text(), "50 people were passed today by the reading that accepts every address")
		assert.NotContains(t, b.log.text(), "mmsafe")
		b.countersAddUp(res.JobID)
	})
}

// The status says how many were passed today, and the number is on the gate's row, so a new worker says the same.
func TestMailAcceptsAll_TheStatusSaysHowManyWerePassedToday(t *testing.T) {
	b := hotmailBed(t)
	first := b.intoHotmailReading(false)
	b.each(false, first, 100, 20*time.Second, func() bool { return b.job(first).State == domain.EmailValidationJobFinished })
	require.Equal(t, 1, b.laneGate().AcceptsAllPassed)
	b.restart()
	status, err := b.svc.GetJob(b.ctx, evWS, first)
	require.NoError(t, err)
	require.NotNil(t, status.Validator.HotmailAnswer)
	assert.Equal(t, domain.EmailValidationHotmailTextUnconfirmedWith(1), status.Validator.HotmailAnswer.Text)
	assert.Contains(t, status.Validator.HotmailAnswer.Text, "1 of the 50 people a day")
	// Another day: the count is of that day only.
	b.clock.Advance(24 * time.Hour)
	assert.Equal(t, 0, b.laneGate().AcceptsAllPassedOn(b.clock.Now().UTC().Format("2006-01-02")))
}

// Microsoft is honest again in between: the control is refused, the people pass as safe, and the limit does not matter (it counts only the
// people the reading passes).
func TestMailAcceptsAll_HonestAgainInBetweenTheLimitDoesNotMatter(t *testing.T) {
	eachWorker(t, func(t *testing.T, restart bool) {
		b := hotmailBed(t)
		first := b.intoHotmailReading(restart)
		b.each(restart, first, 100, 20*time.Second, func() bool { return b.job(first).State == domain.EmailValidationJobFinished })
		require.Equal(t, 1, b.laneGate().AcceptsAllPassed)

		b.setMadeUpHotmail("refused")
		b.probe.mu.Lock()
		b.probe.kind = nil
		b.probe.mu.Unlock()
		b.clock.Advance(13 * time.Hour) // the reading has run out: the control is asked again and is refused
		people := mailFile("mmsafe", "hotmail.com", 101, 80)
		res := b.upload("honest", people...)
		b.each(restart, res.JobID, 600, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
		assert.Equal(t, 80, b.job(res.JobID).PassedSafe, "all of them, 80 is more than the 50 a day: they are no reading of accepts all")
		assert.Equal(t, 1, b.mailStops(), "no stop for the limit")
		assert.Equal(t, 1, b.laneGate().AcceptsAllPassed, "nobody was counted")
		assert.False(t, b.hotmailGate().Rested)
	})
}

// With the day's limit used, the lane is stopped as the first time: the reason, the log line and the rest are those of a control that
// is bad, and the rest follows the usual 12, 24, 48 hours.
func TestMailAcceptsAll_TheLimitRestsAsTheFirstTime(t *testing.T) {
	b := hotmailBed(t)
	first := b.intoHotmailReading(false)
	b.each(false, first, 100, 20*time.Second, func() bool { return b.job(first).State == domain.EmailValidationJobFinished })
	b.exec(`UPDATE email_validation_state SET mail_accepts_all_day = $1::date, mail_accepts_all_passed = 50`, b.clock.Now().UTC().Format("2006-01-02"))
	res := b.upload("one more", "mmsafe2@hotmail.com")
	b.each(false, res.JobID, 100, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
	gate := b.laneGate()
	require.True(t, gate.Mail.Stopped, "%s", b.log.text())
	assert.Equal(t, domain.EmailValidationMailStopHotmailAccepts, gate.Mail.StopReason)
	assert.Equal(t, 24, gate.Mail.RestHours, "the usual rests: it stopped again before 30 checks of the lane were made since the last rest, so twice that one")
	d := b.detail(res.JobID, "mmsafe2@hotmail.com")
	assert.Equal(t, domain.EmailValidationRowWaiting, d.State)
	assert.Zero(t, d.Attempts)
	assert.Equal(t, 50, gate.AcceptsAllPassed, "not counted")
	assert.Contains(t, b.log.text(), fmt.Sprintf("%d people were passed today by the reading that accepts every address", 50))
	assert.Equal(t, 2, b.mailStops())
}
