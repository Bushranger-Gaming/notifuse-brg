package domain

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// lists.update replaces the list wholesale, except for the classification: a body
// that names no category (or no tags) keeps the stored one, like broadcasts and
// automations. What a body named — even an empty category or an empty tag list —
// replaces it.
func TestUpdateListRequest_ClassificationIsAPatch(t *testing.T) {
	decode := func(t *testing.T, extra string) *List {
		t.Helper()
		body := `{"workspace_id":"ws1","id":"list1","name":"News","is_double_optin":false,"is_public":true` + extra + `}`
		var req UpdateListRequest
		require.NoError(t, json.Unmarshal([]byte(body), &req))
		list, _, err := req.Validate()
		require.NoError(t, err)
		return list
	}

	t.Run("a body that names neither keeps both", func(t *testing.T) {
		list := decode(t, ``)
		assert.False(t, list.CategorySpecified())
		assert.False(t, list.TagsSpecified())
	})

	t.Run("a null counts as omitted", func(t *testing.T) {
		list := decode(t, `,"category":null,"tags":null`)
		assert.False(t, list.CategorySpecified())
		assert.False(t, list.TagsSpecified())
	})

	t.Run("an empty category and an empty tag list are a clear", func(t *testing.T) {
		list := decode(t, `,"category":"","tags":[]`)
		assert.True(t, list.CategorySpecified())
		assert.True(t, list.TagsSpecified())
		assert.Empty(t, list.Category)
		assert.Empty(t, list.Tags)
	})

	t.Run("the two keys are independent", func(t *testing.T) {
		onlyCategory := decode(t, `,"category":"promo"`)
		assert.True(t, onlyCategory.CategorySpecified())
		assert.False(t, onlyCategory.TagsSpecified())
		assert.Equal(t, "promo", onlyCategory.Category)

		onlyTags := decode(t, `,"tags":["vip"]`)
		assert.False(t, onlyTags.CategorySpecified())
		assert.True(t, onlyTags.TagsSpecified())
		assert.Equal(t, []string{"vip"}, onlyTags.Tags)
	})

	t.Run("a request assembled in Go has stated every field", func(t *testing.T) {
		req := UpdateListRequest{WorkspaceID: "ws1", ID: "list1", Name: "News"}
		list, _, err := req.Validate()
		require.NoError(t, err)
		assert.True(t, list.CategorySpecified())
		assert.True(t, list.TagsSpecified())
	})

	t.Run("a list built in Go specifies both", func(t *testing.T) {
		assert.True(t, (&List{ID: "list1", Name: "News"}).CategorySpecified())
		assert.True(t, (&List{ID: "list1", Name: "News"}).TagsSpecified())
	})
}
