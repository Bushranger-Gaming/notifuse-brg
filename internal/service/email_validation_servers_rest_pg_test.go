package service_test

// R14 (the owner, 14 Dec 2026): a checker whose port 25 stalls rests 5 minutes and is tried again by itself. A stall is a port-25 check of the server that
// took more than 12 seconds or got no answer at all; two within 10 minutes, not necessarily in a row, make the server rest; during the rest nothing is asked
// of it, controls included; after it one question, the control inbox, safe within 12 seconds: it goes on at once, anything else rests it 5 minutes more.
// Real PostgreSQL, the real worker, fake checkers whose checks take as long on the bed's clock as the test says.

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const stallLong = 13 * time.Second // more than EmailValidationStallAfter

// stallsOf makes every check of the server that the predicate names take stallLong more than a check does.
func (b *multiBed) stallsOf(id int, when func(email string) bool) {
	b.t.Helper()
	b.probes[id].slow = func(email string) time.Duration {
		if when(email) {
			return stallLong
		}
		return 0
	}
}

func isStaller(email string) bool { return len(email) > 5 && email[:5] == "stall" }

// restOf is when the server's rest ends (nil when it does not rest) and how many tries after a rest were not good in a row.
func (b *multiBed) restOf(id int) (*time.Time, int) {
	b.t.Helper()
	g := b.gateOf(id)
	return g.RestingUntil, g.RestBadTries
}

func (b *multiBed) controlInboxAsks(id int) int {
	return b.probes[id].askedFor(b.mailSettings().ControlAddressOf())
}

// restNow puts the server to rest as two stalls within ten minutes would, without asking anything.
func (b *multiBed) restNow(id int) time.Time {
	b.t.Helper()
	repo := b.repo.ForServer(id)
	require.NoError(b.t, repo.EnsureServer(b.ctx, evWS))
	_, _, err := repo.NoteStall(b.ctx, evWS, b.clock.Now())
	require.NoError(b.t, err)
	began, until, err := repo.NoteStall(b.ctx, evWS, b.clock.Now().Add(time.Second))
	require.NoError(b.t, err)
	require.True(b.t, began)
	return until
}

// Two stalls at different providers, 9 minutes apart: the server rests, and nothing else changes for the people: a slow answer that decides (safe) decides,
// the one that began the rest included (F4). 11 minutes apart: no rest, both are decided as before.
func TestRest_TwoStallsWithinTenMinutesRestAndTheFirstOneDoesNot(t *testing.T) {
	for name, c := range map[string]struct {
		gap  time.Duration
		rest bool
	}{"9 minutes apart": {9 * time.Minute, true}, "11 minutes apart": {11 * time.Minute, false}} {
		t.Run(name, func(t *testing.T) {
			b := newMultiBed(t, 2, defaultEvSettings())
			b.controlsGood()
			b.stallsOf(1, isStaller)
			res := b.upload("stalls", "stall1@gmail.com", "stall2@icloud.com")
			b.runOn([]int{1}, 1, 0, nil)
			asks := b.asksOf(1)
			require.Len(t, asks, 1, "%s", b.log.text())
			first := asks[0].email
			assert.Equal(t, domain.EmailValidationRowApproved, b.facts(res.JobID, first).State, "a slow answer that is not a refusal is an answer: %s", first)
			rest, _ := b.restOf(1)
			assert.Nil(t, rest, "one stall rests nobody")

			b.clock.Advance(c.gap)
			b.runOn([]int{1}, 1, 0, nil)
			asks = b.asksOf(1)
			require.Len(t, asks, 2, "%s", b.log.text())
			second := asks[1].email
			require.NotEqual(t, first, second)
			rest, bad := b.restOf(1)
			f := b.facts(res.JobID, second)
			if !c.rest {
				assert.Nil(t, rest)
				assert.Equal(t, domain.EmailValidationRowApproved, f.State, "no rest: decided as before")
				return
			}
			require.NotNil(t, rest, "%s", b.log.text())
			assert.True(t, rest.Equal(b.clock.Now().Add(domain.EmailValidationStallRest)), "5 minutes from the second stall, which ended at this moment: %s", rest)
			assert.Zero(t, bad)
			assert.Equal(t, domain.EmailValidationRowApproved, f.State, "a slow answer that decides decides, the stall that began the rest included (F4): no try is lost or charged")
			assert.Equal(t, 1, f.Attempts, "it is the answer of his own check")
			assert.Contains(t, b.log.text(), "stalled twice within 10 minutes")
		})
	}
}

