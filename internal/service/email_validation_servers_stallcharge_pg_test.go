package service_test

// Round 6, F4 and G1: a stall never costs a person a try, and an address whose check always stalls still ends. A stalled check that decides nothing (no
// answer, or an "invalid" that came back slowly) leaves its row as it was, the first stall included, and the row goes to the back of its line. When the
// first question after the rest shows port 25 good, the person whose check began the rest is charged that check as one try, so the retry policy ends him
// as "no answer" after his tries, and never as invalid from a slow answer. Real PostgreSQL, the real worker, a fake checker per server.

import (
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An address whose check never answers (524), or answers "invalid" after 13 seconds every time, in front of a queue of twenty: with one server and with
// two, he ends as "no answer" after his tries, nobody of the queue is charged or rejected, the queue is decided while he is at the back of his line, and
// the servers are at work at the end.
func TestRest_APersonWhoseCheckAlwaysStallsEndsAsNoAnswerAndNobodyElseIsCharged(t *testing.T) {
	for _, c := range []struct {
		name, person string
		slow         bool
	}{
		{"no answer at all", "timeout1@gmail.com", false},
		{"an invalid after 13 seconds", "invalid1@gmail.com", true},
	} {
		for _, servers := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s, %d server(s)", c.name, servers), func(t *testing.T) {
				b := newMultiBed(t, servers, defaultEvSettings())
				b.controlsGood()
				if c.slow {
					for id := range b.probes {
						b.stallsOf(id, func(email string) bool { return email == c.person })
					}
				}
				queue := mixedPeople(20)
				res := b.upload("stalls", append([]string{c.person}, queue...)...)
				asksOfHim := func() int {
					n := 0
					for _, p := range b.probes {
						n += p.askedFor(c.person)
					}
					return n
				}
				queueDecided := func() bool {
					decided := 0
					for _, e := range queue {
						switch b.facts(res.JobID, e).State {
						case domain.EmailValidationRowApproved, domain.EmailValidationRowPassed, domain.EmailValidationRowRejected:
							decided++
						}
					}
					return decided == len(queue)
				}
				// The queue is decided while he waits at the back of his line: before it is, he was asked once at each server at most.
				asksWhenQueueDecided := -1
				for pass := 0; pass < 900 && b.job(res.JobID).State != domain.EmailValidationJobFinished; pass++ {
					b.worker.ProcessWorkspace(b.ctx, b.ws)
					if asksWhenQueueDecided < 0 && queueDecided() {
						asksWhenQueueDecided = asksOfHim()
					}
					b.clock.Advance(20 * time.Second)
				}
				require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())
				// G1: he is asked first (he is first in the file), and the checks that follow are somebody else's, whichever server asks them: a row whose
				// check stalled goes to the back of its line, and is never the first asked again right after. With two servers both ask in the same instant
				// (one asks him, the other the next person of the file), so "first" is the first instant, and "right after" is the next instant.
				var asks []evAsk
				for id := range b.probes {
					asks = append(asks, b.asksOf(id)...)
				}
				sort.SliceStable(asks, func(i, j int) bool { return asks[i].at.Before(asks[j].at) })
				require.GreaterOrEqual(t, len(asks), 2)
				first, next := []string{}, []string{}
				for _, a := range asks {
					switch {
					case a.at.Equal(asks[0].at):
						first = append(first, a.email)
					case len(next) == 0 || a.at.Equal(asks[len(first)].at):
						next = append(next, a.email)
					}
				}
				assert.LessOrEqual(t, len(first), servers, "one check a server in the first instant: %v", first)
				assert.Contains(t, first, c.person, "he is first in the file")
				require.NotEmpty(t, next)
				assert.NotContains(t, next, c.person, "and the checks after his stall are people of the queue")
				require.GreaterOrEqual(t, asksWhenQueueDecided, 1)
				assert.LessOrEqual(t, asksWhenQueueDecided, servers+1, "the queue was decided before he was asked more than once at each server (and once more at the end)")

				him := b.facts(res.JobID, c.person)
				assert.Equal(t, domain.EmailValidationRowRejected, him.State, "he ends: %+v", him)
				assert.Equal(t, domain.EmailValidationReasonNoAnswer, him.Reason, "as no answer, never as invalid from a slow answer")
				assert.Equal(t, 2, him.Attempts, "after his two tries")
				assert.Equal(t, 1, b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND state = 'rejected'`, res.JobID), "nobody else is rejected")
				for _, e := range queue {
					f := b.facts(res.JobID, e)
					assert.Contains(t, []string{domain.EmailValidationRowApproved, domain.EmailValidationRowPassed}, f.State, e)
					assert.Equal(t, 1, f.Attempts, "nobody of the queue is charged anything but his own check: %s", e)
				}
				assert.Zero(t, b.count(`SELECT COUNT(*) FROM email_suppressions`), "nobody is blocked on a stall")

				// The servers are at work at the end: whatever rest is left runs out and the one question after it is good.
				for pass := 0; pass < 6; pass++ {
					b.clock.Advance(6 * time.Minute)
					b.worker.ProcessWorkspace(b.ctx, b.ws)
				}
				for id := range b.probes {
					rest, bad := b.restOf(id)
					assert.Nil(t, rest, "server %d is at work", id)
					assert.Zero(t, bad)
					assert.Zero(t, b.gateOf(id).RestRowID, "and keeps nobody for a rest that is over")
				}
			})
		}
	}
}

// A real stall of port 25: every address times out, and so does the question after the rest. Nobody is charged: no person loses a try to a fault of the
// checker, however long it lasts, and when it ends nobody is charged for it either (a rest that needed more than one question was a fault of port 25).
func TestRest_ARealStallOfPort25ChargesNobody(t *testing.T) {
	b := newMultiBed(t, 1, defaultEvSettings())
	b.controlsGood()
	people := mixedPeople(3)
	res := b.upload("down", people...)
	down := true // guarded by the checker's own lock, which the handler holds while it asks
	b.probes[1].kind = func(string) string {
		if down {
			return "timeout" // cut by Cloudflare: every address, and the control inbox as well
		}
		return ""
	}
	// Two hours of port 25 that answers nothing: the stalls rest the server, and each question after a rest is cut as well.
	for i := 0; i < 360; i++ {
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(20 * time.Second)
	}
	rest, bad := b.restOf(1)
	require.NotNil(t, rest, "%s", b.log.text())
	assert.Greater(t, bad, 3, "the questions after the rests were bad ones")
	for _, p := range people {
		f := b.facts(res.JobID, p)
		assert.Equal(t, domain.EmailValidationRowWaiting, f.State, "%s keeps his place: %+v", p, f)
		assert.Zero(t, f.Attempts, "and his tries")
	}
	// Port 25 comes back: the first question is good, the people are asked, and nobody was charged for the hours that it was down.
	b.probes[1].mu.Lock()
	down = false
	b.probes[1].mu.Unlock()
	b.runAll(res.JobID, 60, 20*time.Second, b.finished(res.JobID))
	assert.Equal(t, 3, b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND state IN ('approved', 'passed') AND attempts = 1`, res.JobID),
		"all three are decided by their own check, none of them is charged for the fault")
	rest, _ = b.restOf(1)
	assert.Nil(t, rest)
}

