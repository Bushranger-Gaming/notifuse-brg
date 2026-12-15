package queue

import (
	"context"
	"errors"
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
)

// memoryStore is the comparison's store with its tables in memory: a write adds to the hour's rows as the statement does.
type memoryStore struct {
	mu          sync.Mutex
	diffs       map[string]domain.SendDecisionDifference
	questions   map[string]domain.SendDecisionQuestions
	groups      []domain.WaitingGroup
	flushErr    error
	groupsErr   error
	blockGroups bool // the read of the groups takes as long as the context allows
	blockFlush  bool
	calls       int
	flushes     int
	groupReads  int

	// the deletes of old hours: the workspaces asked, the newest moment asked, the error they answer with, and whether they take as long as the context allows
	purges      []string
	purgeBefore time.Time
	purgeErr    error
	blockPurge  bool
	purgesEnded int
	// the daily delete: asked how many times, and what the pool the store would use is like
	idleAsked    int
	noPool       bool
	busyPool     bool
	ignoreCancel time.Duration
	// blockFlushOnce makes the next write take as long as the context allows, and no write after it
	blockFlushOnce bool
	// cancelDelay is how long a blocked write takes to answer a cancel
	cancelDelay time.Duration
	// duringFlush runs while a write is on its way, as the sends do.
	duringFlush func()
}

func newMemoryStore() *memoryStore {
	return &memoryStore{diffs: map[string]domain.SendDecisionDifference{}, questions: map[string]domain.SendDecisionQuestions{}}
}

func (m *memoryStore) WaitingGroups(ctx context.Context, _ string) ([]domain.WaitingGroup, error) {
	m.mu.Lock()
	m.calls++
	m.groupReads++
	block, err, groups := m.blockGroups, m.groupsErr, append([]domain.WaitingGroup(nil), m.groups...)
	m.mu.Unlock()
	if block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return groups, err
}

func (m *memoryStore) Flush(ctx context.Context, _ string, batch domain.SendDecisionBatch) error {
	m.mu.Lock()
	m.calls++
	block, err, during := m.blockFlush || m.blockFlushOnce, m.flushErr, m.duringFlush
	m.blockFlushOnce = false
	m.mu.Unlock()
	if during != nil {
		during()
	}
	if block {
		<-ctx.Done()
		time.Sleep(m.cancelDelay) // a database that takes its time to answer the cancel
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.flushes++
	for _, d := range batch.Differences {
		key := fmt.Sprintf("%d|%d|%s|%s|%s", d.Hour.Unix(), d.Moment, d.OldCode, d.NewCode, d.Name)
		row, ok := m.diffs[key]
		if !ok {
			row = d
			row.Count = 0
		}
		row.Count += d.Count
		row.ExampleEntryID, row.ExampleFacts = d.ExampleEntryID, d.ExampleFacts
		m.diffs[key] = row
	}
	for _, q := range batch.Questions {
		key := fmt.Sprintf("%d|%d", q.Hour.Unix(), q.Moment)
		row := m.questions[key]
		row.Hour, row.Moment = q.Hour, q.Moment
		row.Asked += q.Asked
		row.EmailsSent += q.EmailsSent
		m.questions[key] = row
	}
	return nil
}

func (m *memoryStore) DeleteBefore(ctx context.Context, workspaceID string, before time.Time) error {
	m.mu.Lock()
	m.calls++
	m.purges = append(m.purges, workspaceID)
	m.purgeBefore = before
	block, err := m.blockPurge, m.purgeErr
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.purgesEnded++
		m.mu.Unlock()
	}()
	if block {
		<-ctx.Done()
		return ctx.Err()
	}
	return err
}

// DeleteBeforeIfIdle is the daily delete: it records the workspace as DeleteBefore does, unless the store says no pool is open (noPool) or none has an
// idle connection (busyPool), when it does nothing and answers false. ignoreCancel makes it wait that long whatever the context says, as a database that
// does not answer the cancel does.
func (m *memoryStore) DeleteBeforeIfIdle(ctx context.Context, workspaceID string, before time.Time) (bool, error) {
	m.mu.Lock()
	m.idleAsked++
	skip, ignore := m.noPool || m.busyPool, m.ignoreCancel
	m.mu.Unlock()
	if skip {
		return false, nil
	}
	if ignore > 0 {
		m.mu.Lock()
		m.calls++
		m.purges = append(m.purges, workspaceID)
		m.mu.Unlock()
		time.Sleep(ignore)
		m.mu.Lock()
		m.purgesEnded++
		m.mu.Unlock()
		return false, ctx.Err()
	}
	if err := m.DeleteBefore(ctx, workspaceID, before); err != nil {
		return false, err
	}
	return true, nil
}

