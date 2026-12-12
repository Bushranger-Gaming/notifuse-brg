package service

import (
	"context"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newWorkspaceServiceForEmailValidation(t *testing.T) (*WorkspaceService, *mocks.MockWorkspaceRepository, *mocks.MockAuthService) {
	t.Helper()
	ctrl := gomock.NewController(t)
	repo := mocks.NewMockWorkspaceRepository(ctrl)
	auth := mocks.NewMockAuthService(ctrl)
	logger := pkgmocks.NewMockLogger(ctrl)
	logger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(logger).AnyTimes()
	logger.EXPECT().Error(gomock.Any()).AnyTimes()
	logger.EXPECT().Info(gomock.Any()).AnyTimes()
	svc := NewWorkspaceService(
		repo, mocks.NewMockUserRepository(ctrl), mocks.NewMockTaskRepository(ctrl), logger,
		mocks.NewMockUserServiceInterface(ctrl), auth, pkgmocks.NewMockMailer(ctrl),
		&config.Config{RootEmail: "test@example.com"},
		mocks.NewMockContactService(ctrl), mocks.NewMockListService(ctrl), mocks.NewMockContactListService(ctrl),
		mocks.NewMockTemplateService(ctrl), mocks.NewMockWebhookRegistrationService(ctrl),
		"secret_key", &SupabaseService{}, &DNSVerificationService{}, &BlogService{}, fullyLicensedProvider(ctrl),
	)
	return svc, repo, auth
}

func asOwner(auth *mocks.MockAuthService) {
	auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws1").
		Return(context.Background(), &domain.User{ID: "u1"}, &domain.UserWorkspace{UserID: "u1", WorkspaceID: "ws1", Role: "owner"}, nil)
}

func TestWorkspaceService_CreateEmailValidationIntegration(t *testing.T) {
	t.Run("stores the secret encrypted and the settings as typed", func(t *testing.T) {
		svc, repo, auth := newWorkspaceServiceForEmailValidation(t)
		asOwner(auth)
		repo.EXPECT().GetByID(gomock.Any(), "ws1").Return(&domain.Workspace{ID: "ws1"}, nil)
		repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ws *domain.Workspace) error {
			require.Len(t, ws.Integrations, 1)
			got := ws.Integrations[0]
			assert.Equal(t, domain.IntegrationTypeEmailValidation, got.Type)
			require.NotNil(t, got.EmailValidationSettings)
			assert.Equal(t, "https://validator.example.test", got.EmailValidationSettings.EndpointURL)
			assert.Equal(t, "id.access", got.EmailValidationSettings.AccessClientID)
			assert.Empty(t, got.EmailValidationSettings.AccessClientSecret, "no plaintext reaches the repository")
			assert.NotEmpty(t, got.EmailValidationSettings.EncryptedAccessClientSecret)
			assert.Equal(t, 4, got.EmailValidationSettings.PacePerMinute)
			return nil
		})
		id, err := svc.CreateIntegration(context.Background(), domain.CreateIntegrationRequest{
			WorkspaceID: "ws1", Name: "Email validation", Type: domain.IntegrationTypeEmailValidation,
			EmailValidationSettings: &domain.EmailValidationSettings{
				EndpointURL: "https://validator.example.test/", AccessClientID: "id.access", AccessClientSecret: "tok", Enabled: true, PacePerMinute: 4,
			},
		})
		require.NoError(t, err)
		assert.NotEmpty(t, id)
	})

	t.Run("a workspace has one: a second is refused and nothing is written", func(t *testing.T) {
		svc, repo, auth := newWorkspaceServiceForEmailValidation(t)
		asOwner(auth)
		repo.EXPECT().GetByID(gomock.Any(), "ws1").Return(&domain.Workspace{ID: "ws1", Integrations: []domain.Integration{{
			ID: "ev1", Name: "x", Type: domain.IntegrationTypeEmailValidation,
			EmailValidationSettings: &domain.EmailValidationSettings{EndpointURL: "https://a.test"},
		}}}, nil)
		_, err := svc.CreateIntegration(context.Background(), domain.CreateIntegrationRequest{
			WorkspaceID: "ws1", Name: "Another", Type: domain.IntegrationTypeEmailValidation,
			EmailValidationSettings: &domain.EmailValidationSettings{EndpointURL: "https://b.test"},
		})
		var invalid domain.ValidationError
		require.ErrorAs(t, err, &invalid)
		assert.Contains(t, err.Error(), "already has an email validation integration")
	})
}

