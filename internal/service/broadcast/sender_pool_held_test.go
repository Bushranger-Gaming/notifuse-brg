package broadcast

import (
	"errors"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
)

// The state of a sender domain, through a broadcast's sender pools: the senders of a held domain
// are left out of the pick and the others share their volume; a pool whose every sender is held
// still queues its rows, which wait in the queue (the worker never fetches a held domain's rows)
// and are never failed or moved to a sender that is itself on a held domain.

// heldDomains is a harness whose sender-second and sender-third sit on bird.example and whose
// sender-two sits on live.example: the pool of the tests below can lose a domain without the other.
func heldDomainsHarness(t *testing.T, pool *domain.SenderPool) *poolHarness {
	t.Helper()
	h := newPoolHarness(t, domain.BroadcastVariation{VariationName: "A", TemplateID: "tpl-a", SenderPool: pool})
	for i := range h.fixture.provider.Senders {
		if h.fixture.provider.Senders[i].ID == "sender-two" {
			h.fixture.provider.Senders[i].Email = "two@live.example"
		}
	}
	for i := range h.fixture.workspace.Integrations {
		for j := range h.fixture.workspace.Integrations[i].EmailProvider.Senders {
			sender := &h.fixture.workspace.Integrations[i].EmailProvider.Senders[j]
			switch sender.ID {
			case "sender-two":
				sender.Email = "two@live.example"
			case "sender-second":
				sender.Email = "second@bird.example"
			case "sender-third":
				sender.Email = "third@bird.example"
			}
		}
	}
	return h
}

// senderWithRecords is a queue sender whose workspace answers the given sender domain records.
func senderWithRecords(h *poolHarness, records []domain.SenderDomain, err error) *queueMessageSender {
	sender := h.newSender()
	repo := mocks.NewMockSenderDomainRepository(h.ctrl)
	repo.EXPECT().List(gomock.Any(), "workspace-1").Return(records, err).AnyTimes()
	sender.senderDomainRepo = repo
	return sender
}

func heldByAPerson(name, reason string) domain.SenderDomain {
	return domain.SenderDomain{Domain: name, DailyCap: 480, State: domain.SenderDomainStateHeldManual, StateReason: &reason, StateBy: "user-7"}
}

