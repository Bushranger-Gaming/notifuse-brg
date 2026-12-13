package queue_test

// The limit per mail provider on whole days with nothing standing in for the database: the real
// records (sender_domains.provider_shares), the real queue and fetch, the real message_history the
// restart is seeded from. Only the provider is a recorder and the clock is the test's. The harness is
// real_day_pg_test.go's (realDay).

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// shareDayOptions are what a day of the provider limit varies.
type shareDayOptions struct {
	// integrations is how many email integrations send from warm.example.com (1, or 2)
	integrations int
	// shares are warm.example.com's own shares of its day per destination group
	shares map[domain.DestinationGroup]int
	// secondWarming adds warm2.example.com, warming too, with its Microsoft share free (100),
	// on the first integration
	secondWarming bool
	// notWarming leaves warm.example.com's warm-up off, with a daily cap of 480
	notWarming bool
	// pause keeps the workspace's default night pause (01:00 to 08:00 in Brisbane)
	pause bool
	// skipCategories replaces the workspace's unchecked_share_skip_categories (the default is
	// Welcome); a non-nil empty list is an empty list
	skipCategories []string
	// freeDomain adds free.example.com, a sender domain with no record: no daily limit
	freeDomain bool
}

// shareDayStart is the moment the sending day turns (22:00 UTC): a warm-up that starts now has
// its day 1 ahead of it, with nothing to judge, so the engine is not needed.
var shareDayStart = time.Date(2026, 12, 5, 22, 0, 0, 0, time.UTC)

// aDay is the steps of a sending day: 24 hours of five minutes, the last at 21:55.
const aDay = 24 * 12

// newShareDay is a workspace whose integration is hand-set to 5 emails in 15 minutes with
// Microsoft 3 of them (60%), and a warming domain on day 1 with a cap of 480 (5 in 15 minutes).
func newShareDay(t *testing.T, o shareDayOptions) *realDay {
	t.Helper()
	ctx := context.Background()
	db := realDayDatabase(t)
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	d := &realDay{t: t, db: db, at: shareDayStart, sent: map[string]time.Time{}}

	provider := func(senders ...domain.EmailSender) domain.EmailProvider {
		return domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 60000, Senders: senders,
			Throttle: &domain.ThrottleSettings{Enabled: true, PerDestination: true, MaxPerWindow: 5, WindowSeconds: 900,
				GroupLimits: map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 3}}}
	}
	first := []domain.EmailSender{{ID: "s1", Email: "news@warm.example.com", Name: "News", IsDefault: true}}
	if o.secondWarming {
		first = append(first, domain.EmailSender{ID: "s2", Email: "news@warm2.example.com", Name: "News"})
	}
	d.workspace = &domain.Workspace{ID: "ws-1", Integrations: domain.Integrations{
		{ID: "intg-1", Name: "Mail", Type: domain.IntegrationTypeEmail, EmailProvider: provider(first...)}}}
	if o.freeDomain {
		first = append(first, domain.EmailSender{ID: "s4", Email: "news@free.example.com", Name: "News"})
		d.workspace.Integrations[0].EmailProvider.Senders = first
	}
	if o.integrations > 1 {
		d.workspace.Integrations = append(d.workspace.Integrations, domain.Integration{ID: "intg-2", Name: "Mail 2", Type: domain.IntegrationTypeEmail,
			EmailProvider: provider(domain.EmailSender{ID: "s3", Email: "news@warm.example.com", Name: "News 2", IsDefault: true})})
	}
	rules := domain.DefaultSendingRules()
	if !o.pause {
		rules.NightPause = domain.NightPauseRule{Mode: domain.NightPauseModeNever, TimeZone: "Australia/Brisbane"}
	}
	if o.skipCategories != nil {
		rules.UncheckedShareSkipCategories = o.skipCategories
	}
	d.workspace.Settings.SendingRules = &rules
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), gomock.Any()).Return(db, nil).AnyTimes()
	workspaceRepo.EXPECT().GetByID(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, string) (*domain.Workspace, error) {
		return d.workspace, nil
	}).AnyTimes()

	domains := repository.NewSenderDomainRepository(workspaceRepo)
	d.domains = domains
	warm := func(name string, shares domain.SettableProviderShares) {
		on, source, cap := true, domain.SenderFeedbackMessageHistory, 480
		_, _, _, err := domains.Patch(ctx, "ws-1", &domain.UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: name, WarmupEnabled: &on,
			WarmupStartDate: &shareDayStart, WarmupStartCap: &cap, FeedbackSource: &source, ProviderShares: shares, ByAPIKey: true},
			domain.DefaultCancelOnReleaseRule(), shareDayStart, "test")
		require.NoError(t, err)
	}
	if o.notWarming {
		cap := 480
		_, _, _, err := domains.Patch(ctx, "ws-1", &domain.UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: "warm.example.com", DailyCap: &cap,
			ProviderShares: domain.SettableProviderShares{Named: true, Shares: o.shares}, ByAPIKey: true},
			domain.DefaultCancelOnReleaseRule(), shareDayStart, "test")
		require.NoError(t, err)
	} else {
		warm("warm.example.com", domain.SettableProviderShares{Named: o.shares != nil, Shares: o.shares})
	}
	if o.secondWarming {
		warm("warm2.example.com", domain.SettableProviderShares{Named: true, Shares: map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 100}})
	}

	d.log = logger.NewLoggerWithLevel("disabled")
	d.workspaceRepo = workspaceRepo
	d.queue = repository.NewEmailQueueRepository(workspaceRepo)
	d.night = repository.NewNightPauseRepository(workspaceRepo)
	d.email = mocks.NewMockEmailServiceInterface(ctrl)
	d.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).DoAndReturn(func(_ context.Context, request domain.SendEmailProviderRequest, _ bool) error {
		d.mu.Lock()
		defer d.mu.Unlock()
		require.NotContains(t, d.sent, request.To, "sent twice")
		d.sent[request.To] = d.at
		return nil
	}).AnyTimes()
	d.startWorker(200)
	return d
}