func (m *memoryStore) purged() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.purges...)
}

func (m *memoryStore) Differences(context.Context, string, time.Time) ([]domain.SendDecisionDifference, error) {
	return m.rows(), nil
}

func (m *memoryStore) Questions(context.Context, string, time.Time) ([]domain.SendDecisionQuestions, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.SendDecisionQuestions
	for _, q := range m.questions {
		out = append(out, q)
	}
	return out, nil
}

func (m *memoryStore) rows() []domain.SendDecisionDifference {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.SendDecisionDifference
	for _, d := range m.diffs {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool {
		return fmt.Sprint(out[i].Moment, out[i].OldCode, out[i].NewCode, out[i].Name) < fmt.Sprint(out[j].Moment, out[j].OldCode, out[j].NewCode, out[j].Name)
	})
	return out
}

// named is the differences of one name, as "moment old -> new x count".
func (m *memoryStore) named(name string) []string {
	var out []string
	for _, d := range m.rows() {
		if d.Name == name {
			out = append(out, fmt.Sprintf("%d %s -> %s x%d", d.Moment, d.OldCode, d.NewCode, d.Count))
		}
	}
	return out
}

func (m *memoryStore) askedAt(moment int) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for _, q := range m.questions {
		if q.Moment == moment {
			n += q.Asked
		}
	}
	return n
}

func (m *memoryStore) sentCount() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for _, q := range m.questions {
		n += q.EmailsSent
	}
	return n
}

func (m *memoryStore) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

// shadowWorld is a lane on a worker whose reads come from repositories the test sets, with the comparison on or off.
type shadowWorld struct {
	*throttleLane
	store     *memoryStore
	records   map[string]domain.SenderDomain
	sends     map[string]domain.DomainSends
	workspace *domain.Workspace
	rules     domain.SendingRules
	failSeed  bool
}

// shadowSenders are the sender domains of the world's integration.
var shadowSenders = []domain.EmailSender{
	{ID: "s-plain", Email: "news@plain.example.com", Name: "News", IsDefault: true},
	{ID: "s-warm", Email: "news@warm.example.com", Name: "News"},
	{ID: "s-free", Email: "news@free.example.com", Name: "News"},
}

// newShadowWorld makes a worker with the lane's mocks, the sender domain repository of the table tests and the comparison's store.
func newShadowWorld(t *testing.T, throttle *domain.ThrottleSettings, shadowOn bool, rows ...*domain.EmailQueueEntry) *shadowWorld {
	t.Helper()
	world := &shadowWorld{
		throttleLane: newThrottleLane(t, batchOf(50), 0, rows...),
		store:        newMemoryStore(),
		records:      map[string]domain.SenderDomain{},
		sends:        map[string]domain.DomainSends{},
	}
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	domains := mocks.NewMockSenderDomainRepository(ctrl)
	domains.EXPECT().ListForSending(gomock.Any(), "ws-1", gomock.Any()).DoAndReturn(func(context.Context, string, time.Time) ([]domain.SenderDomain, error) {
		var list []domain.SenderDomain
		for _, record := range world.records {
			list = append(list, record)
		}
		return list, nil
	}).AnyTimes()
	domains.EXPECT().DailyCaps(gomock.Any(), "ws-1").DoAndReturn(func(context.Context, string) (map[string]int, error) {
		caps := map[string]int{}
		for name, record := range world.records {
			caps[name] = record.EffectiveDailyCap()
		}
		return caps, nil
	}).AnyTimes()
	domains.EXPECT().SendTimesSince(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ string, names []string, _ time.Time) (map[string]domain.DomainSends, error) {
			if world.failSeed {
				return nil, errors.New("the sends are away")
			}
			out := map[string]domain.DomainSends{}
			for _, name := range names {
				out[name] = world.sends[name]
			}
			return out, nil
		}).AnyTimes()
	domains.EXPECT().SendCountsSince(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(map[string]int{}, nil).AnyTimes()
	world.w.SetSenderDomainRepo(domains)
	world.w.now = world.clock.Now

	integration := emailIntegration("intg-1", domain.EmailProviderKindSES, 600000)
	integration.EmailProvider.Senders = shadowSenders
	integration.EmailProvider.Throttle = throttle
	world.workspace = &domain.Workspace{ID: "ws-1", Integrations: domain.Integrations{integration}}
	world.rules = domain.DefaultSendingRules()
	world.setShadow(shadowOn)
	world.w.SetSendDecisionStore(world.store)
	return world
}

