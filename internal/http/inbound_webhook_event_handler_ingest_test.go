package http

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/pkg/ratelimiter"
	"github.com/golang-jwt/jwt/v5"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

// newIngestTestServer builds the handler wired the way app.go wires it, on its
// own mux, and mints a token that passes the auth middleware.
func newIngestTestServer(t *testing.T, svc domain.InboundWebhookEventServiceInterface) (http.Handler, string) {
	t.Helper()
	logger := pkgmocks.NewMockLogger(gomock.NewController(t))
	logger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(logger).AnyTimes()
	logger.EXPECT().Warn(gomock.Any()).AnyTimes()
	logger.EXPECT().Error(gomock.Any()).AnyTimes()

	secret := []byte("test-jwt-secret")
	handler := NewInboundWebhookEventHandler(svc, func() ([]byte, error) { return secret, nil }, ratelimiter.NewRateLimiter(), logger)
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)

	claims := &service.UserClaims{
		UserID:    "test-user",
		Type:      string(domain.UserTypeUser),
		SessionID: "test-session",
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(secret)
	require.NoError(t, err)
	return mux, token
}

func postIngest(t *testing.T, server http.Handler, token string, body interface{}) *httptest.ResponseRecorder {
	t.Helper()
	payload, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/messages.ingestDeliveryEvents", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	server.ServeHTTP(w, req)
	return w
}

// The endpoint is authenticated like every other /api route: no token, no ingest.
func TestIngestDeliveryEvents_RequiresAuth(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	server, _ := newIngestTestServer(t, mocks.NewMockInboundWebhookEventServiceInterface(ctrl))

	w := postIngest(t, server, "", map[string]interface{}{
		"workspace_id": "ws-1",
		"events":       []map[string]interface{}{},
	})

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestIngestDeliveryEvents_MethodNotAllowed(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	server, token := newIngestTestServer(t, mocks.NewMockInboundWebhookEventServiceInterface(ctrl))

	req := httptest.NewRequest(http.MethodGet, "/api/messages.ingestDeliveryEvents", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.ServeHTTP(w, req)

	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// The batch limit is refused before anything is matched or stored.
func TestIngestDeliveryEvents_RejectsOversizedBatch(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	server, token := newIngestTestServer(t, mocks.NewMockInboundWebhookEventServiceInterface(ctrl))

	oversized := make([]map[string]interface{}, domain.MaxDeliveryEventsPerBatch+1)
	for i := range oversized {
		oversized[i] = map[string]interface{}{
			"contact_email":     "player@example.com",
			"event_time":        "2026-12-08T12:00:00Z",
			"type":              "delivered",
			"provider":          "unione",
			"provider_event_id": "evt",
		}
	}

	w := postIngest(t, server, token, map[string]interface{}{
		"workspace_id": "ws-1",
		"events":       oversized,
	})

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "batch limit")
}

func TestIngestDeliveryEvents_RejectsInvalidJSON(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	server, token := newIngestTestServer(t, mocks.NewMockInboundWebhookEventServiceInterface(ctrl))

	req := httptest.NewRequest(http.MethodPost, "/api/messages.ingestDeliveryEvents", bytes.NewReader([]byte("not json")))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// A partially unmatched batch is still 200: the counts are the answer.
func TestIngestDeliveryEvents_ReturnsCounts(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	svc := mocks.NewMockInboundWebhookEventServiceInterface(ctrl)
	server, token := newIngestTestServer(t, svc)

	events := []map[string]interface{}{{
		"contact_email":     "player@example.com",
		"event_time":        "2026-12-08T12:00:00Z",
		"type":              "bounce_hard",
		"reason":            "5.1.1 mailbox not found",
		"provider":          "unione",
		"provider_event_id": "evt-1",
	}}
	svc.EXPECT().
		IngestDeliveryEvents(gomock.Any(), "ws-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, events []domain.DeliveryEventIngest) (*domain.DeliveryEventCounts, error) {
			require.Len(t, events, 1)
			assert.Equal(t, domain.DeliveryEventBounceHard, events[0].Type)
			assert.Equal(t, "unione", events[0].Provider)
			return &domain.DeliveryEventCounts{Matched: 1, Unmatched: 2}, nil
		})

	w := postIngest(t, server, token, map[string]interface{}{"workspace_id": "ws-1", "events": events})

	require.Equal(t, http.StatusOK, w.Code)
	var counts domain.DeliveryEventCounts
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &counts))
	assert.Equal(t, domain.DeliveryEventCounts{Matched: 1, Unmatched: 2}, counts)
}

