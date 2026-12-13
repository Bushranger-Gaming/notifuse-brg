package queue_test

// The share of a sender domain's day for first emails to people without a good check, on whole
// days with nothing standing in for the database (the harness is real_day_share_pg_test.go's): the
// real queue, the mark written when the emails are queued, the real fetch, the real records and
// message_history the restart is seeded from. Only the provider is a recorder and the clock is the
// test's. The domain's day is 480, five in a quarter of an hour; its share is 5% unless a test says
// otherwise: floor(5% of 480) = 24 in the 24 hours, ceil(5% of 5) = 1 in a quarter of an hour.

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// queueFirst queues n emails of a sender domain on an integration through the queue's own write
// (the mark is written there). good gives the people a good check on their contacts; not good, they have
// no contact at all. category is the flow they belong to, "" for a broadcast: a flow whose category the
// workspace leaves out is not asked for the mark. The fetch takes the oldest first.
func (d *realDay) queueFirst(prefix, from, integrationID string, n int, good, outlook bool, category string, age time.Duration) {
	d.t.Helper()
	left := d.workspace.Settings.EffectiveSendingRules().UncheckedShareLeavesOut(category)
	rows := make([]*domain.EmailQueueEntry, n)
	addresses := make([]string, n)
	for i := range rows {
		to := fmt.Sprintf("%s.%05d@example.net", prefix, i)
		if outlook {
			to = fmt.Sprintf("%s.%05d@outlook.com", prefix, i)
		}
		addresses[i] = to
		source, sourceID := domain.EmailQueueSourceBroadcast, "friday"
		if category != "" {
			source, sourceID = domain.EmailQueueSourceAutomation, strings.ToLower(category)
		}
		rows[i] = &domain.EmailQueueEntry{ID: fmt.Sprintf("%s-%05d", prefix, i), Status: domain.EmailQueueStatusPending,
			SourceType: source, SourceID: sourceID, IntegrationID: integrationID, ProviderKind: domain.EmailProviderKindSMTP,
			ContactEmail: to, MessageID: fmt.Sprintf("m-%s-%d", prefix, i), TemplateID: "tpl", MaxAttempts: 3,
			AskUncheckedFirst: !left, Payload: domain.EmailQueuePayload{FromAddress: "news@" + from, Subject: "Hello"}}
	}
	if good {
		for start := 0; start < n; start += 5000 {
			end := min(start+5000, n)
			_, err := d.db.Exec(`INSERT INTO contacts (email, email_check_status) SELECT unnest($1::text[]), 'valid'`, pqArray(addresses[start:end]))
			require.NoError(d.t, err)
		}
	}
	require.NoError(d.t, d.queue.Enqueue(context.Background(), "ws-1", rows))
	_, err := d.db.Exec(`UPDATE email_queue SET created_at = $1::timestamptz + split_part(id, '-', 2)::int * interval '1 millisecond' WHERE id LIKE $2`,
		time.Now().Add(-age), prefix+"-%")
	require.NoError(d.t, err)
}

// markedWaiting is how many waiting emails carry the mark.
func (d *realDay) markedWaiting() int {
	d.t.Helper()
	var n int
	require.NoError(d.t, d.db.QueryRow(`SELECT COUNT(*) FROM email_queue WHERE unchecked_first`).Scan(&n))
	return n
}

// setUncheckedShare writes a domain's own share through the repository: nil is null.
func (d *realDay) setUncheckedShare(domainName string, pct *int) {
	d.t.Helper()
	_, _, _, err := d.domains.Patch(context.Background(), "ws-1", &domain.UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: domainName,
		UncheckedSharePct: domain.SettableUncheckedSharePct{Named: true, Pct: pct}, ByAPIKey: true},
		domain.DefaultCancelOnReleaseRule(), d.now(), "test")
	require.NoError(d.t, err)
}

