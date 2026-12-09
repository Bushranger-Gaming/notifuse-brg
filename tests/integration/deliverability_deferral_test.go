//go:build integration
// +build integration

package integration

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/migrations"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	shortuuid "github.com/lithammer/shortuuid/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDeliverabilityThrottlingDeferral proves, on PostgreSQL and through the real
// HTTP routes, that a throttling deferral the sync job reports as a bounce_soft
// does not read as a soft bounce on the Deliverability page — the live defect of
// 9 December 2026, 1,562 soft bounces nearly all Gmail 421.
//
// A deferral (Gmail's 421 rate refusals, a relay's throttling) says the sender
// went too fast, not that anything is wrong with the address, so the ingest
// stores it as a deferred event: it is matched, stored and replayed like any
// other, but the page counts bounce events only, and it is not one. The
// migration v49 part replays the pre-fix history: a row the old ingest stored as
// a soft bounce with the same reason is reclassified by the migration the same
// way, and the day's count drops with it.
func TestDeliverabilityThrottlingDeferral(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, func(cfg *config.Config) testutil.AppInterface {
		return app.NewApp(cfg)
	})
	defer suite.Cleanup()

	client := suite.APIClient
	factory := suite.DataFactory
	bg := context.Background()

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)

	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	now := time.Now().UTC()
	today := now.Format("2006-01-02")

	// sentToday creates a contact and a message sent today, the day the page reads.
	sentToday := func(t *testing.T) (email, messageID string) {
		t.Helper()
		email = fmt.Sprintf("player-%s@example.com", uuid.New().String()[:8])
		_, err := factory.CreateContact(workspace.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		messageID = stringsNewID()
		_, err = factory.CreateMessageHistory(workspace.ID,
			testutil.WithMessageID(messageID),
			testutil.WithMessageContact(email),
			testutil.WithMessageTemplate(shortuuid.New()),
			testutil.WithMessageSentAt(now))
		require.NoError(t, err)
		return email, messageID
	}

	// ingest reports one bounce_soft for a message through the real route.
	ingest := func(t *testing.T, email, messageID, reason string) {
		t.Helper()
		var counts domain.DeliveryEventCounts
		err := client.PostJSON("/api/messages.ingestDeliveryEvents", map[string]interface{}{
			"workspace_id": workspace.ID,
			"events": []map[string]interface{}{{
				"message_id":        messageID,
				"contact_email":     email,
				"event_time":        now.Format(time.RFC3339),
				"type":              "bounce_soft",
				"reason":            reason,
				"provider":          "unione",
				"provider_event_id": uuid.New().String(),
			}},
		}, &counts)
		require.NoError(t, err)
		require.Equal(t, 1, counts.Matched, "the event must be matched to its message")
	}

	// softBouncesOfTheDay reads the page's own answer for today.
	dayOf := func(t *testing.T) domain.DeliverabilityDay {
		t.Helper()
		var answer struct {
			Days []domain.DeliverabilityDay `json:"days"`
		}
		err := client.GetJSON("/api/deliverability.dailyStats", &answer,
			map[string]string{"workspace_id": workspace.ID, "from": today, "to": today})
		require.NoError(t, err)
		require.Len(t, answer.Days, 1, "one day with its sends: %+v", answer.Days)
		return answer.Days[0]
	}
	softBouncesOfTheDay := func(t *testing.T) int {
		t.Helper()
		return dayOf(t).BounceSoft
	}
	// bounceReasonsOfTheDay reads the reasons card's own answer, with or without
	// the deferrals a caller may opt into.
	bounceReasonsOfTheDay := func(t *testing.T, includeDeferred bool) []domain.BounceReasonCount {
		t.Helper()
		query := map[string]string{"workspace_id": workspace.ID, "from": today, "to": today}
		if includeDeferred {
			query["include_deferred"] = "true"
		}
		var answer struct {
			Reasons []domain.BounceReasonCount `json:"reasons"`
		}
		require.NoError(t, client.GetJSON("/api/deliverability.topBounceReasons", &answer, query))
		return answer.Reasons
	}

	const gmail421 = "421 4.7.0 Our system has detected an unusual rate of unsolicited mail originating from your IP address. To protect our users, please try again later"

	t.Run("a throttling deferral ingested now never reads as a soft bounce", func(t *testing.T) {
		email, messageID := sentToday(t)
		ingest(t, email, messageID, gmail421)

		var storedType string
		require.NoError(t, db.QueryRowContext(bg,
			`SELECT type FROM inbound_webhook_events WHERE message_id = $1 AND recipient_email = $2`,
			messageID, email).Scan(&storedType))
		assert.Equal(t, "deferred", storedType, "the deferral is stored, as its own type")
		assert.Zero(t, softBouncesOfTheDay(t), "the day's soft-bounce column stays empty")

		// Shown, not hidden: the day carries the deferrals in their own column, and
		// the reasons answer names them only when it is asked to.
		assert.Equal(t, 1, dayOf(t).Deferred, "the day's deferred column counts it")
		for _, r := range bounceReasonsOfTheDay(t, false) {
			assert.NotContains(t, r.Reason, "421", "without include_deferred the deferral is no bounce reason: %+v", r)
		}
		assert.Contains(t, bounceReasonsOfTheDay(t, true), domain.BounceReasonCount{Reason: gmail421, Count: 1},
			"with include_deferred the deferral's reason is there, with its count")
	})

	t.Run("a recipient-side soft bounce still counts", func(t *testing.T) {
		email, messageID := sentToday(t)
		ingest(t, email, messageID, "4.2.2 mailbox full")

		assert.Equal(t, 1, softBouncesOfTheDay(t))
	})

	// The history the pre-fix ingest wrote, replayed against the migration: a row
	// stored a bounce with the deferral's reason becomes deferred, and the day's
	// count drops with it; the recipient-side soft bounce beside it stays counted.
	t.Run("migration v49 reclassifies the deferrals the old ingest stored", func(t *testing.T) {
		legacyEmail, legacyMessageID := sentToday(t)
		_, err := db.ExecContext(bg, `
			INSERT INTO inbound_webhook_events
				(id, type, source, integration_id, recipient_email, message_id, timestamp,
				 raw_payload, bounce_type, bounce_category, bounce_diagnostic, created_at)
			VALUES ($1, 'bounce', 'unione', 'delivery-events', $2, $3, $4, '{}',
				'softbounce', 'unione', $5, $4)`,
			uuid.New().String(), legacyEmail, legacyMessageID, now, gmail421)
		require.NoError(t, err)

		require.Equal(t, 2, softBouncesOfTheDay(t), "the legacy row counts until the migration runs")

		require.NoError(t, (&migrations.V49Migration{}).UpdateWorkspace(bg, &config.Config{},
			&domain.Workspace{ID: workspace.ID}, db))

		var storedType string
		require.NoError(t, db.QueryRowContext(bg,
			`SELECT type FROM inbound_webhook_events WHERE message_id = $1`, legacyMessageID).Scan(&storedType))
		assert.Equal(t, "deferred", storedType)
		assert.Equal(t, 1, softBouncesOfTheDay(t), "only the mailbox-full soft bounce remains")

		var answer struct {
			Reasons []domain.BounceReasonCount `json:"reasons"`
		}
		err = client.GetJSON("/api/deliverability.topBounceReasons", &answer,
			map[string]string{"workspace_id": workspace.ID, "from": today, "to": today})
		require.NoError(t, err)
		for _, r := range answer.Reasons {
			assert.NotContains(t, r.Reason, "421", "the deferral's reason is no longer among the bounce reasons: %+v", answer.Reasons)
		}
	})
}

// stringsNewID is the message id shape the ingest matches: a uuid without dashes.
func stringsNewID() string {
	return strings.ReplaceAll(uuid.New().String(), "-", "")
}
