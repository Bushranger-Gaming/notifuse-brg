package service_test

// Round 3, C2: the proof a failure owes. A check of a server that failed on a person while its control inbox could not be asked leaves the person as
// it was with the proof owed, and the marker on the row names the server (for server 1 the text it always was). Only the server it names reads it as
// its own proof: the control inbox of another server that is "good, none owed" proves nothing about this one's failure. Real PostgreSQL, the real
// worker, a fake checker per server.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// the text server 1 writes (the text it always was)
const owedTextOfServerOne = "the checker failed on this address; the control inbox could not be asked just now"

// controlAskTimes are the moments server id's checker was asked about the control inbox.
func (b *multiBed) controlAskTimes(id int) []time.Time {
	b.t.Helper()
	p := b.probes[id]
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []time.Time
	for _, a := range p.asked {
		if a.email == b.mailSettings().ControlAddressOf() {
			out = append(out, a.at)
		}
	}
	return out
}

// C2: a marker that names server 1 is nothing of server 2's. Server 2's control inbox is good and none is owed (answered some minutes before the
// marked failure): charging the person a try on that would be a proof of nothing. It asks its control inbox now, after the failure, and only then
// charges the try. A marker that names server 2, with its control answered after it, is its own proof: no new question.
func TestServers_AMarkerOfAnotherServerIsNothingOfThisOnes(t *testing.T) {
	person := "fault1@gmail.com" // the checker fails on this one address every time and answers every other
	for name, c := range map[string]struct {
		marker       string
		controlAfter bool // server 2's control inbox answered safe after the marked failure
		stillOwed    bool // server 2's control is still owed (the flag set with its own marker, cleared only by an answer)
		wantAsks     int
	}{
		"marked by server 1, server 2's control answered before it": {owedTextOfServerOne, false, false, 1},
		"marked by server 1, server 2's control answered after it":  {owedTextOfServerOne, true, false, 1}, // still another server's marker
		"marked by server 2, its control answered after it":         {owedTextOfServerOne + " (server 2)", true, false, 0},
		"marked by server 2, its control not answered since":        {owedTextOfServerOne + " (server 2)", false, true, 1},
	} {
		t.Run(name, func(t *testing.T) {
			b := newMultiBed(t, 2, defaultEvSettings())
			b.controlsGood()
			res := b.upload("owed", person)
			marked := b.clock.Now()
			// The person is a waiting row (the rules stage would clear a mark on a staged one) that a failure of the checker left with the proof owed.
			b.exec(`UPDATE email_validation_rows SET state = 'waiting', lane = 'port25', provider_group = 'gmail', last_error = $2 WHERE job_id = $1`, res.JobID, c.marker)
			b.fixCounters(res.JobID)
			// Server 2's control inbox: answered safe at the time of the marked failure (before it), or some minutes after it; none owed.
			b.clock.Advance(11 * time.Minute) // the hold of another server's owed proof is over
			answeredAt := marked
			if c.controlAfter {
				answeredAt = marked.Add(5 * time.Minute)
			}
			require.NoError(t, b.repo.ForServer(2).RecordCanary(b.ctx, evWS, answeredAt, true))
			if c.stillOwed {
				b.exec(`UPDATE email_validation_state SET canary_wanted = TRUE WHERE id = 2`)
			}
			before := len(b.controlAskTimes(2))

			// Passes, 20 seconds apart, until the person is charged a try. The slot of the person's own question may leave the control inbox no slot in
			// the same second (the checker's gate counts starts as a bucket): then the control is owed, and asked in a pass of its own.
			charged := false
			for pass := 0; pass < 12 && !charged; pass++ {
				b.runOn([]int{2}, 1, 20*time.Second, nil)
				charged = b.facts(res.JobID, person).Attempts > 0
			}
			require.True(t, charged, "the person was charged a try in the end\n%s", b.log.text())
			asks := b.controlAskTimes(2)[before:]
			require.Len(t, asks, c.wantAsks, "the control inbox of server 2 was asked %d time(s) before the person was charged\n%s", c.wantAsks, b.log.text())
			if c.wantAsks > 0 && !c.stillOwed {
				// The control inbox answered some minutes before this failure proves nothing about it: it is asked after the person's check failed. (A control that
				// is owed already is asked first, before any person: that is its own marker's proof, and the check of the person is the next.)
				firstAsk := b.probes[2].firstAskAt(person)
				assert.False(t, asks[0].Before(firstAsk), "after the failure it proves, never some minutes before it")
			}
			f := b.facts(res.JobID, person)
			assert.Equal(t, domain.EmailValidationRowRetry, f.State, "the person's try was used: the proof was given\n%s", b.log.text())
			assert.Equal(t, 1, f.Attempts)
		})
	}
}

