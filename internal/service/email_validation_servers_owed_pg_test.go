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

// C3, with R14 on top: two servers at one a minute, one address that always gets a timeout, both control inboxes safe. A timeout is a check with no answer
// at all, which is a stall of its server's port 25 (R14): the second within ten minutes rests the server and leaves the person as he was (his check is
// dropped, no try is used), and when the server that is owed his proof rests, the other takes him at once (B10). So such a person is not ended by two
// timeouts as before the rest (that was C3's test: two tries, and an end): he is asked at the pace of the rests, never rejected for it, never blocked,
// and what is asked stays bounded. (An address whose every check stalls rests the servers in turn for as long as it is in the file: said in the report.)
func TestServers_ATimeoutThatAlwaysComesRestsTheServersInTurnAndRejectsNobody(t *testing.T) {
	person := "noanswer1@gmail.com"
	b := newMultiBed(t, 2, defaultEvSettings())
	for _, id := range []int{1, 2} {
		b.setServer(id, func(e *domain.EmailValidationServer) { e.ChecksPerMinute = 1 })
	}
	b.controlsGood()
	res := b.upload("timeouts", person)
	b.runAll(res.JobID, 540, 20*time.Second, nil) // three hours of passes

	f := b.facts(res.JobID, person)
	assert.NotEqual(t, domain.EmailValidationRowRejected, f.State, "nobody is rejected on checks that were stalls\n%s", b.log.text())
	assert.Zero(t, f.Attempts, "and no try is used on one")
	asks := b.probes[1].askedFor(person) + b.probes[2].askedFor(person)
	controls := len(b.controlAskTimes(1)) + len(b.controlAskTimes(2))
	assert.GreaterOrEqual(t, asks, 10, "it is asked again after every rest")
	assert.LessOrEqual(t, asks, 100, "at the pace of the rests: in three hours each server asks him twice in 8 minutes at most (a hundred in all)")
	assert.LessOrEqual(t, controls, 90, "a bounded number of control questions")
	assert.GreaterOrEqual(t, strings.Count(b.log.text(), "stalled twice within 10 minutes"), 4, "the servers rest")
	assert.Zero(t, b.count(`SELECT COUNT(*) FROM email_suppressions`), "nobody is blocked on it")
}
