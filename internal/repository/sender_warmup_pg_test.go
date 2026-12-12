package repository

// Real-PostgreSQL checks of the sender warm-up engine: the daily judgement of a domain on the
// day before, its feedback read from the source the domain declares, the once-a-day claim with
// several workers at once, and the stop of a day and its resume at the UTC reset. They run
// on the workspace schema database.InitializeWorkspaceDatabase builds, with a simulated clock:
// the engine is handed the moment, never asked for one.

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/golang/mock/gomock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// logLine is one line the engine wrote.
type logLine struct {
	level   string
	message string
	fields  map[string]interface{}
}

// recordingLogger collects what the engine says, so a test can pin each change to one line.
type recordingLogger struct {
	sink   *[]logLine
	mu     *sync.Mutex
	fields map[string]interface{}
}

func newRecordingLogger() *recordingLogger {
	return &recordingLogger{sink: &[]logLine{}, mu: &sync.Mutex{}, fields: map[string]interface{}{}}
}

func (l *recordingLogger) with(extra map[string]interface{}) logger.Logger {
	merged := make(map[string]interface{}, len(l.fields)+len(extra))
	for k, v := range l.fields {
		merged[k] = v
	}
	for k, v := range extra {
		merged[k] = v
	}
	return &recordingLogger{sink: l.sink, mu: l.mu, fields: merged}
}
func (l *recordingLogger) WithField(key string, value interface{}) logger.Logger {
	return l.with(map[string]interface{}{key: value})
}
func (l *recordingLogger) WithFields(fields map[string]interface{}) logger.Logger {
	return l.with(fields)
}
func (l *recordingLogger) write(level, message string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	*l.sink = append(*l.sink, logLine{level: level, message: message, fields: l.fields})
}
func (l *recordingLogger) Debug(m string) { l.write("debug", m) }
func (l *recordingLogger) Info(m string)  { l.write("info", m) }
func (l *recordingLogger) Warn(m string)  { l.write("warn", m) }
func (l *recordingLogger) Error(m string) { l.write("error", m) }
func (l *recordingLogger) Fatal(m string) { l.write("fatal", m) }

// changes are the engine's change lines, in order.
func (l *recordingLogger) changes() []logLine {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []logLine
	for _, line := range *l.sink {
		if line.fields["event"] == "sender_domain_warmup" {
			out = append(out, line)
		}
	}
	return out
}

// warmupRig is the engine on a scratch database with the real schema.
type warmupRig struct {
	t       *testing.T
	db      *sql.DB
	domains *SenderDomainRepository
	repo    *SenderWarmupRepository
	log     *recordingLogger
	engine  *service.SenderWarmupEngine
	// rules are the workspace's sending rules the engine reads (the sending day's reset);
	// a test changes them the way the service does, through SendingRules.WithChange.
	rules *domain.SendingRules
	// senders are the From addresses of the workspace's one email integration, so a domain
	// can be a sender domain of the workspace without having a record.
	senders []string
	// integrations, when set, are the workspace's email integrations as they are (several,
	// with their mail platforms); senders above is then not read.
	integrations []domain.Integration
}

// setSkipPlatforms saves the platforms the 5% stop leaves out, as an owner's save would.
func (r *warmupRig) setSkipPlatforms(platforms []string) {
	r.t.Helper()
	rules := r.rules.Clone()
	rules.BounceStopSkipPlatforms = platforms
	r.rules = &rules
}

// setReset saves a new sending day reset at `now`, as workspaces.updateSendingRules does.
func (r *warmupRig) setReset(reset string, now time.Time) {
	r.t.Helper()
	next := r.rules.Clone()
	next.SendingDayResetUTC = reset
	saved, err := r.rules.WithChange(next, now)
	require.NoError(r.t, err)
	r.rules = &saved
}

func newWarmupRig(t *testing.T) *warmupRig {
	t.Helper()
	domains, db := newSenderDomainPG(t)
	repo := NewSenderWarmupRepository(domains.workspaceRepo)
	log := newRecordingLogger()
	defaults := domain.DefaultSendingRules()
	// These tests count in plain UTC days; the default day, from 22:00 UTC, has its own
	// (TestWarmTheFirstDayOnTheEngine).
	defaults.SendingDayResetUTC = "00:00"
	rig := &warmupRig{
		t: t, db: db, domains: domains, repo: repo, log: log, rules: &defaults,
		engine: service.NewSenderWarmupEngine(domains.workspaceRepo, domains, repo, log),
	}
	// The engine reads the workspace's sending rules for the day's reset.
	domains.workspaceRepo.(*mocks.MockWorkspaceRepository).EXPECT().GetByID(gomock.Any(), gomock.Any()).
		DoAndReturn(func(context.Context, string) (*domain.Workspace, error) {
			workspace := &domain.Workspace{ID: senderDomainPGWorkspace, Settings: domain.WorkspaceSettings{SendingRules: rig.rules}}
			switch {
			case rig.integrations != nil:
				workspace.Integrations = rig.integrations
			case len(rig.senders) > 0:
				var senders []domain.EmailSender
				for _, address := range rig.senders {
					senders = append(senders, domain.NewEmailSender(address, "Sender"))
				}
				workspace.Integrations = domain.Integrations{{
					ID: "smtp", Name: "Postal", Type: domain.IntegrationTypeEmail,
					EmailProvider: domain.EmailProvider{Senders: senders},
				}}
			}
			return workspace, nil
		}).AnyTimes()
	return rig
}

