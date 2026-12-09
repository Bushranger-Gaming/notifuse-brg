package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/service"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

var slowdownJWTSecret = []byte("test-jwt-secret-key-for-testing-32bytes")

func slowdownLogger(ctrl *gomock.Controller) *pkgmocks.MockLogger {
	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().WithFields(gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Error(gomock.Any()).AnyTimes()
	return log
}

func slowdownMux(handler *IntegrationSlowdownHandler) *http.ServeMux {
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)
	return mux
}

// slowdownCall posts a JSON body to a route as an API key and returns the response.
func slowdownCall(t *testing.T, mux *http.ServeMux, route string, body interface{}) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if raw, ok := body.(string); ok {
		reader = bytes.NewReader([]byte(raw))
	} else {
		encoded, err := json.Marshal(body)
		require.NoError(t, err)
		reader = bytes.NewReader(encoded)
	}
	req := httptest.NewRequest(http.MethodPost, route, reader)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+createTestAPIKeyToken(t, slowdownJWTSecret, "key-user"))
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	return rr
}

func decodeBody(t *testing.T, rr *httptest.ResponseRecorder) map[string]interface{} {
	t.Helper()
	var body map[string]interface{}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body), rr.Body.String())
	return body
}

const (
	setRoute   = "/api/integrations.setDestinationSlowdown"
	clearRoute = "/api/integrations.clearDestinationSlowdown"
)

func validSetBody(until time.Time) map[string]interface{} {
	return map[string]interface{}{
		"workspace_id":   "ws-1",
		"integration_id": "intg-1",
		"group":          "gmail",
		"factor":         0.5,
		"until":          until.UTC().Format(time.RFC3339),
		"reason":         "SMTP 421 4.7.28",
	}
}

