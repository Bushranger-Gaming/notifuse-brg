//go:build integration

package integration

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type suppressionRow struct {
	Cause     string
	Source    string
	FirstSeen time.Time
	LastSeen  time.Time
}

func (e *addressCheckEnv) suppression(email string) (suppressionRow, bool) {
	e.t.Helper()
	var row suppressionRow
	err := e.db.QueryRow(`SELECT cause, source, first_seen, last_seen FROM email_suppressions WHERE email = $1`, email).
		Scan(&row.Cause, &row.Source, &row.FirstSeen, &row.LastSeen)
	if err == sql.ErrNoRows {
		return row, false
	}
	require.NoError(e.t, err)
	return row, true
}

func (e *addressCheckEnv) suppress(status string, source string, seenAt *time.Time, emails ...string) {
	e.t.Helper()
	body := map[string]interface{}{"emails": emails, "status": status}
	if source != "" {
		body["source"] = source
	}
	if seenAt != nil {
		body["seen_at"] = seenAt.UTC().Format(time.RFC3339)
	}
	code, resp := e.call("/api/contactLists.suppress", body)
	require.Equal(e.t, http.StatusOK, code, "%v", resp)
}

// contactLists.suppress is the one guarded write every automated suppression goes through, and
// it now also remembers the address in email_suppressions: for an address with no contact, a
// complaint outranking a bounce, first_seen keeping the earliest date.
func TestEmailSuppression_SuppressRemembersTheAddress(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })

	t.Run("an address with no contact and no list row is remembered", func(t *testing.T) {
		ghost := e.addr("ghost", "example.com")
		require.False(t, e.contactExists(ghost))

		e.suppress("bounced", "bounce_sync", nil, ghost)

		row, ok := e.suppression(ghost)
		require.True(t, ok, "the suppression outlives, and needs no, contact")
		assert.Equal(t, "bounced", row.Cause)
		assert.Equal(t, "bounce_sync", row.Source)
		assert.False(t, row.FirstSeen.IsZero())
	})

	t.Run("the address is stored lower-cased and an uppercase request finds it", func(t *testing.T) {
		upper := "MiXeD-" + e.tag + "@Example.COM"

		e.suppress("bounced", "", nil, upper)

		_, ok := e.suppression("mixed-" + e.tag + "@example.com")
		assert.True(t, ok)
	})

	t.Run("a complaint outranks a bounce, and a later bounce never weakens it", func(t *testing.T) {
		target := e.addr("rank", "example.com")
		e.suppress("bounced", "bounce_sync", nil, target)
		e.suppress("complained", "complaint_feed", nil, target)

		row, _ := e.suppression(target)
		assert.Equal(t, "complained", row.Cause)
		assert.Equal(t, "complaint_feed", row.Source, "the stronger cause brings the source that reported it")

		e.suppress("bounced", "bounce_sync", nil, target)
		row, _ = e.suppression(target)
		assert.Equal(t, "complained", row.Cause)
		assert.Equal(t, "complaint_feed", row.Source)
	})

	t.Run("first_seen keeps the earliest date and last_seen the latest", func(t *testing.T) {
		target := e.addr("dates", "example.com")
		mid := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second)
		earlier := mid.Add(-24 * time.Hour)
		later := mid.Add(24 * time.Hour)

		e.suppress("bounced", "", &mid, target)
		e.suppress("bounced", "", &later, target)
		row, _ := e.suppression(target)
		assert.True(t, mid.Equal(row.FirstSeen), "a later report does not move first_seen: %v", row.FirstSeen)
		assert.True(t, later.Equal(row.LastSeen), "last_seen follows the latest report: %v", row.LastSeen)

		e.suppress("bounced", "", &earlier, target)
		row, _ = e.suppression(target)
		assert.True(t, earlier.Equal(row.FirstSeen), "a backfill of an older date moves first_seen earlier")
		assert.True(t, later.Equal(row.LastSeen), "and never moves last_seen back")
	})

	t.Run("an unsubscribe is a list matter and remembers nothing", func(t *testing.T) {
		target := e.addr("optout", "example.com")

		e.suppress("unsubscribed", "", nil, target)

		_, ok := e.suppression(target)
		assert.False(t, ok)
	})

	t.Run("a deleted contact stays blocked: the next import of the address is rejected", func(t *testing.T) {
		target := e.addr("returns", "example.com")
		code, _ := e.importRows(nil, map[string]interface{}{"email": target})
		require.Equal(t, http.StatusOK, code)
		require.True(t, e.contactExists(target))

		e.suppress("bounced", "bounce_sync", nil, target)
		code, _ = e.call("/api/contacts.delete", map[string]interface{}{"email": target})
		require.Equal(t, http.StatusOK, code)
		require.False(t, e.contactExists(target))
		_, remembered := e.suppression(target)
		require.True(t, remembered, "deleting the contact does not delete the memory")

		code, body := e.importRows(nil, map[string]interface{}{"email": target})

		require.Equal(t, http.StatusOK, code, "%v", body)
		assert.Equal(t, "suppressed_bounced", rejectedRows(t, body)[1]["reason_code"])
		assert.False(t, e.contactExists(target))
	})

	t.Run("the list statuses are still written by the same guarded statement", func(t *testing.T) {
		target := e.addr("listed", "example.com")
		_, err := e.factory.CreateContact(e.ws.ID, testutil.WithContactEmail(target))
		require.NoError(t, err)
		_, err = e.factory.CreateContactList(e.ws.ID, testutil.WithContactListEmail(target),
			testutil.WithContactListListID(e.list.ID), testutil.WithContactListStatus(domain.ContactListStatusActive))
		require.NoError(t, err)

		e.suppress("bounced", "", nil, target)

		listStatus, _ := e.listStatus(target)
		assert.Equal(t, "bounced", listStatus)
		_, ok := e.suppression(target)
		assert.True(t, ok)
	})
}

