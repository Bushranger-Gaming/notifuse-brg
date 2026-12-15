package repository

// Round 6, F1: the addresses are locked first in every decision path. A final "invalid" locked the jobs (its own, and the job of any second
// confirmation waiting on its server) before the address of its person, while a "full mailbox" took the address before its job: two uploads of one
// address, the second with a second confirmation waiting on server 1, waited for each other. Real PostgreSQL (NOTIFUSE_TEST_PG_DSN); PostgreSQL ends one of
// two statements that wait for each other with "deadlock detected", and the test demands none, in 50 rounds.

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailValidationRepo_AnInvalidAndAFullMailboxOfOneAddressNeverWaitForEachOther(t *testing.T) {
	repo, db := newEmailValidationPG(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	const shared = "same.person@example.test"
	x := evCreate(t, repo, domain.EmailValidationJobUpload, "x", evRows("x", 1, false)).ID
	y := evCreate(t, repo, domain.EmailValidationJobUpload, "y", evRows("y", 2, false)).ID
	id := func(job string, n int) int64 {
		var v int64
		require.NoError(t, db.QueryRow(`SELECT id FROM email_validation_rows WHERE job_id = $1 ORDER BY row_number OFFSET $2 LIMIT 1`, job, n).Scan(&v))
		return v
	}
	a, b, c := id(x, 0), id(y, 0), id(y, 1) // a (job x) and b (job y) are the same address; c waits for a second confirmation of server 1, in job y
	require.NoError(t, repo.ForServer(1).EnsureServer(ctx, evWorkspace))
	for round := 1; round <= lockOrderRounds; round++ {
		_, err := db.Exec(`UPDATE email_validation_rows SET email = $2, state = 'waiting', lane = 'port25', provider_group = 'other', reason_code = NULL, server = 1,
			first_server = NULL, retry_at = NULL, attempts = 0, checked_at = NULL, last_error = NULL WHERE id = ANY($1)`, pq.Array([]int64{a, b}), shared)
		require.NoError(t, err)
		_, err = db.Exec(`UPDATE email_validation_rows SET state = 'waiting', lane = 'ms_mail', provider_group = 'microsoft', reason_code = $2, server = 1,
			first_server = 1, retry_at = $3, attempts = 1 WHERE id = $1`, c, domain.EmailValidationReasonMSInvalidConfirmedAgain, at.Add(time.Hour))
		require.NoError(t, err)
		_, err = db.Exec(`UPDATE email_validation_jobs j SET state = 'running',
			n_waiting = (SELECT COUNT(*) FROM email_validation_rows r WHERE r.job_id = j.id AND r.state = 'waiting'), n_retry = 0, n_staged = 0 WHERE j.id IN ($1, $2)`, x, y)
		require.NoError(t, err)
		_, err = db.Exec(`DELETE FROM email_suppressions`)
		require.NoError(t, err)

		var arrived sync.WaitGroup
		arrived.Add(2)
		both := make(chan struct{})
		go func() { arrived.Wait(); close(both) }()
		errs := make([]error, 2)
		found := make([]bool, 2)
		var wg sync.WaitGroup
		for i := range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				found[i], errs[i] = repo.ForServer(1).ProcessNextProbe(ctx, evWorkspace, at, domain.EmailValidationLanePort25, nil,
					func(row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
						arrived.Done()
						select {
						case <-both:
						case <-time.After(10 * time.Second):
						}
						reason := domain.EmailValidationReasonFullMailbox
						if row.JobID == x {
							reason = domain.EmailValidationReasonInvalid // the job whose people the stop of server 1 gives back is the other one
						}
						return domain.EmailValidationDecision{
							State: domain.EmailValidationRowRejected, ReasonCode: reason, Reason: "no", Stage: domain.EmailValidationStageProbe, Attempts: 1, CheckedAt: at,
							Day: at.Format("2006-01-02"), ProviderGroup: domain.EmailValidationGroupOther, Lane: domain.EmailValidationLanePort25, Server: 1, Answered: true,
						}, nil
					})
			}()
		}
		wg.Wait()
		require.NoError(t, errs[0], "round %d: the first decision", round)
		require.NoError(t, errs[1], "round %d: the second decision", round)
		require.True(t, found[0] && found[1], "round %d: each claimed its own person", round)
		var n int
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM email_suppressions WHERE email = $1`, shared).Scan(&n))
		assert.Equal(t, 1, n, "round %d: the address is on the block list once", round)
	}
}
