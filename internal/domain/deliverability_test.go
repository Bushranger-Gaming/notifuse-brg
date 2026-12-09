package domain

import (
	"fmt"
	"net/url"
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
	assert.Equal(t, []string{"list-1"}, req.ListIDs, "the single-list form is folded into list_ids")

	for name, invalid := range map[string]ReenableSuppressedRequest{
		"workspace":           {Email: "player@example.com", ListID: "list-1"},
		"email":               {WorkspaceID: "ws-1", ListID: "list-1"},
		"bad email":           {WorkspaceID: "ws-1", Email: "not-an-email", ListID: "list-1"},
		"list":                {WorkspaceID: "ws-1", Email: "player@example.com"},
		"only empty list ids": {WorkspaceID: "ws-1", Email: "player@example.com", ListIDs: []string{"", ""}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Error(t, invalid.Validate())
		})
	}
}

func TestReenableSuppressedRequestValidateListIDs(t *testing.T) {
	t.Run("keeps the lists it was given, once each, in order", func(t *testing.T) {
		req := ReenableSuppressedRequest{
			WorkspaceID: "ws-1",
			Email:       "player@example.com",
			ListIDs:     []string{"list-2", "list-1", "list-2", ""},
		}
		require.NoError(t, req.Validate())
		assert.Equal(t, []string{"list-2", "list-1"}, req.ListIDs)
	})

	t.Run("merges the single-list form with the array without repeating it", func(t *testing.T) {
		req := ReenableSuppressedRequest{
			WorkspaceID: "ws-1",
			Email:       "player@example.com",
			ListIDs:     []string{"list-1"},
			ListID:      "list-1",
		}
		require.NoError(t, req.Validate())
		assert.Equal(t, []string{"list-1"}, req.ListIDs)
	})

	t.Run("an empty array does not mean every list", func(t *testing.T) {
		req := ReenableSuppressedRequest{WorkspaceID: "ws-1", Email: "player@example.com", ListIDs: []string{}}
		err := req.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "list_ids is required")
	})

	t.Run("bounds how many lists one call may name", func(t *testing.T) {
		ids := make([]string, 0, maxReenableLists+1)
		for i := 0; i <= maxReenableLists; i++ {
			ids = append(ids, fmt.Sprintf("list-%d", i))
		}
		req := ReenableSuppressedRequest{WorkspaceID: "ws-1", Email: "player@example.com", ListIDs: ids}
		assert.Error(t, req.Validate())
		req.ListIDs = ids[:maxReenableLists]
		assert.NoError(t, req.Validate())
	})
}

func TestSuppressedListParamsGroup(t *testing.T) {
	var params SuppressedListParams
	require.NoError(t, params.FromQuery(url.Values{"workspace_id": {"ws-1"}, "status": {"suppressed"}, "group": {"email"}}))
	assert.Equal(t, SuppressedGroupByEmail, params.Group)

	var ungrouped SuppressedListParams
	require.NoError(t, ungrouped.FromQuery(url.Values{"workspace_id": {"ws-1"}}))
	assert.Empty(t, ungrouped.Group, "no group parameter keeps one row per address and list")

	var invalid SuppressedListParams
	err := invalid.FromQuery(url.Values{"workspace_id": {"ws-1"}, "group": {"list"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid group")
}
