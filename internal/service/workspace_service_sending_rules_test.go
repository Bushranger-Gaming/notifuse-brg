package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

const sendingRulesWorkspaceID = "ws1"

func rulesOwner(ctx context.Context) (context.Context, *domain.User, *domain.UserWorkspace, error) {
	return ctx, &domain.User{ID: "owner"}, &domain.UserWorkspace{UserID: "owner", WorkspaceID: sendingRulesWorkspaceID, Role: "owner"}, nil
}

func rulesMemberWith(permissions domain.UserPermissions) func(ctx context.Context) (context.Context, *domain.User, *domain.UserWorkspace, error) {
	return func(ctx context.Context) (context.Context, *domain.User, *domain.UserWorkspace, error) {
		return ctx, &domain.User{ID: "member"}, &domain.UserWorkspace{UserID: "member", WorkspaceID: sendingRulesWorkspaceID, Role: "member", Permissions: permissions}, nil
	}
}

func rulesAuthenticateAs(f *workspaceAuditFixture, who func(ctx context.Context) (context.Context, *domain.User, *domain.UserWorkspace, error)) {
	f.auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), sendingRulesWorkspaceID).
		DoAndReturn(func(ctx context.Context, _ string) (context.Context, *domain.User, *domain.UserWorkspace, error) {
			return who(ctx)
		})
}

func TestWorkspaceService_GetSendingRules(t *testing.T) {
	t.Run("a workspace that never saved them answers the defaults", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		rulesAuthenticateAs(f, rulesOwner)
		f.repo.EXPECT().GetByID(gomock.Any(), sendingRulesWorkspaceID).
			Return(&domain.Workspace{ID: sendingRulesWorkspaceID, Settings: domain.WorkspaceSettings{Timezone: "UTC"}}, nil)

		rules, err := f.service.GetSendingRules(context.Background(), sendingRulesWorkspaceID)

		require.NoError(t, err)
		assert.Equal(t, domain.DefaultSendingRules(), *rules)
	})

	t.Run("saved rules are answered with the default of every field not saved", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		rulesAuthenticateAs(f, rulesOwner)
		saved := domain.DefaultSendingRules()
		saved.BounceAlert.RatePct = 8
		f.repo.EXPECT().GetByID(gomock.Any(), sendingRulesWorkspaceID).
			Return(&domain.Workspace{ID: sendingRulesWorkspaceID, Settings: domain.WorkspaceSettings{SendingRules: &saved}}, nil)

		rules, err := f.service.GetSendingRules(context.Background(), sendingRulesWorkspaceID)

		require.NoError(t, err)
		assert.Equal(t, 8.0, rules.BounceAlert.RatePct)
		assert.Equal(t, 200, rules.BounceAlert.MinSent)
	})

	t.Run("an API key with read access to the workspace may read them", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		rulesAuthenticateAs(f, rulesMemberWith(domain.UserPermissions{domain.PermissionResourceWorkspace: {Read: true}}))
		f.repo.EXPECT().GetByID(gomock.Any(), sendingRulesWorkspaceID).Return(&domain.Workspace{ID: sendingRulesWorkspaceID}, nil)

		_, err := f.service.GetSendingRules(context.Background(), sendingRulesWorkspaceID)

		assert.NoError(t, err)
	})

	t.Run("a member who can only write the workspace may read them, as GetWorkspace allows", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		rulesAuthenticateAs(f, rulesMemberWith(domain.UserPermissions{domain.PermissionResourceWorkspace: {Write: true}}))
		f.repo.EXPECT().GetByID(gomock.Any(), sendingRulesWorkspaceID).Return(&domain.Workspace{ID: sendingRulesWorkspaceID}, nil)

		_, err := f.service.GetSendingRules(context.Background(), sendingRulesWorkspaceID)

		assert.NoError(t, err)
	})

	t.Run("a member with no access to the workspace settings may not", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		rulesAuthenticateAs(f, rulesMemberWith(domain.UserPermissions{domain.PermissionResourceContacts: {Read: true, Write: true}}))

		rules, err := f.service.GetSendingRules(context.Background(), sendingRulesWorkspaceID)

		assert.Nil(t, rules)
		var denied *domain.PermissionError
		assert.ErrorAs(t, err, &denied)
	})

	t.Run("a caller who is not in the workspace gets nothing, and its settings are never loaded", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		f.auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), sendingRulesWorkspaceID).
			Return(context.Background(), nil, nil, domain.ErrUserNotInWorkspace)

		rules, err := f.service.GetSendingRules(context.Background(), sendingRulesWorkspaceID)

		assert.Nil(t, rules)
		assert.ErrorIs(t, err, domain.ErrUserNotInWorkspace)
	})

	t.Run("the rules are read from the workspace the caller is a member of, never another", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		rulesAuthenticateAs(f, rulesOwner)
		// GetByID is only ever expected for ws1: gomock fails the test on a call for any other id.
		f.repo.EXPECT().GetByID(gomock.Any(), sendingRulesWorkspaceID).Return(&domain.Workspace{ID: sendingRulesWorkspaceID}, nil)

		_, err := f.service.GetSendingRules(context.Background(), sendingRulesWorkspaceID)

		assert.NoError(t, err)
	})
}

