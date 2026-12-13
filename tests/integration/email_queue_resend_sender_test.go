//go:build integration
// +build integration

package integration

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A message sent again goes out from wherever its row sits in the queue now, which is not always
// where the attempt before went from: an operator requeues the failed rows onto another integration
// and gives them a From address that integration owns. The history row is then the send that went
// out, in everything it says: dated at the send (as it always was) and attributed to its sender.
// Left attributed to the first attempt's sender, a sender domain's day, the warm-up and a bounce
// were charged to a domain that sent nothing.
func TestEmailQueueResendFromAnotherIntegrationIsAttributedToItsSender(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()
	factory := suite.DataFactory
	app := suite.ServerManager.GetApp()
	ctx := context.Background()

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))
	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	const (
		alphaFrom = "news@alpha-sender.test"
		betaFrom  = "news@beta-sender.test"
	)
	// "Alpha" is a relay that refuses the login; "Beta" is Mailpit
	relay := startRefusingSMTP(t)
	alpha, err := factory.CreateIntegration(workspace.ID,
		testutil.WithIntegrationName("Alpha relay"),
		testutil.WithIntegrationEmailProvider(domain.EmailProvider{
			Kind:               domain.EmailProviderKindSMTP,
			Senders:            []domain.EmailSender{domain.NewEmailSender(alphaFrom, "Alpha")},
			SMTP:               &domain.SMTPSettings{Host: "127.0.0.1", Port: relay.Port(), Username: "user", Password: "wrong"},
			RateLimitPerMinute: 6000,
		}))
	require.NoError(t, err)
	beta, err := factory.CreateIntegration(workspace.ID,
		testutil.WithIntegrationName("Beta mailpit"),
		testutil.WithIntegrationEmailProvider(domain.EmailProvider{
			Kind:               domain.EmailProviderKindSMTP,
			Senders:            []domain.EmailSender{domain.NewEmailSender(betaFrom, "Beta")},
			SMTP:               &domain.SMTPSettings{Host: testutil.TestSMTPHost(), Port: testutil.TestSMTPPort()},
			RateLimitPerMinute: 6000,
		}))
	require.NoError(t, err)

	queueRepo := app.GetEmailQueueRepository()
	historyRepo := app.GetMessageHistoryRepository()
	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()
	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(workerCtx))

	sourceID := "sender-" + testutil.GenerateRandomString(6)
	subject := "Sent again from another sender " + testutil.GenerateRandomString(8)
	recipient := strings.ToLower("resend-"+testutil.GenerateRandomString(8)) + "@example.com"
	entry := testutil.CreateTestEmailQueueEntry(alpha.ID, recipient, sourceID, domain.EmailQueueSourceBroadcast)
	entry.Payload.Subject = subject
	entry.Payload.FromAddress = alphaFrom
	entry.Payload.FromName = "Alpha"
	entry.MaxAttempts = 1
	require.NoError(t, queueRepo.Enqueue(ctx, workspace.ID, []*domain.EmailQueueEntry{entry}))

	// 1. The first attempt, through Alpha, is refused: its history row says failed, from Alpha
	testutil.WaitForCondition(t, func() bool {
		return readHistoryState(t, db, entry.MessageID).FailedAt != nil
	}, 30*time.Second, "the first attempt to be refused by Alpha")
	assert.Equal(t, alphaFrom, historyFromAddress(t, db, entry.MessageID))
	assert.Equal(t, "Alpha", historyFromName(t, db, entry.MessageID), "the first attempt records the name it was sent with")

	// It failed three days ago
	longAgo := time.Now().UTC().Add(-72 * time.Hour)
	_, err = db.Exec(`UPDATE message_history SET sent_at = $2, failed_at = $2 WHERE id = $1`, entry.MessageID, longAgo)
	require.NoError(t, err)

	// 2. The row is requeued onto Beta, with the From Beta owns (what an operator's requeue does)
	resentAt := time.Now().UTC()
	_, err = db.Exec(`
		UPDATE email_queue
		SET status = 'pending', attempts = 0, next_retry_at = NULL, processed_at = NULL, last_error = NULL,
		    integration_id = $2, provider_kind = 'smtp',
		    payload = jsonb_set(jsonb_set(payload, '{from_address}', to_jsonb($3::text)), '{from_name}', to_jsonb($4::text))
		WHERE id = $1`, entry.ID, beta.ID, betaFrom, "Beta")
	require.NoError(t, err)

	testutil.WaitForCondition(t, func() bool { return mailpitHas(subject, recipient) },
		30*time.Second, "the requeued row to reach Mailpit through Beta")
	var sent historyState
	testutil.WaitForCondition(t, func() bool {
		sent = readHistoryState(t, db, entry.MessageID)
		return sent.Found && sent.FailedAt == nil
	}, 20*time.Second, "the history row to stop saying failed")

	// 3. The history row is the send that went out: dated at it, and from Beta
	assert.True(t, sent.SentAt.After(resentAt.Add(-time.Second)), "dated at the re-send")
	assert.Equal(t, betaFrom, historyFromAddress(t, db, entry.MessageID),
		"attributed to the sender the message went out from, not the attempt that failed")
	assert.Equal(t, "Beta", historyFromName(t, db, entry.MessageID),
		"and under the name it went out with, not the name of the attempt that failed")

	// 4. What reads the sender sees Beta: a sender domain's day, and a delivery event matched by time and sender
	senderDomains := repository.NewSenderDomainRepository(app.GetWorkspaceRepository())
	times, err := senderDomains.SendTimesSince(ctx, workspace.ID, []string{"alpha-sender.test", "beta-sender.test"}, time.Now().UTC().Add(-24*time.Hour))
	require.NoError(t, err)
	assert.Zero(t, sendsOf(times["alpha-sender.test"]), "the domain that sent nothing is not charged the send")
	assert.Equal(t, 1, sendsOf(times["beta-sender.test"]), "the domain it went out from is")

	matches, err := historyRepo.FindRecentMessagesSentToBatch(ctx, workspace.ID, []domain.MessageWindowLookup{
		{Email: recipient, NotAfter: time.Now().UTC().Add(time.Minute), SentFrom: betaFrom},
		{Email: recipient, NotAfter: time.Now().UTC().Add(time.Minute), SentFrom: alphaFrom},
	}, 2*time.Hour, 5)
	require.NoError(t, err)
	require.Len(t, matches, 2)
	require.Len(t, matches[0], 1, "a delivery event from Beta's domain finds the message")
	assert.Equal(t, entry.MessageID, matches[0][0].ID)
	assert.Empty(t, matches[1], "and one from Alpha's does not")

	// 5. A first send through Beta is attributed to Beta, as it always was
	firstSubject := "First send " + testutil.GenerateRandomString(8)
	first := testutil.CreateTestEmailQueueEntry(beta.ID, strings.ToLower("first-"+testutil.GenerateRandomString(8))+"@example.com", sourceID, domain.EmailQueueSourceBroadcast)
	first.Payload.Subject = firstSubject
	first.Payload.FromAddress = betaFrom
	first.Payload.FromName = "Beta"
	require.NoError(t, queueRepo.Enqueue(ctx, workspace.ID, []*domain.EmailQueueEntry{first}))
	testutil.WaitForCondition(t, func() bool { return mailpitHas(firstSubject, first.ContactEmail) },
		30*time.Second, "the first send to reach Mailpit")
	testutil.WaitForCondition(t, func() bool { return readHistoryState(t, db, first.MessageID).Found }, 20*time.Second, "its history row")
	assert.Equal(t, betaFrom, historyFromAddress(t, db, first.MessageID))
	assert.Equal(t, "Beta", historyFromName(t, db, first.MessageID), "a first send records its name as well")
	times, err = senderDomains.SendTimesSince(ctx, workspace.ID, []string{"alpha-sender.test", "beta-sender.test"}, time.Now().UTC().Add(-24*time.Hour))
	require.NoError(t, err)
	assert.Zero(t, sendsOf(times["alpha-sender.test"]))
	assert.Equal(t, 2, sendsOf(times["beta-sender.test"]), "the re-sent message and the first send, each once")
}

