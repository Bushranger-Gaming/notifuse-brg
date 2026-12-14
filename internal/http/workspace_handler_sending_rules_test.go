package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

func TestWorkspaceHandler_GetSendingRules(t *testing.T) {
	get := func(target string) *http.Request {
		return httptest.NewRequest(http.MethodGet, target, nil)
	}

	t.Run("only GET", func(t *testing.T) {
		handler, _, _, _, _ := setupTest(t)
		rec := httptest.NewRecorder()
		handler.handleGetSendingRules(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces.getSendingRules?workspace_id=ws1", nil))
		assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	})

	t.Run("a workspace id is required", func(t *testing.T) {
		handler, _, _, _, _ := setupTest(t)
		rec := httptest.NewRecorder()
		handler.handleGetSendingRules(rec, get("/api/workspaces.getSendingRules"))
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "workspace_id is required")
	})

	t.Run("answers the rules in force and the defaults", func(t *testing.T) {
		handler, workspaceSvc, _, _, _ := setupTest(t)
		inForce := domain.DefaultSendingRules()
		inForce.BounceAlert.RatePct = 7
		workspaceSvc.EXPECT().GetSendingRules(gomock.Any(), "ws1").Return(&inForce, nil)

		rec := httptest.NewRecorder()
		handler.handleGetSendingRules(rec, get("/api/workspaces.getSendingRules?workspace_id=ws1"))

		require.Equal(t, http.StatusOK, rec.Code)
		var body struct {
			SendingRules domain.SendingRules `json:"sending_rules"`
			Defaults     domain.SendingRules `json:"defaults"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, 7.0, body.SendingRules.BounceAlert.RatePct)
		assert.Equal(t, domain.DefaultSendingRules(), body.Defaults)

		var raw map[string]map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &raw))
		assert.Equal(t, 0.3, raw["defaults"]["deliverability_thresholds"].(map[string]any)["complaint_red_pct"])
	})

	t.Run("refusals keep their status", func(t *testing.T) {
		cases := []struct {
			name   string
			err    error
			status int
		}{
			{"no read access", domain.NewPermissionError(domain.PermissionResourceWorkspace, domain.PermissionTypeRead, "no"), http.StatusForbidden},
			{"not a member", domain.ErrUserNotInWorkspace, http.StatusForbidden},
			{"no such workspace", &domain.ErrWorkspaceNotFound{WorkspaceID: "ws1"}, http.StatusNotFound},
			{"a failure", errors.New("db"), http.StatusInternalServerError},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				handler, workspaceSvc, _, _, _ := setupTest(t)
				workspaceSvc.EXPECT().GetSendingRules(gomock.Any(), "ws1").Return(nil, tc.err)
				rec := httptest.NewRecorder()
				handler.handleGetSendingRules(rec, get("/api/workspaces.getSendingRules?workspace_id=ws1"))
				assert.Equal(t, tc.status, rec.Code)
			})
		}
	})

	t.Run("the route needs a signed-in caller, an API key's token included, and stays open in demo mode", func(t *testing.T) {
		_, workspaceSvc, mux, secretKey, _ := setupTest(t)

		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, get("/api/workspaces.getSendingRules?workspace_id=ws1"))
		assert.Equal(t, http.StatusUnauthorized, rec.Code, "no token, no rules")

		inForce := domain.DefaultSendingRules()
		workspaceSvc.EXPECT().GetSendingRules(gomock.Any(), "ws1").Return(&inForce, nil)
		req := get("/api/workspaces.getSendingRules?workspace_id=ws1")
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)

		_, demoService, demoMux, demoSecret, _ := setupDemoTest(t)
		demoService.EXPECT().GetSendingRules(gomock.Any(), "ws1").Return(&inForce, nil)
		req = get("/api/workspaces.getSendingRules?workspace_id=ws1")
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, demoSecret, "test-user"))
		rec = httptest.NewRecorder()
		demoMux.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code, "reads stay open on the demo instance")
	})
}

func TestWorkspaceHandler_UpdateSendingRules(t *testing.T) {
	post := func(body string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/api/workspaces.updateSendingRules", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		return req
	}

	t.Run("only POST", func(t *testing.T) {
		handler, _, _, _, _ := setupTest(t)
		rec := httptest.NewRecorder()
		handler.handleUpdateSendingRules(rec, httptest.NewRequest(http.MethodGet, "/api/workspaces.updateSendingRules", nil))
		assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	})

	t.Run("a body that is not JSON, a missing workspace and missing rules are 400s", func(t *testing.T) {
		handler, _, _, _, _ := setupTest(t)
		for _, body := range []string{`{`, `{"sending_rules": {}}`, `{"workspace_id": "ws1"}`} {
			rec := httptest.NewRecorder()
			handler.handleUpdateSendingRules(rec, post(body))
			assert.Equal(t, http.StatusBadRequest, rec.Code, body)
		}
	})

	t.Run("rules that cannot work are a 400 that names the number", func(t *testing.T) {
		handler, _, _, _, _ := setupTest(t)
		rec := httptest.NewRecorder()
		handler.handleUpdateSendingRules(rec, post(`{"workspace_id": "ws1", "sending_rules": {
			"deliverability_thresholds": {"hard_bounce_amber_pct": 6, "hard_bounce_red_pct": 5}}}`))

		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "hard_bounce_red_pct must be greater than hard_bounce_amber_pct")
	})

	t.Run("rules that were saved and whose switches could not be read back are a 200 that says so, with no switch in it", func(t *testing.T) {
		handler, workspaceSvc, _, _, _ := setupTest(t)
		saved := domain.DefaultSendingRules()
		saved.BounceStopScope = "all"
		saved.MarketingPause, saved.DecisionShadow = nil, ""
		workspaceSvc.EXPECT().UpdateSendingRules(gomock.Any(), "ws1", gomock.Any()).
			Return(&saved, &domain.ErrSendingRulesNotReadBack{Err: errors.New("the database is away")})
		rec := httptest.NewRecorder()
		handler.handleUpdateSendingRules(rec, post(`{"workspace_id": "ws1", "sending_rules": {"bounce_stop_scope": "all"}}`))
		require.Equal(t, http.StatusOK, rec.Code)
		var answer map[string]interface{}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer))
		assert.Equal(t, "success", answer["status"])
		assert.Equal(t, false, answer["read_back"])
		assert.Contains(t, answer["message"], "are saved")
		assert.Contains(t, answer["message"], "reload")
		rules, ok := answer["sending_rules"].(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, "all", rules["bounce_stop_scope"], "the rules that were saved are in the answer")
		assert.NotContains(t, rules, "decision_shadow", "no value for the switches that could not be read")
		assert.NotContains(t, rules, "marketing_pause")
		assert.NotContains(t, rec.Body.String(), "the database is away", "no detail of the fault goes to the caller")
	})

	t.Run("a save that was read back says so, and carries the switches as stored", func(t *testing.T) {
		handler, workspaceSvc, _, _, _ := setupTest(t)
		stored := domain.DefaultSendingRules()
		stored.DecisionShadow = domain.DecisionShadowOn
		workspaceSvc.EXPECT().UpdateSendingRules(gomock.Any(), "ws1", gomock.Any()).Return(&stored, nil)
		rec := httptest.NewRecorder()
		handler.handleUpdateSendingRules(rec, post(`{"workspace_id": "ws1", "sending_rules": {"bounce_stop_scope": "all"}}`))
		require.Equal(t, http.StatusOK, rec.Code)
		var answer map[string]interface{}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer))
		assert.NotContains(t, answer, "read_back", "the answer of an ordinary save is what it was")
		assert.Equal(t, "on", answer["sending_rules"].(map[string]interface{})["decision_shadow"])
	})

	t.Run("where the 5% stop applies is listed or all: a good one reaches the service, a bad one is a 400", func(t *testing.T) {
		handler, workspaceSvc, _, _, _ := setupTest(t)
		workspaceSvc.EXPECT().UpdateSendingRules(gomock.Any(), "ws1", gomock.Any()).DoAndReturn(
			func(_ interface{}, _ string, rules *domain.SendingRules) (*domain.SendingRules, error) {
				assert.Equal(t, "all", rules.BounceStopScope)
				return rules, nil
			})
		rec := httptest.NewRecorder()
		handler.handleUpdateSendingRules(rec, post(`{"workspace_id": "ws1", "sending_rules": {"bounce_stop_scope": "all"}}`))
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), `"bounce_stop_scope":"all"`)

		for _, bad := range []string{"everyone", "ALL", ""} {
			rec := httptest.NewRecorder()
			handler.handleUpdateSendingRules(rec, post(`{"workspace_id": "ws1", "sending_rules": {"bounce_stop_scope": "`+bad+`"}}`))
			assert.Equal(t, http.StatusBadRequest, rec.Code, bad)
			assert.Contains(t, rec.Body.String(), "bounce_stop_scope", bad)
		}
	})

	t.Run("the sending day's reset is HH:MM in UTC: a good one reaches the service, a bad one is a 400", func(t *testing.T) {
		handler, workspaceSvc, _, _, _ := setupTest(t)
		workspaceSvc.EXPECT().UpdateSendingRules(gomock.Any(), "ws1", gomock.Any()).DoAndReturn(
			func(_ interface{}, _ string, rules *domain.SendingRules) (*domain.SendingRules, error) {
				assert.Equal(t, "06:30", rules.SendingDayResetUTC)
				return rules, nil
			})
		rec := httptest.NewRecorder()
		handler.handleUpdateSendingRules(rec, post(`{"workspace_id": "ws1", "sending_rules": {"sending_day_reset_utc": "06:30"}}`))
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), `"sending_day_reset_utc":"06:30"`)

		for _, bad := range []string{"24:00", "6:30", "midnight", "06:30:00"} {
			rec := httptest.NewRecorder()
			handler.handleUpdateSendingRules(rec, post(`{"workspace_id": "ws1", "sending_rules": {"sending_day_reset_utc": "`+bad+`"}}`))
			assert.Equal(t, http.StatusBadRequest, rec.Code, bad)
			assert.Contains(t, rec.Body.String(), "sending_day_reset_utc", bad)
		}

		// Left out, it is the default: 22:00.
		workspaceSvc.EXPECT().UpdateSendingRules(gomock.Any(), "ws1", gomock.Any()).DoAndReturn(
			func(_ interface{}, _ string, rules *domain.SendingRules) (*domain.SendingRules, error) {
				assert.Equal(t, "22:00", rules.SendingDayResetUTC)
				return rules, nil
			})
		rec = httptest.NewRecorder()
		handler.handleUpdateSendingRules(rec, post(`{"workspace_id": "ws1", "sending_rules": {}}`))
		assert.Equal(t, http.StatusOK, rec.Code)
	})

	t.Run("hands the service the document, and what it left out is kept as stored", func(t *testing.T) {
		handler, workspaceSvc, _, _, _ := setupTest(t)
		workspaceSvc.EXPECT().UpdateSendingRules(gomock.Any(), "ws1", gomock.Any()).DoAndReturn(
			func(_ interface{}, _ string, rules *domain.SendingRules) (*domain.SendingRules, error) {
				expected := domain.DefaultSendingRules()
				expected.SoftBounceRule.Count = 7
				rules.PreserveOmitted(domain.DefaultSendingRules()) // the service fills in what is stored
				assert.Equal(t, expected, *rules)
				return rules, nil
			})

		rec := httptest.NewRecorder()
		handler.handleUpdateSendingRules(rec, post(`{"workspace_id": "ws1", "sending_rules": {"soft_bounce_rule": {"count": 7}}}`))

		require.Equal(t, http.StatusOK, rec.Code)
		var body struct {
			Status       string              `json:"status"`
			SendingRules domain.SendingRules `json:"sending_rules"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, "success", body.Status)
		assert.Equal(t, 7, body.SendingRules.SoftBounceRule.Count)
	})

	t.Run("a change of the reset while the last one is taking over is a 400 that says so", func(t *testing.T) {
		handler, workspaceSvc, _, _, _ := setupTest(t)
		workspaceSvc.EXPECT().UpdateSendingRules(gomock.Any(), "ws1", gomock.Any()).
			Return(nil, domain.NewValidationError("sending_day_reset_utc: the last change of the reset is still taking over"))
		rec := httptest.NewRecorder()
		handler.handleUpdateSendingRules(rec, post(`{"workspace_id": "ws1", "sending_rules": {"sending_day_reset_utc": "12:00"}}`))
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "still taking over")
	})

	t.Run("a non-owner is a 403 and a failure a 500", func(t *testing.T) {
		handler, workspaceSvc, _, _, _ := setupTest(t)
		workspaceSvc.EXPECT().UpdateSendingRules(gomock.Any(), "ws1", gomock.Any()).
			Return(nil, &domain.ErrUnauthorized{Message: "Only workspace owners can change the sending rules"})
		rec := httptest.NewRecorder()
		handler.handleUpdateSendingRules(rec, post(`{"workspace_id": "ws1", "sending_rules": {}}`))
		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.Contains(t, rec.Body.String(), "Only workspace owners")

		workspaceSvc.EXPECT().UpdateSendingRules(gomock.Any(), "ws1", gomock.Any()).Return(nil, errors.New("db"))
		rec = httptest.NewRecorder()
		handler.handleUpdateSendingRules(rec, post(`{"workspace_id": "ws1", "sending_rules": {}}`))
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.NotContains(t, rec.Body.String(), "db", "an internal error is not shown to the caller")
	})

	t.Run("a stale credential is a 400 that says so", func(t *testing.T) {
		handler, workspaceSvc, _, _, _ := setupTest(t)
		workspaceSvc.EXPECT().UpdateSendingRules(gomock.Any(), "ws1", gomock.Any()).Return(nil, domain.ErrStaleCredential)
		rec := httptest.NewRecorder()
		handler.handleUpdateSendingRules(rec, post(`{"workspace_id": "ws1", "sending_rules": {}}`))
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("the route is closed in demo mode, and refuses a caller with no token", func(t *testing.T) {
		_, _, mux, _, _ := setupTest(t)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, post(`{"workspace_id": "ws1", "sending_rules": {}}`))
		assert.Equal(t, http.StatusUnauthorized, rec.Code)

		_, _, demoMux, secretKey, _ := setupDemoTest(t)
		req := post(`{"workspace_id": "ws1", "sending_rules": {}}`)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))
		rec = httptest.NewRecorder()
		demoMux.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), demoRestrictedError)
	})
}

