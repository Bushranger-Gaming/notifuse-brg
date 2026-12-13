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
	// rules is the cancel_on_release rule the last release Patch ran under, set by holdPatch
	// so a test can say the workspace's own rule reached the cancelling.
	rules domain.CancelOnReleaseRule
	// workspace is what the workspace repository holds, with the integrations the test gives it.
	workspace *domain.Workspace
	// records is what the sender domain repository holds, by domain.
	records map[string]*domain.SenderDomain
	// ownSendTimes says the test sets its own expectation of the read of the sends per
	// destination group, so holdRecords sets none.
	ownSendTimes bool
	// ownUncheckedCounts says the test sets its own expectation of the read of the unchecked
	// share's counts.
	ownUncheckedCounts bool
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
	log.EXPECT().WithFields(gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Error(gomock.Any()).AnyTimes()
	log.EXPECT().Warn(gomock.Any()).AnyTimes()
	log.EXPECT().Info(gomock.Any()).AnyTimes()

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

// holdWorkspace has the workspace repository answer with f.workspace, or a bare workspace
// (no saved sending rules) when the test set none: the release's cancelling then runs on the
// default cancel_on_release rule.
func (f *senderDomainFixture) holdWorkspace() {
	workspace := f.workspace
	if workspace == nil {
		workspace = &domain.Workspace{ID: senderDomainWorkspaceID}
	}
	f.wsRepo.EXPECT().GetByID(gomock.Any(), senderDomainWorkspaceID).Return(workspace, nil)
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
	f.holdPatch()
	f.repo.EXPECT().StatsSince(gomock.Any(), senderDomainWorkspaceID, gomock.Any()).
		Return(map[string]domain.SenderDomainStats{}, nil).AnyTimes()
	f.repo.EXPECT().PoolUsers(gomock.Any(), senderDomainWorkspaceID).Return(nil, nil).AnyTimes()
	if !f.ownUncheckedCounts {
		f.repo.EXPECT().UncheckedShareCounts(gomock.Any(), senderDomainWorkspaceID, gomock.Any()).
			Return(map[string]domain.UncheckedShareCounts{}, nil).AnyTimes()
	}
	if !f.ownSendTimes {
		f.repo.EXPECT().SendTimesSince(gomock.Any(), senderDomainWorkspaceID, gomock.Any(), gomock.Any()).
			Return(map[string]domain.DomainSends{}, nil).AnyTimes()
	}
}

// holdPatch has the repository's Patch answer from f.records the way the transaction does: the
// request is applied to the record that is there, a refused one writes nothing, and what was
// there before and what is there now come back. The rules are kept, so a test can say what
// the cancelling was handed; a write the fixture's records read as a release answers the
// rule's numbers rather than zeroes.
func (f *senderDomainFixture) holdPatch() {
	f.repo.EXPECT().Patch(gomock.Any(), senderDomainWorkspaceID, gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, req *domain.UpdateSenderDomainRequest, rules domain.CancelOnReleaseRule, now time.Time, by string) (*domain.SenderDomain, *domain.SenderDomain, domain.SenderDomainReleaseCounts, error) {
			name := domain.NormalizeSenderDomain(req.Domain)
			before := f.records[name]
			record := req.AppliedTo(before, now, by)
			if err := req.CheckWarmupTarget(&record); err != nil {
				return nil, nil, domain.SenderDomainReleaseCounts{}, err
			}
			release := domain.SenderDomainReleaseCounts{}
			if domain.ReleasesHeldMail(before, &record) {
				release = domain.SenderDomainReleaseCounts{ReleasedWaiting: 3, CancelledSelfExcluded: 2, CancelledDisabled: 1}
				f.rules = rules
			}
			if !req.Preview {
				f.records[name] = &record
			}
			return before, &record, release, nil
		}).AnyTimes()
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
	rules := utcDayRules()
	workspace.Settings.SendingRules = &rules
	return workspace
}

