package http

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"

	"github.com/Notifuse/notifuse/internal/domain"
)

func TestContactHandler_SetEmailChecks(t *testing.T) {
	call := func(h *ContactHandler, method, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.handleSetEmailChecks(rec, httptest.NewRequest(method, "/api/contacts.setEmailChecks", strings.NewReader(body)))
		return rec
	}
	const body = `{"workspace_id":"ws1","checks":[{"email":"A@example.com","status":"invalid","reason":"mailbox_missing","checked_at":"2026-12-12T03:00:00Z"}]}`
	writes := []domain.EmailCheckWrite{{Email: "a@example.com", Status: "invalid", Reason: "mailbox_missing", Source: "smtp_probe", At: time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC)}}

	t.Run("answers what became of the results", func(t *testing.T) {
		service, _, h := setupContactHandlerTest(t)
		service.EXPECT().SetEmailChecks(gomock.Any(), "ws1", writes).Return(&domain.SetEmailChecksResult{Checks: 1, Updated: 1}, nil)
		rec := call(h, http.MethodPost, body)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.JSONEq(t, `{"checks":1,"updated":1,"unknown":0}`, rec.Body.String())
	})
	t.Run("a wrong request is refused and names no address", func(t *testing.T) {
		_, _, h := setupContactHandlerTest(t)
		assert.Equal(t, http.StatusMethodNotAllowed, call(h, http.MethodGet, "").Code)
		for _, wrong := range []string{`nope`, `{}`, `{"workspace_id":"ws1","checks":[]}`, `{"workspace_id":"ws1","checks":[{"email":"a@example.com","status":"fine","checked_at":"2026-12-12T03:00:00Z"}]}`,
			`{"workspace_id":"ws1","checks":[{"email":"a@example.com","status":"valid","checked_at":"yesterday a@example.com"}]}`} {
			rec := call(h, http.MethodPost, wrong)
			assert.Equal(t, http.StatusBadRequest, rec.Code, wrong)
			assert.NotContains(t, rec.Body.String(), "a@example.com")
		}
	})
	t.Run("who may not is told so, a fault is a server error", func(t *testing.T) {
		service, _, h := setupContactHandlerTest(t)
		service.EXPECT().SetEmailChecks(gomock.Any(), "ws1", writes).Return(nil, &domain.ErrUnauthorized{Message: "only a workspace owner or an API key can set email checks"})
		assert.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, call(h, http.MethodPost, body).Code)
		service.EXPECT().SetEmailChecks(gomock.Any(), "ws1", writes).Return(nil, errors.New("db down"))
		rec := call(h, http.MethodPost, body)
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.NotContains(t, rec.Body.String(), "db down")
	})
}
