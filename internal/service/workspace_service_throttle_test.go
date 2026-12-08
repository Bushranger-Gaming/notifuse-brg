package service

import (
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Slowdowns belong to the slowdown API. The integration form saves the whole provider and
// does not send them back, so an update must keep the stored ones; and a provider built by
// a client can never plant one.

func mailgunProvider() domain.EmailProvider {
	return domain.EmailProvider{
		Kind:               domain.EmailProviderKindMailgun,
		Mailgun:            &domain.MailgunSettings{Domain: "mg.example.com", APIKey: "key"},
		RateLimitPerMinute: 100,
		Senders:            []domain.EmailSender{{ID: "a7c3e6f0-5d1a-4b0e-9d52-0f6a3c1e8b11", Email: "no-reply@example.com", Name: "Acme"}},
	}
}

func TestWorkspaceService_UpdateIntegration_KeepsTheStoredDestinationSlowdowns(t *testing.T) {
	const workspaceID, integrationID = "ws1", "int-1"
	now := time.Now()
	running := domain.DestinationSlowdown{Group: domain.DestinationGroupGmail, Factor: 0.5, Until: now.Add(time.Hour), Reason: "421 4.7.28"}
	ended := domain.DestinationSlowdown{Group: domain.DestinationGroupYahoo, Factor: 0.2, Until: now.Add(-time.Minute)}

	setup := func(t *testing.T, stored ...domain.DestinationSlowdown) (*workspaceAuditFixture, *domain.Workspace) {
		f := newWorkspaceAuditFixture(t)
		existing := mailgunProvider()
		existing.DestinationSlowdowns = stored
		workspace := &domain.Workspace{ID: workspaceID, Name: "Acme", Integrations: []domain.Integration{
			{ID: integrationID, Name: "Mailgun", Type: domain.IntegrationTypeEmail, EmailProvider: existing},
		}}
		ctx, _ := auditContext()
		f.auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).
			Return(ctx, &domain.User{ID: "o"}, &domain.UserWorkspace{Role: "owner"}, nil)
		f.repo.EXPECT().GetByID(gomock.Any(), workspaceID).Return(workspace, nil)
		return f, workspace
	}

	update := func(t *testing.T, f *workspaceAuditFixture, provider domain.EmailProvider) *domain.Integration {
		var saved *domain.Workspace
		f.repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ interface{}, workspace *domain.Workspace) error {
			saved = workspace
			return nil
		})
		ctx, _ := auditContext()
		require.NoError(t, f.service.UpdateIntegration(ctx, domain.UpdateIntegrationRequest{
			WorkspaceID: workspaceID, IntegrationID: integrationID, Name: "Mailgun", Provider: provider,
		}))
		require.NotNil(t, saved)
		return saved.GetIntegrationByID(integrationID)
	}

	t.Run("a provider that carries none keeps the ones in force, and drops the ones that ended", func(t *testing.T) {
		f, _ := setup(t, running, ended)
		provider := mailgunProvider()
		provider.Throttle = &domain.ThrottleSettings{Enabled: true, PerDestination: true, MaxPerWindow: 50, WindowSeconds: 300}

		saved := update(t, f, provider)

		assert.Equal(t, []domain.DestinationSlowdown{running}, saved.EmailProvider.DestinationSlowdowns)
		assert.Equal(t, provider.Throttle, saved.EmailProvider.Throttle, "the throttle is the form's, and is saved as sent")
	})

	t.Run("a provider that carries its own cannot replace them", func(t *testing.T) {
		f, _ := setup(t, running)
		provider := mailgunProvider()
		provider.DestinationSlowdowns = []domain.DestinationSlowdown{
			{Group: domain.DestinationGroupApple, Factor: 0.05, Until: now.Add(10 * 24 * time.Hour), Reason: "planted"},
		}

		saved := update(t, f, provider)

		assert.Equal(t, []domain.DestinationSlowdown{running}, saved.EmailProvider.DestinationSlowdowns)
	})

	t.Run("an integration with none stores none, whatever the provider carries", func(t *testing.T) {
		f, _ := setup(t)
		provider := mailgunProvider()
		provider.DestinationSlowdowns = []domain.DestinationSlowdown{{Group: domain.DestinationGroupGmail, Factor: 0.5, Until: now.Add(time.Hour)}}

		saved := update(t, f, provider)

		assert.Empty(t, saved.EmailProvider.DestinationSlowdowns)
	})

	t.Run("turning the throttle off leaves the slowdowns alone", func(t *testing.T) {
		f, _ := setup(t, running)

		saved := update(t, f, mailgunProvider())

		assert.Nil(t, saved.EmailProvider.Throttle)
		assert.Equal(t, []domain.DestinationSlowdown{running}, saved.EmailProvider.DestinationSlowdowns)
	})

	t.Run("a provider that fails validation on its throttle is refused", func(t *testing.T) {
		f, _ := setup(t, running)
		provider := mailgunProvider()
		provider.Throttle = &domain.ThrottleSettings{Enabled: true, MaxPerWindow: 0, WindowSeconds: 300}
		ctx, _ := auditContext()

		err := f.service.UpdateIntegration(ctx, domain.UpdateIntegrationRequest{
			WorkspaceID: workspaceID, IntegrationID: integrationID, Name: "Mailgun", Provider: provider,
		})

		assert.EqualError(t, err, "invalid provider configuration: throttle: max_per_window must be at least 1")
	})
}

func TestWorkspaceService_CreateIntegration_StartsWithoutSlowdowns(t *testing.T) {
	f := newWorkspaceAuditFixture(t)
	ctx, _ := auditContext()
	const workspaceID = "ws1"

	f.auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).
		Return(ctx, &domain.User{ID: "o"}, &domain.UserWorkspace{Role: "owner"}, nil)
	f.repo.EXPECT().GetByID(gomock.Any(), workspaceID).Return(&domain.Workspace{ID: workspaceID, Name: "Acme"}, nil)
	var saved *domain.Workspace
	f.repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ interface{}, workspace *domain.Workspace) error {
		saved = workspace
		return nil
	})

	// SMTP: no webhooks are registered for it, so the test is about the integration alone.
	provider := mailgunProvider()
	provider.Kind = domain.EmailProviderKindSMTP
	provider.Mailgun = nil
	provider.SMTP = &domain.SMTPSettings{Host: "smtp.example.com", Port: 587, Username: "user", Password: "pass", UseTLS: true}
	provider.Throttle = &domain.ThrottleSettings{Enabled: true, MaxPerWindow: 10, WindowSeconds: 60}
	provider.DestinationSlowdowns = []domain.DestinationSlowdown{{Group: domain.DestinationGroupGmail, Factor: 0.5, Until: time.Now().Add(time.Hour)}}
	_, err := f.service.CreateIntegration(ctx, domain.CreateIntegrationRequest{
		WorkspaceID: workspaceID, Name: "Mailgun", Type: domain.IntegrationTypeEmail, Provider: provider,
	})

	require.NoError(t, err)
	require.Len(t, saved.Integrations, 1)
	assert.Empty(t, saved.Integrations[0].EmailProvider.DestinationSlowdowns)
	assert.Equal(t, provider.Throttle, saved.Integrations[0].EmailProvider.Throttle)
}
