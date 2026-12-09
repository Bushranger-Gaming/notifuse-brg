package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opencensus.io/trace"
)

type automationsSummaryFixture struct {
	handler *MessageHistoryHandler
	service *mocks.MockMessageHistoryService
	auth    *mocks.MockAuthService
	logger  *pkgmocks.MockLogger
}

// newAutomationsSummaryFixture builds the handler on its own controller, finished at the
// end of the test, so an expectation that is never met (a service call that should have
// happened) fails the test.
func newAutomationsSummaryFixture(t *testing.T) *automationsSummaryFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	f := &automationsSummaryFixture{
		service: mocks.NewMockMessageHistoryService(ctrl),
		auth:    mocks.NewMockAuthService(ctrl),
		logger:  pkgmocks.NewMockLogger(ctrl),
	}
	tracer := pkgmocks.NewMockTracer(ctrl)
	span := &trace.Span{}
	tracer.EXPECT().
		StartSpan(gomock.Any(), "MessageHistoryHandler.handleAutomationsSummary").
		Return(context.Background(), span).AnyTimes()
	tracer.EXPECT().EndSpan(span, nil).AnyTimes()
	tracer.EXPECT().MarkSpanError(gomock.Any(), gomock.Any()).AnyTimes()

	f.handler = NewMessageHistoryHandlerWithTracer(
		f.service,
		f.auth,
		func() ([]byte, error) { return []byte("test-jwt-secret-key-for-testing-32bytes"), nil },
		f.logger,
		tracer,
	)
	return f
}

func (f *automationsSummaryFixture) serve(method, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	w := httptest.NewRecorder()
	f.handler.handleAutomationsSummary(w, req)
	return w
}

