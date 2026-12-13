package queue_test

// A whole simulated day of the night pause with nothing standing in for the database: the rows the
// migration writes, the real fetch, the real records and judgements, the warm-up engine itself. Only
// the provider is a recorder and the clock is the test's. The other tests of the worker run on a
// stand-in for the queue, and one of those once agreed with a query that held every campaign all day.

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/migrations"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/internal/service/queue"
	"github.com/Notifuse/notifuse/pkg/logger"
)

type realDay struct {
	t         *testing.T
	db        *sql.DB
	workspace *domain.Workspace
	worker    *queue.EmailQueueWorker
	engine    *service.SenderWarmupEngine
	queue     domain.EmailQueueRepository
	night     *repository.NightPauseRepository
	domains   domain.SenderDomainRepository

	noEngine func(now time.Time) bool // when the engine is away
	atStep   func(now time.Time)      // before the rounds of each step
	onSend   func()                   // after each email handed over
	// alsoQueue are more emails to queue with those of the hour
	alsoQueue func(now time.Time) []*domain.EmailQueueEntry

	// what a worker is built from, so that a restart can build a second one on the same
	// database and the same clock
	workspaceRepo *mocks.MockWorkspaceRepository
	email         *mocks.MockEmailServiceInterface
	log           logger.Logger

	mu   sync.Mutex
	at   time.Time
	sent map[string]time.Time // when each address was sent to
}

// startWorker builds a worker on the day's database, clock and recorder, and makes it the day's
// worker. Calling it again is a restart of the process: nothing but the database is kept.
func (d *realDay) startWorker(batch int) {
	cfg := queue.DefaultWorkerConfig()
	cfg.BatchSize = batch
	d.worker = queue.NewEmailQueueWorker(d.queue, d.workspaceRepo, d.email, repository.NewMessageHistoryRepository(d.workspaceRepo), cfg, d.log)
	d.worker.SetSenderDomainRepo(d.domains)
	d.worker.SetNightPauseRepo(d.night)
	if store, ok := d.queue.(domain.UncheckedFirstStore); ok {
		d.worker.SetUncheckedFirstStore(store)
	}
	d.worker.RunOnClock(d.now, d.pass)
}

// realDayDatabase is a throwaway database with the workspace schema, dropped with the test.
func realDayDatabase(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("NOTIFUSE_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("NOTIFUSE_TEST_PG_DSN is not set; skipping the real-PostgreSQL check")
	}
	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })
	name := fmt.Sprintf("night_day_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE DATABASE " + name)
	require.NoError(t, err)
	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	parsed.Path = "/" + name
	db, err := sql.Open("postgres", parsed.String())
	require.NoError(t, err)
	db.SetMaxOpenConns(16)
	// All of them stay open. With Go's default of two, the thousands of rounds of a simulated day open and close connections faster than the
	// server lets go of them, until it refuses new ones ("too many clients already") and a round reads nothing.
	db.SetMaxIdleConns(16)
	t.Cleanup(func() {
		_ = db.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)")
	})
	require.NoError(t, database.InitializeWorkspaceDatabase(db))
	return db
}

func (d *realDay) now() time.Time { d.mu.Lock(); defer d.mu.Unlock(); return d.at }

func (d *realDay) pass(wait time.Duration) { d.mu.Lock(); defer d.mu.Unlock(); d.at = d.at.Add(wait) }

