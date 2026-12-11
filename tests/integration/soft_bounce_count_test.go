//go:build integration

package integration

import (
	"context"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The consecutive-soft-bounce count counts only bounces that suppress the address — the
// classifier's ruling on the stored reason (domain.BounceCountsTowardSuppression), not the
// raw number of bounce events. A sender-side rejection (a blocklist, a DMARC refusal) and a
// content rejection are not about the mailbox: they never count toward the threshold and
// never break the streak either — the count's "consecutive" stays "since the last successful
// delivery". Before the filter, the count took every stored bounce event, so rejections of
// the sender or of the mail could push a valid address over the threshold and suppress it.

// countFixture is one address on the env's list with a bounce history, and the count the
// repository answers for it.
type countFixture struct {
	e     *addressCheckEnv
	email string
}

// bounceFor records one stored bounce event of one message sent to the fixture's address.
// type, category and diagnostic are the event's own fields — the same three the classifier
// reads at ingest and the count reads from the stored row.
func (f countFixture) bounce(bounceType, category, diagnostic string, ago time.Duration) {
	f.e.t.Helper()
	messageID := f.e.sentMessage(f.email, f.e.list.ID)
	_, err := f.e.db.Exec(`INSERT INTO inbound_webhook_events
		(id, type, source, integration_id, recipient_email, message_id, timestamp, raw_payload, bounce_type, bounce_category, bounce_diagnostic, created_at)
		VALUES ($1, 'bounce', 'ses', 'int1', $2, $3, $4, '{}', $5, $6, $7, $4)`,
		uuid.New().String(), f.email, messageID, time.Now().UTC().Add(-ago), bounceType, category, diagnostic)
	require.NoError(f.e.t, err)
}

// soft, contentReject and senderReject record one bounce of each dress the CRM sees.
var (
	softBounceAt = func(f countFixture, ago time.Duration) {
		f.bounce("Transient", "General", "421 temporary", ago)
	}
	contentRejectAt = func(f countFixture, ago time.Duration) {
		f.bounce("hardbounce", "gmail", "550 5.7.1 This message was blocked because its content is likely unsolicited mail", ago)
	}
	senderBlockRejectAt = func(f countFixture, ago time.Duration) {
		f.bounce("hardbounce", "smtp", "554 5.7.1 Service unavailable; client host [192.0.2.7] blocked using zen.spamhaus.example", ago)
	}
	senderAuthRejectAt = func(f countFixture, ago time.Duration) {
		f.bounce("hardbounce", "bird", "550 5.7.26 Unauthenticated email from domain example.com. This message does not pass our DMARC requirements", ago)
	}
)

// history runs the recordings in order, one hour apart, oldest first.
func (f countFixture) history(recordings ...func(countFixture, time.Duration)) {
	f.e.t.Helper()
	for i, record := range recordings {
		record(f, time.Duration(len(recordings)-i)*time.Hour)
	}
}

// count asks the count with the workspace's soft-bounce window and compares it with the
// rule's threshold the service escalates on: count >= threshold is what suppresses.
func (f countFixture) count(t *testing.T) int {
	t.Helper()
	events := repository.NewInboundWebhookEventRepository(f.e.factory.WorkspaceRepository())
	rule := (&domain.WorkspaceSettings{}).EffectiveSendingRules().SoftBounceRule
	got, err := events.CountConsecutiveSoftBounces(context.Background(), f.e.ws.ID, []string{f.email}, rule.WindowDays)
	require.NoError(t, err)
	t.Logf("count %d against threshold %d over %d days", got[f.email], rule.Count, rule.WindowDays)
	return got[f.email]
}

// newCountFixture makes an address with a contact and list membership, like newMessage, but
// no message yet — each bounce names its own.
func newCountFixture(t *testing.T, e *addressCheckEnv, local string) countFixture {
	t.Helper()
	email := e.addr(local, "example.com")
	_, err := e.factory.CreateContact(e.ws.ID, testutil.WithContactEmail(email))
	require.NoError(t, err)
	_, err = e.factory.CreateContactList(e.ws.ID,
		testutil.WithContactListEmail(email),
		testutil.WithContactListListID(e.list.ID),
		testutil.WithContactListStatus("active"),
	)
	require.NoError(t, err)
	return countFixture{e: e, email: email}
}

func TestSoftBounceCount_CountsSuppressingBouncesOnly(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	rule := (&domain.WorkspaceSettings{}).EffectiveSendingRules().SoftBounceRule
	require.Equal(t, 5, rule.Count, "the default rule this suite judges")

	t.Run("three content rejections then two soft bounces do not suppress", func(t *testing.T) {
		f := newCountFixture(t, e, "content")
		f.history(contentRejectAt, contentRejectAt, contentRejectAt, softBounceAt, softBounceAt)

		assert.Less(t, f.count(t), rule.Count, "the rejections of the mail are not the address's")
	})

	t.Run("three sender-side rejections then two soft bounces do not suppress", func(t *testing.T) {
		f := newCountFixture(t, e, "sender")
		f.history(senderBlockRejectAt, senderAuthRejectAt, senderBlockRejectAt, softBounceAt, softBounceAt)

		assert.Less(t, f.count(t), rule.Count, "the rejections of the sender are not the address's")
	})

	t.Run("five genuine soft bounces still suppress", func(t *testing.T) {
		f := newCountFixture(t, e, "genuine")
		f.history(softBounceAt, softBounceAt, softBounceAt, softBounceAt, softBounceAt)

		assert.GreaterOrEqual(t, f.count(t), rule.Count, "unchanged: five countable soft bounces escalate")
	})

	// The chosen streak rule: a non-suppressing rejection neither counts nor breaks the
	// streak — the count's "consecutive" is "since the last successful delivery", and only
	// a delivery resets it. Four soft bounces, a content rejection in their middle, a fifth
	// soft bounce: the streak runs through the rejection and the threshold is met.
	t.Run("a content rejection in the middle neither counts nor breaks the streak", func(t *testing.T) {
		f := newCountFixture(t, e, "streak")
		f.history(softBounceAt, softBounceAt, softBounceAt, softBounceAt, contentRejectAt, softBounceAt)

		assert.GreaterOrEqual(t, f.count(t), rule.Count, "the streak runs through the rejection: five suppressing bounces")
	})
}
