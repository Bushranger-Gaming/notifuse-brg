package queue_test

// The comparison of the send decision on a real PostgreSQL: the real worker, the real fetch, the real records, the real warm-up and the real
// repositories of the comparison; the provider is a recorder and the clock is the test's. The first honesty point of the brief: a function with
// one check taken out must be found by the comparison, under "unexplained", for each check, and the same world with the whole function
// reports nothing.

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/internal/service/queue"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// shadowPG is one small workspace: an integration with senders on three domains (warm, plain, free), the real repositories, the comparison on.
type shadowPG struct {
	t         *testing.T
	ctx       context.Context
	db        *sql.DB
	workspace *domain.Workspace
	worker    *queue.EmailQueueWorker
	domains   domain.SenderDomainRepository
	night     *repository.NightPauseRepository
	queue     domain.EmailQueueRepository
	store     *repository.SendDecisionRepository
	engine    *service.SenderWarmupEngine

	mu   sync.Mutex
	at   time.Time
	sent map[string]time.Time
	made int
}

// shadowDay is 13:00 in Brisbane, outside the night pause, 3 hours into the sending day.
var shadowDay = time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)

func (s *shadowPG) clock() time.Time { s.mu.Lock(); defer s.mu.Unlock(); return s.at }

func (s *shadowPG) pass(wait time.Duration) { s.mu.Lock(); defer s.mu.Unlock(); s.at = s.at.Add(wait) }

func (s *shadowPG) setClock(at time.Time) { s.mu.Lock(); defer s.mu.Unlock(); s.at = at }

// newShadowPG makes the workspace at the moment given. throttle is the integration's own limits, nil for none.
func newShadowPG(t *testing.T, at time.Time, throttle *domain.ThrottleSettings) *shadowPG {
	t.Helper()
	ctx := context.Background()
	db := realDayDatabase(t)
	for _, statement := range schema.SendDecisionTableDefinitions() {
		_, err := db.Exec(statement)
		require.NoError(t, err)
	}
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)

	s := &shadowPG{t: t, ctx: ctx, db: db, at: at, sent: map[string]time.Time{}}
	s.workspace = &domain.Workspace{ID: "ws-1", Integrations: domain.Integrations{{ID: "intg-1", Name: "Mail", Type: domain.IntegrationTypeEmail,
		EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 60000, Throttle: throttle, Senders: []domain.EmailSender{
			{ID: "s1", Email: "news@warm.example.com", Name: "News", IsDefault: true}, {ID: "s2", Email: "news@plain.example.com", Name: "News"},
			{ID: "s3", Email: "news@free.example.com", Name: "News"}}}}}}
	rules := domain.DefaultSendingRules()
	rules.DecisionShadow = domain.DecisionShadowOn
	s.workspace.Settings.SendingRules = &rules
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), gomock.Any()).Return(db, nil).AnyTimes()
	workspaceRepo.EXPECT().GetOpenConnection(gomock.Any()).Return(db, true).AnyTimes()
	workspaceRepo.EXPECT().GetByID(gomock.Any(), gomock.Any()).Return(s.workspace, nil).AnyTimes()

	s.domains = repository.NewSenderDomainRepository(workspaceRepo)
	s.night = repository.NewNightPauseRepository(workspaceRepo)
	s.queue = repository.NewEmailQueueRepository(workspaceRepo)
	s.store = repository.NewSendDecisionRepository(workspaceRepo)
	log := logger.NewLoggerWithLevel("disabled")
	s.engine = service.NewSenderWarmupEngine(workspaceRepo, s.domains, repository.NewSenderWarmupRepository(workspaceRepo), log)

	email := mocks.NewMockEmailServiceInterface(ctrl)
	email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).DoAndReturn(func(_ context.Context, request domain.SendEmailProviderRequest, _ bool) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		require.NotContains(t, s.sent, request.To, "sent twice")
		s.sent[request.To] = s.at
		return nil
	}).AnyTimes()

	cfg := queue.DefaultWorkerConfig()
	cfg.BatchSize = 50
	s.worker = queue.NewEmailQueueWorker(s.queue, workspaceRepo, email, repository.NewMessageHistoryRepository(workspaceRepo), cfg, log)
	s.worker.SetSenderDomainRepo(s.domains)
	s.worker.SetNightPauseRepo(s.night)
	if store, ok := s.queue.(domain.UncheckedFirstStore); ok {
		s.worker.SetUncheckedFirstStore(store)
	}
	s.worker.SetSendDecisionStore(s.store)
	s.worker.RunOnClock(s.clock, s.pass)
	return s
}

