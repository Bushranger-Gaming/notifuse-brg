package service

import (
	"context"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The delay node's answer to a rejection of the journey's newest email: judge
// the outcome when the delay is due (a bounce arrives minutes after the send),
// retry the email step once from another sender of its pool — then hold the
// journey for a sender-side class, or advance it for a content one, which never
// holds — and leave every other bounce to advance exactly as before.

// senderRejectDelayParams builds the params of a due delay whose journey's email
// step (a two-sender pool) has sent its one message, and the executor's rebuilt
// context for it. pool controls whether the email step carries a sender pool.
func senderRejectDelayParams(pool bool) NodeExecutionParams {
	emailConfig := map[string]interface{}{"template_id": "tpl123"}
	if pool {
		emailConfig = senderPoolConfig(poolOf(domain.SenderPoolModeRandom, entry("sender-a", 50), entry("sender-b", 50)), nil)
	}
	return NodeExecutionParams{
		WorkspaceID: "ws1",
		Node: &domain.AutomationNode{
			ID:         "delay1",
			Type:       domain.NodeTypeDelay,
			NextNodeID: strPtr("email2"),
			Config: map[string]interface{}{
				"duration": 1,
				"unit":     "hours",
			},
		},
		Contact: &domain.ContactAutomation{
			ID:           "ca1",
			ContactEmail: "test@example.com",
		},
		Automation: &domain.Automation{
			ID: "auto1",
			Nodes: []*domain.AutomationNode{
				{ID: "email1", Type: domain.NodeTypeEmail, Config: emailConfig},
				{ID: "delay1", Type: domain.NodeTypeDelay, Config: map[string]interface{}{"duration": 1, "unit": "hours"}},
			},
		},
		ExecutionContext: map[string]interface{}{
			"email1": map[string]interface{}{
				"node_type":   "email",
				"message_id":  "ws1_msg1",
				"template_id": "tpl123",
				"queued":      true,
			},
		},
	}
}

// senderRejectBounced returns the message history record of a send that went out
// two hours ago and was bounced an hour later for reason.
func senderRejectBounced(reason string) *domain.MessageHistory {
	sentAt := time.Now().UTC().Add(-2 * time.Hour)
	bouncedAt := time.Now().UTC().Add(-1 * time.Hour)
	return &domain.MessageHistory{
		ID:             "ws1_msg1",
		SentAt:         sentAt,
		BouncedAt:      &bouncedAt,
		StatusInfo:     &reason,
		ChannelOptions: &domain.ChannelOptions{FromAddress: "promo@bird-sender.example"},
	}
}

// mockSenderRejectDelay wires the two repository reads a sender-reject decision
// needs: the journey's one email was sent (and bounced) and no queue row is held.
func mockSenderRejectDelay(ctrl *gomock.Controller, message *domain.MessageHistory) *DelayNodeExecutor {
	mockHistory := mocks.NewMockMessageHistoryRepository(ctrl)
	mockQueue := mocks.NewMockEmailQueueRepository(ctrl)
	mockHistory.EXPECT().GetSendTimes(gomock.Any(), "ws1", []string{"ws1_msg1"}).
		Return([]*domain.MessageHistory{message}, nil)
	mockQueue.EXPECT().GetBySourceAndContact(gomock.Any(), "ws1",
		domain.EmailQueueSourceAutomation, "auto1", "test@example.com").
		Return(nil, nil)
	return NewDelayNodeExecutor(mockHistory, mockQueue, nil)
}

func TestDelayNodeExecutor_SenderRejection(t *testing.T) {
	t.Run("a sender-side rejection sends the journey back to the email step, excluding the rejected sender", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		params := senderRejectDelayParams(true)
		executor := mockSenderRejectDelay(ctrl, senderRejectBounced(
			"hardbounce bird 550 5.7.26 Unauthenticated email from domain bird-sender.example"))

		result, err := executor.Execute(context.Background(), params)
		require.NoError(t, err)
		require.NotNil(t, result)

		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "email1", *result.NextNodeID, "the journey goes back to the step that sent the email")
		assert.Nil(t, result.ScheduledAt, "the step runs now, in this very tick")
		assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
		assert.Equal(t, "retry_sender_reject", result.Output["delay_from"])
		assert.Equal(t, "authentication_failed", result.Output["reject_reason"])
		assert.Equal(t, "bird-sender.example", result.Output["rejected_sender_domain"])
		assert.Equal(t, "email1", result.Output["retry_email_node"])
		assert.Equal(t, "ws1_msg1", result.Output["message_id"])
		assert.NotContains(t, result.Output, "test@example.com", "never the recipient")
		assert.False(t, result.SuppressLog)
		require.NotNil(t, params.Contact)
		assert.Equal(t, "promo@bird-sender.example",
			params.Contact.Context[senderRejectExcludeKey("email1")],
			"the rejected sender's address is kept for the step to exclude")
	})

	t.Run("a second sender-side rejection after the retry holds the journey hourly", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		params := senderRejectDelayParams(true)
		// The step's one retry is spent: its latest output says so.
		params.ExecutionContext["email1"] = map[string]interface{}{
			"node_type": "email", "message_id": "ws1_msg1", "sender_reject_retry": true,
		}
		executor := mockSenderRejectDelay(ctrl, senderRejectBounced(
			"hardbounce bird 550 5.7.1 Message rejected: SPF check failed"))

		result, err := executor.Execute(context.Background(), params)
		require.NoError(t, err)
		require.NotNil(t, result)

		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "delay1", *result.NextNodeID, "the journey stays on the delay node")
		require.NotNil(t, result.ScheduledAt)
		assert.WithinDuration(t, time.Now().UTC().Add(time.Hour), *result.ScheduledAt, time.Minute,
			"held journeys re-check hourly")
		assert.Equal(t, "held_sender_reject", result.Output["delay_from"])
		assert.Equal(t, "authentication_failed", result.Output["reject_reason"])
		assert.Equal(t, "bird-sender.example", result.Output["rejected_sender_domain"])
		assert.False(t, result.SuppressLog, "the first hold is a pass worth a history entry")
	})

	t.Run("an hourly re-check that finds the journey held exactly as it left it logs nothing", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		params := senderRejectDelayParams(true)
		params.ExecutionContext["email1"] = map[string]interface{}{
			"node_type": "email", "message_id": "ws1_msg1", "sender_reject_retry": true,
		}
		params.ExecutionContext["delay1"] = map[string]interface{}{
			"node_type": "delay", "delay_from": "held_sender_reject",
		}
		executor := mockSenderRejectDelay(ctrl, senderRejectBounced(
			"hardbounce bird 550 5.7.1 Message rejected: SPF check failed"))

		result, err := executor.Execute(context.Background(), params)
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, "held_sender_reject", result.Output["delay_from"])
		assert.True(t, result.SuppressLog, "a re-check is not a new pass on the node")
	})

	t.Run("a content rejection retries from another sender, marked to prefer another sender domain", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		params := senderRejectDelayParams(true)
		executor := mockSenderRejectDelay(ctrl, senderRejectBounced(
			"hardbounce unione err_spam_rejected: 554 5.7.1 [HM08] Message rejected due to local policy"))

		result, err := executor.Execute(context.Background(), params)
		require.NoError(t, err)
		require.NotNil(t, result)

		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "email1", *result.NextNodeID, "the journey goes back to the step that sent the email")
		assert.Nil(t, result.ScheduledAt, "the step runs now, in this very tick")
		assert.Equal(t, "retry_sender_reject", result.Output["delay_from"])
		assert.Equal(t, "content_rejected", result.Output["reject_reason"])
		assert.Equal(t, "bird-sender.example", result.Output["rejected_sender_domain"])
		assert.Equal(t, true, result.Output["content_rejected"],
			"the retry pass says the mail was rejected as content, for a per-day count")
		assert.Equal(t, "tpl123", result.Output["template_id"],
			"the mark names the template that was rejected")
		assert.Equal(t, "email1", result.Output["retry_email_node"])
		assert.Equal(t, "ws1_msg1", result.Output["message_id"])
		require.NotNil(t, params.Contact)
		assert.Equal(t, "promo@bird-sender.example",
			params.Contact.Context[senderRejectExcludeKey("email1")],
			"the rejected sender's address is kept for the step to exclude")
		assert.Equal(t, true, params.Contact.Context[senderRejectContentKey("email1")],
			"the retry is marked as a content one, so the step prefers a sender on another sender domain")
	})

	t.Run("a second content rejection after the retry advances with the mark, never holding", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		params := senderRejectDelayParams(true)
		// The step's one retry is spent: its latest output says so.
		params.ExecutionContext["email1"] = map[string]interface{}{
			"node_type": "email", "message_id": "ws1_msg1", "template_id": "tpl123", "sender_reject_retry": true,
		}
		executor := mockSenderRejectDelay(ctrl, senderRejectBounced(
			"hardbounce unione err_spam_rejected: 550 5.7.0 Rejected by spam filter"))

		result, err := executor.Execute(context.Background(), params)
		require.NoError(t, err)
		require.NotNil(t, result)

		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "email2", *result.NextNodeID, "a content rejection advances once its retry is spent")
		assert.Equal(t, "sent_at", result.Output["delay_from"])
		assert.Equal(t, true, result.Output["content_rejected"],
			"the advancing pass says the mail was rejected as content")
		assert.Equal(t, "tpl123", result.Output["template_id"],
			"the mark names the template that was rejected, for a per-day count")
		assert.Equal(t, "ws1_msg1", result.Output["message_id"])
		assert.NotContains(t, result.Output, "reject_reason", "a content rejection is not held, only counted")
		assert.NotContains(t, result.Output, "retry_email_node")
		require.NotNil(t, params.Contact)
		assert.NotContains(t, params.Contact.Context, senderRejectExcludeKey("email1"),
			"no second retry: the one is spent")
		assert.NotContains(t, params.Contact.Context, senderRejectContentKey("email1"))
	})

	t.Run("a content rejection with no pool on the step advances with the mark instead of holding", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		executor := mockSenderRejectDelay(ctrl, senderRejectBounced(
			"hardbounce unione err_spam_rejected: 550 5.7.0 Rejected by spam filter"))

		result, err := executor.Execute(context.Background(), senderRejectDelayParams(false))
		require.NoError(t, err)
		require.NotNil(t, result)

		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "email2", *result.NextNodeID, "a single sender cannot be swapped, and content never holds")
		assert.Equal(t, "sent_at", result.Output["delay_from"])
		assert.Equal(t, true, result.Output["content_rejected"])
	})

	t.Run("a bad-address bounce advances exactly as before", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		executor := mockSenderRejectDelay(ctrl, senderRejectBounced(
			"hardbounce unione 550 5.1.1 User unknown"))

		result, err := executor.Execute(context.Background(), senderRejectDelayParams(true))
		require.NoError(t, err)
		require.NotNil(t, result)

		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "email2", *result.NextNodeID)
		assert.Equal(t, "sent_at", result.Output["delay_from"])
		require.NotNil(t, result.ScheduledAt)
		assert.WithinDuration(t, time.Now().UTC(), *result.ScheduledAt, time.Minute)
	})

	t.Run("a deferral alone, even one naming the SPF domain, does nothing", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		// The message's only news is Gmail's 4.7.28 rate deferral (an err_will_retry
		// line): no bounced_at, so the 4.x.x codes are not judged at all — they
		// count only on a message whose final outcome is the hard bounce carrying
		// them.
		reason := "err_will_retry: 421 4.7.28 Gmail has detected an unusual rate of mail originating from your SPF domain [track.example.com 35]. To protect our users from spam, mail sent from your domain has been temporarily rate limited"
		sentAt := time.Now().UTC().Add(-2 * time.Hour)
		executor := mockSenderRejectDelay(ctrl, &domain.MessageHistory{
			ID:             "ws1_msg1",
			SentAt:         sentAt,
			StatusInfo:     &reason,
			ChannelOptions: &domain.ChannelOptions{FromAddress: "promo@bird-sender.example"},
		})

		result, err := executor.Execute(context.Background(), senderRejectDelayParams(true))
		require.NoError(t, err)
		require.NotNil(t, result)

		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "email2", *result.NextNodeID, "a deferral is no bounce: the delay advances")
		assert.Equal(t, "sent_at", result.Output["delay_from"])
		assert.NotContains(t, result.Output, "reject_reason")
	})

	t.Run("a delivered email advances as it does without this change", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		sentAt := time.Now().UTC().Add(-2 * time.Hour)
		executor := mockSenderRejectDelay(ctrl, &domain.MessageHistory{
			ID:             "ws1_msg1",
			SentAt:         sentAt,
			ChannelOptions: &domain.ChannelOptions{FromAddress: "promo@bird-sender.example"},
		})

		result, err := executor.Execute(context.Background(), senderRejectDelayParams(true))
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, "email2", *result.NextNodeID)
		assert.Equal(t, "sent_at", result.Output["delay_from"])
	})

	t.Run("an email step without a pool holds instead of retrying", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		executor := mockSenderRejectDelay(ctrl, senderRejectBounced(
			"hardbounce bird 550 5.7.26 Unauthenticated email from domain bird-sender.example"))

		result, err := executor.Execute(context.Background(), senderRejectDelayParams(false))
		require.NoError(t, err)
		require.NotNil(t, result)

		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "delay1", *result.NextNodeID, "a single sender cannot be swapped, so hold")
		assert.Equal(t, "held_sender_reject", result.Output["delay_from"])
		assert.Equal(t, "bird-sender.example", result.Output["rejected_sender_domain"])
	})

	t.Run("a sender-side rejection before the delay is due does not judge yet", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		params := senderRejectDelayParams(true)
		// A two-day delay: the send was two hours ago, so the delay is far from due
		// and the bounce (which may still be on its way) is judged when it is. The
		// journey stays on the delay node until then — scheduling the advance on the
		// next node would hand the journey to it without this node ever running
		// again, and the rejection would never be judged at all.
		params.Node.Config = map[string]interface{}{"duration": 2, "unit": "days"}
		executor := mockSenderRejectDelay(ctrl, senderRejectBounced(
			"hardbounce bird 550 5.7.26 Unauthenticated email from domain bird-sender.example"))

		result, err := executor.Execute(context.Background(), params)
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, "delay1", *result.NextNodeID, "the journey stays on the delay node until the delay is due")
		assert.Equal(t, "waiting_until_due", result.Output["delay_from"])
		require.NotNil(t, result.ScheduledAt)
		assert.True(t, result.ScheduledAt.After(time.Now().UTC().Add(23*time.Hour)),
			"the delay still counts from the send, undisturbed")
		assert.NotContains(t, result.Output, "reject_reason", "the bounce is not judged before the delay is due")
		assert.True(t, result.SuppressLog, "the waiting pass writes no node-execution row")
	})
}

