//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The soft-bounce count honours the rule's window: with a positive number of days only the
// bounces of those days count; zero counts every bounce since the last delivery, as before the
// rule had a window; a delivery still resets the count.
func TestCountConsecutiveSoftBounces_HonoursTheRuleWindow(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	ctx := context.Background()
	events := repository.NewInboundWebhookEventRepository(e.factory.WorkspaceRepository())
	now := time.Now().UTC()

	f := e.newMessage("window")
	bounce := func(ago time.Duration) {
		messageID := e.sentMessage(f.email, e.list.ID)
		_, err := e.db.Exec(`INSERT INTO inbound_webhook_events
			(id, type, source, integration_id, recipient_email, message_id, timestamp, raw_payload, bounce_type, bounce_category, bounce_diagnostic, created_at)
			VALUES ($1, 'bounce', 'ses', 'int1', $2, $3, $4, '{}', 'Transient', 'General', '421 temporary', $4)`,
			uuid.New().String(), f.email, messageID, now.Add(-ago))
		require.NoError(t, err)
	}
	bounce(1 * 24 * time.Hour)
	bounce(10 * 24 * time.Hour)
	bounce(40 * 24 * time.Hour)

	count := func(windowDays int) int {
		got, err := events.CountConsecutiveSoftBounces(ctx, e.ws.ID, []string{f.email}, windowDays)
		require.NoError(t, err)
		return got[f.email]
	}
	assert.Equal(t, 3, count(0), "no window: every bounce since the last delivery, as before")
	assert.Equal(t, 2, count(30), "a 30-day window leaves out the 40-day-old bounce")
	assert.Equal(t, 1, count(7), "a 7-day window counts only the newest")

	// A workspace that never saved its sending rules and one that saved them without touching the
	// soft bounce rule read the same rule, so the same window counts the same bounces: the one of
	// 40 days is outside it in both.
	never := (&domain.WorkspaceSettings{}).EffectiveSendingRules().SoftBounceRule
	var saved domain.SendingRules
	require.NoError(t, json.Unmarshal([]byte(`{"signup_alert": {"enabled": false}}`), &saved))
	assert.Equal(t, never, saved.SoftBounceRule, "one default rule, whether or not someone pressed save")
	assert.Equal(t, 5, never.Count)
	assert.Equal(t, 30, never.WindowDays)
	assert.Equal(t, 2, count(never.WindowDays))
	assert.Equal(t, count(never.WindowDays), count(saved.SoftBounceRule.WindowDays))

	// A delivery 5 days ago resets the count: only the bounce after it counts, whatever the window.
	_, err := e.db.Exec(`UPDATE message_history SET delivered_at = $1 WHERE id = $2`, now.Add(-5*24*time.Hour), e.sentMessage(f.email, e.list.ID))
	require.NoError(t, err)
	assert.Equal(t, 1, count(0), "only the bounce after the delivery counts")
	assert.Equal(t, 1, count(30))
}
