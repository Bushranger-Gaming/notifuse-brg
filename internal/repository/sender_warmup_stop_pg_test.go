package repository

// Real-PostgreSQL checks of the 5% stop: a domain whose hard bounces of the day reach its
// threshold stops for the rest of the sending day, is sending again from 00:00 UTC, and can stop
// again the next day; it never touches a hold someone else made and never moves the warm-up day.

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// plain writes a record whose warm-up is off: a domain with only its bounce stop.
func (r *warmupRig) plain(name string, mutate func(*domain.UpdateSenderDomainRequest)) {
	r.t.Helper()
	off := false
	r.setUp(name, func(req *domain.UpdateSenderDomainRequest) {
		req.WarmupEnabled = &off
		req.DailyCap = intp(480)
		if mutate != nil {
			mutate(req)
		}
	})
}

func (r *warmupRig) stateOf(name string) (string, string) {
	r.t.Helper()
	record := r.record(name)
	reason := ""
	if record.StateReason != nil {
		reason = *record.StateReason
	}
	return record.State, reason
}

func stopChanges(rig *warmupRig, change string) int {
	count := 0
	for _, line := range rig.log.changes() {
		if line.fields["change"] == change {
			count++
		}
	}
	return count
}

func TestWarmStopAtTheThreshold(t *testing.T) {
	name := "mail.example.com"
	today := utc(2026, 12, 12, 9, 0)
	at := utc(2026, 12, 12, 10, 0)

	t.Run("5 of 100 hard bounces today is the threshold: the domain stops, with the reason in plain words", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.plain(name, nil)
		rig.sends(name, 100, 5, today)

		rig.run(at)

		state, reason := rig.stateOf(name)
		assert.Equal(t, domain.SenderDomainStateHeldGate, state)
		assert.Equal(t, "5% of today's emails bounced", reason)
		record := rig.record(name)
		require.NotNil(t, record.BounceStopAt)
		assert.WithinDuration(t, at, *record.BounceStopAt, time.Second)
		require.NotNil(t, record.BounceStopTodayRate)
		assert.Equal(t, 5.0, *record.BounceStopTodayRate)
		assert.Equal(t, 1, stopChanges(rig, service.SenderWarmupEventStopped))
	})

	t.Run("sends that never went out are no sends", func(t *testing.T) {
		failed := func(rig *warmupRig, n int) {
			for i := 0; i < n; i++ {
				rig.insert(message{from: "news@" + name, sentAt: today.Add(time.Duration(i) * time.Second), failed: true, statusInfo: "connection refused"})
			}
		}
		rig := newWarmupRig(t)
		rig.plain(name, nil)
		rig.sends(name, 100, 5, today)
		failed(rig, 100) // counted as sends they would make it 2.5%

		rig.run(at)

		state, reason := rig.stateOf(name)
		assert.Equal(t, domain.SenderDomainStateHeldGate, state)
		assert.Equal(t, "5% of today's emails bounced", reason)

		few := newWarmupRig(t)
		few.plain(name, nil)
		few.sends(name, 98, 10, today)
		failed(few, 50)
		few.run(at)
		state, _ = few.stateOf(name)
		assert.Equal(t, domain.SenderDomainStateActive, state, "98 went out: under the 100 the stop needs")
	})

	t.Run("a refusal that is a hard bounce is sent and bounced", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.plain(name, nil)
		rig.sends(name, 95, 0, today)
		for i := 0; i < 5; i++ {
			when := today.Add(time.Duration(i) * time.Second)
			rig.insert(message{from: "news@" + name, sentAt: when, failed: true, bouncedAt: &when, statusInfo: "550 5.1.1 no such user"})
		}

		rig.run(at)

		state, _ := rig.stateOf(name)
		assert.Equal(t, domain.SenderDomainStateHeldGate, state, "5 of 100")
	})

	t.Run("5.3% reads as 5.3%", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.plain(name, nil)
		rig.sends(name, 1000, 53, today)

		rig.run(at)

		_, reason := rig.stateOf(name)
		assert.Equal(t, "5.3% of today's emails bounced", reason)
	})

	t.Run("under the threshold the domain keeps sending, and the day's rate is kept on the record", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.plain(name, nil)
		rig.sends(name, 100, 4, today)

		rig.run(at)

		state, _ := rig.stateOf(name)
		assert.Equal(t, domain.SenderDomainStateActive, state)
		require.NotNil(t, rig.record(name).BounceStopTodayRate)
		assert.Equal(t, 4.0, *rig.record(name).BounceStopTodayRate)
		assert.Zero(t, stopChanges(rig, service.SenderWarmupEventStopped))
	})

	t.Run("below the minimum volume it never stops, however it bounced", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.plain(name, nil)
		rig.sends(name, 99, 10, today)

		rig.run(at)

		state, _ := rig.stateOf(name)
		assert.Equal(t, domain.SenderDomainStateActive, state, "99 sends say nothing, whatever bounced")

		rig.sends(name, 1, 0, today) // the 100th: 10 of 100 is over the threshold
		rig.run(at.Add(time.Minute))
		state, _ = rig.stateOf(name)
		assert.Equal(t, domain.SenderDomainStateHeldGate, state, "100 sends are enough")
	})

	t.Run("its own threshold, and a switch to turn the stop off", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.plain(name, func(req *domain.UpdateSenderDomainRequest) {
			pct := 10.0
			req.BounceStopThresholdPct = &pct
		})
		rig.sends(name, 100, 9, today)
		rig.run(at)
		state, _ := rig.stateOf(name)
		assert.Equal(t, domain.SenderDomainStateActive, state, "9% is under its 10%")
		rig.sends(name, 10, 10, today)
		rig.run(at.Add(time.Minute))
		state, _ = rig.stateOf(name)
		assert.Equal(t, domain.SenderDomainStateHeldGate, state, "19 of 110 is over it")

		off := newWarmupRig(t)
		off.plain(name, func(req *domain.UpdateSenderDomainRequest) {
			disabled := false
			req.BounceStopEnabled = &disabled
		})
		off.sends(name, 100, 50, today)
		off.run(at)
		state, _ = off.stateOf(name)
		assert.Equal(t, domain.SenderDomainStateActive, state, "the stop is switched off")
	})

	t.Run("only the messages of the domain count: another domain's bounces and the messages with no From are not its", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.plain(name, nil)
		rig.plain("other.example.com", nil)
		rig.sends(name, 100, 2, today)
		rig.sends("other.example.com", 100, 100, today)
		for i := 0; i < 50; i++ {
			bounced := today.Add(time.Hour)
			rig.insert(message{sentAt: today.Add(time.Duration(i) * time.Second), bouncedAt: &bounced})
		}

		rig.run(at)

		state, _ := rig.stateOf(name)
		assert.Equal(t, domain.SenderDomainStateActive, state)
		otherState, _ := rig.stateOf("other.example.com")
		assert.Equal(t, domain.SenderDomainStateHeldGate, otherState, "the other one, with its own record, stops on its own")
	})

	t.Run("several workers stop it once", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.plain(name, nil)
		rig.sends(name, 100, 20, today)
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			engine := service.NewSenderWarmupEngine(rig.domains.workspaceRepo, rig.domains, rig.repo, rig.log)
			wg.Add(1)
			go func() {
				defer wg.Done()
				assert.NoError(t, engine.RunWorkspace(context.Background(), senderDomainPGWorkspace, at))
			}()
		}
		wg.Wait()

		state, _ := rig.stateOf(name)
		assert.Equal(t, domain.SenderDomainStateHeldGate, state)
		assert.Equal(t, 1, stopChanges(rig, service.SenderWarmupEventStopped), "said once")
	})
}

