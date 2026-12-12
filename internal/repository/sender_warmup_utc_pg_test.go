package repository

// Real-PostgreSQL checks of the sending day being the UTC day (the reset is sending_day_reset_utc):
// what is sent and what bounces around 00:00Z, nothing happening at 14:00Z, a reset at 06:30, a
// change of the reset during a stopped day, the order at the reset (judge, then the new limit,
// then the release) in one transaction, two workers at the reset, and the half-used rule against
// the sliding 24-hour cap.

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
)

// judgements is the days the log holds a judgement of, for one domain.
func (r *warmupRig) judgements(name string) []string {
	r.t.Helper()
	entries, err := r.logEntries()
	require.NoError(r.t, err)
	var days []string
	for _, entry := range entries {
		if entry.Domain == name && entry.Kind == domain.SenderLogKindJudgement {
			days = append(days, domain.DayKey(entry.Day))
		}
	}
	return days
}

// spread writes n messages of the domain, evenly from `from` up to `to`.
func (r *warmupRig) spread(name string, n int, from, to time.Time) {
	r.t.Helper()
	step := to.Sub(from) / time.Duration(n)
	for i := 0; i < n; i++ {
		r.insert(message{from: "news@" + name, sentAt: from.Add(time.Duration(i) * step)})
	}
}

// putAt writes n messages sent at one moment, the first `bounced` of them bounced at bounceAt.
func (r *warmupRig) putAt(name string, n, bounced int, sentAt, bounceAt time.Time) {
	r.t.Helper()
	for i := 0; i < n; i++ {
		m := message{from: "news@" + name, sentAt: sentAt}
		if i < bounced {
			bounce := bounceAt
			m.bouncedAt = &bounce
		}
		r.insert(m)
	}
}

// dec is a moment of December 2026, UTC.
func dec(day, hour, minute, second int) time.Time {
	return time.Date(2026, 12, day, hour, minute, second, 0, time.UTC)
}

func judgementOutcome(t *testing.T, rig *warmupRig, name, day string) string {
	t.Helper()
	entries, err := rig.logEntries()
	require.NoError(t, err)
	for _, entry := range entries {
		if entry.Domain == name && entry.Kind == domain.SenderLogKindJudgement && domain.DayKey(entry.Day) == day {
			return entry.Outcome
		}
	}
	t.Fatalf("no judgement of %s on %s", name, day)
	return ""
}

// An email at 23:59:59Z that bounces at 00:00:05Z counts for the old day and cannot stop the new
// one; an email at 00:00:00Z belongs to the new day.
func TestWarmEmailsAndBouncesAroundTheUTCReset(t *testing.T) {
	name := "mail.example.com"

	t.Run("a bounce after the reset is the old day's: it cuts the old day and never stops the new one", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp(name, warmingFromMessageHistory(5))
		// Sent one second before the reset, 6 of 100 bounced five seconds after it.
		rig.putAt(name, 100, 6, dec(11, 23, 59, 59), dec(12, 0, 0, 5))
		// Sent one second after the reset, clean.
		rig.putAt(name, 100, 0, dec(12, 0, 0, 1), dec(12, 0, 0, 1))

		rig.run(dec(12, 0, 10, 0))

		record := rig.record(name)
		assert.Equal(t, domain.SenderDomainStateActive, record.State, "the old day's bounce does not stop the new day")
		require.NotNil(t, record.WarmupDay)
		assert.Equal(t, 6, *record.WarmupDay)
		assert.Equal(t, 916, record.EffectiveDailyCap(), "the old day was bad: 1221 cut 25%")
		assert.Zero(t, stopChanges(rig, service.SenderWarmupEventStopped))
	})

	t.Run("an email at 00:00:00Z and its bounce are the new day's: they stop the new day, not the old one", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp(name, warmingFromMessageHistory(5))
		rig.spread(name, 800, dec(11, 8, 0, 0), dec(11, 20, 0, 0)) // a clean, used old day
		rig.putAt(name, 100, 6, dec(12, 0, 0, 0), dec(12, 0, 0, 5))

		rig.run(dec(12, 0, 10, 0))

		record := rig.record(name)
		assert.Equal(t, domain.SenderDomainStateHeldGate, record.State, "6 of 100 sent today bounced")
		assert.Equal(t, 6, *record.WarmupDay, "the old day was clean and grew")
		assert.Equal(t, 1404, record.EffectiveDailyCap())
	})
}

