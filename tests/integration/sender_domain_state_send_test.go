//go:build integration

package integration

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	"github.com/lib/pq"
	shortuuid "github.com/lithammer/shortuuid/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The sender state through the real stack: the real queue and its fetch SQL, the real worker, the
// real pool pick and Mailpit, with the records of sender_domains written straight into the
// workspace's table (the table the worker and the pick read each round).

// writeSenderDomain stores the record of a sender domain: its cap, and its state with the reason.
func writeSenderDomain(t *testing.T, db *sql.DB, name string, dailyCap int, state, reason string) {
	t.Helper()
	_, err := db.Exec(`
		INSERT INTO sender_domains (domain, daily_cap, state, state_reason, state_since, state_by, updated_at, updated_by)
		VALUES ($1, $2, $3, NULLIF($4, ''), NOW(), 'test', NOW(), 'test')
		ON CONFLICT (domain) DO UPDATE SET daily_cap = EXCLUDED.daily_cap, state = EXCLUDED.state,
			state_reason = EXCLUDED.state_reason, state_since = EXCLUDED.state_since, updated_at = NOW()`,
		name, dailyCap, state, reason)
	require.NoError(t, err, name)
}

func holdSenderDomain(t *testing.T, db *sql.DB, name string) {
	t.Helper()
	writeSenderDomain(t, db, name, 480, domain.SenderDomainStateHeldManual, "held by the test")
}

func releaseSenderDomain(t *testing.T, db *sql.DB, name string) {
	t.Helper()
	writeSenderDomain(t, db, name, 480, domain.SenderDomainStateActive, "")
}

// queueRow is a pending marketing row of the integration, from the address and to the recipient.
func queueRow(integrationID, sourceID, from, to, subject string) *domain.EmailQueueEntry {
	entry := testutil.CreateTestEmailQueueEntry(integrationID, to, sourceID, domain.EmailQueueSourceBroadcast)
	entry.Payload.FromAddress = from
	entry.Payload.Subject = subject
	return entry
}

// deliveredTo is how many messages with the subject Mailpit holds, by recipient.
func deliveredTo(t *testing.T, subject string) map[string]int {
	t.Helper()
	byRecipient, err := testutil.GetMailpitMessagesByRecipient(t, subject)
	require.NoError(t, err)
	counts := make(map[string]int, len(byRecipient))
	for recipient, messages := range byRecipient {
		counts[recipient] = len(messages)
	}
	return counts
}

func totalOf(counts map[string]int) int {
	total := 0
	for _, n := range counts {
		total += n
	}
	return total
}

// One sender domain sent through two integrations has one day: its cap counts the sends of both
// integrations together, and caps them once, not once for each integration.
func TestSenderDomainStateCapCountsADomainOnceAcrossTwoIntegrations(t *testing.T) {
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

	provider := func(address string) testutil.IntegrationOption {
		return testutil.WithIntegrationEmailProvider(domain.EmailProvider{
			Kind:               domain.EmailProviderKindSMTP,
			Senders:            []domain.EmailSender{domain.NewEmailSender(address, "Shared")},
			SMTP:               &domain.SMTPSettings{Host: "localhost", Port: 1025},
			RateLimitPerMinute: 6000,
		})
	}
	first, err := factory.SetupWorkspaceWithSMTPProvider(workspace.ID, provider("first@shared.example.test"))
	require.NoError(t, err)
	second, err := factory.CreateMailpitSMTPIntegration(workspace.ID,
		testutil.WithIntegrationName("Second integration, same domain"), provider("second@shared.example.test"))
	require.NoError(t, err)
	require.NotEqual(t, first.ID, second.ID)

	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)
	writeSenderDomain(t, db, "shared.example.test", 3, domain.SenderDomainStateActive, "")

	require.NoError(t, testutil.ClearMailpitMessages(t))
	subject := "State cap " + testutil.GenerateRandomString(8)
	var rows []*domain.EmailQueueEntry
	for i := 0; i < 4; i++ {
		rows = append(rows,
			queueRow(first.ID, "bc-cap-first", "first@shared.example.test", fmt.Sprintf("one-%d@example.test", i), subject),
			queueRow(second.ID, "bc-cap-second", "second@shared.example.test", fmt.Sprintf("two-%d@example.test", i), subject))
	}
	queueRepo := suite.ServerManager.GetApp().GetEmailQueueRepository()
	require.NoError(t, queueRepo.Enqueue(context.Background(), workspace.ID, rows))

	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()
	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(workerCtx))

	testutil.WaitForCondition(t, func() bool { return totalOf(deliveredTo(t, subject)) >= 3 }, 60*time.Second,
		"waiting for the domain's three sends of the day")
	// Past the point where a cap counted once for each integration would have let a fourth
	// through (a cap of 3 each is 6), and past the rounds that would have sent it.
	time.Sleep(10 * time.Second)
	delivered := deliveredTo(t, subject)
	assert.Equal(t, 3, totalOf(delivered), "the cap is the domain's, one number for both integrations: %v", delivered)

	stats, err := queueRepo.GetStats(context.Background(), workspace.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 5, stats.Pending, "the rows the cap held back wait in the queue, none failed")
	assert.EqualValues(t, 0, stats.Failed)
}