// newRealDay is a workspace with Kanga's kinds of campaigns on a database v57 migrated: the flows are
// made first and the migration run after, so the rows of night_pauses are the migration's own.
func newRealDay(t *testing.T, start time.Time) *realDay {
	t.Helper()
	ctx := context.Background()
	db := realDayDatabase(t)

	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	d := &realDay{t: t, db: db, at: start, sent: map[string]time.Time{}}
	d.workspace = &domain.Workspace{ID: "ws-1", Integrations: domain.Integrations{{ID: "intg-1", Name: "Mail", Type: domain.IntegrationTypeEmail,
		EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 60000, Senders: []domain.EmailSender{
			{ID: "s1", Email: "news@warm.example.com", Name: "News", IsDefault: true}, {ID: "s2", Email: "news@plain.example.com", Name: "News"},
			{ID: "s3", Email: "news@fresh.example.com", Name: "News"}}}}}}
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), gomock.Any()).Return(db, nil).AnyTimes()
	workspaceRepo.EXPECT().GetByID(gomock.Any(), gomock.Any()).Return(d.workspace, nil).AnyTimes()

	flows := repository.NewAutomationRepository(workspaceRepo, nil)
	for id, category := range map[string]string{"welcome": "Welcome", "cold": "Cold", "cross-sell": "Cross-sell", "reactivation": ""} {
		require.NoError(t, flows.Create(ctx, "ws-1", &domain.Automation{ID: id, WorkspaceID: "ws-1", Name: id, Status: domain.AutomationStatusDraft, Category: category,
			Trigger: &domain.TimelineTriggerConfig{EventKind: "contact.created", Frequency: domain.TriggerFrequencyOnce}, Nodes: []*domain.AutomationNode{}}))
	}
	_, err := db.Exec(`DELETE FROM night_pauses`)
	require.NoError(t, err)
	require.NoError(t, (&migrations.V57Migration{}).UpdateWorkspace(ctx, &config.Config{}, d.workspace, db))

	domains := repository.NewSenderDomainRepository(workspaceRepo)
	warming, source, began := true, domain.SenderFeedbackMessageHistory, start.Add(-10*24*time.Hour)
	_, _, _, err = domains.Patch(ctx, "ws-1", &domain.UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: "warm.example.com", WarmupEnabled: &warming,
		WarmupStartDate: &began, FeedbackSource: &source, ByAPIKey: true}, domain.DefaultCancelOnReleaseRule(), began, "test")
	require.NoError(t, err)

	log := logger.NewLoggerWithLevel("disabled")
	d.engine = service.NewSenderWarmupEngine(workspaceRepo, domains, repository.NewSenderWarmupRepository(workspaceRepo), log)
	d.domains = domains
	d.queue = repository.NewEmailQueueRepository(workspaceRepo)
	d.night = repository.NewNightPauseRepository(workspaceRepo)
	email := mocks.NewMockEmailServiceInterface(ctrl)
	d.workspaceRepo, d.email, d.log = workspaceRepo, email, log
	email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).DoAndReturn(func(_ context.Context, request domain.SendEmailProviderRequest, _ bool) error {
		d.mu.Lock()
		defer d.mu.Unlock()
		require.NotContains(t, d.sent, request.To, "sent twice")
		d.sent[request.To] = d.at
		if d.onSend != nil {
			d.onSend()
		}
		return nil
	}).AnyTimes()
	d.startWorker(10) // fewer than a night holds: held emails that filled the batch would stop the rest
	return d
}

// campaigns are the flows by id and one broadcast.
var realCampaigns = []string{"welcome", "cold", "cross-sell", "reactivation", "friday"}

// entry is one email of a campaign, "friday" being the broadcast.
func (d *realDay) entry(campaign, from, to string) *domain.EmailQueueEntry {
	source := domain.EmailQueueSourceAutomation
	if campaign == "friday" {
		source = domain.EmailQueueSourceBroadcast
	}
	return &domain.EmailQueueEntry{ID: strings.TrimSuffix(to, "@example.net"), Status: domain.EmailQueueStatusPending,
		SourceType: source, SourceID: campaign, IntegrationID: "intg-1", ProviderKind: domain.EmailProviderKindSMTP, ContactEmail: to,
		MessageID: "m-" + to, TemplateID: "tpl", MaxAttempts: 3, Payload: domain.EmailQueuePayload{FromAddress: from, Subject: "Hello"}}
}

// run lets a day pass in steps of five minutes: every hour each campaign queues one email from each
// domain, and at every step the engine looks (it judges at the reset) and the worker makes a round.
// It answers when each email was queued.
func (d *realDay) run(hours int) map[string]time.Time {
	d.t.Helper()
	ctx := context.Background()
	queued, start := map[string]time.Time{}, d.now()
	for step := 0; step < hours*12; step++ {
		now := start.Add(time.Duration(step) * 5 * time.Minute)
		d.mu.Lock()
		d.at = now
		d.mu.Unlock()
		if step%12 == 0 && step < (hours-1)*12 {
			var rows []*domain.EmailQueueEntry
			for _, campaign := range realCampaigns {
				for _, from := range []string{"warm", "plain"} {
					to := fmt.Sprintf("%s.%s.%02d@example.net", campaign, from, step/12)
					rows = append(rows, d.entry(campaign, "news@"+from+".example.com", to))
				}
			}
			if d.alsoQueue != nil {
				rows = append(rows, d.alsoQueue(now)...)
			}
			for _, row := range rows {
				queued[row.ContactEmail] = now
			}
			require.NoError(d.t, d.queue.Enqueue(ctx, "ws-1", rows))
		}
		if d.noEngine == nil || !d.noEngine(now) {
			require.NoError(d.t, d.engine.RunWorkspace(ctx, "ws-1", now))
		}
		if d.atStep != nil {
			d.atStep(now)
		}
		for round := 0; round < 8; round++ {
			d.worker.RunRound(d.workspace)
		}
	}
	return queued
}

