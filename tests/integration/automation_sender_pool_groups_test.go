package integration

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// poolGroupsSenders are the senders of the pool the test sends from: two that refuse Microsoft
// recipients (the Bird-like ones) and two that take only Microsoft recipients (the UniOne kp2
// ones). Every address is distinct, so a From shows which sender took the recipient.
type poolGroupsSenders struct {
	birdA domain.EmailSender
	birdB domain.EmailSender
	kp2A  domain.EmailSender
	kp2B  domain.EmailSender
}

// setupPoolGroupsProvider makes an SMTP provider (Mailpit) with the pool's senders the
// workspace's marketing provider.
func setupPoolGroupsProvider(t *testing.T, factory *testutil.TestDataFactory, workspaceID string) poolGroupsSenders {
	t.Helper()
	senders := poolGroupsSenders{
		birdA: domain.EmailSender{ID: uuid.New().String(), Email: "bird-a@notifuse.test", Name: "Bird A"},
		birdB: domain.EmailSender{ID: uuid.New().String(), Email: "bird-b@notifuse.test", Name: "Bird B"},
		kp2A:  domain.EmailSender{ID: uuid.New().String(), Email: "kp2-a@notifuse.test", Name: "Kp2 A"},
		kp2B:  domain.EmailSender{ID: uuid.New().String(), Email: "kp2-b@notifuse.test", Name: "Kp2 B"},
	}
	_, err := factory.SetupWorkspaceWithSMTPProvider(workspaceID,
		testutil.WithIntegrationEmailProvider(domain.EmailProvider{
			Kind: domain.EmailProviderKindSMTP,
			Senders: []domain.EmailSender{
				// NewEmailSender marks its sender as the provider's default
				domain.NewEmailSender("default-sender@notifuse.test", "Default Sender"),
				senders.birdA, senders.birdB, senders.kp2A, senders.kp2B,
			},
			SMTP: &domain.SMTPSettings{
				Host: "localhost",
				Port: 1025,
			},
			RateLimitPerMinute: 2000,
		}))
	require.NoError(t, err)
	return senders
}

// poolGroupsEmailConfig is the email node's config: a random pool whose Bird-like senders
// exclude Microsoft and whose kp2 senders serve only Microsoft, the split Ops wants at 80/20.
func poolGroupsEmailConfig(templateID string, senders poolGroupsSenders) map[string]interface{} {
	return poolGroupsEmailConfigOf(templateID, senders, "random", 40, 10)
}

// poolGroupsEmailConfigOf is the same pool in the given mode, with the weight of each Bird-like
// sender and of each kp2 sender (twice each, so 2*bird + 2*kp2 must be 100).
func poolGroupsEmailConfigOf(templateID string, senders poolGroupsSenders, mode string, birdWeight, kp2Weight int) map[string]interface{} {
	bird := func(sender domain.EmailSender, weight int) map[string]interface{} {
		return map[string]interface{}{"sender_id": sender.ID, "weight": weight, "except_groups": []string{"microsoft"}}
	}
	kp2 := func(sender domain.EmailSender, weight int) map[string]interface{} {
		return map[string]interface{}{"sender_id": sender.ID, "weight": weight, "only_groups": []string{"microsoft"}}
	}
	return map[string]interface{}{
		"template_id": templateID,
		"sender_pool": map[string]interface{}{
			"mode": mode,
			"senders": []interface{}{
				bird(senders.birdA, birdWeight), bird(senders.birdB, birdWeight),
				kp2(senders.kp2A, kp2Weight), kp2(senders.kp2B, kp2Weight),
			},
		},
	}
}

