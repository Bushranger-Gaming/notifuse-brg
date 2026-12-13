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
	logger.EXPECT().Warn(gomock.Any()).AnyTimes()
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
		assert.Equal(t, 3, got.PacePerMinute, "the older pace_per_minute is kept as stored though it means nothing")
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

// The mail-server way of Microsoft (microsoft_mail_server) through the real save: what a save that leaves
// it out keeps, what it refuses and names, and the server's own stamp of the special answer's switch.
func TestWorkspaceService_UpdateEmailValidationIntegrationMailServerSetting(t *testing.T) {
	mail := func(hotmail, others, special bool) *domain.EmailValidationMicrosoftMailServer {
		return &domain.EmailValidationMicrosoftMailServer{Hotmail: hotmail, Others: others, SpecialAnswerExists: special, ChecksPerMinute: 3}
	}
	stampOf := time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)
	save := func(t *testing.T, stored, req *domain.EmailValidationMicrosoftMailServer) (*domain.EmailValidationSettings, error) {
		t.Helper()
		svc, repo, auth := newWorkspaceServiceForEmailValidation(t)
		asOwner(auth)
		existing := &domain.EmailValidationSettings{EndpointURL: "https://old.test", AccessClientID: "id.access", EncryptedAccessClientSecret: "encrypted-existing", Enabled: true,
			MicrosoftMailServer: stored}
		repo.EXPECT().GetByID(gomock.Any(), "ws1").Return(&domain.Workspace{ID: "ws1", Integrations: []domain.Integration{{
			ID: "ev1", Name: "Email validation", Type: domain.IntegrationTypeEmailValidation, EmailValidationSettings: existing,
		}}}, nil)
		var got *domain.EmailValidationSettings
		repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ws *domain.Workspace) error {
			got = ws.Integrations[0].EmailValidationSettings
			return nil
		}).AnyTimes()
		err := svc.UpdateIntegration(context.Background(), domain.UpdateIntegrationRequest{
			WorkspaceID: "ws1", IntegrationID: "ev1", Name: "Email validation",
			EmailValidationSettings: &domain.EmailValidationSettings{EndpointURL: "https://old.test", AccessClientID: "id.access", MicrosoftMailServer: req},
		})
		return got, err
	}

	t.Run("a save that leaves the object out keeps the stored one", func(t *testing.T) {
		stored := mail(true, true, true)
		stored.SpecialAnswerOnSince = &stampOf
		got, err := save(t, stored, nil)
		require.NoError(t, err)
		require.NotNil(t, got.MicrosoftMailServer)
		assert.Equal(t, *stored, *got.MicrosoftMailServer, "the stamp too: nothing was switched")
	})
	t.Run("a refused save names the field and stores nothing", func(t *testing.T) {
		got, err := save(t, mail(true, false, false), &domain.EmailValidationMicrosoftMailServer{Hotmail: true, ChecksPerMinute: 17})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "checks_per_minute")
		assert.Nil(t, got, "nothing was written")
		_, err = save(t, nil, &domain.EmailValidationMicrosoftMailServer{Others: true})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Reading Microsoft's special answer has to be on for this")
		_, err = save(t, nil, &domain.EmailValidationMicrosoftMailServer{SpecialAnswerText: "too short"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "special_answer_text")
	})
	t.Run("turning the special answer from off to on is stamped, and what the request says is ignored", func(t *testing.T) {
		lie := stampOf.AddDate(-1, 0, 0)
		req := mail(true, true, true)
		req.SpecialAnswerOnSince = &lie
		before := time.Now().UTC().Add(-time.Second)
		got, err := save(t, mail(true, false, false), req)
		require.NoError(t, err)
		stamp := got.SpecialAnswerOnSince()
		require.NotNil(t, stamp)
		assert.False(t, stamp.Before(before), "the save's own time, not the request's")
	})
	t.Run("a save that leaves it on keeps the stored stamp; one that turns it off has none", func(t *testing.T) {
		stored := mail(true, true, true)
		stored.SpecialAnswerOnSince = &stampOf
		got, err := save(t, stored, mail(true, true, true))
		require.NoError(t, err)
		assert.True(t, got.SpecialAnswerOnSince().Equal(stampOf))
		got, err = save(t, stored, mail(true, false, false))
		require.NoError(t, err)
		assert.Nil(t, got.SpecialAnswerOnSince())
	})
}

