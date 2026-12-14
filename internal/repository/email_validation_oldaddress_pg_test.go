package repository

// Round 5, B2: C1 for every decision of a check. A person who comes back "invalid" from a check asked at the old address of the server is rejected by
// nobody and put on no block list, and a proof that was refused at the old address takes back nothing and stops nothing at the new one. Real PostgreSQL
// (NOTIFUSE_TEST_PG_DSN); the bed is the one of C1 (askedHostBed).

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rejectDecision is what a check of server 2 that said "invalid" comes to when the trust guard holds: the person is rejected as invalid.
func (b *askedHostBed) rejectDecision(row domain.EmailValidationClaimedRow) domain.EmailValidationDecision {
	return domain.EmailValidationDecision{
		RowID: row.ID, Stage: domain.EmailValidationStageProbe, State: domain.EmailValidationRowRejected, ReasonCode: domain.EmailValidationReasonInvalid,
		Reason: "The mailbox does not exist", Attempts: 1, CheckedAt: b.at, Day: b.at.Format("2006-01-02"), ProviderGroup: domain.EmailValidationGroupOther,
		Lane: domain.EmailValidationLanePort25, Server: 2, Answered: true,
	}
}

func (b *askedHostBed) claimAndReject(host string) {
	b.t.Helper()
	found, err := b.repo.ForServer(2).WithAskedHost(host).ProcessNextProbe(context.Background(), evWorkspace, b.at, domain.EmailValidationLanePort25, nil,
		func(row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
			return b.rejectDecision(row), nil
		})
	require.NoError(b.t, err)
	require.True(b.t, found, "a row was claimed")
}

func TestEmailValidationRepo_AnInvalidOfACheckAskedAtTheOldAddressRejectsNobody(t *testing.T) {
	b := newAskedHostBed(t)
	b.exec(`UPDATE email_validation_rows SET state = 'waiting', lane = 'port25', provider_group = 'other' WHERE id = $1`, b.ids[0])
	b.counters()
	before := b.rowText(b.ids[0])
	b.claimAndReject(oldAddress)
	var state sql.NullString
	var attempts int
	var lastError sql.NullString
	require.NoError(t, b.db.QueryRow(`SELECT state, attempts, last_error FROM email_validation_rows WHERE id = $1`, b.ids[0]).Scan(&state, &attempts, &lastError))
	assert.Equal(t, "waiting", state.String, "nobody is rejected on an answer of the old address")
	assert.Zero(t, attempts, "no try is used")
	assert.Contains(t, lastError.String, "address changed")
	b.exec(`UPDATE email_validation_rows SET last_error = NULL WHERE id = $1`, b.ids[0])
	assert.Equal(t, before, b.rowText(b.ids[0]), "the row is as it was claimed")
	assertCountersMatchRows(t, b.repo, b.job)
	var daily int
	require.NoError(t, b.db.QueryRow(`SELECT COALESCE(SUM(noes), 0) FROM email_validation_server_days`).Scan(&daily))
	assert.Zero(t, daily, "no final no is counted for the server")

	// The same answer asked at the address the row last asked through is the reject it always was.
	b.claimAndReject(newAddress)
	require.NoError(t, b.db.QueryRow(`SELECT state FROM email_validation_rows WHERE id = $1`, b.ids[0]).Scan(&state))
	assert.Equal(t, "rejected", state.String)
	assertCountersMatchRows(t, b.repo, b.job)
}

func TestEmailValidationRepo_ARefusedProofOfTheOldAddressTakesBackNothingAndStopsNothing(t *testing.T) {
	ctx := context.Background()
	b := newAskedHostBed(t)
	stale := b.repo.ForServer(2).WithAskedHost(oldAddress)
	good := b.repo.ForServer(2).WithAskedHost(newAddress)
	// A young note that a refused proof would take back.
	b.exec(`UPDATE email_validation_rows SET state = 'retry', lane = 'ms_mail', provider_group = 'microsoft', reason_code = $2, first_server = 2, server = 2, attempts = 1, retry_at = $3 WHERE id = $1`,
		b.ids[0], domain.EmailValidationReasonMSInvalidOnce, b.at.Add(time.Hour))
	b.counters()
	rowBefore, stateBefore := b.rowText(b.ids[0]), b.stateText(2)

	require.NoError(t, stale.NoteMailProofRefused(ctx, evWorkspace, "mmsafe1@hotmail.com", b.at))
	stop, err := stale.StopLane(ctx, evWorkspace, domain.EmailValidationLaneMicrosoftMail, b.at, domain.EmailValidationMailStopRefusalsText(6), domain.EmailValidationLaneRests{})
	require.NoError(t, err)
	assert.False(t, stop.Stopped, "a refused proof of the old address stops nothing")
	assert.Equal(t, rowBefore, b.rowText(b.ids[0]), "and takes back nothing")
	assert.Equal(t, stateBefore, b.stateText(2), "the server's row is as it was: no first refusal is pending")

	// At the address the row last asked through it is what it always was.
	require.NoError(t, good.NoteMailProofRefused(ctx, evWorkspace, "mmsafe1@hotmail.com", b.at))
	var pending bool
	var refused sql.NullString
	require.NoError(t, b.db.QueryRow(`SELECT mail_proof_pending, mail_proof_refused FROM email_validation_state WHERE id = 2`).Scan(&pending, &refused))
	assert.True(t, pending)
	assert.Equal(t, "mmsafe1@hotmail.com", refused.String)
	stop, err = good.StopLane(ctx, evWorkspace, domain.EmailValidationLaneMicrosoftMail, b.at, domain.EmailValidationMailStopRefusalsText(6), domain.EmailValidationLaneRests{})
	require.NoError(t, err)
	assert.True(t, stop.Stopped)

	// And a repository that was told no address is never "another".
	require.NoError(t, b.repo.ForServer(1).EnsureServer(ctx, evWorkspace))
	stop, err = b.repo.ForServer(1).StopLane(ctx, evWorkspace, domain.EmailValidationLaneMicrosoftMail, b.at, domain.EmailValidationMailStopRefusalsText(6), domain.EmailValidationLaneRests{})
	require.NoError(t, err)
	assert.True(t, stop.Stopped)
}
