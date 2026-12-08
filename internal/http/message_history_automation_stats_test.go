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

func TestMessageHistoryHandler_handleAutomationStats(t *testing.T) {
	t.Run("method not allowed", func(t *testing.T) {
		handler, _, _, mockTracer, _ := setupMessageHistoryHandlerTest(t)

		req := httptest.NewRequest(http.MethodPost, "/api/messages.automationStats?workspace_id=ws123&automation_id=auto123", nil)
		w := httptest.NewRecorder()

		mockSpan := &trace.Span{}
		mockTracer.EXPECT().
			StartSpan(gomock.Any(), "MessageHistoryHandler.handleAutomationStats").
			Return(context.Background(), mockSpan)
		mockTracer.EXPECT().EndSpan(mockSpan, nil)

		handler.handleAutomationStats(w, req)

		assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	})

	t.Run("missing automation_id", func(t *testing.T) {
		handler, _, _, mockTracer, _ := setupMessageHistoryHandlerTest(t)

		req := httptest.NewRequest(http.MethodGet, "/api/messages.automationStats?workspace_id=ws123", nil)
		w := httptest.NewRecorder()

		mockSpan := &trace.Span{}
		mockTracer.EXPECT().
			StartSpan(gomock.Any(), "MessageHistoryHandler.handleAutomationStats").
			Return(context.Background(), mockSpan)
		mockTracer.EXPECT().EndSpan(mockSpan, nil)

		handler.handleAutomationStats(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "automation_id is required")
	})

	t.Run("missing workspace_id", func(t *testing.T) {
		handler, _, _, mockTracer, _ := setupMessageHistoryHandlerTest(t)

		req := httptest.NewRequest(http.MethodGet, "/api/messages.automationStats?automation_id=auto123", nil)
		w := httptest.NewRecorder()

		mockSpan := &trace.Span{}
		mockTracer.EXPECT().
			StartSpan(gomock.Any(), "MessageHistoryHandler.handleAutomationStats").
			Return(context.Background(), mockSpan)
		mockTracer.EXPECT().EndSpan(mockSpan, nil)

		handler.handleAutomationStats(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "workspace_id is required")
	})

	t.Run("invalid from value", func(t *testing.T) {
		handler, _, _, mockTracer, _ := setupMessageHistoryHandlerTest(t)

		req := httptest.NewRequest(http.MethodGet, "/api/messages.automationStats?workspace_id=ws123&automation_id=auto123&from=yesterday", nil)
		w := httptest.NewRecorder()

		mockSpan := &trace.Span{}
		mockTracer.EXPECT().
			StartSpan(gomock.Any(), "MessageHistoryHandler.handleAutomationStats").
			Return(context.Background(), mockSpan)
		mockTracer.EXPECT().EndSpan(mockSpan, nil)

		handler.handleAutomationStats(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "invalid from value")
	})

	t.Run("service error answers 500", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockService := mocks.NewMockMessageHistoryService(ctrl)
		mockAuthService := mocks.NewMockAuthService(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)
		mockTracer := pkgmocks.NewMockTracer(ctrl)

		jwtSecret := []byte("test-jwt-secret-key-for-testing-32bytes")
		handler := NewMessageHistoryHandlerWithTracer(
			mockService,
			mockAuthService,
			func() ([]byte, error) { return jwtSecret, nil },
			mockLogger,
			mockTracer,
		)

		req := httptest.NewRequest(http.MethodGet, "/api/messages.automationStats?workspace_id=ws123&automation_id=auto123", nil)
		w := httptest.NewRecorder()

		mockSpan := &trace.Span{}
		mockTracer.EXPECT().
			StartSpan(gomock.Any(), "MessageHistoryHandler.handleAutomationStats").
			Return(context.Background(), mockSpan)
		mockTracer.EXPECT().EndSpan(mockSpan, nil)

		mockLogger.EXPECT().WithField("error", gomock.Any()).Return(mockLogger)
		mockLogger.EXPECT().Error("Failed to get automation stats").Times(1)

		mockService.EXPECT().
			GetAutomationStats(gomock.Any(), "ws123", "auto123", nil, nil).
			Return(nil, errors.New("boom"))

		handler.handleAutomationStats(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "Failed to get automation stats")
	})

	t.Run("permission error answers 403", func(t *testing.T) {
		handler, mockService, _, mockTracer, _ := setupMessageHistoryHandlerTest(t)

		req := httptest.NewRequest(http.MethodGet, "/api/messages.automationStats?workspace_id=ws123&automation_id=auto123", nil)
		w := httptest.NewRecorder()

		mockSpan := &trace.Span{}
		mockTracer.EXPECT().
			StartSpan(gomock.Any(), "MessageHistoryHandler.handleAutomationStats").
			Return(context.Background(), mockSpan)
		mockTracer.EXPECT().EndSpan(mockSpan, nil)

		mockService.EXPECT().
			GetAutomationStats(gomock.Any(), "ws123", "auto123", nil, nil).
			Return(nil, domain.NewPermissionError(
				domain.PermissionResourceMessageHistory,
				domain.PermissionTypeRead,
				"Insufficient permissions: read access to message history required",
			))

		handler.handleAutomationStats(w, req)

		assert.Equal(t, http.StatusForbidden, w.Code)
	})

	t.Run("success returns totals, steps and parsed range", func(t *testing.T) {
		handler, mockService, _, mockTracer, _ := setupMessageHistoryHandlerTest(t)

		from := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
		to := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)

		req := httptest.NewRequest(http.MethodGet,
			"/api/messages.automationStats?workspace_id=ws123&automation_id=auto123&from=2026-03-01T00:00:00Z&to=2026-04-01T00:00:00Z", nil)
		w := httptest.NewRecorder()

		mockSpan := &trace.Span{}
		mockTracer.EXPECT().
			StartSpan(gomock.Any(), "MessageHistoryHandler.handleAutomationStats").
			Return(context.Background(), mockSpan)
		mockTracer.EXPECT().EndSpan(mockSpan, nil)

		result := &domain.AutomationStatsResult{
			Totals: domain.MessageHistoryStatusSum{TotalSent: 180, TotalOpened: 70, TotalOpensTracked: 160},
			Steps: []domain.AutomationStepStats{
				{
					TemplateID:      "tpl-welcome",
					TemplateName:    "Welcome email",
					TemplateSubject: "Welcome aboard",
					Stats:           domain.MessageHistoryStatusSum{TotalSent: 100, TotalOpened: 50, TotalOpensTracked: 95},
				},
				{
					TemplateID: "tpl-day3",
					Stats:      domain.MessageHistoryStatusSum{TotalSent: 80, TotalOpened: 20, TotalOpensTracked: 65},
				},
			},
		}
		mockService.EXPECT().
			GetAutomationStats(gomock.Any(), "ws123", "auto123", &from, &to).
			Return(result, nil)

		handler.handleAutomationStats(w, req)

		require.Equal(t, http.StatusOK, w.Code)

		var response map[string]interface{}
		err := json.NewDecoder(w.Body).Decode(&response)
		require.NoError(t, err)
		assert.Equal(t, "auto123", response["automation_id"])

		stats, ok := response["stats"].(map[string]interface{})
		require.True(t, ok, "stats should be an object")
		assert.Equal(t, float64(180), stats["total_sent"])
		assert.Equal(t, float64(160), stats["total_opens_tracked"])

		steps, ok := response["steps"].([]interface{})
		require.True(t, ok, "steps should be a list")
		require.Len(t, steps, 2)

		first, ok := steps[0].(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, "tpl-welcome", first["template_id"])
		assert.Equal(t, "Welcome email", first["template_name"])
		assert.Equal(t, "Welcome aboard", first["template_subject"])
		firstStats, ok := first["stats"].(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, float64(100), firstStats["total_sent"])

		second, ok := steps[1].(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, "tpl-day3", second["template_id"])
		_, hasName := second["template_name"]
		assert.False(t, hasName, "empty template_name must be omitted")
	})
}

