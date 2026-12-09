package service

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// onlyIntegration matches the rebinding of a workspace that has one integration to
// send through: every row stays on it, every sender is routed to it, and the
// fallback is it.
type onlyIntegration string

func (m onlyIntegration) Matches(x interface{}) bool {
	got, ok := x.(domain.EmailQueueRebinding)
	if !ok || got.Fallback != string(m) || !reflect.DeepEqual(got.Keep, []string{string(m)}) {
		return false
	}
	for _, integrationID := range got.BySender {
		if integrationID != string(m) {
			return false
		}
	}
	return true
}

func (m onlyIntegration) String() string {
	return fmt.Sprintf("is the rebinding of a workspace whose only integration is %s", string(m))
}

// routedRetryWorkspace has the marketing integration "integration-1" (SMTP, two
// senders) and a second SMTP integration "integration-2" that owns one sender with a
// limit of its own, so a broadcast sent with that sender has rows queued on both.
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

// TestBroadcastService_RetryFailedRecipients_KeepsEachRowOnItsIntegration pins what a
// retry asks the queue for. A row queued on integration B carries B's From, and a
// variation's override is a sender only B has: the retry must leave it on B instead
// of moving every row of the broadcast to the marketing integration, where it would
// either fail for want of its sender or go out through A's connection and lane with
// B's address. Only a row whose integration is gone is routed again.
func TestBroadcastService_RetryFailedRecipients_KeepsEachRowOnItsIntegration(t *testing.T) {
	retry := func(t *testing.T, workspace *domain.Workspace, want interface{}) {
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
		d.emailQueueRepo.EXPECT().ResetTerminallyFailedBySource(gomock.Any(), req.WorkspaceID, domain.EmailQueueSourceBroadcast, req.ID, want).
			Return(int64(5), nil)

		requeued, err := d.svc.RetryFailedRecipients(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, int64(5), requeued)
	}

	t.Run("a row of a second integration is kept on it and the marketing rows are unchanged", func(t *testing.T) {
		retry(t, routedRetryWorkspace("w1"), domain.EmailQueueRebinding{
			Keep: []string{"integration-1", "integration-2"},
			BySender: map[string]string{
				"sender-a-default": "integration-1",
				"sender-a-news":    "integration-1",
				"sender-b":         "integration-2",
			},
			Fallback: "integration-1",
		})
	})

	t.Run("a row whose integration was deleted is routed again, by its sender, to the marketing integration", func(t *testing.T) {
		workspace := routedRetryWorkspace("w1")
		workspace.Integrations = workspace.Integrations[:1] // integration-2 is gone

		retry(t, workspace, domain.EmailQueueRebinding{
			Keep: []string{"integration-1"},
			BySender: map[string]string{
				"sender-a-default": "integration-1",
				"sender-a-news":    "integration-1",
			},
			Fallback: "integration-1",
		})
	})

	t.Run("a sender that moved to another usable integration is routed to its new owner", func(t *testing.T) {
		// integration-2 is deleted and integration-3 now has its sender: the rows of the
		// override go where a fresh send of that sender would.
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

		retry(t, workspace, domain.EmailQueueRebinding{
			Keep: []string{"integration-1", "integration-3"},
			BySender: map[string]string{
				"sender-a-default": "integration-1",
				"sender-a-news":    "integration-1",
				"sender-b":         "integration-3",
			},
			Fallback: "integration-1",
		})
	})

	t.Run("an integration that can no longer serve marketing keeps no rows", func(t *testing.T) {
		workspace := routedRetryWorkspace("w1")
		workspace.Integrations[1].EmailProvider.Kind = domain.EmailProviderKindMailjet

		retry(t, workspace, domain.EmailQueueRebinding{
			Keep: []string{"integration-1"},
			BySender: map[string]string{
				"sender-a-default": "integration-1",
				"sender-a-news":    "integration-1",
			},
			Fallback: "integration-1",
		})
	})
}
