package service_test

// Round 3, point 2: a check that gave no answer about its address asks the control inbox ONCE, not twice. With several servers the control inbox
// is asked now through the server that failed (R13), and it is asked by that question alone: asking control() first (which asks it itself when its
// answer is stale) and askCanary() after it spent two questions on one answer, and the second one found no slot and left the control owed.
// Real PostgreSQL, the real worker, a fake checker per server. The requests are counted at the checker.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// controlAsks is how many times the server's checker was asked about the control inbox.
func (b *multiBed) controlAsks(id int) int {
	b.t.Helper()
	p := b.probes[id]
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, a := range p.asked {
		if a.email == b.mailSettings().ControlAddressOf() {
			n++
		}
	}
	return n
}

func TestServers_ANoAnswerAsksTheControlInboxOnce(t *testing.T) {
	for name, c := range map[string]struct {
		servers int
		stale   bool
		asks    int
	}{
		// With one server the control inbox's fresh minutes stand: a fresh answer is not asked again, a stale one is asked once (as it always was).
		"one server, the control inbox answered a moment ago":  {servers: 1, stale: false, asks: 0},
		"one server, the control inbox's answer is stale":      {servers: 1, stale: true, asks: 1},
		"two servers, the control inbox answered a moment ago": {servers: 2, stale: false, asks: 1},
		"two servers, the control inbox's answer is stale":     {servers: 2, stale: true, asks: 1},
		"three servers, the control inbox's answer is stale":   {servers: 3, stale: true, asks: 1},
	} {
		t.Run(name, func(t *testing.T) {
			b := newMailBed(t, c.servers)
			if c.stale {
				b.clock.Advance(20 * time.Minute) // older than the control inbox's fresh minutes (15)
			}
			before := b.controlAsks(c.servers)
			res := b.upload("noanswer", "noanswer1@gmail.com")
			// Passes, 20 seconds apart, until the silence is the person's try: the slot of the person's own question may leave the control inbox no
			// slot in the same second (the checker's gate counts starts as a bucket), and then the control is owed and asked in a pass of its own.
			b.runOn([]int{c.servers}, 12, 20*time.Second, func() bool { return b.facts(res.JobID, "noanswer1@gmail.com").Attempts > 0 })
			require.GreaterOrEqual(t, b.probes[c.servers].askedFor("noanswer1@gmail.com"), 1, "the person was asked\n%s", b.log.text())
			assert.Equal(t, c.asks, b.controlAsks(c.servers)-before, "the control inbox is asked %d time(s) for this one answer", c.asks)
			f := b.facts(res.JobID, "noanswer1@gmail.com")
			assert.Equal(t, domain.EmailValidationRowRetry, f.State, "the control inbox answered safe: the silence is the person's own try (the first)")
			assert.Equal(t, 1, f.Attempts, "the try was used")
			assert.False(t, b.gateOf(c.servers).CanaryWanted, "no control is left owed")
		})
	}
}
