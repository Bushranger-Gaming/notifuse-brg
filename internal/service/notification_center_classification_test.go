package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/pkg/crypto"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A list's category and tags are the operator's own filing: they can say things like
// "churn-risk" or "vip-whales". The player-facing preferences response lists the
// public lists and must not carry them, whatever the stored row holds.
func TestNotificationCenterService_GetContactPreferences_PublicListsCarryNoClassification(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockContactRepo := mocks.NewMockContactRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockListRepo := mocks.NewMockListRepository(ctrl)
	service := NewNotificationCenterService(mockContactRepo, mockWorkspaceRepo, mockListRepo, pkgmocks.NewMockLogger(ctrl))

	email := "user@example.com"
	stored := []*domain.List{
		{ID: "news", Name: "News", Description: "Monthly news", IsPublic: true, Category: "retention", Tags: []string{"churn-risk", "vip"}},
		{ID: "internal", Name: "Internal", IsPublic: false, Category: "ops", Tags: []string{"staff"}},
	}

	mockWorkspaceRepo.EXPECT().GetByID(gomock.Any(), "workspace-123").Return(&domain.Workspace{
		ID:       "workspace-123",
		Settings: domain.WorkspaceSettings{SecretKey: "test-secret-key"},
	}, nil)
	mockContactRepo.EXPECT().GetContactByEmail(gomock.Any(), "workspace-123", email).Return(&domain.Contact{Email: email}, nil)
	mockListRepo.EXPECT().GetLists(gomock.Any(), "workspace-123").Return(stored, nil)

	resp, err := service.GetContactPreferences(context.Background(), "workspace-123", email,
		crypto.ComputeHMAC256([]byte(email), "test-secret-key"))
	require.NoError(t, err)

	require.Len(t, resp.PublicLists, 1)
	public := resp.PublicLists[0]
	assert.Equal(t, "news", public.ID)
	assert.Equal(t, "News", public.Name)
	assert.Equal(t, "Monthly news", public.Description, "what the player needs is still there")
	assert.Empty(t, public.Category)
	assert.Empty(t, public.Tags)

	// The stored rows are shared with the repository's callers: they are not edited.
	assert.Equal(t, "retention", stored[0].Category)
	assert.Equal(t, []string{"churn-risk", "vip"}, stored[0].Tags)

	// On the wire the keys are not there at all, not merely empty.
	raw, err := json.Marshal(resp)
	require.NoError(t, err)
	var wire struct {
		PublicLists []map[string]interface{} `json:"public_lists"`
	}
	require.NoError(t, json.Unmarshal(raw, &wire))
	require.Len(t, wire.PublicLists, 1)
	assert.NotContains(t, wire.PublicLists[0], "category")
	assert.NotContains(t, wire.PublicLists[0], "tags")
	assert.NotContains(t, string(raw), "churn-risk")
	assert.NotContains(t, string(raw), "retention")
}