// 14:00Z is midnight in another time zone and nothing turns there: the stop holds, the day
// stands, and no judgement is made.
func TestWarmNothingHappensAt1400Z(t *testing.T) {
	name := "mail.example.com"
	rig := newWarmupRig(t)
	rig.setUp(name, warmingFromMessageHistory(5))
	rig.spread(name, 700, dec(11, 8, 0, 0), dec(11, 20, 0, 0))
	rig.run(dec(12, 0, 20, 0))
	require.Equal(t, []string{"2026-12-12"}, rig.judgements(name))
	rig.sends(name, 100, 6, dec(12, 9, 0, 0))
	rig.run(dec(12, 10, 0, 0))
	require.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name))
	before := *rig.record(name).WarmupDay

	for _, moment := range []time.Time{dec(12, 13, 59, 59), dec(12, 14, 0, 0), dec(12, 14, 0, 1), dec(12, 14, 20, 0)} {
		rig.run(moment)
		assert.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name), moment.String())
		assert.Equal(t, before, *rig.record(name).WarmupDay, moment.String())
	}
	assert.Equal(t, []string{"2026-12-12"}, rig.judgements(name), "no judgement at 14:00Z")
	assert.Zero(t, stopChanges(rig, service.SenderWarmupEventResumed))

	rig.run(dec(13, 0, 0, 0))
	assert.Equal(t, domain.SenderDomainStateActive, rig.stateOf0(name), "the reset releases it")
}

// A reset of 06:30: nothing turns at 00:00, the day runs from 06:30 to 06:30, and mail sent
// before 06:30 belongs to the day before.
func TestWarmResetAt0630(t *testing.T) {
	name := "mail.example.com"
	rig := newWarmupRig(t)
	rig.rules.SendingDayResetUTC = "06:30"
	rig.setUp(name, func(req *domain.UpdateSenderDomainRequest) {
		warmingFromMessageHistory(5)(req)
		start := dec(11, 8, 0, 0) // the ramp began on the day that runs from 06:30 on the 11th
		req.WarmupStartDate = &start
	})
	// 300 bounced messages at 03:00 on the 11th belong to the day before the one being judged.
	rig.putAt(name, 300, 300, dec(11, 3, 0, 0), dec(11, 3, 5, 0))
	rig.spread(name, 700, dec(11, 8, 0, 0), dec(11, 20, 0, 0))

	rig.run(dec(12, 0, 20, 0))
	rig.run(dec(12, 6, 29, 59))
	assert.Empty(t, rig.judgements(name), "nothing turns at 00:00Z when the reset is 06:30")
	assert.Equal(t, 5, *rig.record(name).WarmupDay)

	rig.run(dec(12, 6, 31, 0))
	assert.Equal(t, []string{"2026-12-12"}, rig.judgements(name))
	record := rig.record(name)
	assert.Equal(t, 6, *record.WarmupDay, "the old day (700 clean) was judged without the 03:00 mail")
	assert.Equal(t, 1404, record.EffectiveDailyCap())

	// The stop belongs to the 06:30 day and ends at 06:30.
	rig.sends(name, 100, 6, dec(12, 9, 0, 0))
	rig.run(dec(12, 10, 0, 0))
	require.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name))
	rig.run(dec(13, 0, 20, 0))
	assert.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name), "00:00Z is not the reset")
	rig.run(dec(13, 6, 31, 0))
	assert.Equal(t, domain.SenderDomainStateActive, rig.stateOf0(name))
}

