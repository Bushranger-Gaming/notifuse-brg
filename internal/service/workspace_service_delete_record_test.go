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
		assert.Equal(t, 1, incomplete.Integrations)
		assert.ErrorIs(t, err, cause)
		assert.Equal(t, 1, repo.asked)
	})

	t.Run("a workspace that is not there is not a deletion that was begun", func(t *testing.T) {
		repo.canWrite, repo.asked = nil, 0
		auth.EXPECT().AuthenticateUserForWorkspace(ctx, "ws").Return(ctx, &domain.User{ID: "u"}, owner, nil)
		repo.MockWorkspaceRepository.EXPECT().GetByID(ctx, "ws").Return(&domain.Workspace{ID: "ws", Name: "W"}, nil)
		taskRepo.EXPECT().DeleteAll(ctx, "ws").Return(nil)
		repo.MockWorkspaceRepository.EXPECT().Delete(ctx, "ws").Return(&domain.ErrWorkspaceNotFound{WorkspaceID: "ws"})

		err := service.DeleteWorkspace(ctx, "ws")
		var incomplete *domain.WorkspaceDeletionIncompleteError
		assert.False(t, errors.As(err, &incomplete))
		var notFound *domain.ErrWorkspaceNotFound
		assert.ErrorAs(t, err, &notFound)
	})
}