func TestWorkspaceHandler_ApplyDefaultThrottle(t *testing.T) {
	post := func(body string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/api/workspaces.applyDefaultThrottle", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		return req
	}

	t.Run("only POST", func(t *testing.T) {
		handler, _, _, _, _ := setupTest(t)
		rec := httptest.NewRecorder()
		handler.handleApplyDefaultThrottle(rec, httptest.NewRequest(http.MethodGet, "/api/workspaces.applyDefaultThrottle", nil))
		assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	})

	t.Run("a body that is not JSON and a missing workspace are 400s", func(t *testing.T) {
		handler, _, _, _, _ := setupTest(t)
		for _, body := range []string{`{`, `{}`} {
			rec := httptest.NewRecorder()
			handler.handleApplyDefaultThrottle(rec, post(body))
			assert.Equal(t, http.StatusBadRequest, rec.Code, body)
		}
	})

	t.Run("answers how many integrations it changed", func(t *testing.T) {
		handler, workspaceSvc, _, _, _ := setupTest(t)
		workspaceSvc.EXPECT().ApplyDefaultThrottle(gomock.Any(), "ws1").Return(
			&domain.ApplyDefaultThrottleResult{EmailIntegrations: 3, Updated: 2, IntegrationIDs: []string{"a", "b"}}, nil)

		rec := httptest.NewRecorder()
		handler.handleApplyDefaultThrottle(rec, post(`{"workspace_id": "ws1"}`))

		require.Equal(t, http.StatusOK, rec.Code)
		assert.JSONEq(t, `{"status": "success", "email_integrations": 3, "updated": 2, "integration_ids": ["a", "b"]}`, rec.Body.String())
	})

	t.Run("none changed is an empty list, not null", func(t *testing.T) {
		handler, workspaceSvc, _, _, _ := setupTest(t)
		workspaceSvc.EXPECT().ApplyDefaultThrottle(gomock.Any(), "ws1").Return(
			&domain.ApplyDefaultThrottleResult{IntegrationIDs: []string{}}, nil)

		rec := httptest.NewRecorder()
		handler.handleApplyDefaultThrottle(rec, post(`{"workspace_id": "ws1"}`))

		assert.JSONEq(t, `{"status": "success", "email_integrations": 0, "updated": 0, "integration_ids": []}`, rec.Body.String())
	})

	t.Run("a non-owner is a 403, a missing workspace a 404 and a failure a 500", func(t *testing.T) {
		handler, workspaceSvc, _, _, _ := setupTest(t)
		cases := []struct {
			err    error
			status int
		}{
			{&domain.ErrUnauthorized{Message: "Only workspace owners can apply the default throttle to the email integrations"}, http.StatusForbidden},
			{&domain.ErrWorkspaceNotFound{WorkspaceID: "ws1"}, http.StatusNotFound},
			{errors.New("db"), http.StatusInternalServerError},
		}
		for _, tc := range cases {
			workspaceSvc.EXPECT().ApplyDefaultThrottle(gomock.Any(), "ws1").Return(nil, tc.err)
			rec := httptest.NewRecorder()
			handler.handleApplyDefaultThrottle(rec, post(`{"workspace_id": "ws1"}`))
			assert.Equal(t, tc.status, rec.Code, tc.err.Error())
		}
	})

	t.Run("the route is closed in demo mode, and refuses a caller with no token", func(t *testing.T) {
		_, _, mux, _, _ := setupTest(t)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, post(`{"workspace_id": "ws1"}`))
		assert.Equal(t, http.StatusUnauthorized, rec.Code)

		_, _, demoMux, secretKey, _ := setupDemoTest(t)
		req := post(`{"workspace_id": "ws1"}`)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))
		rec = httptest.NewRecorder()
		demoMux.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), demoRestrictedError)
	})
}

func TestAuditCatalogue_ClassifiesTheSendingRulesRoutes(t *testing.T) {
	for _, route := range []string{"workspaces.updateSendingRules", "workspaces.applyDefaultThrottle"} {
		spec, audited := domain.AuditedActions[route]
		require.True(t, audited, "%s changes configuration and must be audited", route)
		assert.Equal(t, domain.AuditTargetWorkspace, spec.TargetType, route)
		assert.Equal(t, "workspace_id", spec.TargetKey, route)
	}
	_, excluded := domain.AuditExcludedRoutes["workspaces.getSendingRules"]
	assert.True(t, excluded, "a read is not recorded")
	_, audited := domain.AuditedActions["workspaces.getSendingRules"]
	assert.False(t, audited)
}
