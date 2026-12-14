package service_test

// Round 9, point 2 (way E, the narrow borrow). One server, a person's "invalid" is answered in under two seconds, and the control inbox that follows it
// found no start in the bucket (the margin kept back for the way to the gate): the person was asked a SECOND time (4 asks became 5 in
// TestVerifiedUpload_ProbePassesAreInsertedWithTheProbeResult). The control may now take that margin, and nothing beyond the gate's own limit. Real
// PostgreSQL, the real worker, a fake checker behind a gate of the nginx rule, the bed's clock.

import (
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// asksAt are the moments the checker was asked about the address.
func (b *multiBed) asksAt(email string) []time.Time {
	var out []time.Time
	p := b.probes[1]
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, a := range p.asked {
		if a.email == email {
			out = append(out, a.at)
		}
	}
	return out
}

// A person's "invalid" with a full bucket (nothing was asked before): one ask of the person, the control at once, the reject. The control borrowed the
// margin, so the next person's start comes one interval later than it would have after a start with no control behind it.
func TestBorrow_AnInvalidWithAFullBucketIsOneAskOfThePersonAndTheControlAtOnce(t *testing.T) {
	for name, takes := range map[string]time.Duration{"an instant answer": 0, "0.4 s": 400 * time.Millisecond, "1.7 s": 1700 * time.Millisecond} {
		t.Run(name, func(t *testing.T) {
			run := func(fresh bool) (*multiBed, string) {
				b := newMultiBed(t, 1, defaultEvSettings())
				b.probes[1].takes = takes
				if fresh {
					b.controlsGood() // the control answered a moment ago: nothing is asked of it, the baseline of the next start
				}
				res := b.upload("invalid", "invalid1@gmail.com", "person1@icloud.com")
				b.runAll(res.JobID, 200, time.Second/2, b.finished(res.JobID))
				require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())
				return b, res.JobID
			}
			b, job := run(false)
			control := b.mailSettings().ControlAddressOf()
			require.Len(t, b.asksAt("invalid1@gmail.com"), 1, "the person is asked once\n%s", b.log.text())
			require.Len(t, b.asksAt(control), 1, "and the control inbox once")
			assert.Equal(t, domain.EmailValidationRowRejected, b.facts(job, "invalid1@gmail.com").State)
			assert.Equal(t, domain.EmailValidationReasonInvalid, b.facts(job, "invalid1@gmail.com").Reason)
			started := b.asksAt("invalid1@gmail.com")[0]
			assert.LessOrEqual(t, b.asksAt(control)[0].Sub(started), takes+time.Second/2, "the control goes at once, not at the next start of the bucket")
			next := b.asksAt("person1@icloud.com")[0].Sub(started)

			base, baseJob := run(true)
			require.Len(t, base.asksAt("invalid1@gmail.com"), 1)
			assert.Equal(t, domain.EmailValidationRowRejected, base.facts(baseJob, "invalid1@gmail.com").State)
			baseNext := base.asksAt("person1@icloud.com")[0].Sub(base.asksAt("invalid1@gmail.com")[0])
			// The control that had to borrow (the answer came within the margin) is repaid by the whole interval; one that came later took an ordinary start.
			least := 14 * time.Second
			if takes >= 760*time.Millisecond {
				least = 12 * time.Second
			}
			assert.GreaterOrEqual(t, next-baseNext, least, "the next start came one interval later (%s against %s): the control's start is repaid by the bucket", next, baseNext)
		})
	}
}

// An hour at a pace of four a minute behind the gate's rule, with refusals mixed in (one person in five is an "invalid"), a check taking a second as on
// the other tests of the pace: the gate answers 429 to none of the starts (the borrow never goes beyond what the gate allows), no 60 seconds hold more
// starts than the gate lets through with its one extra, and what is measured (starts, 429s, people a minute, the persons asked twice) is logged for the
// report.
func TestBorrow_AnHourAtFourAMinuteWithRefusalsMixedInAgainstTheGate(t *testing.T) {
	b := newMultiBed(t, 1, defaultEvSettings())
	b.probes[1].gate = nginxGateOf(4)
	hosts := []string{"gmail.com", "icloud.com", "example.test"}
	var people []string
	for i := 0; i < 300; i++ {
		local := "person"
		if i%5 == 2 {
			local = "invalid"
		}
		people = append(people, fmt.Sprintf("%s%d@%s", local, i, hosts[i%3]))
	}
	res := b.upload("an hour", people...)
	begin := b.clock.Now()
	for b.clock.Now().Sub(begin) < time.Hour {
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(time.Second)
	}
	p := b.probes[1]
	p.mu.Lock()
	var at []time.Time
	for _, a := range p.asked {
		at = append(at, a.at)
	}
	gated := p.gated
	p.mu.Unlock()
	sort.Slice(at, func(i, j int) bool { return at[i].Before(at[j]) })
	widest := 0
	for i := range at {
		n := 0
		for j := i; j < len(at) && at[j].Sub(at[i]) < time.Minute; j++ {
			n++
		}
		widest = max(widest, n)
	}
	twice, controls := 0, len(b.asksAt(b.mailSettings().ControlAddressOf()))
	for _, e := range people {
		if len(e) > 7 && e[:7] == "invalid" && len(b.asksAt(e)) > 1 {
			twice++
		}
	}
	decided := b.decidedPeople(res.JobID)
	t.Logf("MEASURE an hour at 4 a minute, one invalid in five: starts %d, 429s %d, controls %d, people %d (%.2f a minute), the most starts in 60 s %d, invalid persons asked twice %d",
		len(at), gated, controls, decided, float64(decided)/time.Hour.Minutes(), widest, twice)
	assert.Zero(t, gated, "the gate refuses no start of ours\n%s", b.log.text())
	assert.LessOrEqual(t, widest, 5, "no 60 seconds hold more starts than the gate lets through with its one extra")
}
