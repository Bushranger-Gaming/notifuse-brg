//go:build integration

package integration

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A sticky pool with when_full "wait" through the real stack: the real scheduler, the real pick, the real
// sender_domains table on PostgreSQL, the real queue and worker, and Mailpit. A sender's domain is held for
// several hourly looks; its people stay held, nobody is sent through the other sender; when the hold ends,
// the next look sends them through their own sender.
func TestAutomationStickyWhenFullWaitsForItsOwnSender(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	defer suite.Cleanup()
	ctx := context.Background()
	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(ctx))
	factory := suite.DataFactory
	client := suite.APIClient

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))
	_, err = factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{
			{ID: "pool-a", Email: "pool-a@a.example.test", Name: "Pool A", IsDefault: true},
			{ID: "pool-b", Email: "pool-b@b.example.test", Name: "Pool B"},
		},
		SMTP: &domain.SMTPSettings{Host: "localhost", Port: 1025},
	}))
	require.NoError(t, err)
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)
	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	list, err := factory.CreateList(workspace.ID)
	require.NoError(t, err)
	template, err := factory.CreateTemplate(workspace.ID)
	require.NoError(t, err)

	// The people of each sender, as the pool places them: the same hash the pick reads
	pool := &domain.SenderPool{Mode: domain.SenderPoolModeSticky, Senders: []domain.SenderPoolEntry{
		{SenderID: "pool-a", Weight: 50}, {SenderID: "pool-b", Weight: 50},
	}}
	everyone := domain.ResolveSenderPool(pool, func(string) bool { return true })
	const perSender = 4
	owned := map[string][]string{}
	for i := 0; len(owned["pool-a"]) < perSender || len(owned["pool-b"]) < perSender; i++ {
		email := fmt.Sprintf("probe%04d@example.test", i)
		sender := pool.Senders[everyone.StickyOwner(workspace.ID, email)].SenderID
		if len(owned[sender]) < perSender {
			owned[sender] = append(owned[sender], email)
		}
	}
	senderOf := map[string]string{}
	for sender, emails := range owned {
		for _, email := range emails {
			senderOf[email] = sender
		}
	}
	fromOf := map[string]string{"pool-a": "pool-a@a.example.test", "pool-b": "pool-b@b.example.test"}

	// Sender A's domain is held before anyone is enrolled
	holdSenderDomain(t, db, "a.example.test")

	automation := newStateAutomation()
	createAndActivate(t, client, workspace.ID, []map[string]interface{}{
		{"id": automation.trigger, "automation_id": automation.id, "type": "trigger", "config": map[string]interface{}{},
			"next_node_id": automation.email, "position": map[string]interface{}{"x": 0, "y": 0}},
		{"id": automation.email, "automation_id": automation.id, "type": "email",
			"config": map[string]interface{}{"template_id": template.ID, "sender_pool": map[string]interface{}{
				"mode": "sticky", "when_full": "wait", "senders": []map[string]interface{}{
					{"sender_id": "pool-a", "weight": 50}, {"sender_id": "pool-b", "weight": 50}}}},
			"position": map[string]interface{}{"x": 0, "y": 100}},
	}, automation, list.ID)

	for email := range senderOf {
		_, err = factory.CreateContact(workspace.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID, testutil.WithContactListEmail(email),
			testutil.WithContactListListID(list.ID), testutil.WithContactListStatus(domain.ContactListStatusActive))
		require.NoError(t, err)
	}

	sentCounts := map[string]int{}
	sentFrom := func() map[string]string {
		messages, err := factory.GetAutomationMessages(workspace.ID, automation.id)
		require.NoError(t, err)
		from := map[string]string{}
		sentCounts = map[string]int{}
		for _, message := range messages {
			if !message.SentAt.IsZero() {
				from[message.ContactEmail] = message.FromAddress
				sentCounts[message.ContactEmail]++
			}
		}
		return from
	}
	journeyOf := func(email string) *domain.ContactAutomation {
		ca, err := factory.GetContactAutomation(workspace.ID, automation.id, email)
		require.NoError(t, err)
		return ca
	}

	// The people of the free sender are sent, through it
	testutil.WaitForCondition(t, func() bool {
		from := sentFrom()
		for _, email := range owned["pool-b"] {
			if from[email] == "" {
				return false
			}
		}
		return true
	}, 3*time.Minute, "waiting for the people of the free sender to be sent")
	// and the people of the held sender wait on the step, held and not failed, with the reason that counts them
	for _, email := range owned["pool-a"] {
		testutil.WaitForCondition(t, func() bool {
			ca := journeyOf(email)
			return skipReasonOf(t, factory, workspace.ID, ca.ID, automation.email) == "sticky_sender_held"
		}, 3*time.Minute, "waiting for "+email+" to be held for its own sender")
	}

	// Several hourly looks, brought forward: the hold lasts, so they are held at each, and sent from no sender
	for look := 1; look <= 3; look++ {
		_, err = db.Exec(`UPDATE contact_automations SET scheduled_at = NOW() WHERE automation_id = $1 AND status = 'active'`, automation.id)
		require.NoError(t, err)
		testutil.WaitForCondition(t, func() bool {
			// a look that found the step held puts the next one an hour away
			var due int
			require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM contact_automations WHERE automation_id = $1 AND status = 'active' AND scheduled_at < NOW() + INTERVAL '30 minutes'`, automation.id).Scan(&due))
			return due == 0
		}, 3*time.Minute, fmt.Sprintf("waiting for look %d to be done", look))
		for _, email := range owned["pool-a"] {
			ca := journeyOf(email)
			assert.Equal(t, domain.ContactAutomationStatusActive, ca.Status, "%s: held, not failed, at look %d", email, look)
			require.NotNil(t, ca.CurrentNodeID, email)
			assert.Equal(t, automation.email, *ca.CurrentNodeID, "%s waits on the step at look %d", email, look)
		}
		from := sentFrom()
		for _, email := range owned["pool-a"] {
			assert.Empty(t, from[email], "%s: nothing is sent through the other sender while its own is held (look %d)", email, look)
		}
	}

	// The hold ends and the next look sends everyone through their own sender
	releaseSenderDomain(t, db, "a.example.test")
	_, err = db.Exec(`UPDATE contact_automations SET scheduled_at = NOW() WHERE automation_id = $1 AND status = 'active'`, automation.id)
	require.NoError(t, err)
	testutil.WaitForCondition(t, func() bool {
		from := sentFrom()
		for email := range senderOf {
			if from[email] == "" {
				return false
			}
		}
		return true
	}, 3*time.Minute, "waiting for the held people to be sent after the release")

	from := sentFrom()
	assert.Len(t, from, 2*perSender, "every person was sent")
	for email, sender := range senderOf {
		assert.Equal(t, fromOf[sender], from[email], "%s is sent through their own sender, never another", email)
		assert.Equal(t, 1, sentCounts[email], "%s is sent once", email)
	}
}