// late are the emails that did not leave when they might: queued, or the end of the pause that held
// them. The plain domain has no pace of its own and goes at that very step. The warming one lets 8 emails out
// per quarter of an hour (500 a day), so the 33 that wait for it at 08:00 take until 09:00. At the 6 of
// a day spread over 24 hours they would take until 09:15.
func (d *realDay) late(queued map[string]time.Time, free func(to string, at time.Time) time.Time) []string {
	var out []string
	for to, at := range queued {
		due, allowed := free(to, at), 4*time.Minute
		if strings.Contains(to, ".warm.") {
			allowed = 65 * time.Minute
		}
		if strings.Contains(to, ".nofrom.") {
			allowed = 9 * time.Minute // the fetch can't see it: it is tried again every five minutes
		}
		sent, ok := d.sent[to]
		switch {
		case !ok:
			out = append(out, to+" never left")
		case sent.Before(due):
			out = append(out, fmt.Sprintf("%s left at %s, not before %s", to, sent.Format("15:04"), due.Format("15:04")))
		case sent.After(due.Add(allowed)):
			out = append(out, fmt.Sprintf("%s left at %s, free since %s", to, sent.Format("15:04"), due.Format("15:04")))
		}
	}
	sort.Strings(out)
	return out
}

var brisbane = time.FixedZone("Brisbane", 10*60*60)

// opensAt is the moment an email is free under a pause from..to (hours of Brisbane's day).
func opensAt(at time.Time, from, to int) time.Time {
	local := at.In(brisbane)
	if hour := local.Hour(); hour >= from && hour < to {
		return time.Date(local.Year(), local.Month(), local.Day(), to, 0, 0, 0, brisbane)
	}
	return at
}

// Only what the migration wrote: the Welcome flow goes on all night, everything else goes out by day
// and waits from 01:00 to 08:00.
func TestARealDay_NightPause_WithNothingButTheMigrationsRows(t *testing.T) {
	d := newRealDay(t, time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)) // noon in Brisbane
	rows, err := d.night.List(context.Background(), "ws-1")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "welcome", rows[0].Ref)

	queued := d.run(26)

	assert.Empty(t, d.late(queued, func(to string, at time.Time) time.Time {
		if strings.HasPrefix(to, "welcome.") {
			return at
		}
		return opensAt(at, 1, 8)
	}))
	assert.Len(t, d.sent, 25*len(realCampaigns)*2)
	var judged int
	require.NoError(t, d.db.QueryRow(`SELECT COUNT(*) FROM sender_domain_log WHERE domain = 'warm.example.com' AND kind = 'judgement'`).Scan(&judged))
	assert.Equal(t, 2, judged, "the engine judged the day at each reset, and the warming domain went on")
}

// The same day with settings at every level: a flow with its own hours in the middle of the day, a
// broadcast with its own over midnight, and a sender that never pauses.
func TestARealDay_NightPause_WithSettingsAtEveryLevel(t *testing.T) {
	d := newRealDay(t, time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC))
	from, to := "14:00", "17:00"
	ctx := context.Background()
	require.NoError(t, d.night.Upsert(ctx, "ws-1", domain.NightPauseRow{Kind: domain.NightPauseKindAutomation, Ref: "cross-sell", Mode: domain.NightPauseModeHours, From: &from, To: &to}))
	require.NoError(t, d.night.Upsert(ctx, "ws-1", domain.NightPauseRow{Kind: domain.NightPauseKindSender, Ref: "plain.example.com", Mode: domain.NightPauseModeNever}))

	late, early := "22:00", "03:00"
	require.NoError(t, d.night.Upsert(ctx, "ws-1", domain.NightPauseRow{Kind: domain.NightPauseKindBroadcast, Ref: "friday", Mode: domain.NightPauseModeHours, From: &late, To: &early}))

	queued := d.run(26)

	assert.Empty(t, d.late(queued, func(address string, at time.Time) time.Time {
		switch {
		case strings.HasPrefix(address, "friday."):
			return opensAt(opensAt(at, 22, 24), 0, 3)
		case strings.HasPrefix(address, "welcome."):
			return at
		case strings.HasPrefix(address, "cross-sell."):
			return opensAt(at, 14, 17) // its own hours, whatever the sender and the workspace say
		case strings.Contains(address, ".plain."):
			return at
		}
		return opensAt(at, 1, 8)
	}))
}

