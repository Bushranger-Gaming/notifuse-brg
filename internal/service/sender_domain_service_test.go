package service

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

type senderDomainFixture struct {
	auth    *mocks.MockAuthService
	wsRepo  *mocks.MockWorkspaceRepository
	repo    *mocks.MockSenderDomainRepository
	service *SenderDomainService
	now     time.Time
	// workspace is what the workspace repository holds, with the integrations the test gives it.
	workspace *domain.Workspace
	// records is what the sender domain repository holds, by domain.
	records map[string]*domain.SenderDomain
}

const senderDomainWorkspaceID = "ws-sd"

func senderDomainIntPtr(v int) *int       { return &v }
func senderDomainStrPtr(v string) *string { return &v }

func newSenderDomainFixture(t *testing.T) *senderDomainFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Error(gomock.Any()).AnyTimes()
	log.EXPECT().Warn(gomock.Any()).AnyTimes()

	f := &senderDomainFixture{
		auth:   mocks.NewMockAuthService(ctrl),
		wsRepo: mocks.NewMockWorkspaceRepository(ctrl),
		repo:   mocks.NewMockSenderDomainRepository(ctrl),
		now:    time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC),
	}
	f.service = NewSenderDomainService(f.auth, f.wsRepo, f.repo, log)
	f.service.now = func() time.Time { return f.now }
	return f
}

// member is the membership of the caller: an owner pass every permission check, a plain
// member none.
func member(role string) *domain.UserWorkspace {
	return &domain.UserWorkspace{UserID: "caller", WorkspaceID: senderDomainWorkspaceID, Role: role}
}

// authenticate has the caller authenticate for the workspace as the membership given,
// through a token of the type named: the console is a user, the controllers are API keys.
func (f *senderDomainFixture) authenticate(ctx context.Context, membership *domain.UserWorkspace, userType domain.UserType) {
	f.auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), senderDomainWorkspaceID).
		DoAndReturn(func(ctx context.Context, _ string) (context.Context, *domain.User, *domain.UserWorkspace, error) {
			return context.WithValue(ctx, domain.UserTypeKey, string(userType)), &domain.User{ID: "caller"}, membership, nil
		})
}

// holdWorkspace has the workspace repository answer with f.workspace.
func (f *senderDomainFixture) holdWorkspace() {
	f.wsRepo.EXPECT().GetByID(gomock.Any(), senderDomainWorkspaceID).Return(f.workspace, nil)
}

// holdRecords has the repository answer reads from f.records, and keep what Update writes.
func (f *senderDomainFixture) holdRecords() {
	f.repo.EXPECT().List(gomock.Any(), senderDomainWorkspaceID).
		DoAndReturn(func(_ context.Context, _ string) ([]domain.SenderDomain, error) {
			records := make([]domain.SenderDomain, 0, len(f.records))
			for _, record := range f.records {
				records = append(records, *record)
			}
			return records, nil
		}).AnyTimes()
	f.repo.EXPECT().Get(gomock.Any(), senderDomainWorkspaceID, gomock.Any()).
		DoAndReturn(func(_ context.Context, _, name string) (*domain.SenderDomain, error) {
			return f.records[name], nil
		}).AnyTimes()
	f.repo.EXPECT().Upsert(gomock.Any(), senderDomainWorkspaceID, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, record *domain.SenderDomain) error {
			f.records[record.Domain] = record
			return nil
		}).AnyTimes()
	f.repo.EXPECT().StatsSince(gomock.Any(), senderDomainWorkspaceID, gomock.Any()).
		Return(map[string]domain.SenderDomainStats{}, nil).AnyTimes()
	f.repo.EXPECT().PoolUsers(gomock.Any(), senderDomainWorkspaceID).Return(nil, nil).AnyTimes()
}

