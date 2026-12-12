package service

import (
	"context"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Results of a mailbox check are set by an API key (the checker) or a workspace owner, nobody else.
func TestContactService_SetEmailChecks_WhoMay(t *testing.T) {
	ctx := context.Background()
	checks := []domain.EmailCheckWrite{{Email: "a@example.com", Status: "valid"}}
	write := domain.UserPermissions{domain.PermissionResourceContacts: {Write: true}}
	read := domain.UserPermissions{domain.PermissionResourceContacts: {Read: true}}
	key, person := &domain.User{Type: domain.UserTypeAPIKey}, &domain.User{Type: domain.UserTypeUser}

	for name, c := range map[string]struct {
		user *domain.User
		role string
		may  domain.UserPermissions
		ok   bool
	}{
		"an API key":                       {key, "member", write, true},
		"an API key that may only read":    {key, "member", read, false},
		"an owner":                         {person, "owner", write, true},
		"a member who may write contacts":  {person, "member", write, false},
		"a caller whose kind is not known": {nil, "member", write, false},
	} {
		t.Run(name, func(t *testing.T) {
			service, repo, _, auth, _, _, _, _, _, _, _, _, _ := createContactServiceWithMocks(gomock.NewController(t))
			auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws").Return(ctx, c.user, &domain.UserWorkspace{Role: c.role, Permissions: c.may}, nil)
			want := &domain.SetEmailChecksResult{Checks: 1, Updated: 1}
			if c.ok {
				repo.EXPECT().SetEmailChecks(gomock.Any(), "ws", checks).Return(want, nil)
			}
			got, err := service.SetEmailChecks(ctx, "ws", checks)
			if !c.ok {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}