// setShares writes a domain's own shares through the repository: nil is null.
func (d *realDay) setShares(domainName string, shares map[domain.DestinationGroup]int) {
	d.t.Helper()
	_, _, _, err := d.domains.Patch(context.Background(), "ws-1", &domain.UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: domainName,
		ProviderShares: domain.SettableProviderShares{Named: true, Shares: shares}, ByAPIKey: true},
		domain.DefaultCancelOnReleaseRule(), d.now(), "test")
	require.NoError(d.t, err)
}

// queueShare queues n emails of a sender domain on an integration, to Microsoft's people when
// outlook. The fetch takes the oldest first, so what is queued with the larger age comes first.
func (d *realDay) queueShare(prefix, from, integrationID string, n int, outlook bool, age time.Duration) {
	d.t.Helper()
	rows := make([]*domain.EmailQueueEntry, n)
	for i := range rows {
		to := fmt.Sprintf("%s.%05d@example.net", prefix, i)
		if outlook {
			to = fmt.Sprintf("%s.%05d@outlook.com", prefix, i)
		}
		rows[i] = &domain.EmailQueueEntry{ID: fmt.Sprintf("%s-%05d", prefix, i), Status: domain.EmailQueueStatusPending,
			SourceType: domain.EmailQueueSourceBroadcast, SourceID: "friday", IntegrationID: integrationID, ProviderKind: domain.EmailProviderKindSMTP,
			ContactEmail: to, MessageID: fmt.Sprintf("m-%s-%d", prefix, i), TemplateID: "tpl", MaxAttempts: 3,
			Payload: domain.EmailQueuePayload{FromAddress: "news@" + from, Subject: "Hello"}}
	}
	require.NoError(d.t, d.queue.Enqueue(context.Background(), "ws-1", rows))
	_, err := d.db.Exec(`UPDATE email_queue SET created_at = $1::timestamptz + split_part(id, '-', 2)::int * interval '1 millisecond' WHERE id LIKE $2`,
		time.Now().Add(-age), prefix+"-%")
	require.NoError(d.t, err)
}

