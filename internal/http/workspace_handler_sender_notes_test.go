package http

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func senderNotesUpdateBody(t *testing.T, sender domain.EmailSender) []byte {
	t.Helper()
	body, err := json.Marshal(domain.UpdateIntegrationRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		Name:          "Mail",
		Provider: domain.EmailProvider{
			Kind:               domain.EmailProviderKindMailgun,
			RateLimitPerMinute: 25,
			Senders:            []domain.EmailSender{sender},
			Mailgun:            &domain.MailgunSettings{Domain: "test.com", APIKey: "api-key-example"},
		},
	})
	require.NoError(t, err)
	return body
}

// The sender's route and purpose arrive in the integration update's JSON, are validated at the edge
// (trimmed there), and reach the service as the stored text.
func TestWorkspaceHandler_HandleUpdateIntegration_PassesSenderRouteAndPurpose(t *testing.T) {
	_, workspaceSvc, mux, secretKey, _ := setupTest(t)

	sender := domain.NewEmailSender("promo@example.com", "Promo")
	sender.Route = "  UniOne EU1 "
	sender.Purpose = " Official domain\n"

	workspaceSvc.EXPECT().
		UpdateIntegration(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, req domain.UpdateIntegrationRequest) error {
			require.Len(t, req.Provider.Senders, 1)
			assert.Equal(t, "UniOne EU1", req.Provider.Senders[0].Route)
			assert.Equal(t, "Official domain", req.Provider.Senders[0].Purpose)
			return nil
		})

	req := httptest.NewRequest(http.MethodPost, "/api/workspaces.updateIntegration", bytes.NewReader(senderNotesUpdateBody(t, sender)))
	req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestWorkspaceHandler_HandleUpdateIntegration_RefusesAnOverLongSenderNote(t *testing.T) {
	_, _, mux, secretKey, _ := setupTest(t) // no service call is expected: the gomock controller fails the test on one

	sender := domain.NewEmailSender("promo@example.com", "Promo")
	sender.Route = strings.Repeat("r", domain.MaxSenderNoteLength+1)

	req := httptest.NewRequest(http.MethodPost, "/api/workspaces.updateIntegration", bytes.NewReader(senderNotesUpdateBody(t, sender)))
	req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var response map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&response))
	assert.Contains(t, response["error"], "sender route must be at most 200 characters")
}
