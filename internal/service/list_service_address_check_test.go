package service

import (
	"context"
	"errors"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/pkg/addresscheck"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type subscribeCheckFixture struct {
	service      *ListService
	lists        *mocks.MockListRepository
	workspaces   *mocks.MockWorkspaceRepository
	contactLists *mocks.MockContactListRepository
	contacts     *mocks.MockContactRepository
	auth         *mocks.MockAuthService
	suppressions *mocks.MockEmailSuppressionRepository
}

func newSubscribeCheckFixture(t *testing.T) *subscribeCheckFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	service, lists, workspaces, contactLists, contacts, auth := newSubscribeResultsService(ctrl)
	suppressions := mocks.NewMockEmailSuppressionRepository(ctrl)
	logger := pkgmocks.NewMockLogger(ctrl)
	logger.EXPECT().Error(gomock.Any()).AnyTimes()
	logger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(logger).AnyTimes()

	checker := addresscheck.New(mailResolver{"example.com": true})
	service.SetAddressCheck(NewAddressCheckService(checker, suppressions, contacts, logger))
	return &subscribeCheckFixture{service, lists, workspaces, contactLists, contacts, auth, suppressions}
}

// authenticated expects a caller with a bearer token and a workspace to load.
func (f *subscribeCheckFixture) authenticated(ctx context.Context, workspaceID string) {
	f.auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).
		Return(ctx, &domain.User{}, subscribeResultsUserWorkspace(workspaceID), nil).AnyTimes()
	f.workspaces.EXPECT().GetByID(gomock.Any(), workspaceID).Return(subscribeResultsWorkspace(workspaceID), nil).AnyTimes()
}

func (f *subscribeCheckFixture) knows(workspaceID string, suppressed map[string]string) {
	f.suppressions.EXPECT().GetMany(gomock.Any(), workspaceID, gomock.Any()).Return(suppressed, nil).AnyTimes()
	f.contacts.EXPECT().DeliveredEmails(gomock.Any(), workspaceID, gomock.Any()).Return(nil, nil).AnyTimes()
}

