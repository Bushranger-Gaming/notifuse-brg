package broadcast

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

// poolFixture is a workspace whose marketing integration owns sender-default, sender-two and
// sender-three, with more email integrations of their own, each with a rate limit of its own:
// integration-2 owns sender-second and integration-3 sender-third.
type poolFixture struct {
	workspace *domain.Workspace
	provider  *domain.EmailProvider
	templates map[string]*domain.Template
}

func newPoolFixture() poolFixture {
	provider, templates := newVariationSenderFixture()
	workspace := &domain.Workspace{
		ID:       "workspace-1",
		Settings: domain.WorkspaceSettings{MarketingEmailProviderID: "integration-1"},
		Integrations: domain.Integrations{
			{ID: "integration-1", Type: domain.IntegrationTypeEmail, EmailProvider: *provider},
			{ID: "integration-2", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
				Kind:               domain.EmailProviderKindSMTP,
				RateLimitPerMinute: 20,
				Senders:            []domain.EmailSender{{ID: "sender-second", Email: "second@example.com", Name: "Second", IsDefault: true}},
			}},
			{ID: "integration-3", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
				Kind:               domain.EmailProviderKindSMTP,
				RateLimitPerMinute: 30,
				Senders:            []domain.EmailSender{{ID: "sender-third", Email: "third@example.com", Name: "Third", IsDefault: true}},
			}},
			{ID: "integration-mailjet", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
				Kind:    domain.EmailProviderKindMailjet,
				Senders: []domain.EmailSender{{ID: "sender-mailjet", Email: "mailjet@example.com", Name: "Mailjet", IsDefault: true}},
			}},
		},
	}
	return poolFixture{workspace: workspace, provider: provider, templates: templates}
}

func poolOf(mode domain.SenderPoolMode, entries ...domain.SenderPoolEntry) *domain.SenderPool {
	return &domain.SenderPool{Mode: mode, Senders: entries}
}

func entry(senderID string, weight int) domain.SenderPoolEntry {
	return domain.SenderPoolEntry{SenderID: senderID, Weight: weight}
}

// poolHarness runs batches through queue senders with a table of positions kept in memory, and
// records what was enqueued.
type poolHarness struct {
	t         *testing.T
	ctrl      *gomock.Controller
	fixture   poolFixture
	queueRepo *mocks.MockEmailQueueRepository
	broadcast *domain.Broadcast
	log       *warningRecorder

	// positions is the table sender_pool_cursors, by scope
	positions map[string]int64
	reads     int
	advances  []advance
	moves     [][]domain.SenderPoolMove
	entries   []*domain.EmailQueueEntry
	enqueue   error
	// readFailures is how many reads of a position fail before one answers
	readFailures int
	// beforeCommit runs inside the transaction of a batch with turns, after its rows are written and
	// before its moves are applied: another writer taking turns at that moment
	beforeCommit func()
}

// stateCalls is how many times the sender pool positions were read, advanced or moved.
func (h *poolHarness) stateCalls() int {
	return h.reads + len(h.advances) + len(h.moves)
}

type advance struct {
	scope string
	by    int64
}

func newPoolHarness(t *testing.T, variations ...domain.BroadcastVariation) *poolHarness {
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	h := &poolHarness{
		t:         t,
		ctrl:      ctrl,
		fixture:   newPoolFixture(),
		queueRepo: mocks.NewMockEmailQueueRepository(ctrl),
		log:       newWarningRecorder(),
		positions: map[string]int64{},
	}
	h.broadcast = &domain.Broadcast{
		ID:            "broadcast-1",
		WorkspaceID:   "workspace-1",
		Name:          "Pool",
		UTMParameters: &domain.UTMParameters{Source: "test", Medium: "email"},
		TestSettings:  domain.BroadcastTestSettings{Enabled: len(variations) > 1, Variations: variations},
	}
	h.queueRepo.EXPECT().GetSenderPoolPosition(gomock.Any(), "workspace-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, scope string) (int64, error) {
			h.reads++
			if h.readFailures > 0 {
				h.readFailures--
				return 0, errors.New("connection lost")
			}
			return h.positions[scope], nil
		}).AnyTimes()
	h.queueRepo.EXPECT().AdvanceSenderPoolPosition(gomock.Any(), "workspace-1", gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _, scope string, by int64) (int64, error) {
			h.advances = append(h.advances, advance{scope: scope, by: by})
			before := h.positions[scope]
			h.positions[scope] = before + by
			return before, nil
		}).AnyTimes()
	h.queueRepo.EXPECT().Enqueue(gomock.Any(), "workspace-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, entries []*domain.EmailQueueEntry) error {
			if h.enqueue != nil {
				return h.enqueue
			}
			h.entries = append(h.entries, entries...)
			return nil
		}).AnyTimes()
	// The rows and the moves are one transaction: all of it, or none, and a move applies only while
	// the pool is still where the batch read it
	h.queueRepo.EXPECT().EnqueueAdvancingSenderPools(gomock.Any(), "workspace-1", gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, entries []*domain.EmailQueueEntry, moves []domain.SenderPoolMove) error {
			if h.enqueue != nil {
				return h.enqueue
			}
			if h.beforeCommit != nil {
				h.beforeCommit()
			}
			for _, move := range moves {
				if h.positions[move.Scope] != move.From {
					return fmt.Errorf("%w: %s is no longer at %d", domain.ErrSenderPoolPositionMoved, move.Scope, move.From)
				}
			}
			for _, move := range moves {
				h.positions[move.Scope] += move.By
			}
			h.moves = append(h.moves, moves)
			h.entries = append(h.entries, entries...)
			return nil
		}).AnyTimes()
	return h
}

// newSender is a queue sender as a restarted process has it: nothing in memory but the database.
func (h *poolHarness) newSender() *queueMessageSender {
	broadcastRepo := mocks.NewMockBroadcastRepository(h.ctrl)
	broadcastRepo.EXPECT().GetBroadcast(gomock.Any(), "workspace-1", "broadcast-1").Return(h.broadcast, nil).AnyTimes()
	return NewQueueMessageSender(h.queueRepo, broadcastRepo, mocks.NewMockMessageHistoryRepository(h.ctrl), mocks.NewMockTemplateRepository(h.ctrl), nil, h.log, nil, "https://api.example.com").(*queueMessageSender)
}

