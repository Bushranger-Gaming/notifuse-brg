package broadcast

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// A broadcast whose variation has a sender pool that nobody can send through pauses, with a reason of
// its own, and the pause is the one a variation sender that was deleted already has: it never sends
// with the template's sender or the default sender of the integration.

func TestSenderPoolNoneCanSend_PauseSaysWhy(t *testing.T) {
	h := newPoolHarness(t, domain.BroadcastVariation{
		VariationName: "A", TemplateID: "tpl-a",
		SenderPool: poolOf(domain.SenderPoolModeRandom, entry("sender-gone", 50), entry("sender-mailjet", 50)),
	})
	sent, failed, err := h.sendBatch(h.newSender(), recipientsOf("user", 0, 5), "tpl-a")
	require.Error(t, err)
	assert.Zero(t, sent+failed)
	assert.ErrorIs(t, err, ErrBroadcastShouldPause)
	assert.ErrorIs(t, err, ErrSenderPoolNoneCanSend)
	assert.NotErrorIs(t, err, ErrSenderPoolInvalid, "this is not a pool that cannot pick: it has nobody to pick")

	reason, eventReason := pauseReasonFor(err)
	assert.Contains(t, reason, "Sender pool has no sender that can send marketing email")
	assert.Contains(t, reason, "tpl-a", "the reason names the variation to look at")
	assert.NotContains(t, reason, "Recipient feed")
	assert.Equal(t, "sender_pool_none_can_send", eventReason)
}

// blockedAtBuildRouter resolves a pick as the workspace does and answers the row's own resolution,
// which carries the template's sender, as a route that turned blocked in between: the default sender
// of the provider, flagged Blocked, as Workspace.ResolveSenderRoute answers for a blocked sender. The
// first rows pass: only from the row number blockFrom on (counted over the rows' own resolutions) is
// the route blocked, so a batch has built rows, and taken turns, before it meets the blocked one.
type blockedAtBuildRouter struct {
	domain.SenderRouter
	blockFrom int
	builds    *int
}

func (r blockedAtBuildRouter) ResolveSenderRoute(provider *domain.EmailProvider, integrationID, overrideSenderID, templateSenderID string) (domain.SenderRoute, error) {
	route, err := r.SenderRouter.ResolveSenderRoute(provider, integrationID, overrideSenderID, templateSenderID)
	if err == nil && templateSenderID != "" {
		*r.builds++
		if *r.builds >= r.blockFrom {
			route.Sender = provider.GetSender("")
			route.Blocked = true
		}
	}
	return route, err
}

func TestSenderPoolNoneCanSend_ASenderThatTurnsBlockedAfterThePick(t *testing.T) {
	send := func(h *poolHarness, blockFrom int, recipients []*domain.ContactWithList, templateIDs ...string) (sent, failed, builds int, err error) {
		held := map[string]*domain.Template{}
		for _, id := range templateIDs {
			held[id] = h.fixture.templates[id]
		}
		router := blockedAtBuildRouter{SenderRouter: h.fixture.workspace, blockFrom: blockFrom, builds: &builds}
		sent, failed, err = h.newSender().SendBatch(context.Background(), "workspace-1", "integration-1", "secret-key", "https://api.example.com", "", testTrackingPolicy(true), nil,
			"broadcast-1", recipients, held, h.fixture.provider, time.Now().Add(5*time.Minute), "", router)
		return sent, failed, builds, err
	}

	t.Run("a variation with a pool pauses the broadcast: the default sender is no answer for a pool, and the rows built before it are dropped with their turns", func(t *testing.T) {
		h := newPoolHarness(t, domain.BroadcastVariation{
			VariationName: "A", TemplateID: "tpl-a",
			SenderPool: poolOf(domain.SenderPoolModeSequential, entry("sender-two", 50), entry("sender-second", 50)),
		})
		sent, failed, builds, err := send(h, 3, recipientsOf("user", 0, 10), "tpl-a")
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrBroadcastShouldPause)
		assert.ErrorIs(t, err, ErrSenderPoolNoneCanSend)
		assert.Zero(t, sent+failed)
		assert.Equal(t, 3, builds, "two rows were built, with two turns taken in memory, before the third met the blocked route")
		assert.Empty(t, h.entries, "nothing is queued, not even the rows built before the blocked sender")
		assert.Empty(t, h.moves, "no turn was stored")
		assert.Equal(t, int64(0), h.positions[poolScope], "the pool is where the batch read it, so the batch built again takes the same turns")
		assert.Equal(t, 1, h.reads, "the position was read once: the two rows built before the blocked one took their turns from it")
		for _, warning := range h.log.recorded() {
			assert.NotEqual(t, "Failed to build queue entry", warning.message, "the two rows built before the blocked one were built, not failed")
		}
	})

	t.Run("a variation without a pool keeps its fallback", func(t *testing.T) {
		h := newPoolHarness(t, domain.BroadcastVariation{VariationName: "A", TemplateID: "tpl-a", SenderID: "sender-three"})
		sent, failed, _, err := send(h, 1, recipientsOf("user", 0, 3), "tpl-a")
		require.NoError(t, err)
		assert.Equal(t, 3, sent)
		assert.Zero(t, failed)
		assert.Equal(t, map[string]int{"default@example.com": 3}, h.fromCounts(), "the default sender of the integration, exactly as before")
	})
}
