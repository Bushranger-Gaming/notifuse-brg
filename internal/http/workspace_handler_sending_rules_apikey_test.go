package http

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/service"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

// The CRM sync reads the sending rules with an API key. These tests send the request the way it
// does: an API-key token, through the real auth middleware, the real auth service and the real
// workspace service, with only the repositories behind them mocked. What they pin is what the
// mocked-service tests cannot see: that a key is let in by the membership it holds and nothing
// else.

type sendingRulesServer struct {
	mux    http.Handler
	token  string
	repo   *mocks.MockWorkspaceRepository
	writes *int
}

func newSendingRulesServer(t *testing.T, membership map[string]*domain.UserWorkspace) *sendingRulesServer {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().WithFields(gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Info(gomock.Any()).AnyTimes()
	log.EXPECT().Warn(gomock.Any()).AnyTimes()
	log.EXPECT().Debug(gomock.Any()).AnyTimes()
	log.EXPECT().Error(gomock.Any()).AnyTimes()

	key := &domain.User{ID: "key-1", Email: "crm-sync@api.example.com", Type: domain.UserTypeAPIKey}
	authRepo := mocks.NewMockAuthRepository(ctrl)
	authRepo.EXPECT().GetUserByID(gomock.Any(), key.ID).Return(key, nil).AnyTimes()

	saved := domain.DefaultSendingRules()
	saved.BounceAlert.RatePct = 4
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	for _, id := range []string{"ws-1", "ws-2"} {
		workspaceRepo.EXPECT().GetByID(gomock.Any(), id).DoAndReturn(func(_ interface{}, workspaceID string) (*domain.Workspace, error) {
			return &domain.Workspace{
				ID: workspaceID, Name: "Workspace " + workspaceID,
				Settings: domain.WorkspaceSettings{Timezone: "UTC", SendingRules: &saved},
			}, nil
		}).AnyTimes()
		member, ok := membership[id]
		if ok {
			workspaceRepo.EXPECT().GetUserWorkspace(gomock.Any(), key.ID, id).Return(member, nil).AnyTimes()
		} else {
			workspaceRepo.EXPECT().GetUserWorkspace(gomock.Any(), key.ID, id).Return(nil, domain.ErrUserNotInWorkspace).AnyTimes()
		}
	}
	writes := 0
	workspaceRepo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(interface{}, interface{}) error {
		writes++
		return nil
	}).AnyTimes()

	secret := []byte("api-key-test-secret-of-at-least-32-bytes")
	getSecret := func() ([]byte, error) { return secret, nil }
	authService := service.NewAuthService(service.AuthServiceConfig{
		Repository:          authRepo,
		WorkspaceRepository: workspaceRepo,
		GetSecret:           getSecret,
		Logger:              log,
	})

	entitlements := mocks.NewMockEntitlementProvider(ctrl)
	entitlements.EXPECT().Entitlements().Return(domain.Entitlements{}).AnyTimes()
	workspaceService := service.NewWorkspaceService(
		workspaceRepo,
		mocks.NewMockUserRepository(ctrl),
		mocks.NewMockTaskRepository(ctrl),
		log,
		mocks.NewMockUserServiceInterface(ctrl),
		authService,
		pkgmocks.NewMockMailer(ctrl),
		&config.Config{},
		mocks.NewMockContactService(ctrl),
		mocks.NewMockListService(ctrl),
		mocks.NewMockContactListService(ctrl),
		mocks.NewMockTemplateService(ctrl),
		mocks.NewMockWebhookRegistrationService(ctrl),
		"secret_key",
		&service.SupabaseService{},
		&service.DNSVerificationService{},
		&service.BlogService{},
		entitlements,
	)

	mux := http.NewServeMux()
	NewWorkspaceHandler(workspaceService, authService, getSecret, log, "secret_key", false).RegisterRoutes(mux)

	token := authService.GenerateAPIAuthToken(key)
	require.NotEmpty(t, token)
	return &sendingRulesServer{mux: mux, token: token, repo: workspaceRepo, writes: &writes}
}

func (s *sendingRulesServer) do(method, target, body string) *httptest.ResponseRecorder {
	var reader *bytes.Reader
	if body != "" {
		reader = bytes.NewReader([]byte(body))
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, target, reader)
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)
	return rec
}