func recipientsOf(prefix string, from, to int) []*domain.ContactWithList {
	recipients := make([]*domain.ContactWithList, 0, to-from)
	for i := from; i < to; i++ {
		recipients = append(recipients, &domain.ContactWithList{
			Contact: &domain.Contact{Email: fmt.Sprintf("%s%d@example.com", prefix, i)},
			ListID:  "list-1",
		})
	}
	return recipients
}

func (h *poolHarness) sendBatch(sender *queueMessageSender, recipients []*domain.ContactWithList, templateIDs ...string) (int, int, error) {
	held := map[string]*domain.Template{}
	for _, id := range templateIDs {
		held[id] = h.fixture.templates[id]
	}
	return sender.SendBatch(context.Background(), "workspace-1", "integration-1", "secret-key", "https://api.example.com", "", testTrackingPolicy(true), nil,
		"broadcast-1", recipients, held, h.fixture.provider, time.Now().Add(5*time.Minute), "", h.fixture.workspace)
}

// fromCounts counts the rows by the From address they were queued with.
func (h *poolHarness) fromCounts() map[string]int {
	counts := map[string]int{}
	for _, queued := range h.entries {
		counts[queued.Payload.FromAddress]++
	}
	return counts
}

// senderIDs lists the sender each row was queued with, in queue order.
func (h *poolHarness) senderIDs() []string {
	ids := make([]string, 0, len(h.entries))
	for _, queued := range h.entries {
		ids = append(ids, queued.Payload.SenderID)
	}
	return ids
}

const poolScope = "broadcast:broadcast-1:tpl-a"

// A broadcast whose variation has a pool queues each row through the integration that owns the
// sender the pool picked: its From, its rate limit, its lane.
func TestQueueSenderPool_RowsGoThroughTheIntegrationOfTheirSender(t *testing.T) {
	h := newPoolHarness(t, domain.BroadcastVariation{
		VariationName: "A", TemplateID: "tpl-a",
		SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-two", 40), entry("sender-second", 35), entry("sender-third", 25)),
	})

	sent, failed, err := h.sendBatch(h.newSender(), recipientsOf("user", 0, 100), "tpl-a")
	require.NoError(t, err)
	assert.Equal(t, 100, sent)
	assert.Equal(t, 0, failed)
	require.Len(t, h.entries, 100)

	byFrom := map[string]*domain.EmailQueueEntry{}
	for _, queued := range h.entries {
		byFrom[queued.Payload.FromAddress] = queued
	}
	require.Len(t, byFrom, 3)

	two := byFrom["two@example.com"]
	assert.Equal(t, "integration-1", two.IntegrationID, "the marketing integration owns sender-two")
	assert.Equal(t, "sender-two", two.Payload.SenderID, "the row records the sender the pool picked, which A's retry reads")
	assert.Equal(t, "sender-two", two.Payload.ResolvedSenderID)
	assert.Equal(t, 100, two.Payload.RateLimitPerMinute)

	second := byFrom["second@example.com"]
	assert.Equal(t, "integration-2", second.IntegrationID)
	assert.Equal(t, "sender-second", second.Payload.SenderID)
	assert.Equal(t, "sender-second", second.Payload.ResolvedSenderID)
	assert.Equal(t, 20, second.Payload.RateLimitPerMinute, "the rate limit of the integration that owns the sender")
	assert.Equal(t, "Second", second.Payload.FromName)

	third := byFrom["third@example.com"]
	assert.Equal(t, "integration-3", third.IntegrationID)
	assert.Equal(t, 30, third.Payload.RateLimitPerMinute)

	assert.Equal(t, map[string]int{"two@example.com": 40, "second@example.com": 35, "third@example.com": 25}, h.fromCounts())
}

