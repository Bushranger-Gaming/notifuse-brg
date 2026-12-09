package service

import (
	"context"
	"errors"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

// The save-time check of the sender pool of an automation email step: its shape, then that each
// sender is on an email integration of the workspace that can send marketing email, answered as a
// ValidationError the handlers turn into a 400 that says which step and which sender.
func TestAutomationService_EmailNodeSenderPools(t *testing.T) {
	const workspaceID = "workspace-123"

	newWorkspace := func(marketingProviderID string) *domain.Workspace {
		return &domain.Workspace{
			ID:       workspaceID,
			Settings: domain.WorkspaceSettings{MarketingEmailProviderID: marketingProviderID},
			Integrations: domain.Integrations{
				{ID: "mkt", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
					Kind:    domain.EmailProviderKindSMTP,
					Senders: []domain.EmailSender{{ID: "sender-marketing", Email: "marketing@example.com", Name: "Marketing", IsDefault: true}},
				}},
				{ID: "other", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
					Kind: domain.EmailProviderKindSMTP,
					Senders: []domain.EmailSender{
						{ID: "sender-other", Email: "other@example.com", Name: "Other", IsDefault: true},
						{ID: "sender-other-b", Email: "other-b@example.com", Name: "Other B"},
					},
				}},
				{ID: "mailjet", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
					Kind:    domain.EmailProviderKindMailjet,
					Senders: []domain.EmailSender{{ID: "sender-mailjet", Email: "mailjet@example.com", Name: "Mailjet", IsDefault: true}},
				}},
			},
		}
	}

	// workspace is what the workspace repo returns; nil expects no read at all
	newService := func(t *testing.T, workspace *domain.Workspace) (*AutomationService, *mocks.MockAutomationRepository, context.Context) {
		t.Helper()
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)
		repo := mocks.NewMockAutomationRepository(ctrl)
		auth := mocks.NewMockAuthService(ctrl)
		workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
		ctx := context.Background()
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).
			Return(ctx, &domain.User{}, automationTransitionUserWorkspace(workspaceID), nil).AnyTimes()
		if workspace != nil {
			// One read for the whole save, however many nodes carry a pool
			workspaceRepo.EXPECT().GetByID(gomock.Any(), workspaceID).Return(workspace, nil).Times(1)
		}
		return NewAutomationService(repo, auth, workspaceRepo, pkgmocks.NewMockLogger(ctrl), false), repo, ctx
	}

	withEmailNodes := func(configs ...map[string]interface{}) *domain.Automation {
		automation := createTestAutomationService("auto-123", workspaceID)
		trigger := createTestAutomationNodeService("node-root", automation.ID, domain.NodeTypeTrigger)
		trigger.NextNodeID = strPtr("node-email")
		automation.Nodes = []*domain.AutomationNode{trigger}
		for i, config := range configs {
			node := createTestAutomationNodeService("node-email", automation.ID, domain.NodeTypeEmail)
			if i > 0 {
				node.ID = "node-email-" + string(rune('a'+i))
			}
			node.Config = config
			automation.Nodes = append(automation.Nodes, node)
		}
		return automation
	}
	pool := func(mode domain.SenderPoolMode, entries ...domain.SenderPoolEntry) map[string]interface{} {
		return senderPoolConfig(poolOf(mode, entries...), nil)
	}

	t.Run("create accepts", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			workspace *domain.Workspace
			config    map[string]interface{}
		}{
			{"a pool of senders of two integrations", newWorkspace("mkt"), pool(domain.SenderPoolModeSequential, entry("sender-marketing", 40), entry("sender-other", 60))},
			{"a random pool", newWorkspace("mkt"), pool(domain.SenderPoolModeRandom, entry("sender-marketing", 99), entry("sender-other", 1))},
			{"a sticky pool", newWorkspace("mkt"), pool(domain.SenderPoolModeSticky, entry("sender-marketing", 50), entry("sender-other", 50))},
			// The pool replaces the step's own sender
			{"a pool beside a sender that is gone, which the pool replaced", newWorkspace("mkt"), senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-marketing", 50), entry("sender-other", 50)), map[string]interface{}{"sender_id": "sender-gone"})},
			// A step that names an integration sends through it: its pool is of that integration's senders
			{"a pool of the senders of the integration the step names", newWorkspace("mkt"), senderPoolConfig(poolOf(domain.SenderPoolModeRandom, entry("sender-other", 50), entry("sender-other-b", 50)), map[string]interface{}{"integration_id": "other"})},
		} {
			t.Run(tc.name, func(t *testing.T) {
				service, repo, ctx := newService(t, tc.workspace)
				automation := withEmailNodes(tc.config)
				repo.EXPECT().Create(ctx, workspaceID, automation).Return(nil)

				require.NoError(t, service.Create(ctx, workspaceID, automation))
				assert.Contains(t, automation.Nodes[1].Config, "sender_pool", "the pool is stored with the step")
			})
		}
	})

	t.Run("create drops the sender the pool replaced, whatever the case of its key, and leaves other steps alone", func(t *testing.T) {
		service, repo, ctx := newService(t, newWorkspace("mkt"))
		pooled := senderPoolConfig(poolOf(domain.SenderPoolModeSequential, entry("sender-marketing", 50), entry("sender-other", 50)), map[string]interface{}{"sender_id": "sender-gone", "SENDER_ID": "sender-gone-too", "integration_id": ""})
		single := map[string]interface{}{"template_id": "tpl-1", "sender_id": "sender-marketing"}
		automation := withEmailNodes(pooled, single)
		repo.EXPECT().Create(ctx, workspaceID, automation).Return(nil)

		require.NoError(t, service.Create(ctx, workspaceID, automation))

		stored := automation.Nodes[1].Config
		assert.Contains(t, stored, "sender_pool")
		assert.NotContains(t, stored, "sender_id", "the sender the pool replaced is not kept")
		assert.NotContains(t, stored, "SENDER_ID")
		assert.Equal(t, "tpl-1", automation.Nodes[2].Config["template_id"])
		assert.Equal(t, "sender-marketing", automation.Nodes[2].Config["sender_id"], "a step without a pool keeps its sender")
	})

	t.Run("create reads the workspace once for several steps with a pool", func(t *testing.T) {
		service, repo, ctx := newService(t, newWorkspace("mkt"))
		automation := withEmailNodes(
			pool(domain.SenderPoolModeSequential, entry("sender-marketing", 40), entry("sender-other", 60)),
			pool(domain.SenderPoolModeSticky, entry("sender-marketing", 10), entry("sender-other", 90)),
		)
		repo.EXPECT().Create(ctx, workspaceID, automation).Return(nil)

		require.NoError(t, service.Create(ctx, workspaceID, automation))
	})

	t.Run("create refuses", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			workspace *domain.Workspace
			config    map[string]interface{}
			wantInMsg []string
		}{
			{"a sender nobody owns", newWorkspace("mkt"), pool(domain.SenderPoolModeSequential, entry("sender-marketing", 50), entry("sender-gone", 50)), []string{"node-email", "sender_pool", "sender-gone"}},
			{"a sender only a transactional-only integration owns", newWorkspace("mkt"), pool(domain.SenderPoolModeSequential, entry("sender-marketing", 50), entry("sender-mailjet", 50)), []string{"node-email", "sender_pool", "sender-mailjet", "cannot send marketing email"}},
			{"a pool with a sender the integration the step names does not own", newWorkspace("mkt"), senderPoolConfig(poolOf(domain.SenderPoolModeRandom, entry("sender-other", 50), entry("sender-marketing", 50)), map[string]interface{}{"integration_id": "other"}), []string{"node-email", "sender_pool", "sender-marketing"}},
			{"a pool on an integration the workspace does not have", newWorkspace("mkt"), senderPoolConfig(poolOf(domain.SenderPoolModeRandom, entry("sender-other", 50), entry("sender-other-b", 50)), map[string]interface{}{"integration_id": "missing"}), []string{"node-email", "missing"}},
			{"a pool on an integration that cannot send marketing email", newWorkspace("mkt"), senderPoolConfig(poolOf(domain.SenderPoolModeRandom, entry("sender-mailjet", 50), entry("sender-other", 50)), map[string]interface{}{"integration_id": "mailjet"}), []string{"node-email", "mailjet", "cannot send marketing email"}},
			{"a pool when no marketing provider is configured", newWorkspace(""), pool(domain.SenderPoolModeSequential, entry("sender-marketing", 50), entry("sender-other", 50)), []string{"node-email", "sender pool", "no marketing email provider"}},
			// The shape is checked before the workspace is read
			{"weights that do not add up to a hundred", nil, pool(domain.SenderPoolModeSequential, entry("sender-marketing", 50), entry("sender-other", 40)), []string{"node-email", "sender_pool", "the weights must add up to 100, they add up to 90"}},
			{"a single sender", nil, pool(domain.SenderPoolModeRandom, entry("sender-marketing", 100)), []string{"node-email", "between 2 and 50 senders, got 1"}},
			{"the same sender twice", nil, pool(domain.SenderPoolModeSticky, entry("sender-marketing", 50), entry("sender-marketing", 50)), []string{"node-email", "listed twice"}},
			{"a zero weight", nil, pool(domain.SenderPoolModeSticky, entry("sender-marketing", 0), entry("sender-other", 100)), []string{"node-email", "whole percent from 1 to 100"}},
			{"an unknown mode", nil, pool("shuffle", entry("sender-marketing", 50), entry("sender-other", 50)), []string{"node-email", "mode must be"}},
			{"no mode", nil, pool("", entry("sender-marketing", 50), entry("sender-other", 50)), []string{"node-email", "mode must be"}},
			// A value of the wrong type would otherwise be saved and then fail every run of the step
			{"a weight that is not a whole number", nil, map[string]interface{}{"template_id": "tpl-1", "sender_pool": map[string]interface{}{
				"mode": "random", "senders": []interface{}{
					map[string]interface{}{"sender_id": "sender-marketing", "weight": 40.5},
					map[string]interface{}{"sender_id": "sender-other", "weight": 59.5},
				},
			}}, []string{"node-email", "weight"}},
			{"a pool that is not an object", nil, map[string]interface{}{"template_id": "tpl-1", "sender_pool": "sender-marketing"}, []string{"node-email", "sender_pool"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				service, _, ctx := newService(t, tc.workspace)

				// No repo.Create expectation: gomock fails the test if it is called.
				err := service.Create(ctx, workspaceID, withEmailNodes(tc.config))

				var validationErr domain.ValidationError
				require.True(t, errors.As(err, &validationErr), "want a ValidationError, got %v", err)
				for _, want := range tc.wantInMsg {
					assert.Contains(t, validationErr.Message, want)
				}
			})
		}
	})

	t.Run("update refuses a pool with a sender the workspace does not have", func(t *testing.T) {
		service, _, ctx := newService(t, newWorkspace("mkt"))
		req := decodeUpdateAutomationRequest(t, `{
			"workspace_id": "workspace-123",
			"automation": {
				"id": "auto-123",
				"workspace_id": "workspace-123",
				"name": "Wrong pool",
				"status": "draft",
				"list_id": "list-123",
				"trigger": {"event_kind": "email.opened", "frequency": "once"},
				"root_node_id": "node-root",
				"nodes": [
					{"id": "node-root", "automation_id": "auto-123", "type": "trigger", "config": {}, "next_node_id": "node-email"},
					{"id": "node-email", "automation_id": "auto-123", "type": "email", "config": {"template_id": "tpl-1", "sender_pool": {"mode": "sticky", "senders": [
						{"sender_id": "sender-marketing", "weight": 70}, {"sender_id": "sender-gone", "weight": 30}
					]}}}
				]
			}
		}`)
		require.NoError(t, req.Validate())

		// No GetByID or UpdateIfStatus expectation: the check runs before the stored row is read
		err := service.Update(ctx, workspaceID, req.Automation)

		var validationErr domain.ValidationError
		require.True(t, errors.As(err, &validationErr), "want a ValidationError, got %v", err)
		assert.Contains(t, validationErr.Message, "node-email")
		assert.Contains(t, validationErr.Message, "sender-gone")
	})

	t.Run("a step without a pool is checked exactly as before", func(t *testing.T) {
		service, _, ctx := newService(t, newWorkspace("mkt"))

		err := service.Create(ctx, workspaceID, withEmailNodes(map[string]interface{}{"template_id": "tpl-1", "sender_id": "sender-gone"}))

		var validationErr domain.ValidationError
		require.True(t, errors.As(err, &validationErr), "want a ValidationError, got %v", err)
		assert.Contains(t, validationErr.Message, "sender-gone")
		assert.NotContains(t, validationErr.Message, "sender_pool")
	})
}
