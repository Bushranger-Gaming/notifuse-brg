package service

import (
	"bufio"
	"context"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"strings"
	"sync"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What an SMTP email looks like to Gmail: a text part beside the HTML, a Message-ID in the
// sender's domain, and the platform's own tracking switched off where somebody said so. These
// tests send through the real SendEmail to a server that keeps what it gets, and read the raw
// message back.

// mimePart is one part of a parsed message: its type, its decoded body, and its children.
type mimePart struct {
	contentType string
	disposition string
	body        string
	children    []*mimePart
}

func (p *mimePart) types() []string {
	out := []string{p.contentType}
	for _, c := range p.children {
		out = append(out, c.types()...)
	}
	return out
}

func (p *mimePart) find(contentType string) *mimePart {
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

func parseMIME(t *testing.T, header map[string][]string, body io.Reader) *mimePart {
	t.Helper()
	get := func(k string) string {
		for key, v := range header {
			if strings.EqualFold(key, k) && len(v) > 0 {
				return v[0]
			}
		}
		return ""
	}
	mediaType, params, err := mime.ParseMediaType(get("Content-Type"))
	require.NoError(t, err)
	part := &mimePart{contentType: mediaType, disposition: get("Content-Disposition")}
	if strings.HasPrefix(mediaType, "multipart/") {
		reader := multipart.NewReader(body, params["boundary"])
		for {
			next, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			require.NoError(t, err)
			part.children = append(part.children, parseMIME(t, next.Header, next))
		}
		return part
	}
	var decoded io.Reader = body
	switch strings.ToLower(get("Content-Transfer-Encoding")) {
	case "quoted-printable":
		decoded = quotedprintable.NewReader(body)
	}
	raw, err := io.ReadAll(decoded)
	require.NoError(t, err)
	part.body = string(raw)
	return part
}

// sentMessage is one message the server got: its headers, and its parts.
type sentMessage struct {
	raw    string
	header mail.Header
	root   *mimePart
}

// rawCatcher is an SMTP server that keeps the message exactly as it came, line for line: the
// folded header lines of a message start with white space, and the mock the other tests use
// trims every line it reads.
type rawCatcher struct {
	listener net.Listener
	mu       sync.Mutex
	messages []string
}

func newRawCatcher(t *testing.T) *rawCatcher {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	c := &rawCatcher{listener: listener}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go c.serve(conn)
		}
	}()
	return c
}

func (c *rawCatcher) Port() int { return c.listener.Addr().(*net.TCPAddr).Port }
func (c *rawCatcher) Close()    { _ = c.listener.Close() }

func (c *rawCatcher) serve(conn net.Conn) {
	defer conn.Close()
	reader := bufio.NewReaderSize(conn, 1<<20)
	_, _ = conn.Write([]byte("220 catcher ready\r\n"))
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		switch cmd := strings.ToUpper(strings.TrimSpace(line)); {
		case strings.HasPrefix(cmd, "EHLO"):
			_, _ = conn.Write([]byte("250 catcher\r\n"))
		case strings.HasPrefix(cmd, "DATA"):
			_, _ = conn.Write([]byte("354 go on\r\n"))
			var body strings.Builder
			for {
				l, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				body.WriteString(strings.TrimPrefix(l, ".")) // the dot-stuffing of RFC 5321
			}
			c.mu.Lock()
			c.messages = append(c.messages, body.String())
			c.mu.Unlock()
			_, _ = conn.Write([]byte("250 queued\r\n"))
		case strings.HasPrefix(cmd, "QUIT"):
			_, _ = conn.Write([]byte("221 bye\r\n"))
			return
		default:
			_, _ = conn.Write([]byte("250 ok\r\n"))
		}
	}
}