// everyQuarterSends is true when each of the day's 96 quarters of an hour sent the domain's five.
func (d *realDay) everyQuarterSends(t *testing.T, want int) {
	t.Helper()
	perSlot := map[int]int{}
	for _, at := range d.sentTimes(func(string) bool { return true }) {
		perSlot[int(at.Sub(shareDayStart)/(15*time.Minute))]++
	}
	for i := 0; i < 96; i++ {
		require.Equal(t, want, perSlot[i], "the quarter of an hour %d", i)
	}
}

// 1,000 first emails to people without a good check are queued first, 600 to people with one behind them,
// and the domain's day is 480: 24 of the unchecked go in the 24 hours, one in a quarter of an hour at
// most, the checked ones are not held behind them and fill the rest, and no quarter of an hour is
// left empty.
func TestARealDay_UncheckedShare_TheCheckedDoNotWaitBehindTheUnchecked(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 1})
	d.queueFirst("u", "warm.example.com", "intg-1", 1000, false, false, "", 3*time.Hour)
	d.queueFirst("c", "warm.example.com", "intg-1", 600, true, false, "", 2*time.Hour)
	require.Equal(t, 1000, d.markedWaiting(), "the unchecked are marked when they are queued, the checked are not")

	d.runSteps(aDay)

	assert.Equal(t, 24, d.withPrefix("u"), "floor(5% of the day's 480) in the 24 hours, and not one more")
	assert.Equal(t, 456, d.withPrefix("c"), "the checked ones fill the rest of the day")
	assert.LessOrEqual(t, mostWithin(d.sentTimes(func(to string) bool { return strings.HasPrefix(to, "u.") }), 15*time.Minute), 1,
		"ceil(5% of the domain's 5) in a quarter of an hour")
	d.everyQuarterSends(t, 5)
}

// A restart in the middle of the day: the second process reads what the class sent from
// message_history and does not give it a second share.
func TestARealDay_UncheckedShare_ARestartInTheMiddleOfTheDay(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 1})
	d.queueFirst("u", "warm.example.com", "intg-1", 1000, false, false, "", 3*time.Hour)
	d.queueFirst("c", "warm.example.com", "intg-1", 600, true, false, "", 2*time.Hour)

	d.runSteps(aDay / 8)
	require.Equal(t, 12, d.withPrefix("u"), "one in a quarter of an hour for three hours")
	d.restart()
	d.runSteps(aDay - aDay/8)

	assert.Equal(t, 24, d.withPrefix("u"), "one share of the day across both processes")
	assert.Equal(t, 456, d.withPrefix("c"))
	d.everyQuarterSends(t, 5)
}

// Two integrations send from the one domain: its share is counted once.
func TestARealDay_UncheckedShare_TwoIntegrationsCountedOnce(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 2})
	d.queueFirst("a", "warm.example.com", "intg-1", 500, false, false, "", 5*time.Hour)
	d.queueFirst("b", "warm.example.com", "intg-2", 500, false, false, "", 4*time.Hour)
	d.queueFirst("c", "warm.example.com", "intg-1", 300, true, false, "", 3*time.Hour)
	d.queueFirst("e", "warm.example.com", "intg-2", 300, true, false, "", 2*time.Hour)

	d.runSteps(aDay)

	assert.Equal(t, 24, d.withPrefix("a")+d.withPrefix("b"), "one share of the day for the domain, not one for each integration")
	assert.Greater(t, d.withPrefix("a"), 0)
	assert.Greater(t, d.withPrefix("b"), 0, "both integrations send from the one class")
}

// A good check that comes in at noon frees the waiting emails of the person: the mark is turned off
// by the refresh and the email goes on as a checked one, no longer held by the share.
func TestARealDay_UncheckedShare_ACheckThatComesInAtNoonFreesItsEmail(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 1})
	d.queueFirst("u", "warm.example.com", "intg-1", 1000, false, false, "", 3*time.Hour)
	d.queueFirst("c", "warm.example.com", "intg-1", 600, true, false, "", 2*time.Hour)

	d.runSteps(aDay / 2)
	require.Equal(t, 24, d.withPrefix("u"), "the share is spent before noon")
	_, err := d.db.Exec(`INSERT INTO contacts (email, email_check_status) SELECT contact_email, 'valid' FROM email_queue WHERE id LIKE 'u-%'
		ON CONFLICT (email) DO UPDATE SET email_check_status = 'valid'`)
	require.NoError(t, err)
	d.runSteps(aDay / 2)

	assert.Equal(t, 0, d.markedWaiting(), "no mark is left on an email whose person has a good check")
	assert.Greater(t, d.withPrefix("u"), 24+150, "the emails whose check came in go on, ahead of the checked ones queued behind them")
	assert.Equal(t, 480, d.withPrefix("u")+d.withPrefix("c"), "the day is used")
	d.everyQuarterSends(t, 5)
}

