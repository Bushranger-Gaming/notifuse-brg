package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// These run on a real PostgreSQL (the same TEST_DB_* throwaway the telemetry schema tests use,
// and skipped without one): what the default throttle writes is a JSONB patch taken under a row
// lock, and neither the lock nor jsonb_set is something a mock can answer for.
//
// The stored credentials below are not ciphertext of any key. That is the point: the patch
// reads and writes the rate limit and the throttle and has no use for the secret key, so a
// credential nothing can open, anywhere in the workspace, does not get in its way.

type applyFixture struct {
	db   *sql.DB
	repo *workspaceRepository
	id   string
}

// sendingRulesFixture is a workspace with five integrations, written as the database would hold
// them, with credentials and a destination slowdown on the ones the patch must leave alone.
func newApplyFixture(t *testing.T, rules *domain.SendingRules) *applyFixture {
	t.Helper()
	db := setupTelemetrySchemaDB(t)
	f := &applyFixture{db: db, repo: &workspaceRepository{systemDB: db, secretKey: "a-key-that-opens-nothing-stored-here"}, id: "wsapply"}

	slowdown := domain.DestinationSlowdown{
		Group: domain.DestinationGroupGmail, Factor: 0.5, Until: time.Date(2999, 1, 1, 0, 0, 0, 0, time.UTC), Reason: "421 4.7.28",
	}
	email := func(id, name string, rate int, throttle *domain.ThrottleSettings, slowdowns ...domain.DestinationSlowdown) domain.Integration {
		return domain.Integration{
			ID: id, Name: name, Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{
				Kind: domain.EmailProviderKindSMTP,
				SMTP: &domain.SMTPSettings{
					Host: "smtp.example.com", Port: 587, Username: "u",
					EncryptedPassword: "not-the-ciphertext-of-any-key-" + id,
				},
				Senders:              []domain.EmailSender{{ID: "sender-" + id, Email: id + "@example.com", Name: name, IsDefault: true}},
				RateLimitPerMinute:   rate,
				Throttle:             throttle,
				DestinationSlowdowns: slowdowns,
			},
		}
	}
	defaults := domain.DefaultSendingRules().DefaultIntegrationThrottle
	if rules != nil {
		defaults = rules.DefaultIntegrationThrottle
	}
	atDefault := defaults.NewThrottle()
	oldThrottle := &domain.ThrottleSettings{
		Enabled: true, PerDestination: true, MaxPerWindow: 3, WindowSeconds: 60,
		GroupLimits: map[domain.DestinationGroup]int{domain.DestinationGroupGmail: 1},
	}
	llm := domain.Integration{
		ID: "llm", Name: "Assistant", Type: domain.IntegrationTypeLLM,
		LLMProvider: &domain.LLMProvider{Kind: domain.LLMProviderKindAnthropic, Anthropic: &domain.AnthropicSettings{EncryptedAPIKey: "not-ciphertext-either"}},
	}
	unconfigured := domain.Integration{ID: "blank", Name: "Not set up", Type: domain.IntegrationTypeEmail}
	integrations := []domain.Integration{
		email("a", "Marketing", 25, nil, slowdown),
		email("b", "Already there", defaults.RateLimitPerMinute, &atDefault),
		llm,
		unconfigured,
		email("e", "Transactional", 100, oldThrottle),
	}
	integrationsJSON, err := json.Marshal(integrations)
	require.NoError(t, err)

	settings := domain.WorkspaceSettings{Timezone: "UTC", WebsiteURL: "https://example.com", BlogEnabled: true, SendingRules: rules}
	settingsJSON, err := json.Marshal(settings)
	require.NoError(t, err)

	now := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
	_, err = db.Exec(`INSERT INTO workspaces (id, name, settings, integrations, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $5)`,
		f.id, "Acme", settingsJSON, integrationsJSON, now)
	require.NoError(t, err)
	return f
}

// row is the workspace as the database holds it, decoded without any of the domain's decryption.
type storedRow struct {
	Name         string
	Settings     map[string]any
	Integrations []map[string]any
	UpdatedAt    time.Time
}

func (f *applyFixture) read(t *testing.T) storedRow {
	t.Helper()
	var name string
	var settings, integrations []byte
	var updatedAt time.Time
	require.NoError(t, f.db.QueryRow(`SELECT name, settings, integrations, updated_at FROM workspaces WHERE id = $1`, f.id).
		Scan(&name, &settings, &integrations, &updatedAt))
	row := storedRow{Name: name, UpdatedAt: updatedAt}
	require.NoError(t, json.Unmarshal(settings, &row.Settings))
	require.NoError(t, json.Unmarshal(integrations, &row.Integrations))
	return row
}

