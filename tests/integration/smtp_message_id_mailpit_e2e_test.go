package integration

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
)

// msgIDHeaderRegex matches a well-formed RFC 5322 Message-ID value: angle brackets
// around a dot-atom local part and a domain.
var msgIDHeaderRegex = regexp.MustCompile(`^<[!#$%&'*+\-/=?^_` + "`" + `{|}~0-9A-Za-z.]+@[0-9A-Za-z.-]+>$`)

// headerValue extracts one header's value from a raw RFC 5322 message, unfolding
// any folded continuation lines (a long Message-ID or List-Unsubscribe arrives
// wrapped onto following lines).
func headerValue(t *testing.T, raw, header string) string {
	t.Helper()
	match := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(header) + `:[ \t]*([^\r\n]*(?:\r?\n[ \t]+[^\r\n]*)*)`).FindStringSubmatch(raw)
	require.NotEmptyf(t, match, "the delivered message must carry the %s header:\n%s", header, raw)
	return strings.TrimSpace(regexp.MustCompile(`\r?\n[ \t]+`).ReplaceAllString(match[1], ""))
}

// assertMessageIDRoundTrip checks the core promise of the SMTP Message-ID change
// against a message Mailpit really received: the delivered Message-ID header is the
// one Notifuse itself chose (well-formed, local part = the message_history id,
// domain = the From address's domain), and message_history.smtp_message_id holds the
// same value bracket-free — so a Postal bounce webhook that reports the Message-ID
// header matches the exact Notifuse send.
func assertMessageIDRoundTrip(t *testing.T, app testutil.AppInterface, workspaceID string, email *testutil.MailpitMessage) {
	t.Helper()

	raw, err := testutil.GetMailpitMessageRaw(t, email.ID)
	require.NoError(t, err)

	// The delivered Message-ID header, as the receiving MTA saw it.
	rawMessageID := headerValue(t, raw, "Message-ID")
	assert.Regexp(t, msgIDHeaderRegex, rawMessageID,
		"the Message-ID must be a well-formed RFC 5322 msg-id with angle brackets and @domain")

	// X-Message-ID carries the message_history id Notifuse generated for this send;
	// the From header's domain is the msg-id's domain.
	notifuseID := headerValue(t, raw, "X-Message-ID")
	fromHeader := headerValue(t, raw, "From")
	at := strings.LastIndex(fromHeader, "@")
	require.GreaterOrEqual(t, at, 0, "the From header must carry a domain: %s", fromHeader)
	fromDomain := fromHeader[at+1:]
	fromDomain = strings.TrimSuffix(fromDomain, ">")

	assert.Equal(t, "<"+notifuseID+"@"+fromDomain+">", rawMessageID,
		"the Message-ID must be <message_history id>@<from domain>")

	// The stored smtp_message_id is the same value, bracket-free.
	message := fetchMessageByID(t, app, workspaceID, notifuseID)
	require.NotNil(t, message.SMTPMessageID,
		"the SMTP send must record smtp_message_id on the message_history row")
	assert.Equal(t, notifuseID+"@"+fromDomain, *message.SMTPMessageID)
	assert.Equal(t, strings.Trim(rawMessageID, "<>"), *message.SMTPMessageID,
		"smtp_message_id must equal the delivered Message-ID without angle brackets")
}

