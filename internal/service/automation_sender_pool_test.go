package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

// poolWorkspace is the test workspace of the executor tests (integration123 is its marketing
// integration, which owns sender1 and sender-b) with two more email integrations that own a sender
// each, with a rate limit of their own, and one too transactional for marketing.
func poolWorkspace() *domain.Workspace {
	workspace := createTestWorkspaceWithEmailProvider()
	workspace.Integrations[0].EmailProvider.Senders = append(workspace.Integrations[0].EmailProvider.Senders,
		domain.EmailSender{ID: "sender-b", Email: "b@example.com", Name: "B"})
	workspace.Integrations = append(workspace.Integrations,
		domain.Integration{ID: "integration-2", Name: "Second", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
			Kind:               domain.EmailProviderKindSMTP,
			RateLimitPerMinute: 20,
			Senders: []domain.EmailSender{
				{ID: "sender-second", Email: "second@example.com", Name: "Second", IsDefault: true},
				{ID: "sender-second-b", Email: "second-b@example.com", Name: "Second B"},
			},
		}},
		domain.Integration{ID: "integration-3", Name: "Third", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
			Kind:               domain.EmailProviderKindSMTP,
			RateLimitPerMinute: 30,
			Senders:            []domain.EmailSender{{ID: "sender-third", Email: "third@example.com", Name: "Third", IsDefault: true}},
		}},
		domain.Integration{ID: "mailjet-integration", Name: "Mailjet", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
			Kind:    domain.EmailProviderKindMailjet,
			Senders: []domain.EmailSender{{ID: "sender-mailjet", Email: "mailjet@example.com", Name: "Mailjet", IsDefault: true}},
		}},
		// The kp-shaped pool of the owner's evidence: two senders on one domain
		// (kp1) and one on another (kp2) — the same template lands in the inbox
		// from kp2 where kp1 is rejected as unsolicited.
		domain.Integration{ID: "kp-integration", Name: "Kanga", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
			Kind:               domain.EmailProviderKindSMTP,
			RateLimitPerMinute: 40,
			Senders: []domain.EmailSender{
				{ID: "kp1a", Email: "kp1a@kp1.example", Name: "Kanga One A", IsDefault: true},
				{ID: "kp1b", Email: "kp1b@kp1.example", Name: "Kanga One B"},
				{ID: "kp2", Email: "kp2@kp2.example", Name: "Kanga Two"},
			},
		}},
	)
	return workspace
}

func senderPoolConfig(pool *domain.SenderPool, extra map[string]interface{}) map[string]interface{} {
	senders := make([]interface{}, len(pool.Senders))
	for i, entry := range pool.Senders {
		asMap := map[string]interface{}{"sender_id": entry.SenderID, "weight": entry.Weight}
		if len(entry.OnlyGroups) > 0 {
			asMap["only_groups"] = entry.OnlyGroups
		}
		if len(entry.ExceptGroups) > 0 {
			asMap["except_groups"] = entry.ExceptGroups
		}
		senders[i] = asMap
	}
	config := map[string]interface{}{
		"template_id": "tpl123",
		"sender_pool": map[string]interface{}{"mode": string(pool.Mode), "senders": senders},
	}
	for key, value := range extra {
		config[key] = value
	}
	return config
}

func poolOf(mode domain.SenderPoolMode, entries ...domain.SenderPoolEntry) *domain.SenderPool {
	return &domain.SenderPool{Mode: mode, Senders: entries}
}

func entry(senderID string, weight int) domain.SenderPoolEntry {
	return domain.SenderPoolEntry{SenderID: senderID, Weight: weight}
}

// poolExecutorHarness runs automation email steps through executors that share a table of pool
// positions kept in memory, as a restarted process shares what the database kept.
type poolExecutorHarness struct {
	t         *testing.T
	ctrl      *gomock.Controller
	workspace *domain.Workspace
	template  *domain.Template

	mu        sync.Mutex
	positions map[string]int64
	reads     int
	advances  int
	failRead  error
	// lastFields is the fields of the most recent WithFields, recorded for the next
	// Warn: the harness's executors run concurrently in the turn test, so it is
	// guarded by mu like everything the goroutines share.
	lastFields map[string]interface{}
	// enqueueFailures is how many emails fail to be queued before one succeeds
	enqueueFailures int
	// onAdvance, when set, runs inside each turn a sequential pool takes, which is after the pick
	// has judged its senders and before the step reads the route of the one it picked: the moment a
	// workspace setting changed by somebody else can land between the two.
	onAdvance func()
	entries         []*domain.EmailQueueEntry
	warnings        []string
	warnedFor       []map[string]interface{}
	infos           []string
	infoFor         []map[string]interface{}
}

