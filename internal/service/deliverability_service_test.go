package service

import (
	"context"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

type deliverabilityRepoStub struct {
	reenable func(context.Context, string, string, string) error
}

func (s *deliverabilityRepoStub) DailyStats(context.Context, string, domain.DeliverabilityStatsParams) ([]domain.DeliverabilityDay, error) {
	return nil, nil
}
func (s *deliverabilityRepoStub) TopBounceReasons(context.Context, string, domain.DeliverabilityStatsParams, int) ([]domain.BounceReasonCount, error) {
	return nil, nil
}
func (s *deliverabilityRepoStub) ListSuppressed(context.Context, string, domain.SuppressedListParams) (*domain.SuppressedListResult, error) {
	return nil, nil
}
func (s *deliverabilityRepoStub) ReenableBounced(ctx context.Context, workspaceID, email, listID string) error {
	if s.reenable == nil {
		return nil
	}
	return s.reenable(ctx, workspaceID, email, listID)
}

func TestDeliverabilityService_ReenableBounced(t *testing.T) {
	t.Run("requires the same list and contact write permissions and audits the transition", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		auth := mocks.NewMockAuthService(ctrl)
		member := &domain.UserWorkspace{
			WorkspaceID: "ws-1",
			Role:        "member",
			Permissions: domain.UserPermissions{
				domain.PermissionResourceLists:    {Write: true},
				domain.PermissionResourceContacts: {Write: true},
			},
		}
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws-1").
			DoAndReturn(func(ctx context.Context, _ string) (context.Context, *domain.User, *domain.UserWorkspace, error) {
				user := &domain.User{ID: "u-1", Email: "staff@example.com", Name: "Staff"}
				domain.AuditFromContext(ctx).SetActor(user, member, false)
				return ctx, user, member, nil
			})

		called := false
		repo := &deliverabilityRepoStub{reenable: func(_ context.Context, workspaceID, email, listID string) error {
			called = true
			assert.Equal(t, "ws-1", workspaceID)
			assert.Equal(t, "player@example.com", email)
			assert.Equal(t, "list-1", listID)
			return nil
		}}
		svc := NewDeliverabilityService(repo, auth, pkgmocks.NewMockLogger(ctrl))
		record := domain.NewAuditRecord("127.0.0.1", "test", "request-1")
		ctx := domain.WithAuditRecord(context.Background(), record)

		require.NoError(t, svc.ReenableBounced(ctx, "ws-1", "Player@Example.com", "list-1"))
		assert.True(t, called)
		log, skipped := record.Finalize(200)
		assert.False(t, skipped)
		assert.Equal(t, "ws-1", log.WorkspaceID)
		assert.Equal(t, "staff@example.com", log.ActorEmail)
		assert.Equal(t, domain.AuditTargetContact, log.TargetType)
		assert.Equal(t, "player@example.com", log.TargetID)
		assert.Equal(t, "list-1", log.Metadata["list_id"])
		assert.Equal(t, domain.ContactListStatusBounced, log.Changes["status"].Old)
		assert.Equal(t, domain.ContactListStatusActive, log.Changes["status"].New)
	})

	for name, permissions := range map[string]domain.UserPermissions{
		"list write": {
			domain.PermissionResourceContacts: {Write: true},
		},
		"contact write": {
			domain.PermissionResourceLists: {Write: true},
		},
	} {
		t.Run("refuses missing "+name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			auth := mocks.NewMockAuthService(ctrl)
			auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws-1").
				Return(context.Background(), &domain.User{}, &domain.UserWorkspace{Permissions: permissions}, nil)
			repo := &deliverabilityRepoStub{reenable: func(context.Context, string, string, string) error {
				t.Fatal("repository must not be called without permission")
				return nil
			}}
			svc := NewDeliverabilityService(repo, auth, pkgmocks.NewMockLogger(ctrl))

			err := svc.ReenableBounced(context.Background(), "ws-1", "player@example.com", "list-1")
			var permission *domain.PermissionError
			require.ErrorAs(t, err, &permission)
		})
	}

	t.Run("propagates a non-bounced refusal", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		auth := mocks.NewMockAuthService(ctrl)
		permissions := domain.UserPermissions{
			domain.PermissionResourceLists:    {Write: true},
			domain.PermissionResourceContacts: {Write: true},
		}
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws-1").
			Return(context.Background(), &domain.User{}, &domain.UserWorkspace{Permissions: permissions}, nil)
		repo := &deliverabilityRepoStub{reenable: func(context.Context, string, string, string) error {
			return &domain.SuppressionReenableRefused{Status: domain.ContactListStatusUnsubscribed}
		}}
		svc := NewDeliverabilityService(repo, auth, pkgmocks.NewMockLogger(ctrl))

		err := svc.ReenableBounced(context.Background(), "ws-1", "player@example.com", "list-1")
		var refused *domain.SuppressionReenableRefused
		require.ErrorAs(t, err, &refused)
	})
}
