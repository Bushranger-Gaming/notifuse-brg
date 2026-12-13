package broadcast

import (
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// recordingShadow is the comparison of the send decision as the broadcast's pool sees it: whether it is on, and what it was told.
type recordingShadow struct {
	failed  int
	mu      sync.Mutex
	on      bool
	enabled int
	asks    []domain.PoolSenderAsk
}

func (r *recordingShadow) Enabled(string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enabled++
	return r.on
}

func (r *recordingShadow) PoolSenderAsked(_ string, ask domain.PoolSenderAsk) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asks = append(r.asks, ask)
}

func (r *recordingShadow) PoolFailed(string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failed++
}

func (r *recordingShadow) byDomain() map[string]domain.PoolSenderAsk {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]domain.PoolSenderAsk{}
	for _, ask := range r.asks {
		out[ask.SenderDomain] = ask
	}
	return out
}

func TestQueueSenderPool_TellsTheComparisonWhatItFound(t *testing.T) {
	pool := func() *domain.SenderPool {
		return poolOf(domain.SenderPoolModeSequential, entry("sender-two", 40), entry("sender-second", 30), entry("sender-third", 30))
	}

	t.Run("free, held and off are told, with only the checks the broadcast's pool makes", func(t *testing.T) {
		h := heldDomainsHarness(t, pool())
		sender := senderWithRecords(h, []domain.SenderDomain{heldByAPerson("bird.example", "Bird refusing logins")}, nil)
		shadow := &recordingShadow{on: true}
		sender.sendDecisionShadow = shadow

		_, _, err := h.sendBatch(sender, recipientsOf("user", 0, 5), "tpl-a")
		require.NoError(t, err)

		asks := shadow.byDomain()
		require.Contains(t, asks, "live.example")
		require.Contains(t, asks, "bird.example")
		assert.True(t, asks["live.example"].Free)
		assert.False(t, asks["bird.example"].Free)
		assert.Equal(t, domain.SendCodeDomainHeld, asks["bird.example"].OldCode)
		for _, ask := range asks {
			assert.Equal(t, domain.SendPoolBroadcast, ask.Pool)
			assert.Equal(t, []domain.SendCode{domain.SendCodeIntegrationOff, domain.SendCodeDomainHeld}, ask.Checked, "the day is no check of the broadcast's pool")
			assert.True(t, ask.RecordsRead)
		}
	})

	t.Run("a read of the records that failed is told, and the pool goes on as before", func(t *testing.T) {
		h := heldDomainsHarness(t, pool())
		sender := senderWithRecords(h, nil, errors.New("the records are away"))
		shadow := &recordingShadow{on: true}
		sender.sendDecisionShadow = shadow

		sent, _, err := h.sendBatch(sender, recipientsOf("user", 0, 5), "tpl-a")
		require.NoError(t, err)
		assert.Equal(t, 5, sent, "the pool picks as it did before the state existed")
		for _, ask := range shadow.byDomain() {
			assert.False(t, ask.RecordsRead)
			assert.True(t, ask.Free)
		}
		require.NotEmpty(t, shadow.byDomain())
	})

	t.Run("with the rule off nothing is asked beyond whether it is on", func(t *testing.T) {
		h := heldDomainsHarness(t, pool())
		sender := senderWithRecords(h, []domain.SenderDomain{heldByAPerson("bird.example", "x")}, nil)
		shadow := &recordingShadow{on: false}
		sender.sendDecisionShadow = shadow

		sent, _, err := h.sendBatch(sender, recipientsOf("user", 0, 5), "tpl-a")
		require.NoError(t, err)
		assert.Equal(t, 5, sent)
		assert.Positive(t, shadow.enabled)
		assert.Empty(t, shadow.asks)
	})

	t.Run("a pool with no comparison wired does what it did", func(t *testing.T) {
		h := heldDomainsHarness(t, pool())
		sender := senderWithRecords(h, []domain.SenderDomain{heldByAPerson("bird.example", "x")}, nil)
		sent, _, err := h.sendBatch(sender, recipientsOf("user", 0, 5), "tpl-a")
		require.NoError(t, err)
		assert.Equal(t, 5, sent)
	})
}

func TestFactory_GivesTheQueueSenderTheComparison(t *testing.T) {
	shadow := &recordingShadow{}
	factory := &Factory{useQueueSender: true}
	factory.SetSendDecisionShadow(shadow)
	assert.Same(t, shadow, factory.sendDecisionShadow)
}
