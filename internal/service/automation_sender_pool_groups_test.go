package service

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// executeManyAt runs the step for contacts whose addresses are on mailDomain, so their
// destination group is the one the test wants.
func (h *poolExecutorHarness) executeManyAt(executor *EmailNodeExecutor, nodeID string, config map[string]interface{}, prefix, mailDomain string, from, to int) {
	h.t.Helper()
	for i := from; i < to; i++ {
		require.NoError(h.t, h.execute(executor, nodeID, config, fmt.Sprintf("%s%d@%s", prefix, i, mailDomain)))
	}
}

// groupEntry is a pool entry with its destination-group lists, as Ops configures a step whose
// Microsoft recipients go only through chosen senders and the rest keep the others.
func groupEntry(senderID string, weight int, only, except []domain.DestinationGroup) domain.SenderPoolEntry {
	return domain.SenderPoolEntry{SenderID: senderID, Weight: weight, OnlyGroups: only, ExceptGroups: except}
}

// microsoftPool is the pool of the brief: two senders that never take a Microsoft recipient and
// two that take only Microsoft ones, the weights Ops wants within each side.
func microsoftPool(mode domain.SenderPoolMode) *domain.SenderPool {
	return poolOf(mode,
		groupEntry("sender-b", 40, nil, []domain.DestinationGroup{domain.DestinationGroupMicrosoft}),
		groupEntry("sender-second", 40, nil, []domain.DestinationGroup{domain.DestinationGroupMicrosoft}),
		groupEntry("sender-second-b", 10, []domain.DestinationGroup{domain.DestinationGroupMicrosoft}, nil),
		groupEntry("sender-third", 10, []domain.DestinationGroup{domain.DestinationGroupMicrosoft}, nil),
	)
}

func TestPoolForRecipientGroup(t *testing.T) {
	pool := microsoftPool(domain.SenderPoolModeRandom)

	t.Run("a pool without group lists is handed back untouched", func(t *testing.T) {
		plain := poolOf(domain.SenderPoolModeSticky, entry("sender-b", 50), entry("sender-second", 50))
		for _, email := range []string{"player@hotmail.com", "player@gmail.com", "player@example.com", "no-domain"} {
			assert.Same(t, plain, poolForRecipientGroup(plain, email), "%s", email)
		}
	})

	t.Run("the entries that serve the group are kept with their weights, the others dropped", func(t *testing.T) {
		filtered := poolForRecipientGroup(pool, "player@outlook.com")
		require.NotNil(t, filtered)
		assert.Equal(t, pool.Mode, filtered.Mode)
		assert.Equal(t, []domain.SenderPoolEntry{
			groupEntry("sender-second-b", 10, []domain.DestinationGroup{domain.DestinationGroupMicrosoft}, nil),
			groupEntry("sender-third", 10, []domain.DestinationGroup{domain.DestinationGroupMicrosoft}, nil),
		}, filtered.Senders)

		filtered = poolForRecipientGroup(pool, "player@gmail.com")
		require.NotNil(t, filtered)
		assert.Equal(t, []domain.SenderPoolEntry{
			groupEntry("sender-b", 40, nil, []domain.DestinationGroup{domain.DestinationGroupMicrosoft}),
			groupEntry("sender-second", 40, nil, []domain.DestinationGroup{domain.DestinationGroupMicrosoft}),
		}, filtered.Senders)
	})

	t.Run("no entry serving the group gives nil, for the caller to fall back", func(t *testing.T) {
		onlyMicrosoft := poolOf(domain.SenderPoolModeRandom,
			groupEntry("sender-second-b", 50, []domain.DestinationGroup{domain.DestinationGroupMicrosoft}, nil),
			groupEntry("sender-third", 50, []domain.DestinationGroup{domain.DestinationGroupMicrosoft}, nil),
		)
		assert.Nil(t, poolForRecipientGroup(onlyMicrosoft, "player@gmail.com"))
		assert.NotNil(t, poolForRecipientGroup(onlyMicrosoft, "player@live.co.uk"))
	})

	t.Run("the original pool is never touched", func(t *testing.T) {
		poolForRecipientGroup(pool, "player@gmail.com")
		assert.Len(t, pool.Senders, 4)
	})
}

