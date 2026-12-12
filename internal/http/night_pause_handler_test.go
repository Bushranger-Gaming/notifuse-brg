package http

import (
	"bytes"
	"encoding/json"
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

// nightPauseSecret is the JWT secret of the handler tests.
var nightPauseSecret = []byte("night-pause-test-secret")

// nightPauseMux builds the handler over the mock service.
func nightPauseMux(t *testing.T, service domain.NightPauseService) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	log := pkgmocks.NewMockLogger(gomock.NewController(t))
	NewNightPauseHandler(service, func() ([]byte, error) { return nightPauseSecret, nil }, log, false).RegisterRoutes(mux)
	return mux
}

// nightPauseDo serves one request as the test's user.
func nightPauseDo(t *testing.T, mux *http.ServeMux, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	req.Header.Set("Authorization", "Bearer "+createTestToken(t, nightPauseSecret, "user-1"))
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	return rr
}

func TestNightPauseHandler_Set(t *testing.T) {
	t.Run("a write answers its own setting and the in-force value, and nothing else", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		service := mocks.NewMockNightPauseService(ctrl)
		mux := nightPauseMux(t, service)

		service.EXPECT().Set(gomock.Any(), domain.SetNightPauseRequest{
			WorkspaceID: "ws-1", Kind: domain.NightPauseKindAutomation, ID: "flow-1", Mode: domain.NightPauseModeNever,
		}, "").Return(domain.SetNightPauseAnswer{
			NightPause: domain.NightPauseSetting{Mode: domain.NightPauseModeNever},
			InForce:    domain.NightPauseState{Mode: domain.NightPauseModeNever, Source: domain.NightPauseSourceCampaign},
		}, nil)

		body, err := json.Marshal(map[string]string{
			"workspace_id": "ws-1", "kind": "automation", "id": "flow-1", "mode": "never",
		})
		require.NoError(t, err)
		rr := httptest.NewRecorder()
		rr = nightPauseDo(t, mux, httptest.NewRequest(http.MethodPost, "/api/nightPause.set", bytes.NewReader(body)))

		assert.Equal(t, http.StatusOK, rr.Code)
		var answer struct {
			NightPause domain.NightPauseSetting `json:"night_pause"`
			InForce    domain.NightPauseState   `json:"night_pause_in_force"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &answer))
		assert.Equal(t, domain.NightPauseSetting{Mode: domain.NightPauseModeNever}, answer.NightPause)
		assert.Equal(t, domain.NightPauseSourceCampaign, answer.InForce.Source)
		// The answer carries the setting's shape only: no kind, no ref, no updated_by.
		var raw map[string]interface{}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &raw))
		own, ok := raw["night_pause"].(map[string]interface{})
		require.True(t, ok)
		for _, key := range []string{"kind", "ref", "updated_at", "updated_by"} {
			assert.NotContains(t, own, key, "night_pause answers the setting, not the table row")
		}
	})

	t.Run("an unknown flow is a 404, and a bad body a 400", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		service := mocks.NewMockNightPauseService(ctrl)
		mux := nightPauseMux(t, service)

		service.EXPECT().Set(gomock.Any(), gomock.Any(), "").Return(domain.SetNightPauseAnswer{}, &domain.ErrNotFound{Entity: "automation", ID: "no-flow"})
		rr := httptest.NewRecorder()
		rr = nightPauseDo(t, mux, httptest.NewRequest(http.MethodPost, "/api/nightPause.set",
			bytes.NewReader([]byte(`{"workspace_id":"ws-1","kind":"automation","id":"no-flow","mode":"never"}`))))
		assert.Equal(t, http.StatusNotFound, rr.Code)

		rr = httptest.NewRecorder()
		rr = nightPauseDo(t, mux, httptest.NewRequest(http.MethodPost, "/api/nightPause.set",
			bytes.NewReader([]byte(`{"workspace_id":"ws-1","kind":"automation","id":"flow-1","mode":"hours","from":"03:00","to":"03:00"}`))))
		assert.Equal(t, http.StatusBadRequest, rr.Code)
		assert.Contains(t, rr.Body.String(), "The pause must end at another time than it starts")
	})
}

func TestNightPauseHandler_List(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	service := mocks.NewMockNightPauseService(ctrl)
	mux := nightPauseMux(t, service)

	service.EXPECT().List(gomock.Any(), "ws-1").Return(domain.NightPauseListAnswer{
		Workspace: domain.NightPauseWorkspaceAnswer{Rule: domain.DefaultNightPauseRule()},
		Items:     []domain.NightPauseListItem{},
	}, nil)

	rr := httptest.NewRecorder()
	rr = nightPauseDo(t, mux, httptest.NewRequest(http.MethodGet, "/api/nightPause.list?workspace_id=ws-1", nil))
	assert.Equal(t, http.StatusOK, rr.Code)
	var answer domain.NightPauseListAnswer
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &answer))
	assert.Equal(t, domain.DefaultNightPauseRule(), answer.Workspace.Rule)

	rr = httptest.NewRecorder()
	rr = nightPauseDo(t, mux, httptest.NewRequest(http.MethodGet, "/api/nightPause.list", nil))
	assert.Equal(t, http.StatusBadRequest, rr.Code)
}
