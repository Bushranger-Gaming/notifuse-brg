package queue

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// throttleLane is a lane test whose destination throttle runs on a clock the test moves,
// and whose sends are recorded by recipient.
type throttleLane struct {
	*laneTest
	clock *fakeClock

	mu     sync.Mutex
	sentTo []string
	// sentAt is when each email reached the provider, on the throttle's clock.
	sentAt map[string]time.Time
}

func newThrottleLane(t *testing.T, cfg *EmailQueueWorkerConfig, jitter float64, rows ...*domain.EmailQueueEntry) *throttleLane {
	t.Helper()
	l := &throttleLane{laneTest: newLaneTest(t, cfg, rows...), clock: newFakeClock(), sentAt: map[string]time.Time{}}
	l.w.destThrottle.now = l.clock.Now
	l.w.destThrottle.jitter = func() float64 { return jitter }
	// The clock is the test's: a send that waits for its turn at the last step lets the time it
	// waits for pass on it, as it would on a clock that runs.
	l.w.destThrottle.sleep = func(ctx context.Context, d time.Duration) bool {
		l.clock.Advance(d)
		return ctx.Err() == nil
	}
	l.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).
		DoAndReturn(func(_ context.Context, request domain.SendEmailProviderRequest, _ bool) error {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.sentTo = append(l.sentTo, request.To)
			l.sentAt[request.To] = l.w.destThrottle.now()
			return nil
		}).AnyTimes()
	return l
}

// runOn puts the throttle on a clock that runs with real time, as the sends of a lane wait on
// real timers, and has the last step wait on real time too.
func (l *throttleLane) runOn(clock *driftClock) {
	l.w.destThrottle.now = clock.Now
	l.w.destThrottle.sleep = sleepFor
}

// round runs one round of every lane of the workspace.
func (l *throttleLane) round(t *testing.T, workspace *domain.Workspace) {
	t.Helper()
	within(t, 10*time.Second, func() { l.w.processWorkspace(workspace) })
	l.w.uncheckedRefreshes.Wait() // it runs beside the round
}

func (l *throttleLane) sent() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.sentTo...)
}

// batchOf is a worker configuration whose lanes fetch at most n rows a round, so that what
// a round fetches is a few rows, as it is for an integration with a modest rate.
func batchOf(n int) *EmailQueueWorkerConfig {
	cfg := DefaultWorkerConfig()
	cfg.BatchSize = n
	return cfg
}

// mailRow is a pending broadcast row of an integration addressed to email.
func mailRow(integrationID, email string) *domain.EmailQueueEntry {
	id := integrationID + "-row-" + email
	return &domain.EmailQueueEntry{
		ID:            id,
		Status:        domain.EmailQueueStatusPending,
		SourceType:    domain.EmailQueueSourceBroadcast,
		SourceID:      "bc-1",
		IntegrationID: integrationID,
		ContactEmail:  email,
		MessageID:     "msg-" + id,
		MaxAttempts:   3,
	}
}

func mailRows(integrationID string, emails ...string) []*domain.EmailQueueEntry {
	rows := make([]*domain.EmailQueueEntry, len(emails))
	for i, email := range emails {
		rows[i] = mailRow(integrationID, email)
	}
	return rows
}

func numbered(format string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf(format, i+1)
	}
	return out
}

// throttledWorkspace is a workspace with one SES integration, "intg-1", with the throttle
// and the slowdowns given.
func throttledWorkspace(rate int, throttle *domain.ThrottleSettings, slowdowns ...domain.DestinationSlowdown) *domain.Workspace {
	integration := emailIntegration("intg-1", domain.EmailProviderKindSES, rate)
	integration.EmailProvider.Throttle = throttle
	integration.EmailProvider.DestinationSlowdowns = slowdowns
	return &domain.Workspace{ID: "ws-1", Integrations: []domain.Integration{integration}}
}

func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

