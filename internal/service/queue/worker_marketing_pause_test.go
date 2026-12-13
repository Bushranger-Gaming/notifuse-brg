package queue

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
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

// releaseSpy wraps the queue repository of a lane and keeps the reason of every release until a time,
// which the fake queue drops.
type releaseSpy struct {
	domain.EmailQueueRepository
	mu      sync.Mutex
	reasons []string
}

func (s *releaseSpy) ReleaseClaimUntil(ctx context.Context, workspaceID, id, integrationID, reason string, retryAt time.Time) error {
	s.mu.Lock()
	s.reasons = append(s.reasons, reason)
	s.mu.Unlock()
	return s.EmailQueueRepository.ReleaseClaimUntil(ctx, workspaceID, id, integrationID, reason, retryAt)
}

// A row the switch of all marketing holds says so: "all marketing is paused", in the reason it is released
// with and in the log, and not "the night pause holds the email". The night pause still says what it said.
func TestEmailQueueWorker_MarketingPause_SaysItIsTheSwitchNotTheNightPause(t *testing.T) {
	check := func(t *testing.T, at time.Time, paused bool, fromAddress string, wantReason, wantLog string) {
		t.Helper()
		row := nightRow("intg-1", "one")
		row.Payload.FromAddress = fromAddress
		l := newNightLane(t, at, row)
		records := &logRecords{}
		l.w.logger = &capturingLogger{records: records}
		spy := &releaseSpy{EmailQueueRepository: l.w.queueRepo}
		l.w.queueRepo = spy
		workspace := nightWorkspace()
		rules := domain.DefaultSendingRules()
		if paused {
			rules.MarketingPause = &domain.MarketingPause{On: true}
		}
		workspace.Settings.SendingRules = &rules

		night, ok := l.w.nightPauseRound(workspace, nil, time.Time{})
		require.True(t, ok)
		integration := &workspace.Integrations[0]
		// The row is claimed as a lane claims it, then asked once more before the provider.
		row.Status, row.Attempts, row.IntegrationID = domain.EmailQueueStatusProcessing, 1, integration.ID
		require.False(t, l.w.checkNightPause(workspace, integration, row, night), "the row is held")

		require.Len(t, spy.reasons, 1)
		assert.Contains(t, spy.reasons[0], wantReason)
		require.Len(t, records.matching(wantLog), 1, "the log line: %v", logLines(records.matching("")))
	}
	t.Run("the switch, with a From address the fetch reads", func(t *testing.T) {
		check(t, nightClockAt(12, 0, 0), true, "news@mail.example.com", "all marketing is paused", "Not sending a queued email: all marketing is paused")
	})
	t.Run("the switch, with no From address, waits five minutes", func(t *testing.T) {
		check(t, nightClockAt(12, 0, 0), true, "", "all marketing is paused, due again at", "Not sending a queued email: all marketing is paused")
	})
	t.Run("the switch, at night, still says the switch", func(t *testing.T) {
		check(t, nightClockAt(3, 0, 0), true, "news@mail.example.com", "all marketing is paused", "Not sending a queued email: all marketing is paused")
	})
	t.Run("the night pause says the night pause", func(t *testing.T) {
		check(t, nightClockAt(3, 0, 0), false, "news@mail.example.com", "the night pause holds the email", "Not sending a queued email: the night pause holds it")
	})
}

// A worker with no night pause repository wired still holds everything while the switch is on: the switch
// is kept with the sending rules, not in that repository. With the switch off such a worker sends as it
// always did.
func TestEmailQueueWorker_MarketingPause_HoldsWithNoNightPauseRepo(t *testing.T) {
	broadcast, bare := nightRow("intg-1", "broadcast"), nightRow("intg-1", "bare")
	bare.Payload.FromAddress = ""
	l := newThrottleLane(t, batchOf(50), 0, broadcast, bare)
	l.clock.t = nightClockAt(12, 0, 0)
	l.w.now = l.clock.Now // no SetNightPauseRepo
	workspace := nightWorkspace()
	rules := domain.DefaultSendingRules()
	rules.MarketingPause = &domain.MarketingPause{On: true}
	workspace.Settings.SendingRules = &rules

	for i := 0; i < 3; i++ {
		l.round(t, workspace)
	}
	assert.Empty(t, l.sent())
	for _, row := range []*domain.EmailQueueEntry{broadcast, bare} {
		queued := l.queue.find(row.ID)
		require.NotNil(t, queued)
		assert.Equal(t, domain.EmailQueueStatusPending, queued.Status)
		assert.Zero(t, queued.Attempts)
	}

	rules.MarketingPause.On = false
	l.clock.t = l.clock.t.Add(nightPauseReleaseRetry)
	l.round(t, workspace)
	assert.ElementsMatch(t, []string{"broadcast@example.com", "bare@example.com"}, l.sent(), "the switch off: it sends as it always did")
}

