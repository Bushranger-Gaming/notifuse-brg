package http

// A body that leaves the email validation switches out must reach the service looking left out,
// not looking like a request to switch everything off: the same window into the decode the
// provider's own omission has (OmittedProviderSurvivesTheDecode).

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkspaceHandler_HandleUpdateIntegration_OmittedSwitchesSurviveTheDecode(t *testing.T) {
	_, workspaceSvc, mux, secretKey, _ := setupTest(t)

	var got domain.UpdateIntegrationRequest
	workspaceSvc.EXPECT().
		UpdateIntegration(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, req domain.UpdateIntegrationRequest) error {
			got = req
			return nil
		})

	// A body that names a number and nothing else: every switch is left out.
	body := `{"workspace_id":"workspace-123","integration_id":"integration-123",` +
		`"name":"Renamed","email_validation_settings":{"endpoint_url":"https://v.test","microsoft_mail_server":{"first_rest_hours":6}}}`

	req := httptest.NewRequest(http.MethodPost, "/api/workspaces.updateIntegration", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	require.NotNil(t, got.EmailValidationSettings)
	assert.False(t, got.EmailValidationSettings.EnabledSpecified(),
		"a save that does not name enabled must not reach the service looking like a request to switch the probe off")
	require.NotNil(t, got.EmailValidationSettings.MicrosoftMailServer)
	assert.False(t, got.EmailValidationSettings.MicrosoftMailServer.HotmailSpecified())
	assert.False(t, got.EmailValidationSettings.MicrosoftMailServer.OthersSpecified())
	assert.False(t, got.EmailValidationSettings.MicrosoftMailServer.SpecialAnswerExistsSpecified())
	assert.False(t, got.EmailValidationSettings.MicrosoftMailServer.SpecialAnswerTextSpecified())
}

func TestWorkspaceHandler_HandleUpdateIntegration_NamedAndNullSwitchesSurviveTheDecode(t *testing.T) {
	_, workspaceSvc, mux, secretKey, _ := setupTest(t)

	var got domain.UpdateIntegrationRequest
	workspaceSvc.EXPECT().
		UpdateIntegration(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, req domain.UpdateIntegrationRequest) error {
			got = req
			return nil
		})

	// false is named and a value; null counts as left out.
	body := `{"workspace_id":"workspace-123","integration_id":"integration-123",` +
		`"name":"Renamed","email_validation_settings":{"endpoint_url":"https://v.test","enabled":false,` +
		`"microsoft_mail_server":{"hotmail":false,"others":null,"special_answer_exists":true,"special_answer_text":""}}}`

	req := httptest.NewRequest(http.MethodPost, "/api/workspaces.updateIntegration", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	s := got.EmailValidationSettings
	require.NotNil(t, s)
	assert.True(t, s.EnabledSpecified(), "false is named")
	assert.True(t, s.MicrosoftMailServer.HotmailSpecified(), "false is named")
	assert.False(t, s.MicrosoftMailServer.OthersSpecified(), "null is left out")
	assert.True(t, s.MicrosoftMailServer.SpecialAnswerExistsSpecified())
	assert.True(t, s.MicrosoftMailServer.SpecialAnswerTextSpecified(), "empty is named")
}
