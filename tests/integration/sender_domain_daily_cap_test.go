//go:build integration

package integration

import (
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

// The proof of the per-sender-domain daily cap: a Postal-style integration (an SMTP relay
// into Mailpit) with 24 senders on 24 domains of its own, every domain capped, more mail
// queued than the caps add up to, and each domain sending exactly its cap.

// senderDomainProof is the shape of one sender of the proof's integration: its address,
// the weight it takes of the pool, and the cap its domain is given.
type senderDomainProof struct {
	address string
	weight  int
	cap     int
}

// senderDomainProofSenders is 24 senders: twenty take 4 percent of the pool each and four
// take 5, which fills the 100 percent a pool's weights must add up to. Over 100 recipients
// the sequential pool gives a 4-percent sender exactly 4 sends and a 5-percent one exactly
// 5; the caps of 2 and 3 leave the rest waiting for the day to slide.
func senderDomainProofSenders(tag string) []senderDomainProof {
	senders := make([]senderDomainProof, 0, 24)
	for i := 1; i <= 24; i++ {
		weight, cap := 4, 2
		if i > 20 {
			weight, cap = 5, 3
		}
		senders = append(senders, senderDomainProof{
			address: fmt.Sprintf("d%02d@sd%02d.%s.example.com", i, i, tag),
			weight:  weight,
			cap:     cap,
		})
	}
	return senders
}

func TestBroadcastSenderDomainDailyCapsHoldPerDomain(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(ctx))

	client := suite.APIClient
	factory := suite.DataFactory

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))

	tag := uuid.New().String()[:8]
	proof := senderDomainProofSenders(tag)

	senders := make([]domain.EmailSender, 0, len(proof))
	for i, sender := range proof {
		senders = append(senders, domain.EmailSender{
			ID:        uuid.New().String(),
			Email:     sender.address,
			Name:      "Proof",
			IsDefault: i == 0,
		})
	}
	pool := make([]map[string]interface{}, 0, len(proof))
	for i, sender := range proof {
		pool = append(pool, map[string]interface{}{"sender_id": senders[i].ID, "weight": sender.weight})
	}

	_, err = factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind:               domain.EmailProviderKindSMTP,
		SMTP:               &domain.SMTPSettings{Host: "localhost", Port: 1025},
		Senders:            senders,
		RateLimitPerMinute: 6000,
	}))
	require.NoError(t, err)
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)

	// A hundred recipients: every sender gets its exact share of the pool, 4 or 5 sends.
	list, err := factory.CreateList(workspace.ID)
	require.NoError(t, err)
	const recipients = 100
	for i := 0; i < recipients; i++ {
		address := fmt.Sprintf("p%03d@recipient-%s.example.net", i, tag)
		_, err := factory.CreateContact(workspace.ID, testutil.WithContactEmail(address))
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID,
			testutil.WithContactListEmail(address),
			testutil.WithContactListListID(list.ID),
			testutil.WithContactListStatus(domain.ContactListStatusActive))
		require.NoError(t, err)
	}
	// People whose mailboxes were checked: this test is about the daily caps, not about the share of a
	// domain's day that goes to first emails to people without a good check.
	require.NoError(t, factory.GiveContactsGoodChecks(workspace.ID))

	subject := "sender-domain-caps-" + tag
	template, err := factory.CreateTemplate(workspace.ID, testutil.WithTemplateSubject(subject))
	require.NoError(t, err)

	resp, err := client.CreateBroadcast(map[string]interface{}{
		"workspace_id": workspace.ID,
		"name":         subject,
		"audience":     map[string]interface{}{"list": list.ID},
		"test_settings": map[string]interface{}{
			"enabled": false,
			"variations": []map[string]interface{}{{
				"template_id": template.ID,
				"sender_pool": map[string]interface{}{"mode": "sequential", "senders": pool},
			}},
		},
	})
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode, "create broadcast: %s", body)
	var created struct {
		Broadcast struct {
			ID string `json:"id"`
		} `json:"broadcast"`
	}
	require.NoError(t, json.Unmarshal(body, &created))

	// The caps, written straight into the workspace's sender_domains: this is the table
	// the worker reads each round, and writing it directly is what lets the very same
	// test run against a tree whose API does not know the route yet.
	db, err := suite.DataFactory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)
	for _, sender := range proof {
		domainName := domain.SenderDomainOfEmail(sender.address)
		_, err := db.ExecContext(ctx,
			`INSERT INTO sender_domains (domain, daily_cap, updated_at, updated_by)
				VALUES ($1, $2, NOW(), 'test')
				ON CONFLICT (domain) DO UPDATE SET daily_cap = EXCLUDED.daily_cap`,
			domainName, sender.cap)
		require.NoError(t, err, domainName)
	}

	require.NoError(t, testutil.ClearMailpitMessages(t))
	resp, err = client.ScheduleBroadcast(map[string]interface{}{
		"workspace_id": workspace.ID,
		"id":           created.Broadcast.ID,
		"send_now":     true,
	})
	require.NoError(t, err)
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, "schedule broadcast: %s", body)

	// deliveredByDomain counts the emails Mailpit holds for the broadcast by the domain
	// they left from.
	deliveredByDomain := func(t *testing.T) map[string]int {
		t.Helper()
		byRecipient, err := testutil.GetMailpitMessagesByRecipient(t, subject)
		require.NoError(t, err)
		counts := make(map[string]int)
		for _, messages := range byRecipient {
			for _, message := range messages {
				counts[domain.SenderDomainOfEmail(message.From.Address)]++
			}
		}
		return counts
	}

	// The caps add up to 52: twenty domains of 2 and four of 3.
	wantTotal := 0
	wantPerDomain := make(map[string]int, len(proof))
	for _, sender := range proof {
		wantPerDomain[domain.SenderDomainOfEmail(sender.address)] = sender.cap
		wantTotal += sender.cap
	}

	testutil.WaitForCondition(t, func() bool {
		if execResp, err := client.ExecutePendingTasks(10); err == nil {
			execResp.Body.Close()
		}
		total := 0
		for _, count := range deliveredByDomain(t) {
			total += count
		}
		return total >= wantTotal
	}, 5*time.Minute, "waiting for every domain to spend its cap")

	counts := deliveredByDomain(t)
	for domainName, want := range wantPerDomain {
		assert.Equal(t, want, counts[domainName],
			"domain %s sends exactly its cap", domainName)
	}
	total := 0
	for _, count := range counts {
		total += count
	}
	assert.Equal(t, wantTotal, total, "no domain sends over its cap")

	// The rest are a day away: nothing more arrives while the test watches.
	time.Sleep(2 * time.Second)
	if execResp, err := client.ExecutePendingTasks(10); err == nil {
		execResp.Body.Close()
	}
	counts = deliveredByDomain(t)
	total = 0
	for _, count := range counts {
		total += count
	}
	assert.Equal(t, wantTotal, total, "the day is full: the rest wait for the window to slide")
}

