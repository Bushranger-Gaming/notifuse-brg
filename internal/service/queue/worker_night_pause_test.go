package queue

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The night pause of the queue worker, on a clock the test moves. The window is the default
// rule's, 01:00-08:00 Australia/Brisbane (UTC+10, no summer time), so the clocks below are
// built from a Brisbane midnight: 01:00 Brisbane is 15:00 UTC of the day before, 08:00
// Brisbane is 22:00 UTC.

// nightClockAt is the moment at that Brisbane time of the night's day (12 December 2026).
func nightClockAt(hour, minute, second int) time.Time {
	// 2026-12-12 00:00 Brisbane is 2026-12-11 14:00 UTC.
	base := time.Date(2026, 12, 11, 14, 0, 0, 0, time.UTC)
	return base.Add(time.Duration(hour)*time.Hour + time.Duration(minute)*time.Minute + time.Duration(second)*time.Second)
}

// nightWorkspace is a workspace with one SES integration whose sender is on
// mail.example.com, and no saved sending rules: it runs on the defaults, whose night pause
// is 01:00-08:00 Australia/Brisbane.
func nightWorkspace() *domain.Workspace {
	workspace := throttledWorkspace(6000, nil)
	workspace.Integrations[0].EmailProvider.Senders = []domain.EmailSender{
		{ID: "sender-1", Email: "news@mail.example.com", Name: "News", IsDefault: true},
	}
	return workspace
}

// nightRow is a pending broadcast row from news@mail.example.com.
func nightRow(integrationID, id string) *domain.EmailQueueEntry {
	row := mailRow(integrationID, id+"@example.com")
	row.ID = integrationID + "-row-" + id
	row.Payload.FromAddress = "news@mail.example.com"
	return row
}

// nightLane is a lane whose worker reads the night pause on a clock the test moves. The
// settings are a slice the test can change between rounds, as an owner's save would; listFn
// is how they are read, which a test can replace with a failure.
type nightLane struct {
	*throttleLane
	night  *mocks.MockNightPauseRepository
	rows   []domain.NightPauseRow
	listFn func() ([]domain.NightPauseRow, error)
}

// newNightLane builds the lane at the clock given, with no own settings.
func newNightLane(t *testing.T, at time.Time, rows ...*domain.EmailQueueEntry) *nightLane {
	t.Helper()
	return newNightLaneWithConfig(t, batchOf(50), at, rows...)
}

// newNightLaneWithConfig is newNightLane with the worker configuration given.
func newNightLaneWithConfig(t *testing.T, cfg *EmailQueueWorkerConfig, at time.Time, rows ...*domain.EmailQueueEntry) *nightLane {
	t.Helper()
	l := &nightLane{throttleLane: newThrottleLane(t, cfg, 0, rows...)}
	l.clock.t = at
	// The worker's own clock — the one the pause is asked with — is the test's too.
	l.w.now = l.clock.Now
	l.listFn = func() ([]domain.NightPauseRow, error) {
		return append([]domain.NightPauseRow(nil), l.rows...), nil
	}
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	l.night = mocks.NewMockNightPauseRepository(ctrl)
	l.night.EXPECT().List(gomock.Any(), "ws-1").
		DoAndReturn(func(context.Context, string) ([]domain.NightPauseRow, error) {
			return l.listFn()
		}).AnyTimes()
	l.w.SetNightPauseRepo(l.night)
	return l
}

// The boundaries of the window: 00:59 sends, 01:00 does not, 07:59 does not, 08:00 sends.
// A held row is never even claimed — the fetch leaves it out — so it spends no attempt and
// keeps its place.
func TestEmailQueueWorker_NightPause_TheBoundaries(t *testing.T) {
	for _, row := range []struct {
		clock time.Time
		sends bool
		when  string
	}{
		{nightClockAt(0, 59, 0), true, "00:59:00"},
		{nightClockAt(0, 59, 59), true, "00:59:59"},
		{nightClockAt(1, 0, 0), false, "01:00:00"},
		{nightClockAt(7, 59, 59), false, "07:59:59"},
		{nightClockAt(8, 0, 0), true, "08:00:00"},
	} {
		t.Run("at "+row.when, func(t *testing.T) {
			entry := nightRow("intg-1", "one")
			l := newNightLane(t, row.clock, entry)
			workspace := nightWorkspace()

			l.round(t, workspace)

			if row.sends {
				assert.Equal(t, []string{"one@example.com"}, l.sent())
				return
			}
			assert.Empty(t, l.sent())
			queued := l.queue.find(entry.ID)
			require.NotNil(t, queued)
			assert.Equal(t, domain.EmailQueueStatusPending, queued.Status)
			assert.Zero(t, queued.Attempts, "a held email is never claimed and spends no attempt")
			assert.Equal(t, 0, l.queue.claims[entry.ID], "the fetch leaves the paused row out")
		})
	}
}

