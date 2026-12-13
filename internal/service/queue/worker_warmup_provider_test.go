package queue

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The provider limit of a warming domain: a share of its day, per destination group, held
// beside the domain's own pacing window and day. With v56 nothing limited one provider's
// share of a warming day except a slowdown: a queue whose Microsoft rows came first gave
// Microsoft the whole day. The share is the domain's own percent (provider_shares) or,
// for a group it does not name, the integration's own ratio of its per-destination limit
// to the window total; a full (domain, group) pair is left out of the fetch as a pair, so
// the domain's rows to other groups, and other domains' rows to the group, go on.

// warmupProviderHandSet is the integration's own hand-set throttle: 5 per 15 minutes per
// destination with Microsoft 2 of them, so the integration's own ratio for Microsoft is
// 40%.
const warmupProviderHandSet = `{"enabled": true, "per_destination": true, "max_per_window": 5, "window_seconds": 900, "group_limits": {"microsoft": 2}}`

// providerRecord is a warming domain on day one with the cap given, and the domain's own
// shares per destination group (nil is none: every group takes the integration's ratio).
func providerRecord(cap int, shares map[domain.DestinationGroup]int) domain.SenderDomain {
	limit := float64(cap)
	record := warmingRecord("warm.example.com", 1)
	record.WarmupCap = &limit
	record.ProviderShares = shares
	return record
}

// providerRows are n rows of the warming domain: to Microsoft's people when outlook, to
// the rest when not.
func providerRows(n int, prefix string, outlook bool, integrationID string) []*domain.EmailQueueEntry {
	rows := manyRows(n, prefix, "warm.example.com", integrationID)
	if !outlook {
		return rows
	}
	for _, row := range rows {
		row.ContactEmail = strings.Replace(row.ContactEmail, "@example.net", "@outlook.com", 1)
	}
	return rows
}

// providerRowsOf are n rows of the domain given, to Microsoft's people when outlook.
func providerRowsOf(n int, prefix, fromDomain string, outlook bool, integrationID string) []*domain.EmailQueueEntry {
	rows := manyRows(n, prefix, fromDomain, integrationID)
	if !outlook {
		return rows
	}
	for _, row := range rows {
		row.ContactEmail = strings.Replace(row.ContactEmail, "@example.net", "@outlook.com", 1)
	}
	return rows
}

// providerWorkspace is the lane's workspace with the warming domain's senders and the
// hand-set throttle given.
func providerWorkspace(t *testing.T, handSet string, domains ...string) *domain.Workspace {
	workspace := capsWorkspace(domains...)
	workspace.Integrations[0].EmailProvider.Throttle = throttleJSON(t, handSet)
	return workspace
}

// runMinutes runs a round a minute for the minutes given.
func runMinutes(t *testing.T, l *throttleLane, workspace *domain.Workspace, minutes int) {
	t.Helper()
	for minute := 0; minute < minutes; minute++ {
		l.round(t, workspace)
		l.clock.Advance(time.Minute)
	}
}

// providerDay runs a whole day of one warming domain whose 600 Microsoft rows come first,
// then 600 others, and answers how many of each left.
func providerDay(t *testing.T, record domain.SenderDomain, handSet string) (microsoft, others, total int) {
	t.Helper()
	rows := append(providerRows(600, "m", true, "intg-1"), providerRows(600, "o", false, "intg-1")...)
	l := warmingLane(t, batchOf(200), []domain.SenderDomain{record}, rows...)
	times := runADay(t, l, providerWorkspace(t, handSet, "warm.example.com"))
	counts := sentByPrefix(l.sent(), "m", "o")
	return counts["m"], counts["o"], len(times)
}