// historyFromAddress is the From address a message's history row records.
func historyFromAddress(t *testing.T, db *sql.DB, messageID string) string {
	t.Helper()
	return historyChannelOptionsOf(t, db, messageID).FromAddress
}

// historyFromName is the From name a message's history row records, "" when it records none.
func historyFromName(t *testing.T, db *sql.DB, messageID string) string {
	t.Helper()
	if name := historyChannelOptionsOf(t, db, messageID).FromName; name != nil {
		return *name
	}
	return ""
}

func historyChannelOptionsOf(t *testing.T, db *sql.DB, messageID string) domain.ChannelOptions {
	t.Helper()
	var raw []byte
	require.NoError(t, db.QueryRow(`SELECT channel_options FROM message_history WHERE id = $1`, messageID).Scan(&raw))
	var options domain.ChannelOptions
	require.NoError(t, json.Unmarshal(raw, &options))
	return options
}

// The history row's own rule, below the worker: a send written over a row that records a failed
// attempt takes the sender of the write (the From address, its name, the reply-to, and the
// Message-ID a stop-on-reply row carries), as it takes its date; any other write leaves the sender
// where the first write put it. This is the path of a Mailgun automation email, whose stop-on-reply
// row is written before the provider is called, and of every write when no mark is wired.
func TestMessageHistoryUpsertTakesTheSenderOfTheSendThatWentOut(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()
	factory := suite.DataFactory
	ctx := context.Background()

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))
	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)
	repo := suite.ServerManager.GetApp().GetMessageHistoryRepository()

	alpha := domain.ChannelOptions{FromAddress: "news@alpha-sender.test", ReplyTo: "reply@alpha-sender.test"}
	beta := domain.ChannelOptions{FromAddress: "news@beta-sender.test", ReplyTo: "reply@beta-sender.test"}
	alphaMessageID, betaMessageID := "<alpha@alpha-sender.test>", "<beta@beta-sender.test>"

	write := func(id string, at time.Time, options domain.ChannelOptions, smtpMessageID, failure string) {
		automation := "automation-1"
		message := &domain.MessageHistory{
			ID: id, ContactEmail: "upsert-sender@example.com", AutomationID: &automation, TemplateID: "tpl-sender", TemplateVersion: 1, Channel: "email",
			ChannelOptions: &options, SentAt: at, CreatedAt: at, UpdatedAt: at,
		}
		if smtpMessageID != "" {
			message.SMTPMessageID = &smtpMessageID
		}
		if failure != "" {
			message.FailedAt = &at
			message.StatusInfo = &failure
		}
		require.NoError(t, repo.Upsert(ctx, workspace.ID, testutil.TestSecretKey, message))
	}
	readOptions := func(id string) domain.ChannelOptions {
		var raw []byte
		require.NoError(t, db.QueryRow(`SELECT channel_options FROM message_history WHERE id = $1`, id).Scan(&raw))
		var options domain.ChannelOptions
		require.NoError(t, json.Unmarshal(raw, &options))
		return options
	}

	longAgo := time.Now().UTC().Add(-72 * time.Hour).Truncate(time.Millisecond)
	now := time.Now().UTC().Truncate(time.Millisecond)

	t.Run("a send over a failed row is from the sender it went out from, with its Message-ID", func(t *testing.T) {
		id := "sender-" + testutil.GenerateRandomString(8)
		write(id, longAgo, alpha, alphaMessageID, "535 refused")
		write(id, now, beta, betaMessageID, "")

		got := readOptions(id)
		assert.Equal(t, beta.FromAddress, got.FromAddress, "the From of the send that went out")
		assert.Equal(t, beta.ReplyTo, got.ReplyTo)
		assert.WithinDuration(t, now, readHistoryState(t, db, id).SentAt, time.Millisecond)

		// The reply to the re-sent email is matched by the Message-ID it carries
		found, err := repo.GetBySMTPMessageID(ctx, workspace.ID, betaMessageID)
		require.NoError(t, err)
		require.NotNil(t, found)
		assert.Equal(t, id, found.ID)
		gone, err := repo.GetBySMTPMessageID(ctx, workspace.ID, alphaMessageID)
		require.NoError(t, err)
		assert.Nil(t, gone, "the Message-ID of the attempt that failed is not the row's any more")
	})

	t.Run("a write that is not a send over a failed row leaves the sender alone", func(t *testing.T) {
		id := "sender-" + testutil.GenerateRandomString(8)
		write(id, longAgo, alpha, "", "535 refused")
		write(id, now, beta, "", "421 try later")
		assert.Equal(t, alpha.FromAddress, readOptions(id).FromAddress, "a failure follows the attempt it records")
	})

	t.Run("a second write of a send that was not failed leaves the sender alone", func(t *testing.T) {
		id := "sender-" + testutil.GenerateRandomString(8)
		write(id, longAgo, alpha, "", "")
		write(id, now, beta, "", "")
		assert.Equal(t, alpha.FromAddress, readOptions(id).FromAddress)
		assert.WithinDuration(t, longAgo, readHistoryState(t, db, id).SentAt, time.Millisecond)
	})

	t.Run("a first send is written as it always was", func(t *testing.T) {
		id := "sender-" + testutil.GenerateRandomString(8)
		write(id, now, beta, betaMessageID, "")
		got := readOptions(id)
		assert.Equal(t, beta.FromAddress, got.FromAddress)
		assert.Equal(t, beta.ReplyTo, got.ReplyTo)
	})
}
