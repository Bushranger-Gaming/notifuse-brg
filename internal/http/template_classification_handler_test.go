package http_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Invalid tags on a template are the client's mistake: 400, and the service is never
// reached (no service expectation is set, so reaching it fails the test).
func TestTemplateHandler_TagsAreValidatedBeforeTheService(t *testing.T) {
	tags21 := make([]string, 21)
	for i := range tags21 {
		tags21[i] = fmt.Sprintf("tag%d", i)
	}

	body := func(tags []string) map[string]interface{} {
		return map[string]interface{}{
			"workspace_id": "workspace123",
			"id":           "tmpl_abc",
			"name":         "Welcome",
			"channel":      "email",
			"category":     "transactional",
			"email":        createTestEmailTemplate(),
			"tags":         tags,
		}
	}

	for _, endpoint := range []string{"create", "update"} {
		t.Run(endpoint+": 21 tags", func(t *testing.T) {
			_, _, serverURL, secretKey, cleanup := setupTemplateHandlerTest(t)
			defer cleanup()

			resp := sendRequest(t, http.MethodPost, fmt.Sprintf("%s/api/templates.%s", serverURL, endpoint), createTestToken(secretKey), body(tags21))
			defer func() { _ = resp.Body.Close() }()

			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		})
	}
}
