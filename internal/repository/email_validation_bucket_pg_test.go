package repository

// Round 3, point 6: the slot paces the starts as the gate counts them. AcquireProbeSlot keeps, beside the rolling count that stays the hard ceiling, a
// bucket over the starts of the last minutes of the server's port-25 slot (the controls included): two at once, then one at the rate. Real
// PostgreSQL (NOTIFUSE_TEST_PG_DSN).

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// slotAt asks a slot of a lane for a server at a moment, and gives it back at once when it is taken (one probe at a time is the lane's rule, and the
// time between starts is what these tests are about).
func slotAt(t *testing.T, repo domain.EmailValidationRepository, server int, lane string, pace int, at time.Time, dontCount bool) bool {
	t.Helper()
	token := fmt.Sprintf("t%d-%d", server, at.UnixNano())
	slot, err := repo.ForServer(server).AcquireProbeSlot(context.Background(), evWorkspace, domain.EmailValidationSlotRequest{
		Now: at, Lane: lane, LanePace: pace, Group: "gmail", GroupPace: 60, Lease: 30 * time.Second, Day: at.Format("2006-01-02"), Token: token, DontCount: dontCount,
	})
	require.NoError(t, err)
	if slot.Acquired {
		require.NoError(t, repo.ForServer(server).ReleaseProbeSlot(context.Background(), evWorkspace, token, false))
	}
	return slot.Acquired
}

func TestEmailValidationRepo_TheSlotPacesStartsAsTheGateCountsThem(t *testing.T) {
	repo, _ := newEmailValidationPG(t)
	base := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	at := func(seconds float64) time.Time { return base.Add(time.Duration(seconds * float64(time.Second))) }
	port25 := domain.EmailValidationLanePort25
	// At 4 a minute: the first start, then a second only after the bucket has taken off what the first put on (0.76 seconds), and then one each
	// 15.2 seconds. A rolling count of four in any minute would let the second, third and fourth go within three seconds.
	for _, c := range []struct {
		seconds float64
		want    bool
		what    string
	}{
		{0, true, "the first start"},
		{0.2, false, "a second one at once"},
		{1, true, "the second, a second after"},
		{2, false, "a third within three seconds"},
		{8, false, "a third within eight seconds"},
		{15, false, "a third a little under 15 seconds after the second"},
		{16.2, true, "the third, 15.2 seconds after the second"},
		{17, false, "a fourth at once"},
		{31, false, "a fourth 14.8 seconds after"},
		{32, true, "the fourth, 15.8 seconds after"},
	} {
		assert.Equal(t, c.want, slotAt(t, repo, 1, port25, 4, at(c.seconds), false), "%s (at %.1f s)", c.what, c.seconds)
	}
	snapshot, err := repo.ForServer(1).PaceSnapshot(context.Background(), evWorkspace, at(33), map[string]time.Duration{})
	require.NoError(t, err)
	require.Len(t, snapshot.Port25StartTimes, 4, "the starts the bucket is replayed over are in the snapshot, oldest first, for the status and the estimates")
	assert.True(t, snapshot.Port25StartTimes[0].Equal(at(0)))
	opens := domain.EmailValidationBucketOpensAt(snapshot.Port25StartTimes, 4, at(33))
	// A person can no longer use the gate's burst: the estimate is the person's, when the bucket is empty again (60.62 s; it was 46.23 s when it said when a start
	// that may use the burst could go). The starts above are made with the control's limit (no Person), which is as it was.
	assert.InDelta(t, 60.62, opens.Sub(base).Seconds(), 0.05, "the next start the bucket says")
	// Four starts are in the last minute (0, 1, 16.2 and 32): the rolling count stays the hard ceiling, so the slot opens when the first leaves it. At 59.9 s
	// the bucket allows a start (its excess after it is 48, the margin is 950) and the rolling count of four in a minute does not.
	assert.False(t, slotAt(t, repo, 1, port25, 4, at(59.9), false), "the bucket would allow it, the rolling count of four in a minute does not")
	assert.True(t, slotAt(t, repo, 1, port25, 4, at(60.2), false), "the first start has left the minute: allowed")
	assert.True(t, opens.After(at(60.2)), "and the person's estimate is after it: the bucket, not the count, is what he waits for")
}

func TestEmailValidationRepo_TheBucketIsPerServerAndForPort25Only(t *testing.T) {
	repo, _ := newEmailValidationPG(t)
	base := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	require.True(t, slotAt(t, repo, 1, domain.EmailValidationLanePort25, 4, base, false))
	require.True(t, slotAt(t, repo, 1, domain.EmailValidationLanePort25, 4, base.Add(time.Second), false))
	// Server 1 is spent for 15 seconds; server 2 is a gate of its own and goes on.
	assert.False(t, slotAt(t, repo, 1, domain.EmailValidationLanePort25, 4, base.Add(2*time.Second), false))
	assert.True(t, slotAt(t, repo, 2, domain.EmailValidationLanePort25, 4, base.Add(2*time.Second), false), "another server's slot is not held by it")
	// The browser lane has its own bucket (none of ours): it goes on at once.
	assert.True(t, slotAt(t, repo, 1, domain.EmailValidationLaneWeb, 4, base.Add(2*time.Second), false))
	// The control inbox counts like everybody: a control (not counted in the day) is a start of the slot.
	assert.False(t, slotAt(t, repo, 1, domain.EmailValidationLanePort25, 4, base.Add(3*time.Second), true), "a control question takes the slot's turn like a person")
	// The mail-server lane takes the port-25 slot: its start is a start of it.
	assert.False(t, slotAt(t, repo, 1, domain.EmailValidationLaneMicrosoftMail, 4, base.Add(4*time.Second), false))
}

// The rolling count stays the hard ceiling: at 16 a minute (a router with checkers behind one address) no more than 16 starts go in any minute.
func TestEmailValidationRepo_TheRollingCountStaysTheCeilingBesideTheBucket(t *testing.T) {
	repo, _ := newEmailValidationPG(t)
	base := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	made := 0
	for ms := 0; ms < 60000; ms += 100 {
		if slotAt(t, repo, 1, domain.EmailValidationLanePort25, 16, base.Add(time.Duration(ms)*time.Millisecond), false) {
			made++
		}
	}
	assert.LessOrEqual(t, made, 16, "never more than the ceiling in a minute")
	assert.GreaterOrEqual(t, made, 15, "and the bucket lets nearly all of them go")
}
