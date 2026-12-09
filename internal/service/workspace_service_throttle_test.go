package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Slowdowns belong to the slowdown API. The integration form saves the whole provider and
// does not send them back, and the workspace this request read is as old as the request: a
// slowdown set since is in the database and not in it. So an update writes none of its own,
// neither the ones it read nor any a client sends, and the repository keeps the ones it holds
// when it saves (TestWorkspaceRepository_Update_KeepsTheStoredDestinationSlowdowns).

func mailgunProvider() domain.EmailProvider {
	return domain.EmailProvider{
		Kind:               domain.EmailProviderKindMailgun,
		Mailgun:            &domain.MailgunSettings{Domain: "mg.example.com", APIKey: "key"},
		RateLimitPerMinute: 100,
		Senders:            []domain.EmailSender{{ID: "a7c3e6f0-5d1a-4b0e-9d52-0f6a3c1e8b11", Email: "no-reply@example.com", Name: "Acme"}},
	}
}

func TestWorkspaceService_UpdateIntegration_LeavesTheDestinationSlowdownsToTheRepository(t *testing.T) {
	const workspaceID, integrationID = "ws1", "int-1"
	now := time.Now()
	running := domain.DestinationSlowdown{Group: domain.DestinationGroupGmail, Factor: 0.5, Until: now.Add(time.Hour), Reason: "421 4.7.28"}
	ended := domain.DestinationSlowdown{Group: domain.DestinationGroupYahoo, Factor: 0.2, Until: now.Add(-time.Minute)}

	setup := func(t *testing.T, stored ...domain.DestinationSlowdown) (*workspaceAuditFixture, context.Context, *domain.AuditRecord) {
		f := newWorkspaceAuditFixture(t)
		existing := mailgunProvider()
		existing.DestinationSlowdowns = stored
		workspace := &domain.Workspace{ID: workspaceID, Name: "Acme", Integrations: []domain.Integration{
			{ID: integrationID, Name: "Mailgun", Type: domain.IntegrationTypeEmail, EmailProvider: existing},
		}}
		ctx, record := auditContext()
		f.auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).
			Return(ctx, &domain.User{ID: "o"}, &domain.UserWorkspace{Role: "owner"}, nil)
		f.repo.EXPECT().GetByID(gomock.Any(), workspaceID).Return(workspace, nil)
		return f, ctx, record
	}

	update := func(t *testing.T, f *workspaceAuditFixture, ctx context.Context, req domain.UpdateIntegrationRequest) *domain.Integration {
		var saved *domain.Workspace
		f.repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ interface{}, workspace *domain.Workspace) error {
			saved = workspace
			return nil
		})
		req.WorkspaceID, req.IntegrationID, req.Name = workspaceID, integrationID, "Mailgun"
		require.NoError(t, f.service.UpdateIntegration(ctx, req))
		require.NotNil(t, saved)
		return saved.GetIntegrationByID(integrationID)
	}

	t.Run("a provider that carries none saves none, however many the workspace read held", func(t *testing.T) {
		f, ctx, _ := setup(t, running, ended)
		provider := mailgunProvider()
		provider.Throttle = &domain.ThrottleSettings{Enabled: true, PerDestination: true, MaxPerWindow: 50, WindowSeconds: 300}

		saved := update(t, f, ctx, domain.UpdateIntegrationRequest{Provider: provider})

		assert.Empty(t, saved.EmailProvider.DestinationSlowdowns, "a slowdown set since the read would be written over with these")
		assert.Equal(t, provider.Throttle, saved.EmailProvider.Throttle, "the throttle is the form's, and is saved as sent")
	})

	t.Run("a provider that carries its own saves none", func(t *testing.T) {
		f, ctx, _ := setup(t, running)
		provider := mailgunProvider()
		provider.DestinationSlowdowns = []domain.DestinationSlowdown{
			{Group: domain.DestinationGroupApple, Factor: 0.05, Until: now.Add(10 * 24 * time.Hour), Reason: "planted"},
		}

		saved := update(t, f, ctx, domain.UpdateIntegrationRequest{Provider: provider})

		assert.Empty(t, saved.EmailProvider.DestinationSlowdowns)
	})

	t.Run("a rename that sends no provider keeps the provider and saves no slowdowns", func(t *testing.T) {
		f, ctx, _ := setup(t, running)

		// A body without a provider, as the API reads it.
		var rename domain.UpdateIntegrationRequest
		require.NoError(t, json.Unmarshal([]byte(`{"workspace_id":"ws1","integration_id":"int-1","name":"Mailgun"}`), &rename))
		require.False(t, rename.ProviderSpecified())

		saved := update(t, f, ctx, rename)

		assert.Equal(t, 100, saved.EmailProvider.RateLimitPerMinute, "the rest of the provider is kept")
		assert.Empty(t, saved.EmailProvider.DestinationSlowdowns)
	})

	t.Run("turning the throttle off leaves the slowdowns to the repository too", func(t *testing.T) {
		f, ctx, _ := setup(t, running)

		saved := update(t, f, ctx, domain.UpdateIntegrationRequest{Provider: mailgunProvider()})

		assert.Nil(t, saved.EmailProvider.Throttle)
		assert.Empty(t, saved.EmailProvider.DestinationSlowdowns)
	})

	t.Run("the audit record names the throttle that changed and not the slowdowns it did not", func(t *testing.T) {
		f, ctx, record := setup(t, running)
		provider := mailgunProvider()
		provider.Throttle = &domain.ThrottleSettings{Enabled: true, MaxPerWindow: 10, WindowSeconds: 60}

		update(t, f, ctx, domain.UpdateIntegrationRequest{Provider: provider})

		event, skipped := record.Finalize(200)
		require.False(t, skipped)
		change, ok := event.Changes["email_provider"]
		require.True(t, ok, "the provider changed")
		oldProvider, _ := json.Marshal(change.Old)
		newProvider, _ := json.Marshal(change.New)
		assert.Contains(t, string(newProvider), `"throttle"`)
		assert.NotContains(t, string(oldProvider), `"throttle"`)
		assert.Equal(t, strings.Contains(string(oldProvider), "destination_slowdowns"), strings.Contains(string(newProvider), "destination_slowdowns"),
			"a slowdown is in both or in neither, so the record does not read as if the update removed it")
	})

	t.Run("a provider that fails validation on its throttle is refused", func(t *testing.T) {
		f, ctx, _ := setup(t, running)
		provider := mailgunProvider()
		provider.Throttle = &domain.ThrottleSettings{Enabled: true, MaxPerWindow: 0, WindowSeconds: 300}

		err := f.service.UpdateIntegration(ctx, domain.UpdateIntegrationRequest{
			WorkspaceID: workspaceID, IntegrationID: integrationID, Name: "Mailgun", Provider: provider,
		})

		assert.EqualError(t, err, "invalid provider configuration: throttle: max_per_window must be at least 1")
	})

	t.Run("the limits of the groups are saved as sent", func(t *testing.T) {
		f, ctx, _ := setup(t)
		provider := mailgunProvider()
		provider.Throttle = &domain.ThrottleSettings{
			Enabled: true, PerDestination: true, MaxPerWindow: 30, WindowSeconds: 300,
			GroupLimits: map[domain.DestinationGroup]int{domain.DestinationGroupGmail: 15, domain.DestinationGroupOther: 50},
		}

		saved := update(t, f, ctx, domain.UpdateIntegrationRequest{Provider: provider})

		assert.Equal(t, provider.Throttle, saved.EmailProvider.Throttle)
	})

	t.Run("a limit for a group nobody knows, or below one, is refused", func(t *testing.T) {
		for limits, want := range map[string]string{
			`{"gmal": 5}`:  `invalid provider configuration: throttle: group_limits names an unknown group "gmal": use gmail, microsoft, yahoo, apple or other`,
			`{"gmail": 0}`: "invalid provider configuration: throttle: group_limits for gmail must be at least 1",
		} {
			f, ctx, _ := setup(t)
			provider := mailgunProvider()
			require.NoError(t, json.Unmarshal([]byte(`{"enabled": true, "per_destination": true, "max_per_window": 30, "window_seconds": 300, "group_limits": `+limits+`}`),
				&provider.Throttle))

			err := f.service.UpdateIntegration(ctx, domain.UpdateIntegrationRequest{
				WorkspaceID: workspaceID, IntegrationID: integrationID, Name: "Mailgun", Provider: provider,
			})

			assert.EqualError(t, err, want, limits)
		}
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
