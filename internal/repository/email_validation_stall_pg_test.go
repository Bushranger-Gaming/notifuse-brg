package repository

// R14: the stalls of a server's port 25 and its rest, on the server's own row. Two stalls within ten minutes rest it five minutes; a stall older than ten
// minutes is no longer counted; the try after the rest ends it or rests it again. Real PostgreSQL (NOTIFUSE_TEST_PG_DSN).

import (
	"context"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailValidationRepo_TwoStallsWithinTenMinutesRestTheServerFiveMinutes(t *testing.T) {
	repo, _ := newEmailValidationPG(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	one, two := repo.ForServer(1), repo.ForServer(2)
	require.NoError(t, two.EnsureServer(ctx, evWorkspace))

	began, _, err := one.NoteStall(ctx, evWorkspace, t0)
	require.NoError(t, err)
	assert.False(t, began, "the first stall rests nobody")
	began, until, err := one.NoteStall(ctx, evWorkspace, t0.Add(9*time.Minute))
	require.NoError(t, err)
	require.True(t, began, "9 minutes apart")
	assert.True(t, until.Equal(t0.Add(14*time.Minute)), "5 minutes from the second stall: %s", until)
	g, err := one.GateState(ctx, evWorkspace, t0.Format("2006-01-02"))
	require.NoError(t, err)
	require.NotNil(t, g.RestingUntil)
	assert.True(t, g.RestingUntil.Equal(until))
	assert.Zero(t, g.RestBadTries)
	g2, err := two.GateState(ctx, evWorkspace, t0.Format("2006-01-02"))
	require.NoError(t, err)
	assert.Nil(t, g2.RestingUntil, "another server's row is its own")

	// A stall that comes while it rests (a check that was in flight) changes nothing.
	began, same, err := one.NoteStall(ctx, evWorkspace, t0.Add(10*time.Minute))
	require.NoError(t, err)
	assert.False(t, began)
	assert.True(t, same.Equal(until))

	// 11 minutes apart: no rest, and the old one is not counted any more ("not necessarily in a row": a third stall within ten of the second does).
	began, _, err = two.NoteStall(ctx, evWorkspace, t0)
	require.NoError(t, err)
	assert.False(t, began)
	began, _, err = two.NoteStall(ctx, evWorkspace, t0.Add(11*time.Minute))
	require.NoError(t, err)
	assert.False(t, began, "11 minutes apart")
	began, _, err = two.NoteStall(ctx, evWorkspace, t0.Add(20*time.Minute))
	require.NoError(t, err)
	assert.True(t, began, "the second and the third are 9 minutes apart")
}

func TestEmailValidationRepo_TheTryAfterTheRestEndsItOrRestsAgain(t *testing.T) {
	repo, _ := newEmailValidationPG(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	day := t0.Format("2006-01-02")
	server := repo.ForServer(1)
	_, _, err := server.NoteStall(ctx, evWorkspace, t0)
	require.NoError(t, err)
	_, readUntil, err := server.NoteStall(ctx, evWorkspace, t0.Add(time.Minute))
	require.NoError(t, err)

	for want := 1; want <= 3; want++ {
		at := t0.Add(time.Duration(want) * 10 * time.Minute)
		bad, applied, err := server.RestTried(ctx, evWorkspace, readUntil, false, at)
		require.NoError(t, err)
		assert.True(t, applied)
		assert.Equal(t, want, bad, "bad tries in a row")
		g, err := server.GateState(ctx, evWorkspace, day)
		require.NoError(t, err)
		require.NotNil(t, g.RestingUntil)
		assert.True(t, g.RestingUntil.Equal(at.Add(domain.EmailValidationStallRest)), "5 minutes more, from the try")
		assert.Equal(t, want, g.RestBadTries)
		readUntil = *g.RestingUntil
	}
	bad, applied, err := server.RestTried(ctx, evWorkspace, readUntil, true, t0.Add(time.Hour))
	require.NoError(t, err)
	assert.True(t, applied)
	assert.Zero(t, bad)
	g, err := server.GateState(ctx, evWorkspace, day)
	require.NoError(t, err)
	assert.Nil(t, g.RestingUntil, "the good try ends the rest")
	assert.Zero(t, g.RestBadTries)

	// The count of stalls begins at zero: one stall rests nobody.
	began, _, err := server.NoteStall(ctx, evWorkspace, t0.Add(time.Hour+time.Second))
	require.NoError(t, err)
	assert.False(t, began)

	// A try of a row that does not rest (a late answer) is left as it is, and is no bad try.
	bad, applied, err = server.RestTried(ctx, evWorkspace, readUntil, false, t0.Add(2*time.Hour))
	require.NoError(t, err)
	assert.False(t, applied)
	assert.Zero(t, bad)
	g, err = server.GateState(ctx, evWorkspace, day)
	require.NoError(t, err)
	assert.Nil(t, g.RestingUntil)
	assert.Zero(t, g.RestBadTries)
}

// F2: two workers read the same expired rest and each asks its recovery question. One of the two results is written; the other's changes nothing and is
// no bad try, whichever kind it is: a late "bad" never rests a server that the first one has put to work, a late "good" never ends a rest that the
// first one has moved, and the second of two bad ones is not counted a second time.
func TestEmailValidationRepo_TwoWorkersThatReadTheSameExpiredRestRecordOneRecovery(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	day := t0.Format("2006-01-02")
	for name, c := range map[string]struct {
		first, second bool // good?
		restsAfter    bool
		badAfter      int
	}{
		"bad, then bad":   {false, false, true, 1},
		"bad, then good":  {false, true, true, 1},
		"good, then bad":  {true, false, false, 0},
		"good, then good": {true, true, false, 0},
	} {
		t.Run(name, func(t *testing.T) {
			repo, _ := newEmailValidationPG(t)
			server := repo.ForServer(1)
			_, _, err := server.NoteStall(ctx, evWorkspace, t0)
			require.NoError(t, err)
			_, read, err := server.NoteStall(ctx, evWorkspace, t0.Add(time.Minute))
			require.NoError(t, err)
			_, firstApplied, err := server.RestTried(ctx, evWorkspace, read, c.first, t0.Add(10*time.Minute))
			require.NoError(t, err)
			require.True(t, firstApplied, "the first result is written")
			bad, secondApplied, err := server.RestTried(ctx, evWorkspace, read, c.second, t0.Add(10*time.Minute+time.Second))
			require.NoError(t, err)
			assert.False(t, secondApplied, "the second read the same rest: its result changes nothing")
			assert.Zero(t, bad, "and is no bad try")
			g, err := server.GateState(ctx, evWorkspace, day)
			require.NoError(t, err)
			assert.Equal(t, c.restsAfter, g.RestingUntil != nil)
			assert.Equal(t, c.badAfter, g.RestBadTries, "one recovery is recorded")
		})
	}
}
