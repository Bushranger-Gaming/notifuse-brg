package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func senderDomainIntPtr(v int) *int       { return &v }
func senderDomainStrPtr(v string) *string { return &v }
func senderDomainBoolPtr(v bool) *bool    { return &v }

func TestSenderDomainOfEmail(t *testing.T) {
	assert.Equal(t, "mail.example.com", SenderDomainOfEmail("news@mail.example.com"))
	assert.Equal(t, "gmail.com", SenderDomainOfEmail("a+b@GMAIL.COM"))
	// The last "@" decides, as it does for the destination groups.
	assert.Equal(t, "b.com", SenderDomainOfEmail("\"a@b\"@b.com"))
	assert.Equal(t, "", SenderDomainOfEmail("nodomain"))
	assert.Equal(t, "", SenderDomainOfEmail("trailing@"))
	// Padding the address came with is not part of the domain, on either side.
	assert.Equal(t, "mail.example.com", SenderDomainOfEmail(" \tNews@Mail.Example.com\r\n"))
	assert.Equal(t, "", SenderDomainOfEmail("   "))
}

// The seed is today's effective pace, a number the day-one tests pin by its value: a change of
// the constant must fail them, so it is written out here too.
func TestSenderDomainSeedDailyCapIsTodaysPace(t *testing.T) {
	assert.Equal(t, 480, SenderDomainSeedDailyCap)
}

func TestUpdateSenderDomainRequestCheckWarmupTarget(t *testing.T) {
	warming := SenderWarmupStatusWarming
	warm := SenderWarmupStatusWarm
	over := &SenderDomain{DailyCap: 9096, WarmupStatus: &warming}

	t.Run("a cap over the target of a domain on the ramp is refused", func(t *testing.T) {
		req := UpdateSenderDomainRequest{WarmupTargetCap: senderDomainIntPtr(9095)}
		err := req.CheckWarmupTarget(over)
		var validation ValidationError
		require.ErrorAs(t, err, &validation)
		assert.Contains(t, err.Error(), "warm-up target 9095")
	})

	t.Run("a cap at the target is fine", func(t *testing.T) {
		req := UpdateSenderDomainRequest{WarmupTargetCap: senderDomainIntPtr(9096)}
		assert.NoError(t, req.CheckWarmupTarget(over))
	})

	t.Run("a request that names no target is bound by none", func(t *testing.T) {
		assert.NoError(t, (&UpdateSenderDomainRequest{}).CheckWarmupTarget(over))
	})

	t.Run("a domain off the ramp is not bound by the target", func(t *testing.T) {
		req := UpdateSenderDomainRequest{WarmupTargetCap: senderDomainIntPtr(9095)}
		assert.NoError(t, req.CheckWarmupTarget(&SenderDomain{DailyCap: 20000, WarmupStatus: &warm}))
		assert.NoError(t, req.CheckWarmupTarget(&SenderDomain{DailyCap: 20000}))
	})
}

func TestSenderDomainWarmupOn(t *testing.T) {
	on := func(status string) bool {
		record := &SenderDomain{WarmupStatus: senderDomainStrPtr(status)}
		return record.WarmupOn()
	}
	assert.True(t, on(SenderWarmupStatusWarming))
	assert.True(t, on(SenderWarmupStatusHeld))
	assert.True(t, on(SenderWarmupStatusSteppedBack))
	assert.False(t, on(SenderWarmupStatusWarm), "a domain off the ramp is not on warm-up")
	assert.False(t, on(SenderWarmupStatusOff))
	assert.False(t, on(""), "a domain never added has no status at all")
	var never *SenderDomain = &SenderDomain{}
	assert.False(t, never.WarmupOn())
}

