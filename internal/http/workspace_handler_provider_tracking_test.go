package http

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A save the service refuses for provider_tracking (the platform it stands on was cleared) is a
// refusal the caller reads, not a server fault: 400 and the sentence.
func TestWorkspaceHandler_HandleUpdateIntegration_ProviderTrackingRefused(t *testing.T) {
	_, workspaceSvc, mux, secretKey, _ := setupTest(t)

	workspaceSvc.EXPECT().
		UpdateIntegration(gomock.Any(), gomock.Any()).
		Return(domain.NewValidationError(`provider_tracking "off" needs an SMTP integration whose platform is unione or maileroo`))

	body, err := json.Marshal(map[string]any{
		"workspace_id": "workspace-123", "integration_id": "integration-123", "name": "Mail",
		"provider": map[string]any{
			"kind": "smtp", "rate_limit_per_minute": 25, "platform": "",
			"senders": []domain.EmailSender{domain.NewEmailSender("test@example.com", "Test Sender")},
			"smtp":    map[string]any{"host": "smtp.example.com", "port": 587, "username": "u", "password": "p"},
		},
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/workspaces.updateIntegration", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var response map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&response))
	assert.Equal(t, `provider_tracking "off" needs an SMTP integration whose platform is unione or maileroo`, response["error"])
}

// The word reaches the service as the caller wrote it, and "off" with the platform left out is
// not refused at the door: the stored platform is what it stands on.
func TestWorkspaceHandler_HandleUpdateIntegration_ProviderTrackingReachesTheService(t *testing.T) {
	_, workspaceSvc, mux, secretKey, _ := setupTest(t)

	var got domain.UpdateIntegrationRequest
	workspaceSvc.EXPECT().
		UpdateIntegration(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, req domain.UpdateIntegrationRequest) error { got = req; return nil })

	body, err := json.Marshal(map[string]any{
		"workspace_id": "workspace-123", "integration_id": "integration-123", "name": "Mail",
		"provider": map[string]any{
			"kind": "smtp", "rate_limit_per_minute": 25, "provider_tracking": "off",
			"senders": []domain.EmailSender{domain.NewEmailSender("test@example.com", "Test Sender")},
			"smtp":    map[string]any{"host": "smtp.example.com", "port": 587, "username": "u", "password": "p"},
		},
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/workspaces.updateIntegration", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotNil(t, got.Provider.ProviderTracking)
	assert.Equal(t, "off", *got.Provider.ProviderTracking)
	assert.Nil(t, got.Provider.Platform)
}