// utc is a moment at a wall-clock time in UTC.
func utc(year int, month time.Month, day, hour, minute int) time.Time {
	return time.Date(year, month, day, hour, minute, 0, 0, time.UTC)
}

// setUp writes a domain's record through the same route the API takes.
func (r *warmupRig) setUp(name string, mutate func(*domain.UpdateSenderDomainRequest)) {
	r.t.Helper()
	truth := true
	// The stop is off for a record by default; these tests are about a domain it watches
	// unless one of them says otherwise.
	req := domain.UpdateSenderDomainRequest{WorkspaceID: senderDomainPGWorkspace, Domain: name, WarmupEnabled: &truth, BounceStopEnabled: &truth}
	if mutate != nil {
		mutate(&req)
	}
	req.ByAPIKey = true
	_, _, _, err := r.domains.Patch(context.Background(), senderDomainPGWorkspace, &req, domain.DefaultCancelOnReleaseRule(), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), "setup")
	require.NoError(r.t, err)
}

func (r *warmupRig) record(name string) *domain.SenderDomain {
	r.t.Helper()
	record, err := r.domains.Get(context.Background(), senderDomainPGWorkspace, name)
	require.NoError(r.t, err)
	require.NotNil(r.t, record)
	return record
}

func (r *warmupRig) run(now time.Time) {
	r.t.Helper()
	require.NoError(r.t, r.engine.RunWorkspace(context.Background(), senderDomainPGWorkspace, now))
}

// message is one message_history row to write.
type message struct {
	from        string // "" is a message with no From at all
	integration string // the integration the message left through, "" for none recorded
	sentAt      time.Time
	bouncedAt   *time.Time
	complained  *time.Time
	failed      bool
	statusInfo  string
	id          string
	// delivered is when the provider reported it delivered; nil: nobody did.
	delivered *time.Time
}

func (r *warmupRig) insert(m message) {
	r.t.Helper()
	id := m.id
	if id == "" {
		id = uuid.New().String()
	}
	// The channel options the writers record: the From always, the integration of the attempt.
	parts := make([]string, 0, 2)
	if m.from != "" {
		parts = append(parts, fmt.Sprintf(`"from_address": %q`, m.from))
	}
	if m.integration != "" {
		parts = append(parts, fmt.Sprintf(`"integration_id": %q`, m.integration))
	}
	var options interface{}
	if len(parts) > 0 {
		options = "{" + strings.Join(parts, ", ") + "}"
	}
	var failedAt interface{}
	if m.failed {
		failedAt = m.sentAt
	}
	var status interface{}
	if m.statusInfo != "" {
		status = m.statusInfo
	}
	_, err := r.db.Exec(`
		INSERT INTO message_history (id, contact_email, broadcast_id, template_id, template_version, channel, message_data,
			channel_options, sent_at, failed_at, status_info, bounced_at, complained_at, delivered_at)
		VALUES ($1, 'r@example.net', 'b1', 'tpl', 1, 'email', '{}'::jsonb, $2::jsonb, $3, $4, $5, $6, $7, $8)`,
		id, options, m.sentAt, failedAt, status, m.bouncedAt, m.complained, m.delivered)
	require.NoError(r.t, err)
}

// sends writes n messages of the domain, the first `bounced` of them hard bounced.
func (r *warmupRig) sends(name string, n, bounced int, sentAt time.Time) {
	r.t.Helper()
	r.sendsFrom(name, n, bounced, sentAt, "")
}

// sendsFrom writes n messages of the domain that left through the integration: the From of the
// domain and the integration_id of the attempt, as the writers of history record them.
func (r *warmupRig) sendsFrom(name string, n, bounced int, sentAt time.Time, integration string) {
	r.t.Helper()
	for i := 0; i < n; i++ {
		m := message{from: "news@" + name, integration: integration, sentAt: sentAt.Add(time.Duration(i) * time.Second)}
		if i < bounced {
			at := sentAt.Add(time.Hour)
			m.bouncedAt = &at
		}
		r.insert(m)
	}
}

// sendsReported is sendsFrom through an integration whose provider reports what became of the
// messages: every one that did not bounce was reported delivered.
func (r *warmupRig) sendsReported(name string, n, bounced int, sentAt time.Time, integration string) {
	r.t.Helper()
	at := sentAt.Add(time.Hour)
	for i := 0; i < n; i++ {
		m := message{from: "news@" + name, integration: integration, sentAt: sentAt.Add(time.Duration(i) * time.Second)}
		if i < bounced {
			m.bouncedAt = &at
		} else {
			m.delivered = &at
		}
		r.insert(m)
	}
}

