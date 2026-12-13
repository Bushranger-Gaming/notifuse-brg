package domain

import (
	"encoding/json"
	"fmt"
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

	t.Run("a listing is recorded on a big mail provider's domain and never holds it", func(t *testing.T) {
		for _, provider := range []string{"gmail.com", "Outlook.com", "yahoo.com.au", "icloud.com", "bigpond.com", "optusnet.com.au"} {
			listing := &UpdateSenderDomainRequest{Domain: provider,
				BlocklistStatus: senderDomainStrPtr(SenderDomainBlocklistListed), BlocklistSince: &later}
			record := listing.AppliedTo(nil, later, "key-check")
			assert.Equal(t, SenderDomainStateActive, record.State, provider)
			assert.Nil(t, record.StateReason, provider)
			require.NotNil(t, record.BlocklistStatus, provider)
			assert.Equal(t, SenderDomainBlocklistListed, *record.BlocklistStatus, provider)
			assert.Equal(t, &later, record.BlocklistSince, provider)

			// A person may still hold it, and their release lets it send although it is listed.
			reason := "too many complaints"
			hold := &UpdateSenderDomainRequest{Domain: provider, State: senderDomainStrPtr(SenderDomainStateHeldManual), StateReason: &reason}
			record = hold.AppliedTo(&record, later, "user-1")
			assert.Equal(t, SenderDomainStateHeldManual, record.State, provider)
			release := &UpdateSenderDomainRequest{Domain: provider, State: senderDomainStrPtr(SenderDomainStateActive), StateReason: &reason}
			record = release.AppliedTo(&record, later, "user-1")
			assert.Equal(t, SenderDomainStateActive, record.State, provider)
		}
	})

	t.Run("a listing holds a domain of our own", func(t *testing.T) {
		listing := &UpdateSenderDomainRequest{Domain: "kangapokies2.com",
			BlocklistStatus: senderDomainStrPtr(SenderDomainBlocklistListed)}
		assert.Equal(t, SenderDomainStateHeldBlocklist, listing.AppliedTo(nil, later, "key-check").State)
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

// A person in the console may release or overwrite only a manual hold (or a domain that is not
// held); the controllers' holds are changed by API keys only; and every release says why.
func TestUpdateSenderDomainRequestCheckStateWriter(t *testing.T) {
	record := func(state string) *SenderDomain { return &SenderDomain{Domain: "mail.example.com", State: state} }
	release := func(byAPIKey bool, reason *string) *UpdateSenderDomainRequest {
		return &UpdateSenderDomainRequest{State: senderDomainStrPtr(SenderDomainStateActive), StateReason: reason, ByAPIKey: byAPIKey}
	}
	hold := func(byAPIKey bool) *UpdateSenderDomainRequest {
		return &UpdateSenderDomainRequest{State: senderDomainStrPtr(SenderDomainStateHeldManual),
			StateReason: senderDomainStrPtr("mine"), ByAPIKey: byAPIKey}
	}

	t.Run("a person releases a manual hold, with a reason", func(t *testing.T) {
		assert.NoError(t, release(false, senderDomainStrPtr("Bird fixed")).CheckStateWriter(record(SenderDomainStateHeldManual)))
	})
	t.Run("a release without a reason, or with a blank one, is a validation error", func(t *testing.T) {
		for _, reason := range []*string{nil, senderDomainStrPtr("   ")} {
			for _, byAPIKey := range []bool{false, true} {
				err := release(byAPIKey, reason).CheckStateWriter(record(SenderDomainStateHeldManual))
				var validation ValidationError
				require.ErrorAs(t, err, &validation)
				assert.Contains(t, validation.Message, "state_reason is required to release")
			}
		}
	})
	t.Run("releasing a domain that is not held needs no reason: nothing is released", func(t *testing.T) {
		assert.NoError(t, release(false, nil).CheckStateWriter(record(SenderDomainStateActive)))
		asking := release(false, nil)
		asking.Preview = true
		assert.NoError(t, asking.CheckStateWriter(record(SenderDomainStateHeldManual)), "a preview releases nothing, so it needs no reason")
		assert.Error(t, asking.CheckStateWriter(record(SenderDomainStateHeldBlocklist)), "a person still can't release a listing's hold")
		assert.NoError(t, release(false, nil).CheckStateWriter(nil), "a domain with no record is active")
	})
	t.Run("a person may not release or overwrite the gate's or the blocklist's hold", func(t *testing.T) {
		for state, holder := range map[string]string{
			SenderDomainStateHeldGate:      "warm-up gate",
			SenderDomainStateHeldBlocklist: "blocklist listing",
		} {
			for name, request := range map[string]*UpdateSenderDomainRequest{
				"release":   release(false, senderDomainStrPtr("looks fine")),
				"overwrite": hold(false),
			} {
				err := request.CheckStateWriter(record(state))
				var denied *PermissionError
				require.ErrorAs(t, err, &denied, state+" "+name)
				assert.Contains(t, denied.Message, holder, "the refusal says who holds it")
				assert.Contains(t, denied.Message, "Only an API key")
			}
		}
	})
	t.Run("an API key may release or overwrite any hold", func(t *testing.T) {
		for _, state := range SenderDomainStates {
			assert.NoError(t, release(true, senderDomainStrPtr("controller lets go")).CheckStateWriter(record(state)), state)
			assert.NoError(t, hold(true).CheckStateWriter(record(state)), state)
		}
	})
	t.Run("a person may hold an active domain and overwrite their own hold", func(t *testing.T) {
		assert.NoError(t, hold(false).CheckStateWriter(record(SenderDomainStateActive)))
		assert.NoError(t, hold(false).CheckStateWriter(record(SenderDomainStateHeldManual)))
	})
	t.Run("a request that names no state writes none and is never refused here", func(t *testing.T) {
		request := &UpdateSenderDomainRequest{DailyCap: senderDomainIntPtr(300)}
		for _, state := range SenderDomainStates {
			assert.NoError(t, request.CheckStateWriter(record(state)), state)
		}
	})
}

// The reason a release gives is audited with the request, not kept on the record: the released
// domain carries none, and a listing that comes with a state of its own keeps that state's reason.
func TestUpdateSenderDomainRequestAppliedToReleaseReason(t *testing.T) {
	then := time.Date(2026, 12, 11, 6, 0, 0, 0, time.UTC)
	later := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	manual := "Bird refusing logins"
	before := &SenderDomain{Domain: "mail.example.com", State: SenderDomainStateHeldManual, StateReason: &manual, StateSince: &then, StateBy: "user-1"}

	t.Run("a released domain carries no reason", func(t *testing.T) {
		release := &UpdateSenderDomainRequest{Domain: "mail.example.com", State: senderDomainStrPtr(SenderDomainStateActive),
			StateReason: senderDomainStrPtr("Bird accepted the logins again")}
		record := release.AppliedTo(before, later, "user-2")
		assert.Equal(t, SenderDomainStateActive, record.State)
		assert.Nil(t, record.StateReason)
		assert.Equal(t, "user-2", record.StateBy)
	})

	t.Run("a release re-held by a listing of its own keeps the listing's hold fields", func(t *testing.T) {
		listedStatus := SenderDomainBlocklistListed
		listing := "listed on spamhaus"
		listedHold := &SenderDomain{Domain: "mail.example.com", State: SenderDomainStateHeldBlocklist, StateReason: &listing,
			StateSince: &then, StateBy: "key-check", BlocklistStatus: &listedStatus}
		release := &UpdateSenderDomainRequest{Domain: "mail.example.com", State: senderDomainStrPtr(SenderDomainStateActive),
			StateReason: senderDomainStrPtr("trying"), ByAPIKey: true}
		record := release.AppliedTo(listedHold, later, "key-gate")
		assert.Equal(t, SenderDomainStateHeldBlocklist, record.State, "the verdict still says listed")
		assert.Equal(t, &listing, record.StateReason)
		require.NotNil(t, record.StateSince)
		assert.Equal(t, then, *record.StateSince, "the listing's hold was not made again")
		assert.Equal(t, "key-check", record.StateBy)
	})
}

// When a change of a sender domain's record lets waiting mail go: only where mail was held
// (a held_* state, or a cap of 0) and the record the change makes of it can send (active,
// with a cap to send under). Everything else — a pace change, a hold, a first record —
// releases nothing, and a release that lands in another holder's hold (still listed on a
// blocklist) releases nothing either.
func TestReleasesHeldMail(t *testing.T) {
	domain := func(state string, cap int) *SenderDomain {
		return &SenderDomain{Domain: "mail.example.com", State: state, DailyCap: cap}
	}
	warming := func(cap int) *SenderDomain {
		return &SenderDomain{Domain: "mail.example.com", State: SenderDomainStateActive, DailyCap: cap, WarmupEnabled: true, WarmupStartCap: 500}
	}
	active, held, blocklisted := SenderDomainStateActive, SenderDomainStateHeldManual, SenderDomainStateHeldBlocklist

	tests := []struct {
		name            string
		before, after   *SenderDomain
		expectedRelease bool
	}{
		{"a held domain released to active", domain(held, 480), domain(active, 480), true},
		{"a cap of 0 raised", domain(active, 0), domain(active, 200), true},
		{"a held domain with its cap raised from 0 in one write", domain(held, 0), domain(active, 480), true},
		{"a cap raised while the domain is still held", domain(held, 0), domain(held, 480), false},
		{"a release that lands in a blocklist hold", domain(held, 480), domain(blocklisted, 480), false},
		{"a cap raised from 100 to 200", domain(active, 100), domain(active, 200), false},
		{"a cap lowered to 0", domain(active, 480), domain(active, 0), false},
		{"a hold where nothing was held", domain(active, 480), domain(held, 480), false},
		{"a cap of 0 with the warm-up switched on", domain(active, 0), warming(0), true},
		{"a warming domain whose plain cap is raised from 0", warming(0), warming(480), false},
		{"a first record of a domain that had none", nil, domain(active, 480), false},
		{"a record made nil", domain(held, 480), nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expectedRelease, ReleasesHeldMail(tt.before, tt.after))
		})
	}
}

// The provider_shares field of a request tells a body that leaves it out from one that names
// it: only UnmarshalJSON can see the difference, because a field that is not in the body is
// never unmarshalled at all. Null is named and nil — back to the integration's own ratio —
// and an object is named and mapped, its keys left as they are for the validation to refuse
// any it does not know.
func TestSettableProviderSharesReadsNullFromAbsent(t *testing.T) {
	type body struct {
		ProviderShares SettableProviderShares `json:"provider_shares,omitempty"`
	}
	t.Run("a body without the field names nothing", func(t *testing.T) {
		var one body
		require.NoError(t, json.Unmarshal([]byte(`{}`), &one))
		assert.False(t, one.ProviderShares.Named)
		assert.Nil(t, one.ProviderShares.Shares)
	})
	t.Run("null is named, and nil", func(t *testing.T) {
		var one body
		require.NoError(t, json.Unmarshal([]byte(`{"provider_shares": null}`), &one))
		assert.True(t, one.ProviderShares.Named)
		assert.Nil(t, one.ProviderShares.Shares)
	})
	t.Run("an object is named, and mapped", func(t *testing.T) {
		var one body
		require.NoError(t, json.Unmarshal([]byte(`{"provider_shares": {"microsoft": 40}}`), &one))
		assert.True(t, one.ProviderShares.Named)
		assert.Equal(t, map[DestinationGroup]int{DestinationGroupMicrosoft: 40}, one.ProviderShares.Shares)
	})
	t.Run("an empty object is named, and names no group", func(t *testing.T) {
		var one body
		require.NoError(t, json.Unmarshal([]byte(`{"provider_shares": {}}`), &one))
		assert.True(t, one.ProviderShares.Named)
		assert.Empty(t, one.ProviderShares.Shares)
	})
	t.Run("an unknown group stays an unknown group, for the validation to refuse", func(t *testing.T) {
		var one body
		require.NoError(t, json.Unmarshal([]byte(`{"provider_shares": {"interprovider": 40}}`), &one))
		assert.True(t, one.ProviderShares.Named)
		assert.NotEqual(t, DestinationGroupGmail, DestinationGroup("interprovider"),
			"the key is read as its own word, not folded into a known group")
		assert.Equal(t, 40, one.ProviderShares.Shares[DestinationGroup("interprovider")])
	})
}

// The provider shares a request carries: what the validation refuses, and what the write
// makes of the record — a field left out keeps what is there, null takes every group back
// to the integration's own ratio, and an object is the shares named.
func TestUpdateSenderDomainRequestProviderShares(t *testing.T) {
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	existing := &SenderDomain{Domain: "warm.example.com", ProviderShares: map[DestinationGroup]int{DestinationGroupMicrosoft: 40}}

	t.Run("an unknown group is refused", func(t *testing.T) {
		req := UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: "warm.example.com"}
		req.ProviderShares = SettableProviderShares{Named: true,
			Shares: map[DestinationGroup]int{DestinationGroup("aol"): 40}}
		err := req.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "provider_shares names an unknown group")
	})
	t.Run("over 100 and under 0 are refused", func(t *testing.T) {
		for _, pct := range []int{101, -1} {
			req := UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: "warm.example.com"}
			req.ProviderShares = SettableProviderShares{Named: true,
				Shares: map[DestinationGroup]int{DestinationGroupGmail: pct}}
			err := req.Validate()
			require.Error(t, err, "provider_shares for gmail of %d", pct)
			assert.Contains(t, err.Error(), "provider_shares for gmail must be between 0 and 100")
		}
	})
	t.Run("the known groups, 0 and 100 included, pass", func(t *testing.T) {
		req := UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: "warm.example.com"}
		req.ProviderShares = SettableProviderShares{Named: true,
			Shares: map[DestinationGroup]int{DestinationGroupMicrosoft: 40, DestinationGroupOther: 100, DestinationGroupGmail: 0}}
		assert.NoError(t, req.Validate())
	})
	t.Run("left out, the shares are kept", func(t *testing.T) {
		req := UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: "warm.example.com"}
		record := req.AppliedTo(existing, now, "user-1")
		assert.Equal(t, existing.ProviderShares, record.ProviderShares)
	})
	t.Run("null takes every group back to the integration's own ratio", func(t *testing.T) {
		req := UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: "warm.example.com"}
		req.ProviderShares = SettableProviderShares{Named: true}
		record := req.AppliedTo(existing, now, "user-1")
		assert.Nil(t, record.ProviderShares)
	})
	t.Run("an object is the shares named", func(t *testing.T) {
		req := UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: "warm.example.com"}
		req.ProviderShares = SettableProviderShares{Named: true,
			Shares: map[DestinationGroup]int{DestinationGroupYahoo: 60}}
		record := req.AppliedTo(existing, now, "user-1")
		assert.Equal(t, map[DestinationGroup]int{DestinationGroupYahoo: 60}, record.ProviderShares)
	})
}

