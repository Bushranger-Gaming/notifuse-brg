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
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/golang-jwt/jwt/v5"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

type deliverabilityHTTPStub struct {
	daily      func(context.Context, string, domain.DeliverabilityStatsParams) ([]domain.DeliverabilityDay, error)
	reasons    func(context.Context, string, domain.DeliverabilityStatsParams, int) ([]domain.BounceReasonCount, error)
	suppressed func(context.Context, string, domain.SuppressedListParams) (*domain.SuppressedListResult, error)
	reenable   func(context.Context, string, string, string) (domain.ContactListStatus, error)
}

func (s *deliverabilityHTTPStub) DailyStats(ctx context.Context, workspaceID string, params domain.DeliverabilityStatsParams) ([]domain.DeliverabilityDay, error) {
	return s.daily(ctx, workspaceID, params)
}
func (s *deliverabilityHTTPStub) TopBounceReasons(ctx context.Context, workspaceID string, params domain.DeliverabilityStatsParams, limit int) ([]domain.BounceReasonCount, error) {
	return s.reasons(ctx, workspaceID, params, limit)
}
func (s *deliverabilityHTTPStub) ListSuppressed(ctx context.Context, workspaceID string, params domain.SuppressedListParams) (*domain.SuppressedListResult, error) {
	return s.suppressed(ctx, workspaceID, params)
}
func (s *deliverabilityHTTPStub) ReenableBounced(ctx context.Context, workspaceID, email, listID string) (domain.ContactListStatus, error) {
	return s.reenable(ctx, workspaceID, email, listID)
}