// event writes one delivery event about a message, as the intake stores it.
func (r *warmupRig) event(messageID, kind, answer string, at time.Time) {
	r.t.Helper()
	_, err := r.db.Exec(`INSERT INTO inbound_webhook_events (id, type, source, integration_id, recipient_email, message_id,
			timestamp, raw_payload, bounce_type, bounce_diagnostic, created_at)
		VALUES (gen_random_uuid(), $1::text, 'unione', 'delivery-events', 'r@example.net', $2, $3, '{}',
			CASE WHEN $1::text = 'bounce' THEN 'softbounce' END, $4, $3)`, kind, messageID, at, answer)
	require.NoError(r.t, err)
}

// delivered reports the first n messages of the domain that have no event yet as delivered.
func (r *warmupRig) delivered(name string, n int) {
	r.t.Helper()
	done, err := r.db.Exec(`INSERT INTO inbound_webhook_events (id, type, source, integration_id, recipient_email, message_id, timestamp, raw_payload, created_at)
		SELECT gen_random_uuid(), 'delivered', 'unione', 'delivery-events', contact_email, id, sent_at, '{}', sent_at FROM message_history mh
		WHERE channel_options->>'from_address' = $1 AND NOT EXISTS (SELECT 1 FROM inbound_webhook_events e WHERE e.message_id = mh.id)
		ORDER BY sent_at LIMIT $2`, "news@"+name, n)
	require.NoError(r.t, err)
	wrote, err := done.RowsAffected()
	require.NoError(r.t, err)
	require.EqualValues(r.t, n, wrote)
}

// sentMessage writes one message of the domain and answers its id.
func (r *warmupRig) sentMessage(name string, at time.Time) string {
	r.t.Helper()
	id := uuid.New().String()
	r.insert(message{id: id, from: "news@" + name, sentAt: at})
	return id
}

func intp(v int) *int           { return &v }
func strp(v string) *string     { return &v }
func floatp(v float64) *float64 { return &v }

// the warm-up of a domain that started on 5 Dec, on the day given of the default scale with
// the exact limit clean days leave there, reading message_history.
func warmingFromMessageHistory(day int) func(*domain.UpdateSenderDomainRequest) {
	return func(req *domain.UpdateSenderDomainRequest) {
		start := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
		req.WarmupDay = intp(day)
		req.WarmupStartDate = &start
		req.FeedbackSource = strp(domain.SenderFeedbackMessageHistory)
		limit := 500.0
		for d := 2; d <= day; d++ {
			limit *= 1 + domain.WarmupGrowthForDay(domain.DefaultWarmupSteps(), d)/100
		}
		req.WarmupCap = &limit
	}
}

