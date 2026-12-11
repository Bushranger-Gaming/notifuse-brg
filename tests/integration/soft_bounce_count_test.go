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
// classifier's ruling, the same one the ingest ruled by, read at count time from the stored
// row through the one construction of the classifier input (event.BounceInput, the provider
// kind the row's source and integration_id resolve to). A sender-side rejection (a blocklist,
// a DMARC refusal) and a content rejection are not about the mailbox: they never count toward
// the threshold and never break the streak either — the count's "consecutive" stays "since
// the last successful delivery". A hard verdict never counts either: it is the hard path's
// business. Before the filter, the count took every stored bounce event, so rejections of
// the sender or of the mail could push a valid address over the threshold and suppress it.

// countFixture is one address on the env's list with a bounce history, and the count the
// repository answers for it.
type countFixture struct {
	e     *addressCheckEnv
	email string
}

// bounceFor records one stored bounce event of one message sent to the fixture's address.
// source, type, category and diagnostic are the event's own fields — the same four the
// classifier's input is built from, at ingest and at count time alike.
func (f countFixture) bounce(source, bounceType, category, diagnostic string, ago time.Duration) {
	f.bounceViaIntegration(source, "int1", bounceType, category, diagnostic, ago)
}

// bounceViaIntegration is bounceFor through a named integration: the built-in providers'
// webhook rows carry their integration's id, and the delivery-events sync carries the sync's
// not-integration (domain.WebhookIntegrationDeliveryEvents).
func (f countFixture) bounceViaIntegration(source, integrationID, bounceType, category, diagnostic string, ago time.Duration) {
	f.e.t.Helper()
	messageID := f.e.sentMessage(f.email, f.e.list.ID)
	_, err := f.e.db.Exec(`INSERT INTO inbound_webhook_events
		(id, type, source, integration_id, recipient_email, message_id, timestamp, raw_payload, bounce_type, bounce_category, bounce_diagnostic, created_at)
		VALUES ($1, 'bounce', $2, $3, $4, $5, $6, '{}', $7, $8, $9, $6)`,
		uuid.New().String(), source, integrationID, f.email, messageID, time.Now().UTC().Add(-ago), bounceType, category, diagnostic)
	require.NoError(f.e.t, err)
}

// ingestedBounce records one bounce as the delivery-events sync stores it: integration_id
// is the sync's not-integration, the source is the sync provider's own name and the
// category is that name too (the ingest's own typing), and the type is the ingest's
// hardbounce/softbounce — the SMTP kind's words, the kind the ingest applies.
func (f countFixture) ingestedBounce(provider, bounceType, reason string, ago time.Duration) {
	f.bounceViaIntegration(provider, domain.WebhookIntegrationDeliveryEvents, bounceType, provider, reason, ago)
}

// legacyBounceAt records one stored bounce event with no bounce fields at all, the shape a
// row stored before the bounce columns existed keeps.
var legacyBounceAt = func(f countFixture, ago time.Duration) {
	f.e.t.Helper()
	messageID := f.e.sentMessage(f.email, f.e.list.ID)
	_, err := f.e.db.Exec(`INSERT INTO inbound_webhook_events
		(id, type, source, integration_id, recipient_email, message_id, timestamp, raw_payload, created_at)
		VALUES ($1, 'bounce', 'ses', 'int1', $2, $3, $4, '{}', $4)`,
		uuid.New().String(), f.email, messageID, time.Now().UTC().Add(-ago))
	require.NoError(f.e.t, err)
}