// TestAutomationSenderPoolDestinationGroups is the full-stack test of a sender pool whose
// entries are limited to mailbox providers: automations.create with the group lists, the
// automation scheduler, the email queue worker, the SMTP provider, and the From of the message
// each recipient's mail carries in Mailpit.
func TestAutomationSenderPoolDestinationGroups(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, func(cfg *config.Config) testutil.AppInterface {
		return app.NewApp(cfg)
	})
	defer suite.Cleanup()

	factory := suite.DataFactory
	client := suite.APIClient

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))

	senders := setupPoolGroupsProvider(t, factory, workspace.ID)

	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()
	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(workerCtx))

	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)

	template, err := factory.CreateTemplate(workspace.ID,
		testutil.WithTemplateName("Pool groups template"),
		testutil.WithTemplateSubject("Pool groups"),
		withTemplateSender(senders.birdA))
	require.NoError(t, err)

	// The classifier is the destination throttle's rule table (domain-list based, no DNS):
	// outlook.com and hotmail.com are microsoft, gmail.com is gmail.
	microsoft := []string{
		"pool-ms-" + uuid.New().String()[:8] + "@outlook.com",
		"pool-ms-" + uuid.New().String()[:8] + "@hotmail.com",
	}
	gmail := []string{
		"pool-gm-" + uuid.New().String()[:8] + "@gmail.com",
		"pool-gm-" + uuid.New().String()[:8] + "@gmail.com",
	}

	t.Run("a Microsoft recipient is sent only by the kp2 senders and a Gmail recipient only by the Bird ones", func(t *testing.T) {
		require.NoError(t, testutil.ClearMailpitMessages(t))

		list, err := factory.CreateList(workspace.ID)
		require.NoError(t, err)
		ids := newSenderOverrideAutomationIDs()
		config := poolGroupsEmailConfig(template.ID, senders)
		createResp, err := client.CreateAutomation(senderOverrideAutomationRequest(workspace.ID, list.ID, ids, config))
		require.NoError(t, err)
		createBody, err := client.ReadBody(createResp)
		_ = createResp.Body.Close()
		require.NoError(t, err)
		require.Equal(t, http.StatusCreated, createResp.StatusCode, "create automation: %s", createBody)

		activateResp, err := client.ActivateAutomation(map[string]interface{}{
			"workspace_id":  workspace.ID,
			"automation_id": ids.automation,
		})
		require.NoError(t, err)
		activateBody, err := client.ReadBody(activateResp)
		_ = activateResp.Body.Close()
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, activateResp.StatusCode, "activate automation: %s", activateBody)

		for _, email := range append(append([]string{}, microsoft...), gmail...) {
			subscribeSenderOverrideContact(t, factory, workspace.ID, list.ID, email)
		}

		kp2Froms := map[string]bool{senders.kp2A.Email: true, senders.kp2B.Email: true}
		birdFroms := map[string]bool{senders.birdA.Email: true, senders.birdB.Email: true}
		for _, email := range microsoft {
			msg, err := waitForEmailByRecipientAddr(t, email, 30*time.Second)
			require.NoError(t, err, "the automation email should reach Mailpit: %s", email)
			assert.Contains(t, kp2Froms, msg.From.Address,
				"%s is a Microsoft recipient and must be sent by a kp2 sender, got %s", email, msg.From.Address)
		}
		for _, email := range gmail {
			msg, err := waitForEmailByRecipientAddr(t, email, 30*time.Second)
			require.NoError(t, err, "the automation email should reach Mailpit: %s", email)
			assert.Contains(t, birdFroms, msg.From.Address,
				"%s is a Gmail recipient and must be sent by a Bird sender, got %s", email, msg.From.Address)
		}
	})

	t.Run("a sequential pool splits each group between its own senders, however the groups interleave", func(t *testing.T) {
		require.NoError(t, testutil.ClearMailpitMessages(t))

		list, err := factory.CreateList(workspace.ID)
		require.NoError(t, err)
		ids := newSenderOverrideAutomationIDs()
		config := poolGroupsEmailConfigOf(template.ID, senders, "sequential", 25, 25)
		createResp, err := client.CreateAutomation(senderOverrideAutomationRequest(workspace.ID, list.ID, ids, config))
		require.NoError(t, err)
		createBody, err := client.ReadBody(createResp)
		_ = createResp.Body.Close()
		require.NoError(t, err)
		require.Equal(t, http.StatusCreated, createResp.StatusCode, "create automation: %s", createBody)

		activateResp, err := client.ActivateAutomation(map[string]interface{}{
			"workspace_id":  workspace.ID,
			"automation_id": ids.automation,
		})
		require.NoError(t, err)
		activateBody, err := client.ReadBody(activateResp)
		_ = activateResp.Body.Close()
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, activateResp.StatusCode, "activate automation: %s", activateBody)

		// Microsoft and Gmail recipients alternate, the order that gave one sender of each group
		// all of the group's sends when the groups shared one position
		const perGroup = 6
		var microsoftRecipients, gmailRecipients []string
		for i := 0; i < perGroup; i++ {
			microsoftDomain := "outlook.com"
			if i%2 == 1 {
				microsoftDomain = "hotmail.com"
			}
			microsoftRecipients = append(microsoftRecipients, "seq-ms-"+uuid.New().String()[:8]+"@"+microsoftDomain)
			gmailRecipients = append(gmailRecipients, "seq-gm-"+uuid.New().String()[:8]+"@gmail.com")
			subscribeSenderOverrideContact(t, factory, workspace.ID, list.ID, microsoftRecipients[i])
			subscribeSenderOverrideContact(t, factory, workspace.ID, list.ID, gmailRecipients[i])
		}

		fromsOf := func(recipients []string) map[string]int {
			counts := map[string]int{}
			for _, email := range recipients {
				msg, err := waitForEmailByRecipientAddr(t, email, 60*time.Second)
				require.NoError(t, err, "the automation email should reach Mailpit: %s", email)
				counts[msg.From.Address]++
			}
			return counts
		}
		assert.Equal(t, map[string]int{senders.kp2A.Email: perGroup / 2, senders.kp2B.Email: perGroup / 2}, fromsOf(microsoftRecipients),
			"the Microsoft recipients, half through each kp2 sender")
		assert.Equal(t, map[string]int{senders.birdA.Email: perGroup / 2, senders.birdB.Email: perGroup / 2}, fromsOf(gmailRecipients),
			"the Gmail recipients, half through each Bird sender")
	})

	t.Run("a pool whose group lists do not validate is refused at save", func(t *testing.T) {
		list, err := factory.CreateList(workspace.ID)
		require.NoError(t, err)
		badConfigs := []struct {
			name string
			fix  func(config map[string]interface{}) map[string]interface{}
			want string
		}{
			{"an unknown group", func(config map[string]interface{}) map[string]interface{} {
				pool := config["sender_pool"].(map[string]interface{})
				pool["senders"].([]interface{})[2].(map[string]interface{})["only_groups"] = []string{"outlook"}
				return config
			}, "only_groups names an unknown group"},
			{"both lists on one entry", func(config map[string]interface{}) map[string]interface{} {
				pool := config["sender_pool"].(map[string]interface{})
				pool["senders"].([]interface{})[0].(map[string]interface{})["only_groups"] = []string{"gmail"}
				return config
			}, "has both only_groups and except_groups"},
		}
		for _, bad := range badConfigs {
			ids := newSenderOverrideAutomationIDs()
			resp, err := client.CreateAutomation(senderOverrideAutomationRequest(workspace.ID, list.ID, ids, bad.fix(poolGroupsEmailConfig(template.ID, senders))))
			require.NoError(t, err, bad.name)
			body, err := client.ReadBody(resp)
			_ = resp.Body.Close()
			require.NoError(t, err, bad.name)
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode, "%s: body: %s", bad.name, body)
			assert.Contains(t, body, bad.want, bad.name)
		}
	})
}
