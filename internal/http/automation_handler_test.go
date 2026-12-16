package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupAutomationTest(t *testing.T) (*AutomationHandler, *mocks.MockAutomationService, *http.ServeMux, []byte) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	automationSvc := mocks.NewMockAutomationService(ctrl)
	jwtSecret := []byte("test-jwt-secret-key-for-testing-32bytes")

	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()

	handler := NewAutomationHandler(automationSvc, func() ([]byte, error) { return jwtSecret, nil }, mockLogger)

	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)

	return handler, automationSvc, mux, jwtSecret
}

func createTestAutomation(id, workspaceID string) *domain.Automation {
	now := time.Now().UTC()
	return &domain.Automation{
		ID:          id,
		WorkspaceID: workspaceID,
		Name:        "Test Automation",
		Status:      domain.AutomationStatusDraft,
		ListID:      "list-123",
		Trigger: &domain.TimelineTriggerConfig{
			EventKind: "email.opened",
			Frequency: domain.TriggerFrequencyOnce,
		},
		RootNodeID: "node-root",
		Stats:      &domain.AutomationStats{},
		CreatedAt:  now,
		UpdatedAt:  now,
	}
}

func TestAutomationHandler_Create(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	t.Run("successful create", func(t *testing.T) {
		automation := createTestAutomation("auto-123", "workspace-123")

		automationSvc.EXPECT().Create(gomock.Any(), "workspace-123", gomock.Any()).Return(nil)

		reqBody := domain.CreateAutomationRequest{
			WorkspaceID: "workspace-123",
			Automation:  automation,
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.create", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
	})

	t.Run("validation error", func(t *testing.T) {
		reqBody := domain.CreateAutomationRequest{
			WorkspaceID: "",
			Automation:  nil,
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.create", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("the reserved no-category filter value is refused", func(t *testing.T) {
		automation := createTestAutomation("auto-123", "workspace-123")
		automation.Category = " __NONE__ "

		reqBody := domain.CreateAutomationRequest{
			WorkspaceID: "workspace-123",
			Automation:  automation,
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.create", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("service error", func(t *testing.T) {
		automation := createTestAutomation("auto-123", "workspace-123")

		automationSvc.EXPECT().Create(gomock.Any(), "workspace-123", gomock.Any()).Return(errors.New("service error"))

		reqBody := domain.CreateAutomationRequest{
			WorkspaceID: "workspace-123",
			Automation:  automation,
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.create", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("method not allowed", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/automations.create", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	})
}

func TestAutomationHandler_Get(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	t.Run("successful get", func(t *testing.T) {
		expectedAutomation := createTestAutomation("auto-123", "workspace-123")

		automationSvc.EXPECT().Get(gomock.Any(), "workspace-123", "auto-123").Return(expectedAutomation, nil)

		req := httptest.NewRequest(http.MethodGet, "/api/automations.get?workspace_id=workspace-123&automation_id=auto-123", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)

		var response struct {
			Automation *domain.Automation `json:"automation"`
		}
		err := json.NewDecoder(w.Body).Decode(&response)
		require.NoError(t, err)
		assert.Equal(t, expectedAutomation.ID, response.Automation.ID)
	})

	t.Run("validation error - missing workspace_id", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/automations.get?automation_id=auto-123", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("not found", func(t *testing.T) {
		automationSvc.EXPECT().Get(gomock.Any(), "workspace-123", "nonexistent").Return(nil, errors.New("not found"))

		req := httptest.NewRequest(http.MethodGet, "/api/automations.get?workspace_id=workspace-123&automation_id=nonexistent", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestAutomationHandler_List(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	t.Run("successful list", func(t *testing.T) {
		expectedAutomations := []*domain.Automation{
			createTestAutomation("auto-1", "workspace-123"),
			createTestAutomation("auto-2", "workspace-123"),
		}

		automationSvc.EXPECT().List(gomock.Any(), "workspace-123", gomock.Any()).Return(expectedAutomations, 2, nil)
		automationSvc.EXPECT().ListCategories(gomock.Any(), "workspace-123").
			Return([]domain.AutomationCategoryCount{{Category: "Welcome", Count: 2}}, nil)
		automationSvc.EXPECT().ListTags(gomock.Any(), "workspace-123").
			Return([]domain.AutomationTagCount{{Tag: "on-hold", Count: 1}}, nil)

		req := httptest.NewRequest(http.MethodGet, "/api/automations.list?workspace_id=workspace-123", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)

		var response struct {
			Automations []*domain.Automation             `json:"automations"`
			Total       int                              `json:"total"`
			Categories  []domain.AutomationCategoryCount `json:"categories"`
			Tags        []domain.AutomationTagCount      `json:"tags"`
		}
		err := json.NewDecoder(w.Body).Decode(&response)
		require.NoError(t, err)
		assert.Len(t, response.Automations, 2)
		assert.Equal(t, 2, response.Total)
		require.Len(t, response.Categories, 1)
		assert.Equal(t, "Welcome", response.Categories[0].Category)
		assert.Equal(t, 2, response.Categories[0].Count)
		require.Len(t, response.Tags, 1)
		assert.Equal(t, "on-hold", response.Tags[0].Tag)
		assert.Equal(t, 1, response.Tags[0].Count)
	})

	t.Run("filters parsed from the query and passed through", func(t *testing.T) {
		var gotFilter domain.AutomationFilter
		automationSvc.EXPECT().List(gomock.Any(), "workspace-123", gomock.Any()).
			DoAndReturn(func(_ context.Context, _ string, filter domain.AutomationFilter) ([]*domain.Automation, int, error) {
				gotFilter = filter
				return nil, 0, nil
			})
		automationSvc.EXPECT().ListCategories(gomock.Any(), "workspace-123").Return(nil, nil)
			automationSvc.EXPECT().ListTags(gomock.Any(), "workspace-123").Return(nil, nil)

		req := httptest.NewRequest(http.MethodGet,
			"/api/automations.list?workspace_id=workspace-123&q=cross-sell&category=Welcome&tags=on-hold&tags=bitstarz&sort=name:asc&status=live&status=draft&limit=25&offset=50", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "cross-sell", gotFilter.Q)
		assert.Equal(t, "Welcome", gotFilter.Category)
		assert.Equal(t, []string{"on-hold", "bitstarz"}, gotFilter.Tags)
		assert.Equal(t, "name:asc", gotFilter.Sort)
		assert.Equal(t, []domain.AutomationStatus{domain.AutomationStatusLive, domain.AutomationStatusDraft}, gotFilter.Status)
		assert.Equal(t, 25, gotFilter.Limit)
		assert.Equal(t, 50, gotFilter.Offset)
	})

	t.Run("unknown sort is a bad request", func(t *testing.T) {
		// Anything the one parser refuses is the caller's own input, answered here
		// rather than surfacing as the repository's 500.
		for _, sort := range []string{"name;DROP TABLE automations", "name:anything:asc", "name:", ":asc", "NAME", "name:DESC"} {
			query := url.Values{"workspace_id": {"workspace-123"}, "sort": {sort}}
			req := httptest.NewRequest(http.MethodGet, "/api/automations.list?"+query.Encode(), nil)
			req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)

			assert.Equal(t, http.StatusBadRequest, w.Code, "%s must be a bad request", sort)
		}
	})

	t.Run("validation error - missing workspace_id", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/automations.list", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func TestAutomationHandler_Update(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	t.Run("successful update", func(t *testing.T) {
		automation := createTestAutomation("auto-123", "workspace-123")
		automation.Name = "Updated Automation"

		automationSvc.EXPECT().Update(gomock.Any(), "workspace-123", gomock.Any()).Return(nil)

		reqBody := domain.UpdateAutomationRequest{
			WorkspaceID: "workspace-123",
			Automation:  automation,
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.update", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("the reserved no-category filter value is refused", func(t *testing.T) {
		automation := createTestAutomation("auto-123", "workspace-123")
		automation.Category = "__none__"

		reqBody := domain.UpdateAutomationRequest{
			WorkspaceID: "workspace-123",
			Automation:  automation,
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.update", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("validation error", func(t *testing.T) {
		reqBody := domain.UpdateAutomationRequest{
			WorkspaceID: "",
			Automation:  nil,
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.update", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func TestAutomationHandler_Delete(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	t.Run("successful delete", func(t *testing.T) {
		automationSvc.EXPECT().Delete(gomock.Any(), "workspace-123", "auto-123").Return(nil)

		reqBody := domain.DeleteAutomationRequest{
			WorkspaceID:  "workspace-123",
			AutomationID: "auto-123",
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.delete", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("cannot delete live automation", func(t *testing.T) {
		automationSvc.EXPECT().Delete(gomock.Any(), "workspace-123", "auto-123").Return(errors.New("cannot delete live automation"))

		reqBody := domain.DeleteAutomationRequest{
			WorkspaceID:  "workspace-123",
			AutomationID: "auto-123",
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.delete", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestAutomationHandler_Activate(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	t.Run("successful activate", func(t *testing.T) {
		automationSvc.EXPECT().Activate(gomock.Any(), "workspace-123", "auto-123").Return(nil)

		reqBody := domain.ActivateAutomationRequest{
			WorkspaceID:  "workspace-123",
			AutomationID: "auto-123",
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.activate", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("already active error", func(t *testing.T) {
		automationSvc.EXPECT().Activate(gomock.Any(), "workspace-123", "auto-123").Return(errors.New("already live"))

		reqBody := domain.ActivateAutomationRequest{
			WorkspaceID:  "workspace-123",
			AutomationID: "auto-123",
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.activate", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

// decodeErrorMessage reads the {"error": "..."} body written by WriteJSONError.
func decodeErrorMessage(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var response struct {
		Error string `json:"error"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&response))
	return response.Error
}

func TestAutomationHandler_Activate_ErrorMapping(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	const conditionMessage = "invalid trigger conditions: pq: column \"c.countryy\" does not exist"

	testCases := []struct {
		name            string
		serviceErr      error
		expectedStatus  int
		expectedMessage string
	}{
		{
			name:            "trigger condition error is surfaced verbatim as 400",
			serviceErr:      domain.NewTriggerConditionError(conditionMessage),
			expectedStatus:  http.StatusBadRequest,
			expectedMessage: conditionMessage,
		},
		{
			// The service wraps this error on its way up, which is why the handler
			// matches with errors.As rather than a type assertion.
			name:            "wrapped trigger condition error is surfaced verbatim as 400",
			serviceErr:      fmt.Errorf("failed to create automation trigger: %w", domain.NewTriggerConditionError(conditionMessage)),
			expectedStatus:  http.StatusBadRequest,
			expectedMessage: conditionMessage,
		},
		{
			name:            "unrelated error stays a generic 500",
			serviceErr:      errors.New("database connection lost"),
			expectedStatus:  http.StatusInternalServerError,
			expectedMessage: "Failed to activate automation",
		},
		{
			// A broken record of changes refuses the save and says so, as it does for every other route that writes a watched table.
			name:            "a save the record of changes refused is told as such",
			serviceErr:      fmt.Errorf("failed to update automation status: %w", &pq.Error{Code: pq.ErrorCode(schema.SettingChangeFailureState), Message: "The change was not saved"}),
			expectedStatus:  http.StatusInternalServerError,
			expectedMessage: "The change was not saved: it could not be recorded in the record of changes. Nothing was changed.",
		},
		{
			name:            "permission error stays 403",
			serviceErr:      domain.NewPermissionError(domain.PermissionResourceAutomations, domain.PermissionTypeWrite, "user lacks automations:write"),
			expectedStatus:  http.StatusForbidden,
			expectedMessage: "user lacks automations:write",
		},
		{
			// The permission check sits next to an authenticate step that already wraps,
			// so the handler matches with errors.As rather than a type assertion: a
			// wrapped denial must stay a 403 instead of degrading into a generic 500.
			name:            "wrapped permission error stays 403",
			serviceErr:      fmt.Errorf("failed to authorize automation: %w", domain.NewPermissionError(domain.PermissionResourceAutomations, domain.PermissionTypeWrite, "user lacks automations:write")),
			expectedStatus:  http.StatusForbidden,
			expectedMessage: "user lacks automations:write",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			automationSvc.EXPECT().Activate(gomock.Any(), "workspace-123", "auto-123").Return(tc.serviceErr)

			body, err := json.Marshal(domain.ActivateAutomationRequest{
				WorkspaceID:  "workspace-123",
				AutomationID: "auto-123",
			})
			require.NoError(t, err)

			req := httptest.NewRequest(http.MethodPost, "/api/automations.activate", bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)

			assert.Equal(t, tc.expectedStatus, w.Code)
			assert.Equal(t, tc.expectedMessage, decodeErrorMessage(t, w))
		})
	}
}

const webhookTargetMessage = "webhook node node-hook: URL must not target a private or internal address (10.0.0.5); set WEBHOOK_DELIVERY_ALLOW_PRIVATE_HOSTS=true to deliver webhooks to your own network"

func TestAutomationHandler_Create_ErrorMapping(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	testCases := []struct {
		name            string
		serviceErr      error
		expectedStatus  int
		expectedMessage string
	}{
		{
			name:            "validation error is surfaced as 400 with its message",
			serviceErr:      domain.NewValidationError(webhookTargetMessage),
			expectedStatus:  http.StatusBadRequest,
			expectedMessage: webhookTargetMessage,
		},
		{
			// The service wraps it, so the handler has to see through %w.
			name:            "wrapped validation error is surfaced as 400 with its message",
			serviceErr:      fmt.Errorf("invalid automation: %w", domain.NewValidationError(webhookTargetMessage)),
			expectedStatus:  http.StatusBadRequest,
			expectedMessage: webhookTargetMessage,
		},
		{
			name:            "unrelated error stays a generic 500",
			serviceErr:      errors.New("database connection lost"),
			expectedStatus:  http.StatusInternalServerError,
			expectedMessage: "Failed to create automation",
		},
		{
			name:            "permission error stays 403",
			serviceErr:      domain.NewPermissionError(domain.PermissionResourceAutomations, domain.PermissionTypeWrite, "user lacks automations:write"),
			expectedStatus:  http.StatusForbidden,
			expectedMessage: "user lacks automations:write",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			automationSvc.EXPECT().Create(gomock.Any(), "workspace-123", gomock.Any()).Return(tc.serviceErr)

			body, err := json.Marshal(domain.CreateAutomationRequest{
				WorkspaceID: "workspace-123",
				Automation:  createTestAutomation("auto-123", "workspace-123"),
			})
			require.NoError(t, err)

			req := httptest.NewRequest(http.MethodPost, "/api/automations.create", bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)

			assert.Equal(t, tc.expectedStatus, w.Code)
			assert.Equal(t, tc.expectedMessage, decodeErrorMessage(t, w))
		})
	}
}

func TestAutomationHandler_Update_ErrorMapping(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	const conditionMessage = "invalid trigger conditions: cannot use subquery in trigger WHEN condition"

	testCases := []struct {
		name            string
		serviceErr      error
		expectedStatus  int
		expectedMessage string
	}{
		{
			name:            "trigger condition error is surfaced verbatim as 400",
			serviceErr:      domain.NewTriggerConditionError(conditionMessage),
			expectedStatus:  http.StatusBadRequest,
			expectedMessage: conditionMessage,
		},
		{
			// Updating a live automation regenerates its trigger, and the service wraps
			// the failure before returning it.
			name:            "wrapped trigger condition error is surfaced verbatim as 400",
			serviceErr:      fmt.Errorf("failed to create automation trigger: %w", domain.NewTriggerConditionError(conditionMessage)),
			expectedStatus:  http.StatusBadRequest,
			expectedMessage: conditionMessage,
		},
		{
			// A webhook node aimed at an internal target is refused on save; the caller
			// has to be told why, and how a deployment opts out.
			name:            "validation error is surfaced as 400 with its message",
			serviceErr:      domain.NewValidationError(webhookTargetMessage),
			expectedStatus:  http.StatusBadRequest,
			expectedMessage: webhookTargetMessage,
		},
		{
			name:            "wrapped validation error is surfaced as 400 with its message",
			serviceErr:      fmt.Errorf("invalid automation: %w", domain.NewValidationError(webhookTargetMessage)),
			expectedStatus:  http.StatusBadRequest,
			expectedMessage: webhookTargetMessage,
		},
		{
			name:            "unrelated error stays a generic 500",
			serviceErr:      errors.New("database connection lost"),
			expectedStatus:  http.StatusInternalServerError,
			expectedMessage: "Failed to update automation",
		},
		{
			name:            "permission error stays 403",
			serviceErr:      domain.NewPermissionError(domain.PermissionResourceAutomations, domain.PermissionTypeWrite, "user lacks automations:write"),
			expectedStatus:  http.StatusForbidden,
			expectedMessage: "user lacks automations:write",
		},
		{
			// The permission check sits next to an authenticate step that already wraps,
			// so the handler matches with errors.As rather than a type assertion: a
			// wrapped denial must stay a 403 instead of degrading into a generic 500.
			name:            "wrapped permission error stays 403",
			serviceErr:      fmt.Errorf("failed to authorize automation: %w", domain.NewPermissionError(domain.PermissionResourceAutomations, domain.PermissionTypeWrite, "user lacks automations:write")),
			expectedStatus:  http.StatusForbidden,
			expectedMessage: "user lacks automations:write",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			automationSvc.EXPECT().Update(gomock.Any(), "workspace-123", gomock.Any()).Return(tc.serviceErr)

			body, err := json.Marshal(domain.UpdateAutomationRequest{
				WorkspaceID: "workspace-123",
				Automation:  createTestAutomation("auto-123", "workspace-123"),
			})
			require.NoError(t, err)

			req := httptest.NewRequest(http.MethodPost, "/api/automations.update", bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)

			assert.Equal(t, tc.expectedStatus, w.Code)
			assert.Equal(t, tc.expectedMessage, decodeErrorMessage(t, w))
		})
	}
}

func TestAutomationHandler_Pause(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	t.Run("successful pause", func(t *testing.T) {
		automationSvc.EXPECT().Pause(gomock.Any(), "workspace-123", "auto-123").Return(nil)

		reqBody := domain.PauseAutomationRequest{
			WorkspaceID:  "workspace-123",
			AutomationID: "auto-123",
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.pause", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("not active error", func(t *testing.T) {
		automationSvc.EXPECT().Pause(gomock.Any(), "workspace-123", "auto-123").Return(errors.New("not live"))

		reqBody := domain.PauseAutomationRequest{
			WorkspaceID:  "workspace-123",
			AutomationID: "auto-123",
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.pause", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestAutomationHandler_GetContactNodeExecutions(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	t.Run("successful get contact node executions", func(t *testing.T) {
		contactAutomation := &domain.ContactAutomation{
			ID:           "ca-123",
			AutomationID: "auto-123",
			ContactEmail: "test@example.com",
			Status:       domain.ContactAutomationStatusActive,
		}
		nodeExecutions := []*domain.NodeExecution{
			{
				ID:                  "entry-1",
				ContactAutomationID: "ca-123",
				NodeID:              "node-1",
				NodeType:            domain.NodeTypeTrigger,
				Action:              domain.NodeActionEntered,
			},
		}

		automationSvc.EXPECT().GetContactNodeExecutions(gomock.Any(), "workspace-123", "auto-123", "test@example.com").Return(contactAutomation, nodeExecutions, nil)

		req := httptest.NewRequest(http.MethodGet, "/api/automations.nodeExecutions?workspace_id=workspace-123&automation_id=auto-123&email=test@example.com", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)

		var response struct {
			ContactAutomation *domain.ContactAutomation `json:"contact_automation"`
			NodeExecutions    []*domain.NodeExecution   `json:"node_executions"`
		}
		err := json.NewDecoder(w.Body).Decode(&response)
		require.NoError(t, err)
		assert.NotNil(t, response.ContactAutomation)
		assert.Len(t, response.NodeExecutions, 1)
	})

	t.Run("validation error", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/automations.nodeExecutions?workspace_id=workspace-123&automation_id=auto-123", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("a contact with no journey in the automation is a 404", func(t *testing.T) {
		automationSvc.EXPECT().GetContactNodeExecutions(gomock.Any(), "workspace-123", "auto-123", "nojourney@example.com").
			Return(nil, nil, fmt.Errorf("failed to get contact automation: %w", domain.ErrContactNotInAutomation))

		req := httptest.NewRequest(http.MethodGet, "/api/automations.nodeExecutions?workspace_id=workspace-123&automation_id=auto-123&email=nojourney@example.com", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
		assert.JSONEq(t, `{"error":"The contact has no journey in this automation"}`, w.Body.String())
	})

	t.Run("a failure is still a 500", func(t *testing.T) {
		automationSvc.EXPECT().GetContactNodeExecutions(gomock.Any(), "workspace-123", "auto-123", "notfound@example.com").Return(nil, nil, errors.New("database is down"))

		req := httptest.NewRequest(http.MethodGet, "/api/automations.nodeExecutions?workspace_id=workspace-123&automation_id=auto-123&email=notfound@example.com", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

// A transition that lost a race is the one automation failure the caller can actually do
// something about: reload and retry. A 500 tells them the server is broken, and a 400 tells
// them their request was — neither is true, and neither invites the retry that would work.
func TestAutomationHandler_ConflictMapping(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	conflict := domain.NewAutomationConflictError("auto-123", domain.AutomationStatusLive)
	wrapped := fmt.Errorf("failed to update automation status: %w", conflict)

	testCases := []struct {
		name     string
		endpoint string
		expect   func()
		body     func(t *testing.T) []byte
	}{
		{
			name:     "update",
			endpoint: "/api/automations.update",
			expect: func() {
				automationSvc.EXPECT().Update(gomock.Any(), "workspace-123", gomock.Any()).Return(wrapped)
			},
			body: func(t *testing.T) []byte {
				body, err := json.Marshal(domain.UpdateAutomationRequest{
					WorkspaceID: "workspace-123",
					Automation:  createTestAutomation("auto-123", "workspace-123"),
				})
				require.NoError(t, err)
				return body
			},
		},
		{
			name:     "activate",
			endpoint: "/api/automations.activate",
			expect: func() {
				automationSvc.EXPECT().Activate(gomock.Any(), "workspace-123", "auto-123").Return(wrapped)
			},
			body: func(t *testing.T) []byte {
				body, err := json.Marshal(domain.ActivateAutomationRequest{
					WorkspaceID:  "workspace-123",
					AutomationID: "auto-123",
				})
				require.NoError(t, err)
				return body
			},
		},
		{
			name:     "pause",
			endpoint: "/api/automations.pause",
			expect: func() {
				automationSvc.EXPECT().Pause(gomock.Any(), "workspace-123", "auto-123").Return(wrapped)
			},
			body: func(t *testing.T) []byte {
				body, err := json.Marshal(domain.PauseAutomationRequest{
					WorkspaceID:  "workspace-123",
					AutomationID: "auto-123",
				})
				require.NoError(t, err)
				return body
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tc.expect()

			req := httptest.NewRequest(http.MethodPost, tc.endpoint, bytes.NewReader(tc.body(t)))
			req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)

			assert.Equal(t, http.StatusConflict, w.Code)
			assert.Equal(t, conflict.Error(), decodeErrorMessage(t, w))
		})
	}
}

// An activation, or a change to a live automation, refused because a list it requires is
// deleted: a 400 carrying the message the console shows and the lists by id and name. Not the
// 409 of a lost race, which a retry could fix, and not a 500.
func TestAutomationHandler_DeletedListMapping(t *testing.T) {
	ctrl := gomock.NewController(t)
	automationSvc := mocks.NewMockAutomationService(ctrl)
	secretKey := []byte("test-jwt-secret-key-for-testing-32bytes")
	// A refusal the caller acts on, not a failure of the server: nothing is logged as an error.
	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().WithFields(gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Debug(gomock.Any()).AnyTimes()
	log.EXPECT().Info(gomock.Any()).AnyTimes()
	log.EXPECT().Warn(gomock.Any()).AnyTimes()
	log.EXPECT().Error(gomock.Any()).Times(0)
	mux := http.NewServeMux()
	NewAutomationHandler(automationSvc, func() ([]byte, error) { return secretKey, nil }, log).RegisterRoutes(mux)

	refusal := domain.NewAutomationDeletedListError("auto-123", []domain.ListRef{
		{ID: "news", Name: "Newsletter"},
		{ID: "gone", Missing: true},
	})
	wrapped := fmt.Errorf("failed to update automation status: %w", refusal)

	testCases := []struct {
		name     string
		endpoint string
		expect   func()
		body     func(t *testing.T) []byte
	}{
		{
			name:     "update",
			endpoint: "/api/automations.update",
			expect: func() {
				automationSvc.EXPECT().Update(gomock.Any(), "workspace-123", gomock.Any()).Return(wrapped)
			},
			body: func(t *testing.T) []byte {
				body, err := json.Marshal(domain.UpdateAutomationRequest{
					WorkspaceID: "workspace-123",
					Automation:  createTestAutomation("auto-123", "workspace-123"),
				})
				require.NoError(t, err)
				return body
			},
		},
		{
			name:     "activate",
			endpoint: "/api/automations.activate",
			expect: func() {
				automationSvc.EXPECT().Activate(gomock.Any(), "workspace-123", "auto-123").Return(wrapped)
			},
			body: func(t *testing.T) []byte {
				body, err := json.Marshal(domain.ActivateAutomationRequest{
					WorkspaceID:  "workspace-123",
					AutomationID: "auto-123",
				})
				require.NoError(t, err)
				return body
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tc.expect()

			req := httptest.NewRequest(http.MethodPost, tc.endpoint, bytes.NewReader(tc.body(t)))
			req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)

			assert.Equal(t, http.StatusBadRequest, w.Code)

			var response struct {
				Error string           `json:"error"`
				Lists []domain.ListRef `json:"lists"`
			}
			require.NoError(t, json.NewDecoder(w.Body).Decode(&response))
			assert.Equal(t, refusal.Error(), response.Error)
			assert.Contains(t, response.Error, `the deleted list "Newsletter", and the list "gone", which does not exist`)
			// The list with no row is marked as such.
			assert.Equal(t, refusal.Lists, response.Lists)
		})
	}
}

// An update that failed once it was stored: undone by pausing the automation, or not undone at
// all. The answer is the failure's own, its status and its message, and it says what became of
// the automation, in the message and in fields a client reads without parsing it: told only of
// the failure, the caller would save again and take the success for an automation still live,
// and running what it stores.
func TestAutomationHandler_UpdateFailedOnceStored(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	lists := []domain.ListRef{{ID: "news", Name: "Newsletter"}, {ID: "gone", Missing: true}}
	condition := domain.NewTriggerConditionError("invalid trigger conditions: operator does not exist")
	conditionFailure := fmt.Errorf("failed to update automation trigger: %w", condition)
	serverFailure := fmt.Errorf("failed to update automation trigger: %w", errors.New("lock timeout"))
	undoNotice := "the automation is still live, storing this version but running the previous version's trigger: pause it and activate it again"
	conditionUndoNotice := "the automation is still live, storing this version but running the previous version's trigger: correct its trigger conditions and save it again"

	testCases := []struct {
		name   string
		err    error
		status int
		body   string
	}{
		{
			name:   "a trigger configuration that cannot be installed, paused on lists its previous version cannot use",
			err:    domain.NewAutomationPausedError("auto-123", lists, conditionFailure),
			status: http.StatusBadRequest,
			body: `{
				"error": ` + strconv.Quote(condition.Error()+`; the automation was paused, because its previous version uses the deleted list "Newsletter", and the list "gone", which does not exist`) + `,
				"paused": true,
				"lists": [{"id": "news", "name": "Newsletter"}, {"id": "gone", "name": "", "missing": true}]
			}`,
		},
		{
			name:   "a failure of the server, paused as the previous version could not be put back",
			err:    domain.NewAutomationPausedError("auto-123", nil, serverFailure),
			status: http.StatusInternalServerError,
			body: `{
				"error": "Failed to update automation; the automation was paused, because its previous version could not be put back",
				"paused": true
			}`,
		},
		{
			name:   "a trigger configuration that cannot be installed, not undone",
			err:    domain.NewAutomationUndoFailedError("auto-123", conditionFailure),
			status: http.StatusBadRequest,
			body: `{
				"error": ` + strconv.Quote(condition.Error()+"; "+conditionUndoNotice) + `,
				"running_previous_trigger": true
			}`,
		},
		{
			name:   "a failure of the server, not undone",
			err:    domain.NewAutomationUndoFailedError("auto-123", serverFailure),
			status: http.StatusInternalServerError,
			body: `{
				"error": ` + strconv.Quote("Failed to update automation; "+undoNotice) + `,
				"running_previous_trigger": true
			}`,
		},
		// Undone by putting the previous version back: the failure, and nothing else to say.
		{
			name:   "a failure of the server, undone",
			err:    serverFailure,
			status: http.StatusInternalServerError,
			body:   `{"error": "Failed to update automation"}`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			automationSvc.EXPECT().Update(gomock.Any(), "workspace-123", gomock.Any()).
				Return(fmt.Errorf("failed to update automation: %w", tc.err))

			body, err := json.Marshal(domain.UpdateAutomationRequest{
				WorkspaceID: "workspace-123",
				Automation:  createTestAutomation("auto-123", "workspace-123"),
			})
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, "/api/automations.update", bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)

			assert.Equal(t, tc.status, w.Code)
			assert.JSONEq(t, tc.body, w.Body.String())
		})
	}
}

func TestAutomationHandler_NovuWorkflows(t *testing.T) {
	const path = "/api/automations.novuWorkflows?workspace_id=workspace-123"

	get := func(t *testing.T, mux *http.ServeMux, secretKey []byte, method, url string, authorized bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, url, nil)
		if authorized {
			req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}

	t.Run("the workflows of the bridge", func(t *testing.T) {
		_, automationSvc, mux, secretKey := setupAutomationTest(t)
		automationSvc.EXPECT().ListNovuWorkflows(gomock.Any(), "workspace-123").Return([]domain.NovuWorkflow{
			{ID: "crm-message", Name: "CRM · Message", UsesText: true},
			{ID: "crm-welcome-inapp", Name: "CRM · Welcome", UsesText: false},
		}, nil)

		w := get(t, mux, secretKey, http.MethodGet, path, true)

		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.JSONEq(t, `{"workflows":[
			{"id":"crm-message","name":"CRM · Message","uses_text":true},
			{"id":"crm-welcome-inapp","name":"CRM · Welcome","uses_text":false}
		]}`, w.Body.String())
	})

	t.Run("no workflows is an empty list, not null", func(t *testing.T) {
		_, automationSvc, mux, secretKey := setupAutomationTest(t)
		automationSvc.EXPECT().ListNovuWorkflows(gomock.Any(), "workspace-123").Return(nil, nil)

		w := get(t, mux, secretKey, http.MethodGet, path, true)

		require.Equal(t, http.StatusOK, w.Code)
		assert.JSONEq(t, `{"workflows":[]}`, w.Body.String())
	})

	t.Run("a bridge that cannot answer is a 503 that says why", func(t *testing.T) {
		_, automationSvc, mux, secretKey := setupAutomationTest(t)
		for _, message := range []string{
			"The Novu bridge is not set up on this server: BRG_NOVU_BRIDGE_URL and BRG_NOVU_BRIDGE_SECRET are required",
			"Could not reach the Novu bridge",
		} {
			automationSvc.EXPECT().ListNovuWorkflows(gomock.Any(), "workspace-123").
				Return(nil, fmt.Errorf("list: %w", &domain.NovuBridgeUnavailableError{Message: message}))

			w := get(t, mux, secretKey, http.MethodGet, path, true)

			assert.Equal(t, http.StatusServiceUnavailable, w.Code, message)
			assert.JSONEq(t, fmt.Sprintf(`{"error":%q}`, message), w.Body.String())
		}
	})

	t.Run("service errors: 401, 403, 500", func(t *testing.T) {
		_, automationSvc, mux, secretKey := setupAutomationTest(t)
		cases := []struct {
			err  error
			want int
		}{
			{fmt.Errorf("failed to authenticate user: %w", domain.ErrAPIKeyRevoked), http.StatusUnauthorized},
			{domain.NewPermissionError(domain.PermissionResourceAutomations, domain.PermissionTypeRead, "no"), http.StatusForbidden},
			{errors.New("db down"), http.StatusInternalServerError},
		}
		for _, c := range cases {
			automationSvc.EXPECT().ListNovuWorkflows(gomock.Any(), "workspace-123").Return(nil, c.err)
			w := get(t, mux, secretKey, http.MethodGet, path, true)
			assert.Equal(t, c.want, w.Code, c.err.Error())
			assert.NotContains(t, w.Body.String(), "db down", "the internal error stays in the log")
		}
	})

	t.Run("a non-GET is a 405", func(t *testing.T) {
		_, _, mux, secretKey := setupAutomationTest(t)
		assert.Equal(t, http.StatusMethodNotAllowed, get(t, mux, secretKey, http.MethodPost, path, true).Code)
	})

	t.Run("a request without workspace_id is a 400", func(t *testing.T) {
		_, _, mux, secretKey := setupAutomationTest(t)
		assert.Equal(t, http.StatusBadRequest, get(t, mux, secretKey, http.MethodGet, "/api/automations.novuWorkflows", true).Code)
	})

	t.Run("it needs a signed-in user", func(t *testing.T) {
		_, _, mux, secretKey := setupAutomationTest(t)
		assert.Equal(t, http.StatusUnauthorized, get(t, mux, secretKey, http.MethodGet, path, false).Code)
	})
}