// The numbers of the mailbox checks through the real save (13 Dec 2026): a number out of range is refused naming its field
// and nothing is written; one that is set is stored; a save that leaves them out keeps the stored ones.
func TestWorkspaceService_UpdateEmailValidationIntegrationNumbersOfTheChecks(t *testing.T) {
	save := func(t *testing.T, stored, req *domain.EmailValidationSettings) (*domain.EmailValidationSettings, error) {
		t.Helper()
		svc, repo, auth := newWorkspaceServiceForEmailValidation(t)
		asOwner(auth)
		stored.EndpointURL, stored.AccessClientID, stored.EncryptedAccessClientSecret, stored.Enabled = "https://old.test", "id.access", "encrypted-existing", true
		repo.EXPECT().GetByID(gomock.Any(), "ws1").Return(&domain.Workspace{ID: "ws1", Integrations: []domain.Integration{{
			ID: "ev1", Name: "Email validation", Type: domain.IntegrationTypeEmailValidation, EmailValidationSettings: stored,
		}}}, nil)
		var got *domain.EmailValidationSettings
		repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ws *domain.Workspace) error {
			got = ws.Integrations[0].EmailValidationSettings
			return nil
		}).AnyTimes()
		req.EndpointURL, req.AccessClientID = "https://old.test", "id.access"
		err := svc.UpdateIntegration(context.Background(), domain.UpdateIntegrationRequest{WorkspaceID: "ws1", IntegrationID: "ev1", Name: "Email validation", EmailValidationSettings: req})
		return got, err
	}
	mail := func(set func(m *domain.EmailValidationMicrosoftMailServer)) *domain.EmailValidationSettings {
		m := &domain.EmailValidationMicrosoftMailServer{Hotmail: true}
		set(m)
		return &domain.EmailValidationSettings{MicrosoftMailServer: m}
	}

	t.Run("a refused number names its field and nothing is written", func(t *testing.T) {
		for field, req := range map[string]*domain.EmailValidationSettings{
			"mail_lane_per_minute":                     {MailLanePerMinute: 17},
			"microsoft_mail_server.first_rest_hours":   mail(func(m *domain.EmailValidationMicrosoftMailServer) { m.FirstRestHours = 49 }),
			"microsoft_mail_server.longest_rest_hours": mail(func(m *domain.EmailValidationMicrosoftMailServer) { m.FirstRestHours, m.LongestRestHours = 24, 12 }),
			"microsoft_mail_server.second_try_hours":   mail(func(m *domain.EmailValidationMicrosoftMailServer) { m.SecondTryHours = -1 }),
			"microsoft_mail_server.ask_again_hours":    mail(func(m *domain.EmailValidationMicrosoftMailServer) { m.AskAgainHours = 49 }),
			"microsoft_mail_server.refusals_in_a_row":  mail(func(m *domain.EmailValidationMicrosoftMailServer) { m.RefusalsInARow = 2 }),
			"microsoft_mail_server.control_every":      mail(func(m *domain.EmailValidationMicrosoftMailServer) { m.ControlEvery = 201 }),
			"microsoft_mail_server.unconfirmed":        mail(func(m *domain.EmailValidationMicrosoftMailServer) { m.Unconfirmed = "reject" }),
		} {
			got, err := save(t, &domain.EmailValidationSettings{}, req)
			require.Error(t, err, field)
			assert.Contains(t, err.Error(), field)
			assert.Nil(t, got, "nothing was written: %s", field)
		}
	})
	t.Run("what is set is stored", func(t *testing.T) {
		got, err := save(t, &domain.EmailValidationSettings{}, &domain.EmailValidationSettings{MailLanePerMinute: 2, MicrosoftMailServer: &domain.EmailValidationMicrosoftMailServer{
			Hotmail: true, FirstRestHours: 2, LongestRestHours: 6, SecondTryHours: 3, AskAgainHours: 24, RefusalsInARow: 4, ControlEvery: 10, Unconfirmed: domain.EmailValidationUnconfirmedAddUnchecked}})
		require.NoError(t, err)
		assert.Equal(t, 2, got.MailLanePerMinute)
		assert.Equal(t, 24*time.Hour, got.MailAskAgainAfter())
		assert.Equal(t, domain.EmailValidationLaneRests{FirstHours: 2, LongestHours: 6, SecondTryHours: 3}, got.MailRestsOf())
		assert.Equal(t, 4, got.MailRefusalsInARowOf())
		assert.Equal(t, 10, got.MailControlEveryOf())
		assert.Equal(t, domain.EmailValidationUnconfirmedAddUnchecked, got.MailUnconfirmedOf())
	})
	t.Run("a save that leaves them out keeps the stored ones, whole object or numbers only", func(t *testing.T) {
		stored := func() *domain.EmailValidationSettings {
			return &domain.EmailValidationSettings{MailLanePerMinute: 3, MicrosoftMailServer: &domain.EmailValidationMicrosoftMailServer{
				Hotmail: true, ChecksPerMinute: 2, FirstRestHours: 2, LongestRestHours: 6, SecondTryHours: 3, AskAgainHours: 24, RefusalsInARow: 4, ControlEvery: 10, Unconfirmed: domain.EmailValidationUnconfirmedAddUnchecked}}
		}
		got, err := save(t, stored(), &domain.EmailValidationSettings{DailyCap: 10})
		require.NoError(t, err)
		assert.Equal(t, 3, got.MailLanePerMinute)
		assert.Equal(t, *stored().MicrosoftMailServer, *got.MicrosoftMailServer)
		got, err = save(t, stored(), &domain.EmailValidationSettings{MicrosoftMailServer: &domain.EmailValidationMicrosoftMailServer{Hotmail: true, Others: false, ChecksPerMinute: 2}})
		require.NoError(t, err)
		assert.Equal(t, 3, got.MailLanePerMinute)
		assert.Equal(t, *stored().MicrosoftMailServer, *got.MicrosoftMailServer, "a console that does not know the numbers does not reset them")
	})
}