// A delivery counts the same: somebody we delivered to is not a first email any more.
func TestARealDay_UncheckedShare_ADeliveryAtNoonFreesItsEmail(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 1})
	d.queueFirst("u", "warm.example.com", "intg-1", 1000, false, false, "", 3*time.Hour)
	d.queueFirst("c", "warm.example.com", "intg-1", 600, true, false, "", 2*time.Hour)

	d.runSteps(aDay / 2)
	_, err := d.db.Exec(`INSERT INTO message_history (id, contact_email, template_id, template_version, channel, message_data, channel_options, sent_at, delivered_at)
		SELECT 'earlier-' || id, contact_email, 'tpl', 1, 'email', '{}'::jsonb, '{"from_address":"news@warm.example.com","integration_id":"other"}'::jsonb, NOW() - interval '30 days', NOW() - interval '30 days'
		FROM email_queue WHERE id LIKE 'u-%'`)
	require.NoError(t, err)
	d.runSteps(aDay / 2)

	assert.Equal(t, 0, d.markedWaiting())
	assert.Greater(t, d.withPrefix("u"), 24+150)
}

// A domain whose warm-up is off is held to the share all the same: of its daily cap, with no
// window of its own to spread it over.
func TestARealDay_UncheckedShare_ADomainThatIsNotWarming(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 1, notWarming: true})
	d.queueFirst("u", "warm.example.com", "intg-1", 1000, false, false, "", 3*time.Hour)
	d.queueFirst("c", "warm.example.com", "intg-1", 600, true, false, "", 2*time.Hour)

	d.runSteps(aDay)

	assert.Equal(t, 24, d.withPrefix("u"), "floor(5% of the daily cap of 480)")
	assert.Equal(t, 456, d.withPrefix("c"))
}

// A domain with no record has no daily limit: its day is what it sent in the last 24 hours, and its share
// is a part of that.
func TestARealDay_UncheckedShare_ADomainWithNoDailyLimit(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 1, freeDomain: true})
	d.queueFirst("u", "free.example.com", "intg-1", 200, false, false, "", 3*time.Hour)
	d.queueFirst("c", "free.example.com", "intg-1", 500, true, false, "", 2*time.Hour)

	d.runSteps(aDay)

	unchecked, checked := d.withPrefix("u"), d.withPrefix("c")
	assert.Equal(t, 480, unchecked+checked, "the integration's own pace is the day's: 5 in a quarter of an hour")
	assert.GreaterOrEqual(t, unchecked, 20, "5% of what the domain sent, at least one")
	assert.LessOrEqual(t, unchecked, 24, "and never more than 5% of the day")
}

// The share of 0, 100 and null (the default 5%), and one of the domain's own.
func TestARealDay_UncheckedShare_TheDomainsOwnShare(t *testing.T) {
	pct := func(n int) *int { return &n }
	for _, tc := range []struct {
		name      string
		share     *int
		unchecked int
		checked   int
	}{
		{"null: the default 5%", nil, 24, 456},
		{"0: no first email to somebody without a good check at all", pct(0), 0, 480},
		{"100: no limit", pct(100), 480, 0},
		{"an own 20%", pct(20), 96, 384},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newShareDay(t, shareDayOptions{integrations: 1})
			d.setUncheckedShare("warm.example.com", pct(50))
			d.setUncheckedShare("warm.example.com", tc.share)
			d.queueFirst("u", "warm.example.com", "intg-1", 1000, false, false, "", 3*time.Hour)
			d.queueFirst("c", "warm.example.com", "intg-1", 600, true, false, "", 2*time.Hour)

			d.runSteps(aDay)

			assert.Equal(t, tc.unchecked, d.withPrefix("u"))
			assert.Equal(t, tc.checked, d.withPrefix("c"))
		})
	}
}

