package service_test

// Round 6, G7: the final "no" of the Microsoft mail lane counts per server, whoever decides it. A refusal that a later good answer confirmed is decided by the
// housekeeping of the server that refused it (not by a check), and the decision names that server, so the day's final noes of that server's row say it.
// Real PostgreSQL, the real worker, a fake checker per server.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServers_G7_TheFinalNoOfTheMailLaneIsCountedForTheServerThatRefused(t *testing.T) {
	b := newMailBed(t, 2)
	person := "mmrefused1@hotmail.com"
	res := b.upload("final no", person)
	b.seedRow(res.JobID, person, "waiting", domain.EmailValidationReasonMSInvalidConfirmedAgain, 2, intRef(2), 1, b.clock.Now().Add(-time.Minute))
	b.fixCounters(res.JobID)
	b.runOn([]int{2}, 12, 10*time.Second, func() bool { return b.facts(res.JobID, person).State == domain.EmailValidationRowRejected })
	f := b.facts(res.JobID, person)
	require.Equal(t, domain.EmailValidationRowRejected, f.State, "the housekeeping of server 2 decided it\n%s", b.log.text())
	assert.Equal(t, domain.EmailValidationReasonInvalid, f.Reason)
	assert.Zero(t, b.probes[2].askedFor(person), "without a check: it was decided on the confirmation")

	counts, err := b.repo.ServerDayCounts(b.ctx, evWS, b.clock.Now().UTC().Format("2006-01-02"))
	require.NoError(t, err)
	assert.Equal(t, 1, counts[2][domain.EmailValidationPaceMicrosoftMail].Noes, "the final no is server 2's: %+v", counts)
	assert.Zero(t, counts[1][domain.EmailValidationPaceMicrosoftMail].Noes, "and nobody else's")
}