func TestQueueSenderPool_Sequential(t *testing.T) {
	t.Run("a thousand sends split exactly by the weights, within one send at every point", func(t *testing.T) {
		h := newPoolHarness(t, domain.BroadcastVariation{
			VariationName: "A", TemplateID: "tpl-a",
			SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-two", 40), entry("sender-second", 60)),
		})
		sender := h.newSender()
		// Batches of 50, as the orchestrator sends them
		for from := 0; from < 1000; from += 50 {
			_, _, err := h.sendBatch(sender, recipientsOf("user", from, from+50), "tpl-a")
			require.NoError(t, err)
		}
		require.Len(t, h.entries, 1000)
		two := 0
		for i, queued := range h.entries {
			if queued.Payload.SenderID == "sender-two" {
				two++
			}
			assert.InDelta(t, float64(i+1)*40/100, float64(two), 1.0, "after %d sends", i+1)
		}
		assert.Equal(t, 400, two)
	})

	t.Run("thirty-three, thirty-three and thirty-four split exactly", func(t *testing.T) {
		h := newPoolHarness(t, domain.BroadcastVariation{
			VariationName: "A", TemplateID: "tpl-a",
			SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-two", 33), entry("sender-second", 33), entry("sender-third", 34)),
		})
		sender := h.newSender()
		counts := map[string]int{}
		weights := map[string]float64{"sender-two": 33, "sender-second": 33, "sender-third": 34}
		for from := 0; from < 1000; from += 100 {
			_, _, err := h.sendBatch(sender, recipientsOf("user", from, from+100), "tpl-a")
			require.NoError(t, err)
		}
		for i, queued := range h.entries {
			counts[queued.Payload.SenderID]++
			for senderID, weight := range weights {
				assert.InDelta(t, float64(i+1)*weight/100, float64(counts[senderID]), 1.0, "after %d sends, %s", i+1, senderID)
			}
		}
		assert.Equal(t, map[string]int{"two@example.com": 330, "second@example.com": 330, "third@example.com": 340}, h.fromCounts())
	})

	t.Run("the position is read once and stored once for a batch", func(t *testing.T) {
		h := newPoolHarness(t, domain.BroadcastVariation{
			VariationName: "A", TemplateID: "tpl-a",
			SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-two", 40), entry("sender-second", 60)),
		})
		_, _, err := h.sendBatch(h.newSender(), recipientsOf("user", 0, 80), "tpl-a")
		require.NoError(t, err)
		assert.Equal(t, 1, h.reads)
		assert.Empty(t, h.advances, "the batch's turns are stored with its rows, not one by one")
		assert.Equal(t, [][]domain.SenderPoolMove{{{Scope: poolScope, From: 0, By: 80}}}, h.moves)
		assert.Equal(t, map[string]int64{poolScope: 80}, h.positions)
	})

	t.Run("a restart carries on where the turns stopped, so the split is the one an uninterrupted send gives", func(t *testing.T) {
		pool := func() *domain.SenderPool {
			return poolOf(domain.SenderPoolModeSequential, entry("sender-two", 40), entry("sender-second", 35), entry("sender-third", 25))
		}
		uninterrupted := newPoolHarness(t, domain.BroadcastVariation{VariationName: "A", TemplateID: "tpl-a", SenderPool: pool()})
		_, _, err := uninterrupted.sendBatch(uninterrupted.newSender(), recipientsOf("user", 0, 333), "tpl-a")
		require.NoError(t, err)

		interrupted := newPoolHarness(t, domain.BroadcastVariation{VariationName: "A", TemplateID: "tpl-a", SenderPool: pool()})
		// Three processes, each new one knowing nothing but what the database kept
		for _, span := range [][2]int{{0, 37}, {37, 211}, {211, 333}} {
			_, _, err := interrupted.sendBatch(interrupted.newSender(), recipientsOf("user", span[0], span[1]), "tpl-a")
			require.NoError(t, err)
		}

		assert.Equal(t, uninterrupted.senderIDs(), interrupted.senderIDs())
		assert.Equal(t, int64(333), interrupted.positions[poolScope])
	})

	t.Run("a batch that failed to enqueue leaves the position, so the batch sent again takes the same turns", func(t *testing.T) {
		h := newPoolHarness(t, domain.BroadcastVariation{
			VariationName: "A", TemplateID: "tpl-a",
			SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-two", 40), entry("sender-second", 60)),
		})
		sender := h.newSender()
		recipients := recipientsOf("user", 0, 30)

		h.enqueue = errors.New("database is down")
		_, _, err := h.sendBatch(sender, recipients, "tpl-a")
		require.Error(t, err)
		assert.Empty(t, h.moves, "nothing was queued, so no turn was taken")
		assert.Equal(t, int64(0), h.positions[poolScope])

		h.enqueue = nil
		_, _, err = h.sendBatch(sender, recipients, "tpl-a")
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"two@example.com": 12, "second@example.com": 18}, h.fromCounts())
		assert.Equal(t, int64(30), h.positions[poolScope])
	})

	t.Run("the A/B variations each keep their own turns", func(t *testing.T) {
		h := newPoolHarness(t,
			domain.BroadcastVariation{VariationName: "A", TemplateID: "tpl-a", SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-two", 50), entry("sender-second", 50))},
			domain.BroadcastVariation{VariationName: "B", TemplateID: "tpl-b", SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-third", 20), entry("sender-three", 80))},
		)
		_, _, err := h.sendBatch(h.newSender(), recipientsOf("user", 0, 400), "tpl-a", "tpl-b")
		require.NoError(t, err)

		perTemplate := map[string]map[string]int{}
		for _, queued := range h.entries {
			if perTemplate[queued.TemplateID] == nil {
				perTemplate[queued.TemplateID] = map[string]int{}
			}
			perTemplate[queued.TemplateID][queued.Payload.SenderID]++
		}
		a, b := perTemplate["tpl-a"], perTemplate["tpl-b"]
		assert.InDelta(t, a["sender-two"], a["sender-second"], 1.0, "A splits evenly: %v", a)
		assert.InDelta(t, 0.2, float64(b["sender-third"])/float64(b["sender-third"]+b["sender-three"]), 0.01, "B splits 20 to 80: %v", b)
		assert.Equal(t, int64(a["sender-two"]+a["sender-second"]), h.positions["broadcast:broadcast-1:tpl-a"])
		assert.Equal(t, int64(b["sender-third"]+b["sender-three"]), h.positions["broadcast:broadcast-1:tpl-b"])
	})

	t.Run("the winner phase carries on the turns of the winning variation", func(t *testing.T) {
		h := newPoolHarness(t,
			domain.BroadcastVariation{VariationName: "A", TemplateID: "tpl-a", SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-two", 50), entry("sender-second", 50))},
			domain.BroadcastVariation{VariationName: "B", TemplateID: "tpl-b", SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-third", 50), entry("sender-three", 50))},
		)
		// The test phase sent 11 emails of variation B
		h.positions["broadcast:broadcast-1:tpl-b"] = 11
		winner := "tpl-b"
		h.broadcast.WinningTemplate = &winner

		_, _, err := h.sendBatch(h.newSender(), recipientsOf("user", 0, 100), "tpl-b")
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"third@example.com": 50, "three@example.com": 50}, h.fromCounts(), "only the winner's pool is used")
		assert.Equal(t, int64(111), h.positions["broadcast:broadcast-1:tpl-b"])
		assert.NotContains(t, h.positions, "broadcast:broadcast-1:tpl-a", "the loser's turns are not touched")
		// 11 is odd: the winner phase starts on the second sender of the pair
		assert.Equal(t, "three@example.com", h.entries[0].Payload.FromAddress)
	})

	t.Run("a position that cannot be read pauses the broadcast with nothing queued", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		fixture := newPoolFixture()
		queueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		broadcastRepo := mocks.NewMockBroadcastRepository(ctrl)
		broadcastRepo.EXPECT().GetBroadcast(gomock.Any(), "workspace-1", "broadcast-1").Return(&domain.Broadcast{
			ID: "broadcast-1", WorkspaceID: "workspace-1", UTMParameters: &domain.UTMParameters{},
			TestSettings: domain.BroadcastTestSettings{Variations: []domain.BroadcastVariation{{
				TemplateID: "tpl-a", SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-two", 40), entry("sender-second", 60)),
			}}},
		}, nil)
		// The read is tried again before the broadcast pauses, three tries in all
		queueRepo.EXPECT().GetSenderPoolPosition(gomock.Any(), "workspace-1", poolScope).Return(int64(0), errors.New("connection lost")).Times(3)
		// An Enqueue or an Advance here would be an unexpected call
		logger := pkgmocks.NewMockLogger(ctrl)
		logger.EXPECT().WithFields(gomock.Any()).Return(logger).AnyTimes()
		logger.EXPECT().Error(gomock.Any()).AnyTimes()
		logger.EXPECT().Warn(gomock.Any()).AnyTimes()
		sender := NewQueueMessageSender(queueRepo, broadcastRepo, mocks.NewMockMessageHistoryRepository(ctrl), mocks.NewMockTemplateRepository(ctrl), nil, logger, nil, "https://api.example.com").(*queueMessageSender)
		sender.positionRetryDelay = time.Millisecond

		sent, failed, err := sender.SendBatch(context.Background(), "workspace-1", "integration-1", "secret-key", "https://api.example.com", "", testTrackingPolicy(true), nil,
			"broadcast-1", recipientsOf("user", 0, 5), map[string]*domain.Template{"tpl-a": fixture.templates["tpl-a"]}, fixture.provider, time.Now().Add(5*time.Minute), "", fixture.workspace)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrBroadcastShouldPause)
		assert.ErrorIs(t, err, ErrSenderPoolPositionUnavailable)
		assert.Equal(t, 0, sent)
		assert.Equal(t, 0, failed, "failed recipients would be skipped for good")

		// The pause says what is wrong, not that a recipient feed failed
		reason, eventReason := pauseReasonFor(err)
		assert.Contains(t, reason, "Sender pool position unavailable")
		assert.NotContains(t, reason, "Recipient feed")
		assert.Equal(t, "sender_pool_position_unavailable", eventReason)
	})

	t.Run("a position that is read on a second try does not pause the broadcast", func(t *testing.T) {
		h := newPoolHarness(t, domain.BroadcastVariation{
			VariationName: "A", TemplateID: "tpl-a",
			SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-two", 40), entry("sender-second", 60)),
		})
		h.positions[poolScope] = 7
		h.readFailures = 2
		sender := h.newSender()
		sender.positionRetryDelay = time.Millisecond

		sent, _, err := h.sendBatch(sender, recipientsOf("user", 0, 10), "tpl-a")
		require.NoError(t, err)
		assert.Equal(t, 10, sent)
		assert.Equal(t, 3, h.reads, "two failed reads and the one that answered")
		assert.Equal(t, int64(17), h.positions[poolScope], "carried on from the position that was read")
	})

	t.Run("a read that is interrupted by the run's context stops waiting", func(t *testing.T) {
		h := newPoolHarness(t, domain.BroadcastVariation{
			VariationName: "A", TemplateID: "tpl-a",
			SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-two", 40), entry("sender-second", 60)),
		})
		h.readFailures = 3
		sender := h.newSender()
		sender.positionRetryDelay = time.Hour
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		held := map[string]*domain.Template{"tpl-a": h.fixture.templates["tpl-a"]}
		_, _, err := sender.SendBatch(ctx, "workspace-1", "integration-1", "secret-key", "https://api.example.com", "", testTrackingPolicy(true), nil,
			"broadcast-1", recipientsOf("user", 0, 3), held, h.fixture.provider, time.Now().Add(5*time.Minute), "", h.fixture.workspace)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrSenderPoolPositionUnavailable)
		assert.Equal(t, 1, h.reads, "it did not wait an hour for the next try")
	})

	t.Run("a recipient whose row cannot be built does not take a turn", func(t *testing.T) {
		h := newPoolHarness(t, domain.BroadcastVariation{
			VariationName: "A", TemplateID: "tpl-a",
			SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-two", 50), entry("sender-second", 50)),
		})
		// The recipients who read the template in a language whose translation has a subject that cannot
		// be rendered cannot be built a row
		broken := *h.fixture.templates["tpl-a"].Email
		broken.Subject = "{% unknown_tag %}"
		h.fixture.templates["tpl-a"].Translations = map[string]domain.TemplateTranslation{"xx": {Email: &broken}}

		recipients := recipientsOf("good", 0, 20)
		for i := range recipients {
			if i%3 == 1 {
				recipients[i].Contact.Language = &domain.NullableString{String: "xx"}
			}
		}
		sent, failed, err := h.sendBatch(h.newSender(), recipients, "tpl-a")
		require.NoError(t, err)
		require.Greater(t, failed, 0, "the fixture does fail some rows")
		assert.Equal(t, len(recipients), sent+failed)
		assert.Equal(t, sent, len(h.entries))

		// The rows that were queued took consecutive turns from 0, so they alternate perfectly, and the
		// position moved by the rows queued and not by the recipients
		for i, queued := range h.entries {
			want := "sender-two"
			if i%2 == 1 {
				want = "sender-second"
			}
			assert.Equal(t, want, queued.Payload.SenderID, "row %d", i)
		}
		assert.Equal(t, [][]domain.SenderPoolMove{{{Scope: poolScope, From: 0, By: int64(sent)}}}, h.moves)
		assert.Equal(t, int64(sent), h.positions[poolScope])
	})

	t.Run("another writer taking turns while the batch is built is not overlapped: the batch is refused whole and built again", func(t *testing.T) {
		h := newPoolHarness(t, domain.BroadcastVariation{
			VariationName: "A", TemplateID: "tpl-a",
			SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-two", 50), entry("sender-second", 50)),
		})
		sender := h.newSender()
		recipients := recipientsOf("user", 0, 10)

		// Three turns are taken from the same pool, by someone else, after the batch read its position
		h.beforeCommit = func() {
			h.positions[poolScope] += 3
			h.beforeCommit = nil
		}
		_, _, err := h.sendBatch(sender, recipients, "tpl-a")
		require.Error(t, err)
		assert.ErrorIs(t, err, domain.ErrSenderPoolPositionMoved)
		var broadcastErr *BroadcastError
		require.ErrorAs(t, err, &broadcastErr)
		assert.True(t, broadcastErr.Retryable, "the run is retried, which builds the batch again")
		assert.Empty(t, h.entries, "nothing of the refused batch was queued")
		assert.Equal(t, int64(3), h.positions[poolScope], "the other writer's turns are the only ones taken")

		// Built again, it starts after the other writer's turns: no turn is taken twice
		_, _, err = h.sendBatch(sender, recipients, "tpl-a")
		require.NoError(t, err)
		assert.Equal(t, [][]domain.SenderPoolMove{{{Scope: poolScope, From: 3, By: 10}}}, h.moves)
		assert.Equal(t, int64(13), h.positions[poolScope])
		assert.Equal(t, "sender-second", h.entries[0].Payload.SenderID, "turn 3 is the second sender's")
	})
}

