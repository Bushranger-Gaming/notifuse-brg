package repository

// Real-PostgreSQL checks of the sender warm-up engine: the daily judgement of a domain on the
// day before, its feedback read from the source the domain declares, the once-a-day claim with
// several workers at once, and the stop of a day and its resume at Brisbane midnight. They run
// on the workspace schema database.InitializeWorkspaceDatabase builds, with a simulated clock:
// the engine is handed the moment, never asked for one.

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/pkg/logger"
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
}

func newWarmupRig(t *testing.T) *warmupRig {
	t.Helper()
	domains, db := newSenderDomainPG(t)
	repo := NewSenderWarmupRepository(domains.workspaceRepo)
	log := newRecordingLogger()
	return &warmupRig{
		t: t, db: db, domains: domains, repo: repo, log: log,
		engine: service.NewSenderWarmupEngine(domains.workspaceRepo, domains, repo, log),
	}
}

// brisbane is a moment at a wall-clock time in Brisbane.
func brisbane(year int, month time.Month, day, hour, minute int) time.Time {
	return time.Date(year, month, day, hour, minute, 0, 0, domain.BrisbaneLocation)
}

// setUp writes a domain's record through the same route the API takes.
func (r *warmupRig) setUp(name string, mutate func(*domain.UpdateSenderDomainRequest)) {
	r.t.Helper()
	truth := true
	req := domain.UpdateSenderDomainRequest{WorkspaceID: senderDomainPGWorkspace, Domain: name, WarmupEnabled: &truth}
	if mutate != nil {
		mutate(&req)
	}
	req.ByAPIKey = true
	_, _, err := r.domains.Patch(context.Background(), senderDomainPGWorkspace, &req, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), "setup")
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
	from       string // "" is a message with no From at all
	sentAt     time.Time
	bouncedAt  *time.Time
	complained *time.Time
	failed     bool
	statusInfo string
	id         string
}

func (r *warmupRig) insert(m message) {
	r.t.Helper()
	id := m.id
	if id == "" {
		id = uuid.New().String()
	}
	var options interface{}
	if m.from != "" {
		options = fmt.Sprintf(`{"from_address": %q}`, m.from)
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
			channel_options, sent_at, failed_at, status_info, bounced_at, complained_at)
		VALUES ($1, 'r@example.net', 'b1', 'tpl', 1, 'email', '{}'::jsonb, $2::jsonb, $3, $4, $5, $6, $7)`,
		id, options, m.sentAt, failedAt, status, m.bouncedAt, m.complained)
	require.NoError(r.t, err)
}

// sends writes n messages of the domain, the first `bounced` of them hard bounced.
func (r *warmupRig) sends(name string, n, bounced int, sentAt time.Time) {
	r.t.Helper()
	for i := 0; i < n; i++ {
		m := message{from: "news@" + name, sentAt: sentAt.Add(time.Duration(i) * time.Second)}
		if i < bounced {
			at := sentAt.Add(time.Hour)
			m.bouncedAt = &at
		}
		r.insert(m)
	}
}

func (r *warmupRig) createEventTables() {
	r.t.Helper()
	for _, ddl := range []string{
		`CREATE TABLE unione_events (event_id TEXT, job_id TEXT, email TEXT, from_email TEXT, status TEXT,
			destination_response TEXT, event_time TIMESTAMPTZ)`,
		`CREATE TABLE provider_events (event_id TEXT, provider TEXT, message_ref TEXT, email TEXT, from_email TEXT, status TEXT,
			destination_response TEXT, event_time TIMESTAMPTZ)`,
	} {
		_, err := r.db.Exec(ddl)
		require.NoError(r.t, err)
	}
}

func (r *warmupRig) unioneEvent(job, email, from, status, response string, at time.Time) {
	r.t.Helper()
	_, err := r.db.Exec(`INSERT INTO unione_events (event_id, job_id, email, from_email, status, destination_response, event_time)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, uuid.New().String(), job, email, from, status, response, at)
	require.NoError(r.t, err)
}

func intp(v int) *int       { return &v }
func strp(v string) *string { return &v }

// the warm-up of a domain that started on 5 Dec, on day 5 of the ramp, reading message_history.
func warmingFromMessageHistory(day int) func(*domain.UpdateSenderDomainRequest) {
	return func(req *domain.UpdateSenderDomainRequest) {
		start := time.Date(2026, 12, 5, 0, 0, 0, 0, domain.BrisbaneLocation)
		req.WarmupDay = intp(day)
		req.WarmupStartDate = &start
		req.FeedbackSource = strp(domain.SenderFeedbackMessageHistory)
	}
}