func newPoolExecutorHarness(t *testing.T) *poolExecutorHarness {
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	return &poolExecutorHarness{
		t:         t,
		ctrl:      ctrl,
		workspace: poolWorkspace(),
		template:  createTestTemplate(),
		positions: map[string]int64{},
	}
}

// newExecutor is an executor as a restarted process has it: nothing in memory but the database.
func (h *poolExecutorHarness) newExecutor() *EmailNodeExecutor {
	logger := pkgmocks.NewMockLogger(h.ctrl)
	logger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(logger).AnyTimes()
	logger.EXPECT().WithFields(gomock.Any()).DoAndReturn(func(fields map[string]interface{}) *pkgmocks.MockLogger {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.lastFields = fields
		return logger
	}).AnyTimes()
	logger.EXPECT().Warn(gomock.Any()).DoAndReturn(func(msg string) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.warnings = append(h.warnings, msg)
		h.warnedFor = append(h.warnedFor, h.lastFields)
	}).AnyTimes()
	logger.EXPECT().Info(gomock.Any()).DoAndReturn(func(msg string) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.infos = append(h.infos, msg)
		h.infoFor = append(h.infoFor, h.lastFields)
	}).AnyTimes()
	logger.EXPECT().Error(gomock.Any()).AnyTimes()
	logger.EXPECT().Debug(gomock.Any()).AnyTimes()

	workspaceRepo := mocks.NewMockWorkspaceRepository(h.ctrl)
	workspaceRepo.EXPECT().GetByID(gomock.Any(), gomock.Any()).Return(h.workspace, nil).AnyTimes()
	templateRepo := mocks.NewMockTemplateRepository(h.ctrl)
	templateRepo.EXPECT().GetTemplateByID(gomock.Any(), gomock.Any(), "tpl123", int64(0)).Return(h.template, nil).AnyTimes()
	listRepo := mocks.NewMockListRepository(h.ctrl)
	listRepo.EXPECT().GetListByID(gomock.Any(), gomock.Any(), "list1").Return(&domain.List{ID: "list1", Name: "Test List"}, nil).AnyTimes()

	queueRepo := mocks.NewMockEmailQueueRepository(h.ctrl)
	queueRepo.EXPECT().GetSenderPoolPosition(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _, scope string) (int64, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.reads++
			return h.positions[scope], h.failRead
		}).AnyTimes()
	queueRepo.EXPECT().AdvanceSenderPoolPosition(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _, scope string, by int64) (int64, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.advances++
			if h.onAdvance != nil {
				h.onAdvance()
			}
			if h.failRead != nil {
				return 0, h.failRead
			}
			before := h.positions[scope]
			h.positions[scope] = before + by
			return before, nil
		}).AnyTimes()
	queueRepo.EXPECT().Enqueue(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, entries []*domain.EmailQueueEntry) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.enqueueFailures > 0 {
				h.enqueueFailures--
				return errors.New("queue unavailable")
			}
			h.entries = append(h.entries, entries...)
			return nil
		}).AnyTimes()

	return NewEmailNodeExecutor(queueRepo, templateRepo, workspaceRepo, listRepo, mocks.NewMockContactListRepository(h.ctrl), "https://api.example.com", logger)
}

func (h *poolExecutorHarness) execute(executor *EmailNodeExecutor, nodeID string, config map[string]interface{}, contactEmail string) error {
	return h.executeAs(executor, &domain.ContactAutomation{ID: "ca-" + contactEmail, ContactEmail: contactEmail}, nodeID, config)
}

// executeAs runs the step for a contact's journey, the way the automation executor does: the journey
// is the one value that is handed to the step, kept after a failure and stored with its context.
func (h *poolExecutorHarness) executeAs(executor *EmailNodeExecutor, journey *domain.ContactAutomation, nodeID string, config map[string]interface{}) error {
	_, err := executor.Execute(context.Background(), NodeExecutionParams{
		WorkspaceID: "ws1",
		Node:        &domain.AutomationNode{ID: nodeID, Type: domain.NodeTypeEmail, NextNodeID: strPtr("next_node"), Config: config},
		Contact:     journey,
		ContactData: &domain.Contact{Email: journey.ContactEmail},
		Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
	})
	return err
}