// "Should resume next day, till it hits 5% again": the stop ends at 00:00 UTC and the
// domain can stop again the same day it resumed.
func TestWarmStopResumesAtTheUTCResetAndStopsAgain(t *testing.T) {
	name := "mail.example.com"
	rig := newWarmupRig(t)
	rig.plain(name, nil)
	day1 := utc(2026, 12, 12, 9, 0)
	rig.sends(name, 100, 6, day1)

	rig.run(utc(2026, 12, 12, 10, 0))
	state, reason := rig.stateOf(name)
	require.Equal(t, domain.SenderDomainStateHeldGate, state)
	assert.Equal(t, "6% of today's emails bounced", reason)

	// Still stopped a minute before 00:00 UTC, and at 14:00 UTC, whatever the engine's passes.
	rig.run(utc(2026, 12, 12, 23, 59))
	state, _ = rig.stateOf(name)
	assert.Equal(t, domain.SenderDomainStateHeldGate, state, "the day is not over")
	assert.Zero(t, stopChanges(rig, service.SenderWarmupEventResumed))

	// 00:00 UTC: sending again.
	rig.run(utc(2026, 12, 13, 0, 1))
	state, reason = rig.stateOf(name)
	assert.Equal(t, domain.SenderDomainStateActive, state)
	assert.Empty(t, reason, "a released domain carries no reason")
	assert.Equal(t, 1, stopChanges(rig, service.SenderWarmupEventResumed))
	assert.Nil(t, rig.record(name).BounceStopTodayRate, "a new day starts with no rate")

	// And it can stop again, on its own day 2.
	rig.sends(name, 200, 12, utc(2026, 12, 13, 9, 0))
	rig.run(utc(2026, 12, 13, 10, 0))
	state, reason = rig.stateOf(name)
	assert.Equal(t, domain.SenderDomainStateHeldGate, state)
	assert.Equal(t, "6% of today's emails bounced", reason, "day 2's own reading: 12 of 200, none of day 1's")
	assert.Equal(t, 2, stopChanges(rig, service.SenderWarmupEventStopped))

	entries, err := rig.logEntries()
	require.NoError(t, err)
	var kinds []string
	for _, entry := range entries {
		kinds = append(kinds, domain.DayKey(entry.Day)+" "+entry.Kind)
	}
	assert.Equal(t, []string{"2026-12-12 stop", "2026-12-13 resume", "2026-12-13 stop"}, kinds)
}

