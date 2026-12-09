package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// lists.update changing only is_public keeps the stored category and tags: the
// body goes through the real request decoder and validator, then the real service,
// and the row handed to the repository carries what was stored.
func TestListService_UpdateList_ClassificationIsAPatch(t *testing.T) {
	ctx := context.Background()
	workspaceID := "ws1"
	userWorkspace := &domain.UserWorkspace{
		UserID:      "user123",
		WorkspaceID: workspaceID,
		Role:        "member",
		Permissions: domain.UserPermissions{domain.PermissionResourceLists: {Read: true, Write: true}},
	}

	newService := func(t *testing.T) (*ListService, *mocks.MockListRepository) {
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)
		repo := mocks.NewMockListRepository(ctrl)
		auth := mocks.NewMockAuthService(ctrl)
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		cache := pkgmocks.NewMockCache(ctrl)
		cache.EXPECT().Clear().AnyTimes()
		svc := NewListService(repo, mocks.NewMockWorkspaceRepository(ctrl), mocks.NewMockContactListRepository(ctrl),
			mocks.NewMockContactRepository(ctrl), mocks.NewMockMessageHistoryRepository(ctrl), auth,
			mocks.NewMockEmailServiceInterface(ctrl), pkgmocks.NewMockLogger(ctrl), "https://api.example.com", cache)
		return svc, repo
	}

	// update runs a lists.update body through decode, validate and the service.
	update := func(t *testing.T, svc *ListService, extra string) (*domain.List, error) {
		t.Helper()
		body := `{"workspace_id":"ws1","id":"list1","name":"News","is_double_optin":false,"is_public":false` + extra + `}`
		var req domain.UpdateListRequest
		require.NoError(t, json.Unmarshal([]byte(body), &req))
		list, wsID, err := req.Validate()
		require.NoError(t, err)
		return list, svc.UpdateList(ctx, wsID, list)
	}

	stored := &domain.List{ID: "list1", Name: "News", IsPublic: true, Category: "promo", Tags: []string{"vip", "q4"}}

	t.Run("changing only is_public keeps the stored category and tags", func(t *testing.T) {
		svc, repo := newService(t)
		repo.EXPECT().GetListByID(gomock.Any(), workspaceID, "list1").Return(stored, nil)
		repo.EXPECT().UpdateList(gomock.Any(), workspaceID, gomock.Any()).DoAndReturn(
			func(_ context.Context, _ string, l *domain.List) error {
				assert.False(t, l.IsPublic, "the change that was asked for is written")
				assert.Equal(t, "promo", l.Category)
				assert.Equal(t, []string{"vip", "q4"}, l.Tags)
				return nil
			})

		list, err := update(t, svc, ``)
		require.NoError(t, err)
		assert.Equal(t, "promo", list.Category, "the answer shows what is stored")
		assert.Equal(t, []string{"vip", "q4"}, list.Tags)
	})

	t.Run("naming only the category keeps the stored tags", func(t *testing.T) {
		svc, repo := newService(t)
		repo.EXPECT().GetListByID(gomock.Any(), workspaceID, "list1").Return(stored, nil)
		repo.EXPECT().UpdateList(gomock.Any(), workspaceID, gomock.Any()).DoAndReturn(
			func(_ context.Context, _ string, l *domain.List) error {
				assert.Equal(t, "launch", l.Category)
				assert.Equal(t, []string{"vip", "q4"}, l.Tags)
				return nil
			})

		_, err := update(t, svc, `,"category":"launch"`)
		require.NoError(t, err)
	})

	t.Run("an explicit empty category and empty tags clear them, without reading the row", func(t *testing.T) {
		svc, repo := newService(t)
		// No GetListByID expectation: nothing was omitted, so nothing is merged.
		repo.EXPECT().UpdateList(gomock.Any(), workspaceID, gomock.Any()).DoAndReturn(
			func(_ context.Context, _ string, l *domain.List) error {
				assert.Empty(t, l.Category)
				assert.Empty(t, l.Tags)
				return nil
			})

		_, err := update(t, svc, `,"category":"","tags":[]`)
		require.NoError(t, err)
	})

	t.Run("a list that no longer exists is reported as not found", func(t *testing.T) {
		svc, repo := newService(t)
		repo.EXPECT().GetListByID(gomock.Any(), workspaceID, "list1").Return(nil, &domain.ErrListNotFound{})

		_, err := update(t, svc, ``)
		var notFound *domain.ErrListNotFound
		require.True(t, errors.As(err, &notFound), "got %v", err)
	})
}