// A server that was down at 08:00 (no round ran while the window ended) sends the waiting
// email on its first round after: the release until the resume is all the row remembers.
func TestEmailQueueWorker_NightPause_AServerDownAtEight(t *testing.T) {
	entry := nightRow("intg-1", "one")
	l := newNightLane(t, nightClockAt(7, 0, 0), entry)
	workspace := nightWorkspace()

	l.round(t, workspace)
	assert.Empty(t, l.sent())

	// The server is down while the window ends: no round runs. It comes back at 08:30.
	l.clock.t = nightClockAt(8, 30, 0)
	l.round(t, workspace)
	assert.Equal(t, []string{"one@example.com"}, l.sent())
	assert.Nil(t, l.queue.find(entry.ID), "sent and removed")
}

// An email whose provider call has begun at 01:00 finishes; one that was still waiting for
// its turn does not start.
func TestEmailQueueWorker_NightPause_ASendInProgressFinishesAndAWaitingOneDoesNotStart(t *testing.T) {
	entry := nightRow("intg-1", "in-flight")
	waiting := nightRow("intg-1", "waiting")
	cfg := batchOf(10)
	cfg.SendConcurrency = 1 // one email at a time: the second waits for the first's slot

	// The lane is built by hand: its SendEmail answers are this test's own, so the first
	// blocks inside the provider call and any later one fails the test by arriving.
	lt := newLaneTest(t, cfg, entry, waiting)
	clock := newFakeClock()
	clock.t = nightClockAt(0, 59, 0)
	lt.w.now = clock.Now
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	settings := []domain.NightPauseRow{}
	night := mocks.NewMockNightPauseRepository(ctrl)
	night.EXPECT().List(gomock.Any(), "ws-1").
		DoAndReturn(func(context.Context, string) ([]domain.NightPauseRow, error) {
			return append([]domain.NightPauseRow(nil), settings...), nil
		}).AnyTimes()
	lt.w.SetNightPauseRepo(night)

	started := make(chan struct{})
	release := make(chan struct{})
	lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).
		DoAndReturn(func(context.Context, domain.SendEmailProviderRequest, bool) error {
			close(started)
			<-release
			return nil
		}).Times(1)

	workspace := nightWorkspace()
	done := make(chan struct{})
	go func() { defer close(done); lt.w.processWorkspace(workspace) }()
	<-started
	// The window begins while the first email is inside the provider call.
	clock.t = nightClockAt(4, 0, 0)
	close(release)
	<-done

	assert.Len(t, lt.queue.sent, 1, "the in-flight email was sent")
	queued := lt.queue.find(waiting.ID)
	require.NotNil(t, queued)
	assert.Equal(t, domain.EmailQueueStatusPending, queued.Status)
	assert.Zero(t, queued.Attempts)
	require.NotNil(t, queued.NextRetryAt)
	// Due at once, not at the window's end: the next fetch leaves the row out by itself
	// while the pause holds, so a change of the setting counts at once for it.
	assert.True(t, queued.NextRetryAt.Equal(nightClockAt(4, 0, 0)),
		"released due at once (the clock is 04:00), not until 08:00")
}

// A setting changed while the emails wait counts at once: the workspace's rule switched to
// never inside the window lets the held email go on the next round.
func TestEmailQueueWorker_NightPause_AChangedSettingCountsAtOnce(t *testing.T) {
	entry := nightRow("intg-1", "one")
	l := newNightLane(t, nightClockAt(4, 0, 0), entry)
	workspace := nightWorkspace()

	l.round(t, workspace)
	assert.Empty(t, l.sent())

	never := domain.DefaultSendingRules()
	never.NightPause = domain.NightPauseRule{Mode: domain.NightPauseModeNever}
	workspace.Settings.SendingRules = &never

	l.round(t, workspace)
	assert.Equal(t, []string{"one@example.com"}, l.sent(), "still 04:00 in Brisbane: the change counts at once")
}

