package http

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/pkg/ratelimiter"
	"github.com/golang-jwt/jwt/v5"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

// newIngestTestServer builds the handler wired the way app.go wires it, on its
// own mux, and mints a token that passes the auth middleware.
func newIngestTestServer(t *testing.T, svc domain.InboundWebhookEventServiceInterface) (http.Handler, string) {
	t.Helper()
	logger := pkgmocks.NewMockLogger(gomock.NewController(t))
	logger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(logger).AnyTimes()
	logger.EXPECT().Warn(gomock.Any()).AnyTimes()
	logger.EXPECT().Error(gomock.Any()).AnyTimes()

	secret := []byte("test-jwt-secret")
	handler := NewInboundWebhookEventHandler(svc, func() ([]byte, error) { return secret, nil }, ratelimiter.NewRateLimiter(), logger)
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)

	claims := &service.UserClaims{
		UserID:    "test-user",
		Type:      string(domain.UserTypeUser),
		SessionID: "test-session",
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(secret)
	require.NoError(t, err)
	return mux, token
}

func postIngest(t *testing.T, server http.Handler, token string, body interface{}) *httptest.ResponseRecorder {
	t.Helper()
	payload, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/messages.ingestDeliveryEvents", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	server.ServeHTTP(w, req)
	return w
}

// The endpoint is authenticated like every other /api route: no token, no ingest.
func TestIngestDeliveryEvents_RequiresAuth(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	server, _ := newIngestTestServer(t, mocks.NewMockInboundWebhookEventServiceInterface(ctrl))

	w := postIngest(t, server, "", map[string]interface{}{
		"workspace_id": "ws-1",
		"events":       []map[string]interface{}{},
	})

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestIngestDeliveryEvents_MethodNotAllowed(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	server, token := newIngestTestServer(t, mocks.NewMockInboundWebhookEventServiceInterface(ctrl))

	req := httptest.NewRequest(http.MethodGet, "/api/messages.ingestDeliveryEvents", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.ServeHTTP(w, req)

	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// The batch limit is refused before anything is matched or stored.
func TestIngestDeliveryEvents_RejectsOversizedBatch(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	server, token := newIngestTestServer(t, mocks.NewMockInboundWebhookEventServiceInterface(ctrl))

	oversized := make([]map[string]interface{}, domain.MaxDeliveryEventsPerBatch+1)
	for i := range oversized {
		oversized[i] = map[string]interface{}{
			"contact_email":     "player@example.com",
			"event_time":        "2026-12-08T12:00:00Z",
			"type":              "delivered",
			"provider":          "unione",
			"provider_event_id": "evt",
		}
	}

	w := postIngest(t, server, token, map[string]interface{}{
		"workspace_id": "ws-1",
		"events":       oversized,
	})

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "batch limit")
}

func TestIngestDeliveryEvents_RejectsInvalidJSON(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	server, token := newIngestTestServer(t, mocks.NewMockInboundWebhookEventServiceInterface(ctrl))

	req := httptest.NewRequest(http.MethodPost, "/api/messages.ingestDeliveryEvents", bytes.NewReader([]byte("not json")))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// A partially unmatched batch is still 200: the counts are the answer.
func TestIngestDeliveryEvents_ReturnsCounts(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	svc := mocks.NewMockInboundWebhookEventServiceInterface(ctrl)
	server, token := newIngestTestServer(t, svc)

	events := []map[string]interface{}{{
		"contact_email":     "player@example.com",
		"event_time":        "2026-12-08T12:00:00Z",
		"type":              "bounce_hard",
		"reason":            "5.1.1 mailbox not found",
		"provider":          "unione",
		"provider_event_id": "evt-1",
	}}
	svc.EXPECT().
		IngestDeliveryEvents(gomock.Any(), "ws-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, events []domain.DeliveryEventIngest) (*domain.DeliveryEventCounts, error) {
			require.Len(t, events, 1)
			assert.Equal(t, domain.DeliveryEventBounceHard, events[0].Type)
			assert.Equal(t, "unione", events[0].Provider)
			return &domain.DeliveryEventCounts{Matched: 1, Unmatched: 2}, nil
		})

	w := postIngest(t, server, token, map[string]interface{}{"workspace_id": "ws-1", "events": events})

	require.Equal(t, http.StatusOK, w.Code)
	var counts domain.DeliveryEventCounts
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &counts))
	assert.Equal(t, domain.DeliveryEventCounts{Matched: 1, Unmatched: 2}, counts)
}

// A workspace the caller cannot write webhook events into answers 403, the same
// mapping every permission denial gets.
func TestIngestDeliveryEvents_MapsPermissionError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	svc := mocks.NewMockInboundWebhookEventServiceInterface(ctrl)
	server, token := newIngestTestServer(t, svc)

	svc.EXPECT().
		IngestDeliveryEvents(gomock.Any(), "ws-1", gomock.Any()).
		Return(nil, domain.NewPermissionError(
			domain.PermissionResourceWebhookEvents, domain.PermissionTypeWrite, "denied"))

	w := postIngest(t, server, token, map[string]interface{}{
		"workspace_id": "ws-1",
		"events": []map[string]interface{}{{
			"contact_email":     "player@example.com",
			"event_time":        "2026-12-08T12:00:00Z",
			"type":              "delivered",
			"provider":          "unione",
			"provider_event_id": "evt-1",
		}},
	})

	assert.Equal(t, http.StatusForbidden, w.Code)
}
