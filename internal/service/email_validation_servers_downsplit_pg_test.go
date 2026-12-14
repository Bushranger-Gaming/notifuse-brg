package service_test

// Round 6, G4: the equal split of the providers (R12) counts a server that is down as one that can not ask, at once, as the rest of R14 does: while a
// server's 60-second wait after it was found down (R13) is in force, it is out of the split, and the server that goes on runs at its own pace on every
// provider, not tied to the number of tries of a server that fails every time. When the server is back the split comes back with it. Real PostgreSQL, the
// real worker, a fake checker per server, an hour of the bed's clock.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// hourOfServerOne is what server 1 asks in an hour at every provider while server 2 is down (down) or switched off (the same server alone), in passes of
// ten seconds of the bed's clock.
func hourOfServerOne(t *testing.T, down bool) (map[string]int, *multiBed, string) {
	t.Helper()
	b := newMultiBed(t, 2, defaultEvSettings())
	b.controlsGood()
	if down {
		b.probes[2].mu.Lock()
		b.probes[2].allFault = true // a 5xx at every question, the control inbox's too: the server is found down every time it asks
		b.probes[2].mu.Unlock()
	} else {
		b.switchServer(2, false)
	}
	res := b.upload("an hour", mixedPeople(600)...)
	begin := b.clock.Now()
	for b.clock.Now().Sub(begin) < time.Hour {
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(10 * time.Second)
	}
	return startsPer(b.asksOf(1), begin, b.clock.Now().Add(time.Second)), b, res.JobID
}

func TestServers_G4_AServerThatIsDownIsOutOfTheSplitAndComesBackIntoIt(t *testing.T) {
	alone, _, _ := hourOfServerOne(t, false)
	require.NotEmpty(t, alone)
	withDown, b, job := hourOfServerOne(t, true)
	total := func(m map[string]int) int {
		n := 0
		for _, v := range m {
			n += v
		}
		return n
	}
	assert.Greater(t, b.probes[2].count(), 20, "server 2 was asked again and again, and found down every time\n%s", b.log.text())
	assert.NotNil(t, b.factOf(2).DownUntil, "and its row says until when it waited the last time")
	for provider, n := range alone {
		assert.GreaterOrEqual(t, withDown[provider]*10, n*9, "server 1 asks %s at its own pace (%d alone, %d beside a server that is down)", provider, n, withDown[provider])
	}
	assert.GreaterOrEqual(t, total(withDown)*10, total(alone)*9, "and so over all of them: %v against %v", withDown, alone)

	// Server 2 is back: the split comes back, both servers ask every provider, and neither is ahead of the other by more than the split allows.
	b.probes[2].mu.Lock()
	b.probes[2].allFault = false
	b.probes[2].mu.Unlock()
	from := b.clock.Now()
	b.upload("the second hour", mixedPeople(600)...)
	for b.clock.Now().Sub(from) < 40*time.Minute {
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(10 * time.Second)
	}
	one, two := startsPer(b.asksOf(1), from.Add(5*time.Minute), b.clock.Now().Add(time.Second)), startsPer(b.asksOf(2), from.Add(5*time.Minute), b.clock.Now().Add(time.Second))
	require.NotEmpty(t, two, "server 2 asks again\n%s", b.log.text())
	for _, provider := range []string{domain.EmailValidationGroupGmail, domain.EmailValidationGroupOther} {
		assert.LessOrEqual(t, one[provider]-two[provider], emailValidationLevelLeadForTests+2, "the split is back on %s: server 1 %d, server 2 %d", provider, one[provider], two[provider])
		assert.Greater(t, two[provider], 0, provider)
	}
	_ = job
}

// emailValidationLevelLeadForTests is the lead of R12 (a server may be 3 starts ahead of the one that asks least).
const emailValidationLevelLeadForTests = 3
