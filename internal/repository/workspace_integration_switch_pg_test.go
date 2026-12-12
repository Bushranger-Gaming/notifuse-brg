package repository

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// On a real PostgreSQL, as the default throttle's tests are and for their reason: the switch is a
// JSONB patch taken under a row lock.

// The switch writes its own keys on the row as it is stored, whatever else it holds.
func TestSetIntegrationSwitch_WritesNothingButTheSwitch(t *testing.T) {
	f := newApplyFixture(t, nil)
	ctx := context.Background()
	before := f.read(t)
	at := time.Now().UTC().Truncate(time.Microsecond)

	changed, err := f.repo.SetIntegrationSwitch(ctx, f.id, "a", domain.IntegrationSwitch{Reason: "login refused", At: at, By: "user-7"})
	require.NoError(t, err)
	require.True(t, changed)

	off := f.read(t)
	assert.Equal(t, before.Settings, off.Settings)
	for i, integration := range off.Integrations {
		if integration["id"] != "a" {
			assert.Equal(t, before.Integrations[i], integration, "another integration is as it was")
		}
	}
	a, was := applyIntegration(off.Integrations, "a"), applyIntegration(before.Integrations, "a")
	assert.Equal(t, false, a["enabled"])
	assert.Equal(t, "login refused", a["disabled_reason"])
	assert.Equal(t, "user-7", a["disabled_by"])
	assert.NotEmpty(t, a["disabled_at"])
	assert.Equal(t, was["email_provider"], a["email_provider"], "the provider, its credentials and its slowdowns are as they were")

	changed, err = f.repo.SetIntegrationSwitch(ctx, f.id, "a", domain.IntegrationSwitch{Reason: "again", At: at, By: "user-8"})
	require.NoError(t, err)
	assert.False(t, changed, "it already stood that way")
	assert.Equal(t, "login refused", applyIntegration(f.read(t).Integrations, "a")["disabled_reason"])

	changed, err = f.repo.SetIntegrationSwitch(ctx, f.id, "a", domain.IntegrationSwitch{Enabled: true, Reason: "fixed", At: at, By: "user-8"})
	require.NoError(t, err)
	require.True(t, changed)
	on := applyIntegration(f.read(t).Integrations, "a")
	assert.Equal(t, true, on["enabled"])
	for _, key := range []string{"disabled_reason", "disabled_at", "disabled_by"} {
		assert.NotContains(t, on, key)
	}

	_, err = f.repo.SetIntegrationSwitch(ctx, f.id, "llm", domain.IntegrationSwitch{At: at})
	assert.ErrorIs(t, err, domain.ErrNotEmailIntegration)
	_, err = f.repo.SetIntegrationSwitch(ctx, f.id, "gone", domain.IntegrationSwitch{At: at})
	assert.ErrorIs(t, err, domain.ErrIntegrationNotFound)
}

// Any save made from a workspace read before the switch moved keeps the switch as stored: the
// integration form, the settings, the sending rules and the template blocks all write the whole row.
func TestWorkspaceUpdate_NeverUndoesASwitch(t *testing.T) {
	f := newApplyFixture(t, nil)
	ctx := context.Background()
	// Plain credentials, so that Update, which seals and opens every one of them, can run.
	integrations := domain.Integrations{
		{ID: "a", Name: "Marketing", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
			Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 25,
			SMTP:    &domain.SMTPSettings{Host: "smtp.example.com", Port: 587},
			Senders: []domain.EmailSender{{ID: "s", Email: "a@example.com", Name: "A", IsDefault: true}},
		}},
	}
	stored, err := json.Marshal(integrations)
	require.NoError(t, err)
	_, err = f.db.Exec(`UPDATE workspaces SET integrations = $2 WHERE id = $1`, f.id, stored)
	require.NoError(t, err)
	stale := &domain.Workspace{ID: f.id, Name: "Renamed", Settings: domain.WorkspaceSettings{Timezone: "UTC", SecretKey: "workspace-secret"}, Integrations: integrations}

	at := time.Now().UTC().Truncate(time.Microsecond)
	_, err = f.repo.SetIntegrationSwitch(ctx, f.id, "a", domain.IntegrationSwitch{Reason: "login refused", At: at, By: "user-7"})
	require.NoError(t, err)

	require.NoError(t, f.repo.Update(ctx, stale))
	row := f.read(t)
	assert.Equal(t, "Renamed", row.Name, "the save itself landed")
	a := applyIntegration(row.Integrations, "a")
	assert.Equal(t, false, a["enabled"], "a save made from an older copy does not switch it back on")
	assert.Equal(t, "login refused", a["disabled_reason"])

	// And the other way round: a copy that still says off does not stop an integration that is on.
	staleOff := &domain.Workspace{ID: f.id, Name: "Renamed again", Settings: stale.Settings, Integrations: append(domain.Integrations{}, stale.Integrations...)}
	require.False(t, staleOff.Integrations[0].SendingEnabled())
	_, err = f.repo.SetIntegrationSwitch(ctx, f.id, "a", domain.IntegrationSwitch{Enabled: true, Reason: "fixed", At: at, By: "user-8"})
	require.NoError(t, err)
	require.NoError(t, f.repo.Update(ctx, staleOff))
	a = applyIntegration(f.read(t).Integrations, "a")
	assert.Equal(t, true, a["enabled"])
	assert.NotContains(t, a, "disabled_reason")
}
