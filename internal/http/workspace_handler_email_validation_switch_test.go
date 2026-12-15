package http

// A body that leaves the email validation switches out must reach the service looking left out,
// not looking like a request to switch everything off: the same window into the decode the
// provider's own omission has (OmittedProviderSurvivesTheDecode).

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/service"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

func TestWorkspaceHandler_HandleUpdateIntegration_OmittedSwitchesSurviveTheDecode(t *testing.T) {
	_, workspaceSvc, mux, secretKey, _ := setupTest(t)

	var got domain.UpdateIntegrationRequest
	workspaceSvc.EXPECT().
		UpdateIntegration(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, req domain.UpdateIntegrationRequest) error {
			got = req
			return nil
		})

	// A body that names a number and nothing else: every switch is left out.
	body := `{"workspace_id":"workspace-123","integration_id":"integration-123",` +
		`"name":"Renamed","email_validation_settings":{"endpoint_url":"https://v.test","microsoft_mail_server":{"first_rest_hours":6}}}`

	req := httptest.NewRequest(http.MethodPost, "/api/workspaces.updateIntegration", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	require.NotNil(t, got.EmailValidationSettings)
	assert.False(t, got.EmailValidationSettings.EnabledSpecified(),
		"a save that does not name enabled must not reach the service looking like a request to switch the probe off")
	require.NotNil(t, got.EmailValidationSettings.MicrosoftMailServer)
	assert.False(t, got.EmailValidationSettings.MicrosoftMailServer.HotmailSpecified())
	assert.False(t, got.EmailValidationSettings.MicrosoftMailServer.OthersSpecified())
	assert.False(t, got.EmailValidationSettings.MicrosoftMailServer.SpecialAnswerExistsSpecified())
	assert.False(t, got.EmailValidationSettings.MicrosoftMailServer.SpecialAnswerTextSpecified())
}

func TestWorkspaceHandler_HandleUpdateIntegration_NamedAndNullSwitchesSurviveTheDecode(t *testing.T) {
	_, workspaceSvc, mux, secretKey, _ := setupTest(t)

	var got domain.UpdateIntegrationRequest
	workspaceSvc.EXPECT().
		UpdateIntegration(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, req domain.UpdateIntegrationRequest) error {
			got = req
			return nil
		})

	// false is named and a value; null counts as left out.
	body := `{"workspace_id":"workspace-123","integration_id":"integration-123",` +
		`"name":"Renamed","email_validation_settings":{"endpoint_url":"https://v.test","enabled":false,` +
		`"microsoft_mail_server":{"hotmail":false,"others":null,"special_answer_exists":true,"special_answer_text":""}}}`

	req := httptest.NewRequest(http.MethodPost, "/api/workspaces.updateIntegration", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	s := got.EmailValidationSettings
	require.NotNil(t, s)
	assert.True(t, s.EnabledSpecified(), "false is named")
	assert.True(t, s.MicrosoftMailServer.HotmailSpecified(), "false is named")
	assert.False(t, s.MicrosoftMailServer.OthersSpecified(), "null is left out")
	assert.True(t, s.MicrosoftMailServer.SpecialAnswerExistsSpecified())
	assert.True(t, s.MicrosoftMailServer.SpecialAnswerTextSpecified(), "empty is named")
}

// A refusal the checker's settings earn only after the keeping — a switch this save names against
// the one it keeps stored — must reach the person as a 400 with its sentence, not as the 500
// "Failed to update integration" the plain error of the later Validate became. These tests go the
// whole way: the real handler, the real auth middleware and the real WorkspaceService, with only
// the repository behind them mocked, and the bodies are the JSON a console sends (the keeping keys
// off the keys the body names, so a struct built in Go would not test it).

type checkerSwitchServer struct {
	mux    http.Handler
	token  string
	writes *int
	saved  **domain.Workspace
}

func newCheckerSwitchServer(t *testing.T, stored *domain.EmailValidationSettings) *checkerSwitchServer {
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

	key := &domain.User{ID: "key-1", Email: "owner@api.example.com", Type: domain.UserTypeAPIKey}
	authRepo := mocks.NewMockAuthRepository(ctrl)
	authRepo.EXPECT().GetUserByID(gomock.Any(), key.ID).Return(key, nil).AnyTimes()

	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	workspaceRepo.EXPECT().GetByID(gomock.Any(), "ws-1").DoAndReturn(func(_ interface{}, _ string) (*domain.Workspace, error) {
		if stored == nil {
			return &domain.Workspace{ID: "ws-1", Name: "Workspace"}, nil // no integration yet: the one a create makes
		}
		return &domain.Workspace{
			ID: "ws-1", Name: "Workspace",
			Integrations: domain.Integrations{{
				ID: "int-1", Name: "Checker", Type: domain.IntegrationTypeEmailValidation,
				EmailValidationSettings: stored,
			}},
		}, nil
	}).AnyTimes()
	// The state table a create that names servers is asked for the highest id ever used: none was.
	stateDB, stateMock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = stateDB.Close() })
	stateMock.ExpectQuery(`SELECT COALESCE\(MAX\(id\), 0\) FROM email_validation_state`).WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(0))
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), "ws-1").Return(stateDB, nil).AnyTimes()
	workspaceRepo.EXPECT().GetUserWorkspace(gomock.Any(), key.ID, "ws-1").Return(&domain.UserWorkspace{
		UserID: key.ID, WorkspaceID: "ws-1", Role: "owner", Permissions: domain.NewFullPermissions(),
	}, nil).AnyTimes()

	writes := 0
	var saved *domain.Workspace
	workspaceRepo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ interface{}, w *domain.Workspace) error {
		writes++
		saved = w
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
	return &checkerSwitchServer{mux: mux, token: token, writes: &writes, saved: &saved}
}