func TestWorkspaceService_UpdateSendingRules(t *testing.T) {
	changed := func() *domain.SendingRules {
		rules := domain.DefaultSendingRules()
		rules.BounceAlert.RatePct = 6
		rules.DeliverabilityThresholds.ComplaintAmberPct = 0.2
		rules.DeliverabilityThresholds.ComplaintRedPct = 0.5
		return &rules
	}

	t.Run("a member is refused, even one with full access, and nothing is loaded or written", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		rulesAuthenticateAs(f, rulesMemberWith(domain.NewFullPermissions()))

		rules, err := f.service.UpdateSendingRules(context.Background(), sendingRulesWorkspaceID, changed())

		assert.Nil(t, rules)
		var unauthorized *domain.ErrUnauthorized
		require.ErrorAs(t, err, &unauthorized)
		assert.Contains(t, unauthorized.Message, "owners")
	})

	t.Run("rules that cannot work are refused before the workspace is loaded", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		rulesAuthenticateAs(f, rulesOwner)
		invalid := changed()
		invalid.DeliverabilityThresholds.ComplaintRedPct = 0.1

		_, err := f.service.UpdateSendingRules(context.Background(), sendingRulesWorkspaceID, invalid)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "complaint_red_pct")
	})

	t.Run("no rules at all is refused", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		rulesAuthenticateAs(f, rulesOwner)

		_, err := f.service.UpdateSendingRules(context.Background(), sendingRulesWorkspaceID, nil)

		assert.Error(t, err)
	})

	t.Run("the pause of all marketing is not the form's: a page opened before somebody pressed it does not undo it", func(t *testing.T) {
		for _, sent := range []*domain.MarketingPause{nil, {On: false}} {
			f := newWorkspaceAuditFixture(t)
			rulesAuthenticateAs(f, rulesOwner)
			paused := domain.DefaultSendingRules()
			paused.MarketingPause = &domain.MarketingPause{On: true, By: "tony@example.test"}
			f.repo.EXPECT().GetByID(gomock.Any(), sendingRulesWorkspaceID).Return(&domain.Workspace{ID: sendingRulesWorkspaceID, Settings: domain.WorkspaceSettings{SendingRules: &paused}}, nil).MinTimes(1)
			var updated *domain.Workspace
			f.repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ws *domain.Workspace) error {
				updated = ws
				return nil
			})
			rules := changed()
			rules.MarketingPause = sent
			_, err := f.service.UpdateSendingRules(context.Background(), sendingRulesWorkspaceID, rules)
			require.NoError(t, err)
			assert.Equal(t, &domain.MarketingPause{On: true, By: "tony@example.test"}, updated.Settings.SendingRules.MarketingPause)
		}
	})

	t.Run("the comparison's switch is not the form's: a save that carries another word changes nothing of it, and the answer and the audit log show what is stored", func(t *testing.T) {
		for _, stored := range []string{domain.DecisionShadowOn, domain.DecisionShadowOff} {
			for _, sent := range []string{domain.DecisionShadowOn, domain.DecisionShadowOff} {
				f := newWorkspaceAuditFixture(t)
				ctx, record := auditContext()
				rulesAuthenticateAs(f, func(c context.Context) (context.Context, *domain.User, *domain.UserWorkspace, error) {
					return rulesOwner(ctx)
				})
				kept := domain.DefaultSendingRules()
				kept.DecisionShadow = stored
				f.repo.EXPECT().GetByID(gomock.Any(), sendingRulesWorkspaceID).Return(&domain.Workspace{ID: sendingRulesWorkspaceID, Settings: domain.WorkspaceSettings{SendingRules: &kept}}, nil).MinTimes(1)
				var updated *domain.Workspace
				f.repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ws *domain.Workspace) error {
					updated = ws
					return nil
				})
				rules := changed()
				rules.DecisionShadow = sent

				answer, err := f.service.UpdateSendingRules(ctx, sendingRulesWorkspaceID, rules)

				require.NoError(t, err, "a different word is not an error")
				assert.Equal(t, stored, updated.Settings.SendingRules.DecisionShadow, "stored %s, sent %s", stored, sent)
				assert.Equal(t, stored, answer.DecisionShadow)
				assert.Equal(t, 6.0, answer.BounceAlert.RatePct, "the rest of the rules is saved")
				event, _ := record.Finalize(200)
				assert.NotContains(t, event.Changes, "decision_shadow", "the audit log shows no change of the switch")
				assert.Contains(t, event.Changes, "bounce_alert")
			}
		}
	})

	t.Run("the answer and the audit text show the switches as they are stored after the save, when somebody used them between the read and the write", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		ctx, record := auditContext()
		rulesAuthenticateAs(f, func(c context.Context) (context.Context, *domain.User, *domain.UserWorkspace, error) {
			return rulesOwner(ctx)
		})
		before := domain.DefaultSendingRules() // the pause is not on, the comparison is off
		now := domain.DefaultSendingRules()    // what is stored when the save has been made: both switched since
		now.DecisionShadow = domain.DecisionShadowOn
		now.MarketingPause = &domain.MarketingPause{On: true, By: "tony@example.test"}
		reads := 0
		f.repo.EXPECT().GetByID(gomock.Any(), sendingRulesWorkspaceID).DoAndReturn(func(context.Context, string) (*domain.Workspace, error) {
			reads++
			rules := before
			if reads > 1 {
				rules = now
			}
			return &domain.Workspace{ID: sendingRulesWorkspaceID, Settings: domain.WorkspaceSettings{SendingRules: &rules}}, nil
		}).Times(2)
		sentWord := ""
		f.repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ws *domain.Workspace) error {
			sentWord = ws.Settings.SendingRules.DecisionShadow
			return nil
		})
		rules := changed()
		rules.DecisionShadow = domain.DecisionShadowOff

		answer, err := f.service.UpdateSendingRules(ctx, sendingRulesWorkspaceID, rules)

		require.NoError(t, err)
		assert.Equal(t, domain.DecisionShadowOff, sentWord, "what the save sends is what it read")
		assert.Equal(t, domain.DecisionShadowOn, answer.DecisionShadow, "the answer is what is stored")
		require.NotNil(t, answer.MarketingPause)
		assert.True(t, answer.MarketingPause.On)
		event, _ := record.Finalize(200)
		assert.NotContains(t, event.Changes, "decision_shadow", "the audit text shows what this save changed, and it changed no switch")
		assert.NotContains(t, event.Changes, "marketing_pause")
		assert.Contains(t, event.Changes, "bounce_alert")
	})

	t.Run("a reread after the save that fails is an error that says the rules are saved, never the old switches as if they were stored", func(t *testing.T) {
		for name, second := range map[string]func() (*domain.Workspace, error){
			"the read fails":        func() (*domain.Workspace, error) { return nil, errors.New("the database is away") },
			"the workspace is gone": func() (*domain.Workspace, error) { return nil, nil },
		} {
			t.Run(name, func(t *testing.T) {
				f := newWorkspaceAuditFixture(t)
				ctx, record := auditContext()
				rulesAuthenticateAs(f, func(c context.Context) (context.Context, *domain.User, *domain.UserWorkspace, error) {
					return rulesOwner(ctx)
				})
				before := domain.DefaultSendingRules()
				reads := 0
				f.repo.EXPECT().GetByID(gomock.Any(), sendingRulesWorkspaceID).DoAndReturn(func(context.Context, string) (*domain.Workspace, error) {
					reads++
					if reads == 1 {
						rules := before
						return &domain.Workspace{ID: sendingRulesWorkspaceID, Settings: domain.WorkspaceSettings{SendingRules: &rules}}, nil
					}
					return second()
				}).Times(2)
				f.repo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)

				answer, err := f.service.UpdateSendingRules(ctx, sendingRulesWorkspaceID, changed())

				require.NotNil(t, answer, "the rules that were saved are answered")
				assert.Equal(t, 6.0, answer.BounceAlert.RatePct, "the rules that were saved are in it")
				assert.Nil(t, answer.MarketingPause, "and the switches are not: they are not known")
				assert.Empty(t, answer.DecisionShadow)
				var notReadBack *domain.ErrSendingRulesNotReadBack
				require.ErrorAs(t, err, &notReadBack)
				assert.Contains(t, err.Error(), "saved")
				event, _ := record.Finalize(200)
				assert.Contains(t, event.Changes, "bounce_alert", "the save is audited: it was made")
				assert.Equal(t, false, event.Metadata["switches_read_back"])
			})
		}
	})

	t.Run("a word that is no valid word is refused, before anything is read", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		rulesAuthenticateAs(f, rulesOwner)
		rules := changed()
		rules.DecisionShadow = "maybe"

		_, err := f.service.UpdateSendingRules(context.Background(), sendingRulesWorkspaceID, rules)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "decision_shadow")
	})

	t.Run("saves the rules, keeps every other setting, and answers the rules in force", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		ctx, _ := auditContext()
		rulesAuthenticateAs(f, func(c context.Context) (context.Context, *domain.User, *domain.UserWorkspace, error) {
			return rulesOwner(ctx)
		})
		stored := &domain.Workspace{ID: sendingRulesWorkspaceID, Name: "Acme", Settings: domain.WorkspaceSettings{
			Timezone: "Europe/Paris", WebsiteURL: "https://example.com", EmailTrackingEnabled: true,
		}}
		f.repo.EXPECT().GetByID(gomock.Any(), sendingRulesWorkspaceID).Return(stored, nil).MinTimes(1)
		var updated *domain.Workspace
		f.repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ws *domain.Workspace) error {
			updated = ws
			return nil
		})

		answer, err := f.service.UpdateSendingRules(ctx, sendingRulesWorkspaceID, changed())

		require.NoError(t, err)
		require.NotNil(t, updated)
		require.NotNil(t, updated.Settings.SendingRules)
		assert.Equal(t, 6.0, updated.Settings.SendingRules.BounceAlert.RatePct)
		assert.Equal(t, 0.2, updated.Settings.SendingRules.DeliverabilityThresholds.ComplaintAmberPct)
		assert.Equal(t, "Europe/Paris", updated.Settings.Timezone)
		assert.Equal(t, "https://example.com", updated.Settings.WebsiteURL)
		assert.True(t, updated.Settings.EmailTrackingEnabled)
		assert.Equal(t, *updated.Settings.SendingRules, *answer)
	})

	t.Run("a rule the request does not name stays as it is stored", func(t *testing.T) {
		// The console's page knows six of the rules; the others must survive its save.
		stored := domain.DefaultSendingRules()
		stored.BounceStopScope = domain.BounceStopScopeListed
		stored.BounceStopSkipPlatforms = []string{domain.MailPlatformPostal}
		stored.SendingDayResetUTC = "06:30"
		stored.CancelOnRelease.Checks[0].Field = "custom_string_9"
		stored.BounceAlert.RatePct = 4
		save := func(t *testing.T, body string) *domain.SendingRules {
			t.Helper()
			f := newWorkspaceAuditFixture(t)
			rulesAuthenticateAs(f, rulesOwner)
			kept := stored.Clone()
			f.repo.EXPECT().GetByID(gomock.Any(), sendingRulesWorkspaceID).Return(&domain.Workspace{ID: sendingRulesWorkspaceID, Settings: domain.WorkspaceSettings{SendingRules: &kept}}, nil).MinTimes(1)
			f.repo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
			var req domain.UpdateSendingRulesRequest
			require.NoError(t, json.Unmarshal([]byte(`{"workspace_id": "w", "sending_rules": `+body+`}`), &req))
			got, err := f.service.UpdateSendingRules(context.Background(), sendingRulesWorkspaceID, req.SendingRules)
			require.NoError(t, err)
			return got
		}

		want := stored.Clone()
		want.SoftBounceRule.Count = 7
		assert.Equal(t, want, *save(t, `{"soft_bounce_rule": {"enabled": true, "count": 7, "window_days": 30}}`))

		assert.Equal(t, 5.0, save(t, `{"Bounce_Alert": {"enabled": true, "rate_pct": 5, "min_sent": 200}}`).BounceAlert.RatePct, "named in another case, as the decoder reads it")

		got := save(t, `{"bounce_stop_scope": "all", "bounce_stop_skip_platforms": []}`)
		assert.Equal(t, domain.BounceStopScopeAll, got.BounceStopScope, "a default that is named is saved")
		assert.Empty(t, got.BounceStopSkipPlatforms)
		assert.Equal(t, "06:30", got.SendingDayResetUTC)
		assert.Equal(t, 4.0, got.BounceAlert.RatePct)
	})

	t.Run("a new sending day reset counts from the next reset, and the server records it", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		rulesAuthenticateAs(f, rulesOwner)
		f.repo.EXPECT().GetByID(gomock.Any(), sendingRulesWorkspaceID).Return(&domain.Workspace{ID: sendingRulesWorkspaceID}, nil).MinTimes(1)
		var updated *domain.Workspace
		f.repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ws *domain.Workspace) error {
			updated = ws
			return nil
		})
		sent := domain.DefaultSendingRules()
		sent.SendingDayResetUTC = "06:30"
		// What a client says about a change in progress is never believed.
		sent.SendingDayResetChange = &domain.SendingDayResetChange{PreviousUTC: "09:00", EffectiveFrom: time.Unix(0, 0)}

		before := time.Now().UTC()
		answer, err := f.service.UpdateSendingRules(context.Background(), sendingRulesWorkspaceID, &sent)

		require.NoError(t, err)
		assert.Equal(t, "06:30", answer.SendingDayResetUTC)
		change := updated.Settings.SendingRules.SendingDayResetChange
		require.NotNil(t, change)
		assert.Equal(t, "22:00", change.PreviousUTC)
		assert.True(t, change.EffectiveFrom.After(before), "from the next reset, not from now")
		assert.False(t, change.EffectiveFrom.After(before.Add(24*time.Hour+time.Minute)))
		assert.Equal(t, "22:00", change.EffectiveFrom.Format("15:04"), "the next reset of the old 22:00")
	})

	t.Run("a second change while the first is still taking over is refused", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		rulesAuthenticateAs(f, rulesOwner)
		settling := domain.DefaultSendingRules()
		settling.SendingDayResetUTC = "06:30"
		settling.SendingDayResetChange = &domain.SendingDayResetChange{PreviousUTC: "00:00", EffectiveFrom: time.Now().UTC().Add(time.Hour)}
		f.repo.EXPECT().GetByID(gomock.Any(), sendingRulesWorkspaceID).
			Return(&domain.Workspace{ID: sendingRulesWorkspaceID, Settings: domain.WorkspaceSettings{SendingRules: &settling}}, nil).MinTimes(1)
		again := domain.DefaultSendingRules()
		again.SendingDayResetUTC = "12:00"

		_, err := f.service.UpdateSendingRules(context.Background(), sendingRulesWorkspaceID, &again)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "sending_day_reset_utc")
	})

	t.Run("a reset that is not HH:MM is refused before the workspace is loaded", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		rulesAuthenticateAs(f, rulesOwner)
		bad := domain.DefaultSendingRules()
		bad.SendingDayResetUTC = "24:00"

		_, err := f.service.UpdateSendingRules(context.Background(), sendingRulesWorkspaceID, &bad)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "sending_day_reset_utc")
	})

	t.Run("the saved copy shares nothing with what the caller sent", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		rulesAuthenticateAs(f, rulesOwner)
		f.repo.EXPECT().GetByID(gomock.Any(), sendingRulesWorkspaceID).Return(&domain.Workspace{ID: sendingRulesWorkspaceID}, nil).MinTimes(1)
		var updated *domain.Workspace
		f.repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ws *domain.Workspace) error {
			updated = ws
			return nil
		})
		sent := changed()

		_, err := f.service.UpdateSendingRules(context.Background(), sendingRulesWorkspaceID, sent)
		require.NoError(t, err)
		sent.DefaultIntegrationThrottle.Throttle.GroupLimits[domain.DestinationGroupGmail] = 1

		assert.Equal(t, 15, updated.Settings.SendingRules.DefaultIntegrationThrottle.Throttle.GroupLimits[domain.DestinationGroupGmail])
	})

	t.Run("records who changed what, against the workspace", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		ctx, record := auditContext()
		rulesAuthenticateAs(f, func(c context.Context) (context.Context, *domain.User, *domain.UserWorkspace, error) {
			return rulesOwner(ctx)
		})
		f.repo.EXPECT().GetByID(gomock.Any(), sendingRulesWorkspaceID).
			Return(&domain.Workspace{ID: sendingRulesWorkspaceID, Name: "Acme"}, nil).MinTimes(1)
		f.repo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)

		_, err := f.service.UpdateSendingRules(ctx, sendingRulesWorkspaceID, changed())
		require.NoError(t, err)

		event, skipped := record.Finalize(200)
		require.False(t, skipped)
		assert.Equal(t, domain.AuditTargetWorkspace, event.TargetType)
		assert.Equal(t, sendingRulesWorkspaceID, event.TargetID)
		assert.Equal(t, "Acme", event.TargetName)
		require.Contains(t, event.Changes, "bounce_alert")
		require.Contains(t, event.Changes, "deliverability_thresholds")
		assert.NotContains(t, event.Changes, "soft_bounce_rule", "a section that did not change is not in the diff")
		bounce := event.Changes["bounce_alert"]
		assert.Equal(t, 3.0, bounce.Old.(map[string]any)["rate_pct"])
		assert.Equal(t, 6.0, bounce.New.(map[string]any)["rate_pct"])
	})

	t.Run("a write that fails is an error and is not audited as a change", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		rulesAuthenticateAs(f, rulesOwner)
		f.repo.EXPECT().GetByID(gomock.Any(), sendingRulesWorkspaceID).Return(&domain.Workspace{ID: sendingRulesWorkspaceID}, nil).MinTimes(1)
		f.repo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(errors.New("database is down"))

		rules, err := f.service.UpdateSendingRules(context.Background(), sendingRulesWorkspaceID, changed())

		assert.Nil(t, rules)
		assert.EqualError(t, err, "database is down")
	})
}

