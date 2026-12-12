package repository

// Real-PostgreSQL checks that the wake-up at the reset is a release like every other: it first
// cancels the queued emails of excluded players (the workspace's cancel_on_release rule), once
// for the pass and the workspace, in the transaction of the release and before it. Both release
// paths are covered: the one that comes with the judgement (ApplyJudgement) and the one for a
// domain with no judgement due (ReleaseStop).

import (
	"context"
	"strings"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (r *warmupRig) queueStatus(id string) string {
	r.t.Helper()
	var status string
	require.NoError(r.t, r.db.QueryRow(`SELECT status FROM email_queue WHERE id = $1`, id).Scan(&status))
	return status
}

// excludedQueue seeds one excluded player (self-excluded) and one ordinary player, each with one
// waiting email through the domain.
func (r *warmupRig) excludedQueue(from string) {
	r.t.Helper()
	blockedContact(r.t, r.db, "excluded-player@example.org", "true", "")
	blockedContact(r.t, r.db, "ordinary-player@example.org", "", "")
	queuedMail(r.t, r.db, "q-excluded", from, "excluded-player@example.org", "pending")
	queuedMail(r.t, r.db, "q-ordinary", from, "ordinary-player@example.org", "pending")
}

// logOf is every log row of the domain of the kind, as one string.
func (r *warmupRig) detailsOf(name, kind string) string {
	r.t.Helper()
	entries, err := r.logEntries()
	require.NoError(r.t, err)
	var out []string
	for _, entry := range entries {
		if entry.Domain == name && entry.Kind == kind {
			out = append(out, entry.Detail)
		}
	}
	return strings.Join(out, " | ")
}

func (r *warmupRig) assertNoAddressInLogs() {
	r.t.Helper()
	entries, err := r.logEntries()
	require.NoError(r.t, err)
	for _, entry := range entries {
		assert.NotContains(r.t, entry.Detail, "@")
	}
	for _, line := range r.log.changes() {
		assert.NotContains(r.t, line.message, "@")
		for key, value := range line.fields {
			if text, ok := value.(string); ok {
				assert.NotContains(r.t, text, "@", key)
			}
		}
	}
}

// The release that comes with the judgement (a warming domain) cancels the excluded players'
// queued emails first, and says how many in the log row and the log line — never an address.
func TestWarmResetCancelsExcludedPlayersWithTheJudgement(t *testing.T) {
	name := "mail.example.com"
	rig := newWarmupRig(t)
	rig.setUp(name, warmingFromMessageHistory(5))
	rig.sends(name, 100, 5, dec(11, 12, 0, 0))
	rig.run(dec(11, 13, 0, 0))
	require.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name))
	rig.excludedQueue("news@" + name)

	rig.run(dec(12, 0, 20, 0))

	assert.Equal(t, domain.SenderDomainStateActive, rig.stateOf0(name))
	assert.Equal(t, "cancelled", rig.queueStatus("q-excluded"), "the excluded player's email is cancelled by the wake-up")
	assert.Equal(t, "pending", rig.queueStatus("q-ordinary"), "an ordinary player's email waits as it did")
	assert.Contains(t, rig.detailsOf(name, domain.SenderLogKindResume), "cancelled 1 queued emails of excluded players (1 self-excluded, 0 disabled)")
	var resumed []logLine
	for _, line := range rig.log.changes() {
		if line.fields["change"] == service.SenderWarmupEventResumed {
			resumed = append(resumed, line)
		}
	}
	require.Len(t, resumed, 1)
	assert.EqualValues(t, 1, resumed[0].fields["cancelled"])
	assert.EqualValues(t, 1, resumed[0].fields["cancelled_self_excluded"])
	rig.assertNoAddressInLogs()
}

// The release of a domain with no judgement due (warm-up off) does the same.
func TestWarmResetCancelsExcludedPlayersOnTheBareRelease(t *testing.T) {
	name := "mail.example.com"
	rig := newWarmupRig(t)
	rig.plain(name, nil)
	rig.sends(name, 100, 6, dec(11, 12, 0, 0))
	rig.run(dec(11, 13, 0, 0))
	require.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name))
	rig.excludedQueue("news@" + name)

	rig.run(dec(12, 0, 20, 0))

	assert.Equal(t, domain.SenderDomainStateActive, rig.stateOf0(name))
	assert.Equal(t, "cancelled", rig.queueStatus("q-excluded"))
	assert.Equal(t, "pending", rig.queueStatus("q-ordinary"))
	assert.Contains(t, rig.detailsOf(name, domain.SenderLogKindResume), "cancelled 1 queued emails")
	rig.assertNoAddressInLogs()
}