func TestEmailQueueWorker_DestinationThrottle(t *testing.T) {
	t.Run("a full Gmail window does not stall Outlook mail queued behind it", func(t *testing.T) {
		// The queue holds six Gmail rows, then three Outlook rows; a round fetches two. Gmail
		// is held to two a window, the integration to four: Gmail's rows cannot fill the total
		// on their own, so Outlook's keep going.
		emails := append(numbered("g%d@gmail.com", 6), numbered("o%d@outlook.com", 3)...)
		l := newThrottleLane(t, batchOf(2), 0, mailRows("intg-1", emails...)...)
		workspace := throttledWorkspace(6000, throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 4,
			"window_seconds": 300, "group_limits": {"gmail": 2}}`))

		l.round(t, workspace)
		assert.Equal(t, []string{"g1@gmail.com", "g2@gmail.com"}, l.sent(), "Gmail takes its two")

		// Gmail's window is full. The next rows in the queue are Gmail's, and a round that
		// fetched them would send nothing: Outlook's are fetched instead.
		l.round(t, workspace)
		assert.Equal(t, []string{"g1@gmail.com", "g2@gmail.com", "o1@outlook.com", "o2@outlook.com"}, l.sent())
		assert.Equal(t, [][]domain.DestinationGroup{{domain.DestinationGroupGmail}}, l.queue.excludedFetches["intg-1"])

		// The total of four is used up: nothing is left to send, and the rows left wait.
		l.round(t, workspace)
		assert.Len(t, l.sent(), 4)
	})

	t.Run("a message over the limit stays queued untouched, and goes when the window allows", func(t *testing.T) {
		emails := append(numbered("g%d@gmail.com", 6), numbered("o%d@outlook.com", 3)...)
		l := newThrottleLane(t, batchOf(2), 0, mailRows("intg-1", emails...)...)
		workspace := throttledWorkspace(6000, throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 4,
			"window_seconds": 300, "group_limits": {"gmail": 2}}`))

		for i := 0; i < 3; i++ {
			l.round(t, workspace)
		}

		// Five rows are waiting. None was claimed, so none counts an attempt, and none was
		// given back, failed or recorded as sent.
		waiting := []string{"intg-1-row-g3@gmail.com", "intg-1-row-g4@gmail.com", "intg-1-row-g5@gmail.com", "intg-1-row-g6@gmail.com", "intg-1-row-o3@outlook.com"}
		for _, id := range waiting {
			status, attempts := rowStatus(l.laneTest, id)
			assert.Equal(t, domain.EmailQueueStatusPending, status, id)
			assert.Zero(t, attempts, id)
			assert.Zero(t, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.claims }, id), id)
		}
		assert.Zero(t, l.queue.failedCount("intg-1"))
		assert.Zero(t, l.queue.releasedCount("intg-1"))
		assert.Len(t, l.historyErrs(), 4, "a history row for each email sent, none for the ones waiting")
		assert.Equal(t, 5, l.queue.pending())

		// A window later, the rest go, two of each group at a time.
		for window := 0; window < 3 && l.queue.pending() > 0; window++ {
			l.clock.Advance(301 * time.Second)
			for i := 0; i < 4; i++ {
				l.round(t, workspace)
			}
		}

		assert.Zero(t, l.queue.pending())
		assert.Equal(t, sortedCopy(emails), sortedCopy(l.sent()), "every email was sent, once")
		assert.Zero(t, l.queue.failedCount("intg-1"))
		assert.Zero(t, l.queue.releasedCount("intg-1"))
	})

	t.Run("the limit is shared by every group when the throttle is not per destination", func(t *testing.T) {
		emails := []string{"a@gmail.com", "b@outlook.com", "c@yahoo.com", "d@gmail.com", "e@icloud.com", "f@example.com"}
		l := newThrottleLane(t, batchOf(10), 0, mailRows("intg-1", emails...)...)
		workspace := throttledWorkspace(6000, enabledThrottle(false, 3, 300, false))

		l.round(t, workspace)
		assert.Equal(t, emails[:3], l.sent(), "three in all, in queue order")

		fetches := len(l.queue.fetchLimits("intg-1"))
		l.round(t, workspace)
		assert.Len(t, l.sent(), 3)
		assert.Equal(t, fetches, len(l.queue.fetchLimits("intg-1")), "a full total window leaves nothing to fetch")

		l.clock.Advance(301 * time.Second)
		l.round(t, workspace)
		assert.Equal(t, emails, l.sent())
	})

	t.Run("the rate limit per minute still applies, and the stricter of the two wins", func(t *testing.T) {
		emails := numbered("g%d@gmail.com", 5)
		l := newThrottleLane(t, batchOf(10), 0, mailRows("intg-1", emails...)...)
		// 12 a minute is one email every five seconds; the throttle would take a hundred.
		workspace := throttledWorkspace(12, enabledThrottle(true, 100, 300, false))

		l.round(t, workspace)
		l.round(t, workspace)

		assert.Equal(t, emails[:1], l.sent(), "one email, at the pace of the rate limit")
	})

	t.Run("spreading sends the window's quota apart, not at once", func(t *testing.T) {
		emails := numbered("g%d@gmail.com", 4)

		t.Run("without it the four go in one round", func(t *testing.T) {
			l := newThrottleLane(t, batchOf(10), 0.5, mailRows("intg-1", emails...)...)
			l.round(t, throttledWorkspace(6000, enabledThrottle(true, 4, 60, false)))
			assert.Len(t, l.sent(), 4)
		})

		t.Run("with it the next one is a gap away", func(t *testing.T) {
			l := newThrottleLane(t, batchOf(10), 0.5, mailRows("intg-1", emails...)...)
			workspace := throttledWorkspace(6000, enabledThrottle(true, 4, 60, true))

			l.round(t, workspace)
			assert.Equal(t, emails[:1], l.sent(), "the gap of 15s does not fall in a two second round")

			l.clock.Advance(15 * time.Second)
			l.round(t, workspace)
			assert.Equal(t, emails[:2], l.sent())

			l.clock.Advance(15 * time.Second)
			l.round(t, workspace)
			l.clock.Advance(15 * time.Second)
			l.round(t, workspace)
			assert.Equal(t, emails, l.sent(), "four in the window, a gap apart")
		})
	})

	t.Run("a slowdown lowers its group's limit while it lasts, and the others are not touched", func(t *testing.T) {
		emails := append(numbered("g%d@gmail.com", 6), numbered("o%d@outlook.com", 6)...)
		l := newThrottleLane(t, batchOf(20), 0, mailRows("intg-1", emails...)...)
		slowdown := domain.DestinationSlowdown{
			Group: domain.DestinationGroupGmail, Factor: 0.5, Until: l.clock.Now().Add(time.Hour), Reason: "421 4.7.28",
		}
		// Gmail's four halved to two, inside a total high enough to hold both groups' limits.
		workspace := throttledWorkspace(6000, throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 8,
			"window_seconds": 300, "group_limits": {"gmail": 4, "microsoft": 4}}`), slowdown)

		l.round(t, workspace)
		sentTo := l.sent()
		assert.Len(t, sentTo, 6, "two of Gmail's four, and all four of Outlook's")
		assert.Equal(t, 2, countDomain(sentTo, "gmail.com"))
		assert.Equal(t, 4, countDomain(sentTo, "outlook.com"))

		// Once the slowdown has run out the group has its whole limit back.
		l.clock.Advance(2 * time.Hour)
		l.round(t, workspace)
		assert.Equal(t, 6, countDomain(l.sent(), "gmail.com"), "the four it had left, up to the four of the window")
	})

	t.Run("a slowdown cleared before its time restores the limit", func(t *testing.T) {
		emails := numbered("g%d@gmail.com", 8)
		l := newThrottleLane(t, batchOf(20), 0, mailRows("intg-1", emails...)...)
		slowdown := domain.DestinationSlowdown{Group: domain.DestinationGroupGmail, Factor: 0.25, Until: l.clock.Now().Add(time.Hour)}

		l.round(t, throttledWorkspace(6000, enabledThrottle(true, 4, 300, false), slowdown))
		assert.Len(t, l.sent(), 1, "ceil(4 * 0.25)")

		l.clock.Advance(301 * time.Second)
		l.round(t, throttledWorkspace(6000, enabledThrottle(true, 4, 300, false)))
		assert.Len(t, l.sent(), 5, "four more once it is cleared")
	})

	t.Run("automation rows are limited the same as broadcast rows", func(t *testing.T) {
		rows := mailRows("intg-1", "a@gmail.com", "b@gmail.com", "c@gmail.com")
		for _, row := range rows {
			row.SourceType = domain.EmailQueueSourceAutomation
			row.SourceID = "auto-1"
		}
		l := newThrottleLane(t, batchOf(10), 0, rows...)
		workspace := throttledWorkspace(6000, enabledThrottle(true, 1, 300, false))

		l.round(t, workspace)

		assert.Equal(t, []string{"a@gmail.com"}, l.sent())
		assert.Equal(t, 2, l.queue.pending())
	})

	t.Run("integrations of one workspace are limited each on their own", func(t *testing.T) {
		rows := append(mailRows("intg-1", "a@gmail.com", "b@gmail.com"), mailRows("intg-2", "c@gmail.com", "d@gmail.com")...)
		l := newThrottleLane(t, batchOf(10), 0, rows...)
		first := emailIntegration("intg-1", domain.EmailProviderKindSES, 6000)
		second := emailIntegration("intg-2", domain.EmailProviderKindSES, 6000)
		first.EmailProvider.Throttle = enabledThrottle(true, 1, 300, false)
		second.EmailProvider.Throttle = enabledThrottle(true, 1, 300, false)
		workspace := &domain.Workspace{ID: "ws-1", Integrations: []domain.Integration{first, second}}

		l.round(t, workspace)

		assert.ElementsMatch(t, []string{"a@gmail.com", "c@gmail.com"}, l.sent())
	})

	t.Run("an integration without a throttle sends exactly as before", func(t *testing.T) {
		emails := append(numbered("g%d@gmail.com", 10), numbered("o%d@outlook.com", 10)...)

		for name, workspace := range map[string]*domain.Workspace{
			"no throttle":         throttledWorkspace(6000, nil),
			"a disabled throttle": throttledWorkspace(6000, &domain.ThrottleSettings{Enabled: false, PerDestination: true, MaxPerWindow: 1, WindowSeconds: 60}),
			"only expired slowdowns": throttledWorkspace(6000, nil, domain.DestinationSlowdown{
				Group: domain.DestinationGroupGmail, Factor: 0.05, Until: newFakeClock().Now().Add(-time.Minute),
			}),
		} {
			t.Run(name, func(t *testing.T) {
				// One send at a time: with several in flight, two emails a few milliseconds apart can
				// reach the provider in either order on a busy machine, which is not what is asked.
				cfg := batchOf(50)
				cfg.SendConcurrency = 1
				l := newThrottleLane(t, cfg, 0, mailRows("intg-1", emails...)...)

				l.round(t, workspace)

				assert.Equal(t, emails, l.sent(), "every row in queue order, in one round")
				assert.Empty(t, l.queue.excludedFetches["intg-1"])
				assert.Empty(t, l.w.destThrottle.buckets, "the throttle was not touched")
			})
		}
	})
}

// A round has to reach the rows of the groups that can still send, however many rows of a
// group that cannot are queued in front of them. The rows of a group are fetched ahead of
// the places it has, so a fetch can hold nothing else.
func TestEmailQueueWorker_ABacklogOfOneGroupDoesNotKeepTheOthersWaiting(t *testing.T) {
	gmailBacklog := numbered("g%d@gmail.com", 30)

	t.Run("a group that has a place later than now, spread on, is not the whole fetch", func(t *testing.T) {
		// Two a minute of Gmail's own, spread: the second Gmail email may go 15s after the
		// first, which is not in a two second round. The total's own spread is far finer, so
		// Outlook is not held back by Gmail's gap. Nothing is queued in Gmail's window yet,
		// so the first fetch cannot tell.
		emails := append(append([]string(nil), gmailBacklog...), "o1@outlook.com")
		l := newThrottleLane(t, batchOf(10), 0, mailRows("intg-1", emails...)...)
		workspace := throttledWorkspace(6000, throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 120,
			"window_seconds": 60, "spread_randomly": true, "group_limits": {"gmail": 2}}`))

		l.round(t, workspace)

		assert.ElementsMatch(t, []string{"g1@gmail.com", "o1@outlook.com"}, l.sent(), "Outlook is sent in the first round")
		assert.Equal(t, [][]domain.DestinationGroup{{domain.DestinationGroupGmail}}, l.queue.excludedFetches["intg-1"],
			"once the round found Gmail had no place left, it fetched again without it")
	})

	t.Run("a group whose places fall within the round still gets them", func(t *testing.T) {
		// 120 a minute of Gmail's own, spread: a gap of 250ms at the shortest, so the group
		// takes two places in a round of 300ms and no more. The total of 1200 a window spreads
		// at 25ms, so Outlook's place falls inside the round too.
		cfg := batchOf(10)
		cfg.RoundWindow = 300 * time.Millisecond
		emails := append(append([]string(nil), gmailBacklog...), "o1@outlook.com")
		l := newThrottleLane(t, cfg, 0, mailRows("intg-1", emails...)...)
		workspace := throttledWorkspace(6000, throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 1200,
			"window_seconds": 60, "spread_randomly": true, "group_limits": {"gmail": 120}}`))

		l.round(t, workspace)

		assert.ElementsMatch(t, []string{"g1@gmail.com", "g2@gmail.com", "o1@outlook.com"}, l.sent())
	})

	t.Run("a row the first fetch took is not taken again by the second", func(t *testing.T) {
		// Two a window of Gmail's own, four in all. The Gmail rows fill the fetch after
		// Outlook's first row, which waits for its token while the second fetch is made.
		emails := append([]string{"g0@gmail.com", "o1@outlook.com"}, gmailBacklog...)
		l := newThrottleLane(t, batchOf(10), 0, mailRows("intg-1", emails...)...)
		workspace := throttledWorkspace(300, throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 4,
			"window_seconds": 60, "group_limits": {"gmail": 2}}`))

		l.round(t, workspace)

		assert.ElementsMatch(t, []string{"g0@gmail.com", "o1@outlook.com", "g1@gmail.com"}, l.sent(), "each once")
		assert.Equal(t, uint64(3), l.w.destThrottle.seq, "three places taken, none twice")
		assert.Equal(t, []int{10, 13}, l.queue.fetchLimits("intg-1"),
			"the second fetch asks for the rows the first took on top of its own")
	})

	t.Run("a round makes no more fetches than there are groups", func(t *testing.T) {
		// Every group is spread so far apart that only its first email goes in the round. The
		// total is high enough that its own spread never keeps a first email of another group.
		var emails []string
		for _, mailDomain := range []string{"gmail.com", "outlook.com", "yahoo.com", "icloud.com", "example.com"} {
			for i := 0; i < 6; i++ {
				emails = append(emails, fmt.Sprintf("u%d@%s", i, mailDomain))
			}
		}
		l := newThrottleLane(t, batchOf(10), 0, mailRows("intg-1", emails...)...)
		workspace := throttledWorkspace(6000, throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 2400,
			"window_seconds": 60, "spread_randomly": true,
			"group_limits": {"gmail": 2, "microsoft": 2, "yahoo": 2, "apple": 2, "other": 2}}`))

		l.round(t, workspace)

		assert.Len(t, l.sent(), 5, "one email to each group")
		assert.LessOrEqual(t, len(l.queue.fetchLimits("intg-1")), len(domain.DestinationGroups))
	})
}

// driftClock runs with real time from a fixed start, and a test can move it forward by a
// jump. The sends of a lane wait on real timers, so a window only counts them truly when its
// clock runs with them.
type driftClock struct {
	mu      sync.Mutex
	base    time.Time
	started time.Time
	jump    time.Duration
}

func newDriftClock() *driftClock {
	return &driftClock{base: newFakeClock().Now(), started: time.Now()}
}

func (c *driftClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.base.Add(time.Since(c.started) + c.jump)
}

func (c *driftClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.jump += d
}

// A window counts when emails reach the provider. The integration's own rate limit can
// make a send wait after its place in the window was taken: if the place is dated from when
// it was taken, the window runs out early and the next email to the group follows closer
// than the window allows.
func TestEmailQueueWorker_DestinationWindowCountsWhenAnEmailIsSent(t *testing.T) {
	const window = 60 * time.Second
	const slack = 50 * time.Millisecond

	// 200 a minute is a token every 300ms: the Gmail email takes the second token, after the
	// Outlook one, so it goes 300ms after its place in the window was taken.
	l := newThrottleLane(t, batchOf(10), 0, mailRows("intg-1", "o1@outlook.com", "g1@gmail.com", "g2@gmail.com")...)
	clock := newDriftClock()
	l.runOn(clock)
	workspace := throttledWorkspace(200, throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 4,
		"window_seconds": 60, "group_limits": {"gmail": 1}}`))

	l.round(t, workspace)
	require.Equal(t, []string{"o1@outlook.com", "g1@gmail.com"}, l.sent(), "Gmail's second email waits for its window")

	// Jump to just before the window of the first Gmail email runs out, counted from its send.
	clock.Advance(window - 500*time.Millisecond)
	l.round(t, workspace)

	require.Equal(t, []string{"o1@outlook.com", "g1@gmail.com", "g2@gmail.com"}, l.sent())
	gap := l.sentAt["g2@gmail.com"].Sub(l.sentAt["g1@gmail.com"])
	assert.GreaterOrEqual(t, gap, window-slack, "two sends to one group are a window apart at least")
}

