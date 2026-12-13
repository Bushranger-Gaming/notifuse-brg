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

	"github.com/google/uuid"
	"github.com/lithammer/shortuuid/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/tests/testutil"
)

// The unchecked share from an import to the mail server: of a sender domain's 40 emails a day at most
// two (5%) go to people nobody checked, whether a broadcast or a flow writes to them, the checked people
// behind them all get theirs, and somebody who gets a good check while waiting is let go by the refresh.
func TestUncheckedShare_FromImportToMailServer(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()
	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(ctx))
	factory, client := suite.DataFactory, suite.APIClient

	const checkedPeople, importedPeople, share = 8, 12, 2

	for _, kind := range []string{"broadcast", "flow"} {
		t.Run(kind, func(t *testing.T) {
			user, err := factory.CreateUser()
			require.NoError(t, err)
			workspace, err := factory.CreateWorkspace()
			require.NoError(t, err)
			require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))
			tag := uuid.New().String()[:8]
			senderDomain := tag + ".example.com"
			_, err = factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
				Kind:               domain.EmailProviderKindSMTP,
				SMTP:               &domain.SMTPSettings{Host: "localhost", Port: 1025},
				Senders:            []domain.EmailSender{{ID: uuid.New().String(), Email: "news@" + senderDomain, Name: "News", IsDefault: true}},
				RateLimitPerMinute: 6000,
			}))
			require.NoError(t, err)
			require.NoError(t, client.Login(user.Email, "password"))
			client.SetWorkspaceID(workspace.ID)
			db, err := factory.GetWorkspaceDB(workspace.ID)
			require.NoError(t, err)
			_, err = db.ExecContext(ctx, `INSERT INTO sender_domains (domain, daily_cap, updated_at, updated_by) VALUES ($1, 40, NOW(), 'test')`, senderDomain)
			require.NoError(t, err)

			list, err := factory.CreateList(workspace.ID)
			require.NoError(t, err)
			subject := "unchecked-share-" + tag
			template, err := factory.CreateTemplate(workspace.ID, testutil.WithTemplateSubject(subject))
			require.NoError(t, err)

			call := func(resp *http.Response, err error, want int) []byte {
				t.Helper()
				require.NoError(t, err)
				defer func() { _ = resp.Body.Close() }()
				body, _ := io.ReadAll(resp.Body)
				require.Equal(t, want, resp.StatusCode, "%s", body)
				return body
			}
			fill := func() {
				var imported []map[string]interface{}
				for i := 0; i < importedPeople; i++ {
					imported = append(imported, map[string]interface{}{"email": fmt.Sprintf("imported%02d-%s@example.net", i, tag)})
				}
				resp, err := client.BatchImportContacts(imported, []string{list.ID})
				call(resp, err, http.StatusOK)
				for i := 0; i < checkedPeople; i++ {
					address := fmt.Sprintf("checked%02d-%s@example.net", i, tag)
					_, err := factory.CreateContact(workspace.ID, testutil.WithContactEmail(address))
					require.NoError(t, err)
					_, err = factory.CreateContactList(workspace.ID, testutil.WithContactListEmail(address),
						testutil.WithContactListListID(list.ID), testutil.WithContactListStatus(domain.ContactListStatusActive))
					require.NoError(t, err)
				}
			}
			require.NoError(t, testutil.ClearMailpitMessages(t))

			if kind == "broadcast" {
				fill()
				resp, err := client.CreateBroadcast(map[string]interface{}{
					"workspace_id": workspace.ID, "name": subject, "audience": map[string]interface{}{"list": list.ID},
					"test_settings": map[string]interface{}{"enabled": false, "variations": []map[string]interface{}{{"template_id": template.ID}}},
				})
				var created struct {
					Broadcast struct {
						ID string `json:"id"`
					} `json:"broadcast"`
				}
				require.NoError(t, json.Unmarshal(call(resp, err, http.StatusCreated), &created))
				resp, err = client.ScheduleBroadcast(map[string]interface{}{"workspace_id": workspace.ID, "id": created.Broadcast.ID, "send_now": true})
				call(resp, err, http.StatusOK)
			} else {
				automationID, triggerID, emailID := shortuuid.New(), shortuuid.New(), shortuuid.New()
				resp, err := client.CreateAutomation(map[string]interface{}{
					"workspace_id": workspace.ID,
					"automation": map[string]interface{}{
						"id": automationID, "workspace_id": workspace.ID, "name": subject, "status": "draft", "list_id": list.ID, "category": "Cold",
						"trigger":      map[string]interface{}{"event_kind": "list.subscribed", "list_id": list.ID, "frequency": "once"},
						"root_node_id": triggerID,
						"nodes": []map[string]interface{}{
							{"id": triggerID, "automation_id": automationID, "type": "trigger", "config": map[string]interface{}{},
								"next_node_id": emailID, "position": map[string]interface{}{"x": 0, "y": 0}},
							{"id": emailID, "automation_id": automationID, "type": "email", "config": map[string]interface{}{"template_id": template.ID},
								"position": map[string]interface{}{"x": 0, "y": 100}},
						},
						"stats": map[string]interface{}{"enrolled": 0, "completed": 0, "exited": 0, "failed": 0},
					},
				})
				call(resp, err, http.StatusCreated)
				resp, err = client.ActivateAutomation(map[string]interface{}{"workspace_id": workspace.ID, "automation_id": automationID})
				call(resp, err, http.StatusOK)
				fill()
			}

			waiting := func() (marked, all int) {
				require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FILTER (WHERE unchecked_first), COUNT(*) FROM email_queue`).Scan(&marked, &all))
				return marked, all
			}
			got := func() (checked, imported int) {
				byRecipient, err := testutil.GetMailpitMessagesByRecipient(t, subject)
				require.NoError(t, err)
				for recipient, messages := range byRecipient {
					if recipient[:3] == "che" {
						checked += len(messages)
					} else {
						imported += len(messages)
					}
				}
				return checked, imported
			}
			run := func() {
				if resp, err := client.ExecutePendingTasks(10); err == nil {
					_ = resp.Body.Close()
				}
			}

			testutil.WaitForCondition(t, func() bool {
				run()
				marked, all := waiting()
				checked, imported := got()
				return checked == checkedPeople && imported == share && marked == importedPeople-share && all == marked
			}, 90*time.Second, "every checked person and two of the imported ones get the email, the other ten wait with the mark")

			// They stay waiting: nothing more goes in the next rounds.
			time.Sleep(5 * time.Second)
			checked, imported := got()
			assert.Equal(t, checkedPeople, checked)
			assert.Equal(t, share, imported, "5% of 40")

			// Three of those waiting get a good check; the worker's own refresh comes every five minutes,
			// here it is asked for at once.
			rows, err := db.QueryContext(ctx, `SELECT contact_email FROM email_queue WHERE unchecked_first ORDER BY id LIMIT 3`)
			require.NoError(t, err)
			var checks []domain.EmailCheckWrite
			for rows.Next() {
				var address string
				require.NoError(t, rows.Scan(&address))
				checks = append(checks, domain.EmailCheckWrite{Email: address, Status: domain.EmailCheckStatusValid, Source: "test", At: time.Now().UTC()})
			}
			require.NoError(t, rows.Close())
			_, err = factory.ContactRepository().SetEmailChecks(ctx, workspace.ID, checks)
			require.NoError(t, err)
			store, ok := repository.NewEmailQueueRepository(factory.WorkspaceRepository()).(domain.UncheckedFirstStore)
			require.True(t, ok)
			changed, _, err := store.RefreshUncheckedFirst(ctx, workspace.ID, []string{"Welcome"}, "", 1000)
			require.NoError(t, err)
			assert.EqualValues(t, 3, changed)
			testutil.WaitForCondition(t, func() bool {
				run()
				_, imported := got()
				return imported == share+3
			}, 60*time.Second, "the three who got a good check get their email")
			marked, all := waiting()
			assert.Equal(t, importedPeople-share-3, marked)
			assert.Equal(t, marked, all)
		})
	}
}