// A bounce that arrives after midnight is its send day's: it never stops the new day.
func TestWarmLateBounceNeverStopsTheNewDay(t *testing.T) {
	name := "mail.example.com"
	rig := newWarmupRig(t)
	rig.plain(name, nil)
	rig.sends(name, 100, 6, utc(2026, 12, 12, 9, 0))
	rig.run(utc(2026, 12, 12, 10, 0))
	state, _ := rig.stateOf(name)
	require.Equal(t, domain.SenderDomainStateHeldGate, state)

	rig.run(utc(2026, 12, 13, 0, 5))
	state, _ = rig.stateOf(name)
	require.Equal(t, domain.SenderDomainStateActive, state)

	// The new day's own sends are healthy; thirty more of yesterday's messages bounce at 00:15.
	rig.sends(name, 50, 0, utc(2026, 12, 13, 0, 10))
	late := utc(2026, 12, 13, 0, 15)
	_, err := rig.db.Exec(`UPDATE message_history SET bounced_at = $1
		WHERE id IN (SELECT id FROM message_history WHERE bounced_at IS NULL AND sent_at < $2 ORDER BY sent_at LIMIT 30)`,
		late, utc(2026, 12, 13, 0, 0))
	require.NoError(t, err)

	rig.run(utc(2026, 12, 13, 0, 30))

	state, _ = rig.stateOf(name)
	assert.Equal(t, domain.SenderDomainStateActive, state, "36 of yesterday's 100 bounced, and none of today's 50")
	assert.Equal(t, 1, stopChanges(rig, service.SenderWarmupEventStopped), "yesterday's stop is the only one")
}

