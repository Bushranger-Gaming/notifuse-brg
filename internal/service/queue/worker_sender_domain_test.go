package queue

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The daily caps of the sender domains, through the lane that sends the mail: a domain that
// has spent its day must not hold back the mail of the domains that have not.

// capsWorkspace is a workspace with one SES integration, "intg-1", whose senders are
// "news@<domain>" for each of the domains given.
func capsWorkspace(domains ...string) *domain.Workspace {
	workspace := throttledWorkspace(6000, nil)
	// These lanes test the caps and the warm-up, not the night pause: their workspace runs
	// with the pause off, so a warming domain's pace stays the day's 96 windows and the
	// fake clock never lands in a window that would hold the rows.
	never := domain.SendingRules{}
	never.NightPause = domain.NightPauseRule{Mode: domain.NightPauseModeNever}
	workspace.Settings.SendingRules = &never
	senders := make([]domain.EmailSender, 0, len(domains))
	for i, name := range domains {
		senders = append(senders, domain.EmailSender{ID: "sender-" + name, Email: "news@" + name, Name: "News", IsDefault: i == 0})
	}
	workspace.Integrations[0].EmailProvider.Senders = senders
	return workspace
}

// capsRow is a pending row to recipient, sent from news@fromDomain.
func capsRow(recipient, fromDomain string) *domain.EmailQueueEntry {
	row := mailRow("intg-1", recipient)
	row.Payload.FromAddress = "news@" + fromDomain
	return row
}

// capsLane is a lane whose worker reads the given caps from the sender_domains table, in a
// process that has made no send yet today.
func capsLane(t *testing.T, cfg *EmailQueueWorkerConfig, caps map[string]int, rows ...*domain.EmailQueueEntry) *throttleLane {
	t.Helper()
	l, _ := capsLaneWithHistory(t, cfg, caps, nil, rows...)
	return l
}

// sendsReads counts the reads of the sends already made, which the worker makes once for each
// domain it holds to a cap.
type sendsReads struct {
	mu    sync.Mutex
	calls [][]string
}

func (r *sendsReads) all() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][]string(nil), r.calls...)
}

// capsLaneWithHistory is capsLane for a process that began after the sends in history were
// made (by domain, when each left): the worker is told of them by message_history. A nil
// history is no send yet; a nil error is a read that succeeds.
func capsLaneWithHistory(t *testing.T, cfg *EmailQueueWorkerConfig, caps map[string]int,
	history func(l *throttleLane) (map[string]map[domain.DestinationGroup][]time.Time, error), rows ...*domain.EmailQueueEntry) (*throttleLane, *sendsReads) {
	t.Helper()
	l := newThrottleLane(t, cfg, 0, rows...)
	reads := &sendsReads{}
	ctrl := gomock.NewController(t)
	repo := mocks.NewMockSenderDomainRepository(ctrl)
	// The records the round reads for each domain's state: every one active, so nothing
	// here is held out of the fetch.
	records := make([]domain.SenderDomain, 0, len(caps))
	for name, cap := range caps {
		records = append(records, domain.SenderDomain{Domain: name, DailyCap: cap, State: domain.SenderDomainStateActive})
	}
	repo.EXPECT().ListForSending(gomock.Any(), "ws-1", gomock.Any()).Return(records, nil).AnyTimes()
	repo.EXPECT().DailyCaps(gomock.Any(), "ws-1").Return(caps, nil).AnyTimes()
	repo.EXPECT().SendTimesSince(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, domains []string, since time.Time) (map[string]map[domain.DestinationGroup][]time.Time, error) {
			reads.mu.Lock()
			reads.calls = append(reads.calls, append([]string(nil), domains...))
			reads.mu.Unlock()
			assert.Equal(t, l.clock.Now().Add(-domain.SenderDomainCapWindow), since, "the day behind now")
			if history == nil {
				return map[string]map[domain.DestinationGroup][]time.Time{}, nil
			}
			return history(l)
		}).AnyTimes()
	l.w.SetSenderDomainRepo(repo)
	return l, reads
}

// sentByPrefix counts the sends whose recipient starts with each prefix.
func sentByPrefix(sent []string, prefixes ...string) map[string]int {
	counts := make(map[string]int, len(prefixes))
	for _, to := range sent {
		for _, prefix := range prefixes {
			if strings.HasPrefix(to, prefix) {
				counts[prefix]++
			}
		}
	}
	return counts
}