// storeAndReload is a journey as the next try finds it: written to the database with its context and
// read back, which is what the automation executor's retry does.
func storeAndReload(t *testing.T, journey *domain.ContactAutomation) *domain.ContactAutomation {
	t.Helper()
	stored, err := json.Marshal(journey.Context)
	require.NoError(t, err)
	reloaded := *journey
	reloaded.Context = nil
	if string(stored) != "null" {
		require.NoError(t, json.Unmarshal(stored, &reloaded.Context))
	}
	return &reloaded
}

func (h *poolExecutorHarness) executeMany(executor *EmailNodeExecutor, nodeID string, config map[string]interface{}, prefix string, from, to int) {
	h.t.Helper()
	for i := from; i < to; i++ {
		require.NoError(h.t, h.execute(executor, nodeID, config, fmt.Sprintf("%s%d@example.com", prefix, i)))
	}
}

func (h *poolExecutorHarness) fromCounts() map[string]int {
	counts := map[string]int{}
	for _, queued := range h.entries {
		counts[queued.Payload.FromAddress]++
	}
	return counts
}

func (h *poolExecutorHarness) senderIDs() []string {
	ids := make([]string, 0, len(h.entries))
	for _, queued := range h.entries {
		ids = append(ids, queued.Payload.SenderID)
	}
	return ids
}

const automationPoolScope = "automation:auto1:email_node1"

// An automation step with a pool queues each contact's row through the integration that owns the
// sender the pool picked: its From, its rate limit, its lane.
func TestEmailNodeExecutor_SenderPool_RowsGoThroughTheIntegrationOfTheirSender(t *testing.T) {
	h := newPoolExecutorHarness(t)
	executor := h.newExecutor()
	config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-b", 40), entry("sender-second", 35), entry("sender-third", 25)), nil)

	h.executeMany(executor, "email_node1", config, "contact", 0, 100)

	require.Len(t, h.entries, 100)
	byFrom := map[string]*domain.EmailQueueEntry{}
	for _, queued := range h.entries {
		byFrom[queued.Payload.FromAddress] = queued
	}
	require.Len(t, byFrom, 3)

	b := byFrom["b@example.com"]
	assert.Equal(t, "integration123", b.IntegrationID, "the marketing integration owns sender-b")
	assert.Equal(t, "sender-b", b.Payload.SenderID)
	assert.Equal(t, "sender-b", b.Payload.ResolvedSenderID)
	assert.Equal(t, 60, b.Payload.RateLimitPerMinute)

	second := byFrom["second@example.com"]
	assert.Equal(t, "integration-2", second.IntegrationID)
	assert.Equal(t, "sender-second", second.Payload.SenderID)
	assert.Equal(t, "sender-second", second.Payload.ResolvedSenderID)
	assert.Equal(t, 20, second.Payload.RateLimitPerMinute, "the rate limit of the integration that owns the sender")
	assert.Equal(t, "Second", second.Payload.FromName)

	third := byFrom["third@example.com"]
	assert.Equal(t, "integration-3", third.IntegrationID)
	assert.Equal(t, 30, third.Payload.RateLimitPerMinute)

	assert.Equal(t, map[string]int{"b@example.com": 40, "second@example.com": 35, "third@example.com": 25}, h.fromCounts())
	for _, queued := range h.entries {
		assert.Equal(t, "auto1", queued.SourceID)
		assert.Equal(t, domain.EmailQueueSourceAutomation, queued.SourceType)
	}
}