// A held domain's queued rows are not fetched by the real fetch SQL, keep their attempts and have
// no history row, and are sent once the domain is released.
func TestSenderDomainStateHeldRowsStayInTheRealQueueAndAreSentAfterRelease(t *testing.T) {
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

	integration, err := factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{
			domain.NewEmailSender("news@held.example.test", "Held"),
			domain.NewEmailSender("news@live.example.test", "Live"),
		},
		SMTP:               &domain.SMTPSettings{Host: "localhost", Port: 1025},
		RateLimitPerMinute: 6000,
	}))
	require.NoError(t, err)

	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)
	writeSenderDomain(t, db, "held.example.test", 480, domain.SenderDomainStateHeldManual, "Bird refusing logins, 11 Dec")
	writeSenderDomain(t, db, "live.example.test", 480, domain.SenderDomainStateActive, "")

	require.NoError(t, testutil.ClearMailpitMessages(t))
	subject := "State held " + testutil.GenerateRandomString(8)
	heldTo := []string{"held-1@example.test", "held-2@example.test", "held-3@example.test"}
	liveTo := []string{"live-1@example.test", "live-2@example.test"}
	var rows []*domain.EmailQueueEntry
	heldIDs := make([]string, 0, len(heldTo))
	for _, to := range heldTo {
		row := queueRow(integration.ID, "bc-held", "news@held.example.test", to, subject)
		heldIDs = append(heldIDs, row.MessageID)
		rows = append(rows, row)
	}
	for _, to := range liveTo {
		rows = append(rows, queueRow(integration.ID, "bc-held", "news@live.example.test", to, subject))
	}
	queueRepo := suite.ServerManager.GetApp().GetEmailQueueRepository()
	ctx := context.Background()
	require.NoError(t, queueRepo.Enqueue(ctx, workspace.ID, rows))

	// The real fetch SQL, before this test starts its workers: the held domain's rows are left out by
	// the exclusion the lane builds from the records, the key written however the record spells it.
	addresses := func(entries []*domain.EmailQueueEntry) []string {
		var out []string
		for _, entry := range entries {
			out = append(out, entry.ContactEmail)
		}
		return out
	}
	// A worker an earlier test of this process left running (an app whose context was never
	// cancelled still polls every workspace) may already have sent the live domain's rows, so what
	// the fetch must show is the held domain's rows, all of them, and never one of theirs left out
	// by the exclusion.
	everything, err := queueRepo.FetchPendingForIntegration(ctx, workspace.ID, integration.ID, 100)
	require.NoError(t, err)
	assert.Subset(t, addresses(everything), heldTo, "the plain fetch sees every held row: they are due and pending")
	for _, key := range []string{"held.example.test", "  HELD.Example.Test "} {
		fetched, err := queueRepo.FetchPendingForIntegrationExcludingSenderDomains(ctx, workspace.ID, integration.ID, 100, nil, []string{key})
		require.NoError(t, err)
		assert.Subset(t, liveTo, addresses(fetched), "the excluded domain %q's rows are not fetched: only the live domain's can be", key)
	}

	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()
	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(workerCtx))

	testutil.WaitForCondition(t, func() bool {
		delivered := deliveredTo(t, subject)
		return delivered[liveTo[0]] == 1 && delivered[liveTo[1]] == 1
	}, 60*time.Second, "waiting for the live domain's mail")
	// A few more rounds of the worker: if it fetched the held rows at all it would have
	// claimed them (an attempt) and released them again by now.
	time.Sleep(10 * time.Second)

	held, err := queueRepo.GetBySourceID(ctx, workspace.ID, domain.EmailQueueSourceBroadcast, "bc-held")
	require.NoError(t, err)
	require.Len(t, held, len(heldTo), "only the held domain's rows are left: the live ones were sent and removed")
	for _, row := range held {
		assert.Equal(t, domain.EmailQueueStatusPending, row.Status, row.ContactEmail)
		assert.Equal(t, 0, row.Attempts, "%s was never claimed, so no attempt of it was spent", row.ContactEmail)
		assert.Nil(t, row.NextRetryAt, "%s is due, as it always was", row.ContactEmail)
		assert.Nil(t, row.LastError, row.ContactEmail)
	}
	var histories int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM message_history WHERE id = ANY($1)`, pq.Array(heldIDs)).Scan(&histories))
	assert.Zero(t, histories, "a row that waits has no history row: it was not sent, not failed")
	delivered := deliveredTo(t, subject)
	for _, to := range heldTo {
		assert.Zero(t, delivered[to], "nothing reached %s while its domain was held", to)
	}

	// The release: the very next rounds send them.
	releaseSenderDomain(t, db, "held.example.test")
	testutil.WaitForCondition(t, func() bool {
		delivered := deliveredTo(t, subject)
		for _, to := range heldTo {
			if delivered[to] != 1 {
				return false
			}
		}
		return true
	}, 90*time.Second, "waiting for the held domain's mail after its release")
	require.NoError(t, testutil.WaitForQueueEmpty(t, queueRepo, workspace.ID, 30*time.Second))
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM message_history WHERE id = ANY($1)`, pq.Array(heldIDs)).Scan(&histories))
	assert.Equal(t, len(heldIDs), histories, "each released row was sent once, and its history says so")
}

