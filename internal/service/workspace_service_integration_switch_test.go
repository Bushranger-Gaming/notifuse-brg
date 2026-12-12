package service

import (
	"context"
	"errors"
	"testing"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The integration's on/off switch at the service level: the write and its audit row, the
// no-op that changes and audits nothing, the refusals, and the update that keeps the stored
// switch whatever its body says.

// fakeQueueCounter answers the waiting count the route hands back.
type fakeQueueCounter struct {
	count int64
	reads int
	// cancelledUnder is the rule of every cancelling asked for; cancelErr fails it.
	cancelledUnder []domain.CancelOnReleaseRule
	cancelErr      error
}

func (c *fakeQueueCounter) CancelExcluded(_ context.Context, _ string, rules domain.CancelOnReleaseRule) (domain.SenderDomainReleaseCounts, error) {
	c.cancelledUnder = append(c.cancelledUnder, rules)
	if c.cancelErr != nil {
		return domain.SenderDomainReleaseCounts{}, c.cancelErr
	}
	return domain.SenderDomainReleaseCounts{Cancelled: 3, CancelledSelfExcluded: 2, CancelledDisabled: 1}, nil
}

func (c *fakeQueueCounter) CountExcludedForIntegration(_ context.Context, _, _ string, _ domain.CancelOnReleaseRule) (domain.SenderDomainReleaseCounts, error) {
	return domain.SenderDomainReleaseCounts{ReleasedWaiting: 4, Cancelled: 3, CancelledSelfExcluded: 2, CancelledDisabled: 1}, nil
}

func (c *fakeQueueCounter) CountWaitingForIntegration(_ context.Context, _, _ string) (int64, error) {
	c.reads++
	return c.count, nil
}

// switchService is a workspace service over one workspace with one email integration, whose
// switch the tests flip.
func switchService(t *testing.T) (*WorkspaceService, *mocks.MockWorkspaceRepository, *mocks.MockAuthService, *domain.Workspace, *fakeQueueCounter) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	repo := mocks.NewMockWorkspaceRepository(ctrl)
	auth := mocks.NewMockAuthService(ctrl)
	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Error(gomock.Any()).AnyTimes()

	workspace := &domain.Workspace{ID: "ws-1", Name: "One"}
	workspace.Integrations = []domain.Integration{{
		ID:   "intg-1",
		Name: "Mailpit",
		Type: domain.IntegrationTypeEmail,
		EmailProvider: domain.EmailProvider{
			Kind:               domain.EmailProviderKindSMTP,
			RateLimitPerMinute: 600,
			Senders:            []domain.EmailSender{domain.NewEmailSender("news@example.test", "News")},
			SMTP:               &domain.SMTPSettings{Host: "localhost", Port: 1025},
		},
	}}

	service := NewWorkspaceService(repo, mocks.NewMockUserRepository(ctrl), mocks.NewMockTaskRepository(ctrl),
		log, mocks.NewMockUserServiceInterface(ctrl), auth, pkgmocks.NewMockMailer(ctrl), &config.Config{},
		mocks.NewMockContactService(ctrl), mocks.NewMockListService(ctrl), mocks.NewMockContactListService(ctrl),
		mocks.NewMockTemplateService(ctrl), mocks.NewMockWebhookRegistrationService(ctrl), "secret", &SupabaseService{},
		&DNSVerificationService{}, &BlogService{}, fullyLicensedProvider(ctrl))
	counter := &fakeQueueCounter{count: 7}
	service.SetEmailQueueCounter(counter)
	return service, repo, auth, workspace, counter
}

// ownerAuthed puts an owner on the context the service reads.
func ownerAuthed(auth *mocks.MockAuthService, ctx context.Context, userID string) *gomock.Call {
	return auth.EXPECT().AuthenticateUserForWorkspace(ctx, "ws-1").
		Return(ctx, &domain.User{ID: userID}, &domain.UserWorkspace{UserID: userID, WorkspaceID: "ws-1", Role: "owner"}, nil)
}

func offSwitch() *bool {
	off := false
	return &off
}