// During the rest nothing is asked of the server, controls included, and the people it was to ask keep their place; after the rest the control inbox is
// the one question asked, safe within 12 seconds: the server goes on at once in the same pass, and the stalls begin at zero (one more stall rests nobody).
func TestRest_NothingIsAskedDuringTheRestAndTheGoodTryGoesOnAtOnce(t *testing.T) {
	b := newMultiBed(t, 1, defaultEvSettings())
	b.controlsGood()
	until := b.restNow(1)
	people := mixedPeople(4)
	res := b.upload("rest", people...)
	// One more stall is nothing while it rests.
	for pass := 0; pass < 12 && b.clock.Now().Before(until.Add(-time.Second)); pass++ {
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(20 * time.Second)
	}
	assert.Zero(t, b.probes[1].count(), "nothing was asked of it, the control inbox included: %v", b.probes[1].asked)
	for _, p := range people {
		assert.Equal(t, domain.EmailValidationRowWaiting, b.detail(res.JobID, p).State, p)
	}
	rest, _ := b.restOf(1)
	require.NotNil(t, rest)

	// The rest is over: one question, the control inbox; it answers fast and safe, and the same pass asks the first person.
	b.clock.t = until.Add(time.Second)
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	assert.Equal(t, 1, b.controlInboxAsks(1), "the one question after the rest")
	rest, bad := b.restOf(1)
	assert.Nil(t, rest, "it goes on")
	assert.Zero(t, bad)
	require.Len(t, b.asksOf(1), 1, "and asks at once, in the same pass\n%s", b.log.text())
	assert.Contains(t, b.log.text(), "goes on")

	// The stalls begin at zero: one more is no rest.
	b.stallsOf(1, func(string) bool { return true })
	b.clock.Advance(time.Minute)
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	rest, _ = b.restOf(1)
	assert.Nil(t, rest, "one stall after a good try rests nobody")
}

// The try after a rest, in every kind: good goes on at once; slow, refused and no answer rest it 5 minutes more and count a bad try; a busy gate (429) is
// tried again at the next pass and counts nothing.
func TestRest_TheTryAfterTheRest(t *testing.T) {
	for name, c := range map[string]struct {
		kind      string // what the checker answers for the control inbox ("" safe)
		slow      bool
		good      bool
		bad       int
		restAgain bool
	}{
		"good":      {"", false, true, 0, false},
		"slow":      {"", true, false, 1, true},
		"refused":   {"mmrefused", false, false, 1, true},
		"no answer": {"timeout", false, false, 1, true},
		"429":       {"ratelong", false, false, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			b := newMultiBed(t, 1, defaultEvSettings())
			b.controlsGood()
			control := b.mailSettings().ControlAddressOf()
			until := b.restNow(1)
			if c.kind != "" {
				b.probes[1].kind = func(email string) string {
					if email == control {
						return c.kind
					}
					return ""
				}
			}
			if c.slow {
				b.stallsOf(1, func(email string) bool { return email == control })
			}
			res := b.upload("try", mixedPeople(3)...)
			b.clock.t = until.Add(time.Second)
			b.worker.ProcessWorkspace(b.ctx, b.ws)
			rest, bad := b.restOf(1)
			switch {
			case c.good:
				assert.Nil(t, rest)
				assert.NotEmpty(t, b.asksOf(1), "it goes on at once")
			case c.restAgain:
				require.NotNil(t, rest, "%s", b.log.text())
				assert.True(t, rest.Equal(b.clock.Now().Add(domain.EmailValidationStallRest)), "5 minutes more, from the try: %s vs %s", rest, b.clock.Now())
				assert.Equal(t, c.bad, bad)
				assert.Empty(t, b.asksOf(1), "nobody is asked on a try that was not good")
			default: // 429: held by the gate, tried again at the next pass, no bad try
				require.NotNil(t, rest)
				assert.Zero(t, bad, "a busy gate is no bad try")
				assert.Empty(t, b.asksOf(1))
				b.clock.Advance(10 * time.Second)
				b.worker.ProcessWorkspace(b.ctx, b.ws)
				rest, bad = b.restOf(1)
				assert.Nil(t, rest, "the next pass asks again, and it answers\n%s", b.log.text())
				assert.Zero(t, bad)
			}
			assert.Zero(t, b.job(res.JobID).Rejected)
		})
	}
}

