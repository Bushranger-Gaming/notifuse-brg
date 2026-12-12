package broadcast

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// The integration's on/off switch, through a broadcast's sender pools: the senders of a
// switched-off integration are left out of the pick and the others share their volume, as a
// held domain's are; a pool whose every sender is held back — by a held domain or a
// switched-off integration — still queues its rows, which wait in the queue.

// switchHarness is a pool harness whose integration-2 (owner of sender-second) is
// switched on or off as the test asks.
func switchHarness(t *testing.T, pool *domain.SenderPool, secondEnabled bool) *poolHarness {
	t.Helper()
	h := heldDomainsHarness(t, pool)
	enabled := secondEnabled
	h.fixture.workspace.Integrations[1].Enabled = &enabled
	return h
}

func TestQueueSenderPool_IntegrationSwitchedOff(t *testing.T) {
	t.Run("a switched-off integration's senders are skipped and the others share the volume", func(t *testing.T) {
		h := switchHarness(t, poolOf(domain.SenderPoolModeSequential,
			entry("sender-two", 40), entry("sender-second", 30), entry("sender-third", 30)), false)

		sent, failed, err := h.sendBatch(h.newSender(), recipientsOf("user", 0, 140), "tpl-a")

		require.NoError(t, err)
		assert.Equal(t, 140, sent)
		assert.Equal(t, 0, failed)
		// sender-second sits on the switched-off integration-2; the other two share 140 by
		// their weights, 40:30.
		assert.Equal(t, map[string]int{"two@live.example": 80, "third@bird.example": 60}, h.fromCounts(),
			"the switched-off integration's sender took no row, and the template's sender was not used either")

		var said []string
		for _, warning := range h.log.recorded() {
			if warning.fields["sender_id"] == "sender-second" {
				said = append(said, warning.message)
			}
		}
		require.Len(t, said, 1, "the skipped sender is said once")
		assert.Contains(t, said[0], "switched-off integration")
	})

	t.Run("a pool with every sender on switched-off integrations still queues its rows, which wait", func(t *testing.T) {
		// sender-second on integration-2 and sender-third on integration-3, both off.
		h := switchHarness(t, poolOf(domain.SenderPoolModeSequential,
			entry("sender-second", 50), entry("sender-third", 50)), false)
		off := false
		h.fixture.workspace.Integrations[2].Enabled = &off

		sent, failed, err := h.sendBatch(h.newSender(), recipientsOf("user", 0, 20), "tpl-a")

		require.NoError(t, err, "a switched-off integration never fails or pauses the broadcast")
		assert.Equal(t, 20, sent)
		assert.Equal(t, 0, failed)
		assert.Equal(t, map[string]int{"second@bird.example": 10, "third@bird.example": 10}, h.fromCounts(),
			"queued as ever through the pool's own senders: the worker gives their integrations no lane, and the template's sender, which can sit on a switched-off integration itself, is not used")
		for _, queued := range h.entries {
			assert.Equal(t, domain.EmailQueueStatusPending, queued.Status)
		}
	})

	t.Run("an integration switched back on is picked again by the next batch", func(t *testing.T) {
		h := switchHarness(t, poolOf(domain.SenderPoolModeSequential,
			entry("sender-two", 50), entry("sender-second", 50)), false)
		_, _, err := h.sendBatch(h.newSender(), recipientsOf("a", 0, 10), "tpl-a")
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"two@live.example": 10}, h.fromCounts())

		*h.fixture.workspace.Integrations[1].Enabled = true
		_, _, err = h.sendBatch(h.newSender(), recipientsOf("b", 0, 10), "tpl-a")
		require.NoError(t, err)
		assert.Equal(t, 5, h.fromCounts()["second@bird.example"], "the switched-on integration's sender takes its turns again")
	})
}
