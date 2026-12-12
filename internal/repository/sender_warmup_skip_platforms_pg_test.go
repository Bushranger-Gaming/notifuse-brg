package repository

// What the 5% stop counts, on real PostgreSQL: every sender's mail, Postal's too, but never the
// messages of an integration that reports nothing to us (a message nobody reports on is no good
// one), and not those of a platform the workspace leaves out (bounce_stop_skip_platforms, empty by
// default). The warm-up's judgement reads all mail whatever the stop leaves out.

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
)

// postalAndOtherIntegrations is a workspace whose one domain is sent from two email
// integrations: one through Postal (the platform), one with no platform of its own.
func postalAndOtherIntegrations(name string) []domain.Integration {
	postal := domain.MailPlatformPostal
	return []domain.Integration{
		{ID: "postal", Name: "Postal", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
			Platform: &postal, Senders: []domain.EmailSender{domain.NewEmailSender("news@"+name, "Sender")},
		}},
		{ID: "other", Name: "Other", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
			Senders: []domain.EmailSender{domain.NewEmailSender("news@"+name, "Sender")},
		}},
	}
}

// stopRig is one domain, with no word of its own, that sends through Postal and another integration.
func stopRig(t *testing.T, name string) *warmupRig {
	t.Helper()
	rig := newWarmupRig(t)
	rig.integrations = postalAndOtherIntegrations(name)
	rig.withWord(name, nil)
	return rig
}

func TestWarmStopCountsOnlyMailSomebodyReportsOn(t *testing.T) {
	name := "mail.example.com"
	today, at := utc(2026, 12, 12, 8, 0), utc(2026, 12, 12, 10, 0)

	t.Run("a silent integration does not thin the rate of one that reports", func(t *testing.T) {
		rig := stopRig(t, name)
		rig.sendsFrom(name, 1000, 0, today, "postal") // nobody reports on these
		rig.sendsReported(name, 100, 5, today, "other")
		rig.run(at)
		state, reason := rig.stateOf(name)
		assert.Equal(t, domain.SenderDomainStateHeldGate, state)
		assert.Equal(t, "5% of today's emails bounced", reason, "5 of the 100 we hear about")
	})

	t.Run("it counts from its first result on", func(t *testing.T) {
		rig := stopRig(t, name)
		rig.sendsFrom(name, 1000, 0, today, "postal")
		reported := today.Add(time.Minute)
		rig.insert(message{from: "news@" + name, integration: "postal", sentAt: today, delivered: &reported})
		rig.sendsReported(name, 100, 5, today, "other")
		rig.run(at)
		assert.Equal(t, domain.SenderDomainStateActive, rig.stateOf0(name), "5 of 1,101: Postal reports now")
		assert.Equal(t, 0, stopChanges(rig, service.SenderWarmupEventStopped))
	})

	t.Run("Postal is stopped like every other sender once it reports", func(t *testing.T) {
		rig := stopRig(t, name)
		rig.sendsReported(name, 100, 6, today, "postal")
		rig.run(at)
		assert.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name))
	})

	t.Run("a sender whose messages all bounce is not silent: stopped at the minimum volume", func(t *testing.T) {
		rig := stopRig(t, name)
		rig.sendsFrom(name, 99, 99, today, "postal")
		rig.run(at)
		require.Equal(t, domain.SenderDomainStateActive, rig.stateOf0(name), "99 sent: under the minimum")
		rig.sendsFrom(name, 1, 1, today.Add(time.Hour), "postal")
		rig.run(at.Add(5 * time.Minute))
		assert.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name))
	})

	t.Run("a few refusals while we sent are no report", func(t *testing.T) {
		rig := stopRig(t, name)
		rig.sendsFrom(name, 1000, 5, today, "postal") // 5 of 1,000: refused at the door, nothing reported
		rig.sendsReported(name, 100, 5, today, "other")
		rig.run(at)
		state, reason := rig.stateOf(name)
		assert.Equal(t, domain.SenderDomainStateHeldGate, state, "the 1,000 do not thin the other's 5%")
		assert.Equal(t, "5% of today's emails bounced", reason)
	})

	t.Run("a domain only silent integrations send for is never stopped", func(t *testing.T) {
		rig := stopRig(t, name)
		rig.sendsFrom(name, 1000, 4, today, "postal")
		rig.run(at)
		assert.Equal(t, domain.SenderDomainStateActive, rig.stateOf0(name))
	})

	t.Run("a result of more than three days ago is no sign of life", func(t *testing.T) {
		rig := stopRig(t, name)
		old := at.Add(-domain.SenderResultsLookback - time.Hour)
		rig.sendsReported(name, 10, 0, old, "postal")
		rig.sendsFrom(name, 1000, 0, today, "postal")
		rig.sendsReported(name, 100, 5, today, "other")
		rig.run(at)
		assert.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name), "Postal fell silent")
	})

	t.Run("a message that names no integration counts", func(t *testing.T) {
		rig := stopRig(t, name)
		rig.sends(name, 100, 5, today)
		rig.run(at)
		assert.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name))
	})
}

