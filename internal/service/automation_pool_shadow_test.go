package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
)

// recordingPoolShadow is the comparison of the send decision as the flow's pool sees it.
type recordingPoolShadow struct {
	failed  int
	panics  bool
	mu      sync.Mutex
	on      bool
	enabled int
	asks    []domain.PoolSenderAsk
}

func (r *recordingPoolShadow) Enabled(string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enabled++
	return r.on
}

func (r *recordingPoolShadow) PoolSenderAsked(_ string, ask domain.PoolSenderAsk) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.panics {
		panic("made by the test")
	}
	r.asks = append(r.asks, ask)
}

func (r *recordingPoolShadow) PoolFailed(string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failed++
}

func (r *recordingPoolShadow) byDomain() map[string]domain.PoolSenderAsk {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]domain.PoolSenderAsk{}
	for _, ask := range r.asks {
		out[ask.SenderDomain] = ask
	}
	return out
}

func TestEmailNodeExecutor_TellsTheComparisonWhatThePoolFound(t *testing.T) {
	config := func() map[string]interface{} {
		return senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-one", 70), entry("sender-two", 30)), nil)
	}
	run := func(t *testing.T, shadow domain.SendDecisionPoolShadow, records []domain.SenderDomain, sends map[string]int) (*poolExecutorHarness, *EmailNodeExecutor) {
		h := newPoolExecutorHarness(t)
		h.workspace = stateWorkspace()
		executor := h.newExecutor()
		stateRecord(t, executor, records, sends)
		executor.SetSendDecisionShadow(shadow)
		h.executeMany(executor, "email_node1", config(), "contact", 0, 3)
		return h, executor
	}

	t.Run("held, day spent and free are told, with the flow's three checks", func(t *testing.T) {
		shadow := &recordingPoolShadow{on: true}
		run(t, shadow, []domain.SenderDomain{
			held("bird.example", "Bird refusing logins"),
			{Domain: "live.example", DailyCap: 10, State: domain.SenderDomainStateActive},
		}, map[string]int{"live.example": 10})

		asks := shadow.byDomain()
		require.Contains(t, asks, "bird.example")
		assert.False(t, asks["bird.example"].Free)
		assert.Equal(t, domain.SendCodeDomainHeld, asks["bird.example"].OldCode)
		assert.False(t, asks["live.example"].Free)
		assert.Equal(t, domain.SendCodeDomainDaySpent, asks["live.example"].OldCode)
		for _, ask := range asks {
			assert.Equal(t, domain.SendPoolFlow, ask.Pool)
			assert.Equal(t, []domain.SendCode{domain.SendCodeIntegrationOff, domain.SendCodeDomainHeld, domain.SendCodeDomainDaySpent}, ask.Checked)
			assert.True(t, ask.RecordsRead && ask.CountsRead)
		}
	})

	t.Run("a panic in the comparison is counted, and the pick is what it was", func(t *testing.T) {
		shadow := &recordingPoolShadow{on: true, panics: true}
		h, _ := run(t, shadow, []domain.SenderDomain{{Domain: "live.example", DailyCap: 480, State: domain.SenderDomainStateActive}}, nil)
		assert.Len(t, h.entries, 3)
		assert.Positive(t, shadow.failed)
	})

	t.Run("a free sender is told free", func(t *testing.T) {
		shadow := &recordingPoolShadow{on: true}
		run(t, shadow, []domain.SenderDomain{{Domain: "live.example", DailyCap: 480, State: domain.SenderDomainStateActive}}, nil)
		asks := shadow.byDomain()
		require.Contains(t, asks, "live.example")
		assert.True(t, asks["live.example"].Free)
	})

	t.Run("with the rule off nothing is asked beyond whether it is on", func(t *testing.T) {
		shadow := &recordingPoolShadow{on: false}
		h, _ := run(t, shadow, []domain.SenderDomain{held("bird.example", "x")}, nil)
		assert.Len(t, h.entries, 3, "the pick is what it was")
		assert.Positive(t, shadow.enabled)
		assert.Empty(t, shadow.asks)
	})

	t.Run("a read of the records that failed is told, and the pick goes on", func(t *testing.T) {
		shadow := &recordingPoolShadow{on: true}
		h := newPoolExecutorHarness(t)
		h.workspace = stateWorkspace()
		executor := h.newExecutor()
		ctrl := gomock.NewController(t)
		repo := mocks.NewMockSenderDomainRepository(ctrl)
		repo.EXPECT().List(gomock.Any(), gomock.Any()).Return(nil, errors.New("the records are away")).AnyTimes()
		executor.SetSenderDomainRepo(repo)
		executor.SetSendDecisionShadow(shadow)
		h.executeMany(executor, "email_node1", config(), "contact", 0, 3)

		assert.Len(t, h.entries, 3, "the pick holds no sender back")
		for _, ask := range shadow.byDomain() {
			assert.False(t, ask.RecordsRead)
			assert.True(t, ask.Free)
		}
		require.NotEmpty(t, shadow.byDomain())
	})

	t.Run("the day's count that failed is told", func(t *testing.T) {
		shadow := &recordingPoolShadow{on: true}
		h := newPoolExecutorHarness(t)
		h.workspace = stateWorkspace()
		executor := h.newExecutor()
		ctrl := gomock.NewController(t)
		repo := mocks.NewMockSenderDomainRepository(ctrl)
		repo.EXPECT().List(gomock.Any(), gomock.Any()).Return([]domain.SenderDomain{{Domain: "live.example", DailyCap: 10, State: domain.SenderDomainStateActive}}, nil).AnyTimes()
		repo.EXPECT().SendCountsSince(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(context.Context, string, []string, time.Time) (map[string]int, error) {
				return nil, errors.New("away")
			}).AnyTimes()
		executor.SetSenderDomainRepo(repo)
		executor.SetSendDecisionShadow(shadow)
		h.executeMany(executor, "email_node1", config(), "contact", 0, 3)
		asks := shadow.byDomain()
		require.Contains(t, asks, "live.example")
		require.Contains(t, asks, "bird.example")
		// The count failed for the pool, and is told of the sender whose day it asked (a capped domain); a sender whose domain has no record was never
		// asked its day, and nothing was lost of it.
		assert.True(t, asks["live.example"].RecordsRead)
		assert.False(t, asks["live.example"].CountsRead)
		assert.False(t, asks["live.example"].CountKnown)
		assert.True(t, asks["bird.example"].RecordsRead)
		assert.True(t, asks["bird.example"].CountsRead, "its day was never asked")
		assert.False(t, asks["bird.example"].LimitKnown)
	})

	t.Run("the moment the day's count was read is told, and a kept count keeps its own", func(t *testing.T) {
		shadow := &recordingPoolShadow{on: true}
		h := newPoolExecutorHarness(t)
		h.workspace = stateWorkspace()
		executor := h.newExecutor()
		clock := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
		executor.now = func() time.Time { return clock }
		stateRecord(t, executor, []domain.SenderDomain{{Domain: "live.example", DailyCap: 10, State: domain.SenderDomainStateActive}}, map[string]int{"live.example": 4})
		executor.SetSendDecisionShadow(shadow)
		h.executeMany(executor, "email_node1", config(), "contact", 0, 1)
		first := shadow.byDomain()["live.example"]
		assert.True(t, first.CountKnown)
		assert.Equal(t, clock, first.CountReadAt, "read at the first pick")

		clock = clock.Add(20 * time.Second) // inside the half minute the count is kept: it is not read again, and it says when it was read
		h.executeMany(executor, "email_node1", config(), "contact", 1, 2)
		second := shadow.byDomain()["live.example"]
		assert.Equal(t, clock.Add(-20*time.Second), second.CountReadAt, "the kept count was read 20 seconds before this pick")

		clock = clock.Add(20 * time.Second) // 40 seconds after the first read: read again
		h.executeMany(executor, "email_node1", config(), "contact", 2, 3)
		third := shadow.byDomain()["live.example"]
		assert.Equal(t, clock, third.CountReadAt)
	})

	t.Run("the limit the pool judged the day against is told, with the count", func(t *testing.T) {
		shadow := &recordingPoolShadow{on: true}
		run(t, shadow, []domain.SenderDomain{
			{Domain: "live.example", DailyCap: 10, State: domain.SenderDomainStateActive},
			{Domain: "bird.example", DailyCap: 25, State: domain.SenderDomainStateActive},
		}, map[string]int{"live.example": 4, "bird.example": 7})
		asks := shadow.byDomain()
		require.Contains(t, asks, "live.example")
		require.Contains(t, asks, "bird.example")
		assert.Equal(t, 10, asks["live.example"].Limit)
		assert.True(t, asks["live.example"].LimitKnown)
		assert.Equal(t, 4, asks["live.example"].Counted)
		assert.Equal(t, 25, asks["bird.example"].Limit)
		assert.Equal(t, 7, asks["bird.example"].Counted)
	})
}