func TestWorkspaceService_UpdateEmailValidationIntegration(t *testing.T) {
	existing := func() *domain.Workspace {
		return &domain.Workspace{ID: "ws1", Integrations: []domain.Integration{{
			ID: "ev1", Name: "Email validation", Type: domain.IntegrationTypeEmailValidation,
			EmailValidationSettings: &domain.EmailValidationSettings{
				EndpointURL: "https://old.test", AccessClientID: "id.access", EncryptedAccessClientSecret: "encrypted-existing", Enabled: true,
			},
		}}}
	}

	t.Run("a blank secret keeps the stored one at the same address", func(t *testing.T) {
		svc, repo, auth := newWorkspaceServiceForEmailValidation(t)
		asOwner(auth)
		repo.EXPECT().GetByID(gomock.Any(), "ws1").Return(existing(), nil)
		repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ws *domain.Workspace) error {
			got := ws.Integrations[0].EmailValidationSettings
			assert.Equal(t, "encrypted-existing", got.EncryptedAccessClientSecret)
			assert.Equal(t, "https://old.test", got.EndpointURL)
			assert.Equal(t, 6, got.PacePerMinute)
			assert.False(t, got.Enabled)
			return nil
		})
		require.NoError(t, svc.UpdateIntegration(context.Background(), domain.UpdateIntegrationRequest{
			WorkspaceID: "ws1", IntegrationID: "ev1", Name: "Email validation",
			EmailValidationSettings: &domain.EmailValidationSettings{EndpointURL: "https://old.test", AccessClientID: "id.access", PacePerMinute: 6},
		}))
	})

	t.Run("a typed secret replaces it, encrypted", func(t *testing.T) {
		svc, repo, auth := newWorkspaceServiceForEmailValidation(t)
		asOwner(auth)
		repo.EXPECT().GetByID(gomock.Any(), "ws1").Return(existing(), nil)
		repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ws *domain.Workspace) error {
			got := ws.Integrations[0].EmailValidationSettings
			assert.NotEqual(t, "encrypted-existing", got.EncryptedAccessClientSecret)
			assert.NotEmpty(t, got.EncryptedAccessClientSecret)
			assert.Empty(t, got.AccessClientSecret)
			return nil
		})
		require.NoError(t, svc.UpdateIntegration(context.Background(), domain.UpdateIntegrationRequest{
			WorkspaceID: "ws1", IntegrationID: "ev1", Name: "Email validation",
			EmailValidationSettings: &domain.EmailValidationSettings{EndpointURL: "https://old.test", AccessClientID: "id.access", AccessClientSecret: "rotated"},
		}))
	})

	t.Run("clearing the client id moves the probe off Access and drops the old secret", func(t *testing.T) {
		svc, repo, auth := newWorkspaceServiceForEmailValidation(t)
		asOwner(auth)
		repo.EXPECT().GetByID(gomock.Any(), "ws1").Return(existing(), nil)
		repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ws *domain.Workspace) error {
			got := ws.Integrations[0].EmailValidationSettings
			assert.Empty(t, got.AccessClientID)
			assert.Empty(t, got.EncryptedAccessClientSecret)
			return nil
		})
		require.NoError(t, svc.UpdateIntegration(context.Background(), domain.UpdateIntegrationRequest{
			WorkspaceID: "ws1", IntegrationID: "ev1", Name: "Email validation",
			EmailValidationSettings: &domain.EmailValidationSettings{EndpointURL: "http://reacher:8080"},
		}))
	})

	t.Run("a request with no settings keeps them all", func(t *testing.T) {
		svc, repo, auth := newWorkspaceServiceForEmailValidation(t)
		asOwner(auth)
		repo.EXPECT().GetByID(gomock.Any(), "ws1").Return(existing(), nil)
		repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ws *domain.Workspace) error {
			got := ws.Integrations[0]
			assert.Equal(t, "Renamed", got.Name)
			assert.Equal(t, "https://old.test", got.EmailValidationSettings.EndpointURL)
			assert.Equal(t, "encrypted-existing", got.EmailValidationSettings.EncryptedAccessClientSecret)
			return nil
		})
		require.NoError(t, svc.UpdateIntegration(context.Background(), domain.UpdateIntegrationRequest{
			WorkspaceID: "ws1", IntegrationID: "ev1", Name: "Renamed",
		}))
	})
}

