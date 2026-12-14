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
	_, _, err = server.NoteStall(ctx, evWorkspace, t0.Add(time.Minute))
	require.NoError(t, err)

	for want := 1; want <= 3; want++ {
		at := t0.Add(time.Duration(want) * 10 * time.Minute)
		bad, err := server.RestTried(ctx, evWorkspace, false, at)
		require.NoError(t, err)
		assert.Equal(t, want, bad, "bad tries in a row")
		g, err := server.GateState(ctx, evWorkspace, day)
		require.NoError(t, err)
		require.NotNil(t, g.RestingUntil)
		assert.True(t, g.RestingUntil.Equal(at.Add(domain.EmailValidationStallRest)), "5 minutes more, from the try")
		assert.Equal(t, want, g.RestBadTries)
	}
	bad, err := server.RestTried(ctx, evWorkspace, true, t0.Add(time.Hour))
	require.NoError(t, err)
	assert.Zero(t, bad)
	g, err := server.GateState(ctx, evWorkspace, day)
	require.NoError(t, err)
	assert.Nil(t, g.RestingUntil, "the good try ends the rest")
	assert.Zero(t, g.RestBadTries)

	// The count of stalls begins at zero: one stall rests nobody.
	began, _, err := server.NoteStall(ctx, evWorkspace, t0.Add(time.Hour+time.Second))
	require.NoError(t, err)
	assert.False(t, began)

	// A try of a row that does not rest (a late answer) leaves it as it is.
	bad, err = server.RestTried(ctx, evWorkspace, false, t0.Add(2*time.Hour))
	require.NoError(t, err)
	assert.Zero(t, bad)
	g, err = server.GateState(ctx, evWorkspace, day)
	require.NoError(t, err)
	assert.Nil(t, g.RestingUntil)
}