func TestAutomationExecutor_GivesTheEmailStepTheComparison(t *testing.T) {
	email := NewEmailNodeExecutor(nil, nil, nil, nil, nil, "", nil)
	executor := &AutomationExecutor{nodeExecutors: map[domain.NodeType]NodeExecutor{domain.NodeTypeEmail: email}}
	shadow := &recordingPoolShadow{}
	executor.SetSendDecisionShadow(shadow)
	assert.Same(t, shadow, email.sendDecisionShadow)
	(&AutomationExecutor{}).SetSendDecisionShadow(shadow) // an executor with no email step takes it and does nothing
}

// The moments the pool's counts were read are the comparison's alone: with the rule off the pool makes no map of them and fills none, and with it on it
// has them, for a count it read and for one it kept.
func TestEmailNodeExecutor_ThePoolKeepsNoCountMomentsWhileTheComparisonIsOff(t *testing.T) {
	h := newPoolExecutorHarness(t)
	h.workspace = stateWorkspace()
	executor := h.newExecutor()
	stateRecord(t, executor, []domain.SenderDomain{{Domain: "live.example", DailyCap: 480, State: domain.SenderDomainStateActive}}, map[string]int{"live.example": 3})
	integration := h.workspace.Integrations[0]
	pool := poolOf(domain.SenderPoolModeSequential, entry("sender-one", 50), entry("sender-two", 50))
	params := NodeExecutionParams{WorkspaceID: "ws-1", Automation: &domain.Automation{ID: "auto1"}, Node: &domain.AutomationNode{ID: "email_node1"}}
	ask := func(shadow domain.SendDecisionPoolShadow) poolReads {
		executor.SetSendDecisionShadow(shadow)
		_, reads := executor.poolSenderEligibility(context.Background(), params, &integration.EmailProvider, integration.ID, h.workspace, pool)
		return reads
	}

	off := ask(&recordingPoolShadow{on: false})
	require.True(t, off.asked && off.counts)
	assert.Nil(t, off.countReadAt, "no map of the moments, though the count was read and kept")
	assert.Nil(t, ask(nil).countReadAt, "and none with no comparison wired")

	on := ask(&recordingPoolShadow{on: true})
	require.Contains(t, on.countReadAt, "live.example", "the count that was kept has its moment, once the comparison is on")
	assert.False(t, on.countReadAt["live.example"].IsZero())
}
