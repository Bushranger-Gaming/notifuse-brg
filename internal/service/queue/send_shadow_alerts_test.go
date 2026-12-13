package queue

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// fieldLog is a logger that keeps every line with its level and the fields it was given.
type fieldLog struct {
	mu     *sync.Mutex
	lines  *[]loggedLine
	fields map[string]interface{}
}

type loggedLine struct {
	level, msg string
	fields     map[string]interface{}
}

func newFieldLog() *fieldLog { return &fieldLog{mu: &sync.Mutex{}, lines: &[]loggedLine{}} }

func (l *fieldLog) put(level, msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	*l.lines = append(*l.lines, loggedLine{level, msg, l.fields})
}
func (l *fieldLog) Debug(msg string) { l.put("debug", msg) }
func (l *fieldLog) Info(msg string)  { l.put("info", msg) }
func (l *fieldLog) Warn(msg string)  { l.put("warn", msg) }
func (l *fieldLog) Error(msg string) { l.put("error", msg) }
func (l *fieldLog) Fatal(msg string) { l.put("fatal", msg) }
func (l *fieldLog) WithField(key string, value interface{}) logger.Logger {
	return l.WithFields(map[string]interface{}{key: value})
}
func (l *fieldLog) WithFields(fields map[string]interface{}) logger.Logger {
	merged := map[string]interface{}{}
	for k, v := range l.fields {
		merged[k] = v
	}
	for k, v := range fields {
		merged[k] = v
	}
	return &fieldLog{mu: l.mu, lines: l.lines, fields: merged}
}

// events are the lines with that event, as "level".
func (l *fieldLog) events(event string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, line := range *l.lines {
		if line.fields["event"] == event {
			out = append(out, line.level)
		}
	}
	return out
}

func alertWorker(t *testing.T) (*EmailQueueWorker, *shadowSpace, *fieldLog, *time.Time) {
	t.Helper()
	log := newFieldLog()
	now := time.Date(2026, 12, 14, 3, 10, 0, 0, time.UTC)
	worker := NewEmailQueueWorker(nil, nil, nil, nil, DefaultWorkerConfig(), log)
	worker.now = func() time.Time { return now }
	return worker, worker.shadow.newSpace(now), log, &now
}

func unexplained(hour time.Time, old, new string) domain.SendDecisionDifference {
	return domain.SendDecisionDifference{Hour: hour, Moment: 3, OldCode: old, NewCode: new, Name: domain.SendDiffUnexplained, Count: 2, ExampleEntryID: "e-1"}
}

// One structured line at error level the first time an unexplained kind appears in an hour after an hour without it, once, and `_back` when it is over.
func TestShadowAlerts_Unexplained(t *testing.T) {
	worker, space, log, now := alertWorker(t)
	s := worker.shadow
	hour := func(h int) time.Time { return time.Date(2026, 12, 14, h, 0, 0, 0, time.UTC) }

	// the first time: one error line, in the hour it is counted
	s.alertOn(space, "ws-1", domain.SendDecisionBatch{Differences: []domain.SendDecisionDifference{unexplained(hour(3), "domain_spent", "may_go")}}, *now)
	assert.Equal(t, []string{"error"}, log.events("send_decision_unexplained"))

	// the same kind again, minute after minute in the same hour, and in the next: nothing more
	for minute := 11; minute < 59; minute++ {
		*now = time.Date(2026, 12, 14, 3, minute, 0, 0, time.UTC)
		s.alertOn(space, "ws-1", domain.SendDecisionBatch{Differences: []domain.SendDecisionDifference{unexplained(hour(3), "domain_spent", "may_go")}}, *now)
	}
	*now = time.Date(2026, 12, 14, 4, 5, 0, 0, time.UTC)
	s.alertOn(space, "ws-1", domain.SendDecisionBatch{Differences: []domain.SendDecisionDifference{unexplained(hour(4), "domain_spent", "may_go")}}, *now)
	assert.Equal(t, []string{"error"}, log.events("send_decision_unexplained"), "once, not every minute and not every hour it goes on")

	// another kind is another alert
	s.alertOn(space, "ws-1", domain.SendDecisionBatch{Differences: []domain.SendDecisionDifference{unexplained(hour(4), "night_workspace", "may_go")}}, *now)
	assert.Equal(t, []string{"error", "error"}, log.events("send_decision_unexplained"))

	// the known differences never alert
	s.alertOn(space, "ws-1", domain.SendDecisionBatch{Differences: []domain.SendDecisionDifference{{Hour: hour(4), Moment: 2, OldCode: "a", NewCode: "b", Name: domain.SendDiffTwoSeconds, Count: 9}}}, *now)
	assert.Equal(t, []string{"error", "error"}, log.events("send_decision_unexplained"))
	assert.Empty(t, log.events("send_decision_unexplained_back"))

	// two hours with none: it is over, once
	*now = time.Date(2026, 12, 14, 6, 5, 0, 0, time.UTC)
	s.alertOn(space, "ws-1", domain.SendDecisionBatch{}, *now)
	s.alertOn(space, "ws-1", domain.SendDecisionBatch{}, now.Add(time.Minute))
	assert.Equal(t, []string{"info"}, log.events("send_decision_unexplained_back"))

	// and when the same kind comes back after an hour without it, it is said again
	*now = time.Date(2026, 12, 14, 8, 5, 0, 0, time.UTC)
	s.alertOn(space, "ws-1", domain.SendDecisionBatch{Differences: []domain.SendDecisionDifference{unexplained(hour(8), "domain_spent", "may_go")}}, *now)
	assert.Len(t, log.events("send_decision_unexplained"), 3)
}

