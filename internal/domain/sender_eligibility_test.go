package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The one eligibility question of a sender domain, asked with the day's sends the caller
// counted: a held domain's senders may not send, whoever holds it; a domain over its day
// cap may not either; everything else may, whatever the send's context is today.

func TestCheckSenderEligibility(t *testing.T) {
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	hold := func(state, reason string) *SenderDomain {
		return &SenderDomain{Domain: "mail.example.com", DailyCap: 480, State: state, StateReason: &reason, StateSince: &now, StateBy: "user-1"}
	}
	cap := func(cap, sentToday int) *SenderDomain {
		return &SenderDomain{Domain: "mail.example.com", DailyCap: cap, State: SenderDomainStateActive}
	}

	t.Run("a held domain's senders are not eligible, whoever holds it", func(t *testing.T) {
		for _, state := range SenderDomainStates {
			answer := CheckSenderEligibility(hold(state, "Bird refusing logins"), 0, SenderSendContext{})
			if state == SenderDomainStateActive {
				assert.True(t, answer.Eligible, "active sends")
				assert.Empty(t, answer.Reason)
				continue
			}
			assert.False(t, answer.Eligible, "state %s holds the domain's senders", state)
			assert.Contains(t, answer.Reason, state)
			assert.Contains(t, answer.Reason, "Bird refusing logins", "the reason says why, in plain words")
		}
	})

	t.Run("a hold without a reason says so", func(t *testing.T) {
		answer := CheckSenderEligibility(hold(SenderDomainStateHeldManual, ""), 0, SenderSendContext{})
		assert.False(t, answer.Eligible)
		assert.Contains(t, answer.Reason, "no reason given")
	})

	t.Run("the day cap is spent, by one send or by a cap of zero", func(t *testing.T) {
		answer := CheckSenderEligibility(cap(480, 480), 480, SenderSendContext{})
		assert.False(t, answer.Eligible, "the day is full")
		assert.Contains(t, answer.Reason, "480 sent of 480 today")

		answer = CheckSenderEligibility(cap(0, 0), 0, SenderSendContext{})
		assert.False(t, answer.Eligible, "a cap of zero stops the mail until it is raised")
		assert.Contains(t, answer.Reason, "cap is 0")
	})

	t.Run("room today is what the day holds", func(t *testing.T) {
		answer := CheckSenderEligibility(cap(480, 478), 478, SenderSendContext{})
		require.True(t, answer.Eligible)
		assert.Equal(t, 480, answer.DailyCap)
		assert.Equal(t, 478, answer.SentToday)
		assert.Equal(t, 2, answer.RoomToday)
	})

	t.Run("a domain with no record sends as it always did", func(t *testing.T) {
		answer := CheckSenderEligibility(nil, 10000, SenderSendContext{})
		assert.True(t, answer.Eligible)
		assert.Equal(t, 0, answer.DailyCap, "no record, no cap to answer")
		assert.Equal(t, 0, answer.RoomToday)
	})

	t.Run("the send's context changes nothing today, whatever it names", func(t *testing.T) {
		// The scope and role rules planned for the domains read NewAddress and the
		// campaign; until they exist, the answer is the same for every send.
		for _, ctxt := range []SenderSendContext{
			{},
			{NewAddress: true},
			{Campaign: CampaignRef{Kind: CampaignKindBroadcast, ID: "b1"}},
			{NewAddress: true, Campaign: CampaignRef{Kind: CampaignKindAutomation, ID: "a1"}},
		} {
			assert.True(t, CheckSenderEligibility(cap(480, 0), 0, ctxt).Eligible)
			assert.False(t, CheckSenderEligibility(hold(SenderDomainStateHeldManual, "held"), 0, ctxt).Eligible)
		}
	})
}

// The state's transitions: what a hold, a release and a blocklist verdict make of a
// record, and what they never override.

