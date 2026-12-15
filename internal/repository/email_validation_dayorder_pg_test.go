package repository

// Round 5, B4: the order of locks once more. The day counts (email_validation_server_days) are written after the jobs are locked and their counters
// moved, in every transaction: state rows, jobs by id, job counters, day counts. A decision that stays in the same job as another one that comes back
// "invalid", for the same server, provider and day, used to write the day's row first and lock the job after it, while the other locked the job first and
// then wanted the day's row. Real PostgreSQL (NOTIFUSE_TEST_PG_DSN); PostgreSQL ends one of two statements that wait for each other with "deadlock
// detected", and the test demands none, in 50 rounds.

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailValidationRepo_ATimeoutAndARefusalOfTheSameJobProviderAndDayNeverWaitForEachOther(t *testing.T) {
	c := newCrossedJobs(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	later := at.Add(time.Hour)
	for round := 1; round <= lockOrderRounds; round++ {
		// Two people of one job, both at Gmail, both to be asked by port 25 now.
		for _, id := range []int64{c.x1, c.x2} {
			_, err := c.db.Exec(`UPDATE email_validation_rows SET state = 'waiting', lane = 'port25', provider_group = 'gmail', reason_code = NULL, server = 2,
				first_server = NULL, retry_at = NULL, attempts = 0, checked_at = NULL, last_error = NULL WHERE id = $1`, id)
			require.NoError(t, err)
		}
		c.seedCounters()
		_, err := c.db.Exec(`DELETE FROM email_validation_server_days`)
		require.NoError(t, err)

		var arrived sync.WaitGroup
		arrived.Add(2)
		both := make(chan struct{})
		go func() { arrived.Wait(); close(both) }()
		var order atomic.Int32
		errs := make([]error, 2)
		found := make([]bool, 2)
		var wg sync.WaitGroup
		for i := range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				found[i], errs[i] = c.repo.ForServer(2).ProcessNextProbe(ctx, evWorkspace, at, domain.EmailValidationLanePort25, nil,
					func(row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
						mine := order.Add(1)
						arrived.Done()
						select {
						case <-both:
						case <-time.After(10 * time.Second):
						}
						if mine == 1 {
							// A timeout with the proof given: the person's own try, a second check later.
							return domain.EmailValidationDecision{
								State: domain.EmailValidationRowRetry, Stage: domain.EmailValidationStageProbe, Attempts: 1, RetryAt: &later, CheckedAt: at,
								Day: at.Format("2006-01-02"), ProviderGroup: domain.EmailValidationGroupGmail, Lane: domain.EmailValidationLanePort25, Server: 2, Answered: true,
							}, nil
						}
						d := refusalDecision(2, at)
						d.ProviderGroup, d.Lane = domain.EmailValidationGroupGmail, domain.EmailValidationLanePort25
						return d, nil
					})
			}()
		}
		wg.Wait()
		require.NoError(t, errs[0], "round %d: the first decision", round)
		require.NoError(t, errs[1], "round %d: the second decision", round)
		require.True(t, found[0] && found[1], "round %d: each claimed its own person", round)
		var answers int
		require.NoError(t, c.db.QueryRow(`SELECT COALESCE(SUM(answers), 0) FROM email_validation_server_days WHERE server = 2 AND provider_group = 'gmail'`).Scan(&answers))
		assert.Equal(t, 2, answers, "round %d: both answers are counted for the day", round)
		c.countersAreTheRows(round)
	}
}
