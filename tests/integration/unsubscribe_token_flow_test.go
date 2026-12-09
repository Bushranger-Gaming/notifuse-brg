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
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/html"
)

// TestUnsubscribeTokenFlow follows the unsubscribe links of a delivered broadcast the way their
// recipients do, and checks that each one changes the one list the email was sent for and
// nothing else. The email carries the list-scoped token (ut), never the email HMAC that opens
// every list: a contact on three lists unsubscribes from one, through the in-body link and the
// notification center's request, and through the List-Unsubscribe header's one-click POST.
// The status, the message, the timeline and the webhook deliveries are read from PostgreSQL.
// The token is then used against everything it must not reach: another list, another address,
// "all", combined with an HMAC, and the preferences page.
func TestUnsubscribeTokenFlow(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, func(cfg *config.Config) testutil.AppInterface {
		// The webhook subscription below targets a placeholder URL; nothing delivers it, the
		// queued deliveries are read instead
		cfg.Webhook.AllowPrivateDeliveryHosts = true
		return app.NewApp(cfg)
	})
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
	_, err = factory.SetupWorkspaceWithSMTPProvider(workspace.ID)
	require.NoError(t, err)
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)

	serverURL := suite.ServerManager.GetURL()
	require.NoError(t, factory.SetWorkspaceCustomEndpointURL(workspace.ID, serverURL))

	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)
	secret := workspace.Settings.SecretKey

	// The list the broadcast is for is private, so the page that names it must do so without
	// listing it among the public ones; the other two are a public and a private list the
	// contact is also on
	listA, err := factory.CreateList(workspace.ID)
	require.NoError(t, err)
	require.False(t, listA.IsPublic)
	listB, err := factory.CreateList(workspace.ID, testutil.WithListPublic(true))
	require.NoError(t, err)
	listC, err := factory.CreateList(workspace.ID)
	require.NoError(t, err)
	allLists := []string{listA.ID, listB.ID, listC.ID}

	template1, err := factory.CreateTemplate(workspace.ID, testutil.WithTemplateEmailContent(`Hello! <a href="{{ unsubscribe_url }}">Unsubscribe</a>`))
	require.NoError(t, err)
	template2, err := factory.CreateTemplate(workspace.ID, testutil.WithTemplateEmailContent(`Hello! <a href="{{ unsubscribe_url }}">Unsubscribe</a>`))
	require.NoError(t, err)
	broadcast, err := factory.CreateBroadcast(workspace.ID,
		testutil.WithBroadcastABTesting([]string{template1.ID, template2.ID}),
		testutil.WithBroadcastAudience(domain.AudienceSettings{List: listA.ID, ExcludeUnsubscribed: true}))
	require.NoError(t, err)

	subscriptionID := createZapierSubscription(t, suite, workspace.ID, "unsubscribe token flow",
		"https://hooks.example.com/unsubscribe-token", []string{"list.unsubscribed"}, allLists, nil)

	httpClient := &http.Client{Timeout: 10 * time.Second}

	// newContact is a contact active on all three lists, and the broadcast's email to them
	newContact := func(t *testing.T) (string, *testutil.MailpitMessage) {
		t.Helper()
		email := fmt.Sprintf("token-flow-%s@example.com", uuid.New().String()[:8])
		_, err := factory.CreateContact(workspace.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		for _, listID := range allLists {
			_, err := factory.CreateContactList(workspace.ID, testutil.WithContactListEmail(email),
				testutil.WithContactListListID(listID), testutil.WithContactListStatus(domain.ContactListStatusActive))
			require.NoError(t, err)
		}
		resp, err := client.SendBroadcastToIndividual(map[string]interface{}{
			"workspace_id": workspace.ID, "broadcast_id": broadcast.ID,
			"recipient_email": email, "template_id": template1.ID,
		})
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, "send: %s", body)
		msg, err := waitForEmailAndGetMessage(t, email, 20*time.Second)
		require.NoError(t, err, "the email should reach Mailpit")
		return email, msg
	}

	statuses := func(t *testing.T, email string) map[string]domain.ContactListStatus {
		t.Helper()
		out := map[string]domain.ContactListStatus{}
		rows, err := db.QueryContext(context.Background(), `SELECT list_id, status FROM contact_lists WHERE email = $1`, email)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var listID string
			var status domain.ContactListStatus
			require.NoError(t, rows.Scan(&listID, &status))
			out[listID] = status
		}
		require.NoError(t, rows.Err())
		return out
	}
	// onlyA is what every successful unsubscribe leaves: the email's list ended, the others kept
	onlyA := map[string]domain.ContactListStatus{
		listA.ID: domain.ContactListStatusUnsubscribed,
		listB.ID: domain.ContactListStatusActive,
		listC.ID: domain.ContactListStatusActive,
	}
	untouched := map[string]domain.ContactListStatus{
		listA.ID: domain.ContactListStatusActive,
		listB.ID: domain.ContactListStatusActive,
		listC.ID: domain.ContactListStatusActive,
	}
	messageMarked := func(t *testing.T, messageID string) bool {
		t.Helper()
		var marked bool
		require.NoError(t, db.QueryRowContext(context.Background(),
			`SELECT unsubscribed_at IS NOT NULL FROM message_history WHERE id = $1`, messageID).Scan(&marked))
		return marked
	}
	timelineCount := func(t *testing.T, email, listID string) int {
		t.Helper()
		var n int
		require.NoError(t, db.QueryRowContext(context.Background(),
			`SELECT COUNT(*) FROM contact_timeline WHERE email = $1 AND kind = 'list.unsubscribed' AND entity_id = $2`,
			email, listID).Scan(&n))
		return n
	}
	// requireOnlyListAEnded checks every place the unsubscribe leaves a trace
	requireOnlyListAEnded := func(t *testing.T, email, messageID string) {
		t.Helper()
		assert.Equal(t, onlyA, statuses(t, email), "the list of the email ended, the others did not")
		assert.True(t, messageMarked(t, messageID), "the message records the unsubscribe")
		assert.Equal(t, 1, timelineCount(t, email, listA.ID), "the timeline records it for that list")
		assert.Zero(t, timelineCount(t, email, listB.ID)+timelineCount(t, email, listC.ID), "and for no other")
		deliveries := b24Deliveries(t, db, subscriptionID, email)
		require.Len(t, deliveries, 1, "one list.unsubscribed webhook delivery")
		assert.Equal(t, "list.unsubscribed", deliveries[0].eventType)
	}

	post := func(t *testing.T, path string, payload map[string]interface{}) int {
		t.Helper()
		body, err := json.Marshal(payload)
		require.NoError(t, err)
		resp, err := httpClient.Post(serverURL+path, "application/json", bytes.NewReader(body))
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	oneClick := func(t *testing.T, u *url.URL) int {
		t.Helper()
		resp := requestListUnsubscribeURL(t, http.MethodPost, u, "application/x-www-form-urlencoded", strings.NewReader("List-Unsubscribe=One-Click"))
		return resp.StatusCode
	}

	t.Run("the email holds the list's token and no credential for the other lists", func(t *testing.T) {
		email, msg := newContact(t)

		header := listUnsubscribeURL(t, msg).Query()
		assert.True(t, domain.VerifyUnsubscribeToken(secret, email, listA.ID, header.Get("ut")), "a token minted for this address and list")
		assert.Empty(t, header.Get("email_hmac"))
		assert.Equal(t, listA.ID, header.Get("lids"))

		// Every link of the body, opened as a browser does
		hrefs := deliveredHrefs(t, msg.HTML)
		require.NotEmpty(t, hrefs)
		for _, href := range hrefs {
			resp, err := httpClient.Get(href)
			require.NoError(t, err)
			_ = resp.Body.Close()
			assert.Empty(t, resp.Request.URL.Query().Get("email_hmac"), "link %s opens a page with the email HMAC", href)
		}
		assert.Equal(t, untouched, statuses(t, email), "opening the links changes nothing")
	})

	t.Run("the in-body link, then the notification center's request, ends that list only", func(t *testing.T) {
		email, msg := newContact(t)
		page := openDeliveredLink(t, msg, "Unsubscribe")
		assert.Equal(t, "unsubscribe", page.Get("action"))
		assert.Equal(t, listA.ID, page.Get("lid"))
		assert.True(t, domain.VerifyUnsubscribeToken(secret, email, listA.ID, page.Get("ut")))
		assert.Empty(t, page.Get("email_hmac"))
		require.Equal(t, untouched, statuses(t, email), "opening the link unsubscribes nobody")

		code := post(t, "/unsubscribe", map[string]interface{}{
			"wid": page.Get("wid"), "email": page.Get("email"), "ut": page.Get("ut"),
			"lids": []string{page.Get("lid")}, "mid": page.Get("mid"),
		})
		require.Equal(t, http.StatusOK, code)

		requireOnlyListAEnded(t, email, page.Get("mid"))
	})

	t.Run("the one-click POST of the List-Unsubscribe header ends that list only", func(t *testing.T) {
		email, msg := newContact(t)
		header := listUnsubscribeURL(t, msg)

		require.Equal(t, http.StatusOK, oneClick(t, header))

		requireOnlyListAEnded(t, email, header.Query().Get("mid"))
	})

	t.Run("the token reaches no other list, no other address and not 'all'", func(t *testing.T) {
		email, msg := newContact(t)
		other, _ := newContact(t)
		header := listUnsubscribeURL(t, msg)
		token, mid := header.Query().Get("ut"), header.Query().Get("mid")
		wid := header.Query().Get("wid")

		// Another list of the same contact, through the notification center's request and through
		// the one-click URL with its list edited
		assert.Equal(t, http.StatusUnauthorized, post(t, "/unsubscribe", map[string]interface{}{
			"wid": wid, "email": email, "ut": token, "lids": []string{listB.ID}, "mid": mid,
		}))
		edited := *header
		query := edited.Query()
		query.Set("lids", listC.ID)
		edited.RawQuery = query.Encode()
		assert.Equal(t, http.StatusUnauthorized, oneClick(t, &edited))

		// Another address, with this contact's token
		assert.Equal(t, http.StatusUnauthorized, post(t, "/unsubscribe", map[string]interface{}{
			"wid": wid, "email": other, "ut": token, "lids": []string{listA.ID}, "mid": mid,
		}))
		editedAddress := *header
		query = editedAddress.Query()
		query.Set("email", other)
		editedAddress.RawQuery = query.Encode()
		assert.Equal(t, http.StatusUnauthorized, oneClick(t, &editedAddress))

		// Every list at once, and the token next to an HMAC, which makes the request ambiguous
		assert.Equal(t, http.StatusBadRequest, post(t, "/unsubscribe", map[string]interface{}{
			"wid": wid, "email": email, "ut": token, "all": true, "mid": mid,
		}))
		assert.Equal(t, http.StatusBadRequest, post(t, "/unsubscribe", map[string]interface{}{
			"wid": wid, "email": email, "ut": token, "email_hmac": domain.ComputeEmailHMAC(email, secret),
			"lids": []string{listA.ID}, "mid": mid,
		}))
		// The token is not a credential for several lists either
		assert.Equal(t, http.StatusBadRequest, post(t, "/unsubscribe", map[string]interface{}{
			"wid": wid, "email": email, "ut": token, "lids": []string{listA.ID, listB.ID}, "mid": mid,
		}))

		assert.Equal(t, untouched, statuses(t, email), "nothing happened to the contact")
		assert.Equal(t, untouched, statuses(t, other), "nor to the other address")
		assert.False(t, messageMarked(t, mid))
		assert.Zero(t, timelineCount(t, email, listA.ID)+timelineCount(t, email, listB.ID)+timelineCount(t, email, listC.ID))
	})

	t.Run("the page the token opens is cut to its list, and names it though it is private", func(t *testing.T) {
		email, msg := newContact(t)
		header := listUnsubscribeURL(t, msg).Query()

		query := url.Values{
			"workspace_id": {header.Get("wid")}, "email": {email}, "ut": {header.Get("ut")},
			"lid": {listA.ID}, "action": {"unsubscribe"},
		}
		resp, err := httpClient.Get(serverURL + "/preferences?" + query.Encode())
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, "preferences: %s", body)

		var preferences struct {
			PublicLists []struct {
				ID string `json:"id"`
			} `json:"public_lists"`
			ContactLists []struct {
				ListID string `json:"list_id"`
			} `json:"contact_lists"`
			UnsubscribeList *struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"unsubscribe_list"`
		}
		require.NoError(t, json.Unmarshal(body, &preferences))
		require.Len(t, preferences.ContactLists, 1)
		assert.Equal(t, listA.ID, preferences.ContactLists[0].ListID, "the one list the token names")
		assert.Empty(t, preferences.PublicLists, "the public list the contact is also on is not shown")
		require.NotNil(t, preferences.UnsubscribeList)
		assert.Equal(t, listA.ID, preferences.UnsubscribeList.ID)
		assert.Equal(t, listA.Name, preferences.UnsubscribeList.Name, "the private list's name resolves for the contact")
		assert.NotContains(t, string(body), listC.ID, "the private list nobody asked about is not even named")

		// The same token, edited to name another list, opens nothing
		query.Set("lid", listB.ID)
		resp, err = httpClient.Get(serverURL + "/preferences?" + query.Encode())
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	})
}

// deliveredHrefs returns every href of a delivered HTML body, with entities decoded as a mail
// client decodes them.
func deliveredHrefs(t *testing.T, body string) []string {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(body))
	require.NoError(t, err)
	var hrefs []string
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "a" {
			for _, attr := range n.Attr {
				if attr.Key == "href" && strings.HasPrefix(attr.Val, "http") {
					hrefs = append(hrefs, attr.Val)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return hrefs
}
