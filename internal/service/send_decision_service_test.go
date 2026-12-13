package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

func newSendDecisionServiceFixture(t *testing.T, membership *domain.UserWorkspace, userType domain.UserType) (*SendDecisionService, *mocks.MockSendDecisionStore) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Error(gomock.Any()).AnyTimes()
	auth := mocks.NewMockAuthService(ctrl)
	auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws-1").
		DoAndReturn(func(ctx context.Context, _ string) (context.Context, *domain.User, *domain.UserWorkspace, error) {
			return context.WithValue(ctx, domain.UserTypeKey, string(userType)), &domain.User{ID: "caller"}, membership, nil
		})
	store := mocks.NewMockSendDecisionStore(ctrl)
	svc := NewSendDecisionService(auth, store, log)
	svc.now = func() time.Time { return time.Date(2026, 12, 14, 3, 20, 0, 0, time.UTC) }
	return svc, store
}

func TestSendDecisionService_Differences_Rights(t *testing.T) {
	read := domain.UserPermissions{domain.PermissionResourceWorkspace: {Read: true}}
	cases := []struct {
		name     string
		role     string
		perms    domain.UserPermissions
		userType domain.UserType
		allowed  bool
	}{
		{"an owner", "owner", domain.FullPermissions, domain.UserTypeUser, true},
		{"an API key that reads the workspace", "member", read, domain.UserTypeAPIKey, true},
		{"an API key with no right on the workspace", "member", domain.UserPermissions{}, domain.UserTypeAPIKey, false},
		{"a member who can read the workspace, but is no key and no owner", "member", read, domain.UserTypeUser, false},
		{"a member with nothing", "member", domain.UserPermissions{}, domain.UserTypeUser, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc, store := newSendDecisionServiceFixture(t, &domain.UserWorkspace{UserID: "caller", WorkspaceID: "ws-1", Role: c.role, Permissions: c.perms}, c.userType)
			if c.allowed {
				store.EXPECT().Differences(gomock.Any(), "ws-1", gomock.Any()).Return(nil, nil)
				store.EXPECT().Questions(gomock.Any(), "ws-1", gomock.Any()).Return(nil, nil)
			}
			report, err := svc.Differences(context.Background(), "ws-1")
			if c.allowed {
				require.NoError(t, err)
				assert.NotNil(t, report)
				return
			}
			require.Error(t, err)
			assert.Nil(t, report)
			var denied *domain.PermissionError
			assert.ErrorAs(t, err, &denied)
		})
	}
}

func TestSendDecisionService_Differences_Report(t *testing.T) {
	owner := &domain.UserWorkspace{UserID: "caller", WorkspaceID: "ws-1", Role: "owner", Permissions: domain.FullPermissions}
	hour := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)

	t.Run("empty: nothing was ever counted", func(t *testing.T) {
		svc, store := newSendDecisionServiceFixture(t, owner, domain.UserTypeUser)
		store.EXPECT().Differences(gomock.Any(), "ws-1", hour.Add(-14*24*time.Hour)).Return(nil, nil)
		store.EXPECT().Questions(gomock.Any(), "ws-1", hour.Add(-14*24*time.Hour)).Return(nil, nil)
		report, err := svc.Differences(context.Background(), "ws-1")
		require.NoError(t, err)
		assert.Empty(t, report.Hours)
		assert.Empty(t, report.TotalsByName)
		assert.Empty(t, report.UnexplainedKinds)
		assert.Empty(t, report.SilentHours)
	})

	t.Run("with rows: the totals, the newest example, the silent hour", func(t *testing.T) {
		svc, store := newSendDecisionServiceFixture(t, owner, domain.UserTypeUser)
		store.EXPECT().Differences(gomock.Any(), "ws-1", gomock.Any()).Return([]domain.SendDecisionDifference{
			{Hour: hour, Moment: 1, OldCode: "sent", NewCode: "domain_day_spent", Name: domain.SendDiffUnexplained, Count: 3, LastAt: hour.Add(time.Minute), ExampleEntryID: "e-1"},
			{Hour: hour, Moment: 2, OldCode: "night_pause", NewCode: "may_go", Name: domain.SendDiffBeganMeanwhile, Count: 5, LastAt: hour},
		}, nil)
		store.EXPECT().Questions(gomock.Any(), "ws-1", gomock.Any()).Return([]domain.SendDecisionQuestions{
			{Hour: hour, Moment: 1, Asked: 10, EmailsSent: 10},
			{Hour: hour.Add(-time.Hour), Moment: 1, EmailsSent: 4},
		}, nil)
		report, err := svc.Differences(context.Background(), "ws-1")
		require.NoError(t, err)
		assert.Equal(t, map[string]int64{domain.SendDiffUnexplained: 3, domain.SendDiffBeganMeanwhile: 5}, report.TotalsByName)
		require.Len(t, report.UnexplainedKinds, 1)
		assert.Equal(t, "e-1", report.UnexplainedKinds[0].ExampleEntryID)
		assert.Equal(t, []time.Time{hour.Add(-time.Hour)}, report.SilentHours)
		assert.Len(t, report.Hours, 2)
	})

	t.Run("a read that fails is an error, not an empty answer", func(t *testing.T) {
		svc, store := newSendDecisionServiceFixture(t, owner, domain.UserTypeUser)
		store.EXPECT().Differences(gomock.Any(), "ws-1", gomock.Any()).Return(nil, errors.New("away"))
		_, err := svc.Differences(context.Background(), "ws-1")
		assert.Error(t, err)
	})
	t.Run("so is the second read", func(t *testing.T) {
		svc, store := newSendDecisionServiceFixture(t, owner, domain.UserTypeUser)
		store.EXPECT().Differences(gomock.Any(), "ws-1", gomock.Any()).Return(nil, nil)
		store.EXPECT().Questions(gomock.Any(), "ws-1", gomock.Any()).Return(nil, errors.New("away"))
		_, err := svc.Differences(context.Background(), "ws-1")
		assert.Error(t, err)
	})
}