// The comparison is on, emails were sent in a full hour and no question was asked: once, and `_back` when it asks again.
func TestShadowAlerts_Silent(t *testing.T) {
	worker, space, log, now := alertWorker(t)
	s := worker.shadow
	hour := func(h int) time.Time { return time.Date(2026, 12, 14, h, 0, 0, 0, time.UTC) }
	space.onSince = hour(2).Add(30 * time.Minute) // on since 02:30: the hour 03 is its first full one

	// hour 03: sent and no question
	s.alertOn(space, "ws-1", domain.SendDecisionBatch{Questions: []domain.SendDecisionQuestions{{Hour: hour(3), Moment: 1, EmailsSent: 7}, {Hour: hour(3), Moment: 3, Asked: 600}}}, time.Date(2026, 12, 14, 3, 30, 0, 0, time.UTC))
	assert.Empty(t, log.events("send_decision_silent"), "the hour is not over")
	*now = time.Date(2026, 12, 14, 4, 1, 0, 0, time.UTC)
	s.alertOn(space, "ws-1", domain.SendDecisionBatch{}, *now)
	assert.Equal(t, []string{"error"}, log.events("send_decision_silent"))

	// hour 04: still silent: not said again
	s.alertOn(space, "ws-1", domain.SendDecisionBatch{Questions: []domain.SendDecisionQuestions{{Hour: hour(4), Moment: 1, EmailsSent: 3}}}, time.Date(2026, 12, 14, 4, 30, 0, 0, time.UTC))
	*now = time.Date(2026, 12, 14, 5, 1, 0, 0, time.UTC)
	s.alertOn(space, "ws-1", domain.SendDecisionBatch{}, *now)
	assert.Equal(t, []string{"error"}, log.events("send_decision_silent"), "once, not every hour")

	// hour 05: it asks again
	s.alertOn(space, "ws-1", domain.SendDecisionBatch{Questions: []domain.SendDecisionQuestions{{Hour: hour(5), Moment: 1, Asked: 40, EmailsSent: 40}}}, time.Date(2026, 12, 14, 5, 30, 0, 0, time.UTC))
	*now = time.Date(2026, 12, 14, 6, 1, 0, 0, time.UTC)
	s.alertOn(space, "ws-1", domain.SendDecisionBatch{}, *now)
	assert.Equal(t, []string{"info"}, log.events("send_decision_silent_back"))

	// an hour with nothing sent and nothing asked is quiet, not silent
	*now = time.Date(2026, 12, 14, 8, 1, 0, 0, time.UTC)
	s.alertOn(space, "ws-1", domain.SendDecisionBatch{}, *now)
	assert.Equal(t, []string{"error"}, log.events("send_decision_silent"))
}

func TestShadowAlerts_TheLineHoldsNoAddress(t *testing.T) {
	worker, space, log, now := alertWorker(t)
	worker.shadow.alertOn(space, "ws-1", domain.SendDecisionBatch{Differences: []domain.SendDecisionDifference{unexplained(hourOf(*now), "domain_spent", "may_go")}}, *now)
	lines := *log.lines
	require.NotEmpty(t, lines)
	for _, line := range lines {
		assert.NotContains(t, line.msg, "@")
		for key, value := range line.fields {
			assert.NotContains(t, fmt.Sprint(value), "@", key)
			assert.False(t, strings.Contains(key, "email") || strings.Contains(key, "address"), key)
		}
	}
}