// patch writes a sender domain's record.
func (s *shadowPG) patch(req domain.UpdateSenderDomainRequest) {
	s.t.Helper()
	req.WorkspaceID, req.ByAPIKey = "ws-1", true
	_, _, _, err := s.domains.Patch(s.ctx, "ws-1", &req, domain.DefaultCancelOnReleaseRule(), s.clock(), "test")
	require.NoError(s.t, err)
}

// warm puts a domain in warm-up from the day given, at the day cap given and the provider shares given.
func (s *shadowPG) warm(name string, startedAt time.Time, dayCap int, shares map[domain.DestinationGroup]int) {
	on, source := true, domain.SenderFeedbackMessageHistory
	req := domain.UpdateSenderDomainRequest{Domain: name, WarmupEnabled: &on, WarmupStartDate: &startedAt, WarmupStartCap: &dayCap, FeedbackSource: &source}
	if shares != nil {
		req.ProviderShares = domain.SettableProviderShares{Named: true, Shares: shares}
	}
	s.patch(req)
}

func (s *shadowPG) limit(name string, cap int) {
	s.patch(domain.UpdateSenderDomainRequest{Domain: name, DailyCap: &cap})
}

func (s *shadowPG) state(name, state string) {
	reason := "test"
	s.patch(domain.UpdateSenderDomainRequest{Domain: name, State: &state, StateReason: &reason})
}

// emails queues n emails from the domain to the provider's addresses, marked as first emails to people without a check or not.
func (s *shadowPG) emails(from, provider string, n int, unchecked bool) {
	s.t.Helper()
	var rows []*domain.EmailQueueEntry
	for i := 0; i < n; i++ {
		s.made++
		to := fmt.Sprintf("sim%04d@%s", s.made, provider)
		rows = append(rows, &domain.EmailQueueEntry{ID: fmt.Sprintf("e-%04d", s.made), Status: domain.EmailQueueStatusPending, SourceType: domain.EmailQueueSourceBroadcast,
			SourceID: "friday", IntegrationID: "intg-1", ProviderKind: domain.EmailProviderKindSMTP, ContactEmail: to, MessageID: fmt.Sprintf("m-%04d", s.made),
			TemplateID: "tpl", MaxAttempts: 3, AskUncheckedFirst: unchecked, Payload: domain.EmailQueuePayload{FromAddress: "news@" + from, Subject: "Hello"}})
	}
	require.NoError(s.t, s.queue.Enqueue(s.ctx, "ws-1", rows))
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	// The queue's order is the order they were made in.
	_, err := s.db.Exec(`UPDATE email_queue SET created_at = $1::timestamptz + split_part(id, '-', 2)::bigint * interval '1 millisecond' WHERE id = ANY($2)`, s.clock(), pqArray(ids))
	require.NoError(s.t, err)
}

// rounds makes n rounds of the worker, and the minute's step after them.
func (s *shadowPG) rounds(n int) {
	s.t.Helper()
	for i := 0; i < n; i++ {
		s.worker.RunRound(s.workspace)
	}
	s.worker.ShadowStepNow("ws-1")
}