// A change of the reset counts from the next reset: no day is judged twice, none is skipped, and
// a stop that is running is not released early by it.
func TestWarmResetChangedDuringAStoppedDay(t *testing.T) {
	name := "mail.example.com"
	rig := newWarmupRig(t)
	rig.setUp(name, warmingFromMessageHistory(5))
	rig.spread(name, 700, dec(11, 8, 0, 0), dec(11, 20, 0, 0))
	rig.run(dec(12, 0, 20, 0))
	rig.sends(name, 100, 6, dec(12, 9, 0, 0))
	rig.run(dec(12, 10, 0, 0))
	require.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name))

	// The owner moves the reset to 06:30 while the domain is stopped.
	rig.setReset("06:30", dec(12, 12, 0, 0))
	require.NotNil(t, rig.rules.SendingDayResetChange)
	for _, moment := range []time.Time{dec(12, 12, 5, 0), dec(12, 20, 0, 0), dec(12, 23, 59, 59)} {
		rig.run(moment)
		assert.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name), "not released early: "+moment.String())
	}
	assert.Equal(t, []string{"2026-12-12"}, rig.judgements(name))

	// The next reset of the old setting ends the stop and judges the stopped day (a bad one).
	rig.putAt(name, 300, 0, dec(13, 3, 0, 0), dec(13, 3, 0, 0))
	rig.run(dec(13, 0, 20, 0))
	assert.Equal(t, domain.SenderDomainStateActive, rig.stateOf0(name))
	assert.Equal(t, []string{"2026-12-12", "2026-12-13"}, rig.judgements(name))
	require.Equal(t, 7, *rig.record(name).WarmupDay)

	// 06:30 on the 13th is not a reset: the day that began at 00:00 runs to 06:30 on the 14th,
	// and is judged once, with the 03:00 mail in it.
	rig.run(dec(13, 6, 31, 0))
	assert.Equal(t, []string{"2026-12-12", "2026-12-13"}, rig.judgements(name), "no day is judged twice")
	rig.spread(name, 400, dec(13, 12, 0, 0), dec(13, 20, 0, 0))
	rig.run(dec(14, 6, 29, 59))
	assert.Equal(t, 7, *rig.record(name).WarmupDay)
	rig.run(dec(14, 6, 31, 0))
	assert.Equal(t, []string{"2026-12-12", "2026-12-13", "2026-12-14"}, rig.judgements(name))
	assert.Equal(t, 8, *rig.record(name).WarmupDay, "300 + 400 sent over the long day: none of the mail was skipped")
	assert.Equal(t, domain.SenderWarmupOutcomeGrew, judgementOutcome(t, rig, name, "2026-12-14"))

	// From then on a day is 06:30 to 06:30.
	rig.run(dec(15, 6, 29, 0))
	assert.Len(t, rig.judgements(name), 3)
	rig.spread(name, 800, dec(14, 12, 0, 0), dec(14, 20, 0, 0))
	rig.run(dec(15, 6, 31, 0))
	assert.Len(t, rig.judgements(name), 4)
}

// installReleaseProbe records the day and the limit a domain has at the moment its stop is
// released, and fails the release while the probe is told to.
func (r *warmupRig) installReleaseProbe() {
	r.t.Helper()
	for _, statement := range []string{
		`CREATE TABLE release_probe (domain TEXT, warmup_day INTEGER, warmup_cap NUMERIC)`,
		`CREATE TABLE release_probe_fail (failing BOOLEAN)`,
		`INSERT INTO release_probe_fail VALUES (false)`,
		`CREATE FUNCTION release_probe_fn() RETURNS trigger AS $body$
		BEGIN
			IF OLD.state = 'held_gate' AND NEW.state = 'active' THEN
				INSERT INTO release_probe VALUES (NEW.domain, NEW.warmup_day, NEW.warmup_cap);
				IF (SELECT bool_or(failing) FROM release_probe_fail) THEN
					RAISE EXCEPTION 'probe: the release fails';
				END IF;
			END IF;
			RETURN NEW;
		END $body$ LANGUAGE plpgsql`,
		`CREATE TRIGGER release_probe_trg BEFORE UPDATE ON sender_domains FOR EACH ROW EXECUTE FUNCTION release_probe_fn()`,
	} {
		_, err := r.db.Exec(statement)
		require.NoError(r.t, err, statement)
	}
}

func (r *warmupRig) setProbeFailing(failing bool) {
	r.t.Helper()
	_, err := r.db.Exec(`UPDATE release_probe_fail SET failing = $1`, failing)
	require.NoError(r.t, err)
}