// utcDayRules are the default rules with the sending day from 00:00 UTC, which these tests count in.
func utcDayRules() domain.SendingRules {
	rules := domain.DefaultSendingRules()
	rules.SendingDayResetUTC = "00:00"
	return rules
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
		assert.Equal(t, 480, views[1].DailyCap,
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
		f.repo.EXPECT().UncheckedShareCounts(gomock.Any(), senderDomainWorkspaceID, gomock.Any()).Return(nil, nil)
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
		f.repo.EXPECT().UncheckedShareCounts(gomock.Any(), senderDomainWorkspaceID, gomock.Any()).Return(nil, nil)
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
		f.repo.EXPECT().UncheckedShareCounts(gomock.Any(), senderDomainWorkspaceID, gomock.Any()).Return(nil, nil)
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
		f.holdWorkspace()
		f.holdRecords()

		record, _, err := f.service.Update(context.Background(), request(nil))
		require.NoError(t, err)
		assert.Equal(t, 1200, record.DailyCap)
		assert.Equal(t, "caller", record.UpdatedBy)
		assert.False(t, record.UpdatedAt.After(f.now), "the clock the service keeps")
	})

	t.Run("a record that does not exist starts from the seed cap", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.records = map[string]*domain.SenderDomain{}
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		f.holdRecords()

		record, _, err := f.service.Update(context.Background(), request(func(r *domain.UpdateSenderDomainRequest) {
			r.DailyCap = nil
		}))
		require.NoError(t, err)
		assert.Equal(t, 480, record.DailyCap)
	})

	t.Run("a domain named with capitals or padding is the stored record, not a new one", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		warm := domain.SenderWarmupStatusWarm
		f.records = map[string]*domain.SenderDomain{
			"mail.example.com": {Domain: "mail.example.com", DailyCap: 976, WarmupStatus: &warm},
		}
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		f.holdRecords()

		record, _, err := f.service.Update(context.Background(), request(func(r *domain.UpdateSenderDomainRequest) {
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
		// Refused before anything is read: not the workspace, not the record.
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdPatch()

		_, _, err := f.service.Update(context.Background(), request(func(r *domain.UpdateSenderDomainRequest) {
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
		f.holdWorkspace()
		f.holdRecords()

		record, _, err := f.service.Update(context.Background(), request(func(r *domain.UpdateSenderDomainRequest) {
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
		f.holdWorkspace()
		f.holdRecords()

		_, _, err := f.service.Update(context.Background(), request(func(r *domain.UpdateSenderDomainRequest) {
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
		f.holdWorkspace()
		f.holdRecords()

		_, _, err := f.service.Update(context.Background(), request(func(r *domain.UpdateSenderDomainRequest) {
			r.WarmupStatus = senderDomainStrPtr(domain.SenderWarmupStatusWarm)
			r.WarmupTargetCap = senderDomainIntPtr(9095)
			r.DailyCap = senderDomainIntPtr(20000)
		}))
		require.NoError(t, err)
	})

	t.Run("writes through one patch, reads only the rules first, and audits the pair the patch committed", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		// The workspace is read once for the cancel_on_release rule the cancelling inside the
		// patch needs, and then only Patch is expected: a read of the record before it, which
		// another writer could have outdated by the time of the write, would fail the test as
		// an unexpected call.
		f.holdWorkspace()
		held := &domain.SenderDomain{Domain: "mail.example.com", DailyCap: 2000, UpdatedBy: "controller"}
		committed := &domain.SenderDomain{Domain: "mail.example.com", DailyCap: 1200, UpdatedBy: "caller"}
		f.repo.EXPECT().Patch(gomock.Any(), senderDomainWorkspaceID, gomock.Any(), gomock.Any(), f.now, "caller").
			DoAndReturn(func(_ context.Context, _ string, req *domain.UpdateSenderDomainRequest, _ domain.CancelOnReleaseRule, _ time.Time, _ string) (*domain.SenderDomain, *domain.SenderDomain, domain.SenderDomainReleaseCounts, error) {
				assert.Equal(t, "mail.example.com", req.Domain, "the name the record is stored under")
				require.NotNil(t, req.DailyCap)
				assert.Equal(t, 1200, *req.DailyCap)
				assert.Nil(t, req.WarmupDay, "a field the request did not name is not sent to be written")
				return held, committed, domain.SenderDomainReleaseCounts{}, nil
			})

		audit := domain.NewAuditRecord("", "", "")
		ctx := domain.WithAuditRecord(context.Background(), audit)
		record, _, err := f.service.Update(ctx, request(func(r *domain.UpdateSenderDomainRequest) { r.Domain = " Mail.Example.com " }))

		require.NoError(t, err)
		assert.Equal(t, committed, record)
		event, _ := audit.Finalize(200)
		assert.Equal(t, domain.AuditTargetSenderDomain, event.TargetType)
		assert.Equal(t, "mail.example.com", event.TargetID)
		require.Contains(t, event.Changes, "daily_cap")
		assert.EqualValues(t, 2000, event.Changes["daily_cap"].Old, "the cap the transaction found, not one read before")
		assert.EqualValues(t, 1200, event.Changes["daily_cap"].New)
		assert.NotContains(t, event.Metadata, "release", "a plain cap write is not a release, and no release numbers are recorded for it")
	})

	t.Run("a domain with no record is audited as a record that did not exist", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		created := &domain.SenderDomain{Domain: "mail.example.com", DailyCap: 1200, UpdatedBy: "caller"}
		f.repo.EXPECT().Patch(gomock.Any(), senderDomainWorkspaceID, gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			Return(nil, created, domain.SenderDomainReleaseCounts{}, nil)

		audit := domain.NewAuditRecord("", "", "")
		_, _, err := f.service.Update(domain.WithAuditRecord(context.Background(), audit), request(nil))

		require.NoError(t, err)
		event, _ := audit.Finalize(200)
		require.Contains(t, event.Changes, "record")
		assert.Equal(t, false, event.Changes["record"].Old)
		assert.Equal(t, true, event.Changes["record"].New)
	})

	t.Run("a refusal of the record is the caller's error, and no audit row records a change", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		f.repo.EXPECT().Patch(gomock.Any(), senderDomainWorkspaceID, gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			Return(nil, nil, domain.SenderDomainReleaseCounts{}, domain.NewValidationError("daily_cap must be at most the warm-up target 9095 while the domain is warming up"))

		audit := domain.NewAuditRecord("", "", "")
		_, _, err := f.service.Update(domain.WithAuditRecord(context.Background(), audit), request(nil))

		var validation domain.ValidationError
		require.ErrorAs(t, err, &validation)
		event, _ := audit.Finalize(400)
		assert.Empty(t, event.Changes)
	})

	t.Run("a failed write is an error", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		f.repo.EXPECT().Patch(gomock.Any(), senderDomainWorkspaceID, gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			Return(nil, nil, domain.SenderDomainReleaseCounts{}, errors.New("boom"))

		_, _, err := f.service.Update(context.Background(), request(nil))

		assert.ErrorContains(t, err, "boom")
	})

	t.Run("a member without the grant is refused", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.authenticate(context.Background(), member("member"), domain.UserTypeUser)

		_, _, err := f.service.Update(context.Background(), request(nil))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "broadcasts")
	})
}

// A release of held mail: the workspace's own cancel_on_release rule reaches the
// cancelling inside the write, the answer carries the numbers, and so does the audit row —
// numbers only, never an address.
func TestSenderDomainServiceUpdateRelease(t *testing.T) {
	// A fresh held record per subtest: the fixture's write lands in the map it is given.
	held := func() map[string]*domain.SenderDomain {
		return map[string]*domain.SenderDomain{
			"mail.example.com": {
				Domain:   "mail.example.com",
				DailyCap: 480,
				State:    domain.SenderDomainStateHeldManual,
			},
		}
	}
	releaseRequest := func(preview bool) domain.UpdateSenderDomainRequest {
		state, reason := domain.SenderDomainStateActive, "the provider fixed it"
		return domain.UpdateSenderDomainRequest{
			WorkspaceID: senderDomainWorkspaceID,
			Domain:      "mail.example.com",
			State:       &state,
			StateReason: &reason,
			Preview:     preview,
		}
	}

	t.Run("answers the numbers, runs under the workspace's rule, and audits them", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.records = held()
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		f.holdRecords()

		audit := domain.NewAuditRecord("", "", "")
		record, release, err := f.service.Update(domain.WithAuditRecord(context.Background(), audit), releaseRequest(false))

		require.NoError(t, err)
		assert.Equal(t, domain.SenderDomainStateActive, record.State)
		assert.Equal(t, domain.SenderDomainReleaseCounts{ReleasedWaiting: 3, CancelledSelfExcluded: 2, CancelledDisabled: 1}, release)
		assert.Equal(t, domain.DefaultCancelOnReleaseRule(), f.rules,
			"a workspace that never saved its rules releases under the default cancelling")

		event, _ := audit.Finalize(200)
		require.Contains(t, event.Metadata, "release")
		assert.Equal(t, &domain.SenderDomainReleaseCounts{ReleasedWaiting: 3, CancelledSelfExcluded: 2, CancelledDisabled: 1},
			event.Metadata["release"], "the audit row carries the numbers of the cancelling")
		assert.Contains(t, event.Metadata, "state_change_reason", "the release's reason is audited beside them")
	})

	t.Run("a workspace's own rule is what the cancelling runs under", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.workspace = &domain.Workspace{ID: senderDomainWorkspaceID}
		own := utcDayRules()
		own.CancelOnRelease = domain.CancelOnReleaseRule{Checks: []domain.CancelOnReleaseCheck{
			{Field: "custom_string_7", BlockIfEquals: []string{"yes"}},
			{Field: "custom_string_9", BlockIfEquals: []string{"yes"}},
		}}
		require.NoError(t, own.Validate())
		f.workspace.Settings.SendingRules = &own
		f.records = held()
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		f.holdRecords()

		_, _, err := f.service.Update(context.Background(), releaseRequest(false))

		require.NoError(t, err)
		assert.Equal(t, own.CancelOnRelease, f.rules)
	})

	t.Run("a preview answers the same numbers and writes nothing, not even an audit row", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.records = held()
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		f.holdRecords()

		audit := domain.NewAuditRecord("", "", "")
		record, release, err := f.service.Update(domain.WithAuditRecord(context.Background(), audit), releaseRequest(true))

		require.NoError(t, err)
		assert.Equal(t, domain.SenderDomainStateActive, record.State, "the preview answers the record the request would make")
		assert.Equal(t, domain.SenderDomainReleaseCounts{ReleasedWaiting: 3, CancelledSelfExcluded: 2, CancelledDisabled: 1}, release)
		assert.Equal(t, domain.SenderDomainStateHeldManual, f.records["mail.example.com"].State,
			"the hold stands: the preview committed nothing")
		event, skipped := audit.Finalize(200)
		assert.True(t, skipped || len(event.Changes) == 0, "a preview records no change")
		assert.NotContains(t, event.Metadata, "release")
	})

	t.Run("a cancelling that fails fails the release, and the hold stands", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		before := &domain.SenderDomain{Domain: "mail.example.com", DailyCap: 480, State: domain.SenderDomainStateHeldManual}
		f.repo.EXPECT().Patch(gomock.Any(), senderDomainWorkspaceID, gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			Return(before, nil, domain.SenderDomainReleaseCounts{}, errors.New("failed to cancel the queued emails of blocked contacts: lock timeout"))

		_, _, err := f.service.Update(context.Background(), releaseRequest(false))

		assert.ErrorContains(t, err, "cancel")
	})
}