func TestUpdateSenderDomainRequestState(t *testing.T) {
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	reason := "Bird refusing logins, 11 Dec"

	t.Run("a manual hold needs its reason", func(t *testing.T) {
		req := UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: "mail.example.com", State: senderDomainStrPtr(SenderDomainStateHeldManual)}
		err := req.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "state_reason is required to hold a sender domain")

		req.StateReason = senderDomainStrPtr(" " + reason + " ")
		assert.NoError(t, req.Validate())
	})

	t.Run("an unknown state is refused", func(t *testing.T) {
		req := UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: "mail.example.com", State: senderDomainStrPtr("paused")}
		err := req.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "state must be one of")
	})

	t.Run("held_gate and held_blocklist are the controllers' words, not the console's", func(t *testing.T) {
		assert.False(t, (&UpdateSenderDomainRequest{}).WritableOnlyByAPIKey())
		assert.False(t, (&UpdateSenderDomainRequest{State: senderDomainStrPtr(SenderDomainStateHeldManual)}).WritableOnlyByAPIKey())
		assert.False(t, (&UpdateSenderDomainRequest{State: senderDomainStrPtr(SenderDomainStateActive)}).WritableOnlyByAPIKey())
		assert.True(t, (&UpdateSenderDomainRequest{State: senderDomainStrPtr(SenderDomainStateHeldGate)}).WritableOnlyByAPIKey())
		assert.True(t, (&UpdateSenderDomainRequest{State: senderDomainStrPtr(SenderDomainStateHeldBlocklist)}).WritableOnlyByAPIKey())
	})

	t.Run("a hold names the state, its reason, since and by", func(t *testing.T) {
		existing := &SenderDomain{Domain: "mail.example.com", DailyCap: 480, State: SenderDomainStateActive}
		record := (&UpdateSenderDomainRequest{
			State: senderDomainStrPtr(SenderDomainStateHeldManual), StateReason: &reason,
		}).AppliedTo(existing, now, "user-7")

		assert.Equal(t, SenderDomainStateHeldManual, record.State)
		require.NotNil(t, record.StateReason)
		assert.Equal(t, reason, *record.StateReason)
		require.NotNil(t, record.StateSince)
		assert.Equal(t, now, *record.StateSince)
		assert.Equal(t, "user-7", record.StateBy)
		assert.Equal(t, 480, record.DailyCap, "the hold changes no pace")
	})

	t.Run("a release drops the reason, whoever made the hold", func(t *testing.T) {
		existing := &SenderDomain{Domain: "mail.example.com", DailyCap: 480,
			State: SenderDomainStateHeldManual, StateReason: &reason, StateSince: &now, StateBy: "user-7"}
		record := (&UpdateSenderDomainRequest{State: senderDomainStrPtr(SenderDomainStateActive)}).
			AppliedTo(existing, now.Add(time.Hour), "user-8")

		assert.Equal(t, SenderDomainStateActive, record.State)
		assert.Nil(t, record.StateReason, "an active domain carries no hold reason")
		assert.Equal(t, "user-8", record.StateBy, "whoever wrote the record last")
	})

	t.Run("a listing holds an active domain and never overwrites another holder's hold", func(t *testing.T) {
		// Active: the listing makes its own hold.
		existing := &SenderDomain{Domain: "mail.example.com", DailyCap: 480, State: SenderDomainStateActive}
		record := (&UpdateSenderDomainRequest{
			BlocklistStatus: senderDomainStrPtr(SenderDomainBlocklistListed),
			BlocklistSince:  &now,
		}).AppliedTo(existing, now, "key-1")
		assert.Equal(t, SenderDomainStateHeldBlocklist, record.State, "a listed domain does not send")
		require.NotNil(t, record.StateReason)
		assert.Equal(t, "listed on a domain blocklist", *record.StateReason)
		assert.Equal(t, "key-1", record.StateBy)

		// A manual or gate hold rides the listing out untouched — the domain is held
		// either way while the listing stands — and its release lands in held_blocklist.
		for _, holder := range []string{SenderDomainStateHeldManual, SenderDomainStateHeldGate} {
			before := &SenderDomain{Domain: "mail.example.com", DailyCap: 480, State: holder,
				StateReason: &reason, StateSince: &now, StateBy: "holder-1"}
			listed := (&UpdateSenderDomainRequest{
				BlocklistStatus: senderDomainStrPtr(SenderDomainBlocklistListed),
				BlocklistSince:  &now,
			}).AppliedTo(before, now.Add(time.Minute), "key-1")
			assert.Equal(t, holder, listed.State, "the hold stays whose it was")
			assert.Equal(t, &reason, listed.StateReason)
			require.NotNil(t, listed.StateSince)
			assert.Equal(t, now, *listed.StateSince)
			assert.Equal(t, "holder-1", listed.StateBy)

			released := (&UpdateSenderDomainRequest{State: senderDomainStrPtr(SenderDomainStateActive)}).
				AppliedTo(&listed, now.Add(2*time.Minute), "holder-1")
			assert.Equal(t, SenderDomainStateHeldBlocklist, released.State, "the verdict still says listed, so the domain does not send")
			require.NotNil(t, released.StateReason)
			assert.Equal(t, "listed on a domain blocklist", *released.StateReason)
		}
	})

	t.Run("a delisting releases the hold the listing made, no other", func(t *testing.T) {
		listed := func(state string) *SenderDomain {
			return &SenderDomain{Domain: "mail.example.com", DailyCap: 480, State: state,
				StateReason: senderDomainStrPtr("listed on a domain blocklist"), StateSince: &now, StateBy: "key-1"}
		}
		// The hold the listing made is released.
		record := (&UpdateSenderDomainRequest{
			BlocklistStatus: senderDomainStrPtr(SenderDomainBlocklistClear), BlocklistCheckedAt: &now,
		}).AppliedTo(listed(SenderDomainStateHeldBlocklist), now.Add(time.Minute), "key-1")
		assert.Equal(t, SenderDomainStateActive, record.State)
		assert.Nil(t, record.StateReason)

		// A manual hold (and a gate's) survives a delisting: the listing never made it.
		for _, kept := range []string{SenderDomainStateHeldManual, SenderDomainStateHeldGate} {
			record := (&UpdateSenderDomainRequest{
				BlocklistStatus: senderDomainStrPtr(SenderDomainBlocklistClear), BlocklistCheckedAt: &now,
			}).AppliedTo(listed(kept), now.Add(time.Minute), "key-1")
			assert.Equal(t, kept, record.State, "the delisting does not override a hold it did not make")
			require.NotNil(t, record.StateReason)
			assert.Equal(t, "listed on a domain blocklist", *record.StateReason, "the kept hold keeps its reason")
		}
	})

	t.Run("a record with no state yet is active, as the column's default is", func(t *testing.T) {
		record := (&UpdateSenderDomainRequest{DailyCap: senderDomainIntPtr(100)}).
			AppliedTo(nil, now, "user-1")
		assert.Equal(t, SenderDomainStateActive, record.State)

		existing := &SenderDomain{Domain: "mail.example.com", DailyCap: 100}
		record = (&UpdateSenderDomainRequest{DailyCap: senderDomainIntPtr(200)}).AppliedTo(existing, now, "user-1")
		assert.Equal(t, SenderDomainStateActive, record.State)
	})
}

// The held_ words are what the eligibility answer refuses, however many are added.
func TestSenderDomainHeld(t *testing.T) {
	assert.False(t, (&SenderDomain{State: SenderDomainStateActive}).SenderDomainHeld())
	assert.True(t, (&SenderDomain{State: SenderDomainStateHeldManual}).SenderDomainHeld())
	assert.True(t, (&SenderDomain{State: SenderDomainStateHeldGate}).SenderDomainHeld())
	assert.True(t, (&SenderDomain{State: SenderDomainStateHeldBlocklist}).SenderDomainHeld())
	// A record never written a state (a zero value in code, before the scan fixes it) is
	// not one of the four words, and anything that is not active holds: the CHECK on the
	// column keeps the stored words to the four, and a word nobody knows holds rather
	// than sends.
	assert.True(t, (&SenderDomain{}).SenderDomainHeld())
}
