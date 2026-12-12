package service

import (
	"context"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The pool pick's two answers to a retry and a record key that the sender state added to the
// rejected-sender exclusion of the flows. They ask the pick through the helpers of
// automation_sender_state_test.go (stateRecord, held, stateWorkspace).

// executeRetry runs the step for a journey that carries a sender-reject retry: the delay behind
// it named the rejected address, and for a content rejection marked the retry as one.
func executeRetry(t *testing.T, executor *EmailNodeExecutor, config map[string]interface{}, rejected string, content bool) (*NodeExecutionResult, *domain.ContactAutomation) {
	t.Helper()
	journey := &domain.ContactAutomation{ID: "ca-1", ContactEmail: "contact@example.com",
		Context: map[string]interface{}{senderRejectExcludeKey("email_node1"): rejected}}
	if content {
		journey.Context[senderRejectContentKey("email_node1")] = true
	}
	result, err := executor.Execute(context.Background(), NodeExecutionParams{
		WorkspaceID: "ws1",
		Node:        &domain.AutomationNode{ID: "email_node1", Type: domain.NodeTypeEmail, NextNodeID: strPtr("next_node"), Config: config},
		Contact:     journey,
		ContactData: &domain.Contact{Email: "contact@example.com"},
		Automation:  &domain.Automation{ID: "auto1", Name: "A", ListID: "list1"},
		ExecutionContext: map[string]interface{}{
			"email_node1": map[string]interface{}{"node_type": "email", "message_id": "msg-1"},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	return result, journey
}

// A retry after a sender-side rejection leaves the rejected sender out. When the pool's OTHER
// senders exist and can send marketing mail but only their domains are held, the retry has not run
// out of senders: it waits for one to be released, and a content rejection's one retry is not spent
// on a send that cannot happen yet.
func TestEmailNodeExecutor_SenderRejectRetryWaitsForHeldSenders(t *testing.T) {
	config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-one", 50), entry("sender-two", 50)), nil)
	heldLive := []domain.SenderDomain{
		{Domain: "bird.example", DailyCap: 480, State: domain.SenderDomainStateActive},
		held("live.example", "cap moved to another sender"),
	}

	for _, content := range []bool{true, false} {
		name := "a sender-side rejection's retry"
		if content {
			name = "a content rejection's retry"
		}
		t.Run(name+" waits when the only other sender is held, and keeps its exclusion", func(t *testing.T) {
			h := newPoolExecutorHarness(t)
			h.workspace = stateWorkspace()
			executor := h.newExecutor()
			stateRecord(t, executor, heldLive, nil)

			// one@bird.example was rejected; two@live.example is the other sender, and is held
			result, journey := executeRetry(t, executor, config, "one@bird.example", content)

			assert.Empty(t, h.entries, "nothing was queued: the one sender left cannot send now")
			assert.Equal(t, "sender_domain_not_eligible", result.Output["skip_reason"],
				"the step waits for the held sender, it is not out of senders")
			assert.NotEqual(t, true, result.Output["sender_reject_retry"], "the retry is not spent")
			assert.NotEqual(t, true, result.Output["content_rejected"], "no content mark: the rejection is not given up on")
			require.NotNil(t, result.NextNodeID)
			assert.Equal(t, "email_node1", *result.NextNodeID, "held on the step, re-checked later")
			assert.Equal(t, "one@bird.example", journey.Context[senderRejectExcludeKey("email_node1")],
				"the rejected sender stays excluded for the re-check")
			if content {
				assert.Equal(t, true, journey.Context[senderRejectContentKey("email_node1")], "and so does the content mark")
			}
		})
	}

	t.Run("a content retry whose other senders cannot send marketing at all still spends its retry", func(t *testing.T) {
		// The other sender is not on any integration that can serve marketing: there is no
		// sender to wait for, so the retry is spent without a send, as before the state existed.
		h := newPoolExecutorHarness(t)
		h.workspace = stateWorkspace()
		executor := h.newExecutor()
		stateRecord(t, executor, nil, nil)
		lone := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-one", 50), entry("sender-gone", 50)), nil)

		result, _ := executeRetry(t, executor, lone, "one@bird.example", true)

		assert.Equal(t, "sender_reject_content_no_other_sender", result.Output["skip_reason"])
		assert.Equal(t, true, result.Output["sender_reject_retry"], "the retry is spent")
	})

	t.Run("the other sender is live: the retry sends from it", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		h.workspace = stateWorkspace()
		executor := h.newExecutor()
		stateRecord(t, executor, []domain.SenderDomain{
			{Domain: "live.example", DailyCap: 480, State: domain.SenderDomainStateActive},
		}, nil)

		_, _ = executeRetry(t, executor, config, "one@bird.example", true)

		require.Len(t, h.entries, 1)
		assert.Equal(t, "two@live.example", h.entries[0].Payload.FromAddress)
	})
}

// The key a record is stored under is read the way a sender's own domain is: trimmed and lower-cased.
// A record written as " Bird.Example " still holds bird.example's senders.
func TestEmailNodeExecutor_PoolPickReadsRecordKeysNormalised(t *testing.T) {
	h := newPoolExecutorHarness(t)
	h.workspace = stateWorkspace()
	executor := h.newExecutor()
	record := held(" Bird.Example ", "Bird refusing logins, 11 Dec")
	stateRecord(t, executor, []domain.SenderDomain{record}, nil)

	h.executeMany(executor, "email_node1",
		senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-one", 70), entry("sender-two", 30)), nil), "contact", 0, 6)

	assert.Equal(t, map[string]int{"two@live.example": 6}, h.fromCounts(), "the held record's odd key still holds its domain")
}
