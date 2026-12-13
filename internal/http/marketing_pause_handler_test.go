package http

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
)

func TestMarketingPauseHandler(t *testing.T) {
	waiting := 312
	for _, c := range []struct {
		name, method, target, body string
		expect                     func(s *mocks.MockMarketingPauseServiceMockRecorder)
		code                       int
		contains                   string
	}{
		{"pause", http.MethodPost, "/api/marketingPause.set", `{"workspace_id":"ws","on":true,"reason":"x"}`, func(s *mocks.MockMarketingPauseServiceMockRecorder) {
			on := true
			s.Set(gomock.Any(), domain.SetMarketingPauseRequest{WorkspaceID: "ws", On: &on, Reason: "x"}).Return(&domain.MarketingPauseAnswer{On: true, Waiting: &waiting}, nil)
		}, 200, `"waiting":312`},
		{"refused words", http.MethodPost, "/api/marketingPause.set", `{"workspace_id":"ws"}`, func(s *mocks.MockMarketingPauseServiceMockRecorder) {
			s.Set(gomock.Any(), gomock.Any()).Return(nil, domain.NewValidationError("on is required"))
		}, 400, "on is required"},
		{"not an owner", http.MethodPost, "/api/marketingPause.set", `{"workspace_id":"ws","on":true}`, func(s *mocks.MockMarketingPauseServiceMockRecorder) {
			s.Set(gomock.Any(), gomock.Any()).Return(nil, &domain.ErrUnauthorized{Message: "Only workspace owners"})
		}, 403, "Only workspace owners"},
		{"a fault says no detail", http.MethodPost, "/api/marketingPause.set", `{"workspace_id":"ws","on":true}`, func(s *mocks.MockMarketingPauseServiceMockRecorder) {
			s.Set(gomock.Any(), gomock.Any()).Return(nil, errors.New("dial tcp 10.0.0.1"))
		}, 500, "Failed to pause or resume"},
		{"no body", http.MethodPost, "/api/marketingPause.set", `nonsense`, nil, 400, "Invalid request body"},
		{"set is a POST", http.MethodGet, "/api/marketingPause.set", "", nil, 405, ""},
		{"read", http.MethodGet, "/api/marketingPause.get?workspace_id=ws", "", func(s *mocks.MockMarketingPauseServiceMockRecorder) {
			s.Get(gomock.Any(), "ws", false).Return(&domain.MarketingPauseAnswer{}, nil)
		}, 200, `{"on":false,"by":"","by_name":"","reason":""}`},
		{"read with the count", http.MethodGet, "/api/marketingPause.get?workspace_id=ws&count=1", "", func(s *mocks.MockMarketingPauseServiceMockRecorder) {
			s.Get(gomock.Any(), "ws", true).Return(&domain.MarketingPauseAnswer{On: true, Waiting: &waiting}, nil)
		}, 200, `"waiting":312`},
		{"read without a workspace", http.MethodGet, "/api/marketingPause.get", "", nil, 400, "workspace_id is required"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			service := mocks.NewMockMarketingPauseService(ctrl)
			if c.expect != nil {
				c.expect(service.EXPECT())
			}
			log := pkgmocks.NewMockLogger(ctrl)
			log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
			log.EXPECT().Error(gomock.Any()).AnyTimes()
			mux := http.NewServeMux()
			NewMarketingPauseHandler(service, func() ([]byte, error) { return nightPauseSecret, nil }, log, false).RegisterRoutes(mux)
			rr := nightPauseDo(t, mux, httptest.NewRequest(c.method, c.target, strings.NewReader(c.body)))
			assert.Equal(t, c.code, rr.Code, rr.Body.String())
			assert.Contains(t, rr.Body.String(), c.contains)
			assert.NotContains(t, rr.Body.String(), "10.0.0.1")
		})
	}
	rr := httptest.NewRecorder()
	mux := http.NewServeMux()
	NewMarketingPauseHandler(nil, func() ([]byte, error) { return nightPauseSecret, nil }, nil, false).RegisterRoutes(mux)
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/marketingPause.get?workspace_id=ws", nil))
	assert.Equal(t, http.StatusUnauthorized, rr.Code)
}
