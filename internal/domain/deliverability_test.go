package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReenableSuppressedRequestValidate(t *testing.T) {
	req := ReenableSuppressedRequest{
		WorkspaceID: "ws-1",
		Email:       " Player@Example.com ",
		ListID:      "list-1",
	}
	require.NoError(t, req.Validate())
	assert.Equal(t, "player@example.com", req.Email)

	for name, invalid := range map[string]ReenableSuppressedRequest{
		"workspace": {Email: "player@example.com", ListID: "list-1"},
		"email":     {WorkspaceID: "ws-1", ListID: "list-1"},
		"bad email": {WorkspaceID: "ws-1", Email: "not-an-email", ListID: "list-1"},
		"list":      {WorkspaceID: "ws-1", Email: "player@example.com"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Error(t, invalid.Validate())
		})
	}
}
