package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// allTargeted matches the groups a retry hands back to be requeued when every one of them goes to
// the same integration.
type allTargeted string

func (m allTargeted) Matches(x interface{}) bool {
	routes, ok := x.([]domain.EmailQueueRetryRoute)
	if !ok || len(routes) == 0 {
		return false
	}
	for _, route := range routes {
		if route.TargetIntegrationID != string(m) {
			return false
		}
	}
	return true
}

func (m allTargeted) String() string {
	return fmt.Sprintf("is a list of groups that all go back to %s", string(m))
}

// expectRetryRoutes sets up the read of the abandoned groups of a broadcast that every retry starts
// with. listed are the groups the queue holds.
func expectRetryRoutes(d *broadcastSvcDeps, workspaceID, broadcastID string, listed []domain.EmailQueueRetryRoute) {
	d.emailQueueRepo.EXPECT().ListTerminallyFailedRoutes(gomock.Any(), workspaceID, domain.EmailQueueSourceBroadcast, broadcastID).
		Return(listed, nil)
}

// routedRetryWorkspace has the marketing integration "integration-1" (SMTP, two senders) and a
// second SMTP integration "integration-2" that owns one sender with a limit of its own, so a
// broadcast sent with that sender has rows queued on both.
func routedRetryWorkspace(id string) *domain.Workspace {
	return &domain.Workspace{
		ID:       id,
		Settings: domain.WorkspaceSettings{MarketingEmailProviderID: "integration-1"},
		Integrations: domain.Integrations{
			{
				ID:   "integration-1",
				Type: domain.IntegrationTypeEmail,
				EmailProvider: domain.EmailProvider{
					Kind:               domain.EmailProviderKindSMTP,
					RateLimitPerMinute: 60,
					Senders: []domain.EmailSender{
						{ID: "sender-a-default", Email: "default@example.com", Name: "Default", IsDefault: true},
						{ID: "sender-a-news", Email: "news@example.com", Name: "News"},
					},
				},
			},
			{
				ID:   "integration-2",
				Type: domain.IntegrationTypeEmail,
				EmailProvider: domain.EmailProvider{
					Kind:               domain.EmailProviderKindSMTP,
					RateLimitPerMinute: 600,
					Senders: []domain.EmailSender{
						{ID: "sender-b", Email: "offers@example.com", Name: "Offers", IsDefault: true},
					},
				},
			},
		},
	}
}

