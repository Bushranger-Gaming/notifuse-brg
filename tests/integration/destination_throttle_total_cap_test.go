//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBroadcastPerDestinationThrottleCapsTheTotal sends a real broadcast through the queue
// worker and Mailpit with the throttle of 10 Dec 2026: five a window in total, each
// destination group capped inside it. The groups add up to nine places a window, and the
// engine used to grant them all; the integration's window must hold five.
func TestBroadcastPerDestinationThrottleCapsTheTotal(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()

	// Scheduled broadcasts are sent by the email queue worker, which the harness only runs
	// on request.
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
	_, err = factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationThrottle(&domain.ThrottleSettings{
		Enabled:        true,
		PerDestination: true,
		MaxPerWindow:   5,
		WindowSeconds:  60,
		GroupLimits: map[domain.DestinationGroup]int{
			domain.DestinationGroupGmail:     4,
			domain.DestinationGroupMicrosoft: 2,
			domain.DestinationGroupYahoo:     1,
			domain.DestinationGroupApple:     1,
			domain.DestinationGroupOther:     1,
		},
	}))
	require.NoError(t, err)
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)

	list, err := factory.CreateList(workspace.ID)
	require.NoError(t, err)

	// Nine contacts: four Gmail, two Microsoft, and one each of Yahoo, Apple and other, the
	// nine places the groups can make of a window.
	tag := uuid.New().String()[:8]
	recipients := []string{
		"g1@gmail.com", "g2@gmail.com", "g3@gmail.com", "g4@gmail.com",
		"m1@outlook.com", "m2@hotmail.com",
		"y1@yahoo.com", "a1@icloud.com", "o1@example.com",
	}
	for i, email := range recipients {
		// The tag goes in the local part: appended after the domain it would make every
		// address "other" and hide the per-provider groups this test is about.
		local, domainPart, _ := strings.Cut(email, "@")
		address := fmt.Sprintf("%s+%s@%s", local, tag, domainPart)
		recipients[i] = address
		_, err := factory.CreateContact(workspace.ID, testutil.WithContactEmail(address))
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID,
			testutil.WithContactListEmail(address),
			testutil.WithContactListListID(list.ID),
			testutil.WithContactListStatus(domain.ContactListStatusActive))
		require.NoError(t, err)
	}

	subject := "throttle-total-" + tag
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

	// Clear Mailpit before the send starts: cleared after it, the first window's emails
	// may already be there and get wiped.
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

	// delivered reads the emails Mailpit holds for the broadcast, oldest first.
	delivered := func(t *testing.T) []time.Time {
		t.Helper()
		byRecipient, err := testutil.GetMailpitMessagesByRecipient(t, subject)
		require.NoError(t, err)
		var at []time.Time
		for _, msgs := range byRecipient {
			for _, msg := range msgs {
				at = append(at, msg.Date)
			}
		}
		sort.Slice(at, func(i, j int) bool { return at[i].Before(at[j]) })
		return at
	}

	// The first window: five go out and no more, though every group still has places of its
	// own (Gmail has one left, Microsoft one).
	// The harness runs no task scheduler: drive the broadcast's task by hand, as the other
	// broadcast tests do, until the first window's emails are out.
	testutil.WaitForCondition(t, func() bool {
		if execResp, err := client.ExecutePendingTasks(10); err == nil {
			execResp.Body.Close()
		}
		return len(delivered(t)) >= 5
	}, 60*time.Second, "waiting for the first window's five emails")
	assert.Len(t, delivered(t), 5, "the integration's window holds five, not the nine its groups add up to")

	// The rest wait for the window to slide, and then go.
	testutil.WaitForCondition(t, func() bool {
		if execResp, err := client.ExecutePendingTasks(10); err == nil {
			execResp.Body.Close()
		}
		return len(delivered(t)) >= len(recipients)
	}, 4*time.Minute, "waiting for the remaining emails of the broadcast")

	at := delivered(t)
	require.Len(t, at, len(recipients))
	// The sixth send follows the first by a window at least: it waited for the oldest of the
	// five to leave the integration's window.
	assert.GreaterOrEqual(t, at[5].Sub(at[0]), 55*time.Second,
		"the sixth email is a window after the first, not in the same one")
}
