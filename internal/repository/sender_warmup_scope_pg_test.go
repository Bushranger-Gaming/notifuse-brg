package repository

// Real-PostgreSQL checks of where the 5% stop applies: a domain's own bounce_stop_enabled is true,
// false or null (follow the workspace), and the workspace's sending rule bounce_stop_scope is
// "listed" or "all". It applies when the word is true, or null with the scope "all"; a domain set
// to false is never stopped, and a domain without a record follows the workspace.

import (
	"context"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (r *warmupRig) setScope(scope string) {
	r.t.Helper()
	rules := domain.DefaultSendingRules()
	rules.BounceStopScope = scope
	r.rules = &rules
}

func (r *warmupRig) recordExists(name string) bool {
	r.t.Helper()
	var n int
	require.NoError(r.t, r.db.QueryRow(`SELECT COUNT(*) FROM sender_domains WHERE domain = $1`, name).Scan(&n))
	return n == 1
}

// withWord writes a plain domain whose own bounce_stop_enabled is the word: true, false, or null
// (left as the column is when a record is made).
func (r *warmupRig) withWord(name string, word *bool) {
	r.t.Helper()
	r.plain(name, func(req *domain.UpdateSenderDomainRequest) { req.BounceStopEnabled = nil })
	if word == nil {
		require.Nil(r.t, r.record(name).BounceStopEnabled, "a record is made with no word: null")
		return
	}
	_, err := r.db.Exec(`UPDATE sender_domains SET bounce_stop_enabled = $2 WHERE domain = $1`, name, *word)
	require.NoError(r.t, err)
}

func TestWarmStopEveryCombinationOfTheWordAndTheScope(t *testing.T) {
	yes, no := true, false
	cases := []struct {
		scope string
		word  *bool
		label string
		stops bool
	}{
		{domain.BounceStopScopeListed, &yes, "true", true},
		{domain.BounceStopScopeListed, &no, "false", false},
		{domain.BounceStopScopeListed, nil, "null", false},
		{domain.BounceStopScopeAll, &yes, "true", true},
		{domain.BounceStopScopeAll, &no, "false", false}, // set to false: never stopped, also under all
		{domain.BounceStopScopeAll, nil, "null", true},   // follows the workspace
	}
	for _, c := range cases {
		name := "mail.example.com"
		rig := newWarmupRig(t)
		rig.setScope(c.scope)
		rig.senders = []string{"news@" + name}
		rig.withWord(name, c.word)
		rig.sends(name, 100, 6, dec(12, 9, 0, 0))

		rig.run(dec(12, 10, 0, 0))

		want := domain.SenderDomainStateActive
		if c.stops {
			want = domain.SenderDomainStateHeldGate
		}
		assert.Equal(t, want, rig.stateOf0(name), "scope %s, word %s", c.scope, c.label)
	}
}

func TestWarmStopScopeAllAlsoStopsADomainWithoutARecord(t *testing.T) {
	bare, other := "bare.example.com", "other.example.com"
	rig := newWarmupRig(t)
	rig.setScope(domain.BounceStopScopeAll)
	rig.senders = []string{"news@" + bare, "news@" + other}
	rig.sends(bare, 100, 6, dec(12, 9, 0, 0))
	rig.sends(other, 99, 99, dec(12, 9, 0, 0)) // under the stop's minimum: nothing is written

	rig.run(dec(12, 10, 0, 0))

	require.True(t, rig.recordExists(bare), "a record is made for the domain without one when its stop fires")
	record := rig.record(bare)
	assert.Equal(t, domain.SenderDomainStateHeldGate, record.State)
	assert.Equal(t, domain.SenderDomainUnboundDailyCap, record.DailyCap, "the record made for the stop does not cap a domain that was not capped")
	assert.Nil(t, record.BounceStopEnabled, "its own word stays null: it follows the workspace")
	assert.Equal(t, 1, stopChanges(rig, service.SenderWarmupEventStopped))
	assert.False(t, rig.recordExists(other), "99 sends say nothing, and nothing is written for the domain")

	// And it is sending again at the reset, like every other stop.
	rig.run(dec(13, 0, 20, 0))
	assert.Equal(t, domain.SenderDomainStateActive, rig.stateOf0(bare))
}

func TestWarmStopScopeListedLeavesADomainWithoutARecordAlone(t *testing.T) {
	bare := "bare.example.com"
	rig := newWarmupRig(t) // the default scope is "listed"
	rig.senders = []string{"news@" + bare}
	rig.sends(bare, 100, 6, dec(12, 9, 0, 0))

	rig.run(dec(12, 10, 0, 0))

	assert.False(t, rig.recordExists(bare), "not watched under listed, and no record is made for it")
}

// Switching the stop off for a domain it applied to needs a reason, judged on the record under
// the row's lock; the record keeps the reason, who and when, and the list returns them.
func TestWarmStopSwitchOffReasonThroughThePatch(t *testing.T) {
	name := "mail.example.com"
	now := dec(12, 9, 0, 0)
	no, yes := false, true
	reason := "the provider is refusing logins"

	patch := func(rig *warmupRig, scopeAll bool, req domain.UpdateSenderDomainRequest) (*domain.SenderDomain, error) {
		req.Domain, req.BounceStopScopeAll = name, scopeAll
		_, after, _, err := rig.domains.Patch(context.Background(), senderDomainPGWorkspace, &req,
			domain.DefaultCancelOnReleaseRule(), now, "user-7")
		return after, err
	}

	t.Run("true to false without a reason is refused and writes nothing", func(t *testing.T) {
		rig := newWarmupRig(t)
	rig.setScope(domain.BounceStopScopeListed)
		rig.withWord(name, &yes)
		_, err := patch(rig, false, domain.UpdateSenderDomainRequest{BounceStopEnabled: &no})
		var validation domain.ValidationError
		require.ErrorAs(t, err, &validation)
		assert.Contains(t, validation.Message, "bounce_stop_reason is required")
		assert.True(t, *rig.record(name).BounceStopEnabled, "still on")
		assert.Nil(t, rig.record(name).BounceStopChangedBy)
	})

	t.Run("with a reason it lands, with who and when", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.withWord(name, &yes)
		after, err := patch(rig, false, domain.UpdateSenderDomainRequest{BounceStopEnabled: &no, BounceStopReason: &reason})
		require.NoError(t, err)
		require.NotNil(t, after.BounceStopReason)
		record := rig.record(name)
		assert.False(t, *record.BounceStopEnabled)
		assert.Equal(t, reason, *record.BounceStopReason)
		assert.Equal(t, "user-7", *record.BounceStopChangedBy)
		require.NotNil(t, record.BounceStopChangedAt)
		assert.True(t, record.BounceStopChangedAt.Equal(now))
	})

	t.Run("null to false needs one only where the stop was applying: under all, not under listed", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.withWord(name, nil)
		_, err := patch(rig, true, domain.UpdateSenderDomainRequest{BounceStopEnabled: &no})
		require.Error(t, err, "under all a null domain was being stopped")
		_, err = patch(rig, false, domain.UpdateSenderDomainRequest{BounceStopEnabled: &no})
		require.NoError(t, err, "under listed it was not")
	})

	t.Run("switching on takes a reason if given", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.withWord(name, &no)
		_, err := patch(rig, false, domain.UpdateSenderDomainRequest{BounceStopEnabled: &yes})
		require.NoError(t, err)
		assert.Nil(t, rig.record(name).BounceStopReason)
		why := "the fix is live, switching it back on"
		_, err = patch(rig, false, domain.UpdateSenderDomainRequest{BounceStopEnabled: &yes, BounceStopReason: &why})
		require.NoError(t, err)
		assert.Equal(t, why, *rig.record(name).BounceStopReason)
	})
}
