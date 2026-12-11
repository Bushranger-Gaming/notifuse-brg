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

// The sender state, through the pool pick that chooses who a step's mail goes from: a
// held domain's senders are never picked, the pool falls back to its other senders, and
// a pool left with none eligible waits — the step is never failed for a hold.

// stateWorkspace is a workspace whose every sender sits on a domain of its own, so a
// pool of two is a pool of two domains: one that can be held without the other.
func stateWorkspace() *domain.Workspace {
	workspace := createTestWorkspaceWithEmailProvider()
	workspace.Integrations[0].EmailProvider.Senders = []domain.EmailSender{
		{ID: "sender-one", Email: "one@bird.example", Name: "One", IsDefault: true},
		{ID: "sender-two", Email: "two@live.example", Name: "Two"},
	}
	return workspace
}

// stateRecord answers what the pick reads of one domain: its record, and the sends it
// has already made today (which the cap is counted against, across every integration
// the domain sends from).
func stateRecord(t *testing.T, executor *EmailNodeExecutor, records []domain.SenderDomain, sends map[string][]time.Time) {
	t.Helper()
	ctrl := gomock.NewController(t)
	repo := mocks.NewMockSenderDomainRepository(ctrl)
	repo.EXPECT().List(gomock.Any(), gomock.Any()).Return(records, nil).AnyTimes()
	repo.EXPECT().SendTimesSince(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, domains []string, _ time.Time) (map[string][]time.Time, error) {
			read := map[string][]time.Time{}
			for _, name := range domains {
				read[name] = sends[name]
			}
			return read, nil
		}).AnyTimes()
	executor.SetSenderDomainRepo(repo)
}

// held is a record held by a person, with the reason they gave.
func held(name, reason string) domain.SenderDomain {
	return domain.SenderDomain{Domain: name, DailyCap: 480,
		State: domain.SenderDomainStateHeldManual, StateReason: &reason, StateBy: "user-7"}
}

func TestEmailNodeExecutor_SenderDomainHeldInThePoolPick(t *testing.T) {
	poolConfig := func(mode domain.SenderPoolMode, one, two int) map[string]interface{} {
		return senderPoolConfig(poolOf(mode, entry("sender-one", one), entry("sender-two", two)), nil)
	}

	t.Run("a held sender is never picked, the pool falls back to the other eligible senders", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		h.workspace = stateWorkspace()
		executor := h.newExecutor()
		// The heavy sender's domain is held: without the hold, its weight takes the
		// first turn of the sequence, so every one of these sends would have gone from
		// it — the record is the only thing that tells the pick the domain is held.
		stateRecord(t, executor, []domain.SenderDomain{
			held("bird.example", "Bird refusing logins, 11 Dec"),
			{Domain: "live.example", DailyCap: 480, State: domain.SenderDomainStateActive},
		}, map[string][]time.Time{"bird.example": nil, "live.example": nil})

		h.executeMany(executor, "email_node1", poolConfig(domain.SenderPoolModeSequential, 70, 30), "contact", 0, 10)

		require.Len(t, h.entries, 10)
		byFrom := map[string]int{}
		for _, queued := range h.entries {
			byFrom[queued.Payload.FromAddress]++
		}
		assert.Equal(t, map[string]int{"two@live.example": 10}, byFrom,
			"the held domain's sender never sent one; the live sender carried the whole pool")
	})

	t.Run("all senders held: the step waits and looks again later, it never fails", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		h.workspace = stateWorkspace()
		executor := h.newExecutor()
		stateRecord(t, executor, []domain.SenderDomain{
			held("bird.example", "Bird refusing logins, 11 Dec"),
			held("live.example", "cap moved to another sender"),
		}, nil)

		result, err := executor.Execute(context.Background(), NodeExecutionParams{
			WorkspaceID: "ws1",
			Node: &domain.AutomationNode{ID: "email_node1", Type: domain.NodeTypeEmail, NextNodeID: strPtr("next_node"),
				Config: poolConfig(domain.SenderPoolModeSequential, 70, 30)},
			Contact:     &domain.ContactAutomation{ID: "ca-1", ContactEmail: "contact@example.com"},
			ContactData: &domain.Contact{Email: "contact@example.com"},
			Automation:  &domain.Automation{ID: "auto1", Name: "A", ListID: "list1"},
		})

		require.NoError(t, err, "a hold never fails the journey")
		require.NotNil(t, result)
		assert.Empty(t, h.entries, "nothing was queued from a pool with no sender that may send")
		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "email_node1", *result.NextNodeID, "the step waits on itself")
		require.NotNil(t, result.ScheduledAt)
		assert.True(t, result.ScheduledAt.After(time.Now()), "re-checked later, with the delay's own backoff")
		assert.Equal(t, "sender_domain_not_eligible", result.Output["skip_reason"])
		assert.Equal(t, true, result.Output["skipped"])
	})

	t.Run("a domain over its day cap, counted across two integrations, caps the pool whole", func(t *testing.T) {
		// Both senders of the pool sit on ONE domain, on two integrations: the domain's
		// cap is one number for both, and the day already holds one send of each — two
		// of a cap of two, so no sender of the pool may send today, from either
		// integration.
		h := newPoolExecutorHarness(t)
		h.workspace = createTestWorkspaceWithEmailProvider()
		h.workspace.Integrations[0].EmailProvider.Senders = nil
		h.workspace.Integrations = append(h.workspace.Integrations,
			domain.Integration{ID: "integration-2", Name: "Second", Type: domain.IntegrationTypeEmail,
				EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 20,
					Senders: []domain.EmailSender{{ID: "sender-a", Email: "a@shared.example", Name: "A", IsDefault: true}}}},
			domain.Integration{ID: "integration-3", Name: "Third", Type: domain.IntegrationTypeEmail,
				EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 30,
					Senders: []domain.EmailSender{{ID: "sender-b", Email: "b@shared.example", Name: "B", IsDefault: true}}}})
		executor := h.newExecutor()
		sentToday := time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)
		stateRecord(t, executor, []domain.SenderDomain{
			{Domain: "shared.example", DailyCap: 2, State: domain.SenderDomainStateActive},
		}, map[string][]time.Time{"shared.example": {sentToday, sentToday}})

		result, err := executor.Execute(context.Background(), NodeExecutionParams{
			WorkspaceID: "ws1",
			Node: &domain.AutomationNode{ID: "email_node1", Type: domain.NodeTypeEmail, NextNodeID: strPtr("next_node"),
				Config: senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-a", 50), entry("sender-b", 50)), nil)},
			Contact:     &domain.ContactAutomation{ID: "ca-1", ContactEmail: "contact@example.com"},
			ContactData: &domain.Contact{Email: "contact@example.com"},
			Automation:  &domain.Automation{ID: "auto1", Name: "A", ListID: "list1"},
		})

		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Empty(t, h.entries, "the domain's day is spent across both integrations; no sender may send today")
		assert.Equal(t, "sender_domain_not_eligible", result.Output["skip_reason"])
	})
}