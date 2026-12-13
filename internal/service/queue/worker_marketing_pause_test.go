package queue

import (
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// All marketing is paused at noon, when no night pause holds: nothing is claimed, a Welcome flow and a
// sender set to "never" included, and a row with no From address the fetch could read. After the resume the
// same rows go, each once, with no attempt lost.
func TestEmailQueueWorker_MarketingPause_HoldsEverythingAndResumes(t *testing.T) {
	broadcast, welcome, bare := nightRow("intg-1", "broadcast"), nightRow("intg-1", "welcome"), nightRow("intg-1", "bare")
	welcome.SourceType, welcome.SourceID = domain.EmailQueueSourceAutomation, "welcome"
	bare.Payload.FromAddress = ""
	l := newNightLane(t, nightClockAt(12, 0, 0), broadcast, welcome, bare)
	l.rows = []domain.NightPauseRow{
		{Kind: domain.NightPauseKindAutomation, Ref: "welcome", Mode: domain.NightPauseModeNever},
		{Kind: domain.NightPauseKindSender, Ref: "mail.example.com", Mode: domain.NightPauseModeNever},
	}
	workspace := nightWorkspace()
	rules := domain.DefaultSendingRules()
	rules.MarketingPause = &domain.MarketingPause{On: true}
	workspace.Settings.SendingRules = &rules

	for i := 0; i < 3; i++ {
		l.round(t, workspace)
	}
	assert.Empty(t, l.sent())
	for _, row := range []*domain.EmailQueueEntry{broadcast, welcome, bare} {
		queued := l.queue.find(row.ID)
		require.NotNil(t, queued)
		assert.Equal(t, domain.EmailQueueStatusPending, queued.Status)
		assert.Zero(t, queued.Attempts)
	}
	assert.Zero(t, l.queue.claims[broadcast.ID]+l.queue.claims[welcome.ID], "the fetch hands nothing over")
	// The queue of these tests hands over a row with no From address, which the real fetch does not while
	// the workspace answers for every sender (TestEmailQueueFetch_MarketingPause). The worker lets it go for
	// five minutes, not for the next round.
	held := l.queue.find(bare.ID)
	require.NotNil(t, held.NextRetryAt)
	assert.True(t, held.NextRetryAt.Equal(l.clock.t.Add(nightPauseReleaseRetry)), "due again in five minutes: %v", held.NextRetryAt)

	rules.MarketingPause.On = false
	l.clock.t = l.clock.t.Add(nightPauseReleaseRetry)
	l.round(t, workspace)
	assert.ElementsMatch(t, []string{"broadcast@example.com", "welcome@example.com", "bare@example.com"}, l.sent(), "each once")
}