func TestIntegrationSlowdownHandler(t *testing.T) {
	newHandler := func(t *testing.T, isDemo bool) (*mocks.MockIntegrationSlowdownServiceInterface, *http.ServeMux) {
		ctrl := gomock.NewController(t)
		svc := mocks.NewMockIntegrationSlowdownServiceInterface(ctrl)
		handler := NewIntegrationSlowdownHandler(svc, func() ([]byte, error) { return slowdownJWTSecret, nil }, slowdownLogger(ctrl), isDemo)
		return svc, slowdownMux(handler)
	}

	t.Run("set answers the contract's body with the slowdowns in force", func(t *testing.T) {
		svc, mux := newHandler(t, false)
		until := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
		svc.EXPECT().SetDestinationSlowdown(gomock.Any(), domain.SetDestinationSlowdownRequest{
			WorkspaceID: "ws-1", IntegrationID: "intg-1", Group: domain.DestinationGroupGmail, Factor: 0.5, Until: until, Reason: "SMTP 421 4.7.28",
		}).Return([]domain.DestinationSlowdown{{Group: domain.DestinationGroupGmail, Factor: 0.5, Until: until, Reason: "SMTP 421 4.7.28"}}, nil)

		rr := slowdownCall(t, mux, setRoute, validSetBody(until))

		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		assert.Equal(t, "application/json", rr.Header().Get("Content-Type"))
		body := decodeBody(t, rr)
		assert.Equal(t, true, body["success"])
		assert.Equal(t, []interface{}{map[string]interface{}{
			"group": "gmail", "factor": 0.5, "until": until.Format(time.RFC3339), "reason": "SMTP 421 4.7.28",
		}}, body["slowdowns"])
	})

	t.Run("clear answers the contract's body, with [] and not null when none is left", func(t *testing.T) {
		svc, mux := newHandler(t, false)
		svc.EXPECT().ClearDestinationSlowdown(gomock.Any(), domain.ClearDestinationSlowdownRequest{
			WorkspaceID: "ws-1", IntegrationID: "intg-1", Group: domain.DestinationGroupYahoo,
		}).Return(nil, nil)

		rr := slowdownCall(t, mux, clearRoute, map[string]interface{}{"workspace_id": "ws-1", "integration_id": "intg-1", "group": "yahoo"})

		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		assert.JSONEq(t, `{"success":true,"slowdowns":[]}`, rr.Body.String())
	})

	t.Run("only POST is served", func(t *testing.T) {
		_, mux := newHandler(t, false)
		for _, route := range []string{setRoute, clearRoute} {
			for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
				req := httptest.NewRequest(method, route, nil)
				req.Header.Set("Authorization", "Bearer "+createTestAPIKeyToken(t, slowdownJWTSecret, "key-user"))
				rr := httptest.NewRecorder()
				mux.ServeHTTP(rr, req)
				assert.Equal(t, http.StatusMethodNotAllowed, rr.Code, method+" "+route)
			}
		}
	})

	t.Run("a call with no credential, or a bad one, is refused before the service", func(t *testing.T) {
		_, mux := newHandler(t, false)
		for _, route := range []string{setRoute, clearRoute} {
			req := httptest.NewRequest(http.MethodPost, route, strings.NewReader(`{}`))
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, req)
			assert.Equal(t, http.StatusUnauthorized, rr.Code, route)

			req = httptest.NewRequest(http.MethodPost, route, strings.NewReader(`{}`))
			req.Header.Set("Authorization", "Bearer not-a-token")
			rr = httptest.NewRecorder()
			mux.ServeHTTP(rr, req)
			assert.Equal(t, http.StatusUnauthorized, rr.Code, route)
		}
	})

	t.Run("a demo instance closes both routes", func(t *testing.T) {
		_, mux := newHandler(t, true)
		for _, route := range []string{setRoute, clearRoute} {
			rr := slowdownCall(t, mux, route, validSetBody(time.Now().Add(time.Hour)))
			assert.Equal(t, http.StatusBadRequest, rr.Code, route)
			assert.Contains(t, rr.Body.String(), demoRestrictedError)
		}
	})

	t.Run("a body that is not JSON, or has a time that is not one, is a 400", func(t *testing.T) {
		_, mux := newHandler(t, false)
		for _, route := range []string{setRoute, clearRoute} {
			rr := slowdownCall(t, mux, route, `not json`)
			assert.Equal(t, http.StatusBadRequest, rr.Code, route)
			assert.Equal(t, "Invalid request body", decodeBody(t, rr)["error"])
		}
		rr := slowdownCall(t, mux, setRoute, `{"workspace_id":"ws-1","integration_id":"intg-1","group":"gmail","factor":0.5,"until":"tomorrow"}`)
		assert.Equal(t, http.StatusBadRequest, rr.Code)
	})

	t.Run("bounds: the service is not reached for a request out of range", func(t *testing.T) {
		_, mux := newHandler(t, false) // no expectation: a call to the service fails the test
		hour := time.Hour
		cases := []struct {
			name   string
			change func(map[string]interface{})
			errMsg string
		}{
			{"factor under the range", func(b map[string]interface{}) { b["factor"] = 0.04 }, "factor must be between 0.05 and 1"},
			{"factor of zero", func(b map[string]interface{}) { b["factor"] = 0 }, "factor must be between 0.05 and 1"},
			{"factor over the range", func(b map[string]interface{}) { b["factor"] = 1.5 }, "factor must be between 0.05 and 1"},
			{"no factor", func(b map[string]interface{}) { delete(b, "factor") }, "factor must be between 0.05 and 1"},
			{"until in the past", func(b map[string]interface{}) { b["until"] = time.Now().Add(-hour).UTC().Format(time.RFC3339) }, "until must be in the future"},
			{"until more than a day ahead", func(b map[string]interface{}) { b["until"] = time.Now().Add(25 * hour).UTC().Format(time.RFC3339) }, "until must be at most 24 hours ahead"},
			{"no until", func(b map[string]interface{}) { delete(b, "until") }, "until is required"},
			{"a reason of 201 characters", func(b map[string]interface{}) { b["reason"] = strings.Repeat("x", 201) }, "reason must be at most 200 characters"},
			{"an unknown group", func(b map[string]interface{}) { b["group"] = "aol" }, "group must be one of gmail, microsoft, yahoo, apple, other"},
			{"no group", func(b map[string]interface{}) { delete(b, "group") }, "group must be one of gmail, microsoft, yahoo, apple, other"},
			{"no workspace", func(b map[string]interface{}) { delete(b, "workspace_id") }, "workspace_id is required"},
			{"no integration", func(b map[string]interface{}) { delete(b, "integration_id") }, "integration_id is required"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				body := validSetBody(time.Now().Add(time.Hour))
				tc.change(body)

				rr := slowdownCall(t, mux, setRoute, body)

				assert.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
				assert.Equal(t, tc.errMsg, decodeBody(t, rr)["error"])
			})
		}

		for name, body := range map[string]map[string]interface{}{
			"clear with an unknown group": {"workspace_id": "ws-1", "integration_id": "intg-1", "group": "aol"},
			"clear with no workspace":     {"integration_id": "intg-1", "group": "gmail"},
			"clear with no integration":   {"workspace_id": "ws-1", "group": "gmail"},
		} {
			rr := slowdownCall(t, mux, clearRoute, body)
			assert.Equal(t, http.StatusBadRequest, rr.Code, name)
		}
	})

	t.Run("the bounds themselves are accepted", func(t *testing.T) {
		svc, mux := newHandler(t, false)
		svc.EXPECT().SetDestinationSlowdown(gomock.Any(), gomock.Any()).Return([]domain.DestinationSlowdown{}, nil).Times(2)

		low := validSetBody(time.Now().Add(23*time.Hour + 59*time.Minute))
		low["factor"] = 0.05
		low["reason"] = strings.Repeat("é", 200)
		assert.Equal(t, http.StatusOK, slowdownCall(t, mux, setRoute, low).Code)

		high := validSetBody(time.Now().Add(time.Minute))
		high["factor"] = 1.0
		assert.Equal(t, http.StatusOK, slowdownCall(t, mux, setRoute, high).Code)
	})

	t.Run("errors of the service are mapped", func(t *testing.T) {
		cases := []struct {
			name   string
			err    error
			status int
			errMsg string
		}{
			{"a missing grant is a 403 naming it", domain.NewPermissionError(domain.PermissionResourceBroadcasts, domain.PermissionTypeWrite, "Insufficient permissions: write access to broadcasts required"), http.StatusForbidden, "Insufficient permissions: write access to broadcasts required"},
			{"a wrapped one too", errors.Join(errors.New("failed to authenticate"), domain.NewPermissionError(domain.PermissionResourceBroadcasts, domain.PermissionTypeWrite, "no")), http.StatusForbidden, ""},
			{"a caller outside the workspace is a 403", domain.ErrUserNotInWorkspace, http.StatusForbidden, "You do not have access to this workspace"},
			{"a revoked key is a 401", domain.ErrAPIKeyRevoked, http.StatusUnauthorized, "API key has been revoked"},
			{"a workspace that is not there is a 404", &domain.ErrWorkspaceNotFound{WorkspaceID: "ws-1"}, http.StatusNotFound, "Workspace not found"},
			{"an integration that is not there is a 404", domain.ErrIntegrationNotFound, http.StatusNotFound, "Integration not found"},
			{"one that is not an email provider is a 400", domain.ErrNotEmailIntegration, http.StatusBadRequest, "Integration is not an email integration"},
			{"anything else is a 500 that tells nothing", errors.New("pq: connection refused at 10.0.0.5"), http.StatusInternalServerError, "Failed to set destination slowdown"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				svc, mux := newHandler(t, false)
				svc.EXPECT().SetDestinationSlowdown(gomock.Any(), gomock.Any()).Return(nil, tc.err)

				rr := slowdownCall(t, mux, setRoute, validSetBody(time.Now().Add(time.Hour)))

				assert.Equal(t, tc.status, rr.Code, rr.Body.String())
				if tc.errMsg != "" {
					assert.Equal(t, tc.errMsg, decodeBody(t, rr)["error"])
				}
				assert.NotContains(t, rr.Body.String(), "10.0.0.5")
			})
		}

		t.Run("the 403 carries the resource and permission", func(t *testing.T) {
			svc, mux := newHandler(t, false)
			svc.EXPECT().ClearDestinationSlowdown(gomock.Any(), gomock.Any()).
				Return(nil, domain.NewPermissionError(domain.PermissionResourceBroadcasts, domain.PermissionTypeWrite, "no"))

			rr := slowdownCall(t, mux, clearRoute, map[string]interface{}{"workspace_id": "ws-1", "integration_id": "intg-1", "group": "gmail"})

			require.Equal(t, http.StatusForbidden, rr.Code)
			body := decodeBody(t, rr)
			assert.Equal(t, "broadcasts", body["resource"])
			assert.Equal(t, "write", body["permission"])
		})

		t.Run("clear maps its errors the same", func(t *testing.T) {
			svc, mux := newHandler(t, false)
			svc.EXPECT().ClearDestinationSlowdown(gomock.Any(), gomock.Any()).Return(nil, domain.ErrIntegrationNotFound)

			rr := slowdownCall(t, mux, clearRoute, map[string]interface{}{"workspace_id": "ws-1", "integration_id": "intg-1", "group": "gmail"})

			assert.Equal(t, http.StatusNotFound, rr.Code)
		})
	})
}

