package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Switching the warm-up off and on again: a warmup_hold left from before is cleared in the
// stored record, and the day and the limit begin again.
func TestWarmSwitchingOnAgainClearsTheStoredHold(t *testing.T) {
	name := "mail.example.com"
	rig := newWarmupRig(t)
	rig.setUp(name, func(req *domain.UpdateSenderDomainRequest) {
		warmingFromMessageHistory(6)(req)
		hold := true
		req.WarmupHold = &hold
	})
	require.True(t, *rig.record(name).WarmupHold)
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	off, on := false, true
	patch := func(enabled *bool) *domain.SenderDomain {
		_, after, _, err := rig.domains.Patch(context.Background(), senderDomainPGWorkspace,
			&domain.UpdateSenderDomainRequest{Domain: name, WarmupEnabled: enabled, ByAPIKey: true},
			domain.DefaultCancelOnReleaseRule(), now, "someone")
		require.NoError(t, err)
		return after
	}

	patch(&off)
	assert.True(t, *rig.record(name).WarmupHold, "switching off leaves it alone")
	after := patch(&on)

	record := rig.record(name)
	require.NotNil(t, record.WarmupHold)
	assert.False(t, *record.WarmupHold, "switching on clears the hold left from before")
	assert.False(t, *after.WarmupHold)
	assert.Equal(t, 1, *record.WarmupDay)
	assert.Equal(t, 500, record.EffectiveDailyCap())
}