func (s *shadowWorld) setShadow(on bool) {
	if on {
		s.rules.DecisionShadow = domain.DecisionShadowOn
	} else {
		s.rules.DecisionShadow = domain.DecisionShadowOff
	}
	rules := s.rules
	s.workspace.Settings.SendingRules = &rules
}

// roundAndStep is one round and the minute's step after it, written.
func (s *shadowWorld) roundAndStep(t *testing.T) {
	t.Helper()
	s.round(t, s.workspace)
	s.w.ShadowStepNow("ws-1")
}

// shadowRow is a pending broadcast row from a sender of the world to an address; the mark of the unchecked share as given.
func shadowRow(n int, from, to string, unchecked bool) *domain.EmailQueueEntry {
	row := mailRow("intg-1", to)
	row.ID = fmt.Sprintf("row-%03d", n)
	row.MessageID = fmt.Sprintf("msg-%03d", n)
	row.UncheckedFirst = unchecked
	row.Payload.FromAddress = from
	return row
}

func shadowRows(from, destination string, n int, unchecked bool) []*domain.EmailQueueEntry {
	rows := make([]*domain.EmailQueueEntry, n)
	for i := range rows {
		rows[i] = shadowRow(i+1, from, fmt.Sprintf("p%03d@%s", i+1, destination), unchecked)
	}
	return rows
}

func warmRecord(name string, cap float64, shares map[domain.DestinationGroup]int) domain.SenderDomain {
	return domain.SenderDomain{Domain: name, State: domain.SenderDomainStateActive, WarmupEnabled: true, WarmupStartCap: int(cap), WarmupCap: &cap,
		ProviderShares: shares, WarmupDayJudged: boolPtr(true)}
}

// The first moment asks the function for an email right before it leaves. The email holds a place in the buckets itself, so a limit
// with one place left reads as full to the very email that holds it, if the function is asked with the buckets as they are after it took
// the place. The facts of a lane are made from a copy taken before the lane takes a place of the round, which is the way the
// email's own place is left out. Each limit is tested at its last place, with the copy the comparison makes (nothing is counted) and
// with the copy made after the place (the function says the limit is full, and it is found).
func TestShadow_FirstMoment_TheEmailsOwnPlaceIsLeftOut(t *testing.T) {
	scenarios := []struct {
		name      string
		throttle  *domain.ThrottleSettings
		records   map[string]domain.SenderDomain
		rows      func() []*domain.EmailQueueEntry
		sentCount int
		wrongCode string
	}{
		{
			name:      "the integration's window at a limit of 1",
			throttle:  enabledThrottle(false, 1, 300, false),
			records:   map[string]domain.SenderDomain{},
			rows:      func() []*domain.EmailQueueEntry { return shadowRows("news@free.example.com", "gmail.com", 3, false) },
			sentCount: 1, wrongCode: "provider_room_full",
		},
		{
			name:      "the last place of the day",
			throttle:  nil,
			records:   map[string]domain.SenderDomain{"plain.example.com": {Domain: "plain.example.com", State: domain.SenderDomainStateActive, DailyCap: 2}},
			rows:      func() []*domain.EmailQueueEntry { return shadowRows("news@plain.example.com", "gmail.com", 4, false) },
			sentCount: 2, wrongCode: "domain_day_spent",
		},
		{
			name:      "the last place of the pacing window",
			throttle:  nil,
			records:   map[string]domain.SenderDomain{"warm.example.com": warmRecord("warm.example.com", 68, nil)},
			rows:      func() []*domain.EmailQueueEntry { return shadowRows("news@warm.example.com", "gmail.com", 3, false) },
			sentCount: 1, wrongCode: "domain_room_full",
		},
		{
			name:     "the last place of the provider's share",
			throttle: nil,
			// 1% of 480 is 4 a day and 1 in a window of 5: the first email takes the last place of the share's window.
			records:   map[string]domain.SenderDomain{"warm.example.com": warmRecord("warm.example.com", 480, map[domain.DestinationGroup]int{domain.DestinationGroupGmail: 1})},
			rows:      func() []*domain.EmailQueueEntry { return shadowRows("news@warm.example.com", "gmail.com", 3, false) },
			sentCount: 1, wrongCode: "provider_share_full",
		},
		{
			name:      "the last place of the unchecked share",
			throttle:  nil,
			records:   map[string]domain.SenderDomain{"plain.example.com": {Domain: "plain.example.com", State: domain.SenderDomainStateActive, DailyCap: 100}},
			rows:      func() []*domain.EmailQueueEntry { return shadowRows("news@plain.example.com", "gmail.com", 8, true) },
			sentCount: 5, wrongCode: "unchecked_share_full",
		},
	}
	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			// The way it is done: no difference, and a question for every email that left.
			world := newShadowWorld(t, scenario.throttle, true, scenario.rows()...)
			world.records = scenario.records
			world.roundAndStep(t)
			require.Len(t, world.sent(), scenario.sentCount, "the old way sends what its limit allows")
			assert.Equal(t, int64(scenario.sentCount), world.store.askedAt(domain.SendMomentLeaves))
			assert.Equal(t, int64(scenario.sentCount), world.store.sentCount())
			assert.Empty(t, world.store.rows(), "the email's own place is not held against it")

			// The way it must not be done: the copy is made after the email took its place, and the function says the limit is full.
			wrong := newShadowWorld(t, scenario.throttle, true, scenario.rows()...)
			wrong.records = scenario.records
			wrong.w.SetShadowAskAfterPlace(true)
			wrong.roundAndStep(t)
			require.Len(t, wrong.sent(), scenario.sentCount, "the sending is what it was")
			found := wrong.store.named(domain.SendDiffUnexplained)
			require.NotEmpty(t, found, "asking after the place is found")
			assert.Contains(t, strings.Join(found, "; "), scenario.wrongCode)
		})
	}
}