// stateAutomation is an automation with a trigger, one email node carrying a sender pool and, when
// delayed, a delay of a minute and a second email node behind it.
type stateAutomation struct {
	id, trigger, email, delay, second string
}

func newStateAutomation() stateAutomation {
	return stateAutomation{id: shortuuid.New(), trigger: shortuuid.New(), email: shortuuid.New(), delay: shortuuid.New(), second: shortuuid.New()}
}

func createAndActivate(t *testing.T, client *testutil.APIClient, workspaceID string, nodes []map[string]interface{}, automation stateAutomation, listID string) {
	t.Helper()
	resp, err := client.CreateAutomation(map[string]interface{}{
		"workspace_id": workspaceID,
		"automation": map[string]interface{}{
			"id": automation.id, "workspace_id": workspaceID, "name": "Sender state " + automation.id, "status": "draft",
			"list_id":      listID,
			"trigger":      map[string]interface{}{"event_kind": "list.subscribed", "list_id": listID, "frequency": "once"},
			"root_node_id": automation.trigger,
			"nodes":        nodes,
			"stats":        map[string]interface{}{"enrolled": 0, "completed": 0, "exited": 0, "failed": 0},
		},
	})
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode, string(body))
	activate, err := client.ActivateAutomation(map[string]interface{}{"workspace_id": workspaceID, "automation_id": automation.id})
	require.NoError(t, err)
	body, _ = io.ReadAll(activate.Body)
	_ = activate.Body.Close()
	require.Equal(t, http.StatusOK, activate.StatusCode, string(body))
}

// outputOf finds the newest completed pass of a node of the journey that carries a skip reason,
// and says what it was.
func skipReasonOf(t *testing.T, factory *testutil.TestDataFactory, workspaceID, journeyID, nodeID string) string {
	t.Helper()
	executions, err := factory.GetNodeExecutions(workspaceID, journeyID)
	require.NoError(t, err)
	reason := ""
	for _, execution := range executions {
		if execution.NodeID != nodeID {
			continue
		}
		if r, ok := execution.Output["skip_reason"].(string); ok {
			reason = r
		}
	}
	return reason
}