func TestWorkspaceService_SetIntegrationEnabled(t *testing.T) {
	enabled := func(v bool) *bool { return &v }
	newAuditCtx := func() (context.Context, *domain.AuditRecord) {
		record := domain.NewAuditRecord("127.0.0.1", "test", "req-1")
		return domain.WithAuditRecord(context.Background(), record), record
	}

	t.Run("switching off writes the switch with who, when and why, and audits it", func(t *testing.T) {
		service, repo, auth, workspace, _ := switchService(t)
		ctx, record := newAuditCtx()
		ownerAuthed(auth, ctx, "user-7")
		repo.EXPECT().GetByID(ctx, "ws-1").Return(workspace, nil)
		repo.EXPECT().SetIntegrationSwitch(ctx, "ws-1", "intg-1", gomock.Any()).DoAndReturn(
			func(_ context.Context, _, _ string, change domain.IntegrationSwitch) (bool, error) {
				assert.False(t, change.Enabled)
				return true, nil
			})
		repo.EXPECT().Update(gomock.Any(), gomock.Any()).Times(0) // the whole row is never written back

		integration, waiting, _, err := service.SetIntegrationEnabled(ctx, domain.SetIntegrationEnabledRequest{
			WorkspaceID: "ws-1", IntegrationID: "intg-1", Enabled: enabled(false), Reason: "  the monthly clean  ",
		})

		require.NoError(t, err)
		require.NotNil(t, integration)
		require.NotNil(t, integration.Enabled)
		assert.False(t, *integration.Enabled)
		assert.Equal(t, "the monthly clean", integration.DisabledReason, "trimmed")
		assert.NotNil(t, integration.DisabledAt)
		assert.Equal(t, "user-7", integration.DisabledBy)
		assert.EqualValues(t, 7, waiting, "the waiting count came from the queue")
		event, skipped := record.Finalize(200)
		assert.False(t, skipped)
		assert.Equal(t, domain.AuditTargetIntegration, event.TargetType)
		assert.Equal(t, "intg-1", event.TargetID)
		change, ok := event.Changes["enabled"]
		require.True(t, ok, "the switch's old and new value: %v", event.Changes)
		assert.Equal(t, true, change.Old)
		assert.Equal(t, false, change.New)
		assert.Equal(t, "the monthly clean", event.Metadata["state_change_reason"])
	})

	t.Run("switching back on clears who, when and why, and audits it", func(t *testing.T) {
		service, repo, auth, workspace, counter := switchService(t)
		workspace.Integrations[0].Enabled = offSwitch()
		workspace.Integrations[0].DisabledReason = "the monthly clean"
		workspace.Integrations[0].DisabledBy = "user-7"
		ctx, record := newAuditCtx()
		ownerAuthed(auth, ctx, "user-8")
		repo.EXPECT().GetByID(ctx, "ws-1").Return(workspace, nil)
		repo.EXPECT().SetIntegrationSwitch(ctx, "ws-1", "intg-1", gomock.Any()).DoAndReturn(
			func(_ context.Context, _, _ string, change domain.IntegrationSwitch) (bool, error) {
				assert.True(t, change.Enabled)
				return true, nil
			})
		repo.EXPECT().Update(gomock.Any(), gomock.Any()).Times(0) // the whole row is never written back

		integration, _, release, err := service.SetIntegrationEnabled(ctx, domain.SetIntegrationEnabledRequest{
			WorkspaceID: "ws-1", IntegrationID: "intg-1", Enabled: enabled(true), Reason: "the clean is done",
		})

		require.NoError(t, err)
		require.NotNil(t, integration.Enabled)
		assert.True(t, *integration.Enabled)
		assert.Empty(t, integration.DisabledReason)
		assert.Nil(t, integration.DisabledAt)
		assert.Empty(t, integration.DisabledBy)
		event, _ := record.Finalize(200)
		change, ok := event.Changes["enabled"]
		require.True(t, ok)
		assert.Equal(t, false, change.Old)
		assert.Equal(t, true, change.New)
		assert.Equal(t, "the clean is done", event.Metadata["state_change_reason"])

		// Switching on is a release: excluded players' emails are cancelled first.
		assert.Equal(t, []domain.CancelOnReleaseRule{domain.DefaultCancelOnReleaseRule()}, counter.cancelledUnder)
		assert.EqualValues(t, 3, release.Cancelled)
		assert.EqualValues(t, 7, release.ReleasedWaiting, "what waits after the cancelling")
		assert.Equal(t, release, event.Metadata["release"])
	})

	t.Run("a preview of switching on answers the numbers, needs no reason and writes nothing", func(t *testing.T) {
		service, repo, auth, workspace, counter := switchService(t)
		workspace.Integrations[0].Enabled = offSwitch()
		ctx, record := newAuditCtx()
		ownerAuthed(auth, ctx, "user-8")
		repo.EXPECT().GetByID(ctx, "ws-1").Return(workspace, nil)
		repo.EXPECT().Update(gomock.Any(), gomock.Any()).Times(0)

		integration, waiting, release, err := service.SetIntegrationEnabled(ctx, domain.SetIntegrationEnabledRequest{
			WorkspaceID: "ws-1", IntegrationID: "intg-1", Enabled: enabled(true), Preview: true,
		})
		require.NoError(t, err)
		assert.False(t, integration.SendingEnabled(), "still off")
		assert.EqualValues(t, 4, waiting)
		assert.EqualValues(t, 3, release.Cancelled)
		assert.Empty(t, counter.cancelledUnder, "nothing was cancelled")
		_, skipped := record.Finalize(200)
		assert.True(t, skipped)
	})

	t.Run("a cancelling that fails leaves the integration off", func(t *testing.T) {
		service, repo, auth, workspace, counter := switchService(t)
		counter.cancelErr = errors.New("lock timeout")
		workspace.Integrations[0].Enabled = offSwitch()
		ctx := context.Background()
		ownerAuthed(auth, ctx, "user-8")
		repo.EXPECT().GetByID(ctx, "ws-1").Return(workspace, nil)
		repo.EXPECT().Update(gomock.Any(), gomock.Any()).Times(0)

		_, _, _, err := service.SetIntegrationEnabled(ctx, domain.SetIntegrationEnabledRequest{
			WorkspaceID: "ws-1", IntegrationID: "intg-1", Enabled: enabled(true), Reason: "back on",
		})
		require.Error(t, err)
	})

	t.Run("without the queue wired an integration can't be switched on", func(t *testing.T) {
		service, repo, auth, workspace, _ := switchService(t)
		service.SetEmailQueueCounter(nil)
		workspace.Integrations[0].Enabled = offSwitch()
		ctx := context.Background()
		ownerAuthed(auth, ctx, "user-8")
		repo.EXPECT().GetByID(ctx, "ws-1").Return(workspace, nil)
		repo.EXPECT().Update(gomock.Any(), gomock.Any()).Times(0)

		_, _, _, err := service.SetIntegrationEnabled(ctx, domain.SetIntegrationEnabledRequest{
			WorkspaceID: "ws-1", IntegrationID: "intg-1", Enabled: enabled(true), Reason: "back on",
		})
		require.Error(t, err)
	})

	t.Run("setting what is already set is a 200 that changes and audits nothing", func(t *testing.T) {
		service, repo, auth, workspace, _ := switchService(t)
		workspace.Integrations[0].Enabled = offSwitch()
		workspace.Integrations[0].DisabledReason = "the monthly clean"
		ctx, record := newAuditCtx()
		ownerAuthed(auth, ctx, "user-7")
		repo.EXPECT().GetByID(ctx, "ws-1").Return(workspace, nil)
		repo.EXPECT().Update(ctx, workspace).Times(0)

		integration, waiting, _, err := service.SetIntegrationEnabled(ctx, domain.SetIntegrationEnabledRequest{
			WorkspaceID: "ws-1", IntegrationID: "intg-1", Enabled: enabled(false), Reason: "saying it again",
		})

		require.NoError(t, err)
		require.NotNil(t, integration.Enabled)
		assert.False(t, *integration.Enabled)
		assert.Equal(t, "the monthly clean", integration.DisabledReason, "the no-op did not rewrite the reason")
		assert.EqualValues(t, 7, waiting, "the waiting count is still answered")
		_, skipped := record.Finalize(200)
		assert.True(t, skipped, "no audit row: the switch did not move")
	})

	t.Run("a workspace without the queue wired still switches, answering zero", func(t *testing.T) {
		service, repo, auth, workspace, _ := switchService(t)
		service.SetEmailQueueCounter(nil)
		ctx := context.Background()
		ownerAuthed(auth, ctx, "user-7")
		repo.EXPECT().GetByID(ctx, "ws-1").Return(workspace, nil)
		repo.EXPECT().SetIntegrationSwitch(ctx, "ws-1", "intg-1", gomock.Any()).Return(true, nil)

		_, waiting, _, err := service.SetIntegrationEnabled(ctx, domain.SetIntegrationEnabledRequest{
			WorkspaceID: "ws-1", IntegrationID: "intg-1", Enabled: enabled(false), Reason: "r",
		})
		require.NoError(t, err)
		assert.Zero(t, waiting)
	})

	t.Run("refusals", func(t *testing.T) {
		t.Run("not an owner", func(t *testing.T) {
			service, _, auth, _, _ := switchService(t)
			ctx := context.Background()
			auth.EXPECT().AuthenticateUserForWorkspace(ctx, "ws-1").
				Return(ctx, &domain.User{ID: "u"}, &domain.UserWorkspace{Role: "member"}, nil)

			_, _, _, err := service.SetIntegrationEnabled(ctx, domain.SetIntegrationEnabledRequest{
				WorkspaceID: "ws-1", IntegrationID: "intg-1", Enabled: enabled(false), Reason: "r"})

			var unauthorized *domain.ErrUnauthorized
			require.ErrorAs(t, err, &unauthorized)
		})

		t.Run("an integration that is not there", func(t *testing.T) {
			service, repo, auth, workspace, _ := switchService(t)
			ctx := context.Background()
			ownerAuthed(auth, ctx, "user-7")
			repo.EXPECT().GetByID(ctx, "ws-1").Return(workspace, nil)

			_, _, _, err := service.SetIntegrationEnabled(ctx, domain.SetIntegrationEnabledRequest{
				WorkspaceID: "ws-1", IntegrationID: "gone", Enabled: enabled(false), Reason: "r"})
			var validation domain.ValidationError
			require.ErrorAs(t, err, &validation)
		})

		t.Run("an integration of another type has no switch", func(t *testing.T) {
			service, repo, auth, workspace, _ := switchService(t)
			workspace.Integrations = append(workspace.Integrations, domain.Integration{
				ID: "intg-2", Name: "Probe", Type: domain.IntegrationTypeEmailValidation,
				EmailValidationSettings: &domain.EmailValidationSettings{EndpointURL: "https://reacher.example.test", Enabled: true},
			})
			ctx := context.Background()
			ownerAuthed(auth, ctx, "user-7")
			repo.EXPECT().GetByID(ctx, "ws-1").Return(workspace, nil)

			_, _, _, err := service.SetIntegrationEnabled(ctx, domain.SetIntegrationEnabledRequest{
				WorkspaceID: "ws-1", IntegrationID: "intg-2", Enabled: enabled(false), Reason: "r"})
			var validation domain.ValidationError
			require.ErrorAs(t, err, &validation)
			assert.Contains(t, err.Error(), "email integrations")
		})

		t.Run("a request that names no switch or no reason", func(t *testing.T) {
			service, _, auth, _, _ := switchService(t)
			ctx := context.Background()
			ownerAuthed(auth, ctx, "user-7")
			_, _, _, err := service.SetIntegrationEnabled(ctx, domain.SetIntegrationEnabledRequest{
				WorkspaceID: "ws-1", IntegrationID: "intg-1", Reason: "r"})
			var validation domain.ValidationError
			require.ErrorAs(t, err, &validation)
		})
	})
}

