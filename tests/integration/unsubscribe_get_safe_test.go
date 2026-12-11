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
)

// TestUnsubscribeLinksAreGetSafe pins the rule the footer unsubscribe link depends on: nothing a
// link scanner, a headless renderer or a browser can do with a GET - on the link in the body, on
// the List-Unsubscribe header URL, or on the requests the notification center page makes while it
// loads - changes a subscription. Corporate scanners (Microsoft Safe Links, Proofpoint, Mimecast)
// open every link of a message; the page used to unsubscribe the contact as soon as it loaded, so
// a scanner unsubscribed players who never asked to leave. The unsubscribe itself is still two
// requests a person makes: the notification center's JSON POST (what the confirmation button
// sends) and the RFC 8058 one-click POST of the mail client's own Unsubscribe button.
//
// It runs the real server against PostgreSQL and reads the state back from the database. The
// page itself is covered by the notification center's own tests; the server never changed state
// on a GET, so these subtests guard that and pin the two POSTs that still do.
func TestUnsubscribeLinksAreGetSafe(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, func(cfg *config.Config) testutil.AppInterface {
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
	require.NoError(t, testutil.ClearMailpitMessages(t))

	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)
	secret := workspace.Settings.SecretKey

	// The list the email is for, and a second list the contact is also on: neither may change
	listA, err := factory.CreateList(workspace.ID, testutil.WithListPublic(true))
	require.NoError(t, err)
	listB, err := factory.CreateList(workspace.ID, testutil.WithListPublic(true))
	require.NoError(t, err)

	// The footer link of the email is the template's unsubscribe_url, as in every template
	content := `Hello! <a href="{{ unsubscribe_url }}">Unsubscribe</a>`
	template1, err := factory.CreateTemplate(workspace.ID, testutil.WithTemplateEmailContent(content))
	require.NoError(t, err)
	template2, err := factory.CreateTemplate(workspace.ID, testutil.WithTemplateEmailContent(content))
	require.NoError(t, err)
	broadcast, err := factory.CreateBroadcast(workspace.ID,
		testutil.WithBroadcastABTesting([]string{template1.ID, template2.ID}),
		testutil.WithBroadcastAudience(domain.AudienceSettings{List: listA.ID, ExcludeUnsubscribed: true}))
	require.NoError(t, err)

	// newContact is a contact active on both lists, and the broadcast's email to them
	newContact := func(t *testing.T) (string, *testutil.MailpitMessage) {
		t.Helper()
		email := fmt.Sprintf("qa+get-safe-%s@example.test", uuid.New().String()[:8])
		_, err := factory.CreateContact(workspace.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		for _, listID := range []string{listA.ID, listB.ID} {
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

	// state is everything an unsubscribe leaves a trace in
	type state struct {
		Statuses       map[string]domain.ContactListStatus
		MessageMarked  bool
		TimelineEvents int
	}
	stateOf := func(t *testing.T, email, messageID string) state {
		t.Helper()
		s := state{Statuses: map[string]domain.ContactListStatus{}}
		rows, err := db.QueryContext(context.Background(), `SELECT list_id, status FROM contact_lists WHERE email = $1`, email)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var listID string
			var status domain.ContactListStatus
			require.NoError(t, rows.Scan(&listID, &status))
			s.Statuses[listID] = status
		}
		require.NoError(t, rows.Err())
		require.NoError(t, db.QueryRowContext(context.Background(),
			`SELECT unsubscribed_at IS NOT NULL FROM message_history WHERE id = $1`, messageID).Scan(&s.MessageMarked))
		require.NoError(t, db.QueryRowContext(context.Background(),
			`SELECT COUNT(*) FROM contact_timeline WHERE email = $1 AND kind = 'list.unsubscribed'`, email).Scan(&s.TimelineEvents))
		return s
	}
	untouched := state{Statuses: map[string]domain.ContactListStatus{
		listA.ID: domain.ContactListStatusActive,
		listB.ID: domain.ContactListStatusActive,
	}}

	// What the page asks the server for while it loads, built from the link it was opened with
	// exactly as notification_center/src/App.tsx does
	preferencesURL := func(page url.Values) string {
		q := url.Values{
			"workspace_id": {page.Get("wid")}, "email": {page.Get("email")},
			"ut": {page.Get("ut")}, "action": {page.Get("action")}, "lid": {page.Get("lid")},
		}
		return serverURL + "/preferences?" + q.Encode()
	}

	noRedirects := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	following := &http.Client{Timeout: 10 * time.Second}
	// The user agents of what opens a mail's links without a person: link scanners, a headless
	// renderer and a command line fetch
	scanners := []string{
		"Mozilla/5.0 (compatible; Proofpoint URL Defense)",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/120.0 Safari/537.36",
		"Mimecast-URL-Protect/1.0",
		"curl/8.4.0",
	}
	get := func(t *testing.T, c *http.Client, method, target, userAgent string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, target, nil)
		require.NoError(t, err)
		req.Header.Set("User-Agent", userAgent)
		resp, err := c.Do(req)
		require.NoError(t, err)
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp
	}

	t.Run("the footer link is the notification center link old emails carry, with the list's token", func(t *testing.T) {
		email, msg := newContact(t)

		page := openDeliveredLink(t, msg, "Unsubscribe")

		// Links already in inboxes carry exactly this: the page keeps accepting it, and now asks
		assert.Equal(t, "unsubscribe", page.Get("action"))
		assert.Equal(t, listA.ID, page.Get("lid"))
		assert.Equal(t, email, page.Get("email"))
		assert.Equal(t, workspace.ID, page.Get("wid"))
		assert.NotEmpty(t, page.Get("mid"))
		assert.True(t, domain.VerifyUnsubscribeToken(secret, email, listA.ID, page.Get("ut")))
		assert.Empty(t, page.Get("email_hmac"), "the link holds no credential for the other lists")
	})

	t.Run("a scanner or headless fetch of the footer link changes nothing", func(t *testing.T) {
		email, msg := newContact(t)
		link := deliveredLinkHref(t, msg.HTML, "Unsubscribe")
		messageID := openDeliveredLink(t, msg, "Unsubscribe").Get("mid")

		for _, ua := range scanners {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				resp := get(t, following, method, link, ua)
				assert.Equal(t, "/notification-center", resp.Request.URL.Path, "%s %s lands on the notification center", method, ua)
				// And the link itself, without following where it leads
				first := get(t, noRedirects, method, link, ua)
				assert.Less(t, first.StatusCode, 500, "%s %s", method, ua)
			}
		}

		assert.Equal(t, untouched, stateOf(t, email, messageID),
			"no fetch of the link, by any scanner, unsubscribes the contact or marks the message")
	})

	t.Run("what the page asks the server while it loads changes nothing", func(t *testing.T) {
		email, msg := newContact(t)
		page := openDeliveredLink(t, msg, "Unsubscribe")

		for _, ua := range scanners {
			resp := get(t, following, http.MethodGet, preferencesURL(page), ua)
			require.Equal(t, http.StatusOK, resp.StatusCode)
			// Scanners that follow the link go on to the page's own request for the shell
			shell := get(t, following, http.MethodGet, serverURL+"/notification-center?"+page.Encode(), ua)
			assert.Less(t, shell.StatusCode, 500)
		}

		assert.Equal(t, untouched, stateOf(t, email, page.Get("mid")),
			"loading the page, and the preferences it reads, unsubscribes nobody")
	})

	t.Run("GET and HEAD on the List-Unsubscribe header URL redirect to the confirmation page and change nothing", func(t *testing.T) {
		email, msg := newContact(t)
		header := listUnsubscribeURL(t, msg)

		for _, ua := range scanners {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				resp := get(t, noRedirects, method, header.String(), ua)
				require.Equal(t, http.StatusSeeOther, resp.StatusCode, "%s %s", method, ua)
				location, err := url.Parse(resp.Header.Get("Location"))
				require.NoError(t, err)
				assert.Equal(t, "/notification-center", location.Path)
				assert.Equal(t, "confirm_unsubscribe", location.Query().Get("action"))
			}
		}

		assert.Equal(t, untouched, stateOf(t, email, header.Query().Get("mid")))
	})

	t.Run("GET and HEAD on the unsubscribe and subscribe endpoints are refused and change nothing", func(t *testing.T) {
		email, msg := newContact(t)
		page := openDeliveredLink(t, msg, "Unsubscribe")

		for _, path := range []string{"/unsubscribe", "/subscribe"} {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				query := url.Values{
					"wid": {page.Get("wid")}, "workspace_id": {page.Get("wid")}, "email": {email},
					"ut": {page.Get("ut")}, "lids": {page.Get("lid")}, "mid": {page.Get("mid")},
				}
				resp := get(t, noRedirects, method, serverURL+path+"?"+query.Encode(), "curl/8.4.0")
				assert.Equal(t, http.StatusMethodNotAllowed, resp.StatusCode, "%s %s", method, path)
			}
		}

		assert.Equal(t, untouched, stateOf(t, email, page.Get("mid")))
	})

	t.Run("the request the confirmation button sends unsubscribes that list only", func(t *testing.T) {
		email, msg := newContact(t)
		page := openDeliveredLink(t, msg, "Unsubscribe")
		require.Equal(t, untouched, stateOf(t, email, page.Get("mid")), "opening the link first leaves the contact subscribed")

		body, err := json.Marshal(map[string]interface{}{
			"wid": page.Get("wid"), "email": page.Get("email"), "ut": page.Get("ut"),
			"lids": []string{page.Get("lid")}, "mid": page.Get("mid"),
		})
		require.NoError(t, err)
		resp, err := following.Post(serverURL+"/unsubscribe", "application/json", bytes.NewReader(body))
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		assert.Equal(t, state{
			Statuses: map[string]domain.ContactListStatus{
				listA.ID: domain.ContactListStatusUnsubscribed,
				listB.ID: domain.ContactListStatusActive,
			},
			MessageMarked:  true,
			TimelineEvents: 1,
		}, stateOf(t, email, page.Get("mid")))
	})

	for _, oc := range []struct {
		name, contentType, body string
	}{
		{"url-encoded", "application/x-www-form-urlencoded", "List-Unsubscribe=One-Click"},
		{"text/plain", "text/plain", "List-Unsubscribe=One-Click"},
	} {
		t.Run("the RFC 8058 one-click POST of the mail client's button still unsubscribes: "+oc.name, func(t *testing.T) {
			email, msg := newContact(t)
			header := listUnsubscribeURL(t, msg)

			// The headers are what they were: the URL the email names and the one-click marker
			assert.Equal(t, "/unsubscribe-oneclick", header.Path)
			assert.Equal(t, serverURL, header.Scheme+"://"+header.Host)
			assert.Equal(t, []string{"List-Unsubscribe=One-Click"}, msg.Headers["List-Unsubscribe-Post"])
			assert.True(t, domain.VerifyUnsubscribeToken(secret, email, listA.ID, header.Query().Get("ut")))
			assert.Equal(t, listA.ID, header.Query().Get("lids"))

			resp := requestListUnsubscribeURL(t, http.MethodPost, header, oc.contentType, strings.NewReader(oc.body))
			require.Equal(t, http.StatusOK, resp.StatusCode)

			assert.Equal(t, state{
				Statuses: map[string]domain.ContactListStatus{
					listA.ID: domain.ContactListStatusUnsubscribed,
					listB.ID: domain.ContactListStatusActive,
				},
				MessageMarked:  true,
				TimelineEvents: 1,
			}, stateOf(t, email, header.Query().Get("mid")))
		})
	}
}
