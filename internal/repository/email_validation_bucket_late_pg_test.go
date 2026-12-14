package repository

// Round 5, B9: the bucket reads every start of the slot, also one stamped a little later than the moment of the request that asks (a request that waited
// for the lock of the state row carries a moment from before the start of the request in front of it), and the start it stores is never earlier than
// the last one. Real PostgreSQL (NOTIFUSE_TEST_PG_DSN).

import (
	"context"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailValidationRepo_TheBucketReadsAStartStampedLaterThanTheRequestsOwnMoment(t *testing.T) {
	repo, db := newEmailValidationPG(t)
	base := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	port25 := domain.EmailValidationLanePort25
	ctx := context.Background()
	// Two starts the request in front of ours wrote, stamped 1 and 2 seconds after the moment our request carries: at 4 a minute the bucket is spent.
	require.NoError(t, repo.ForServer(1).EnsureServer(ctx, evWorkspace))
	for _, seconds := range []int{1, 2} {
		_, err := db.Exec(`INSERT INTO email_validation_pace_starts (started_at, lane, provider_group, server) VALUES ($1, 'port25', 'gmail', 1)`, base.Add(time.Duration(seconds)*time.Second))
		require.NoError(t, err)
	}
	assert.False(t, slotAt(t, repo, 1, port25, 4, base, false), "a start at the moment of a request that waited is not the third of three at once: the bucket knows the two that came after it")

	// And a start that is allowed is stored at the moment it was allowed at, never earlier than the last one.
	require.NoError(t, repo.ForServer(1).EnsureServer(ctx, evWorkspace))
	assert.True(t, slotAt(t, repo, 1, port25, 4, base.Add(20*time.Second), false), "20 seconds after: the bucket is open")
	rows, err := db.Query(`SELECT started_at FROM email_validation_pace_starts WHERE server = 1 AND lane = 'port25' ORDER BY ctid`) // the order they were written in
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var last time.Time
	for rows.Next() {
		var at time.Time
		require.NoError(t, rows.Scan(&at))
		assert.False(t, at.Before(last), "the starts of the slot never go back: %s after %s", at, last)
		last = at
	}
	require.NoError(t, rows.Err())
}

// A request whose moment is before the last start is counted from that start: it is not let through at once as a start of its own moment.
func TestEmailValidationRepo_ARequestThatWaitedIsCountedFromTheLastStart(t *testing.T) {
	repo, db := newEmailValidationPG(t)
	base := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	port25 := domain.EmailValidationLanePort25
	assert.True(t, slotAt(t, repo, 1, port25, 1, base.Add(30*time.Second), false), "the request in front of ours: a start at 30 seconds")
	// At one a minute a start 5 seconds before it is no start of the minute that follows: the bucket reads the one at 30 s and refuses.
	assert.False(t, slotAt(t, repo, 1, port25, 1, base.Add(25*time.Second), false), "a request with the moment of 5 seconds before the last start")
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM email_validation_pace_starts WHERE server = 1`).Scan(&n))
	assert.Equal(t, 1, n, "and writes nothing")
}