// The places of one round are taken before any of its emails is sent, so the gap a spread
// leaves after an email has to be counted from when that email will go, not from when its
// place was taken: its token can fall due later, and the next email to the group would
// otherwise follow it closer than the gap.
func TestEmailQueueWorker_SpreadGapCountsFromWhenTheEmailGoes(t *testing.T) {
	const slack = 50 * time.Millisecond

	// A token every 300ms; the group's gap is 500ms (a window of 60s over 60, at the shortest).
	// The Outlook emails take the first two tokens, so the first Gmail email goes at 600ms and
	// the second, whose own token falls at 900ms, may not go before 1100ms.
	l := newThrottleLane(t, batchOf(10), 0, mailRows("intg-1", "o1@outlook.com", "o2@outlook.com", "g1@gmail.com", "g2@gmail.com")...)
	l.runOn(newDriftClock())
	workspace := throttledWorkspace(200, enabledThrottle(true, 60, 60, true))

	l.round(t, workspace)

	require.ElementsMatch(t, []string{"o1@outlook.com", "o2@outlook.com", "g1@gmail.com", "g2@gmail.com"}, l.sent())
	gap := l.sentAt["g2@gmail.com"].Sub(l.sentAt["g1@gmail.com"])
	assert.GreaterOrEqual(t, gap, 500*time.Millisecond-slack, "the shortest gap of the spread, from the first Gmail email")
}