// A sender domain with a daily cap of 3 and ten emails waiting: paused, nothing leaves; after the resume
// the cap paces what leaves, 3 now and none more today, and the other 7 wait as they were, with no attempt
// used. The resume is no burst.
func TestEmailQueueWorker_MarketingPause_ResumeWithABacklogLargerThanTheDayLimit(t *testing.T) {
	var rows []*domain.EmailQueueEntry
	for i := 0; i < 10; i++ {
		rows = append(rows, capsRow(fmt.Sprintf("a%02d@example.net", i), "capped.example.com"))
	}
	// The queue takes the slice it is given and shifts it when a row is sent: it gets a copy.
	l := capsLane(t, batchOf(50), map[string]int{"capped.example.com": 3}, append([]*domain.EmailQueueEntry(nil), rows...)...)
	// The switch is read from the night pause round too: a repo that has no settings of its own.
	ctrl := gomock.NewController(t)
	night := mocks.NewMockNightPauseRepository(ctrl)
	night.EXPECT().List(gomock.Any(), "ws-1").Return(nil, nil).AnyTimes()
	l.w.SetNightPauseRepo(night)
	workspace := capsWorkspace("capped.example.com")
	rules := *workspace.Settings.SendingRules
	rules.MarketingPause = &domain.MarketingPause{On: true}
	workspace.Settings.SendingRules = &rules

	for i := 0; i < 3; i++ {
		l.round(t, workspace)
	}
	assert.Empty(t, l.sent(), "paused: nothing leaves")
	for _, row := range rows {
		queued := l.queue.find(row.ID)
		require.NotNil(t, queued, "%s was sent while paused", row.ID)
		assert.Equal(t, domain.EmailQueueStatusPending, queued.Status)
		assert.Zero(t, queued.Attempts)
	}

	rules.MarketingPause.On = false
	for i := 0; i < 3; i++ {
		l.round(t, workspace)
	}
	assert.Len(t, l.sent(), 3, "the cap of the day lets three leave")
	pending := 0
	for _, queued := range l.queue.rows {
		if queued.Status == domain.EmailQueueStatusPending {
			pending++
			assert.Zero(t, queued.Attempts, "%s waits and has used no attempt", queued.ID)
		}
	}
	assert.Equal(t, 7, pending, "the other seven stay pending")
}

// emailSpy runs before on every send the worker makes, then sends.
type emailSpy struct {
	domain.EmailServiceInterface
	before func()
}

func (s *emailSpy) SendEmail(ctx context.Context, request domain.SendEmailProviderRequest, isMarketing bool) error {
	s.before()
	return s.EmailServiceInterface.SendEmail(ctx, request, isMarketing)
}

// The switch goes on while the rows of a round wait for their token: the round began before it and
// finishes its rows (it judges them by the rules it read at its start, as it does for the night pause),
// and the next round, which reads the switch, sends nothing.
func TestEmailQueueWorker_MarketingPause_SwitchedOnWhileTheRowsOfARoundWaitForTheirToken(t *testing.T) {
	rows := []*domain.EmailQueueEntry{nightRow("intg-1", "one"), nightRow("intg-1", "two"), nightRow("intg-1", "three"), nightRow("intg-1", "four")}
	l := newNightLane(t, nightClockAt(12, 0, 0), rows...)
	workspace := nightWorkspace()
	// Two a second: the rows after the first wait for their token, which falls half a second after the last.
	workspace.Integrations[0].EmailProvider.RateLimitPerMinute = 120
	rules := domain.DefaultSendingRules()
	workspace.Settings.SendingRules = &rules
	var once sync.Once
	l.w.emailService = &emailSpy{EmailServiceInterface: l.w.emailService, before: func() {
		once.Do(func() { rules.MarketingPause = &domain.MarketingPause{On: true} })
	}}

	l.round(t, workspace)
	require.NotNil(t, rules.MarketingPause, "the switch went on during the round")
	sentInTheRound := l.sent()
	assert.GreaterOrEqual(t, len(sentInTheRound), 2, "rows that waited for their token after the switch went on still go: %v", sentInTheRound)

	l.round(t, workspace)
	l.round(t, workspace)
	assert.Equal(t, sentInTheRound, l.sent(), "the next rounds send nothing")
	assert.Equal(t, len(rows)-len(sentInTheRound), l.queue.pending(), "the rest waits, as it was")
}