// The curve and the judgement together, through real PostgreSQL: a clean day grows, a moderate
// miss holds, a bad day steps back one, and day 1 cannot step back. Each says so once.
func TestWarmJudgementMovesTheDay(t *testing.T) {
	yesterday := brisbane(2026, 12, 11, 12, 0)
	now := brisbane(2026, 12, 12, 0, 20)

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
		{"a clean day grows", 5, 100, 0, 6, domain.SenderWarmupStatusWarming, 1526, domain.SenderWarmupOutcomeGrew, service.SenderWarmupEventGrew},
		{"a moderate miss holds", 5, 100, 3, 5, domain.SenderWarmupStatusHeld, 1221, domain.SenderWarmupOutcomeHeld, service.SenderWarmupEventHeld},
		{"a bad day steps back one", 5, 100, 8, 4, domain.SenderWarmupStatusSteppedBack, 977, domain.SenderWarmupOutcomeSteppedBack, service.SenderWarmupEventSteppedBack},
		{"day 1 can't step back", 1, 100, 8, 1, domain.SenderWarmupStatusSteppedBack, 500, domain.SenderWarmupOutcomeSteppedBack, service.SenderWarmupEventSteppedBack},
		{"too little mail holds, never a step back", 5, 19, 19, 5, domain.SenderWarmupStatusHeld, 1221, domain.SenderWarmupOutcomeHeld, service.SenderWarmupEventHeld},
		{"the last step of the ramp is warm", 13, 100, 0, 14, domain.SenderWarmupStatusWarm, 9095, domain.SenderWarmupOutcomeGrew, service.SenderWarmupEventGrew},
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
			assert.Equal(t, "2026-12-12", domain.BrisbaneDayString(entries[0].Day))
		})
	}

	t.Run("a held domain that is still held says nothing the second day", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp("mail.example.com", warmingFromMessageHistory(5))
		rig.sends("mail.example.com", 100, 3, yesterday)
		rig.sends("mail.example.com", 100, 3, yesterday.AddDate(0, 0, 1))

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
			start := brisbane(2026, 12, 12, 0, 5)
			req.WarmupStartDate = &start
			req.FeedbackSource = strp(domain.SenderFeedbackMessageHistory)
		})
		rig.sends("mail.example.com", 100, 0, yesterday)

		rig.run(now)

		assert.Equal(t, 1, *rig.record("mail.example.com").WarmupDay)
		assert.Empty(t, rig.log.changes())
	})

	t.Run("a warm-up held by hand does not grow, and still steps back on a bad day", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp("mail.example.com", func(req *domain.UpdateSenderDomainRequest) {
			warmingFromMessageHistory(5)(req)
			hold := true
			req.WarmupHold = &hold
		})
		rig.sends("mail.example.com", 100, 0, yesterday)
		rig.run(now)
		record := rig.record("mail.example.com")
		assert.Equal(t, 5, *record.WarmupDay, "a clean day would have grown it")
		assert.Equal(t, domain.SenderWarmupStatusHeld, *record.WarmupStatus)
		assert.Contains(t, *record.LastReason, "held by hand")

		rig.sends("mail.example.com", 100, 8, yesterday.AddDate(0, 0, 1))
		rig.run(now.AddDate(0, 0, 1))
		assert.Equal(t, 4, *rig.record("mail.example.com").WarmupDay)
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
		brisbane(2026, 11, 1, 0, 0), brisbane(2027, 1, 1, 0, 0))
	return entries, err
}

// One judgement a Brisbane day, whatever the number of workers: several engines at once on one
// database move the day by exactly one, and the log holds one row.
func TestWarmJudgementIsMadeOnceADayWithManyWorkers(t *testing.T) {
	rig := newWarmupRig(t)
	rig.setUp("mail.example.com", warmingFromMessageHistory(5))
	rig.sends("mail.example.com", 100, 0, brisbane(2026, 12, 11, 12, 0))
	now := brisbane(2026, 12, 12, 0, 20)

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
	rig.sends("mail.example.com", 100, 0, brisbane(2026, 12, 12, 12, 0))
	rig.run(brisbane(2026, 12, 13, 0, 20))
	assert.Equal(t, 7, *rig.record("mail.example.com").WarmupDay)
}

