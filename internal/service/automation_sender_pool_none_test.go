package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// A flow step with a sender pool sends from its pool or waits. When nobody of the pool can send
// marketing email it waits (skip_reason sender_pool_none_can_send), as it does for a held domain: the
// template's sender and the default sender of the integration, which can be a sender the step must
// never send from, are not an answer for it. A step without a pool is as it always was.

const (
	noneCanSendWarning = "No sender of the sender pool can send marketing email; the step waits"
	noneCanSendInfo    = "A sender of the sender pool can send marketing email again"
)

// requireWaitsNoneCanSend says the step answered with the wait of a pool nobody of which can send: on
// itself, an hour on, still active.
func requireWaitsNoneCanSend(t *testing.T, result *NodeExecutionResult) {
	t.Helper()
	require.NotNil(t, result)
	require.NotNil(t, result.NextNodeID)
	assert.Equal(t, "email_node1", *result.NextNodeID, "the step waits on itself")
	require.NotNil(t, result.ScheduledAt)
	assert.WithinDuration(t, time.Now().Add(heldStepRecheckInterval), *result.ScheduledAt, time.Minute, "looked at again in an hour")
	assert.Equal(t, domain.ContactAutomationStatusActive, result.Status, "held, never failed")
	assert.Equal(t, "sender_pool_none_can_send", result.Output["skip_reason"])
	assert.Equal(t, true, result.Output["skipped"])
}

// secondIntegrationSenders swaps the senders of the second integration of the pool workspace, which
// owns sender-second and sender-second-b, for others: the way senders are removed from an integration.
func secondIntegrationSenders(workspace *domain.Workspace, senders ...domain.EmailSender) {
	for i := range workspace.Integrations {
		if workspace.Integrations[i].ID == "integration-2" {
			workspace.Integrations[i].EmailProvider.Senders = senders
		}
	}
}

var (
	secondSenders = []domain.EmailSender{
		{ID: "sender-second", Email: "second@example.com", Name: "Second", IsDefault: true},
		{ID: "sender-second-b", Email: "second-b@example.com", Name: "Second B"},
	}
	// what is left of the integration once the pool's two senders are gone from it
	secondKeeper = domain.EmailSender{ID: "sender-second-keeper", Email: "keeper@example.com", Name: "Keeper", IsDefault: true}
)