func applyProviderOf(integration map[string]any) map[string]any {
	return integration["email_provider"].(map[string]any)
}

func applyIntegration(integrations []map[string]any, id string) map[string]any {
	for _, integration := range integrations {
		if integration["id"] == id {
			return integration
		}
	}
	return nil
}

// withoutPace is the integration without the two keys the default throttle writes.
func applyWithoutPace(integration map[string]any) map[string]any {
	copied := map[string]any{}
	for key, value := range integration {
		copied[key] = value
	}
	if emailProvider, ok := integration["email_provider"].(map[string]any); ok {
		trimmed := map[string]any{}
		for key, value := range emailProvider {
			if key != "rate_limit_per_minute" && key != "throttle" {
				trimmed[key] = value
			}
		}
		copied["email_provider"] = trimmed
	}
	return copied
}

func TestApplyDefaultIntegrationThrottle_OnPostgres_WritesTheTwoKeysAndNothingElse(t *testing.T) {
	f := newApplyFixture(t, nil)
	before := f.read(t)

	result, err := f.repo.ApplyDefaultIntegrationThrottle(context.Background(), f.id)

	require.NoError(t, err, "no credential in this workspace opens with the key, and none is needed")
	assert.Equal(t, 3, result.EmailIntegrations, "a, b and e are configured email integrations")
	assert.Equal(t, 2, result.Updated, "b already has the default pace")
	assert.Equal(t, []string{"a", "e"}, result.IntegrationIDs)
	require.Len(t, result.Changes, 2)
	assert.Equal(t, "Marketing", result.Changes[0].Name)
	assert.Equal(t, 25, result.Changes[0].Before.RateLimitPerMinute)
	assert.Nil(t, result.Changes[0].Before.Throttle)
	assert.Equal(t, 6, result.Changes[0].After.RateLimitPerMinute)
	require.NotNil(t, result.Changes[1].Before.Throttle)
	assert.Equal(t, 3, result.Changes[1].Before.Throttle.MaxPerWindow)

	after := f.read(t)
	assert.Equal(t, before.Name, after.Name)
	assert.Equal(t, before.Settings, after.Settings, "the settings are not rewritten")
	require.Len(t, after.Integrations, len(before.Integrations))

	defaults := domain.DefaultSendingRules().DefaultIntegrationThrottle
	for _, id := range []string{"a", "e"} {
		patched := applyIntegration(after.Integrations, id)
		assert.EqualValues(t, 6, applyProviderOf(patched)["rate_limit_per_minute"], id)
		var throttle domain.ThrottleSettings
		raw, err := json.Marshal(applyProviderOf(patched)["throttle"])
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &throttle))
		assert.Equal(t, defaults.Throttle, throttle, id)
		assert.Equal(t, applyWithoutPace(applyIntegration(before.Integrations, id)), applyWithoutPace(patched),
			"%s: credentials, senders, name and slowdowns are exactly as they were", id)
	}
	for _, id := range []string{"b", "llm", "blank"} {
		assert.Equal(t, applyIntegration(before.Integrations, id), applyIntegration(after.Integrations, id), "%s is not touched", id)
	}
	assert.NotEmpty(t, applyProviderOf(applyIntegration(after.Integrations, "a"))["destination_slowdowns"], "the slowdown stays")
	assert.True(t, after.UpdatedAt.After(before.UpdatedAt), "the row is marked as changed")
}

func TestApplyDefaultIntegrationThrottle_OnPostgres_AlreadyDoneChangesNothing(t *testing.T) {
	f := newApplyFixture(t, nil)
	_, err := f.repo.ApplyDefaultIntegrationThrottle(context.Background(), f.id)
	require.NoError(t, err)
	once := f.read(t)

	result, err := f.repo.ApplyDefaultIntegrationThrottle(context.Background(), f.id)

	require.NoError(t, err)
	assert.Equal(t, 3, result.EmailIntegrations)
	assert.Zero(t, result.Updated)
	assert.Equal(t, []string{}, result.IntegrationIDs)
	assert.Equal(t, once, f.read(t), "not even updated_at moves")
}

