package service

import (
	"context"
	"errors"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

type deliverabilityRepoStub struct {
	reenable func(context.Context, string, string, string) (domain.ContactListStatus, error)
	byEmail  func(context.Context, string, domain.SuppressedListParams) (*domain.SuppressedAddressResult, error)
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
func (s *deliverabilityRepoStub) ListSuppressedByAddress(ctx context.Context, workspaceID string, params domain.SuppressedListParams) (*domain.SuppressedAddressResult, error) {
	if s.byEmail == nil {
		return nil, nil
	}
	return s.byEmail(ctx, workspaceID, params)
}
func (s *deliverabilityRepoStub) ReenableBounced(ctx context.Context, workspaceID, email, listID string) (domain.ContactListStatus, error) {
	if s.reenable == nil {
		return domain.ContactListStatusActive, nil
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
		repo := &deliverabilityRepoStub{reenable: func(_ context.Context, workspaceID, email, listID string) (domain.ContactListStatus, error) {
			called = true
			assert.Equal(t, "ws-1", workspaceID)
			assert.Equal(t, "player@example.com", email)
			assert.Equal(t, "list-1", listID)
			return domain.ContactListStatusActive, nil
		}}
		svc := NewDeliverabilityService(repo, auth, pkgmocks.NewMockLogger(ctrl))
		record := domain.NewAuditRecord("127.0.0.1", "test", "request-1")
		ctx := domain.WithAuditRecord(context.Background(), record)

		results, err := svc.ReenableBounced(ctx, "ws-1", "Player@Example.com", []string{"list-1"})
		require.NoError(t, err)
		assert.Equal(t, []domain.ReenableListResult{{ListID: "list-1", Outcome: domain.ReenableOutcomeReenabled, Status: domain.ContactListStatusActive}}, results)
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
			repo := &deliverabilityRepoStub{reenable: func(context.Context, string, string, string) (domain.ContactListStatus, error) {
				t.Fatal("repository must not be called without permission")
				return "", nil
			}}
			svc := NewDeliverabilityService(repo, auth, pkgmocks.NewMockLogger(ctrl))

			results, err := svc.ReenableBounced(context.Background(), "ws-1", "player@example.com", []string{"list-1"})
			var permission *domain.PermissionError
			require.ErrorAs(t, err, &permission)
			assert.Empty(t, results)
		})
	}

	t.Run("reports a non-bounced refusal as that list's outcome, not as an error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		auth := mocks.NewMockAuthService(ctrl)
		permissions := domain.UserPermissions{
			domain.PermissionResourceLists:    {Write: true},
			domain.PermissionResourceContacts: {Write: true},
		}
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws-1").
			Return(context.Background(), &domain.User{}, &domain.UserWorkspace{Permissions: permissions}, nil)
		repo := &deliverabilityRepoStub{reenable: func(context.Context, string, string, string) (domain.ContactListStatus, error) {
			return "", &domain.SuppressionReenableRefused{Status: domain.ContactListStatusUnsubscribed}
		}}
		svc := NewDeliverabilityService(repo, auth, pkgmocks.NewMockLogger(ctrl))

		results, err := svc.ReenableBounced(context.Background(), "ws-1", "player@example.com", []string{"list-1"})
		require.NoError(t, err)
		assert.Equal(t, []domain.ReenableListResult{{
			ListID:  "list-1",
			Outcome: domain.ReenableOutcomeRefused,
			Status:  domain.ContactListStatusUnsubscribed,
			Reason:  "only bounced contacts can be re-enabled; current status is unsubscribed",
		}}, results)
	})
}

