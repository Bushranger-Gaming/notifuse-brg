package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// What the route says of a deletion that did not happen is true: "Nothing was changed" when the record refused it before anything was torn down,
// and what was removed when the deletion failed after that.
func TestWorkspaceHandler_Delete_SaysWhatWasRemoved(t *testing.T) {
	_, workspaceSvc, mux, secretKey, _ := setupTest(t)
	call := func(serviceErr error) (int, string) {
		workspaceSvc.EXPECT().DeleteWorkspace(gomock.Any(), "testid123").Return(serviceErr)
		body, err := json.Marshal(map[string]string{"id": "testid123"})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/workspaces.delete", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}

	status, body := call(domain.ErrRecordOfChangesCannotWrite)
	assert.Equal(t, http.StatusInternalServerError, status)
	assert.Contains(t, body, "Nothing was changed")

	for name, cause := range map[string]error{
		"a refused save": &pq.Error{Code: pq.ErrorCode(schema.SettingChangeFailureState), Message: "The change was not saved: Nothing was changed."},
		"rows locked":    fmt.Errorf("rows: %w", &pq.Error{Code: "55P03"}),
		"anything else":  errors.New("the drop failed"),
	} {
		status, body = call(&domain.WorkspaceDeletionIncompleteError{WorkspaceID: "testid123", Integrations: 2, Err: cause})
		assert.Equal(t, http.StatusInternalServerError, status, name)
		assert.Contains(t, body, "2 removed", name)
		assert.Contains(t, body, "delete the workspace again", name)
		assert.NotContains(t, body, "Nothing was changed", "%s: it would be false", name)
	}
}
