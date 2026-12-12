package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The integration's on/off switch at the domain's own level: an integration that never named
// it reads as on, the route a send resolves to says whether its integration may send, and a
// switched-off integration is not an owner a queued row may be moved to.

func TestIntegration_SendingEnabled(t *testing.T) {
	t.Run("an integration that never named the switch reads as on", func(t *testing.T) {
		integration := Integration{ID: "i", Type: IntegrationTypeEmail}
		assert.True(t, integration.SendingEnabled())
	})

	t.Run("the switch's two words", func(t *testing.T) {
		off := false
		on := true
		assert.False(t, (&Integration{Enabled: &off}).SendingEnabled())
		assert.True(t, (&Integration{Enabled: &on}).SendingEnabled())
	})

	t.Run("the JSON an integration stored before the switch existed never names it, and reads as on", func(t *testing.T) {
		// What an old installation's column holds: no enabled, no disabled_* anywhere.
		old := `[{"id":"i","name":"Old","type":"email","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}]`
		var integrations Integrations
		require.NoError(t, json.Unmarshal([]byte(old), &integrations))
		require.Len(t, integrations, 1)
		assert.True(t, integrations[0].SendingEnabled(), "absent is on, never off")

		// And the switch survives the round trip through the column.
		off := false
		at := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
		integrations[0].Enabled = &off
		integrations[0].DisabledReason = "the monthly clean"
		integrations[0].DisabledAt = &at
		integrations[0].DisabledBy = "user-7"
		stored, err := integrations.Value()
		require.NoError(t, err)
		var read Integrations
		require.NoError(t, read.Scan(stored))
		require.Len(t, read, 1)
		require.NotNil(t, read[0].Enabled)
		assert.False(t, *read[0].Enabled)
		assert.Equal(t, "the monthly clean", read[0].DisabledReason)
		require.NotNil(t, read[0].DisabledAt)
		assert.Equal(t, at, *read[0].DisabledAt)
		assert.Equal(t, "user-7", read[0].DisabledBy)
	})
}

func TestIntegration_SwitchedOffMessage(t *testing.T) {
	off := false
	assert.Equal(t, "This integration is switched off: the monthly clean",
		(&Integration{Enabled: &off, DisabledReason: "the monthly clean"}).SwitchedOffMessage())
	assert.Equal(t, "This integration is switched off: no reason given",
		(&Integration{Enabled: &off}).SwitchedOffMessage())
}

func TestSetIntegrationEnabledRequest_Validate(t *testing.T) {
	off := false
	valid := SetIntegrationEnabledRequest{WorkspaceID: "ws", IntegrationID: "i", Enabled: &off, Reason: "the monthly clean"}

	require.NoError(t, valid.Validate())

	missing := func(mutate func(*SetIntegrationEnabledRequest)) *SetIntegrationEnabledRequest {
		req := valid
		mutate(&req)
		return &req
	}
	assert.EqualError(t, missing(func(r *SetIntegrationEnabledRequest) { r.WorkspaceID = "" }).Validate(), "workspace ID is required")
	assert.EqualError(t, missing(func(r *SetIntegrationEnabledRequest) { r.IntegrationID = "" }).Validate(), "integration ID is required")
	assert.EqualError(t, missing(func(r *SetIntegrationEnabledRequest) { r.Enabled = nil }).Validate(), "enabled is required")
	assert.EqualError(t, missing(func(r *SetIntegrationEnabledRequest) { r.Reason = "  " }).Validate(), "reason is required")
	assert.EqualError(t, missing(func(r *SetIntegrationEnabledRequest) { r.Reason = strings.Repeat("x", MaxIntegrationSwitchReason+1) }).Validate(),
		"reason must be at most 500 characters")
}

// The route a marketing send resolves to carries the switch of the integration it names.
func TestResolveSenderRoute_SendingEnabled(t *testing.T) {
	off := false
	sender := EmailSender{ID: "s", Email: "news@example.com", IsDefault: true}
	otherSender := EmailSender{ID: "other", Email: "other@example.net", IsDefault: true}

	t.Run("a switched-off marketing integration says so on every route it keeps", func(t *testing.T) {
		workspace := &Workspace{
			Settings: WorkspaceSettings{MarketingEmailProviderID: "intg-1"},
			Integrations: []Integration{
				{ID: "intg-1", Type: IntegrationTypeEmail, Enabled: &off,
					EmailProvider: EmailProvider{Kind: EmailProviderKindSMTP, Senders: []EmailSender{sender}}},
			},
		}
		route, err := workspace.ResolveSenderRoute(&workspace.Integrations[0].EmailProvider, "intg-1", "", "")
		require.NoError(t, err)
		assert.False(t, route.SendingEnabled, "the route names an integration that is switched off")
	})

	t.Run("a sender owned by a switched-off integration routes there, and the route says so", func(t *testing.T) {
		workspace := &Workspace{
			Settings: WorkspaceSettings{MarketingEmailProviderID: "intg-1"},
			Integrations: []Integration{
				{ID: "intg-1", Type: IntegrationTypeEmail,
					EmailProvider: EmailProvider{Kind: EmailProviderKindSMTP, Senders: []EmailSender{sender}}},
				{ID: "intg-2", Type: IntegrationTypeEmail, Enabled: &off,
					EmailProvider: EmailProvider{Kind: EmailProviderKindSMTP, Senders: []EmailSender{otherSender}}},
			},
		}
		route, err := workspace.ResolveSenderRoute(&workspace.Integrations[0].EmailProvider, "intg-1", "other", "")
		require.NoError(t, err)
		assert.Equal(t, "intg-2", route.IntegrationID, "the send still routes to the integration that owns the sender")
		assert.False(t, route.SendingEnabled, "and the route names that integration's switch")
	})

	t.Run("an integration that is not there reads as on: missing is not off", func(t *testing.T) {
		workspace := &Workspace{
			Settings:     WorkspaceSettings{MarketingEmailProviderID: "intg-1"},
			Integrations: []Integration{{ID: "intg-1", Type: IntegrationTypeEmail, EmailProvider: EmailProvider{Kind: EmailProviderKindSMTP, Senders: []EmailSender{sender}}}},
		}
		route, err := workspace.ResolveSenderRoute(&workspace.Integrations[0].EmailProvider, "gone", "", "")
		require.NoError(t, err)
		assert.True(t, route.SendingEnabled)
	})
}

func TestSenderOwnerOfFrom_SwitchedOffIntegrationIsNotAnOwner(t *testing.T) {
	off := false
	from := "news@example.com"
	workspace := &Workspace{Integrations: []Integration{
		{ID: "intg-1", Type: IntegrationTypeEmail,
			EmailProvider: EmailProvider{Kind: EmailProviderKindSMTP, Senders: []EmailSender{{ID: "s1", Email: from, IsDefault: true}}}},
		{ID: "intg-2", Type: IntegrationTypeEmail, Enabled: &off,
			EmailProvider: EmailProvider{Kind: EmailProviderKindSMTP, Senders: []EmailSender{{ID: "s2", Email: from}}}},
	}}

	t.Run("a switched-off integration is never the owner a row moves to", func(t *testing.T) {
		assert.Nil(t, workspace.SenderOwnerOfFrom("intg-1", "", "", from),
			"the only other owner is switched off: the row stays where it is")
	})

	t.Run("an integration that is on owns as it always did", func(t *testing.T) {
		owner := workspace.SenderOwnerOfFrom("intg-2", "s2", "", from)
		require.NotNil(t, owner)
		assert.Equal(t, "intg-1", owner.ID)
	})
}