// The judgement reads deferrals and blocks from the domain's declared source only.
func TestWarmFeedbackSourceIsTheDeclaredOne(t *testing.T) {
	yesterday := brisbane(2026, 12, 11, 12, 0)
	now := brisbane(2026, 12, 12, 0, 20)
	name := "mail.example.com"
	from := "news@" + name

	t.Run("a declared event source with no rows on a day with sends can't tell: hold, never clean", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.createEventTables()
		rig.setUp(name, func(req *domain.UpdateSenderDomainRequest) {
			warmingFromMessageHistory(5)(req)
			req.FeedbackSource = strp(domain.SenderFeedbackUnioneEvents)
		})
		rig.sends(name, 100, 0, yesterday)

		rig.run(now)

		record := rig.record(name)
		assert.Equal(t, 5, *record.WarmupDay)
		assert.Equal(t, domain.SenderWarmupStatusHeld, *record.WarmupStatus)
		assert.Contains(t, *record.LastReason, "health unreadable: no delivery feedback reached unione_events for 100 sends")
	})

	t.Run("the same day with the source alive grows, and a deferral retried eight times is one message", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.createEventTables()
		rig.setUp(name, func(req *domain.UpdateSenderDomainRequest) {
			warmingFromMessageHistory(5)(req)
			req.FeedbackSource = strp(domain.SenderFeedbackUnioneEvents)
		})
		rig.sends(name, 100, 0, yesterday)
		rig.unioneEvent("job-0", "a@example.net", from, "delivered", "", yesterday)
		for retry := 0; retry < 8; retry++ {
			rig.unioneEvent("job-1", "b@example.net", from, "deferred", "421 4.7.0 try later", yesterday.Add(time.Duration(retry)*time.Minute))
		}

		rig.run(now)

		record := rig.record(name)
		assert.Equal(t, 6, *record.WarmupDay, "8 events of one message are 1% deferred, a clean day")
		assert.Contains(t, *record.LastReason, "1% deferred")
	})

	t.Run("deferrals are read from the declared source only: message_history's failed sends do not count against unione_events", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.createEventTables()
		rig.setUp(name, func(req *domain.UpdateSenderDomainRequest) {
			warmingFromMessageHistory(5)(req)
			req.FeedbackSource = strp(domain.SenderFeedbackUnioneEvents)
		})
		for i := 0; i < 100; i++ {
			rig.insert(message{from: from, sentAt: yesterday.Add(time.Duration(i) * time.Second), failed: i < 40, statusInfo: "451 4.7.1 try again later"})
		}
		rig.unioneEvent("job-0", "a@example.net", from, "delivered", "", yesterday)

		rig.run(now)

		assert.Equal(t, 6, *rig.record(name).WarmupDay, "40 failed 4xx sends in message_history are not this domain's source")
	})

	t.Run("and a message_history source reads those failed sends, and ignores event tables", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.createEventTables()
		rig.setUp(name, warmingFromMessageHistory(5))
		for i := 0; i < 100; i++ {
			rig.insert(message{from: from, sentAt: yesterday.Add(time.Duration(i) * time.Second), failed: i < 40, statusInfo: "451 4.7.1 try again later"})
		}
		rig.unioneEvent("job-0", "a@example.net", from, "delivered", "", yesterday)

		rig.run(now)

		record := rig.record(name)
		assert.Equal(t, 4, *record.WarmupDay, "40% deferred is a bad day")
		assert.Contains(t, *record.LastReason, "40% deferrals")
	})

	t.Run("block codes are read from the source: one message with 4.7.650 is not a clean day", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.createEventTables()
		rig.setUp(name, func(req *domain.UpdateSenderDomainRequest) {
			warmingFromMessageHistory(5)(req)
			req.FeedbackSource = strp(domain.SenderFeedbackUnioneEvents)
		})
		rig.sends(name, 100, 0, yesterday)
		rig.unioneEvent("job-0", "a@example.net", from, "delivered", "", yesterday)
		rig.unioneEvent("job-1", "b@example.net", from, "soft_bounced", "550 5.7.26 unauthenticated sender", yesterday)

		rig.run(now)

		record := rig.record(name)
		assert.Equal(t, 5, *record.WarmupDay)
		assert.Contains(t, *record.LastReason, "1 block-code message (clean needs zero)")
	})

	t.Run("no feedback source declared, or a table that is not there, holds", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp(name, func(req *domain.UpdateSenderDomainRequest) {
			warmingFromMessageHistory(5)(req)
			req.FeedbackSource = nil
		})
		rig.sends(name, 100, 0, yesterday)
		rig.run(now)
		assert.Equal(t, 5, *rig.record(name).WarmupDay)
		assert.Contains(t, *rig.record(name).LastReason, "no feedback source is declared")

		other := newWarmupRig(t) // an event source declared, and no such table in the database
		other.setUp(name, func(req *domain.UpdateSenderDomainRequest) {
			warmingFromMessageHistory(5)(req)
			req.FeedbackSource = strp(domain.SenderFeedbackProviderEvents)
		})
		other.sends(name, 100, 0, yesterday)
		other.run(now)
		assert.Equal(t, 5, *other.record(name).WarmupDay)
		assert.Contains(t, *other.record(name).LastReason, "provider_events feedback could not be read")
	})
}

// The day is a domain's own messages: a message with no From address is no domain's, and never
// anyone's clean mail.
func TestWarmMessagesWithNoFromAreNoOnesCleanMail(t *testing.T) {
	yesterday := brisbane(2026, 12, 11, 12, 0)
	now := brisbane(2026, 12, 12, 0, 20)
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

		assert.Equal(t, 4, *rig.record(name).WarmupDay, "20 of this domain's 100 bounced, whatever the unknown messages say")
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
	yesterday := brisbane(2026, 12, 11, 23, 0)
	for i := 0; i < 100; i++ {
		m := message{from: "news@" + name, sentAt: yesterday.Add(time.Duration(i) * time.Second)}
		if i < 10 {
			late := brisbane(2026, 12, 12, 3, 0) // arrives after midnight
			m.bouncedAt = &late
		}
		rig.insert(m)
	}

	rig.run(brisbane(2026, 12, 12, 9, 0))

	assert.Equal(t, 4, *rig.record(name).WarmupDay, "10% bounced is a bad day, and it is yesterday's")
}