// A held email uses no place in any limit: the place its claim held in the destination
// window goes back, so the next email of the group can take it at once.
func TestEmailQueueWorker_NightPause_AHeldEmailUsesNoPlaceInTheWindow(t *testing.T) {
	const key = "ws-1/intg-1"
	workspace := throttledWorkspace(6000, enabledThrottle(true, 1, 300, false))
	workspace.Integrations[0].EmailProvider.Senders = []domain.EmailSender{
		{ID: "sender-1", Email: "news@mail.example.com", Name: "News", IsDefault: true},
	}
	integration := workspace.GetIntegrationByID("intg-1")

	entry := nightRow("intg-1", "held")
	l := newNightLane(t, nightClockAt(4, 0, 0), entry)

	// The place a round would hold for this row, taken the way the lane takes it.
	group := domain.DestinationGroupOf(entry.ContactEmail)
	policy := destinationPolicyFor(&integration.EmailProvider, 6000, nil, l.clock.Now())
	slot, ok := l.w.destThrottle.Reserve(key, key, policy, group, "mail.example.com", l.clock.Now())
	require.True(t, ok)
	_, ok = l.w.destThrottle.Reserve(key, key, policy, group, "mail.example.com", l.clock.Now())
	require.False(t, ok, "the one place of the window is held")

	night, nightOK := l.w.nightPauseRound(workspace, nil, time.Time{})
	require.True(t, nightOK)
	l.w.processReservedEntry(workspace, integration, entry, nil, night, nil, l.w.rateLimiter.CurrentGeneration("intg-1"), slot)

	assert.Empty(t, l.sent())
	_, ok = l.w.destThrottle.Reserve(key, key, policy, group, "mail.example.com", l.clock.Now())
	assert.True(t, ok, "the held email's place in the destination window is free again")
	queued := l.queue.find(entry.ID)
	require.NotNil(t, queued)
	assert.Zero(t, queued.Attempts)
}

// A night of holds changes no attempt and no limit: the rows that were held all night go out
// in their queue order once the window lifts, each with the attempt of its send and no other.
func TestEmailQueueWorker_NightPause_AfterANightOrderAttemptsAndLimitsAreAsBefore(t *testing.T) {
	rows := []*domain.EmailQueueEntry{
		nightRow("intg-1", "first"),
		nightRow("intg-1", "second"),
		nightRow("intg-1", "third"),
	}
	for i, row := range rows {
		row.CreatedAt = nightClockAt(0, 0, 0).Add(time.Duration(i) * time.Minute)
	}
	l := newNightLane(t, nightClockAt(1, 0, 0), rows...)
	workspace := nightWorkspace()

	// The night passes: a round every hour, none of them sends.
	for hour := 1; hour <= 7; hour++ {
		l.clock.t = nightClockAt(hour, 0, 1)
		l.round(t, workspace)
	}
	assert.Empty(t, l.sent())
	for _, row := range rows {
		queued := l.queue.find(row.ID)
		require.NotNil(t, queued)
		assert.Zero(t, queued.Attempts, "a night of holds spends no attempt")
	}

	l.clock.t = nightClockAt(8, 0, 0)
	l.round(t, workspace)
	assert.Equal(t, []string{"first@example.com", "second@example.com", "third@example.com"}, l.sent(),
		"the rows go out in the order they were queued")
}

// Hours over midnight hold from the From until the To of the next day.
func TestEmailQueueWorker_NightPause_HoursOverMidnight(t *testing.T) {
	workspace := nightWorkspace()
	rules := domain.DefaultSendingRules()
	rules.NightPause = domain.NightPauseRule{Mode: domain.NightPauseModeHours, From: "22:00", To: "06:00", TimeZone: "Australia/Brisbane"}
	workspace.Settings.SendingRules = &rules

	for _, row := range []struct {
		clock time.Time
		sends bool
		when  string
	}{
		{nightClockAt(21, 59, 59), true, "21:59:59"},
		{nightClockAt(22, 0, 0), false, "22:00:00"},
		{nightClockAt(23, 30, 0), false, "23:30:00"},
		{nightClockAt(5, 59, 59), false, "05:59:59"},
		{nightClockAt(6, 0, 0), true, "06:00:00"},
	} {
		t.Run("at "+row.when, func(t *testing.T) {
			entry := nightRow("intg-1", "one")
			l := newNightLane(t, row.clock, entry)
			l.round(t, workspace)
			if row.sends {
				assert.Equal(t, []string{"one@example.com"}, l.sent())
			} else {
				assert.Empty(t, l.sent())
			}
		})
	}
}