// A pool narrowed to a recipient's mailbox provider (the #37 groups) with a held domain: the held
// sender is left out of its group and the others carry the group; a group whose every sender is
// held waits, and its recipients are not sent through the other group's senders.
func TestSenderDomainStateHoldNarrowsWithTheGroupsOfThePool(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	defer suite.Cleanup()
	factory := suite.DataFactory
	client := suite.APIClient

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))

	senders := poolGroupsSenders{
		birdA: domain.EmailSender{ID: uuid.New().String(), Email: "news@bird-a.example.test", Name: "Bird A"},
		birdB: domain.EmailSender{ID: uuid.New().String(), Email: "news@bird-b.example.test", Name: "Bird B"},
		kp2A:  domain.EmailSender{ID: uuid.New().String(), Email: "news@kp2-a.example.test", Name: "Kp2 A"},
		kp2B:  domain.EmailSender{ID: uuid.New().String(), Email: "news@kp2-b.example.test", Name: "Kp2 B"},
	}
	_, err = factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		Senders: []domain.EmailSender{
			domain.NewEmailSender("default@default.example.test", "Default"),
			senders.birdA, senders.birdB, senders.kp2A, senders.kp2B,
		},
		SMTP:               &domain.SMTPSettings{Host: "localhost", Port: 1025},
		RateLimitPerMinute: 2000,
	}))
	require.NoError(t, err)
	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)
	// The first Bird-like sender's domain is held before anything is enrolled.
	holdSenderDomain(t, db, "bird-a.example.test")

	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()
	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(workerCtx))
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)
	require.NoError(t, testutil.ClearMailpitMessages(t))

	template, err := factory.CreateTemplate(workspace.ID, testutil.WithTemplateName("Hold groups"),
		testutil.WithTemplateSubject("Hold groups"), withTemplateSender(senders.birdB))
	require.NoError(t, err)
	list, err := factory.CreateList(workspace.ID)
	require.NoError(t, err)
	automation := newStateAutomation()
	createAndActivate(t, client, workspace.ID, []map[string]interface{}{
		{"id": automation.trigger, "automation_id": automation.id, "type": "trigger", "config": map[string]interface{}{},
			"next_node_id": automation.email, "position": map[string]interface{}{"x": 0, "y": 0}},
		{"id": automation.email, "automation_id": automation.id, "type": "email",
			"config":   poolGroupsEmailConfigOf(template.ID, senders, "sequential", 25, 25),
			"position": map[string]interface{}{"x": 0, "y": 100}},
	}, automation, list.ID)

	tag := uuid.New().String()[:8]
	gmail := []string{"hold-gm1-" + tag + "@gmail.com", "hold-gm2-" + tag + "@gmail.com", "hold-gm3-" + tag + "@gmail.com", "hold-gm4-" + tag + "@gmail.com"}
	microsoft := []string{"hold-ms1-" + tag + "@outlook.com", "hold-ms2-" + tag + "@hotmail.com"}
	for _, email := range append(append([]string{}, gmail...), microsoft...) {
		subscribeSenderOverrideContact(t, factory, workspace.ID, list.ID, email)
	}

	t.Run("the held sender is left out of its group, the group's other sender carries it, the other group is untouched", func(t *testing.T) {
		for _, email := range gmail {
			msg, err := waitForEmailByRecipientAddr(t, email, 60*time.Second)
			require.NoError(t, err, email)
			assert.Equal(t, senders.birdB.Email, msg.From.Address, "%s: bird-a's domain is held, bird-b carries the group", email)
		}
		for _, email := range microsoft {
			msg, err := waitForEmailByRecipientAddr(t, email, 60*time.Second)
			require.NoError(t, err, email)
			assert.Contains(t, []string{senders.kp2A.Email, senders.kp2B.Email}, msg.From.Address, email)
		}
	})

	t.Run("a group with every sender held waits: its recipients are not sent through the other group's senders, and nothing fails", func(t *testing.T) {
		holdSenderDomain(t, db, "kp2-a.example.test")
		holdSenderDomain(t, db, "kp2-b.example.test")
		require.NoError(t, testutil.ClearMailpitMessages(t))

		stuck := "hold-ms3-" + tag + "@outlook.com"
		subscribeSenderOverrideContact(t, factory, workspace.ID, list.ID, stuck)
		stillFlows := "hold-gm5-" + tag + "@gmail.com"
		subscribeSenderOverrideContact(t, factory, workspace.ID, list.ID, stillFlows)

		msg, err := waitForEmailByRecipientAddr(t, stillFlows, 60*time.Second)
		require.NoError(t, err, "a group whose senders are live is not stalled by another group's hold")
		assert.Equal(t, senders.birdB.Email, msg.From.Address)

		var journey *domain.ContactAutomation
		testutil.WaitForCondition(t, func() bool {
			journey, err = factory.GetContactAutomation(workspace.ID, automation.id, stuck)
			return err == nil && journey != nil &&
				skipReasonOf(t, factory, workspace.ID, journey.ID, automation.email) == "sender_domain_not_eligible"
		}, 60*time.Second, "waiting for the held group's journey to wait")
		assert.Equal(t, domain.ContactAutomationStatusActive, journey.Status, "held, never failed")
		require.NotNil(t, journey.CurrentNodeID)
		assert.Equal(t, automation.email, *journey.CurrentNodeID, "it waits on the email step")
		require.NotNil(t, journey.ScheduledAt)
		assert.True(t, journey.ScheduledAt.After(time.Now().Add(30*time.Minute)), "looked at again in an hour")

		time.Sleep(5 * time.Second)
		byRecipient, err := testutil.GetMailpitMessagesByRecipient(t, "Hold groups")
		require.NoError(t, err)
		assert.Empty(t, byRecipient[stuck], "the Microsoft recipient was not sent through a Bird-like sender")
	})
}