// restart is the process starting again: a new worker with nothing in memory. The worker writes
// message_history with the real clock and the day runs on the test's, so the history is first put
// on the test's clock, as the real one would be: each message at the moment it was sent.
func (d *realDay) restart() {
	d.t.Helper()
	d.mu.Lock()
	sent := make(map[string]time.Time, len(d.sent))
	for to, at := range d.sent {
		sent[to] = at
	}
	d.mu.Unlock()
	for to, at := range sent {
		_, err := d.db.Exec(`UPDATE message_history SET sent_at = $1, created_at = $1 WHERE contact_email = $2`, at, to)
		require.NoError(d.t, err)
	}
	d.startWorker(200)
}

// runSteps lets the day pass in steps of five minutes with eight rounds of the worker in each.
func (d *realDay) runSteps(steps int) {
	d.t.Helper()
	for step := 0; step < steps; step++ {
		for round := 0; round < 8; round++ {
			d.worker.RunRound(d.workspace)
		}
		d.pass(5 * time.Minute)
	}
}

func isMicrosoftAddress(to string) bool { return strings.HasSuffix(to, "@outlook.com") }

// sentTimes are the moments the emails the test keeps were sent, oldest first.
func (d *realDay) sentTimes(keep func(to string) bool) []time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	var times []time.Time
	for to, at := range d.sent {
		if keep(to) {
			times = append(times, at)
		}
	}
	sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })
	return times
}

// mostWithin is the most sends in any span of the length given.
func mostWithin(times []time.Time, span time.Duration) int {
	most, from := 0, 0
	for to := range times {
		for times[to].Sub(times[from]) >= span {
			from++
		}
		if n := to - from + 1; n > most {
			most = n
		}
	}
	return most
}

// counts is what the day sent, by the people each email went to.
func (d *realDay) counts() (microsoft, others int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for to := range d.sent {
		if isMicrosoftAddress(to) {
			microsoft++
		} else {
			others++
		}
	}
	return microsoft, others
}

// withPrefix counts what was sent to the addresses that start with the prefix and a dot.
func (d *realDay) withPrefix(prefix string) int {
	return len(d.sentTimes(func(to string) bool { return strings.HasPrefix(to, prefix+".") }))
}

var microsoftShare40 = map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 40}
var microsoftShare25 = map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 25}

// A warming domain with Microsoft at 40% and more Microsoft mail waiting, queued first, than fits:
// at most floor(40% of 480) go to Microsoft in the 24 hours, never more than ceil(40% of 5) in a
// quarter of an hour, the other mail is not held back by it (every quarter of an hour sends the
// domain's five), and the day's 480 is reached.
func TestARealDay_ProviderShare_MicrosoftAt40(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 1, shares: microsoftShare40})
	d.queueShare("m", "warm.example.com", "intg-1", 600, true, 2*time.Hour)
	d.queueShare("o", "warm.example.com", "intg-1", 600, false, time.Hour)

	d.runSteps(aDay)

	microsoft, others := d.counts()
	assert.Equal(t, 192, microsoft, "floor(40% of the day's 480) to Microsoft in the 24 hours, and not one more")
	assert.Equal(t, 288, others, "the rest of the day goes to the others: the day's 480 is reached")
	assert.LessOrEqual(t, mostWithin(d.sentTimes(isMicrosoftAddress), 15*time.Minute), 2, "never more than ceil(40% of 5) in a quarter of an hour")
	all := d.sentTimes(func(string) bool { return true })
	assert.Equal(t, 5, mostWithin(all, 15*time.Minute), "the domain's own pace is kept")
	// The others are not delayed by the Microsoft rows in front of them: the domain's 5 places of
	// each quarter of an hour are all used, from the first to the last.
	perSlot := map[int]int{}
	for _, at := range all {
		perSlot[int(at.Sub(shareDayStart)/(15*time.Minute))]++
	}
	for i := 0; i < 96; i++ {
		require.Equal(t, 5, perSlot[i], "the quarter of an hour %d sends the domain's five", i)
	}
}