func TestUpdateSenderDomainRequestValidate(t *testing.T) {
	base := func() UpdateSenderDomainRequest {
		return UpdateSenderDomainRequest{
			WorkspaceID: "ws1",
			Domain:      "mail.example.com",
			DailyCap:    senderDomainIntPtr(500),
		}
	}

	t.Run("accepts a plain cap change", func(t *testing.T) {
		req := base()
		require.NoError(t, req.Validate())
	})

	refusals := map[string]func(*UpdateSenderDomainRequest){
		"no workspace":    func(r *UpdateSenderDomainRequest) { r.WorkspaceID = "" },
		"no domain":       func(r *UpdateSenderDomainRequest) { r.Domain = "" },
		"an address":      func(r *UpdateSenderDomainRequest) { r.Domain = "news@mail.example.com" },
		"negative cap":    func(r *UpdateSenderDomainRequest) { r.DailyCap = senderDomainIntPtr(-1) },
		"negative day":    func(r *UpdateSenderDomainRequest) { r.WarmupDay = senderDomainIntPtr(-1) },
		"unknown status":  func(r *UpdateSenderDomainRequest) { r.WarmupStatus = senderDomainStrPtr("fast") },
		"unknown block":   func(r *UpdateSenderDomainRequest) { r.BlocklistStatus = senderDomainStrPtr("maybe") },
		"invalid vendor":  func(r *UpdateSenderDomainRequest) { r.VendorInfo = json.RawMessage("{not json") },
		"negative target": func(r *UpdateSenderDomainRequest) { r.WarmupTargetCap = senderDomainIntPtr(-1) },
	}
	for name, spoil := range refusals {
		t.Run(name, func(t *testing.T) {
			req := base()
			spoil(&req)
			assert.Error(t, req.Validate())
		})
	}

	t.Run("every warm-up and blocklist status is accepted", func(t *testing.T) {
		for _, status := range SenderWarmupStatuses {
			req := base()
			req.WarmupStatus = senderDomainStrPtr(status)
			assert.NoError(t, req.Validate(), status)
		}
		for _, status := range []string{SenderDomainBlocklistListed, SenderDomainBlocklistClear} {
			req := base()
			req.BlocklistStatus = senderDomainStrPtr(status)
			assert.NoError(t, req.Validate(), status)
		}
	})
}

func TestUpdateSenderDomainRequestWritableOnlyByAPIKey(t *testing.T) {
	req := UpdateSenderDomainRequest{WorkspaceID: "ws1", Domain: "d.example"}
	assert.False(t, req.WritableOnlyByAPIKey())
	req.BlocklistStatus = senderDomainStrPtr(SenderDomainBlocklistListed)
	assert.True(t, req.WritableOnlyByAPIKey())

	req = UpdateSenderDomainRequest{WorkspaceID: "ws1", Domain: "d.example", VendorInfo: json.RawMessage(`{}`)}
	assert.True(t, req.WritableOnlyByAPIKey())
}

func TestUpdateSenderDomainRequestAppliedTo(t *testing.T) {
	now := time.Date(2026, 12, 11, 6, 0, 0, 0, time.UTC)
	day := 4
	status := SenderWarmupStatusWarming
	reason := "clean day"
	existing := &SenderDomain{
		Domain:         "mail.example.com",
		DailyCap:       976,
		WarmupDay:      &day,
		WarmupStatus:   &status,
		LastReason:     &reason,
		BlocklistSince: &now,
	}

	t.Run("writes what it names and keeps the rest", func(t *testing.T) {
		next := 5
		req := UpdateSenderDomainRequest{Domain: "mail.example.com", DailyCap: senderDomainIntPtr(1221), WarmupDay: &next}
		record := req.AppliedTo(existing, now, "key-1")

		assert.Equal(t, "mail.example.com", record.Domain)
		assert.Equal(t, 1221, record.DailyCap)
		require.NotNil(t, record.WarmupDay)
		assert.Equal(t, 5, *record.WarmupDay)
		assert.Equal(t, &status, record.WarmupStatus)
		assert.Equal(t, &reason, record.LastReason)
		assert.Equal(t, &now, record.BlocklistSince)
		assert.Equal(t, "key-1", record.UpdatedBy)
		assert.False(t, record.UpdatedAt.IsZero())
	})

	t.Run("a domain with no record starts from today's pace", func(t *testing.T) {
		req := UpdateSenderDomainRequest{WarmupStatus: senderDomainStrPtr(SenderWarmupStatusWarming)}
		record := req.AppliedTo(nil, now, "user-1")

		assert.Equal(t, 480, record.DailyCap)
		assert.Equal(t, &status, record.WarmupStatus)
	})

	t.Run("the domain is written lower-cased and trimmed", func(t *testing.T) {
		req := UpdateSenderDomainRequest{Domain: "  Mail.Example.COM "}
		record := req.AppliedTo(nil, now, "user-1")
		assert.Equal(t, "mail.example.com", record.Domain)
	})
}