// Bad tries go on without end, and one line is logged after the third, once.
func TestRest_BadTriesGoOnWithoutEndAndTheThirdIsLoggedOnce(t *testing.T) {
	b := newMultiBed(t, 1, defaultEvSettings())
	b.controlsGood()
	control := b.mailSettings().ControlAddressOf()
	b.stallsOf(1, func(email string) bool { return email == control })
	b.restNow(1)
	for try := 1; try <= 5; try++ {
		rest, _ := b.restOf(1)
		require.NotNil(t, rest)
		b.clock.t = rest.Add(time.Second)
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		_, bad := b.restOf(1)
		assert.Equal(t, try, bad)
	}
	assert.Equal(t, 1, countLines(b.log.text(), "is still not good after its rest"), "after the third, once\n%s", b.log.text())
	assert.Equal(t, 5, b.controlInboxAsks(1), "one question a try, none between")
}

func countLines(text, part string) int {
	n := 0
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, part) {
			n++
		}
	}
	return n
}

// A restart changes nothing, in every state: after the first stall, in the rest, after the rest before the try, after a bad try, after the good one.
func TestRest_ARestartInEveryState(t *testing.T) {
	b := newMultiBed(t, 1, defaultEvSettings())
	b.controlsGood()
	control := b.mailSettings().ControlAddressOf()
	slowControl := true
	b.probes[1].slow = func(email string) time.Duration {
		if isStaller(email) || (slowControl && email == control) {
			return stallLong
		}
		return 0
	}
	res := b.upload("restart", "stall1@gmail.com", "stall2@icloud.com", "other3@example.test", "other4@gmail.com")
	step := func() { b.restart(); b.worker.ProcessWorkspace(b.ctx, b.ws) }

	step() // the first stall
	require.Len(t, b.asksOf(1), 1, "%s", b.log.text())
	rest, _ := b.restOf(1)
	assert.Nil(t, rest)
	b.clock.Advance(time.Minute)
	step() // the second: rest
	rest, _ = b.restOf(1)
	require.NotNil(t, rest, "the stall that was counted before the restart is counted after it\n%s", b.log.text())
	second := b.asksOf(1)[1].email
	assert.Equal(t, domain.EmailValidationRowApproved, b.facts(res.JobID, second).State, "a slow answer that decides decides, the stall that began the rest included (F4)")
	assert.Equal(t, 1, b.facts(res.JobID, second).Attempts, "as the answer of his own check")
	asked := b.probes[1].count()

	b.clock.Advance(time.Minute)
	step() // in the rest
	assert.Equal(t, asked, b.probes[1].count())

	b.clock.t = rest.Add(time.Second)
	step() // the try after the rest: slow, a bad try
	rest, bad := b.restOf(1)
	require.NotNil(t, rest)
	assert.Equal(t, 1, bad)
	until := *rest

	b.clock.Advance(time.Minute)
	step() // in the second rest, after a restart
	rest, bad = b.restOf(1)
	assert.True(t, rest.Equal(until), "the rest is the stored one")
	assert.Equal(t, 1, bad)

	slowControl = false
	b.clock.t = until.Add(time.Second)
	step() // the good try
	rest, bad = b.restOf(1)
	assert.Nil(t, rest)
	assert.Zero(t, bad)
	step()
	assert.NotEmpty(t, b.asksOf(1))
}