// The integration's own limit stays the provider's hard limit beside the domain's: a send
// needs room in both, and the stricter one holds it.
func TestBroadcastIntegrationHardLimitWinsOverDomainCap(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(ctx))

	client := suite.APIClient
	factory := suite.DataFactory

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))

	tag := uuid.New().String()[:8]
	// One sender, one domain, a cap of five a day; the integration's window holds two.
	_, err = factory.SetupWorkspaceWithSMTPProvider(workspace.ID,
		testutil.WithIntegrationEmailProvider(domain.EmailProvider{
			Kind:    domain.EmailProviderKindSMTP,
			SMTP:    &domain.SMTPSettings{Host: "localhost", Port: 1025},
			Senders: []domain.EmailSender{domain.NewEmailSender("news@"+tag+".example.com", "News")},
			Throttle: &domain.ThrottleSettings{
				Enabled:       true,
				MaxPerWindow:  2,
				WindowSeconds: 60,
			},
			RateLimitPerMinute: 6000,
		}))
	require.NoError(t, err)
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)

	list, err := factory.CreateList(workspace.ID)
	require.NoError(t, err)
	for i := 0; i < 5; i++ {
		address := fmt.Sprintf("h%d@%s.example.net", i, tag)
		_, err := factory.CreateContact(workspace.ID, testutil.WithContactEmail(address))
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID,
			testutil.WithContactListEmail(address),
			testutil.WithContactListListID(list.ID),
			testutil.WithContactListStatus(domain.ContactListStatusActive))
		require.NoError(t, err)
	}
	// People whose mailboxes were checked: this test is about the daily caps, not about the share of a
	// domain's day that goes to first emails to people without a good check.
	require.NoError(t, factory.GiveContactsGoodChecks(workspace.ID))

	subject := "domain-vs-hard-limit-" + tag
	template, err := factory.CreateTemplate(workspace.ID, testutil.WithTemplateSubject(subject))
	require.NoError(t, err)

	resp, err := client.CreateBroadcast(map[string]interface{}{
		"workspace_id": workspace.ID,
		"name":         subject,
		"audience":     map[string]interface{}{"list": list.ID},
		"test_settings": map[string]interface{}{
			"enabled":    false,
			"variations": []map[string]interface{}{{"template_id": template.ID}},
		},
	})
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode, "create broadcast: %s", body)
	var created struct {
		Broadcast struct {
			ID string `json:"id"`
		} `json:"broadcast"`
	}
	require.NoError(t, json.Unmarshal(body, &created))

	db, err := suite.DataFactory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx,
		`INSERT INTO sender_domains (domain, daily_cap, updated_at, updated_by)
			VALUES ($1, 5, NOW(), 'test') ON CONFLICT (domain) DO NOTHING`,
		tag+".example.com")
	require.NoError(t, err)

	require.NoError(t, testutil.ClearMailpitMessages(t))
	resp, err = client.ScheduleBroadcast(map[string]interface{}{
		"workspace_id": workspace.ID,
		"id":           created.Broadcast.ID,
		"send_now":     true,
	})
	require.NoError(t, err)
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, "schedule broadcast: %s", body)

	delivered := func(t *testing.T) []time.Time {
		t.Helper()
		byRecipient, err := testutil.GetMailpitMessagesByRecipient(t, subject)
		require.NoError(t, err)
		var at []time.Time
		for _, messages := range byRecipient {
			for _, message := range messages {
				at = append(at, message.Date)
			}
		}
		return at
	}

	testutil.WaitForCondition(t, func() bool {
		if execResp, err := client.ExecutePendingTasks(10); err == nil {
			execResp.Body.Close()
		}
		return len(delivered(t)) >= 2
	}, 60*time.Second, "waiting for the window's two emails")

	// The domain would take five; the integration's window holds two.
	assert.Len(t, delivered(t), 2, "the integration's own window is the stricter limit")

	// The rest go when the window slides, still inside the domain's day.
	testutil.WaitForCondition(t, func() bool {
		if execResp, err := client.ExecutePendingTasks(10); err == nil {
			execResp.Body.Close()
		}
		return len(delivered(t)) >= 5
	}, 4*time.Minute, "waiting for the remaining emails of the broadcast")
	assert.Len(t, delivered(t), 5, "the domain's cap of five was never the one holding them")
}

