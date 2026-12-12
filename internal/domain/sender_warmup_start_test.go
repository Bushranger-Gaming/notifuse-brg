package domain

import (
	"strings"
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

// Switching the 5% stop off for a domain it applied to needs a reason; switching it on takes one if
// given; who, when and why are kept on the record.
func TestBounceStopSwitchOffNeedsAReason(t *testing.T) {
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	yes, no := true, false
	word := func(w *bool) *SenderDomain { return &SenderDomain{Domain: "mail.example.com", BounceStopEnabled: w} }
	text := func(s string) *string { return &s }

	t.Run("the reason's own limits", func(t *testing.T) {
		req := func(reason *string, enabled *bool) UpdateSenderDomainRequest {
			return UpdateSenderDomainRequest{WorkspaceID: "ws", Domain: "mail.example.com", BounceStopEnabled: enabled, BounceStopReason: reason}
		}
		valid := req(text("  the provider is refusing logins  "), &no)
		require.NoError(t, valid.Validate())
		short := req(text("too short"), &no)
		assert.ErrorContains(t, short.Validate(), "at least 10 characters")
		padded := req(text("   short    "), &no)
		assert.ErrorContains(t, padded.Validate(), "at least 10 characters", "trimmed before it is counted")
		long := req(text(strings.Repeat("x", MaxSenderDomainReason+1)), &no)
		assert.ErrorContains(t, long.Validate(), "at most 500 characters")
		alone := req(text("a reason with no change"), nil)
		assert.ErrorContains(t, alone.Validate(), "goes with bounce_stop_enabled")
		on := req(text("switched back on after the fix"), &yes)
		require.NoError(t, on.Validate(), "switching it on takes a reason if given")
		none := req(nil, &yes)
		require.NoError(t, none.Validate())
	})

	t.Run("required when the request makes the stop stop applying to a domain it applied to", func(t *testing.T) {
		cases := []struct {
			label    string
			scopeAll bool
			before   *SenderDomain
			set      bool
			required bool
		}{
			{"true -> false, listed", false, word(&yes), false, true},
			{"true -> false, all", true, word(&yes), false, true},
			{"null -> false, all: it was applying", true, word(nil), false, true},
			{"no record -> false, all: it was applying", true, nil, false, true},
			{"null -> false, listed: it was not applying", false, word(nil), false, false},
			{"no record -> false, listed", false, nil, false, false},
			{"false -> false", true, word(&no), false, false},
			{"false -> true: switching on", true, word(&no), true, false},
			{"null -> true, listed: switching on", false, word(nil), true, false},
			{"true -> true", false, word(&yes), true, false},
		}
		for _, c := range cases {
			set := c.set
			req := UpdateSenderDomainRequest{Domain: "mail.example.com", BounceStopEnabled: &set, BounceStopScopeAll: c.scopeAll}
			after := req.AppliedTo(c.before, now, "user-1")
			err := req.CheckBounceStopReason(c.before, &after)
			if c.required {
				require.Error(t, err, c.label)
				assert.Contains(t, err.Error(), "bounce_stop_reason is required", c.label)
				req.BounceStopReason = text("the provider is refusing logins")
				assert.NoError(t, req.CheckBounceStopReason(c.before, &after), c.label)
			} else {
				assert.NoError(t, err, c.label)
			}
		}
		// A request that does not name the word is never refused, and a preview is asked before the reason is typed.
		silent := UpdateSenderDomainRequest{Domain: "mail.example.com"}
		after := silent.AppliedTo(word(&yes), now, "u")
		assert.NoError(t, silent.CheckBounceStopReason(word(&yes), &after))
		preview := UpdateSenderDomainRequest{Domain: "mail.example.com", BounceStopEnabled: &no, Preview: true}
		after = preview.AppliedTo(word(&yes), now, "u")
		assert.NoError(t, preview.CheckBounceStopReason(word(&yes), &after))
	})

	t.Run("the record keeps the reason, who and when", func(t *testing.T) {
		req := UpdateSenderDomainRequest{Domain: "mail.example.com", BounceStopEnabled: &no, BounceStopReason: text("  the provider is refusing logins  ")}
		record := req.AppliedTo(word(&yes), now, "user-7")
		require.NotNil(t, record.BounceStopEnabled)
		assert.False(t, *record.BounceStopEnabled)
		require.NotNil(t, record.BounceStopReason)
		assert.Equal(t, "the provider is refusing logins", *record.BounceStopReason)
		require.NotNil(t, record.BounceStopChangedBy)
		assert.Equal(t, "user-7", *record.BounceStopChangedBy)
		require.NotNil(t, record.BounceStopChangedAt)
		assert.Equal(t, now, *record.BounceStopChangedAt)

		// Switched back on without a reason: the old reason is not the new change's.
		later := now.Add(time.Hour)
		on := UpdateSenderDomainRequest{Domain: "mail.example.com", BounceStopEnabled: &yes}
		back := on.AppliedTo(&record, later, "user-8")
		assert.Nil(t, back.BounceStopReason)
		assert.Equal(t, "user-8", *back.BounceStopChangedBy)
		assert.Equal(t, later, *back.BounceStopChangedAt)

		// A request that repeats the word as it stands leaves who, when and why alone.
		again := UpdateSenderDomainRequest{Domain: "mail.example.com", BounceStopEnabled: &no}
		same := again.AppliedTo(&record, later, "user-9")
		assert.Equal(t, "user-7", *same.BounceStopChangedBy)
		assert.Equal(t, now, *same.BounceStopChangedAt)
		assert.Equal(t, "the provider is refusing logins", *same.BounceStopReason)
	})
}
