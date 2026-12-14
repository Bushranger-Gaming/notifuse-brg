package service_test

// Round 5, B2: the answer of a check that was asked at the old address of a server counts for nothing for EVERY decision of a check, not only for one that
// carries a refusal of the mail-server lane: a person who comes back "invalid" from port 25 is rejected by nobody and put on no block list, and a proof that
// was refused at the old address takes back nothing and stops nothing at the new one. The address changes WHILE the check is in flight (another process sees
// the new address and forgets what the old one taught the row), deterministically: the fake checker does it when it is asked. Real PostgreSQL, the real
// worker, a fake checker per server.

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// addressChangesWhenAsked makes server id's checker answer the address with `answer` and, the first time it is asked, makes another process see a new
// address of the server (its row forgets what the old one taught it). It answers whether that happened.
func (b *multiBed) addressChangesWhenAsked(id int, email, answer string) func() bool {
	var once sync.Once
	var forgotten bool
	var mu sync.Mutex
	b.answers(id, func(asked string) string {
		if asked != email {
			return ""
		}
		once.Do(func() {
			done, err := b.repo.ForServer(id).ForgetAddress(b.ctx, evWS, domain.EmailValidationEndpointKey("http://new-checker.example:8080"), b.clock.Now())
			mu.Lock()
			forgotten = done && err == nil
			mu.Unlock()
		})
		return answer
	})
	return func() bool { mu.Lock(); defer mu.Unlock(); return forgotten }
}

// addressChangesInTheSettingsWhenAsked is addressChangesWhenAsked, with the new address really in the settings (another host name for the same checker), so
// that the passes that follow ask through it and forget nothing again: the first time the checker is asked about the address, another process saves the
// server's new address and sees it (its row forgets what the old one taught it).
func (b *multiBed) addressChangesInTheSettingsWhenAsked(id int, email, answer string) func() bool {
	var once sync.Once
	var forgotten bool
	var mu sync.Mutex
	b.answers(id, func(asked string) string {
		if asked != email {
			return ""
		}
		once.Do(func() {
			entry, _ := b.mailSettings().ServerEntry(id)
			moved := strings.Replace(entry.EndpointURL, "127.0.0.1", "localhost", 1)
			b.setServer(id, func(e *domain.EmailValidationServer) { e.EndpointURL = moved })
			done, err := b.repo.ForServer(id).ForgetAddress(b.ctx, evWS, domain.EmailValidationEndpointKey(moved), b.clock.Now())
			mu.Lock()
			forgotten = done && err == nil
			mu.Unlock()
		})
		return answer
	})
	return func() bool { mu.Lock(); defer mu.Unlock(); return forgotten }
}

func TestServers_AnInvalidOfTheOldAddressRejectsNobodyAtPort25(t *testing.T) {
	b := newMultiBed(t, 2, defaultEvSettings())
	b.controlsGood()
	person := "invalid1@example.test"
	changed := b.addressChangesWhenAsked(2, person, "")
	res := b.upload("old address", person)
	b.runOn([]int{2}, 1, 0, nil)
	require.True(t, changed(), "the address changed while the check was in flight\n%s", b.log.text())
	f := b.facts(res.JobID, person)
	assert.Equal(t, domain.EmailValidationRowWaiting, f.State, "nobody is rejected on an answer of the old address\n%s", b.log.text())
	assert.Zero(t, f.Attempts, "no try is used")
	assert.Zero(t, b.job(res.JobID).Rejected)
	assert.Zero(t, b.count(`SELECT COUNT(*) FROM email_suppressions`), "nothing is put on the block list")
	assert.Contains(t, b.detail(res.JobID, person).Reason+b.rowLastError(res.JobID, person), "address changed", "the row says why")

	// The same answer at the address that stands is the reject it always was.
	b2 := newMultiBed(t, 2, defaultEvSettings())
	b2.controlsGood()
	res2 := b2.upload("new address", person)
	b2.runOn([]int{2}, 3, 20*time.Second, func() bool { return b2.facts(res2.JobID, person).State == domain.EmailValidationRowRejected })
	assert.Equal(t, domain.EmailValidationRowRejected, b2.facts(res2.JobID, person).State, "%s", b2.log.text())
}

func TestServers_ARefusedProofOfTheOldAddressTakesBackNothingAndStopsNothing(t *testing.T) {
	b := newMailBed(t, 2)
	good := mailFile("mmsafe", "hotmail.com", 1, 20)
	first := b.upload("good", good...)
	b.runOn([]int{2}, 200, 20*time.Second, func() bool { return b.job(first.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(first.JobID).State, "%s", b.log.text())
	newest := good[19]
	changed := b.addressChangesWhenAsked(2, newest, "mmrefused")
	dead := refusedFile(1, 10)
	b.upload("dead", dead...)
	b.runOn([]int{2}, 200, 20*time.Second, func() bool { return changed() })
	require.True(t, changed(), "the proof was asked, and the address changed while it was in flight\n%s", b.log.text())
	gate := b.gateOf(2)
	assert.Empty(t, gate.MailProofRefused, "no first refusal is noted for a proof of the old address")
	assert.False(t, gate.MailProofPending)
	assert.False(t, gate.Mail.Stopped, "and nothing is stopped\n%s", b.log.text())
	assert.Zero(t, b.mailStops(), "%s", b.log.text())
}

// rowLastError is a row's last error, as the row says it.
func (b *multiBed) rowLastError(jobID, email string) string {
	b.t.Helper()
	var text *string
	require.NoError(b.t, b.db.QueryRow(`SELECT last_error FROM email_validation_rows WHERE job_id = $1 AND email = $2`, jobID, email).Scan(&text))
	if text == nil {
		return ""
	}
	return *text
}

// F7: a late stall of the old address never rests the new one. A check is in flight at the server's address while another process sees the new address;
// it comes back with no answer (a stall of the old address), and then one stall at the new address: two stalls, but only the second is the new address's,
// so the server does not rest.
func TestServers_ALateStallOfTheOldAddressNeverRestsTheNewOne(t *testing.T) {
	b := newMultiBed(t, 2, defaultEvSettings())
	b.controlsGood()
	late := "noanswer1@gmail.com"
	changed := b.addressChangesInTheSettingsWhenAsked(2, late, "noanswer")
	b.upload("late", late, "noanswer2@icloud.com")
	b.runOn([]int{2}, 1, 20*time.Second, nil) // the in-flight check: its address changes, and it comes back with no answer
	require.True(t, changed(), "the address changed while the check was in flight\n%s", b.log.text())
	rest, _ := b.restOf(2)
	assert.Nil(t, rest, "one stall, and it is the old address's")
	b.runOn([]int{2}, 1, 20*time.Second, nil) // a stall at the new address
	rest, _ = b.restOf(2)
	assert.Nil(t, rest, "the late one counted for nothing: one stall at the new address rests nobody\n%s", b.log.text())
	// A second stall at the new address does rest it (the rule itself is as it was).
	b.runOn([]int{2}, 12, 20*time.Second, func() bool { r, _ := b.restOf(2); return r != nil })
	rest, _ = b.restOf(2)
	assert.NotNil(t, rest, "a second stall at the new address rests it\n%s", b.log.text())
}