// The curve and the judgement together, through real PostgreSQL: a clean day grows, a moderate
// miss holds, a bad day steps back one, and day 1 cannot step back. Each says so once.
func TestWarmJudgementMovesTheDay(t *testing.T) {
	yesterday := utc(2026, 12, 11, 12, 0)
	now := utc(2026, 12, 12, 0, 20)

	cases := []struct {
		name        string
		day         int
		sent        int
		bounced     int
		wantDay     int
		wantStatus  string
		wantCap     int
		wantOutcome string
		wantEvent   string
	}{
		{"a clean, used day grows", 5, 700, 0, 6, domain.SenderWarmupStatusWarming, 1404, domain.SenderWarmupOutcomeGrew, service.SenderWarmupEventGrew},
		{"a moderate miss holds", 5, 700, 21, 5, domain.SenderWarmupStatusHeld, 1221, domain.SenderWarmupOutcomeHeld, service.SenderWarmupEventHeld},
		{"a bad day cuts the limit and moves the day on", 5, 700, 56, 6, domain.SenderWarmupStatusSteppedBack, 916, domain.SenderWarmupOutcomeSteppedBack, service.SenderWarmupEventSteppedBack},
		{"a bad day at the start limit stays 500", 1, 700, 56, 2, domain.SenderWarmupStatusSteppedBack, 500, domain.SenderWarmupOutcomeSteppedBack, service.SenderWarmupEventSteppedBack},
		{"too little mail holds, never a cut", 5, 19, 19, 5, domain.SenderWarmupStatusHeld, 1221, domain.SenderWarmupOutcomeHeld, service.SenderWarmupEventHeld},
		{"day 15 of the endless step is warm", 14, 1800, 0, 15, domain.SenderWarmupStatusWarm, 3703, domain.SenderWarmupOutcomeGrew, service.SenderWarmupEventGrew},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rig := newWarmupRig(t)
			rig.setUp("mail.example.com", warmingFromMessageHistory(c.day))
			rig.sends("mail.example.com", c.sent, c.bounced, yesterday)

			rig.run(now)

			record := rig.record("mail.example.com")
			assert.Equal(t, c.wantDay, *record.WarmupDay)
			assert.Equal(t, c.wantStatus, *record.WarmupStatus)
			assert.Equal(t, c.wantCap, record.EffectiveDailyCap(), "the cap follows the day")
			require.NotNil(t, record.LastReason)
			assert.NotEmpty(t, *record.LastReason)

			changes := rig.log.changes()
			require.Len(t, changes, 1, "one line for the one change")
			assert.Equal(t, c.wantEvent, changes[0].fields["change"])
			assert.Equal(t, "mail.example.com", changes[0].fields["domain"], "the domain, never an address")
			assert.NotContains(t, fmt.Sprint(changes[0].fields), "@")
			assert.NotContains(t, changes[0].message, "@")

			entries, err := rig.logEntries()
			require.NoError(t, err)
			require.Len(t, entries, 1)
			assert.Equal(t, c.wantOutcome, entries[0].Outcome)
			assert.Equal(t, "2026-12-12", domain.DayKey(entries[0].Day))
		})
	}

	t.Run("a held domain that is still held says nothing the second day", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp("mail.example.com", warmingFromMessageHistory(5))
		rig.sends("mail.example.com", 700, 21, yesterday)
		rig.sends("mail.example.com", 700, 21, yesterday.AddDate(0, 0, 1))

		rig.run(now)
		rig.run(now.AddDate(0, 0, 1))

		assert.Equal(t, 5, *rig.record("mail.example.com").WarmupDay)
		changes := rig.log.changes()
		require.Len(t, changes, 1, "held, then held again: the change is the first")
		assert.Equal(t, service.SenderWarmupEventHeld, changes[0].fields["change"])
	})

	t.Run("the day the warm-up was switched on is not judged: it only began", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp("mail.example.com", func(req *domain.UpdateSenderDomainRequest) {
			start := utc(2026, 12, 12, 0, 5)
			req.WarmupStartDate = &start
			req.FeedbackSource = strp(domain.SenderFeedbackMessageHistory)
		})
		rig.sends("mail.example.com", 100, 0, yesterday)

		rig.run(now)

		assert.Equal(t, 1, *rig.record("mail.example.com").WarmupDay)
		assert.Empty(t, rig.log.changes())
	})

	t.Run("a warm-up held by hand does not grow, and still cuts on a bad day", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp("mail.example.com", func(req *domain.UpdateSenderDomainRequest) {
			warmingFromMessageHistory(5)(req)
			hold := true
			req.WarmupHold = &hold
		})
		rig.sends("mail.example.com", 700, 0, yesterday)
		rig.run(now)
		record := rig.record("mail.example.com")
		assert.Equal(t, 5, *record.WarmupDay, "a clean day would have grown it")
		assert.Equal(t, domain.SenderWarmupStatusHeld, *record.WarmupStatus)
		assert.Contains(t, *record.LastReason, "held by hand")
		assert.Equal(t, 1221, record.EffectiveDailyCap())

		rig.sends("mail.example.com", 700, 56, yesterday.AddDate(0, 0, 1))
		rig.run(now.AddDate(0, 0, 1))
		record = rig.record("mail.example.com")
		assert.Equal(t, 6, *record.WarmupDay)
		assert.Equal(t, 916, record.EffectiveDailyCap())
	})

	t.Run("a domain whose warm-up is off is left alone", func(t *testing.T) {
		rig := newWarmupRig(t)
		off := false
		rig.setUp("mail.example.com", func(req *domain.UpdateSenderDomainRequest) {
			req.WarmupEnabled = &off
			req.DailyCap = intp(480)
		})
		rig.sends("mail.example.com", 100, 0, yesterday)

		rig.run(now)

		assert.Nil(t, rig.record("mail.example.com").WarmupDay)
		assert.Empty(t, rig.log.changes())
	})
}

func (r *warmupRig) logEntries() ([]domain.SenderDomainLogEntry, error) {
	_, entries, err := r.repo.History(context.Background(), senderDomainPGWorkspace,
		[]time.Time{utc(2026, 11, 1, 0, 0)}, utc(2027, 1, 1, 0, 0))
	return entries, err
}

// One judgement a sending day, whatever the number of workers: several engines at once on one
// database move the day by exactly one, and the log holds one row.
func TestWarmJudgementIsMadeOnceADayWithManyWorkers(t *testing.T) {
	rig := newWarmupRig(t)
	rig.setUp("mail.example.com", warmingFromMessageHistory(5))
	rig.sends("mail.example.com", 700, 0, utc(2026, 12, 11, 12, 0))
	now := utc(2026, 12, 12, 0, 20)

	const workers = 8
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		engine := service.NewSenderWarmupEngine(rig.domains.workspaceRepo, rig.domains, rig.repo, rig.log)
		wg.Add(1)
		go func() {
			defer wg.Done()
			assert.NoError(t, engine.RunWorkspace(context.Background(), senderDomainPGWorkspace, now))
		}()
	}
	wg.Wait()

	assert.Equal(t, 6, *rig.record("mail.example.com").WarmupDay, "one day's judgement, however many workers looked")
	entries, err := rig.logEntries()
	require.NoError(t, err)
	assert.Len(t, entries, 1)
	assert.Len(t, rig.log.changes(), 1, "and said once")

	// The same day again, later: nothing moves.
	rig.run(now.Add(6 * time.Hour))
	assert.Equal(t, 6, *rig.record("mail.example.com").WarmupDay)

	// The next day is judged once more, on its own yesterday.
	rig.sends("mail.example.com", 800, 0, utc(2026, 12, 12, 12, 0))
	rig.run(utc(2026, 12, 13, 0, 20))
	assert.Equal(t, 7, *rig.record("mail.example.com").WarmupDay)
}

