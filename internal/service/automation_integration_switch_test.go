package service

import (
	"context"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The integration's on/off switch, through the pool pick that chooses who a step's mail goes
// from: the senders of a switched-off integration are left out like a held domain's, the
// others share the volume, and a pool left with none waits — with the switch named — never
// failing the journey.

// switchPoolWorkspace is a workspace whose marketing integration owns sender-one, and whose
// second integration owns sender-two: a pool of both senders spans two integrations, either
// of which can be switched off without the other.
func switchPoolWorkspace(secondEnabled bool) *domain.Workspace {
	workspace := createTestWorkspaceWithEmailProvider()
	workspace.Integrations[0].EmailProvider.Senders = []domain.EmailSender{
		{ID: "sender-one", Email: "one@marketing.example", Name: "One", IsDefault: true},
	}
	second := domain.Integration{ID: "integration-2", Name: "Second", Type: domain.IntegrationTypeEmail,
		EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 20,
			Senders: []domain.EmailSender{{ID: "sender-two", Email: "two@second.example", Name: "Two", IsDefault: true}}}}
	second.Enabled = &secondEnabled
	workspace.Integrations = append(workspace.Integrations, second)
	return workspace
}

func TestEmailNodeExecutor_IntegrationOffInThePoolPick(t *testing.T) {
	poolConfig := func(mode domain.SenderPoolMode, one, two int) map[string]interface{} {
		return senderPoolConfig(poolOf(mode, entry("sender-one", one), entry("sender-two", two)), nil)
	}

	t.Run("a switched-off integration's senders are never picked, the others share the volume", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		h.workspace = switchPoolWorkspace(false)
		executor := h.newExecutor()

		// Sequential 70/30: without the switch, sender-two's turns are scattered through
		// the sequence; with the second integration off, every send goes from sender-one.
		h.executeMany(executor, "email_node1", poolConfig(domain.SenderPoolModeSequential, 30, 70), "contact", 0, 10)

		require.Len(t, h.entries, 10)
		byFrom := map[string]int{}
		for _, queued := range h.entries {
			byFrom[queued.Payload.FromAddress]++
		}
		assert.Equal(t, map[string]int{"one@marketing.example": 10}, byFrom,
			"the switched-off integration's sender never sent one; the marketing integration's sender carried the whole pool")
	})

	t.Run("every integration off: the step waits hourly with skip_reason integration_off, it never fails", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		h.workspace = switchPoolWorkspace(false)
		off := false
		h.workspace.Integrations[0].Enabled = &off
		executor := h.newExecutor()

		result, err := executor.Execute(context.Background(), NodeExecutionParams{
			WorkspaceID: "ws1",
			Node: &domain.AutomationNode{ID: "email_node1", Type: domain.NodeTypeEmail, NextNodeID: strPtr("next_node"),
				Config: poolConfig(domain.SenderPoolModeSequential, 70, 30)},
			Contact:     &domain.ContactAutomation{ID: "ca-1", ContactEmail: "contact@example.com"},
			ContactData: &domain.Contact{Email: "contact@example.com"},
			Automation:  &domain.Automation{ID: "auto1", Name: "A", ListID: "list1"},
		})

		require.NoError(t, err, "a switched-off integration never fails the journey")
		require.NotNil(t, result)
		assert.Empty(t, h.entries, "nothing was queued from a pool with no integration that may send")
		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "email_node1", *result.NextNodeID, "the step waits on itself")
		require.NotNil(t, result.ScheduledAt)
		assert.WithinDuration(t, time.Now().Add(time.Hour), *result.ScheduledAt, time.Minute,
			"re-checked in an hour, as a held step is")
		assert.Equal(t, "integration_off", result.Output["skip_reason"])
		assert.Equal(t, true, result.Output["skipped"])
	})

	t.Run("a held-out step held again by the switch: the re-check is not re-logged", func(t *testing.T) {
		// The previous pass said integration_off; the journey's own context carries it, so
		// the next pass that finds the same thing writes no second history row.
		assert.True(t, emailStepAlreadyHeldFor(map[string]interface{}{
			"email_node1": map[string]interface{}{"skip_reason": "integration_off"},
		}, "email_node1", "integration_off"))
	})
}