// Cleared group limits are saved as an empty object and read back as one: they used to come back
// as the five default limits, and apply would have written those to every integration.
func TestApplyDefaultIntegrationThrottle_OnPostgres_ClearedGroupLimitsStayCleared(t *testing.T) {
	rules := domain.DefaultSendingRules()
	rules.DefaultIntegrationThrottle.RateLimitPerMinute = 12
	rules.DefaultIntegrationThrottle.Throttle.MaxPerWindow = 100
	rules.DefaultIntegrationThrottle.Throttle.GroupLimits = map[domain.DestinationGroup]int{}
	f := newApplyFixture(t, &rules)

	// What the database holds for the rules: the key is there, empty.
	var heldLimits string
	require.NoError(t, f.db.QueryRow(`SELECT settings #>> '{sending_rules,default_integration_throttle,throttle,group_limits}' FROM workspaces WHERE id = $1`, f.id).Scan(&heldLimits))
	assert.Equal(t, "{}", heldLimits)

	result, err := f.repo.ApplyDefaultIntegrationThrottle(context.Background(), f.id)

	require.NoError(t, err)
	assert.Equal(t, 2, result.Updated, "b is already at this pace")
	for _, id := range []string{"a", "b", "e"} {
		patched := applyProviderOf(applyIntegration(f.read(t).Integrations, id))
		assert.EqualValues(t, 12, patched["rate_limit_per_minute"], id)
		throttle := patched["throttle"].(map[string]any)
		assert.EqualValues(t, 100, throttle["max_per_window"], id)
		assert.NotContains(t, throttle, "group_limits", "%s: every group takes max_per_window", id)
	}
}

func TestApplyDefaultIntegrationThrottle_OnPostgres_UsesTheSavedRules(t *testing.T) {
	rules := domain.DefaultSendingRules()
	rules.DefaultIntegrationThrottle.RateLimitPerMinute = 9
	rules.DefaultIntegrationThrottle.Throttle.PerDestination = false
	rules.DefaultIntegrationThrottle.Throttle.WindowSeconds = 900
	rules.DefaultIntegrationThrottle.Throttle.GroupLimits = map[domain.DestinationGroup]int{domain.DestinationGroupYahoo: 4}
	f := newApplyFixture(t, &rules)

	_, err := f.repo.ApplyDefaultIntegrationThrottle(context.Background(), f.id)

	require.NoError(t, err)
	patched := applyProviderOf(applyIntegration(f.read(t).Integrations, "a"))
	assert.EqualValues(t, 9, patched["rate_limit_per_minute"])
	throttle := patched["throttle"].(map[string]any)
	assert.Equal(t, false, throttle["per_destination"])
	assert.EqualValues(t, 900, throttle["window_seconds"])
	assert.Equal(t, map[string]any{"yahoo": float64(4)}, throttle["group_limits"])
}

// The write that lands while the apply waits for the row is kept. The apply reads under the lock,
// so it patches the row as it is then and not as it was when the request began; the earlier
// service wrote the whole row back from a snapshot and would have undone every one of these.
func TestApplyDefaultIntegrationThrottle_OnPostgres_KeepsWhatCommitsWhileItWaits(t *testing.T) {
	f := newApplyFixture(t, nil)
	ctx := context.Background()

	holder, err := f.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = holder.Rollback() }()
	var ignored string
	require.NoError(t, holder.QueryRow(`SELECT id FROM workspaces WHERE id = $1 FOR UPDATE`, f.id).Scan(&ignored))

	type outcome struct {
		result *domain.ApplyDefaultThrottleResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := f.repo.ApplyDefaultIntegrationThrottle(ctx, f.id)
		done <- outcome{result, err}
	}()

	// Wait until the apply is queued behind the lock, then let the other writer have the row.
	require.Eventually(t, func() bool {
		var waiting int
		_ = f.db.QueryRow(`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND query LIKE '%FOR UPDATE%' AND pid <> pg_backend_pid()`).Scan(&waiting)
		return waiting > 0
	}, 10*time.Second, 50*time.Millisecond, "the apply should be waiting for the row lock")
	select {
	case early := <-done:
		t.Fatalf("the apply finished while the row was locked: %+v", early)
	default:
	}

	// Another writer commits a rename, a new setting, a credential change, a new sender and a
	// new slowdown on the integration the apply is about to patch, and a brand new integration.
	_, err = holder.Exec(`UPDATE workspaces SET
		name = 'Acme renamed',
		settings = jsonb_set(settings, '{website_url}', '"https://changed.example.com"'),
		integrations = jsonb_set(
			jsonb_set(
				jsonb_set(integrations, '{0,email_provider,smtp,encrypted_password}', '"rotated-while-waiting"'),
				'{0,email_provider,senders,0,name}', '"Renamed sender"'),
			'{0,email_provider,destination_slowdowns,1}', '{"group":"yahoo","factor":0.2,"until":"2999-01-01T00:00:00Z","reason":"set while waiting"}')
			|| '[{"id":"new","name":"Created while waiting","type":"llm"}]'::jsonb
		WHERE id = $1`, f.id)
	require.NoError(t, err)
	require.NoError(t, holder.Commit())

	var got outcome
	select {
	case got = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the apply did not finish after the row was released")
	}
	require.NoError(t, got.err)
	assert.Equal(t, 2, got.result.Updated)

	after := f.read(t)
	assert.Equal(t, "Acme renamed", after.Name)
	assert.Equal(t, "https://changed.example.com", after.Settings["website_url"])
	a := applyIntegration(after.Integrations, "a")
	assert.Equal(t, "rotated-while-waiting", applyProviderOf(a)["smtp"].(map[string]any)["encrypted_password"])
	assert.Equal(t, "Renamed sender", applyProviderOf(a)["senders"].([]any)[0].(map[string]any)["name"])
	assert.Len(t, applyProviderOf(a)["destination_slowdowns"], 2, "the slowdown set meanwhile is kept next to the first")
	assert.EqualValues(t, 6, applyProviderOf(a)["rate_limit_per_minute"], "and the pace is patched on top")
	assert.NotNil(t, applyIntegration(after.Integrations, "new"), "an integration created meanwhile is not dropped")
}

