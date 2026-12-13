package service

import (
	"context"
	"errors"
	"testing"

	"github.com/golang/mock/gomock"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

func TestSenderDomainServiceList_UncheckedShare(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T, records map[string]*domain.SenderDomain) *senderDomainFixture {
		f := newSenderDomainFixture(t)
		f.workspace = providerLimitsWorkspace()
		f.records = records
		f.ownUncheckedCounts = true
		f.authenticate(ctx, member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		f.holdRecords()
		return f
	}
	viewOf := func(views []domain.SenderDomainView, name string) domain.SenderDomainView {
		for _, view := range views {
			if view.Domain == name {
				return view
			}
		}
		t.Fatalf("no view of %s", name)
		return domain.SenderDomainView{}
	}

	t.Run("every domain has one, warming or not: the default share of its cap, what was sent of it and how many wait", func(t *testing.T) {
		own := 20
		f := setup(t, map[string]*domain.SenderDomain{
			"warm.example.com":  warmingProviderRecord(480, nil),
			"plain.example.com": {Domain: "plain.example.com", DailyCap: 1000, UncheckedSharePct: &own},
		})
		f.repo.EXPECT().UncheckedShareCounts(gomock.Any(), senderDomainWorkspaceID, gomock.Any()).
			Return(map[string]domain.UncheckedShareCounts{
				"warm.example.com":  {Sent24h: 300, Unchecked24h: 12, Waiting: 40},
				"plain.example.com": {Sent24h: 900, Unchecked24h: 150, Waiting: 7},
			}, nil).Times(1)

		views, err := f.service.List(ctx, senderDomainWorkspaceID)

		require.NoError(t, err)
		warm := viewOf(views, "warm.example.com").UncheckedShare
		require.NotNil(t, warm)
		assert.Equal(t, domain.SenderUncheckedShare{SharePct: 5, Source: "default", DayLimit: 24, Sent24h: 12, Waiting: 40}, *warm, "floor(5% of 480)")
		plain := viewOf(views, "plain.example.com").UncheckedShare
		require.NotNil(t, plain)
		assert.Equal(t, domain.SenderUncheckedShare{SharePct: 20, Source: "domain", DayLimit: 200, Sent24h: 150, Waiting: 7}, *plain, "floor(20% of 1000)")
	})

	t.Run("a domain with no record has no daily limit: its day is what it sent in the last 24 hours", func(t *testing.T) {
		f := setup(t, map[string]*domain.SenderDomain{})
		f.repo.EXPECT().UncheckedShareCounts(gomock.Any(), senderDomainWorkspaceID, gomock.Any()).
			Return(map[string]domain.UncheckedShareCounts{"warm.example.com": {Sent24h: 100, Unchecked24h: 3}}, nil).Times(1)

		views, err := f.service.List(ctx, senderDomainWorkspaceID)

		require.NoError(t, err)
		share := viewOf(views, "warm.example.com").UncheckedShare
		require.NotNil(t, share)
		assert.False(t, viewOf(views, "warm.example.com").HasRecord)
		assert.Equal(t, domain.SenderUncheckedShare{SharePct: 5, Source: "default", DayLimit: 5, Sent24h: 3}, *share, "floor(5% of 100)")
	})

	t.Run("at least one, unless the share is nothing", func(t *testing.T) {
		zero := 0
		f := setup(t, map[string]*domain.SenderDomain{"warm.example.com": {Domain: "warm.example.com", DailyCap: 10, UncheckedSharePct: &zero}})
		f.repo.EXPECT().UncheckedShareCounts(gomock.Any(), senderDomainWorkspaceID, gomock.Any()).Return(map[string]domain.UncheckedShareCounts{}, nil).Times(1)
		views, err := f.service.List(ctx, senderDomainWorkspaceID)
		require.NoError(t, err)
		assert.Equal(t, 0, viewOf(views, "warm.example.com").UncheckedShare.DayLimit)

		f = setup(t, map[string]*domain.SenderDomain{"warm.example.com": {Domain: "warm.example.com", DailyCap: 10}})
		f.repo.EXPECT().UncheckedShareCounts(gomock.Any(), senderDomainWorkspaceID, gomock.Any()).Return(map[string]domain.UncheckedShareCounts{}, nil).Times(1)
		views, err = f.service.List(ctx, senderDomainWorkspaceID)
		require.NoError(t, err)
		assert.Equal(t, 1, viewOf(views, "warm.example.com").UncheckedShare.DayLimit, "5% of 10 is under one: one")
	})

	t.Run("a read that fails leaves the field out, not the page blank", func(t *testing.T) {
		f := setup(t, map[string]*domain.SenderDomain{"warm.example.com": warmingProviderRecord(480, nil)})
		f.repo.EXPECT().UncheckedShareCounts(gomock.Any(), senderDomainWorkspaceID, gomock.Any()).Return(nil, errors.New("down")).Times(1)
		views, err := f.service.List(ctx, senderDomainWorkspaceID)
		require.NoError(t, err)
		assert.Nil(t, viewOf(views, "warm.example.com").UncheckedShare)
	})
}