// The delay's retry after a sender-side or a content rejection leaves the rejected sender out. When
// the pool's other sender is only HELD, the retry has not run out of senders: it waits, keeps its
// exclusion, and a content rejection's one retry is not spent; once the domain is released the retry
// goes out from the other sender.
func TestSenderDomainStateHoldWithTheRejectedSenderExclusion(t *testing.T) {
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
	template1, err := factory.CreateTemplate(workspace.ID)
	require.NoError(t, err)
	template2, err := factory.CreateTemplate(workspace.ID)
	require.NoError(t, err)

	automation := newStateAutomation()
	createAndActivate(t, client, workspace.ID, []map[string]interface{}{
		{"id": automation.trigger, "automation_id": automation.id, "type": "trigger", "config": map[string]interface{}{},
			"next_node_id": automation.email, "position": map[string]interface{}{"x": 0, "y": 0}},
		{"id": automation.email, "automation_id": automation.id, "type": "email",
			"config": map[string]interface{}{"template_id": template1.ID, "sender_pool": map[string]interface{}{
				"mode": "random", "senders": []map[string]interface{}{{"sender_id": "pool-a", "weight": 50}, {"sender_id": "pool-b", "weight": 50}}}},
			"next_node_id": automation.delay, "position": map[string]interface{}{"x": 0, "y": 100}},
		{"id": automation.delay, "automation_id": automation.id, "type": "delay",
			"config": map[string]interface{}{"duration": 1, "unit": "minutes"}, "next_node_id": automation.second,
			"position": map[string]interface{}{"x": 0, "y": 200}},
		{"id": automation.second, "automation_id": automation.id, "type": "email",
			"config": map[string]interface{}{"template_id": template2.ID}, "position": map[string]interface{}{"x": 0, "y": 300}},
	}, automation, list.ID)

	senderRejected := "state-reject-a@example.test"
	contentRejected := "state-reject-c@example.test"
	for _, email := range []string{senderRejected, contentRejected} {
		_, err = factory.CreateContact(workspace.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID, testutil.WithContactListEmail(email),
			testutil.WithContactListListID(list.ID), testutil.WithContactListStatus(domain.ContactListStatusActive))
		require.NoError(t, err)
		// A person whose mailbox was checked: this test is about the sender's state, not about the share of
		// a domain's day that goes to first emails to people without a good check.
		require.NoError(t, factory.GiveContactsGoodChecks(workspace.ID))
	}

	day1Messages := func(email string) (ids, froms []string) {
		messages, err := factory.GetAutomationMessages(workspace.ID, automation.id)
		require.NoError(t, err)
		for _, message := range messages {
			if message.ContactEmail == email && message.TemplateID == template1.ID && !message.SentAt.IsZero() {
				ids, froms = append(ids, message.ID), append(froms, message.FromAddress)
			}
		}
		return ids, froms
	}
	var rejectedID, contentID string
	testutil.WaitForCondition(t, func() bool {
		a, _ := day1Messages(senderRejected)
		c, _ := day1Messages(contentRejected)
		if len(a) == 1 && len(c) == 1 {
			rejectedID, contentID = a[0], c[0]
			return true
		}
		return false
	}, 2*time.Minute, "waiting for both day-1 emails")

	// Both pool domains are held before the delay judges, so whichever sender took each day-1
	// email, the pool's OTHER sender is only held.
	holdSenderDomain(t, db, "a.example.test")
	holdSenderDomain(t, db, "b.example.test")

	ingest := func(email, messageID, reason string) {
		resp, err := client.Post("/api/messages.ingestDeliveryEvents", map[string]interface{}{
			"workspace_id": workspace.ID,
			"events": []map[string]interface{}{{
				"contact_email": email, "message_id": messageID, "event_time": time.Now().UTC().Format(time.RFC3339Nano),
				"type": string(domain.DeliveryEventBounceHard), "provider": "other", "provider_event_id": uuid.New().String(), "reason": reason,
			}},
		})
		require.NoError(t, err)
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, string(raw))
	}
	ingest(senderRejected, rejectedID, "550 5.7.26 Unauthenticated email from domain a.example.test: rejected by the recipient domain's DMARC policy")
	ingest(contentRejected, contentID, "550 5.7.1 Gmail has detected that this message is likely unsolicited mail and has blocked it")

	journeyOf := func(email string) *domain.ContactAutomation {
		ca, err := factory.GetContactAutomation(workspace.ID, automation.id, email)
		require.NoError(t, err)
		return ca
	}
	for _, email := range []string{senderRejected, contentRejected} {
		testutil.WaitForCondition(t, func() bool {
			ca := journeyOf(email)
			return skipReasonOf(t, factory, workspace.ID, ca.ID, automation.email) == "sender_domain_not_eligible"
		}, 4*time.Minute, "waiting for the retry of "+email+" to wait for the held sender")
	}

	for _, email := range []string{senderRejected, contentRejected} {
		ca := journeyOf(email)
		assert.Equal(t, domain.ContactAutomationStatusActive, ca.Status, "%s: held, not failed or advanced", email)
		require.NotNil(t, ca.CurrentNodeID, email)
		assert.Equal(t, automation.email, *ca.CurrentNodeID, "%s waits on the email step", email)
		assert.NotEqual(t, "sender_reject_content_no_other_sender", skipReasonOf(t, factory, workspace.ID, ca.ID, automation.email),
			"%s: the one retry is not spent on a send that cannot happen yet", email)
		assert.NotEmpty(t, ca.Context, "the exclusion is kept for the re-check")
		sent, _ := day1Messages(email)
		assert.Len(t, sent, 1, "%s: nothing was re-sent while the other sender is held", email)
	}

	// The release, and the hourly re-check brought forward: the retry goes out, from the sender
	// that was not rejected.
	firstFrom := map[string]string{}
	for _, email := range []string{senderRejected, contentRejected} {
		_, froms := day1Messages(email)
		require.Len(t, froms, 1)
		firstFrom[email] = froms[0]
	}
	releaseSenderDomain(t, db, "a.example.test")
	releaseSenderDomain(t, db, "b.example.test")
	_, err = db.Exec(`UPDATE contact_automations SET scheduled_at = NOW() WHERE automation_id = $1 AND status = 'active'`, automation.id)
	require.NoError(t, err)
	for _, email := range []string{senderRejected, contentRejected} {
		testutil.WaitForCondition(t, func() bool {
			_, froms := day1Messages(email)
			return len(froms) >= 2
		}, 3*time.Minute, "waiting for the retry of "+email+" after the release")
		_, froms := day1Messages(email)
		assert.NotEqual(t, firstFrom[email], froms[1], "%s: the retry comes from the other sender, not %s", email, firstFrom[email])
	}
}