func TestEmailNodeExecutor_SenderPool_DestinationGroups(t *testing.T) {
	fromOf := func(h *poolExecutorHarness) map[string]int {
		return h.fromCounts()
	}

	t.Run("a Microsoft recipient is picked only among the senders that serve Microsoft", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		config := senderPoolConfig(microsoftPool(domain.SenderPoolModeSequential), nil)

		h.executeManyAt(h.newExecutor(), "email_node1", config, "ms", "hotmail.com", 0, 20)

		assert.Equal(t, map[string]int{"second-b@example.com": 10, "third@example.com": 10}, fromOf(h),
			"the two Microsoft-only senders, whose 10 and 10 weights split the recipients in half")
	})

	t.Run("a Gmail recipient is picked only among the senders that keep Gmail", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		config := senderPoolConfig(microsoftPool(domain.SenderPoolModeSequential), nil)

		h.executeManyAt(h.newExecutor(), "email_node1", config, "gmail", "gmail.com", 0, 20)

		assert.Equal(t, map[string]int{"b@example.com": 10, "second@example.com": 10}, fromOf(h),
			"the senders that exclude Microsoft, never the Microsoft-only ones")
	})

	t.Run("hotmail, outlook and live are Microsoft; a domain no rule claims is not", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(microsoftPool(domain.SenderPoolModeRandom), nil)

		for _, email := range []string{
			"player@hotmail.com", "player@outlook.fr", "player@live.com.au", "player@msn.com",
		} {
			require.NoError(t, h.execute(executor, "email_node1", config, email))
			last := h.entries[len(h.entries)-1]
			assert.Contains(t, []string{"second-b@example.com", "third@example.com"}, last.Payload.FromAddress, "%s", email)
		}
		for _, email := range []string{"player@gmail.com", "player@googlemail.com", "player@example.com"} {
			require.NoError(t, h.execute(executor, "email_node1", config, email))
			last := h.entries[len(h.entries)-1]
			assert.Contains(t, []string{"b@example.com", "second@example.com"}, last.Payload.FromAddress, "%s", email)
		}
	})

	t.Run("the weights are respected within the filtered set", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		executor.randIntn = rand.New(rand.NewSource(2026)).Intn
		config := senderPoolConfig(microsoftPool(domain.SenderPoolModeRandom), nil)

		const contacts = 3000
		h.executeManyAt(executor, "email_node1", config, "ms", "hotmail.com", 0, contacts)
		counts := fromOf(h)
		// 10 and 10 out of the 20 that serve Microsoft: half each
		assert.InDelta(t, 0.50, float64(counts["second-b@example.com"])/contacts, 0.03)
		assert.InDelta(t, 0.50, float64(counts["third@example.com"])/contacts, 0.03)

		h.executeManyAt(executor, "email_node1", config, "gmail", "gmail.com", 0, contacts)
		counts = fromOf(h)
		// 40 and 40 out of the 80 that keep Gmail: half each
		gmail := counts["b@example.com"] + counts["second@example.com"]
		assert.InDelta(t, contacts, float64(gmail), 1, "no Gmail send went to a Microsoft-only sender")
		assert.InDelta(t, 0.50, float64(counts["b@example.com"])/contacts, 0.03)
		assert.InDelta(t, 0.50, float64(counts["second@example.com"])/contacts, 0.03)
	})

	t.Run("a mixed audience splits as two pools, each group within the senders that serve it, by their weights", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		config := senderPoolConfig(microsoftPool(domain.SenderPoolModeSequential), nil)
		executor := h.newExecutor()

		// The contacts of the two groups interleave, as one enrolment does
		for i := 0; i < 30; i++ {
			require.NoError(t, h.execute(executor, "email_node1", config, fmt.Sprintf("mixed-ms-%d@hotmail.com", i)))
			require.NoError(t, h.execute(executor, "email_node1", config, fmt.Sprintf("mixed-gmail-%d@gmail.com", i)))
		}

		microsoft, other := map[string]int{}, map[string]int{}
		for _, queued := range h.entries {
			if strings.HasPrefix(queued.ContactEmail, "mixed-ms-") {
				microsoft[queued.Payload.FromAddress]++
			} else {
				other[queued.Payload.FromAddress]++
			}
		}
		assert.Equal(t, map[string]int{"second-b@example.com": 15, "third@example.com": 15}, microsoft,
			"the Microsoft recipients, split by the weights of the senders that serve them")
		assert.Equal(t, map[string]int{"b@example.com": 15, "second@example.com": 15}, other,
			"the Gmail recipients, split by the weights of the senders that keep them")
		assert.Len(t, h.entries, 60)
	})

	t.Run("when no entry serves the group the whole pool sends and it is said once per automation, step and group", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		onlyMicrosoft := poolOf(domain.SenderPoolModeSequential,
			groupEntry("sender-second-b", 50, []domain.DestinationGroup{domain.DestinationGroupMicrosoft}, nil),
			groupEntry("sender-third", 50, []domain.DestinationGroup{domain.DestinationGroupMicrosoft}, nil),
		)
		config := senderPoolConfig(onlyMicrosoft, nil)

		h.executeManyAt(executor, "email_node1", config, "gmail", "gmail.com", 0, 10)
		assert.Equal(t, map[string]int{"second-b@example.com": 5, "third@example.com": 5}, fromOf(h),
			"the whole pool, so the send is never failed by the group lists")
		assert.Equal(t, int64(10), h.positions[domain.AutomationSenderPoolGroupScope("auto1", "email_node1", domain.DestinationGroupGmail)],
			"the fallback pool takes its turns, from its group's own position")
		assert.Zero(t, h.positions[automationPoolScope], "not from the one position of a pool without group lists")

		groupWarnings := 0
		for i, message := range h.warnings {
			if message == "No sender of the sender pool serves the recipient's mailbox provider, sending from the whole pool" {
				groupWarnings++
				assert.Equal(t, "auto1", h.warnedFor[i]["automation_id"])
				assert.Equal(t, "email_node1", h.warnedFor[i]["node_id"])
				assert.Equal(t, domain.DestinationGroupGmail, h.warnedFor[i]["destination_group"])
			}
		}
		assert.Equal(t, 1, groupWarnings, "said once, not once per contact")

		// More Gmail contacts stay quiet, a Microsoft group is served and says nothing
		h.executeManyAt(executor, "email_node1", config, "gmail", "gmail.com", 10, 15)
		h.executeManyAt(executor, "email_node1", config, "ms", "hotmail.com", 0, 5)
		groupWarnings = 0
		for _, message := range h.warnings {
			if message == "No sender of the sender pool serves the recipient's mailbox provider, sending from the whole pool" {
				groupWarnings++
			}
		}
		assert.Equal(t, 1, groupWarnings)

		// Another group that no entry serves has its own warning, and another step its own too
		for i := 0; i < 3; i++ {
			require.NoError(t, h.execute(executor, "email_node1", config, "other-group-"+string(rune('a'+i))+"@yahoo.com"))
			require.NoError(t, h.execute(executor, "email_node2", config, "other-node-"+string(rune('a'+i))+"@gmail.com"))
		}
		groupWarnings = 0
		for _, message := range h.warnings {
			if message == "No sender of the sender pool serves the recipient's mailbox provider, sending from the whole pool" {
				groupWarnings++
			}
		}
		assert.Equal(t, 3, groupWarnings, "once for each automation, step and group")
	})

	t.Run("a pool without group lists sends exactly as it did before the lists existed", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-b", 40), entry("sender-second", 60)), nil)

		for i := 0; i < 50; i++ {
			require.NoError(t, h.execute(executor, "email_node1", config, "plain-ms-"+string(rune('a'+i%26))+"x@hotmail.com"))
			require.NoError(t, h.execute(executor, "email_node1", config, "plain-other-"+string(rune('a'+i%26))+"x@example.com"))
		}

		assert.Equal(t, map[string]int{"b@example.com": 40, "second@example.com": 60}, fromOf(h),
			"the weights over the whole pool, whatever the recipient's mailbox")
		for _, message := range h.warnings {
			assert.NotEqual(t, "No sender of the sender pool serves the recipient's mailbox provider, sending from the whole pool", message)
		}
	})

	t.Run("a pool whose group lists do not validate fails the step instead of sending from a guess", func(t *testing.T) {
		refusals := []struct {
			name    string
			pool    *domain.SenderPool
			wantErr string
		}{
			{"both lists on one entry", poolOf(domain.SenderPoolModeSequential,
				groupEntry("sender-b", 50, []domain.DestinationGroup{domain.DestinationGroupMicrosoft}, []domain.DestinationGroup{domain.DestinationGroupGmail}),
				entry("sender-second", 50)), "has both only_groups and except_groups"},
			{"an unknown group", poolOf(domain.SenderPoolModeSequential,
				groupEntry("sender-b", 50, []domain.DestinationGroup{"outlook"}, nil),
				entry("sender-second", 50)), `names an unknown group "outlook"`},
			{"a group listed twice", poolOf(domain.SenderPoolModeSequential,
				groupEntry("sender-b", 50, nil, []domain.DestinationGroup{domain.DestinationGroupMicrosoft, domain.DestinationGroupMicrosoft}),
				entry("sender-second", 50)), "except_groups lists microsoft twice"},
		}
		for _, refusal := range refusals {
			h := newPoolExecutorHarness(t)
			err := h.execute(h.newExecutor(), "email_node1", senderPoolConfig(refusal.pool, nil), "contact@hotmail.com")
			require.Error(t, err, refusal.name)
			assert.Contains(t, err.Error(), "invalid email node config", refusal.name)
			assert.Contains(t, err.Error(), refusal.wantErr, refusal.name)
			assert.Empty(t, h.entries, refusal.name)
			assert.Zero(t, h.reads+h.advances, refusal.name)
		}
	})
}

