package service_test

// Round 3, point 6, as it stands after round 10: a 429 of a checker's gate holds that server's whole port-25 slot (and only that server's), and the
// estimate of the next start of a job is the earliest of the servers that can ask, counting the starts of a slot exactly as the slot counts them.
// Real PostgreSQL, the real worker, a fake checker per server (behind a gate that refuses on a script, where one is set), the bed's clock.

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A 429 of a checker's gate holds that server's whole port-25 slot, and only that server's: nothing in the gate's rule is per provider, so every
// provider and the mail-server lane wait together for the time it named, the other servers go on, and so does the browser lane (its own bucket).
func TestServers_Pace_A429HoldsOnlyThatServersPort25Slot(t *testing.T) {
	b := newMultiBed(t, 2, evBrowserSettings())
	b.controlsGood()
	// Server 1's gate refuses the port-25 slot for the first minute; its browser lane (its own bucket) and server 2 are not refused.
	var from time.Time
	b.probes[1].gate = func(lane string, at time.Time) bool {
		if from.IsZero() {
			from = at
		}
		return lane != "" || at.Sub(from) >= time.Minute
	}
	people := append(mailFile("pace", "gmail.com", 1, 20), mailFile("msbrowser", "outlook.com", 1, 20)...)
	b.upload("429", people...)
	start := b.clock.Now()
	for second := 0; second < 100; second++ {
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(time.Second)
	}
	refused := b.probes[1].gatedAt
	// Each refusal holds the slot for the wait the gate named (30 seconds): three at most in a minute, not one every second.
	require.GreaterOrEqual(t, len(refused), 1, "server 1's port-25 slot was refused")
	assert.LessOrEqual(t, len(refused), 3, "and held for the wait the gate named after each refusal")
	for i := 1; i < len(refused); i++ {
		assert.GreaterOrEqual(t, refused[i].Sub(refused[i-1]), 30*time.Second, "the next question waited for the Retry-After")
	}
	inHold := func(a evAsk) bool { return a.at.Before(start.Add(30 * time.Second)) }
	var port25One, webOne, port25Two int
	for _, a := range b.probes[1].asked {
		if inHold(a) && a.lane == "" && a.email != domain.EmailValidationTestAddress {
			port25One++
		}
		if inHold(a) && a.lane == "web" {
			webOne++
		}
	}
	for _, a := range b.probes[2].asked {
		if inHold(a) && a.lane == "" && a.email != domain.EmailValidationTestAddress {
			port25Two++
		}
	}
	assert.Zero(t, port25One, "server 1 asked nothing by port 25 while its slot was held")
	assert.GreaterOrEqual(t, webOne, 1, "its browser lane went on: %s", fmt.Sprint(b.probes[1].asked))
	assert.GreaterOrEqual(t, port25Two, 2, "server 2 went on at its own pace")
}

// With several servers the estimate of the next start is the EARLIEST of the servers that can ask: one being busy, held, or at its ceiling pushes nobody
// behind the others. (The trunk said the latest of them.)
func TestServers_Pace_TheNextStartIsTheEarliestOfTheServers(t *testing.T) {
	b := newMultiBed(t, 2, defaultEvSettings())
	res := b.upload("next", mixedPeople(12)...)
	nextOf := func() time.Time {
		t.Helper()
		view, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
		require.NoError(t, err)
		require.NotNil(t, view.Job.ETA)
		require.NotNil(t, view.Job.ETA.NextStartAt)
		return *view.Job.ETA.NextStartAt
	}
	now := b.clock.Now()
	for _, id := range []int{1, 2} {
		require.NoError(t, b.repo.ForServer(id).EnsureServer(b.ctx, evWS))
	}
	assert.WithinDuration(t, now, nextOf(), 2*time.Second, "both servers are free: now")

	// Server 1 is busy for 5 minutes, server 2 is free: server 2's, now.
	b.exec(`UPDATE email_validation_state SET in_flight_until = $1 WHERE id = 1`, now.Add(5*time.Minute))
	assert.WithinDuration(t, now, nextOf(), 2*time.Second, "server 1 being busy pushes nobody behind server 2")

	// Both busy, server 1 longer: the earlier of the two.
	b.exec(`UPDATE email_validation_state SET in_flight_until = $1 WHERE id = 2`, now.Add(2*time.Minute))
	assert.WithinDuration(t, now.Add(2*time.Minute), nextOf(), 2*time.Second, "the earliest of the servers that can ask")

	// Server 2 held longer than server 1: server 1's.
	b.exec(`UPDATE email_validation_state SET in_flight_until = $1 WHERE id = 2`, now.Add(8*time.Minute))
	assert.WithinDuration(t, now.Add(5*time.Minute), nextOf(), 2*time.Second, "and the other way round")
}