func TestQueueSenderPool_HeldSenderDomains(t *testing.T) {
	t.Run("a held domain's senders are skipped and the others share the volume in proportion to their weights", func(t *testing.T) {
		h := heldDomainsHarness(t, poolOf(domain.SenderPoolModeSequential,
			entry("sender-two", 40), entry("sender-second", 30), entry("sender-third", 30)))
		sender := senderWithRecords(h, []domain.SenderDomain{heldByAPerson("bird.example", "Bird refusing logins, 11 Dec")}, nil)

		sent, failed, err := h.sendBatch(sender, recipientsOf("user", 0, 140), "tpl-a")

		require.NoError(t, err)
		assert.Equal(t, 140, sent)
		assert.Equal(t, 0, failed)
		counts := h.fromCounts()
		assert.Equal(t, map[string]int{"two@live.example": 140}, counts,
			"sender-second and sender-third sit on the held domain: sender-two, the only one left, took every row")

		var skipped []loggedWarning
		for _, warning := range h.log.recorded() {
			if warning.fields["sender_id"] == "sender-second" || warning.fields["sender_id"] == "sender-third" {
				skipped = append(skipped, warning)
			}
		}
		require.Len(t, skipped, 2, "each held sender is said once")
		assert.Contains(t, skipped[0].message, "held sender domain")
	})

	t.Run("with two senders left the held one's volume is shared by their weights", func(t *testing.T) {
		h := heldDomainsHarness(t, poolOf(domain.SenderPoolModeSequential,
			entry("sender-two", 40), entry("sender-second", 30), entry("sender-third", 30)))
		// sender-third's domain is the only one held: sender-two (40) and sender-second (30) carry on
		h.fixture.workspace.Integrations[2].EmailProvider.Senders[0].Email = "third@held.example"
		sender := senderWithRecords(h, []domain.SenderDomain{heldByAPerson("held.example", "cap moved")}, nil)

		_, _, err := h.sendBatch(sender, recipientsOf("user", 0, 140), "tpl-a")

		require.NoError(t, err)
		assert.Equal(t, map[string]int{"two@live.example": 80, "second@bird.example": 60}, h.fromCounts(),
			"40:30 of 140, and not a row from the held domain's sender")
	})

	t.Run("a pool with every sender held still queues its rows, which wait in the queue, none failed", func(t *testing.T) {
		h := heldDomainsHarness(t, poolOf(domain.SenderPoolModeSequential,
			entry("sender-second", 50), entry("sender-third", 50)))
		sender := senderWithRecords(h, []domain.SenderDomain{heldByAPerson("bird.example", "Bird refusing logins, 11 Dec")}, nil)

		sent, failed, err := h.sendBatch(sender, recipientsOf("user", 0, 20), "tpl-a")

		require.NoError(t, err, "a hold never fails or pauses the broadcast")
		assert.Equal(t, 20, sent)
		assert.Equal(t, 0, failed)
		assert.Equal(t, map[string]int{"second@bird.example": 10, "third@bird.example": 10}, h.fromCounts(),
			"queued as ever through the pool's own senders: the worker holds their rows until a domain is released, and the template's sender, which can sit on a held domain itself, is not used")
		for _, queued := range h.entries {
			assert.Equal(t, domain.EmailQueueStatusPending, queued.Status)
		}
	})

	t.Run("a domain that is released is picked again by the next batch", func(t *testing.T) {
		h := heldDomainsHarness(t, poolOf(domain.SenderPoolModeSequential,
			entry("sender-two", 50), entry("sender-second", 50)))
		held := senderWithRecords(h, []domain.SenderDomain{heldByAPerson("bird.example", "Bird refusing logins")}, nil)
		_, _, err := h.sendBatch(held, recipientsOf("a", 0, 10), "tpl-a")
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"two@live.example": 10}, h.fromCounts())

		released := senderWithRecords(h, []domain.SenderDomain{
			{Domain: "bird.example", DailyCap: 480, State: domain.SenderDomainStateActive},
		}, nil)
		_, _, err = h.sendBatch(released, recipientsOf("b", 0, 10), "tpl-a")
		require.NoError(t, err)
		assert.Equal(t, 5, h.fromCounts()["second@bird.example"], "the released domain's sender takes its turns again")
	})

	t.Run("a hold written with an odd key still holds its domain", func(t *testing.T) {
		h := heldDomainsHarness(t, poolOf(domain.SenderPoolModeSequential, entry("sender-two", 50), entry("sender-second", 50)))
		sender := senderWithRecords(h, []domain.SenderDomain{heldByAPerson(" Bird.Example ", "Bird refusing logins")}, nil)

		_, _, err := h.sendBatch(sender, recipientsOf("user", 0, 10), "tpl-a")

		require.NoError(t, err)
		assert.Equal(t, map[string]int{"two@live.example": 10}, h.fromCounts())
	})

	t.Run("when the records cannot be read the pool picks as it did before the state existed", func(t *testing.T) {
		h := heldDomainsHarness(t, poolOf(domain.SenderPoolModeSequential, entry("sender-two", 50), entry("sender-second", 50)))
		sender := senderWithRecords(h, nil, errors.New("connection lost"))

		_, _, err := h.sendBatch(sender, recipientsOf("user", 0, 10), "tpl-a")

		require.NoError(t, err)
		assert.Equal(t, map[string]int{"two@live.example": 5, "second@bird.example": 5}, h.fromCounts(),
			"the worker still holds the held domain's rows; the pick only declines to guess")
	})
}
