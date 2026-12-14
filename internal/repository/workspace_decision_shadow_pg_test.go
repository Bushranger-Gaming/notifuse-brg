package repository

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// The switch of the comparison writes its own word and nothing else of the settings, whatever the other rules say, and answers what
// stood before.
func TestSetDecisionShadow_OnPostgres(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 14, 4, 0, 0, 0, time.UTC)
	saved := domain.DefaultSendingRules()
	saved.BounceAlert.Enabled = !saved.BounceAlert.Enabled
	for name, rules := range map[string]*domain.SendingRules{"rules saved before": &saved, "never saved": nil} {
		t.Run(name, func(t *testing.T) {
			f := newApplyFixture(t, rules)
			before := f.read(t)
			for _, step := range []struct{ word, was string }{{"off", "off"}, {"on", "off"}, {"on", "on"}, {"off", "on"}} {
				was, err := f.repo.SetDecisionShadow(ctx, f.id, step.word, at)
				require.NoError(t, err)
				assert.Equal(t, step.was, was)
				after := f.read(t)
				assert.Equal(t, before.Integrations, after.Integrations)
				held, _ := after.Settings["sending_rules"].(map[string]any)
				if word, ok := held["decision_shadow"]; ok {
					assert.Equal(t, step.word, word)
				}
				want := map[string]any{}
				for key, value := range before.Settings {
					want[key] = value
				}
				if rules == nil {
					delete(want, "sending_rules")
					delete(after.Settings, "sending_rules")
					if step.word == "on" {
						assert.Equal(t, map[string]any{"decision_shadow": "on"}, held)
					}
				} else {
					wantRules := map[string]any{}
					for key, value := range before.Settings["sending_rules"].(map[string]any) {
						wantRules[key] = value
					}
					wantRules["decision_shadow"] = step.word
					want["sending_rules"] = wantRules
				}
				assert.Equal(t, want, after.Settings, "nothing else of the settings")
			}
		})
	}
	f := newApplyFixture(t, nil)
	_, err := f.repo.SetDecisionShadow(ctx, "no-such-workspace", "on", at)
	var notFound *domain.ErrWorkspaceNotFound
	assert.True(t, errors.As(err, &notFound))
}