// The console sends the whole provider back on workspaces.updateIntegration; the switch is
// not that request's to change, whatever its body says or leaves out.
func TestWorkspaceService_UpdateIntegrationKeepsTheSwitch(t *testing.T) {
	for _, name := range []string{"a body that leaves the switch out", "a body that names it"} {
		t.Run(name, func(t *testing.T) {
			service, repo, auth, workspace, _ := switchService(t)
			workspace.Integrations[0].Enabled = offSwitch()
			workspace.Integrations[0].DisabledReason = "the monthly clean"
			workspace.Integrations[0].DisabledBy = "user-7"
			ctx := context.Background()
			ownerAuthed(auth, ctx, "user-7")
			repo.EXPECT().GetByID(ctx, "ws-1").Return(workspace, nil)
			repo.EXPECT().Update(ctx, workspace).DoAndReturn(func(_ context.Context, saved *domain.Workspace) error {
				require.Len(t, saved.Integrations, 1)
				stored := saved.Integrations[0]
				require.NotNil(t, stored.Enabled, "the switch is carried by the update, not dropped to absent")
				assert.False(t, *stored.Enabled)
				assert.Equal(t, "the monthly clean", stored.DisabledReason)
				assert.Equal(t, "user-7", stored.DisabledBy)
				return nil
			})

			request := domain.UpdateIntegrationRequest{
				WorkspaceID:   "ws-1",
				IntegrationID: "intg-1",
				Name:          "Renamed",
				Provider:      workspace.Integrations[0].EmailProvider,
			}
			// The request type carries no switch at all: a body that names `enabled` has
			// nowhere to land, which is the other half of "kept whatever the body says".
			require.NoError(t, service.UpdateIntegration(ctx, request))
		})
	}
}