func TestEmailNodeExecutor_SenderPool_Sequential(t *testing.T) {
	t.Run("a thousand contacts split exactly by the weights, within one send at every point", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-b", 40), entry("sender-second", 60)), nil)

		h.executeMany(executor, "email_node1", config, "contact", 0, 1000)

		require.Len(t, h.entries, 1000)
		b := 0
		for i, queued := range h.entries {
			if queued.Payload.SenderID == "sender-b" {
				b++
			}
			assert.InDelta(t, float64(i+1)*40/100, float64(b), 1.0, "after %d sends", i+1)
		}
		assert.Equal(t, 400, b)
		assert.Equal(t, int64(1000), h.positions[automationPoolScope])
	})

	t.Run("thirty-three, thirty-three and thirty-four split exactly", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-b", 33), entry("sender-second", 33), entry("sender-third", 34)), nil)

		h.executeMany(executor, "email_node1", config, "contact", 0, 1000)

		assert.Equal(t, map[string]int{"b@example.com": 330, "second@example.com": 330, "third@example.com": 340}, h.fromCounts())
	})

	t.Run("a restart carries on where the turns stopped", func(t *testing.T) {
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-b", 40), entry("sender-second", 35), entry("sender-third", 25)), nil)

		whole := newPoolExecutorHarness(t)
		whole.executeMany(whole.newExecutor(), "email_node1", config, "contact", 0, 250)

		restarted := newPoolExecutorHarness(t)
		restarted.executeMany(restarted.newExecutor(), "email_node1", config, "contact", 0, 101)
		restarted.executeMany(restarted.newExecutor(), "email_node1", config, "contact", 101, 250) // a new process

		assert.Equal(t, whole.senderIDs(), restarted.senderIDs())
		assert.Equal(t, int64(250), restarted.positions[automationPoolScope])
	})

	t.Run("workers that send at once never hold the same turn", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-b", 50), entry("sender-second", 50)), nil)

		var wg sync.WaitGroup
		for worker := 0; worker < 8; worker++ {
			wg.Add(1)
			go func(worker int) {
				defer wg.Done()
				for i := 0; i < 25; i++ {
					assert.NoError(t, h.execute(executor, "email_node1", config, fmt.Sprintf("worker%d-%d@example.com", worker, i)))
				}
			}(worker)
		}
		wg.Wait()

		assert.Equal(t, map[string]int{"b@example.com": 100, "second@example.com": 100}, h.fromCounts())
		assert.Equal(t, int64(200), h.positions[automationPoolScope])
	})

	t.Run("an email that could not be queued is tried again with the sender the first try picked, and takes no new turn", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-b", 50), entry("sender-second", 50)), nil)
		h.executeMany(executor, "email_node1", config, "early", 0, 5) // turns 0 to 4 are taken

		journey := &domain.ContactAutomation{ID: "ca-retry", ContactEmail: "retry@example.com"}
		h.enqueueFailures = 2

		// The first try takes turn 5, which is the second sender's, and the queue refuses the email
		require.Error(t, h.executeAs(executor, journey, "email_node1", config))
		assert.Equal(t, int64(6), h.positions[automationPoolScope])
		assert.Equal(t, "sender-second", journey.Context[senderPoolPickKey("email_node1")], "the pick is kept in the journey's context, which the executor stores with the failure")

		// The second try, from the journey as the database kept it, refuses again and takes no turn
		journey = storeAndReload(t, journey)
		require.Error(t, h.executeAs(executor, journey, "email_node1", config))
		assert.Equal(t, int64(6), h.positions[automationPoolScope])

		// The third succeeds with the first try's sender and still takes no turn
		journey = storeAndReload(t, journey)
		require.NoError(t, h.executeAs(executor, journey, "email_node1", config))
		assert.Equal(t, int64(6), h.positions[automationPoolScope], "three tries took one turn")
		assert.Equal(t, "sender-second", h.entries[len(h.entries)-1].Payload.SenderID)
		assert.NotContains(t, journey.Context, senderPoolPickKey("email_node1"), "the pick is dropped once the email is queued")

		// The next contact takes the next turn: none was lost to the retries
		require.NoError(t, h.execute(executor, "email_node1", config, "next@example.com"))
		assert.Equal(t, "sender-b", h.entries[len(h.entries)-1].Payload.SenderID, "turn 6 is the first sender's")
		assert.Equal(t, int64(7), h.positions[automationPoolScope])
	})

	t.Run("a pick whose sender can no longer send is not reused", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-b", 50), entry("sender-second", 50)), nil)
		journey := &domain.ContactAutomation{ID: "ca-gone", ContactEmail: "gone@example.com", Context: map[string]interface{}{senderPoolPickKey("email_node1"): "sender-removed"}}

		require.NoError(t, h.executeAs(executor, journey, "email_node1", config))
		assert.Equal(t, "sender-b", h.entries[0].Payload.SenderID, "a fresh turn, the first of the pool")
		assert.Equal(t, int64(1), h.positions[automationPoolScope])
	})

	t.Run("the pick of one step is not the pick of another", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-b", 50), entry("sender-second", 50)), nil)
		journey := &domain.ContactAutomation{ID: "ca-two", ContactEmail: "two@example.com", Context: map[string]interface{}{senderPoolPickKey("email_node1"): "sender-second"}}

		require.NoError(t, h.executeAs(executor, journey, "email_node2", config))
		assert.Equal(t, "sender-b", h.entries[0].Payload.SenderID)
		assert.Equal(t, "sender-second", journey.Context[senderPoolPickKey("email_node1")], "the other step's pick is left alone")
	})

	t.Run("random and sticky pools keep no pick: a retry takes no turn anyway", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSticky, entry("sender-b", 50), entry("sender-second", 50)), nil)
		journey := &domain.ContactAutomation{ID: "ca-sticky", ContactEmail: "sticky@example.com"}

		require.NoError(t, h.executeAs(executor, journey, "email_node1", config))
		assert.Empty(t, journey.Context)
		assert.Zero(t, h.reads+h.advances)
	})

	t.Run("a step run without a journey still picks", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-b", 50), entry("sender-second", 50)), nil)

		_, err := executor.Execute(context.Background(), NodeExecutionParams{
			WorkspaceID: "ws1",
			Node:        &domain.AutomationNode{ID: "email_node1", Type: domain.NodeTypeEmail, NextNodeID: strPtr("next_node"), Config: config},
			ContactData: &domain.Contact{Email: "nojourney@example.com"},
			Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
		})
		require.NoError(t, err)
		assert.Equal(t, "sender-b", h.entries[0].Payload.SenderID)
	})

	t.Run("each step keeps its own turns", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-b", 50), entry("sender-second", 50)), nil)

		h.executeMany(executor, "email_node1", config, "contact", 0, 7)
		h.executeMany(executor, "email_node2", config, "other", 0, 3)

		assert.Equal(t, int64(7), h.positions[automationPoolScope])
		assert.Equal(t, int64(3), h.positions["automation:auto1:email_node2"])
	})

	t.Run("a position that cannot be stored fails the step instead of sending from a guessed sender", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		h.failRead = errors.New("connection lost")
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-b", 50), entry("sender-second", 50)), nil)

		err := h.execute(h.newExecutor(), "email_node1", config, "contact@example.com")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to pick the sender of the sender pool")
		assert.Empty(t, h.entries, "nothing was queued")
	})
}