// The fifth number: one clock is the limit counted from the last reset of the sending day instead of the last 24 hours, at the same pace.
func TestShadow_OneClock(t *testing.T) {
	cases := []struct {
		name        string
		count       oneClockCount
		more, fewer int
	}{
		{"a slower day before: the 24 hours hold the limit, the reset's day has room", oneClockCount{limit: 100, in24h: 100, sinceReset: 10, perHour: 8}, 8, 0},
		{"both clocks agree", oneClockCount{limit: 100, in24h: 40, sinceReset: 40, perHour: 8}, 0, 0},
		{"the day's sends were all after the reset and some before count in the 24 hours: the reset's clock is the stricter", oneClockCount{limit: 100, in24h: 100, sinceReset: 100, perHour: 8}, 0, 0},
		{"the reset clock has less room than the sliding one", oneClockCount{limit: 100, in24h: 20, sinceReset: 97, perHour: 8}, 0, 5},
		{"a pace that is not known does not cap the hour", oneClockCount{limit: 100, in24h: 100, sinceReset: 10}, 90, 0},
		{"a limit of 0 has no room in either", oneClockCount{limit: 0, in24h: 0, sinceReset: 0, perHour: 1}, 0, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			more, fewer := c.count.difference()
			assert.Equal(t, c.more, more)
			assert.Equal(t, c.fewer, fewer)
		})
	}
}

// It is counted from the copy: the sends of the last 24 hours and the sends since the last reset.
func TestShadow_OneClockIsCountedFromTheBuckets(t *testing.T) {
	world := newTableWorld(t)
	// 100 sends of the plain domain, 25 to 5 hours ago (after the reset at 22:00 UTC the evening before the clock) and the others before it.
	for i := 0; i < 20; i++ {
		world.sent("plain.example.com", domain.DestinationGroupOther, 1, false, 6*time.Hour+time.Duration(i)*time.Minute)
	}
	for i := 0; i < 5; i++ {
		world.sent("plain.example.com", domain.DestinationGroupOther, 1, false, 2*time.Hour+time.Duration(i)*time.Minute)
	}
	worker, reads := world.reads()
	builder := worker.newFactsBuilder(world.workspace, reads, nil)
	count, ok := builder.oneClockOf("plain.example.com")
	require.True(t, ok)
	assert.Equal(t, 100, count.limit)
	assert.Equal(t, 25, count.in24h)
	// the clock of the world is 03:00 UTC: the reset was at 22:00 UTC, 5 hours before, so the 5 sends of the last 3 hours are since it, and the 20 that are
	// 6 hours back and more are before it
	assert.Equal(t, 5, count.sinceReset)
	assert.Equal(t, 4, count.perHour, "the day's limit over 24 hours")

	_, ok = builder.oneClockOf("free.example.com")
	assert.False(t, ok, "a domain with no limit has no day to count")
}

// A comparison that has lost its emails asks nothing about them. The emails sent are counted apart from it, so the hour is told as
// silent, and not as an hour in which nothing happened.
func TestShadowAlerts_SilentWhenTheComparisonForgetsItsEmails(t *testing.T) {
	for _, lost := range []bool{true, false} {
		l := newThrottleLane(t, batchOf(10), 0)
		log := newFieldLog()
		l.w.logger, l.w.now = log, l.clock.Now
		l.w.SetSendDecisionStore(newMemoryStore())
		l.w.SetShadowLoseHandles(lost)
		workspace := capsWorkspace("news.example.com")
		workspace.Settings.SendingRules.DecisionShadow = domain.DecisionShadowOn

		l.round(t, workspace)
		l.clock.Advance(time.Hour)
		l.queue.rows = append(l.queue.rows, capsRow("a@example.net", "news.example.com"), capsRow("b@example.net", "news.example.com"))
		l.round(t, workspace)
		require.Len(t, l.sent(), 2, "the sending is not touched")
		for i := 0; i < 2; i++ {
			l.clock.Advance(time.Hour)
			l.round(t, workspace)
			l.w.ShadowWait()
		}

		want := []string(nil)
		if lost {
			want = []string{"error"}
		}
		assert.Equal(t, want, log.events("send_decision_silent"), "lost: %v", lost)
	}
}