func TestWarmStopLeavesOutThePlatformsTheWorkspaceNames(t *testing.T) {
	name := "mail.example.com"
	today, at := utc(2026, 12, 12, 8, 0), utc(2026, 12, 12, 10, 0)

	t.Run("named: Postal's mail is left out, also when it reports", func(t *testing.T) {
		rig := stopRig(t, name)
		rig.setSkipPlatforms([]string{domain.MailPlatformPostal})
		rig.sendsReported(name, 100, 20, today, "postal")
		rig.run(at)
		assert.Equal(t, domain.SenderDomainStateActive, rig.stateOf0(name))
	})

	t.Run("a domain whose own word is true is counted with Postal's mail, but still not with a silent one's", func(t *testing.T) {
		yes := true
		rig := stopRig(t, name)
		rig.setSkipPlatforms([]string{domain.MailPlatformPostal})
		rig.withWord(name, &yes)
		rig.sendsReported(name, 100, 6, today, "postal")
		rig.sendsFrom(name, 1000, 0, today, "other")
		rig.run(at)
		state, reason := rig.stateOf(name)
		assert.Equal(t, domain.SenderDomainStateHeldGate, state, "a person asked for the stop there")
		assert.Equal(t, "6% of today's emails bounced", reason)
	})
}

// The warm-up's judgement reads the day's own counts, all mail: whatever the setting says, the
// same day is judged the same — a Postal day is a bad day, and a Postal day that used the limit
// grows.
func TestWarmJudgementCountsAllMailWhateverTheSetting(t *testing.T) {
	name := "mail.example.com"
	yesterday := utc(2026, 12, 11, 12, 0)
	now := utc(2026, 12, 12, 0, 20)

	t.Run("a bad day through Postal steps back whatever the stop skips", func(t *testing.T) {
		judged := func(skip []string) *domain.SenderDomain {
			rig := newWarmupRig(t)
			rig.setSkipPlatforms(skip)
			rig.integrations = postalAndOtherIntegrations(name)
			rig.setUp(name, warmingFromMessageHistory(5))
			rig.sendsFrom(name, 100, 20, yesterday, "postal")

			rig.run(now)

			return rig.record(name)
		}
		skipping := judged([]string{domain.MailPlatformPostal})
		counting := judged([]string{})

		for _, record := range []*domain.SenderDomain{skipping, counting} {
			assert.Equal(t, 6, *record.WarmupDay)
			assert.Equal(t, domain.SenderWarmupStatusSteppedBack, *record.WarmupStatus)
			assert.Equal(t, 916, record.EffectiveDailyCap(), "20% bounced is a bad day, also of mail the stop leaves out")
		}
	})

	t.Run("a clean Postal day that used the limit grows whatever the stop skips", func(t *testing.T) {
		judged := func(skip []string) *domain.SenderDomain {
			rig := newWarmupRig(t)
			rig.setSkipPlatforms(skip)
			rig.integrations = postalAndOtherIntegrations(name)
			rig.setUp(name, warmingFromMessageHistory(1))
			rig.sendsFrom(name, 250, 0, yesterday, "postal")

			rig.run(now)

			return rig.record(name)
		}
		skipping := judged([]string{domain.MailPlatformPostal})
		counting := judged([]string{})

		for _, record := range []*domain.SenderDomain{skipping, counting} {
			assert.Equal(t, 2, *record.WarmupDay, "250 of 500 through Postal is half the limit used: it grows")
			assert.Equal(t, 625, record.EffectiveDailyCap())
		}
	})
}