// A number out of range is refused on an update too when the save itself sends it (-1): it goes on to the validation as
// sent. A number only STORED out of range (a hand-edited row) that the save does not name, the whole object left out or the
// number only, is carried over as it reads, 0 (its default), and does not make the save of something else fail. A refused
// save names the field and writes nothing, so the stored settings stay.
func TestWorkspaceService_UpdateEmailValidationIntegrationRefusesAnOutOfRangeNumberOnAnUpdateToo(t *testing.T) {
	fields := map[string]struct {
		setStored func(*domain.EmailValidationSettings)
		setReq    func(*domain.EmailValidationSettings)
		read      func(*domain.EmailValidationSettings) int
	}{
		"mail_lane_per_minute": {
			func(s *domain.EmailValidationSettings) { s.MailLanePerMinute = -1 },
			func(s *domain.EmailValidationSettings) { s.MailLanePerMinute = -1 },
			func(s *domain.EmailValidationSettings) int { return s.MailLanePerMinute },
		},
		"microsoft_mail_server.first_rest_hours": {
			func(s *domain.EmailValidationSettings) { s.MicrosoftMailServer.FirstRestHours = -1 },
			func(s *domain.EmailValidationSettings) { s.MicrosoftMailServer.FirstRestHours = -1 },
			func(s *domain.EmailValidationSettings) int { return s.MicrosoftMailServer.FirstRestHours },
		},
		"microsoft_mail_server.longest_rest_hours": {
			func(s *domain.EmailValidationSettings) { s.MicrosoftMailServer.LongestRestHours = -1 },
			func(s *domain.EmailValidationSettings) { s.MicrosoftMailServer.LongestRestHours = -1 },
			func(s *domain.EmailValidationSettings) int { return s.MicrosoftMailServer.LongestRestHours },
		},
		"microsoft_mail_server.second_try_hours": {
			func(s *domain.EmailValidationSettings) { s.MicrosoftMailServer.SecondTryHours = -1 },
			func(s *domain.EmailValidationSettings) { s.MicrosoftMailServer.SecondTryHours = -1 },
			func(s *domain.EmailValidationSettings) int { return s.MicrosoftMailServer.SecondTryHours },
		},
		"microsoft_mail_server.ask_again_hours": {
			func(s *domain.EmailValidationSettings) { s.MicrosoftMailServer.AskAgainHours = -1 },
			func(s *domain.EmailValidationSettings) { s.MicrosoftMailServer.AskAgainHours = -1 },
			func(s *domain.EmailValidationSettings) int { return s.MicrosoftMailServer.AskAgainHours },
		},
		"microsoft_mail_server.refusals_in_a_row": {
			func(s *domain.EmailValidationSettings) { s.MicrosoftMailServer.RefusalsInARow = -1 },
			func(s *domain.EmailValidationSettings) { s.MicrosoftMailServer.RefusalsInARow = -1 },
			func(s *domain.EmailValidationSettings) int { return s.MicrosoftMailServer.RefusalsInARow },
		},
		"microsoft_mail_server.control_every": {
			func(s *domain.EmailValidationSettings) { s.MicrosoftMailServer.ControlEvery = -1 },
			func(s *domain.EmailValidationSettings) { s.MicrosoftMailServer.ControlEvery = -1 },
			func(s *domain.EmailValidationSettings) int { return s.MicrosoftMailServer.ControlEvery },
		},
	}
	save := func(t *testing.T, stored, req *domain.EmailValidationSettings) (*domain.EmailValidationSettings, error) {
		t.Helper()
		svc, repo, auth := newWorkspaceServiceForEmailValidation(t)
		asOwner(auth)
		stored.EndpointURL, stored.AccessClientID, stored.EncryptedAccessClientSecret, stored.Enabled = "https://old.test", "id.access", "encrypted-existing", true
		repo.EXPECT().GetByID(gomock.Any(), "ws1").Return(&domain.Workspace{ID: "ws1", Integrations: []domain.Integration{{
			ID: "ev1", Name: "Email validation", Type: domain.IntegrationTypeEmailValidation, EmailValidationSettings: stored,
		}}}, nil)
		var got *domain.EmailValidationSettings
		repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ws *domain.Workspace) error {
			got = ws.Integrations[0].EmailValidationSettings
			return nil
		}).AnyTimes()
		req.EndpointURL, req.AccessClientID = "https://old.test", "id.access"
		err := svc.UpdateIntegration(context.Background(), domain.UpdateIntegrationRequest{WorkspaceID: "ws1", IntegrationID: "ev1", Name: "Email validation", EmailValidationSettings: req})
		return got, err
	}
	for field, f := range fields {
		t.Run(field, func(t *testing.T) {
			stored := func() *domain.EmailValidationSettings {
				s := &domain.EmailValidationSettings{MicrosoftMailServer: &domain.EmailValidationMicrosoftMailServer{Hotmail: true, ChecksPerMinute: 2}}
				return s
			}
			naming := func() *domain.EmailValidationSettings {
				s := &domain.EmailValidationSettings{MicrosoftMailServer: &domain.EmailValidationMicrosoftMailServer{Hotmail: true, ChecksPerMinute: 2}}
				f.setReq(s)
				return s
			}
			got, err := save(t, stored(), naming())
			require.Error(t, err, "the update names -1")
			assert.Contains(t, err.Error(), field)
			assert.Nil(t, got, "nothing was written: the stored settings stay")

			// Stored out of range and not named by the save: carried over as it reads (0), the save of something else goes through.
			carried := &domain.EmailValidationSettings{MicrosoftMailServer: &domain.EmailValidationMicrosoftMailServer{Hotmail: true, ChecksPerMinute: 2}}
			f.setStored(carried)
			wholeObject := &domain.EmailValidationSettings{MicrosoftMailServer: &domain.EmailValidationMicrosoftMailServer{Hotmail: true, ChecksPerMinute: 2}}
			f.setStored(wholeObject)
			got, err = save(t, carried, &domain.EmailValidationSettings{DailyCap: 10})
			require.NoError(t, err, "the save leaves the whole object out: the stored number does not make it fail")
			require.NotNil(t, got)
			assert.Equal(t, 0, f.read(got), "carried as it reads, 0, its default")
			assert.Equal(t, 10, got.DailyCap, "and the other thing was saved")
			got, err = save(t, wholeObject, &domain.EmailValidationSettings{DailyCap: 10, MicrosoftMailServer: &domain.EmailValidationMicrosoftMailServer{Hotmail: true, ChecksPerMinute: 2}})
			require.NoError(t, err, "the save names the object but not the number: the same")
			require.NotNil(t, got)
			assert.Equal(t, 0, f.read(got))
			assert.Equal(t, 10, got.DailyCap)
		})
	}
}
