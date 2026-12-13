package queue

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The warm-up owns the cap of a domain while it is on, and the pace of its sends: a window of
// its own, ceil(today's cap / 96) in 15 minutes, which the integration's hand-set per-window
// total does not hold below.

// warmingLane is a lane whose worker reads the given records from the sender_domains table.
func warmingLane(t *testing.T, cfg *EmailQueueWorkerConfig, records []domain.SenderDomain, rows ...*domain.EmailQueueEntry) *throttleLane {
	t.Helper()
	return warmingLaneWhoseRecordsRead(t, cfg, records, nil, rows...)
}

// warmingLaneWhoseRecordsRead is warmingLane whose separate read of the records fails with
// listErr when it is given: the caps still come from DailyCaps, which answers the effective cap.
func warmingLaneWhoseRecordsRead(t *testing.T, cfg *EmailQueueWorkerConfig, records []domain.SenderDomain, listErr error, rows ...*domain.EmailQueueEntry) *throttleLane {
	t.Helper()
	l := newThrottleLane(t, cfg, 0, rows...)
	ctrl := gomock.NewController(t)
	repo := mocks.NewMockSenderDomainRepository(ctrl)
	caps := make(map[string]int, len(records))
	for _, record := range records {
		caps[record.Domain] = record.EffectiveDailyCap() // what DailyCaps answers, worked out in SQL
	}
	if listErr != nil {
		repo.EXPECT().ListForSending(gomock.Any(), "ws-1", gomock.Any()).Return(nil, listErr).AnyTimes()
	} else {
		repo.EXPECT().ListForSending(gomock.Any(), "ws-1", gomock.Any()).Return(records, nil).AnyTimes()
	}
	repo.EXPECT().DailyCaps(gomock.Any(), "ws-1").Return(caps, nil).AnyTimes()
	repo.EXPECT().SendTimesSince(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).
		DoAndReturn(func(context.Context, string, []string, time.Time) (map[string]map[domain.DestinationGroup][]time.Time, error) {
			return map[string]map[domain.DestinationGroup][]time.Time{}, nil
		}).AnyTimes()
	l.w.SetSenderDomainRepo(repo)
	return l
}

// warmingRecord is a record of a domain whose warm-up is on at the 1-based day given, on the
// default scale with its exact limit, and a daily_cap that must not matter.
func warmingRecord(name string, day int) domain.SenderDomain {
	limit := 500.0
	for d := 2; d <= day; d++ {
		limit *= 1 + domain.WarmupGrowthForDay(domain.DefaultWarmupSteps(), d)/100
	}
	return domain.SenderDomain{
		Domain: name, DailyCap: 480, State: domain.SenderDomainStateActive,
		WarmupEnabled: true, WarmupDay: &day, WarmupStartCap: 500, WarmupCap: &limit,
		WarmupSteps: domain.DefaultWarmupSteps(),
	}
}

// manyRows is n pending rows of the integration, from news@fromDomain, to prefix00000@example.net
// and so on: every row has a recipient and an id of its own.
func manyRows(n int, prefix, fromDomain, integrationID string) []*domain.EmailQueueEntry {
	rows := make([]*domain.EmailQueueEntry, n)
	for i := range rows {
		row := mailRow(integrationID, fmt.Sprintf("%s%05d@example.net", prefix, i))
		row.Payload.FromAddress = "news@" + fromDomain
		rows[i] = row
	}
	return rows
}

// runADay runs a round a minute for a day less a minute, and returns when each email left.
func runADay(t *testing.T, l *throttleLane, workspace *domain.Workspace) []time.Time {
	t.Helper()
	for minute := 0; minute < 24*60-1; minute++ {
		l.round(t, workspace)
		l.clock.Advance(time.Minute)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	times := make([]time.Time, 0, len(l.sentAt))
	for _, at := range l.sentAt {
		times = append(times, at)
	}
	sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })
	return times
}