// Two warming domains on one integration, the first with Microsoft at 40% and its Microsoft rows
// first in the queue, the second with its Microsoft share free: the second's Microsoft rows, behind
// the first's, are not held by the first's full pair.
func TestARealDay_ProviderShare_ASecondWarmingDomainWithItsMicrosoftFree(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 1, shares: microsoftShare40, secondWarming: true})
	d.queueShare("a", "warm.example.com", "intg-1", 600, true, 4*time.Hour)
	d.queueShare("b", "warm2.example.com", "intg-1", 600, true, 3*time.Hour)
	d.queueShare("c", "warm.example.com", "intg-1", 600, false, 2*time.Hour)

	d.runSteps(aDay)

	assert.Equal(t, 192, d.withPrefix("a"), "the first domain's Microsoft: floor(40% of 480)")
	assert.Equal(t, 480, d.withPrefix("b"), "the second domain's Microsoft share is free: its whole day goes to Microsoft")
	assert.Equal(t, 288, d.withPrefix("c"), "the first domain's others fill the rest of its day")
}

// A restart in the middle of the day: the second worker starts with nothing in memory and is
// told what was sent by message_history, by destination group; it must not give Microsoft a
// second share of the day.
func TestARealDay_ProviderShare_ARestartInTheMiddleOfTheDay(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 1, shares: microsoftShare25})
	d.queueShare("m", "warm.example.com", "intg-1", 600, true, 2*time.Hour)
	d.queueShare("o", "warm.example.com", "intg-1", 600, false, time.Hour)

	d.runSteps(aDay / 2)
	microsoftBefore, _ := d.counts()
	require.Equal(t, 96, microsoftBefore, "half the day at 2 in a quarter of an hour")
	d.restart()
	d.runSteps(aDay / 2)

	microsoft, others := d.counts()
	assert.Equal(t, 120, microsoft, "one share of the day across both processes: floor(25% of 480), reached after the restart")
	assert.Equal(t, 360, others)
	assert.LessOrEqual(t, mostWithin(d.sentTimes(isMicrosoftAddress), 15*time.Minute), 2, "also across the restart")
}

// Two integrations send from the one domain: its Microsoft share is counted once.
func TestARealDay_ProviderShare_TwoIntegrationsCountedOnce(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 2, shares: microsoftShare40})
	d.queueShare("a", "warm.example.com", "intg-1", 300, true, 4*time.Hour)
	d.queueShare("b", "warm.example.com", "intg-2", 300, true, 3*time.Hour)
	d.queueShare("o", "warm.example.com", "intg-1", 400, false, 2*time.Hour)
	d.queueShare("p", "warm.example.com", "intg-2", 400, false, time.Hour)

	d.runSteps(aDay)

	microsoft, _ := d.counts()
	assert.Equal(t, 192, microsoft, "one share of the day for the domain, not one for each integration")
	assert.LessOrEqual(t, mostWithin(d.sentTimes(isMicrosoftAddress), 15*time.Minute), 2)
	assert.Greater(t, d.withPrefix("a"), 0)
	assert.Greater(t, d.withPrefix("b"), 0, "both integrations send from the one pair")
}

// null, 0 and 100 on the domain, with the integration's own ratio for Microsoft at 60%. Each domain
// is first written with 40% and then written its value: the column is what the worker reads, and
// null is a write like any other.
func TestARealDay_ProviderShare_NullZeroAndOneHundred(t *testing.T) {
	for _, tc := range []struct {
		name      string
		shares    map[domain.DestinationGroup]int
		microsoft int
		others    int
	}{
		{"null: the integration's 60%", nil, 288, 192},
		{"0: nothing to Microsoft", map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 0}, 0, 480},
		{"100: no limit, over the integration's 60%", map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 100}, 480, 0},
		{"an own 25% wins over the integration's 60%", map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 25}, 120, 360},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newShareDay(t, shareDayOptions{integrations: 1, shares: microsoftShare40})
			d.setShares("warm.example.com", tc.shares)
			d.queueShare("m", "warm.example.com", "intg-1", 600, true, 2*time.Hour)
			d.queueShare("o", "warm.example.com", "intg-1", 600, false, time.Hour)

			d.runSteps(aDay)

			microsoft, others := d.counts()
			assert.Equal(t, tc.microsoft, microsoft)
			assert.Equal(t, tc.others, others)
		})
	}
}

