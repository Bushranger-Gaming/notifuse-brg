package repository

// Real-PostgreSQL checks of the feedback source the engine chooses for a new warming domain:
// where the domain's own events of the last 14 days arrived, unione_events first, stored as the
// engine's write; none found means it stays empty and the day is held; message_history is never
// picked by the engine.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newWarmingWithoutSource is a warming domain on day 5 with no feedback source declared.
func (r *warmupRig) newWarmingWithoutSource(name string) {
	r.t.Helper()
	r.setUp(name, func(req *domain.UpdateSenderDomainRequest) {
		warmingFromMessageHistory(5)(req)
		req.FeedbackSource = nil
	})
	require.Nil(r.t, r.record(name).FeedbackSource, "the domain starts with no source")
}

func (r *warmupRig) providerEvent(email, from, status string, at time.Time) {
	r.t.Helper()
	_, err := r.db.Exec(`INSERT INTO provider_events (event_id, provider, message_ref, email, from_email, status, destination_response, event_time)
		VALUES (gen_random_uuid()::text, 'maileroo', 'ref-' || gen_random_uuid()::text, $1, $2, $3, '', $4)`, email, from, status, at)
	require.NoError(r.t, err)
}

func (r *warmupRig) updatedBy(name string) string {
	r.t.Helper()
	var by string
	require.NoError(r.t, r.db.QueryRow(`SELECT updated_by FROM sender_domains WHERE domain = $1`, name).Scan(&by))
	return by
}

func TestWarmFeedbackSourceIsChosenFromWhereTheEventsArrive(t *testing.T) {
	name := "mail.example.com"
	now := dec(12, 10, 0, 0)

	t.Run("unione_events when the domain's events arrive there, as the engine's audited write", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.createEventTables()
		rig.newWarmingWithoutSource(name)
		rig.unioneEvent("job-1", "someone@example.org", "news@"+name, "delivered", "", now.Add(-48*time.Hour))

		rig.run(now)

		record := rig.record(name)
		require.NotNil(t, record.FeedbackSource)
		assert.Equal(t, domain.SenderFeedbackUnioneEvents, *record.FeedbackSource)
		assert.Equal(t, "warmup-engine", rig.updatedBy(name))
		assert.Contains(t, rig.detailsOf(name, domain.SenderLogKindFeedbackSource), "feedback source set to unione_events")
		rig.assertNoAddressInLogs()
	})

	t.Run("provider_events when only that table has them", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.createEventTables()
		rig.newWarmingWithoutSource(name)
		rig.providerEvent("someone@example.org", "news@"+name, "delivered", now.Add(-24*time.Hour))

		rig.run(now)

		require.NotNil(t, rig.record(name).FeedbackSource)
		assert.Equal(t, domain.SenderFeedbackProviderEvents, *rig.record(name).FeedbackSource)
	})

	t.Run("unione_events first when both have them", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.createEventTables()
		rig.newWarmingWithoutSource(name)
		rig.providerEvent("someone@example.org", "news@"+name, "delivered", now.Add(-24*time.Hour))
		rig.unioneEvent("job-1", "someone@example.org", "news@"+name, "delivered", "", now.Add(-24*time.Hour))

		rig.run(now)

		assert.Equal(t, domain.SenderFeedbackUnioneEvents, *rig.record(name).FeedbackSource)
	})

	t.Run("another domain's events, and events older than 14 days, choose nothing", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.createEventTables()
		rig.newWarmingWithoutSource(name)
		rig.unioneEvent("job-1", "someone@example.org", "news@other.example.org", "delivered", "", now.Add(-24*time.Hour))
		rig.unioneEvent("job-2", "someone@example.org", "news@"+name, "delivered", "", now.Add(-15*24*time.Hour))

		rig.run(now)

		assert.Nil(t, rig.record(name).FeedbackSource)
	})

	t.Run("a source a person named is never changed", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.createEventTables()
		rig.setUp(name, warmingFromMessageHistory(5)) // names message_history
		rig.unioneEvent("job-1", "someone@example.org", "news@"+name, "delivered", "", now.Add(-24*time.Hour))

		rig.run(now)

		assert.Equal(t, domain.SenderFeedbackMessageHistory, *rig.record(name).FeedbackSource)
		assert.Empty(t, rig.detailsOf(name, domain.SenderLogKindFeedbackSource))
	})
}

// None found: the source stays empty (the engine never falls back to message_history, whose
// failures are our own and show no provider deferral), the day is held, and the page says so.
func TestWarmFeedbackSourceNoneFoundHoldsTheDay(t *testing.T) {
	name := "mail.example.com"
	for _, tables := range []bool{true, false} {
		rig := newWarmupRig(t)
		if tables {
			rig.createEventTables() // present, and empty for this domain
		}
		rig.newWarmingWithoutSource(name)
		rig.sends(name, 600, 0, dec(11, 12, 0, 0)) // a clean, well-used day in message_history

		rig.run(dec(12, 0, 20, 0))

		record := rig.record(name)
		assert.Nil(t, record.FeedbackSource, "tables=%v: no source is made up", tables)
		assert.Equal(t, 5, *record.WarmupDay, "tables=%v: the day is held", tables)
		assert.Equal(t, domain.SenderWarmupOutcomeHeld, judgementOutcome(t, rig, name, "2026-12-12"), "tables=%v", tables)
		assert.Contains(t, *record.LastReason, "no feedback source is declared", "tables=%v", tables)
	}
}
