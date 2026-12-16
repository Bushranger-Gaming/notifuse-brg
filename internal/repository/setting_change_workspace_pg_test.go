package repository

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/crypto"
)

// The writers of the workspaces table in the record of changes (docs/setting-changes.md), on a real PostgreSQL: each says who made the change, the
// person behind the request or the part of the server that made it, and the secrets of the workspace are never in a row.

func installSettingChangeRecord(t *testing.T, f *applyFixture) {
	t.Helper()
	for _, statement := range schema.SettingChangeSystemDefinitions() {
		_, err := f.db.Exec(statement)
		require.NoError(t, err)
	}
}

func TestSettingChanges_EveryWriterOfTheWorkspaceSaysWho(t *testing.T) {
	at := time.Date(2026, 12, 14, 4, 0, 0, 0, time.UTC)
	person := domain.WithChangeActor(domain.WithChangeWho(context.Background(), domain.ChangeWho{Route: "/api/by-person", RequestID: "req-1"}), "user-1", "user")
	person = domain.WithChangeActorName(person, "owner@example.test")
	person = domain.WithChangeReason(person, "a reason given")

	type writer struct {
		name string
		part string
		path string
		// reason is the reason the row carries: the writer's own when its route has one, else the one the request's context carries
		reason string
		run    func(f *applyFixture, ctx context.Context) error
	}
	writers := []writer{
		{"the pause of all marketing", domain.ChangePartMarketingPause, "settings.sending_rules.marketing_pause", "wrong price", func(f *applyFixture, ctx context.Context) error {
			_, _, err := f.repo.SetMarketingPause(ctx, f.id, domain.MarketingPause{On: true, Since: at, By: "tony", Reason: "wrong price"})
			return err
		}},
		{"the comparison's switch", domain.ChangePartDecisionShadow, "settings.sending_rules.decision_shadow", "a reason given", func(f *applyFixture, ctx context.Context) error {
			_, err := f.repo.SetDecisionShadow(ctx, f.id, domain.DecisionShadowOn, at)
			return err
		}},
		{"the switch of an integration", domain.ChangePartIntegrationSwitch, "integrations[a].enabled", "bounces", func(f *applyFixture, ctx context.Context) error {
			_, err := f.repo.SetIntegrationSwitch(ctx, f.id, "a", domain.IntegrationSwitch{Enabled: false, Reason: "bounces", At: at, By: "tony"})
			return err
		}},
		{"the default throttle", domain.ChangePartDefaultThrottle, "integrations[", "a reason given", func(f *applyFixture, ctx context.Context) error {
			_, err := f.repo.ApplyDefaultIntegrationThrottle(ctx, f.id)
			return err
		}},
		{"a destination slowdown", domain.ChangePartSlowdown, "integrations[a].email_provider.destination_slowdowns", "a reason given", func(f *applyFixture, ctx context.Context) error {
			_, err := f.repo.UpdateIntegrationDestinationSlowdowns(ctx, f.id, "a", func(current []domain.DestinationSlowdown) ([]domain.DestinationSlowdown, error) {
				return append(current, domain.DestinationSlowdown{Group: domain.DestinationGroupYahoo, Factor: 0.5, Until: time.Date(2999, 1, 1, 0, 0, 0, 0, time.UTC), Reason: "421"}), nil
			})
			return err
		}},
	}

	for _, w := range writers {
		w := w
		t.Run(w.name+": a person", func(t *testing.T) {
			f := newApplyFixture(t, nil)
			installSettingChangeRecord(t, f)
			require.NoError(t, w.run(f, person))
			rows := recordedChanges(t, f.db, `what = 'workspaces'`)
			require.NotEmpty(t, rows)
			for _, row := range rows {
				assert.Equal(t, "user", row.WhoKind)
				assert.Equal(t, "user-1", row.Who)
				assert.Equal(t, "owner@example.test", row.WhoName)
				assert.Equal(t, "/api/by-person", row.Route)
				assert.Equal(t, w.reason, row.Reason)
				assert.Equal(t, f.id, row.Which)
			}
			found := false
			for _, row := range rows {
				for path := range row.Changes {
					found = found || strings.HasPrefix(path, w.path)
				}
			}
			assert.True(t, found, "a change at %s in %v", w.path, rows)
		})
		t.Run(w.name+": the engine", func(t *testing.T) {
			f := newApplyFixture(t, nil)
			installSettingChangeRecord(t, f)
			require.NoError(t, w.run(f, context.Background()))
			rows := recordedChanges(t, f.db, `what = 'workspaces'`)
			require.NotEmpty(t, rows)
			for _, row := range rows {
				assert.Equal(t, "engine", row.WhoKind)
				assert.Equal(t, w.part, row.Who)
				assert.Empty(t, row.WhoName)
			}
		})
	}
}