// unexplained are the differences the comparison wrote under that name.
func (s *shadowPG) differences(name string) []domain.SendDecisionDifference {
	s.t.Helper()
	all, err := s.store.Differences(s.ctx, "ws-1", s.clock().Add(-24*time.Hour))
	require.NoError(s.t, err)
	var out []domain.SendDecisionDifference
	for _, d := range all {
		if d.Name == name {
			out = append(out, d)
		}
	}
	return out
}

func describe(list []domain.SendDecisionDifference) string {
	var parts []string
	for _, d := range list {
		parts = append(parts, fmt.Sprintf("m%d %s -> %s x%d", d.Moment, d.OldCode, d.NewCode, d.Count))
	}
	return strings.Join(parts, "; ")
}

func shadowThrottle(perDestination bool, total int, groups map[domain.DestinationGroup]int) *domain.ThrottleSettings {
	return &domain.ThrottleSettings{Enabled: true, PerDestination: perDestination, MaxPerWindow: total, WindowSeconds: 900, GroupLimits: groups}
}

// scenario makes one reason hold, for a group of waiting emails, in a way no other reason holds with it: each check has a world of its own.
type scenario struct {
	name   string
	code   domain.SendCode
	at     time.Time
	throt  *domain.ThrottleSettings
	setup  func(s *shadowPG)
	rounds int
}

var judgedEveryDay = func(s *shadowPG) { require.NoError(s.t, s.engine.RunWorkspace(s.ctx, "ws-1", s.clock())) }

var shadowScenarios = []scenario{
	{name: "the integration is switched off", code: domain.SendCodeIntegrationOff, at: shadowDay, rounds: 1, setup: func(s *shadowPG) {
		off := false
		s.workspace.Integrations[0].Enabled = &off
		s.emails("plain.example.com", "gmail.com", 4, false)
	}},
	{name: "the domain is held by a person", code: domain.SendCodeDomainHeld, at: shadowDay, rounds: 1, setup: func(s *shadowPG) {
		s.state("plain.example.com", domain.SenderDomainStateHeldManual)
		s.emails("plain.example.com", "gmail.com", 4, false)
		s.emails("free.example.com", "gmail.com", 2, false)
	}},
	{name: "all marketing is paused", code: domain.SendCodeMarketingPaused, at: shadowDay, rounds: 1, setup: func(s *shadowPG) {
		s.workspace.Settings.SendingRules.MarketingPause = &domain.MarketingPause{On: true}
		s.emails("free.example.com", "gmail.com", 4, false)
	}},
	{name: "the night pause", code: domain.SendCodeNightPause, at: time.Date(2026, 12, 13, 17, 0, 0, 0, time.UTC), rounds: 1, setup: func(s *shadowPG) {
		s.emails("free.example.com", "gmail.com", 4, false)
	}},
	{name: "a warming domain's day is not judged", code: domain.SendCodeWarmupNotJudged, at: time.Date(2026, 12, 13, 22, 0, 30, 0, time.UTC), rounds: 1, setup: func(s *shadowPG) {
		s.warm("warm.example.com", time.Date(2026, 12, 10, 22, 0, 0, 0, time.UTC), 480, nil)
		s.emails("warm.example.com", "gmail.com", 4, false)
		s.emails("free.example.com", "gmail.com", 2, false)
	}},
	{name: "the day's limit is spent", code: domain.SendCodeDomainDaySpent, at: shadowDay, rounds: 2, setup: func(s *shadowPG) {
		s.limit("plain.example.com", 3)
		s.emails("plain.example.com", "gmail.com", 8, false)
		s.emails("free.example.com", "gmail.com", 2, false)
	}},
	{name: "the pacing window of a warming domain is full", code: domain.SendCodeDomainRoomFull, at: shadowDay, rounds: 2, setup: func(s *shadowPG) {
		s.warm("warm.example.com", time.Date(2026, 12, 13, 22, 0, 0, 0, time.UTC), 480, nil)
		judgedEveryDay(s)
		s.emails("warm.example.com", "gmail.com", 20, false)
		s.emails("free.example.com", "gmail.com", 2, false)
	}},
	{name: "a provider's share of a warming domain is full", code: domain.SendCodeProviderShareFull, at: shadowDay, rounds: 2, setup: func(s *shadowPG) {
		s.warm("warm.example.com", time.Date(2026, 12, 13, 22, 0, 0, 0, time.UTC), 480, map[domain.DestinationGroup]int{domain.DestinationGroupGmail: 20})
		judgedEveryDay(s)
		s.emails("warm.example.com", "gmail.com", 10, false)
		s.emails("free.example.com", "gmail.com", 2, false)
	}},
	{name: "the unchecked share is full", code: domain.SendCodeUncheckedFull, at: shadowDay, rounds: 2, setup: func(s *shadowPG) {
		s.limit("plain.example.com", 100)
		s.emails("plain.example.com", "example.net", 10, true)
		s.emails("free.example.com", "gmail.com", 2, false)
	}},
	{name: "the circuit is open", code: domain.SendCodeProviderErrors, at: shadowDay, rounds: 1, setup: func(s *shadowPG) {
		s.emails("free.example.com", "gmail.com", 4, false)
		s.worker.OpenBreaker("intg-1")
	}},
	{name: "a provider slows the group down", code: domain.SendCodeProviderSlowdown, at: shadowDay, rounds: 2,
		throt: shadowThrottle(true, 20, map[domain.DestinationGroup]int{domain.DestinationGroupGmail: 20}), setup: func(s *shadowPG) {
			s.workspace.Integrations[0].EmailProvider.DestinationSlowdowns = []domain.DestinationSlowdown{
				{Group: domain.DestinationGroupGmail, Factor: 0.05, Until: shadowDay.Add(6 * time.Hour), Reason: "test"}}
			s.emails("free.example.com", "gmail.com", 6, false)
		}},
	{name: "the integration's own window is full", code: domain.SendCodeProviderRoomFull, at: shadowDay, rounds: 2, throt: shadowThrottle(false, 2, nil), setup: func(s *shadowPG) {
		s.emails("free.example.com", "gmail.com", 6, false)
	}},
	{name: "a read that cannot be made", code: domain.SendCodeUnknown, at: shadowDay, rounds: 1, setup: func(s *shadowPG) {
		_, err := s.db.Exec(`ALTER TABLE sender_domains RENAME TO sender_domains_away`)
		require.NoError(s.t, err)
		s.emails("free.example.com", "gmail.com", 4, false)
	}},
}