func TestListService_SubscribeToListsChecked(t *testing.T) {
	ctx := context.Background()
	workspaceID := "workspace123"
	request := func(email string) *domain.SubscribeToListsRequest {
		return &domain.SubscribeToListsRequest{
			WorkspaceID: workspaceID,
			Contact:     domain.Contact{Email: email},
			ListIDs:     []string{"news"},
		}
	}

	t.Run("a typo domain is rejected with its suggestion and nothing is written", func(t *testing.T) {
		f := newSubscribeCheckFixture(t)
		f.authenticated(ctx, workspaceID)
		f.knows(workspaceID, nil)
		// No UpsertContact, GetLists or AddContactToList expectation: a rejected address
		// creates no contact and no membership, and sends no double opt-in email.

		result, err := f.service.SubscribeToListsChecked(ctx, request("sam@gmail.comm"), true)

		require.NoError(t, err)
		require.NotNil(t, result.ContactLists, "the answer's array is [], not null")
		assert.Empty(t, result.ContactLists)
		require.Len(t, result.Rejected, 1)
		assert.Equal(t, 1, result.Rejected[0].Row)
		assert.Equal(t, "typo_domain", result.Rejected[0].ReasonCode)
		assert.Equal(t, "sam@gmail.com", result.Rejected[0].Suggestion)
	})

	// An address that is not an address is answered by the check (reason `syntax`), with or without
	// a bearer token and in either mode: the request type lets it through for that.
	for _, caller := range []struct {
		name          string
		authenticated bool
		args          []domain.EmailCheckMode
	}{
		{"an authenticated caller", true, nil},
		{"an authenticated caller in mark_only", true, []domain.EmailCheckMode{domain.EmailCheckMarkOnly}},
		{"the public form", false, nil},
	} {
		t.Run("an address that is not an address is rejected with reason syntax for "+caller.name+", and nothing is written", func(t *testing.T) {
			f := newSubscribeCheckFixture(t)
			if caller.authenticated {
				f.authenticated(ctx, workspaceID)
			} else {
				f.workspaces.EXPECT().GetByID(gomock.Any(), workspaceID).Return(subscribeResultsWorkspace(workspaceID), nil)
			}
			f.knows(workspaceID, nil)

			result, err := f.service.SubscribeToListsChecked(ctx, request("Not An Address"), caller.authenticated, caller.args...)

			require.NoError(t, err)
			assert.Empty(t, result.ContactLists)
			require.Len(t, result.Rejected, 1)
			assert.Equal(t, "syntax", result.Rejected[0].ReasonCode)
		})
	}

	t.Run("with no address check wired a malformed address is still refused", func(t *testing.T) {
		f := newSubscribeCheckFixture(t)
		f.authenticated(ctx, workspaceID)
		f.service.SetAddressCheck(nil)

		result, err := f.service.SubscribeToListsChecked(ctx, request("not an address"), true)

		require.Error(t, err)
		assert.Nil(t, result)
	})

	t.Run("a disposable address is refused for real, which the old whole-address lookup never did", func(t *testing.T) {
		f := newSubscribeCheckFixture(t)
		f.authenticated(ctx, workspaceID)
		f.knows(workspaceID, nil)

		result, err := f.service.SubscribeToListsChecked(ctx, request("fan@mailinator.com"), true)

		require.NoError(t, err)
		require.Len(t, result.Rejected, 1)
		assert.Equal(t, "disposable", result.Rejected[0].ReasonCode)
	})

	t.Run("a suppressed address is refused for a caller with no bearer token too", func(t *testing.T) {
		f := newSubscribeCheckFixture(t)
		// A public subscribe form carries no bearer token: the workspace is loaded, nobody authenticates.
		f.workspaces.EXPECT().GetByID(gomock.Any(), workspaceID).Return(subscribeResultsWorkspace(workspaceID), nil)
		f.knows(workspaceID, map[string]string{"gone@example.com": addresscheck.CauseComplained})

		result, err := f.service.SubscribeToListsChecked(ctx, request("gone@example.com"), false)

		require.NoError(t, err)
		require.Len(t, result.Rejected, 1)
		assert.Equal(t, "suppressed_complained", result.Rejected[0].ReasonCode)
	})

	// The public subscribe form is the same flow with no bearer token. Every address the check
	// calls invalid is refused there too, and nothing is written for it: no contact lookup, no
	// contact, no membership, no double opt-in email (none of those has an expectation, so a call
	// fails the test).
	for _, refused := range []struct {
		name, email, code string
	}{
		{"a typo domain", "sam@gmail.comm", "typo_domain"},
		{"a disposable domain", "fan@mailinator.com", "disposable"},
		{"a domain the resolver says does not exist", "ghost@dead.example", "no_mail_domain"},
	} {
		t.Run("the public form refuses "+refused.name+" and writes nothing", func(t *testing.T) {
			f := newSubscribeCheckFixture(t)
			f.workspaces.EXPECT().GetByID(gomock.Any(), workspaceID).Return(subscribeResultsWorkspace(workspaceID), nil)
			f.knows(workspaceID, nil)

			result, err := f.service.SubscribeToListsChecked(ctx, request(refused.email), false)

			require.NoError(t, err)
			assert.Empty(t, result.ContactLists)
			require.Len(t, result.Rejected, 1)
			assert.Equal(t, refused.code, result.Rejected[0].ReasonCode)
		})
	}

	t.Run("a risky address is subscribed and its result stored", func(t *testing.T) {
		f := newSubscribeCheckFixture(t)
		f.authenticated(ctx, workspaceID)
		f.knows(workspaceID, nil)
		var saved []domain.EmailCheckWrite
		f.contacts.EXPECT().UpsertContactChecked(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, _ string, _ *domain.Contact, check domain.EmailCheckWrite) (bool, error) {
				saved = append(saved, check)
				return true, nil
			})
		f.lists.EXPECT().GetLists(gomock.Any(), workspaceID).Return([]*domain.List{{ID: "news", Name: "News"}}, nil)
		f.contactLists.EXPECT().GetContactListIncludingRemoved(gomock.Any(), workspaceID, "new@example.com", "news").
			Return(nil, &domain.ErrContactListNotFound{Message: "not found"})
		f.contactLists.EXPECT().AddContactToList(gomock.Any(), workspaceID, gomock.Any()).Return(nil)

		result, err := f.service.SubscribeToListsChecked(ctx, request("new@example.com"), true)

		require.NoError(t, err)
		assert.Empty(t, result.Rejected)
		require.Len(t, result.ContactLists, 1)
		assert.Equal(t, domain.ContactListStatusActive, result.ContactLists[0].Status)
		require.Len(t, saved, 1)
		assert.Equal(t, "new@example.com", saved[0].Email)
		assert.Equal(t, "risky", saved[0].Status)
		assert.Equal(t, "mailbox_unknown", saved[0].Reason)
	})

	t.Run("mark_only stores an invalid address, marked, and subscribes it to nothing", func(t *testing.T) {
		f := newSubscribeCheckFixture(t)
		f.authenticated(ctx, workspaceID)
		f.knows(workspaceID, nil)
		var saved []domain.EmailCheckWrite
		f.contacts.EXPECT().UpsertContactChecked(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, _ string, _ *domain.Contact, check domain.EmailCheckWrite) (bool, error) {
				saved = append(saved, check)
				return true, nil
			})
		// No GetLists or AddContactToList expectation: an invalid address is never subscribed.

		result, err := f.service.SubscribeToListsChecked(ctx, request("sam@gmail.comm"), true, domain.EmailCheckMarkOnly)

		require.NoError(t, err)
		assert.Empty(t, result.Rejected)
		assert.Empty(t, result.ContactLists)
		require.Len(t, saved, 1)
		assert.Equal(t, "invalid", saved[0].Status)
		assert.Equal(t, "typo_domain", saved[0].Reason)
	})

	t.Run("a check result that cannot be stored fails the subscription, nothing is half written", func(t *testing.T) {
		f := newSubscribeCheckFixture(t)
		f.authenticated(ctx, workspaceID)
		f.knows(workspaceID, nil)
		f.contacts.EXPECT().UpsertContactChecked(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).
			Return(false, errors.New("failed to store email check results: deadlock"))
		// No GetLists or AddContactToList expectation: the contact and its check are one write.

		result, err := f.service.SubscribeToListsChecked(ctx, request("sam@gmail.comm"), true, domain.EmailCheckMarkOnly)

		require.Error(t, err)
		assert.Nil(t, result)
		assert.Contains(t, err.Error(), "failed to upsert contact")
	})

	t.Run("a failed lookup is an error, not a pass", func(t *testing.T) {
		f := newSubscribeCheckFixture(t)
		f.authenticated(ctx, workspaceID)
		f.suppressions.EXPECT().GetMany(gomock.Any(), workspaceID, gomock.Any()).Return(nil, errors.New("connection reset"))

		result, err := f.service.SubscribeToListsChecked(ctx, request("new@example.com"), true)

		require.Error(t, err)
		assert.Nil(t, result)
		assert.Contains(t, err.Error(), "failed to check the email address")
	})

	t.Run("the memberships-only call (onboarding, demo) runs no check", func(t *testing.T) {
		f := newSubscribeCheckFixture(t)
		f.authenticated(ctx, workspaceID)
		// No GetMany or DeliveredEmails expectation: nothing is looked up, and the typo address is
		// stored as it always was.
		f.contacts.EXPECT().UpsertContact(gomock.Any(), workspaceID, gomock.Any()).Return(true, nil)
		f.lists.EXPECT().GetLists(gomock.Any(), workspaceID).Return([]*domain.List{}, nil)
		payload := request("sam@gmail.comm")
		payload.ListIDs = nil

		memberships, err := f.service.SubscribeToListsWithResults(ctx, payload, true)

		require.NoError(t, err)
		assert.NotNil(t, memberships)
		assert.Empty(t, memberships)
	})

	// Workspace onboarding and the demo seeder call the domain interface's SubscribeToLists: it
	// stays unchecked, so a demo contact on a null-MX or typo address, or the address an operator
	// types into their own workspace, is stored as it always was.
	t.Run("SubscribeToLists, which onboarding and the demo seeder call, runs no check either", func(t *testing.T) {
		f := newSubscribeCheckFixture(t)
		f.authenticated(ctx, workspaceID)
		f.contacts.EXPECT().UpsertContact(gomock.Any(), workspaceID, gomock.Any()).Return(true, nil)
		f.lists.EXPECT().GetLists(gomock.Any(), workspaceID).Return([]*domain.List{}, nil)
		payload := request("demo@mailinator.com")
		payload.ListIDs = nil

		require.NoError(t, f.service.SubscribeToLists(ctx, payload, true))
	})
}
