package http

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/http/middleware"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

var senderDomainJWTSecret = []byte("test-jwt-secret-key-for-testing-32bytes")

func senderDomainMux(t *testing.T, svc domain.SenderDomainService) *http.ServeMux {
	t.Helper()
	log := pkgmocks.NewMockLogger(gomock.NewController(t))
	handler := NewSenderDomainHandler(svc, func() ([]byte, error) { return senderDomainJWTSecret, nil }, log, false)
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)
	return mux
}

func senderDomainGet(t *testing.T, mux *http.ServeMux, url string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Authorization", "Bearer "+createTestToken(t, senderDomainJWTSecret, "user-1"))
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	return rr
}

func senderDomainPost(t *testing.T, mux *http.ServeMux, body interface{}) *httptest.ResponseRecorder {
	t.Helper()
	encoded, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/senderDomains.update", bytes.NewReader(encoded))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+createTestToken(t, senderDomainJWTSecret, "user-1"))
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	return rr
}

func TestSenderDomainHandlerList(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	svc := mocks.NewMockSenderDomainService(ctrl)

	t.Run("answers the domains of the workspace", func(t *testing.T) {
		svc.EXPECT().List(gomock.Any(), "ws-1").Return([]domain.SenderDomainView{{
			SenderDomain: domain.SenderDomain{Domain: "mail.example.com", DailyCap: 480},
			HasRecord:    true,
		}}, nil)
		mux := senderDomainMux(t, svc)

		rr := senderDomainGet(t, mux, "/api/senderDomains.list?workspace_id=ws-1")
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		body := decodeBody(t, rr)
		domains, ok := body["sender_domains"].([]interface{})
		require.True(t, ok)
		require.Len(t, domains, 1)
		first, ok := domains[0].(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, "mail.example.com", first["domain"])
		assert.Equal(t, float64(480), first["daily_cap"])
		assert.Equal(t, true, first["has_record"])
	})

	t.Run("an empty workspace answers an empty list, not null", func(t *testing.T) {
		svc.EXPECT().List(gomock.Any(), "ws-1").Return(nil, nil)
		mux := senderDomainMux(t, svc)

		rr := senderDomainGet(t, mux, "/api/senderDomains.list?workspace_id=ws-1")
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		body := decodeBody(t, rr)
		assert.Equal(t, []interface{}{}, body["sender_domains"])
	})

	t.Run("without a workspace it is a 400", func(t *testing.T) {
		mux := senderDomainMux(t, svc)
		rr := senderDomainGet(t, mux, "/api/senderDomains.list")
		assert.Equal(t, http.StatusBadRequest, rr.Code)
	})

	t.Run("a caller without a token is refused", func(t *testing.T) {
		mux := senderDomainMux(t, svc)
		req := httptest.NewRequest(http.MethodGet, "/api/senderDomains.list?workspace_id=ws-1", nil)
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		assert.Equal(t, http.StatusUnauthorized, rr.Code)
	})
}