// The engine is away when the day turns and comes back two hours later. Until it has judged the day,
// nothing of the warming domain leaves, not even the Welcome flow that has no pause; a domain that is
// not warming, and one whose warm-up starts today and so has no day to judge, go on.
func TestARealDay_NightPause_TheWarmingDomainWaitsForItsJudgement(t *testing.T) {
	d := newRealDay(t, time.Date(2026, 12, 5, 20, 0, 0, 0, time.UTC))
	reset := time.Date(2026, 12, 5, 22, 0, 0, 0, time.UTC)
	back := reset.Add(2 * time.Hour)
	d.noEngine = func(now time.Time) bool { return !now.Before(reset) && now.Before(back) }
	d.alsoQueue = func(now time.Time) []*domain.EmailQueueEntry {
		if now.Before(reset) {
			return nil
		}
		return []*domain.EmailQueueEntry{d.entry("welcome", "news@fresh.example.com", fmt.Sprintf("welcome.fresh.%s@example.net", now.Format("15")))}
	}
	warming, source := true, domain.SenderFeedbackMessageHistory
	began := reset.Add(time.Minute)
	off, limit := false, 5000
	_, _, _, err := d.domains.Patch(context.Background(), "ws-1", &domain.UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: "plain.example.com",
		WarmupEnabled: &off, DailyCap: &limit, ByAPIKey: true}, domain.DefaultCancelOnReleaseRule(), reset.Add(-48*time.Hour), "test")
	require.NoError(t, err)
	_, _, _, err = d.domains.Patch(context.Background(), "ws-1", &domain.UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: "fresh.example.com",
		WarmupEnabled: &warming, WarmupStartDate: &began, FeedbackSource: &source, ByAPIKey: true}, domain.DefaultCancelOnReleaseRule(), began, "test")
	require.NoError(t, err)
	d.atStep = func(now time.Time) {
		switch now {
		case reset:
			// The records can't be read just then: those of five minutes ago stand in, and they
			// say "judged" of the day before.
			_, err := d.db.Exec(`ALTER TABLE sender_domains RENAME TO sender_domains_away`)
			require.NoError(t, err)
		case reset.Add(5 * time.Minute):
			_, err := d.db.Exec(`ALTER TABLE sender_domains_away RENAME TO sender_domains`)
			require.NoError(t, err)
		}
	}

	queued := d.run(7)

	assert.Empty(t, d.late(queued, func(to string, at time.Time) time.Time {
		if !strings.HasPrefix(to, "welcome.") {
			at = opensAt(at, 1, 8)
		}
		if strings.Contains(to, ".warm.") && !at.Before(reset) && at.Before(back) {
			return back
		}
		return at
	}))
}

// An email whose queue row names no From, with a rule of its own on some domain: the fetch cannot know
// whether the email is that domain's, so the worker's last look is all that holds it. It waits as long as it is paused, and no longer.
func TestARealDay_NightPause_ARowWithNoFromIsHeldAtTheLastMoment(t *testing.T) {
	d := newRealDay(t, time.Date(2026, 12, 5, 13, 0, 0, 0, time.UTC)) // 23:00 in Brisbane
	require.NoError(t, d.night.Upsert(context.Background(), "ws-1", domain.NightPauseRow{Kind: domain.NightPauseKindSender, Ref: "fresh.example.com", Mode: domain.NightPauseModeNever}))
	d.alsoQueue = func(now time.Time) []*domain.EmailQueueEntry {
		email := d.entry("cold", "", fmt.Sprintf("cold.nofrom.%s@example.net", now.Format("15")))
		email.Payload.SenderID = "s2"
		return []*domain.EmailQueueEntry{email}
	}

	// At 03:00 the flow is let go: what it holds leaves within minutes, not at the end of the pause.
	changed := time.Date(2026, 12, 5, 17, 0, 0, 0, time.UTC)
	d.atStep = func(now time.Time) {
		if now.Equal(changed) {
			require.NoError(t, d.night.Upsert(context.Background(), "ws-1", domain.NightPauseRow{Kind: domain.NightPauseKindAutomation, Ref: "cold", Mode: domain.NightPauseModeNever}))
		}
	}

	queued := d.run(11)

	assert.Empty(t, d.late(queued, func(to string, at time.Time) time.Time {
		if strings.HasPrefix(to, "welcome.") {
			return at
		}
		if free := opensAt(at, 1, 8); strings.HasPrefix(to, "cold.") && free.After(changed) {
			if at.After(changed) {
				return at
			}
			return changed
		}
		return opensAt(at, 1, 8)
	}))
}