func TestEmailQueueWorker_WarmupProviderLimit(t *testing.T) {
	t.Run("Microsoft takes 40% of the day, the rest goes to the others", func(t *testing.T) {
		record := providerRecord(480, nil) // no share of its own: the integration's ratio, 2 of 5
		require.Equal(t, 480, record.EffectiveDailyCap())

		microsoft, others, total := providerDay(t, record, warmupProviderHandSet)

		assert.Equal(t, 480, total, "the day's cap is reached: the share leaves room for the others")
		assert.Equal(t, 192, microsoft, "floor(480 * 40%) of the day to Microsoft, and not one more")
		assert.Equal(t, 288, others, "the rest of the day goes to the others")
	})

	t.Run("a full pair does not hold back another domain's Microsoft rows", func(t *testing.T) {
		// Two warming domains on one integration. The first's day is small: its Microsoft
		// pair fills early. The second's Microsoft rows, behind the first's in the queue,
		// go on to their own pair.
		small, large := providerRecord(60, nil), providerRecord(4800, nil)
		small.Domain, large.Domain = "small.example.com", "large.example.com"
		rows := append(providerRowsOf(600, "a", "small.example.com", true, "intg-1"),
			providerRowsOf(6000, "b", "large.example.com", true, "intg-1")...)
		l := warmingLane(t, batchOf(200), []domain.SenderDomain{small, large}, rows...)
		workspace := providerWorkspace(t, warmupProviderHandSet, "small.example.com", "large.example.com")

		runADay(t, l, workspace)

		counts := sentByPrefix(l.sent(), "a", "b")
		assert.Equal(t, 24, counts["a"], "the small domain's Microsoft share: floor(60 * 40%), and not one more")
		assert.Equal(t, 1920, counts["b"], "the other domain's Microsoft rows go on, to their own pair")
	})

	t.Run("a domain that is not warming keeps the integration's limits", func(t *testing.T) {
		// The share is a limit of the warm-up's day: a domain with the warm-up off is held
		// to the integration's own limits, whatever its provider_shares say — even a
		// share of 0, which would hold a warming domain's Microsoft to nothing.
		record := providerRecord(480, map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 0})
		record.WarmupEnabled = false
		record.DailyCap = 480

		microsoft, others, total := providerDay(t, record, warmupProviderHandSet)

		assert.Equal(t, 480, total, "the integration's total, as it always was")
		assert.Equal(t, 192, microsoft, "Microsoft 2 in 15 minutes of the integration's own per-destination limit")
		assert.Equal(t, 288, others)
	})

	t.Run("an own share of 0 is nothing at all, 100 is no limit", func(t *testing.T) {
		microsoft, others, _ := providerDay(t,
			providerRecord(480, map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 0}), warmupProviderHandSet)
		assert.Zero(t, microsoft, "a share of 0 is nothing at all: not one email to Microsoft")
		assert.Equal(t, 480, others, "the day's cap goes to the others whole")

		microsoft, others, _ = providerDay(t,
			providerRecord(480, map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 100}), warmupProviderHandSet)
		assert.Equal(t, 480, microsoft, "a share of 100 is no limit: the whole day may go to Microsoft, over the integration's 40%")
		assert.Zero(t, others)
	})

	t.Run("the own share wins over the integration's ratio, and null takes it back", func(t *testing.T) {
		// The integration's own ratio for Microsoft is 60% (3 of 5); a domain that names
		// its own share of 40% takes 40%, and one that names none takes the 60%.
		sixty := `{"enabled": true, "per_destination": true, "max_per_window": 5, "window_seconds": 900, "group_limits": {"microsoft": 3}}`

		microsoft, _, total := providerDay(t,
			providerRecord(480, map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 40}), sixty)
		assert.Equal(t, 480, total)
		assert.Equal(t, 192, microsoft, "the domain's own 40% wins over the integration's 60%: floor(480 * 40%)")

		microsoft, _, total = providerDay(t, providerRecord(480, nil), sixty)
		assert.Equal(t, 480, total)
		assert.Equal(t, 288, microsoft, "with no share of its own, the integration's ratio holds: floor(480 * 60%)")

		// Null, written in the middle of a day: the pair's share is the integration's
		// ratio from the next round on, and the morning's own share stays spent.
		record := providerRecord(480, map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 40})
		records := []domain.SenderDomain{record}
		rows := append(providerRows(600, "m", true, "intg-1"), providerRows(600, "o", false, "intg-1")...)
		l := warmingLane(t, batchOf(200), records, rows...)
		workspace := providerWorkspace(t, sixty, "warm.example.com")

		runMinutes(t, l, workspace, 180) // three hours at the own 40%: 2 in 15 minutes, 24 of Microsoft

		records[0].ProviderShares = nil          // null: back to the integration's ratio
		runMinutes(t, l, workspace, 24*60-1-180) // the rest of the one day

		counts := sentByPrefix(l.sent(), "m", "o")
		assert.Equal(t, 480, counts["m"]+counts["o"], "the day's cap is reached")
		assert.LessOrEqual(t, counts["m"], 288, "null takes every group back to the integration's ratio: floor(480 * 60%)")
		assert.Greater(t, counts["m"], 24, "the 60% lets Microsoft go on past its own 40%")
	})

	t.Run("the pair's day is counted once, across two integrations", func(t *testing.T) {
		record := providerRecord(4800, map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 40})
		// The first integration's lane is served first each round, so its 600 Microsoft rows
		// use the pair's places first and the second's take what is left of the day.
		rows := append(providerRows(600, "a", true, "intg-1"), providerRows(2500, "b", true, "intg-2")...)
		rows = append(rows, providerRows(3000, "o", false, "intg-1")...)
		l := warmingLane(t, batchOf(200), []domain.SenderDomain{record}, rows...)
		workspace := providerWorkspace(t, warmupProviderHandSet, "warm.example.com")
		second := emailIntegration("intg-2", domain.EmailProviderKindSES, 6000)
		second.EmailProvider.Throttle = throttleJSON(t, warmupProviderHandSet)
		workspace.Integrations = append(workspace.Integrations, second)

		times := runADay(t, l, workspace)

		counts := sentByPrefix(l.sent(), "a", "b")
		// Two lanes draw from the domain's one pace, and the second's draws can land a few
		// places short of a whole day (the same with no share at all); the share is a cap.
		assert.LessOrEqual(t, len(times), 4800, "one day for the domain, however many integrations send from it")
		assert.GreaterOrEqual(t, len(times), 4700, "and the day is used")
		assert.LessOrEqual(t, counts["a"]+counts["b"], 1920, "the pair's day is one number: floor(4800 * 40%) to Microsoft, and not one more")
		assert.GreaterOrEqual(t, counts["a"]+counts["b"], 1800, "and the share is used")
		assert.Greater(t, counts["a"], 0)
		assert.Greater(t, counts["b"], 0, "both integrations send from the domain's one pair")
	})

	t.Run("60 rows of a full pair before one row that may go", func(t *testing.T) {
		// The pair spent its share of the day before this process began: 40 of 40 emails
		// of the 100-cap domain went to Microsoft. Its 60 Microsoft rows are older than
		// the one row behind them, and none can go today: left in the fetch they would
		// fill each batch, and the one row that may go would wait behind them. It leaves
		// in the first round.
		record := providerRecord(100, map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 40})
		rows := append(providerRows(60, "m", true, "intg-1"), providerRows(1, "x", false, "intg-1")...)
		l := warmingLaneWithHistory(t, batchOf(200), recordsOf(record), fortyMicrosoftBefore(t), rows...)
		workspace := providerWorkspace(t, warmupProviderHandSet, "warm.example.com")

		l.round(t, workspace)

		sent := l.sent()
		require.Len(t, sent, 1, "the one row that may go, in the first round")
		assert.True(t, strings.HasPrefix(sent[0], "x"), "and not one of the full pair's 60")
	})

	t.Run("a restart in the middle of the day keeps the pair's day", func(t *testing.T) {
		// Three hours of the day are sent by one process; the next one reads them from
		// message_history, by domain and by the destination group each went to, and the
		// pair's day goes on from there: a restart must not give Microsoft a second share
		// of the day.
		record := providerRecord(4800, map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 40})
		rows := append(providerRows(2500, "m", true, "intg-1"), providerRows(3000, "o", false, "intg-1")...)
		first := warmingLane(t, batchOf(200), []domain.SenderDomain{record}, rows...)
		workspace := providerWorkspace(t, warmupProviderHandSet, "warm.example.com")

		runMinutes(t, first, workspace, 180)

		second := warmingLaneWithHistory(t, batchOf(200), recordsOf(record), historyOfLane(first), rows...)
		second.clock.t = first.clock.t                // the clock goes on where the first process left it
		runMinutes(t, second, workspace, 24*60-1-180) // the rest of the one day

		microsoft, others := 0, 0
		for _, sent := range append(first.sent(), second.sent()...) {
			if strings.HasSuffix(sent, "@outlook.com") {
				microsoft++
				continue
			}
			others++
		}
		assert.LessOrEqual(t, microsoft+others, 4800, "the day's cap for the domain, across the restart")
		assert.Equal(t, 1920, microsoft, "the pair's day is kept: 1,920 to Microsoft in the day, across both processes")
		assert.Greater(t, others, 0)
	})

	t.Run("the pair's window comes from the open windows", func(t *testing.T) {
		// The night pause closes 01:00-08:00, so 68 of the day's windows are open and the
		// domain's pace is ceil(480 / 68) = 8 a window; the pair's window is
		// ceil(8 * 40%) = 4 in 15 minutes, not the 2 the 96-window reading gives.
		record := providerRecord(480, map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 40})
		rows := append(providerRows(600, "m", true, "intg-1"), providerRows(600, "o", false, "intg-1")...)
		l := warmingLane(t, batchOf(200), []domain.SenderDomain{record}, rows...)
		// This workspace runs the default pause (01:00-08:00), unlike capsWorkspace's never.
		workspace := providerWorkspace(t, `{"enabled": true, "per_destination": true, "max_per_window": 5, "window_seconds": 900}`, "warm.example.com")
		workspace.Settings.SendingRules = nil
		// The worker's clock is the throttle's, so the rounds see the window they send in.
		l.w.now = l.clock.Now
		night := l.nightOf(t)
		l.w.SetNightPauseRepo(night)

		times := runADay(t, l, workspace)

		counts := sentByPrefix(l.sent(), "m", "o")
		assert.Len(t, times, 480, "the day's cap is reached, through the pause")
		assert.Equal(t, 192, counts["m"], "floor(480 * 40%) of the day to Microsoft")
		most := mostIn(timesOf(l, func(to string) bool {
			return strings.HasSuffix(to, "@outlook.com")
		}), domain.SenderWarmupWindow)
		assert.Equal(t, 4, most, "the pair's window: ceil(ceil(480 / 68) * 40%) = 4 in 15 minutes, not 2")
	})
}

