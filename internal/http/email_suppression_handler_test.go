package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupEmailSuppressionHandlerTest(t *testing.T) (*mocks.MockEmailSuppressionService, *EmailSuppressionHandler) {
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	service := mocks.NewMockEmailSuppressionService(ctrl)
	logger := pkgmocks.NewMockLogger(ctrl)
	logger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(logger).AnyTimes()
	logger.EXPECT().Error(gomock.Any()).AnyTimes()
	secret := []byte("test-jwt-secret-key-for-testing-32bytes")
	return service, NewEmailSuppressionHandler(service, func() ([]byte, error) { return secret, nil }, logger)
}

func TestEmailSuppressionHandler_RegistersTheLiftRoute(t *testing.T) {
	_, handler := setupEmailSuppressionHandlerTest(t)
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)

	h, pattern := mux.Handler(&http.Request{URL: &url.URL{Path: "/api/emailSuppressions.lift"}})
	assert.NotNil(t, h)
	assert.Equal(t, "/api/emailSuppressions.lift", pattern)
}

func TestEmailSuppressionHandler_Lift(t *testing.T) {
	liftedAt := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)

	t.Run("lifts and answers with the audit row", func(t *testing.T) {
		service, handler := setupEmailSuppressionHandlerTest(t)
		service.EXPECT().Lift(gomock.Any(), "ws1", "gone@example.com", "player fixed their mailbox", "").Return(&domain.EmailSuppressionLift{
			ID: "lift-1", Email: "gone@example.com", PriorCause: "bounced", PriorSource: "bounce_sync",
			Reason: "player fixed their mailbox", LiftedBy: "tony@example.com", LiftedAt: liftedAt,
		}, nil)

		rr := postJSON(t, handler.handleLift, "/api/emailSuppressions.lift",
			`{"workspace_id":"ws1","email":" Gone@Example.com ","reason":" player fixed their mailbox "}`)

		require.Equal(t, http.StatusOK, rr.Code)
		var got struct {
			Success bool                        `json:"success"`
			Lift    domain.EmailSuppressionLift `json:"lift"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &got))
		assert.True(t, got.Success)
		assert.Equal(t, "lift-1", got.Lift.ID)
		assert.Equal(t, "bounced", got.Lift.PriorCause)
		assert.Equal(t, "tony@example.com", got.Lift.LiftedBy)
	})

	t.Run("an address with no suppression is a 404", func(t *testing.T) {
		service, handler := setupEmailSuppressionHandlerTest(t)
		service.EXPECT().Lift(gomock.Any(), "ws1", "fine@example.com", "why", "").Return(nil, domain.ErrEmailSuppressionNotFound)

		rr := postJSON(t, handler.handleLift, "/api/emailSuppressions.lift", `{"workspace_id":"ws1","email":"fine@example.com","reason":"why"}`)

		assert.Equal(t, http.StatusNotFound, rr.Code)
	})

	t.Run("the source in the request reaches the service", func(t *testing.T) {
		service, handler := setupEmailSuppressionHandlerTest(t)
		service.EXPECT().Lift(gomock.Any(), "ws1", "a@example.com", "why", "manual-owner").Return(&domain.EmailSuppressionLift{ID: "lift-2"}, nil)

		rr := postJSON(t, handler.handleLift, "/api/emailSuppressions.lift", `{"workspace_id":"ws1","email":"a@example.com","reason":"why","source":"manual-owner"}`)

		assert.Equal(t, http.StatusOK, rr.Code)
	})

	t.Run("a block set by hand, or another source than the block's, is a 409 that carries the stored source", func(t *testing.T) {
		for _, wrong := range []*domain.EmailSuppressionSourceError{
			{Source: "manual-owner", ByHand: true},
			{Source: "bounce_sync", ByHand: false},
		} {
			service, handler := setupEmailSuppressionHandlerTest(t)
			service.EXPECT().Lift(gomock.Any(), "ws1", "a@example.com", "why", "").Return(nil, wrong)

			rr := postJSON(t, handler.handleLift, "/api/emailSuppressions.lift", `{"workspace_id":"ws1","email":"a@example.com","reason":"why"}`)

			assert.Equal(t, http.StatusConflict, rr.Code)
			var body map[string]interface{}
			require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
			assert.Equal(t, wrong.Error(), body["error"])
			assert.Equal(t, wrong.Source, body["source"])
			assert.Equal(t, wrong.ByHand, body["by_hand"])
		}
	})

	t.Run("a missing permission is a 403", func(t *testing.T) {
		service, handler := setupEmailSuppressionHandlerTest(t)
		service.EXPECT().Lift(gomock.Any(), "ws1", "a@example.com", "why", "").
			Return(nil, domain.NewPermissionError(domain.PermissionResourceLists, domain.PermissionTypeWrite, "no"))

		rr := postJSON(t, handler.handleLift, "/api/emailSuppressions.lift", `{"workspace_id":"ws1","email":"a@example.com","reason":"why"}`)

		assert.Equal(t, http.StatusForbidden, rr.Code)
	})

	t.Run("a service failure is a 500 that names nothing", func(t *testing.T) {
		service, handler := setupEmailSuppressionHandlerTest(t)
		service.EXPECT().Lift(gomock.Any(), "ws1", "a@example.com", "why", "").Return(nil, errors.New("deadlock on a@example.com"))

		rr := postJSON(t, handler.handleLift, "/api/emailSuppressions.lift", `{"workspace_id":"ws1","email":"a@example.com","reason":"why"}`)

		assert.Equal(t, http.StatusInternalServerError, rr.Code)
		assert.NotContains(t, rr.Body.String(), "a@example.com")
	})

	t.Run("a request without a reason, an address or a workspace is a 400 and lifts nothing", func(t *testing.T) {
		for name, body := range map[string]string{
			"no reason":    `{"workspace_id":"ws1","email":"a@example.com"}`,
			"blank reason": `{"workspace_id":"ws1","email":"a@example.com","reason":"  "}`,
			"no email":     `{"workspace_id":"ws1","reason":"why"}`,
			"no workspace": `{"email":"a@example.com","reason":"why"}`,
			"not json":     `{`,
		} {
			t.Run(name, func(t *testing.T) {
				_, handler := setupEmailSuppressionHandlerTest(t)
				rr := postJSON(t, handler.handleLift, "/api/emailSuppressions.lift", body)
				assert.Equal(t, http.StatusBadRequest, rr.Code)
			})
		}
	})

	t.Run("only POST", func(t *testing.T) {
		_, handler := setupEmailSuppressionHandlerTest(t)
		req, _ := http.NewRequest(http.MethodGet, "/api/emailSuppressions.lift", nil)
		rr := httptest.NewRecorder()
		handler.handleLift(rr, req)
		assert.Equal(t, http.StatusMethodNotAllowed, rr.Code)
	})
}
