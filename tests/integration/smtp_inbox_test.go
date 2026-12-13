package integration

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/http"
	"net/mail"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	shortuuid "github.com/lithammer/shortuuid/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSMTPInbox reads the RAW message the mail catcher got for a flow, a broadcast and a
// transactional email with an attachment, the way Gmail reads it: a text part before the HTML,
// the unsubscribe link readable in the text, a Message-ID in the sender's domain, the one-click
// headers kept, and the platform's own tracking switched off only where the integration says so.
func TestSMTPInbox(t *testing.T) {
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
	integration, err := factory.SetupWorkspaceWithSMTPProvider(workspace.ID)
	require.NoError(t, err)
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)
	require.NoError(t, factory.SetWorkspaceCustomEndpointURL(workspace.ID, suite.ServerManager.GetURL()))

	// The body of every template: a text, an ordinary link and the unsubscribe link.
	const body = `<p>Hello there.</p><p><a href="https://example.com/docs">Read the docs</a></p>` +
		`<p><a href="{{ unsubscribe_url }}">Unsubscribe</a></p>`
	templateReplyTo := "" // what the templates made from here on name
	newTemplate := func(t *testing.T) *domain.Template {
		t.Helper()
		template, err := factory.CreateTemplate(workspace.ID, testutil.WithTemplateEmailContent(body))
		require.NoError(t, err)
		require.Equal(t, "marketing", template.Category)
		if templateReplyTo != "" {
			db, err := factory.GetWorkspaceDB(workspace.ID)
			require.NoError(t, err)
			_, err = db.Exec(`UPDATE templates SET email = jsonb_set(email, '{reply_to}', to_jsonb($1::text)) WHERE id = $2`, templateReplyTo, template.ID)
			require.NoError(t, err)
		}
		return template
	}

	// sendFlow runs an automation (custom event, then an email) for a new subscriber.
	sendFlow := func(t *testing.T) string {
		t.Helper()
		list, err := factory.CreateList(workspace.ID)
		require.NoError(t, err)
		template := newTemplate(t)
		automationID, triggerID, emailID := shortuuid.New(), shortuuid.New(), shortuuid.New()
		eventName := "smtp_inbox_" + uuid.New().String()[:8]
		resp, err := client.CreateAutomation(map[string]interface{}{
			"workspace_id": workspace.ID,
			"automation": map[string]interface{}{
				"id": automationID, "workspace_id": workspace.ID, "name": "SMTP inbox", "status": "draft", "list_id": list.ID,
				"trigger":      map[string]interface{}{"event_kind": "custom_event", "custom_event_name": eventName, "frequency": "every_time"},
				"root_node_id": triggerID,
				"nodes": []map[string]interface{}{
					{"id": triggerID, "automation_id": automationID, "type": "trigger", "config": map[string]interface{}{}, "next_node_id": emailID, "position": map[string]interface{}{"x": 0, "y": 0}},
					{"id": emailID, "automation_id": automationID, "type": "email", "config": map[string]interface{}{"template_id": template.ID}, "position": map[string]interface{}{"x": 0, "y": 100}},
				},
				"stats": map[string]interface{}{"enrolled": 0, "completed": 0, "exited": 0, "failed": 0},
			},
		})
		require.NoError(t, err)
		payload, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusCreated, resp.StatusCode, "create automation: %s", payload)
		resp, err = client.ActivateAutomation(map[string]interface{}{"workspace_id": workspace.ID, "automation_id": automationID})
		require.NoError(t, err)
		payload, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, "activate automation: %s", payload)

		email := fmt.Sprintf("inbox-flow-%s@example.com", uuid.New().String()[:8])
		_, err = factory.CreateContact(workspace.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID, testutil.WithContactListEmail(email),
			testutil.WithContactListListID(list.ID), testutil.WithContactListStatus(domain.ContactListStatusActive))
		require.NoError(t, err)
		require.NoError(t, factory.CreateCustomEvent(workspace.ID, email, eventName, map[string]interface{}{}))
		return email
	}

	// sendBroadcast schedules a broadcast to a new subscriber and lets the queue deliver it.
	sendBroadcast := func(t *testing.T) string {
		t.Helper()
		list, err := factory.CreateList(workspace.ID)
		require.NoError(t, err)
		contact, err := factory.CreateContact(workspace.ID)
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID, testutil.WithContactListEmail(contact.Email),
			testutil.WithContactListListID(list.ID), testutil.WithContactListStatus(domain.ContactListStatusActive))
		require.NoError(t, err)
		template := newTemplate(t)
		broadcast, err := factory.CreateBroadcast(workspace.ID, testutil.WithBroadcastAudience(domain.AudienceSettings{
			List: list.ID, ExcludeUnsubscribed: true,
		}))
		require.NoError(t, err)
		broadcast.TestSettings.Variations[0].TemplateID = template.ID
		resp, err := client.UpdateBroadcast(map[string]interface{}{
			"workspace_id": workspace.ID, "id": broadcast.ID, "name": broadcast.Name,
			"audience": broadcast.Audience, "schedule": broadcast.Schedule, "test_settings": broadcast.TestSettings,
		})
		require.NoError(t, err)
		_ = resp.Body.Close()
		resp, err = client.ScheduleBroadcast(map[string]interface{}{"workspace_id": workspace.ID, "id": broadcast.ID, "send_now": true})
		require.NoError(t, err)
		_ = resp.Body.Close()
		_, err = testutil.WaitForBroadcastStatusWithExecution(t, client, broadcast.ID, []string{"processed", "completed"}, 60*time.Second)
		require.NoError(t, err)
		return contact.Email
	}

	// sendTransactional sends a transactional email with one attachment.
	notification, err := factory.CreateTransactionalNotification(workspace.ID,
		testutil.WithTransactionalNotificationID("smtp-inbox"),
		testutil.WithTransactionalNotificationChannels(domain.ChannelTemplates{
			domain.TransactionalChannelEmail: domain.ChannelTemplate{TemplateID: newTemplate(t).ID, Settings: map[string]interface{}{}},
		}))
	require.NoError(t, err)
	sendTransactional := func(t *testing.T) string {
		t.Helper()
		email := fmt.Sprintf("inbox-tx-%s@example.com", uuid.New().String()[:8])
		resp, err := client.SendTransactionalNotification(map[string]interface{}{
			"id":       notification.ID,
			"contact":  map[string]interface{}{"email": email},
			"channels": []string{"email"},
			"email_options": map[string]interface{}{
				"attachments": []map[string]interface{}{{
					"filename": "terms.txt", "content": "SGVsbG8gV29ybGQh", "content_type": "text/plain", "disposition": "attachment",
				}},
			},
		})
		require.NoError(t, err)
		payload, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, "transactional: %s", payload)
		return email
	}

	// setProvider saves the integration through the API, as the console does: the stored
	// provider, with the fields the test names changed. platform and tracking are left out of the
	// body when nil, which is what keeps the stored value.
	setProvider := func(t *testing.T, platform, tracking *string) (int, string) {
		t.Helper()
		stored := storedIntegration(t, client, workspace.ID, integration.ID)
		provider, ok := stored["email_provider"].(map[string]interface{})
		require.True(t, ok)
		delete(provider, "platform")
		delete(provider, "provider_tracking")
		if platform != nil {
			provider["platform"] = *platform
		}
		if tracking != nil {
			provider["provider_tracking"] = *tracking
		}
		resp, err := client.Post("/api/workspaces.updateIntegration", map[string]interface{}{
			"workspace_id": workspace.ID, "integration_id": integration.ID, "name": "Mailpit SMTP", "provider": provider,
		})
		require.NoError(t, err)
		payload, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, string(payload)
	}
	mustSetProvider := func(t *testing.T, platform, tracking *string) {
		t.Helper()
		status, payload := setProvider(t, platform, tracking)
		require.Equal(t, http.StatusOK, status, payload)
	}
	str := func(s string) *string { return &s }

	// delivered waits for the email and reads its raw source from the catcher.
	delivered := func(t *testing.T, to string) rawEmail {
		t.Helper()
		msg, err := waitForEmailAndGetMessage(t, to, 30*time.Second)
		require.NoError(t, err, "the email must reach the mail catcher")
		raw, err := testutil.GetMailpitMessageRaw(t, msg.ID)
		require.NoError(t, err)
		return parseRawEmail(t, raw)
	}

	// shape is what every SMTP email now looks like, whatever sent it.
	shape := func(t *testing.T, e rawEmail, wantTypes []string) {
		t.Helper()
		assert.Equal(t, wantTypes, e.root.types(), "the parts, in order")
		alt := e.root.find("multipart/alternative")
		require.NotNil(t, alt, "a multipart/alternative")
		require.Len(t, alt.children, 2)
		assert.Equal(t, "text/plain", alt.children[0].contentType, "the text first")
		assert.Equal(t, "text/html", alt.children[1].contentType, "the HTML last")

		text, htmlBody := alt.children[0].body, alt.children[1].body
		assert.Contains(t, text, "Hello there.")
		assert.NotContains(t, text, "<", "no markup in the text")

		// The ordinary link: the same address in both parts.
		docs := deliveredLinkHref(t, htmlBody, "Read the docs")
		assert.Contains(t, strings.Split(text, "\n"), "Read the docs: "+docs, "a line of its own")

		// Message-ID: the message's own id at the domain of the From address.
		from, err := mail.ParseAddress(e.header.Get("From"))
		require.NoError(t, err)
		fromDomain := from.Address[strings.LastIndex(from.Address, "@")+1:]
		messageID := e.header.Get("X-Message-ID")
		require.NotEmpty(t, messageID)
		assert.Equal(t, "<"+messageID+"@"+fromDomain+">", e.header.Get("Message-ID"))
		assert.Equal(t, 1, len(textproto.MIMEHeader(e.header)["Message-Id"]), "one Message-ID")
		assert.Contains(t, e.raw, "\nMessage-ID: <", "on the line of its name")

		for i, line := range strings.Split(e.raw, "\n") {
			assert.LessOrEqual(t, len(strings.TrimRight(line, "\r")), 998, "line %d of the raw message", i)
		}
	}

	// unsubscribeLine checks the unsubscribe link is in the text, readable, and is the HTML's.
	unsubscribeLine := func(t *testing.T, e rawEmail) {
		t.Helper()
		alt := e.root.find("multipart/alternative")
		href := deliveredLinkHref(t, alt.children[1].body, "Unsubscribe")
		require.NotEmpty(t, href)
		assert.Contains(t, strings.Split(alt.children[0].body, "\n"), "Unsubscribe: "+href, "a line of its own")
		assert.Contains(t, e.header.Get("List-Unsubscribe"), "/unsubscribe-oneclick", "the header link is the one-click one")
		assert.Equal(t, "List-Unsubscribe=One-Click", e.header.Get("List-Unsubscribe-Post"))
	}

	noTrackingHeader := func(t *testing.T, e rawEmail) {
		t.Helper()
		assert.Empty(t, textproto.MIMEHeader(e.header).Values("X-Unione"), "no X-UNIONE")
		assert.Empty(t, textproto.MIMEHeader(e.header).Values("X-Maileroo-Track"), "no X-Maileroo-Track")
	}

	alternativeOnly := []string{"multipart/alternative", "text/plain", "text/html"}
	withAttachment := []string{"multipart/mixed", "multipart/alternative", "text/plain", "text/html", "text/plain"}

	t.Run("by default: text and HTML, Message-ID, one-click headers, no tracking header", func(t *testing.T) {
		require.NoError(t, testutil.ClearMailpitMessages(t))

		flow := delivered(t, sendFlow(t))
		shape(t, flow, alternativeOnly)
		unsubscribeLine(t, flow)
		noTrackingHeader(t, flow)

		broadcast := delivered(t, sendBroadcast(t))
		shape(t, broadcast, alternativeOnly)
		unsubscribeLine(t, broadcast)
		noTrackingHeader(t, broadcast)

		transactional := delivered(t, sendTransactional(t))
		shape(t, transactional, withAttachment)
		noTrackingHeader(t, transactional)
		attachment := transactional.root.children[1]
		assert.Equal(t, "text/plain", attachment.contentType)
		assert.Equal(t, "Hello World!", attachment.body, "the attachment is untouched")
		assert.Contains(t, attachment.disposition, "terms.txt")
	})

	t.Run("a refused save: off needs unione or maileroo", func(t *testing.T) {
		status, payload := setProvider(t, nil, str("off"))
		assert.Equal(t, http.StatusBadRequest, status, payload)
		assert.Contains(t, payload, "unione or maileroo")

		status, payload = setProvider(t, str("postal"), str("off"))
		assert.Equal(t, http.StatusBadRequest, status, payload)
		assert.Contains(t, payload, "unione or maileroo")

		status, payload = setProvider(t, str("unione"), str("everything"))
		assert.Equal(t, http.StatusBadRequest, status, payload)
		assert.Contains(t, payload, "provider_tracking")

		stored := storedIntegration(t, client, workspace.ID, integration.ID)["email_provider"].(map[string]interface{})
		assert.NotContains(t, stored, "provider_tracking", "nothing was stored")
	})

	// uniOneHeader reads the X-UNIONE header of the raw message: there once, under that name, with the
	// message's own id, and the tracking fields only when they are asked for.
	uniOneHeader := func(t *testing.T, e rawEmail, trackingOff bool) {
		t.Helper()
		values := textproto.MIMEHeader(e.header).Values("X-Unione")
		require.Len(t, values, 1, "one X-UNIONE")
		assert.Contains(t, e.raw, "\nX-UNIONE: {", "on the line of its name, as UniOne's documentation writes it")
		id := e.header.Get("X-Message-ID")
		require.NotEmpty(t, id)
		want := fmt.Sprintf(`{"global_metadata":{"notifuse_message_id":%q}}`, id)
		if trackingOff {
			want = fmt.Sprintf(`{"global_metadata":{"notifuse_message_id":%q},"track_links":0,"track_read":0}`, id)
		}
		assert.JSONEq(t, want, values[0])
		assert.Less(t, len("X-UNIONE: ")+len(values[0]), 300, "UniOne's limit for a header line")
	}

	t.Run("the platform alone: UniOne gets our message id, Maileroo nothing", func(t *testing.T) {
		require.NoError(t, testutil.ClearMailpitMessages(t))
		mustSetProvider(t, str("unione"), nil)
		for name, send := range map[string]func(*testing.T) string{"flow": sendFlow, "broadcast": sendBroadcast, "transactional": sendTransactional} {
			e := delivered(t, send(t))
			t.Log(name)
			uniOneHeader(t, e, false)
			assert.Empty(t, textproto.MIMEHeader(e.header).Values("X-Maileroo-Track"), name)
		}
		mustSetProvider(t, str("maileroo"), str(""))
		noTrackingHeader(t, delivered(t, sendTransactional(t)))
	})

	t.Run("UniOne with provider_tracking off: the header, on a flow, a broadcast and a transactional email", func(t *testing.T) {
		require.NoError(t, testutil.ClearMailpitMessages(t))
		mustSetProvider(t, str("unione"), str("off"))

		for name, send := range map[string]func(*testing.T) string{"flow": sendFlow, "broadcast": sendBroadcast, "transactional": sendTransactional} {
			e := delivered(t, send(t))
			uniOneHeader(t, e, true)
			assert.Empty(t, textproto.MIMEHeader(e.header).Values("X-Maileroo-Track"), name)
			assert.Equal(t, "text/plain", e.root.find("multipart/alternative").children[0].contentType, name)
		}
	})

	t.Run("a save that leaves the setting out keeps it", func(t *testing.T) {
		mustSetProvider(t, nil, nil)
		stored := storedIntegration(t, client, workspace.ID, integration.ID)["email_provider"].(map[string]interface{})
		assert.Equal(t, "off", stored["provider_tracking"])
		assert.Equal(t, "unione", stored["platform"])
	})

	t.Run("clearing the platform while off is set is refused", func(t *testing.T) {
		status, payload := setProvider(t, str(""), nil)
		assert.Equal(t, http.StatusBadRequest, status, payload)
		assert.Contains(t, payload, "provider_tracking")
		status, payload = setProvider(t, str("postal"), nil)
		assert.Equal(t, http.StatusBadRequest, status, payload)
	})

	t.Run("Maileroo with provider_tracking off: the header", func(t *testing.T) {
		require.NoError(t, testutil.ClearMailpitMessages(t))
		mustSetProvider(t, str("maileroo"), nil)
		e := delivered(t, sendTransactional(t))
		assert.Equal(t, "no", e.header.Get("X-Maileroo-Track"))
		assert.Empty(t, textproto.MIMEHeader(e.header).Values("X-Unione"))

		f := delivered(t, sendFlow(t))
		assert.Equal(t, "no", f.header.Get("X-Maileroo-Track"))
	})

	t.Run("an empty word clears it: the header is gone again", func(t *testing.T) {
		require.NoError(t, testutil.ClearMailpitMessages(t))
		mustSetProvider(t, nil, str(""))
		noTrackingHeader(t, delivered(t, sendTransactional(t)))
		stored := storedIntegration(t, client, workspace.ID, integration.ID)["email_provider"].(map[string]interface{})
		assert.Equal(t, "", stored["provider_tracking"])
		assert.Equal(t, "maileroo", stored["platform"], "the platform stays")
	})

	t.Run("a sender's own reply address is on the emails of flows and broadcasts, not on a transactional one", func(t *testing.T) {
		require.NoError(t, testutil.ClearMailpitMessages(t))
		save := func(replyTo interface{}) (int, string) {
			provider := storedIntegration(t, client, workspace.ID, integration.ID)["email_provider"].(map[string]interface{})
			for _, sender := range provider["senders"].([]interface{}) {
				if replyTo == nil {
					delete(sender.(map[string]interface{}), "reply_to")
				} else {
					sender.(map[string]interface{})["reply_to"] = replyTo
				}
			}
			resp, err := client.Post("/api/workspaces.updateIntegration", map[string]interface{}{
				"workspace_id": workspace.ID, "integration_id": integration.ID, "name": "Mailpit SMTP", "provider": provider,
			})
			require.NoError(t, err)
			payload, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			return resp.StatusCode, string(payload)
		}
		templateReplyTo = "template@example.com"
		assert.Equal(t, "<template@example.com>", delivered(t, sendFlow(t)).header.Get("Reply-To"), "no address of its own yet")

		status, payload := save("not an address")
		assert.Equal(t, http.StatusBadRequest, status, payload)
		status, payload = save("support@example.com")
		require.Equal(t, http.StatusOK, status, payload)
		status, payload = save(nil) // a form that does not know the field
		require.Equal(t, http.StatusOK, status, payload)
		assert.Equal(t, "<support@example.com>", delivered(t, sendFlow(t)).header.Get("Reply-To"))
		assert.Equal(t, "<support@example.com>", delivered(t, sendBroadcast(t)).header.Get("Reply-To"))
		assert.Empty(t, delivered(t, sendTransactional(t)).header.Get("Reply-To"))

		status, payload = save("")
		require.Equal(t, http.StatusOK, status, payload)
		assert.Equal(t, "<template@example.com>", delivered(t, sendFlow(t)).header.Get("Reply-To"), "cleared")
	})
}