func TestMessageHistoryHandler_handleAutomationsSummary(t *testing.T) {
	t.Run("only GET is accepted", func(t *testing.T) {
		f := newAutomationsSummaryFixture(t)
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
			w := f.serve(method, "/api/messages.automationsSummary?workspace_id=ws123")
			assert.Equal(t, http.StatusMethodNotAllowed, w.Code, method)
		}
	})

	t.Run("workspace_id is required and nothing is read without it", func(t *testing.T) {
		f := newAutomationsSummaryFixture(t)
		w := f.serve(http.MethodGet, "/api/messages.automationsSummary")
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "workspace_id is required")
	})

	t.Run("a malformed from or to answers 400", func(t *testing.T) {
		f := newAutomationsSummaryFixture(t)
		w := f.serve(http.MethodGet, "/api/messages.automationsSummary?workspace_id=ws123&from=yesterday")
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "invalid from value")

		w = f.serve(http.MethodGet, "/api/messages.automationsSummary?workspace_id=ws123&to=soon")
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "invalid to value")
	})

	t.Run("an inverted range answers 400 without authenticating or reading", func(t *testing.T) {
		f := newAutomationsSummaryFixture(t)
		w := f.serve(http.MethodGet,
			"/api/messages.automationsSummary?workspace_id=ws123&from=2026-04-01T00:00:00Z&to=2026-03-01T00:00:00Z")
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "from must not be after to")
	})

	t.Run("a caller who cannot be authenticated for the workspace gets 401 and nothing is read", func(t *testing.T) {
		f := newAutomationsSummaryFixture(t)
		// The requested workspace is the one authenticated against: a user who belongs
		// to another workspace is refused for this one.
		f.auth.EXPECT().
			AuthenticateUserForWorkspace(gomock.Any(), "ws-not-mine").
			Return(context.Background(), nil, nil, domain.ErrUserNotInWorkspace)
		f.logger.EXPECT().Error(gomock.Any()).AnyTimes()
		// No service expectation: any call to GetAutomationsSummary fails the test.

		w := f.serve(http.MethodGet, "/api/messages.automationsSummary?workspace_id=ws-not-mine")
		assert.Equal(t, http.StatusUnauthorized, w.Code)
		assert.NotContains(t, w.Body.String(), "automations")
	})

	t.Run("a member without message-history read gets 403", func(t *testing.T) {
		f := newAutomationsSummaryFixture(t)
		f.auth.EXPECT().
			AuthenticateUserForWorkspace(gomock.Any(), "ws123").
			Return(context.Background(), &domain.User{ID: "user123"}, &domain.UserWorkspace{}, nil)
		f.service.EXPECT().
			GetAutomationsSummary(gomock.Any(), "ws123", nil, nil).
			Return(nil, domain.NewPermissionError(
				domain.PermissionResourceMessageHistory,
				domain.PermissionTypeRead,
				"Insufficient permissions: read access to message history required",
			))

		w := f.serve(http.MethodGet, "/api/messages.automationsSummary?workspace_id=ws123")
		require.Equal(t, http.StatusForbidden, w.Code)

		var body map[string]interface{}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
		assert.Equal(t, string(domain.PermissionResourceMessageHistory), body["resource"])
		assert.Equal(t, string(domain.PermissionTypeRead), body["permission"])
		assert.NotContains(t, body, "automations")
	})

	t.Run("a member without automations read gets 403 naming the automations resource", func(t *testing.T) {
		f := newAutomationsSummaryFixture(t)
		f.auth.EXPECT().
			AuthenticateUserForWorkspace(gomock.Any(), "ws123").
			Return(context.Background(), &domain.User{ID: "user123"}, &domain.UserWorkspace{}, nil)
		f.service.EXPECT().
			GetAutomationsSummary(gomock.Any(), "ws123", nil, nil).
			Return(nil, domain.NewPermissionError(
				domain.PermissionResourceAutomations,
				domain.PermissionTypeRead,
				"Insufficient permissions: read access to automations required",
			))

		w := f.serve(http.MethodGet, "/api/messages.automationsSummary?workspace_id=ws123")
		require.Equal(t, http.StatusForbidden, w.Code)

		var body map[string]interface{}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
		assert.Equal(t, string(domain.PermissionResourceAutomations), body["resource"])
		assert.Equal(t, string(domain.PermissionTypeRead), body["permission"])
		assert.NotContains(t, body, "automations")
	})

	t.Run("a service failure answers 500 with a fixed message", func(t *testing.T) {
		f := newAutomationsSummaryFixture(t)
		f.auth.EXPECT().
			AuthenticateUserForWorkspace(gomock.Any(), "ws123").
			Return(context.Background(), &domain.User{ID: "user123"}, &domain.UserWorkspace{}, nil)
		f.service.EXPECT().
			GetAutomationsSummary(gomock.Any(), "ws123", nil, nil).
			Return(nil, errors.New("pq: relation \"automations\" does not exist"))
		f.logger.EXPECT().WithField("error", gomock.Any()).Return(f.logger)
		f.logger.EXPECT().Error("Failed to get automations summary").Times(1)

		w := f.serve(http.MethodGet, "/api/messages.automationsSummary?workspace_id=ws123")
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "Failed to get automations summary")
		assert.NotContains(t, w.Body.String(), "pq:", "the database error stays in the log")
	})

	t.Run("success answers each live flow's stats and forwards the parsed range", func(t *testing.T) {
		f := newAutomationsSummaryFixture(t)
		from := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
		to := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)

		f.auth.EXPECT().
			AuthenticateUserForWorkspace(gomock.Any(), "ws123").
			Return(context.Background(), &domain.User{ID: "user123"}, &domain.UserWorkspace{}, nil)
		f.service.EXPECT().
			GetAutomationsSummary(gomock.Any(), "ws123", &from, &to).
			Return([]domain.AutomationMessageSummary{
				{AutomationID: "auto-a", Stats: domain.MessageHistoryStatusSum{TotalSent: 180, TotalOpened: 70, TotalOpensTracked: 160, TotalClicksTracked: 150, TotalBounced: 2}},
				{AutomationID: "auto-b"},
			}, nil)

		w := f.serve(http.MethodGet,
			"/api/messages.automationsSummary?workspace_id=ws123&from=2026-03-01T00:00:00Z&to=2026-04-01T00:00:00Z")
		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "application/json", w.Header().Get("Content-Type"))

		var body struct {
			Automations []struct {
				AutomationID string                 `json:"automation_id"`
				Stats        map[string]interface{} `json:"stats"`
			} `json:"automations"`
		}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
		require.Len(t, body.Automations, 2)
		assert.Equal(t, "auto-a", body.Automations[0].AutomationID)
		assert.Equal(t, float64(180), body.Automations[0].Stats["total_sent"])
		assert.Equal(t, float64(70), body.Automations[0].Stats["total_opened"])
		assert.Equal(t, float64(160), body.Automations[0].Stats["total_opens_tracked"])
		assert.Equal(t, float64(150), body.Automations[0].Stats["total_clicks_tracked"])
		assert.Equal(t, float64(2), body.Automations[0].Stats["total_bounced"])
		assert.Equal(t, "auto-b", body.Automations[1].AutomationID)
		assert.Equal(t, float64(0), body.Automations[1].Stats["total_sent"])
		// Every stat key is present on a zero entry: the console reads them without guards.
		for _, key := range []string{
			"total_sent", "total_delivered", "total_bounced", "total_complained", "total_failed",
			"total_opened", "total_clicked", "total_unsubscribed", "total_opens_tracked", "total_clicks_tracked",
		} {
			assert.Contains(t, body.Automations[1].Stats, key)
		}
	})

	t.Run("accepts the millisecond UTC timestamps the console sends", func(t *testing.T) {
		f := newAutomationsSummaryFixture(t)
		// The console sends Date#toISOString() values, URL-encoded: milliseconds and a Z.
		from := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
		to := time.Date(2026, 12, 15, 23, 59, 59, 999000000, time.UTC)
		f.auth.EXPECT().
			AuthenticateUserForWorkspace(gomock.Any(), "ws123").
			Return(context.Background(), &domain.User{ID: "user123"}, &domain.UserWorkspace{}, nil)
		f.service.EXPECT().
			GetAutomationsSummary(gomock.Any(), "ws123", &from, &to).
			Return([]domain.AutomationMessageSummary{}, nil)

		w := f.serve(http.MethodGet,
			"/api/messages.automationsSummary?workspace_id=ws123&from=2026-12-02T00%3A00%3A00.000Z&to=2026-12-15T23%3A59%3A59.999Z")
		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("a workspace with no live flow answers an empty array, not null", func(t *testing.T) {
		f := newAutomationsSummaryFixture(t)
		f.auth.EXPECT().
			AuthenticateUserForWorkspace(gomock.Any(), "ws123").
			Return(context.Background(), &domain.User{ID: "user123"}, &domain.UserWorkspace{}, nil)
		f.service.EXPECT().
			GetAutomationsSummary(gomock.Any(), "ws123", nil, nil).
			Return(nil, nil)

		w := f.serve(http.MethodGet, "/api/messages.automationsSummary?workspace_id=ws123")
		require.Equal(t, http.StatusOK, w.Code)
		assert.JSONEq(t, `{"automations":[]}`, w.Body.String())
	})

	t.Run("two workspaces are served from their own ids", func(t *testing.T) {
		f := newAutomationsSummaryFixture(t)
		for _, ws := range []string{"ws-a", "ws-b"} {
			f.auth.EXPECT().
				AuthenticateUserForWorkspace(gomock.Any(), ws).
				Return(context.Background(), &domain.User{ID: "user123"}, &domain.UserWorkspace{}, nil)
		}
		f.service.EXPECT().GetAutomationsSummary(gomock.Any(), "ws-a", nil, nil).
			Return([]domain.AutomationMessageSummary{{AutomationID: "auto-of-a"}}, nil)
		f.service.EXPECT().GetAutomationsSummary(gomock.Any(), "ws-b", nil, nil).
			Return([]domain.AutomationMessageSummary{{AutomationID: "auto-of-b"}}, nil)

		a := f.serve(http.MethodGet, "/api/messages.automationsSummary?workspace_id=ws-a")
		b := f.serve(http.MethodGet, "/api/messages.automationsSummary?workspace_id=ws-b")
		assert.Contains(t, a.Body.String(), "auto-of-a")
		assert.NotContains(t, a.Body.String(), "auto-of-b")
		assert.Contains(t, b.Body.String(), "auto-of-b")
		assert.NotContains(t, b.Body.String(), "auto-of-a")
	})
}

func TestMessageHistoryHandler_automationsSummaryRoute(t *testing.T) {
	// The route is registered, and sits behind the same bearer-token middleware as its
	// sibling: without a token the answer is 401, not 404 and not data.
	f := newAutomationsSummaryFixture(t)
	mux := http.NewServeMux()
	f.handler.RegisterRoutes(mux)

	for _, route := range []string{"/api/messages.automationsSummary", "/api/messages.automationStats"} {
		req := httptest.NewRequest(http.MethodGet, route+"?workspace_id=ws123", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		assert.Equal(t, http.StatusUnauthorized, w.Code, route)
	}
}