func (sc scenario) run(t *testing.T, drop domain.SendCode) *shadowPG {
	t.Helper()
	s := newShadowPG(t, sc.at, sc.throt)
	if drop != "" {
		s.worker.SetShadowDrop(drop)
	}
	sc.setup(s)
	s.rounds(sc.rounds)
	return s
}

// A function with one check taken out is found, for each check, under "unexplained": a test hook drops one code from every answer, and the
// groups of the waiting emails, which the old rules of the fetch left out for that very reason, have no answer for it. The same world with
// the whole function reports nothing, and has asked its questions (zero differences with zero questions is not a pass).
func TestShadowPG_EveryCheckTakenOutIsFound(t *testing.T) {
	for _, sc := range shadowScenarios {
		t.Run(sc.name, func(t *testing.T) {
			whole := sc.run(t, "")
			assert.Empty(t, whole.differences(domain.SendDiffUnexplained), "the whole function: %s", describe(whole.differences(domain.SendDiffUnexplained)))
			assert.Empty(t, whole.differences(domain.SendDiffShadowFailed), describe(whole.differences(domain.SendDiffShadowFailed)))
			questions, err := whole.store.Questions(whole.ctx, "ws-1", whole.clock().Add(-24*time.Hour))
			require.NoError(t, err)
			var asked int64
			for _, q := range questions {
				if q.Moment == domain.SendMomentGroups {
					asked += q.Asked
				}
			}
			assert.Positive(t, asked, "the groups of the waiting emails were asked: zero differences is not a pass without questions")

			taken := sc.run(t, sc.code)
			found := taken.differences(domain.SendDiffUnexplained)
			require.NotEmpty(t, found, "the function without %s is not found", sc.code)
			for _, d := range found {
				assert.Equal(t, domain.SendMomentGroups, d.Moment, describe(found))
				assert.NotContains(t, d.NewCode, string(sc.code))
				assert.NotEmpty(t, d.ExampleEntryID)
			}
		})
	}
}