func TestUpdateSenderDomainRequestAppliedToBlocklistState(t *testing.T) {
	then := time.Date(2026, 12, 11, 6, 0, 0, 0, time.UTC)
	later := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	gateReason := "the gate's own words"
	manualReason := "manual hold: the domain's owner asked"
	held := func(state, reason string, since time.Time, by string) *SenderDomain {
		return &SenderDomain{Domain: "mail.example.com", State: state, StateReason: &reason, StateSince: &since, StateBy: by}
	}

	listed := func(reason string) *UpdateSenderDomainRequest {
		return &UpdateSenderDomainRequest{Domain: "mail.example.com",
			BlocklistStatus: senderDomainStrPtr(SenderDomainBlocklistListed), StateReason: &reason}
	}

	t.Run("a listing holds an active domain with the check's own words", func(t *testing.T) {
		listing := &UpdateSenderDomainRequest{Domain: "mail.example.com",
			BlocklistStatus: senderDomainStrPtr(SenderDomainBlocklistListed)}
		record := listing.AppliedTo(held(SenderDomainStateActive, "", then, ""), later, "key-check")
		assert.Equal(t, SenderDomainStateHeldBlocklist, record.State)
		require.NotNil(t, record.StateReason)
		assert.Equal(t, "listed on a domain blocklist", *record.StateReason)
		require.NotNil(t, record.StateSince)
		assert.Equal(t, later, *record.StateSince)
		assert.Equal(t, "key-check", record.StateBy)
	})

	t.Run("a repeated listed write keeps the hold's since, by and reason", func(t *testing.T) {
		firstReason := "listed on a domain blocklist"
		before := held(SenderDomainStateHeldBlocklist, firstReason, then, "key-check")
		record := listed("").AppliedTo(before, later, "key-check-2")
		assert.Equal(t, SenderDomainStateHeldBlocklist, record.State)
		assert.Equal(t, &firstReason, record.StateReason)
		require.NotNil(t, record.StateSince)
		assert.Equal(t, then, *record.StateSince, "a repeated listing does not move state_since")
		assert.Equal(t, "key-check", record.StateBy)
	})

	t.Run("a listing never overwrites a manual or gate hold", func(t *testing.T) {
		for _, state := range []string{SenderDomainStateHeldManual, SenderDomainStateHeldGate} {
			reason := manualReason
			if state == SenderDomainStateHeldGate {
				reason = gateReason
			}
			record := listed("the verdict's words").AppliedTo(held(state, reason, then, "holder-1"), later, "key-check")
			assert.Equal(t, state, record.State, "the hold stays whose it was")
			assert.Equal(t, &reason, record.StateReason)
			require.NotNil(t, record.StateSince)
			assert.Equal(t, then, *record.StateSince)
			assert.Equal(t, "holder-1", record.StateBy)
		}
	})

	t.Run("a delisting releases only the hold the listing made, and only to active", func(t *testing.T) {
		clear := &UpdateSenderDomainRequest{Domain: "mail.example.com",
			BlocklistStatus: senderDomainStrPtr(SenderDomainBlocklistClear)}
		record := clear.AppliedTo(held(SenderDomainStateHeldBlocklist, "listed on a domain blocklist", then, "key-check"), later, "key-check")
		assert.Equal(t, SenderDomainStateActive, record.State)
		assert.Nil(t, record.StateReason)
		require.NotNil(t, record.StateSince)
		assert.Equal(t, later, *record.StateSince)

		// A manual hold survives the delisting exactly as it survives the listing.
		record = clear.AppliedTo(held(SenderDomainStateHeldManual, manualReason, then, "user-1"), later, "key-check")
		assert.Equal(t, SenderDomainStateHeldManual, record.State)
		assert.Equal(t, &manualReason, record.StateReason)
		require.NotNil(t, record.StateSince)
		assert.Equal(t, then, *record.StateSince)
	})

	t.Run("a hold released while the verdict still says listed lands in held_blocklist", func(t *testing.T) {
		listedStatus := SenderDomainBlocklistListed
		before := held(SenderDomainStateHeldManual, manualReason, then, "user-1")
		before.BlocklistStatus = &listedStatus
		release := &UpdateSenderDomainRequest{Domain: "mail.example.com", State: senderDomainStrPtr(SenderDomainStateActive)}
		record := release.AppliedTo(before, later, "user-1")
		assert.Equal(t, SenderDomainStateHeldBlocklist, record.State, "a listed domain does not send")
		require.NotNil(t, record.StateReason)
		assert.Equal(t, "listed on a domain blocklist", *record.StateReason)
		require.NotNil(t, record.StateSince)
		assert.Equal(t, later, *record.StateSince)
		assert.Equal(t, "user-1", record.StateBy)
	})

	t.Run("a release that clears the verdict in the same request sends", func(t *testing.T) {
		listedStatus := SenderDomainBlocklistListed
		before := held(SenderDomainStateHeldManual, manualReason, then, "user-1")
		before.BlocklistStatus = &listedStatus
		releaseAndClear := &UpdateSenderDomainRequest{Domain: "mail.example.com", State: senderDomainStrPtr(SenderDomainStateActive),
			BlocklistStatus: senderDomainStrPtr(SenderDomainBlocklistClear)}
		record := releaseAndClear.AppliedTo(before, later, "user-1")
		assert.Equal(t, SenderDomainStateActive, record.State)
	})
}