func sendThroughMock(t *testing.T, provider *domain.EmailProvider, mutate func(*domain.SendEmailProviderRequest)) sentMessage {
	t.Helper()
	server := newRawCatcher(t)
	defer server.Close()
	if provider.SMTP == nil {
		provider.SMTP = &domain.SMTPSettings{}
	}
	provider.Kind = domain.EmailProviderKindSMTP
	provider.SMTP.Host = "127.0.0.1"
	provider.SMTP.Port = server.Port()

	request := domain.SendEmailProviderRequest{
		WorkspaceID: "workspace-123", IntegrationID: "integration-123",
		MessageID:   "kanga_6f1d8c1e-3a5b-4a39-9a57-0d7a6b3b9c10",
		FromAddress: "sender@example.com", FromName: "Test Sender",
		To: "recipient@example.net", Subject: "Test",
		Content:  `<html><body><p>Hello <a href="https://example.com/a">there</a></p></body></html>`,
		Provider: provider,
	}
	if mutate != nil {
		mutate(&request)
	}
	require.NoError(t, NewSMTPService(&noopLogger{}).SendEmail(context.Background(), request))

	server.mu.Lock()
	require.Len(t, server.messages, 1)
	raw := server.messages[0]
	server.mu.Unlock()
	parsed, err := mail.ReadMessage(strings.NewReader(raw))
	require.NoError(t, err)
	return sentMessage{raw: raw, header: parsed.Header, root: parseMIME(t, parsed.Header, parsed.Body)}
}

func plainSMTPProvider() *domain.EmailProvider { return &domain.EmailProvider{} }

func TestSMTPService_SendEmail_TextBesideHTML(t *testing.T) {
	const html = `<html><head><title>T</title></head><body>` +
		`<div style="display:none">Preview</div>` +
		`<h1>Hello</h1><p>Read <a href="https://example.com/a?x=1&amp;y=2">the guide</a>.</p>` +
		`<p><a href="https://example.com/unsubscribe/abc">Unsubscribe</a></p></body></html>`
	const wantText = "Hello\n\nRead the guide: https://example.com/a?x=1&y=2.\n\nUnsubscribe: https://example.com/unsubscribe/abc"

	png := domain.Attachment{Filename: "logo.png", Content: "iVBORw0KGgo=", ContentType: "image/png", Disposition: "inline", ContentID: "logo"}
	pdf := domain.Attachment{Filename: "terms.txt", Content: "SGVsbG8gV29ybGQh", ContentType: "text/plain", Disposition: "attachment"}

	cases := []struct {
		name        string
		attachments []domain.Attachment
		wantTypes   []string
	}{
		{"no attachments", nil,
			[]string{"multipart/alternative", "text/plain", "text/html"}},
		{"an attachment", []domain.Attachment{pdf},
			[]string{"multipart/mixed", "multipart/alternative", "text/plain", "text/html", "text/plain"}},
		{"an inline image", []domain.Attachment{png},
			[]string{"multipart/related", "multipart/alternative", "text/plain", "text/html", "image/png"}},
		{"an inline image and an attachment", []domain.Attachment{png, pdf},
			[]string{"multipart/mixed", "multipart/related", "multipart/alternative", "text/plain", "text/html", "image/png", "text/plain"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg := sendThroughMock(t, plainSMTPProvider(), func(r *domain.SendEmailProviderRequest) {
				r.Content = html
				r.EmailOptions.Attachments = tc.attachments
				r.EmailOptions.ListUnsubscribeURL = "https://example.com/unsubscribe/abc"
			})
			assert.Equal(t, tc.wantTypes, msg.root.types())

			alt := msg.root.find("multipart/alternative")
			require.NotNil(t, alt)
			require.Len(t, alt.children, 2)
			assert.Equal(t, "text/plain", alt.children[0].contentType, "the text first")
			assert.Equal(t, "text/html", alt.children[1].contentType, "the HTML last")
			assert.Equal(t, wantText, strings.TrimRight(strings.ReplaceAll(alt.children[0].body, "\r\n", "\n"), "\n"))
			assert.Equal(t, html, strings.ReplaceAll(alt.children[1].body, "\r\n", "\n"), "the HTML is what it was")

			assert.Equal(t, "<https://example.com/unsubscribe/abc>", msg.header.Get("List-Unsubscribe"))
			assert.Equal(t, "List-Unsubscribe=One-Click", msg.header.Get("List-Unsubscribe-Post"))
		})
	}
}

