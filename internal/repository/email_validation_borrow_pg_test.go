package repository

// Round 9, point 2 (way E, the narrow borrow): the slot's own statement. A start the bucket refuses only for the margin it keeps back is made when the
// request is the control inbox's after an "invalid" (Borrow), and only then; a second borrow while the first is not repaid is refused, because the start
// that was borrowed is an ordinary start of the replay. Real PostgreSQL (NOTIFUSE_TEST_PG_DSN).

import (
	"context"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailValidationRepo_TheControlAfterAnInvalidMayBorrowTheMarginOnce(t *testing.T) {
	repo, _ := newEmailValidationPG(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	server := repo.ForServer(1)
	require.NoError(t, server.EnsureServer(ctx, evWorkspace))
	n := 0
	take := func(at time.Time, group string, borrow bool) bool {
		n++
		token := "token-" + string(rune('a'+n))
		slot, err := server.AcquireProbeSlot(ctx, evWorkspace, domain.EmailValidationSlotRequest{
			Now: at, Lane: domain.EmailValidationLanePort25, LanePace: 4, Group: group, GroupPace: 5, GroupWindow: time.Minute,
			Lease: 105 * time.Second, Day: at.Format("2006-01-02"), Token: token, DontCount: true, Borrow: borrow,
		})
		require.NoError(t, err)
		if slot.Acquired {
			require.NoError(t, server.ReleaseProbeSlot(ctx, evWorkspace, token, false)) // the check is over: the lane is free for the next question
		}
		return slot.Acquired
	}

	require.True(t, take(t0, "gmail", false), "the person's start, in a full bucket")
	assert.False(t, take(t0, "control", false), "the control at once is refused by the margin the bucket keeps back")
	assert.True(t, take(t0, "control", true), "and takes it when it is the control after an invalid")
	assert.False(t, take(t0, "control", true), "a second borrow while the first is unrepaid is refused")
	assert.False(t, take(t0.Add(8*time.Second), "control", true), "also 8 seconds on")
	assert.False(t, take(t0.Add(15200*time.Millisecond), "gmail", false), "the next start of anybody waits for the margin again: one interval after the borrow")
	assert.True(t, take(t0.Add(16*time.Second), "gmail", false), "and goes when the bucket has drained")
}
