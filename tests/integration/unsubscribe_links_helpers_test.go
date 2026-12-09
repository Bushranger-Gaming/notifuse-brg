package integration

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/require"
)

// linksTemplateContent is a template body that carries both links a contact can be sent: the
// list's unsubscribe link, which holds the list-scoped token (ut) and nothing more, and the
// notification center link, which holds the email HMAC that opens every list. A template that
// uses only unsubscribe_url puts no all-lists credential in the email; the second link is for
// the tests of what that credential can still do (the preferences page), whose HMAC they take
// from the delivered email like a contact would.
const linksTemplateContent = `Hello! <a href="{{ unsubscribe_url }}">Unsubscribe</a> | <a href="{{ notification_center_url }}">Manage preferences</a>`

// openDeliveredLink opens the in-body link with this text as a browser does, following the
// tracking redirect, and returns the query string of the notification center page it lands on.
func openDeliveredLink(t *testing.T, msg *testutil.MailpitMessage, text string) url.Values {
	t.Helper()
	link := deliveredLinkHref(t, msg.HTML, text)
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Get(link)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, "/notification-center", resp.Request.URL.Path, "the link opens the notification center")
	return resp.Request.URL.Query()
}
