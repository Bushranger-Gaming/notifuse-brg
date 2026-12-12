package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Switching the warm-up off and on again starts at day 1 and the start limit; a warmup_hold left
// from before is cleared by switching it on; and the record says from which day and limit it
// starts.
func TestSwitchingTheWarmupOnClearsTheHoldAndSaysWhereItStarts(t *testing.T) {
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	hold, limit, day := true, 1403.8, 6
	off := &SenderDomain{
		Domain: "mail.example.com", DailyCap: 480, State: SenderDomainStateActive,
		WarmupEnabled: false, WarmupDay: &day, WarmupCap: &limit, WarmupHold: &hold, WarmupStartCap: 500,
	}
	on := true

	t.Run("on again: day 1, the start limit, the old hold gone", func(t *testing.T) {
		req := UpdateSenderDomainRequest{Domain: "mail.example.com", WarmupEnabled: &on}
		record := req.AppliedTo(off, now, "user-1")

		require.NotNil(t, record.WarmupHold)
		assert.False(t, *record.WarmupHold, "a hold left from before is cleared by switching on")
		start := record.WarmupStartedBy(off)
		require.NotNil(t, start)
		assert.Equal(t, 1, start.Day)
		assert.Equal(t, 500, start.Limit)
		assert.Equal(t, "The warm-up starts at day 1 with a limit of 500 a day", start.Text)
	})

	t.Run("a hold the same request names is its own", func(t *testing.T) {
		req := UpdateSenderDomainRequest{Domain: "mail.example.com", WarmupEnabled: &on, WarmupHold: &hold}
		record := req.AppliedTo(off, now, "user-1")
		require.NotNil(t, record.WarmupHold)
		assert.True(t, *record.WarmupHold)
	})

	t.Run("a takeover says the day and limit it took", func(t *testing.T) {
		takeDay, takeLimit := 9, 2135.0
		req := UpdateSenderDomainRequest{Domain: "mail.example.com", WarmupEnabled: &on, WarmupDay: &takeDay, WarmupCap: &takeLimit}
		record := req.AppliedTo(off, now, "key-1")
		start := record.WarmupStartedBy(off)
		require.NotNil(t, start)
		assert.Equal(t, 9, start.Day)
		assert.Equal(t, 2135, start.Limit)
	})

	t.Run("a domain with no record starts at day 1 too; a warm-up already on says nothing", func(t *testing.T) {
		req := UpdateSenderDomainRequest{Domain: "new.example.com", WarmupEnabled: &on}
		record := req.AppliedTo(nil, now, "user-1")
		require.NotNil(t, record.WarmupStartedBy(nil))
		assert.Equal(t, 500, record.WarmupStartedBy(nil).Limit)

		already := record
		assert.Nil(t, already.WarmupStartedBy(&already), "it was on before: nothing started")
		offReq := UpdateSenderDomainRequest{Domain: "new.example.com", WarmupEnabled: new(bool)}
		switchedOff := offReq.AppliedTo(&already, now, "user-1")
		assert.Nil(t, switchedOff.WarmupStartedBy(&already), "switched off: nothing started")
	})
}