// The throttle keeps its history in memory, and the app has just started: the sends the domain
// made earlier today are in message_history, not in the throttle. The cap counts them, or every
// restart would give every domain a second day. It counts the queue's sends, which are the places
// the throttle held: a transactional send from the same domain is a history row and was never one.
func TestBroadcastSenderDomainCapCountsSendsMadeBeforeTheProcessBegan(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(ctx))

	client := suite.APIClient
	factory := suite.DataFactory

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))

	tag := uuid.New().String()[:8]
	from := "news@" + tag + ".example.com"
	_, err = factory.SetupWorkspaceWithSMTPProvider(workspace.ID,
		testutil.WithIntegrationEmailProvider(domain.EmailProvider{
			Kind:               domain.EmailProviderKindSMTP,
			SMTP:               &domain.SMTPSettings{Host: "localhost", Port: 1025},
			Senders:            []domain.EmailSender{domain.NewEmailSender(from, "News")},
			RateLimitPerMinute: 6000,
		}))
	require.NoError(t, err)
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)

	// Two queue sends from the domain an hour and three hours ago; and what is not a place the
	// throttle held: one from another domain, one from this domain two days ago, and a
	// transactional send from this domain (never through the queue, never charged) two hours
	// ago. Only the first two are in the day.
	earlier := "earlier-broadcast"
	transactional := "welcome-notification"
	for _, sent := range []struct {
		from          string
		age           time.Duration
		broadcast     *string
		transactional *string
	}{
		{from: from, age: time.Hour, broadcast: &earlier},
		{from: from, age: 3 * time.Hour, broadcast: &earlier},
		{from: "news@other-" + tag + ".example.org", age: time.Hour, broadcast: &earlier},
		{from: from, age: 48 * time.Hour, broadcast: &earlier},
		{from: from, age: 2 * time.Hour, transactional: &transactional},
	} {
		_, err := factory.CreateMessageHistory(workspace.ID, func(m *domain.MessageHistory) {
			m.TemplateID = "tpl-" + uuid.New().String()[:8] // the column holds 32 characters, a UUID has 36
			m.ChannelOptions = &domain.ChannelOptions{FromAddress: sent.from}
			m.SentAt = time.Now().UTC().Add(-sent.age)
			m.BroadcastID = sent.broadcast
			m.TransactionalNotificationID = sent.transactional
		})
		require.NoError(t, err)
	}

	list, err := factory.CreateList(workspace.ID)
	require.NoError(t, err)
	for i := 0; i < 5; i++ {
		address := fmt.Sprintf("r%d@%s.example.net", i, tag)
		_, err := factory.CreateContact(workspace.ID, testutil.WithContactEmail(address))
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID,
			testutil.WithContactListEmail(address),
			testutil.WithContactListListID(list.ID),
			testutil.WithContactListStatus(domain.ContactListStatusActive))
		require.NoError(t, err)
	}
	// People whose mailboxes were checked: this test is about the daily caps, not about the share of a
	// domain's day that goes to first emails to people without a good check.
	require.NoError(t, factory.GiveContactsGoodChecks(workspace.ID))

	subject := "sender-domain-restart-" + tag
	template, err := factory.CreateTemplate(workspace.ID, testutil.WithTemplateSubject(subject))
	require.NoError(t, err)
	resp, err := client.CreateBroadcast(map[string]interface{}{
		"workspace_id": workspace.ID,
		"name":         subject,
		"audience":     map[string]interface{}{"list": list.ID},
		"test_settings": map[string]interface{}{
			"enabled":    false,
			"variations": []map[string]interface{}{{"template_id": template.ID}},
		},
	})
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode, "create broadcast: %s", body)
	var created struct {
		Broadcast struct {
			ID string `json:"id"`
		} `json:"broadcast"`
	}
	require.NoError(t, json.Unmarshal(body, &created))

	// A cap of three: two of today's are already spent.
	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx,
		`INSERT INTO sender_domains (domain, daily_cap, updated_at, updated_by) VALUES ($1, 3, NOW(), 'test')`,
		tag+".example.com")
	require.NoError(t, err)

	require.NoError(t, testutil.ClearMailpitMessages(t))
	resp, err = client.ScheduleBroadcast(map[string]interface{}{
		"workspace_id": workspace.ID,
		"id":           created.Broadcast.ID,
		"send_now":     true,
	})
	require.NoError(t, err)
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, "schedule broadcast: %s", body)

	delivered := func(t *testing.T) int {
		t.Helper()
		byRecipient, err := testutil.GetMailpitMessagesByRecipient(t, subject)
		require.NoError(t, err)
		count := 0
		for _, messages := range byRecipient {
			count += len(messages)
		}
		return count
	}
	testutil.WaitForCondition(t, func() bool {
		if execResp, err := client.ExecutePendingTasks(10); err == nil {
			execResp.Body.Close()
		}
		return delivered(t) >= 1
	}, 2*time.Minute, "waiting for the one email the day has room for")

	time.Sleep(3 * time.Second)
	if execResp, err := client.ExecutePendingTasks(10); err == nil {
		execResp.Body.Close()
	}
	assert.Equal(t, 1, delivered(t), "two of the three were sent before the app began: one is left, not three")
}

