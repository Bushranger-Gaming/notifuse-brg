package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

func TestAutomationHandler_EnrolMissed(t *testing.T) {
	_, svc, mux, secretKey := setupAutomationTest(t)

	post := func(t *testing.T, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/automations.enrolMissed", bytes.NewReader([]byte(body)))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	const start = `{"workspace_id":"ws","automation_id":"auto-1","joined_after":"2026-12-01T00:00:00Z"`

	t.Run("answers the counts and the run", func(t *testing.T) {
		svc.EXPECT().EnrolMissed(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ interface{}, req *domain.EnrolMissedRequest) (*domain.EnrolMissedResult, error) {
				assert.Equal(t, domain.EnrolMissedActionStart, req.Action, "start is the default")
				assert.Equal(t, domain.DefaultEnrolMissedPerHour, req.PerHour, "and 250 an hour")
				assert.True(t, req.Preview)
				return &domain.EnrolMissedResult{Preview: true, Counts: &domain.EnrolMissedCounts{WouldEnter: 3}}, nil
			})
		w := post(t, start+`,"preview":true}`)
		require.Equal(t, http.StatusOK, w.Code)
		var got domain.EnrolMissedResult
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
		assert.Equal(t, int64(3), got.Counts.WouldEnter)
	})

	t.Run("validation", func(t *testing.T) {
		for name, body := range map[string]string{
			"no workspace":      `{"automation_id":"a","joined_after":"2026-12-01T00:00:00Z"}`,
			"no automation":     `{"workspace_id":"ws","joined_after":"2026-12-01T00:00:00Z"}`,
			"no joined_after":   `{"workspace_id":"ws","automation_id":"a"}`,
			"per hour too high": start + `,"per_hour":99999}`,
			"negative per hour": start + `,"per_hour":-1}`,
			"unknown action":    `{"workspace_id":"ws","automation_id":"a","action":"explode"}`,
			"not json":          `nope`,
		} {
			assert.Equal(t, http.StatusBadRequest, post(t, body).Code, name)
		}
		// Steering needs no cut-off.
		svc.EXPECT().EnrolMissed(gomock.Any(), gomock.Any()).Return(&domain.EnrolMissedResult{}, nil)
		assert.Equal(t, http.StatusOK, post(t, `{"workspace_id":"ws","automation_id":"a","action":"pause"}`).Code)
	})

	t.Run("error mapping", func(t *testing.T) {
		for name, tc := range map[string]struct {
			err  error
			want int
		}{
			"refused":         {&domain.EnrolMissedRefusedError{Message: "must be live"}, http.StatusBadRequest},
			"wrapped refusal": {fmt.Errorf("x: %w", &domain.EnrolMissedRefusedError{Message: "must be live"}), http.StatusBadRequest},
			"trigger":         {domain.NewTriggerConditionError("bad condition"), http.StatusBadRequest},
			"already running": {&domain.EnrolMissedRunningError{TaskID: "t-1"}, http.StatusConflict},
			"anything else":   {errors.New("boom"), http.StatusInternalServerError},
		} {
			svc.EXPECT().EnrolMissed(gomock.Any(), gomock.Any()).Return(nil, tc.err)
			w := post(t, start+`}`)
			assert.Equal(t, tc.want, w.Code, name)
			if tc.want == http.StatusConflict {
				assert.Contains(t, w.Body.String(), `"task_id":"t-1"`)
			}
			if tc.want == http.StatusInternalServerError {
				assert.NotContains(t, w.Body.String(), "boom", "the cause stays in the log")
			}
		}
	})

	t.Run("only POST", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/automations.enrolMissed", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	})

	t.Run("needs a session", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/automations.enrolMissed", bytes.NewReader([]byte(start+`}`)))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})
}
