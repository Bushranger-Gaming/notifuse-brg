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

// A save of the whole workspace keeps the word of the comparison that is stored, whatever the copy it was made from says: switched on or off since
// the copy was read, it stays as the switch left it. A workspace that never had the word keeps having none. Only SetDecisionShadow changes it.
func TestWorkspaceUpdate_KeepsTheStoredDecisionShadow_OnPostgres(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 14, 4, 0, 0, 0, time.UTC)
	saved := domain.DefaultSendingRules()
	copyOf := func(rules *domain.SendingRules, word string) *domain.Workspace {
		var copied *domain.SendingRules
		if rules != nil {
			made := rules.Clone()
			made.DecisionShadow = word
			copied = &made
		}
		return &domain.Workspace{ID: "wsapply", Name: "Acme", Settings: domain.WorkspaceSettings{Timezone: "UTC", SendingRules: copied, SecretKey: "a-made-up-key"}}
	}
	wordOf := func(f *applyFixture, t *testing.T) (string, bool) {
		rules, _ := f.read(t).Settings["sending_rules"].(map[string]any)
		word, has := rules["decision_shadow"].(string)
		return word, has
	}

	t.Run("rules saved before, with the word", func(t *testing.T) {
		f := newApplyFixture(t, &saved)
		_, err := f.db.Exec(`UPDATE workspaces SET integrations = '[]' WHERE id = $1`, f.id) // their secrets open with no key here
		require.NoError(t, err)
		word, has := wordOf(f, t)
		require.True(t, has)
		require.Equal(t, "off", word)

		// Read before the switch, saved after it: the copy says off, the switch says on.
		stale := copyOf(&saved, "off")
		_, err = f.repo.SetDecisionShadow(ctx, f.id, "on", at)
		require.NoError(t, err)
		require.NoError(t, f.repo.Update(ctx, stale))
		word, _ = wordOf(f, t)
		assert.Equal(t, "on", word, "a save from a copy that says off leaves it on")

		// The other way: the copy says on, the switch has been turned off since.
		stale = copyOf(&saved, "on")
		_, err = f.repo.SetDecisionShadow(ctx, f.id, "off", at)
		require.NoError(t, err)
		require.NoError(t, f.repo.Update(ctx, stale))
		word, _ = wordOf(f, t)
		assert.Equal(t, "off", word, "a save from a copy that says on leaves it off")

		// A copy that says nothing at all (a document of an older page) changes nothing either.
		_, err = f.repo.SetDecisionShadow(ctx, f.id, "on", at)
		require.NoError(t, err)
		require.NoError(t, f.repo.Update(ctx, copyOf(&saved, "")))
		word, _ = wordOf(f, t)
		assert.Equal(t, "on", word)
	})

	t.Run("rules saved before the word existed, and a workspace that never saved its rules, have none, and keep having none", func(t *testing.T) {
		for name, rules := range map[string]*domain.SendingRules{"rules without the word": &saved, "never saved": nil} {
			f := newApplyFixture(t, rules)
			_, err := f.db.Exec(`UPDATE workspaces SET integrations = '[]' WHERE id = $1`, f.id)
			require.NoError(t, err)
			if rules != nil {
				_, err = f.db.Exec(`UPDATE workspaces SET settings = settings #- '{sending_rules,decision_shadow}' WHERE id = $1`, f.id)
				require.NoError(t, err)
			}
			_, has := wordOf(f, t)
			require.False(t, has, name)
			for _, word := range []string{"", "off", "on"} {
				require.NoError(t, f.repo.Update(ctx, copyOf(rules, word)))
				_, has = wordOf(f, t)
				assert.False(t, has, "%s: a copy that says %q does not give the workspace a word", name, word)
			}
			// The first use of the switch gives it one, and from then on it stands.
			_, err = f.repo.SetDecisionShadow(ctx, f.id, "on", at)
			require.NoError(t, err)
			require.NoError(t, f.repo.Update(ctx, copyOf(rules, "off")))
			word, has := wordOf(f, t)
			assert.True(t, has, name)
			assert.Equal(t, "on", word, name)
		}
	})

	t.Run("the pause of all marketing and the word stand together, and the rest of the settings is written", func(t *testing.T) {
		f := newApplyFixture(t, &saved)
		_, err := f.db.Exec(`UPDATE workspaces SET integrations = '[]' WHERE id = $1`, f.id)
		require.NoError(t, err)
		_, _, err = f.repo.SetMarketingPause(ctx, f.id, domain.MarketingPause{On: true, By: "tony", Since: at})
		require.NoError(t, err)
		_, err = f.repo.SetDecisionShadow(ctx, f.id, "on", at)
		require.NoError(t, err)

		stale := copyOf(&saved, "off")
		stale.Name = "Renamed"
		stale.Settings.WebsiteURL = "https://renamed.example.com"
		stale.Settings.SendingRules.BounceAlert.Enabled = !stale.Settings.SendingRules.BounceAlert.Enabled
		require.NoError(t, f.repo.Update(ctx, stale))

		stored := f.read(t)
		assert.Equal(t, "Renamed", stored.Name)
		assert.Equal(t, "https://renamed.example.com", stored.Settings["website_url"])
		rules := stored.Settings["sending_rules"].(map[string]any)
		assert.Equal(t, "on", rules["decision_shadow"])
		assert.Equal(t, true, rules["marketing_pause"].(map[string]any)["on"])
		assert.Equal(t, stale.Settings.SendingRules.BounceAlert.Enabled, rules["bounce_alert"].(map[string]any)["enabled"], "the rules it did carry are saved")
	})
}