func countDomain(emails []string, mailDomain string) int {
	n := 0
	for _, email := range emails {
		if len(email) > len(mailDomain) && email[len(email)-len(mailDomain):] == mailDomain {
			n++
		}
	}
	return n
}

// The windows of an integration that is gone, or whose throttle was switched off, are
// forgotten once they have run out: the lanes no longer ask about them.
func TestEmailQueueWorker_ForgetsTheWindowsOfIntegrationsNoLaneAsksAbout(t *testing.T) {
	l := newThrottleLane(t, batchOf(10), 0)
	clock := l.clock
	l.workspaceRepo.EXPECT().List(gomock.Any()).
		Return([]*domain.Workspace{throttledWorkspace(6000, nil)}, nil).AnyTimes()

	// What an integration deleted since, and one whose throttle was switched off, left behind.
	gone := destinationPolicyFor(&throttledWorkspace(6000, enabledThrottle(false, 5, 300, false)).Integrations[0].EmailProvider, 6000, nil, clock.Now())
	for _, key := range []string{"ws-1/deleted", "ws-1/intg-1", "ws-2/other"} {
		_, ok := l.w.destThrottle.Reserve(key, key, gone, domain.DestinationGroupGmail, "", clock.Now())
		require.True(t, ok)
	}

	within(t, 10*time.Second, l.w.processAllWorkspaces)
	assert.Len(t, l.w.destThrottle.buckets, 3, "still inside their window")

	clock.Advance(retainedHistory + time.Second)
	within(t, 10*time.Second, l.w.processAllWorkspaces)
	assert.Empty(t, l.w.destThrottle.buckets)
}

