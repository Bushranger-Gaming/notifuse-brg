package service_test

// The "since" moments of several checker servers (round 3, point 1 and C4): "listed for more than an hour" and "only failures for an hour"
// are read from the moment the state BEGAN, never from the moment of the latest look or failure. The worker looks every few seconds, so a moment
// written by every look stays seconds old for ever; a failure moment that lives in a worker's memory begins again with every restart.
// Real PostgreSQL, the real worker with its clock set, one fake checker per server. Never a real checker.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// restartWorker is a worker that knows nothing but the database: what a new process is.
func (b *multiBed) restartWorker() {
	b.t.Helper()
	again := service.NewEmailValidationWorker(b.svc, b.checker, b.importer, b.log)
	again.SetClock(b.clock.Now)
	b.worker = again
}

// waitingOn is how many people of the job wait for a good answer of this server (a first wait: the refusal stands, the confirmation is owed).
func (b *multiBed) waitingOn(jobID string, server int) int {
	b.t.Helper()
	return b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND server = $2 AND reason_code = $3`, jobID, server, domain.EmailValidationReasonMSInvalidWaiting)
}

// serverTwoRefusesFour: a job of four people that server 2 refuses (they wait for a good answer of server 2) and a long file of people that the
// servers ask at their pace, so that both have work for the whole time. It answers the job.
func (b *multiBed) serverTwoRefusesFour() string {
	b.t.Helper()
	b.answers(2, dualAnswers("mmrefused"))
	res := b.upload("since", append(duals(4), mailFile("mmsafe", "hotmail.com", 1, 600)...)...)
	b.runOn([]int{2}, 12, 40*time.Second, func() bool { return b.waitingOn(res.JobID, 2) == 4 })
	require.Equal(b.t, 4, b.waitingOn(res.JobID, 2), "server 2 refused the first four: they wait for a good answer of server 2\n%s", b.log.text())
	return res.JobID
}

// A listing of a server's address that is looked at by a pass every minute for 70 minutes: the moment of the listing is the FIRST look's, so after
// the hour the server can not ask and the people who wait on it are given back. (A moment written by every look is a few minutes old at most, and
// the hour is never reached.) One pass a minute, never one jump of the clock.
func TestServers_ListedForMoreThanAnHourIsReachedByAPassEveryMinute(t *testing.T) {
	b := newMailBed(t, 2)
	jobID := b.serverTwoRefusesFour()
	b.svc.SetDNSBLResolver(&evListedFor{ip: "203.0.113.2"})
	b.clock.Advance(6 * time.Minute) // the last look at the block list is older than the five minutes it is kept

	var first time.Time
	for minute := 0; minute <= 75; minute++ {
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		listed := b.gateOf(2).IPListedAt
		if first.IsZero() {
			require.NotNil(t, listed, "the first look found server 2's address listed")
			first = *listed
		}
		require.NotNil(t, listed, "minute %d: still listed", minute)
		assert.True(t, first.Equal(*listed), "minute %d: the moment is the first look's (%s), not the latest (%s)", minute, first, *listed)
		status, err := b.svc.Status(b.ctx, evWS)
		require.NoError(t, err)
		require.Len(t, status.Servers, 2)
		sinceFirst := b.clock.Now().Sub(first)
		switch {
		case sinceFirst < 55*time.Minute:
			assert.True(t, status.Servers[1].CanAsk, "minute %d: listed for %s only", minute, sinceFirst)
			assert.Equal(t, 4, b.waitingOn(jobID, 2), "minute %d: the four still wait for server 2", minute)
		case sinceFirst > 61*time.Minute:
			assert.False(t, status.Servers[1].CanAsk, "minute %d: listed for %s", minute, sinceFirst)
			assert.Contains(t, status.Servers[1].WhyNot, "block list")
			assert.True(t, status.Servers[1].ListedAt != nil && first.Equal(*status.Servers[1].ListedAt), "the status says since when")
		}
		b.clock.Advance(time.Minute)
	}
	assert.Zero(t, b.waitingOn(jobID, 2), "after the hour the four were given back: nobody waits for a server whose address has been listed for an hour\n%s", b.log.text())
	for _, p := range duals(4) {
		assert.NotEqual(t, domain.EmailValidationReasonMSInvalidWaiting, b.facts(jobID, p).Reason, p)
	}

	// A look that finds the address clean empties the moment: the next listing begins its own hour.
	b.svc.SetDNSBLResolver(&evDNSBL{ip: ""})
	b.clock.Advance(6 * time.Minute)
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	assert.Nil(t, b.gateOf(2).IPListedAt, "a clean look clears it")
	b.svc.SetDNSBLResolver(&evListedFor{ip: "203.0.113.2"})
	b.clock.Advance(6 * time.Minute)
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	require.NotNil(t, b.gateOf(2).IPListedAt)
	assert.True(t, b.gateOf(2).IPListedAt.After(first), "the new listing begins its own hour")
}

// The hour of failures, with a restart of the worker before every pass: the moment is on the state row (the first failure after the last success),
// so no restart begins the hour again, for a server that never had a success on record and for one whose last success is hours old (its first
// failure just now is not an hour of failures).
func TestServers_OnlyFailuresForAnHourIsReachedByARestartBeforeEveryPass(t *testing.T) {
	for name, lastSuccess := range map[string]time.Duration{
		"never a success on record":                    0,
		"a success three hours ago, the first failure": 3 * time.Hour,
	} {
		t.Run(name, func(t *testing.T) {
			b := newMailBed(t, 2)
			jobID := b.serverTwoRefusesFour()
			if lastSuccess == 0 {
				b.exec(`UPDATE email_validation_state SET last_success_at = NULL, failing_since = NULL WHERE id = 2`)
			} else {
				b.exec(`UPDATE email_validation_state SET last_success_at = $1, failing_since = NULL WHERE id = 2`, b.clock.Now().Add(-lastSuccess))
			}
			b.clock.Advance(time.Minute)
			b.probes[2].mu.Lock()
			b.probes[2].allFault = true // a 5xx at every question, the control inbox's too: the server only fails
			b.probes[2].mu.Unlock()

			var first time.Time
			for minute := 0; minute <= 75; minute++ {
				b.restartWorker()
				b.worker.ProcessWorkspace(b.ctx, b.ws)
				fact := b.factOf(2)
				if first.IsZero() && fact.FailingSince != nil {
					first = *fact.FailingSince
				}
				if !first.IsZero() {
					require.NotNil(t, fact.FailingSince, "minute %d", minute)
					assert.True(t, first.Equal(*fact.FailingSince), "minute %d: the failures began at the FIRST failure (%s), not the latest (%s)", minute, first, *fact.FailingSince)
					status, err := b.svc.Status(b.ctx, evWS)
					require.NoError(t, err)
					require.Len(t, status.Servers, 2)
					failingFor := b.clock.Now().Sub(first)
					switch {
					case failingFor < 55*time.Minute:
						assert.True(t, status.Servers[1].CanAsk, "minute %d: failing for %s only", minute, failingFor)
						assert.Equal(t, 4, b.waitingOn(jobID, 2), "minute %d: nobody is given back before the hour", minute)
					case failingFor > 61*time.Minute:
						assert.False(t, status.Servers[1].CanAsk, "minute %d: failing for %s", minute, failingFor)
						assert.Contains(t, status.Servers[1].WhyNot, "only failures")
					}
				}
				b.clock.Advance(time.Minute)
			}
			require.False(t, first.IsZero(), "server 2's failures were recorded\n%s", b.log.text())
			assert.Zero(t, b.waitingOn(jobID, 2), "after the hour of failures the four were given back\n%s", b.log.text())
		})
	}
}

// factOf is the row of one server as the rules of "can it ask" read it.
func (b *multiBed) factOf(id int) domain.EmailValidationServerFact {
	b.t.Helper()
	facts, err := b.repo.ServerFacts(b.ctx, evWS)
	require.NoError(b.t, err)
	for _, f := range facts {
		if f.Server == id {
			return f
		}
	}
	b.t.Fatalf("no row for server %d", id)
	return domain.EmailValidationServerFact{}
}

// The one rule, as a table: both "since" moments, the success that ends the failing, and the words.
func TestServerFact_StrandedWhy(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) *time.Time { at := now.Add(-d); return &at }
	for name, c := range map[string]struct {
		fact domain.EmailValidationServerFact
		want string
	}{
		"nothing":                                  {domain.EmailValidationServerFact{}, ""},
		"listed for 59 minutes":                    {domain.EmailValidationServerFact{IPListedAt: ago(59 * time.Minute)}, ""},
		"listed for 61 minutes":                    {domain.EmailValidationServerFact{IPListedAt: ago(61 * time.Minute)}, domain.EmailValidationStrandedListedWhy},
		"failing for 59 minutes":                   {domain.EmailValidationServerFact{FailingSince: ago(59 * time.Minute), LastErrorAt: ago(time.Second)}, ""},
		"failing for 61 minutes":                   {domain.EmailValidationServerFact{FailingSince: ago(61 * time.Minute), LastErrorAt: ago(time.Second)}, domain.EmailValidationStrandedFailingWhy},
		"a success after the first failure":        {domain.EmailValidationServerFact{FailingSince: ago(90 * time.Minute), LastSuccessAt: ago(time.Minute)}, ""},
		"an old success, a fresh failure":          {domain.EmailValidationServerFact{FailingSince: ago(time.Minute), LastSuccessAt: ago(5 * time.Hour), LastErrorAt: ago(time.Second)}, ""},
		"an old success, an old failure":           {domain.EmailValidationServerFact{FailingSince: ago(2 * time.Hour), LastSuccessAt: ago(5 * time.Hour), LastErrorAt: ago(time.Second)}, domain.EmailValidationStrandedFailingWhy},
		"a failure that no row marks as the first": {domain.EmailValidationServerFact{LastErrorAt: ago(3 * time.Hour)}, ""},
	} {
		t.Run(name, func(t *testing.T) { assert.Equal(t, c.want, c.fact.StrandedWhy(now)) })
	}
}