func TestSettableUncheckedSharePctReadsNullFromAbsent(t *testing.T) {
	type body struct {
		Pct SettableUncheckedSharePct `json:"unchecked_share_pct,omitempty"`
	}
	t.Run("left out is not named", func(t *testing.T) {
		var one body
		require.NoError(t, json.Unmarshal([]byte(`{}`), &one))
		assert.False(t, one.Pct.Named)
	})
	t.Run("null is named, and no number: the default", func(t *testing.T) {
		var one body
		require.NoError(t, json.Unmarshal([]byte(`{"unchecked_share_pct":null}`), &one))
		assert.True(t, one.Pct.Named)
		assert.Nil(t, one.Pct.Pct)
	})
	t.Run("0 and 100 are numbers", func(t *testing.T) {
		for _, n := range []int{0, 100} {
			var one body
			require.NoError(t, json.Unmarshal([]byte(fmt.Sprintf(`{"unchecked_share_pct":%d}`, n)), &one))
			require.NotNil(t, one.Pct.Pct)
			assert.Equal(t, n, *one.Pct.Pct)
		}
	})
	t.Run("a word is refused", func(t *testing.T) {
		var one body
		assert.Error(t, json.Unmarshal([]byte(`{"unchecked_share_pct":"five"}`), &one))
	})
}