// The judgement reads deferrals and blocks from the domain's declared source only.
func TestWarmFeedbackIsReadFromTheDeliveryEvents(t *testing.T) {
	yesterday := utc(2026, 12, 11, 12, 0)
	now := utc(2026, 12, 12, 0, 20)
	name := "mail.example.com"
	from := "news@" + name
	// day 5, and no source named: the delivery events.
	warming := func(req *domain.UpdateSenderDomainRequest) {
		warmingFromMessageHistory(5)(req)
		req.FeedbackSource = nil
	}

	t.Run("no event at all on a day with sends can't tell: hold, never clean", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp(name, warming)
		rig.sends(name, 700, 0, yesterday)

		rig.run(now)

		record := rig.record(name)
		assert.Equal(t, 5, *record.WarmupDay)
		assert.Equal(t, domain.SenderWarmupStatusHeld, *record.WarmupStatus)
		assert.Contains(t, *record.LastReason, "health unreadable: no delivery feedback arrived for 700 sends")
	})

	t.Run("another domain's events, and those about another day's messages, are no news of this day", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp(name, warming)
		rig.sends(name, 700, 0, yesterday)
		rig.event(rig.sentMessage("other.example.org", yesterday), "delivered", "", yesterday)
		rig.event(rig.sentMessage(name, yesterday.Add(-24*time.Hour)), "delivered", "", yesterday)
		rig.insert(message{id: "never-left", from: from, sentAt: yesterday, failed: true})
		rig.event("never-left", "delivered", "", yesterday)

		rig.run(now)

		assert.Contains(t, *rig.record(name).LastReason, "no delivery feedback arrived for 700 sends")
	})

	t.Run("the same day with events arriving grows, and a deferral retried eight times is one message", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp(name, warming)
		rig.sends(name, 699, 0, yesterday)
		rig.delivered(name, 350)
		retried := rig.sentMessage(name, yesterday)
		for retry := 0; retry < 8; retry++ {
			rig.event(retried, "deferred", "421 4.7.0 try later", yesterday.Add(time.Duration(retry)*time.Minute))
		}

		rig.run(now)

		record := rig.record(name)
		assert.Equal(t, 6, *record.WarmupDay, "8 events of one message are one deferral, a clean day")
		feedback, err := rig.repo.Feedback(context.Background(), senderDomainPGWorkspace, name, domain.SenderFeedbackDeliveryEvents, utc(2026, 12, 11, 0, 0), utc(2026, 12, 12, 0, 0))
		require.NoError(t, err)
		assert.Equal(t, domain.SenderDayFeedback{Deferred: 1, Rows: 358, Reported: 351}, feedback)
	})

	t.Run("results of fewer than half of the day's emails never make it clean", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp(name, warming)
		rig.sends(name, 700, 0, yesterday)
		rig.delivered(name, 349)
		rig.run(now)
		record := rig.record(name)
		assert.Equal(t, 5, *record.WarmupDay)
		assert.Equal(t, "held: results arrived for only 349 of 700 emails, so the day can't be called clean", *record.LastReason)

		half := newWarmupRig(t)
		half.setUp(name, warming)
		half.sends(name, 700, 0, yesterday)
		half.delivered(name, 350)
		half.run(now)
		assert.Equal(t, 6, *half.record(name).WarmupDay, "half is enough")
	})

	t.Run("but too few results never hold back a cut, and a bounce is a result", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp(name, warming)
		rig.sends(name, 700, 42, yesterday)
		rig.delivered(name, 100)
		rig.run(now)
		record := rig.record(name)
		assert.Equal(t, 916, record.EffectiveDailyCap(), "1221 cut 25%")
		assert.Contains(t, *record.LastReason, "6% bounces")

		// A refusal while we sent has no event of its own, and is known all the same.
		other := newWarmupRig(t)
		other.sends(name, 10, 4, yesterday)
		feedback, err := other.repo.Feedback(context.Background(), senderDomainPGWorkspace, name, domain.SenderFeedbackDeliveryEvents, utc(2026, 12, 11, 0, 0), utc(2026, 12, 12, 0, 0))
		require.NoError(t, err)
		assert.Equal(t, domain.SenderDayFeedback{Reported: 4}, feedback)
	})

	t.Run("a tenth put off is a bad day, also the soft bounces whose answer is a not-now", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp(name, warming)
		rig.sends(name, 60, 0, yesterday)
		for i := 0; i < 20; i++ {
			rig.event(rig.sentMessage(name, yesterday), "deferred", "451 try again", yesterday)
			rig.event(rig.sentMessage(name, yesterday), "bounce", "err_will_retry: 452 4.3.1 no room now", yesterday)
		}

		rig.run(now)

		record := rig.record(name)
		assert.Equal(t, 916, record.EffectiveDailyCap(), "1221 cut 25%")
		assert.Contains(t, *record.LastReason, "40% deferrals")
	})

	t.Run("a message that hard bounced in the end is a bounce, not a deferral too", func(t *testing.T) {
		rig := newWarmupRig(t)
		at := yesterday.Add(time.Hour)
		rig.insert(message{id: "m-1", from: from, sentAt: yesterday, bouncedAt: &at})
		rig.event("m-1", "bounce", "451 try again", yesterday)
		feedback, err := rig.repo.Feedback(context.Background(), senderDomainPGWorkspace, name, domain.SenderFeedbackDeliveryEvents, utc(2026, 12, 11, 0, 0), utc(2026, 12, 12, 0, 0))
		require.NoError(t, err)
		assert.Equal(t, domain.SenderDayFeedback{Rows: 1, Reported: 1}, feedback)
	})

	t.Run("an event that arrives after the reset is the day's its message was sent on", func(t *testing.T) {
		rig := newWarmupRig(t)
		id := rig.sentMessage(name, utc(2026, 12, 11, 23, 59))
		rig.event(id, "deferred", "421 4.7.0 try later", utc(2026, 12, 12, 0, 10))
		day := func(d int) domain.SenderDayFeedback {
			feedback, err := rig.repo.Feedback(context.Background(), senderDomainPGWorkspace, name, domain.SenderFeedbackDeliveryEvents, utc(2026, 12, d, 0, 0), utc(2026, 12, d+1, 0, 0))
			require.NoError(t, err)
			return feedback
		}
		assert.Equal(t, 1, day(11).Deferred)
		assert.Equal(t, 0, day(12).Rows)
	})

	t.Run("our own failed sends do not count against the delivery events", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp(name, warming)
		for i := 0; i < 700; i++ {
			rig.insert(message{from: from, sentAt: yesterday.Add(time.Duration(i) * time.Second), failed: i < 40, statusInfo: "451 4.7.1 try again later"})
		}
		rig.delivered(name, 700)

		rig.run(now)

		assert.Equal(t, 6, *rig.record(name).WarmupDay, "40 failed 4xx sends in message_history are not this domain's source")
	})

	t.Run("and a message_history source reads those failed sends, and ignores the events", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp(name, warmingFromMessageHistory(5))
		for i := 0; i < 99; i++ {
			rig.insert(message{from: from, sentAt: yesterday.Add(time.Duration(i) * time.Second), failed: i < 40, statusInfo: "451 4.7.1 try again later"})
		}
		rig.event(rig.sentMessage(name, yesterday), "delivered", "", yesterday)

		rig.run(now)

		record := rig.record(name)
		assert.Equal(t, 916, record.EffectiveDailyCap(), "1221 cut 25%")
		assert.Contains(t, *record.LastReason, "40% deferrals")
	})

	t.Run("one message answered with a block code is not a clean day", func(t *testing.T) {
		for _, kind := range []string{"bounce", "deferred"} {
			rig := newWarmupRig(t)
			rig.setUp(name, warming)
			rig.sends(name, 99, 0, yesterday)
			rig.event(rig.sentMessage(name, yesterday), kind, "550 5.7.26 unauthenticated sender", yesterday)

			rig.run(now)

			record := rig.record(name)
			assert.Equal(t, 5, *record.WarmupDay, kind)
			assert.Contains(t, *record.LastReason, "1 block-code message (clean needs zero)", kind)
		}
	})
}