func TestEmailNodeExecutor_SenderPool_Random(t *testing.T) {
	h := newPoolExecutorHarness(t)
	executor := h.newExecutor()
	executor.randIntn = rand.New(rand.NewSource(2024)).Intn
	config := senderPoolConfig(poolOf(domain.SenderPoolModeRandom, entry("sender-b", 40), entry("sender-second", 60)), nil)

	const contacts = 3000
	h.executeMany(executor, "email_node1", config, "contact", 0, contacts)

	counts := h.fromCounts()
	assert.InDelta(t, 0.40, float64(counts["b@example.com"])/contacts, 0.03)
	assert.InDelta(t, 0.60, float64(counts["second@example.com"])/contacts, 0.03)
	assert.Zero(t, h.reads+h.advances, "a random pool keeps no position")
}

func TestEmailNodeExecutor_SenderPool_Sticky(t *testing.T) {
	config := senderPoolConfig(poolOf(domain.SenderPoolModeSticky, entry("sender-b", 40), entry("sender-second", 60)), nil)
	senderOf := func(h *poolExecutorHarness) map[string]string {
		bySender := map[string]string{}
		for _, queued := range h.entries {
			bySender[queued.ContactEmail] = queued.Payload.SenderID
		}
		return bySender
	}

	first := newPoolExecutorHarness(t)
	first.executeMany(first.newExecutor(), "email_node1", config, "Player", 0, 600)
	chosen := senderOf(first)
	require.Len(t, chosen, 600)

	t.Run("the same contact gets the same sender at every step and in every process, whatever the case of the address", func(t *testing.T) {
		again := newPoolExecutorHarness(t)
		executor := again.newExecutor()
		for i := 0; i < 600; i++ {
			require.NoError(t, again.execute(executor, "email_node2", config, fmt.Sprintf("PLAYER%d@EXAMPLE.COM", i)))
			last := again.entries[len(again.entries)-1]
			assert.Equal(t, chosen[fmt.Sprintf("Player%d@example.com", i)], last.Payload.SenderID, "contact %d", i)
		}
	})

	t.Run("it keeps no position and the split follows the weights", func(t *testing.T) {
		assert.Zero(t, first.reads+first.advances)
		counts := first.fromCounts()
		assert.InDelta(t, 0.40, float64(counts["b@example.com"])/600, 0.06)
	})
}