// mostIn is the most sends that fall in any window of the length given.
func mostIn(times []time.Time, window time.Duration) int {
	most, from := 0, 0
	for to := range times {
		for times[to].Sub(times[from]) >= window {
			from++
		}
		if n := to - from + 1; n > most {
			most = n
		}
	}
	return most
}

func TestEmailQueueWorker_WarmupPacing(t *testing.T) {
	// A domain on day 6 of the scale: 500 grown 25% four times and 15% once is 1,403.8, so the
	// day's cap is the rounded 1,404 and the window 15 in any 15 minutes (the bucket and the
	// pool pick read the rounded limit). The integration is hand-set to 5 in 15 minutes, per
	// destination.
	handSet := `{"enabled": true, "per_destination": true, "max_per_window": 5, "window_seconds": 900}`

	t.Run("a domain on day 6 on a 5-per-15-minutes integration really reaches its cap of 1,404", func(t *testing.T) {
		record := warmingRecord("warm.example.com", 6)
		require.Equal(t, 1404, record.EffectiveDailyCap())
		l := warmingLane(t, batchOf(200), []domain.SenderDomain{record}, manyRows(1700, "w", "warm.example.com", "intg-1")...)
		workspace := capsWorkspace("warm.example.com")
		workspace.Integrations[0].EmailProvider.Throttle = throttleJSON(t, handSet)

		times := runADay(t, l, workspace)

		assert.Len(t, times, 1404, "the day's cap, reached through the integration's 5-per-window total, and not one more")
		assert.Equal(t, domain.WarmupWindowLimit(1404), mostIn(times, domain.SenderWarmupWindow), "15 in 15 minutes is the domain's own pace")
	})

	t.Run("the records cannot be read all day: nothing goes, least of all at daily_cap", func(t *testing.T) {
		record := warmingRecord("warm.example.com", 6)
		record.DailyCap = 100000 // what a warming domain would run on if the limit were lost
		l := warmingLaneWhoseRecordsRead(t, batchOf(200), []domain.SenderDomain{record}, errors.New("records read failed"),
			manyRows(2500, "w", "warm.example.com", "intg-1")...)
		workspace := capsWorkspace("warm.example.com")

		times := runADay(t, l, workspace)

		assert.Empty(t, times)
	})

	t.Run("the same domain with the warm-up off is held to the hand-set total", func(t *testing.T) {
		record := warmingRecord("warm.example.com", 6)
		record.WarmupEnabled = false
		record.DailyCap = 1404
		l := warmingLane(t, batchOf(200), []domain.SenderDomain{record}, manyRows(1700, "w", "warm.example.com", "intg-1")...)
		workspace := capsWorkspace("warm.example.com")
		workspace.Integrations[0].EmailProvider.Throttle = throttleJSON(t, handSet)

		times := runADay(t, l, workspace)

		assert.Less(t, len(times), 600, "5 in 15 minutes is about 480 a day")
		assert.LessOrEqual(t, mostIn(times, domain.SenderWarmupWindow), 5)
	})

	t.Run("the cap is counted once across two integrations the domain sends from", func(t *testing.T) {
		record := warmingRecord("warm.example.com", 2) // 625
		// daily_cap is ignored while the warm-up is on
		record.DailyCap = 100000
		rows := append(manyRows(500, "a", "warm.example.com", "intg-1"), manyRows(500, "b", "warm.example.com", "intg-2")...)
		l := warmingLane(t, batchOf(200), []domain.SenderDomain{record}, rows...)
		workspace := capsWorkspace("warm.example.com")
		workspace.Integrations[0].EmailProvider.Throttle = throttleJSON(t, handSet)
		second := emailIntegration("intg-2", domain.EmailProviderKindSES, 6000)
		second.EmailProvider.Throttle = throttleJSON(t, handSet)
		workspace.Integrations = append(workspace.Integrations, second)

		times := runADay(t, l, workspace)

		assert.Len(t, times, 625, "one day bucket and one pacing window for the domain, however many integrations send from it")
		assert.LessOrEqual(t, mostIn(times, domain.SenderWarmupWindow), domain.WarmupWindowLimit(625))
		counts := sentByPrefix(l.sent(), "a", "b")
		assert.Equal(t, 625, counts["a"]+counts["b"])
		assert.Greater(t, counts["a"], 0)
		assert.Greater(t, counts["b"], 0, "both integrations send from the domain's one day")
	})

	t.Run("a domain that is not warming beside a warming one keeps the integration's limits", func(t *testing.T) {
		warm := warmingRecord("warm.example.com", 6) // 1,404 on the default scale
		plain := domain.SenderDomain{Domain: "plain.example.com", DailyCap: 100000, State: domain.SenderDomainStateActive}
		rows := append(manyRows(1700, "w", "warm.example.com", "intg-1"), manyRows(800, "p", "plain.example.com", "intg-1")...)
		l := warmingLane(t, batchOf(200), []domain.SenderDomain{warm, plain}, rows...)
		workspace := capsWorkspace("warm.example.com", "plain.example.com")
		workspace.Integrations[0].EmailProvider.Throttle = throttleJSON(t, handSet)

		runADay(t, l, workspace)

		counts := sentByPrefix(l.sent(), "w", "p")
		assert.Equal(t, 1404, counts["w"], "the warming domain reaches its cap whatever the other domain does to the total")
		assert.LessOrEqual(t, counts["p"], 500, "the other domain is held to the integration's 5-per-15-minutes total (about 480 a day)")
		assert.Greater(t, counts["p"], 0)
	})
}