// The table of the settings cannot be read from 13:00 to 14:15. What was read last stands in for ten
// minutes, so the emails of 13:00 go; those of 14:00 wait until it can be read again: not knowing is
// not a yes.
func TestARealDay_NightPause_SettingsThatCannotBeReadHoldTheMail(t *testing.T) {
	start := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	d := newRealDay(t, start)
	gone, back := start.Add(time.Hour), start.Add(135*time.Minute)
	d.atStep = func(now time.Time) {
		var err error
		switch {
		case now.Equal(gone):
			_, err = d.db.Exec(`ALTER TABLE night_pauses RENAME TO night_pauses_away`)
		case now.Equal(back):
			_, err = d.db.Exec(`ALTER TABLE night_pauses_away RENAME TO night_pauses`)
		}
		require.NoError(t, err)
	}

	queued := d.run(4)

	assert.Empty(t, d.late(queued, func(_ string, at time.Time) time.Time {
		if at.After(gone) && at.Before(back) {
			return back
		}
		return at
	}))
	for to, at := range queued {
		if at.Equal(gone) && strings.Contains(to, ".plain.") {
			assert.True(t, d.sent[to].Before(gone.Add(10*time.Minute)), "%s goes on what was read last", to)
		}
	}
}

// The day turns in the middle of a round: the emails were fetched before 08:00 and the third leaves
// the moment after. The warming domain's stop there, at the worker's last look, until the engine has
// judged.
func TestARealDay_NightPause_TheResetInsideARound(t *testing.T) {
	start := time.Date(2026, 12, 5, 21, 0, 0, 0, time.UTC)
	d := newRealDay(t, start)
	reset := start.Add(time.Hour)
	back := reset.Add(time.Hour)
	d.noEngine = func(now time.Time) bool { return !now.Before(reset) && now.Before(back) }
	ctx := context.Background()
	d.atStep = func(now time.Time) {
		if !now.Equal(reset.Add(-5 * time.Minute)) {
			return
		}
		var rows []*domain.EmailQueueEntry
		for i := 0; i < 6; i++ {
			rows = append(rows, d.entry("welcome", "news@warm.example.com", fmt.Sprintf("welcome.warm.turn%d@example.net", i)))
		}
		require.NoError(t, d.queue.Enqueue(ctx, "ws-1", rows))
		d.mu.Lock()
		d.at = reset.Add(-2 * time.Second)
		d.mu.Unlock()
		d.onSend = func() { d.at = d.at.Add(time.Second) }
	}

	d.run(3)

	before, after := 0, 0
	for to, at := range d.sent {
		if !strings.Contains(to, ".warm.turn") {
			continue
		}
		if at.Before(reset) {
			before++
			continue
		}
		after++
		assert.False(t, at.Before(back), "%s left at %s, before the day was judged", to, at.Format("15:04:05"))
	}
	assert.Equal(t, 2, before)
	assert.Equal(t, 4, after)
}

// The table of the sender domains cannot be read from 13:00 to 14:15: the emails of 13:00 go on what
// was read last, those of 14:00 wait until it can be read again.
func TestARealDay_DomainsThatCannotBeReadHoldTheMail(t *testing.T) {
	start := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	d := newRealDay(t, start)
	gone, back := start.Add(time.Hour), start.Add(135*time.Minute)
	d.noEngine = func(now time.Time) bool { return !now.Before(gone) && !now.After(back) }
	d.atStep = func(now time.Time) {
		var err error
		switch {
		case now.Equal(gone):
			_, err = d.db.Exec(`ALTER TABLE sender_domains RENAME TO sender_domains_away`)
		case now.Equal(back):
			_, err = d.db.Exec(`ALTER TABLE sender_domains_away RENAME TO sender_domains`)
		}
		require.NoError(t, err)
	}

	queued := d.run(4)

	assert.Empty(t, d.late(queued, func(_ string, at time.Time) time.Time {
		if at.After(gone) && at.Before(back) {
			return back
		}
		return at
	}))
}