func emailIntegrationForRules(id string, rate int, throttle *domain.ThrottleSettings, slowdowns ...domain.DestinationSlowdown) domain.Integration {
	return domain.Integration{
		ID: id, Name: "Mail " + id, Type: domain.IntegrationTypeEmail,
		EmailProvider: domain.EmailProvider{
			Kind:                 domain.EmailProviderKindSMTP,
			SMTP:                 &domain.SMTPSettings{Host: "smtp.example.com", Port: 587},
			Senders:              []domain.EmailSender{{ID: "s-" + id, Email: id + "@example.com", Name: id, IsDefault: true}},
			RateLimitPerMinute:   rate,
			Throttle:             throttle,
			DestinationSlowdowns: slowdowns,
		},
	}
}

// Applying the default throttle goes through the repository's own locked patch of the rate limit
// and the throttle of the email integrations. The service never loads the workspace (the mock
// repository expects no GetByID and no Update, so gomock fails a call to either), which is what
// keeps it from rewriting the name, the settings or another integration from a snapshot, and
// from refusing a workspace over a credential it never touches.
func TestWorkspaceService_ApplyDefaultThrottle(t *testing.T) {
	t.Run("a member is refused and the repository is not asked", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		rulesAuthenticateAs(f, rulesMemberWith(domain.NewFullPermissions()))

		result, err := f.service.ApplyDefaultThrottle(context.Background(), sendingRulesWorkspaceID)

		assert.Nil(t, result)
		var unauthorized *domain.ErrUnauthorized
		assert.ErrorAs(t, err, &unauthorized)
	})

	t.Run("a caller who is not in the workspace is refused and the repository is not asked", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		f.auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), sendingRulesWorkspaceID).
			Return(context.Background(), nil, nil, domain.ErrUserNotInWorkspace)

		result, err := f.service.ApplyDefaultThrottle(context.Background(), sendingRulesWorkspaceID)

		assert.Nil(t, result)
		assert.ErrorIs(t, err, domain.ErrUserNotInWorkspace)
	})

	t.Run("hands the whole job to the repository, and loads and rewrites nothing itself", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		rulesAuthenticateAs(f, rulesOwner)
		answer := &domain.ApplyDefaultThrottleResult{EmailIntegrations: 3, Updated: 2, IntegrationIDs: []string{"a", "b"}}
		f.repo.EXPECT().ApplyDefaultIntegrationThrottle(gomock.Any(), sendingRulesWorkspaceID).Return(answer, nil).Times(1)

		result, err := f.service.ApplyDefaultThrottle(context.Background(), sendingRulesWorkspaceID)

		require.NoError(t, err)
		assert.Same(t, answer, result)
	})

	t.Run("records the integrations it changed, before and after", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		ctx, record := auditContext()
		rulesAuthenticateAs(f, func(c context.Context) (context.Context, *domain.User, *domain.UserWorkspace, error) {
			return rulesOwner(ctx)
		})
		defaults := domain.DefaultSendingRules().DefaultIntegrationThrottle
		throttle := defaults.NewThrottle()
		f.repo.EXPECT().ApplyDefaultIntegrationThrottle(gomock.Any(), sendingRulesWorkspaceID).Return(&domain.ApplyDefaultThrottleResult{
			EmailIntegrations: 2, Updated: 1, IntegrationIDs: []string{"a"},
			Changes: []domain.IntegrationPaceChange{{
				IntegrationID: "a", Name: "Mail a",
				Before: domain.IntegrationPace{RateLimitPerMinute: 25},
				After:  domain.IntegrationPace{RateLimitPerMinute: 6, Throttle: &throttle},
			}},
		}, nil)

		_, err := f.service.ApplyDefaultThrottle(ctx, sendingRulesWorkspaceID)
		require.NoError(t, err)

		event, skipped := record.Finalize(200)
		require.False(t, skipped)
		assert.Equal(t, domain.AuditTargetWorkspace, event.TargetType)
		assert.Equal(t, sendingRulesWorkspaceID, event.TargetID)
		assert.EqualValues(t, 2, event.Metadata["email_integrations"])
		assert.EqualValues(t, 1, event.Metadata["updated"])
		change, ok := event.Changes["integrations.a"]
		require.True(t, ok)
		before := change.Old.(map[string]any)
		after := change.New.(map[string]any)
		assert.Equal(t, "Mail a", before["name"])
		assert.EqualValues(t, 25, before["rate_limit_per_minute"])
		assert.Nil(t, before["throttle"])
		assert.EqualValues(t, 6, after["rate_limit_per_minute"])
		assert.NotNil(t, after["throttle"])
	})

	t.Run("a run that changed nothing records no change", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		ctx, record := auditContext()
		rulesAuthenticateAs(f, func(c context.Context) (context.Context, *domain.User, *domain.UserWorkspace, error) {
			return rulesOwner(ctx)
		})
		f.repo.EXPECT().ApplyDefaultIntegrationThrottle(gomock.Any(), sendingRulesWorkspaceID).
			Return(&domain.ApplyDefaultThrottleResult{EmailIntegrations: 1, IntegrationIDs: []string{}}, nil)

		_, err := f.service.ApplyDefaultThrottle(ctx, sendingRulesWorkspaceID)
		require.NoError(t, err)

		event, _ := record.Finalize(200)
		assert.Empty(t, event.Changes)
		assert.EqualValues(t, 0, event.Metadata["updated"])
	})

	t.Run("a write that fails is an error", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		rulesAuthenticateAs(f, rulesOwner)
		f.repo.EXPECT().ApplyDefaultIntegrationThrottle(gomock.Any(), sendingRulesWorkspaceID).Return(nil, errors.New("database is down"))

		result, err := f.service.ApplyDefaultThrottle(context.Background(), sendingRulesWorkspaceID)

		assert.Nil(t, result)
		assert.EqualError(t, err, "database is down")
	})

	t.Run("a workspace that does not exist is the repository's not-found error", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		rulesAuthenticateAs(f, rulesOwner)
		f.repo.EXPECT().ApplyDefaultIntegrationThrottle(gomock.Any(), sendingRulesWorkspaceID).
			Return(nil, &domain.ErrWorkspaceNotFound{WorkspaceID: sendingRulesWorkspaceID})

		_, err := f.service.ApplyDefaultThrottle(context.Background(), sendingRulesWorkspaceID)

		var notFound *domain.ErrWorkspaceNotFound
		assert.ErrorAs(t, err, &notFound)
	})
}