// A slowdown of Microsoft stays on top of the share: at 0.3 it lets ceil(3 * 0.3) = 1 in a quarter
// of an hour go to Microsoft, under the share's 2.
func TestARealDay_ProviderShare_ASlowdownStaysOnTop(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 1, shares: microsoftShare40})
	d.workspace.Integrations[0].EmailProvider.DestinationSlowdowns = []domain.DestinationSlowdown{
		{Group: domain.DestinationGroupMicrosoft, Factor: 0.3, Until: shareDayStart.Add(48 * time.Hour), Reason: "test"}}
	d.queueShare("m", "warm.example.com", "intg-1", 600, true, 2*time.Hour)
	d.queueShare("o", "warm.example.com", "intg-1", 600, false, time.Hour)

	d.runSteps(aDay)

	microsoft, others := d.counts()
	assert.Equal(t, 96, microsoft, "the slowdown's 1 in a quarter of an hour is under the share's 2")
	assert.LessOrEqual(t, mostWithin(d.sentTimes(isMicrosoftAddress), 15*time.Minute), 1)
	assert.Equal(t, 384, others, "the others fill the day's 480")
}

// The night pause with the share: the pair's window comes from the open windows (01:00 to 08:00 in
// Brisbane is 15:00 to 22:00 here, so 68 windows are open: 8 in a window, Microsoft 4), and nothing
// leaves in the pause.
func TestARealDay_ProviderShare_WithTheNightPause(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 1, shares: microsoftShare40, pause: true})
	d.queueShare("m", "warm.example.com", "intg-1", 600, true, 2*time.Hour)
	d.queueShare("o", "warm.example.com", "intg-1", 600, false, time.Hour)

	d.runSteps(aDay)

	microsoft, others := d.counts()
	assert.Equal(t, 192, microsoft, "floor(40% of 480) in the 24 hours")
	assert.Equal(t, 288, others, "the day's 480 is reached through the pause")
	assert.Equal(t, 4, mostWithin(d.sentTimes(isMicrosoftAddress), 15*time.Minute), "ceil(ceil(480 / 68) * 40%) = 4 in a quarter of an hour")
	for _, at := range d.sentTimes(func(string) bool { return true }) {
		hour := at.In(brisbane).Hour()
		assert.False(t, hour >= 1 && hour < 8, "nothing leaves in the pause: %s", at.In(brisbane).Format("15:04"))
	}
}

// A domain whose warm-up is off keeps the integration's own limits whatever its shares say, even a
// share of 0.
func TestARealDay_ProviderShare_ADomainThatIsNotWarmingBehavesAsBefore(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 1, notWarming: true,
		shares: map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 0}})
	d.queueShare("m", "warm.example.com", "intg-1", 600, true, 2*time.Hour)
	d.queueShare("o", "warm.example.com", "intg-1", 600, false, time.Hour)

	d.runSteps(aDay)

	microsoft, others := d.counts()
	assert.Equal(t, 288, microsoft, "the integration's 3 of 5 in a quarter of an hour, not the share's 0")
	assert.Equal(t, 192, others, "and the integration's 5 in all: the day's cap is 480 either way")
	assert.LessOrEqual(t, mostWithin(d.sentTimes(isMicrosoftAddress), 15*time.Minute), 3)
}

// kangaLimits are the hand-set numbers of the live integrations of 13 December: Gmail 5 of 6, which
// is the largest, Microsoft 2, everybody else 1.
func (d *realDay) kangaLimits() {
	d.workspace.Integrations[0].EmailProvider.Throttle = &domain.ThrottleSettings{Enabled: true, PerDestination: true, MaxPerWindow: 6, WindowSeconds: 900,
		GroupLimits: map[domain.DestinationGroup]int{domain.DestinationGroupGmail: 5, domain.DestinationGroupMicrosoft: 2,
			domain.DestinationGroupYahoo: 1, domain.DestinationGroupApple: 1, domain.DestinationGroupOther: 1}}
}

