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
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDoubleOptInConfirmLinkIsGetSafe follows the confirmation email of a double opt-in list the way
// its recipient and the link scanners of their mail provider do. The server never confirms on a GET:
// the link opens the notification center page, which used to send the subscribe request as soon as
// it loaded, so a scanner (Microsoft Safe Links, Proofpoint, Mimecast) that opened the link
// confirmed a subscription its owner never asked for. The page now asks first; the server side is
// read back from PostgreSQL: after every fetch of the link, of what its page reads, and of the
// subscribe endpoint, the membership is still pending and its row is untouched; the request the
// page's Confirm button sends, the email HMAC the link carries and nothing else, makes it active.
func TestDoubleOptInConfirmLinkIsGetSafe(t *testing.T) {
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
	_, err = factory.SetupWorkspaceWithSMTPProvider(workspace.ID)
	require.NoError(t, err)
	serverURL := suite.ServerManager.GetURL()
	require.NoError(t, factory.SetWorkspaceCustomEndpointURL(workspace.ID, serverURL))
	require.NoError(t, testutil.ClearMailpitMessages(t))
	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	// The confirmation email names the confirmation link as every double opt-in template does
	template, err := factory.CreateTemplate(workspace.ID,
		testutil.WithTemplateSubject("Confirm your subscription"),
		testutil.WithTemplateEmailContent(`Please confirm: <a href="{{ confirm_subscription_url }}">Confirm subscription</a>`))
	require.NoError(t, err)
	list, err := factory.CreateList(workspace.ID, testutil.WithListPublic(true), testutil.WithListDoubleOptin(true),
		func(l *domain.List) {
			l.DoubleOptInTemplate = &domain.TemplateReference{ID: template.ID, Version: template.Version}
		})
	require.NoError(t, err)

	httpClient := &http.Client{Timeout: 10 * time.Second}
	noRedirects := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	scanners := []string{
		"Mozilla/5.0 (compatible; Proofpoint URL Defense)",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/120.0 Safari/537.36",
		"Mimecast-URL-Protect/1.0",
		"curl/8.4.0",
	}
	fetch := func(t *testing.T, c *http.Client, method, target, userAgent string) *http.Response {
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

	// pendingContact signs a fresh address up through the public form and returns it with the
	// confirmation email Mailpit received
	pendingContact := func(t *testing.T) (string, *testutil.MailpitMessage) {
		t.Helper()
		email := fmt.Sprintf("qa+doi-%s@example.test", uuid.New().String()[:8])
		body, err := json.Marshal(map[string]interface{}{
			"workspace_id": workspace.ID,
			"contact":      map[string]interface{}{"email": email},
			"list_ids":     []string{list.ID},
		})
		require.NoError(t, err)
		resp, err := httpClient.Post(serverURL+"/subscribe", "application/json", bytes.NewReader(body))
		require.NoError(t, err)
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, "/subscribe: %s", raw)
		msg, err := waitForEmailAndGetMessage(t, email, 20*time.Second)
		require.NoError(t, err, "the confirmation email should reach Mailpit")
		return email, msg
	}

	type membership struct {
		Status    domain.ContactListStatus
		UpdatedAt time.Time
	}
	membershipOf := func(t *testing.T, email string) membership {
		t.Helper()
		var m membership
		require.NoError(t, db.QueryRowContext(context.Background(),
			`SELECT status, updated_at FROM contact_lists WHERE email = $1 AND list_id = $2`, email, list.ID).Scan(&m.Status, &m.UpdatedAt))
		return m
	}

	t.Run("the confirmation link is the notification center link with the contact's email HMAC", func(t *testing.T) {
		email, msg := pendingContact(t)

		page := openDeliveredLink(t, msg, "Confirm subscription")

		assert.Equal(t, "confirm", page.Get("action"))
		assert.Equal(t, list.ID, page.Get("lid"))
		assert.Equal(t, email, page.Get("email"))
		assert.Equal(t, workspace.ID, page.Get("wid"))
		assert.True(t, domain.VerifyEmailHMAC(email, page.Get("email_hmac"), workspace.Settings.SecretKey))
		assert.Empty(t, page.Get("ut"), "an unsubscribe token never rides on the confirmation link")
		assert.Equal(t, domain.ContactListStatusPending, membershipOf(t, email).Status)
	})

	t.Run("a scanner or headless fetch of the link, and what the page reads, leave the contact pending", func(t *testing.T) {
		email, msg := pendingContact(t)
		link := deliveredLinkHref(t, msg.HTML, "Confirm subscription")
		before := membershipOf(t, email)
		require.Equal(t, domain.ContactListStatusPending, before.Status)
		page := openDeliveredLink(t, msg, "Confirm subscription")

		for _, ua := range scanners {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				resp := fetch(t, httpClient, method, link, ua)
				assert.Equal(t, "/notification-center", resp.Request.URL.Path, "%s %s", method, ua)
				assert.Less(t, fetch(t, noRedirects, method, link, ua).StatusCode, 500, "%s %s", method, ua)
			}
			// What the page asks the server for while it loads, from the link's own parameters
			preferences := url.Values{
				"workspace_id": {page.Get("wid")}, "email": {email}, "email_hmac": {page.Get("email_hmac")},
				"action": {"confirm"}, "lid": {page.Get("lid")},
			}
			resp := fetch(t, httpClient, http.MethodGet, serverURL+"/preferences?"+preferences.Encode(), ua)
			require.Equal(t, http.StatusOK, resp.StatusCode)
			// And the subscribe endpoint, which only a POST reaches
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				query := url.Values{"workspace_id": {page.Get("wid")}, "email": {email}, "email_hmac": {page.Get("email_hmac")}, "list_ids": {list.ID}}
				assert.Equal(t, http.StatusMethodNotAllowed,
					fetch(t, noRedirects, method, serverURL+"/subscribe?"+query.Encode(), ua).StatusCode)
			}
		}

		assert.Equal(t, before, membershipOf(t, email), "no fetch of the link, by any scanner, confirms the subscription or touches the row")
	})

	t.Run("the request the Confirm button sends makes the membership active, and only it", func(t *testing.T) {
		email, msg := pendingContact(t)
		page := openDeliveredLink(t, msg, "Confirm subscription")
		require.Equal(t, domain.ContactListStatusPending, membershipOf(t, email).Status, "opening the link first leaves the contact pending")

		body, err := json.Marshal(map[string]interface{}{
			"workspace_id": page.Get("wid"),
			"contact":      map[string]interface{}{"id": "", "email": page.Get("email"), "email_hmac": page.Get("email_hmac")},
			"list_ids":     []string{page.Get("lid")},
		})
		require.NoError(t, err)
		resp, err := httpClient.Post(serverURL+"/subscribe", "application/json", bytes.NewReader(body))
		require.NoError(t, err)
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, "/subscribe: %s", raw)

		assert.Equal(t, domain.ContactListStatusActive, membershipOf(t, email).Status)
	})
}