// A warming domain whose day has not been judged sends nothing after the reset until it is:
// only that domain is held, and a domain whose day is judged goes on. The hold is in the
// fetch and at the last moment, and it holds campaigns that send at night (this clock is
// 09:00 Brisbane, outside the pause).
func TestEmailQueueWorker_NightPause_AnUnjudgedWarmingDomainIsHeldAlone(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	// The sending day (reset 22:00 UTC) has begun at 23:00 UTC and neither warming domain
	// has been judged. The first is judged mid-test.
	unjudged, judged := false, true
	senderRepo := mocks.NewMockSenderDomainRepository(ctrl)
	senderRepo.EXPECT().ListForSending(gomock.Any(), "ws-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ time.Time) ([]domain.SenderDomain, error) {
			return []domain.SenderDomain{
				{Domain: "warm.example.com", DailyCap: 500, State: domain.SenderDomainStateActive, WarmupEnabled: true, WarmupDayJudged: &unjudged},
				{Domain: "other.example.com", DailyCap: 500, State: domain.SenderDomainStateActive, WarmupEnabled: true, WarmupDayJudged: &judged},
			}, nil
		}).AnyTimes()
	senderRepo.EXPECT().DailyCaps(gomock.Any(), "ws-1").Return(map[string]int{
		"warm.example.com":  500,
		"other.example.com": 500,
	}, nil).AnyTimes()
	senderRepo.EXPECT().SendTimesSince(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).
		Return(map[string]map[domain.DestinationGroup][]time.Time{}, nil).AnyTimes()

	warmRow := nightRow("intg-1", "warm")
	warmRow.Payload.FromAddress = "news@warm.example.com"
	otherRow := nightRow("intg-1", "other")
	otherRow.Payload.FromAddress = "news@other.example.com"

	l := newNightLane(t, time.Date(2026, 12, 11, 23, 0, 0, 0, time.UTC), warmRow, otherRow)
	l.w.SetSenderDomainRepo(senderRepo)
	workspace := nightWorkspace()
	workspace.Integrations[0].EmailProvider.Senders = []domain.EmailSender{
		{ID: "s1", Email: "news@warm.example.com", Name: "Warm", IsDefault: true},
		{ID: "s2", Email: "news@other.example.com", Name: "Other"},
	}

	l.round(t, workspace)
	assert.Equal(t, []string{"other@example.com"}, l.sent(), "the judged domain sends; the unjudged one is held")
	held := l.queue.find(warmRow.ID)
	require.NotNil(t, held)
	assert.Zero(t, held.Attempts)

	// The engine's pass judges the day: the domain goes on the next round.
	unjudged = true
	l.round(t, workspace)
	assert.Equal(t, []string{"other@example.com", "warm@example.com"}, l.sent())
}

// The table cannot be read and no good read stands in: no marketing email of the workspace
// is sent that round, outside the window or inside it. The pause fails closed.
func TestEmailQueueWorker_NightPause_AReadThatFailsHoldsTheMail(t *testing.T) {
	entry := nightRow("intg-1", "one")
	l := newNightLane(t, nightClockAt(0, 30, 0), entry)
	l.listFn = func() ([]domain.NightPauseRow, error) {
		return nil, errors.New("the night pause table cannot be read")
	}

	workspace := nightWorkspace()
	l.round(t, workspace)
	assert.Empty(t, l.sent(), "outside the window, and still nothing is sent")
	queued := l.queue.find(entry.ID)
	require.NotNil(t, queued)
	assert.Zero(t, queued.Attempts)

	// The read comes back: the round sends again.
	l.listFn = func() ([]domain.NightPauseRow, error) { return nil, nil }
	l.round(t, workspace)
	assert.Equal(t, []string{"one@example.com"}, l.sent())
}

// A warming domain under the default pause spreads its day over the open windows: 500 over
// 68 is 8 in any 15 minutes, not 6, and the day still reaches its cap. The rows the pause
// holds at night simply wait; the cap is the sliding 24 hours it always was, so the evening
// costs the next morning nothing more than it does without the pause.
func TestEmailQueueWorker_NightPause_WarmingDomainPacesOverTheOpenWindows(t *testing.T) {
	for day, cap := range map[int]int{1: 500, 6: 1404} {
		warmingDomainFillsItsDayInTheOpenHours(t, day, cap)
	}
}

