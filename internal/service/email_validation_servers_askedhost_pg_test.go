package service_test

// Round 3, C1, through the real worker: a check is in flight at server 2's address while another process sees a new address and forgets what the
// row learned. The refusal then comes in. It was asked at the old address: it writes no wait, no count and no confirmation, and the person is asked
// again, a try not used. Real PostgreSQL, the real worker, a fake checker per server.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServers_AnAnswerOfTheOldAddressDoesNotCountForTheNewOne(t *testing.T) {
	b := newMailBed(t, 2)
	b.answers(2, dualAnswers("mmrefused"))
	person := duals(1)[0]
	res := b.upload("inflight", person)
	b.probes[2].delay = 700 * time.Millisecond // the check is in flight for a while

	done := make(chan struct{})
	go func() {
		defer close(done)
		b.worker.ProcessWorkspaceServers(b.ctx, b.ws, 2)
	}()
	require.Eventually(t, func() bool { return b.probes[2].askedFor(person) > 0 }, 5*time.Second, 10*time.Millisecond, "the check reached the checker")
	// Another process has seen the new address of server 2 and forgets what the old one taught its row.
	forgotten, err := b.repo.ForServer(2).ForgetAddress(b.ctx, evWS, domain.EmailValidationEndpointKey("http://new-checker.example:8080"), b.clock.Now())
	require.NoError(t, err)
	require.True(t, forgotten, "the row asked through another address before: it is forgotten")
	<-done

	f := b.facts(res.JobID, person)
	assert.Equal(t, domain.EmailValidationRowWaiting, f.State, "an ordinary waiting row")
	assert.Empty(t, f.Reason, "no wait: the refusal of the old address was not written\n%s", b.log.text())
	assert.Equal(t, 0, f.Attempts, "no try was used")
	assert.Zero(t, b.count(`SELECT mail_invalid_streak FROM email_validation_state WHERE id = 2`), "no count of refusals in a row")
	assert.Zero(t, b.count(`SELECT COUNT(*) FROM email_validation_state WHERE id = 2 AND mail_stopped`), "no stop")

	// The next pass sees the settings' address against the row's new one, forgets once more, and asks the person again: a refusal that counts.
	b.probes[2].delay = 0
	b.runOn([]int{2}, 12, 40*time.Second, func() bool { return b.facts(res.JobID, person).Reason == domain.EmailValidationReasonMSInvalidWaiting })
	assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.facts(res.JobID, person).Reason, "asked again, refused again: now it waits for a good answer\n%s", b.log.text())
}
