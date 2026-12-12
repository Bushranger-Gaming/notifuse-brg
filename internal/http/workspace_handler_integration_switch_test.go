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

// The route of the integration's on/off switch at the HTTP level: what it validates, how it
// refuses, and what it answers — the integration as workspaces.get shows it, plus the
// waiting count.

func TestWorkspaceHandler_HandleSetIntegrationEnabled(t *testing.T) {
	off := false
	request := domain.SetIntegrationEnabledRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		Enabled:       &off,
		Reason:        "the monthly clean",
	}

	t.Run("success answers the integration without secrets and the waiting count", func(t *testing.T) {
		_, workspaceSvc, mux, secretKey, _ := setupTest(t)
		workspaceSvc.EXPECT().
			SetIntegrationEnabled(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, req domain.SetIntegrationEnabledRequest) (*domain.Integration, int64, domain.SenderDomainReleaseCounts, error) {
				assert.Equal(t, "workspace-123", req.WorkspaceID)
				assert.Equal(t, "integration-123", req.IntegrationID)
				require.NotNil(t, req.Enabled)
				assert.False(t, *req.Enabled)
				assert.Equal(t, "the monthly clean", req.Reason)
				at := domain.Integration{
					ID: "integration-123", Name: "Mailpit", Type: domain.IntegrationTypeEmail,
					EmailProvider: domain.EmailProvider{
						Kind:    domain.EmailProviderKindSMTP,
						SMTP:    &domain.SMTPSettings{Host: "localhost", Port: 1025, Password: "never-leaves"},
						Senders: []domain.EmailSender{domain.NewEmailSender("news@example.test", "News")},
					},
					Enabled:        &off,
					DisabledReason: "the monthly clean",
					DisabledBy:     "user-7",
				}
				return &at, 12, domain.SenderDomainReleaseCounts{}, nil
			})

		body, err := json.Marshal(request)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/workspaces.setIntegrationEnabled", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		var response struct {
			Integration *domain.Integration `json:"integration"`
			Waiting     int64               `json:"waiting"`
		}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&response))
		require.NotNil(t, response.Integration)
		require.NotNil(t, response.Integration.Enabled)
		assert.False(t, *response.Integration.Enabled)
		assert.Equal(t, "the monthly clean", response.Integration.DisabledReason)
		assert.EqualValues(t, 12, response.Waiting)
		assert.Empty(t, response.Integration.EmailProvider.SMTP.Password,
			"the answered integration is redacted, as workspaces.get shows it")
		assert.NotEmpty(t, response.Integration.CredentialHints["smtp.password"])
	})

	t.Run("a validation refusal of the service is a 400", func(t *testing.T) {
		_, workspaceSvc, mux, secretKey, _ := setupTest(t)
		workspaceSvc.EXPECT().
			SetIntegrationEnabled(gomock.Any(), gomock.Any()).
			Return(nil, int64(0), domain.SenderDomainReleaseCounts{}, domain.NewValidationError("the on/off switch is for email integrations; email_validation has none"))

		body, err := json.Marshal(request)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/workspaces.setIntegrationEnabled", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "email integrations")
	})

	t.Run("a member who is not an owner is a 403", func(t *testing.T) {
		_, workspaceSvc, mux, secretKey, _ := setupTest(t)
		workspaceSvc.EXPECT().
			SetIntegrationEnabled(gomock.Any(), gomock.Any()).
			Return(nil, int64(0), domain.SenderDomainReleaseCounts{}, &domain.ErrUnauthorized{Message: "user is not an owner of the workspace"})

		body, err := json.Marshal(request)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/workspaces.setIntegrationEnabled", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusForbidden, w.Code)
	})

	t.Run("the body is validated before the service is asked", func(t *testing.T) {
		_, _, mux, secretKey, _ := setupTest(t)
		for name, body := range map[string]string{
			"no reason":     `{"workspace_id":"w","integration_id":"i","enabled":false}`,
			"no switch":     `{"workspace_id":"w","integration_id":"i","reason":"r"}`,
			"no workspace":  `{"integration_id":"i","enabled":false,"reason":"r"}`,
			"reason to add": `{"workspace_id":"w","integration_id":"i","enabled":false,"reason":"` + repeatX(501) + `"}`,
		} {
			req := httptest.NewRequest(http.MethodPost, "/api/workspaces.setIntegrationEnabled", bytes.NewReader([]byte(body)))
			req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			assert.Equal(t, http.StatusBadRequest, w.Code, "%s: %s", name, w.Body.String())
		}
	})

	t.Run("a body that is not JSON is refused", func(t *testing.T) {
		_, _, mux, secretKey, _ := setupTest(t)
		req := httptest.NewRequest(http.MethodPost, "/api/workspaces.setIntegrationEnabled", bytes.NewReader([]byte("not json")))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func repeatX(n int) string {
	out := make([]byte, n)
	for i := range out {
		out[i] = 'x'
	}
	return string(out)
}