// A workspace the caller cannot write lists into answers 403, the same
// mapping every permission denial gets.
func TestIngestDeliveryEvents_MapsPermissionError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	svc := mocks.NewMockInboundWebhookEventServiceInterface(ctrl)
	server, token := newIngestTestServer(t, svc)

	svc.EXPECT().
		IngestDeliveryEvents(gomock.Any(), "ws-1", gomock.Any()).
		Return(nil, domain.NewPermissionError(
			domain.PermissionResourceLists, domain.PermissionTypeWrite, "denied"))

	w := postIngest(t, server, token, map[string]interface{}{
		"workspace_id": "ws-1",
		"events": []map[string]interface{}{{
			"contact_email":     "player@example.com",
			"event_time":        "2026-12-08T12:00:00Z",
			"type":              "delivered",
			"provider":          "unione",
			"provider_event_id": "evt-1",
		}},
	})

	assert.Equal(t, http.StatusForbidden, w.Code)
}

// newIngestFullStackServer wires the handler to the real service, so what the
// caller's stored permissions decide is answered by the service's own gate and
// not by a mock: the member the auth service resolves is the caller.
func newIngestFullStackServer(t *testing.T, member *domain.UserWorkspace) (http.Handler, string, *mocks.MockInboundWebhookEventRepository) {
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

	authService := mocks.NewMockAuthService(ctrl)
	authService.EXPECT().
		AuthenticateUserForWorkspace(gomock.Any(), "ws-1").
		DoAndReturn(func(ctx context.Context, _ string) (context.Context, *domain.User, *domain.UserWorkspace, error) {
			return ctx, &domain.User{ID: "test-user"}, member, nil
		}).
		AnyTimes()

	repo := mocks.NewMockInboundWebhookEventRepository(ctrl)
	svc := service.NewInboundWebhookEventService(
		repo,
		authService,
		log,
		mocks.NewMockWorkspaceRepository(ctrl),
		mocks.NewMockMessageHistoryRepository(ctrl),
		mocks.NewMockContactRepository(ctrl),
		mocks.NewMockAutomationRepository(ctrl),
		nil,
	)
	server, token := newIngestTestServer(t, svc)
	return server, token, repo
}

func ingestBounceBody() map[string]interface{} {
	return map[string]interface{}{
		"workspace_id": "ws-1",
		"events": []map[string]interface{}{{
			"contact_email":     "player@example.com",
			"event_time":        "2026-12-08T12:00:00Z",
			"type":              "bounce_hard",
			"reason":            "5.1.1 mailbox not found",
			"provider":          "unione",
			"provider_event_id": "evt-1",
		}},
	}
}

// A read-only console member answers 403 although every saved permission set holds the
// unenforced webhook-events write: the effect of a bounce or complaint is a write
// to contacts and their list subscriptions, and is gated like one. The repository
// mock expects no call, so nothing was read or written for the refused caller.
func TestIngestDeliveryEvents_ReadOnlyMemberIsForbidden(t *testing.T) {
	readOnly := domain.NewEmptyPermissions()
	for _, resource := range domain.AllPermissionResources {
		readOnly[resource] = domain.ResourcePermissions{Read: true}
	}
	server, token, _ := newIngestFullStackServer(t, &domain.UserWorkspace{
		UserID:      "test-user",
		WorkspaceID: "ws-1",
		Role:        "member",
		Permissions: domain.GrantUnenforcedPermissions(readOnly),
	})

	w := postIngest(t, server, token, ingestBounceBody())

	assert.Equal(t, http.StatusForbidden, w.Code)
}

// A console member holding lists write and contacts write ingests, and needs nothing else.
func TestIngestDeliveryEvents_ListsAndContactsWriteMemberIsAllowed(t *testing.T) {
	server, token, repo := newIngestFullStackServer(t, &domain.UserWorkspace{
		UserID:      "test-user",
		WorkspaceID: "ws-1",
		Role:        "member",
		Permissions: domain.UserPermissions{
			domain.PermissionResourceLists:    {Read: true, Write: true},
			domain.PermissionResourceContacts: {Read: true, Write: true},
		},
	})
	// No message id and no sender: the event is unmatched, which is a 200.
	repo.EXPECT().
		GetEventsByIDs(gomock.Any(), "ws-1", gomock.Any()).
		Return(map[string]*domain.InboundWebhookEvent{}, nil)

	w := postIngest(t, server, token, ingestBounceBody())

	require.Equal(t, http.StatusOK, w.Code)
	var counts domain.DeliveryEventCounts
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &counts))
	assert.Equal(t, domain.DeliveryEventCounts{Unmatched: 1}, counts)
}