func newDeliverabilityTestServer(t *testing.T, svc domain.DeliverabilityServiceInterface) (http.Handler, string) {
	t.Helper()
	ctrl := gomock.NewController(t)
	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Error(gomock.Any()).AnyTimes()
	secret := []byte("test-jwt-secret")
	handler := NewDeliverabilityHandler(svc, func() ([]byte, error) { return secret, nil }, log)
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

func requestDeliverability(t *testing.T, server http.Handler, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var payload []byte
	var err error
	if body != nil {
		payload, err = json.Marshal(body)
		require.NoError(t, err)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	server.ServeHTTP(w, req)
	return w
}

func TestDeliverabilityHandler_RequiresAuth(t *testing.T) {
	stub := &deliverabilityHTTPStub{
		daily: func(context.Context, string, domain.DeliverabilityStatsParams) ([]domain.DeliverabilityDay, error) {
			t.Fatal("unauthenticated daily read reached service")
			return nil, nil
		},
		reasons: func(context.Context, string, domain.DeliverabilityStatsParams, int) ([]domain.BounceReasonCount, error) {
			t.Fatal("unauthenticated reasons read reached service")
			return nil, nil
		},
		suppressed: func(context.Context, string, domain.SuppressedListParams) (*domain.SuppressedListResult, error) {
			t.Fatal("unauthenticated suppressed read reached service")
			return nil, nil
		},
		reenable: func(context.Context, string, string, string) (domain.ContactListStatus, error) {
			t.Fatal("unauthenticated re-enable reached service")
			return "", nil
		},
	}
	server, _ := newDeliverabilityTestServer(t, stub)
	paths := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/deliverability.dailyStats?workspace_id=ws-1&from=2026-12-01", nil},
		{http.MethodGet, "/api/deliverability.topBounceReasons?workspace_id=ws-1&from=2026-12-01", nil},
		{http.MethodGet, "/api/deliverability.suppressedList?workspace_id=ws-1", nil},
		{http.MethodPost, "/api/deliverability.reenable", domain.ReenableSuppressedRequest{WorkspaceID: "ws-1", Email: "player@example.com", ListID: "list-1"}},
	}
	for _, tc := range paths {
		w := requestDeliverability(t, server, tc.method, tc.path, "", tc.body)
		assert.Equal(t, http.StatusUnauthorized, w.Code, tc.path)
	}
}

func TestDeliverabilityHandler_Reads(t *testing.T) {
	stub := &deliverabilityHTTPStub{}
	stub.daily = func(_ context.Context, workspaceID string, params domain.DeliverabilityStatsParams) ([]domain.DeliverabilityDay, error) {
		assert.Equal(t, "ws-other", workspaceID)
		assert.Equal(t, "2026-12-01", params.From.Format("2006-01-02"))
		assert.Equal(t, "2026-12-02", params.To.Format("2006-01-02"))
		return []domain.DeliverabilityDay{{Date: "2026-12-01", Sent: 2}}, nil
	}
	stub.reasons = func(_ context.Context, workspaceID string, _ domain.DeliverabilityStatsParams, limit int) ([]domain.BounceReasonCount, error) {
		assert.Equal(t, "ws-other", workspaceID)
		assert.Equal(t, 7, limit)
		return []domain.BounceReasonCount{{Reason: "mailbox full", Count: 1}}, nil
	}
	stub.suppressed = func(_ context.Context, workspaceID string, params domain.SuppressedListParams) (*domain.SuppressedListResult, error) {
		assert.Equal(t, "ws-other", workspaceID)
		assert.Equal(t, "suppressed", params.Status)
		return &domain.SuppressedListResult{Contacts: []*domain.SuppressedContact{{Email: "player@example.com"}}}, nil
	}
	stub.reenable = func(context.Context, string, string, string) (domain.ContactListStatus, error) {
		return domain.ContactListStatusActive, nil
	}
	server, token := newDeliverabilityTestServer(t, stub)

	assert.Equal(t, http.StatusOK, requestDeliverability(t, server, http.MethodGet,
		"/api/deliverability.dailyStats?workspace_id=ws-other&from=2026-12-01&to=2026-12-02", token, nil).Code)
	assert.Equal(t, http.StatusOK, requestDeliverability(t, server, http.MethodGet,
		"/api/deliverability.topBounceReasons?workspace_id=ws-other&from=2026-12-01&limit=7", token, nil).Code)
	assert.Equal(t, http.StatusOK, requestDeliverability(t, server, http.MethodGet,
		"/api/deliverability.suppressedList?workspace_id=ws-other&status=suppressed", token, nil).Code)
}

func TestDeliverabilityHandler_Reenable(t *testing.T) {
	for name, tc := range map[string]struct {
		err    error
		status int
	}{
		"success":    {nil, http.StatusOK},
		"complained": {&domain.SuppressionReenableRefused{Status: domain.ContactListStatusComplained}, http.StatusConflict},
		// A bounced row whose prior status cannot be established is a 409 too, not a 500
		"prior status unknown": {domain.SuppressionReenablePriorStatusUnknown(), http.StatusConflict},
		"not found":            {&domain.ErrContactListNotFound{Message: "not found"}, http.StatusNotFound},
		"permission":           {domain.NewPermissionError(domain.PermissionResourceContacts, domain.PermissionTypeWrite, "denied"), http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			called := 0
			stub := &deliverabilityHTTPStub{
				daily: func(context.Context, string, domain.DeliverabilityStatsParams) ([]domain.DeliverabilityDay, error) {
					return nil, nil
				},
				reasons: func(context.Context, string, domain.DeliverabilityStatsParams, int) ([]domain.BounceReasonCount, error) {
					return nil, nil
				},
				suppressed: func(context.Context, string, domain.SuppressedListParams) (*domain.SuppressedListResult, error) {
					return nil, nil
				},
				reenable: func(_ context.Context, workspaceID, email, listID string) (domain.ContactListStatus, error) {
					called++
					assert.Equal(t, "ws-other", workspaceID)
					assert.Equal(t, "player@example.com", email)
					assert.Equal(t, "list-1", listID)
					if tc.err != nil {
						return "", tc.err
					}
					return domain.ContactListStatusPending, nil
				},
			}
			server, token := newDeliverabilityTestServer(t, stub)
			w := requestDeliverability(t, server, http.MethodPost, "/api/deliverability.reenable", token,
				domain.ReenableSuppressedRequest{WorkspaceID: "ws-other", Email: "Player@Example.com", ListID: "list-1"})
			assert.Equal(t, tc.status, w.Code)
			assert.Equal(t, 1, called)
			if tc.err == nil {
				assert.JSONEq(t, `{"success":true,"status":"pending"}`, w.Body.String(),
					"the answer names the status the membership went back to")
			}
			if _, unknown := tc.err.(*domain.SuppressionReenableRefused); unknown && tc.status == http.StatusConflict {
				assert.Contains(t, w.Body.String(), "error")
			}
		})
	}

	stub := &deliverabilityHTTPStub{
		daily: func(context.Context, string, domain.DeliverabilityStatsParams) ([]domain.DeliverabilityDay, error) {
			return nil, nil
		},
		reasons: func(context.Context, string, domain.DeliverabilityStatsParams, int) ([]domain.BounceReasonCount, error) {
			return nil, nil
		},
		suppressed: func(context.Context, string, domain.SuppressedListParams) (*domain.SuppressedListResult, error) {
			return nil, nil
		},
		reenable: func(context.Context, string, string, string) (domain.ContactListStatus, error) {
			t.Fatal("invalid request reached service")
			return "", nil
		},
	}
	server, token := newDeliverabilityTestServer(t, stub)
	w := requestDeliverability(t, server, http.MethodPost, "/api/deliverability.reenable", token,
		domain.ReenableSuppressedRequest{WorkspaceID: "ws-1", Email: "bad", ListID: "list-1"})
	assert.Equal(t, http.StatusBadRequest, w.Code)
}