func TestQueueSenderPool_Random(t *testing.T) {
	h := newPoolHarness(t, domain.BroadcastVariation{
		VariationName: "A", TemplateID: "tpl-a",
		SenderPool: poolOf(domain.SenderPoolModeRandom, entry("sender-two", 40), entry("sender-second", 60)),
	})
	sender := h.newSender()
	sender.randIntn = rand.New(rand.NewSource(2024)).Intn

	const recipients = 5000
	for from := 0; from < recipients; from += 500 {
		_, _, err := h.sendBatch(sender, recipientsOf("user", from, from+500), "tpl-a")
		require.NoError(t, err)
	}
	counts := h.fromCounts()
	assert.InDelta(t, 0.40, float64(counts["two@example.com"])/recipients, 0.02)
	assert.InDelta(t, 0.60, float64(counts["second@example.com"])/recipients, 0.02)
	assert.Zero(t, h.stateCalls(), "a random pool keeps no position")
	assert.Empty(t, h.positions)
}

func TestQueueSenderPool_Sticky(t *testing.T) {
	pool := func(first, second int) *domain.SenderPool {
		return poolOf(domain.SenderPoolModeSticky, entry("sender-two", first), entry("sender-second", second))
	}
	senderOf := func(h *poolHarness) map[string]string {
		bySender := map[string]string{}
		for _, queued := range h.entries {
			bySender[queued.ContactEmail] = queued.Payload.SenderID
		}
		return bySender
	}

	first := newPoolHarness(t, domain.BroadcastVariation{VariationName: "A", TemplateID: "tpl-a", SenderPool: pool(40, 60)})
	_, _, err := first.sendBatch(first.newSender(), recipientsOf("player", 0, 1000), "tpl-a")
	require.NoError(t, err)
	chosen := senderOf(first)
	require.Len(t, chosen, 1000)

	t.Run("the same players get the same senders another time, in another order and another process", func(t *testing.T) {
		again := newPoolHarness(t, domain.BroadcastVariation{VariationName: "A", TemplateID: "tpl-a", SenderPool: pool(40, 60)})
		reversed := recipientsOf("player", 0, 1000)
		for i, j := 0, len(reversed)-1; i < j; i, j = i+1, j-1 {
			reversed[i], reversed[j] = reversed[j], reversed[i]
		}
		_, _, err := again.sendBatch(again.newSender(), reversed, "tpl-a")
		require.NoError(t, err)
		assert.Equal(t, chosen, senderOf(again))
	})

	t.Run("it also follows the player to another email that uses the same pool", func(t *testing.T) {
		other := newPoolHarness(t, domain.BroadcastVariation{VariationName: "A", TemplateID: "tpl-b", SenderPool: pool(40, 60)})
		_, _, err := other.sendBatch(other.newSender(), recipientsOf("player", 0, 1000), "tpl-b")
		require.NoError(t, err)
		assert.Equal(t, chosen, senderOf(other))
	})

	t.Run("a change of weights moves only the players between the old and the new boundary", func(t *testing.T) {
		changed := newPoolHarness(t, domain.BroadcastVariation{VariationName: "A", TemplateID: "tpl-a", SenderPool: pool(50, 50)})
		_, _, err := changed.sendBatch(changed.newSender(), recipientsOf("player", 0, 1000), "tpl-a")
		require.NoError(t, err)
		now := senderOf(changed)

		moved := 0
		for email, was := range chosen {
			if now[email] != was {
				moved++
				assert.Equal(t, "sender-second", was, "players only leave the sender that lost weight")
				assert.Equal(t, "sender-two", now[email])
			}
		}
		assert.InDelta(t, 0.10, float64(moved)/1000, 0.03, "ten percent of the players, not more")
	})

	t.Run("the split follows the weights and no position is kept", func(t *testing.T) {
		counts := first.fromCounts()
		assert.InDelta(t, 0.40, float64(counts["two@example.com"])/1000, 0.045)
		assert.Zero(t, first.stateCalls())
	})

	t.Run("a player's address is matched whatever its case", func(t *testing.T) {
		upper := newPoolHarness(t, domain.BroadcastVariation{VariationName: "A", TemplateID: "tpl-a", SenderPool: pool(40, 60)})
		_, _, err := upper.sendBatch(upper.newSender(), recipientsOf("PLAYER", 0, 200), "tpl-a")
		require.NoError(t, err)
		for _, queued := range upper.entries {
			lower := "player" + queued.ContactEmail[len("PLAYER"):]
			assert.Equal(t, chosen[lower], queued.Payload.SenderID, queued.ContactEmail)
		}
	})
}

