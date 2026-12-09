package domain

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A list answers its category and tags to the console, and leaves the keys out
// altogether when it has none: that is what lets the player-facing responses (which
// clear them) carry no trace of the operator's filing.
func TestList_JSONCategoryAndTagsAreOmittedWhenEmpty(t *testing.T) {
	decode := func(t *testing.T, list List) map[string]interface{} {
		t.Helper()
		raw, err := json.Marshal(list)
		require.NoError(t, err)
		var out map[string]interface{}
		require.NoError(t, json.Unmarshal(raw, &out))
		return out
	}

	filed := decode(t, List{ID: "news", Name: "News", Category: "promo", Tags: []string{"vip"}})
	assert.Equal(t, "promo", filed["category"])
	assert.Equal(t, []interface{}{"vip"}, filed["tags"])

	unfiled := decode(t, List{ID: "news", Name: "News"})
	assert.NotContains(t, unfiled, "category")
	assert.NotContains(t, unfiled, "tags")
}

// The blog's public subscription form is built from a projection of the public
// lists; it must stay limited to what a visitor needs, whatever a list is filed under.
func TestBlogTemplateData_PublicListsCarryNoClassification(t *testing.T) {
	req := BlogTemplateDataRequest{
		Workspace: &Workspace{ID: "ws1", Name: "WS"},
		PublicLists: []*List{
			{ID: "news", Name: "News", Description: "Monthly", IsPublic: true, Category: "retention", Tags: []string{"churn-risk"}},
		},
	}
	data, err := BuildBlogTemplateData(req)
	require.NoError(t, err)

	lists, ok := data["public_lists"].([]map[string]interface{})
	require.True(t, ok)
	require.Len(t, lists, 1)
	assert.Equal(t, map[string]interface{}{"id": "news", "name": "News", "description": "Monthly"}, lists[0])
}