// The Welcome flow is not held: the workspace leaves its category out of the share, so its emails are not
// marked and the broadcast's unchecked ones do not use the share up on them.
func TestARealDay_UncheckedShare_AWelcomeFlowIsNotHeld(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 1})
	d.queueFirst("u", "warm.example.com", "intg-1", 1000, false, false, "", 4*time.Hour)
	d.queueFirst("w", "warm.example.com", "intg-1", 300, false, false, "Welcome", 3*time.Hour)
	d.queueFirst("c", "warm.example.com", "intg-1", 600, true, false, "", 2*time.Hour)
	require.Equal(t, 1000, d.markedWaiting(), "only the broadcast's unchecked emails are marked")

	d.runSteps(aDay)

	assert.Equal(t, 300, d.withPrefix("w"), "the Welcome flow's emails all go, unchecked as they are")
	assert.Equal(t, 24, d.withPrefix("u"), "the share is the broadcast's alone")
	assert.Equal(t, 156, d.withPrefix("c"))
}

// With the list of left-out categories emptied (an empty list stays empty), the Welcome flow is held with the
// rest: its emails and the broadcast's share the 24.
func TestARealDay_UncheckedShare_AnEmptyListLeavesNothingOut(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 1, skipCategories: []string{}})
	d.queueFirst("u", "warm.example.com", "intg-1", 1000, false, false, "", 4*time.Hour)
	d.queueFirst("w", "warm.example.com", "intg-1", 300, false, false, "Welcome", 3*time.Hour)
	d.queueFirst("c", "warm.example.com", "intg-1", 600, true, false, "", 2*time.Hour)
	require.Equal(t, 1300, d.markedWaiting())

	d.runSteps(aDay)

	assert.Equal(t, 24, d.withPrefix("u")+d.withPrefix("w"), "one class for both")
	assert.Equal(t, 456, d.withPrefix("c"))
}

// Together with Microsoft at 40%: the unchecked emails to Microsoft's people draw from both classes,
// and both must have room. 192 go to Microsoft in the day and 24 of the day are unchecked.
func TestARealDay_UncheckedShare_TogetherWithMicrosoftAt40(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 1, shares: microsoftShare40})
	d.queueFirst("u", "warm.example.com", "intg-1", 600, false, true, "", 4*time.Hour)
	d.queueFirst("m", "warm.example.com", "intg-1", 600, true, true, "", 3*time.Hour)
	d.queueFirst("o", "warm.example.com", "intg-1", 600, true, false, "", 2*time.Hour)

	d.runSteps(aDay)

	microsoft, others := d.counts()
	assert.Equal(t, 24, d.withPrefix("u"), "the unchecked share")
	assert.Equal(t, 192, microsoft, "floor(40% of 480) to Microsoft in the 24 hours, the unchecked ones among them")
	assert.Equal(t, 288, others, "the rest of the day goes to the others")
	assert.LessOrEqual(t, mostWithin(d.sentTimes(isMicrosoftAddress), 15*time.Minute), 2)
	d.everyQuarterSends(t, 5)
}

// Through the night pause: the class's window comes from the domain's open windows, as the provider's.
func TestARealDay_UncheckedShare_WithTheNightPause(t *testing.T) {
	d := newShareDay(t, shareDayOptions{integrations: 1, pause: true})
	d.queueFirst("u", "warm.example.com", "intg-1", 1000, false, false, "", 3*time.Hour)
	d.queueFirst("c", "warm.example.com", "intg-1", 600, true, false, "", 2*time.Hour)

	d.runSteps(aDay)

	assert.Equal(t, 24, d.withPrefix("u"))
	assert.Equal(t, 456, d.withPrefix("c"), "the day's 480 is reached through the pause")
}

func pqArray(values []string) interface{} { return pq.Array(values) }
