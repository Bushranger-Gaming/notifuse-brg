//go:build integration
// +build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDoubleOptInSendsFromTheSenderTheTemplateNames sends the double opt-in email of a list the
// way a visitor triggers it (the public /subscribe route) from a workspace that has split its
// senders over two integrations. The confirmation template names a sender of the second
// integration; the email has to go out from that address. Before, the marketing integration looked
// the sender up on itself, did not find it, and sent from its own default address instead.
func TestDoubleOptInSendsFromTheSenderTheTemplateNames(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()

	factory := suite.DataFactory
	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))

	// The marketing integration, and one split off for a sending domain of its own
	marketing, err := factory.SetupWorkspaceWithSMTPProvider(workspace.ID)
	require.NoError(t, err)
	brandSender := domain.NewEmailSender("brand@notifuse.test", "Brand")
	brandSender.ID = "sender-brand"
	brand, err := factory.CreateMailpitSMTPIntegration(workspace.ID,
		testutil.WithIntegrationName("Brand domain"),
		testutil.WithIntegrationEmailProvider(domain.EmailProvider{
			Kind:               domain.EmailProviderKindSMTP,
			Senders:            []domain.EmailSender{brandSender},
			SMTP:               &domain.SMTPSettings{Host: "localhost", Port: 1025},
			RateLimitPerMinute: 60,
		}))
	require.NoError(t, err)
	require.NotEqual(t, marketing.ID, brand.ID)
	require.NoError(t, factory.SetWorkspaceCustomEndpointURL(workspace.ID, suite.ServerManager.GetURL()))
	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	marketingDefault := marketing.EmailProvider.GetSender("").Email
	require.NotEqual(t, brandSender.Email, marketingDefault)

	// confirmationList is a double opt-in list whose confirmation template names senderID
	confirmationList := func(t *testing.T, senderID string) *domain.List {
		t.Helper()
		template, err := factory.CreateTemplate(workspace.ID,
			testutil.WithTemplateSubject("Confirm "+uuid.New().String()[:8]),
			func(tpl *domain.Template) { tpl.Email.SenderID = senderID })
		require.NoError(t, err)
		list, err := factory.CreateList(workspace.ID, testutil.WithListPublic(true), testutil.WithListDoubleOptin(true),
			func(l *domain.List) {
				l.DoubleOptInTemplate = &domain.TemplateReference{ID: template.ID, Version: template.Version}
			})
		require.NoError(t, err)
		return list
	}
	// subscribe is what the public form sends
	subscribe := func(t *testing.T, email string, list *domain.List) *testutil.MailpitMessage {
		t.Helper()
		body, err := json.Marshal(map[string]interface{}{
			"workspace_id": workspace.ID,
			"contact":      map[string]interface{}{"email": email},
			"list_ids":     []string{list.ID},
		})
		require.NoError(t, err)
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Post(suite.ServerManager.GetURL()+"/subscribe", "application/json", bytes.NewReader(body))
		require.NoError(t, err)
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, "/subscribe: %s", raw)

		msg, err := waitForEmailAndGetMessage(t, email, 20*time.Second)
		require.NoError(t, err, "the confirmation email should reach Mailpit")
		return msg
	}
	recordedFrom := func(t *testing.T, email string) string {
		t.Helper()
		var from string
		require.NoError(t, db.QueryRowContext(context.Background(),
			`SELECT COALESCE(channel_options->>'from_address', '') FROM message_history WHERE contact_email = $1`, email).Scan(&from))
		return from
	}

	t.Run("a confirmation template that names a sender of another integration goes out from that sender", func(t *testing.T) {
		email := fmt.Sprintf("doi-brand-%s@example.com", uuid.New().String()[:8])

		msg := subscribe(t, email, confirmationList(t, brandSender.ID))

		assert.Equal(t, brandSender.Email, msg.From.Address, "the address the template names, not the marketing integration's default")
		assert.Equal(t, brandSender.Email, recordedFrom(t, email), "and message history records the same")
	})

	t.Run("a confirmation template that names a sender of the marketing integration is unchanged", func(t *testing.T) {
		email := fmt.Sprintf("doi-marketing-%s@example.com", uuid.New().String()[:8])

		msg := subscribe(t, email, confirmationList(t, marketing.EmailProvider.GetSender("").ID))

		assert.Equal(t, marketingDefault, msg.From.Address)
		assert.Equal(t, marketingDefault, recordedFrom(t, email))
	})
}