// A place in the throttle is held for an email, and given back when the email is not sent.
func TestEmailQueueWorker_DestinationThrottleRefundsPlacesOfEmailsNotSent(t *testing.T) {
	const key = "ws-1/intg-1"
	workspace := throttledWorkspace(6000, enabledThrottle(true, 1, 300, false))
	integration := workspace.GetIntegrationByID("intg-1")

	reserve := func(l *throttleLane) (DestinationSlot, bool) {
		policy := destinationPolicyFor(&integration.EmailProvider, 6000, nil, l.clock.Now())
		return l.w.destThrottle.Reserve(key, key, policy, domain.DestinationGroupGmail, "", l.clock.Now())
	}

	t.Run("a circuit that opened while the row waited leaves the place free", func(t *testing.T) {
		rows := mailRows("intg-1", "a@gmail.com")
		l := newThrottleLane(t, batchOf(10), 0, rows...)
		slot, ok := reserve(l)
		require.True(t, ok)
		_, ok = reserve(l)
		require.False(t, ok, "the one place is held")
		openCircuit(t, l.w, "intg-1")

		opened := l.w.processReservedEntry(workspace, integration, rows[0], nil, nil, nil, l.w.rateLimiter.CurrentGeneration("intg-1"), slot)

		assert.Nil(t, opened)
		assert.Empty(t, l.sent())
		_, ok = reserve(l)
		assert.True(t, ok, "the email stayed queued and its place is free for the next")
	})

	t.Run("an email that was sent keeps its place", func(t *testing.T) {
		rows := mailRows("intg-1", "a@gmail.com")
		l := newThrottleLane(t, batchOf(10), 0, rows...)
		slot, ok := reserve(l)
		require.True(t, ok)

		l.w.processReservedEntry(workspace, integration, rows[0], nil, nil, nil, l.w.rateLimiter.CurrentGeneration("intg-1"), slot)

		assert.Equal(t, []string{"a@gmail.com"}, l.sent())
		_, ok = reserve(l)
		assert.False(t, ok)
	})

	t.Run("an email that was sent is dated from the moment it was handed to the provider", func(t *testing.T) {
		rows := mailRows("intg-1", "a@gmail.com")
		l := newThrottleLane(t, batchOf(10), 0, rows...)
		slot, ok := reserve(l)
		require.True(t, ok)

		// The place was taken now; the email reaches the provider five seconds later, after
		// whatever the worker waited on.
		l.clock.Advance(5 * time.Second)
		l.w.processReservedEntry(workspace, integration, rows[0], nil, nil, nil, l.w.rateLimiter.CurrentGeneration("intg-1"), slot)
		require.Equal(t, []string{"a@gmail.com"}, l.sent())

		policy := destinationPolicyFor(&integration.EmailProvider, 6000, nil, l.clock.Now())
		next, ok := l.w.destThrottle.Reserve(key, key, policy, domain.DestinationGroupGmail, "", l.clock.Now().Add(time.Hour))
		require.True(t, ok)
		assert.Equal(t, 300*time.Second, next.Delay, "a window of its own from the send, not 295s from the place")
	})
}