// emailSuppressions.lift deletes the row and writes an audit row that can be queried, and a
// timeline entry when a contact has the address.
func TestEmailSuppression_Lift(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })

	t.Run("lifting deletes the suppression and audits who, why and what it was", func(t *testing.T) {
		target := e.addr("lifted", "example.com")
		_, err := e.factory.CreateContact(e.ws.ID, testutil.WithContactEmail(target))
		require.NoError(t, err)
		e.suppress("bounced", "bounce_sync", nil, target)
		_, err = e.db.Exec(`UPDATE contacts SET email_check_status = 'invalid', email_check_reason = 'suppressed_bounced',
			email_check_source = 'import_rules', email_check_at = NOW() WHERE email = $1`, target)
		require.NoError(t, err)

		code, body := e.call("/api/emailSuppressions.lift", map[string]interface{}{"email": " " + target + " ", "reason": "Player fixed their mailbox"})

		require.Equal(t, http.StatusOK, code, "%v", body)
		assert.Equal(t, true, body["success"])
		lift := body["lift"].(map[string]interface{})
		assert.Equal(t, "bounced", lift["prior_cause"])
		assert.Equal(t, "bounce_sync", lift["prior_source"])
		assert.Equal(t, "Player fixed their mailbox", lift["reason"])

		_, stillThere := e.suppression(target)
		assert.False(t, stillThere, "the row is deleted")

		// The audit is a table, so it is queryable.
		var priorCause, priorSource, reason, liftedBy string
		var liftedAt time.Time
		require.NoError(t, e.db.QueryRow(
			`SELECT prior_cause, prior_source, reason, lifted_by, lifted_at FROM email_suppression_lifts WHERE email = $1`, target).
			Scan(&priorCause, &priorSource, &reason, &liftedBy, &liftedAt))
		assert.Equal(t, "bounced", priorCause)
		assert.Equal(t, "bounce_sync", priorSource)
		assert.Equal(t, "Player fixed their mailbox", reason)
		assert.NotEmpty(t, liftedBy, "the operator is named")
		assert.WithinDuration(t, time.Now(), liftedAt, time.Minute)

		// The contact's own history records it too.
		var entries int
		require.NoError(t, e.db.QueryRow(
			`SELECT COUNT(*) FROM contact_timeline WHERE email = $1 AND kind = 'email_suppression.lifted' AND entity_id = $2`,
			target, lift["id"]).Scan(&entries))
		assert.Equal(t, 1, entries)

		// And a contact the check had called invalid only for that reason is no longer called so.
		check := e.storedCheck(target)
		assert.Equal(t, "unchecked", check.Status)
		assert.False(t, check.Reason.Valid)

		// The address can be imported again.
		code, body = e.importRows(nil, map[string]interface{}{"email": target})
		require.Equal(t, http.StatusOK, code, "%v", body)
		assert.Empty(t, body["rejected"])
	})

	t.Run("an address with no contact is lifted and audited without a timeline entry", func(t *testing.T) {
		ghost := e.addr("ghost-lift", "example.com")
		e.suppress("complained", "complaint_feed", nil, ghost)

		code, body := e.call("/api/emailSuppressions.lift", map[string]interface{}{"email": ghost, "reason": "Wrongly reported"})

		require.Equal(t, http.StatusOK, code, "%v", body)
		var audits, entries int
		require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM email_suppression_lifts WHERE email = $1 AND prior_cause = 'complained'`, ghost).Scan(&audits))
		require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM contact_timeline WHERE email = $1`, ghost).Scan(&entries))
		assert.Equal(t, 1, audits)
		assert.Equal(t, 0, entries)
	})

	t.Run("lifting twice is a 404 the second time and audits once", func(t *testing.T) {
		target := e.addr("twice", "example.com")
		e.suppress("bounced", "", nil, target)

		code, _ := e.call("/api/emailSuppressions.lift", map[string]interface{}{"email": target, "reason": "first"})
		require.Equal(t, http.StatusOK, code)
		code, _ = e.call("/api/emailSuppressions.lift", map[string]interface{}{"email": target, "reason": "second"})

		assert.Equal(t, http.StatusNotFound, code)
		var audits int
		require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM email_suppression_lifts WHERE email = $1`, target).Scan(&audits))
		assert.Equal(t, 1, audits)
	})

	t.Run("a lift without a reason is refused and lifts nothing", func(t *testing.T) {
		target := e.addr("noreason", "example.com")
		e.suppress("bounced", "", nil, target)

		code, _ := e.call("/api/emailSuppressions.lift", map[string]interface{}{"email": target})

		assert.Equal(t, http.StatusBadRequest, code)
		_, still := e.suppression(target)
		assert.True(t, still)
	})
}

// A queued email to a suppressed address is not sent. The row was queued while the player was
// mailable; the suppression lands afterwards (and, for the second recipient, the contact was
// deleted and created again by a path that does not run the import check), and the worker's
// one primary-key lookup right before the provider call keeps the mail from going out.
func TestEmailSuppression_QueuedSendToASuppressedAddressIsNotSent(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	ctx := context.Background()

	_, err := e.factory.SetupWorkspaceWithSMTPProvider(e.ws.ID,
		testutil.WithIntegrationEmailProvider(domain.EmailProvider{
			Kind:    domain.EmailProviderKindSMTP,
			Senders: []domain.EmailSender{domain.NewEmailSender("noreply@notifuse.test", "Suppression Test")},
			SMTP:    &domain.SMTPSettings{Host: "localhost", Port: 1025, UseTLS: false},

			RateLimitPerMinute: 2000,
		}))
	require.NoError(t, err)

	addresses := []string{e.addr("mailed", "example.com"), e.addr("suppressed-late", "example.com"), e.addr("recreated", "example.com")}
	for _, email := range addresses {
		_, err := e.factory.CreateContact(e.ws.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		_, err = e.factory.CreateContactList(e.ws.ID, testutil.WithContactListEmail(email),
			testutil.WithContactListListID(e.list.ID), testutil.WithContactListStatus(domain.ContactListStatusActive))
		require.NoError(t, err)
	}

	// The third address bounced long ago and its contact was deleted; a path that bypasses the
	// import check (here the repository, as a sync that predates the check would) created it again.
	e.suppress("bounced", "bounce_sync", nil, addresses[2])
	code, _ := e.call("/api/contacts.delete", map[string]interface{}{"email": addresses[2]})
	require.Equal(t, http.StatusOK, code)
	_, err = e.factory.CreateContact(e.ws.ID, testutil.WithContactEmail(addresses[2]))
	require.NoError(t, err)
	_, err = e.factory.CreateContactList(e.ws.ID, testutil.WithContactListEmail(addresses[2]),
		testutil.WithContactListListID(e.list.ID), testutil.WithContactListStatus(domain.ContactListStatusActive))
	require.NoError(t, err)
	// People whose mailboxes were checked: the first emails to people without a good check are a share of the
	// sender domain's day, and this test sends several from one domain.
	require.NoError(t, e.factory.GiveContactsGoodChecks(e.ws.ID))

	subject := fmt.Sprintf("Suppression %s", e.tag)
	template, err := e.factory.CreateTemplate(e.ws.ID, testutil.WithTemplateName("Suppression Template"), testutil.WithTemplateSubject(subject))
	require.NoError(t, err)
	broadcast, err := e.factory.CreateBroadcast(e.ws.ID,
		testutil.WithBroadcastName("Suppression Broadcast"),
		testutil.WithBroadcastAudience(domain.AudienceSettings{List: e.list.ID, ExcludeUnsubscribed: true}))
	require.NoError(t, err)
	broadcast.TestSettings.Variations[0].TemplateID = template.ID
	updateResp, err := e.client.UpdateBroadcast(map[string]interface{}{
		"workspace_id":  e.ws.ID,
		"id":            broadcast.ID,
		"name":          broadcast.Name,
		"audience":      broadcast.Audience,
		"schedule":      broadcast.Schedule,
		"test_settings": broadcast.TestSettings,
	})
	require.NoError(t, err)
	updateResp.Body.Close()
	scheduleResp, err := e.client.ScheduleBroadcast(map[string]interface{}{"workspace_id": e.ws.ID, "id": broadcast.ID, "send_now": true})
	require.NoError(t, err)
	defer scheduleResp.Body.Close()
	require.Equal(t, http.StatusOK, scheduleResp.StatusCode)

	// Queue with the workers off, so the suppression below lands between queueing and sending.
	appInstance := e.suite.ServerManager.GetApp()
	queueRepo := appInstance.GetEmailQueueRepository()
	require.Eventually(t, func() bool {
		execResp, err := e.client.ExecutePendingTasks(10)
		if err == nil {
			execResp.Body.Close()
		}
		counts, err := queueRepo.GetSourceCounts(ctx, e.ws.ID, domain.EmailQueueSourceBroadcast, broadcast.ID)
		return err == nil && counts.Pending == 3
	}, 30*time.Second, time.Second, "all three recipients should be queued before the worker runs")

	// The second recipient hard-bounces somewhere else after its mail was queued.
	e.suppress("bounced", "bounce_sync", nil, addresses[1])
	var queuedForThem int
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM email_queue WHERE contact_email = $1`, addresses[1]).Scan(&queuedForThem))
	require.Equal(t, 1, queuedForThem, "the mail to the bounced address is already in the queue: this is the window the check closes")

	require.NoError(t, e.suite.ServerManager.StartBackgroundWorkers(context.Background()))
	require.NoError(t, testutil.WaitForQueueEmpty(t, queueRepo, e.ws.ID, 60*time.Second), "the queue should settle")

	// Only the recipient with no suppression is mailed.
	require.NoError(t, testutil.WaitForMailpitMessages(t, subject, 1, 30*time.Second))
	recipients, err := testutil.GetAllMailpitRecipients(t, subject)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{addresses[0]: true}, recipients, "neither suppressed address is mailed")

	// The skipped rows say why, like any other blocked send.
	messageHistoryRepo := appInstance.GetMessageHistoryRepository()
	messages, _, err := messageHistoryRepo.ListMessages(ctx, e.ws.ID, e.ws.Settings.SecretKey,
		domain.MessageListParams{BroadcastID: broadcast.ID, Limit: 100})
	require.NoError(t, err)
	skipped := map[string]string{}
	for _, m := range messages {
		if m.FailedAt != nil && m.StatusInfo != nil {
			skipped[m.ContactEmail] = *m.StatusInfo
		}
	}
	for _, suppressed := range addresses[1:] {
		reason, ok := skipped[suppressed]
		assert.True(t, ok, "%s has a not-sent row", suppressed)
		assert.Contains(t, reason, "skipped: address suppressed (bounced)")
	}
	assert.NotContains(t, skipped, addresses[0])

	// The list tells them apart from what a provider refused, and from what went out.
	yes, no := true, false
	listed := func(params domain.MessageListParams) []string {
		params.BroadcastID, params.Limit = broadcast.ID, 100
		found, _, err := messageHistoryRepo.ListMessages(ctx, e.ws.ID, e.ws.Settings.SecretKey, params)
		require.NoError(t, err)
		emails := make([]string, 0, len(found))
		for _, m := range found {
			emails = append(emails, m.ContactEmail)
		}
		return emails
	}
	assert.ElementsMatch(t, addresses[1:], listed(domain.MessageListParams{IsSkipped: &yes}))
	assert.ElementsMatch(t, addresses[:1], listed(domain.MessageListParams{IsSkipped: &no}))
	assert.Empty(t, listed(domain.MessageListParams{IsRefused: &yes}))
	assert.ElementsMatch(t, addresses, listed(domain.MessageListParams{IsRefused: &no}))
}