// TestSMTPMessageIDMailpitE2E sends real mail through the SMTP provider into
// Mailpit on both paths that record message_history — a queued marketing broadcast
// and a direct transactional send — and checks each delivered Message-ID header
// against message_history.smtp_message_id.
func TestSMTPMessageIDMailpitE2E(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer func() { suite.Cleanup() }()

	client := suite.APIClient
	factory := suite.DataFactory

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))

	_, err = factory.SetupWorkspaceWithSMTPProvider(workspace.ID,
		testutil.WithIntegrationEmailProvider(domain.EmailProvider{
			Kind: domain.EmailProviderKindSMTP,
			Senders: []domain.EmailSender{
				domain.NewEmailSender("noreply@notifuse.test", "Message-ID E2E"),
			},
			SMTP: &domain.SMTPSettings{
				Host:   "localhost",
				Port:   1025,
				UseTLS: false,
			},
			RateLimitPerMinute: 2000,
		}))
	require.NoError(t, err)

	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)

	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()
	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(workerCtx))
	time.Sleep(100 * time.Millisecond)

	list, err := factory.CreateList(workspace.ID, testutil.WithListName("Message-ID E2E List"))
	require.NoError(t, err)

	mjmlSource := `<mjml><mj-body><mj-section><mj-column>
		<mj-text>Message-ID e2e</mj-text>
	</mj-column></mj-section></mj-body></mjml>`

	t.Run("queued marketing broadcast", func(t *testing.T) {
		require.NoError(t, testutil.ClearMailpitMessages(t))

		recipient := fmt.Sprintf("mid-broadcast-%s@example.com", uuid.New().String()[:8])
		contact, err := factory.CreateContact(workspace.ID, testutil.WithContactEmail(recipient))
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID,
			testutil.WithContactListEmail(contact.Email),
			testutil.WithContactListListID(list.ID),
			testutil.WithContactListStatus(domain.ContactListStatusActive))
		require.NoError(t, err)

		template, err := factory.CreateTemplate(workspace.ID,
			testutil.WithTemplateName("Message-ID E2E Broadcast"),
			testutil.WithTemplateSubject(fmt.Sprintf("Message-ID broadcast %s", uuid.New().String()[:8])),
			testutil.WithCodeModeTemplate(mjmlSource))
		require.NoError(t, err)

		broadcast, err := factory.CreateBroadcast(workspace.ID,
			testutil.WithBroadcastName("Message-ID E2E Broadcast"),
			testutil.WithBroadcastTemplateID(template.ID),
			testutil.WithBroadcastAudience(domain.AudienceSettings{
				List:                list.ID,
				ExcludeUnsubscribed: true,
			}))
		require.NoError(t, err)

		scheduleResp, err := client.ScheduleBroadcast(map[string]interface{}{
			"workspace_id": workspace.ID,
			"id":           broadcast.ID,
			"send_now":     true,
		})
		require.NoError(t, err)
		scheduleResp.Body.Close()

		_, err = testutil.WaitForBroadcastStatusWithExecution(t, client, broadcast.ID,
			[]string{"processed", "completed", "sent"}, 60*time.Second)
		require.NoError(t, err)

		email, err := testutil.WaitForMailpitMessageByRecipient(t, recipient, 30*time.Second)
		require.NoError(t, err, "the broadcast email must arrive in Mailpit")

		assertMessageIDRoundTrip(t, suite.ServerManager.GetApp(), workspace.ID, email)
	})

	t.Run("transactional send", func(t *testing.T) {
		require.NoError(t, testutil.ClearMailpitMessages(t))

		template, err := factory.CreateTemplate(workspace.ID,
			testutil.WithTemplateName("Message-ID E2E Transactional"),
			testutil.WithTemplateSubject(fmt.Sprintf("Message-ID transactional %s", uuid.New().String()[:8])),
			testutil.WithCodeModeTemplate(mjmlSource))
		require.NoError(t, err)

		notification, err := factory.CreateTransactionalNotification(workspace.ID,
			testutil.WithTransactionalNotificationID("message-id-e2e"),
			testutil.WithTransactionalNotificationChannels(domain.ChannelTemplates{
				domain.TransactionalChannelEmail: domain.ChannelTemplate{
					TemplateID: template.ID,
					Settings:   map[string]interface{}{},
				},
			}))
		require.NoError(t, err)

		recipient := fmt.Sprintf("mid-transactional-%s@example.com", uuid.New().String()[:8])
		resp, err := client.SendTransactionalNotification(map[string]interface{}{
			"id": notification.ID,
			"contact": map[string]interface{}{
				"email": recipient,
			},
			"channels": []string{"email"},
		})
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, 200, resp.StatusCode)

		email, err := testutil.WaitForMailpitMessageByRecipient(t, recipient, 15*time.Second)
		require.NoError(t, err, "the transactional email must arrive in Mailpit")

		assertMessageIDRoundTrip(t, suite.ServerManager.GetApp(), workspace.ID, email)
	})
}
