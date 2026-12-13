package http

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

func sendDecisionMux(t *testing.T, svc domain.SendDecisionService) *http.ServeMux {
	t.Helper()
	log := pkgmocks.NewMockLogger(gomock.NewController(t))
	log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Error(gomock.Any()).AnyTimes()
	handler := NewSendDecisionHandler(svc, func() ([]byte, error) { return senderDomainJWTSecret, nil }, log)
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)
	return mux
}

func TestSendDecisionHandler_Differences(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	svc := mocks.NewMockSendDecisionService(ctrl)

	t.Run("empty: lists and not nulls", func(t *testing.T) {
		svc.EXPECT().Differences(gomock.Any(), "ws-1").Return(&domain.SendDecisionReport{}, nil)
		rr := senderDomainGet(t, sendDecisionMux(t, svc), "/api/sendDecision.differences?workspace_id=ws-1")
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		body := decodeBody(t, rr)
		for _, key := range []string{"hours", "unexplained_examples", "silent_hours", "one_clock"} {
			_, present := body[key]
			assert.True(t, present, key)
		}
	})

	t.Run("with rows", func(t *testing.T) {
		hour := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
		report := domain.BuildSendDecisionReport(hour.Add(-time.Hour), hour.Add(time.Hour),
			[]domain.SendDecisionDifference{{Hour: hour, Moment: 2, OldCode: "night_pause", NewCode: "may_go", Name: domain.SendDiffUnexplained, Count: 2, LastAt: hour, ExampleEntryID: "e-1", ExampleFacts: []byte(`{"limit":1}`)}},
			[]domain.SendDecisionQuestions{{Hour: hour, Moment: 2, Asked: 9, EmailsSent: 0}})
		svc.EXPECT().Differences(gomock.Any(), "ws-1").Return(&report, nil)
		rr := senderDomainGet(t, sendDecisionMux(t, svc), "/api/sendDecision.differences?workspace_id=ws-1")
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		body := decodeBody(t, rr)
		assert.Equal(t, map[string]interface{}{"unexplained": float64(2)}, body["totals_by_name"])
		examples := body["unexplained_examples"].([]interface{})
		require.Len(t, examples, 1)
		assert.Equal(t, "e-1", examples[0].(map[string]interface{})["example_entry_id"])
		assert.Equal(t, map[string]interface{}{"limit": float64(1)}, examples[0].(map[string]interface{})["example_facts"])
	})

	t.Run("a caller with no right is a 403", func(t *testing.T) {
		svc.EXPECT().Differences(gomock.Any(), "ws-1").Return(nil, domain.NewPermissionError(domain.PermissionResourceWorkspace, domain.PermissionTypeRead, "no"))
		rr := senderDomainGet(t, sendDecisionMux(t, svc), "/api/sendDecision.differences?workspace_id=ws-1")
		assert.Equal(t, http.StatusForbidden, rr.Code)
	})

	t.Run("a failed read is a 500 with no detail", func(t *testing.T) {
		svc.EXPECT().Differences(gomock.Any(), "ws-1").Return(nil, errors.New("pq: the table is gone"))
		rr := senderDomainGet(t, sendDecisionMux(t, svc), "/api/sendDecision.differences?workspace_id=ws-1")
		assert.Equal(t, http.StatusInternalServerError, rr.Code)
		assert.NotContains(t, rr.Body.String(), "pq:")
	})

	t.Run("no workspace is a 400, a post is a 405, no token a 401", func(t *testing.T) {
		mux := sendDecisionMux(t, svc)
		assert.Equal(t, http.StatusBadRequest, senderDomainGet(t, mux, "/api/sendDecision.differences").Code)
		assert.Equal(t, http.StatusUnauthorized, func() int {
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/sendDecision.differences?workspace_id=ws-1", nil))
			return rr.Code
		}())
		req := httptest.NewRequest(http.MethodPost, "/api/sendDecision.differences?workspace_id=ws-1", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, senderDomainJWTSecret, "user-1"))
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		assert.Equal(t, http.StatusMethodNotAllowed, rr.Code)
	})
}

func TestSendDecisionRoute_IsARead(t *testing.T) {
	_, excluded := domain.AuditExcludedRoutes["sendDecision.differences"]
	assert.True(t, excluded, "a read is not audited")
}