func TestEmailNodeExecutor_SenderPool_SendersThatCannotSend(t *testing.T) {
	t.Run("a sender that vanished is skipped, the weights of the others are renormalised and it is said once", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-b", 33), entry("sender-gone", 33), entry("sender-second", 34)), nil)

		h.executeMany(executor, "email_node1", config, "contact", 0, 300)

		assert.Equal(t, map[string]int{"b@example.com": 148, "second@example.com": 152}, h.fromCounts())
		skipped := 0
		for i, message := range h.warnings {
			if h.warnedFor[i]["sender_id"] == "sender-gone" {
				skipped++
				assert.Contains(t, message, "skipping it")
				assert.Equal(t, "auto1", h.warnedFor[i]["automation_id"])
				assert.Equal(t, "email_node1", h.warnedFor[i]["node_id"])
			}
		}
		assert.Equal(t, 1, skipped, "once for the step, not once per contact")
	})

	t.Run("a sender only an integration too transactional for marketing owns is skipped too", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		config := senderPoolConfig(poolOf(domain.SenderPoolModeRandom, entry("sender-mailjet", 50), entry("sender-second", 50)), nil)

		h.executeMany(h.newExecutor(), "email_node1", config, "contact", 0, 30)

		assert.Equal(t, map[string]int{"second@example.com": 30}, h.fromCounts())
	})

	t.Run("with no sender left the step waits, the template's sender does not send and neither does the sender the pool replaced, and it is said once", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-gone", 50), entry("sender-mailjet", 50)), map[string]interface{}{"sender_id": "sender-b"})

		for i := 0; i < 20; i++ {
			sender, result := h.pass(executor, "email_node1", config, fmt.Sprintf("contact%d@example.com", i), nil)
			assert.Empty(t, sender)
			requireWaitsNoneCanSend(t, result)
		}

		assert.Empty(t, h.entries, "nothing was queued: the template's sender is not a pool sender, and the stale sender_id behind the pool is not used")
		assert.Zero(t, h.reads+h.advances, "no turn was taken from a pool that cannot send")
		assert.Equal(t, 1, messagesStarting(h.warnings, noneCanSendWarning))
		assert.Zero(t, messagesStarting(h.warnings, "No sender of the sender pool can send marketing email, sending with"), "the old fallback is not said any more")
	})

	t.Run("with no sender left and no step sender the step waits too", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		config := senderPoolConfig(poolOf(domain.SenderPoolModeRandom, entry("sender-gone", 50), entry("sender-gone-too", 50)), nil)

		sender, result := h.pass(h.newExecutor(), "email_node1", config, "contact@example.com", nil)

		assert.Empty(t, sender)
		requireWaitsNoneCanSend(t, result)
		assert.Empty(t, h.entries)
	})

	t.Run("one sender left sends everything and takes no turns", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-gone", 70), entry("sender-third", 30)), nil)

		h.executeMany(h.newExecutor(), "email_node1", config, "contact", 0, 12)

		assert.Equal(t, map[string]int{"third@example.com": 12}, h.fromCounts())
		assert.Zero(t, h.reads+h.advances)
	})
}