// bySenderOfGroup counts the queued emails of the recipients whose address starts with prefix, by
// the From address of the sender that took them.
func (h *poolExecutorHarness) bySenderOfGroup(prefix string) map[string]int {
	counts := map[string]int{}
	for _, queued := range h.entries {
		if strings.HasPrefix(queued.ContactEmail, prefix) {
			counts[queued.Payload.FromAddress]++
		}
	}
	return counts
}

// evenPool is the pool Ops sends through: two senders that keep every group but Microsoft and two
// that take only Microsoft, all of equal weight, so within a group its two senders split its volume
// in half.
func evenPool(mode domain.SenderPoolMode) *domain.SenderPool {
	microsoft := []domain.DestinationGroup{domain.DestinationGroupMicrosoft}
	return poolOf(mode,
		groupEntry("sender-b", 25, nil, microsoft),
		groupEntry("sender-second", 25, nil, microsoft),
		groupEntry("sender-second-b", 25, microsoft, nil),
		groupEntry("sender-third", 25, microsoft, nil),
	)
}

// Recipients of two groups that interleave, as the contacts of one enrolment do, must not take
// turns from one shared position: that gave every other turn to each group, so that one of a
// group's two equal senders took all of its sends and the other none.
func TestEmailNodeExecutor_SenderPool_DestinationGroups_EachGroupSharesItsVolumeByWeight(t *testing.T) {
	t.Run("Microsoft and Gmail recipients alternating: every sender gets half of its group", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(evenPool(domain.SenderPoolModeSequential), nil)

		for i := 0; i < 100; i++ {
			require.NoError(t, h.execute(executor, "email_node1", config, fmt.Sprintf("ms%d@outlook.com", i)))
			require.NoError(t, h.execute(executor, "email_node1", config, fmt.Sprintf("gm%d@gmail.com", i)))
		}

		require.Len(t, h.entries, 200)
		assert.Equal(t, map[string]int{"second-b@example.com": 50, "third@example.com": 50}, h.bySenderOfGroup("ms"))
		assert.Equal(t, map[string]int{"b@example.com": 50, "second@example.com": 50}, h.bySenderOfGroup("gm"))
		assert.Equal(t, map[string]int{
			"b@example.com": 50, "second@example.com": 50, "second-b@example.com": 50, "third@example.com": 50,
		}, h.fromCounts())
	})

	t.Run("the other order, Gmail first, splits the same", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(evenPool(domain.SenderPoolModeSequential), nil)

		for i := 0; i < 100; i++ {
			require.NoError(t, h.execute(executor, "email_node1", config, fmt.Sprintf("gm%d@gmail.com", i)))
			require.NoError(t, h.execute(executor, "email_node1", config, fmt.Sprintf("ms%d@outlook.com", i)))
		}

		assert.Equal(t, map[string]int{"second-b@example.com": 50, "third@example.com": 50}, h.bySenderOfGroup("ms"))
		assert.Equal(t, map[string]int{"b@example.com": 50, "second@example.com": 50}, h.bySenderOfGroup("gm"))
	})

	t.Run("four groups in a cycle: each group's senders split its volume by weight", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(evenPool(domain.SenderPoolModeSequential), nil)

		for i := 0; i < 50; i++ {
			require.NoError(t, h.execute(executor, "email_node1", config, fmt.Sprintf("ms%d@hotmail.com", i)))
			require.NoError(t, h.execute(executor, "email_node1", config, fmt.Sprintf("gm%d@gmail.com", i)))
			require.NoError(t, h.execute(executor, "email_node1", config, fmt.Sprintf("ya%d@yahoo.com", i)))
			require.NoError(t, h.execute(executor, "email_node1", config, fmt.Sprintf("ap%d@icloud.com", i)))
		}

		assert.Equal(t, map[string]int{"second-b@example.com": 25, "third@example.com": 25}, h.bySenderOfGroup("ms"))
		for _, prefix := range []string{"gm", "ya", "ap"} {
			assert.Equal(t, map[string]int{"b@example.com": 25, "second@example.com": 25}, h.bySenderOfGroup(prefix), prefix)
		}
	})

	t.Run("unequal weights within a group still follow the weights when the groups interleave", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		// Within Microsoft 10 : 30, within the rest 20 : 40
		pool := poolOf(domain.SenderPoolModeSequential,
			groupEntry("sender-b", 20, nil, []domain.DestinationGroup{domain.DestinationGroupMicrosoft}),
			groupEntry("sender-second", 40, nil, []domain.DestinationGroup{domain.DestinationGroupMicrosoft}),
			groupEntry("sender-second-b", 10, []domain.DestinationGroup{domain.DestinationGroupMicrosoft}, nil),
			groupEntry("sender-third", 30, []domain.DestinationGroup{domain.DestinationGroupMicrosoft}, nil),
		)
		config := senderPoolConfig(pool, nil)

		for i := 0; i < 100; i++ {
			require.NoError(t, h.execute(executor, "email_node1", config, fmt.Sprintf("ms%d@live.com", i)))
			require.NoError(t, h.execute(executor, "email_node1", config, fmt.Sprintf("gm%d@gmail.com", i)))
		}

		assert.Equal(t, map[string]int{"second-b@example.com": 25, "third@example.com": 75}, h.bySenderOfGroup("ms"))
		assert.Equal(t, map[string]int{"b@example.com": 33, "second@example.com": 67}, h.bySenderOfGroup("gm"))
	})

	t.Run("groups that no entry serves share the whole pool each by its own turns", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		microsoft := []domain.DestinationGroup{domain.DestinationGroupMicrosoft}
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential,
			groupEntry("sender-second-b", 50, microsoft, nil),
			groupEntry("sender-third", 50, microsoft, nil),
		), nil)

		// Gmail and Yahoo both fall back to the whole pool and arrive interleaved
		for i := 0; i < 50; i++ {
			require.NoError(t, h.execute(executor, "email_node1", config, fmt.Sprintf("gm%d@gmail.com", i)))
			require.NoError(t, h.execute(executor, "email_node1", config, fmt.Sprintf("ya%d@yahoo.com", i)))
		}

		assert.Equal(t, map[string]int{"second-b@example.com": 25, "third@example.com": 25}, h.bySenderOfGroup("gm"))
		assert.Equal(t, map[string]int{"second-b@example.com": 25, "third@example.com": 25}, h.bySenderOfGroup("ya"))
	})

	t.Run("a random pool splits each group by the weights of its senders when the groups interleave", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		executor.randIntn = rand.New(rand.NewSource(2026)).Intn
		config := senderPoolConfig(evenPool(domain.SenderPoolModeRandom), nil)

		const each = 2000
		for i := 0; i < each; i++ {
			require.NoError(t, h.execute(executor, "email_node1", config, fmt.Sprintf("ms%d@outlook.com", i)))
			require.NoError(t, h.execute(executor, "email_node1", config, fmt.Sprintf("gm%d@gmail.com", i)))
		}

		microsoft, gmail := h.bySenderOfGroup("ms"), h.bySenderOfGroup("gm")
		assert.InDelta(t, 0.5, float64(microsoft["second-b@example.com"])/each, 0.03)
		assert.InDelta(t, 0.5, float64(microsoft["third@example.com"])/each, 0.03)
		assert.InDelta(t, 0.5, float64(gmail["b@example.com"])/each, 0.03)
		assert.InDelta(t, 0.5, float64(gmail["second@example.com"])/each, 0.03)
	})

	t.Run("each group keeps its own position, and a pool without group lists none of these", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(evenPool(domain.SenderPoolModeSequential), nil)
		for i := 0; i < 10; i++ {
			require.NoError(t, h.execute(executor, "email_node1", config, fmt.Sprintf("ms%d@outlook.com", i)))
			require.NoError(t, h.execute(executor, "email_node1", config, fmt.Sprintf("gm%d@gmail.com", i)))
		}
		assert.Equal(t, map[string]int64{
			domain.AutomationSenderPoolGroupScope("auto1", "email_node1", domain.DestinationGroupMicrosoft): 10,
			domain.AutomationSenderPoolGroupScope("auto1", "email_node1", domain.DestinationGroupGmail):     10,
		}, h.positions)

		plain := newPoolExecutorHarness(t)
		plainConfig := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-b", 50), entry("sender-second", 50)), nil)
		plainExecutor := plain.newExecutor()
		for i := 0; i < 10; i++ {
			require.NoError(t, plain.execute(plainExecutor, "email_node1", plainConfig, fmt.Sprintf("ms%d@outlook.com", i)))
			require.NoError(t, plain.execute(plainExecutor, "email_node1", plainConfig, fmt.Sprintf("gm%d@gmail.com", i)))
		}
		assert.Equal(t, map[string]int64{automationPoolScope: 20}, plain.positions)
	})
}
