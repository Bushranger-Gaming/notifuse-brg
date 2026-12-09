package domain

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Tags are stored trimmed and lowercase, so a filter written as ?tags=VIP has to
// find them: the list requests normalise the filter the way the stored form is made.
func TestTagFilters_AreNormalisedLikeStoredTags(t *testing.T) {
	t.Run("broadcasts.list", func(t *testing.T) {
		var req GetBroadcastsRequest
		require.NoError(t, req.FromURLParams(url.Values{
			"workspace_id": {"ws-1"},
			"tags":         {"VIP", " Q4 ", "vip", ""},
		}))
		assert.Equal(t, []string{"vip", "q4"}, req.Tags)
	})

	t.Run("transactional.list", func(t *testing.T) {
		req := &ListTransactionalRequest{}
		require.NoError(t, req.FromURLParams(map[string][]string{
			"workspace_id": {"ws-1"},
			"tags":         {"AUTH", " Security ", "auth"},
		}))
		assert.Equal(t, []string{"auth", "security"}, req.Tags)
		assert.Equal(t, []string{"auth", "security"}, req.Filter["tags"])
	})

	t.Run("a filter of nothing but blanks is no filter", func(t *testing.T) {
		var broadcasts GetBroadcastsRequest
		require.NoError(t, broadcasts.FromURLParams(url.Values{"workspace_id": {"ws-1"}, "tags": {" ", ""}}))
		assert.Empty(t, broadcasts.Tags)

		transactional := &ListTransactionalRequest{}
		require.NoError(t, transactional.FromURLParams(map[string][]string{"workspace_id": {"ws-1"}, "tags": {" "}}))
		assert.Empty(t, transactional.Tags)
		assert.NotContains(t, transactional.Filter, "tags")
	})
}