// The stop is the gate's hold and nobody else's: it never changes another holder's hold, in either
// direction.
func TestWarmStopNeverTouchesAnotherHold(t *testing.T) {
	today := utc(2026, 12, 12, 9, 0)
	at := utc(2026, 12, 12, 10, 0)

	rig := newWarmupRig(t)
	manual, listed, gated := "manual.example.com", "listed.example.com", "gate.example.com"
	rig.plain(manual, func(req *domain.UpdateSenderDomainRequest) {
		held, reason := domain.SenderDomainStateHeldManual, "Bird refusing logins"
		req.State, req.StateReason = &held, &reason
	})
	rig.plain(listed, func(req *domain.UpdateSenderDomainRequest) {
		status := domain.SenderDomainBlocklistListed
		req.BlocklistStatus = &status
	})
	rig.plain(gated, nil)
	for _, name := range []string{manual, listed, gated} {
		rig.sends(name, 100, 30, today)
	}
	require.Equal(t, domain.SenderDomainStateHeldBlocklist, rig.record(listed).State)

	rig.run(at)

	state, reason := rig.stateOf(manual)
	assert.Equal(t, domain.SenderDomainStateHeldManual, state, "a person's hold is not the stop's")
	assert.Equal(t, "Bird refusing logins", reason)
	state, _ = rig.stateOf(listed)
	assert.Equal(t, domain.SenderDomainStateHeldBlocklist, state, "a listing's hold is not the stop's")
	state, _ = rig.stateOf(gated)
	assert.Equal(t, domain.SenderDomainStateHeldGate, state)

	// Midnight releases the stop and nothing else.
	rig.run(utc(2026, 12, 13, 0, 5))
	state, reason = rig.stateOf(manual)
	assert.Equal(t, domain.SenderDomainStateHeldManual, state)
	assert.Equal(t, "Bird refusing logins", reason)
	state, _ = rig.stateOf(listed)
	assert.Equal(t, domain.SenderDomainStateHeldBlocklist, state)
	state, _ = rig.stateOf(gated)
	assert.Equal(t, domain.SenderDomainStateActive, state)
	assert.Equal(t, 1, stopChanges(rig, service.SenderWarmupEventStopped))
	assert.Equal(t, 1, stopChanges(rig, service.SenderWarmupEventResumed))
}

// A domain whose listing stands when the stop ends does not send: it lands in held_blocklist, as a
// release of any hold on a listed domain does.
func TestWarmResumeOfAListedDomainLandsInTheBlocklistHold(t *testing.T) {
	name := "mail.example.com"
	rig := newWarmupRig(t)
	rig.plain(name, nil)
	rig.sends(name, 100, 30, utc(2026, 12, 12, 9, 0))
	rig.run(utc(2026, 12, 12, 10, 0))
	require.Equal(t, domain.SenderDomainStateHeldGate, rig.record(name).State)
	// The listing lands while the stop is on (the gate's hold stands: a listing never lifts another holder's).
	listed := domain.SenderDomainBlocklistListed
	req := domain.UpdateSenderDomainRequest{WorkspaceID: senderDomainPGWorkspace, Domain: name, BlocklistStatus: &listed, ByAPIKey: true}
	_, _, _, err := rig.domains.Patch(context.Background(), senderDomainPGWorkspace, &req, domain.DefaultCancelOnReleaseRule(), time.Now(), "check")
	require.NoError(t, err)

	rig.run(utc(2026, 12, 13, 0, 5))

	state, reason := rig.stateOf(name)
	assert.Equal(t, domain.SenderDomainStateHeldBlocklist, state)
	assert.Equal(t, "listed on a domain blocklist", reason)
	assert.Zero(t, stopChanges(rig, service.SenderWarmupEventResumed), "it is not sending again, so the engine does not say so")
}

// The stop is a hold for a day, not a warm-up decision: the warm-up day and its cap stand.
func TestWarmStopDoesNotChangeTheWarmupDay(t *testing.T) {
	name := "mail.example.com"
	rig := newWarmupRig(t)
	// The ramp began today, so today's pass has no day to judge: only the stop acts.
	rig.setUp(name, func(req *domain.UpdateSenderDomainRequest) {
		warmingFromMessageHistory(5)(req)
		start := utc(2026, 12, 12, 0, 5)
		req.WarmupStartDate = &start
	})
	rig.sends(name, 100, 10, utc(2026, 12, 12, 9, 0))

	rig.run(utc(2026, 12, 12, 10, 0))

	record := rig.record(name)
	assert.Equal(t, domain.SenderDomainStateHeldGate, record.State)
	assert.Equal(t, 5, *record.WarmupDay, "stopped for today; the ramp's day is the judgement's")
	assert.Equal(t, domain.SenderWarmupStatusWarming, *record.WarmupStatus)
	assert.Equal(t, 1221, record.EffectiveDailyCap())
}