// With the comparison off nothing of it is asked, kept or written: a store with no expectation but the daily delete of the old hours is never
// called, not by a round and not by the minute's step. Switched on it asks and writes from the next round, and off again in the middle it stops
// at once and drops what it had not written.
func TestShadow_TheSwitch(t *testing.T) {
	t.Run("off asks nothing", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		strict := mocks.NewMockSendDecisionStore(ctrl) // no expectation but the one delete of the day: any other call fails the test
		strict.EXPECT().DeleteBeforeIfIdle(gomock.Any(), "ws-1", gomock.Any()).Return(true, nil).Times(1)
		world := newShadowWorld(t, nil, false, shadowRows("news@free.example.com", "gmail.com", 6, false)...)
		world.w.SetSendDecisionStore(strict)
		for round := 0; round < 3; round++ {
			world.round(t, world.workspace)
			world.clock.Advance(2 * time.Minute)
			world.w.ShadowWait()
		}
		world.w.ShadowStepNow("ws-1")
		world.w.ShadowWait()
		assert.Len(t, world.sent(), 6)
		assert.False(t, world.w.ShadowOn("ws-1"))
		assert.Empty(t, world.w.ShadowCounts("ws-1"))
	})

	t.Run("on, then off again in the middle", func(t *testing.T) {
		world := newShadowWorld(t, nil, false, shadowRows("news@free.example.com", "gmail.com", 12, false)...)
		world.w.config.BatchSize = 3

		world.roundAndStep(t) // off: three sent, nothing asked
		assert.Len(t, world.sent(), 3)
		world.w.ShadowWait()
		assert.Equal(t, []string{"ws-1"}, world.store.purged(), "the old hours are deleted once a day, the rule on or off; nothing else is called")
		assert.Equal(t, 1, world.store.callCount())

		world.setShadow(true) // counts from the next round
		world.clock.Advance(2 * time.Minute)
		world.roundAndStep(t)
		assert.Len(t, world.sent(), 6)
		assert.True(t, world.w.ShadowOn("ws-1"))
		assert.Equal(t, int64(3), world.store.askedAt(domain.SendMomentLeaves), "only the emails of the rounds it was on for")
		assert.Equal(t, int64(3), world.store.sentCount())
		callsOn := world.store.callCount()
		assert.Positive(t, callsOn)

		// Off again in the middle of a minute: what it had counted since the last write is dropped, and nothing more is called.
		world.clock.Advance(10 * time.Second)
		world.round(t, world.workspace)
		require.Len(t, world.sent(), 9)
		require.NotEmpty(t, world.w.ShadowCounts("ws-1"))
		world.setShadow(false)
		world.clock.Advance(2 * time.Minute)
		world.roundAndStep(t)
		world.w.ShadowWait()
		assert.Len(t, world.sent(), 12, "the sending goes on")
		assert.False(t, world.w.ShadowOn("ws-1"))
		assert.Equal(t, callsOn, world.store.callCount(), "no question and no write after the switch")
		assert.Equal(t, int64(3), world.store.askedAt(domain.SendMomentLeaves))
	})
}