// D18: the unknown page policy of a group is kept by every other save of the integration, and a save
// that names it (the default included) is what is saved.
func TestWorkspaceService_UpdateEmailValidationIntegrationKeepsTheUnknownPagePolicy(t *testing.T) {
	existing := func() *domain.Workspace {
		return &domain.Workspace{ID: "ws1", Integrations: []domain.Integration{{
			ID: "ev1", Name: "Email validation", Type: domain.IntegrationTypeEmailValidation,
			EmailValidationSettings: &domain.EmailValidationSettings{
				EndpointURL: "https://old.test", AccessClientID: "id.access", EncryptedAccessClientSecret: "encrypted-existing", Enabled: true,
				Groups: map[string]*domain.EmailValidationGroupSettings{
					domain.EmailValidationGroupMicrosoft: {Method: domain.EmailValidationMethodBrowser, UnknownPagePolicy: domain.EmailValidationUnknownPageNotChecked},
				},
			},
		}}}
	}
	save := func(t *testing.T, groups map[string]*domain.EmailValidationGroupSettings, check func(*domain.EmailValidationSettings)) {
		svc, repo, auth := newWorkspaceServiceForEmailValidation(t)
		asOwner(auth)
		repo.EXPECT().GetByID(gomock.Any(), "ws1").Return(existing(), nil)
		repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ws *domain.Workspace) error {
			check(ws.Integrations[0].EmailValidationSettings)
			return nil
		})
		require.NoError(t, svc.UpdateIntegration(context.Background(), domain.UpdateIntegrationRequest{
			WorkspaceID: "ws1", IntegrationID: "ev1", Name: "Email validation",
			EmailValidationSettings: &domain.EmailValidationSettings{EndpointURL: "https://old.test", AccessClientID: "id.access", PacePerMinute: 6, Groups: groups},
		}))
	}
	t.Run("a save without the groups keeps it", func(t *testing.T) {
		save(t, nil, func(got *domain.EmailValidationSettings) {
			assert.Equal(t, domain.EmailValidationUnknownPageNotChecked, got.UnknownPagePolicyOf(domain.EmailValidationGroupMicrosoft))
		})
	})
	t.Run("a save of the group that leaves it out keeps it, and what else the save says is kept", func(t *testing.T) {
		save(t, map[string]*domain.EmailValidationGroupSettings{
			domain.EmailValidationGroupMicrosoft: {Method: domain.EmailValidationMethodSMTP, PacePerMinute: 3},
		}, func(got *domain.EmailValidationSettings) {
			assert.Equal(t, domain.EmailValidationUnknownPageNotChecked, got.UnknownPagePolicyOf(domain.EmailValidationGroupMicrosoft))
			assert.Equal(t, domain.EmailValidationMethodSMTP, got.MethodOf(domain.EmailValidationGroupMicrosoft))
			assert.Equal(t, 3, got.GroupPaceOf(domain.EmailValidationGroupMicrosoft))
		})
	})
	t.Run("a save that names it changes it", func(t *testing.T) {
		save(t, map[string]*domain.EmailValidationGroupSettings{
			domain.EmailValidationGroupMicrosoft: {UnknownPagePolicy: domain.EmailValidationUnknownPageNoAnswer},
		}, func(got *domain.EmailValidationSettings) {
			assert.Equal(t, domain.EmailValidationUnknownPageNoAnswer, got.UnknownPagePolicyOf(domain.EmailValidationGroupMicrosoft))
		})
	})
}