func TestEmailQueueWorker_SenderDomainCaps(t *testing.T) {
	t.Run("a domain sends its cap and no more, the rest wait in the queue", func(t *testing.T) {
		var rows []*domain.EmailQueueEntry
		for i := 0; i < 6; i++ {
			rows = append(rows, capsRow(fmt.Sprintf("a%d@example.net", i), "capped.example.com"))
		}
		l := capsLane(t, batchOf(10), map[string]int{"capped.example.com": 2}, rows...)
		workspace := capsWorkspace("capped.example.com")

		l.round(t, workspace)
		l.round(t, workspace)

		assert.Len(t, l.sent(), 2, "the day holds two")
		pending := 0
		for _, row := range l.queue.rows {
			if row.Status == domain.EmailQueueStatusPending {
				pending++
			}
		}
		assert.Equal(t, 4, pending, "the other four stay queued as they are")
	})

	t.Run("a domain with no record, or a cap read that fails, sends as it always did", func(t *testing.T) {
		rows := []*domain.EmailQueueEntry{
			capsRow("a1@example.net", "free.example.com"),
			capsRow("a2@example.net", "free.example.com"),
			capsRow("a3@example.net", "free.example.com"),
		}
		l := capsLane(t, batchOf(10), map[string]int{"other.example.com": 1}, rows...)
		l.round(t, capsWorkspace("free.example.com", "other.example.com"))
		assert.Len(t, l.sent(), 3, "no record, no cap")

		ctrl := gomock.NewController(t)
		repo := mocks.NewMockSenderDomainRepository(ctrl)
		repo.EXPECT().ListForSending(gomock.Any(), "ws-1", gomock.Any()).Return(nil, errors.New("database is down")).AnyTimes()
		repo.EXPECT().DailyCaps(gomock.Any(), "ws-1").Return(nil, errors.New("database is down")).AnyTimes()
		repo.EXPECT().SendTimesSince(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
		failing := newThrottleLane(t, batchOf(10), 0, []*domain.EmailQueueEntry{
			capsRow("b1@example.net", "capped.example.com"),
			capsRow("b2@example.net", "capped.example.com"),
		}...)
		failing.w.SetSenderDomainRepo(repo)
		failing.round(t, capsWorkspace("capped.example.com"))
		assert.Len(t, failing.sent(), 2, "a read that fails enforces nothing this round")
	})

	t.Run("a cap of zero holds the domain's mail until the cap is raised", func(t *testing.T) {
		rows := []*domain.EmailQueueEntry{
			capsRow("a1@example.net", "parked.example.com"),
			capsRow("a2@example.net", "live.example.com"),
		}
		l := capsLane(t, batchOf(10), map[string]int{"parked.example.com": 0}, rows...)

		l.round(t, capsWorkspace("parked.example.com", "live.example.com"))

		assert.Equal(t, []string{"a2@example.net"}, l.sent())
	})

	t.Run("the day slides: the mail of a spent domain goes once its first send is a day old", func(t *testing.T) {
		rows := []*domain.EmailQueueEntry{
			capsRow("a1@example.net", "capped.example.com"),
			capsRow("a2@example.net", "capped.example.com"),
		}
		l := capsLane(t, batchOf(10), map[string]int{"capped.example.com": 1}, rows...)
		workspace := capsWorkspace("capped.example.com")

		l.round(t, workspace)
		require.Len(t, l.sent(), 1)

		l.clock.Advance(domain.SenderDomainCapWindow - time.Minute)
		l.round(t, workspace)
		assert.Len(t, l.sent(), 1, "still inside the day")

		l.clock.Advance(2 * time.Minute)
		l.round(t, workspace)
		assert.Len(t, l.sent(), 2, "the first send has left the day")
	})
}

func TestEmailQueueWorker_ASpentDomainDoesNotKeepTheOthersWaiting(t *testing.T) {
	t.Run("a backlog of a spent domain larger than a batch is left out of the fetch", func(t *testing.T) {
		// The spent domain's mail is the oldest in the queue and is more than a batch of ten.
		// Its first email goes; the other twenty-nine can never go today. Left in the fetch,
		// they would fill every batch and the live domain's mail behind them would never be
		// fetched at all.
		var rows []*domain.EmailQueueEntry
		for i := 0; i < 30; i++ {
			rows = append(rows, capsRow(fmt.Sprintf("spent-%02d@example.net", i), "spent.example.com"))
		}
		for i := 0; i < 5; i++ {
			rows = append(rows, capsRow(fmt.Sprintf("live-%02d@example.net", i), "live.example.com"))
		}
		l := capsLane(t, batchOf(10), map[string]int{"spent.example.com": 1, "live.example.com": 100}, rows...)
		workspace := capsWorkspace("spent.example.com", "live.example.com")

		l.round(t, workspace)

		counts := sentByPrefix(l.sent(), "spent-", "live-")
		assert.Equal(t, 1, counts["spent-"], "the spent domain sent its one")
		assert.Equal(t, 5, counts["live-"], "the live domain's mail was fetched in the same round, behind the backlog")
		assert.Equal(t, [][]string{{"spent.example.com"}}, l.queue.excludedSenderFetches["intg-1"],
			"once the round found the domain had spent its day, it fetched again without it")

		// Mail that arrives later is not stuck behind the backlog either: the next round's
		// first fetch already leaves the spent domain out.
		l.queue.mu.Lock()
		for i := 5; i < 10; i++ {
			l.queue.rows = append(l.queue.rows, capsRow(fmt.Sprintf("live-%02d@example.net", i), "live.example.com"))
		}
		l.queue.mu.Unlock()
		l.round(t, workspace)

		counts = sentByPrefix(l.sent(), "spent-", "live-")
		assert.Equal(t, 1, counts["spent-"])
		assert.Equal(t, 10, counts["live-"], "the next round sent the live domain's new mail at once")
	})

	t.Run("each domain sends exactly its cap, however deep in the queue its mail is", func(t *testing.T) {
		// Twelve domains, twenty emails each, interleaved as a sender pool queues them. Eleven
		// are held to two a day and one to seven; a batch is ten rows, a tenth of the
		// backlog, so the rows the domains cannot send would fill the batches many times over.
		const domains, perDomain = 12, 20
		caps := map[string]int{}
		var names []string
		for d := 0; d < domains; d++ {
			name := fmt.Sprintf("d%02d.example.com", d)
			names = append(names, name)
			caps[name] = 2
		}
		caps[names[domains-1]] = 7

		var rows []*domain.EmailQueueEntry
		for i := 0; i < perDomain; i++ {
			for d, name := range names {
				rows = append(rows, capsRow(fmt.Sprintf("d%02d-%02d@example.net", d, i), name))
			}
		}
		l := capsLane(t, batchOf(10), caps, rows...)
		workspace := capsWorkspace(names...)

		for round := 0; round < 40; round++ {
			l.round(t, workspace)
		}

		prefixes := make([]string, domains)
		for d := range prefixes {
			prefixes[d] = fmt.Sprintf("d%02d-", d)
		}
		counts := sentByPrefix(l.sent(), prefixes...)
		for d, name := range names {
			assert.Equal(t, caps[name], counts[prefixes[d]], "%s sends exactly its cap", name)
		}
	})
}

// The throttle keeps its history in memory, and a day is longer than a process lives: a worker
// that began after sends were made starts a domain's day from them, or a deploy would give
// every domain a second day.
func TestEmailQueueWorker_SenderDomainCapsCountTheSendsMadeBeforeTheProcessBegan(t *testing.T) {
	rows := func() []*domain.EmailQueueEntry {
		var out []*domain.EmailQueueEntry
		for i := 0; i < 5; i++ {
			out = append(out, capsRow(fmt.Sprintf("a%d@example.net", i), "capped.example.com"))
			out = append(out, capsRow(fmt.Sprintf("o%d@example.net", i), "other.example.com"))
		}
		return out
	}
	caps := map[string]int{"capped.example.com": 3, "other.example.com": 3}

	t.Run("the sends of the day behind count against the cap, the others' do not", func(t *testing.T) {
		l, reads := capsLaneWithHistory(t, batchOf(10), caps, func(l *throttleLane) (map[string]map[domain.DestinationGroup][]time.Time, error) {
			return map[string]map[domain.DestinationGroup][]time.Time{
				"capped.example.com": {domain.DestinationGroupOther: {l.clock.Now().Add(-5 * time.Hour), l.clock.Now().Add(-time.Hour)}},
			}, nil
		}, rows()...)
		workspace := capsWorkspace("capped.example.com", "other.example.com")

		l.round(t, workspace)
		l.round(t, workspace)

		counts := sentByPrefix(l.sent(), "a", "o")
		assert.Equal(t, 1, counts["a"], "two of the three were sent before the process began: one is left")
		assert.Equal(t, 3, counts["o"], "a domain with no send behind it has its whole cap")
		assert.Equal(t, [][]string{{"capped.example.com", "other.example.com"}}, reads.all(),
			"both domains' days were read once, in one query, never again")

		// The first of the sends before the process began leaves the day five hours from now,
		// as it would have had the process never stopped.
		l.clock.Advance(domain.SenderDomainCapWindow - 5*time.Hour + time.Minute)
		l.round(t, workspace)
		assert.Equal(t, 2, sentByPrefix(l.sent(), "a")["a"], "one more has a place now")
	})

	t.Run("a read that fails holds the domains to no cap this round, and is tried again", func(t *testing.T) {
		fail := true
		var failMu sync.Mutex
		l, reads := capsLaneWithHistory(t, batchOf(10), caps, func(l *throttleLane) (map[string]map[domain.DestinationGroup][]time.Time, error) {
			failMu.Lock()
			defer failMu.Unlock()
			if fail {
				return nil, errors.New("database is down")
			}
			return map[string]map[domain.DestinationGroup][]time.Time{
				"capped.example.com": {domain.DestinationGroupOther: {l.clock.Now().Add(-time.Hour), l.clock.Now().Add(-time.Hour), l.clock.Now().Add(-time.Hour)}},
			}, nil
		}, rows()...)
		workspace := capsWorkspace("capped.example.com", "other.example.com")

		l.round(t, workspace)
		assert.Len(t, l.sent(), 10, "no history to count from, so no cap to hold to: the round sends as it always did")

		failMu.Lock()
		fail = false
		failMu.Unlock()
		assert.Len(t, reads.all(), 1)
		l.round(t, workspace)
		assert.Len(t, reads.all(), 2, "the next round reads the day again")
	})
}