// TestBroadcastService_RetryFailedRecipients_SendsEachRowOnlyThroughAnIntegrationThatOwnsItsFrom
// pins what a retry asks the queue for. A row queued on integration B carries B's From, and a
// variation's override is a sender only B has: the retry must leave it on B instead of moving every
// row of the broadcast to the marketing integration, and a row whose integration is gone must go to
// the integration that owns its From now, or stay failed. A From is never sent through an
// integration that does not own it.
func TestBroadcastService_RetryFailedRecipients_SendsEachRowOnlyThroughAnIntegrationThatOwnsItsFrom(t *testing.T) {
	type outcome struct {
		route  domain.EmailQueueRetryRoute
		target string // "" stays failed
	}

	retry := func(t *testing.T, workspace *domain.Workspace, template *domain.Template, listed []domain.EmailQueueRetryRoute, want []outcome) {
		t.Helper()
		d := setupBroadcastSvc(t)
		defer d.ctrl.Finish()

		ctx := context.Background()
		req := &domain.RetryFailedBroadcastRequest{WorkspaceID: "w1", ID: "b1"}
		authOK(d.authService, ctx, req.WorkspaceID)

		b := testBroadcast("w1", "b1")
		b.Status = domain.BroadcastStatusProcessed
		d.repo.EXPECT().GetBroadcast(gomock.Any(), req.WorkspaceID, req.ID).Return(b, nil)
		d.emailQueueRepo.EXPECT().GetSourceCounts(gomock.Any(), req.WorkspaceID, domain.EmailQueueSourceBroadcast, req.ID).
			Return(&domain.EmailQueueSourceCounts{FailedTerminal: 5}, nil)
		d.workspaceRepo.EXPECT().GetByID(gomock.Any(), req.WorkspaceID).Return(workspace, nil)
		expectRetryRoutes(d, req.WorkspaceID, req.ID, listed)
		if template != nil {
			// Read once for the template, however many groups were compiled from it
			d.templateSvc.EXPECT().GetTemplateByID(gomock.Any(), req.WorkspaceID, template.ID, int64(0)).Return(template, nil).Times(1)
		}
		wantRoutes := make([]domain.EmailQueueRetryRoute, 0, len(want))
		var wantRequeued int64
		for _, o := range want {
			route := o.route
			route.TargetIntegrationID = o.target
			// The rows take the target's own provider kind and rate limit with them
			if target := workspace.GetIntegrationByID(o.target); target != nil {
				route.TargetProviderKind = target.EmailProvider.Kind
				route.TargetRateLimitPerMinute = target.EmailProvider.RateLimitPerMinute
				// Rows that name a sender take the target's sender at their From, which has another id
				// when the integration was split off through the console
				if route.SenderID != "" || route.ResolvedSenderID != "" {
					for _, sender := range target.EmailProvider.Senders {
						if strings.EqualFold(sender.Email, route.FromAddress) {
							route.TargetSenderID = sender.ID
							break
						}
					}
				}
			}
			wantRoutes = append(wantRoutes, route)
			if o.target != "" {
				wantRequeued += route.Count
			}
		}
		d.emailQueueRepo.EXPECT().ResetTerminallyFailedBySource(gomock.Any(), req.WorkspaceID, domain.EmailQueueSourceBroadcast, req.ID, wantRoutes).
			Return(wantRequeued, nil)

		requeued, err := d.svc.RetryFailedRecipients(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, wantRequeued, requeued)
	}

	group := func(integrationID, resolvedSenderID, senderID, templateID, from string, count int64) domain.EmailQueueRetryRoute {
		return domain.EmailQueueRetryRoute{IntegrationID: integrationID, ResolvedSenderID: resolvedSenderID, SenderID: senderID, TemplateID: templateID, FromAddress: from, Count: count}
	}

	t.Run("a row of a second integration is kept on it and the marketing rows are unchanged", func(t *testing.T) {
		aRows := group("integration-1", "sender-a-news", "", "tpl-1", "news@example.com", 2)
		bOverride := group("integration-2", "sender-b", "sender-b", "tpl-1", "offers@example.com", 2)
		bTemplate := group("integration-2", "sender-b", "", "tpl-2", "offers@example.com", 1)

		retry(t, routedRetryWorkspace("w1"), nil, []domain.EmailQueueRetryRoute{aRows, bOverride, bTemplate}, []outcome{
			{aRows, "integration-1"}, {bOverride, "integration-2"}, {bTemplate, "integration-2"},
		})
	})

	t.Run("a template sender that moved to another integration after its own was deleted follows it", func(t *testing.T) {
		// The sender T lived on integration-2 and was chosen by the template, not by an override:
		// the row records no override, only the sender it was queued with. integration-2 is gone
		// and T is on integration-3 now. The row must go to integration-3, never to the marketing
		// integration, which would send integration-2's From through its own connection.
		workspace := routedRetryWorkspace("w1")
		workspace.Integrations = domain.Integrations{
			workspace.Integrations[0],
			{
				ID:   "integration-3",
				Type: domain.IntegrationTypeEmail,
				EmailProvider: domain.EmailProvider{
					Kind:    domain.EmailProviderKindSMTP,
					Senders: []domain.EmailSender{{ID: "sender-b", Email: "offers@example.com", Name: "Offers", IsDefault: true}},
				},
			},
		}
		moved := group("integration-2", "sender-b", "", "tpl-1", "offers@example.com", 4)

		retry(t, workspace, nil, []domain.EmailQueueRetryRoute{moved}, []outcome{{moved, "integration-3"}})
	})

	t.Run("rows that name a sender take the id the sender has on the integration they move to", func(t *testing.T) {
		// integration-2 is gone; its sender lives on integration-3 under a new id, as when the
		// integration is split off through the console
		workspace := routedRetryWorkspace("w1")
		workspace.Integrations = domain.Integrations{
			workspace.Integrations[0],
			{
				ID:   "integration-3",
				Type: domain.IntegrationTypeEmail,
				EmailProvider: domain.EmailProvider{
					Kind:    domain.EmailProviderKindSMTP,
					Senders: []domain.EmailSender{{ID: "sender-b-console", Email: "offers@example.com", Name: "Offers", IsDefault: true}},
				},
			},
		}
		override := group("integration-2", "sender-b", "sender-b", "tpl-1", "offers@example.com", 2)

		retry(t, workspace, nil, []domain.EmailQueueRetryRoute{override}, []outcome{{override, "integration-3"}})

		// and the expectation above is the new id, not the old one
		assert.Equal(t, "sender-b-console", workspace.GetIntegrationByID("integration-3").EmailProvider.Senders[0].ID)
	})

	t.Run("a row queued before the sender was recorded follows the sender its template names now", func(t *testing.T) {
		workspace := routedRetryWorkspace("w1")
		workspace.Integrations = domain.Integrations{
			workspace.Integrations[0],
			{
				ID:   "integration-3",
				Type: domain.IntegrationTypeEmail,
				EmailProvider: domain.EmailProvider{
					Kind:    domain.EmailProviderKindSMTP,
					Senders: []domain.EmailSender{{ID: "sender-b", Email: "offers@example.com", Name: "Offers", IsDefault: true}},
				},
			},
		}
		template := &domain.Template{ID: "tpl-1", Email: &domain.EmailTemplate{SenderID: "sender-b"}}
		legacyOne := group("integration-2", "", "", "tpl-1", "offers@example.com", 3)
		legacyTwo := group("integration-2", "", "", "tpl-1", "OFFERS@example.com", 1)

		retry(t, workspace, template, []domain.EmailQueueRetryRoute{legacyOne, legacyTwo}, []outcome{
			{legacyOne, "integration-3"}, {legacyTwo, "integration-3"},
		})
	})

	t.Run("a row queued before the sender was recorded stays failed when the template changed sender since", func(t *testing.T) {
		// The template names the marketing integration's sender now, whose From is not the one
		// the row carries: sending the old From through the marketing integration is refused
		workspace := routedRetryWorkspace("w1")
		workspace.Integrations = workspace.Integrations[:1]
		template := &domain.Template{ID: "tpl-1", Email: &domain.EmailTemplate{SenderID: "sender-a-news"}}
		legacy := group("integration-2", "", "", "tpl-1", "offers@example.com", 3)

		retry(t, workspace, template, []domain.EmailQueueRetryRoute{legacy}, []outcome{{legacy, ""}})
	})

	t.Run("a row whose integration and sender are both gone stays failed", func(t *testing.T) {
		workspace := routedRetryWorkspace("w1")
		workspace.Integrations = workspace.Integrations[:1]
		gone := group("integration-2", "sender-b", "sender-b", "tpl-1", "offers@example.com", 2)
		other := group("integration-1", "sender-a-default", "", "tpl-1", "default@example.com", 3)

		retry(t, workspace, nil, []domain.EmailQueueRetryRoute{gone, other}, []outcome{{gone, ""}, {other, "integration-1"}})
	})

	t.Run("a row whose integration was replaced as the marketing provider goes to it only when it has the From", func(t *testing.T) {
		// integration-0 was the marketing provider and is deleted: its rows carried
		// default@example.com, which the new marketing integration also has, and old@example.com,
		// which nobody has
		workspace := routedRetryWorkspace("w1")
		hasFrom := group("integration-0", "sender-old-default", "", "tpl-1", "default@example.com", 5)
		noFrom := group("integration-0", "sender-old-other", "", "tpl-1", "old@example.com", 2)

		retry(t, workspace, nil, []domain.EmailQueueRetryRoute{hasFrom, noFrom}, []outcome{{hasFrom, "integration-1"}, {noFrom, ""}})
	})

	t.Run("an integration that can no longer serve marketing keeps no rows", func(t *testing.T) {
		workspace := routedRetryWorkspace("w1")
		workspace.Integrations[1].EmailProvider.Kind = domain.EmailProviderKindMailjet
		onMailjet := group("integration-2", "sender-b", "sender-b", "tpl-1", "offers@example.com", 2)

		retry(t, workspace, nil, []domain.EmailQueueRetryRoute{onMailjet}, []outcome{{onMailjet, ""}})
	})

	t.Run("a template that cannot be read leaves a legacy row to the marketing From check", func(t *testing.T) {
		d := setupBroadcastSvc(t)
		defer d.ctrl.Finish()

		ctx := context.Background()
		req := &domain.RetryFailedBroadcastRequest{WorkspaceID: "w1", ID: "b1"}
		authOK(d.authService, ctx, req.WorkspaceID)
		b := testBroadcast("w1", "b1")
		b.Status = domain.BroadcastStatusProcessed
		d.repo.EXPECT().GetBroadcast(gomock.Any(), "w1", "b1").Return(b, nil)
		d.emailQueueRepo.EXPECT().GetSourceCounts(gomock.Any(), "w1", domain.EmailQueueSourceBroadcast, "b1").
			Return(&domain.EmailQueueSourceCounts{FailedTerminal: 4}, nil)
		d.workspaceRepo.EXPECT().GetByID(gomock.Any(), "w1").Return(routedRetryWorkspace("w1"), nil)
		hasFrom := group("integration-0", "", "", "tpl-gone", "default@example.com", 4)
		expectRetryRoutes(d, "w1", "b1", []domain.EmailQueueRetryRoute{hasFrom})
		d.templateSvc.EXPECT().GetTemplateByID(gomock.Any(), "w1", "tpl-gone", int64(0)).Return(nil, errors.New("template not found"))
		d.emailQueueRepo.EXPECT().ResetTerminallyFailedBySource(gomock.Any(), "w1", domain.EmailQueueSourceBroadcast, "b1", allTargeted("integration-1")).
			Return(int64(4), nil)

		requeued, err := d.svc.RetryFailedRecipients(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, int64(4), requeued)
	})

	t.Run("a failure to read the groups fails the retry and requeues nothing", func(t *testing.T) {
		d := setupBroadcastSvc(t)
		defer d.ctrl.Finish()

		ctx := context.Background()
		req := &domain.RetryFailedBroadcastRequest{WorkspaceID: "w1", ID: "b1"}
		authOK(d.authService, ctx, req.WorkspaceID)
		b := testBroadcast("w1", "b1")
		b.Status = domain.BroadcastStatusProcessed
		d.repo.EXPECT().GetBroadcast(gomock.Any(), "w1", "b1").Return(b, nil)
		d.emailQueueRepo.EXPECT().GetSourceCounts(gomock.Any(), "w1", domain.EmailQueueSourceBroadcast, "b1").
			Return(&domain.EmailQueueSourceCounts{FailedTerminal: 4}, nil)
		d.workspaceRepo.EXPECT().GetByID(gomock.Any(), "w1").Return(routedRetryWorkspace("w1"), nil)
		sentinel := errors.New("list boom")
		d.emailQueueRepo.EXPECT().ListTerminallyFailedRoutes(gomock.Any(), "w1", domain.EmailQueueSourceBroadcast, "b1").Return(nil, sentinel)

		n, err := d.svc.RetryFailedRecipients(ctx, req)
		assert.Equal(t, int64(0), n)
		assert.ErrorIs(t, err, sentinel)
		assert.EqualError(t, err, "failed to read failed recipients: list boom")
	})
}