func TestQueueSenderPool_SendersThatCannotSend(t *testing.T) {
	t.Run("a sender that vanished is skipped, the weights of the others are renormalised and it is said once", func(t *testing.T) {
		h := newPoolHarness(t, domain.BroadcastVariation{
			VariationName: "A", TemplateID: "tpl-a",
			SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-two", 33), entry("sender-gone", 33), entry("sender-second", 34)),
		})
		sender := h.newSender()
		for from := 0; from < 300; from += 100 {
			_, _, err := h.sendBatch(sender, recipientsOf("user", from, from+100), "tpl-a")
			require.NoError(t, err)
		}
		counts := h.fromCounts()
		assert.Equal(t, map[string]int{"two@example.com": 148, "second@example.com": 152}, counts, "the two that remain share the volume in the ratio 33 to 34")

		var skipped []loggedWarning
		for _, warning := range h.log.recorded() {
			if warning.fields["sender_id"] == "sender-gone" {
				skipped = append(skipped, warning)
			}
		}
		require.Len(t, skipped, 1, "once for the broadcast, not once per batch or recipient")
		assert.Contains(t, skipped[0].message, "skipping it")
		assert.Equal(t, "broadcast-1", skipped[0].fields["broadcast_id"])
		assert.Equal(t, "tpl-a", skipped[0].fields["template_id"])
	})

	t.Run("a sender only an integration too transactional for marketing owns is skipped too", func(t *testing.T) {
		h := newPoolHarness(t, domain.BroadcastVariation{
			VariationName: "A", TemplateID: "tpl-a",
			SenderPool: poolOf(domain.SenderPoolModeRandom, entry("sender-mailjet", 50), entry("sender-second", 50)),
		})
		_, _, err := h.sendBatch(h.newSender(), recipientsOf("user", 0, 50), "tpl-a")
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"second@example.com": 50}, h.fromCounts())
	})

	t.Run("a sticky pool moves only the players of the sender that is gone", func(t *testing.T) {
		pool := func() *domain.SenderPool {
			return poolOf(domain.SenderPoolModeSticky, entry("sender-two", 20), entry("sender-gone", 30), entry("sender-second", 50))
		}
		withIt := newPoolHarness(t, domain.BroadcastVariation{VariationName: "A", TemplateID: "tpl-a", SenderPool: pool()})
		// Everyone's sender before the loss: the same pool where sender-gone still exists in the workspace
		withIt.fixture.workspace.Integrations = append(withIt.fixture.workspace.Integrations, domain.Integration{
			ID: "integration-gone", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
				Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 10,
				Senders: []domain.EmailSender{{ID: "sender-gone", Email: "gone@example.com", Name: "Gone", IsDefault: true}},
			},
		})
		_, _, err := withIt.sendBatch(withIt.newSender(), recipientsOf("player", 0, 800), "tpl-a")
		require.NoError(t, err)

		without := newPoolHarness(t, domain.BroadcastVariation{VariationName: "A", TemplateID: "tpl-a", SenderPool: pool()})
		_, _, err = without.sendBatch(without.newSender(), recipientsOf("player", 0, 800), "tpl-a")
		require.NoError(t, err)

		was := map[string]string{}
		for _, queued := range withIt.entries {
			was[queued.ContactEmail] = queued.Payload.SenderID
		}
		sawGone := false
		for _, queued := range without.entries {
			assert.NotEqual(t, "sender-gone", queued.Payload.SenderID)
			if was[queued.ContactEmail] == "sender-gone" {
				sawGone = true
			} else {
				assert.Equal(t, was[queued.ContactEmail], queued.Payload.SenderID, "a player of a sender that is still there stays with it")
			}
		}
		assert.True(t, sawGone, "the fixture does put players on the sender that is then lost")
	})

	t.Run("with no sender left the broadcast pauses and queues nothing, not from the template's sender and not from the override the pool replaced, and it is said once", func(t *testing.T) {
		h := newPoolHarness(t, domain.BroadcastVariation{
			VariationName: "A", TemplateID: "tpl-a", SenderID: "sender-three",
			SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-gone", 50), entry("sender-mailjet", 50)),
		})
		sender := h.newSender()
		for _, span := range [][2]int{{0, 20}, {20, 40}} {
			sent, failed, err := h.sendBatch(sender, recipientsOf("user", span[0], span[1]), "tpl-a")
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrBroadcastShouldPause)
			assert.Zero(t, sent)
			assert.Zero(t, failed, "a recipient counted as failed is skipped for good: the batch is built again when the broadcast is resumed")
		}

		assert.Empty(t, h.entries, "nothing was queued: not from the template's sender (default@example.com), not from the override the pool replaced (sender-three)")
		assert.Zero(t, h.stateCalls(), "no turn was taken from a pool that cannot send")

		empty := 0
		for _, warning := range h.log.recorded() {
			if warning.message == "No sender of the sender pool can send marketing email, pausing the broadcast: it does not send with the template's sender" {
				empty++
			}
		}
		assert.Equal(t, 1, empty)
	})

	t.Run("with no sender left and no override the broadcast pauses too, whatever the mode", func(t *testing.T) {
		for _, mode := range []domain.SenderPoolMode{domain.SenderPoolModeRandom, domain.SenderPoolModeSequential, domain.SenderPoolModeSticky} {
			h := newPoolHarness(t, domain.BroadcastVariation{
				VariationName: "A", TemplateID: "tpl-a",
				SenderPool: poolOf(mode, entry("sender-gone", 50), entry("sender-gone-too", 50)),
			})
			sent, failed, err := h.sendBatch(h.newSender(), recipientsOf("user", 0, 10), "tpl-a")
			require.Error(t, err, string(mode))
			assert.ErrorIs(t, err, ErrBroadcastShouldPause, string(mode))
			assert.Zero(t, sent+failed, string(mode))
			assert.Empty(t, h.entries, string(mode))
		}
	})

	t.Run("a sender of the pool is back: the batch built again, as a resume does, sends through the pool", func(t *testing.T) {
		h := newPoolHarness(t, domain.BroadcastVariation{
			VariationName: "A", TemplateID: "tpl-a",
			SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-gone", 50), entry("sender-mailjet", 50)),
		})
		sender := h.newSender()
		recipients := recipientsOf("user", 0, 20)
		_, _, err := h.sendBatch(sender, recipients, "tpl-a")
		require.ErrorIs(t, err, ErrBroadcastShouldPause)
		require.Empty(t, h.entries)

		h.fixture.workspace.Integrations = append(h.fixture.workspace.Integrations, domain.Integration{
			ID: "integration-gone", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
				Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 10,
				Senders: []domain.EmailSender{{ID: "sender-gone", Email: "gone@example.com", Name: "Gone", IsDefault: true}},
			},
		})
		sent, failed, err := h.sendBatch(sender, recipients, "tpl-a")
		require.NoError(t, err)
		assert.Equal(t, 20, sent)
		assert.Zero(t, failed)
		assert.Equal(t, map[string]int{"gone@example.com": 20}, h.fromCounts(), "through the one sender of the pool that can send, never the template's sender")
	})

	t.Run("a variation whose pool is dead pauses the broadcast when a recipient draws it, and only then", func(t *testing.T) {
		variations := []domain.BroadcastVariation{
			{VariationName: "A", TemplateID: "tpl-a", SenderPool: poolOf(domain.SenderPoolModeRandom, entry("sender-gone", 50), entry("sender-gone-too", 50))},
			{VariationName: "B", TemplateID: "tpl-b", SenderID: "sender-two"},
		}
		// Once a winner is chosen every recipient gets it, whichever other templates are held: a dead pool
		// of the loser is no reason to stop it
		onlyB := newPoolHarness(t, variations...)
		winner := "tpl-b"
		onlyB.broadcast.WinningTemplate = &winner
		sent, _, err := onlyB.sendBatch(onlyB.newSender(), recipientsOf("user", 0, 30), "tpl-a", "tpl-b")
		require.NoError(t, err)
		assert.Equal(t, 30, sent)
		assert.Equal(t, map[string]int{"two@example.com": 30}, onlyB.fromCounts())

		// The test phase draws among both, so a hundred recipients meet the dead pool, and nothing of the batch is queued
		both := newPoolHarness(t, variations...)
		sent, failed, err := both.sendBatch(both.newSender(), recipientsOf("user", 0, 100), "tpl-a", "tpl-b")
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrBroadcastShouldPause)
		assert.Zero(t, sent+failed)
		assert.Empty(t, both.entries, "the recipients drawn before the dead pool are not queued either: the batch is built again whole on resume")
	})

	t.Run("one sender left sends everything and takes no turns", func(t *testing.T) {
		h := newPoolHarness(t, domain.BroadcastVariation{
			VariationName: "A", TemplateID: "tpl-a",
			SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-gone", 70), entry("sender-third", 30)),
		})
		_, _, err := h.sendBatch(h.newSender(), recipientsOf("user", 0, 25), "tpl-a")
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"third@example.com": 25}, h.fromCounts())
		assert.Zero(t, h.stateCalls())
	})
}