// newIngestAPIKeyServer wires the handler the way production does for an API key:
// the token is the one AuthService.GenerateAPIAuthToken issues for an API-key
// account, the middleware turns it into the request's identity, and the real
// AuthService resolves that account and its membership row, whose permissions
// are the key's. Only the two repositories under AuthService are stubbed.
func newIngestAPIKeyServer(t *testing.T, keyPermissions domain.UserPermissions) (http.Handler, string, *mocks.MockInboundWebhookEventRepository) {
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

	key := &domain.User{ID: "key-1", Email: "ingest-key@example.com", Type: domain.UserTypeAPIKey}
	authRepo := mocks.NewMockAuthRepository(ctrl)
	authRepo.EXPECT().GetUserByID(gomock.Any(), key.ID).Return(key, nil).AnyTimes()
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	workspaceRepo.EXPECT().GetByID(gomock.Any(), "ws-1").Return(&domain.Workspace{ID: "ws-1"}, nil).AnyTimes()
	workspaceRepo.EXPECT().GetUserWorkspace(gomock.Any(), key.ID, "ws-1").Return(&domain.UserWorkspace{
		UserID: key.ID, WorkspaceID: "ws-1", Role: "member", Permissions: keyPermissions,
	}, nil).AnyTimes()

	secret := []byte("api-key-test-secret-of-at-least-32-bytes")
	getSecret := func() ([]byte, error) { return secret, nil }
	authService := service.NewAuthService(service.AuthServiceConfig{
		Repository:          authRepo,
		WorkspaceRepository: workspaceRepo,
		GetSecret:           getSecret,
		Logger:              log,
	})

	repo := mocks.NewMockInboundWebhookEventRepository(ctrl)
	svc := service.NewInboundWebhookEventService(
		repo,
		authService,
		log,
		workspaceRepo,
		mocks.NewMockMessageHistoryRepository(ctrl),
		mocks.NewMockContactRepository(ctrl),
		mocks.NewMockAutomationRepository(ctrl),
		nil,
	)
	handler := NewInboundWebhookEventHandler(svc, getSecret, ratelimiter.NewRateLimiter(), log)
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)

	token := authService.GenerateAPIAuthToken(key)
	require.NotEmpty(t, token)
	// The point of these tests is the credential: it must be an API-key token, not
	// a console session wearing a different name.
	claims := &service.UserClaims{}
	_, _, err := jwt.NewParser().ParseUnverified(token, claims)
	require.NoError(t, err)
	require.Equal(t, string(domain.UserTypeAPIKey), claims.Type)
	require.Empty(t, claims.SessionID)
	return mux, token, repo
}

// A read-only API key answers 403 although every saved permission set holds the
// unenforced webhook-events write: a read-only key must not be able to mark
// contacts bounced or complained. The repository mock expects no call, so nothing
// was read or written for the refused key.
func TestIngestDeliveryEvents_APIKeyReadOnlyIsForbidden(t *testing.T) {
	readOnly := domain.NewEmptyPermissions()
	for _, resource := range domain.AllPermissionResources {
		readOnly[resource] = domain.ResourcePermissions{Read: true}
	}
	server, token, _ := newIngestAPIKeyServer(t, domain.GrantUnenforcedPermissions(readOnly))

	w := postIngest(t, server, token, ingestBounceBody())

	assert.Equal(t, http.StatusForbidden, w.Code)
}

// An API key holding lists write and contacts write ingests, and needs nothing else.
func TestIngestDeliveryEvents_APIKeyWithListsAndContactsWriteIsAllowed(t *testing.T) {
	server, token, repo := newIngestAPIKeyServer(t, domain.UserPermissions{
		domain.PermissionResourceLists:    {Read: true, Write: true},
		domain.PermissionResourceContacts: {Read: true, Write: true},
	})
	// No message id and no sender: the event is unmatched, which is a 200.
	repo.EXPECT().
		GetEventsByIDs(gomock.Any(), "ws-1", gomock.Any()).
		Return(map[string]*domain.InboundWebhookEvent{}, nil)

	w := postIngest(t, server, token, ingestBounceBody())

	require.Equal(t, http.StatusOK, w.Code)
	var counts domain.DeliveryEventCounts
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &counts))
	assert.Equal(t, domain.DeliveryEventCounts{Unmatched: 1}, counts)
}
