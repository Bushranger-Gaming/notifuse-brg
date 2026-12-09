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
	"github.com/Notifuse/notifuse/internal/migrations"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	shortuuid "github.com/lithammer/shortuuid/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDeliverabilityNeverResubscribes proves, on PostgreSQL and through the real HTTP routes,
// that a delivery outcome never erases what a contact asked for.
//
// Before 47 a hard bounce set contact_lists.status = 'bounced' on every row that was not
// already complained or bounced, so an 'unsubscribed' row became 'bounced' and lost its
// opt-out. The Deliverability page's re-enable then moved 'bounced' to 'active': one click
// subscribed someone who had opted out. A complaint also replaced an unsubscribed row. The
// same happened to a 'pending' row (a double opt-in never confirmed), which re-enable made
// active without the contact ever confirming.
//
// The rules now: a hard bounce turns an active or a pending row into bounced (a dead address
// stops being mailed) and never an unsubscribed one; a complaint turns an active, pending or
// bounced row into complained and leaves an unsubscribed row as it is; re-enable moves a
// bounced row back to the status it had before the bounce (active, or pending for a row that
// never confirmed) and refuses, as that list's result with a reason, a row whose prior status
// the contact's timeline does not show. The request names the lists (list_ids) and each list
// is judged on its own: the answer is 200 with a result per list. Bounces and complaints reach the statuses through every path:
// messages.ingestDeliveryEvents (which shares its code with the built-in provider webhooks:
// MarkEmailsAsBounced and the message_history trigger) and a direct message_history update
// (what the trigger sees from any writer).
func TestDeliverabilityNeverResubscribes(t *testing.T) {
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

	// member creates a contact with a row on a fresh list in the given status, and the
	// message that was sent to it for that list.
	type member struct{ email, listID, messageID string }
	newMember := func(t *testing.T, status domain.ContactListStatus) member {
		t.Helper()
		email := fmt.Sprintf("player-%s@example.com", uuid.New().String()[:8])
		_, err := factory.CreateContact(workspace.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		list, err := factory.CreateList(workspace.ID)
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID,
			testutil.WithContactListEmail(email),
			testutil.WithContactListListID(list.ID),
			testutil.WithContactListStatus(status))
		require.NoError(t, err)
		messageID := strings.ReplaceAll(uuid.New().String(), "-", "")
		_, err = factory.CreateMessageHistory(workspace.ID,
			testutil.WithMessageID(messageID),
			testutil.WithMessageContact(email),
			testutil.WithMessageTemplate(shortuuid.New()),
			testutil.WithMessageListID(list.ID))
		require.NoError(t, err)
		return member{email: email, listID: list.ID, messageID: messageID}
	}

	statusOf := func(t *testing.T, m member) domain.ContactListStatus {
		t.Helper()
		var status domain.ContactListStatus
		require.NoError(t, db.QueryRowContext(bg,
			`SELECT status FROM contact_lists WHERE email = $1 AND list_id = $2`, m.email, m.listID).Scan(&status))
		return status
	}

	// ingest reports one event for the member's message through the real route.
	ingest := func(t *testing.T, m member, eventType domain.DeliveryEventType) {
		t.Helper()
		resp, err := client.Post("/api/messages.ingestDeliveryEvents", map[string]interface{}{
			"workspace_id": workspace.ID,
			"events": []map[string]interface{}{{
				"message_id":        m.messageID,
				"contact_email":     m.email,
				"event_time":        time.Now().UTC().Format(time.RFC3339),
				"type":              string(eventType),
				"reason":            "550 5.1.1 mailbox not found",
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
		require.Equal(t, 1, counts.Matched, "the event must be matched to its message: %s", raw)
	}

	// reenableAnswer is what deliverability.reenable answers: one result per list asked for.
	type reenableResult struct {
		ListID  string `json:"list_id"`
		Outcome string `json:"outcome"`
		Status  string `json:"status"`
		Reason  string `json:"reason"`
	}
	type reenableAnswer struct {
		Success bool             `json:"success"`
		Error   string           `json:"error"`
		Results []reenableResult `json:"results"`
	}

	// reenableLists clicks the Deliverability page's button for some lists of one address.
	reenableLists := func(t *testing.T, email string, listIDs ...string) (int, reenableAnswer) {
		t.Helper()
		resp, err := client.Post("/api/deliverability.reenable", map[string]interface{}{
			"workspace_id": workspace.ID, "email": email, "list_ids": listIDs,
		})
		require.NoError(t, err)
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		var answer reenableAnswer
		require.NoError(t, json.Unmarshal(raw, &answer), string(raw))
		return resp.StatusCode, answer
	}

	// reenable re-enables the member's one list and returns that list's result: the call is
	// answered 200 whatever the list's outcome, and success says whether it went through.
	reenable := func(t *testing.T, m member) (int, reenableResult) {
		t.Helper()
		status, answer := reenableLists(t, m.email, m.listID)
		require.Len(t, answer.Results, 1, "one result for the one list asked for: %+v", answer)
		assert.Equal(t, answer.Results[0].Outcome == "reenabled", answer.Success, "success is true only when the list went through")
		assert.Equal(t, m.listID, answer.Results[0].ListID)
		return status, answer.Results[0]
	}

	// setRaw writes a status straight to the row, as the code before 47 did when a bounce
	// overwrote an opt-out. The timeline trigger records the change like any other.
	setRaw := func(t *testing.T, m member, status domain.ContactListStatus) {
		t.Helper()
		_, err := db.ExecContext(bg, `UPDATE contact_lists SET status = $3, updated_at = NOW() WHERE email = $1 AND list_id = $2`,
			m.email, m.listID, status)
		require.NoError(t, err)
	}

	// An update of the message row, which is all the built-in webhook path's
	// SetStatusesIfNotSet does before the trigger takes over.
	markMessage := func(t *testing.T, m member, column string) {
		t.Helper()
		_, err := db.ExecContext(bg, fmt.Sprintf(`UPDATE message_history SET %s = NOW() WHERE id = $1`, column), m.messageID)
		require.NoError(t, err)
	}

	t.Run("a hard bounce never overwrites an opt-out or a complaint", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			status domain.ContactListStatus
		}{
			{"unsubscribed", domain.ContactListStatusUnsubscribed},
			{"complained", domain.ContactListStatusComplained},
		} {
			t.Run(tc.name+" through the ingest route", func(t *testing.T) {
				m := newMember(t, tc.status)
				ingest(t, m, domain.DeliveryEventBounceHard)
				assert.Equal(t, tc.status, statusOf(t, m))
			})
			t.Run(tc.name+" through the message_history trigger", func(t *testing.T) {
				m := newMember(t, tc.status)
				markMessage(t, m, "bounced_at")
				assert.Equal(t, tc.status, statusOf(t, m))
			})
		}
	})

	// A dead address stops being mailed whether or not its double opt-in was confirmed, and the
	// re-enable gives the row back as it was: an active row active, a pending one pending (the
	// contact still has to confirm).
	t.Run("a hard bounce turns an active or a pending row into bounced, and re-enable gives it back as it was", func(t *testing.T) {
		for name, bounce := range map[string]func(*testing.T, member){
			"ingest route": func(t *testing.T, m member) { ingest(t, m, domain.DeliveryEventBounceHard) },
			"trigger":      func(t *testing.T, m member) { markMessage(t, m, "bounced_at") },
		} {
			for _, before := range []domain.ContactListStatus{domain.ContactListStatusActive, domain.ContactListStatusPending} {
				t.Run(string(before)+" through the "+name, func(t *testing.T) {
					m := newMember(t, before)
					bounce(t, m)
					require.Equal(t, domain.ContactListStatusBounced, statusOf(t, m))

					status, result := reenable(t, m)
					require.Equal(t, http.StatusOK, status, "%+v", result)
					assert.Equal(t, "reenabled", result.Outcome)
					assert.Equal(t, string(before), result.Status, "the status the list came back to")
					assert.Equal(t, before, statusOf(t, m))
				})
			}
		}
	})

	// Rows the old code already overwrote: the timeline holds the status each one left.
	t.Run("re-enable of a bounce the old code recorded over a pending row goes back to pending", func(t *testing.T) {
		m := newMember(t, domain.ContactListStatusPending)
		setRaw(t, m, domain.ContactListStatusBounced)

		status, result := reenable(t, m)
		require.Equal(t, http.StatusOK, status, "%+v", result)
		assert.Equal(t, "reenabled", result.Outcome)
		assert.Equal(t, "pending", result.Status)
		assert.Equal(t, domain.ContactListStatusPending, statusOf(t, m), "a double opt-in never confirmed is not made active")
	})

	t.Run("re-enable of a bounce the old code recorded over an unsubscribe is refused", func(t *testing.T) {
		m := newMember(t, domain.ContactListStatusUnsubscribed)
		setRaw(t, m, domain.ContactListStatusBounced)

		status, result := reenable(t, m)
		assert.Equal(t, http.StatusOK, status)
		assert.Equal(t, "refused", result.Outcome)
		assert.Contains(t, result.Reason, "unsubscribed")
		assert.Equal(t, domain.ContactListStatusBounced, statusOf(t, m), "the contact stays out of every audience")
	})

	t.Run("re-enable of a bounced row with no history is refused", func(t *testing.T) {
		m := newMember(t, domain.ContactListStatusActive)
		setRaw(t, m, domain.ContactListStatusBounced)
		_, err := db.ExecContext(bg, `DELETE FROM contact_timeline WHERE email = $1 AND entity_type = 'contact_list'`, m.email)
		require.NoError(t, err)

		status, result := reenable(t, m)
		assert.Equal(t, http.StatusOK, status)
		assert.Equal(t, "refused", result.Outcome)
		assert.NotEmpty(t, result.Reason)
		assert.Equal(t, domain.ContactListStatusBounced, statusOf(t, m))
	})

	// The newest entry about the membership has to be the bounce. If the history moved on after it
	// (an unsubscribe, a resubscribe) and the row is bounced again some other way, the old bounce's
	// "was active" no longer says what the row was before this one.
	t.Run("re-enable of a bounced row whose newest history is not its bounce is refused", func(t *testing.T) {
		m := newMember(t, domain.ContactListStatusActive)
		setRaw(t, m, domain.ContactListStatusBounced) // list.bounced, old: active
		_, err := db.ExecContext(bg, `
			INSERT INTO contact_timeline (email, operation, entity_type, kind, entity_id, changes, created_at)
			VALUES ($1, 'update', 'contact_list', 'list.unsubscribed', $2, '{"status": {"old": "active", "new": "unsubscribed"}}'::jsonb, NOW() + INTERVAL '1 second')`,
			m.email, m.listID)
		require.NoError(t, err)

		status, result := reenable(t, m)
		assert.Equal(t, http.StatusOK, status)
		assert.Equal(t, "refused", result.Outcome)
		assert.NotEmpty(t, result.Reason)
		assert.Equal(t, domain.ContactListStatusBounced, statusOf(t, m), "nothing says what the row was, so it is not activated")
	})

	t.Run("re-enable of a row created already bounced is refused", func(t *testing.T) {
		email := fmt.Sprintf("player-%s@example.com", uuid.New().String()[:8])
		_, err := factory.CreateContact(workspace.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		list, err := factory.CreateList(workspace.ID)
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID,
			testutil.WithContactListEmail(email),
			testutil.WithContactListListID(list.ID),
			testutil.WithContactListStatus(domain.ContactListStatusBounced))
		require.NoError(t, err)

		status, result := reenable(t, member{email: email, listID: list.ID})
		assert.Equal(t, http.StatusOK, status)
		assert.Equal(t, "refused", result.Outcome)
		assert.NotEmpty(t, result.Reason)
		assert.Equal(t, domain.ContactListStatusBounced, func() domain.ContactListStatus {
			var st domain.ContactListStatus
			require.NoError(t, db.QueryRowContext(bg, `SELECT status FROM contact_lists WHERE email = $1 AND list_id = $2`, email, list.ID).Scan(&st))
			return st
		}())
	})

	t.Run("re-enable never touches a row that is not bounced", func(t *testing.T) {
		for _, st := range []domain.ContactListStatus{
			domain.ContactListStatusUnsubscribed, domain.ContactListStatusPending, domain.ContactListStatusActive,
		} {
			m := newMember(t, st)
			status, result := reenable(t, m)
			assert.Equal(t, http.StatusOK, status, string(st))
			assert.Equal(t, "refused", result.Outcome, string(st))
			assert.Equal(t, string(st), result.Status, "a refused list reports the status it has")
			assert.Equal(t, st, statusOf(t, m))
		}
	})

	t.Run("a complaint turns active, pending and bounced rows into complained and leaves an unsubscribe alone", func(t *testing.T) {
		for _, tc := range []struct {
			from, to domain.ContactListStatus
		}{
			{domain.ContactListStatusActive, domain.ContactListStatusComplained},
			{domain.ContactListStatusPending, domain.ContactListStatusComplained},
			{domain.ContactListStatusBounced, domain.ContactListStatusComplained},
			{domain.ContactListStatusUnsubscribed, domain.ContactListStatusUnsubscribed},
		} {
			t.Run(string(tc.from)+" through the ingest route", func(t *testing.T) {
				m := newMember(t, tc.from)
				if tc.from == domain.ContactListStatusBounced {
					// a bounced row is created by the row it was before, not inserted bounced
					setRaw(t, m, domain.ContactListStatusActive)
					setRaw(t, m, domain.ContactListStatusBounced)
				}
				ingest(t, m, domain.DeliveryEventComplaint)
				assert.Equal(t, tc.to, statusOf(t, m))
			})
			t.Run(string(tc.from)+" through the message_history trigger", func(t *testing.T) {
				m := newMember(t, tc.from)
				markMessage(t, m, "complained_at")
				assert.Equal(t, tc.to, statusOf(t, m))
			})
		}
	})

	// The end-to-end pair: the contact opted out, the address then hard-bounces, and an
	// operator re-enables it. The opt-out must survive both.
	t.Run("ingest then re-enable never resubscribes an opted-out contact", func(t *testing.T) {
		m := newMember(t, domain.ContactListStatusUnsubscribed)

		ingest(t, m, domain.DeliveryEventBounceHard)
		require.Equal(t, domain.ContactListStatusUnsubscribed, statusOf(t, m), "the bounce keeps the opt-out")

		status, result := reenable(t, m)
		assert.Equal(t, http.StatusOK, status)
		assert.Equal(t, "refused", result.Outcome)
		assert.Equal(t, domain.ContactListStatusUnsubscribed, statusOf(t, m), "the re-enable cannot reach it")
	})

	// A double opt-in that was never confirmed: the bounce suppresses the address, and the
	// re-enable must not make it active
	t.Run("ingest then re-enable returns a double opt-in to pending, never to active", func(t *testing.T) {
		m := newMember(t, domain.ContactListStatusPending)

		ingest(t, m, domain.DeliveryEventBounceHard)
		require.Equal(t, domain.ContactListStatusBounced, statusOf(t, m), "the dead address is suppressed")

		status, result := reenable(t, m)
		require.Equal(t, http.StatusOK, status, "%+v", result)
		assert.Equal(t, "reenabled", result.Outcome)
		assert.Equal(t, "pending", result.Status)
		assert.Equal(t, domain.ContactListStatusPending, statusOf(t, m), "and the contact still has to confirm")
	})

	// One call for several lists of one address: each is judged on its own, so the lists a
	// bounce took from an opted-out contact are refused while the others come back as they were.
	t.Run("one call re-enables each list of an address as it was and refuses the rest", func(t *testing.T) {
		email := fmt.Sprintf("player-%s@example.com", uuid.New().String()[:8])
		_, err := factory.CreateContact(workspace.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		addList := func(status domain.ContactListStatus) string {
			list, err := factory.CreateList(workspace.ID)
			require.NoError(t, err)
			_, err = factory.CreateContactList(workspace.ID,
				testutil.WithContactListEmail(email),
				testutil.WithContactListListID(list.ID),
				testutil.WithContactListStatus(status))
			require.NoError(t, err)
			return list.ID
		}
		bounce := func(listID string) {
			_, err := db.ExecContext(bg, `UPDATE contact_lists SET status = 'bounced', updated_at = NOW() WHERE email = $1 AND list_id = $2`, email, listID)
			require.NoError(t, err)
		}
		active, pending, optedOut := addList(domain.ContactListStatusActive), addList(domain.ContactListStatusPending), addList(domain.ContactListStatusUnsubscribed)
		for _, listID := range []string{active, pending, optedOut} {
			bounce(listID)
		}

		status, answer := reenableLists(t, email, active, pending, optedOut, "no-such-list")

		require.Equal(t, http.StatusOK, status, "%+v", answer)
		assert.False(t, answer.Success, "not every list went through")
		require.Len(t, answer.Results, 4)
		assert.Equal(t, reenableResult{ListID: active, Outcome: "reenabled", Status: "active"}, answer.Results[0])
		assert.Equal(t, reenableResult{ListID: pending, Outcome: "reenabled", Status: "pending"}, answer.Results[1])
		assert.Equal(t, "refused", answer.Results[2].Outcome)
		assert.Contains(t, answer.Results[2].Reason, "unsubscribed")
		assert.Equal(t, "not_found", answer.Results[3].Outcome)
		var statuses []domain.ContactListStatus
		for _, listID := range []string{active, pending, optedOut} {
			var st domain.ContactListStatus
			require.NoError(t, db.QueryRowContext(bg, `SELECT status FROM contact_lists WHERE email = $1 AND list_id = $2`, email, listID).Scan(&st))
			statuses = append(statuses, st)
		}
		assert.Equal(t, []domain.ContactListStatus{domain.ContactListStatusActive, domain.ContactListStatusPending, domain.ContactListStatusBounced}, statuses)
	})
}

// TestV47GuardsTheStatusFunctionsOfAnOlderWorkspace runs the v47 migration on a workspace
// put back in the state of one that existed before 42: the status function with the old
// guards, and the pre-42 trigger function that fires after it. The old state bounces an
// unsubscribed row (the defect); the migration removes it through both functions, and
// leaves an active or a pending row bouncing, as a dead address has to.
func TestV47GuardsTheStatusFunctionsOfAnOlderWorkspace(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, func(cfg *config.Config) testutil.AppInterface {
		return app.NewApp(cfg)
	})
	defer suite.Cleanup()

	factory := suite.DataFactory
	bg := context.Background()
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	// The bodies as they stood before 47 (apply_message_status_to_contact_lists from v42,
	// update_contact_lists_on_status_change from v17).
	const oldApply = `CREATE OR REPLACE FUNCTION apply_message_status_to_contact_lists(
			p_email VARCHAR, p_list_id VARCHAR, p_complained_at TIMESTAMPTZ, p_bounced_at TIMESTAMPTZ)
		RETURNS VOID AS $$
		BEGIN
			IF p_list_id IS NULL THEN
				RETURN;
			END IF;
			IF p_complained_at IS NOT NULL THEN
				UPDATE contact_lists SET status = 'complained', updated_at = p_complained_at
				WHERE email = p_email AND list_id = p_list_id AND status != 'complained';
			END IF;
			IF p_bounced_at IS NOT NULL THEN
				UPDATE contact_lists SET status = 'bounced', updated_at = p_bounced_at
				WHERE email = p_email AND list_id = p_list_id AND status NOT IN ('complained', 'bounced');
			END IF;
		END;
		$$ LANGUAGE plpgsql;`
	const oldLegacy = `CREATE OR REPLACE FUNCTION update_contact_lists_on_status_change()
		RETURNS TRIGGER AS $$
		BEGIN
			IF NEW.complained_at IS NOT NULL AND OLD.complained_at IS NULL THEN
				IF NEW.list_id IS NOT NULL THEN
					UPDATE contact_lists SET status = 'complained', updated_at = NEW.complained_at
					WHERE email = NEW.contact_email AND list_id = NEW.list_id AND status != 'complained';
				END IF;
			END IF;
			IF NEW.bounced_at IS NOT NULL AND OLD.bounced_at IS NULL THEN
				IF NEW.list_id IS NOT NULL THEN
					UPDATE contact_lists SET status = 'bounced', updated_at = NEW.bounced_at
					WHERE email = NEW.contact_email AND list_id = NEW.list_id AND status NOT IN ('complained', 'bounced');
				END IF;
			END IF;
			RETURN NEW;
		END;
		$$ LANGUAGE plpgsql`
	for _, stmt := range []string{
		oldApply,
		oldLegacy,
		`DROP TRIGGER IF EXISTS message_history_status_trigger ON message_history`,
		`CREATE TRIGGER message_history_status_trigger AFTER UPDATE ON message_history
			FOR EACH ROW EXECUTE FUNCTION update_contact_lists_on_status_change()`,
	} {
		_, err := db.ExecContext(bg, stmt)
		require.NoError(t, err)
	}

	newRow := func(t *testing.T, status domain.ContactListStatus) (email, listID, messageID string) {
		t.Helper()
		email = fmt.Sprintf("player-%s@example.com", uuid.New().String()[:8])
		_, err := factory.CreateContact(workspace.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		list, err := factory.CreateList(workspace.ID)
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID, testutil.WithContactListEmail(email),
			testutil.WithContactListListID(list.ID), testutil.WithContactListStatus(status))
		require.NoError(t, err)
		messageID = strings.ReplaceAll(uuid.New().String(), "-", "")
		_, err = factory.CreateMessageHistory(workspace.ID, testutil.WithMessageID(messageID),
			testutil.WithMessageContact(email), testutil.WithMessageTemplate(shortuuid.New()),
			testutil.WithMessageListID(list.ID))
		require.NoError(t, err)
		return email, list.ID, messageID
	}
	statusAfter := func(t *testing.T, column string, from domain.ContactListStatus) domain.ContactListStatus {
		t.Helper()
		email, listID, messageID := newRow(t, from)
		_, err := db.ExecContext(bg, fmt.Sprintf(`UPDATE message_history SET %s = NOW() WHERE id = $1`, column), messageID)
		require.NoError(t, err)
		var got domain.ContactListStatus
		require.NoError(t, db.QueryRowContext(bg, `SELECT status FROM contact_lists WHERE email = $1 AND list_id = $2`, email, listID).Scan(&got))
		return got
	}

	// The defect, reproduced: the old guards bounce an unsubscribed row, and a complaint
	// replaces an unsubscribe.
	require.Equal(t, domain.ContactListStatusBounced, statusAfter(t, "bounced_at", domain.ContactListStatusUnsubscribed))
	require.Equal(t, domain.ContactListStatusBounced, statusAfter(t, "bounced_at", domain.ContactListStatusPending))
	require.Equal(t, domain.ContactListStatusComplained, statusAfter(t, "complained_at", domain.ContactListStatusUnsubscribed))

	migration, ok := migrations.GetRegisteredMigration(47.0)
	require.True(t, ok)
	require.NoError(t, migration.UpdateWorkspace(bg, &config.Config{}, &domain.Workspace{ID: workspace.ID}, db))

	assert.Equal(t, domain.ContactListStatusUnsubscribed, statusAfter(t, "bounced_at", domain.ContactListStatusUnsubscribed), "an unsubscribe survives a bounce")
	assert.Equal(t, domain.ContactListStatusBounced, statusAfter(t, "bounced_at", domain.ContactListStatusPending), "a pending row is bounced: the address is dead")
	assert.Equal(t, domain.ContactListStatusBounced, statusAfter(t, "bounced_at", domain.ContactListStatusActive), "an active row still bounces")
	assert.Equal(t, domain.ContactListStatusUnsubscribed, statusAfter(t, "complained_at", domain.ContactListStatusUnsubscribed), "an unsubscribe survives a complaint")
	assert.Equal(t, domain.ContactListStatusComplained, statusAfter(t, "complained_at", domain.ContactListStatusPending), "a complaint still replaces a pending row")

	// Running it again changes nothing.
	require.NoError(t, migration.UpdateWorkspace(bg, &config.Config{}, &domain.Workspace{ID: workspace.ID}, db))
	assert.Equal(t, domain.ContactListStatusUnsubscribed, statusAfter(t, "bounced_at", domain.ContactListStatusUnsubscribed))

	// A workspace without the pre-42 function gets none from the migration.
	_, err = db.ExecContext(bg, `DROP TRIGGER message_history_status_trigger ON message_history`)
	require.NoError(t, err)
	_, err = db.ExecContext(bg, `DROP FUNCTION update_contact_lists_on_status_change()`)
	require.NoError(t, err)
	require.NoError(t, migration.UpdateWorkspace(bg, &config.Config{}, &domain.Workspace{ID: workspace.ID}, db))
	var n int
	require.NoError(t, db.QueryRowContext(bg, `SELECT COUNT(*) FROM pg_proc WHERE proname = 'update_contact_lists_on_status_change'`).Scan(&n))
	assert.Zero(t, n, "the migration does not create the pre-42 function where it never existed")
}