func TestApplyDefaultIntegrationThrottle_OnPostgres_WorkspaceWithoutSavedRulesUsesTheBuiltInDefaults(t *testing.T) {
	f := newApplyFixture(t, nil)
	var hasKey bool
	require.NoError(t, f.db.QueryRow(`SELECT settings ? 'sending_rules' FROM workspaces WHERE id = $1`, f.id).Scan(&hasKey))
	require.False(t, hasKey, "this workspace never saved its rules")

	result, err := f.repo.ApplyDefaultIntegrationThrottle(context.Background(), f.id)

	require.NoError(t, err)
	assert.Equal(t, 2, result.Updated)
	assert.EqualValues(t, 6, applyProviderOf(applyIntegration(f.read(t).Integrations, "a"))["rate_limit_per_minute"])
}

func TestApplyDefaultIntegrationThrottle_OnPostgres_EdgeCases(t *testing.T) {
	ctx := context.Background()

	t.Run("a workspace that does not exist", func(t *testing.T) {
		f := newApplyFixture(t, nil)

		result, err := f.repo.ApplyDefaultIntegrationThrottle(ctx, "nosuchworkspace")

		assert.Nil(t, result)
		var notFound *domain.ErrWorkspaceNotFound
		assert.ErrorAs(t, err, &notFound)
	})

	t.Run("a workspace that never had an integration", func(t *testing.T) {
		f := newApplyFixture(t, nil)
		_, err := f.db.Exec(`UPDATE workspaces SET integrations = NULL WHERE id = $1`, f.id)
		require.NoError(t, err)

		result, err := f.repo.ApplyDefaultIntegrationThrottle(ctx, f.id)

		require.NoError(t, err)
		assert.Zero(t, result.EmailIntegrations)
		assert.Zero(t, result.Updated)
		assert.Equal(t, []string{}, result.IntegrationIDs)
	})

	t.Run("saved rules that cannot work are refused and nothing is written", func(t *testing.T) {
		f := newApplyFixture(t, nil)
		// A hand-edited document: a window the throttle does not offer.
		_, err := f.db.Exec(`UPDATE workspaces SET settings = settings || '{"sending_rules": {"default_integration_throttle": {"throttle": {"window_seconds": 7}}}}'::jsonb WHERE id = $1`, f.id)
		require.NoError(t, err)
		before := f.read(t)

		result, err := f.repo.ApplyDefaultIntegrationThrottle(ctx, f.id)

		assert.Nil(t, result)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "window_seconds")
		assert.Equal(t, before, f.read(t))
	})

	t.Run("a failure part way leaves the row as it was", func(t *testing.T) {
		f := newApplyFixture(t, nil)
		before := f.read(t)
		cancelled, cancel := context.WithCancel(ctx)
		cancel()

		_, err := f.repo.ApplyDefaultIntegrationThrottle(cancelled, f.id)

		require.Error(t, err)
		assert.Equal(t, before, f.read(t))
	})
}
