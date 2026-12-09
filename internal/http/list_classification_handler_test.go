package http

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
