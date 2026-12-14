package service_test

// Round 3, C3: a timeout (no answer about the address) is marked and proven like a failure of the checker: the proof is owed to the server, and a safe
// control inbox of that server after it proves it, so a server whose control can not get a slot right after a check never asks for a fresh control
// after every timeout for ever. Real PostgreSQL, the real worker, a fake checker per server.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// C3: two servers at one a minute, one address that always gets a timeout, both control inboxes safe: the person ends after two tries within a
// bounded number of questions. A control that can not get a slot right after a check is owed, asked next, and the next timeout of that person at
// that server is the person's try. (Before, each timeout asked for a fresh control, the person's own question took the slot again, and nothing
// was ever counted.)
func TestServers_ATimeoutThatAlwaysComesEndsAfterTwoTries(t *testing.T) {
	person := "noanswer1@gmail.com"
	b := newMultiBed(t, 2, defaultEvSettings())
	for _, id := range []int{1, 2} {
		b.setServer(id, func(e *domain.EmailValidationServer) { e.ChecksPerMinute = 1 })
	}
	b.controlsGood()
	res := b.upload("timeouts", person)
	b.runAll(res.JobID, 700, 20*time.Second, b.finished(res.JobID))
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "the person ended\n%s", b.log.text())

	f := b.facts(res.JobID, person)
	assert.Equal(t, domain.EmailValidationRowRejected, f.State)
	assert.Equal(t, domain.EmailValidationReasonNoAnswer, f.Reason, "no answer after two tries: never invalid")
	asks := b.probes[1].askedFor(person) + b.probes[2].askedFor(person)
	controls := len(b.controlAskTimes(1)) + len(b.controlAskTimes(2))
	// Each timeout is a stall of its server's port 25 (R14): the second within ten minutes rests the server, and the person whose check made it rest keeps
	// his tries (his check is dropped), so he is asked once or twice more than before: two tries, each of at most two questions (one that owed the proof,
	// one that was proven), and one dropped check for every rest.
	assert.LessOrEqual(t, asks, 8, "a bounded number of questions: two tries, and the checks that began a rest")
	assert.GreaterOrEqual(t, asks, 2)
	assert.LessOrEqual(t, controls, 12, "a bounded number of control questions")
	assert.Zero(t, b.count(`SELECT COUNT(*) FROM email_suppressions`), "nobody is blocked on it")
	if t.Failed() {
		for _, id := range []int{1, 2} {
			for _, a := range b.probes[id].asked {
				kind := "person"
				if a.email == b.mailSettings().ControlAddressOf() {
					kind = "control"
				}
				t.Logf("server %d %s at %s", id, kind, a.at.Format("15:04:05"))
			}
		}
	}
}
