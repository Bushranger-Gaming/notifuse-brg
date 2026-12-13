package queue

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
)

// The mark of the unchecked share through the lane: the last look right before the provider call, the
// place in the class it gives back, the refresh every five minutes, and what a send leaves in
// message_history.

func markedRow(recipient string) *domain.EmailQueueEntry {
	row := capsRow(recipient, "news.example.com")
	row.UncheckedFirst = true
	return row
}

// uncheckedLane is a lane of one integration whose sender domain has no record (no daily limit), with a
// store the test controls. The class's place is held in the throttle by the marked row.
func uncheckedLane(t *testing.T, rows ...*domain.EmailQueueEntry) (*throttleLane, *mocks.MockUncheckedFirstStore, *domain.Workspace) {
	t.Helper()
	l := newThrottleLane(t, batchOf(10), 0, rows...)
	store := mocks.NewMockUncheckedFirstStore(gomock.NewController(t))
	l.w.SetUncheckedFirstStore(store)
	// The refresh is a round's business; these tests are about the last look.
	l.w.uncheckedRefresh["ws-1"] = &uncheckedRefreshState{last: l.clock.Now(), batch: uncheckedRefreshBatch}
	l.w.now = l.clock.Now
	return l, store, capsWorkspace("news.example.com")
}

func classSlots(l *throttleLane) int {
	l.w.destThrottle.mu.Lock()
	defer l.w.destThrottle.mu.Unlock()
	n := 0
	for id, bucket := range l.w.destThrottle.buckets {
		if id.key == classDayKey("news.example.com", domain.ShareClassUncheckedFirst) {
			n += len(bucket.slots)
		}
	}
	return n
}

func TestEmailQueueWorker_UncheckedFirst_TheLastLook(t *testing.T) {
	t.Run("still a first email without a good check: it goes, counted in the class, and the history says so", func(t *testing.T) {
		l, store, workspace := uncheckedLane(t, markedRow("who@example.net"))
		store.EXPECT().UncheckedFirstFacts(gomock.Any(), "ws-1", "who@example.net").
			Return(domain.EmailCheck{Status: "risky"}, nil, nil).Times(1)

		l.round(t, workspace)

		assert.Equal(t, []string{"who@example.net"}, l.sent())
		assert.Equal(t, 1, classSlots(l), "the send holds its place in the class")
		messages := l.historyMessages()
		require.NotEmpty(t, messages)
		assert.True(t, messages[len(messages)-1].ChannelOptions.UncheckedFirst, "channel_options.unchecked_first is what the restart seeds the class from")
	})

	t.Run("a good check came in since it was marked: the mark is cleared, its place in the class is given back and it goes", func(t *testing.T) {
		l, store, workspace := uncheckedLane(t, markedRow("who@example.net"))
		row := l.queue.rows[0]
		store.EXPECT().UncheckedFirstFacts(gomock.Any(), "ws-1", "who@example.net").
			Return(domain.EmailCheck{Status: "valid"}, nil, nil).Times(1)
		store.EXPECT().ClearUncheckedFirst(gomock.Any(), "ws-1", row.ID).Return(nil).Times(1)

		l.round(t, workspace)

		assert.Equal(t, []string{"who@example.net"}, l.sent(), "it goes: the checked mail is not held")
		assert.Equal(t, 0, classSlots(l), "the place in the class was given back")
		messages := l.historyMessages()
		require.NotEmpty(t, messages)
		assert.False(t, messages[len(messages)-1].ChannelOptions.UncheckedFirst, "it is not counted as a first email")
	})

	t.Run("a delivery came in since it was marked: the same", func(t *testing.T) {
		l, store, workspace := uncheckedLane(t, markedRow("who@example.net"))
		delivered := time.Now().Add(-time.Hour)
		store.EXPECT().UncheckedFirstFacts(gomock.Any(), "ws-1", "who@example.net").
			Return(domain.EmailCheck{}, []domain.PriorSend{{SentAt: delivered, DeliveredAt: &delivered}}, nil).Times(1)
		store.EXPECT().ClearUncheckedFirst(gomock.Any(), "ws-1", gomock.Any()).Return(nil).Times(1)

		l.round(t, workspace)

		assert.Equal(t, []string{"who@example.net"}, l.sent())
		assert.Equal(t, 0, classSlots(l))
	})

	t.Run("the place given back is the next marked email's", func(t *testing.T) {
		// The day's share of a domain with nothing sent is one place: the first row's check came in, and the
		// second row, marked too, takes the place in the same round.
		l, store, workspace := uncheckedLane(t, markedRow("first@example.net"), markedRow("second@example.net"))
		store.EXPECT().UncheckedFirstFacts(gomock.Any(), "ws-1", "first@example.net").Return(domain.EmailCheck{Status: "valid"}, nil, nil).Times(1)
		store.EXPECT().ClearUncheckedFirst(gomock.Any(), "ws-1", gomock.Any()).Return(nil).Times(1)
		store.EXPECT().UncheckedFirstFacts(gomock.Any(), "ws-1", "second@example.net").Return(domain.EmailCheck{}, nil, nil).AnyTimes()

		l.round(t, workspace)
		l.round(t, workspace)

		assert.ElementsMatch(t, []string{"first@example.net", "second@example.net"}, l.sent())
	})

	t.Run("a read that fails: the email waits, nothing is sent, the claim and the place are given back", func(t *testing.T) {
		l, store, workspace := uncheckedLane(t, markedRow("who@example.net"))
		row := l.queue.rows[0]
		store.EXPECT().UncheckedFirstFacts(gomock.Any(), "ws-1", "who@example.net").Return(domain.EmailCheck{}, nil, errors.New("database is down")).Times(1)

		l.round(t, workspace)

		assert.Empty(t, l.sent(), "nothing is sent")
		assert.Equal(t, 1, l.queue.claimReleasedCount("intg-1"), "the claim is given back")
		assert.Equal(t, domain.EmailQueueStatusPending, l.queue.rowCopy(row.ID).Status, "the row is still waiting")
		assert.Equal(t, 0, classSlots(l), "and holds no place")
		assert.Equal(t, 0, l.queue.sentCount("intg-1"))
	})

	t.Run("an unmarked row is not looked at again", func(t *testing.T) {
		// No expectation on the store: a call fails the test.
		l, _, workspace := uncheckedLane(t, mailRow("intg-1", "plain@example.net"))
		l.queue.rows[0].Payload.FromAddress = "news@news.example.com"

		l.round(t, workspace)

		assert.Equal(t, []string{"plain@example.net"}, l.sent())
	})

	t.Run("without a store the worker sends as it always did", func(t *testing.T) {
		l := newThrottleLane(t, batchOf(10), 0, markedRow("who@example.net"))

		l.round(t, capsWorkspace("news.example.com"))

		assert.Equal(t, []string{"who@example.net"}, l.sent())
	})
}