// toGmail turns the waiting emails to the others into emails to Gmail's people.
func (d *realDay) toGmail() {
	d.t.Helper()
	_, err := d.db.Exec(`UPDATE email_queue SET contact_email = replace(contact_email, '@example.net', '@gmail.com')`)
	require.NoError(d.t, err)
}

// Only Gmail's people wait: the sender's whole day goes out at its full pace, through the night pause
// too. Nobody else claims the room, and the provider with the largest number on the integration has no
// ceiling. And the warm-up grows on it: the day was used.
func TestARealDay_ProviderShare_OnlyGmailWaits(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 1, pause: true})
	d.kangaLimits()
	d.queueShare("g", "warm.example.com", "intg-1", 900, false, time.Hour)
	d.toGmail()

	d.runSteps(aDay)

	assert.Equal(t, 480, d.withPrefix("g"), "the day's 480, all to Gmail")
	assert.Equal(t, 8, mostWithin(d.sentTimes(func(string) bool { return true }), 15*time.Minute), "ceil(480 / 68): the full pace")

	d.restart() // puts the history on the test's clock, as the live one is
	ctx := context.Background()
	engine := service.NewSenderWarmupEngine(d.workspaceRepo, d.domains, repository.NewSenderWarmupRepository(d.workspaceRepo), d.log)
	require.NoError(t, engine.RunWorkspace(ctx, "ws-1", shareDayStart.Add(24*time.Hour)))
	record, err := d.domains.Get(ctx, "ws-1", "warm.example.com")
	require.NoError(t, err)
	assert.Equal(t, 600, record.EffectiveDailyCap(), "480 and a quarter more: the warm-up grew")
}

// Gmail's and Microsoft's people wait, Microsoft's first: Microsoft gets its third, Gmail the rest, and
// the day is full.
func TestARealDay_ProviderShare_GmailFillsWhatMicrosoftMayNotTake(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 1})
	d.kangaLimits()
	d.queueShare("m", "warm.example.com", "intg-1", 600, true, 2*time.Hour)
	d.queueShare("g", "warm.example.com", "intg-1", 600, false, time.Hour)
	d.toGmail()

	d.runSteps(aDay)

	microsoft, gmail := d.counts()
	assert.Equal(t, 160, microsoft, "a third of 480")
	assert.Equal(t, 320, gmail, "the rest of the day")
}

// Microsoft without a limit in the morning, 25% from noon on: what it got in the morning counts.
func TestARealDay_ProviderShare_LoweredInTheMiddleOfTheDay(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 1, shares: map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 100}})
	d.queueShare("m", "warm.example.com", "intg-1", 600, true, 2*time.Hour)
	d.queueShare("o", "warm.example.com", "intg-1", 600, false, time.Hour)

	d.runSteps(aDay / 2)
	microsoft, _ := d.counts()
	require.Equal(t, 240, microsoft)
	d.setShares("warm.example.com", map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 25})
	d.runSteps(aDay / 2)

	microsoft, others := d.counts()
	assert.Equal(t, 240, microsoft, "over its 120 already: not one more")
	assert.Equal(t, 240, others)
}

// A restart five minutes into a quarter of an hour whose places are used: the domain waits for the
// next one, it doesn't get this one a second time.
func TestARealDay_ProviderShare_ARestartInsideAQuarterOfAnHour(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 1, shares: microsoftShare40})
	d.queueShare("m", "warm.example.com", "intg-1", 50, true, 2*time.Hour)
	d.queueShare("o", "warm.example.com", "intg-1", 50, false, time.Hour)

	d.runSteps(1)
	d.restart()
	d.runSteps(2)
	assert.Len(t, d.sentTimes(func(string) bool { return true }), 5, "the quarter of an hour's five, not ten")
	d.runSteps(1)
	assert.Len(t, d.sentTimes(func(string) bool { return true }), 10, "the next one is there")
}