// With the comparison on and all its work done, the emails go as they would have: the same ones in every scenario with and without the hook.
func TestShadowPG_TheSendingIsTheSameWhateverTheFunctionSays(t *testing.T) {
	for _, sc := range shadowScenarios {
		t.Run(sc.name, func(t *testing.T) {
			whole := sc.run(t, "")
			taken := sc.run(t, sc.code)
			assert.Equal(t, whole.sent, taken.sent)
		})
	}
}

// The example of a difference holds limits, counts and states: no address, no name. Every kind of difference the comparison can write is
// made here on a real PostgreSQL, each in a world of its own, and the JSON that was stored is read back and searched.
func TestShadowPG_TheStoredExamplesHoldNoAddressAndNoName(t *testing.T) {
	var worlds []*shadowPG
	keep := func(s *shadowPG) *shadowPG { worlds = append(worlds, s); return s }
	synthetic := func(s *shadowPG, name, reason string, moveTo time.Time) {
		s.emails("plain.example.com", "gmail.com", 1, false)
		var row *domain.EmailQueueEntry
		rows, err := s.db.Query(`SELECT id, contact_email FROM email_queue LIMIT 1`)
		require.NoError(t, err)
		for rows.Next() {
			row = &domain.EmailQueueEntry{SourceType: domain.EmailQueueSourceBroadcast, SourceID: "friday", IntegrationID: "intg-1", Payload: domain.EmailQueuePayload{FromAddress: "news@" + name}}
			require.NoError(t, rows.Scan(&row.ID, &row.ContactEmail))
		}
		require.NoError(t, rows.Close())
		require.NotNil(t, row)
		s.worker.ShadowSyntheticPutBack(s.workspace, row, reason, func() {
			if !moveTo.IsZero() {
				s.setClock(moveTo)
			}
		})
		s.worker.ShadowStepNow("ws-1")
	}

	// moment 3, unexplained: a function with a check taken out
	keep(shadowScenarios[5].run(t, shadowScenarios[5].code))
	keep(shadowScenarios[3].run(t, shadowScenarios[3].code))
	// moment 1, unexplained: asked after the email took its place, at a limit of 1
	limitOne := keep(newShadowPG(t, shadowDay, shadowThrottle(false, 1, nil)))
	limitOne.worker.SetShadowAskAfterPlace(true)
	limitOne.emails("free.example.com", "gmail.com", 3, false)
	limitOne.rounds(1)
	// the comparison failing: a panic in the function
	failing := keep(newShadowPG(t, shadowDay, nil))
	failing.worker.SetShadowPanic(true)
	failing.emails("free.example.com", "gmail.com", 3, false)
	failing.rounds(1)
	// moment 2: a pause that began between the reads and the last look
	began := keep(newShadowPG(t, time.Date(2026, 12, 13, 14, 59, 50, 0, time.UTC), nil))
	synthetic(began, "plain.example.com", "claim released: the night pause holds the email", time.Date(2026, 12, 13, 15, 0, 5, 0, time.UTC))
	// moment 2: the last look only: the person is on the block list
	lastLook := keep(newShadowPG(t, shadowDay, nil))
	synthetic(lastLook, "plain.example.com", "skipped: address suppressed (hard_bounce)", time.Time{})
	// moment 2: a reason no row of the table knows
	unknown := keep(newShadowPG(t, shadowDay, nil))
	synthetic(unknown, "plain.example.com", "claim released: something new that nobody wrote a row for", time.Time{})
	// moment 2: a held domain the function does not know is held
	notHeld := keep(newShadowPG(t, shadowDay, nil))
	synthetic(notHeld, "plain.example.com", "claim released: the sender domain cannot send now: sender domain held (held_manual): vacation", time.Time{})
	// moment 2: the day's limit, a place that comes free inside the round's window
	two := keep(newShadowPG(t, time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC), nil))
	two.limit("plain.example.com", 3)
	two.emails("plain.example.com", "gmail.com", 3, false)
	two.rounds(1)
	require.Len(t, two.sent, 3)
	two.setClock(time.Date(2026, 12, 15, 2, 59, 59, 0, time.UTC)) // the day's oldest send leaves the 24 hours a second later
	synthetic(two, "plain.example.com", "claim released: the sender domain cannot send now: sender domain's day cap spent: 3 sent of 3 today", time.Time{})
	// moment 2: a limit of 0 that is a failed read of the sends already made
	notRead := keep(newShadowPG(t, shadowDay, nil))
	notRead.limit("plain.example.com", 50)
	_, err := notRead.db.Exec(`ALTER TABLE message_history RENAME TO message_history_away`)
	require.NoError(t, err)
	synthetic(notRead, "plain.example.com", "claim released: the sender domain cannot send now: sender domain's day cap is 0: its mail waits until the cap is raised", time.Time{})
	// the fifth number: sends before the reset still count in the last 24 hours
	oneClock := keep(newShadowPG(t, time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC), nil))
	oneClock.limit("plain.example.com", 3)
	oneClock.emails("plain.example.com", "gmail.com", 3, false)
	oneClock.rounds(1)
	oneClock.setClock(time.Date(2026, 12, 14, 23, 0, 0, 0, time.UTC))
	oneClock.emails("plain.example.com", "gmail.com", 3, false)
	oneClock.rounds(1)
	// moment 4: the pools
	pools := keep(newShadowPG(t, shadowDay, nil))
	pools.limit("plain.example.com", 50)
	pools.emails("free.example.com", "gmail.com", 1, false)
	pools.rounds(1)
	ask := func(a domain.PoolSenderAsk) {
		a.IntegrationID, a.Checked = "intg-1", []domain.SendCode{domain.SendCodeIntegrationOff, domain.SendCodeDomainHeld, domain.SendCodeDomainDaySpent}
		pools.worker.SendDecisionPools().PoolSenderAsked("ws-1", a)
	}
	ask(domain.PoolSenderAsk{Pool: domain.SendPoolFlow, SenderDomain: "plain.example.com", Free: true, RecordsRead: false, CountsRead: true})
	ask(domain.PoolSenderAsk{Pool: domain.SendPoolFlow, SenderDomain: "plain.example.com", Free: false, OldCode: domain.SendCodeDomainHeld, RecordsRead: true, CountsRead: true})
	ask(domain.PoolSenderAsk{Pool: domain.SendPoolBroadcast, SenderDomain: "free.example.com", Free: false, OldCode: domain.SendCodeIntegrationOff, RecordsRead: true, CountsRead: true})
	pools.worker.ShadowStepNow("ws-1")

	names := map[string]bool{}
	moments := map[int]bool{}
	for _, s := range worlds {
		s.worker.ShadowFlushNow("ws-1")
		all, err := s.store.Differences(s.ctx, "ws-1", s.clock().Add(-72*time.Hour))
		require.NoError(t, err)
		for _, d := range all {
			names[d.Name] = true
			moments[d.Moment] = true
			stored := string(d.ExampleFacts)
			if os.Getenv("SEND_DECISION_DEBUG") != "" {
				t.Logf("m%d %s %s -> %s x%d: %s", d.Moment, d.Name, d.OldCode, d.NewCode, d.Count, stored)
			}
			assert.NotContains(t, stored, "@", "m%d %s %s -> %s: %s", d.Moment, d.Name, d.OldCode, d.NewCode, stored)
			for _, name := range []string{"News", "sim0", "gmail.com", "example.net", "hard_bounce", "suppress"} {
				assert.NotContains(t, stored, name, "m%d %s: the example holds a name or an address", d.Moment, d.Name)
			}
			assert.NotContains(t, d.OldCode+d.NewCode, "@")
			if len(d.ExampleFacts) > 0 {
				assert.JSONEq(t, stored, stored, "a document")
			}
		}
	}
	t.Logf("kinds made and searched: %v, at moments %v", names, moments)
	for _, name := range []string{domain.SendDiffUnexplained, domain.SendDiffTwoSeconds, domain.SendDiffNotRead, domain.SendDiffLastLookOnly,
		domain.SendDiffBeganMeanwhile, domain.SendDiffPoolReadFailed, domain.SendDiffShadowFailed, domain.SendDiffOneClock} {
		assert.True(t, names[name], "no difference named %s was made, so none was searched; made: %v", name, names)
	}
	for _, moment := range []int{domain.SendMomentLeaves, domain.SendMomentPutBack, domain.SendMomentGroups, domain.SendMomentPool, domain.SendMomentOneClock} {
		assert.True(t, moments[moment], "no difference of moment %d was made: %v", moment, moments)
	}
}