// walkPaths puts value where a path of domain.EncryptedFieldPaths names, in a tree of objects and lists (a list has one entry).
func putAtPath(node any, segments []string, value string) any {
	if segments[0] == "[]" {
		list, _ := node.([]any)
		var entry any
		if len(list) > 0 {
			entry = list[0]
		}
		if len(segments) == 1 {
			return []any{value}
		}
		return []any{putAtPath(entry, segments[1:], value)}
	}
	object, _ := node.(map[string]any)
	if object == nil {
		object = map[string]any{}
	}
	if len(segments) == 1 {
		object[segments[0]] = value
		return object
	}
	object[segments[0]] = putAtPath(object[segments[0]], segments[1:], value)
	return object
}

// inTheRecord writes a path of domain.EncryptedFieldPaths as the record writes it: a list below the first one is entered as the record names its entries,
// and the entries of the test have no id, so by position (#0). (The integrations list itself is entered by its id, i0, by the caller.)
func inTheRecord(path string) string {
	return strings.ReplaceAll(path, ".[].", "[#0].")
}

// A secret never reaches the record. Every field the code encrypts, in the settings and in every integration, gets a marker; the workspace is
// saved through the repository, so with the keys, with its credentials checked, and saved again with other markers. Neither the markers nor
// their encrypted forms are anywhere in setting_changes, and the row says "changed" for each such field, without a value.
func TestSettingChanges_NoSecretOfTheWorkspaceIsInTheRecord(t *testing.T) {
	f := newApplyFixture(t, nil)
	key := f.repo.secretKey
	settingsPaths, integrationPaths := domain.EncryptedFieldPaths()
	require.NotEmpty(t, integrationPaths)

	encrypted := map[string]bool{} // every encrypted form written, by value
	document := func(round string) (settings, integrations []byte) {
		var settingsTree, integrationsTree any = map[string]any{"timezone": "UTC"}, []any{}
		for _, path := range settingsPaths {
			value, err := crypto.EncryptString("MARKER-"+round+"-"+path, key)
			require.NoError(t, err)
			encrypted[value] = true
			settingsTree = putAtPath(settingsTree, strings.Split(path, "."), value)
		}
		for _, path := range integrationPaths {
			value, err := crypto.EncryptString("MARKER-"+round+"-"+path, key)
			require.NoError(t, err)
			encrypted[value] = true
			integrationsTree = putAtPath(integrationsTree, strings.Split(path, "."), value)
		}
		entry := integrationsTree.([]any)[0].(map[string]any)
		entry["id"], entry["type"], entry["name"] = "i0", "email", "All the secrets"
		var err error
		settings, err = json.Marshal(settingsTree)
		require.NoError(t, err)
		integrations, err = json.Marshal(integrationsTree)
		require.NoError(t, err)
		return settings, integrations
	}

	// The workspace as it stands before: the first markers.
	settingsA, integrationsA := document("A")
	_, err := f.db.Exec(`UPDATE workspaces SET settings = $1, integrations = $2 WHERE id = $3`, settingsA, integrationsA, f.id)
	require.NoError(t, err)
	installSettingChangeRecord(t, f)

	// Saved through the repository with the second ones.
	settingsB, integrationsB := document("B")
	workspace := &domain.Workspace{ID: f.id, Name: "Acme"}
	require.NoError(t, json.Unmarshal(settingsB, &workspace.Settings))
	require.NoError(t, json.Unmarshal(integrationsB, &workspace.Integrations))
	workspace.Settings.SecretKey = "MARKER-plain-secret-key"
	workspace.Settings.FileManager.SecretKey = "MARKER-plain-file-manager-secret"
	ctx := domain.WithChangeActor(context.Background(), "user-1", "user")
	require.NoError(t, f.repo.Update(ctx, workspace))

	rows := recordedChanges(t, f.db, `what = 'workspaces' AND operation = 'changed'`)
	require.Len(t, rows, 1)
	var everything string
	require.NoError(t, f.db.QueryRow(`SELECT coalesce(string_agg(to_jsonb(c)::text, ' '), '') FROM setting_changes c`).Scan(&everything))
	assert.NotContains(t, everything, "MARKER", "no plain marker in the record")
	for value := range encrypted {
		assert.NotContains(t, everything, value, "no encrypted form of a marker in the record")
	}

	for _, path := range integrationPaths {
		recorded := "integrations[i0]." + inTheRecord(strings.TrimPrefix(path, "[]."))
		entry, ok := rows[0].Changes[recorded]
		if assert.True(t, ok, "%s is a field that changed", recorded) {
			assert.JSONEq(t, `{"changed":true}`, entryJSON(t, entry), recorded)
		}
	}
	for _, path := range settingsPaths {
		recorded := "settings." + inTheRecord(path)
		if entry, ok := rows[0].Changes[recorded]; ok {
			assert.JSONEq(t, `{"changed":true}`, entryJSON(t, entry), recorded)
		}
	}
}
