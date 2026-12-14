package service_test

// Round 3, C3: a timeout (no answer about the address) is marked and proven like a failure of the checker: the proof is owed to the server, and a safe
// control inbox of that server after it proves it, so a server whose control can not get a slot right after a check never asks for a fresh control
// after every timeout for ever. Real PostgreSQL, the real worker, a fake checker per server.

import (
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
)

// C3, with R14 and F4 on top: two servers at one a minute, one address that always gets a timeout, both control inboxes safe. A timeout is a check with no
// answer at all, which is a stall of its server's port 25 (R14): it leaves the person as he was (no try used, and he goes to the back of his line), and the
// second within ten minutes rests the server. When the first question after a rest shows port 25 good, the person whose check began the rest is charged that
// check as one try (F4): he is ended by two of them, as C3 had it, as "no answer", never rejected on a stall otherwise, never blocked, and what is asked
// stays bounded. (Before F4 such an address rested the servers in turn for as long as it was in the file.)
func TestServers_ATimeoutThatAlwaysComesEndsAsNoAnswerAfterItsTries(t *testing.T) {
	person := "timeout1@gmail.com"
	b := newMultiBed(t, 2, defaultEvSettings())
	for _, id := range []int{1, 2} {
		b.setServer(id, func(e *domain.EmailValidationServer) { e.ChecksPerMinute = 1 })
	}
	b.controlsGood()
	res := b.upload("timeouts", person)
	b.runAll(res.JobID, 540, 20*time.Second, b.finished(res.JobID)) // three hours of passes at most

	f := b.facts(res.JobID, person)
	assert.Equal(t, domain.EmailValidationRowRejected, f.State, "he ends\n%s", b.log.text())
	assert.Equal(t, domain.EmailValidationReasonNoAnswer, f.Reason, "as no answer")
	assert.Equal(t, 2, f.Attempts, "after his two tries, each charged when a rest was over and port 25 answered well")
	asks := b.probes[1].askedFor(person) + b.probes[2].askedFor(person)
	controls := len(b.controlAskTimes(1)) + len(b.controlAskTimes(2))
	assert.GreaterOrEqual(t, asks, 4, "two stalls for each of his two tries")
	assert.LessOrEqual(t, asks, 12, "and no more: what is asked stays bounded")
	assert.LessOrEqual(t, controls, 30, "a bounded number of control questions")
	assert.GreaterOrEqual(t, strings.Count(b.log.text(), "stalled twice within 10 minutes"), 2, "the servers rest")
	assert.Zero(t, b.count(`SELECT COUNT(*) FROM email_suppressions`), "nobody is blocked on it")
}