func TestMessageHistoryHandler_handleAutomationLinkStats(t *testing.T) {
	t.Run("missing automation_id", func(t *testing.T) {
		handler, _, _, mockTracer, _ := setupMessageHistoryHandlerTest(t)

		req := httptest.NewRequest(http.MethodGet, "/api/messages.automationLinkStats?workspace_id=ws123", nil)
		w := httptest.NewRecorder()

		mockSpan := &trace.Span{}
		mockTracer.EXPECT().
			StartSpan(gomock.Any(), "MessageHistoryHandler.handleAutomationLinkStats").
			Return(context.Background(), mockSpan)
		mockTracer.EXPECT().EndSpan(mockSpan, nil)

		handler.handleAutomationLinkStats(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "automation_id is required")
	})

	t.Run("invalid to value", func(t *testing.T) {
		handler, _, _, mockTracer, _ := setupMessageHistoryHandlerTest(t)

		req := httptest.NewRequest(http.MethodGet, "/api/messages.automationLinkStats?workspace_id=ws123&automation_id=auto123&to=soon", nil)
		w := httptest.NewRecorder()

		mockSpan := &trace.Span{}
		mockTracer.EXPECT().
			StartSpan(gomock.Any(), "MessageHistoryHandler.handleAutomationLinkStats").
			Return(context.Background(), mockSpan)
		mockTracer.EXPECT().EndSpan(mockSpan, nil)

		handler.handleAutomationLinkStats(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "invalid to value")
	})

	t.Run("inverted range answers 400 without reaching the service", func(t *testing.T) {
		handler, _, _, mockTracer, _ := setupMessageHistoryHandlerTest(t)

		req := httptest.NewRequest(http.MethodGet,
			"/api/messages.automationLinkStats?workspace_id=ws123&automation_id=auto123&from=2026-04-01T00:00:00Z&to=2026-03-01T00:00:00Z", nil)
		w := httptest.NewRecorder()

		mockSpan := &trace.Span{}
		mockTracer.EXPECT().
			StartSpan(gomock.Any(), "MessageHistoryHandler.handleAutomationLinkStats").
			Return(context.Background(), mockSpan)
		mockTracer.EXPECT().EndSpan(mockSpan, nil)

		handler.handleAutomationLinkStats(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "from must not be after to")
	})

	t.Run("success passes template and range to the service", func(t *testing.T) {
		handler, mockService, _, mockTracer, _ := setupMessageHistoryHandlerTest(t)

		from := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
		to := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)

		req := httptest.NewRequest(http.MethodGet,
			"/api/messages.automationLinkStats?workspace_id=ws123&automation_id=auto123&template_id=tpl-welcome&from=2026-03-01T00:00:00Z&to=2026-04-01T00:00:00Z", nil)
		w := httptest.NewRecorder()

		mockSpan := &trace.Span{}
		mockTracer.EXPECT().
			StartSpan(gomock.Any(), "MessageHistoryHandler.handleAutomationLinkStats").
			Return(context.Background(), mockSpan)
		mockTracer.EXPECT().EndSpan(mockSpan, nil)

		linkStats := []domain.LinkClickStats{
			{URL: "https://example.com/promo", TotalClicks: 9, UniqueClicks: 6},
		}
		mockService.EXPECT().
			GetAutomationLinkStats(gomock.Any(), "ws123", "auto123", "tpl-welcome", &from, &to).
			Return(linkStats, nil)

		handler.handleAutomationLinkStats(w, req)

		require.Equal(t, http.StatusOK, w.Code)

		var response map[string]interface{}
		err := json.NewDecoder(w.Body).Decode(&response)
		require.NoError(t, err)

		statsList, ok := response["link_stats"].([]interface{})
		require.True(t, ok, "link_stats should be a list")
		require.Len(t, statsList, 1)
		first, ok := statsList[0].(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, "https://example.com/promo", first["url"])
		assert.Equal(t, float64(9), first["total_clicks"])
		assert.Equal(t, float64(6), first["unique_clicks"])
	})
}