// What arrived in the last days, for the page and the check before a release.
func TestWarmFeedbackSeenCountsMessagesPerDomain(t *testing.T) {
	rig := newWarmupRig(t)
	at := utc(2026, 12, 11, 12, 0)
	rig.sends("quiet.example.org", 3, 0, at)
	both := rig.sentMessage("mail.example.com", at)
	rig.event(both, "deferred", "421 later", at.Add(time.Minute))
	rig.event(both, "deferred", "421 later", at.Add(2*time.Minute))
	rig.event(both, "delivered", "", at.Add(time.Hour))
	rig.event(rig.sentMessage("mail.example.com", at), "bounce", "452 full", at)
	rig.sentMessage("mail.example.com", at)
	rig.event(rig.sentMessage("mail.example.com", at.Add(-96*time.Hour)), "delivered", "", at)
	rig.insert(message{from: "news@mail.example.com", sentAt: at, failed: true}) // never went out

	seen, err := rig.repo.FeedbackSeen(context.Background(), senderDomainPGWorkspace, at.Add(-72*time.Hour), at.Add(24*time.Hour))
	require.NoError(t, err)

	mail := seen["mail.example.com"]
	require.NotNil(t, mail.LastEventAt)
	assert.True(t, mail.LastEventAt.Equal(at.Add(time.Hour)))
	require.NotNil(t, mail.LastSentAt)
	assert.True(t, mail.LastSentAt.Equal(at))
	mail.LastEventAt, mail.LastSentAt = nil, nil
	assert.Equal(t, domain.SenderFeedbackSeen{Sent: 3, Reported: 2, Delivered: 1, Bounced: 1, Deferred: 1}, mail)
	assert.False(t, mail.Missing())
	assert.Equal(t, 3, seen["quiet.example.org"].Sent)
	assert.Nil(t, seen["quiet.example.org"].LastEventAt)
	assert.True(t, seen["quiet.example.org"].Missing())
	assert.False(t, seen["nothing.example.org"].Missing(), "a domain that sent nothing misses nothing")
}

