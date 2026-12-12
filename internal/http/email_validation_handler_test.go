package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupEmailValidationHandlerTest(t *testing.T) (*mocks.MockEmailValidationService, *EmailValidationHandler) {
	ctrl := gomock.NewController(t)
	service := mocks.NewMockEmailValidationService(ctrl)
	logger := pkgmocks.NewMockLogger(ctrl)
	logger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(logger).AnyTimes()
	logger.EXPECT().Error(gomock.Any()).AnyTimes()
	return service, NewEmailValidationHandler(service, func() ([]byte, error) { return []byte("secret"), nil }, logger, false)
}

func evPost(h http.HandlerFunc, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/emailValidation.testConnection", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

func TestEmailValidationHandler_TestConnection(t *testing.T) {
	t.Run("answers the result of the test as 200, failures included", func(t *testing.T) {
		service, h := setupEmailValidationHandlerTest(t)
		service.EXPECT().TestConnection(gomock.Any(), domain.TestEmailValidationRequest{
			WorkspaceID: "ws1", EndpointURL: "https://v.test", AccessClientID: "id", AccessClientSecret: "s",
		}).Return(&domain.TestEmailValidationResult{ErrorCode: domain.EmailValidationErrorAccessRejected, Error: "Access token rejected", TestAddress: "x@y.test"}, nil)

		rec := evPost(h.handleTestConnection, `{"workspace_id":"ws1","endpoint_url":"https://v.test","access_client_id":"id","access_client_secret":"s"}`)
		require.Equal(t, http.StatusOK, rec.Code)
		var got domain.TestEmailValidationResult
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		assert.False(t, got.Reachable)
		assert.Equal(t, "Access token rejected", got.Error)
		assert.NotContains(t, rec.Body.String(), `"s"`)
	})

	t.Run("method, body and fields are checked", func(t *testing.T) {
		_, h := setupEmailValidationHandlerTest(t)
		get := httptest.NewRecorder()
		h.handleTestConnection(get, httptest.NewRequest(http.MethodGet, "/api/emailValidation.testConnection", nil))
		assert.Equal(t, http.StatusMethodNotAllowed, get.Code)
		assert.Equal(t, http.StatusBadRequest, evPost(h.handleTestConnection, `nope`).Code)
		assert.Equal(t, http.StatusBadRequest, evPost(h.handleTestConnection, `{"workspace_id":"ws1"}`).Code)
	})

	t.Run("a non-owner is a 403 and an unexpected failure a 500 that does not echo the request", func(t *testing.T) {
		service, h := setupEmailValidationHandlerTest(t)
		service.EXPECT().TestConnection(gomock.Any(), gomock.Any()).Return(nil, &domain.ErrUnauthorized{Message: "user is not an owner of the workspace"})
		assert.Equal(t, http.StatusForbidden, evPost(h.handleTestConnection, `{"workspace_id":"ws1","endpoint_url":"https://v.test"}`).Code)

		service.EXPECT().TestConnection(gomock.Any(), gomock.Any()).Return(nil, errors.New("boom"))
		rec := evPost(h.handleTestConnection, `{"workspace_id":"ws1","endpoint_url":"https://v.test","access_client_secret":"topsecret"}`)
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.NotContains(t, rec.Body.String(), "topsecret")
	})
}