// rawEmail is a message as the mail catcher keeps it, read apart.
type rawEmail struct {
	raw    string
	header mail.Header
	root   *rawPart
}

// rawPart is one MIME part: its type, its decoded text and its children.
type rawPart struct {
	contentType string
	disposition string
	body        string
	children    []*rawPart
}

func (p *rawPart) types() []string {
	out := []string{p.contentType}
	for _, c := range p.children {
		out = append(out, c.types()...)
	}
	return out
}

func (p *rawPart) find(contentType string) *rawPart {
	if p.contentType == contentType {
		return p
	}
	for _, c := range p.children {
		if found := c.find(contentType); found != nil {
			return found
		}
	}
	return nil
}

func parseRawEmail(t *testing.T, raw string) rawEmail {
	t.Helper()
	msg, err := mail.ReadMessage(strings.NewReader(raw))
	require.NoError(t, err)
	return rawEmail{raw: raw, header: msg.Header, root: parseRawPart(t, textproto.MIMEHeader(msg.Header), msg.Body)}
}

func parseRawPart(t *testing.T, header textproto.MIMEHeader, body io.Reader) *rawPart {
	t.Helper()
	mediaType, params, err := mime.ParseMediaType(header.Get("Content-Type"))
	require.NoError(t, err)
	part := &rawPart{contentType: mediaType, disposition: header.Get("Content-Disposition")}
	if strings.HasPrefix(mediaType, "multipart/") {
		reader := multipart.NewReader(body, params["boundary"])
		for {
			next, err := reader.NextPart()
			if err == io.EOF {
				return part
			}
			require.NoError(t, err)
			part.children = append(part.children, parseRawPart(t, next.Header, next))
		}
	}
	var decoded io.Reader = body
	switch strings.ToLower(header.Get("Content-Transfer-Encoding")) {
	case "quoted-printable":
		decoded = quotedprintable.NewReader(body)
	case "base64":
		decoded = base64Reader(body)
	}
	content, err := io.ReadAll(decoded)
	require.NoError(t, err)
	part.body = strings.TrimRight(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n")
	return part
}

// base64Reader decodes a base64 body that is wrapped in lines.
func base64Reader(r io.Reader) io.Reader {
	return base64.NewDecoder(base64.StdEncoding, &stripNewlines{r})
}

// stripNewlines drops the line breaks of a wrapped base64 body.
type stripNewlines struct{ r io.Reader }

func (s *stripNewlines) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	out := p[:0]
	for _, b := range p[:n] {
		if b != '\r' && b != '\n' {
			out = append(out, b)
		}
	}
	return len(out), err
}