// A database that answers slowly, a write of the counts that fails and a panic in the function: the emails still go, the failure is
// counted, and what could not be written is kept for the next minute. The wall-clock bound on how long the round takes while the groups are
// read is in TestShadow_FailuresNeverStopAnEmail_Timing, which runs only when asked (the cost-tests switch).
func TestShadow_FailuresNeverStopAnEmail(t *testing.T) {
	testShadowFailuresNeverStopAnEmail(t, false)
}

// TestShadow_FailuresNeverStopAnEmail_Timing is that test with its bound on how long the round takes; it prints the number before it asserts.
func TestShadow_FailuresNeverStopAnEmail_Timing(t *testing.T) {
	requireCostTests(t)
	testShadowFailuresNeverStopAnEmail(t, true)
}

func testShadowFailuresNeverStopAnEmail(t *testing.T, timing bool) {
	rows := func() []*domain.EmailQueueEntry { return shadowRows("news@free.example.com", "gmail.com", 6, false) }

	t.Run("a database that answers slowly", func(t *testing.T) {
		defer func(old time.Duration) { shadowGroupsTimeout = old }(shadowGroupsTimeout)
		shadowGroupsTimeout = 300 * time.Millisecond
		world := newShadowWorld(t, nil, true, rows()...)
		world.store.blockGroups = true

		took := within(t, 5*time.Second, func() { world.round(t, world.workspace) })
		assert.Len(t, world.sent(), 6, "the emails go while the groups are being read")
		if timing {
			t.Logf("a round while the groups' read blocks, its limit 300ms: %s (bound: under 250ms)", took)
			assert.Less(t, took, 250*time.Millisecond, "the round does not wait for the read of the groups")
		}
		world.w.ShadowWait()
		world.w.ShadowFlushNow("ws-1")
		assert.Equal(t, []string{"3 - -> groups_read_over_two_seconds x1"}, world.store.named(domain.SendDiffShadowFailed))
		assert.Equal(t, int64(6), world.store.askedAt(domain.SendMomentLeaves), "the questions of the sends were asked and written all the same")
	})

	t.Run("a write that fails is kept for the next minute", func(t *testing.T) {
		world := newShadowWorld(t, nil, true, rows()...)
		world.store.flushErr = errors.New("the database is away")
		world.roundAndStep(t)
		assert.Len(t, world.sent(), 6)
		assert.Zero(t, world.store.flushes)
		counts := world.w.ShadowCounts("ws-1")
		assert.Equal(t, int64(6), counts["asked:1"], "what could not be written is kept")
		assert.Positive(t, counts[domain.SendDiffShadowFailed], "and the failure is counted")

		world.store.flushErr = nil
		world.clock.Advance(2 * time.Minute)
		world.roundAndStep(t)
		assert.Equal(t, int64(6), world.store.askedAt(domain.SendMomentLeaves), "all of it is written when the database is back")
		assert.Equal(t, int64(6), world.store.sentCount())
		assert.Regexp(t, `^0 - -> flush_failed x[12]$`, strings.Join(world.store.named(domain.SendDiffShadowFailed), ";"), "the failures are in the table once the write works")
	})

	t.Run("a write that takes too long is a failed write", func(t *testing.T) {
		defer func(old time.Duration) { shadowFlushTimeout = old }(shadowFlushTimeout)
		shadowFlushTimeout = 100 * time.Millisecond
		world := newShadowWorld(t, nil, true, rows()...)
		world.store.blockFlush = true
		world.roundAndStep(t)
		assert.Len(t, world.sent(), 6)
		assert.Equal(t, int64(6), world.w.ShadowCounts("ws-1")["asked:1"])
	})

	t.Run("a panic in the function", func(t *testing.T) {
		world := newShadowWorld(t, nil, true, rows()...)
		world.w.SetShadowPanic(true)
		world.roundAndStep(t)
		assert.Len(t, world.sent(), 6, "every email goes")
		assert.Equal(t, int64(6), world.store.sentCount())
		assert.Equal(t, []string{"1 - -> leaving x6"}, world.store.named(domain.SendDiffShadowFailed), "each panic is counted")
		assert.Zero(t, world.store.askedAt(domain.SendMomentLeaves), "and asked nothing")
	})
}