// A window raised from a minute to an hour counts the sends of the last hour: the ones the
// minute's window had no use for are not forgotten by the round that comes before the lanes.
func TestEmailQueueWorker_RaisingTheWindowCountsTheSendsAlreadyMade(t *testing.T) {
	l := newThrottleLane(t, batchOf(10), 0, mailRows("intg-1", "g1@gmail.com", "g2@gmail.com")...)
	current := throttledWorkspace(6000, enabledThrottle(true, 1, 60, false))
	l.workspaceRepo.EXPECT().List(gomock.Any()).DoAndReturn(
		func(context.Context) ([]*domain.Workspace, error) { return []*domain.Workspace{current}, nil }).AnyTimes()

	within(t, 10*time.Second, l.w.processAllWorkspaces)
	require.Equal(t, []string{"g1@gmail.com"}, l.sent())

	// The workspace is edited: an hour, still one a window. The send of 90s ago is inside it.
	l.clock.Advance(90 * time.Second)
	current = throttledWorkspace(6000, enabledThrottle(true, 1, 3600, false))
	within(t, 10*time.Second, l.w.processAllWorkspaces)

	assert.Equal(t, []string{"g1@gmail.com"}, l.sent(), "the second Gmail email waits for the hour")
}

// A window counts when emails reach the provider. A place taken before another can be handed
// over after it, when the worker of the first was held up on the way: the second place is then
// the first send, and the gap that follows it is owed to the next.
func TestEmailQueueWorker_SpreadGapHoldsWhenAnEarlierPlaceIsHandedOverLate(t *testing.T) {
	const key = "ws-1/intg-1"
	const slack = 50 * time.Millisecond

	workspace := throttledWorkspace(6000, enabledThrottle(true, 60, 60, true))
	integration := workspace.GetIntegrationByID("intg-1")
	rows := mailRows("intg-1", "a@gmail.com", "b@gmail.com")
	l := newThrottleLane(t, batchOf(10), 0, rows...)
	clock := newDriftClock()
	l.runOn(clock)

	// A window of a minute over 60 at the shortest gap: 500ms after each send.
	policy := destinationPolicyFor(&integration.EmailProvider, 6000, nil, clock.Now())
	first, ok := l.w.destThrottle.Reserve(key, key, policy, domain.DestinationGroupGmail, "", clock.Now().Add(time.Hour))
	require.True(t, ok)
	second, ok := l.w.destThrottle.Reserve(key, key, policy, domain.DestinationGroupGmail, "", clock.Now().Add(time.Hour))
	require.True(t, ok)
	require.InDelta(t, (500 * time.Millisecond).Seconds(), second.Delay.Seconds(), 0.05, "the second place is a gap after the first")

	// The second email goes at its time. The first is held up on the way (a slow database) and
	// reaches the provider 100ms after it: before the gap that follows the second has run out.
	clock.Advance(500 * time.Millisecond)
	generation := l.w.rateLimiter.CurrentGeneration("intg-1")
	l.w.processReservedEntry(workspace, integration, rows[1], nil, nil, nil, generation, second)
	clock.Advance(100 * time.Millisecond)
	l.w.processReservedEntry(workspace, integration, rows[0], nil, nil, nil, generation, first)

	require.Equal(t, []string{"b@gmail.com", "a@gmail.com"}, l.sent())
	gap := l.sentAt["a@gmail.com"].Sub(l.sentAt["b@gmail.com"])
	assert.GreaterOrEqual(t, gap, 500*time.Millisecond-slack, "the gap after a send holds for the send that follows it, whatever place it had")
}

