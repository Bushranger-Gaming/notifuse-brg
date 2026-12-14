package service_test

// Round 6, F8: an "invalid" that was asked at the old address of a server is nothing in the DOUBT path too, not only where it would reject a person (B2). The
// test that the address changed comes before the trust guard's brake and doubt: an answer of the old address adds no doubt to its person, delays nobody (no
// time he is not asked before) and rejects nobody. Real PostgreSQL, the real worker, a fake checker per server.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServers_F8_AnInvalidOfTheOldAddressAddsNoDoubtAndDelaysNobody(t *testing.T) {
	b := newMultiBed(t, 2, defaultEvSettings())
	b.controlsGood()
	invalids := []string{"invalid1@example.test", "invalid2@example.test", "invalid3@example.test", "invalid4@example.test", "invalid5@example.test"}
	sixth := "invalid6@example.test"
	res := b.upload("brake", append(append([]string{}, invalids...), sixth)...)
	// Five invalid answers come back first (each acted on: the group's window was clean), so the brake holds for the sixth.
	b.runOn([]int{2}, 30, 20*time.Second, func() bool { return b.job(res.JobID).Rejected == len(invalids) })
	require.Equal(t, len(invalids), b.job(res.JobID).Rejected, "%s", b.log.text())
	require.Zero(t, b.probes[2].askedFor(sixth))

	// The sixth is asked while another process sees a new address of the server: what the old address answered counts for nothing.
	changed := b.addressChangesInTheSettingsWhenAsked(2, sixth, "")
	b.runOn([]int{2}, 10, 20*time.Second, func() bool { return changed() })
	require.True(t, changed(), "the address changed while the check was in flight\n%s", b.log.text())
	require.Equal(t, 1, b.probes[2].askedFor(sixth))
	f := b.facts(res.JobID, sixth)
	assert.Equal(t, domain.EmailValidationRowWaiting, f.State, "nobody is rejected on an answer of the old address\n%s", b.log.text())
	assert.Zero(t, f.Attempts, "no try is used")
	assert.Nil(t, f.RetryAt, "and he is delayed by nothing: no time he is not asked before")
	assert.Zero(t, b.count(`SELECT doubts FROM email_validation_rows WHERE job_id = $1 AND email = $2`, res.JobID, sixth), "no doubt is added to him")
	assert.Contains(t, b.rowLastError(res.JobID, sixth), "address changed", "the row says why")
}