// The email step's side of a sender-reject retry: the rejected sender is left out
// of the pool, nothing is sent when no other sender is left, and a successful
// retry carries the marker the delay reads to know the step's one retry is spent.
func TestEmailNodeExecutor_SenderRejectRetry(t *testing.T) {
	t.Run("the excluded sender is never picked", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(poolOf(domain.SenderPoolModeRandom, entry("sender-b", 50), entry("sender-second", 50)), nil)

		for i := 0; i < 50; i++ {
			journey := &domain.ContactAutomation{
				ID:           "ca-retry",
				ContactEmail: "retry@example.com",
				Context:      map[string]interface{}{senderRejectExcludeKey("email_node1"): "b@example.com"},
			}
			require.NoError(t, h.executeAs(executor, journey, "email_node1", config))
			assert.Equal(t, "second@example.com", h.entries[len(h.entries)-1].Payload.FromAddress,
				"pick %d: the rejected sender must not send again", i)
		}
	})

	t.Run("a content retry prefers a sender on another sender domain", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		// The owner's evidence shape: two senders on kp1.example, one on kp2.example.
		// The mail was rejected as content from kp1a, so the retry goes out from
		// kp2 — never from kp1b, whose domain is the one that was refused.
		config := senderPoolConfig(poolOf(domain.SenderPoolModeRandom,
			entry("kp1a", 34), entry("kp1b", 33), entry("kp2", 33)), nil)

		for i := 0; i < 50; i++ {
			journey := &domain.ContactAutomation{
				ID:           "ca-content-retry",
				ContactEmail: "content@example.com",
				Context: map[string]interface{}{
					senderRejectExcludeKey("email_node1"): "kp1a@kp1.example",
					senderRejectContentKey("email_node1"): true,
				},
			}
			require.NoError(t, h.executeAs(executor, journey, "email_node1", config))
			assert.Equal(t, "kp2@kp2.example", h.entries[len(h.entries)-1].Payload.FromAddress,
				"pick %d: the content retry must come from the sender on another sender domain", i)
		}
	})

	t.Run("with no sender on another domain, the content retry takes any other sender", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(poolOf(domain.SenderPoolModeRandom, entry("kp1a", 50), entry("kp1b", 50)), nil)

		for i := 0; i < 25; i++ {
			journey := &domain.ContactAutomation{
				ID:           "ca-content-same-domain",
				ContactEmail: "samedomain@example.com",
				Context: map[string]interface{}{
					senderRejectExcludeKey("email_node1"): "kp1a@kp1.example",
					senderRejectContentKey("email_node1"): true,
				},
			}
			require.NoError(t, h.executeAs(executor, journey, "email_node1", config))
			assert.Equal(t, "kp1b@kp1.example", h.entries[len(h.entries)-1].Payload.FromAddress,
				"pick %d: the only other sender sends when the pool has none on another domain", i)
		}
	})

	t.Run("a sender-side retry does not demand another sender domain", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		// Exclusion without the content mark: the rejection named the sender, not
		// the mail's domain, so the pool's own order picks any other sender —
		// here the sequential schedule's first turn, the other kp1 sender.
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("kp1a", 50), entry("kp1b", 50)), nil)
		journey := &domain.ContactAutomation{
			ID:           "ca-sender-side-retry",
			ContactEmail: "senderside@example.com",
			Context:      map[string]interface{}{senderRejectExcludeKey("email_node1"): "kp1a@kp1.example"},
		}
		require.NoError(t, h.executeAs(executor, journey, "email_node1", config))
		assert.Equal(t, "kp1b@kp1.example", h.entries[0].Payload.FromAddress,
			"the sender-side retry excludes the rejected sender and takes the pool's next turn")
	})

	t.Run("a sticky pool that placed the contact on the rejected sender places them on another", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSticky, entry("sender-b", 50), entry("sender-second", 50)), nil)

		// Where the pool places this contact without an exclusion...
		plain := newPoolExecutorHarness(t)
		require.NoError(t, plain.execute(plain.newExecutor(), "email_node1", config, "sticky@example.com"))
		placed := plain.entries[0].Payload.FromAddress

		excluded := "second@example.com"
		if placed == "second@example.com" {
			excluded = "b@example.com"
		}
		journey := &domain.ContactAutomation{
			ID:           "ca-sticky",
			ContactEmail: "sticky@example.com",
			Context:      map[string]interface{}{senderRejectExcludeKey("email_node1"): excluded},
		}
		require.NoError(t, h.executeAs(h.newExecutor(), journey, "email_node1", config))
		assert.NotEqual(t, excluded, h.entries[0].Payload.FromAddress,
			"the sender the pool would have stuck this contact on is the rejected one, so another is taken")
		assert.Equal(t, "sticky@example.com", h.entries[0].ContactEmail)
	})

	t.Run("with every other sender gone the step sends nothing and holds, without panicking", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		// sender-mailjet cannot serve marketing sends, so excluding sender-b leaves
		// nothing: the step must not fall back to the template's sender, whose
		// domain is the one the recipient just rejected.
		config := senderPoolConfig(poolOf(domain.SenderPoolModeRandom, entry("sender-b", 50), entry("sender-mailjet", 50)), nil)
		journey := &domain.ContactAutomation{
			ID:           "ca-starved",
			ContactEmail: "starved@example.com",
			Context:      map[string]interface{}{senderRejectExcludeKey("email_node1"): "b@example.com"},
		}

		result, err := executor.Execute(context.Background(), NodeExecutionParams{
			WorkspaceID: "ws1",
			Node:        &domain.AutomationNode{ID: "email_node1", Type: domain.NodeTypeEmail, NextNodeID: strPtr("next_node"), Config: config},
			Contact:     journey,
			ContactData: &domain.Contact{Email: "starved@example.com"},
			Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
		})
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Empty(t, h.entries, "nothing was sent")

		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "email_node1", *result.NextNodeID, "the step holds the journey on itself")
		require.NotNil(t, result.ScheduledAt)
		assert.WithinDuration(t, time.Now().UTC().Add(time.Hour), *result.ScheduledAt, time.Minute)
		assert.Equal(t, true, result.Output["skipped"])
		assert.Equal(t, "sender_reject_no_other_sender", result.Output["skip_reason"])
		assert.False(t, result.SuppressLog, "the first hold is a pass worth a history entry")

		// An hourly re-check that finds it held exactly as it left it logs nothing.
		params := NodeExecutionParams{
			WorkspaceID: "ws1",
			Node:        &domain.AutomationNode{ID: "email_node1", Type: domain.NodeTypeEmail, NextNodeID: strPtr("next_node"), Config: config},
			Contact:     journey,
			ContactData: &domain.Contact{Email: "starved@example.com"},
			Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
			ExecutionContext: map[string]interface{}{
				"email_node1": map[string]interface{}{"node_type": "email", "skip_reason": "sender_reject_no_other_sender"},
			},
		}
		result, err = executor.Execute(context.Background(), params)
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.True(t, result.SuppressLog, "a re-check is not a new pass on the node")
	})

	t.Run("a content retry with no other sender advances instead of holding, the one retry spent", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		// The same starved pool as above: sender-mailjet cannot serve marketing
		// sends, so excluding sender-b leaves nothing. A sender-side rejection holds
		// here; a content one never does.
		config := senderPoolConfig(poolOf(domain.SenderPoolModeRandom, entry("sender-b", 50), entry("sender-mailjet", 50)), nil)
		journey := &domain.ContactAutomation{
			ID:           "ca-content-starved",
			ContactEmail: "contentstarved@example.com",
			Context: map[string]interface{}{
				senderRejectExcludeKey("email_node1"): "b@example.com",
				senderRejectContentKey("email_node1"): true,
			},
		}

		result, err := executor.Execute(context.Background(), NodeExecutionParams{
			WorkspaceID: "ws1",
			Node:        &domain.AutomationNode{ID: "email_node1", Type: domain.NodeTypeEmail, NextNodeID: strPtr("next_node"), Config: config},
			Contact:     journey,
			ContactData: &domain.Contact{Email: "contentstarved@example.com"},
			Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
			ExecutionContext: map[string]interface{}{
				"email_node1": map[string]interface{}{"node_type": "email", "message_id": "ws1_msg1", "template_id": "tpl123", "queued": true},
			},
		})
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Empty(t, h.entries, "nothing was sent")

		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "next_node", *result.NextNodeID, "the journey moves on, it is not held on the step")
		assert.Nil(t, result.ScheduledAt, "no hourly re-check")
		assert.Equal(t, true, result.Output["skipped"])
		assert.Equal(t, "sender_reject_content_no_other_sender", result.Output["skip_reason"])
		assert.Equal(t, true, result.Output["sender_reject_retry"],
			"the one retry is spent, so the delay behind this step does not send the journey back again")
		assert.Equal(t, "ws1_msg1", result.Output["message_id"], "the delay judges the rejected message")
		assert.Equal(t, "tpl123", result.Output["template_id"])
		assert.NotContains(t, journey.Context, senderRejectExcludeKey("email_node1"), "the exclusion is cleared")
		assert.NotContains(t, journey.Context, senderRejectContentKey("email_node1"), "so is its content mark")
	})

	t.Run("a queued retry carries the marker and drops the exclusion and its content mark", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-b", 50), entry("sender-second", 50)), nil)
		journey := &domain.ContactAutomation{
			ID:           "ca-marker",
			ContactEmail: "marker@example.com",
			Context: map[string]interface{}{
				senderRejectExcludeKey("email_node1"): "sender@example.com",
				senderRejectContentKey("email_node1"): true,
			},
		}

		result, err := executor.Execute(context.Background(), NodeExecutionParams{
			WorkspaceID: "ws1",
			Node:        &domain.AutomationNode{ID: "email_node1", Type: domain.NodeTypeEmail, NextNodeID: strPtr("next_node"), Config: config},
			Contact:     journey,
			ContactData: &domain.Contact{Email: "marker@example.com"},
			Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
		})
		require.NoError(t, err)
		require.NotNil(t, result)

		assert.Equal(t, true, result.Output["sender_reject_retry"],
			"the delay reads this to know the step's one retry is spent")
		assert.NotContains(t, journey.Context, senderRejectExcludeKey("email_node1"),
			"the rejected sender is dropped once the email is queued")
		assert.NotContains(t, journey.Context, senderRejectContentKey("email_node1"),
			"the content mark of the retry is dropped with it")
		assert.Len(t, h.entries, 1)
	})

	t.Run("a step without an exclusion sends exactly as before", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		executor := h.newExecutor()
		config := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-b", 50), entry("sender-second", 50)), nil)

		journey := &domain.ContactAutomation{ID: "ca-plain", ContactEmail: "plain@example.com"}
		result, err := executor.Execute(context.Background(), NodeExecutionParams{
			WorkspaceID: "ws1",
			Node:        &domain.AutomationNode{ID: "email_node1", Type: domain.NodeTypeEmail, NextNodeID: strPtr("next_node"), Config: config},
			Contact:     journey,
			ContactData: &domain.Contact{Email: "plain@example.com"},
			Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
		})
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.NotContains(t, result.Output, "sender_reject_retry")
		assert.Len(t, h.entries, 1)
		assert.Equal(t, "b@example.com", h.entries[0].Payload.FromAddress, "the pool's first turn, undisturbed")
	})
}