// One integration, a limit of its own for each group: Gmail is held to its few while the
// mail to other domains goes at its higher one, and max_per_window holds them all together.
func TestEmailQueueWorker_LimitsOfTheirOwnPerGroup(t *testing.T) {
	emails := append(append(append(numbered("g%d@gmail.com", 5), numbered("o%d@example.com", 8)...),
		numbered("y%d@yahoo.com", 3)...), numbered("m%d@outlook.com", 4)...)
	throttle := func(t *testing.T) *domain.ThrottleSettings {
		return throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 50, "window_seconds": 300,
			"group_limits": {"gmail": 2, "other": 6}}`)
	}

	t.Run("each group sends up to its own limit in a window, and the rest wait", func(t *testing.T) {
		l := newThrottleLane(t, batchOf(30), 0, mailRows("intg-1", emails...)...)

		l.round(t, throttledWorkspace(6000, throttle(t)))

		sent := l.sent()
		assert.Equal(t, 2, countDomain(sent, "gmail.com"), "Gmail's own limit")
		assert.Equal(t, 6, countDomain(sent, "example.com"), "Other's higher one")
		assert.Equal(t, 3, countDomain(sent, "yahoo.com"), "no limit of its own: max_per_window")
		assert.Equal(t, 4, countDomain(sent, "outlook.com"))
		assert.Equal(t, 15, len(sent))
		assert.Equal(t, 0, l.queue.failedCount("intg-1"), "what waits is neither failed nor dropped")
	})

	t.Run("a slowdown lowers the group's own limit, not max_per_window", func(t *testing.T) {
		l := newThrottleLane(t, batchOf(30), 0, mailRows("intg-1", emails...)...)
		slowdown := domain.DestinationSlowdown{Group: domain.DestinationGroupOther, Factor: 0.5, Until: l.clock.Now().Add(time.Hour), Reason: "421 4.7.28"}

		l.round(t, throttledWorkspace(6000, throttle(t), slowdown))

		sent := l.sent()
		assert.Equal(t, 3, countDomain(sent, "example.com"), "ceil(6 * 0.5)")
		assert.Equal(t, 2, countDomain(sent, "gmail.com"), "the others are not touched")
	})

	t.Run("the next window sends the next of each", func(t *testing.T) {
		l := newThrottleLane(t, batchOf(30), 0, mailRows("intg-1", emails...)...)
		workspace := throttledWorkspace(6000, throttle(t))

		l.round(t, workspace)
		l.clock.Advance(301 * time.Second)
		l.round(t, workspace)

		sent := l.sent()
		assert.Equal(t, 4, countDomain(sent, "gmail.com"))
		assert.Equal(t, 8, countDomain(sent, "example.com"), "all eight: six, then the two that were left")
		assert.Equal(t, 3, countDomain(sent, "yahoo.com"), "all three: max_per_window a window")
	})

	t.Run("an integration with group limits only for some groups sends the others as before", func(t *testing.T) {
		l := newThrottleLane(t, batchOf(30), 0, mailRows("intg-1", emails...)...)
		partial := throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 4,
			"window_seconds": 300, "group_limits": {"gmail": 1}}`)

		l.round(t, throttledWorkspace(6000, partial))

		sent := l.sent()
		assert.Equal(t, 1, countDomain(sent, "gmail.com"), "the one group with a limit of its own")
		assert.Equal(t, 3, countDomain(sent, "example.com"), "the others, up to the total of four")
	})
}

