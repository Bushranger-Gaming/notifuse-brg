package http

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
)

// An invalid category or tag list is the client's mistake: 400, and the service is
// never reached (no service expectation is set, so reaching it fails the test).
func TestListHandler_ClassificationIsValidatedBeforeTheService(t *testing.T) {
	tags21 := make([]string, 21)
	for i := range tags21 {
		tags21[i] = fmt.Sprintf(`"tag%d"`, i)
	}

	cases := []struct {
		name  string
		field string
	}{
		{"65-character category", `"category":"` + strings.Repeat("c", 65) + `"`},
		{"21 tags", `"tags":[` + strings.Join(tags21, ",") + `]`},
		{"a 33-character tag", `"tags":["` + strings.Repeat("t", 33) + `"]`},
	}

	for _, tc := range cases {
		t.Run("create: "+tc.name, func(t *testing.T) {
			_, _, handler := setupListHandlerTest(t)
			body := `{"workspace_id":"ws1","id":"list1","name":"News",` + tc.field + `}`

			rr := httptest.NewRecorder()
			handler.handleCreate(rr, httptest.NewRequest(http.MethodPost, "/api/lists.create", bytes.NewBufferString(body)))

			assert.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
			assert.Contains(t, rr.Body.String(), "invalid create list request")
		})

		t.Run("update: "+tc.name, func(t *testing.T) {
			_, _, handler := setupListHandlerTest(t)
			body := `{"workspace_id":"ws1","id":"list1","name":"News","is_double_optin":false,"is_public":true,` + tc.field + `}`

			rr := httptest.NewRecorder()
			handler.handleUpdate(rr, httptest.NewRequest(http.MethodPost, "/api/lists.update", bytes.NewBufferString(body)))

			assert.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
			assert.Contains(t, rr.Body.String(), "invalid update list request")
		})
	}
}

// sameListFields matches a *domain.List on what it serialises. An update body that
// names neither category nor tags leaves patch markers on the list (unexported, for
// the service), which the update cases that use this matcher do not pin; the patch
// tests in the domain and service packages do.
func sameListFields(want *domain.List) gomock.Matcher {
	return listFieldsMatcher{want: want}
}

type listFieldsMatcher struct{ want *domain.List }

func (m listFieldsMatcher) Matches(x interface{}) bool {
	got, ok := x.(*domain.List)
	if !ok {
		return false
	}
	gotJSON, gotErr := json.Marshal(got)
	wantJSON, wantErr := json.Marshal(m.want)
	return gotErr == nil && wantErr == nil && bytes.Equal(gotJSON, wantJSON)
}

func (m listFieldsMatcher) String() string {
	wantJSON, _ := json.Marshal(m.want)
	return "is a list serialising as " + string(wantJSON)
}

// lists.update answers the list it saved, and a body that names no category and no
// tags reaches the service marked so that the stored ones are kept.
func TestListHandler_HandleUpdate_UnnamedClassificationReachesTheServiceAsAPatch(t *testing.T) {
	cases := []struct {
		name          string
		extra         string
		wantCategory  bool
		wantTags      bool
		wantCatString string
	}{
		{"neither named", ``, false, false, ""},
		{"only the category named", `,"category":"promo"`, true, false, "promo"},
		{"only the tags named", `,"tags":["vip"]`, false, true, ""},
		{"both named empty", `,"category":"","tags":[]`, true, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mockService, _, handler := setupListHandlerTest(t)
			mockService.EXPECT().UpdateList(gomock.Any(), "ws1", gomock.Any()).DoAndReturn(
				func(_ context.Context, _ string, list *domain.List) error {
					assert.Equal(t, tc.wantCategory, list.CategorySpecified())
					assert.Equal(t, tc.wantTags, list.TagsSpecified())
					assert.Equal(t, tc.wantCatString, list.Category)
					return nil
				})

			body := `{"workspace_id":"ws1","id":"list1","name":"News","is_double_optin":false,"is_public":false` + tc.extra + `}`
			rr := httptest.NewRecorder()
			handler.handleUpdate(rr, httptest.NewRequest(http.MethodPost, "/api/lists.update", bytes.NewBufferString(body)))

			assert.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		})
	}
}
