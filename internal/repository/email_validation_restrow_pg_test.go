package repository

// Round 6, F4 and G1: a stall never costs a person a try. The person whose check began a rest is kept with it and charged that check as one try when the
// first question after the rest is good; a row whose check stalled goes to the back of its line. Real PostgreSQL (NOTIFUSE_TEST_PG_DSN).

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runningWaiting puts the rows of the jobs in the state of a running job whose rows wait for port 25.
func runningWaiting(t *testing.T, db *sql.DB, jobs ...string) {
	t.Helper()
	for _, job := range jobs {
		_, err := db.Exec(`UPDATE email_validation_rows SET state = 'waiting', lane = 'port25', provider_group = 'other', attempts = 0 WHERE job_id = $1`, job)
		require.NoError(t, err)
		_, err = db.Exec(`UPDATE email_validation_jobs j SET state = 'running', n_staged = 0, n_retry = 0,
			n_waiting = (SELECT COUNT(*) FROM email_validation_rows r WHERE r.job_id = j.id AND r.state = 'waiting') WHERE j.id = $1`, job)
		require.NoError(t, err)
	}
}

func rowIDOf(t *testing.T, db *sql.DB, email string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, db.QueryRow(`SELECT id FROM email_validation_rows WHERE email = $1`, email).Scan(&id))
	return id
}

// stallingDecision leaves the row as it was and says its check stalled.
func stallingDecision(at time.Time) domain.EmailValidationDecision {
	return domain.EmailValidationDecision{StalledAt: at}
}

// G1: the rows whose check stalled are asked after every row of every job whose check did not, the oldest stall first; a decision of the row brings it
// back to its place (its stall is forgotten).
func TestEmailValidationRepo_ARowWhoseCheckStalledGoesToTheBackOfItsLine(t *testing.T) {
	repo, db := newEmailValidationPG(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	first := evCreate(t, repo, domain.EmailValidationJobUpload, "first", evRows("a", 3, false)).ID
	second := evCreate(t, repo, domain.EmailValidationJobUpload, "second", evRows("b", 2, false)).ID
	runningWaiting(t, db, first, second)
	server := repo.ForServer(1)
	require.NoError(t, server.EnsureServer(ctx, evWorkspace))

	claim := func(decide func(domain.EmailValidationClaimedRow) domain.EmailValidationDecision) string {
		t.Helper()
		var got string
		found, err := server.ProcessNextProbe(ctx, evWorkspace, at, domain.EmailValidationLanePort25, nil, func(row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
			got = row.Email
			return decide(row), nil
		})
		require.NoError(t, err)
		require.True(t, found)
		return got
	}
	stall := func(n int) func(domain.EmailValidationClaimedRow) domain.EmailValidationDecision {
		return func(domain.EmailValidationClaimedRow) domain.EmailValidationDecision {
			return stallingDecision(at.Add(time.Duration(n) * time.Second))
		}
	}
	// The first row of the first job stalls, then the second row.
	assert.Equal(t, "a0@example.test", claim(stall(1)))
	assert.Equal(t, "a1@example.test", claim(stall(2)))
	// The same order is what NextProbeOrder reports for the tie of two lanes: the rows that never stalled come first there too.
	order, ok, err := server.NextProbeOrder(ctx, evWorkspace, at, domain.EmailValidationLanePort25, nil)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, rowIDOf(t, db, "a2@example.test"), order.RowID)
	// Then every row that never stalled, in the order of the file and of the jobs, however old the job of the stalled rows is...
	decided := func(domain.EmailValidationClaimedRow) domain.EmailValidationDecision {
		return domain.EmailValidationDecision{State: domain.EmailValidationRowApproved, Result: domain.EmailValidationResultSafe, Attempts: 1, CheckedAt: at,
			Day: "2026-12-14", ProviderGroup: domain.EmailValidationGroupOther, Lane: domain.EmailValidationLanePort25, Stage: domain.EmailValidationStageProbe, Server: 1, Answered: true}
	}
	assert.Equal(t, "a2@example.test", claim(decided))
	assert.Equal(t, "b0@example.test", claim(decided))
	assert.Equal(t, "b1@example.test", claim(decided))
	// ...and only then the rows that stalled, the oldest stall first.
	assert.Equal(t, "a0@example.test", claim(stall(3)))
	assert.Equal(t, "a1@example.test", claim(stall(4)), "a0 stalled again, so a1's stall is the older")
	assert.Equal(t, "a0@example.test", claim(stall(5)))

	// A decision of the row brings it back to its place: the stall is forgotten.
	assert.Equal(t, "a1@example.test", claim(func(domain.EmailValidationClaimedRow) domain.EmailValidationDecision {
		retryAt := at.Add(time.Hour)
		return domain.EmailValidationDecision{State: domain.EmailValidationRowRetry, RetryAt: &retryAt, Attempts: 1, CheckedAt: at, Day: "2026-12-14",
			ProviderGroup: domain.EmailValidationGroupOther, Lane: domain.EmailValidationLanePort25, Reason: "no answer", Stage: domain.EmailValidationStageProbe}
	}))
	var stalled sql.NullTime
	require.NoError(t, db.QueryRow(`SELECT stalled_at FROM email_validation_rows WHERE email = 'a1@example.test'`).Scan(&stalled))
	assert.False(t, stalled.Valid, "a row that is decided is no longer at the back")
	require.NoError(t, db.QueryRow(`SELECT stalled_at FROM email_validation_rows WHERE email = 'a0@example.test'`).Scan(&stalled))
	assert.True(t, stalled.Valid, "and the others keep theirs")
}