// At the reset, in one transaction per domain: judge the day that ended, set the new limit, then
// release the stop. A release never goes out on the old limit; if it fails the domain stays
// stopped on the old limit with no judgement made, and the next pass does it all.
func TestWarmResetOrderJudgeThenLimitThenRelease(t *testing.T) {
	name, other := "mail.example.com", "other.example.org"
	rig := newWarmupRig(t)
	rig.setUp(name, warmingFromMessageHistory(5))
	rig.plain(other, nil)
	rig.installReleaseProbe()
	// A bad day: the stop fired on the 11th.
	rig.sends(name, 100, 5, dec(11, 12, 0, 0))
	rig.run(dec(11, 13, 0, 0))
	require.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name))
	oldCap := rig.record(name).EffectiveDailyCap()
	require.Equal(t, 1221, oldCap)
	judgedBefore := rig.judgements(name)
	// The other domain is bouncing on the new day.
	rig.sends(other, 100, 6, dec(12, 0, 5, 0))

	// The release fails in the middle of the reset.
	rig.setProbeFailing(true)
	err := rig.engine.RunWorkspace(context.Background(), senderDomainPGWorkspace, dec(12, 0, 20, 0))
	require.Error(t, err)
	failed := rig.record(name)
	assert.Equal(t, domain.SenderDomainStateHeldGate, failed.State, "the domain stays stopped")
	assert.Equal(t, 5, *failed.WarmupDay, "and nothing of the judgement stuck")
	assert.Equal(t, oldCap, failed.EffectiveDailyCap())
	assert.Equal(t, judgedBefore, rig.judgements(name), "the claim of the day rolled back with it")
	assert.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(other),
		"a domain whose reset fails does not stop the others' bounce stop being watched")

	// The next pass does all of it, in the order judge, limit, release.
	rig.setProbeFailing(false)
	rig.run(dec(12, 0, 25, 0))
	released := rig.record(name)
	assert.Equal(t, domain.SenderDomainStateActive, released.State)
	assert.Equal(t, 6, *released.WarmupDay)
	assert.Equal(t, 916, released.EffectiveDailyCap())
	assert.Equal(t, append(append([]string{}, judgedBefore...), "2026-12-12"), rig.judgements(name))

	var day int
	var limit float64
	require.NoError(t, rig.db.QueryRow(`SELECT warmup_day, warmup_cap FROM release_probe WHERE domain = $1`, name).Scan(&day, &limit))
	assert.Equal(t, 6, day, "the release went out on the new day")
	assert.InDelta(t, 915.53, limit, 0.01, "and on the new limit, never the old one")
	assert.Equal(t, 1, stopChanges(rig, service.SenderWarmupEventResumed))
}

// A held_gate an API key wrote is its own: the engine releases the stops it made, and a record
// that was stopped long ago does not make a later hold of the key's one the engine's.
func TestWarmResetNeverReleasesAHeldGateAKeyWrote(t *testing.T) {
	name := "mail.example.com"
	rig := newWarmupRig(t)
	rig.plain(name, nil)
	rig.sends(name, 100, 6, dec(10, 9, 0, 0))
	rig.run(dec(10, 10, 0, 0))
	require.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name))
	rig.run(dec(11, 0, 20, 0))
	require.Equal(t, domain.SenderDomainStateActive, rig.stateOf0(name))
	require.NotNil(t, rig.record(name).BounceStopAt, "the record remembers when it last stopped")

	rig.setUp(name, func(req *domain.UpdateSenderDomainRequest) {
		held, reason := domain.SenderDomainStateHeldGate, "the gate controller's hold"
		req.State, req.StateReason = &held, &reason
	})
	require.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name))

	for _, moment := range []time.Time{dec(12, 0, 20, 0), dec(13, 0, 20, 0)} {
		rig.run(moment)
		assert.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name), moment.String())
	}
}