func TestQueueSenderPool_PrecedenceAndNoPool(t *testing.T) {
	t.Run("the pool takes precedence over the variation's sender override", func(t *testing.T) {
		h := newPoolHarness(t, domain.BroadcastVariation{
			VariationName: "A", TemplateID: "tpl-a", SenderID: "sender-three",
			SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-two", 50), entry("sender-second", 50)),
		})
		_, _, err := h.sendBatch(h.newSender(), recipientsOf("user", 0, 40), "tpl-a")
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"two@example.com": 20, "second@example.com": 20}, h.fromCounts())
	})

	t.Run("a variation without a pool sends exactly as before and touches no position", func(t *testing.T) {
		h := newPoolHarness(t,
			domain.BroadcastVariation{VariationName: "A", TemplateID: "tpl-a", SenderID: "sender-three"},
			domain.BroadcastVariation{VariationName: "B", TemplateID: "tpl-b"},
		)
		_, _, err := h.sendBatch(h.newSender(), recipientsOf("user", 0, 60), "tpl-a", "tpl-b")
		require.NoError(t, err)
		for _, queued := range h.entries {
			switch queued.TemplateID {
			case "tpl-a":
				assert.Equal(t, "three@example.com", queued.Payload.FromAddress)
				assert.Equal(t, "sender-three", queued.Payload.SenderID)
			case "tpl-b":
				assert.Equal(t, "default@example.com", queued.Payload.FromAddress, "the template's sender")
				assert.Equal(t, "", queued.Payload.SenderID)
			}
			assert.Equal(t, "integration-1", queued.IntegrationID)
		}
		assert.Zero(t, h.stateCalls())
		assert.Empty(t, h.positions)
	})

	t.Run("one variation with a pool leaves the other as it was", func(t *testing.T) {
		h := newPoolHarness(t,
			domain.BroadcastVariation{VariationName: "A", TemplateID: "tpl-a", SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-second", 50), entry("sender-third", 50))},
			domain.BroadcastVariation{VariationName: "B", TemplateID: "tpl-b", SenderID: "sender-two"},
		)
		_, _, err := h.sendBatch(h.newSender(), recipientsOf("user", 0, 200), "tpl-a", "tpl-b")
		require.NoError(t, err)
		for _, queued := range h.entries {
			if queued.TemplateID == "tpl-b" {
				assert.Equal(t, "two@example.com", queued.Payload.FromAddress)
			} else {
				assert.Contains(t, []string{"second@example.com", "third@example.com"}, queued.Payload.FromAddress)
			}
		}
		assert.NotContains(t, h.positions, "broadcast:broadcast-1:tpl-b")
	})
}