// What it answered "invalid" in a check that was itself a stall is no refusal: no wait, no note, no count, nobody is rejected. At port 25 and at
// Microsoft's mail server alike. The same answer given fast is the refusal it always was.
func TestRest_ASlowInvalidCountsNowhere(t *testing.T) {
	t.Run("port 25", func(t *testing.T) {
		for _, slow := range []bool{true, false} {
			b := newMultiBed(t, 1, defaultEvSettings())
			b.controlsGood()
			if slow {
				b.stallsOf(1, func(email string) bool { return len(email) > 7 && email[:7] == "invalid" })
			}
			res := b.upload("invalid", "invalid1@example.test")
			b.runOn([]int{1}, 3, 20*time.Second, nil)
			f := b.facts(res.JobID, "invalid1@example.test")
			if slow {
				assert.Equal(t, domain.EmailValidationRowWaiting, f.State, "a slow invalid rejects nobody\n%s", b.log.text())
				assert.Zero(t, f.Attempts, "and uses no try")
				assert.Zero(t, b.count(`SELECT COUNT(*) FROM email_suppressions`))
			} else {
				assert.Equal(t, domain.EmailValidationRowRejected, f.State, "the same answer given in time is a refusal\n%s", b.log.text())
			}
		}
	})
	t.Run("the mail server", func(t *testing.T) {
		for _, slow := range []bool{true, false} {
			b := newMailBed(t, 1)
			if slow {
				b.stallsOf(1, func(email string) bool { return len(email) > 9 && email[:9] == "mmrefused" })
			}
			res := b.upload("refused", "mmrefused1@hotmail.com")
			b.runOn([]int{1}, 2, 20*time.Second, nil)
			f := b.facts(res.JobID, "mmrefused1@hotmail.com")
			gate := b.gateOf(1)
			if slow {
				assert.Empty(t, f.Reason, "no wait for a confirmation\n%s", b.log.text())
				assert.Zero(t, f.Attempts)
				assert.Zero(t, gate.MailInvalidStreak, "no count")
				assert.Nil(t, f.FirstServer, "no note")
			} else {
				assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, f.Reason, "the same answer given in time waits for its confirmation")
				assert.Equal(t, 1, gate.MailInvalidStreak)
			}
		}
	})
}

// A 429 of the gate and a server that can not be reached are no stalls: a hundred of either rest nobody. A check with no answer at all (524, or the call's
// own deadline) is one, wherever it comes from, and so is the control inbox's.
func TestRest_Only429AndUnreachableAreNoStalls(t *testing.T) {
	b := newMultiBed(t, 1, defaultEvSettings())
	b.controlsGood()
	people := []string{"rate1@gmail.com", "rate2@icloud.com", "rate3@example.test", "rate4@gmail.com"}
	b.upload("gates", people...)
	for i := 0; i < 8; i++ {
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(40 * time.Second)
	}
	rest, _ := b.restOf(1)
	assert.Nil(t, rest, "429s are no stalls")
	for i := 0; i < 2; i++ {
		_, _, err := b.repo.NoteStall(b.ctx, evWS, b.clock.Now())
		require.NoError(t, err)
	}
	rest, _ = b.restOf(1)
	assert.NotNil(t, rest, "two stalls rest it")

	b2 := newMultiBed(t, 1, defaultEvSettings())
	b2.controlsGood()
	b2.upload("cut", "timeout1@gmail.com", "timeout2@icloud.com", "other3@example.test")
	b2.worker.ProcessWorkspace(b2.ctx, b2.ws)
	b2.clock.Advance(2 * time.Minute)
	b2.worker.ProcessWorkspace(b2.ctx, b2.ws)
	rest, _ = b2.restOf(1)
	require.NotNil(t, rest, "two checks with no answer at all within 10 minutes: a rest\n%s", b2.log.text())
}

// Three servers, two at rest: the third asks everybody, alone and at its own pace, and the two are asked nothing; the status says why, the job does not
// say it waits (a server can go on).
func TestRest_ThreeServersTwoAtRest(t *testing.T) {
	b := newMultiBed(t, 3, defaultEvSettings())
	b.controlsGood()
	until := b.restNow(1)
	b.restNow(2)
	people := mixedPeople(9)
	res := b.upload("three", people...)
	b.runAll(res.JobID, 200, 20*time.Second, func() bool {
		return b.job(res.JobID).State == domain.EmailValidationJobFinished || !b.clock.Now().Before(until.Add(-30*time.Second))
	})
	assert.Empty(t, b.asksOf(1), "nothing is asked of a server at rest")
	assert.Empty(t, b.asksOf(2))
	assert.Zero(t, b.probes[1].count(), "controls included")
	assert.Zero(t, b.probes[2].count())
	require.NotEmpty(t, b.asksOf(3))
	view, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Empty(t, view.Job.WaitingReason, "a server can go on: the job does not wait for a rest")
	status, err := b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	require.Len(t, status.Servers, 3)
	for _, id := range []int{0, 1} {
		entry := status.Servers[id]
		assert.False(t, entry.CanAsk)
		assert.Contains(t, entry.WhyNot, "port 25 stalls: rests until")
		require.NotNil(t, entry.RestingUntil)
		assert.Zero(t, entry.BadTries)
	}
	assert.True(t, status.Servers[2].CanAsk)
	assert.Nil(t, status.Servers[2].RestingUntil)
}

