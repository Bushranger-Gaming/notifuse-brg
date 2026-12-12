package service

import (
	"context"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// countingStager counts what reaches the pipeline.
type countingStager struct{ calls int }

func (s *countingStager) StageAuthorized(context.Context, string, VerifiedStageInput) (*domain.EmailValidationStageResult, error) {
	s.calls++
	return &domain.EmailValidationStageResult{}, nil
}

// The verified upload asks what the plain import asks: write access to contacts, and to lists when
// the people are put on lists. Without it nothing is staged.
func TestContactService_StageVerifiedImport_Permissions(t *testing.T) {
	rw := domain.ResourcePermissions{Read: true, Write: true}
	ro := domain.ResourcePermissions{Read: true}
	for _, tt := range []struct {
		name            string
		contacts, lists domain.ResourcePermissions
		listIDs         []string
		refused         domain.PermissionResource
	}{
		{"contacts and lists", rw, rw, []string{"newsletter"}, ""},
		{"no list named, no write access to lists", rw, ro, nil, ""},
		{"lists named, no write access to lists", rw, ro, []string{"newsletter"}, domain.PermissionResourceLists},
		{"no write access to contacts", ro, rw, nil, domain.PermissionResourceContacts},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			svc, _, _, auth, _, _, _, _, _, _, _, _, _ := createContactServiceWithMocks(ctrl)
			stager := &countingStager{}
			svc.SetVerifiedStager(stager)
			ctx := context.Background()
			auth.EXPECT().AuthenticateUserForWorkspace(ctx, "ws").Return(ctx, &domain.User{ID: "u1"}, &domain.UserWorkspace{
				UserID: "u1", WorkspaceID: "ws", Role: "member",
				Permissions: domain.UserPermissions{domain.PermissionResourceContacts: tt.contacts, domain.PermissionResourceLists: tt.lists},
			}, nil)
			_, err := svc.StageVerifiedImport(ctx, "ws", []*domain.Contact{{Email: "a@example.test"}}, tt.listIDs, domain.VerifiedImportOptions{})
			if tt.refused == "" {
				require.NoError(t, err)
				assert.Equal(t, 1, stager.calls)
				return
			}
			var refused *domain.PermissionError
			require.ErrorAs(t, err, &refused)
			assert.Equal(t, tt.refused, refused.Resource)
			assert.Zero(t, stager.calls, "nothing is staged")
		})
	}
}