// recordsOf is the records a lane's repo answers, one domain per record given.
func recordsOf(records ...domain.SenderDomain) []domain.SenderDomain {
	return records
}

// fortyMicrosoftBefore answers, as a restart's read of message_history would, 40 sends of
// the day behind now, all of them to Microsoft's people.
func fortyMicrosoftBefore(t *testing.T) func(l *throttleLane) (map[string]map[domain.DestinationGroup][]time.Time, error) {
	return func(l *throttleLane) (map[string]map[domain.DestinationGroup][]time.Time, error) {
		sends := make([]time.Time, 40)
		for i := range sends {
			sends[i] = l.clock.Now().Add(-time.Hour)
		}
		return map[string]map[domain.DestinationGroup][]time.Time{
			"warm.example.com": {domain.DestinationGroupMicrosoft: sends},
		}, nil
	}
}

// historyOfLane answers what a process that restarts mid-day is told by message_history,
// read off a lane's own sends: for each domain, when its messages were sent, by the
// destination group each went to.
func historyOfLane(l *throttleLane) func(*throttleLane) (map[string]map[domain.DestinationGroup][]time.Time, error) {
	return func(*throttleLane) (map[string]map[domain.DestinationGroup][]time.Time, error) {
		l.mu.Lock()
		defer l.mu.Unlock()
		history := map[string]map[domain.DestinationGroup][]time.Time{}
		for to, at := range l.sentAt {
			group := domain.DestinationGroupOf(to)
			if history["warm.example.com"] == nil {
				history["warm.example.com"] = map[domain.DestinationGroup][]time.Time{}
			}
			history["warm.example.com"][group] = append(history["warm.example.com"][group], at)
		}
		return history, nil
	}
}