// soft, contentReject and senderReject record one bounce of each dress the CRM sees.
var (
	softBounceAt = func(f countFixture, ago time.Duration) {
		f.bounce("ses", "Transient", "General", "421 temporary", ago)
	}
	contentRejectAt = func(f countFixture, ago time.Duration) {
		f.bounce("ses", "hardbounce", "gmail", "550 5.7.1 This message was blocked because its content is likely unsolicited mail", ago)
	}
	senderBlockRejectAt = func(f countFixture, ago time.Duration) {
		f.bounce("ses", "hardbounce", "smtp", "554 5.7.1 Service unavailable; client host [192.0.2.7] blocked using zen.spamhaus.example", ago)
	}
	senderAuthRejectAt = func(f countFixture, ago time.Duration) {
		f.bounce("ses", "hardbounce", "bird", "550 5.7.26 Unauthenticated email from domain example.com. This message does not pass our DMARC requirements", ago)
	}
	postmarkMessageContentAt = func(f countFixture, ago time.Duration) {
		// Postmark stores its Type in both bounce_type and bounce_category.
		f.bounce("postmark", "MessageContent", "MessageContent", "The message content was rejected", ago)
	}
	postmarkRuleBlockedAt = func(f countFixture, ago time.Duration) {
		f.bounce("postmark", "RuleBlocked", "RuleBlocked", "A local mail rule blocked the message", ago)
	}
	hardBounceAt = func(f countFixture, ago time.Duration) {
		f.bounce("ses", "Permanent", "General", "550 5.1.1 user unknown", ago)
	}
	// The delivery-events sync ingested these from ses: its own hardbounce/softbounce
	// typing, under the sync's not-integration — whose source is also the built-in SES
	// webhook's.
	ingestedHardBounceAt = func(f countFixture, ago time.Duration) {
		f.ingestedBounce("ses", "hardbounce", "550 5.1.1 user unknown", ago)
	}
	ingestedSoftBounceAt = func(f countFixture, ago time.Duration) {
		f.ingestedBounce("ses", "softbounce", "421 temporary", ago)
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

		assert.Equal(t, 2, f.count(t), "the rejections of the mail are not the address's: only the two soft bounces count")
	})

	t.Run("three sender-side rejections then two soft bounces do not suppress", func(t *testing.T) {
		f := newCountFixture(t, e, "sender")
		f.history(senderBlockRejectAt, senderAuthRejectAt, senderBlockRejectAt, softBounceAt, softBounceAt)

		assert.Equal(t, 2, f.count(t), "the rejections of the sender are not the address's: only the two soft bounces count")
	})

	// The message-level rejections a hand-kept SQL list of subtypes once missed: Postmark
	// stores its Type in both bounce fields, and MessageContent/RuleBlocked are the
	// classifier's SoftIgnore — the count must read that from the classifier, judged as
	// Postmark (the kind the row's source maps to), not from a list of SES subtypes.
	t.Run("Postmark message-level rejections then two soft bounces do not suppress", func(t *testing.T) {
		f := newCountFixture(t, e, "postmark")
		f.history(postmarkMessageContentAt, postmarkRuleBlockedAt, postmarkMessageContentAt, softBounceAt, softBounceAt)

		assert.Equal(t, 2, f.count(t), "the rejections of the mail are not the address's: only the two soft bounces count")
	})

	// A hard verdict is the hard path's business: it never counts toward the soft threshold,
	// whatever its reason says.
	t.Run("hard bounces then two soft bounces count only the soft ones", func(t *testing.T) {
		f := newCountFixture(t, e, "hard")
		f.history(hardBounceAt, hardBounceAt, hardBounceAt, softBounceAt, softBounceAt)

		assert.Equal(t, 2, f.count(t), "a hard verdict never counts toward the soft-bounce threshold")
	})

	// ses is both the built-in SES webhook's source and a delivery-events sync provider: an
	// ingested ses bounce is stored under the sync's not-integration with the ingest's
	// hardbounce typing, and must be judged as SMTP — the kind its ingest applies — or the
	// SES kind reads that typing as the webhook's Transient (a safe-default SoftCount) and a
	// dead address lands in the soft count.
	t.Run("an ingested ses hard bounce under the sync's integration does not count", func(t *testing.T) {
		f := newCountFixture(t, e, "ingestedhard")
		f.history(ingestedHardBounceAt, ingestedHardBounceAt, ingestedHardBounceAt, softBounceAt, softBounceAt)

		assert.Equal(t, 2, f.count(t), "the sync's hard bounces are judged as SMTP: a hard verdict never counts toward the soft-bounce threshold")
	})

	t.Run("an ingested ses soft bounce counts with the webhook's", func(t *testing.T) {
		f := newCountFixture(t, e, "ingestedsoft")
		f.history(ingestedSoftBounceAt, ingestedSoftBounceAt, softBounceAt, softBounceAt, softBounceAt)

		assert.GreaterOrEqual(t, f.count(t), rule.Count, "five suppressing soft bounces, however they arrived, escalate")
	})

	// A bounce stored before the bounce columns existed has neither type nor category nor
	// diagnostic. Its empty fields classify as SoftCount (the classifier's safe default) and
	// its empty reason as unknown — suppressing — so it counts: unknown -> suppressing ->
	// counts, exactly as it did when the count read only the reason.
	t.Run("a legacy row with no bounce fields counts", func(t *testing.T) {
		f := newCountFixture(t, e, "legacy")
		f.history(softBounceAt, legacyBounceAt, softBounceAt)

		assert.Equal(t, 3, f.count(t), "unknown -> suppressing -> counts")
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