// The day is a domain's own messages: a message with no From address is no domain's, and never
// anyone's clean mail.
func TestWarmMessagesWithNoFromAreNoOnesCleanMail(t *testing.T) {
	yesterday := utc(2026, 12, 11, 12, 0)
	now := utc(2026, 12, 12, 0, 20)
	name := "mail.example.com"

	t.Run("they do not lift a domain over the minimum volume", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp(name, warmingFromMessageHistory(5))
		rig.sends(name, 10, 10, yesterday) // 10 sends, all bounced: too few to judge
		for i := 0; i < 200; i++ {
			rig.insert(message{sentAt: yesterday.Add(time.Duration(i) * time.Second)})
		}

		rig.run(now)

		record := rig.record(name)
		assert.Equal(t, 5, *record.WarmupDay, "210 messages were sent that day but 10 were this domain's: held")
		assert.Contains(t, *record.LastReason, "not enough mail to judge (10 sent)")
	})

	t.Run("they do not dilute a bad day into a clean one", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp(name, warmingFromMessageHistory(5))
		rig.sends(name, 100, 20, yesterday) // 20% bounced
		for i := 0; i < 1000; i++ {
			rig.insert(message{sentAt: yesterday.Add(time.Duration(i) * time.Second)})
		}

		rig.run(now)

		assert.Equal(t, 6, *rig.record(name).WarmupDay, "20 of this domain's 100 bounced, whatever the unknown messages say")
		assert.Equal(t, 916, rig.record(name).EffectiveDailyCap())
	})

	t.Run("and another domain's sends are not this one's", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp(name, warmingFromMessageHistory(5))
		rig.sends(name, 10, 0, yesterday)
		rig.sends("other.example.com", 500, 0, yesterday)

		rig.run(now)

		assert.Contains(t, *rig.record(name).LastReason, "not enough mail to judge (10 sent)")
	})
}

// A message is counted on the day it was SENT: the bounce of yesterday's message that arrives
// today is yesterday's.
func TestWarmBounceBelongsToTheDayTheMessageWasSent(t *testing.T) {
	rig := newWarmupRig(t)
	name := "mail.example.com"
	rig.setUp(name, warmingFromMessageHistory(5))
	yesterday := utc(2026, 12, 11, 23, 0)
	for i := 0; i < 100; i++ {
		m := message{from: "news@" + name, sentAt: yesterday.Add(time.Duration(i) * time.Second)}
		if i < 10 {
			late := utc(2026, 12, 12, 3, 0) // arrives after midnight
			m.bouncedAt = &late
		}
		rig.insert(m)
	}

	rig.run(utc(2026, 12, 12, 9, 0))

	assert.Equal(t, 6, *rig.record(name).WarmupDay, "10% bounced is a bad day, and it is yesterday's")
	assert.Equal(t, 916, rig.record(name).EffectiveDailyCap(), "the cut, not a step back")
}