func TestEmailNodeExecutor_SenderPool_PrecedenceAndNoPool(t *testing.T) {
	t.Run("the pool takes precedence over the step's sender", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-second", 50), entry("sender-third", 50)), map[string]interface{}{"sender_id": "sender-b"})

		h.executeMany(h.newExecutor(), "email_node1", config, "contact", 0, 20)

		assert.Equal(t, map[string]int{"second@example.com": 10, "third@example.com": 10}, h.fromCounts())
	})

	t.Run("a step that names an integration resolves the pool's senders there, as it does a single sender", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		// sender-third belongs to another integration: a node that names one sends through it alone,
		// so that sender is skipped like one that vanished and the others share its volume
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-second", 50), entry("sender-second-b", 30), entry("sender-third", 20)), map[string]interface{}{"integration_id": "integration-2"})

		h.executeMany(executor, "email_node1", config, "contact", 0, 80)

		byIntegration := map[string]int{}
		for _, queued := range h.entries {
			byIntegration[queued.IntegrationID]++
			assert.Equal(t, 20, queued.Payload.RateLimitPerMinute)
		}
		assert.Equal(t, map[string]int{"integration-2": 80}, byIntegration)
		assert.Equal(t, map[string]int{"second@example.com": 50, "second-b@example.com": 30}, h.fromCounts(), "in the ratio of their weights, 50 to 30")
		skipped := 0
		for i := range h.warnings {
			if h.warnedFor[i]["sender_id"] == "sender-third" {
				skipped++
			}
		}
		assert.Equal(t, 1, skipped)
	})

	t.Run("a step that names an integration of a kind that cannot send marketing email sends through the marketing integration, pool included", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-b", 50), entry("sender-second", 50)), map[string]interface{}{"integration_id": "mailjet-integration"})

		h.executeMany(h.newExecutor(), "email_node1", config, "contact", 0, 20)

		assert.Equal(t, map[string]int{"b@example.com": 10, "second@example.com": 10}, h.fromCounts(), "routed from the marketing integration, as a step that names none")
	})

	t.Run("a step without a pool sends exactly as before and touches no position", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()

		h.executeMany(executor, "email_node1", map[string]interface{}{"template_id": "tpl123", "sender_id": "sender-b"}, "chosen", 0, 3)
		h.executeMany(executor, "email_node1", map[string]interface{}{"template_id": "tpl123"}, "plain", 0, 3)
		h.executeMany(executor, "email_node1", map[string]interface{}{"template_id": "tpl123", "sender_id": "sender-second"}, "routed", 0, 3)

		var from []string
		for _, queued := range h.entries {
			from = append(from, queued.Payload.FromAddress+"@"+queued.IntegrationID)
		}
		assert.Equal(t, []string{
			"b@example.com@integration123", "b@example.com@integration123", "b@example.com@integration123",
			"sender@example.com@integration123", "sender@example.com@integration123", "sender@example.com@integration123",
			"second@example.com@integration-2", "second@example.com@integration-2", "second@example.com@integration-2",
		}, from)
		assert.Zero(t, h.reads+h.advances)
		assert.Empty(t, h.positions)
	})
}

func TestClearSenderBehindPools(t *testing.T) {
	nodes := []*domain.AutomationNode{
		nil,
		{ID: "trigger", Type: domain.NodeTypeTrigger, Config: map[string]interface{}{"sender_id": "kept"}},
		{ID: "pooled", Type: domain.NodeTypeEmail, Config: senderPoolConfig(poolOf(domain.SenderPoolModeSticky, entry("a", 50), entry("b", 50)), map[string]interface{}{"sender_id": "x", "Sender_Id": "y"})},
		{ID: "single", Type: domain.NodeTypeEmail, Config: map[string]interface{}{"template_id": "tpl", "sender_id": "kept"}},
		{ID: "undecodable", Type: domain.NodeTypeEmail, Config: map[string]interface{}{"sender_id": 42, "sender_pool": "not a pool"}},
	}

	clearSenderBehindPools(nodes)

	assert.NotContains(t, nodes[2].Config, "sender_id")
	assert.NotContains(t, nodes[2].Config, "Sender_Id")
	assert.Contains(t, nodes[2].Config, "sender_pool")
	assert.Equal(t, "kept", nodes[1].Config["sender_id"], "only email steps are touched")
	assert.Equal(t, "kept", nodes[3].Config["sender_id"], "a step without a pool keeps its sender")
	assert.Equal(t, 42, nodes[4].Config["sender_id"], "a config that does not decode is left for the validation to refuse")
}

func TestEmailNodeExecutor_SenderPool_AMalformedPoolFailsTheStepInsteadOfSendingFromAGuess(t *testing.T) {
	h := newPoolExecutorHarness(t)
	config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-b", 40), entry("sender-second", 40)), nil)

	err := h.execute(h.newExecutor(), "email_node1", config, "contact@example.com")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid email node config")
	assert.Contains(t, err.Error(), "the weights must add up to 100")
	assert.Empty(t, h.entries)
	assert.Zero(t, h.reads+h.advances)
}
