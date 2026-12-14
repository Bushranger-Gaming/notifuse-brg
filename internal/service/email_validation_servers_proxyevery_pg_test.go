package service_test

// Round 7, P1: with several servers an address that draws a proxy's fault (502, 503, 504, 530) on every server must still end. The row goes to the back of
// its line, as a stalled one does, so the people behind it are decided; when every server that can ask has drawn the fault on it, the control inbox decides as
// it does with one server: good, and it is the person's try (the retry policy ends him as no answer after his tries); not good, and the checker is the one at
// fault, nobody is charged. Real PostgreSQL, the real worker, a fake checker per server (a gate that cuts a long check with 504 does this on live).

import (
	"sort"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServers_P1_AnAddressThatDrawsAProxysFaultOnEveryServerStillEnds(t *testing.T) {
	// At the pace the beds have, and at a port-25 pace of one a minute for each server (Q1): the control inbox finds the slot busy right after his check, so its
	// proof is owed (deferred), and a deferral must keep the servers that drew the fault on him, or his next ask begins the count again and never covers.
	for name, pace := range map[string]int{"the default pace": 0, "one a minute for each server": 1} {
		t.Run(name, func(t *testing.T) { anAddressThatDrawsAProxysFaultOnEveryServerStillEnds(t, pace) })
	}
}

func anAddressThatDrawsAProxysFaultOnEveryServerStillEnds(t *testing.T, pace int) {
	person := "status504@gmail.com"
	b := newMultiBed(t, 2, defaultEvSettings())
	if pace > 0 {
		for _, id := range []int{1, 2} {
			b.setServer(id, func(e *domain.EmailValidationServer) { e.ChecksPerMinute = pace })
		}
	}
	b.controlsGood()
	for _, id := range []int{1, 2} {
		b.answers(id, func(email string) string {
			if email == person {
				return "status504" // the gate in front of the checker cuts his check, on every server, every time
			}
			return ""
		})
	}
	queue := make([]string, 20)
	for i := range queue {
		queue[i] = "person" + string(rune('a'+i)) + "@gmail.com" // the same provider class as he is
	}
	res := b.upload("504", append([]string{person}, queue...)...)
	b.runAll(res.JobID, 900, 20*time.Second, b.finished(res.JobID))
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "the job ends\n%s", b.log.text())

	him := b.facts(res.JobID, person)
	assert.Equal(t, domain.EmailValidationRowRejected, him.State, "he ends: %+v", him)
	assert.Equal(t, domain.EmailValidationReasonNoAnswer, him.Reason)
	assert.Equal(t, 2, him.Attempts, "after his two tries")
	assert.Equal(t, 1, b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND state = 'rejected'`, res.JobID), "nobody else is rejected")
	for _, e := range queue {
		f := b.facts(res.JobID, e)
		assert.Contains(t, []string{domain.EmailValidationRowApproved, domain.EmailValidationRowPassed}, f.State, e)
		assert.Equal(t, 1, f.Attempts, "nobody of the queue is charged: %s", e)
	}
	assert.Zero(t, b.count(`SELECT COUNT(*) FROM email_suppressions`), "nobody is blocked")
	assert.Zero(t, b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND proxy_servers IS NOT NULL`, res.JobID), "and no row keeps a proxy's fault once it is decided")

	// He is first in the file; the check after his is somebody else's, whichever server asks it: he went to the back of his line.
	var asks []evAsk
	for id := range b.probes {
		asks = append(asks, b.asksOf(id)...)
	}
	sort.SliceStable(asks, func(i, j int) bool { return asks[i].at.Before(asks[j].at) })
	require.GreaterOrEqual(t, len(asks), 2)
	assert.Equal(t, person, asks[0].email)
	assert.NotEqual(t, person, asks[1].email, "the check after his proxy's fault is a person of the queue")
	own := b.probes[1].askedFor(person) + b.probes[2].askedFor(person)
	assert.GreaterOrEqual(t, own, 4, "a fault on each server for each of his two tries")
	assert.LessOrEqual(t, own, 10, "and no more")

	// Both servers are at work at the end: their waits run out and each asks the next people.
	before1, before2 := len(b.asksOf(1)), len(b.asksOf(2))
	b.clock.Advance(3 * time.Minute)
	next := b.upload("after", mixedPeople(8)...)
	b.runAll(next.JobID, 200, 20*time.Second, b.finished(next.JobID))
	require.Equal(t, domain.EmailValidationJobFinished, b.job(next.JobID).State, "%s", b.log.text())
	assert.Greater(t, len(b.asksOf(1)), before1, "server 1 asks")
	assert.Greater(t, len(b.asksOf(2)), before2, "server 2 asks")
}

// When the control inbox is not good the checker is the one at fault: nobody is charged for a proxy's fault however many servers drew it.
func TestServers_P1_AControlInboxThatIsNotGoodChargesNobody(t *testing.T) {
	person := "status504@gmail.com"
	settings := defaultEvSettings()
	settings.ControlAddress = "invalid9@example.test" // the control inbox answers invalid
	b := newMultiBed(t, 2, settings)
	for _, id := range []int{1, 2} {
		b.answers(id, func(email string) string {
			if email == person {
				return "status504"
			}
			return ""
		})
	}
	res := b.upload("504", person)
	b.runAll(res.JobID, 120, 20*time.Second, nil)
	him := b.facts(res.JobID, person)
	assert.Equal(t, domain.EmailValidationRowWaiting, him.State, "nothing ends: %+v\n%s", him, b.log.text())
	assert.Zero(t, him.Attempts, "and nobody is charged")
	assert.GreaterOrEqual(t, b.probes[1].askedFor(person)+b.probes[2].askedFor(person), 4, "he was asked by both servers, again and again")
}