func TestEmailQueueWorker_UncheckedFirst_TheRefreshRunsEveryFiveMinutes(t *testing.T) {
	l := newThrottleLane(t, batchOf(10), 0)
	store := mocks.NewMockUncheckedFirstStore(gomock.NewController(t))
	l.w.SetUncheckedFirstStore(store)
	l.w.now = l.clock.Now
	workspace := capsWorkspace("news.example.com")
	rules := domain.DefaultSendingRules()
	workspace.Settings.SendingRules = &rules

	store.EXPECT().RefreshUncheckedFirst(gomock.Any(), "ws-1", []string{"Welcome"}, "", 1000).Return(int64(0), "", nil).Times(1)
	l.round(t, workspace)
	l.clock.Advance(4 * time.Minute)
	l.round(t, workspace)

	store.EXPECT().RefreshUncheckedFirst(gomock.Any(), "ws-1", []string{"Welcome"}, "", 1000).Return(int64(3), "", nil).Times(1)
	l.clock.Advance(time.Minute + time.Second)
	l.round(t, workspace)

	// A refresh that fails is tried again in a minute, not in five.
	store.EXPECT().RefreshUncheckedFirst(gomock.Any(), "ws-1", []string{"Welcome"}, "", 1000).Return(int64(0), "", errors.New("down")).Times(1)
	l.clock.Advance(5 * time.Minute)
	l.round(t, workspace)
	l.clock.Advance(30 * time.Second)
	l.round(t, workspace)
	store.EXPECT().RefreshUncheckedFirst(gomock.Any(), "ws-1", []string{"Welcome"}, "", 250).Return(int64(0), "", nil).Times(1)
	l.clock.Advance(31 * time.Second)
	l.round(t, workspace)
}

