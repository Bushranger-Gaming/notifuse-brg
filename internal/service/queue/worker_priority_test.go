package queue

import (
	"slices"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// queuedAt is a pending automation row of an integration, with the priority and the age it was
// queued with. A row's age is how long ago it was created, so a large age is an old row.
func queuedAt(integrationID, email string, priority int, age time.Duration) *domain.EmailQueueEntry {
	row := mailRow(integrationID, email)
	row.SourceType = domain.EmailQueueSourceAutomation
	row.SourceID = "auto-1"
	row.Priority = priority
	row.CreatedAt = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC).Add(-age)
	return row
}

// backlog is n marketing rows addressed by format (numbered from 1), queued hours ago, the first
// the oldest.
func backlog(integrationID, format string, n int) []*domain.EmailQueueEntry {
	emails := numbered(format, n)
	rows := make([]*domain.EmailQueueEntry, n)
	for i, email := range emails {
		rows[i] = queuedAt(integrationID, email, domain.EmailQueuePriorityMarketing, time.Duration(10*60-i)*time.Minute)
	}
	return rows
}

func TestEmailQueueWorker_HighPriorityRowsGoFirst(t *testing.T) {
	t.Run("a newer high priority row is sent ahead of the older rows of the same integration", func(t *testing.T) {
		rows := backlog("intg-1", "cold%d@example.com", 20)
		welcome := queuedAt("intg-1", "welcome@example.com", domain.EmailQueuePriorityHigh, time.Second)
		l := newThrottleLane(t, batchOf(1), 0, append(rows, welcome)...)
		workspace := throttledWorkspace(6000, nil)

		l.round(t, workspace)
		assert.Equal(t, []string{"welcome@example.com"}, l.sent(), "the newest row of the queue goes first")

		l.round(t, workspace)
		assert.Equal(t, []string{"welcome@example.com", "cold1@example.com"}, l.sent(), "the backlog goes on in its own order")
	})

	t.Run("at the cold campaign's pace of six a minute, a welcome email does not wait for the backlog", func(t *testing.T) {
		rows := backlog("intg-1", "cold%d@example.com", 600)
		welcome := queuedAt("intg-1", "welcome@example.com", domain.EmailQueuePriorityHigh, time.Second)
		l := newThrottleLane(t, DefaultWorkerConfig(), 0, append(rows, welcome)...)
		workspace := throttledWorkspace(6, nil)

		l.round(t, workspace)

		assert.Equal(t, []string{"welcome@example.com"}, l.sent(), "the one email the pace allows is the welcome email")
		assert.Equal(t, []int{1}, l.queue.fetchLimits("intg-1"), "a lane at six a minute fetches one row a round")
		assert.Equal(t, 600, l.queue.pending(), "the backlog is all still queued")
	})

	t.Run("without a high priority row the queue is first in, first out as it was", func(t *testing.T) {
		rows := backlog("intg-1", "cold%d@example.com", 5)
		later := queuedAt("intg-1", "later@example.com", domain.EmailQueuePriorityMarketing, time.Second)
		l := newThrottleLane(t, batchOf(1), 0, append(rows, later)...)
		workspace := throttledWorkspace(6000, nil)

		l.round(t, workspace)

		assert.Equal(t, []string{"cold1@example.com"}, l.sent())
	})

	t.Run("high priority rows go in the order they were queued", func(t *testing.T) {
		rows := backlog("intg-1", "cold%d@example.com", 3)
		first := queuedAt("intg-1", "first@example.com", domain.EmailQueuePriorityHigh, 2*time.Minute)
		second := queuedAt("intg-1", "second@example.com", domain.EmailQueuePriorityHigh, time.Minute)
		l := newThrottleLane(t, batchOf(1), 0, append(rows, second, first)...)
		workspace := throttledWorkspace(6000, nil)

		l.round(t, workspace)
		l.round(t, workspace)
		l.round(t, workspace)

		assert.Equal(t, []string{"first@example.com", "second@example.com", "cold1@example.com"}, l.sent())
	})

	t.Run("a high priority row of one integration does not move the rows of another", func(t *testing.T) {
		welcome := queuedAt("intg-2", "welcome@example.com", domain.EmailQueuePriorityHigh, time.Second)
		rows := append(backlog("intg-1", "cold%d@example.com", 3), welcome)
		l := newThrottleLane(t, batchOf(1), 0, rows...)
		workspace := throttledWorkspace(6000, nil)

		l.round(t, workspace)

		assert.Equal(t, []string{"cold1@example.com"}, l.sent(), "intg-1's lane takes its own oldest row, the other integration's welcome email waits for its lane")
	})

	// A step with a recency setting queues its contacts across the numbers of a band (a
	// high step with two tiers writes 1, 2 and 3; a normal one 5, 6 and 7). The worker
	// sends them in that order, whatever their age.
	t.Run("the bands of a recency step go in their order, whatever their age", func(t *testing.T) {
		rows := []*domain.EmailQueueEntry{
			queuedAt("intg-1", "archive@example.com", domain.RecencyPriorityNormalBase+2, time.Second),
			queuedAt("intg-1", "dormant@example.com", domain.RecencyPriorityNormalBase+1, 2*time.Minute),
			queuedAt("intg-1", "active@example.com", domain.RecencyPriorityNormalBase, 3*time.Minute),
			queuedAt("intg-1", "welcome@example.com", domain.RecencyPriorityHighBase, 4*time.Minute),
		}
		l := newThrottleLane(t, batchOf(1), 0, rows...)
		workspace := throttledWorkspace(6000, nil)

		for range 4 {
			l.round(t, workspace)
		}

		assert.Equal(t, []string{
			"welcome@example.com",
			"active@example.com",
			"dormant@example.com",
			"archive@example.com",
		}, l.sent(), "the freshest band of each step goes first, the oldest row within the queue last")
	})
}

