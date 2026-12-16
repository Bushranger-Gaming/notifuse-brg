package http

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

// fakeSettingChangeService answers the route with what a test gives it, and keeps what it was asked.
type fakeSettingChangeService struct {
	request domain.ListSettingChangesRequest
	page    *domain.SettingChangePage
	err     error
}

func (f *fakeSettingChangeService) List(_ context.Context, req domain.ListSettingChangesRequest) (*domain.SettingChangePage, error) {
	f.request = req
	return f.page, f.err
}

func settingChangeMux(t *testing.T, svc domain.SettingChangeService) *http.ServeMux {
	t.Helper()
	log := pkgmocks.NewMockLogger(gomock.NewController(t))
	log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Error(gomock.Any()).AnyTimes()
	handler := NewSettingChangeHandler(svc, func() ([]byte, error) { return senderDomainJWTSecret, nil }, log)
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)
	return mux
}

func TestSettingChangeHandler_List(t *testing.T) {
	at := time.Date(2026, 12, 14, 9, 30, 0, 0, time.UTC)

	t.Run("answers a page and passes the filters on", func(t *testing.T) {
		svc := &fakeSettingChangeService{page: &domain.SettingChangePage{
			Changes:    []domain.SettingChange{{Source: "workspace", ID: 7, At: at, What: "sender_domains", Which: "mail.example.com", Operation: "changed", Changes: []byte(`{"daily_cap":{"old":1,"new":2}}`), WhoKind: "user"}},
			NextCursor: "next",
		}}
		rr := senderDomainGet(t, settingChangeMux(t, svc),
			"/api/settingChanges.list?workspace_id=ws-1&what=sender_domains&which=mail.example.com&who=user-1&from=2026-12-01T00:00:00Z&to=2026-12-15T00:00:00Z&cursor=abc&limit=25")
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		body := decodeBody(t, rr)
		assert.Equal(t, "next", body["next_cursor"])
		changes := body["changes"].([]interface{})
		require.Len(t, changes, 1)
		change := changes[0].(map[string]interface{})
		assert.Equal(t, "sender_domains", change["what"])
		assert.Equal(t, map[string]interface{}{"daily_cap": map[string]interface{}{"old": float64(1), "new": float64(2)}}, change["changes"])

		assert.Equal(t, "ws-1", svc.request.WorkspaceID)
		assert.Equal(t, "sender_domains", svc.request.What)
		assert.Equal(t, "mail.example.com", svc.request.Which)
		assert.Equal(t, "user-1", svc.request.Who)
		assert.Equal(t, "abc", svc.request.Cursor)
		assert.Equal(t, 25, svc.request.Limit)
		require.NotNil(t, svc.request.From)
		require.NotNil(t, svc.request.To)
		assert.True(t, svc.request.From.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)))
	})

	t.Run("an empty page is a list and not a null", func(t *testing.T) {
		svc := &fakeSettingChangeService{page: &domain.SettingChangePage{Changes: []domain.SettingChange{}}}
		rr := senderDomainGet(t, settingChangeMux(t, svc), "/api/settingChanges.list?workspace_id=ws-1")
		require.Equal(t, http.StatusOK, rr.Code)
		assert.Equal(t, []interface{}{}, decodeBody(t, rr)["changes"])
	})

	t.Run("a request that is not right is a 400", func(t *testing.T) {
		svc := &fakeSettingChangeService{page: &domain.SettingChangePage{}}
		for _, url := range []string{
			"/api/settingChanges.list",
			"/api/settingChanges.list?workspace_id=ws-1&limit=abc",
			"/api/settingChanges.list?workspace_id=ws-1&limit=0",
			"/api/settingChanges.list?workspace_id=ws-1&from=yesterday",
			"/api/settingChanges.list?workspace_id=ws-1&to=2026-12-31",
		} {
			rr := senderDomainGet(t, settingChangeMux(t, svc), url)
			assert.Equal(t, http.StatusBadRequest, rr.Code, url)
		}
	})

	t.Run("the service's own answers", func(t *testing.T) {
		for name, tc := range map[string]struct {
			err  error
			want int
		}{
			"invalid":                   {domain.NewValidationError("limit must be between 1 and 200"), http.StatusBadRequest},
			"forbidden":                 {domain.NewPermissionError(domain.PermissionResourceWorkspace, domain.PermissionTypeRead, "no"), http.StatusForbidden},
			"broken":                    {errors.New("database gone"), http.StatusInternalServerError},
			"the record refused a save": {&pq.Error{Code: pq.ErrorCode(schema.SettingChangeFailureState)}, http.StatusInternalServerError},
		} {
			svc := &fakeSettingChangeService{err: tc.err}
			rr := senderDomainGet(t, settingChangeMux(t, svc), "/api/settingChanges.list?workspace_id=ws-1")
			assert.Equal(t, tc.want, rr.Code, name)
		}
	})

	t.Run("only a read", func(t *testing.T) {
		svc := &fakeSettingChangeService{page: &domain.SettingChangePage{}}
		req := httptest.NewRequest(http.MethodPost, "/api/settingChanges.list?workspace_id=ws-1", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, senderDomainJWTSecret, "user-1"))
		rr := httptest.NewRecorder()
		settingChangeMux(t, svc).ServeHTTP(rr, req)
		assert.Equal(t, http.StatusMethodNotAllowed, rr.Code)

		rr = httptest.NewRecorder()
		settingChangeMux(t, svc).ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/settingChanges.list?workspace_id=ws-1", nil))
		assert.Equal(t, http.StatusUnauthorized, rr.Code, "no token, no record")
	})
}

// A save the record refused is answered with a clear sentence by every handler that uses the common answer.
func TestWriteServiceError_ASaveTheRecordRefused(t *testing.T) {
	rr := httptest.NewRecorder()
	wrapped := errors.Join(errors.New("failed to update"), &pq.Error{Code: pq.ErrorCode(schema.SettingChangeFailureState), Message: "The change was not saved"})
	require.True(t, writeServiceError(rr, wrapped, "fallback"))
	assert.Equal(t, http.StatusInternalServerError, rr.Code)
	assert.Contains(t, rr.Body.String(), "could not be recorded in the record of changes")
	assert.Contains(t, rr.Body.String(), "Nothing was changed")
}