// The refresh goes batch by batch to the end. A batch that fails ends it, and the next try goes on from
// there with a smaller batch, or from the first row when not even the smallest works; the third failure in a row is an error in the log, once, and so is the
// first success after it a line.
func TestEmailQueueWorker_UncheckedFirst_TheRefreshGoesOnWhereItFailed(t *testing.T) {
	l := newThrottleLane(t, batchOf(10), 0)
	store := mocks.NewMockUncheckedFirstStore(gomock.NewController(t))
	l.w.SetUncheckedFirstStore(store)
	l.w.now = l.clock.Now
	records := &logRecords{}
	l.w.logger = &capturingLogger{records: records}
	workspace := capsWorkspace("news.example.com")
	next := func(after string, batch int, last string, err error) *gomock.Call {
		return store.EXPECT().RefreshUncheckedFirst(gomock.Any(), "ws-1", gomock.Any(), after, batch).Return(int64(0), last, err).Times(1)
	}
	down := errors.New("canceling statement due to user request")
	gomock.InOrder(
		next("", 1000, "id-1", nil), next("id-1", 1000, "id-2", nil), next("id-2", 1000, "", down),
		next("id-2", 250, "", down),
		next("id-2", 62, "", down),
		next("id-2", 15, "", down),
		next("id-2", 10, "", down),
		next("", 10, "id-1", nil), next("id-1", 10, "", nil), // not stuck behind a batch that never works
		next("", 1000, "", down),
	)
	count := func(part string) int { return len(records.matching(part)) }

	l.round(t, workspace)
	for i := 0; i < 2; i++ {
		l.clock.Advance(time.Minute + time.Second)
		l.round(t, workspace)
	}
	assert.Equal(t, 1, count("three times in a row"), "the third failure is the alert")
	for i := 0; i < 2; i++ {
		l.clock.Advance(time.Minute + time.Second)
		l.round(t, workspace)
	}
	assert.Equal(t, 1, count("three times in a row"), "said once, not every minute")
	assert.Equal(t, 0, count("are refreshed again"))
	l.clock.Advance(time.Minute + time.Second)
	l.round(t, workspace)
	assert.Equal(t, 1, count("are refreshed again"))
	l.clock.Advance(5*time.Minute + time.Second)
	l.round(t, workspace)
}

// A refresh that hangs holds up no email: the round sends and ends, and no second refresh starts.
func TestEmailQueueWorker_UncheckedFirst_TheRefreshHoldsUpNoSend(t *testing.T) {
	l := newThrottleLane(t, batchOf(10), 0, mailRow("intg-1", "a@example.net"))
	l.queue.rows[0].Payload.FromAddress = "news@news.example.com"
	store := mocks.NewMockUncheckedFirstStore(gomock.NewController(t))
	l.w.SetUncheckedFirstStore(store)
	l.w.now = l.clock.Now
	release := make(chan struct{})
	store.EXPECT().RefreshUncheckedFirst(gomock.Any(), "ws-1", gomock.Any(), "", 1000).
		DoAndReturn(func(context.Context, string, []string, string, int) (int64, string, error) {
			<-release
			return 0, "", nil
		}).Times(1)
	workspace := capsWorkspace("news.example.com")

	within(t, 5*time.Second, func() { l.w.processWorkspace(workspace) })
	assert.Equal(t, []string{"a@example.net"}, l.sent())
	l.clock.Advance(6 * time.Minute)
	within(t, 5*time.Second, func() { l.w.processWorkspace(workspace) })

	close(release)
	l.w.uncheckedRefreshes.Wait()
}

// uncheckedRepoLane is a lane over a sender domain with no record whose repository answers what a
// process that restarts mid-day is told by message_history: the day's sends and the first emails
// among them, and the count of the day.
func uncheckedRepoLane(t *testing.T, history func() (map[string]domain.DomainSends, error), counts func() (map[string]int, error), rows ...*domain.EmailQueueEntry) (*throttleLane, *mocks.MockSenderDomainRepository) {
	t.Helper()
	l := newThrottleLane(t, batchOf(10), 0, rows...)
	repo := mocks.NewMockSenderDomainRepository(gomock.NewController(t))
	repo.EXPECT().ListForSending(gomock.Any(), "ws-1", gomock.Any()).Return(nil, nil).AnyTimes()
	repo.EXPECT().DailyCaps(gomock.Any(), "ws-1").Return(map[string]int{}, nil).AnyTimes()
	repo.EXPECT().SendTimesSince(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).
		DoAndReturn(func(context.Context, string, []string, time.Time) (map[string]domain.DomainSends, error) {
			return history()
		}).AnyTimes()
	repo.EXPECT().SendCountsSince(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).
		DoAndReturn(func(context.Context, string, []string, time.Time) (map[string]int, error) { return counts() }).AnyTimes()
	l.w.SetSenderDomainRepo(repo)
	l.w.now = l.clock.Now
	return l, repo
}