// The destination throttle holds a row back when its group's window is full, and the fetch leaves
// that group out, so a high priority row that is held back neither starves the other groups nor
// loses its place: it waits as any row does and is the first of its group when the window opens.
func TestEmailQueueWorker_HighPriorityAndTheDestinationThrottle(t *testing.T) {
	const high, normal = domain.EmailQueuePriorityHigh, domain.EmailQueuePriorityMarketing

	// oneEach is a throttle whose total is the sum of the groups' limits, so a full group is
	// the only thing that holds a row back.
	oneEach := func(t *testing.T) *domain.ThrottleSettings {
		return throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 5, "window_seconds": 300,
			"group_limits": {"gmail": 1, "microsoft": 1, "yahoo": 1, "apple": 1, "other": 1}}`)
	}

	t.Run("a high priority row takes its group's place ahead of older rows of the group", func(t *testing.T) {
		rows := append(backlog("intg-1", "g%d@gmail.com", 4),
			queuedAt("intg-1", "welcome@gmail.com", high, time.Second))
		rows = append(rows, queuedAt("intg-1", "o1@outlook.com", normal, 5*time.Hour))
		l := newThrottleLane(t, batchOf(10), 0, rows...)
		workspace := throttledWorkspace(6000, oneEach(t))

		l.round(t, workspace)

		assert.ElementsMatch(t, []string{"welcome@gmail.com", "o1@outlook.com"}, l.sent(),
			"Gmail's one place goes to the welcome email, Outlook is sent beside it")
	})

	t.Run("a high priority row whose group is full waits, and the other groups are sent", func(t *testing.T) {
		// Gmail's window is used by an older marketing row.
		rows := append(backlog("intg-1", "g%d@gmail.com", 3), mailRows("intg-1", "o1@outlook.com", "o2@outlook.com")...)
		for _, row := range rows[3:] {
			row.Priority = normal
			row.CreatedAt = time.Date(2026, 12, 9, 6, 0, 0, 0, time.UTC)
		}
		l := newThrottleLane(t, batchOf(2), 0, rows...)
		workspace := throttledWorkspace(6000, oneEach(t))

		l.round(t, workspace)
		require.Equal(t, []string{"g1@gmail.com", "o1@outlook.com"}, sortedCopy(l.sent()), "each group takes its one place")

		// A welcome email to a Gmail address is queued while Gmail's window is full. Newer
		// than everything and first in line, it is the whole of what a fetch of two would
		// return, were Gmail not left out of it.
		l.queue.mu.Lock()
		l.queue.rows = append(l.queue.rows,
			queuedAt("intg-1", "welcome1@gmail.com", high, 2*time.Second),
			queuedAt("intg-1", "welcome2@gmail.com", high, time.Second))
		l.queue.mu.Unlock()

		l.round(t, workspace)

		assert.Equal(t, []string{"g1@gmail.com", "o1@outlook.com"}, sortedCopy(l.sent()), "Outlook's window is full too: nothing more goes")
		for _, id := range []string{"intg-1-row-welcome1@gmail.com", "intg-1-row-welcome2@gmail.com"} {
			status, attempts := rowStatus(l.laneTest, id)
			assert.Equal(t, domain.EmailQueueStatusPending, status, id)
			assert.Zero(t, attempts, id, "held back is not an attempt")
			assert.Zero(t, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.claims }, id), id)
		}
		assert.Zero(t, l.queue.failedCount("intg-1"))
		assert.Zero(t, l.queue.releasedCount("intg-1"))

		// Another group's rows queued behind the held back ones are still sent.
		l.queue.mu.Lock()
		l.queue.rows = append(l.queue.rows, queuedAt("intg-1", "y1@yahoo.com", normal, time.Second))
		l.queue.mu.Unlock()
		l.round(t, workspace)
		assert.Contains(t, l.sent(), "y1@yahoo.com", "a group with a place left is not held up by Gmail's high priority rows")
		assert.NotContains(t, l.sent(), "welcome1@gmail.com")
		leftGmailOut := false
		for _, excluded := range l.queue.excludedFetches["intg-1"] {
			leftGmailOut = leftGmailOut || slices.Contains(excluded, domain.DestinationGroupGmail)
		}
		assert.True(t, leftGmailOut, "the fetches left Gmail out, as they leave out any group whose window is full")

		// When the window opens, the high priority rows are the first of the group, ahead of
		// the older marketing rows left.
		l.clock.Advance(301 * time.Second)
		l.round(t, workspace)
		assert.Contains(t, l.sent(), "welcome1@gmail.com")
		assert.NotContains(t, l.sent(), "g2@gmail.com", "the older marketing row is still queued behind")
	})

	t.Run("a backlog of high priority rows in a full group does not fill the fetch", func(t *testing.T) {
		// Gmail's one place is used. Six high priority Gmail rows then stand ahead of every
		// other row in the queue, and a fetch is two rows.
		used := queuedAt("intg-1", "used@gmail.com", normal, 8*time.Hour)
		rows := []*domain.EmailQueueEntry{used}
		l := newThrottleLane(t, batchOf(2), 0, rows...)
		workspace := throttledWorkspace(6000, oneEach(t))
		l.round(t, workspace)
		require.Equal(t, []string{"used@gmail.com"}, l.sent())

		l.queue.mu.Lock()
		for i, email := range numbered("h%d@gmail.com", 6) {
			l.queue.rows = append(l.queue.rows, queuedAt("intg-1", email, high, time.Duration(10-i)*time.Second))
		}
		for _, email := range []string{"o1@outlook.com", "y1@yahoo.com", "i1@icloud.com"} {
			l.queue.rows = append(l.queue.rows, queuedAt("intg-1", email, normal, 6*time.Hour))
		}
		l.queue.mu.Unlock()

		l.round(t, workspace)

		assert.ElementsMatch(t, []string{"used@gmail.com", "o1@outlook.com", "y1@yahoo.com"}, l.sent(),
			"the rounds' two rows are the other groups', not Gmail's high priority rows")
		assert.Equal(t, 6, countDomain(pendingEmails(l.laneTest), "gmail.com"), "every high priority row is still queued")
	})
}

// pendingEmails are the recipients of the rows still waiting.
func pendingEmails(lt *laneTest) []string {
	lt.queue.mu.Lock()
	defer lt.queue.mu.Unlock()
	var out []string
	for _, row := range lt.queue.rows {
		if row.Status == domain.EmailQueueStatusPending {
			out = append(out, row.ContactEmail)
		}
	}
	return out
}