// Two workers at the reset do the judging, the new limit and the release once.
func TestWarmTwoWorkersAtTheResetDoItOnce(t *testing.T) {
	name := "mail.example.com"
	rig := newWarmupRig(t)
	rig.setUp(name, warmingFromMessageHistory(5))
	rig.sends(name, 100, 5, dec(11, 12, 0, 0))
	rig.run(dec(11, 13, 0, 0))
	require.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name))
	judgedBefore := rig.judgements(name)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		engine := service.NewSenderWarmupEngine(rig.domains.workspaceRepo, rig.domains, rig.repo, rig.log)
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = engine.RunWorkspace(context.Background(), senderDomainPGWorkspace, dec(12, 0, 20, 0))
		}()
	}
	wg.Wait()

	record := rig.record(name)
	assert.Equal(t, domain.SenderDomainStateActive, record.State)
	assert.Equal(t, 6, *record.WarmupDay, "one day, not eight")
	assert.Equal(t, 916, record.EffectiveDailyCap(), "one cut")
	assert.Equal(t, append(append([]string{}, judgedBefore...), "2026-12-12"), rig.judgements(name))
	assert.Equal(t, 1, stopChanges(rig, service.SenderWarmupEventResumed))
	assert.Equal(t, 1, stopChanges(rig, service.SenderWarmupEventSteppedBack))
	entries, err := rig.logEntries()
	require.NoError(t, err)
	resumes := 0
	for _, entry := range entries {
		if entry.Kind == domain.SenderLogKindResume {
			resumes++
		}
	}
	assert.Equal(t, 1, resumes)
}

// The cap slides over 24 hours (v52), so an evening burst can leave a sender little room the next
// day: that must not read as "barely used". The day counts as used when the sender was really held
// by its limit.
func TestWarmHalfUsedRuleAndTheSlidingCap(t *testing.T) {
	name := "mail.example.com"
	// Day 1 (the 10th) sent its whole limit of 500 between 22:00Z and 24:00Z; the 11th's limit is 625.
	setUp := func(t *testing.T) *warmupRig {
		rig := newWarmupRig(t)
		rig.setUp(name, func(req *domain.UpdateSenderDomainRequest) {
			warmingFromMessageHistory(1)(req)
			start := dec(10, 0, 0, 0)
			req.WarmupStartDate = &start
		})
		rig.spread(name, 500, dec(10, 22, 0, 0), dec(11, 0, 0, 0))
		rig.run(dec(11, 0, 20, 0))
		record := rig.record(name)
		require.Equal(t, 2, *record.WarmupDay, "day 1 sent all 500: used, grows")
		require.Equal(t, 625, record.EffectiveDailyCap())
		return rig
	}

	t.Run("125 sent until the window frees is used: it grows", func(t *testing.T) {
		rig := setUp(t)
		rig.spread(name, 125, dec(11, 1, 0, 0), dec(11, 1, 30, 0)) // the window now holds 625: full
		rig.run(dec(12, 0, 20, 0))
		record := rig.record(name)
		assert.Equal(t, 3, *record.WarmupDay)
		assert.Equal(t, 781, record.EffectiveDailyCap())
		assert.Equal(t, domain.SenderWarmupOutcomeGrew, judgementOutcome(t, rig, name, "2026-12-12"))
	})

	t.Run("the same evening followed by 30 sent and nothing waiting is not used: held", func(t *testing.T) {
		rig := setUp(t)
		rig.spread(name, 30, dec(11, 1, 0, 0), dec(11, 1, 30, 0)) // the window holds 530: not full
		rig.run(dec(12, 0, 20, 0))
		record := rig.record(name)
		assert.Equal(t, 2, *record.WarmupDay)
		assert.Equal(t, 625, record.EffectiveDailyCap())
		assert.Equal(t, domain.SenderWarmupOutcomeHeld, judgementOutcome(t, rig, name, "2026-12-12"))
		require.NotNil(t, record.LastReason)
		assert.Contains(t, *record.LastReason, "30 of 625 sent")
	})

	t.Run("a day the evening left no room for but sent under the minimum volume holds", func(t *testing.T) {
		rig := setUp(t)
		// Raise the evening so only 10 more fit: the limit held it, but 10 sends say little.
		rig.spread(name, 115, dec(10, 23, 0, 0), dec(10, 23, 30, 0))
		rig.spread(name, 10, dec(11, 1, 0, 0), dec(11, 1, 30, 0))
		rig.run(dec(12, 0, 20, 0))
		assert.Equal(t, 2, *rig.record(name).WarmupDay)
	})

	t.Run("three such evenings in a row never stall a sender that always fills what it is allowed", func(t *testing.T) {
		rig := setUp(t) // the 11th: limit 625, day 2, the window holds the evening of the 10th
		// A sender that always fills what it is allowed: at each moment it sends exactly the
		// room the sliding 24 hours leave under the day's limit. Its mail comes in two kinds of
		// day: a morning batch that finds the window full of last evening's burst, and an evening
		// burst of everything the limit allows. The morning days send far under half the limit.
		room := func(limit int, at time.Time) int {
			var inWindow int
			require.NoError(t, rig.db.QueryRow(`SELECT COUNT(*) FROM message_history WHERE sent_at > $1 AND sent_at <= $2`,
				at.Add(-24*time.Hour), at).Scan(&inWindow))
			return limit - inWindow
		}
		for cycle := 0; cycle < 3; cycle++ {
			morningDay := 11 + 2*cycle
			limit := rig.record(name).EffectiveDailyCap()
			morning := room(limit, dec(morningDay, 1, 30, 0))
			require.Positive(t, morning)
			require.Less(t, morning*2, limit, "the morning sends under half the limit: only the window explains it")
			rig.spread(name, morning, dec(morningDay, 1, 0, 0), dec(morningDay, 1, 30, 0))
			before := *rig.record(name).WarmupDay
			rig.run(dec(morningDay+1, 0, 20, 0))
			assert.Equal(t, before+1, *rig.record(name).WarmupDay, "morning of the %dth: held by the window, not stalled", morningDay)

			burstDay := morningDay + 1
			limit = rig.record(name).EffectiveDailyCap()
			burst := room(limit, dec(burstDay, 23, 30, 0))
			require.Positive(t, burst)
			rig.spread(name, burst, dec(burstDay, 23, 30, 0), dec(burstDay+1, 0, 0, 0))
			before = *rig.record(name).WarmupDay
			rig.run(dec(burstDay+1, 0, 20, 0))
			assert.Equal(t, before+1, *rig.record(name).WarmupDay, "evening of the %dth: the burst used the limit", burstDay)
		}
		assert.Equal(t, 8, *rig.record(name).WarmupDay)
		assert.Len(t, rig.judgements(name), 7)
	})
}