// A cancelling that fails keeps the domain stopped, on both paths: the release and the
// judgement roll back together, and the next pass tries again and succeeds.
func TestWarmResetStaysStoppedWhenTheCancellingFails(t *testing.T) {
	for _, warming := range []bool{true, false} {
		name := "mail.example.com"
		rig := newWarmupRig(t)
		if warming {
			rig.setUp(name, warmingFromMessageHistory(5))
		} else {
			rig.plain(name, nil)
		}
		rig.sends(name, 100, 6, dec(11, 12, 0, 0))
		rig.run(dec(11, 13, 0, 0))
		require.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name))
		rig.excludedQueue("news@" + name)
		for _, statement := range []string{
			`CREATE FUNCTION cancel_probe_fn() RETURNS trigger AS $body$
			BEGIN RAISE EXCEPTION 'probe: the cancelling fails'; END $body$ LANGUAGE plpgsql`,
			`CREATE TRIGGER cancel_probe_trg BEFORE UPDATE ON email_queue FOR EACH ROW EXECUTE FUNCTION cancel_probe_fn()`,
		} {
			_, err := rig.db.Exec(statement)
			require.NoError(t, err)
		}

		err := rig.engine.RunWorkspace(context.Background(), senderDomainPGWorkspace, dec(12, 0, 20, 0))

		require.Error(t, err, "warming=%v", warming)
		assert.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name), "warming=%v: the domain stays stopped", warming)
		assert.Equal(t, "pending", rig.queueStatus("q-excluded"), "warming=%v", warming)
		assert.NotContains(t, rig.judgements(name), "2026-12-12", "warming=%v: no judgement was made", warming)
		if warming {
			assert.Equal(t, 5, *rig.record(name).WarmupDay, "the judgement went back with the release")
		}

		_, err = rig.db.Exec(`DROP TRIGGER cancel_probe_trg ON email_queue`)
		require.NoError(t, err)
		rig.run(dec(12, 0, 40, 0))
		assert.Equal(t, domain.SenderDomainStateActive, rig.stateOf0(name), "warming=%v: the next pass releases", warming)
		assert.Equal(t, "cancelled", rig.queueStatus("q-excluded"), "warming=%v", warming)
		rig.assertNoAddressInLogs()
	}
}

// Once for the pass and the workspace: two domains released in one pass cancel once, and the
// numbers are the first release's alone.
func TestWarmResetCancelsOncePerPassAndWorkspace(t *testing.T) {
	first, second := "mail.example.com", "other.example.org"
	rig := newWarmupRig(t)
	rig.plain(first, nil)
	rig.plain(second, nil)
	rig.sends(first, 100, 6, dec(11, 12, 0, 0))
	rig.sends(second, 100, 6, dec(11, 12, 0, 0))
	rig.run(dec(11, 13, 0, 0))
	require.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(first))
	require.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(second))
	// The queue is the whole workspace's: an excluded player mailed through the other domain
	// is cancelled too.
	blockedContact(t, rig.db, "excluded-player@example.org", "true", "")
	queuedMail(t, rig.db, "q-one", "news@"+first, "excluded-player@example.org", "pending")
	queuedMail(t, rig.db, "q-two", "news@"+second, "excluded-player@example.org", "pending")

	rig.run(dec(12, 0, 20, 0))

	assert.Equal(t, "cancelled", rig.queueStatus("q-one"))
	assert.Equal(t, "cancelled", rig.queueStatus("q-two"))
	withNumbers := 0
	for _, name := range []string{first, second} {
		assert.Equal(t, domain.SenderDomainStateActive, rig.stateOf0(name))
		if strings.Contains(rig.detailsOf(name, domain.SenderLogKindResume), "cancelled 2 queued emails") {
			withNumbers++
		}
	}
	assert.Equal(t, 1, withNumbers, "the cancelling ran once, and one release carries its numbers")
	lines := 0
	for _, line := range rig.log.changes() {
		if line.fields["change"] == service.SenderWarmupEventResumed && line.fields["cancelled"] != nil {
			lines++
		}
	}
	assert.Equal(t, 1, lines)
}