// A sender-side rejection marks the contact bounced on its list like any bounce,
// but the bounce said the SENDER was refused, not the mailbox: the one retry the
// delay sends back goes out anyway. An opt-out or a complaint still stops it.
func TestEmailNodeExecutor_SenderRejectRetry_BouncedListStatus(t *testing.T) {
	paramsWithStatus := func(status domain.ContactListStatus, excluded bool) (NodeExecutionParams, *gomock.Controller, *mocks.MockContactListRepository) {
		ctrl := gomock.NewController(t)
		params := NodeExecutionParams{
			WorkspaceID: "ws1",
			Node: &domain.AutomationNode{
				ID:         "email_node1",
				Type:       domain.NodeTypeEmail,
				NextNodeID: strPtr("next_node"),
				Config:     map[string]interface{}{"template_id": "tpl123"},
			},
			Contact: &domain.ContactAutomation{
				ID:           "ca1",
				ContactEmail: "recipient@example.com",
				Context:      map[string]interface{}{},
			},
			ContactData: &domain.Contact{Email: "recipient@example.com"},
			Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
		}
		if excluded {
			params.Contact.Context[senderRejectExcludeKey("email_node1")] = "sender@example.com"
		}
		return params, ctrl, mocks.NewMockContactListRepository(ctrl)
	}

	t.Run("a bounced contact still gets the one sender-reject retry", func(t *testing.T) {
		params, ctrl, mockContactListRepo := paramsWithStatus(domain.ContactListStatusBounced, true)
		defer ctrl.Finish()
		mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
		mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mockListRepo := mocks.NewMockListRepository(ctrl)
		mockLogger := setupMockLoggerForNodeExecutor(ctrl)

		executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, mockListRepo, mockContactListRepo, "https://api.example.com", mockLogger)

		mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), "ws1").Return(createTestWorkspaceWithEmailProvider(), nil)
		mockTemplateRepo.EXPECT().GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).
			Return(createTestTemplateWithCategory("marketing"), nil)
		mockContactListRepo.EXPECT().
			GetContactListIncludingRemoved(gomock.Any(), "ws1", "recipient@example.com", "list1").
			Return(&domain.ContactList{Email: "recipient@example.com", ListID: "list1", Status: domain.ContactListStatusBounced}, nil)
		mockListRepo.EXPECT().GetListByID(gomock.Any(), "ws1", "list1").
			Return(&domain.List{ID: "list1", Name: "Test List"}, nil)
		mockEmailQueueRepo.EXPECT().Enqueue(gomock.Any(), "ws1", gomock.Any()).Return(nil)

		result, err := executor.Execute(context.Background(), params)
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, "next_node", *result.NextNodeID)
		assert.Equal(t, domain.ContactAutomationStatusActive, result.Status)
		assert.Equal(t, true, result.Output["sender_reject_retry"])
	})

	t.Run("a complained contact gets no retry", func(t *testing.T) {
		params, ctrl, mockContactListRepo := paramsWithStatus(domain.ContactListStatusComplained, true)
		defer ctrl.Finish()
		mockEmailQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
		mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mocks.NewMockListRepository(ctrl)
		mockLogger := setupMockLoggerForNodeExecutor(ctrl)

		executor := NewEmailNodeExecutor(mockEmailQueueRepo, mockTemplateRepo, mockWorkspaceRepo, nil, mockContactListRepo, "https://api.example.com", mockLogger)

		mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), "ws1").Return(createTestWorkspaceWithEmailProvider(), nil)
		mockTemplateRepo.EXPECT().GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).
			Return(createTestTemplateWithCategory("marketing"), nil)
		mockContactListRepo.EXPECT().
			GetContactListIncludingRemoved(gomock.Any(), "ws1", "recipient@example.com", "list1").
			Return(&domain.ContactList{Email: "recipient@example.com", ListID: "list1", Status: domain.ContactListStatusComplained}, nil)

		result, err := executor.Execute(context.Background(), params)
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, domain.ContactAutomationStatusExited, result.Status)
		require.NotNil(t, result.ExitReason)
		assert.Equal(t, "complained", *result.ExitReason)
	})
}