func warmingDomainFillsItsDayInTheOpenHours(t *testing.T, day, cap int) {
	t.Helper()
	record := warmingRecord("warm.example.com", day)
	require.Equal(t, cap, record.EffectiveDailyCap())

	l := newThrottleLane(t, batchOf(200), 0, manyRows(1700, "w", "warm.example.com", "intg-1")...)
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	senderRepo := mocks.NewMockSenderDomainRepository(ctrl)
	senderRepo.EXPECT().ListForSending(gomock.Any(), "ws-1", gomock.Any()).
		Return([]domain.SenderDomain{record}, nil).AnyTimes()
	senderRepo.EXPECT().DailyCaps(gomock.Any(), "ws-1").Return(map[string]int{"warm.example.com": cap}, nil).AnyTimes()
	senderRepo.EXPECT().SendTimesSince(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).
		Return(map[string]map[domain.DestinationGroup][]time.Time{}, nil).AnyTimes()
	l.w.SetSenderDomainRepo(senderRepo)
	night := mocks.NewMockNightPauseRepository(ctrl)
	night.EXPECT().List(gomock.Any(), "ws-1").Return(nil, nil).AnyTimes()
	l.w.SetNightPauseRepo(night)
	// The worker's clock is the throttle's, so the rounds see the window they send in.
	l.w.now = l.clock.Now

	workspace := capsWorkspace("warm.example.com")
	// This workspace runs the default pause (01:00-08:00), unlike capsWorkspace's never.
	workspace.Settings.SendingRules = nil
	workspace.Integrations[0].EmailProvider.Throttle = throttleJSON(t,
		`{"enabled": true, "per_destination": true, "max_per_window": 5, "window_seconds": 900}`)

	times := runADay(t, l, workspace)

	assert.Len(t, times, cap, "the day's cap, reached through the pause, and not one more")
	assert.Equal(t, domain.WarmupWindowLimitIn(cap, 68), mostIn(times, domain.SenderWarmupWindow),
		"the day spread over the 68 open windows: 8 in 15 minutes for 500, 21 for 1,404")
	for _, at := range times {
		hour := at.UTC().Hour()
		require.False(t, hour >= 15 && hour < 22, "nothing between 01:00 and 08:00 in Brisbane, got %s", at)
	}
}

// A round that began before the reset read every warming domain as judged (the day before
// had been). Its rows' tokens can still fall after the reset: the day turned inside the
// round, and a row handed over then must not leave on yesterday's judgement. The round
// keeps its day start and holds the rows of every warming domain that started before the
// new day, until a round that began after the reset reads the judgement of it.
func TestEmailQueueWorker_NightPause_TheResetInsideARoundHoldsTheWarmingDomainAgain(t *testing.T) {
	// 22:00 UTC is the reset, and 08:00 Brisbane. The pause itself is off for this test
	// (the control row is sent at 21:59 UTC, 07:59 Brisbane, inside the default window), so
	// only the hold-until-judged can stop a row.
	never := domain.DefaultSendingRules()
	never.NightPause = domain.NightPauseRule{Mode: domain.NightPauseModeNever}
	workspace := nightWorkspace()
	workspace.Settings.SendingRules = &never
	workspace.Integrations[0].EmailProvider.Senders = []domain.EmailSender{
		{ID: "s1", Email: "news@warm.example.com", Name: "Warm", IsDefault: true},
	}

	judged := true
	entry := nightRow("intg-1", "warm")
	entry.Payload.FromAddress = "news@warm.example.com"
	l := newNightLane(t, time.Date(2026, 12, 11, 21, 59, 58, 0, time.UTC), entry)

	records := map[string]domain.SenderDomain{
		"warm.example.com": {Domain: "warm.example.com", DailyCap: 500, State: domain.SenderDomainStateActive, WarmupEnabled: true, WarmupDayJudged: &judged},
	}
	night, nightOK := l.w.nightPauseRound(workspace, records, time.Date(2026, 12, 11, 21, 59, 58, 0, time.UTC))
	require.True(t, nightOK)
	require.Empty(t, night.unjudged, "yesterday was judged, so the round began holding nothing")

	// The row's token falls after the reset.
	l.clock.t = time.Date(2026, 12, 11, 22, 0, 5, 0, time.UTC)
	integration := workspace.GetIntegrationByID("intg-1")
	l.w.processReservedEntry(workspace, integration, entry, nil, night, nil, l.w.rateLimiter.CurrentGeneration("intg-1"), DestinationSlot{})

	assert.Empty(t, l.sent(), "the day turned inside the round: the row does not leave on yesterday's judgement")
	queued := l.queue.find(entry.ID)
	require.NotNil(t, queued)
	assert.Zero(t, queued.Attempts)

	// The same row before the reset goes out: the hold begins with the new day, not with
	// the round.
	early := nightRow("intg-1", "early")
	early.Payload.FromAddress = "news@warm.example.com"
	l2 := newNightLane(t, time.Date(2026, 12, 11, 21, 59, 0, 0, time.UTC), early)
	night2, ok := l2.w.nightPauseRound(workspace, records, time.Date(2026, 12, 11, 21, 59, 0, 0, time.UTC))
	require.True(t, ok)
	l2.w.processReservedEntry(workspace, integration, early, nil, night2, nil, l2.w.rateLimiter.CurrentGeneration("intg-1"), DestinationSlot{})
	assert.Equal(t, []string{"early@example.com"}, l2.sent())
}