func readOnlyKey(workspaceID string) *domain.UserWorkspace {
	permissions := domain.NewEmptyPermissions()
	permissions[domain.PermissionResourceWorkspace] = domain.ResourcePermissions{Read: true}
	return &domain.UserWorkspace{UserID: "key-1", WorkspaceID: workspaceID, Role: "member", Permissions: permissions}
}

func TestSendingRules_APIKey_ReadsWhatItsWorkspaceHolds(t *testing.T) {
	server := newSendingRulesServer(t, map[string]*domain.UserWorkspace{"ws-1": readOnlyKey("ws-1")})

	rec := server.do(http.MethodGet, "/api/workspaces.getSendingRules?workspace_id=ws-1", "")

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		SendingRules domain.SendingRules `json:"sending_rules"`
		Defaults     domain.SendingRules `json:"defaults"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, 4.0, body.SendingRules.BounceAlert.RatePct, "the rules the owners saved")
	assert.Equal(t, 3.0, body.Defaults.BounceAlert.RatePct, "and the defaults beside them")
	assert.Zero(t, *server.writes)
}

func TestSendingRules_APIKey_CannotReadAnotherWorkspace(t *testing.T) {
	// The key is a member of ws-1 only. Asking for ws-2 is refused before any rules are loaded.
	server := newSendingRulesServer(t, map[string]*domain.UserWorkspace{"ws-1": readOnlyKey("ws-1")})

	rec := server.do(http.MethodGet, "/api/workspaces.getSendingRules?workspace_id=ws-2", "")

	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "bounce_alert")
}

func TestSendingRules_APIKey_WithoutAccessToTheWorkspaceSettingsIsRefused(t *testing.T) {
	permissions := domain.NewEmptyPermissions()
	permissions[domain.PermissionResourceContacts] = domain.ResourcePermissions{Read: true, Write: true}
	server := newSendingRulesServer(t, map[string]*domain.UserWorkspace{
		"ws-1": {UserID: "key-1", WorkspaceID: "ws-1", Role: "member", Permissions: permissions},
	})

	rec := server.do(http.MethodGet, "/api/workspaces.getSendingRules?workspace_id=ws-1", "")

	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "bounce_alert")
}

func TestSendingRules_APIKey_CannotChangeThem(t *testing.T) {
	// Even a key with full access: changing the rules and applying the default throttle to the
	// integrations are the owners'.
	full := &domain.UserWorkspace{UserID: "key-1", WorkspaceID: "ws-1", Role: "member", Permissions: domain.NewFullPermissions()}
	server := newSendingRulesServer(t, map[string]*domain.UserWorkspace{"ws-1": full})

	rec := server.do(http.MethodPost, "/api/workspaces.updateSendingRules",
		`{"workspace_id": "ws-1", "sending_rules": {"bounce_alert": {"rate_pct": 90}}}`)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	rec = server.do(http.MethodPost, "/api/workspaces.applyDefaultThrottle", `{"workspace_id": "ws-1"}`)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	assert.Zero(t, *server.writes, "nothing was written")
}

func TestSendingRules_Owner_ChangesThemAndTheWriteKeepsTheOtherSettings(t *testing.T) {
	// A key that holds the owner role stands in for the owner here: the role is what the service
	// checks. The rules saved are the ones sent, and the rest of the workspace goes back as it was.
	owner := &domain.UserWorkspace{UserID: "key-1", WorkspaceID: "ws-1", Role: "owner", Permissions: domain.NewFullPermissions()}
	server := newSendingRulesServer(t, map[string]*domain.UserWorkspace{"ws-1": owner})

	rec := server.do(http.MethodPost, "/api/workspaces.updateSendingRules",
		`{"workspace_id": "ws-1", "sending_rules": {"bounce_alert": {"rate_pct": 9}}}`)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 1, *server.writes)
	var body struct {
		SendingRules domain.SendingRules `json:"sending_rules"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, 9.0, body.SendingRules.BounceAlert.RatePct)
	assert.Equal(t, 200, body.SendingRules.BounceAlert.MinSent, "a field the body left out is its default")
}