// The use rule through the engine, at a limit of 500: 245 sent clean holds, 250 sent clean
// grows; the day's messages are counted by the domain of their From address against the limit
// in force that day.
func TestWarmUseRuleThroughTheEngine(t *testing.T) {
	yesterday := utc(2026, 12, 11, 12, 0)
	now := utc(2026, 12, 12, 0, 20)
	name := "mail.example.com"

	t.Run("245 of 500 sent clean holds, 250 grows", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp(name, warmingFromMessageHistory(1)) // day 1, the start limit of 500
		rig.sends(name, 245, 0, yesterday)

		rig.run(now)

		record := rig.record(name)
		assert.Equal(t, 1, *record.WarmupDay, "49% of the limit used: the day number stands still")
		assert.Equal(t, 500, record.EffectiveDailyCap())
		assert.Contains(t, *record.LastReason, "245 of 500 sent; the limit grows once 50% of it is used")

		other := newWarmupRig(t)
		other.setUp(name, warmingFromMessageHistory(1))
		other.sends(name, 250, 0, yesterday)
		other.run(now)
		record = other.record(name)
		assert.Equal(t, 2, *record.WarmupDay, "exactly half is used: it grows")
		assert.Equal(t, 625, record.EffectiveDailyCap())
	})

	t.Run("sends that failed do not use the limit: 245 sent and 100 failed holds", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp(name, warmingFromMessageHistory(1))
		rig.sends(name, 245, 0, yesterday)
		for i := 0; i < 100; i++ {
			rig.insert(message{from: "news@" + name, sentAt: yesterday.Add(time.Duration(i) * time.Second), failed: true, statusInfo: "connection refused"})
		}

		rig.run(now)

		record := rig.record(name)
		assert.Equal(t, 1, *record.WarmupDay)
		assert.Contains(t, *record.LastReason, "245 of 500 sent")
	})

	t.Run("a bad day with 30 sent still cuts", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp(name, warmingFromMessageHistory(1))
		rig.sends(name, 30, 6, yesterday) // 20%: a bad day however little was sent

		rig.run(now)

		record := rig.record(name)
		assert.Equal(t, 2, *record.WarmupDay)
		assert.Equal(t, 500, record.EffectiveDailyCap(), "cut to the start limit, never below")
	})

	t.Run("setting the use rule to 0 grows at 30 sent", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp(name, func(req *domain.UpdateSenderDomainRequest) {
			warmingFromMessageHistory(1)(req)
			req.WarmupMinUsePct = floatp(0)
		})
		rig.sends(name, 30, 0, yesterday)

		rig.run(now)

		record := rig.record(name)
		assert.Equal(t, 2, *record.WarmupDay)
		assert.Equal(t, 625, record.EffectiveDailyCap())
	})
}

// The exact limit is what the record keeps: it survives the day and a restart, and the bucket
// and the pool pick read the rounded one.
func TestWarmExactLimitSurvivesARestart(t *testing.T) {
	name := "mail.example.com"
	rig := newWarmupRig(t)
	rig.setUp(name, warmingFromMessageHistory(1))
	rig.sends(name, 400, 0, utc(2026, 12, 11, 12, 0))

	rig.run(utc(2026, 12, 12, 0, 20))

	record := rig.record(name)
	require.Equal(t, 2, *record.WarmupDay)
	require.NotNil(t, record.WarmupCap)
	assert.Equal(t, 625.0, *record.WarmupCap)
	assert.Equal(t, 625, record.EffectiveDailyCap())

	// Day 3 grows from the exact limit of day 2; a new engine (a restart) reads it from the
	// record and does not grow from the rounded number.
	rig.sends(name, 400, 0, utc(2026, 12, 12, 12, 0))
	restarted := service.NewSenderWarmupEngine(rig.domains.workspaceRepo, rig.domains, rig.repo, rig.log)
	require.NoError(t, restarted.RunWorkspace(context.Background(), senderDomainPGWorkspace, utc(2026, 12, 13, 0, 20)))

	record = rig.record(name)
	require.Equal(t, 3, *record.WarmupDay)
	require.NotNil(t, record.WarmupCap)
	assert.Equal(t, 781.25, *record.WarmupCap, "kept exactly, 625 * 1.25")
	assert.Equal(t, 781, record.EffectiveDailyCap(), "rounded where it is used")
	assert.Equal(t, 9, domain.WarmupWindowLimit(record.EffectiveDailyCap()), "the cap bucket paces by the rounded limit")
}

// Taking the live values over at the switch: a request that gives both the day and the limit
// starts the warm-up there; one that gives neither starts at day 1 and the start limit.
func TestWarmTakeoverAtTheSwitch(t *testing.T) {
	name := "mail.example.com"

	t.Run("both the day and the limit are taken over", func(t *testing.T) {
		rig := newWarmupRig(t)
		truth := true
		day, limit := 9, 2135.0
		rig.setUp(name, func(req *domain.UpdateSenderDomainRequest) {
			req.WarmupEnabled = &truth
			req.WarmupDay = &day
			req.WarmupCap = &limit
			req.FeedbackSource = strp(domain.SenderFeedbackMessageHistory)
		})

		record := rig.record(name)
		assert.Equal(t, 9, *record.WarmupDay)
		require.NotNil(t, record.WarmupCap)
		assert.Equal(t, 2135.0, *record.WarmupCap)
		assert.Equal(t, 2135, record.EffectiveDailyCap())
	})

	t.Run("without them, day 1 and the start limit", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp(name, nil)

		record := rig.record(name)
		assert.Equal(t, 1, *record.WarmupDay)
		assert.Nil(t, record.WarmupCap, "NULL is the start limit")
		assert.Equal(t, 500, record.EffectiveDailyCap())
	})

	t.Run("switching the warm-up off goes back to daily_cap", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp(name, warmingFromMessageHistory(5))
		off := false
		rig.setUp(name, func(req *domain.UpdateSenderDomainRequest) {
			req.WarmupEnabled = &off
			req.DailyCap = intp(480)
		})

		record := rig.record(name)
		assert.False(t, record.WarmupEnabled)
		assert.Equal(t, 480, record.EffectiveDailyCap())
	})
}