// senderDomainWorkspace is a workspace with one email integration of three senders on two
// domains, and one integration that sends no mail.
func senderDomainWorkspace() *domain.Workspace {
	workspace := &domain.Workspace{ID: senderDomainWorkspaceID, Name: "Kanga"}
	workspace.Integrations = domain.Integrations{
		{
			ID:   "smtp",
			Name: "Postal",
			Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{Senders: []domain.EmailSender{
				domain.NewEmailSender("news@MAIL.example.com", "News"),
				domain.NewEmailSender("info@mail.example.com", "Info"),
				domain.NewEmailSender("promo@shop.example.org", "Promo"),
			}},
		},
		{ID: "crm", Name: "Supabase", Type: "supabase"},
	}
	return workspace
}

func TestSenderDomainServiceList(t *testing.T) {
	t.Run("one row per domain, with the record and who uses it", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.workspace = senderDomainWorkspace()
		cap := 976
		status := domain.SenderWarmupStatusWarming
		f.records = map[string]*domain.SenderDomain{
			"mail.example.com": {Domain: "mail.example.com", DailyCap: cap, WarmupStatus: &status},
		}
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		f.holdRecords()

		views, err := f.service.List(context.Background(), senderDomainWorkspaceID)
		require.NoError(t, err)
		require.Len(t, views, 2)

		require.Equal(t, "mail.example.com", views[0].Domain)
		assert.True(t, views[0].HasRecord)
		assert.Equal(t, cap, views[0].DailyCap)
		assert.Equal(t, &status, views[0].WarmupStatus)
		require.Len(t, views[0].Integrations, 1)
		assert.Equal(t, "smtp", views[0].Integrations[0].IntegrationID)
		assert.Equal(t, []string{"news@MAIL.example.com", "info@mail.example.com"},
			views[0].Integrations[0].SenderAddresses, "both senders of the integration, one use")

		require.Equal(t, "shop.example.org", views[1].Domain)
		assert.False(t, views[1].HasRecord)
		assert.Equal(t, domain.SenderDomainSeedDailyCap, views[1].DailyCap,
			"a domain without a record shows the seed values")
	})

	t.Run("a record of a domain nothing sends from stays listed", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.workspace = senderDomainWorkspace()
		f.records = map[string]*domain.SenderDomain{
			"gone.example.net": {Domain: "gone.example.net", DailyCap: 10},
		}
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		f.holdRecords()

		views, err := f.service.List(context.Background(), senderDomainWorkspaceID)
		require.NoError(t, err)
		require.Len(t, views, 3)
		assert.Equal(t, "gone.example.net", views[2].Domain)
		assert.True(t, views[2].HasRecord)
		assert.Empty(t, views[2].Integrations)
	})

	t.Run("a member who can read the workspace reads it, one who can only write it does too", func(t *testing.T) {
		for name, permissions := range map[string]domain.ResourcePermissions{
			"read":  {Read: true},
			"write": {Write: true},
		} {
			t.Run(name, func(t *testing.T) {
				f := newSenderDomainFixture(t)
				f.workspace = senderDomainWorkspace()
				membership := member("member")
				membership.Permissions = domain.UserPermissions{domain.PermissionResourceWorkspace: permissions}
				f.authenticate(context.Background(), membership, domain.UserTypeUser)
				f.holdWorkspace()
				f.holdRecords()

				_, err := f.service.List(context.Background(), senderDomainWorkspaceID)
				require.NoError(t, err)
			})
		}
	})

	t.Run("a member with no access to the workspace is refused, before anything is read", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		membership := member("member")
		membership.Permissions = domain.UserPermissions{domain.PermissionResourceBroadcasts: {Read: true, Write: true}}
		f.authenticate(context.Background(), membership, domain.UserTypeUser)

		_, err := f.service.List(context.Background(), senderDomainWorkspaceID)

		var permissionErr *domain.PermissionError
		require.ErrorAs(t, err, &permissionErr)
	})

	t.Run("the sender pools of the broadcasts and the automations, by the domain of their senders", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.workspace = senderDomainWorkspace()
		for i := range f.workspace.Integrations[0].EmailProvider.Senders {
			f.workspace.Integrations[0].EmailProvider.Senders[i].ID = fmt.Sprintf("sender-%d", i+1)
		}
		f.records = map[string]*domain.SenderDomain{}
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		f.repo.EXPECT().List(gomock.Any(), senderDomainWorkspaceID).Return(nil, nil)
		f.repo.EXPECT().StatsSince(gomock.Any(), senderDomainWorkspaceID, gomock.Any()).Return(nil, nil)
		f.repo.EXPECT().PoolUsers(gomock.Any(), senderDomainWorkspaceID).Return([]domain.SenderPoolUser{
			// sender-1 and sender-2 are both on mail.example.com: one entry, not two; sender-3 is
			// on shop.example.org; a sender no integration has any more names no domain.
			{Kind: domain.SenderPoolKindBroadcast, ID: "b1", Name: "Newsletter", SenderIDs: []string{"sender-1", "sender-2", "sender-3"}},
			{Kind: domain.SenderPoolKindAutomation, ID: "a1", Name: "Welcome", SenderIDs: []string{"sender-1", "sender-gone"}},
		}, nil)

		views, err := f.service.List(context.Background(), senderDomainWorkspaceID)

		require.NoError(t, err)
		require.Len(t, views, 2)
		assert.Equal(t, []domain.SenderDomainPool{
			{Kind: "broadcast", ID: "b1", Name: "Newsletter"},
			{Kind: "automation", ID: "a1", Name: "Welcome"},
		}, views[0].Pools)
		assert.Equal(t, []domain.SenderDomainPool{{Kind: "broadcast", ID: "b1", Name: "Newsletter"}}, views[1].Pools)
	})

	t.Run("a read of the counts that fails leaves them at zero, not the page", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.workspace = senderDomainWorkspace()
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		f.repo.EXPECT().List(gomock.Any(), senderDomainWorkspaceID).Return(nil, nil)
		f.repo.EXPECT().StatsSince(gomock.Any(), senderDomainWorkspaceID, gomock.Any()).Return(nil, errors.New("boom"))
		f.repo.EXPECT().PoolUsers(gomock.Any(), senderDomainWorkspaceID).Return(nil, nil)

		views, err := f.service.List(context.Background(), senderDomainWorkspaceID)

		require.NoError(t, err)
		require.Len(t, views, 2)
		assert.Equal(t, domain.SenderDomainStats{}, views[0].Last24h)
	})

	t.Run("a read of the pools that fails leaves the column empty, not the page", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.workspace = senderDomainWorkspace()
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		f.repo.EXPECT().List(gomock.Any(), senderDomainWorkspaceID).Return(nil, nil)
		f.repo.EXPECT().StatsSince(gomock.Any(), senderDomainWorkspaceID, gomock.Any()).Return(nil, nil)
		f.repo.EXPECT().PoolUsers(gomock.Any(), senderDomainWorkspaceID).Return(nil, errors.New("boom"))

		views, err := f.service.List(context.Background(), senderDomainWorkspaceID)

		require.NoError(t, err)
		require.Len(t, views, 2)
		assert.NotNil(t, views[0].Pools, "an empty list, so the page never reads null")
		assert.Empty(t, views[0].Pools)
	})
}

