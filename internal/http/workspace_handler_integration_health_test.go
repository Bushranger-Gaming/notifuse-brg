package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// workspaces.integrationHealth at the HTTP level: the method, the missing workspace, the
// permission refusal, and the shape of the answer, whose field names the console is built on.

func getHealth(t *testing.T, mux *http.ServeMux, secretKey []byte, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

func TestWorkspaceHandler_HandleIntegrationHealth(t *testing.T) {
	t.Run("answers the final field names, nulls for an integration with nothing", func(t *testing.T) {
		_, workspaceSvc, mux, secretKey, _ := setupTest(t)
		sent := time.Date(2026, 12, 12, 3, 36, 12, 0, time.UTC)
		errAt := time.Date(2026, 12, 12, 3, 31, 40, 0, time.UTC)
		errors4, recipients2, text, class := 4, 2, "535 login refused for [address]", "provider"
		workspaceSvc.EXPECT().GetIntegrationHealth(gomock.Any(), "workspace-123").Return(&domain.IntegrationHealthResponse{
			Since: time.Date(2026, 12, 12, 3, 0, 2, 0, time.UTC),
			Integrations: map[string]domain.IntegrationHealth{
				"busy":  {LastSentAt: &sent, ErrorsLastHour: &errors4, RecipientErrorsLastHour: &recipients2, LastError: &text, LastErrorClass: &class, LastErrorAt: &errAt, Waiting: 41},
				"quiet": {Waiting: 0},
			},
		}, nil)

		w := getHealth(t, mux, secretKey, "/api/workspaces.integrationHealth?workspace_id=workspace-123")
		require.Equal(t, http.StatusOK, w.Code)

		var raw map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.JSONEq(t, `"2026-12-12T03:00:02Z"`, string(raw["since"]))

		var integrations map[string]map[string]interface{}
		require.NoError(t, json.Unmarshal(raw["integrations"], &integrations))
		assert.Equal(t, map[string]interface{}{
			"last_sent_at":               "2026-12-12T03:36:12Z",
			"errors_last_hour":           float64(4),
			"recipient_errors_last_hour": float64(2),
			"last_error":                 "535 login refused for [address]",
			"last_error_class":           "provider",
			"last_error_at":              "2026-12-12T03:31:40Z",
			"waiting":                    float64(41),
		}, integrations["busy"])
		// Present and null: never missing, never a zero that reads as OK.
		assert.Equal(t, map[string]interface{}{
			"last_sent_at":               nil,
			"errors_last_hour":           nil,
			"recipient_errors_last_hour": nil,
			"last_error":                 nil,
			"last_error_class":           nil,
			"last_error_at":              nil,
			"waiting":                    float64(0),
		}, integrations["quiet"])
	})

	t.Run("no integrations is {}, not null", func(t *testing.T) {
		_, workspaceSvc, mux, secretKey, _ := setupTest(t)
		workspaceSvc.EXPECT().GetIntegrationHealth(gomock.Any(), "workspace-123").
			Return(&domain.IntegrationHealthResponse{Since: time.Now().UTC()}, nil)

		w := getHealth(t, mux, secretKey, "/api/workspaces.integrationHealth?workspace_id=workspace-123")
		require.Equal(t, http.StatusOK, w.Code)
		assert.Contains(t, w.Body.String(), `"integrations":{}`)
	})

	t.Run("a missing workspace_id is a 400", func(t *testing.T) {
		_, _, mux, secretKey, _ := setupTest(t)
		w := getHealth(t, mux, secretKey, "/api/workspaces.integrationHealth")
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("only GET", func(t *testing.T) {
		_, _, mux, secretKey, _ := setupTest(t)
		req := httptest.NewRequest(http.MethodPost, "/api/workspaces.integrationHealth?workspace_id=workspace-123", strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	})

	t.Run("no token is a 401", func(t *testing.T) {
		_, _, mux, _, _ := setupTest(t)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/workspaces.integrationHealth?workspace_id=workspace-123", nil))
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})

	t.Run("a permission refusal is a 403", func(t *testing.T) {
		_, workspaceSvc, mux, secretKey, _ := setupTest(t)
		workspaceSvc.EXPECT().GetIntegrationHealth(gomock.Any(), "workspace-123").
			Return(nil, domain.NewPermissionError(domain.PermissionResourceWorkspace, domain.PermissionTypeRead, "no"))
		w := getHealth(t, mux, secretKey, "/api/workspaces.integrationHealth?workspace_id=workspace-123")
		assert.Equal(t, http.StatusForbidden, w.Code)
	})

	t.Run("any other failure is a 500 that says nothing of the cause", func(t *testing.T) {
		_, workspaceSvc, mux, secretKey, _ := setupTest(t)
		workspaceSvc.EXPECT().GetIntegrationHealth(gomock.Any(), "workspace-123").Return(nil, errors.New("pq: broken"))
		w := getHealth(t, mux, secretKey, "/api/workspaces.integrationHealth?workspace_id=workspace-123")
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.NotContains(t, w.Body.String(), "broken")
	})
}