// fetchRecorder is the queue the worker reads, noting every fetch of a lane and the full pairs it was
// given.
type fetchRecorder struct {
	domain.EmailQueueRepository
	mu      sync.Mutex
	fetches int
	pairs   [][]domain.FullClassPair
}

func (r *fetchRecorder) note(pairs []domain.FullClassPair) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fetches++
	r.pairs = append(r.pairs, pairs)
}

func (r *fetchRecorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fetches, r.pairs = 0, nil
}

func (r *fetchRecorder) FetchPendingForIntegrationWithNightPause(ctx context.Context, workspaceID, integrationID string, limit int,
	groups []domain.DestinationGroup, domains []string, pairs []domain.FullClassPair, night *domain.NightPauseFetchFilter) ([]*domain.EmailQueueEntry, error) {
	r.note(pairs)
	return r.EmailQueueRepository.FetchPendingForIntegrationWithNightPause(ctx, workspaceID, integrationID, limit, groups, domains, pairs, night)
}

func (r *fetchRecorder) FetchPendingForIntegrationExcludingSenderDomains(ctx context.Context, workspaceID, integrationID string, limit int,
	groups []domain.DestinationGroup, domains []string) ([]*domain.EmailQueueEntry, error) {
	r.note(nil)
	return r.EmailQueueRepository.FetchPendingForIntegrationExcludingSenderDomains(ctx, workspaceID, integrationID, limit, groups, domains)
}

func (r *fetchRecorder) FetchPendingForIntegrationExcludingGroups(ctx context.Context, workspaceID, integrationID string, limit int,
	groups []domain.DestinationGroup) ([]*domain.EmailQueueEntry, error) {
	r.note(nil)
	return r.EmailQueueRepository.FetchPendingForIntegrationExcludingGroups(ctx, workspaceID, integrationID, limit, groups)
}

// A full pair leaves the fetch as a pair, at both moments: when the round is still going (the pair
// fills while its rows are sent, and the fetch that follows in the same round leaves it out), and at
// the start of the next round, whose first fetch already leaves it out, so that the oldest rows of
// the pair do not fill the batch.
func TestARealDay_ProviderShare_AFullPairLeavesTheFetchAsAPair(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 1, shares: microsoftShare40})
	recorder := &fetchRecorder{EmailQueueRepository: d.queue}
	d.queue = recorder
	d.startWorker(200)
	d.queueShare("m", "warm.example.com", "intg-1", 600, true, 2*time.Hour)
	d.queueShare("o", "warm.example.com", "intg-1", 10, false, time.Hour)

	// The first round: 600 Microsoft rows fill the first fetch of 200, two of them go and the pair is
	// full; the fetch that follows leaves the pair out, and the domain's other three places go to
	// the others in the same round.
	d.worker.RunRound(d.workspace)
	microsoft, others := d.counts()
	assert.Equal(t, 2, microsoft, "the share's 2 in a quarter of an hour")
	assert.Equal(t, 3, others, "the others of the same round, in the places the pair leaves")
	require.Greater(t, recorder.fetches, 1)
	last := recorder.pairs[len(recorder.pairs)-1]
	assert.Equal(t, []domain.FullClassPair{{Domain: "warm.example.com", Class: domain.ShareClassOf(domain.DestinationGroupMicrosoft)}}, last,
		"the pair, and only the pair, was left out of the fetch that followed")

	// The next round, in the same quarter of an hour, with more others waiting: its one fetch
	// leaves the pair out from the start.
	d.queueShare("p", "warm.example.com", "intg-1", 10, false, time.Hour)
	recorder.reset()
	d.worker.RunRound(d.workspace)
	assert.Equal(t, 1, recorder.fetches, "the first fetch of the round leaves the full pair out, so no second one is needed")
	require.Len(t, recorder.pairs, 1)
	assert.Equal(t, []domain.FullClassPair{{Domain: "warm.example.com", Class: domain.ShareClassOf(domain.DestinationGroupMicrosoft)}}, recorder.pairs[0])
}
