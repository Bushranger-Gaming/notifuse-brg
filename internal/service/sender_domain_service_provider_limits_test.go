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
)

// providerLimitsWorkspace has two email integrations with a sender each on warm.example.com.
// The first is hand-set to 5 per window with Microsoft 2 of them (40%) and Gmail 4 (80%); the
// second to 10 per window with Microsoft 3 (30%) and no limit for Gmail.
func providerLimitsWorkspace() *domain.Workspace {
	workspace := senderDomainWorkspace()
	workspace.Integrations = domain.Integrations{
		{
			ID: "first", Name: "First", Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{
				Senders: []domain.EmailSender{domain.NewEmailSender("a@warm.example.com", "A")},
				Throttle: &domain.ThrottleSettings{Enabled: true, PerDestination: true, MaxPerWindow: 5, WindowSeconds: 900,
					GroupLimits: map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 2, domain.DestinationGroupGmail: 4}},
			},
		},
		{
			ID: "second", Name: "Second", Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{
				Senders: []domain.EmailSender{domain.NewEmailSender("b@warm.example.com", "B")},
				Throttle: &domain.ThrottleSettings{Enabled: true, PerDestination: true, MaxPerWindow: 10, WindowSeconds: 900,
					GroupLimits: map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 3}},
			},
		},
	}
	return workspace
}

func warmingProviderRecord(cap float64, shares map[domain.DestinationGroup]int) *domain.SenderDomain {
	status := domain.SenderWarmupStatusWarming
	return &domain.SenderDomain{
		Domain: "warm.example.com", DailyCap: 480, WarmupEnabled: true, WarmupStatus: &status,
		WarmupCap: &cap, ProviderShares: shares,
	}
}

func limitOf(view domain.SenderDomainView, group domain.DestinationGroup) *domain.SenderProviderLimit {
	for i := range view.ProviderLimits {
		if view.ProviderLimits[i].Group == group {
			return &view.ProviderLimits[i]
		}
	}
	return nil
}

func TestSenderDomainServiceList_ProviderLimits(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T, record *domain.SenderDomain) *senderDomainFixture {
		f := newSenderDomainFixture(t)
		f.workspace = providerLimitsWorkspace()
		f.records = map[string]*domain.SenderDomain{"warm.example.com": record}
		f.ownSendTimes = true
		f.authenticate(ctx, member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		f.holdRecords()
		return f
	}
	at := func(f *senderDomainFixture, minutes int) time.Time {
		return f.now.Add(-time.Duration(minutes) * time.Minute)
	}

	t.Run("the share, whose it is, what it comes to today and what was sent, in one read for every warming domain", func(t *testing.T) {
		f := setup(t, warmingProviderRecord(480, map[domain.DestinationGroup]int{domain.DestinationGroupYahoo: 25}))
		f.repo.EXPECT().SendTimesSince(gomock.Any(), senderDomainWorkspaceID, []string{"warm.example.com"}, f.now.Add(-24*time.Hour)).
			Return(map[string]domain.DomainSends{
				"warm.example.com": {ByGroup: map[domain.DestinationGroup][]time.Time{
					domain.DestinationGroupMicrosoft: {at(f, 10), at(f, 20), at(f, 30)},
					domain.DestinationGroupYahoo:     {at(f, 5)},
				}},
			}, nil).Times(1)

		views, err := f.service.List(ctx, senderDomainWorkspaceID)

		require.NoError(t, err)
		require.Len(t, views, 1)
		view := views[0]
		microsoft := limitOf(view, domain.DestinationGroupMicrosoft)
		require.NotNil(t, microsoft)
		assert.Equal(t, 30.0, microsoft.SharePct, "two integrations, 40% and 30%: the lowest")
		assert.Equal(t, domain.ProviderLimitSourceIntegration, microsoft.Source)
		assert.Equal(t, 144, microsoft.DayLimit, "floor(480 * 30%)")
		require.NotNil(t, microsoft.Sent24h)
		assert.Equal(t, 3, *microsoft.Sent24h)
		yahoo := limitOf(view, domain.DestinationGroupYahoo)
		require.NotNil(t, yahoo)
		assert.Equal(t, 25.0, yahoo.SharePct)
		assert.Equal(t, domain.ProviderLimitSourceDomain, yahoo.Source, "the domain names it")
		assert.Equal(t, 120, yahoo.DayLimit)
		assert.Equal(t, 1, *yahoo.Sent24h)
		gmail := limitOf(view, domain.DestinationGroupGmail)
		require.NotNil(t, gmail)
		assert.Equal(t, 80.0, gmail.SharePct, "only the first integration limits Gmail: its 80%")
		assert.Equal(t, 0, *gmail.Sent24h)
		assert.Nil(t, limitOf(view, domain.DestinationGroupApple), "no integration and no domain names a limit for Apple")
		assert.Nil(t, limitOf(view, domain.DestinationGroupOther))
	})

	t.Run("a share of 100 is no limit and a share of 0 is a limit of nothing", func(t *testing.T) {
		f := setup(t, warmingProviderRecord(480, map[domain.DestinationGroup]int{
			domain.DestinationGroupMicrosoft: 100, domain.DestinationGroupGmail: 0,
		}))
		f.repo.EXPECT().SendTimesSince(gomock.Any(), senderDomainWorkspaceID, gomock.Any(), gomock.Any()).
			Return(map[string]domain.DomainSends{}, nil)

		views, err := f.service.List(ctx, senderDomainWorkspaceID)

		require.NoError(t, err)
		assert.Nil(t, limitOf(views[0], domain.DestinationGroupMicrosoft), "100 is no limit, whatever the integrations say")
		gmail := limitOf(views[0], domain.DestinationGroupGmail)
		require.NotNil(t, gmail)
		assert.Equal(t, 0.0, gmail.SharePct)
		assert.Equal(t, 0, gmail.DayLimit)
	})

	t.Run("a domain whose warm-up is off has none, and nothing is read for it", func(t *testing.T) {
		record := warmingProviderRecord(480, map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 40})
		record.WarmupEnabled = false
		f := setup(t, record)
		f.repo.EXPECT().SendTimesSince(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

		views, err := f.service.List(ctx, senderDomainWorkspaceID)

		require.NoError(t, err)
		require.NotNil(t, views[0].ProviderLimits, "an empty list, not null")
		assert.Empty(t, views[0].ProviderLimits)
	})

	t.Run("a read that fails leaves the counts null, not the page blank", func(t *testing.T) {
		f := setup(t, warmingProviderRecord(480, nil))
		f.repo.EXPECT().SendTimesSince(gomock.Any(), senderDomainWorkspaceID, gomock.Any(), gomock.Any()).
			Return(nil, errors.New("boom"))

		views, err := f.service.List(ctx, senderDomainWorkspaceID)

		require.NoError(t, err)
		microsoft := limitOf(views[0], domain.DestinationGroupMicrosoft)
		require.NotNil(t, microsoft)
		assert.Nil(t, microsoft.Sent24h)
		assert.Equal(t, 144, microsoft.DayLimit)
	})
}
