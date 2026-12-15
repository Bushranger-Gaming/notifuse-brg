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
	"github.com/lib/pq"
	shortuuid "github.com/lithammer/shortuuid/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A sticky pool with when_full "wait" through the real stack, on three email steps that carry the same
// pool: the real scheduler, the real pick, the real sender_domains table and the day's real send counts on
// PostgreSQL, the real queue and worker, and Mailpit. A handful of people, three of each sender.
//
// Step 1 finds both domains free and everyone goes through their own sender. Then the domain of sender A
// has spent its day (its cap is the number of sends it has made). At step 2 the people of A are held, with
// the reason that counts them, through several hourly looks, and are sent through no other sender, while
// the people of B go on. When A's day is free again, the next look sends the people of A through A, and
// step 3 finds everyone on their own sender: nobody changed sender, nobody was lost, nobody had two emails.
func TestAutomationStickyWhenFullWaitsThroughThreeSteps(t *testing.T) {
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
	var templates [3]*domain.Template
	for i := range templates {
		templates[i], err = factory.CreateTemplate(workspace.ID)
		require.NoError(t, err)
	}

	// The people of each sender, as the pool places them: the same hash the pick reads
	pool := &domain.SenderPool{Mode: domain.SenderPoolModeSticky, Senders: []domain.SenderPoolEntry{
		{SenderID: "pool-a", Weight: 50}, {SenderID: "pool-b", Weight: 50},
	}}
	everyone := domain.ResolveSenderPool(pool, func(string) bool { return true })
	const perSender = 3
	owned := map[string][]string{}
	for i := 0; len(owned["pool-a"]) < perSender || len(owned["pool-b"]) < perSender; i++ {
		email := fmt.Sprintf("probe%04d@example.test", i)
		sender := pool.Senders[everyone.StickyOwner(workspace.ID, email)].SenderID
		if len(owned[sender]) < perSender {
			owned[sender] = append(owned[sender], email)
		}
	}
	fromOf := map[string]string{"pool-a": "pool-a@a.example.test", "pool-b": "pool-b@b.example.test"}
	ownFrom := map[string]string{}
	var everybody []string
	for sender, emails := range owned {
		for _, email := range emails {
			ownFrom[email] = fromOf[sender]
			everybody = append(everybody, email)
		}
	}

	stickyPool := map[string]interface{}{"mode": "sticky", "when_full": "wait", "senders": []map[string]interface{}{
		{"sender_id": "pool-a", "weight": 50}, {"sender_id": "pool-b", "weight": 50},
	}}
	automation := newStateAutomation()
	delay2, step3 := shortuuid.New(), shortuuid.New()
	emailNode := func(id, templateID, next string, y int) map[string]interface{} {
		node := map[string]interface{}{"id": id, "automation_id": automation.id, "type": "email",
			"config":   map[string]interface{}{"template_id": templateID, "sender_pool": stickyPool},
			"position": map[string]interface{}{"x": 0, "y": y}}
		if next != "" {
			node["next_node_id"] = next
		}
		return node
	}
	delayNode := func(id, next string, y int) map[string]interface{} {
		return map[string]interface{}{"id": id, "automation_id": automation.id, "type": "delay",
			"config": map[string]interface{}{"duration": 1, "unit": "minutes"}, "next_node_id": next,
			"position": map[string]interface{}{"x": 0, "y": y}}
	}
	createAndActivate(t, client, workspace.ID, []map[string]interface{}{
		{"id": automation.trigger, "automation_id": automation.id, "type": "trigger", "config": map[string]interface{}{},
			"next_node_id": automation.email, "position": map[string]interface{}{"x": 0, "y": 0}},
		emailNode(automation.email, templates[0].ID, automation.delay, 100),
		delayNode(automation.delay, automation.second, 200),
		emailNode(automation.second, templates[1].ID, delay2, 300),
		delayNode(delay2, step3, 400),
		emailNode(step3, templates[2].ID, "", 500),
	}, automation, list.ID)

	for _, email := range everybody {
		_, err = factory.CreateContact(workspace.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID, testutil.WithContactListEmail(email),
			testutil.WithContactListListID(list.ID), testutil.WithContactListStatus(domain.ContactListStatusActive))
		require.NoError(t, err)
	}

	// sentOf is who was sent each step's template, and from which address
	sentOf := func(template *domain.Template) map[string][]string {
		messages, err := factory.GetAutomationMessages(workspace.ID, automation.id)
		require.NoError(t, err)
		sent := map[string][]string{}
		for _, message := range messages {
			if message.TemplateID == template.ID && !message.SentAt.IsZero() {
				sent[message.ContactEmail] = append(sent[message.ContactEmail], message.FromAddress)
			}
		}
		return sent
	}
	sentTo := func(template *domain.Template, emails []string) bool {
		sent := sentOf(template)
		for _, email := range emails {
			if len(sent[email]) == 0 {
				return false
			}
		}
		return true
	}
	journeyOf := func(email string) *domain.ContactAutomation {
		ca, err := factory.GetContactAutomation(workspace.ID, automation.id, email)
		require.NoError(t, err)
		return ca
	}

	// Step 1: both domains are free, everyone goes through their own sender
	testutil.WaitForCondition(t, func() bool { return sentTo(templates[0], everybody) }, 3*time.Minute, "waiting for step 1 to reach everyone")
	for email, from := range sentOf(templates[0]) {
		assert.Equal(t, []string{ownFrom[email]}, from, "%s at step 1", email)
	}

	// Sender A's domain has now sent all it may today: its cap is the number of sends it has made, which the pick reads from
	// the real message history
	writeSenderDomain(t, db, "a.example.test", perSender, domain.SenderDomainStateActive, "")

	// Step 2: the people of A are held for their own sender, with the reason that counts them, and the people of B go on
	for _, email := range owned["pool-a"] {
		testutil.WaitForCondition(t, func() bool {
			return skipReasonOf(t, factory, workspace.ID, journeyOf(email).ID, automation.second) == "sticky_sender_full"
		}, 6*time.Minute, "waiting for "+email+" to be held for its own sender")
	}
	testutil.WaitForCondition(t, func() bool { return sentTo(templates[1], owned["pool-b"]) }, 3*time.Minute, "waiting for the people of the free sender to go on")
	for _, email := range owned["pool-b"] {
		assert.Equal(t, []string{fromOf["pool-b"]}, sentOf(templates[1])[email], "%s goes through their own sender while A is full", email)
	}

	// Several hourly looks, brought forward: the day stays spent, so the people of A are held at each, and no one
	// of them is sent through B
	for look := 1; look <= 3; look++ {
		_, err = db.Exec(`UPDATE contact_automations SET scheduled_at = NOW() WHERE automation_id = $1 AND status = 'active' AND contact_email = ANY($2)`,
			automation.id, pq.Array(owned["pool-a"]))
		require.NoError(t, err)
		testutil.WaitForCondition(t, func() bool {
			// a look that found the step held puts the next one an hour away
			var due int
			require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM contact_automations WHERE automation_id = $1 AND status = 'active' AND contact_email = ANY($2) AND scheduled_at < NOW() + INTERVAL '30 minutes'`,
				automation.id, pq.Array(owned["pool-a"])).Scan(&due))
			return due == 0
		}, 3*time.Minute, fmt.Sprintf("waiting for look %d to be done", look))
		for _, email := range owned["pool-a"] {
			ca := journeyOf(email)
			assert.Equal(t, domain.ContactAutomationStatusActive, ca.Status, "%s: held, not failed, at look %d", email, look)
			require.NotNil(t, ca.CurrentNodeID, email)
			assert.Equal(t, automation.second, *ca.CurrentNodeID, "%s waits on step 2 at look %d", email, look)
			assert.Empty(t, sentOf(templates[1])[email], "%s: nothing is sent through the other sender while its own is full (look %d)", email, look)
		}
	}

	// The day is free again, and the next look sends the people of A through A
	releaseSenderDomain(t, db, "a.example.test")
	_, err = db.Exec(`UPDATE contact_automations SET scheduled_at = NOW() WHERE automation_id = $1 AND status = 'active' AND contact_email = ANY($2)`,
		automation.id, pq.Array(owned["pool-a"]))
	require.NoError(t, err)
	testutil.WaitForCondition(t, func() bool { return sentTo(templates[1], owned["pool-a"]) }, 3*time.Minute, "waiting for the held people to be sent after the day is free")

	// Step 3 finds everyone on their own sender
	testutil.WaitForCondition(t, func() bool { return sentTo(templates[2], everybody) }, 6*time.Minute, "waiting for step 3 to reach everyone")

	// Each person had each email once, through their own sender, at every step
	for step, template := range templates {
		sent := sentOf(template)
		assert.Len(t, sent, len(everybody), "step %d reached everyone", step+1)
		for _, email := range everybody {
			assert.Equal(t, []string{ownFrom[email]}, sent[email], "%s at step %d: once, through their own sender", email, step+1)
		}
	}
}