// The policy itself: a warming domain draws from its window and its day, never from the
// integration's total or its per-destination limits, and a slowdown stays in force.
func TestDestinationPolicy_WarmingDomainChain(t *testing.T) {
	now := time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)
	throttle := throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 5, "window_seconds": 900}`)
	provider := &domain.EmailProvider{Kind: domain.EmailProviderKindSES, Throttle: throttle}
	policy := destinationPolicyFor(provider, 6000, map[string]int{"warm.example.com": 1526, "plain.example.com": 480}, now)
	require.NotNil(t, policy)
	policy.warm("warm.example.com", 1526, domain.SenderWarmupWindowsPerDay)

	keys := func(refs []bucketRef) []string {
		out := make([]string, len(refs))
		for i, ref := range refs {
			out[i] = ref.key
		}
		return out
	}
	assert.Equal(t, []string{"sender-domain-window:warm.example.com", "sender-domain:warm.example.com",
		"sender-domain-class-window:warm.example.com/other", "sender-domain-class:warm.example.com/other"},
		keys(policy.chain(domain.DestinationGroupOther, "warm.example.com")), "its pace and its day, no total, no group; counted per provider whether a share limits it or not")
	assert.Equal(t, []string{"*", "other", "sender-domain:plain.example.com"},
		keys(policy.chain(domain.DestinationGroupOther, "plain.example.com")), "another domain draws as it did")
	assert.Equal(t, domain.WarmupWindowLimit(1526), policy.warming["warm.example.com"].limit)
	assert.Equal(t, domain.SenderWarmupWindow, policy.warming["warm.example.com"].window)
	assert.Equal(t, 1526, policy.domains["warm.example.com"].limit)

	t.Run("a slowdown of the group still holds a warming domain", func(t *testing.T) {
		provider := &domain.EmailProvider{Kind: domain.EmailProviderKindSES, Throttle: throttle,
			DestinationSlowdowns: []domain.DestinationSlowdown{{Group: domain.DestinationGroupGmail, Factor: 0.5, Until: now.Add(time.Hour)}}}
		policy := destinationPolicyFor(provider, 6000, map[string]int{"warm.example.com": 1526}, now)
		policy.warm("warm.example.com", 1526, domain.SenderWarmupWindowsPerDay)
		assert.Equal(t, []string{"gmail", "sender-domain-window:warm.example.com", "sender-domain:warm.example.com",
			"sender-domain-class-window:warm.example.com/gmail", "sender-domain-class:warm.example.com/gmail"},
			keys(policy.chain(domain.DestinationGroupGmail, "warm.example.com")))
	})
}
