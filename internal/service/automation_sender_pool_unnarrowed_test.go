package service

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// This file uses nothing the group lists added, so it compiles and passes on a tree from before
// them: a pool whose entries carry no group list picks exactly as it did then, for the same
// sequence of recipients, whatever mailbox providers they are on. The expected picks come from the
// pool's own primitives (ProportionalSchedule, PickWeightedRandom, PickSticky), which the lists do
// not touch, not from the code under test.

// mixedRecipients is a sequence of recipients of every destination group, interleaved.
func mixedRecipients(n int) []string {
	domains := []string{"hotmail.com", "gmail.com", "yahoo.com", "outlook.com", "icloud.com", "example.com", "live.com", "gmail.com"}
	emails := make([]string, n)
	for i := range emails {
		emails[i] = fmt.Sprintf("u%d@%s", i, domains[i%len(domains)])
	}
	return emails
}

func TestEmailNodeExecutor_SenderPool_WithoutGroupListsPicksAsBefore(t *testing.T) {
	senders := []string{"sender-b", "sender-second", "sender-third"}
	weights := []int{40, 35, 25}
	pool := func(mode domain.SenderPoolMode) *domain.SenderPool {
		return poolOf(mode, entry(senders[0], weights[0]), entry(senders[1], weights[1]), entry(senders[2], weights[2]))
	}
	emails := mixedRecipients(200)

	t.Run("sequential: one position for the step, the proportional schedule from turn zero", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(pool(domain.SenderPoolModeSequential), nil)
		for _, email := range emails {
			require.NoError(t, h.execute(executor, "email_node1", config, email))
		}

		schedule := domain.ProportionalSchedule(weights)
		want := make([]string, len(emails))
		for i := range want {
			want[i] = senders[schedule[i%len(schedule)]]
		}
		assert.Equal(t, want, h.senderIDs())
		assert.Equal(t, map[string]int64{automationPoolScope: int64(len(emails))}, h.positions,
			"the step's own scope and nothing else")
		for _, message := range h.warnings {
			t.Errorf("unexpected warning: %s", message)
		}
	})

	t.Run("random: the weighted draw for each recipient in order", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		executor.randIntn = rand.New(rand.NewSource(7)).Intn
		config := senderPoolConfig(pool(domain.SenderPoolModeRandom), nil)
		for _, email := range emails {
			require.NoError(t, h.execute(executor, "email_node1", config, email))
		}

		draw := rand.New(rand.NewSource(7)).Intn
		want := make([]string, len(emails))
		for i := range want {
			want[i] = senders[domain.PickWeightedRandom(weights, draw)]
		}
		assert.Equal(t, want, h.senderIDs())
		assert.Empty(t, h.positions, "a random pool keeps no position")
	})

	t.Run("sticky: the sender the recipient's hash lands on", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(pool(domain.SenderPoolModeSticky), nil)
		for _, email := range emails {
			require.NoError(t, h.execute(executor, "email_node1", config, email))
		}

		live := []bool{true, true, true}
		want := make([]string, len(emails))
		for i, email := range emails {
			first, second := domain.StickyPositions("ws1", email, pool(domain.SenderPoolModeSticky).ID())
			want[i] = senders[domain.PickSticky(weights, live, first, second)]
		}
		assert.Equal(t, want, h.senderIDs())
		assert.Empty(t, h.positions, "a sticky pool keeps no position")
	})
}
