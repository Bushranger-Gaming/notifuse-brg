package service

import (
	"context"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The 5% stop's word on a domain: the audit keeps the reason as metadata and the change as a
// diff, and the workspace's scope reaches the repository, which judges the reason under the row's lock.
func TestSenderDomainServiceBounceStopWord(t *testing.T) {
	yes, no := true, false
	reason := "the provider is refusing logins"
	at := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

	t.Run("the reason is in the audit row's metadata, and who, when and why are in its changes", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		by := "user-1"
		before := &domain.SenderDomain{Domain: "mail.example.com", DailyCap: 480, State: domain.SenderDomainStateActive, BounceStopEnabled: &yes}
		after := &domain.SenderDomain{Domain: "mail.example.com", DailyCap: 480, State: domain.SenderDomainStateActive,
			BounceStopEnabled: &no, BounceStopReason: &reason, BounceStopChangedBy: &by, BounceStopChangedAt: &at}
		f.repo.EXPECT().Patch(gomock.Any(), senderDomainWorkspaceID, gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			Return(before, after, domain.SenderDomainReleaseCounts{}, nil)

		audit := domain.NewAuditRecord("", "", "")
		_, _, err := f.service.Update(domain.WithAuditRecord(context.Background(), audit), domain.UpdateSenderDomainRequest{
			WorkspaceID: senderDomainWorkspaceID, Domain: "mail.example.com", BounceStopEnabled: &no, BounceStopReason: &reason,
		})

		require.NoError(t, err)
		event, _ := audit.Finalize(200)
		assert.Equal(t, reason, event.Metadata["bounce_stop_reason"])
		require.Contains(t, event.Changes, "bounce_stop_enabled")
		assert.Equal(t, reason, event.Changes["bounce_stop_reason"].New)
		assert.Equal(t, "user-1", event.Changes["bounce_stop_changed_by"].New)
	})

	t.Run("the workspace's scope reaches the repository with the request", func(t *testing.T) {
		for _, scope := range []string{domain.BounceStopScopeListed, domain.BounceStopScopeAll} {
			f := newSenderDomainFixture(t)
			f.workspace = senderDomainWorkspace()
			rules := domain.DefaultSendingRules()
			rules.BounceStopScope = scope
			f.workspace.Settings.SendingRules = &rules
			f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
			f.holdWorkspace()
			var seen bool
			f.repo.EXPECT().Patch(gomock.Any(), senderDomainWorkspaceID, gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, _ string, req *domain.UpdateSenderDomainRequest, _ domain.CancelOnReleaseRule, _ time.Time, _ string) (*domain.SenderDomain, *domain.SenderDomain, domain.SenderDomainReleaseCounts, error) {
					seen = req.BounceStopScopeAll
					return nil, &domain.SenderDomain{Domain: "mail.example.com"}, domain.SenderDomainReleaseCounts{}, nil
				})

			_, _, err := f.service.Update(context.Background(), domain.UpdateSenderDomainRequest{
				WorkspaceID: senderDomainWorkspaceID, Domain: "mail.example.com", BounceStopEnabled: &yes,
				BounceStopScopeAll: scope != domain.BounceStopScopeAll, // a client's own value is replaced
			})

			require.NoError(t, err)
			assert.Equal(t, scope == domain.BounceStopScopeAll, seen, "scope %s", scope)
		}
	})
}
