package service_test

// Round 3, point 6: the starts are paced as the checker's gate counts them. The gate (nginx limit_req, rate=4r/m burst=1 nodelay) is a bucket: two at
// once, then one each 15 seconds; a rolling count of four in any 60 seconds lets three go within eight seconds, and the gate answers 429 and holds the
// whole port-25 lane for 30 seconds. Real PostgreSQL, the real worker, a fake checker behind a gate of that rule, the bed's clock.

import (
	"fmt"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nginxGateOf is nginx's limit_req with burst=1 and nodelay, written out as the module has it (see the domain test of the bucket): the rate is the
// requests a minute in thousandths of a request a second, rounded down; the excess in thousandths; a refused request leaves the state as it was.
func nginxGateOf(perMinute int) func(lane string, at time.Time) bool {
	rate := int64(perMinute) * 1000 / 60
	var excess, last int64
	known := false
	return func(_ string, at time.Time) bool {
		now := at.UnixMilli()
		if !known {
			known, excess, last = true, 0, now
			return true
		}
		ms := now - last
		if ms < 0 {
			ms = -ms
		}
		next := excess - rate*ms/1000 + 1000
		if next < 0 {
			next = 0
		}
		if next > 1000 {
			return false
		}
		excess, last = next, now
		return true
	}
}

// decidedPeople is how many people of the job are decided.
func (b *multiBed) decidedPeople(jobID string) int {
	b.t.Helper()
	return b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND state IN ('passed', 'approved', 'rejected')`, jobID)
}

// Measured against a gate of the rule above: an hour of simulated time, a pass every second, mixed providers, a pace of 4. Before (a rolling count
// of four in any 60 seconds), the live hour of 13 Dec was 225 starts, 42 of them 429, 2.9 people a minute; wanted: no 429 and 3.7 or more a minute.
func TestServers_Pace_TheGateRefusesNobodyAndPeopleGoAtNearlyTheGatesRate(t *testing.T) {
	b := newMultiBed(t, 1, defaultEvSettings())
	b.probes[1].gate = nginxGateOf(4)
	res := b.upload("an hour", mixedPeople(400)...)
	begin := b.clock.Now()
	for b.clock.Now().Sub(begin) < time.Hour { // a check takes a second of the clock: the hour is the clock's, not the number of passes
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(time.Second)
	}
	starts, gated, people := b.probes[1].count(), b.probes[1].gated, b.decidedPeople(res.JobID)
	perMinute := float64(people) / b.clock.Now().Sub(begin).Minutes()
	t.Logf("MEASURE an hour of simulated time at a pace of 4 a minute, mixed providers: starts %d, 429s %d, people %d (%.2f a minute)", starts, gated, people, perMinute)
	assert.Zero(t, gated, "the gate refuses no start of ours\n%s", b.log.text())
	assert.GreaterOrEqual(t, perMinute, 3.7, "people go at nearly the gate's rate")
}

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

// The next start the estimate says is the one the bucket allows (the same function the slot asks), and with several servers it is the EARLIEST of the
// servers that can ask: one being busy pushes nobody behind the others.
func TestServers_Pace_TheNextStartIsTheOneTheBucketAllowsAndTheEarliestOfTheServers(t *testing.T) {
	b := newMultiBed(t, 1, defaultEvSettings())
	res := b.upload("next", mixedPeople(12)...)
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	b.clock.Advance(time.Second)
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	require.Equal(t, 1, len(b.asksOf(1)), "one start: a person's start never uses the gate's burst (it belongs to the control), so the second person waits an interval")
	now := b.clock.Now()
	view, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	require.NotNil(t, view.Job.ETA)
	require.NotNil(t, view.Job.ETA.NextStartAt)
	next := *view.Job.ETA.NextStartAt
	snapshot, err := b.repo.ForServer(1).PaceSnapshot(b.ctx, evWS, now, map[string]time.Duration{})
	require.NoError(t, err)
	assert.True(t, next.Equal(domain.EmailValidationBucketOpensAt(snapshot.Port25StartTimes, 4, now)), "the estimate's next start is the bucket's: %s", next)
	assert.Greater(t, next.Sub(now), 12*time.Second, "about 15 seconds after the first start, not now: the rolling count would say now")
	assert.Less(t, next.Sub(now), 20*time.Second)

	// Starts that a rolling count of four in 60 seconds would call room for one more, and that the bucket does not (a burst of three in 20 seconds): the
	// estimate waits as the slot does, with one server and with two (each server's own slot). Seeded as starts of another provider than the people's, so
	// that no provider's own pace says the same.
	for _, servers := range []int{1, 2} {
		bs := newMultiBed(t, servers, defaultEvSettings())
		resS := bs.upload("burst", mailFile("person", "example.test", 1, 6)...)
		bs.clock.Advance(time.Minute)
		nowS := bs.clock.Now()
		for id := 1; id <= servers; id++ {
			require.NoError(t, bs.repo.ForServer(id).EnsureServer(bs.ctx, evWS)) // the row a server makes when it first needs it
		}
		var seeded []time.Time
		for _, back := range []time.Duration{22 * time.Second, 12 * time.Second, 2 * time.Second} {
			seeded = append(seeded, nowS.Add(-back))
			for id := 1; id <= servers; id++ {
				bs.exec(`INSERT INTO email_validation_pace_starts (started_at, lane, provider_group, server) VALUES ($1, 'port25', 'gmail', $2)`, nowS.Add(-back), id)
			}
		}
		viewS, err := bs.svc.GetJob(bs.ctx, evWS, resS.JobID)
		require.NoError(t, err)
		require.NotNil(t, viewS.Job.ETA)
		require.NotNil(t, viewS.Job.ETA.NextStartAt)
		opens := domain.EmailValidationBucketOpensAt(seeded, 4, nowS)
		require.True(t, opens.After(nowS.Add(3*time.Second)), "the bucket is not open: %s", opens.Sub(nowS))
		assert.True(t, viewS.Job.ETA.NextStartAt.Equal(opens), "%d server(s), three starts in 20 seconds: the next one is when the bucket opens (%s), not at %s", servers, opens.Sub(nowS), viewS.Job.ETA.NextStartAt.Sub(nowS))
	}

	// Two servers: server 1 is spent and busy, server 2 is free: the next start is server 2's, now.
	b2 := newMultiBed(t, 2, defaultEvSettings())
	res2 := b2.upload("next", mixedPeople(12)...)
	b2.exec(`UPDATE email_validation_state SET in_flight_until = $1 WHERE id = 1`, b2.clock.Now().Add(5*time.Minute))
	view, err = b2.svc.GetJob(b2.ctx, evWS, res2.JobID)
	require.NoError(t, err)
	require.NotNil(t, view.Job.ETA)
	require.NotNil(t, view.Job.ETA.NextStartAt)
	assert.WithinDuration(t, b2.clock.Now(), *view.Job.ETA.NextStartAt, 2*time.Second, "the earliest of the servers that can ask: server 1 being busy pushes nobody behind server 2")
}
