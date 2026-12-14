package service

import (
	"context"
	"errors"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

// checkedWorkspaceRepo is a workspace repository that can say whether the record of changes can be written, as the real one can.
type checkedWorkspaceRepo struct {
	*mocks.MockWorkspaceRepository
	canWrite error
	asked    int
}

func (r *checkedWorkspaceRepo) CheckRecordOfChanges(context.Context) error {
	r.asked++
	return r.canWrite
}

// A deletion asks whether the record can be written before it tears anything down, and a refusal removes nothing: no integration, no provider
// resource, no key, no task. A deletion that fails after that says what it had already removed.
func TestWorkspaceService_DeleteWorkspace_AsksTheRecordBeforeTearingAnythingDown(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	repo := &checkedWorkspaceRepo{MockWorkspaceRepository: mocks.NewMockWorkspaceRepository(ctrl)}
	taskRepo := mocks.NewMockTaskRepository(ctrl)
	logger := pkgmocks.NewMockLogger(ctrl)
	logger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(logger).AnyTimes()
	logger.EXPECT().Error(gomock.Any()).AnyTimes()
	logger.EXPECT().Warn(gomock.Any()).AnyTimes()
	logger.EXPECT().Info(gomock.Any()).AnyTimes()
	auth := mocks.NewMockAuthService(ctrl)
	webhooks := mocks.NewMockWebhookRegistrationService(ctrl)
	service := NewWorkspaceService(repo, mocks.NewMockUserRepository(ctrl), taskRepo, logger, mocks.NewMockUserServiceInterface(ctrl), auth,
		pkgmocks.NewMockMailer(ctrl), &config.Config{Environment: "development"}, mocks.NewMockContactService(ctrl), mocks.NewMockListService(ctrl),
		mocks.NewMockContactListService(ctrl), mocks.NewMockTemplateService(ctrl), webhooks, "secret_key", &SupabaseService{}, &DNSVerificationService{},
		&BlogService{}, fullyLicensedProvider(ctrl))

	ctx := context.Background()
	owner := &domain.UserWorkspace{UserID: "u", WorkspaceID: "ws", Role: "owner"}
	workspace := func() *domain.Workspace {
		return &domain.Workspace{ID: "ws", Name: "W", Integrations: []domain.Integration{
			{ID: "ses", Name: "SES", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSES}},
		}}
	}

	t.Run("a record that cannot be written removes nothing", func(t *testing.T) {
		repo.canWrite, repo.asked = domain.ErrRecordOfChangesCannotWrite, 0
		auth.EXPECT().AuthenticateUserForWorkspace(ctx, "ws").Return(ctx, &domain.User{ID: "u"}, owner, nil)
		repo.MockWorkspaceRepository.EXPECT().GetByID(ctx, "ws").Return(workspace(), nil)
		// no expectation on the task repository, the webhook registration service or the workspace repository's other methods: any call fails the test

		err := service.DeleteWorkspace(ctx, "ws")
		require.Error(t, err)
		assert.ErrorIs(t, err, domain.ErrRecordOfChangesCannotWrite)
		assert.Equal(t, 1, repo.asked)
	})

	t.Run("a deletion that fails after the teardown says what was removed", func(t *testing.T) {
		repo.canWrite, repo.asked = nil, 0
		auth.EXPECT().AuthenticateUserForWorkspace(ctx, "ws").Return(ctx, &domain.User{ID: "u"}, owner, nil).Times(2)
		repo.MockWorkspaceRepository.EXPECT().GetByID(ctx, "ws").Return(workspace(), nil).Times(2)
		webhooks.EXPECT().DeleteIntegrationResources(gomock.Any(), "ws", "ses").Return(nil)
		repo.MockWorkspaceRepository.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
		taskRepo.EXPECT().DeleteAll(ctx, "ws").Return(nil)
		cause := errors.New("the drop failed")
		repo.MockWorkspaceRepository.EXPECT().Delete(ctx, "ws").Return(cause)

		err := service.DeleteWorkspace(ctx, "ws")
		var incomplete *domain.WorkspaceDeletionIncompleteError
		require.ErrorAs(t, err, &incomplete)
		assert.Equal(t, 1, incomplete.IntegrationsRemoved)
		assert.Empty(t, incomplete.IntegrationsKept)
		assert.Empty(t, incomplete.ProviderResourcesLeft)
		assert.True(t, incomplete.TasksRemoved)
		assert.ErrorIs(t, err, cause)
		assert.Equal(t, 1, repo.asked)
	})

	// G4. One provider teardown fails: the integration is taken out all the same (its failure is only logged, as it always was), and the answer
	// names it as one whose resources at the provider are still there, and does not say they were removed.
	t.Run("an integration whose provider teardown fails is named, and counted as removed", func(t *testing.T) {
		repo.canWrite, repo.asked = nil, 0
		two := func() *domain.Workspace {
			return &domain.Workspace{ID: "ws", Name: "W", Integrations: []domain.Integration{
				{ID: "ses1", Name: "SES One", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSES}},
				{ID: "ses2", Name: "SES Two", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSES}},
			}}
		}
		auth.EXPECT().AuthenticateUserForWorkspace(ctx, "ws").Return(ctx, &domain.User{ID: "u"}, owner, nil).Times(3)
		repo.MockWorkspaceRepository.EXPECT().GetByID(ctx, "ws").DoAndReturn(func(context.Context, string) (*domain.Workspace, error) { return two(), nil }).Times(3)
		webhooks.EXPECT().DeleteIntegrationResources(gomock.Any(), "ws", "ses1").Return(nil)
		webhooks.EXPECT().DeleteIntegrationResources(gomock.Any(), "ws", "ses2").Return(errors.New("the provider refused"))
		repo.MockWorkspaceRepository.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).Times(2)
		taskRepo.EXPECT().DeleteAll(ctx, "ws").Return(nil)
		repo.MockWorkspaceRepository.EXPECT().Delete(ctx, "ws").Return(errors.New("the drop failed"))

		var incomplete *domain.WorkspaceDeletionIncompleteError
		require.ErrorAs(t, service.DeleteWorkspace(ctx, "ws"), &incomplete)
		assert.Equal(t, 2, incomplete.IntegrationsRemoved)
		assert.Equal(t, []string{"SES Two (ses2)"}, incomplete.ProviderResourcesLeft)
		assert.Empty(t, incomplete.IntegrationsKept)
		said := incomplete.WhatWasDone()
		assert.Contains(t, said, "2 integrations were removed")
		assert.Contains(t, said, "The resources at the provider of SES Two (ses2) could not be removed")
		assert.NotContains(t, said, "SES One", "the one that went well is not named as a failure")
	})

	// G4. An integration that cannot be removed stays in the workspace: the answer names it and does not count it.
	t.Run("an integration that could not be removed is named and not counted", func(t *testing.T) {
		repo.canWrite, repo.asked = nil, 0
		two := func() *domain.Workspace {
			return &domain.Workspace{ID: "ws", Name: "W", Integrations: []domain.Integration{
				{ID: "ses1", Name: "SES One", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSES}},
				{ID: "ses2", Name: "SES Two", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSES}},
			}}
		}
		auth.EXPECT().AuthenticateUserForWorkspace(ctx, "ws").Return(ctx, &domain.User{ID: "u"}, owner, nil).Times(3)
		repo.MockWorkspaceRepository.EXPECT().GetByID(ctx, "ws").DoAndReturn(func(context.Context, string) (*domain.Workspace, error) { return two(), nil }).Times(3)
		webhooks.EXPECT().DeleteIntegrationResources(gomock.Any(), "ws", gomock.Any()).Return(nil).Times(2)
		gomock.InOrder(
			repo.MockWorkspaceRepository.EXPECT().Update(gomock.Any(), gomock.Any()).Return(errors.New("the save failed")),
			repo.MockWorkspaceRepository.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil),
		)
		taskRepo.EXPECT().DeleteAll(ctx, "ws").Return(errors.New("the tasks are locked"))
		repo.MockWorkspaceRepository.EXPECT().Delete(ctx, "ws").Return(errors.New("the drop failed"))

		var incomplete *domain.WorkspaceDeletionIncompleteError
		require.ErrorAs(t, service.DeleteWorkspace(ctx, "ws"), &incomplete)
		assert.Equal(t, 1, incomplete.IntegrationsRemoved)
		assert.Equal(t, []string{"SES One (ses1)"}, incomplete.IntegrationsKept)
		assert.Empty(t, incomplete.ProviderResourcesLeft)
		assert.False(t, incomplete.TasksRemoved)
		said := incomplete.WhatWasDone()
		assert.Contains(t, said, "1 integration was removed")
		assert.Contains(t, said, "The integration SES One (ses1) could not be removed and is still in the workspace")
		assert.Contains(t, said, "Its tasks could not be removed")
		assert.NotContains(t, said, "Its tasks were removed")
	})

	// G4. The workspace that is not there any more when it is dropped has had its cleanup done, so the answer says what that was.
	t.Run("a workspace that is not there when it is dropped goes through the answer of what was done", func(t *testing.T) {
		repo.canWrite, repo.asked = nil, 0
		auth.EXPECT().AuthenticateUserForWorkspace(ctx, "ws").Return(ctx, &domain.User{ID: "u"}, owner, nil)
		repo.MockWorkspaceRepository.EXPECT().GetByID(ctx, "ws").Return(&domain.Workspace{ID: "ws", Name: "W"}, nil)
		taskRepo.EXPECT().DeleteAll(ctx, "ws").Return(nil)
		repo.MockWorkspaceRepository.EXPECT().Delete(ctx, "ws").Return(&domain.ErrWorkspaceNotFound{WorkspaceID: "ws"})

		err := service.DeleteWorkspace(ctx, "ws")
		var incomplete *domain.WorkspaceDeletionIncompleteError
		require.ErrorAs(t, err, &incomplete)
		assert.True(t, incomplete.NotFound())
		assert.True(t, incomplete.TasksRemoved)
		assert.Zero(t, incomplete.IntegrationsRemoved)
		var notFound *domain.ErrWorkspaceNotFound
		assert.ErrorAs(t, err, &notFound, "the cause is still there to be read")
	})

	// H3. The workspace is gone when it is dropped and an integration could not be removed before: the answer does not say it is still in it.
	t.Run("an integration that could not be removed from a workspace that is gone is not said to be still in it", func(t *testing.T) {
		repo.canWrite, repo.asked = nil, 0
		auth.EXPECT().AuthenticateUserForWorkspace(ctx, "ws").Return(ctx, &domain.User{ID: "u"}, owner, nil).Times(2)
		repo.MockWorkspaceRepository.EXPECT().GetByID(ctx, "ws").DoAndReturn(func(context.Context, string) (*domain.Workspace, error) { return workspace(), nil }).Times(2)
		webhooks.EXPECT().DeleteIntegrationResources(gomock.Any(), "ws", "ses").Return(nil)
		repo.MockWorkspaceRepository.EXPECT().Update(gomock.Any(), gomock.Any()).Return(errors.New("the save failed"))
		taskRepo.EXPECT().DeleteAll(ctx, "ws").Return(nil)
		repo.MockWorkspaceRepository.EXPECT().Delete(ctx, "ws").Return(&domain.ErrWorkspaceNotFound{WorkspaceID: "ws"})

		var incomplete *domain.WorkspaceDeletionIncompleteError
		require.ErrorAs(t, service.DeleteWorkspace(ctx, "ws"), &incomplete)
		assert.Equal(t, []string{"SES (ses)"}, incomplete.IntegrationsKept)
		said := incomplete.WhatWasDone()
		assert.Contains(t, said, "The integration SES (ses) could not be removed before the workspace was deleted")
		assert.NotContains(t, said, "still in the workspace")
	})
}

