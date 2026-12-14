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
		status, body = call(&domain.WorkspaceDeletionIncompleteError{WorkspaceID: "testid123", IntegrationsRemoved: 2, TasksRemoved: true, Err: cause})
		assert.Equal(t, http.StatusInternalServerError, status, name)
		assert.Contains(t, body, "2 integrations were removed", name)
		assert.Contains(t, body, "Its tasks were removed", name)
		assert.Contains(t, body, "Delete the workspace again", name)
		assert.NotContains(t, body, "Nothing was changed", "%s: it would be false", name)
	}

	// G4. It names what failed, and does not say what was not done.
	status, body = call(&domain.WorkspaceDeletionIncompleteError{
		WorkspaceID: "testid123", IntegrationsRemoved: 1, IntegrationsKept: []string{"Zap (z1)"}, ProviderResourcesLeft: []string{"SES (ses1)"}, Err: errors.New("the drop failed"),
	})
	assert.Equal(t, http.StatusInternalServerError, status)
	assert.Contains(t, body, "1 integration was removed")
	assert.Contains(t, body, "The resources at the provider of SES (ses1) could not be removed and are still there")
	assert.Contains(t, body, "The integration Zap (z1) could not be removed and is still in the workspace")
	assert.Contains(t, body, "Its tasks could not be removed")
	assert.NotContains(t, body, "Its tasks were removed")
	assert.NotContains(t, body, "with the resources they own at their providers")

	// G4. A workspace that was gone when it was dropped, after the cleanup, is told the same way, with its own reason and its own next step.
	status, body = call(&domain.WorkspaceDeletionIncompleteError{WorkspaceID: "testid123", TasksRemoved: true, Err: &domain.ErrWorkspaceNotFound{WorkspaceID: "testid123"}})
	assert.Equal(t, http.StatusInternalServerError, status)
	assert.Contains(t, body, "it was not found when it was dropped")
	assert.Contains(t, body, "Its tasks were removed")
	assert.Contains(t, body, "it may be gone already")
	assert.NotContains(t, body, "Delete the workspace again")

	// H3. A workspace that is gone has no integration still in it.
	status, body = call(&domain.WorkspaceDeletionIncompleteError{
		WorkspaceID: "testid123", IntegrationsKept: []string{"Zap (z1)"}, TasksRemoved: true, Err: &domain.ErrWorkspaceNotFound{WorkspaceID: "testid123"},
	})
	assert.Equal(t, http.StatusInternalServerError, status)
	assert.Contains(t, body, "The integration Zap (z1) could not be removed before the workspace was deleted")
	assert.NotContains(t, body, "still in the workspace")
}