// The cap bucket and the pool pick read the rounded limit; the record keeps the exact one.
func TestWarmTheRoundedLimitIsWhatTheCapAnswers(t *testing.T) {
	name := "mail.example.com"
	rig := newWarmupRig(t)
	rig.setUp(name, warmingFromMessageHistory(3))
	record := rig.record(name)
	require.NotNil(t, record.WarmupCap)
	assert.InDelta(t, 781.25, *record.WarmupCap, 1e-9)

	assert.Equal(t, 781, record.EffectiveDailyCap())
	assert.True(t, domain.CheckSenderEligibility(record, 780, domain.SenderSendContext{}).Eligible)
	spent := domain.CheckSenderEligibility(record, 781, domain.SenderSendContext{})
	assert.False(t, spent.Eligible)
	assert.Equal(t, 781, spent.DailyCap)
}

// DailyCaps itself answers the effective cap, worked out in SQL: the rounded warm-up limit
// while the warm-up is on (never daily_cap), daily_cap when it is off, and the same number
// SenderDomain.EffectiveDailyCap gives for every shape of record.
func TestWarmDailyCapsAnswersTheEffectiveCap(t *testing.T) {
	rig := newWarmupRig(t)
	rig.setUp("day3.example.com", warmingFromMessageHistory(3)) // 781.25 -> 781
	rig.setUp("day1.example.com", func(req *domain.UpdateSenderDomainRequest) {
		req.WarmupStartCap = intp(500) // switched on with no day or limit: the start limit
	})
	rig.setUp("day6.example.com", warmingFromMessageHistory(6)) // 1403.8 -> 1404
	rig.plain("off.example.com", nil)
	for _, name := range []string{"day3.example.com", "day1.example.com", "day6.example.com"} {
		_, err := rig.db.Exec(`UPDATE sender_domains SET daily_cap = 100000 WHERE domain = $1`, name)
		require.NoError(t, err)
	}
	// A half rounds away from zero, as math.Round does: 1403.5 -> 1404, 1402.5 -> 1403.
	for name, limit := range map[string]float64{"half-up.example.com": 1403.5, "half-odd.example.com": 1402.5} {
		rig.setUp(name, func(req *domain.UpdateSenderDomainRequest) {
			warmingFromMessageHistory(6)(req)
			req.WarmupCap = &limit
		})
	}

	caps, err := rig.domains.DailyCaps(context.Background(), senderDomainPGWorkspace)

	require.NoError(t, err)
	assert.Equal(t, 781, caps["day3.example.com"], "the rounded warm-up limit, daily_cap of 100000 ignored")
	assert.Equal(t, 500, caps["day1.example.com"], "the start limit")
	assert.Equal(t, 1404, caps["day6.example.com"])
	assert.Equal(t, 480, caps["off.example.com"], "warm-up off: daily_cap")
	assert.Equal(t, 1404, caps["half-up.example.com"])
	assert.Equal(t, 1403, caps["half-odd.example.com"])
	for name, cap := range caps {
		assert.Equal(t, rig.record(name).EffectiveDailyCap(), cap, "%s: SQL and EffectiveDailyCap agree", name)
	}
}