// memoryWorkspaces is the part of a workspace repository the slowdown service may use,
// over integrations kept in memory: it runs the change over the integration's slowdowns, as
// the database does over the stored JSON, and writes nothing else. Any other call is an
// unexpected call to the mock, which fails the test.
type memoryWorkspaces struct {
	integrations map[string]map[string]*domain.Integration // workspace -> integration
}

func (m *memoryWorkspaces) attach(repo *mocks.MockWorkspaceRepository) {
	repo.EXPECT().UpdateIntegrationDestinationSlowdowns(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, workspaceID, integrationID string, change func([]domain.DestinationSlowdown) ([]domain.DestinationSlowdown, error)) ([]domain.DestinationSlowdown, error) {
			integration, ok := m.integrations[workspaceID][integrationID]
			if !ok {
				return nil, domain.ErrIntegrationNotFound
			}
			if integration.Type != domain.IntegrationTypeEmail {
				return nil, domain.ErrNotEmailIntegration
			}
			updated, err := change(integration.EmailProvider.DestinationSlowdowns)
			if err != nil {
				return nil, err
			}
			integration.EmailProvider.DestinationSlowdowns = updated
			return updated, nil
		}).AnyTimes()
}

// The slowdown API from the request to the integration: auth, permission, workspace
// isolation, and what it may change.
func TestIntegrationSlowdownAPI_EndToEnd(t *testing.T) {
	provider := func() domain.EmailProvider {
		return domain.EmailProvider{
			Kind:               domain.EmailProviderKindSES,
			RateLimitPerMinute: 120,
			Senders:            []domain.EmailSender{{ID: "s1", Email: "no-reply@example.com", Name: "Acme", IsDefault: true}},
			SES:                &domain.AmazonSESSettings{Region: "eu-west-1", AccessKey: "AKIAEXAMPLE", EncryptedSecretKey: "enc"},
			Throttle:           &domain.ThrottleSettings{Enabled: true, PerDestination: true, MaxPerWindow: 100, WindowSeconds: 300, SpreadRandomly: true},
		}
	}
	type fixture struct {
		mux     *http.ServeMux
		stored  *memoryWorkspaces
		auth    *mocks.MockAuthService
		before  map[string]domain.Integration
		ctrl    *gomock.Controller
		members map[string]*domain.UserWorkspace
	}
	setup := func(t *testing.T, membership map[string]*domain.UserWorkspace) *fixture {
		ctrl := gomock.NewController(t)
		repo := mocks.NewMockWorkspaceRepository(ctrl)
		auth := mocks.NewMockAuthService(ctrl)
		stored := &memoryWorkspaces{integrations: map[string]map[string]*domain.Integration{
			"ws-1": {
				"intg-1": {ID: "intg-1", Name: "SES", Type: domain.IntegrationTypeEmail, EmailProvider: provider()},
				"llm-1":  {ID: "llm-1", Name: "LLM", Type: domain.IntegrationTypeLLM},
			},
			"ws-2": {"intg-2": {ID: "intg-2", Name: "Other SES", Type: domain.IntegrationTypeEmail, EmailProvider: provider()}},
		}}
		stored.attach(repo)

		before := map[string]domain.Integration{}
		for ws, integrations := range stored.integrations {
			for id, integration := range integrations {
				encoded, err := json.Marshal(integration)
				require.NoError(t, err)
				var copied domain.Integration
				require.NoError(t, json.Unmarshal(encoded, &copied))
				before[ws+"/"+id] = copied
			}
		}

		// What the real authentication does: a caller is a member of the workspaces it has a row for.
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, workspaceID string) (context.Context, *domain.User, *domain.UserWorkspace, error) {
				member, ok := membership[workspaceID]
				if !ok {
					return ctx, nil, nil, domain.ErrUserNotInWorkspace
				}
				return ctx, &domain.User{ID: "key-user"}, member, nil
			}).AnyTimes()

		svc := service.NewIntegrationSlowdownService(auth, repo, slowdownLogger(ctrl))
		handler := NewIntegrationSlowdownHandler(svc, func() ([]byte, error) { return slowdownJWTSecret, nil }, slowdownLogger(ctrl), false)
		return &fixture{mux: slowdownMux(handler), stored: stored, auth: auth, before: before, ctrl: ctrl}
	}
	broadcastsWriter := func(workspaceID string) *domain.UserWorkspace {
		return &domain.UserWorkspace{UserID: "key-user", WorkspaceID: workspaceID, Role: "member", Permissions: domain.UserPermissions{
			domain.PermissionResourceBroadcasts: {Read: true, Write: true},
		}}
	}
	setBody := func(workspaceID, integrationID, group string) map[string]interface{} {
		body := validSetBody(time.Now().Add(3 * time.Hour))
		body["workspace_id"], body["integration_id"], body["group"] = workspaceID, integrationID, group
		return body
	}
	// unchanged asserts that an integration is exactly what it was, but for the slowdowns.
	unchanged := func(t *testing.T, f *fixture, workspaceID, integrationID string) {
		t.Helper()
		now := *f.stored.integrations[workspaceID][integrationID]
		was := f.before[workspaceID+"/"+integrationID]
		now.EmailProvider.DestinationSlowdowns = nil
		was.EmailProvider.DestinationSlowdowns = nil
		assert.Equal(t, was, now)
	}

	t.Run("an API key with broadcasts:write slows a group down, and changes nothing else", func(t *testing.T) {
		f := setup(t, map[string]*domain.UserWorkspace{"ws-1": broadcastsWriter("ws-1")})

		rr := slowdownCall(t, f.mux, setRoute, setBody("ws-1", "intg-1", "gmail"))

		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		stored := f.stored.integrations["ws-1"]["intg-1"].EmailProvider.DestinationSlowdowns
		require.Len(t, stored, 1)
		assert.Equal(t, domain.DestinationGroupGmail, stored[0].Group)
		assert.Equal(t, 0.5, stored[0].Factor)
		assert.Equal(t, "SMTP 421 4.7.28", stored[0].Reason)
		assert.Len(t, decodeBody(t, rr)["slowdowns"], 1)

		unchanged(t, f, "ws-1", "intg-1")
		unchanged(t, f, "ws-1", "llm-1")
		unchanged(t, f, "ws-2", "intg-2")
		assert.Empty(t, f.stored.integrations["ws-2"]["intg-2"].EmailProvider.DestinationSlowdowns)
	})

	t.Run("set then clear leaves the integration as it was", func(t *testing.T) {
		f := setup(t, map[string]*domain.UserWorkspace{"ws-1": broadcastsWriter("ws-1")})
		require.Equal(t, http.StatusOK, slowdownCall(t, f.mux, setRoute, setBody("ws-1", "intg-1", "gmail")).Code)
		require.Equal(t, http.StatusOK, slowdownCall(t, f.mux, setRoute, setBody("ws-1", "intg-1", "yahoo")).Code)

		rr := slowdownCall(t, f.mux, clearRoute, map[string]interface{}{"workspace_id": "ws-1", "integration_id": "intg-1", "group": "gmail"})

		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		slowdowns := decodeBody(t, rr)["slowdowns"].([]interface{})
		require.Len(t, slowdowns, 1)
		assert.Equal(t, "yahoo", slowdowns[0].(map[string]interface{})["group"])
		unchanged(t, f, "ws-1", "intg-1")
	})

	t.Run("a key without write access to broadcasts is refused and nothing changes", func(t *testing.T) {
		for name, permissions := range map[string]domain.UserPermissions{
			"read only":          {domain.PermissionResourceBroadcasts: {Read: true}},
			"contacts and lists": {domain.PermissionResourceContacts: {Read: true, Write: true}, domain.PermissionResourceLists: {Read: true, Write: true}},
			"workspace write":    {domain.PermissionResourceWorkspace: {Read: true, Write: true}},
			"none":               nil,
		} {
			t.Run(name, func(t *testing.T) {
				f := setup(t, map[string]*domain.UserWorkspace{"ws-1": {UserID: "key-user", WorkspaceID: "ws-1", Role: "member", Permissions: permissions}})

				for _, route := range []string{setRoute, clearRoute} {
					rr := slowdownCall(t, f.mux, route, setBody("ws-1", "intg-1", "gmail"))
					assert.Equal(t, http.StatusForbidden, rr.Code, route)
				}
				assert.Empty(t, f.stored.integrations["ws-1"]["intg-1"].EmailProvider.DestinationSlowdowns)
				unchanged(t, f, "ws-1", "intg-1")
			})
		}
	})

	t.Run("a key of another workspace cannot reach this one's integration", func(t *testing.T) {
		f := setup(t, map[string]*domain.UserWorkspace{"ws-2": broadcastsWriter("ws-2")})

		rr := slowdownCall(t, f.mux, setRoute, setBody("ws-1", "intg-1", "gmail"))

		assert.Equal(t, http.StatusForbidden, rr.Code)
		unchanged(t, f, "ws-1", "intg-1")
		assert.Empty(t, f.stored.integrations["ws-1"]["intg-1"].EmailProvider.DestinationSlowdowns)
	})

	t.Run("naming another workspace's integration through one's own finds nothing", func(t *testing.T) {
		f := setup(t, map[string]*domain.UserWorkspace{"ws-1": broadcastsWriter("ws-1"), "ws-2": broadcastsWriter("ws-2")})

		rr := slowdownCall(t, f.mux, setRoute, setBody("ws-1", "intg-2", "gmail"))

		assert.Equal(t, http.StatusNotFound, rr.Code)
		assert.Empty(t, f.stored.integrations["ws-2"]["intg-2"].EmailProvider.DestinationSlowdowns, "ws-2's integration was not touched")
		unchanged(t, f, "ws-2", "intg-2")
	})

	t.Run("an integration that is not an email provider is refused", func(t *testing.T) {
		f := setup(t, map[string]*domain.UserWorkspace{"ws-1": broadcastsWriter("ws-1")})

		rr := slowdownCall(t, f.mux, setRoute, setBody("ws-1", "llm-1", "gmail"))

		assert.Equal(t, http.StatusBadRequest, rr.Code)
		unchanged(t, f, "ws-1", "llm-1")
	})

	t.Run("the workspace owner may use it too", func(t *testing.T) {
		f := setup(t, map[string]*domain.UserWorkspace{"ws-1": {UserID: "key-user", WorkspaceID: "ws-1", Role: "owner"}})

		rr := slowdownCall(t, f.mux, setRoute, setBody("ws-1", "intg-1", "other"))

		assert.Equal(t, http.StatusOK, rr.Code)
	})
}
