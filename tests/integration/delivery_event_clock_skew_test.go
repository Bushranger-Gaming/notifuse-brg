//go:build integration
// +build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	shortuuid "github.com/lithammer/shortuuid/v4"
	"github.com/stretchr/testify/require"
)

// TestDeliveryEventMatchesDespiteProviderClockSkew proves, on PostgreSQL and through the
// real route, that an event matched by address is not lost when the provider's clock puts
// it slightly before the send. Live on 10 Dec 2026 UniOne's delivered and bounced events
// came 0.07-0.67 s before the sent_at of their message (sent_at is stamped on our clock at
// the provider handoff), and the address match, which required sent_at <= event_time,
// left them unmatched. A send that lies after the event by more than the tolerance still
// does not match.
func TestDeliveryEventMatchesDespiteProviderClockSkew(t *testing.T) {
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

	const sender = "promo@sender.example"

	// sentAt creates a contact and one message to it from sender, sent at sentAt, and
	// returns the address.
	sent := func(t *testing.T, sentAt time.Time) string {
		t.Helper()
		email := fmt.Sprintf("player-%s@example.com", uuid.New().String()[:8])
		_, err := factory.CreateContact(workspace.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		messageID := strings.ReplaceAll(uuid.New().String(), "-", "")
		_, err = factory.CreateMessageHistory(workspace.ID,
			testutil.WithMessageID(messageID),
			testutil.WithMessageContact(email),
			testutil.WithMessageTemplate(shortuuid.New()),
			testutil.WithMessageSentAt(sentAt))
		require.NoError(t, err)
		_, err = db.ExecContext(bg,
			`UPDATE message_history SET channel_options = jsonb_build_object('from_address', $2::text) WHERE id = $1`,
			messageID, sender)
		require.NoError(t, err)
		return email
	}

	// ingest reports one delivered event for the address, with no message id (the address
	// match), from sender, at eventTime, and returns the answer's counts.
	ingest := func(t *testing.T, email string, eventTime time.Time) domain.DeliveryEventCounts {
		t.Helper()
		resp, err := client.Post("/api/messages.ingestDeliveryEvents", map[string]interface{}{
			"workspace_id": workspace.ID,
			"events": []map[string]interface{}{{
				"contact_email":     email,
				"sent_from":         sender,
				"event_time":        eventTime.UTC().Format(time.RFC3339Nano),
				"type":              string(domain.DeliveryEventDelivered),
				"provider":          "unione",
				"provider_event_id": uuid.New().String(),
			}},
		})
		require.NoError(t, err)
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, string(raw))
		var counts domain.DeliveryEventCounts
		require.NoError(t, json.Unmarshal(raw, &counts))
		return counts
	}

	t.Run("an event 0.7 s before the send still matches it", func(t *testing.T) {
		sentAt := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
		email := sent(t, sentAt)
		counts := ingest(t, email, sentAt.Add(-700*time.Millisecond))
		require.Equal(t, 1, counts.Matched, "a provider clock 0.7 s behind ours must not lose the event")
		require.Equal(t, 0, counts.Unmatched)
	})

	t.Run("a send well after the event does not match it", func(t *testing.T) {
		sentAt := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
		email := sent(t, sentAt)
		counts := ingest(t, email, sentAt.Add(-10*time.Minute))
		require.Equal(t, 0, counts.Matched, "an event ten minutes before the only send is not that send's")
		require.Equal(t, 1, counts.Unmatched)
	})
}
