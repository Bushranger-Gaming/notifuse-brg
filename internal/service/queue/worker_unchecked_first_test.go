package queue

import (
	"errors"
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
	l.w.lastUncheckedRefresh["ws-1"] = l.clock.Now()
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

	store.EXPECT().RefreshUncheckedFirst(gomock.Any(), "ws-1").Return(int64(0), nil).Times(1)
	l.round(t, workspace)
	l.clock.Advance(4 * time.Minute)
	l.round(t, workspace)

	store.EXPECT().RefreshUncheckedFirst(gomock.Any(), "ws-1").Return(int64(3), nil).Times(1)
	l.clock.Advance(time.Minute + time.Second)
	l.round(t, workspace)

	// A refresh that fails is tried again in a minute, not in five.
	store.EXPECT().RefreshUncheckedFirst(gomock.Any(), "ws-1").Return(int64(0), errors.New("down")).Times(1)
	l.clock.Advance(5 * time.Minute)
	l.round(t, workspace)
	l.clock.Advance(30 * time.Second)
	l.round(t, workspace)
	store.EXPECT().RefreshUncheckedFirst(gomock.Any(), "ws-1").Return(int64(0), nil).Times(1)
	l.clock.Advance(31 * time.Second)
	l.round(t, workspace)
}

func TestEmailQueueWorker_UncheckedFirst_ARestartKeepsTheDay(t *testing.T) {
	// A domain with no record: the seed reads its day, the unchecked class among it. Two first emails
	// were sent in the last day out of 100, and the share of 5% is five: three more may go.
	now := newFakeClock().Now()
	sends := func(n int, age time.Duration) []time.Time {
		out := make([]time.Time, n)
		for i := range out {
			out[i] = now.Add(-age)
		}
		return out
	}
	history := func(*throttleLane) (map[string]domain.DomainSends, error) {
		return map[string]domain.DomainSends{"news.example.com": {
			ByGroup:        map[domain.DestinationGroup][]time.Time{domain.DestinationGroupOther: sends(100, time.Hour)},
			UncheckedFirst: sends(2, time.Hour),
		}}, nil
	}
	rows := make([]*domain.EmailQueueEntry, 6)
	for i := range rows {
		rows[i] = markedRow(numbered("m%d@example.net", 6)[i])
	}
	l := warmingLaneWithHistory(t, batchOf(10), nil, history, rows...)

	l.round(t, capsWorkspace("news.example.com"))

	assert.Len(t, l.sent(), 3, "floor(5% of the 100 the domain sent) is five, and two went before the restart")
}

func TestEmailQueueWorker_UncheckedFirst_ASeedThatCannotBeReadHoldsTheMarkedEmails(t *testing.T) {
	failing := func(*throttleLane) (map[string]domain.DomainSends, error) { return nil, errors.New("down") }
	rows := []*domain.EmailQueueEntry{markedRow("marked@example.net"), capsRow("plain@example.net", "news.example.com")}
	l := warmingLaneWithHistory(t, batchOf(10), nil, failing, rows...)

	l.round(t, capsWorkspace("news.example.com"))

	assert.Equal(t, []string{"plain@example.net"}, l.sent(), "the day's first emails cannot be counted: they wait, the checked mail goes on")
}
