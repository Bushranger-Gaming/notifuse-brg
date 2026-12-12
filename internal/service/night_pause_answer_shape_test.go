package service

import (
	"context"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Everywhere night_pause is answered it has exactly one shape: {mode, from, to}, "follow"
// when the level has no setting of its own — never the table row with its kind, ref,
// updated_at and updated_by. The flows', the broadcasts' and the sender domains' answers
// all carry it beside what is in force.

// strPtrForShape is a string pointer, the shape the rows carry their times in.
func strPtrForShape(v string) *string { return &v }

func TestTheNightPauseAnswerShape(t *testing.T) {
	rule := domain.DefaultNightPauseRule()
	// 04:00 Brisbane: the default window holds.
	now := time.Date(2026, 12, 11, 18, 0, 0, 0, time.UTC)
	own := map[domain.NightPauseKey]domain.NightPauseRow{
		domain.NightPauseKey{Kind: domain.NightPauseKindBroadcast, Ref: "bc-1"}: {
			Kind: domain.NightPauseKindBroadcast, Ref: "bc-1",
			Mode: domain.NightPauseModeHours, From: strPtrForShape("02:00"), To: strPtrForShape("05:00"),
			UpdatedAt: now, UpdatedBy: "someone",
		},
	}

	t.Run("a flow's answer carries follow when it has no setting of its own", func(t *testing.T) {
		flows := &AutomationService{}
		flow := &domain.Automation{ID: "flow-1"}
		flows.applyNightPause(flow, own, rule)
		require.NotNil(t, flow.NightPause)
		assert.Equal(t, domain.NightPauseSetting{Mode: domain.NightPauseModeFollow}, *flow.NightPause)
		require.NotNil(t, flow.NightPauseInForce)
		assert.Equal(t, domain.NightPauseSourceWorkspace, flow.NightPauseInForce.Source)

		withRow := &domain.Automation{ID: "flow-with-row"}
		ownFlow := map[domain.NightPauseKey]domain.NightPauseRow{
			domain.NightPauseKey{Kind: domain.NightPauseKindAutomation, Ref: "flow-with-row"}: {
				Kind: domain.NightPauseKindAutomation, Ref: "flow-with-row", Mode: domain.NightPauseModeNever,
			},
		}
		flows.applyNightPause(withRow, ownFlow, rule)
		require.NotNil(t, withRow.NightPause)
		assert.Equal(t, domain.NightPauseSetting{Mode: domain.NightPauseModeNever}, *withRow.NightPause)

		// No repo wired: the fields are absent, not follow.
		absent := &domain.Automation{ID: "flow-2"}
		flows.applyNightPause(absent, nil, rule)
		assert.Nil(t, absent.NightPause)
		assert.Nil(t, absent.NightPauseInForce)
	})

	t.Run("a broadcast's answer carries its setting and nothing of the row", func(t *testing.T) {
		shows := &BroadcastService{}
		show := &domain.Broadcast{ID: "bc-1"}
		shows.applyNightPause(show, own, rule)
		require.NotNil(t, show.NightPause)
		assert.Equal(t, domain.NightPauseSetting{Mode: domain.NightPauseModeHours, From: "02:00", To: "05:00"}, *show.NightPause)
		require.NotNil(t, show.NightPauseInForce)
		assert.Equal(t, domain.NightPauseSourceCampaign, show.NightPauseInForce.Source)

		following := &domain.Broadcast{ID: "bc-2"}
		shows.applyNightPause(following, own, rule)
		require.NotNil(t, following.NightPause)
		assert.Equal(t, domain.NightPauseSetting{Mode: domain.NightPauseModeFollow}, *following.NightPause)
	})

	t.Run("a sender domain's answer carries follow when it has no setting of its own", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		log := quietLogger(t)
		night := mocks.NewMockNightPauseRepository(ctrl)
		night.EXPECT().List(gomock.Any(), "ws-1").Return([]domain.NightPauseRow{
			{Kind: domain.NightPauseKindSender, Ref: "with.example.com", Mode: domain.NightPauseModeNever},
		}, nil)
		service := &SenderDomainService{nightPauseRepo: night, logger: log}

		views := []domain.SenderDomainView{
			{SenderDomain: domain.SenderDomain{Domain: "with.example.com"}},
			{SenderDomain: domain.SenderDomain{Domain: "without.example.com"}},
		}
		service.describeNightPause(context.Background(), &domain.Workspace{ID: "ws-1"}, views, now)

		require.NotNil(t, views[0].NightPause)
		assert.Equal(t, domain.NightPauseSetting{Mode: domain.NightPauseModeNever}, *views[0].NightPause)
		require.NotNil(t, views[1].NightPause)
		assert.Equal(t, domain.NightPauseSetting{Mode: domain.NightPauseModeFollow}, *views[1].NightPause)
		require.NotNil(t, views[1].NightPauseInForce)
		assert.Equal(t, domain.NightPauseSourceWorkspace, views[1].NightPauseInForce.Source)
	})
}
