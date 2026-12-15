package repository

// The order of locks of the jobs' counters (round 3, point 3 and C5). Every transaction that moves the counters of more than one job takes the
// locks of the jobs first, in the order of their id, after the state rows: two of them can not wait for each other. Real PostgreSQL
// (NOTIFUSE_TEST_PG_DSN). A deadlock is an error that PostgreSQL ends one of the two statements with ("deadlock detected", 40P01): the tests
// demand none, in 50 rounds.

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const lockOrderRounds = 50

// crossedJobs is two jobs (x, y) with two rows each, which a round puts back. What one server's release or stop moves in y the other's moves in x:
// the order in which the two touch the jobs is crossed, so only a rule for that order keeps them from waiting for each other.
type crossedJobs struct {
	t    *testing.T
	repo domain.EmailValidationRepository
	db   *sql.DB
	x, y string
	// x1, x2, y1, y2 are the ids of the first and second row of each job.
	x1, x2, y1, y2 int64
}

func newCrossedJobs(t *testing.T) *crossedJobs {
	t.Helper()
	repo, db := newEmailValidationPG(t)
	c := &crossedJobs{t: t, repo: repo, db: db}
	c.x = evCreate(t, repo, domain.EmailValidationJobUpload, "x", evRows("x", 4, false)).ID
	c.y = evCreate(t, repo, domain.EmailValidationJobUpload, "y", evRows("y", 4, false)).ID
	id := func(job string, n int) int64 {
		var v int64
		require.NoError(t, db.QueryRow(`SELECT id FROM email_validation_rows WHERE job_id = $1 ORDER BY row_number OFFSET $2 LIMIT 1`, job, n).Scan(&v))
		return v
	}
	c.x1, c.x2, c.y1, c.y2 = id(c.x, 0), id(c.x, 1), id(c.y, 0), id(c.y, 1)
	for _, server := range []int{2, 3} {
		require.NoError(t, repo.ForServer(server).EnsureServer(context.Background(), evWorkspace))
	}
	return c
}

// seedRow puts a row back as a waiting row of the mail-server lane with this marker and server.
func (c *crossedJobs) seedRow(id int64, reason string, server int, retryAt *time.Time) {
	c.t.Helper()
	_, err := c.db.Exec(`UPDATE email_validation_rows SET state = 'waiting', lane = 'ms_mail', provider_group = 'microsoft', reason_code = $2, server = $3,
		first_server = NULL, retry_at = $4, attempts = 0, checked_at = NULL WHERE id = $1`, id, reason, server, retryAt)
	require.NoError(c.t, err)
}

// seedCounters makes the stored counters the rows' own, as a round starts, and the lane's state as a round of the test needs it.
func (c *crossedJobs) seedCounters() {
	c.t.Helper()
	_, err := c.db.Exec(`
		UPDATE email_validation_jobs j SET state = 'running',
			n_staged = (SELECT COUNT(*) FROM email_validation_rows r WHERE r.job_id = j.id AND r.state = 'staged'),
			n_waiting = (SELECT COUNT(*) FROM email_validation_rows r WHERE r.job_id = j.id AND r.state = 'waiting'),
			n_retry = (SELECT COUNT(*) FROM email_validation_rows r WHERE r.job_id = j.id AND r.state = 'retry')
		WHERE j.id IN ($1, $2)`, c.x, c.y)
	require.NoError(c.t, err)
	_, err = c.db.Exec(`UPDATE email_validation_state SET mail_stopped = FALSE, mail_invalid_streak = 0, mail_rest_until = NULL, mail_rest_hours = 0,
		mail_proof_pending = FALSE WHERE id IN (2, 3)`)
	require.NoError(c.t, err)
}

// countersAreTheRows: the counters of both jobs are what their rows say.
func (c *crossedJobs) countersAreTheRows(round int) {
	c.t.Helper()
	for _, job := range []string{c.x, c.y} {
		var staged, waiting, retry, rowStaged, rowWaiting, rowRetry int
		require.NoError(c.t, c.db.QueryRow(`SELECT n_staged, n_waiting, n_retry FROM email_validation_jobs WHERE id = $1`, job).Scan(&staged, &waiting, &retry))
		require.NoError(c.t, c.db.QueryRow(`SELECT COUNT(*) FILTER (WHERE state = 'staged'), COUNT(*) FILTER (WHERE state = 'waiting'), COUNT(*) FILTER (WHERE state = 'retry')
			FROM email_validation_rows WHERE job_id = $1`, job).Scan(&rowStaged, &rowWaiting, &rowRetry))
		assert.Equal(c.t, []int{rowStaged, rowWaiting, rowRetry}, []int{staged, waiting, retry}, "round %d, job %s: the counters are the rows' own", round, job)
	}
}

func (c *crossedJobs) stateOf(id int64) (state, reason string) {
	c.t.Helper()
	var r sql.NullString
	require.NoError(c.t, c.db.QueryRow(`SELECT state, reason_code FROM email_validation_rows WHERE id = $1`, id).Scan(&state, &r))
	return state, r.String
}