func TestEmailNodeExecutor_PoolNoneCanSend(t *testing.T) {
	config := func(mode domain.SenderPoolMode) map[string]interface{} {
		// the stale sender_id behind the pool is the marketing integration's sender-b: a sender that
		// is not in the pool, and that must not send for it either
		return senderPoolConfig(poolOf(mode, entry("sender-second", 50), entry("sender-second-b", 50)), map[string]interface{}{"sender_id": "sender-b"})
	}

	t.Run("every sender of the pool removed from its integration: the step waits, nothing is queued, and it is said once", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		step := config(domain.SenderPoolModeSequential)

		// the pool works first, so that what changes is the removal
		sender, _ := h.pass(executor, "email_node1", step, "first@example.com", nil)
		require.Contains(t, []string{"sender-second", "sender-second-b"}, sender, "a pool sender sends while there is one")
		queued := len(h.entries)
		turns := h.advances

		secondIntegrationSenders(h.workspace, secondKeeper)
		for i := 0; i < 20; i++ {
			sender, result := h.pass(executor, "email_node1", step, fmt.Sprintf("contact%d@example.com", i), nil)
			assert.Empty(t, sender)
			requireWaitsNoneCanSend(t, result)
		}

		assert.Len(t, h.entries, queued, "nothing was queued: not from the template's sender (sender1), not from the integration's default sender, not from the stale sender_id")
		assert.Equal(t, turns, h.advances, "no turn was taken from a pool that cannot send")
		assert.Equal(t, 1, messagesStarting(h.warnings, noneCanSendWarning), "once for the step, not once per contact")
		assert.Zero(t, messagesStarting(h.warnings, "No sender of the sender pool can send marketing email, sending with"))
		assert.Zero(t, messagesStarting(h.infos, noneCanSendInfo), "the end line is for the end")
	})

	t.Run("the route of the picked sender is blocked after the pick: the step waits, nothing is queued from another sender", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		step := config(domain.SenderPoolModeSequential)
		// The pick judges the pool while the second integration is a provider that can send marketing
		// email; the turn the pool takes then lands the change of that integration's kind to one that
		// cannot (Mailjet), so the route of the sender it picked comes back blocked when the step
		// reads it, a moment after the pick.
		h.onAdvance = func() {
			for i := range h.workspace.Integrations {
				if h.workspace.Integrations[i].ID == "integration-2" {
					h.workspace.Integrations[i].EmailProvider.Kind = domain.EmailProviderKindMailjet
				}
			}
		}

		sender, result := h.pass(executor, "email_node1", step, "contact@example.com", nil)

		assert.Equal(t, 1, h.advances, "the pick did take its turn: the route went blocked after it")
		assert.Empty(t, sender)
		assert.Empty(t, h.entries, "not queued from the default sender of the integration")
		requireWaitsNoneCanSend(t, result)
		assert.Equal(t, 1, messagesStarting(h.warnings, noneCanSendWarning))

		// and the next one finds the pool with nobody in it, and waits the same way, said once
		sender, result = h.pass(executor, "email_node1", step, "other@example.com", nil)
		assert.Empty(t, sender)
		requireWaitsNoneCanSend(t, result)
		assert.Empty(t, h.entries)
		assert.Equal(t, 1, messagesStarting(h.warnings, noneCanSendWarning), "said once for the step across both ways to the wait")
	})

	t.Run("the pool narrowed to nobody by the recipient's group, and the whole pool unable to send either: the step waits", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		onlyMicrosoft := []domain.DestinationGroup{domain.DestinationGroupMicrosoft}
		step := senderPoolConfig(poolOf(domain.SenderPoolModeRandom,
			groupEntry("sender-gone", 50, onlyMicrosoft, nil),
			groupEntry("sender-gone-too", 50, onlyMicrosoft, nil)), map[string]interface{}{"sender_id": "sender-b"})

		sender, result := h.pass(executor, "email_node1", step, "player@gmail.com", nil)

		assert.Empty(t, sender)
		assert.Empty(t, h.entries, "a Gmail recipient is served by nobody of the pool, and the whole pool cannot send: the template's sender does not")
		requireWaitsNoneCanSend(t, result)
		assert.Equal(t, 1, messagesStarting(h.warnings, noneCanSendWarning))
	})

	t.Run("the Microsoft part of a pool has nobody left while the Gmail part sends: Microsoft recipients wait, Gmail ones send, and the wait is said once and never said over", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		onlyMicrosoft := []domain.DestinationGroup{domain.DestinationGroupMicrosoft}
		step := senderPoolConfig(poolOf(domain.SenderPoolModeRandom,
			groupEntry("sender-gone", 50, onlyMicrosoft, nil),
			groupEntry("sender-second", 50, nil, onlyMicrosoft)), map[string]interface{}{"sender_id": "sender-b"})

		for i := 0; i < 5; i++ {
			sender, result := h.pass(executor, "email_node1", step, fmt.Sprintf("player%d@outlook.com", i), nil)
			assert.Empty(t, sender, "a Microsoft recipient is served only by the sender that is gone")
			requireWaitsNoneCanSend(t, result)

			sender, result = h.pass(executor, "email_node1", step, fmt.Sprintf("player%d@gmail.com", i), nil)
			assert.Equal(t, "sender-second", sender, "a Gmail recipient is served by the sender that can send")
			assert.Nil(t, result.ScheduledAt, "not held")
		}

		assert.Len(t, h.entries, 5, "only the Gmail recipients were queued")
		assert.Equal(t, 1, messagesStarting(h.warnings, noneCanSendWarning), "the Microsoft wait is said once, not again after every Gmail send")
		assert.Zero(t, messagesStarting(h.infos, noneCanSendInfo), "a Gmail send does not end the Microsoft wait")
	})

	t.Run("the pool narrowed to nobody by the recipient's group, and the whole pool able to send: the whole pool sends, as before", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		onlyMicrosoft := []domain.DestinationGroup{domain.DestinationGroupMicrosoft}
		step := senderPoolConfig(poolOf(domain.SenderPoolModeRandom,
			groupEntry("sender-second", 50, onlyMicrosoft, nil),
			groupEntry("sender-second-b", 50, onlyMicrosoft, nil)), nil)

		sender, result := h.pass(executor, "email_node1", step, "player@gmail.com", nil)

		assert.Contains(t, []string{"sender-second", "sender-second-b"}, sender)
		assert.Nil(t, result.ScheduledAt, "not held")
		assert.Zero(t, messagesStarting(h.warnings, noneCanSendWarning))
	})

	t.Run("a pool sender can send again: the next look sends through it, and the end is said once", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		step := config(domain.SenderPoolModeSequential)

		secondIntegrationSenders(h.workspace, secondKeeper)
		var held map[string]interface{}
		for i := 0; i < 5; i++ {
			_, result := h.pass(executor, "email_node1", step, fmt.Sprintf("waiting%d@example.com", i), nil)
			requireWaitsNoneCanSend(t, result)
			held = result.Output
		}
		require.Empty(t, h.entries)
		require.Equal(t, 1, messagesStarting(h.warnings, noneCanSendWarning))

		// the sender is back on its integration; the journeys' next look (each carries what its
		// last pass said) sends through the pool
		secondIntegrationSenders(h.workspace, secondSenders...)
		for i := 0; i < 5; i++ {
			sender, result := h.pass(executor, "email_node1", step, fmt.Sprintf("waiting%d@example.com", i), held)
			assert.Contains(t, []string{"sender-second", "sender-second-b"}, sender, "sent through a sender of the pool")
			assert.Nil(t, result.ScheduledAt, "no longer held")
		}
		require.Len(t, h.entries, 5)
		for _, queued := range h.entries {
			assert.Equal(t, "integration-2", queued.IntegrationID, "through the integration that owns the pool's sender")
			assert.Contains(t, []string{"second@example.com", "second-b@example.com"}, queued.Payload.FromAddress)
		}
		assert.Equal(t, 1, messagesStarting(h.infos, noneCanSendInfo), "once for the step, not once per contact")
		assert.Equal(t, 1, messagesStarting(h.warnings, noneCanSendWarning), "the wait was not said again")

		// a second outage is a new wait, and is said again, once
		secondIntegrationSenders(h.workspace, secondKeeper)
		for i := 0; i < 3; i++ {
			_, result := h.pass(executor, "email_node1", step, fmt.Sprintf("again%d@example.com", i), nil)
			requireWaitsNoneCanSend(t, result)
		}
		assert.Equal(t, 2, messagesStarting(h.warnings, noneCanSendWarning))
		assert.Equal(t, 1, messagesStarting(h.infos, noneCanSendInfo))
	})

	t.Run("a look that finds the step held for the same reason is not written to the history again", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		step := config(domain.SenderPoolModeRandom)
		secondIntegrationSenders(h.workspace, secondKeeper)

		_, first := h.pass(executor, "email_node1", step, "contact@example.com", nil)
		_, again := h.pass(executor, "email_node1", step, "contact@example.com", first.Output)
		_, afterOtherReason := h.pass(executor, "email_node1", step, "contact@example.com", map[string]interface{}{"skip_reason": "integration_off"})

		assert.False(t, first.SuppressLog, "the first pass is logged")
		assert.True(t, again.SuppressLog, "the same reason an hour later is not")
		assert.False(t, afterOtherReason.SuppressLog, "another reason before it is logged, so the output follows the real one")
	})

	t.Run("a sender-reject retry with nobody else to send from still says its own reason", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		step := senderPoolConfig(poolOf(domain.SenderPoolModeRandom, entry("sender-gone", 50), entry("sender-gone-too", 50)), nil)
		journey := &domain.ContactAutomation{ID: "ca-retry", ContactEmail: "contact@example.com",
			Context: map[string]interface{}{senderRejectExcludeKey("email_node1"): "second@example.com"}}

		result, err := executor.Execute(t.Context(), NodeExecutionParams{
			WorkspaceID: "ws1",
			Node:        &domain.AutomationNode{ID: "email_node1", Type: domain.NodeTypeEmail, NextNodeID: strPtr("next_node"), Config: step},
			Contact:     journey,
			ContactData: &domain.Contact{Email: journey.ContactEmail},
			Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
		})

		require.NoError(t, err)
		assert.Equal(t, "sender_reject_no_other_sender", result.Output["skip_reason"])
		assert.Zero(t, messagesStarting(h.warnings, noneCanSendWarning), "a retry is one journey's, not a configuration everyone hits")
	})

	t.Run("a step without a pool and a template without a sender is unchanged: the default sender sends", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		h.template.Email.SenderID = ""
		executor := h.newExecutor()

		sender, result := h.pass(executor, "email_node1", map[string]interface{}{"template_id": "tpl123"}, "contact@example.com", nil)

		assert.Empty(t, sender, "no sender is chosen: the integration's default sends")
		assert.Nil(t, result.ScheduledAt, "not held")
		require.Len(t, h.entries, 1)
		assert.Equal(t, "sender@example.com", h.entries[0].Payload.FromAddress, "the default sender of the integration, as today")
		assert.Equal(t, "integration123", h.entries[0].IntegrationID)
	})

	t.Run("a step without a pool whose own sender is blocked is unchanged: the default sender sends and it is warned", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()

		sender, result := h.pass(executor, "email_node1", map[string]interface{}{"template_id": "tpl123", "sender_id": "sender-mailjet"}, "contact@example.com", nil)

		assert.Empty(t, sender)
		assert.Nil(t, result.ScheduledAt, "not held")
		require.Len(t, h.entries, 1)
		assert.Equal(t, "sender@example.com", h.entries[0].Payload.FromAddress)
		assert.Equal(t, 1, messagesStarting(h.warnings, "Sender is on an integration that cannot send marketing email, sending with the default sender"))
	})
}