// The records a failed read stands in for can be older than the reset: read before it and
// used after it, their WarmupDayJudged speaks of the day before, so the warming domains they
// carry count as not judged until a fresh read says otherwise.
func TestEmailQueueWorker_NightPause_RecordsFromBeforeTheResetCountAsNotJudged(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	// The pause is off, so only the hold-until-judged can stop a row.
	never := domain.DefaultSendingRules()
	never.NightPause = domain.NightPauseRule{Mode: domain.NightPauseModeNever}
	workspace := nightWorkspace()
	workspace.Settings.SendingRules = &never
	workspace.Integrations[0].EmailProvider.Senders = []domain.EmailSender{
		{ID: "s1", Email: "news@warm.example.com", Name: "Warm", IsDefault: true},
	}

	judged, failing := true, false
	senderRepo := mocks.NewMockSenderDomainRepository(ctrl)
	senderRepo.EXPECT().ListForSending(gomock.Any(), "ws-1", gomock.Any()).
		DoAndReturn(func(context.Context, string, time.Time) ([]domain.SenderDomain, error) {
			if failing {
				return nil, errors.New("the records cannot be read")
			}
			return []domain.SenderDomain{
				{Domain: "warm.example.com", DailyCap: 500, State: domain.SenderDomainStateActive, WarmupEnabled: true, WarmupDayJudged: &judged},
			}, nil
		}).AnyTimes()
	senderRepo.EXPECT().DailyCaps(gomock.Any(), "ws-1").Return(map[string]int{"warm.example.com": 500}, nil).AnyTimes()
	senderRepo.EXPECT().SendTimesSince(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).
		Return(map[string]map[domain.DestinationGroup][]time.Time{}, nil).AnyTimes()

	entry := nightRow("intg-1", "warm")
	entry.Payload.FromAddress = "news@warm.example.com"
	l := newNightLane(t, time.Date(2026, 12, 11, 21, 55, 0, 0, time.UTC), entry)
	l.w.SetSenderDomainRepo(senderRepo)

	// Before the reset, with a good read: the domain was judged, the row goes out and the
	// snapshot is taken.
	l.round(t, workspace)
	assert.Equal(t, []string{"warm@example.com"}, l.sent())

	// After the reset the read fails: the snapshot (eight minutes old) stands in, and its
	// judgement speaks of the day before, so the row is held.
	next := nightRow("intg-1", "second")
	next.Payload.FromAddress = "news@warm.example.com"
	l.queue.mu.Lock()
	l.queue.rows = append(l.queue.rows, next)
	l.queue.mu.Unlock()
	failing = true
	l.clock.t = time.Date(2026, 12, 11, 22, 3, 0, 0, time.UTC)
	l.round(t, workspace)
	assert.Len(t, l.sent(), 1, "the stale snapshot's warming domain counts as not judged")
	held := l.queue.find(next.ID)
	require.NotNil(t, held)
	assert.Zero(t, held.Attempts)

	// A fresh read of the new day, judged: the row goes out.
	failing = false
	l.round(t, workspace)
	assert.Equal(t, []string{"warm@example.com", "second@example.com"}, l.sent())
}

// A row the fetch cannot see — no From address in its payload, so no domain for the SQL to
// read — waits when the pause holds it, but never until the end of the window: at most five
// minutes, so an owner who lifts or shortens the pause is waited out in minutes. Its
// attempts and its place in the queue stay as they are.
func TestEmailQueueWorker_NightPause_ARowTheFetchCannotSeeWaitsMinutesNotTheWindow(t *testing.T) {
	// No From address at all: the row lets the provider use its own default sender.
	entry := mailRow("intg-1", "one@example.com")
	l := newNightLane(t, nightClockAt(4, 0, 0), entry)
	workspace := nightWorkspace()

	l.round(t, workspace)
	assert.Empty(t, l.sent())
	queued := l.queue.find(entry.ID)
	require.NotNil(t, queued)
	assert.Equal(t, domain.EmailQueueStatusPending, queued.Status)
	assert.Zero(t, queued.Attempts)
	require.NotNil(t, queued.NextRetryAt)
	assert.True(t, queued.NextRetryAt.Equal(nightClockAt(4, 5, 0)),
		"the window ends at 08:00; the row is due again at 04:05, five minutes after it was held")

	// Five minutes later the owner lifts the pause: the row goes out on the next round.
	never := domain.DefaultSendingRules()
	never.NightPause = domain.NightPauseRule{Mode: domain.NightPauseModeNever}
	workspace.Settings.SendingRules = &never
	l.clock.t = nightClockAt(4, 5, 0)
	l.round(t, workspace)
	assert.Equal(t, []string{"one@example.com"}, l.sent())
}