// C5: two releases at once, each moving second waits in one job and second confirmations in the other, in the opposite order. ReleaseServer takes
// the second waits first and the second confirmations after them: server 2's are in x then y, server 3's in y then x. Without one order of locks
// for the jobs the two wait for each other in nearly every round.
func TestEmailValidationRepo_TwoReleasesWithCrossedJobsNeverWaitForEachOther(t *testing.T) {
	c := newCrossedJobs(t)
	ctx := context.Background()
	for round := 1; round <= lockOrderRounds; round++ {
		c.seedRow(c.x1, domain.EmailValidationReasonMSInvalidWaitingAgain, 2, nil)
		c.seedRow(c.y1, domain.EmailValidationReasonMSInvalidConfirmedAgain, 2, nil)
		c.seedRow(c.y2, domain.EmailValidationReasonMSInvalidWaitingAgain, 3, nil)
		c.seedRow(c.x2, domain.EmailValidationReasonMSInvalidConfirmedAgain, 3, nil)
		c.seedCounters()

		start := make(chan struct{})
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i, server := range []int{2, 3} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, errs[i] = c.repo.ForServer(server).ReleaseServer(ctx, evWorkspace, time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC))
			}()
		}
		close(start)
		wg.Wait()
		require.NoError(t, errs[0], "round %d: server 2's release", round)
		require.NoError(t, errs[1], "round %d: server 3's release", round)
		for _, id := range []int64{c.x1, c.y1, c.y2, c.x2} {
			state, reason := c.stateOf(id)
			assert.Equal(t, "retry", state, "round %d, row %d: a second check again", round, id)
			assert.Equal(t, domain.EmailValidationReasonMSInvalidOnce, reason)
		}
		c.countersAreTheRows(round)
	}
}

// refusalDecision is the decision of a check of this server that was refused, the first refusal, which reaches the limit of 1 and stops the
// lane inside the transaction that writes the row.
func refusalDecision(server int, at time.Time) domain.EmailValidationDecision {
	retry := at.Add(domain.EmailValidationMailInvalidWait)
	return domain.EmailValidationDecision{
		State: domain.EmailValidationRowWaiting, ReasonCode: domain.EmailValidationReasonMSInvalidWaiting, Stage: domain.EmailValidationStageProbe,
		RetryAt: &retry, CheckedAt: at, Day: at.Format("2006-01-02"), ProviderGroup: domain.EmailValidationGroupMicrosoft, Lane: domain.EmailValidationLaneMicrosoftMail,
		Server: server, Answered: true, Refusal: &domain.EmailValidationDecisionRefusal{Limit: 1},
	}
}

// Point 3: two servers, each deciding a refusal of its own that stops its lane, at the same moment. A decision writes its row, counts its refusal
// and stops the lane (which gives back the second confirmations of its server in the OTHER job and moves that job's counters), and writes its own
// job's counters last. Server 2 decides in x and its second confirmation waits in y; server 3 decides in y and its waits in x. The order of locks is
// the state row, the jobs by their id, the counters: neither waits for the other.
func TestEmailValidationRepo_ADecisionWithItsStopAndAStopOfAnotherServerNeverWaitForEachOther(t *testing.T) {
	c := newCrossedJobs(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	later := at.Add(time.Hour)
	for round := 1; round <= lockOrderRounds; round++ {
		c.seedRow(c.x1, domain.EmailValidationReasonMSInvalidConfirmed, 2, nil)         // server 2's first confirmation, decided now (x)
		c.seedRow(c.y2, domain.EmailValidationReasonMSInvalidConfirmedAgain, 2, &later) // server 2's second confirmation in the other job (y)
		c.seedRow(c.y1, domain.EmailValidationReasonMSInvalidConfirmed, 3, nil)         // server 3's first confirmation, decided now (y)
		c.seedRow(c.x2, domain.EmailValidationReasonMSInvalidConfirmedAgain, 3, &later) // server 3's second confirmation in the other job (x)
		c.seedCounters()

		var arrived sync.WaitGroup
		arrived.Add(2)
		both := make(chan struct{})
		go func() { arrived.Wait(); close(both) }()
		errs := make([]error, 2)
		found := make([]bool, 2)
		var wg sync.WaitGroup
		for i, server := range []int{2, 3} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				found[i], errs[i] = c.repo.ForServer(server).ProcessNextProbe(ctx, evWorkspace, at, domain.EmailValidationLaneMailConfirmed, nil,
					func(row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
						// Both have claimed their row: both write their decision at the same moment.
						arrived.Done()
						select {
						case <-both:
						case <-time.After(10 * time.Second):
						}
						return refusalDecision(server, at), nil
					})
			}()
		}
		wg.Wait()
		require.NoError(t, errs[0], "round %d: server 2's decision", round)
		require.NoError(t, errs[1], "round %d: server 3's decision", round)
		require.True(t, found[0] && found[1], "round %d: each server claimed its own row", round)
		// The stops happened (that is what makes the two cross), and gave the second confirmations of the other job back.
		for _, server := range []int{2, 3} {
			var stopped bool
			require.NoError(t, c.db.QueryRow(`SELECT mail_stopped FROM email_validation_state WHERE id = $1`, server).Scan(&stopped))
			assert.True(t, stopped, "round %d: server %d's lane stopped for its refusal", round, server)
		}
		for _, id := range []int64{c.y2, c.x2} {
			state, _ := c.stateOf(id)
			assert.Equal(t, "retry", state, "round %d, row %d: a second confirmation of a stopped server is a second check again", round, id)
		}
		c.countersAreTheRows(round)
	}
}