// A re-enable names the lists to act on. They are judged one by one: a list that is
// no longer bounced is refused on its own and the others still go ahead, and each
// change is audited as a row of its own.
func TestDeliverabilityService_ReenableBouncedSeveralLists(t *testing.T) {
	newService := func(t *testing.T, repo *deliverabilityRepoStub) (*DeliverabilityService, context.Context, *domain.AuditRecord) {
		t.Helper()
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
		logger := pkgmocks.NewMockLogger(ctrl)
		logger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(logger).AnyTimes()
		logger.EXPECT().Error(gomock.Any()).AnyTimes()
		record := domain.NewAuditRecord("127.0.0.1", "test", "request-1")
		return NewDeliverabilityService(repo, auth, logger), domain.WithAuditRecord(context.Background(), record), record
	}

	t.Run("re-enables only the lists it was given and leaves the others alone", func(t *testing.T) {
		var touched []string
		repo := &deliverabilityRepoStub{reenable: func(_ context.Context, _, _, listID string) (domain.ContactListStatus, error) {
			touched = append(touched, listID)
			return domain.ContactListStatusActive, nil
		}}
		svc, ctx, _ := newService(t, repo)

		results, err := svc.ReenableBounced(ctx, "ws-1", "player@example.com", []string{"list-1", "list-3"})
		require.NoError(t, err)
		assert.Equal(t, []string{"list-1", "list-3"}, touched, "list-2 was not named, so it is never touched")
		assert.Equal(t, []domain.ReenableListResult{
			{ListID: "list-1", Outcome: domain.ReenableOutcomeReenabled, Status: domain.ContactListStatusActive},
			{ListID: "list-3", Outcome: domain.ReenableOutcomeReenabled, Status: domain.ContactListStatusActive},
		}, results)
	})

	// A bounce once overwrote an unsubscribe or an unconfirmed double opt-in with 'bounced',
	// so each list comes back to the status the repository found in its own history, and a
	// list whose history does not show it was active or pending is refused. Never a blanket
	// "active": that would subscribe someone who opted out.
	t.Run("each list comes back to its own recorded status, pending stays pending", func(t *testing.T) {
		repo := &deliverabilityRepoStub{reenable: func(_ context.Context, _, _, listID string) (domain.ContactListStatus, error) {
			if listID == "list-2" {
				return domain.ContactListStatusPending, nil
			}
			return domain.ContactListStatusActive, nil
		}}
		svc, ctx, record := newService(t, repo)

		results, err := svc.ReenableBounced(ctx, "ws-1", "player@example.com", []string{"list-1", "list-2", "list-3"})
		require.NoError(t, err)
		assert.Equal(t, domain.ContactListStatusActive, results[0].Status)
		assert.Equal(t, domain.ContactListStatusPending, results[1].Status)
		assert.Equal(t, domain.ContactListStatusActive, results[2].Status)

		// ...and the log says what each list became, not "active" three times
		event, _ := record.Finalize(200)
		siblings := record.SiblingEvents(event)
		require.Len(t, siblings, 2)
		assert.Equal(t, domain.ContactListStatusActive, event.Changes["status"].New)
		assert.Equal(t, domain.ContactListStatusPending, siblings[0].Changes["status"].New)
		assert.Equal(t, domain.ContactListStatusActive, siblings[1].Changes["status"].New)
	})

	t.Run("a list with an unknown prior status is refused with the reason, and does not stop the others", func(t *testing.T) {
		repo := &deliverabilityRepoStub{reenable: func(_ context.Context, _, _, listID string) (domain.ContactListStatus, error) {
			switch listID {
			case "list-unsubscribed-then-bounced":
				return "", domain.SuppressionReenablePriorStatusUnknown()
			case "list-no-history":
				return "", domain.SuppressionReenablePriorStatusUnknown()
			}
			return domain.ContactListStatusActive, nil
		}}
		svc, ctx, record := newService(t, repo)

		results, err := svc.ReenableBounced(ctx, "ws-1", "player@example.com",
			[]string{"list-unsubscribed-then-bounced", "list-ok", "list-no-history"})
		require.NoError(t, err)
		require.Len(t, results, 3)
		for _, i := range []int{0, 2} {
			assert.Equal(t, domain.ReenableOutcomeRefused, results[i].Outcome)
			assert.Equal(t, domain.ContactListStatusBounced, results[i].Status)
			assert.Contains(t, results[i].Reason, "may have unsubscribed")
		}
		assert.Equal(t, domain.ReenableOutcomeReenabled, results[1].Outcome)

		// Only the list that really changed is in the log
		event, _ := record.Finalize(200)
		assert.Equal(t, "list-ok", event.Metadata["list_id"])
		assert.Empty(t, record.SiblingEvents(event))
	})

	t.Run("a refused or missing list does not stop the others (per list, not all or nothing)", func(t *testing.T) {
		repo := &deliverabilityRepoStub{reenable: func(_ context.Context, _, _, listID string) (domain.ContactListStatus, error) {
			switch listID {
			case "list-2":
				return "", &domain.SuppressionReenableRefused{Status: domain.ContactListStatusComplained}
			case "list-3":
				return "", &domain.ErrContactListNotFound{Message: "gone"}
			}
			return domain.ContactListStatusActive, nil
		}}
		svc, ctx, record := newService(t, repo)

		results, err := svc.ReenableBounced(ctx, "ws-1", "player@example.com", []string{"list-1", "list-2", "list-3", "list-4"})
		require.NoError(t, err)
		assert.Equal(t, []domain.ReenableListResult{
			{ListID: "list-1", Outcome: domain.ReenableOutcomeReenabled, Status: domain.ContactListStatusActive},
			{ListID: "list-2", Outcome: domain.ReenableOutcomeRefused, Status: domain.ContactListStatusComplained,
				Reason: "only bounced contacts can be re-enabled; current status is complained"},
			{ListID: "list-3", Outcome: domain.ReenableOutcomeNotFound},
			{ListID: "list-4", Outcome: domain.ReenableOutcomeReenabled, Status: domain.ContactListStatusActive},
		}, results)

		// The two changes that happened are the two audited ones
		event, skipped := record.Finalize(200)
		require.False(t, skipped)
		siblings := record.SiblingEvents(event)
		assert.Equal(t, "list-1", event.Metadata["list_id"])
		assert.Equal(t, []string{"list-2", "list-3"}, event.Metadata["not_reenabled"])
		require.Len(t, siblings, 1)
		assert.Equal(t, "list-4", siblings[0].Metadata["list_id"])
	})

	// A database error is the server's failure, not a list that changed in the meantime:
	// the call returns it (the handler answers 500), with what did go through
	t.Run("a server error on a list is returned as an error carrying the results", func(t *testing.T) {
		repo := &deliverabilityRepoStub{reenable: func(_ context.Context, _, _, listID string) (domain.ContactListStatus, error) {
			if listID == "list-2" {
				return "", errors.New("connection reset")
			}
			return domain.ContactListStatusActive, nil
		}}
		svc, ctx, record := newService(t, repo)

		results, err := svc.ReenableBounced(ctx, "ws-1", "player@example.com", []string{"list-1", "list-2", "list-3"})

		var failed *domain.ReenableFailedError
		require.ErrorAs(t, err, &failed)
		assert.Equal(t, results, failed.Results)
		assert.Equal(t, domain.ReenableOutcomeReenabled, results[0].Outcome)
		assert.Equal(t, domain.ReenableOutcomeFailed, results[1].Outcome)
		assert.Equal(t, domain.ReenableOutcomeReenabled, results[2].Outcome, "the lists after a failure are still tried")
		// the call is audited as a failure, and the two changes that did happen are kept
		event, _ := record.Finalize(500)
		assert.Equal(t, domain.AuditOutcomeFailure, event.Outcome)
		assert.Equal(t, "reenable_failed", event.Metadata["reason"])
		assert.Len(t, record.SiblingEvents(event), 1)
	})

	t.Run("audits each re-enabled list as its own row, the first in the request's row", func(t *testing.T) {
		svc, ctx, record := newService(t, &deliverabilityRepoStub{})

		_, err := svc.ReenableBounced(ctx, "ws-1", "Player@Example.com", []string{"list-1", "list-2", "list-3"})
		require.NoError(t, err)

		event, skipped := record.Finalize(200)
		require.False(t, skipped)
		siblings := record.SiblingEvents(event)
		require.Len(t, siblings, 2)
		rows := append([]domain.AuditLog{event}, siblings...)
		for i, listID := range []string{"list-1", "list-2", "list-3"} {
			row := rows[i]
			assert.Equal(t, listID, row.Metadata["list_id"])
			assert.Equal(t, "player@example.com", row.TargetID)
			assert.Equal(t, "staff@example.com", row.ActorEmail)
			assert.Equal(t, "request-1", row.RequestID)
			assert.Equal(t, domain.ContactListStatusBounced, row.Changes["status"].Old)
			assert.Equal(t, domain.ContactListStatusActive, row.Changes["status"].New)
			assert.Equal(t, domain.AuditOutcomeSuccess, row.Outcome)
		}
	})

	t.Run("a call that re-enabled nothing is audited as a failure", func(t *testing.T) {
		repo := &deliverabilityRepoStub{reenable: func(context.Context, string, string, string) (domain.ContactListStatus, error) {
			return "", &domain.SuppressionReenableRefused{Status: domain.ContactListStatusUnsubscribed}
		}}
		svc, ctx, record := newService(t, repo)

		results, err := svc.ReenableBounced(ctx, "ws-1", "player@example.com", []string{"list-1", "list-2"})
		require.NoError(t, err)
		require.Len(t, results, 2)

		event, _ := record.Finalize(200)
		assert.Equal(t, domain.AuditOutcomeFailure, event.Outcome)
		assert.Equal(t, "no_list_reenabled", event.Metadata["reason"])
		assert.Empty(t, event.Changes)
		assert.Empty(t, record.SiblingEvents(event))
	})
}