// firstAskAt is when the fake checker was first asked about an address.
func (p *evProbe) firstAskAt(email string) time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, a := range p.asked {
		if a.email == email {
			return a.at
		}
	}
	return time.Time{}
}

// B10: the hold of an owed proof (the person is left to the server that is owed it for ten minutes) ends at once when that server can not ask any more
// (switched off, taken out, blocked by a fault, at rest, stranded): any other server may take the person, and does, in its next pass.
func TestServers_TheHoldOfAnOwedProofEndsAtOnceWhenItsServerCanNotAskAnyMore(t *testing.T) {
	for name, stop := range map[string]func(b *multiBed){
		"switched off":       func(b *multiBed) { b.switchServer(2, false) },
		"taken out":          func(b *multiBed) { b.removeServer(2) },
		"blocked by a fault": func(b *multiBed) { b.exec(`UPDATE email_validation_state SET blocked_reason = 'a fault', blocked_at = $1 WHERE id = 2`, b.clock.Now()) },
		"at rest":            func(b *multiBed) { b.restNow(2) },
		"stranded":           func(b *multiBed) { b.exec(`UPDATE email_validation_state SET ip_listed_at = $1 WHERE id = 2`, b.clock.Now().Add(-2*time.Hour)) },
		"still able (control)": func(b *multiBed) {},
	} {
		t.Run(name, func(t *testing.T) {
			b := newMultiBed(t, 2, defaultEvSettings())
			b.controlsGood()
			person := "person1@gmail.com"
			res := b.upload("owed", person)
			b.worker.ProcessWorkspaceServers(b.ctx, b.ws) // the stages only: the person is a waiting row
			b.exec(`UPDATE email_validation_rows SET last_error = $2, owed_server = 2, owed_at = $3 WHERE job_id = $1`,
				res.JobID, owedTextOfServerOne+" (server 2)", b.clock.Now().Add(-time.Minute))

			b.runOn([]int{1}, 1, 20*time.Second, nil)
			require.Zero(t, b.probes[1].askedFor(person), "while server 2 can ask the person is left to it for ten minutes\n%s", b.log.text())

			stop(b)
			b.runOn([]int{1}, 1, 20*time.Second, nil)
			if name == "still able (control)" {
				assert.Zero(t, b.probes[1].askedFor(person), "the hold is still in force")
				return
			}
			assert.Equal(t, 1, b.probes[1].askedFor(person), "server 2 can not ask any more: server 1 takes the person at once\n%s", b.log.text())
		})
	}
}

// B3: when a person's failure is marked owed, the safe control inbox that proves it must be YOUNGER than the mark (canary_at after owed_at), not only
// "good and none owed": an answer from before the failure proves nothing about it. A control inbox that answered safe five minutes before the failure
// does not make the next failure of the person his try; one that answered after it does.
func TestServers_TheProofOfAnOwedFailureIsAControlYoungerThanTheMark(t *testing.T) {
	for name, c := range map[string]struct {
		controlAt time.Duration // when the control inbox answered safe, from now (the mark is now)
		asked     bool          // the control inbox is asked again (what answered before the mark proves nothing)
	}{
		"answered before the mark": {-5 * time.Minute, true},
		"answered after the mark":  {time.Second, false},
	} {
		t.Run(name, func(t *testing.T) {
			b := newMultiBed(t, 1, defaultEvSettings())
			b.controlsGood()
			person := "fault1@gmail.com" // the checker fails on this one address every time
			res := b.upload("owed", person)
			b.worker.ProcessWorkspaceServers(b.ctx, b.ws) // the stages only: the person is a waiting row
			now := b.clock.Now()
			b.exec(`UPDATE email_validation_rows SET last_error = $2, owed_server = 1, owed_at = $3 WHERE job_id = $1`, res.JobID, owedTextOfServerOne, now)
			b.exec(`UPDATE email_validation_state SET canary_at = $1, canary_ok = TRUE, canary_wanted = FALSE WHERE id = 1`, now.Add(c.controlAt))
			before := b.controlInboxAsks(1)

			b.runOn([]int{1}, 1, 0, nil)
			asked := b.controlInboxAsks(1) - before
			if c.asked {
				assert.GreaterOrEqual(t, asked, 1, "the control inbox is asked again: an answer from before the failure proves nothing about it\n%s", b.log.text())
			} else {
				assert.Zero(t, asked, "the control inbox answered after the mark: that is the proof, nobody asks it again")
				assert.Equal(t, 1, b.facts(res.JobID, person).Attempts, "and the failure is the person's try")
			}
		})
	}
}