func (s *checkerSwitchServer) do(target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, target, bytes.NewReader([]byte(body)))
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)
	return rec
}

// checkerSaveBody is the update a console sends: the settings block whole, with only the switches
// of microsoft_mail_server the case names.
func checkerSaveBody(mail string) string {
	return `{"workspace_id":"ws-1","integration_id":"int-1","name":"Checker",` +
		`"email_validation_settings":{"endpoint_url":"https://validator-api.example.test","enabled":true,` +
		`"microsoft_mail_server":{` + mail + `}}}`
}

func storedCheckerSettings(mail *domain.EmailValidationMicrosoftMailServer) *domain.EmailValidationSettings {
	return &domain.EmailValidationSettings{
		EndpointURL: "https://validator-api.example.test", Enabled: true, MicrosoftMailServer: mail,
	}
}

func decodedError(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var response map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response), rec.Body.String())
	return response["error"]
}

// A save that names others while the stored special_answer_exists is off: the request's own check
// passes (it names nothing impossible), the keeping fills the switch in as stored, and the merged
// pair is impossible — a 400 with the sentence, and nothing written.
func TestUpdateIntegration_OthersAloneAgainstAStoredSpecialAnswerOffIsA400(t *testing.T) {
	server := newCheckerSwitchServer(t, storedCheckerSettings(&domain.EmailValidationMicrosoftMailServer{Hotmail: true}))

	rec := server.do("/api/workspaces.updateIntegration", checkerSaveBody(`"others":true`))

	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Equal(t, domain.EmailValidationOthersNeedSpecialMessage, decodedError(t, rec))
	assert.Zero(t, *server.writes, "nothing is written")
}

// The other way round: a save that switches the special answer off while others is stored on.
func TestUpdateIntegration_SpecialAnswerOffAloneAgainstStoredOthersOnIsA400(t *testing.T) {
	server := newCheckerSwitchServer(t, storedCheckerSettings(
		&domain.EmailValidationMicrosoftMailServer{Hotmail: true, Others: true, SpecialAnswerExists: true}))

	rec := server.do("/api/workspaces.updateIntegration", checkerSaveBody(`"special_answer_exists":false`))

	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Equal(t, domain.EmailValidationOthersNeedSpecialMessage, decodedError(t, rec))
	assert.Zero(t, *server.writes, "nothing is written")
}

// A rest the keeping makes impossible: the save names a first rest above the longest one stored.
func TestUpdateIntegration_FirstRestAboveTheStoredLongestIsA400(t *testing.T) {
	server := newCheckerSwitchServer(t, storedCheckerSettings(
		&domain.EmailValidationMicrosoftMailServer{Hotmail: true, FirstRestHours: 12, LongestRestHours: 24}))

	rec := server.do("/api/workspaces.updateIntegration", checkerSaveBody(`"first_rest_hours":36`))

	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, decodedError(t, rec), "microsoft_mail_server.longest_rest_hours")
	assert.Contains(t, decodedError(t, rec), "first_rest_hours (36)")
	assert.Zero(t, *server.writes, "nothing is written")
}

// A save that names others while the stored special_answer_exists is on: both are on afterwards.
func TestUpdateIntegration_OthersAloneWithTheSpecialAnswerStoredOnSavesBothOn(t *testing.T) {
	server := newCheckerSwitchServer(t, storedCheckerSettings(
		&domain.EmailValidationMicrosoftMailServer{Hotmail: true, SpecialAnswerExists: true}))

	rec := server.do("/api/workspaces.updateIntegration", checkerSaveBody(`"others":true`))

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 1, *server.writes)
	got := (*server.saved).GetIntegrationByID("int-1")
	require.NotNil(t, got)
	require.NotNil(t, got.EmailValidationSettings.MicrosoftMailServer)
	assert.True(t, got.EmailValidationSettings.MicrosoftMailServer.Others)
	assert.True(t, got.EmailValidationSettings.MicrosoftMailServer.SpecialAnswerExists, "left out keeps the stored switch")
}

// Both switches off in one save: a pair the merged settings allow, so it goes through.
func TestUpdateIntegration_OthersAndSpecialAnswerBothOffSaves(t *testing.T) {
	server := newCheckerSwitchServer(t, storedCheckerSettings(
		&domain.EmailValidationMicrosoftMailServer{Hotmail: true, Others: true, SpecialAnswerExists: true}))

	rec := server.do("/api/workspaces.updateIntegration", checkerSaveBody(`"others":false,"special_answer_exists":false`))

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 1, *server.writes)
	got := (*server.saved).GetIntegrationByID("int-1")
	require.NotNil(t, got)
	assert.False(t, got.EmailValidationSettings.MicrosoftMailServer.Others)
	assert.False(t, got.EmailValidationSettings.MicrosoftMailServer.SpecialAnswerExists)
}

// A create has nothing to keep, so its own request check judges the whole settings at once and
// the refusal is a 400 with its sentence already — no fix needed there, unlike the update.
func TestCreateIntegration_RefusedCheckerIsA400Already(t *testing.T) {
	server := newCheckerSwitchServer(t, nil)

	rec := server.do("/api/workspaces.createIntegration",
		`{"workspace_id":"ws-1","name":"Checker","type":"email_validation",`+
			`"email_validation_settings":{"endpoint_url":"https://validator-api.example.test","enabled":true,`+
			`"microsoft_mail_server":{"others":true}}}`)

	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, decodedError(t, rec), domain.EmailValidationOthersNeedSpecialMessage)
	assert.Zero(t, *server.writes, "nothing is written")
}