// F4: the rest keeps the person whose check began it; only while the rest is the one that was read; and the first good question after it charges him,
// once, if his tries are still the ones he had.
func TestEmailValidationRepo_ThePersonWhoseCheckBeganTheRestIsChargedOnceAndOnlyWhileHisTriesAreTheSame(t *testing.T) {
	repo, db := newEmailValidationPG(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	day := t0.Format("2006-01-02")
	job := evCreate(t, repo, domain.EmailValidationJobUpload, "rest", evRows("p", 3, false)).ID
	runningWaiting(t, db, job)
	server := repo.ForServer(1)
	person := rowIDOf(t, db, "p0@example.test")

	_, _, err := server.NoteStall(ctx, evWorkspace, t0)
	require.NoError(t, err)
	began, until, err := server.NoteStall(ctx, evWorkspace, t0.Add(time.Minute))
	require.NoError(t, err)
	require.True(t, began)

	// A rest that is not the one named is no rest of the person; the right one keeps him, and the first person kept is the one kept.
	require.NoError(t, server.NoteRestRow(ctx, evWorkspace, until.Add(time.Second), person, 0))
	g, err := server.GateState(ctx, evWorkspace, day)
	require.NoError(t, err)
	assert.Zero(t, g.RestRowID, "another rest's end names nobody here")
	require.NoError(t, server.NoteRestRow(ctx, evWorkspace, until, person, 0))
	require.NoError(t, server.NoteRestRow(ctx, evWorkspace, until, rowIDOf(t, db, "p1@example.test"), 0))
	g, err = server.GateState(ctx, evWorkspace, day)
	require.NoError(t, err)
	assert.Equal(t, person, g.RestRowID)
	assert.Zero(t, g.RestRowTries)

	// A bad question after the rest keeps him for the next; a good one ends the rest and forgets him.
	_, applied, err := server.RestTried(ctx, evWorkspace, until, domain.EmailValidationRestAnswerNone, t0.Add(6*time.Minute))
	require.NoError(t, err)
	require.True(t, applied)
	g, err = server.GateState(ctx, evWorkspace, day)
	require.NoError(t, err)
	assert.Equal(t, person, g.RestRowID, "a bad try keeps him")
	assert.Equal(t, 1, g.RestBadTries)
	read := *g.RestingUntil
	_, applied, err = server.RestTried(ctx, evWorkspace, read, domain.EmailValidationRestAnswerGood, t0.Add(12*time.Minute))
	require.NoError(t, err)
	require.True(t, applied)
	g, err = server.GateState(ctx, evWorkspace, day)
	require.NoError(t, err)
	assert.Zero(t, g.RestRowID, "the rest is over: he is not kept any more")

	// A new rest forgets whoever the old one kept.
	require.NoError(t, server.NoteRestRow(ctx, evWorkspace, until, person, 0)) // not a rest any more: nothing is written
	g, err = server.GateState(ctx, evWorkspace, day)
	require.NoError(t, err)
	assert.Zero(t, g.RestRowID)

	charged := func(rowID int64, tries int) (bool, int) {
		calls := 0
		ok, err := server.ChargeRestRow(ctx, evWorkspace, rowID, tries, func(row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
			calls++
			retryAt := t0.Add(time.Hour)
			return domain.EmailValidationDecision{State: domain.EmailValidationRowRetry, RetryAt: &retryAt, Attempts: row.Attempts + 1, CheckedAt: t0, Day: day,
				ProviderGroup: domain.EmailValidationGroupOther, Lane: domain.EmailValidationLanePort25, Reason: "no answer", Stage: domain.EmailValidationStageProbe, Server: 1}, nil
		})
		require.NoError(t, err)
		return ok, calls
	}
	// His tries are not the ones he had: another server decided him meanwhile. Nothing is charged, nothing is asked of the charge.
	ok, calls := charged(person, 1)
	assert.False(t, ok)
	assert.Zero(t, calls)
	// A row held by another worker is skipped, never waited for.
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = tx.Exec(`SELECT id FROM email_validation_rows WHERE id = $1 FOR UPDATE`, person)
	require.NoError(t, err)
	ok, calls = charged(person, 0)
	assert.False(t, ok)
	assert.Zero(t, calls)
	require.NoError(t, tx.Rollback())
	// Otherwise he is charged: the decision is the one the charge gave, with the counters of his job moved by it, once.
	ok, calls = charged(person, 0)
	assert.True(t, ok)
	assert.Equal(t, 1, calls)
	var state string
	var attempts int
	require.NoError(t, db.QueryRow(`SELECT state, attempts FROM email_validation_rows WHERE id = $1`, person).Scan(&state, &attempts))
	assert.Equal(t, domain.EmailValidationRowRetry, state)
	assert.Equal(t, 1, attempts)
	assertCountersMatchRows(t, repo, job)
	ok, calls = charged(person, 0)
	assert.False(t, ok, "a second charge of the same stall finds his tries moved")
	assert.Zero(t, calls)
	// Nor a row of a job that is not running, nor one that is not there.
	_, err = db.Exec(`UPDATE email_validation_jobs SET state = 'cancelled' WHERE id = $1`, job)
	require.NoError(t, err)
	ok, _ = charged(rowIDOf(t, db, "p2@example.test"), 0)
	assert.False(t, ok)
	ok, _ = charged(0, 0)
	assert.False(t, ok)
}