// timesOf answers when the emails sent to a recipient the keep function says, oldest
// first, on the throttle's clock.
func timesOf(l *throttleLane, keep func(string) bool) []time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	var times []time.Time
	for to, at := range l.sentAt {
		if keep(to) {
			times = append(times, at)
		}
	}
	sortTimesProvider(times)
	return times
}

func sortTimesProvider(times []time.Time) {
	for i := 1; i < len(times); i++ {
		for j := i; j > 0 && times[j].Before(times[j-1]); j-- {
			times[j], times[j-1] = times[j-1], times[j]
		}
	}
}

// warmingLaneWithHistory is warmingLane whose read of the sends already made answers
// history: what a process that restarts mid-day is told by message_history, by domain
// and by the destination group each send went to.
func warmingLaneWithHistory(t *testing.T, cfg *EmailQueueWorkerConfig, records []domain.SenderDomain,
	history func(l *throttleLane) (map[string]map[domain.DestinationGroup][]time.Time, error), rows ...*domain.EmailQueueEntry) *throttleLane {
	t.Helper()
	l := newThrottleLane(t, cfg, 0, rows...)
	ctrl := gomock.NewController(t)
	repo := mocks.NewMockSenderDomainRepository(ctrl)
	caps := make(map[string]int, len(records))
	for _, record := range records {
		caps[record.Domain] = record.EffectiveDailyCap()
	}
	repo.EXPECT().ListForSending(gomock.Any(), "ws-1", gomock.Any()).Return(records, nil).AnyTimes()
	repo.EXPECT().DailyCaps(gomock.Any(), "ws-1").Return(caps, nil).AnyTimes()
	repo.EXPECT().SendTimesSince(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ []string, _ time.Time) (map[string]map[domain.DestinationGroup][]time.Time, error) {
			if history == nil {
				return map[string]map[domain.DestinationGroup][]time.Time{}, nil
			}
			return history(l)
		}).AnyTimes()
	l.w.SetSenderDomainRepo(repo)
	return l
}

// nightOf answers a night pause repository that reads the workspace's rows as the test
// set them, here none: the workspace's own rule answers for every sender.
func (l *throttleLane) nightOf(t *testing.T) *mocks.MockNightPauseRepository {
	t.Helper()
	ctrl := gomock.NewController(t)
	night := mocks.NewMockNightPauseRepository(ctrl)
	night.EXPECT().List(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	return night
}
