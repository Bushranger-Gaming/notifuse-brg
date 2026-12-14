package repository

// Round 9, point 2 (way E): the slot's own statement. The gate's burst belongs to the control inbox: a person's start (Person) is made only when the excess
// after it is nothing, so the burst is free for the control that follows an "invalid" (Borrow), which uses it up to the gate's own limit; any other start keeps
// the limit it always had. The control's start is an ordinary start of the replay: a second borrow while it is not repaid is refused, and the next person waits
// until the bucket has drained. Real PostgreSQL (NOTIFUSE_TEST_PG_DSN).

import (
	"context"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailValidationRepo_TheBurstBelongsToTheControlAfterAnInvalid(t *testing.T) {
	repo, _ := newEmailValidationPG(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	server := repo.ForServer(1)
	require.NoError(t, server.EnsureServer(ctx, evWorkspace))
	n := 0
	take := func(at time.Time, group string, person, borrow bool) bool {
		n++
		token := "token-" + string(rune('a'+n))
		slot, err := server.AcquireProbeSlot(ctx, evWorkspace, domain.EmailValidationSlotRequest{
			Now: at, Lane: domain.EmailValidationLanePort25, LanePace: 4, Group: group, GroupPace: 5, GroupWindow: time.Minute,
			Lease: 105 * time.Second, Day: at.Format("2006-01-02"), Token: token, DontCount: !person, Person: person, Borrow: borrow,
		})
		require.NoError(t, err)
		if slot.Acquired {
			require.NoError(t, server.ReleaseProbeSlot(ctx, evWorkspace, token, false)) // the check is over: the lane is free for the next question
		}
		return slot.Acquired
	}

	require.True(t, take(t0, "gmail", true, false), "a person's start in a quiet bucket")
	assert.False(t, take(t0.Add(time.Second), "icloud", true, false), "the next person does not use the burst: he waits a whole interval")
	assert.False(t, take(t0, "control", false, false), "another control at once is refused by the margin it always had")
	assert.True(t, take(t0, "control", false, true), "the control after an invalid finds the burst free and goes at once")
	assert.False(t, take(t0, "control", false, true), "a second borrow while the first is unrepaid is refused")
	assert.False(t, take(t0.Add(8*time.Second), "control", false, true), "also 8 seconds on")
	assert.False(t, take(t0.Add(16*time.Second), "icloud", true, false), "the next person waits for the bucket to drain: one interval more than after a person alone")
	assert.True(t, take(t0.Add(31*time.Second), "icloud", true, false), "and goes when it has")
}
