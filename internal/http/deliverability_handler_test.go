package http

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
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
	byAddress  func(context.Context, string, domain.SuppressedListParams) (*domain.SuppressedAddressResult, error)
	reenable   func(context.Context, string, string, []string) ([]domain.ReenableListResult, error)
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
func (s *deliverabilityHTTPStub) ListSuppressedByAddress(ctx context.Context, workspaceID string, params domain.SuppressedListParams) (*domain.SuppressedAddressResult, error) {
	return s.byAddress(ctx, workspaceID, params)
}
func (s *deliverabilityHTTPStub) ReenableBounced(ctx context.Context, workspaceID, email string, listIDs []string) ([]domain.ReenableListResult, error) {
	return s.reenable(ctx, workspaceID, email, listIDs)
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
		byAddress: func(context.Context, string, domain.SuppressedListParams) (*domain.SuppressedAddressResult, error) {
			t.Fatal("unauthenticated grouped suppressed read reached service")
			return nil, nil
		},
		reenable: func(context.Context, string, string, []string) ([]domain.ReenableListResult, error) {
			t.Fatal("unauthenticated re-enable reached service")
			return nil, nil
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
		{http.MethodGet, "/api/deliverability.suppressedList?workspace_id=ws-1&group=email", nil},
		{http.MethodPost, "/api/deliverability.reenable", domain.ReenableSuppressedRequest{WorkspaceID: "ws-1", Email: "player@example.com", ListIDs: []string{"list-1"}}},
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
	stub.byAddress = func(_ context.Context, workspaceID string, params domain.SuppressedListParams) (*domain.SuppressedAddressResult, error) {
		assert.Equal(t, "ws-other", workspaceID)
		assert.Equal(t, domain.SuppressedGroupByEmail, params.Group)
		return &domain.SuppressedAddressResult{Addresses: []*domain.SuppressedAddress{{Email: "player@example.com", ListCount: 2}}}, nil
	}
	server, token := newDeliverabilityTestServer(t, stub)

	assert.Equal(t, http.StatusOK, requestDeliverability(t, server, http.MethodGet,
		"/api/deliverability.dailyStats?workspace_id=ws-other&from=2026-12-01&to=2026-12-02", token, nil).Code)
	assert.Equal(t, http.StatusOK, requestDeliverability(t, server, http.MethodGet,
		"/api/deliverability.topBounceReasons?workspace_id=ws-other&from=2026-12-01&limit=7", token, nil).Code)
	assert.Equal(t, http.StatusOK, requestDeliverability(t, server, http.MethodGet,
		"/api/deliverability.suppressedList?workspace_id=ws-other&status=suppressed", token, nil).Code)

	// group=email answers one entry per address, with its lists
	grouped := requestDeliverability(t, server, http.MethodGet,
		"/api/deliverability.suppressedList?workspace_id=ws-other&status=suppressed&group=email", token, nil)
	require.Equal(t, http.StatusOK, grouped.Code)
	var body struct {
		Addresses []struct {
			Email     string `json:"email"`
			ListCount int    `json:"list_count"`
		} `json:"addresses"`
	}
	require.NoError(t, json.Unmarshal(grouped.Body.Bytes(), &body))
	require.Len(t, body.Addresses, 1)
	assert.Equal(t, 2, body.Addresses[0].ListCount)

	// an unknown group is the caller's mistake
	assert.Equal(t, http.StatusBadRequest, requestDeliverability(t, server, http.MethodGet,
		"/api/deliverability.suppressedList?workspace_id=ws-other&group=list", token, nil).Code)
}

// include_deferred is opt-in: without it the reasons stay bounce reasons, with it
// the deferral reasons ride along.
func TestDeliverabilityHandler_TopBounceReasonsIncludeDeferred(t *testing.T) {
	for _, tc := range []struct {
		query    string
		expected bool
	}{
		{"", false},
		{"include_deferred=false", false},
		{"include_deferred=true", true},
	} {
		t.Run("query \""+tc.query+"\" passes "+strconv.FormatBool(tc.expected), func(t *testing.T) {
			stub := &deliverabilityHTTPStub{}
			stub.reasons = func(_ context.Context, _ string, params domain.DeliverabilityStatsParams, _ int) ([]domain.BounceReasonCount, error) {
				assert.Equal(t, tc.expected, params.IncludeDeferred)
				return nil, nil
			}
			stub.daily = func(context.Context, string, domain.DeliverabilityStatsParams) ([]domain.DeliverabilityDay, error) {
				return nil, nil
			}
			stub.suppressed = func(context.Context, string, domain.SuppressedListParams) (*domain.SuppressedListResult, error) {
				return nil, nil
			}
			stub.byAddress = func(context.Context, string, domain.SuppressedListParams) (*domain.SuppressedAddressResult, error) {
				return nil, nil
			}
			stub.reenable = func(context.Context, string, string, []string) ([]domain.ReenableListResult, error) {
				return nil, nil
			}
			server, token := newDeliverabilityTestServer(t, stub)

			path := "/api/deliverability.topBounceReasons?workspace_id=ws-1&from=2026-12-01"
			if tc.query != "" {
				path += "&" + tc.query
			}
			assert.Equal(t, http.StatusOK, requestDeliverability(t, server, http.MethodGet, path, token, nil).Code)
		})
	}
}

func reenableStub(t *testing.T, reenable func(context.Context, string, string, []string) ([]domain.ReenableListResult, error)) *deliverabilityHTTPStub {
	t.Helper()
	return &deliverabilityHTTPStub{
		daily: func(context.Context, string, domain.DeliverabilityStatsParams) ([]domain.DeliverabilityDay, error) {
			return nil, nil
		},
		reasons: func(context.Context, string, domain.DeliverabilityStatsParams, int) ([]domain.BounceReasonCount, error) {
			return nil, nil
		},
		suppressed: func(context.Context, string, domain.SuppressedListParams) (*domain.SuppressedListResult, error) {
			return nil, nil
		},
		byAddress: func(context.Context, string, domain.SuppressedListParams) (*domain.SuppressedAddressResult, error) {
			return nil, nil
		},
		reenable: reenable,
	}
}

func TestDeliverabilityHandler_Reenable(t *testing.T) {
	reenabled := func(ids ...string) []domain.ReenableListResult {
		results := make([]domain.ReenableListResult, 0, len(ids))
		for _, id := range ids {
			results = append(results, domain.ReenableListResult{ListID: id, Outcome: domain.ReenableOutcomeReenabled})
		}
		return results
	}

	t.Run("passes the addresses lists to the service and answers each list's outcome", func(t *testing.T) {
		var gotLists []string
		stub := reenableStub(t, func(_ context.Context, workspaceID, email string, listIDs []string) ([]domain.ReenableListResult, error) {
			assert.Equal(t, "ws-other", workspaceID)
			assert.Equal(t, "player@example.com", email)
			gotLists = listIDs
			return reenabled(listIDs...), nil
		})
		server, token := newDeliverabilityTestServer(t, stub)

		w := requestDeliverability(t, server, http.MethodPost, "/api/deliverability.reenable", token,
			domain.ReenableSuppressedRequest{WorkspaceID: "ws-other", Email: "Player@Example.com", ListIDs: []string{"list-1", "list-3"}})

		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, []string{"list-1", "list-3"}, gotLists)
		var body domain.ReenableSuppressedResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		assert.True(t, body.Success)
		assert.Equal(t, reenabled("list-1", "list-3"), body.Results)
	})

	t.Run("still accepts the single list_id older callers send", func(t *testing.T) {
		var gotLists []string
		stub := reenableStub(t, func(_ context.Context, _, _ string, listIDs []string) ([]domain.ReenableListResult, error) {
			gotLists = listIDs
			return reenabled(listIDs...), nil
		})
		server, token := newDeliverabilityTestServer(t, stub)

		w := requestDeliverability(t, server, http.MethodPost, "/api/deliverability.reenable", token,
			domain.ReenableSuppressedRequest{WorkspaceID: "ws-other", Email: "player@example.com", ListID: "list-1"})

		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, []string{"list-1"}, gotLists)
	})

	// The lists are judged one by one, so a refused list is that list's result and the
	// call is still answered 200 with the others' outcomes: success says whether every
	// list went through.
	t.Run("a refused list is reported on its own and does not fail the call", func(t *testing.T) {
		stub := reenableStub(t, func(_ context.Context, _, _ string, _ []string) ([]domain.ReenableListResult, error) {
			return []domain.ReenableListResult{
				{ListID: "list-1", Outcome: domain.ReenableOutcomeReenabled, Status: domain.ContactListStatusPending},
				{ListID: "list-2", Outcome: domain.ReenableOutcomeRefused, Status: domain.ContactListStatusComplained,
					Reason: "only bounced contacts can be re-enabled; current status is complained"},
				{ListID: "list-3", Outcome: domain.ReenableOutcomeNotFound},
			}, nil
		})
		server, token := newDeliverabilityTestServer(t, stub)

		w := requestDeliverability(t, server, http.MethodPost, "/api/deliverability.reenable", token,
			domain.ReenableSuppressedRequest{WorkspaceID: "ws-other", Email: "player@example.com", ListIDs: []string{"list-1", "list-2", "list-3"}})

		require.Equal(t, http.StatusOK, w.Code)
		var body domain.ReenableSuppressedResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		assert.False(t, body.Success)
		require.Len(t, body.Results, 3)
		assert.Equal(t, domain.ReenableOutcomeReenabled, body.Results[0].Outcome)
		assert.Equal(t, domain.ContactListStatusPending, body.Results[0].Status, "the status the list came back to")
		assert.Equal(t, domain.ReenableOutcomeRefused, body.Results[1].Outcome)
		assert.Contains(t, body.Results[1].Reason, "only bounced contacts can be re-enabled")
		assert.Equal(t, domain.ContactListStatusComplained, body.Results[1].Status)
		assert.Equal(t, domain.ReenableOutcomeNotFound, body.Results[2].Outcome)
	})

	t.Run("a call refused for permissions is a 403 and reports no list", func(t *testing.T) {
		stub := reenableStub(t, func(context.Context, string, string, []string) ([]domain.ReenableListResult, error) {
			return nil, domain.NewPermissionError(domain.PermissionResourceContacts, domain.PermissionTypeWrite, "denied")
		})
		server, token := newDeliverabilityTestServer(t, stub)

		w := requestDeliverability(t, server, http.MethodPost, "/api/deliverability.reenable", token,
			domain.ReenableSuppressedRequest{WorkspaceID: "ws-other", Email: "player@example.com", ListIDs: []string{"list-1"}})

		assert.Equal(t, http.StatusForbidden, w.Code)
	})

	// A database error is not a list that "changed in the meantime": 500, with the results
	// so the console can say which lists did go through before it
	t.Run("a server error on a list is a 500 that carries the results", func(t *testing.T) {
		results := []domain.ReenableListResult{
			{ListID: "list-1", Outcome: domain.ReenableOutcomeReenabled, Status: domain.ContactListStatusActive},
			{ListID: "list-2", Outcome: domain.ReenableOutcomeFailed},
		}
		stub := reenableStub(t, func(context.Context, string, string, []string) ([]domain.ReenableListResult, error) {
			return results, &domain.ReenableFailedError{Results: results, Err: errors.New("connection reset")}
		})
		server, token := newDeliverabilityTestServer(t, stub)

		w := requestDeliverability(t, server, http.MethodPost, "/api/deliverability.reenable", token,
			domain.ReenableSuppressedRequest{WorkspaceID: "ws-other", Email: "player@example.com", ListIDs: []string{"list-1", "list-2"}})

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		var body struct {
			Error   string                      `json:"error"`
			Success bool                        `json:"success"`
			Results []domain.ReenableListResult `json:"results"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		assert.Equal(t, "Failed to re-enable contact", body.Error)
		assert.False(t, body.Success)
		assert.Equal(t, results, body.Results)
	})

	t.Run("an unexpected error is a 500", func(t *testing.T) {
		stub := reenableStub(t, func(context.Context, string, string, []string) ([]domain.ReenableListResult, error) {
			return nil, errors.New("boom")
		})
		server, token := newDeliverabilityTestServer(t, stub)

		w := requestDeliverability(t, server, http.MethodPost, "/api/deliverability.reenable", token,
			domain.ReenableSuppressedRequest{WorkspaceID: "ws-other", Email: "player@example.com", ListIDs: []string{"list-1"}})

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	for name, req := range map[string]domain.ReenableSuppressedRequest{
		"a bad address":     {WorkspaceID: "ws-1", Email: "bad", ListIDs: []string{"list-1"}},
		"no lists":          {WorkspaceID: "ws-1", Email: "player@example.com"},
		"an empty list set": {WorkspaceID: "ws-1", Email: "player@example.com", ListIDs: []string{}},
	} {
		t.Run("rejects "+name+" before it reaches the service", func(t *testing.T) {
			stub := reenableStub(t, func(context.Context, string, string, []string) ([]domain.ReenableListResult, error) {
				t.Fatal("invalid request reached service")
				return nil, nil
			})
			server, token := newDeliverabilityTestServer(t, stub)

			w := requestDeliverability(t, server, http.MethodPost, "/api/deliverability.reenable", token, req)
			assert.Equal(t, http.StatusBadRequest, w.Code)
		})
	}
}

// A cursor this table did not issue for this kind of page is the caller's mistake: 400, not a 500
// from the query, and a flat cursor never resumes a page grouped by address
func TestDeliverabilityHandler_SuppressedListCursor(t *testing.T) {
	stub := &deliverabilityHTTPStub{
		suppressed: func(context.Context, string, domain.SuppressedListParams) (*domain.SuppressedListResult, error) {
			return &domain.SuppressedListResult{}, nil
		},
		byAddress: func(context.Context, string, domain.SuppressedListParams) (*domain.SuppressedAddressResult, error) {
			return &domain.SuppressedAddressResult{}, nil
		},
	}
	server, token := newDeliverabilityTestServer(t, stub)
	encode := func(payload string) string { return base64.RawURLEncoding.EncodeToString([]byte(payload)) }
	flat := encode(`{"e":"alice@example.com","l":"list-1"}`)
	grouped := encode(`{"e":"alice@example.com"}`)

	for name, tc := range map[string]struct {
		query  string
		status int
	}{
		"a grouped cursor on a grouped page": {"group=email&cursor=" + grouped, http.StatusOK},
		"a flat cursor on a flat page":       {"cursor=" + flat, http.StatusOK},
		"a flat cursor on a grouped page":    {"group=email&cursor=" + flat, http.StatusBadRequest},
		"a grouped cursor on a flat page":    {"cursor=" + grouped, http.StatusBadRequest},
		"a cursor that is not base64":        {"group=email&cursor=%21%21%21", http.StatusBadRequest},
		"a cursor that is not JSON":          {"group=email&cursor=" + encode("alice@example.com"), http.StatusBadRequest},
		"a cursor with no address":           {"group=email&cursor=" + encode(`{"e":""}`), http.StatusBadRequest},
		"a truncated cursor on a flat page":  {"cursor=" + flat[:len(flat)-4], http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			w := requestDeliverability(t, server, http.MethodGet,
				"/api/deliverability.suppressedList?workspace_id=ws-1&status=suppressed&"+tc.query, token, nil)
			assert.Equal(t, tc.status, w.Code, w.Body.String())
		})
	}
}