func TestSenderDomainServiceUpdate(t *testing.T) {
	request := func(mutate func(*domain.UpdateSenderDomainRequest)) domain.UpdateSenderDomainRequest {
		req := domain.UpdateSenderDomainRequest{
			WorkspaceID: senderDomainWorkspaceID,
			Domain:      "mail.example.com",
			DailyCap:    senderDomainIntPtr(1200),
		}
		if mutate != nil {
			mutate(&req)
		}
		return req
	}

	t.Run("writes the cap and records who did", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.records = map[string]*domain.SenderDomain{}
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdRecords()

		record, err := f.service.Update(context.Background(), request(nil))
		require.NoError(t, err)
		assert.Equal(t, 1200, record.DailyCap)
		assert.Equal(t, "caller", record.UpdatedBy)
		assert.False(t, record.UpdatedAt.After(f.now), "the clock the service keeps")
	})

	t.Run("a record that does not exist starts from the seed cap", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.records = map[string]*domain.SenderDomain{}
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdRecords()

		record, err := f.service.Update(context.Background(), request(func(r *domain.UpdateSenderDomainRequest) {
			r.DailyCap = nil
		}))
		require.NoError(t, err)
		assert.Equal(t, domain.SenderDomainSeedDailyCap, record.DailyCap)
	})

	t.Run("a domain named with capitals or padding is the stored record, not a new one", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		warm := domain.SenderWarmupStatusWarm
		f.records = map[string]*domain.SenderDomain{
			"mail.example.com": {Domain: "mail.example.com", DailyCap: 976, WarmupStatus: &warm},
		}
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdRecords()

		record, err := f.service.Update(context.Background(), request(func(r *domain.UpdateSenderDomainRequest) {
			r.Domain = "  Mail.Example.com "
			r.DailyCap = senderDomainIntPtr(1000)
		}))

		require.NoError(t, err)
		assert.Equal(t, "mail.example.com", record.Domain)
		assert.Equal(t, 1000, record.DailyCap)
		require.NotNil(t, record.WarmupStatus, "the warm-up state of the stored record is kept, not seeded over")
		assert.Equal(t, warm, *record.WarmupStatus)
		assert.Len(t, f.records, 1, "no second record under the padded name")
	})

	t.Run("the console may not write the blocklist fields", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.records = map[string]*domain.SenderDomain{}
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdRecords()

		_, err := f.service.Update(context.Background(), request(func(r *domain.UpdateSenderDomainRequest) {
			r.BlocklistStatus = senderDomainStrPtr(domain.SenderDomainBlocklistListed)
		}))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "domain check")
		assert.Empty(t, f.records, "nothing was written")
	})

	t.Run("an API key writes the blocklist fields", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.records = map[string]*domain.SenderDomain{}
		f.authenticate(context.Background(), member("owner"), domain.UserTypeAPIKey)
		f.holdRecords()

		record, err := f.service.Update(context.Background(), request(func(r *domain.UpdateSenderDomainRequest) {
			r.DailyCap = nil
			r.BlocklistStatus = senderDomainStrPtr(domain.SenderDomainBlocklistListed)
		}))
		require.NoError(t, err)
		require.NotNil(t, record.BlocklistStatus)
		assert.Equal(t, domain.SenderDomainBlocklistListed, *record.BlocklistStatus)
	})

	t.Run("a cap over the warm-up target is refused", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.records = map[string]*domain.SenderDomain{}
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdRecords()

		_, err := f.service.Update(context.Background(), request(func(r *domain.UpdateSenderDomainRequest) {
			r.WarmupStatus = senderDomainStrPtr(domain.SenderWarmupStatusWarming)
			r.WarmupTargetCap = senderDomainIntPtr(9095)
			r.DailyCap = senderDomainIntPtr(9096)
		}))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "warm-up target")
		assert.Empty(t, f.records, "nothing was written")
	})

	t.Run("a cap over the target is fine once the domain is off the ramp", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.records = map[string]*domain.SenderDomain{}
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdRecords()

		_, err := f.service.Update(context.Background(), request(func(r *domain.UpdateSenderDomainRequest) {
			r.WarmupStatus = senderDomainStrPtr(domain.SenderWarmupStatusWarm)
			r.WarmupTargetCap = senderDomainIntPtr(9095)
			r.DailyCap = senderDomainIntPtr(20000)
		}))
		require.NoError(t, err)
	})

	t.Run("a member without the grant is refused", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.authenticate(context.Background(), member("member"), domain.UserTypeUser)

		_, err := f.service.Update(context.Background(), request(nil))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "broadcasts")
	})
}