func TestWorkspaceService_CreateIntegration_StartsFromTheSendingRules(t *testing.T) {
	setup := func(t *testing.T, settings domain.WorkspaceSettings) (*workspaceAuditFixture, func(provider domain.EmailProvider) *domain.Integration) {
		f := newWorkspaceAuditFixture(t)
		rulesAuthenticateAs(f, rulesOwner)
		workspace := &domain.Workspace{ID: sendingRulesWorkspaceID, Name: "Acme", Settings: settings}
		f.repo.EXPECT().GetByID(gomock.Any(), sendingRulesWorkspaceID).Return(workspace, nil)
		var saved *domain.Workspace
		f.repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ws *domain.Workspace) error {
			saved = ws
			return nil
		})
		create := func(provider domain.EmailProvider) *domain.Integration {
			id, err := f.service.CreateIntegration(context.Background(), domain.CreateIntegrationRequest{
				WorkspaceID: sendingRulesWorkspaceID, Name: "SMTP", Type: domain.IntegrationTypeEmail, Provider: provider,
			})
			require.NoError(t, err)
			require.NotNil(t, saved)
			return saved.GetIntegrationByID(id)
		}
		return f, create
	}
	provider := func(rate int, throttle *domain.ThrottleSettings) domain.EmailProvider {
		p := emailIntegrationForRules("x", rate, throttle).EmailProvider
		p.SMTP = &domain.SMTPSettings{Host: "smtp.example.com", Port: 587, Username: "u", Password: "p", UseTLS: true}
		return p
	}

	t.Run("a request that leaves the rate and the throttle out gets the default pace", func(t *testing.T) {
		_, create := setup(t, domain.WorkspaceSettings{})

		created := create(provider(0, nil))

		assert.Equal(t, 6, created.EmailProvider.RateLimitPerMinute)
		require.NotNil(t, created.EmailProvider.Throttle)
		assert.Equal(t, domain.DefaultSendingRules().DefaultIntegrationThrottle.Throttle, *created.EmailProvider.Throttle)
	})

	t.Run("it gets the pace the owners saved", func(t *testing.T) {
		saved := domain.DefaultSendingRules()
		saved.DefaultIntegrationThrottle.RateLimitPerMinute = 15
		saved.DefaultIntegrationThrottle.Throttle.PerDestination = false
		saved.DefaultIntegrationThrottle.Throttle.MaxPerWindow = 70
		_, create := setup(t, domain.WorkspaceSettings{SendingRules: &saved})

		created := create(provider(0, nil))

		assert.Equal(t, 15, created.EmailProvider.RateLimitPerMinute)
		assert.False(t, created.EmailProvider.Throttle.PerDestination)
		assert.Equal(t, 70, created.EmailProvider.Throttle.MaxPerWindow)
	})

	t.Run("what the request named is kept", func(t *testing.T) {
		own := &domain.ThrottleSettings{Enabled: false}
		_, create := setup(t, domain.WorkspaceSettings{})

		created := create(provider(40, own))

		assert.Equal(t, 40, created.EmailProvider.RateLimitPerMinute)
		require.NotNil(t, created.EmailProvider.Throttle)
		assert.False(t, created.EmailProvider.Throttle.Enabled, "a throttle sent as off is not switched on behind the owner's back")
	})

	t.Run("a rate named without a throttle keeps throttling off, as it did before the rules existed", func(t *testing.T) {
		_, create := setup(t, domain.WorkspaceSettings{})

		created := create(provider(60, nil))

		assert.Equal(t, 60, created.EmailProvider.RateLimitPerMinute)
		assert.Nil(t, created.EmailProvider.Throttle, "an API client that sends a rate and no block means no throttle")
	})

	t.Run("a throttle named without a rate is refused, and nothing is saved", func(t *testing.T) {
		f := newWorkspaceAuditFixture(t)
		rulesAuthenticateAs(f, rulesOwner)
		f.repo.EXPECT().GetByID(gomock.Any(), sendingRulesWorkspaceID).Return(&domain.Workspace{ID: sendingRulesWorkspaceID}, nil)
		// No Update expectation: gomock fails the test if one is made.

		_, err := f.service.CreateIntegration(context.Background(), domain.CreateIntegrationRequest{
			WorkspaceID: sendingRulesWorkspaceID, Name: "SMTP", Type: domain.IntegrationTypeEmail,
			Provider: provider(0, &domain.ThrottleSettings{Enabled: true, PerDestination: true, MaxPerWindow: 10, WindowSeconds: 300}),
		})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "rate limit per minute")
	})
}