// A domain that has spent its day leaves the rest of its mail in the queue, the oldest in it.
// That backlog must not fill the batches ahead of the other domains' mail: the live domain sends
// all of its share however deep behind the backlog it sits.
func TestBroadcastSpentSenderDomainDoesNotKeepTheOthersWaiting(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(ctx))

	client := suite.APIClient
	factory := suite.DataFactory

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))

	tag := uuid.New().String()[:8]
	spent := domain.NewEmailSender("news@spent-"+tag+".example.com", "Spent")
	live := domain.NewEmailSender("news@live-"+tag+".example.com", "Live")
	live.IsDefault = false
	_, err = factory.SetupWorkspaceWithSMTPProvider(workspace.ID,
		testutil.WithIntegrationEmailProvider(domain.EmailProvider{
			Kind:               domain.EmailProviderKindSMTP,
			SMTP:               &domain.SMTPSettings{Host: "localhost", Port: 1025},
			Senders:            []domain.EmailSender{spent, live},
			RateLimitPerMinute: 6000,
		}))
	require.NoError(t, err)
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)

	// 420 recipients over a pool of 90 and 10 percent: the spent domain's 378 emails are the
	// oldest in the queue and more than a batch of 200, the live domain's 42 are every tenth.
	const recipients = 420
	list, err := factory.CreateList(workspace.ID)
	require.NoError(t, err)
	for i := 0; i < recipients; i++ {
		address := fmt.Sprintf("p%03d@recipient-%s.example.net", i, tag)
		_, err := factory.CreateContact(workspace.ID, testutil.WithContactEmail(address))
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID,
			testutil.WithContactListEmail(address),
			testutil.WithContactListListID(list.ID),
			testutil.WithContactListStatus(domain.ContactListStatusActive))
		require.NoError(t, err)
	}
	// People whose mailboxes were checked: this test is about the daily caps, not about the share of a
	// domain's day that goes to first emails to people without a good check.
	require.NoError(t, factory.GiveContactsGoodChecks(workspace.ID))

	subject := "sender-domain-backlog-" + tag
	template, err := factory.CreateTemplate(workspace.ID, testutil.WithTemplateSubject(subject))
	require.NoError(t, err)
	resp, err := client.CreateBroadcast(map[string]interface{}{
		"workspace_id": workspace.ID,
		"name":         subject,
		"audience":     map[string]interface{}{"list": list.ID},
		"test_settings": map[string]interface{}{
			"enabled": false,
			"variations": []map[string]interface{}{{
				"template_id": template.ID,
				"sender_pool": map[string]interface{}{"mode": "sequential", "senders": []map[string]interface{}{
					{"sender_id": spent.ID, "weight": 90},
					{"sender_id": live.ID, "weight": 10},
				}},
			}},
		},
	})
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode, "create broadcast: %s", body)
	var created struct {
		Broadcast struct {
			ID string `json:"id"`
		} `json:"broadcast"`
	}
	require.NoError(t, json.Unmarshal(body, &created))

	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)
	for name, limit := range map[string]int{"spent-" + tag + ".example.com": 1, "live-" + tag + ".example.com": 100} {
		_, err = db.ExecContext(ctx,
			`INSERT INTO sender_domains (domain, daily_cap, updated_at, updated_by) VALUES ($1, $2, NOW(), 'test')`, name, limit)
		require.NoError(t, err)
	}

	require.NoError(t, testutil.ClearMailpitMessages(t))
	resp, err = client.ScheduleBroadcast(map[string]interface{}{
		"workspace_id": workspace.ID,
		"id":           created.Broadcast.ID,
		"send_now":     true,
	})
	require.NoError(t, err)
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, "schedule broadcast: %s", body)

	deliveredBy := func(t *testing.T) (spentCount, liveCount int) {
		t.Helper()
		byRecipient, err := testutil.GetMailpitMessagesByRecipient(t, subject)
		require.NoError(t, err)
		for _, messages := range byRecipient {
			for _, message := range messages {
				switch domain.SenderDomainOfEmail(message.From.Address) {
				case "spent-" + tag + ".example.com":
					spentCount++
				case "live-" + tag + ".example.com":
					liveCount++
				}
			}
		}
		return spentCount, liveCount
	}
	const liveShare = recipients / 10
	testutil.WaitForCondition(t, func() bool {
		if execResp, err := client.ExecutePendingTasks(10); err == nil {
			execResp.Body.Close()
		}
		spentCount, liveCount := deliveredBy(t)
		return spentCount >= 1 && liveCount >= liveShare
	}, 3*time.Minute, "waiting for the live domain's whole share behind the spent domain's backlog")

	spentCount, liveCount := deliveredBy(t)
	assert.Equal(t, 1, spentCount, "the spent domain sent its cap and no more")
	assert.Equal(t, liveShare, liveCount, "the live domain sent all of its share")
}