// A day the 5% stop fired on is a bad day of the warm-up even if the final rate is under the
// threshold: the sends that arrived after the stop diluted it.
func TestWarmStopDayIsABadDayHoweverDiluted(t *testing.T) {
	name := "mail.example.com"
	yesterday := utc(2026, 12, 11, 12, 0)

	rig := newWarmupRig(t)
	rig.setUp(name, warmingFromMessageHistory(5))
	// 5 of the first 100 sent bounced: 5%, the stop fires mid-day.
	rig.sends(name, 100, 5, yesterday)
	rig.run(utc(2026, 12, 11, 13, 0))
	assert.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name), "the stop fired on the day")

	// The rest of the day's mail was already out: 100 more sends, none bounced. The day ends at
	// 2.5%, under the threshold.
	rig.sends(name, 100, 0, yesterday.Add(2*time.Hour))

	rig.run(utc(2026, 12, 12, 0, 20))

	record := rig.record(name)
	assert.Equal(t, 6, *record.WarmupDay, "the day moves on")
	assert.Equal(t, 916, record.EffectiveDailyCap(), "1221 cut 25%: a stop day is a bad day, gates or rates notwithstanding")
	require.NotNil(t, record.LastReason)
	assert.Contains(t, *record.LastReason, "the bounce stop held the domain")
}

// A day the stop fired on is a bad day also when the day's feedback cannot be read: the stop has
// its own evidence in message_history, so a declared event source that holds no row does not
// turn it into a held day.
func TestWarmStopDayIsABadDayWhenTheFeedbackCannotBeRead(t *testing.T) {
	name := "mail.example.com"
	yesterday := utc(2026, 12, 11, 12, 0)

	rig := newWarmupRig(t)
	rig.createEventTables()
	rig.setUp(name, func(req *domain.UpdateSenderDomainRequest) {
		warmingFromMessageHistory(5)(req)
		req.FeedbackSource = strp(domain.SenderFeedbackUnioneEvents) // and no event ever arrives
	})
	rig.sends(name, 100, 6, yesterday)
	rig.run(utc(2026, 12, 11, 13, 0))
	require.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name), "the stop fired on the day")

	rig.run(utc(2026, 12, 12, 0, 20))

	record := rig.record(name)
	assert.Equal(t, 6, *record.WarmupDay, "the day moves on: it is a bad day, not a held one")
	assert.Equal(t, 916, record.EffectiveDailyCap(), "1221 cut 25%")
	assert.Equal(t, domain.SenderDomainStateActive, rig.stateOf0(name), "and the stop is released")
}

// A 5% stop cannot be ended early from the console: not by releasing (v54 already refuses),
// and not by switching the stop off or raising its threshold — those count from the next day.
func TestWarmStopIsNotEndedByASettingsChange(t *testing.T) {
	name := "mail.example.com"
	today := utc(2026, 12, 12, 9, 0)

	rig := newWarmupRig(t)
	rig.setUp(name, warmingFromMessageHistory(5))
	rig.sends(name, 100, 6, today)
	rig.run(utc(2026, 12, 12, 10, 0))
	require.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name))

	// The console switches the stop off and raises its threshold on the stopped domain.
	rig.setUp(name, func(req *domain.UpdateSenderDomainRequest) {
		off, high, why := false, 50.0, "the provider is refusing logins, not our list"
		req.BounceStopEnabled = &off
		req.BounceStopReason = &why
		req.BounceStopThresholdPct = &high
	})
	assert.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name), "the settings change nothing about the hold")

	// The engine's passes leave it held: a release never goes out on the old day.
	rig.run(utc(2026, 12, 12, 15, 0))
	assert.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name))

	// The next day it is sending again, and the new settings hold.
	rig.run(utc(2026, 12, 13, 0, 20))
	assert.Equal(t, domain.SenderDomainStateActive, rig.stateOf0(name))
}

// stateOf0 is the record's state alone.
func (r *warmupRig) stateOf0(name string) string {
	r.t.Helper()
	state, _ := r.stateOf(name)
	return state
}