// TestContentRetryWithNoOtherSender_JourneyAdvances wires the two ends of the
// content retry together: the delay sends the journey back to the email step, the
// step has no other sender and advances, and the delay behind it then finds the
// retry spent and advances with the content mark — it does not send the journey
// back again (a loop) and nothing holds it.
func TestContentRetryWithNoOtherSender_JourneyAdvances(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	// 1. The journey as the delay left it after judging the content rejection.
	journey := &domain.ContactAutomation{
		ID:           "ca-wired",
		ContactEmail: "test@example.com",
		Context: map[string]interface{}{
			senderRejectExcludeKey("email1"): "b@example.com",
			senderRejectContentKey("email1"): true,
		},
	}
	h := newPoolExecutorHarness(t)
	poolConfig := senderPoolConfig(poolOf(domain.SenderPoolModeRandom, entry("sender-b", 50), entry("sender-mailjet", 50)), nil)
	stepResult, err := h.newExecutor().Execute(context.Background(), NodeExecutionParams{
		WorkspaceID: "ws1",
		Node:        &domain.AutomationNode{ID: "email1", Type: domain.NodeTypeEmail, NextNodeID: strPtr("delay1"), Config: poolConfig},
		Contact:     journey,
		ContactData: &domain.Contact{Email: "test@example.com"},
		Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
		ExecutionContext: map[string]interface{}{
			"email1": map[string]interface{}{"node_type": "email", "message_id": "ws1_msg1", "template_id": "tpl123", "queued": true},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, stepResult.NextNodeID)
	require.Equal(t, "delay1", *stepResult.NextNodeID)
	require.Empty(t, h.entries)

	// 2. The delay runs again with that output as the step's latest, and the
	// same rejected message still the newest email of the journey.
	params := senderRejectDelayParams(true)
	params.Contact = journey
	params.ExecutionContext["email1"] = map[string]interface{}(stepResult.Output)
	executor := mockSenderRejectDelay(ctrl, senderRejectBounced(
		"hardbounce unione err_spam_rejected: 554 5.7.1 [HM08] Message rejected due to local policy"))

	result, err := executor.Execute(context.Background(), params)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.NotNil(t, result.NextNodeID)
	assert.Equal(t, "email2", *result.NextNodeID, "the delay advances: no second trip back to the step")
	assert.Equal(t, "sent_at", result.Output["delay_from"], "and does not hold")
	assert.Equal(t, true, result.Output["content_rejected"])
	assert.Equal(t, "tpl123", result.Output["template_id"])
	assert.Equal(t, "ws1_msg1", result.Output["message_id"])
	assert.NotContains(t, result.Output, "retry_email_node")
}
