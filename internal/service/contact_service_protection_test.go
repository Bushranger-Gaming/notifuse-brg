package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Who imports decides: a person's import goes through the protected write with the workspace's
// fields, the sync's key through the plain one. An import that cannot read the fields is refused.
func TestContactService_BatchImport_ProtectsWhenAPersonImports(t *testing.T) {
	ctx := context.Background()
	rights := &domain.UserWorkspace{Permissions: domain.UserPermissions{domain.PermissionResourceContacts: {Write: true}}}
	contacts := func() []*domain.Contact {
		return []*domain.Contact{{Email: "a@example.com", CustomString3: &domain.NullableString{String: "FALSE"}}}
	}

	t.Run("a person", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		service, repo, workspaces, auth, _, _, _, _, _, _, _, _, _ := createContactServiceWithMocks(ctrl)
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws").Return(ctx, &domain.User{Type: domain.UserTypeUser}, rights, nil)
		rules := domain.DefaultSendingRules()
		rules.CancelOnRelease.Checks[0].Field = "custom_string_9"
		workspaces.EXPECT().GetByID(gomock.Any(), "ws").Return(&domain.Workspace{ID: "ws", Settings: domain.WorkspaceSettings{SendingRules: &rules}}, nil)
		repo.EXPECT().BulkUpsertContactsProtected(gomock.Any(), "ws", gomock.Any(), gomock.Any(), rules.ContactProtection()).
			Return([]domain.BulkUpsertResult{{Email: "a@example.com", KeptStricter: true}}, nil)

		response := service.BatchImportContacts(ctx, "ws", contacts(), nil)

		assert.Empty(t, response.Error)
		assert.Equal(t, 1, response.KeptStricter)
	})

	t.Run("a caller whose kind is not known is a person", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		service, repo, workspaces, auth, _, _, _, _, _, _, _, _, _ := createContactServiceWithMocks(ctrl)
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws").Return(ctx, nil, rights, nil)
		workspaces.EXPECT().GetByID(gomock.Any(), "ws").Return(&domain.Workspace{ID: "ws"}, nil)
		repo.EXPECT().BulkUpsertContactsProtected(gomock.Any(), "ws", gomock.Any(), gomock.Any(), domain.DefaultSendingRules().ContactProtection()).Return(nil, nil)
		assert.Empty(t, service.BatchImportContacts(ctx, "ws", contacts(), nil).Error)
	})

	t.Run("the sync", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		service, repo, _, auth, _, _, _, _, _, _, _, _, _ := createContactServiceWithMocks(ctrl)
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws").Return(ctx, &domain.User{Type: domain.UserTypeAPIKey}, rights, nil)
		sent := contacts()
		repo.EXPECT().BulkUpsertContacts(gomock.Any(), "ws", sent).Return([]domain.BulkUpsertResult{{Email: "a@example.com"}}, nil)

		response := service.BatchImportContacts(ctx, "ws", sent, nil)

		assert.Zero(t, response.KeptStricter)
		assert.Equal(t, "FALSE", sent[0].CustomString3.String, "its values are written as it sends them")
	})

	t.Run("without the fields nothing is written", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		service, _, workspaces, auth, _, _, _, _, _, _, _, _, _ := createContactServiceWithMocks(ctrl)
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws").Return(ctx, &domain.User{Type: domain.UserTypeUser}, rights, nil)
		workspaces.EXPECT().GetByID(gomock.Any(), "ws").Return(nil, errors.New("down"))

		response := service.BatchImportContacts(ctx, "ws", contacts(), nil)

		assert.Contains(t, response.Error, "rules for excluded people")
		assert.Empty(t, response.Operations)

		workspaces.EXPECT().GetByID(gomock.Any(), "ws").Return(nil, errors.New("down"))
		_, err := service.ImportVerified(ctx, nil, "ws", []VerifiedRow{{Contact: contacts()[0]}}, nil, false, time.Time{})
		assert.Error(t, err, "an upload's rows stay approved and are tried again")
	})
}