func TestSenderDomainHandlerUpdate(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	svc := mocks.NewMockSenderDomainService(ctrl)

	t.Run("writes what the service answers", func(t *testing.T) {
		svc.EXPECT().Update(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, req domain.UpdateSenderDomainRequest) (*domain.SenderDomain, domain.SenderDomainReleaseCounts, error) {
				require.Equal(t, "ws-1", req.WorkspaceID)
				require.Equal(t, "mail.example.com", req.Domain)
				require.NotNil(t, req.DailyCap)
				assert.Equal(t, 1200, *req.DailyCap)
				return &domain.SenderDomain{Domain: req.Domain, DailyCap: 1200}, domain.SenderDomainReleaseCounts{}, nil
			})
		mux := senderDomainMux(t, svc)

		rr := senderDomainPost(t, mux, map[string]interface{}{
			"workspace_id": "ws-1",
			"domain":       "mail.example.com",
			"daily_cap":    1200,
		})
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		body := decodeBody(t, rr)
		record, ok := body["sender_domain"].(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, "mail.example.com", record["domain"])
	})

	t.Run("a release's numbers are answered under release, and a preview reaches the service", func(t *testing.T) {
		svc.EXPECT().Update(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, req domain.UpdateSenderDomainRequest) (*domain.SenderDomain, domain.SenderDomainReleaseCounts, error) {
				assert.True(t, req.Preview, "the preview flag is part of the request the service judges")
				return &domain.SenderDomain{Domain: req.Domain, State: domain.SenderDomainStateHeldManual},
					domain.SenderDomainReleaseCounts{ReleasedWaiting: 7, CancelledSelfExcluded: 3, CancelledDisabled: 2, AlreadyGoingOut: 1}, nil
			})
		mux := senderDomainMux(t, svc)

		rr := senderDomainPost(t, mux, map[string]interface{}{
			"workspace_id": "ws-1",
			"domain":       "mail.example.com",
			"state":        "active",
			"state_reason": "the provider fixed it",
			"preview":      true,
		})
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		release, ok := decodeBody(t, rr)["release"].(map[string]interface{})
		require.True(t, ok, "the answer carries the release's numbers")
		assert.EqualValues(t, 7, release["released_waiting"])
		assert.EqualValues(t, 3, release["cancelled_self_excluded"])
		assert.EqualValues(t, 2, release["cancelled_disabled"])
		assert.EqualValues(t, 1, release["already_going_out"])
	})

	t.Run("a body the request's own fields refuse is a 400", func(t *testing.T) {
		mux := senderDomainMux(t, svc)
		rr := senderDomainPost(t, mux, map[string]interface{}{
			"workspace_id": "ws-1",
			"domain":       "mail.example.com",
			"daily_cap":    -1,
		})
		assert.Equal(t, http.StatusBadRequest, rr.Code)
		assert.Contains(t, rr.Body.String(), "daily_cap")
	})

	t.Run("a validation the stored record decides is a 400, not a 500", func(t *testing.T) {
		svc.EXPECT().Update(gomock.Any(), gomock.Any()).
			Return(nil, domain.SenderDomainReleaseCounts{}, domain.NewValidationError("daily_cap must be at most the warm-up target 9095 while the domain is warming up"))
		mux := senderDomainMux(t, svc)

		rr := senderDomainPost(t, mux, map[string]interface{}{
			"workspace_id":      "ws-1",
			"domain":            "mail.example.com",
			"daily_cap":         9096,
			"warmup_status":     "warming",
			"warmup_target_cap": 9095,
		})
		assert.Equal(t, http.StatusBadRequest, rr.Code)
		assert.Contains(t, rr.Body.String(), "warm-up target")
	})

	t.Run("a permission refusal is a 403", func(t *testing.T) {
		svc.EXPECT().Update(gomock.Any(), gomock.Any()).
			Return(nil, domain.SenderDomainReleaseCounts{}, domain.NewPermissionError(
				domain.PermissionResourceBroadcasts, domain.PermissionTypeWrite, "no"))
		mux := senderDomainMux(t, svc)

		rr := senderDomainPost(t, mux, map[string]interface{}{
			"workspace_id": "ws-1",
			"domain":       "mail.example.com",
			"daily_cap":    10,
		})
		assert.Equal(t, http.StatusForbidden, rr.Code)
	})
}

// The route is named in the audit catalogue: the classification test in audit_routes_test
// walks every registered /api/ route and refuses one nobody classified, so this pins the
// update as the audited write and the list as the read.
func TestSenderDomainRoutesAreClassifiedForAudit(t *testing.T) {
	_, audited := domain.AuditedActions["senderDomains.update"]
	require.True(t, audited, "senderDomains.update is audited")
	_, excluded := domain.AuditExcludedRoutes["senderDomains.list"]
	require.True(t, excluded, "senderDomains.list is a read")
}

// The audit middleware records the update with the domain as its target. This runs the
// real middleware around the real route, with a recorder the test reads.
func TestSenderDomainUpdateWritesAnAuditRow(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	svc := mocks.NewMockSenderDomainService(ctrl)
	svc.EXPECT().Update(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, req domain.UpdateSenderDomainRequest) (*domain.SenderDomain, domain.SenderDomainReleaseCounts, error) {
			// The service names the target on the record the middleware put in the context.
			audit := domain.AuditFromContext(ctx)
			require.NotNil(t, audit)
			audit.SetTarget(domain.AuditTargetSenderDomain, req.Domain, "")
			return &domain.SenderDomain{Domain: req.Domain, DailyCap: 1200}, domain.SenderDomainReleaseCounts{}, nil
		})

	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Error(gomock.Any()).AnyTimes()

	handler := NewSenderDomainHandler(svc, func() ([]byte, error) { return senderDomainJWTSecret, nil }, log, false)
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)

	recorder := mocks.NewMockAuditLogRecorder(ctrl)
	recorded := make(chan *domain.AuditLog, 1)
	recorder.EXPECT().Record(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, event *domain.AuditLog) error {
			recorded <- event
			return nil
		}).AnyTimes()
	wrapped := middleware.NewAuditMiddleware(recorder)(mux)

	encoded, err := json.Marshal(map[string]interface{}{
		"workspace_id": "ws-1",
		"domain":       "mail.example.com",
		"daily_cap":    1200,
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/senderDomains.update", bytes.NewReader(encoded))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+createTestToken(t, senderDomainJWTSecret, "user-1"))
	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	select {
	case event := <-recorded:
		assert.Equal(t, "senderDomains.update", event.Action)
		assert.Equal(t, "ws-1", event.WorkspaceID)
		assert.Equal(t, domain.AuditTargetSenderDomain, event.TargetType)
		assert.Equal(t, "mail.example.com", event.TargetID)
	default:
		t.Fatal("the update wrote no audit row")
	}
}