// The box's own gate counted its day from 00:00 UTC; the engine's day runs from 22:00 UTC (08:00 in
// Brisbane) from its very first pass, with no change of the reset to settle. On the day of the
// switch no sender gets a second full limit, and none loses what it bounced before.
func TestWarmTheFirstDayOnTheEngine(t *testing.T) {
	name := "mail.example.com"
	setUp := func(t *testing.T) *warmupRig {
		rig := newWarmupRig(t)
		rules := domain.DefaultSendingRules()
		rig.rules = &rules
		require.Equal(t, "22:00", rules.SendingDayResetUTC)
		return rig
	}

	t.Run("what bounced before the engine started still stops the domain, until 22:00 UTC", func(t *testing.T) {
		rig := setUp(t)
		rig.setUp(name, warmingFromMessageHistory(5))
		// Sent before the release, the first of it before midnight: 60 of the evening, 60 of the morning.
		rig.sends(name, 60, 3, dec(11, 22, 30, 0))
		rig.sends(name, 60, 3, dec(12, 9, 0, 0))

		rig.run(dec(12, 14, 0, 0)) // the engine's first pass

		assert.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name), "6 of 120: neither half alone would be 5% of 100")
		rig.run(dec(12, 21, 59, 59))
		assert.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name))
		rig.run(dec(12, 22, 0, 0))
		assert.Equal(t, domain.SenderDomainStateActive, rig.stateOf0(name))
		assert.Equal(t, 916, rig.record(name).EffectiveDailyCap(), "a bad day: 1221 cut 25%")
	})

	t.Run("the limit counts 24 hours back, whenever the day turns", func(t *testing.T) {
		rig := setUp(t)
		rig.setUp(name, warmingFromMessageHistory(1))
		rig.spread(name, 480, dec(12, 1, 0, 0), dec(12, 13, 0, 0))
		room := func(now time.Time) int {
			counts, err := rig.domains.SendCountsSince(context.Background(), senderDomainPGWorkspace, []string{name}, now.Add(-24*time.Hour))
			require.NoError(t, err)
			return rig.record(name).EffectiveDailyCap() - counts[name]
		}
		rig.run(dec(12, 14, 0, 0))
		assert.Equal(t, 20, room(dec(12, 14, 0, 0)))
		rig.run(dec(12, 22, 5, 0))
		grown := rig.record(name).EffectiveDailyCap()
		assert.Equal(t, 625, grown, "a clean day that used its limit")
		assert.Equal(t, 625-480, room(dec(12, 22, 5, 0)), "the new day does not bring a second full limit")
	})
}