func TestSMTPService_SendEmail_UTF8TextIsQuotedPrintable(t *testing.T) {
	msg := sendThroughMock(t, plainSMTPProvider(), func(r *domain.SendEmailProviderRequest) {
		r.Content = `<p>Café – 100% sûr 🎉</p>`
	})
	text := msg.root.find("text/plain")
	require.NotNil(t, text)
	assert.Equal(t, "Café – 100% sûr 🎉", strings.TrimSpace(text.body))
	assert.Contains(t, msg.raw, "Content-Type: text/plain; charset=UTF-8")
	assert.Contains(t, msg.raw, "Content-Transfer-Encoding: quoted-printable")
}

// A tracking link can be thousands of characters. No line of the raw message may pass 998, and
// the link must come out of the quoted-printable text whole.
func TestSMTPService_SendEmail_LongLinksNeverMakeALongLine(t *testing.T) {
	link := "https://track.example.com/r/" + strings.Repeat("aB3_-x", 1500) // 9,000 characters
	msg := sendThroughMock(t, plainSMTPProvider(), func(r *domain.SendEmailProviderRequest) {
		r.Content = `<p><a href="` + link + `">Open</a></p><p>` + strings.Repeat("word ", 1000) + `</p>`
	})
	for i, line := range strings.Split(msg.raw, "\n") {
		assert.LessOrEqual(t, len(strings.TrimRight(line, "\r")), 998, "line %d", i)
	}
	text := msg.root.find("text/plain")
	require.NotNil(t, text)
	assert.Contains(t, text.body, "Open: "+link)
	assert.Contains(t, msg.root.find("text/html").body, link)
}

// Nothing readable: the HTML goes alone, as before the text part existed.
func TestSMTPService_SendEmail_NoReadableTextSendsTheHTMLAlone(t *testing.T) {
	for name, content := range map[string]string{
		"only an image":       `<html><body><img src="https://example.com/a.png" alt="Only a picture"></body></html>`,
		"only hidden text":    `<div style="display:none">Preview</div>`,
		"a comment":           `<!-- nothing to read -->`,
		"nested beyond reach": strings.Repeat("<div>", 10000) + "Deep" + strings.Repeat("</div>", 10000),
	} {
		t.Run(name, func(t *testing.T) {
			msg := sendThroughMock(t, plainSMTPProvider(), func(r *domain.SendEmailProviderRequest) { r.Content = content })
			assert.Equal(t, []string{"text/html"}, msg.root.types())
			assert.True(t, content == strings.TrimRight(msg.root.body, "\r\n"), "the HTML is what it was")
		})
	}

	t.Run("with an attachment it is mixed, HTML first", func(t *testing.T) {
		msg := sendThroughMock(t, plainSMTPProvider(), func(r *domain.SendEmailProviderRequest) {
			r.Content = `<img src="https://example.com/a.png">`
			r.EmailOptions.Attachments = []domain.Attachment{{Filename: "a.txt", Content: "SGVsbG8=", ContentType: "text/plain", Disposition: "attachment"}}
		})
		assert.Equal(t, []string{"multipart/mixed", "text/html", "text/plain"}, msg.root.types())
	})
}

// A send is never failed by what is in the HTML.
func TestSMTPService_SendEmail_NastyHTMLStillSends(t *testing.T) {
	cases := map[string]string{
		"unclosed tags":                `<div><p>One<p>Two<b>bold<a href="https://example.com/x">link`,
		"2 MB of HTML":                 strings.Repeat(`<p>Some text, <a href="https://example.com/x">a link</a>.</p>`+"\n", 2*1024*1024/60),
		"nesting 10,000 deep":          strings.Repeat("<div><span>", 5000) + "Deep" + strings.Repeat("</span></div>", 5000),
		"Outlook conditional comments": `<!--[if mso]><table><tr><td><![endif]--><p>Hello</p><!--[if mso]></td></tr></table><![endif]-->`,
		"not HTML at all":              "Just words, no markup at all.",
		"binary":                       string([]byte{0x00, 0x01, 0xff, 0xfe, 'a', 'b'}),
		"a lone bracket":               "<",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			msg := sendThroughMock(t, plainSMTPProvider(), func(r *domain.SendEmailProviderRequest) { r.Content = content })
			assert.NotEmpty(t, msg.root.types())
		})
	}
}