// A start dated AFTER the moment of a request counts in the window of the slot (it is later than a minute ago): AcquireProbeSlot counts what the
// table holds, whatever its date. The estimate counts the starts in the same way, so that it never says "open" while the slot refuses (or the other
// way round): both refuse until the oldest start of a full minute has left it, and both allow from then on.
func TestServers_Pace_AFutureDatedStartIsCountedByTheEstimateAsTheSlotCountsIt(t *testing.T) {
	for _, servers := range []int{1, 2} {
		for name, offsets := range map[string][]time.Duration{
			"every start in the future":       {20 * time.Second, 20 * time.Second, 20 * time.Second, 20 * time.Second},
			"the past and the future mixed":   {-10 * time.Second, 20 * time.Second, 25 * time.Second, 30 * time.Second},
			"one in the future, the rest old": {-50 * time.Second, -45 * time.Second, -40 * time.Second, 15 * time.Second},
		} {
			t.Run(fmt.Sprintf("%d server(s), %s", servers, name), func(t *testing.T) {
				settings := defaultEvSettings()
				settings.MailLanePerMinute = 4
				b := newMultiBed(t, servers, settings)
				res := b.upload("future", mailFile("person", "example.test", 1, 6)...)
				now := b.clock.Now()
				for id := 1; id <= servers; id++ {
					require.NoError(t, b.repo.ForServer(id).EnsureServer(b.ctx, evWS))
					for _, off := range offsets {
						// another provider than the person's, so that no provider's own pace says the same as the lane's ceiling
						b.exec(`INSERT INTO email_validation_pace_starts (started_at, lane, provider_group, server) VALUES ($1, 'port25', 'gmail', $2)`, now.Add(off), id)
					}
				}
				view, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
				require.NoError(t, err)
				require.NotNil(t, view.Job.ETA)
				require.NotNil(t, view.Job.ETA.NextStartAt)
				opens := *view.Job.ETA.NextStartAt
				oldest := now.Add(offsets[0])
				require.True(t, opens.Equal(oldest.Add(time.Minute)), "four starts in the minute: the next is when the oldest of them leaves it (%s), not at %s", oldest.Add(time.Minute).Sub(now), opens.Sub(now))

				acquire := func(at time.Time) bool {
					token := fmt.Sprintf("future-%d", at.UnixNano())
					slot, err := b.repo.ForServer(1).AcquireProbeSlot(context.Background(), evWS, domain.EmailValidationSlotRequest{
						Now: at, Lane: domain.EmailValidationLanePort25, LanePace: 4, Group: domain.EmailValidationGroupOther, GroupPace: 60,
						Lease: time.Second, Day: at.Format("2006-01-02"), Token: token, DontCount: true,
					})
					require.NoError(t, err)
					if slot.Acquired {
						require.NoError(t, b.repo.ForServer(1).ReleaseProbeSlot(context.Background(), evWS, token, false))
					}
					return slot.Acquired
				}
				assert.False(t, acquire(now), "the slot refuses now, as the estimate says")
				assert.False(t, acquire(opens.Add(-time.Millisecond)), "and up to the moment the estimate names")
				assert.True(t, acquire(opens), "and allows at it")
			})
		}
	}
}