// slowGroups is the comparison's store on a database that answers the groups' read slowly: it waits until the limit of the read.
type slowGroups struct {
	*repository.SendDecisionRepository
}

func (slowGroups) WaitingGroups(ctx context.Context, _ string) ([]domain.WaitingGroup, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// The fourth honesty point of the brief, on a real PostgreSQL: a database that answers slowly, a write of the counts that fails and a panic in the
// function. The same emails go in the same steps as in a world where nothing fails, and the failure is counted where it can be.
func TestShadowPG_SlowDatabaseFailingFlushAndPanicTheEmailsStillGo(t *testing.T) {
	setup := func(s *shadowPG) {
		s.limit("plain.example.com", 6)
		s.emails("plain.example.com", "gmail.com", 10, false)
		s.emails("free.example.com", "gmail.com", 10, false)
	}
	run := func(t *testing.T, change func(s *shadowPG)) *shadowPG {
		s := newShadowPG(t, shadowDay, nil)
		change(s)
		setup(s)
		s.rounds(2)
		return s
	}
	healthy := run(t, func(*shadowPG) {})
	require.NotEmpty(t, healthy.sent)

	t.Run("a database that answers slowly", func(t *testing.T) {
		defer queue.ShadowGroupsTimeoutForTests(queue.ShadowGroupsTimeoutForTests(300 * time.Millisecond))
		s := run(t, func(s *shadowPG) { s.worker.SetSendDecisionStore(slowGroups{s.store}) })
		assert.Equal(t, healthy.sent, s.sent, "the same emails")
	})
	t.Run("a write that fails", func(t *testing.T) {
		s := run(t, func(s *shadowPG) {
			_, err := s.db.Exec(`ALTER TABLE send_decision_differences RENAME TO send_decision_differences_away`)
			require.NoError(t, err)
		})
		assert.Equal(t, healthy.sent, s.sent, "the same emails")
		assert.Positive(t, s.worker.ShadowCounts("ws-1")[domain.SendDiffShadowFailed], "and the failure is counted, and kept for the next minute")
	})
	t.Run("a panic in the function", func(t *testing.T) {
		s := run(t, func(s *shadowPG) { s.worker.SetShadowPanic(true) })
		assert.Equal(t, healthy.sent, s.sent, "the same emails")
		s.worker.ShadowFlushNow("ws-1")
		assert.NotEmpty(t, s.differences(domain.SendDiffShadowFailed), "each panic is counted")
	})
}