// The same through Microsoft's mail server: a person whose check there never answers ends as "no answer" after his two tries, each charged when a rest was over
// and port 25 answered well, and each charge is one silent check of the lane (the window of its address), as a check without an answer was before.
func TestRest_APersonOfTheMailLaneWhoseCheckAlwaysStallsEndsAsNoAnswer(t *testing.T) {
	b := newMailBed(t, 1)
	person := "timeout1@hotmail.com"
	queue := mailFile("mmsafe", "hotmail.com", 1, 6)
	res := b.upload("mail stalls", append([]string{person}, queue...)...)
	// The first try is charged when the rest that his second stall began is over; his second check waits the lane's own wait (12 hours), and the queue is
	// decided meanwhile.
	b.runAll(res.JobID, 300, 20*time.Second, func() bool { return b.facts(res.JobID, person).Attempts == 1 })
	require.Equal(t, 1, b.facts(res.JobID, person).Attempts, "the first stall that began a rest and the good question after it: one try\n%s", b.log.text())
	b.clock.Advance(13 * time.Hour)
	b.runAll(res.JobID, 600, 20*time.Second, b.finished(res.JobID))
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())
	f := b.facts(res.JobID, person)
	assert.Equal(t, 2, f.Attempts, "after his two tries")
	assert.Contains(t, []string{domain.EmailValidationRowRejected, domain.EmailValidationRowPassed}, f.State, "he ends, as the policy of his group says: %+v", f)
	for _, e := range queue {
		assert.Equal(t, 1, b.facts(res.JobID, e).Attempts, "nobody of the queue is charged: %s", e)
	}
	gate := b.gateOf(1)
	assert.Equal(t, 2, gate.Mail.ASilent+gate.Mail.BSilent, "each charge is a silent check of the lane: %+v", gate.Mail)
}