// A row can be refused after it was given a place in the throttle: its From is not an address
// its integration owns, or the sender it was queued with is gone. A refused row sends nothing, so
// its place has to go back, or an integration full of refused rows would hold its window shut for
// the rows that can be sent. And the other way round: a row the throttle holds back is waiting,
// not refused, so it is never claimed, failed or counted against the integration.
func TestEmailQueueWorker_DestinationThrottleAndTheFromGuard(t *testing.T) {
	const key = "ws-1/intg-1"
	// One Gmail place a window, two in all: enough that a row of another group does not take
	// Gmail's place through the total either.
	workspace := throttledWorkspace(6000, throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 2,
		"window_seconds": 300, "group_limits": {"gmail": 1}}`))
	integration := workspace.GetIntegrationByID("intg-1")

	reserve := func(l *throttleLane) (DestinationSlot, bool) {
		policy := destinationPolicyFor(&integration.EmailProvider, 6000, nil, l.clock.Now())
		return l.w.destThrottle.Reserve(key, key, policy, domain.DestinationGroupGmail, "", l.clock.Now())
	}
	// refused is a Gmail row whose From the integration does not own.
	refused := func(email string) *domain.EmailQueueEntry {
		row := mailRow("intg-1", email)
		row.Payload.FromAddress = "stranger@elsewhere.example"
		return row
	}
	claims := func(l *throttleLane, id string) int {
		return l.queue.perRow(func(q *fakeQueue) map[string]int { return q.claims }, id)
	}

	t.Run("a row whose From the integration does not own gives its place back", func(t *testing.T) {
		rows := []*domain.EmailQueueEntry{refused("a@gmail.com")}
		l := newThrottleLane(t, batchOf(10), 0, rows...)
		slot, ok := reserve(l)
		require.True(t, ok)
		_, ok = reserve(l)
		require.False(t, ok, "the one place is held")

		opened := l.w.processReservedEntry(workspace, integration, rows[0], nil, nil, nil, l.w.rateLimiter.CurrentGeneration("intg-1"), slot)

		assert.Nil(t, opened)
		assert.Empty(t, l.sent(), "nothing reached the provider")
		assert.Equal(t, 1, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.given }, rows[0].ID), "refused for good")
		assert.Empty(t, l.w.destThrottle.buckets, "and nothing is left of its place")
		_, ok = reserve(l)
		assert.True(t, ok, "the place is free for the next email")
		assert.Zero(t, l.w.GetCircuitBreakerStats()["intg-1"].Failures, "a refused From is not a provider failure")
	})

	t.Run("so does a row whose chosen sender is gone", func(t *testing.T) {
		row := mailRow("intg-1", "a@gmail.com")
		row.Payload.SenderID = "sender-that-was-deleted"
		l := newThrottleLane(t, batchOf(10), 0, row)
		slot, ok := reserve(l)
		require.True(t, ok)

		l.w.processReservedEntry(workspace, integration, row, nil, nil, nil, l.w.rateLimiter.CurrentGeneration("intg-1"), slot)

		assert.Empty(t, l.sent())
		assert.Equal(t, 1, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.given }, row.ID))
		_, ok = reserve(l)
		assert.True(t, ok)
	})

	t.Run("a refused place does not hold the window shut for the rows behind it", func(t *testing.T) {
		// One Gmail email a window. The first row is refused, the second can be sent: it may wait
		// for the first's place for a round, but it goes once the refusal has given the place back,
		// and not a window later.
		rows := []*domain.EmailQueueEntry{refused("a@gmail.com"), mailRow("intg-1", "b@gmail.com")}
		refusedID, goodID := rows[0].ID, rows[1].ID
		l := newThrottleLane(t, batchOf(10), 0, rows...)

		l.round(t, workspace)
		l.round(t, workspace)

		assert.Equal(t, []string{"b@gmail.com"}, l.sent(), "sent within two rounds, with the clock where it was")
		assert.Equal(t, 1, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.given }, refusedID), "the refused row is refused once")
		assert.Zero(t, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.failed }, goodID), "the other is never failed")
	})

	t.Run("a row the throttle holds back is waiting, not refused", func(t *testing.T) {
		// Both rows are sendable; one Gmail email a window, so the second waits. It stays as it
		// is: not claimed, not failed, no attempt used, and the integration's failure count is
		// untouched.
		rows := mailRows("intg-1", "a@gmail.com", "b@gmail.com")
		// The queue removes a sent row from the slice it was given, so the IDs are read first.
		sentID, heldID := rows[0].ID, rows[1].ID
		l := newThrottleLane(t, batchOf(10), 0, rows...)

		l.round(t, workspace)

		assert.Equal(t, []string{"a@gmail.com"}, l.sent())
		assert.Equal(t, 1, claims(l, sentID))
		assert.Zero(t, claims(l, heldID), "never claimed")
		assert.Zero(t, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.failed }, heldID))
		assert.Zero(t, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.given }, heldID))
		assert.Equal(t, 1, l.queue.pending(), "still queued")
		assert.Zero(t, l.w.GetCircuitBreakerStats()["intg-1"].Failures)
	})

	t.Run("a refused row in another group does not take Gmail's place", func(t *testing.T) {
		// The refused row is Outlook's; Gmail's one place is for the Gmail row.
		rows := []*domain.EmailQueueEntry{refused("o@outlook.com"), mailRow("intg-1", "g@gmail.com")}
		refusedID := rows[0].ID
		l := newThrottleLane(t, batchOf(10), 0, rows...)

		l.round(t, workspace)

		assert.Equal(t, []string{"g@gmail.com"}, l.sent())
		assert.Equal(t, 1, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.given }, refusedID))
	})
}

// The settings the owner ruled on 10 Dec 2026: five a window in total, each destination group
// capped inside it. The groups add up to nine places a window, and the engine used to grant
// them all: the integration sent 6-9 where it was meant to send 5.
func TestEmailQueueWorker_MaxPerWindowIsAlsoTheTotal(t *testing.T) {
	emails := []string{
		"g1@gmail.com", "g2@gmail.com", "g3@gmail.com", "g4@gmail.com",
		"m1@outlook.com", "m2@hotmail.com", "y1@yahoo.com", "a1@icloud.com", "o1@example.com",
	}
	l := newThrottleLane(t, batchOf(20), 0, mailRows("intg-1", emails...)...)
	throttle := throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 5, "window_seconds": 60,
		"group_limits": {"gmail": 4, "microsoft": 2, "yahoo": 1, "apple": 1, "other": 1}}`)
	workspace := throttledWorkspace(6000, throttle)

	l.round(t, workspace)

	sent := l.sent()
	assert.Len(t, sent, 5, "the integration's window holds five, not the nine its groups add up to")
	assert.Equal(t, 4, countDomain(sent, "gmail.com"), "Gmail's own limit")
	assert.Equal(t, 1, countDomain(sent, "outlook.com"), "the total's fifth place")
	assert.Equal(t, 4, l.queue.pending(), "the rest stay queued, untouched")
	assert.Zero(t, l.queue.failedCount("intg-1"))

	l.clock.Advance(61 * time.Second)
	l.round(t, workspace)

	assert.Len(t, l.sent(), 9, "the next window takes the rest")
	assert.Equal(t, 1, countDomain(l.sent(), "hotmail.com"))
}