// Only a domain that is warming, and was before this sending day began, waits for a judgement: one
// with no warm-up is never judged, and neither is the day a warm-up was switched on. Waiting for
// those would hold their mail for good.
func TestEmailQueueWorker_NightPause_OnlyAWarmingDomainWaitsForItsJudgement(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, time.UTC) // an hour after the reset
	notJudged, today, before := false, now.Add(-30*time.Minute), now.Add(-72*time.Hour)
	record := func(name string, warming bool, start *time.Time) domain.SenderDomain {
		return domain.SenderDomain{Domain: name, DailyCap: 500, State: domain.SenderDomainStateActive,
			WarmupEnabled: warming, WarmupStartDate: start, WarmupDayJudged: &notJudged}
	}
	records := []domain.SenderDomain{record("plain.example.com", false, nil), record("new.example.com", true, &today), record("warm.example.com", true, &before)}
	senderRepo := mocks.NewMockSenderDomainRepository(ctrl)
	senderRepo.EXPECT().ListForSending(gomock.Any(), "ws-1", gomock.Any()).Return(records, nil).AnyTimes()
	senderRepo.EXPECT().DailyCaps(gomock.Any(), "ws-1").Return(map[string]int{"plain.example.com": 500, "new.example.com": 500, "warm.example.com": 500}, nil).AnyTimes()
	senderRepo.EXPECT().SendTimesSince(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(map[string]map[domain.DestinationGroup][]time.Time{}, nil).AnyTimes()

	workspace := nightWorkspace()
	workspace.Integrations[0].EmailProvider.Senders = nil
	var rows []*domain.EmailQueueEntry
	for _, one := range records {
		row := nightRow("intg-1", one.Domain)
		row.Payload.FromAddress = "news@" + one.Domain
		rows = append(rows, row)
		workspace.Integrations[0].EmailProvider.Senders = append(workspace.Integrations[0].EmailProvider.Senders,
			domain.EmailSender{ID: one.Domain, Email: "news@" + one.Domain, Name: "News"})
	}
	l := newNightLane(t, now, rows...)
	l.w.SetSenderDomainRepo(senderRepo)

	l.round(t, workspace)

	assert.ElementsMatch(t, []string{"plain.example.com@example.com", "new.example.com@example.com"}, l.sent())
}

// A round that asked the settings takes the paused rows out of its fetch: sixty of them stand before
// the one email of a campaign that never pauses, a batch is fifty, and it leaves in the first round.
func TestEmailQueueWorker_NightPause_PausedRowsDoNotFillTheBatch(t *testing.T) {
	rows := make([]*domain.EmailQueueEntry, 0, 61)
	for i := 0; i < 60; i++ {
		rows = append(rows, nightRow("intg-1", fmt.Sprintf("paused%02d", i)))
	}
	welcome := nightRow("intg-1", "welcome")
	welcome.SourceType, welcome.SourceID = domain.EmailQueueSourceAutomation, "flow-welcome"
	l := newNightLane(t, nightClockAt(3, 0, 0), append(rows, welcome)...)
	l.rows = []domain.NightPauseRow{{Kind: domain.NightPauseKindAutomation, Ref: "flow-welcome", Mode: domain.NightPauseModeNever}}

	l.round(t, nightWorkspace())

	assert.Equal(t, []string{"welcome@example.com"}, l.sent())
	first := l.queue.find(rows[0].ID)
	require.NotNil(t, first)
	assert.Nil(t, first.NextRetryAt, "a paused row is not even claimed")
}