func TestQueueSenderPool_SendToRecipient(t *testing.T) {
	newSingle := func(t *testing.T) (*poolHarness, *queueMessageSender, func(i int) error) {
		h := newPoolHarness(t, domain.BroadcastVariation{
			VariationName: "A", TemplateID: "tpl-a",
			SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-second", 50), entry("sender-third", 50)),
		})
		sender := h.newSender()
		return h, sender, func(i int) error {
			return sender.SendToRecipient(context.Background(), "workspace-1", "integration-1", "", "https://api.test.com",
				testTrackingDecision(true), nil, h.broadcast, fmt.Sprintf("msg-%d", i), fmt.Sprintf("user%d@example.com", i), h.fixture.templates["tpl-a"],
				map[string]interface{}{}, h.fixture.provider, time.Now().Add(5*time.Minute), "", "", h.fixture.workspace)
		}
	}

	t.Run("each email's turn is stored in the transaction that queues it", func(t *testing.T) {
		h, _, send := newSingle(t)

		for i := 0; i < 6; i++ {
			require.NoError(t, send(i))
		}
		assert.Equal(t, map[string]int{"second@example.com": 3, "third@example.com": 3}, h.fromCounts())
		assert.Empty(t, h.advances, "no turn is taken ahead of its email")
		require.Len(t, h.moves, 6)
		for i, moved := range h.moves {
			assert.Equal(t, []domain.SenderPoolMove{{Scope: poolScope, From: int64(i), By: 1}}, moved)
		}
		assert.Equal(t, int64(6), h.positions[poolScope])
	})

	t.Run("an email that cannot be built takes no turn", func(t *testing.T) {
		h, _, send := newSingle(t)
		broken := *h.fixture.templates["tpl-a"].Email
		broken.Subject = "{% unknown_tag %}"
		h.fixture.templates["tpl-a"].Translations = map[string]domain.TemplateTranslation{"xx": {Email: &broken}}
		sender := h.newSender()

		err := sender.SendToRecipient(context.Background(), "workspace-1", "integration-1", "", "https://api.test.com",
			testTrackingDecision(true), nil, h.broadcast, "msg-bad", "bad@example.com", h.fixture.templates["tpl-a"],
			map[string]interface{}{}, h.fixture.provider, time.Now().Add(5*time.Minute), "xx", "", h.fixture.workspace)
		require.Error(t, err)
		assert.Empty(t, h.entries)
		assert.Empty(t, h.moves)
		assert.Equal(t, int64(0), h.positions[poolScope], "the turn was never taken")

		require.NoError(t, send(0))
		assert.Equal(t, "second@example.com", h.entries[0].Payload.FromAddress, "the next email takes turn 0")
	})

	t.Run("an email that cannot be queued takes no turn", func(t *testing.T) {
		h, _, send := newSingle(t)
		h.enqueue = errors.New("database is down")

		err := send(0)
		require.Error(t, err)
		var broadcastErr *BroadcastError
		require.ErrorAs(t, err, &broadcastErr)
		assert.True(t, broadcastErr.Retryable)
		assert.Equal(t, int64(0), h.positions[poolScope])
		assert.Empty(t, h.moves)

		h.enqueue = nil
		require.NoError(t, send(0))
		assert.Equal(t, int64(1), h.positions[poolScope])
	})

	t.Run("another writer taking a turn in between: the email is built again from the pool's new position", func(t *testing.T) {
		h, _, send := newSingle(t)
		h.beforeCommit = func() {
			h.positions[poolScope] += 2
			h.beforeCommit = nil
		}

		require.NoError(t, send(0))
		require.Len(t, h.entries, 1)
		assert.Equal(t, "second@example.com", h.entries[0].Payload.FromAddress, "turn 2, after the other writer's turns 0 and 1")
		assert.Equal(t, [][]domain.SenderPoolMove{{{Scope: poolScope, From: 2, By: 1}}}, h.moves)
		assert.Equal(t, int64(3), h.positions[poolScope])
		assert.Equal(t, 2, h.reads, "the position was read again")
	})

	t.Run("a pool that keeps moving gives up after three tries, with nothing queued", func(t *testing.T) {
		h, _, send := newSingle(t)
		h.beforeCommit = func() { h.positions[poolScope]++ }

		err := send(0)
		require.Error(t, err)
		assert.ErrorIs(t, err, domain.ErrSenderPoolPositionMoved)
		var broadcastErr *BroadcastError
		require.ErrorAs(t, err, &broadcastErr)
		assert.True(t, broadcastErr.Retryable)
		assert.Empty(t, h.entries)
		assert.Equal(t, 3, h.reads)
	})

	t.Run("a pool with nobody to send pauses the send and queues nothing", func(t *testing.T) {
		h := newPoolHarness(t, domain.BroadcastVariation{
			VariationName: "A", TemplateID: "tpl-a", SenderID: "sender-three",
			SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-gone", 50), entry("sender-mailjet", 50)),
		})
		err := h.newSender().SendToRecipient(context.Background(), "workspace-1", "integration-1", "", "https://api.test.com",
			testTrackingDecision(true), nil, h.broadcast, "msg-0", "user0@example.com", h.fixture.templates["tpl-a"],
			map[string]interface{}{}, h.fixture.provider, time.Now().Add(5*time.Minute), "", "", h.fixture.workspace)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrBroadcastShouldPause)
		assert.Empty(t, h.entries, "not from the template's sender, not from the override the pool replaced")
		assert.Zero(t, h.stateCalls())
	})

	t.Run("an email of a variation without a pool is queued as before, with no turn", func(t *testing.T) {
		h := newPoolHarness(t, domain.BroadcastVariation{VariationName: "A", TemplateID: "tpl-a", SenderID: "sender-three"})
		sender := h.newSender()

		require.NoError(t, sender.SendToRecipient(context.Background(), "workspace-1", "integration-1", "", "https://api.test.com",
			testTrackingDecision(true), nil, h.broadcast, "msg-0", "user0@example.com", h.fixture.templates["tpl-a"],
			map[string]interface{}{}, h.fixture.provider, time.Now().Add(5*time.Minute), "", "", h.fixture.workspace))
		assert.Equal(t, map[string]int{"three@example.com": 1}, h.fromCounts())
		assert.Zero(t, h.stateCalls())
	})
}