// The console form knows the endpoint, the token, the pace and the daily cap. A save of those must not
// reset what it doesn't show: Microsoft would fall back to "off", and its people would be added as not
// checked without anybody having chosen that.
func TestWorkspaceService_UpdateEmailValidationIntegrationKeepsWhatTheSaveDoesNotName(t *testing.T) {
	yes, no, slow, none := true, false, 180, 0
	stored := func() *domain.EmailValidationSettings {
		return &domain.EmailValidationSettings{
			EndpointURL: "https://old.test", AccessClientID: "id.access", EncryptedAccessClientSecret: "encrypted-existing", Enabled: true,
			PacePerMinute: 3, UnknownRetryMinutes: 60, DailyCap: 900, ProbeIP: "203.0.113.7", ControlAddress: "qa@example.test", WebStopMax: 7, WebStopOutlookMax: 20,
			TypoSuggestions: &no, DisposableCheck: &no,
			Groups: map[string]*domain.EmailValidationGroupSettings{
				domain.EmailValidationGroupMicrosoft: {Method: domain.EmailValidationMethodBrowser, PacePerMinute: 3, SecondsBetweenChecks: &slow, SafeProvesMailbox: &no,
					UnknownPolicy: domain.EmailValidationUnknownRejectAfterRetry, UnknownPagePolicy: domain.EmailValidationUnknownPageNotChecked},
				domain.EmailValidationGroupGmail: {PacePerMinute: 1},
			},
		}
	}
	save := func(t *testing.T, req *domain.EmailValidationSettings) *domain.EmailValidationSettings {
		t.Helper()
		svc, repo, auth := newWorkspaceServiceForEmailValidation(t)
		asOwner(auth)
		repo.EXPECT().GetByID(gomock.Any(), "ws1").Return(&domain.Workspace{ID: "ws1", Integrations: []domain.Integration{{
			ID: "ev1", Name: "Email validation", Type: domain.IntegrationTypeEmailValidation, EmailValidationSettings: stored(),
		}}}, nil)
		var got *domain.EmailValidationSettings
		repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ws *domain.Workspace) error {
			got = ws.Integrations[0].EmailValidationSettings
			return nil
		})
		req.EndpointURL, req.AccessClientID = "https://old.test", "id.access"
		require.NoError(t, svc.UpdateIntegration(context.Background(), domain.UpdateIntegrationRequest{
			WorkspaceID: "ws1", IntegrationID: "ev1", Name: "Email validation", EmailValidationSettings: req,
		}))
		return got
	}

	t.Run("only the daily cap is changed", func(t *testing.T) {
		got := save(t, &domain.EmailValidationSettings{DailyCap: 500})
		want := stored()
		assert.Equal(t, 500, got.DailyCap)
		assert.Equal(t, want.Groups, got.Groups, "every provider's settings stay")
		assert.Equal(t, domain.EmailValidationMethodBrowser, got.MethodOf(domain.EmailValidationGroupMicrosoft), "Microsoft is not switched off by it")
		assert.Equal(t, domain.EmailValidationLaneLimits{A: 7, B: 20}, got.WebStopLimits())
		assert.Equal(t, 3, got.EffectivePacePerMinute())
		assert.Equal(t, 60, got.EffectiveUnknownRetryMinutes())
		assert.Equal(t, "203.0.113.7", got.ProbeIP)
		assert.Equal(t, "qa@example.test", got.ControlAddress)
		assert.False(t, got.TypoSuggestionsOn())
		assert.False(t, got.DisposableCheckOn())
	})
	t.Run("a daily cap of 0 is a choice, not left out", func(t *testing.T) {
		assert.Zero(t, save(t, &domain.EmailValidationSettings{PacePerMinute: 4}).DailyCap)
	})
	t.Run("what the save names is what is stored, a default and a switch-off included", func(t *testing.T) {
		got := save(t, &domain.EmailValidationSettings{PacePerMinute: 4, WebStopMax: domain.EmailValidationDefaultWebStopMax, TypoSuggestions: &yes,
			ControlAddress: "other@example.test",
			Groups:         map[string]*domain.EmailValidationGroupSettings{domain.EmailValidationGroupMicrosoft: {Method: domain.EmailValidationMethodOff}}})
		assert.Equal(t, domain.EmailValidationMethodOff, got.MethodOf(domain.EmailValidationGroupMicrosoft))
		assert.Equal(t, 3, got.Groups[domain.EmailValidationGroupMicrosoft].PacePerMinute, "its other fields stay for when it is switched on again")
		assert.Equal(t, 3*time.Minute, got.GroupWindowOf(domain.EmailValidationGroupMicrosoft), "the slow pace too")
		assert.Equal(t, 1, got.GroupPaceOf(domain.EmailValidationGroupGmail), "and so does the other provider")
		assert.Equal(t, domain.EmailValidationLaneLimits{A: 5, B: 20}, got.WebStopLimits())
		assert.Equal(t, "other@example.test", got.ControlAddress)
		assert.True(t, got.TypoSuggestionsOn())
	})
	t.Run("0 seconds between two checks goes back to the pace per minute", func(t *testing.T) {
		got := save(t, &domain.EmailValidationSettings{Groups: map[string]*domain.EmailValidationGroupSettings{domain.EmailValidationGroupMicrosoft: {SecondsBetweenChecks: &none}}})
		assert.Equal(t, time.Minute, got.GroupWindowOf(domain.EmailValidationGroupMicrosoft))
		assert.Equal(t, 3, got.GroupPaceOf(domain.EmailValidationGroupMicrosoft))
	})
}