// H2. The answer of a deletion about the resources at a provider is what the REAL DeleteIntegrationResources found: the real service is wired in
// and only the provider, which is the far side, is a stand-in. A failure of the provider's webhooks, or of its sending resources, reaches the
// answer; with none the integration is not named.
func TestWorkspaceService_DeleteWorkspace_NamesTheIntegrationsWhoseProviderResourcesStay(t *testing.T) {
	for name, tc := range map[string]struct {
		unregister error
		teardown   error
		left       []string
	}{
		"nothing fails":                    {nil, nil, nil},
		"the webhooks cannot be taken off": {errors.New("the provider refused the webhooks"), nil, []string{"SES (ses)"}},
		"the sending resources stay":       {nil, errors.New("the tenant is still in use"), []string{"SES (ses)"}},
		"both fail":                        {errors.New("the provider refused the webhooks"), errors.New("the tenant is still in use"), []string{"SES (ses)"}},
	} {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			repo := &checkedWorkspaceRepo{MockWorkspaceRepository: mocks.NewMockWorkspaceRepository(ctrl)}
			taskRepo := mocks.NewMockTaskRepository(ctrl)
			logger := pkgmocks.NewMockLogger(ctrl)
			logger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(logger).AnyTimes()
			logger.EXPECT().Error(gomock.Any()).AnyTimes()
			logger.EXPECT().Warn(gomock.Any()).AnyTimes()
			logger.EXPECT().Info(gomock.Any()).AnyTimes()
			auth := mocks.NewMockAuthService(ctrl)

			provider := &fakeProviderWithTeardown{MockWebhookProvider: mocks.NewMockWebhookProvider(ctrl), teardownErr: tc.teardown}
			provider.EXPECT().UnregisterWebhooks(gomock.Any(), "ws", "ses", gomock.Any()).Return(tc.unregister)
			realWebhooks := &WebhookRegistrationService{
				workspaceRepo:    repo,
				authService:      auth,
				logger:           logger,
				webhookProviders: map[domain.EmailProviderKind]domain.WebhookProvider{domain.EmailProviderKindSES: provider},
			}
			service := NewWorkspaceService(repo, mocks.NewMockUserRepository(ctrl), taskRepo, logger, mocks.NewMockUserServiceInterface(ctrl), auth,
				pkgmocks.NewMockMailer(ctrl), &config.Config{Environment: "development"}, mocks.NewMockContactService(ctrl), mocks.NewMockListService(ctrl),
				mocks.NewMockContactListService(ctrl), mocks.NewMockTemplateService(ctrl), realWebhooks, "secret_key", &SupabaseService{}, &DNSVerificationService{},
				&BlogService{}, fullyLicensedProvider(ctrl))

			ctx := context.Background()
			owner := &domain.UserWorkspace{UserID: "u", WorkspaceID: "ws", Role: "owner"}
			workspace := func() *domain.Workspace {
				return &domain.Workspace{ID: "ws", Name: "W", Integrations: []domain.Integration{
					{ID: "ses", Name: "SES", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSES}},
				}}
			}
			auth.EXPECT().AuthenticateUserForWorkspace(ctx, "ws").Return(ctx, &domain.User{ID: "u"}, owner, nil).Times(2)
			// the deletion reads the workspace, the integration's removal reads it, and the real teardown reads the provider's settings from it
			repo.MockWorkspaceRepository.EXPECT().GetByID(ctx, "ws").DoAndReturn(func(context.Context, string) (*domain.Workspace, error) { return workspace(), nil }).Times(3)
			repo.MockWorkspaceRepository.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
			taskRepo.EXPECT().DeleteAll(ctx, "ws").Return(nil)
			repo.MockWorkspaceRepository.EXPECT().Delete(ctx, "ws").Return(errors.New("the drop failed"))

			var incomplete *domain.WorkspaceDeletionIncompleteError
			require.ErrorAs(t, service.DeleteWorkspace(ctx, "ws"), &incomplete)
			assert.Equal(t, 1, incomplete.IntegrationsRemoved, "the integration is taken out whatever the provider said")
			assert.Equal(t, tc.left, incomplete.ProviderResourcesLeft)
			assert.Equal(t, 1, provider.teardowns, "the sending resources are tried even when the webhooks failed")
			if tc.left != nil {
				assert.Contains(t, incomplete.WhatWasDone(), "The resources at the provider of SES (ses) could not be removed and are still there")
			} else {
				assert.NotContains(t, incomplete.WhatWasDone(), "provider")
			}
		})
	}
}

// fakeProviderWithTeardown is an email provider that can also tear down its sending resources, as the SES one does.
type fakeProviderWithTeardown struct {
	*mocks.MockWebhookProvider
	teardownErr error
	teardowns   int
}

func (p *fakeProviderWithTeardown) DeleteSendingResources(context.Context, string, string, *domain.EmailProvider) error {
	p.teardowns++
	return p.teardownErr
}