// judgedRecords is a records repository with two domains: one warming whose judgement the test
// answers, and one that is not warming.
func judgedRecords(t *testing.T, judged func() bool) *mocks.MockSenderDomainRepository {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	repo := mocks.NewMockSenderDomainRepository(ctrl)
	repo.EXPECT().ListForSending(gomock.Any(), "ws-1", gomock.Any()).DoAndReturn(func(context.Context, string, time.Time) ([]domain.SenderDomain, error) {
		answer := judged()
		return []domain.SenderDomain{
			{Domain: "warm.example.com", DailyCap: 500, State: domain.SenderDomainStateActive, WarmupEnabled: true, WarmupDayJudged: &answer},
			{Domain: "plain.example.com", DailyCap: 500, State: domain.SenderDomainStateActive},
		}, nil
	}).AnyTimes()
	repo.EXPECT().DailyCaps(gomock.Any(), "ws-1").Return(map[string]int{"warm.example.com": 500, "plain.example.com": 500}, nil).AnyTimes()
	repo.EXPECT().SendTimesSince(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(map[string]map[domain.DestinationGroup][]time.Time{}, nil).AnyTimes()
	return repo
}

func twoDomainWorkspace() *domain.Workspace {
	workspace := nightWorkspace()
	workspace.Integrations[0].EmailProvider.Senders = []domain.EmailSender{
		{ID: "s1", Email: "news@warm.example.com", Name: "Warm", IsDefault: true},
		{ID: "s2", Email: "news@plain.example.com", Name: "Plain"},
	}
	return workspace
}

// The rows of a domain that waits for its judgement are left out of the fetch: sixty of them stand
// before another domain's one email, and it leaves in the first round of fifty.
func TestEmailQueueWorker_NightPause_AnUnjudgedDomainDoesNotFillTheBatch(t *testing.T) {
	rows := make([]*domain.EmailQueueEntry, 0, 61)
	for i := 0; i < 60; i++ {
		row := nightRow("intg-1", fmt.Sprintf("waits%02d", i))
		row.Payload.FromAddress = "news@warm.example.com"
		rows = append(rows, row)
	}
	other := nightRow("intg-1", "other")
	other.Payload.FromAddress = "news@plain.example.com"
	l := newNightLane(t, time.Date(2026, 12, 11, 22, 1, 0, 0, time.UTC), append(rows, other)...)
	l.w.SetSenderDomainRepo(judgedRecords(t, func() bool { return false }))

	l.round(t, twoDomainWorkspace())

	assert.Equal(t, []string{"other@example.com"}, l.sent())
	assert.Nil(t, l.queue.find(rows[0].ID).NextRetryAt, "a waiting row is not even claimed")
}

// The read of the records was asked before the reset and came back after it: "judged" is then the
// day before's word, and the domain waits for its own.
func TestEmailQueueWorker_NightPause_AReadThatCrossesTheResetSpeaksOfTheDayBefore(t *testing.T) {
	row := nightRow("intg-1", "warm")
	row.Payload.FromAddress = "news@warm.example.com"
	l := newNightLane(t, time.Date(2026, 12, 11, 21, 59, 59, 900_000_000, time.UTC), row)
	l.w.SetSenderDomainRepo(judgedRecords(t, func() bool {
		l.clock.Advance(200 * time.Millisecond)
		return true
	}))

	l.round(t, twoDomainWorkspace())

	assert.Empty(t, l.sent())
}

// A read that fails is stood in for by the last good one for ten minutes: the campaign that never
// pauses goes on, the others stay paused. After that nobody knows what holds, and all of it waits.
func TestEmailQueueWorker_NightPause_TheLastGoodReadStandsInForTenMinutes(t *testing.T) {
	campaign := func(id, source string) *domain.EmailQueueEntry {
		row := nightRow("intg-1", id)
		row.SourceType, row.SourceID = domain.EmailQueueSourceAutomation, source
		return row
	}
	l := newNightLane(t, nightClockAt(3, 0, 0), campaign("first", "flow-welcome"))
	good := []domain.NightPauseRow{{Kind: domain.NightPauseKindAutomation, Ref: "flow-welcome", Mode: domain.NightPauseModeNever}}
	l.rows = good
	workspace := nightWorkspace()
	l.round(t, workspace)
	require.Equal(t, []string{"first@example.com"}, l.sent())

	l.listFn = func() ([]domain.NightPauseRow, error) { return nil, errors.New("down") }
	addRows(l, campaign("second", "flow-welcome"), campaign("paused", "flow-news"))
	l.clock.Advance(9 * time.Minute)
	l.round(t, workspace)
	assert.Equal(t, []string{"first@example.com", "second@example.com"}, l.sent(), "nine minutes old: still the settings in force")

	addRows(l, campaign("third", "flow-welcome"))
	l.clock.Advance(2 * time.Minute)
	l.round(t, workspace)
	assert.Equal(t, []string{"first@example.com", "second@example.com"}, l.sent(), "eleven minutes old: nothing leaves on a guess")
}

// addRows queues more rows, as a flow's next step would while the worker runs.
func addRows(l *nightLane, rows ...*domain.EmailQueueEntry) {
	l.queue.mu.Lock()
	defer l.queue.mu.Unlock()
	l.queue.rows = append(l.queue.rows, rows...)
}