// The day's own counts are all mail, told apart by the integration each message left through; a row
// without one stands under "".
func TestWarmDayCountsTellTheIntegrationsApart(t *testing.T) {
	rig := newWarmupRig(t)
	name := "mail.example.com"
	today := utc(2026, 12, 12, 9, 0)
	rig.sends(name, 60, 6, today)
	rig.sendsReported(name, 40, 4, today, "postal")

	counts, err := rig.repo.DayCounts(context.Background(), senderDomainPGWorkspace, today, today.Add(24*time.Hour))
	require.NoError(t, err)
	one := counts[name]
	assert.Equal(t, 100, one.Sent)
	assert.Equal(t, 10, one.Bounced)
	assert.Equal(t, map[string]domain.SenderSendCounts{"": {Sent: 60, Bounced: 6}, "postal": {Sent: 40, Bounced: 4}}, one.ByIntegration)

	history, _, err := rig.repo.History(context.Background(), senderDomainPGWorkspace, []time.Time{utc(2026, 12, 12, 0, 0)}, utc(2026, 12, 13, 0, 0))
	require.NoError(t, err)
	day := history[name]["2026-12-12"]
	assert.Equal(t, 100, day.Sent)
	assert.Equal(t, one.ByIntegration, day.ByIntegration)

	results, err := rig.repo.IntegrationResults(context.Background(), senderDomainPGWorkspace, today, today.Add(24*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, map[string]domain.SenderIntegrationResults{"postal": {Sent: 40, Bounced: 4, Delivered: 36}}, results)
}

// On 100,000 rows the three reads stay what they were: one scan, carried by the sent_at index.
func TestWarmDayReadsStayOneScanOfTheIndex(t *testing.T) {
	rig := newWarmupRig(t)
	from := utc(2026, 12, 1, 0, 0)
	_, err := rig.db.Exec(`
		INSERT INTO message_history (id, contact_email, broadcast_id, template_id, template_version, channel, message_data,
			channel_options, sent_at, bounced_at)
		SELECT 'bulk-' || g, 'r@example.net', 'b1', 'tpl', 1, 'email', '{}'::jsonb,
			jsonb_build_object('from_address', 'news@domain-' || (g % 5) || '.example.com',
				'integration_id', CASE WHEN g % 3 = 0 THEN 'postal' ELSE NULL END),
			$1::timestamptz + (g % (40 * 24 * 3600)) * interval '34 seconds',
			CASE WHEN g % 20 = 0 THEN $1::timestamptz + interval '1 hour' ELSE NULL END
		FROM generate_series(1, 100000) AS g`, from)
	require.NoError(t, err)
	_, err = rig.db.Exec(`ANALYZE message_history`)
	require.NoError(t, err)

	start, end := utc(2026, 12, 5, 0, 0), utc(2026, 12, 6, 0, 0)
	for _, read := range []struct {
		name, query string
		args        []interface{}
	}{
		{"DayCounts", dayCountsSQL, []interface{}{start, end}},
		{"History", historySQL, []interface{}{start, end, pq.Array([]time.Time{start})}},
		{"IntegrationResults", integrationResultsSQL, []interface{}{start, start.Add(domain.SenderResultsLookback)}},
	} {
		rows, err := rig.db.Query("EXPLAIN "+read.query, read.args...)
		require.NoError(t, err, read.name)
		var plan strings.Builder
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			plan.WriteString(line + "\n")
		}
		require.NoError(t, rows.Err())
		_ = rows.Close()
		assert.Contains(t, plan.String(), "idx_message_history_sent_at_id", read.name)
		assert.Equal(t, 1, strings.Count(plan.String(), "on message_history"), "%s: one scan\n%s", read.name, plan.String())
	}
}