// All at rest: nobody is asked, nobody is decided, the job says why; then both are tried after their rests and go on, and the job ends.
func TestRest_AllAtRestNobodyIsAskedThenBothComeBack(t *testing.T) {
	b := newMultiBed(t, 2, defaultEvSettings())
	b.controlsGood()
	until1 := b.restNow(1)
	b.clock.Advance(30 * time.Second)
	until2 := b.restNow(2)
	res := b.upload("all", mixedPeople(6)...)
	for pass := 0; pass < 5; pass++ {
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(20 * time.Second)
	}
	assert.Zero(t, b.probes[1].count()+b.probes[2].count(), "nobody is asked")
	assert.Zero(t, b.job(res.JobID).PassedSafe+b.job(res.JobID).PassedRisky+b.job(res.JobID).Rejected, "nobody is decided")
	view, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationWaitingPort25Stalls, view.Job.WaitingReason)
	require.NotNil(t, view.Validator.HoldUntil, "and when the first is tried again")
	assert.True(t, view.Validator.HoldUntil.Equal(until1), "%s vs %s", view.Validator.HoldUntil, until1)
	assert.Equal(t, domain.EmailValidationWaitingPort25Stalls, view.Validator.Hold)

	b.clock.t = until2.Add(time.Second)
	b.runAll(res.JobID, 60, 20*time.Second, b.finished(res.JobID))
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
	assert.Equal(t, 6, b.job(res.JobID).PassedSafe+b.job(res.JobID).PassedRisky)
	assert.NotEmpty(t, b.asksOf(1))
	assert.NotEmpty(t, b.asksOf(2))
}

// A server at rest is one that can not ask: what waits on an answer of it is given back AT ONCE (not after an hour) and asked by the other server in the
// same pass.
func TestRest_ThePeopleWhoWaitOnTheServerAtRestAreGivenBackAtOnce(t *testing.T) {
	b := newMailBed(t, 2)
	person := "mmsafe1@hotmail.com"
	res := b.upload("waits", person)
	b.seedRow(res.JobID, person, "waiting", domain.EmailValidationReasonMSInvalidWaiting, 1, intRef(1), 0, b.clock.Now().Add(-time.Minute))
	b.restNow(1)
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	assert.Equal(t, 1, b.probes[2].askedFor(person), "server 2 asked the person in the same pass\n%s", b.log.text())
	assert.Zero(t, b.probes[1].count(), "and server 1, at rest, asked nothing")
	assert.Equal(t, domain.EmailValidationRowApproved, b.facts(res.JobID, person).State)
	assert.Contains(t, b.log.text(), "gave back the people who waited")
}

// With ONE server: the same rest. Nobody is asked while it rests, and the people who wait for a confirmation keep waiting (nobody else could take them),
// then it is tried and goes on. The status says it, and the job says it waits for it.
func TestRest_OneServerAlone(t *testing.T) {
	b := newMailBed(t, 1)
	waiting := "mmrefused1@hotmail.com"
	res := b.upload("alone", append([]string{waiting}, mixedPeople(3)...)...)
	b.seedRow(res.JobID, waiting, "waiting", domain.EmailValidationReasonMSInvalidWaiting, 1, intRef(1), 0, b.clock.Now().Add(-time.Minute))
	until := b.restNow(1)
	for pass := 0; pass < 6; pass++ {
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(20 * time.Second)
	}
	assert.Zero(t, b.probes[1].count(), "nobody is asked, controls included")
	f := b.facts(res.JobID, waiting)
	assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, f.Reason, "who waits for a confirmation keeps waiting")
	assert.Equal(t, 1, f.Server)
	view, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationWaitingPort25Stalls, view.Job.WaitingReason)
	status, err := b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	require.Len(t, status.Servers, 1)
	assert.False(t, status.Servers[0].CanAsk)
	assert.Contains(t, status.Servers[0].WhyNot, fmt.Sprintf("port 25 stalls: rests until %s", until.UTC().Format("15:04 UTC")))
	require.NotNil(t, status.Servers[0].RestingUntil)

	b.clock.t = until.Add(time.Second)
	b.runAll(res.JobID, 60, 20*time.Second, func() bool { return b.job(res.JobID).PassedSafe+b.job(res.JobID).PassedRisky >= 3 })
	assert.GreaterOrEqual(t, b.job(res.JobID).PassedSafe+b.job(res.JobID).PassedRisky, 3, "after the rest it goes on\n%s", b.log.text())
	rest, _ := b.restOf(1)
	assert.Nil(t, rest)
}