func TestUpdateSenderDomainRequestValidateStateReason(t *testing.T) {
	base := func() UpdateSenderDomainRequest {
		return UpdateSenderDomainRequest{WorkspaceID: "ws1", Domain: "mail.example.com"}
	}
	over := strings.Repeat("x", MaxSenderDomainReason+1)

	t.Run("a reason is length-checked beside a state", func(t *testing.T) {
		req := base()
		req.State = senderDomainStrPtr(SenderDomainStateHeldManual)
		req.StateReason = &over
		assert.Error(t, req.Validate())
	})

	t.Run("a reason is length-checked on its own too: the check sends one with its verdict", func(t *testing.T) {
		req := base()
		req.BlocklistStatus = senderDomainStrPtr(SenderDomainBlocklistListed)
		req.StateReason = &over
		assert.Error(t, req.Validate())
	})
}

func TestSenderDomainHeldIsAnythingNotActive(t *testing.T) {
	// Anything that is not active holds: the CHECK on the column keeps the words to the
	// four states, and a word nobody knows holds rather than sends.
	assert.False(t, (&SenderDomain{State: SenderDomainStateActive}).SenderDomainHeld())
	for _, state := range []string{SenderDomainStateHeldManual, SenderDomainStateHeldGate, SenderDomainStateHeldBlocklist} {
		assert.True(t, (&SenderDomain{State: state}).SenderDomainHeld(), state)
	}
}