func TestDeliverabilityService_ListSuppressedByAddress(t *testing.T) {
	readMember := &domain.UserWorkspace{Permissions: domain.UserPermissions{
		domain.PermissionResourceMessageHistory: {Read: true},
	}}

	t.Run("reads one entry per address for a user who may read message history", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		auth := mocks.NewMockAuthService(ctrl)
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws-1").
			Return(context.Background(), &domain.User{}, readMember, nil)
		want := &domain.SuppressedAddressResult{Addresses: []*domain.SuppressedAddress{{Email: "player@example.com", ListCount: 2}}}
		repo := &deliverabilityRepoStub{byEmail: func(_ context.Context, workspaceID string, params domain.SuppressedListParams) (*domain.SuppressedAddressResult, error) {
			assert.Equal(t, "ws-1", workspaceID)
			assert.Equal(t, domain.SuppressedGroupByEmail, params.Group)
			assert.Equal(t, 20, params.Limit, "an unset limit takes the default")
			return want, nil
		}}
		svc := NewDeliverabilityService(repo, auth, pkgmocks.NewMockLogger(ctrl))

		got, err := svc.ListSuppressedByAddress(context.Background(), "ws-1", domain.SuppressedListParams{
			WorkspaceID: "ws-1", Status: "suppressed", Group: domain.SuppressedGroupByEmail,
		})
		require.NoError(t, err)
		assert.Same(t, want, got)
	})

	t.Run("refuses a user who may not read message history", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		auth := mocks.NewMockAuthService(ctrl)
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws-1").
			Return(context.Background(), &domain.User{}, &domain.UserWorkspace{}, nil)
		repo := &deliverabilityRepoStub{byEmail: func(context.Context, string, domain.SuppressedListParams) (*domain.SuppressedAddressResult, error) {
			t.Fatal("repository must not be called without permission")
			return nil, nil
		}}
		svc := NewDeliverabilityService(repo, auth, pkgmocks.NewMockLogger(ctrl))

		_, err := svc.ListSuppressedByAddress(context.Background(), "ws-1", domain.SuppressedListParams{WorkspaceID: "ws-1"})
		var permission *domain.PermissionError
		require.ErrorAs(t, err, &permission)
	})

	t.Run("refuses an unknown group", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		auth := mocks.NewMockAuthService(ctrl)
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws-1").
			Return(context.Background(), &domain.User{}, readMember, nil)
		svc := NewDeliverabilityService(&deliverabilityRepoStub{}, auth, pkgmocks.NewMockLogger(ctrl))

		_, err := svc.ListSuppressedByAddress(context.Background(), "ws-1", domain.SuppressedListParams{WorkspaceID: "ws-1", Group: "list"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid group")
	})
}
