package domain

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tagsOf returns n distinct tags.
func tagsOf(n int) []string {
	tags := make([]string, n)
	for i := range tags {
		tags[i] = fmt.Sprintf("tag%d", i)
	}
	return tags
}

// The request validators are what the handlers map to HTTP 400. A classification
// that only the entity's own Validate refuses (inside the service) reaches the
// client as a 500, so every bound has to be enforced on the request.
func TestCreateListRequest_Validate_Classification(t *testing.T) {
	newRequest := func() CreateListRequest {
		return CreateListRequest{WorkspaceID: "ws1", ID: "list1", Name: "News"}
	}

	refused := []struct {
		name    string
		mutate  func(*CreateListRequest)
		message string
	}{
		{"category over 64 characters", func(r *CreateListRequest) { r.Category = strings.Repeat("c", 65) }, "category cannot exceed 64 characters"},
		{"21 tags", func(r *CreateListRequest) { r.Tags = tagsOf(21) }, "tags cannot exceed 20 entries"},
		{"a tag over 32 characters", func(r *CreateListRequest) { r.Tags = []string{strings.Repeat("t", 33)} }, "cannot exceed 32 characters"},
		{"the reserved filter sentinel as a category", func(r *CreateListRequest) { r.Category = " __NONE__ " }, "reserved"},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			req := newRequest()
			tc.mutate(&req)
			list, _, err := req.Validate()
			require.Error(t, err)
			assert.Nil(t, list)
			assert.Contains(t, err.Error(), "invalid create list request")
			assert.Contains(t, err.Error(), tc.message)
		})
	}

	t.Run("64 characters and 20 tags are the limit and pass", func(t *testing.T) {
		req := newRequest()
		req.Category = strings.Repeat("c", 64)
		req.Tags = tagsOf(20)
		list, _, err := req.Validate()
		require.NoError(t, err)
		assert.Len(t, list.Tags, 20)
	})

	t.Run("the stored form is the normalised one", func(t *testing.T) {
		req := newRequest()
		req.Category = "  Promo  "
		req.Tags = []string{" VIP ", "vip", "Q4", ""}
		list, _, err := req.Validate()
		require.NoError(t, err)
		assert.Equal(t, "Promo", list.Category)
		assert.Equal(t, []string{"vip", "q4"}, list.Tags)
	})

	t.Run("none sent is none stored", func(t *testing.T) {
		req := newRequest()
		list, _, err := req.Validate()
		require.NoError(t, err)
		assert.Empty(t, list.Category)
		assert.Empty(t, list.Tags)
	})
}

func TestUpdateListRequest_Validate_Classification(t *testing.T) {
	newRequest := func() UpdateListRequest {
		return UpdateListRequest{WorkspaceID: "ws1", ID: "list1", Name: "News"}
	}

	refused := []struct {
		name    string
		mutate  func(*UpdateListRequest)
		message string
	}{
		{"category over 64 characters", func(r *UpdateListRequest) { r.Category = strings.Repeat("c", 65) }, "category cannot exceed 64 characters"},
		{"21 tags", func(r *UpdateListRequest) { r.Tags = tagsOf(21) }, "tags cannot exceed 20 entries"},
		{"a tag over 32 characters", func(r *UpdateListRequest) { r.Tags = []string{strings.Repeat("t", 33)} }, "cannot exceed 32 characters"},
		{"the reserved filter sentinel as a category", func(r *UpdateListRequest) { r.Category = "__none__" }, "reserved"},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			req := newRequest()
			tc.mutate(&req)
			list, _, err := req.Validate()
			require.Error(t, err)
			assert.Nil(t, list)
			assert.Contains(t, err.Error(), "invalid update list request")
			assert.Contains(t, err.Error(), tc.message)
		})
	}

	t.Run("the stored form is the normalised one", func(t *testing.T) {
		req := newRequest()
		req.Category = "  Promo  "
		req.Tags = []string{" VIP ", "vip", "Q4"}
		list, _, err := req.Validate()
		require.NoError(t, err)
		assert.Equal(t, "Promo", list.Category)
		assert.Equal(t, []string{"vip", "q4"}, list.Tags)
	})
}

// The same bounds on the template requests. Templates carry tags only; their
// category stays the fixed TemplateCategory.
func TestTemplateRequests_Validate_Tags(t *testing.T) {
	newCreate := func() CreateTemplateRequest {
		return CreateTemplateRequest{
			WorkspaceID: "ws1", ID: "tpl1", Name: "Welcome", Channel: "email",
			Category: string(TemplateCategoryMarketing),
			Email: &EmailTemplate{
				SenderID: "sender1", Subject: "Hi", CompiledPreview: "<html>x</html>",
				VisualEditorTree: createValidMJMLBlock(),
			},
		}
	}
	newUpdate := func() UpdateTemplateRequest {
		c := newCreate()
		return UpdateTemplateRequest{
			WorkspaceID: c.WorkspaceID, ID: c.ID, Name: c.Name, Channel: c.Channel,
			Category: c.Category, Email: c.Email,
		}
	}

	refused := []struct {
		name    string
		tags    []string
		message string
	}{
		{"21 tags", tagsOf(21), "tags cannot exceed 20 entries"},
		{"a tag over 32 characters", []string{strings.Repeat("t", 33)}, "cannot exceed 32 characters"},
	}
	for _, tc := range refused {
		t.Run("create: "+tc.name, func(t *testing.T) {
			req := newCreate()
			req.Tags = tc.tags
			tpl, _, err := req.Validate()
			require.Error(t, err)
			assert.Nil(t, tpl)
			assert.Contains(t, err.Error(), "invalid create template request")
			assert.Contains(t, err.Error(), tc.message)
		})
		t.Run("update: "+tc.name, func(t *testing.T) {
			req := newUpdate()
			req.Tags = tc.tags
			tpl, _, err := req.Validate()
			require.Error(t, err)
			assert.Nil(t, tpl)
			assert.Contains(t, err.Error(), "invalid update template request")
			assert.Contains(t, err.Error(), tc.message)
		})
	}

	t.Run("create stores the normalised tags", func(t *testing.T) {
		req := newCreate()
		req.Tags = []string{" Welcome ", "welcome", "VIP"}
		tpl, _, err := req.Validate()
		require.NoError(t, err)
		assert.Equal(t, []string{"welcome", "vip"}, tpl.Tags)
	})

	// A nil tag list on an update is the service's "not part of this edit": the
	// request validator must not turn it into an empty list, which would clear them.
	t.Run("update keeps an omitted list nil and an explicit empty list empty", func(t *testing.T) {
		omitted := newUpdate()
		tpl, _, err := omitted.Validate()
		require.NoError(t, err)
		assert.Nil(t, tpl.Tags)

		cleared := newUpdate()
		cleared.Tags = []string{}
		tpl, _, err = cleared.Validate()
		require.NoError(t, err)
		assert.NotNil(t, tpl.Tags)
		assert.Empty(t, tpl.Tags)
	})

	t.Run("update stores the normalised tags", func(t *testing.T) {
		req := newUpdate()
		req.Tags = []string{" Welcome ", "VIP"}
		tpl, _, err := req.Validate()
		require.NoError(t, err)
		assert.Equal(t, []string{"welcome", "vip"}, tpl.Tags)
	})
}