func TestUpdateSenderDomainRequest_UncheckedSharePct(t *testing.T) {
	now := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	pct := func(n int) *int { return &n }
	request := func(share SettableUncheckedSharePct) *UpdateSenderDomainRequest {
		return &UpdateSenderDomainRequest{WorkspaceID: "ws", Domain: "mail.example.com", UncheckedSharePct: share}
	}

	t.Run("validation", func(t *testing.T) {
		assert.NoError(t, request(SettableUncheckedSharePct{Named: true, Pct: pct(0)}).Validate())
		assert.NoError(t, request(SettableUncheckedSharePct{Named: true, Pct: pct(100)}).Validate())
		assert.NoError(t, request(SettableUncheckedSharePct{Named: true}).Validate(), "null")
		assert.ErrorContains(t, request(SettableUncheckedSharePct{Named: true, Pct: pct(101)}).Validate(), "unchecked_share_pct")
		assert.ErrorContains(t, request(SettableUncheckedSharePct{Named: true, Pct: pct(-1)}).Validate(), "unchecked_share_pct")
	})
	t.Run("left out leaves the share as it is, null goes back to the default, a number is the domain's own", func(t *testing.T) {
		existing := &SenderDomain{Domain: "mail.example.com", DailyCap: 480, UncheckedSharePct: pct(20)}
		kept := request(SettableUncheckedSharePct{}).AppliedTo(existing, now, "test")
		require.NotNil(t, kept.UncheckedSharePct)
		assert.Equal(t, 20, *kept.UncheckedSharePct)
		cleared := request(SettableUncheckedSharePct{Named: true}).AppliedTo(existing, now, "test")
		assert.Nil(t, cleared.UncheckedSharePct)
		zero := request(SettableUncheckedSharePct{Named: true, Pct: pct(0)}).AppliedTo(existing, now, "test")
		require.NotNil(t, zero.UncheckedSharePct)
		assert.Equal(t, 0, *zero.UncheckedSharePct)
		fresh := request(SettableUncheckedSharePct{}).AppliedTo(nil, now, "test")
		assert.Nil(t, fresh.UncheckedSharePct)
	})
}

func TestSenderDomain_UncheckedShare(t *testing.T) {
	pct, source := (*SenderDomain)(nil).UncheckedShare()
	assert.Equal(t, UncheckedFirstSharePctDefault, pct)
	assert.Equal(t, UncheckedShareSourceDefault, source)
	pct, source = (&SenderDomain{}).UncheckedShare()
	assert.Equal(t, 5, pct, "the default is five percent")
	assert.Equal(t, "default", source)
	own := 0
	pct, source = (&SenderDomain{UncheckedSharePct: &own}).UncheckedShare()
	assert.Equal(t, 0, pct, "an own 0 is an own share, not the default")
	assert.Equal(t, "domain", source)
}