func TestEmailQueueWorker_UncheckedFirst_ARestartKeepsTheDay(t *testing.T) {
	// A domain with no record: the seed reads the first emails it sent today and the day's count. Two
	// first emails were sent in the last day out of 100: floor(5% of 100) is five, so three more may go.
	now := newFakeClock().Now()
	sends := func(n int) []time.Time {
		out := make([]time.Time, n)
		for i := range out {
			out[i] = now.Add(-time.Hour)
		}
		return out
	}
	rows := make([]*domain.EmailQueueEntry, 6)
	for i := range rows {
		rows[i] = markedRow(numbered("m%d@example.net", 6)[i])
	}
	l, _ := uncheckedRepoLane(t,
		func() (map[string]domain.DomainSends, error) {
			return map[string]domain.DomainSends{"news.example.com": {
				ByGroup:        map[domain.DestinationGroup][]time.Time{domain.DestinationGroupOther: sends(100)},
				UncheckedFirst: sends(2),
			}}, nil
		},
		func() (map[string]int, error) { return map[string]int{"news.example.com": 100}, nil }, rows...)

	l.round(t, capsWorkspace("news.example.com"))

	assert.Len(t, l.sent(), 3, "floor(5% of the 100 the domain sent) is five, and two went before the restart")
}

func TestEmailQueueWorker_UncheckedFirst_ASeedThatCannotBeReadHoldsTheMarkedEmails(t *testing.T) {
	rows := []*domain.EmailQueueEntry{markedRow("marked@example.net"), capsRow("plain@example.net", "news.example.com")}
	l, _ := uncheckedRepoLane(t,
		func() (map[string]domain.DomainSends, error) { return nil, errors.New("down") },
		func() (map[string]int, error) { return map[string]int{}, nil }, rows...)

	l.round(t, capsWorkspace("news.example.com"))

	assert.Equal(t, []string{"plain@example.net"}, l.sent(), "the day's first emails cannot be counted: they wait, the checked mail goes on")
}

func TestEmailQueueWorker_UncheckedFirst_TheDayOfADomainWithNoCapIsReadOnceAMinute(t *testing.T) {
	reads := 0
	rows := make([]*domain.EmailQueueEntry, 4)
	for i := range rows {
		rows[i] = markedRow(numbered("m%d@example.net", 4)[i])
	}
	l, _ := uncheckedRepoLane(t,
		func() (map[string]domain.DomainSends, error) { return map[string]domain.DomainSends{}, nil },
		func() (map[string]int, error) { reads++; return map[string]int{"news.example.com": 1000}, nil }, rows...)
	workspace := capsWorkspace("news.example.com")

	l.round(t, workspace)
	l.round(t, workspace)
	assert.Equal(t, 1, reads, "read once for the first round and kept")
	assert.Len(t, l.sent(), 4, "floor(5% of 1,000) is 50: all four go")

	l.clock.Advance(2 * time.Minute)
	l.round(t, workspace)
	assert.Equal(t, 2, reads, "and read again when it is a minute old")
}

func TestEmailQueueWorker_UncheckedFirst_AWorkspaceWithNothingMarkedReadsNothingForIt(t *testing.T) {
	// No expectation on SendTimesSince or SendCountsSince for the domain with no cap: a call fails the test.
	l := newThrottleLane(t, batchOf(10), 0, capsRow("plain@example.net", "news.example.com"))
	repo := mocks.NewMockSenderDomainRepository(gomock.NewController(t))
	repo.EXPECT().ListForSending(gomock.Any(), "ws-1", gomock.Any()).Return(nil, nil).AnyTimes()
	repo.EXPECT().DailyCaps(gomock.Any(), "ws-1").Return(map[string]int{}, nil).AnyTimes()
	l.w.SetSenderDomainRepo(repo)

	l.round(t, capsWorkspace("news.example.com"))

	assert.Equal(t, []string{"plain@example.net"}, l.sent())
}

// The marked rows of a full class are left out of the next fetch of the round as a pair, not the group: the
// checked emails behind them, to the same group, are fetched and sent in the same round.
func TestEmailQueueWorker_UncheckedFirst_AFullClassLeavesOutItsPairAndNotTheGroup(t *testing.T) {
	var rows []*domain.EmailQueueEntry
	for i := 0; i < 30; i++ {
		rows = append(rows, markedRow(numbered("m%d@example.net", 30)[i]))
	}
	for i := 0; i < 3; i++ {
		rows = append(rows, capsRow(numbered("plain%d@example.net", 3)[i], "news.example.com"))
	}
	l, store, workspace := uncheckedLane(t, rows...)
	store.EXPECT().UncheckedFirstFacts(gomock.Any(), "ws-1", gomock.Any()).Return(domain.EmailCheck{}, nil, nil).AnyTimes()

	l.round(t, workspace)

	sent := l.sent()
	require.Len(t, sent, 4, "the one place the class has, and the three checked emails behind the marked ones, in one round")
	plain := 0
	for _, to := range sent {
		if strings.HasPrefix(to, "plain") {
			plain++
		}
	}
	assert.Equal(t, 3, plain)
}