func TestCheckVariationSenders_WithAPool(t *testing.T) {
	fixture := newPoolFixture()
	check := func(variation domain.BroadcastVariation) error {
		return checkVariationSenders(&domain.Broadcast{TestSettings: domain.BroadcastTestSettings{Variations: []domain.BroadcastVariation{variation}}}, fixture.provider, "integration-1", fixture.workspace)
	}
	livePool := poolOf(domain.SenderPoolModeSequential, entry("sender-second", 50), entry("sender-gone", 50))
	deadPool := poolOf(domain.SenderPoolModeSequential, entry("sender-gone", 50), entry("sender-mailjet", 50))

	t.Run("a pool with a sender that can send is not stopped by a sender override the pool replaced", func(t *testing.T) {
		assert.NoError(t, check(domain.BroadcastVariation{TemplateID: "tpl-a", SenderID: "sender-removed-long-ago", SenderPool: livePool}))
	})
	t.Run("a pool sender that is gone does not pause the broadcast: it is skipped at send", func(t *testing.T) {
		assert.NoError(t, check(domain.BroadcastVariation{TemplateID: "tpl-a", SenderPool: livePool}))
	})
	t.Run("a pool with no sender that can send is not stopped here either: the batch pauses at the first recipient that draws it, and the override is not looked at", func(t *testing.T) {
		assert.NoError(t, check(domain.BroadcastVariation{TemplateID: "tpl-a", SenderID: "sender-removed-long-ago", SenderPool: deadPool}))
		assert.NoError(t, check(domain.BroadcastVariation{TemplateID: "tpl-a", SenderPool: deadPool}))
	})
	t.Run("without a pool the override is checked as before", func(t *testing.T) {
		assert.Error(t, check(domain.BroadcastVariation{TemplateID: "tpl-a", SenderID: "sender-removed-long-ago"}))
	})
}
