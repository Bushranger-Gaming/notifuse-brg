package service

import (
	"net/mail"
	"regexp"
	"strings"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
)

func TestSMTPService_SendEmail_MessageIDEndsInTheSenderDomain(t *testing.T) {
	t.Run("the id of a real message stays as it is", func(t *testing.T) {
		msg := sendThroughMock(t, plainSMTPProvider(), nil)
		assert.Equal(t, "<kanga_6f1d8c1e-3a5b-4a39-9a57-0d7a6b3b9c10@example.com>", msg.header.Get("Message-ID"))
		assert.Equal(t, "kanga_6f1d8c1e-3a5b-4a39-9a57-0d7a6b3b9c10", msg.header.Get("X-Message-ID"), "the plain id is kept apart")
		assert.Equal(t, 1, strings.Count(msg.raw, "\nMessage-ID:"), "one Message-ID")
	})

	t.Run("the domain is the From address's, at any depth", func(t *testing.T) {
		msg := sendThroughMock(t, plainSMTPProvider(), func(r *domain.SendEmailProviderRequest) {
			r.FromAddress = "news@mail.Sub.example.org"
		})
		assert.True(t, strings.HasSuffix(msg.header.Get("Message-ID"), "@mail.Sub.example.org>"), msg.header.Get("Message-ID"))
	})

	t.Run("an id with characters a message-id cannot hold is made safe", func(t *testing.T) {
		msg := sendThroughMock(t, plainSMTPProvider(), func(r *domain.SendEmailProviderRequest) {
			r.MessageID = "msg 42 <a>@b (c)"
		})
		assert.Equal(t, "<msg.42.a.b.c@example.com>", msg.header.Get("Message-ID"))
	})

	t.Run("a resend of the same message has the same Message-ID", func(t *testing.T) {
		first := sendThroughMock(t, plainSMTPProvider(), nil)
		second := sendThroughMock(t, plainSMTPProvider(), nil)
		assert.Equal(t, first.header.Get("Message-ID"), second.header.Get("Message-ID"))
	})

	t.Run("another message has another one", func(t *testing.T) {
		first := sendThroughMock(t, plainSMTPProvider(), nil)
		second := sendThroughMock(t, plainSMTPProvider(), func(r *domain.SendEmailProviderRequest) { r.MessageID = "kanga_other" })
		assert.NotEqual(t, first.header.Get("Message-ID"), second.header.Get("Message-ID"))
	})

	t.Run("a From go-mail takes but a Message-ID cannot use keeps go-mail's own, and sends", func(t *testing.T) {
		msg := sendThroughMock(t, plainSMTPProvider(), func(r *domain.SendEmailProviderRequest) {
			r.FromAddress = "sender@exämple.com"
		})
		id := msg.header.Get("Message-ID")
		assert.Regexp(t, regexp.MustCompile(`^<[^<>@ ]+@[^<>@ ]+>$`), id)
		assert.NotContains(t, id, "kanga_6f1d8c1e")
	})
}

func TestSMTPMessageID(t *testing.T) {
	cases := []struct {
		name, id, from, want string
		ok                   bool
	}{
		{"a real message", "kanga_0e5c7b3e-9a41-4c7e-8d6f-3f0a8c1b2d4e", "news@example.com", "<kanga_0e5c7b3e-9a41-4c7e-8d6f-3f0a8c1b2d4e@example.com>", true},
		{"a subdomain", "id1", "news@mg.example.com", "<id1@mg.example.com>", true},
		{"a display name in the From", "id1", `"News" <news@example.com>`, "<id1@example.com>", true},
		{"spaces", "a b c", "n@example.com", "<a.b.c@example.com>", true},
		{"at signs and brackets", "<a@b>", "n@example.com", "<a.b@example.com>", true},
		{"a run of bad characters is one dot", "a  ,;:  b", "n@example.com", "<a.b@example.com>", true},
		{"dots at both ends", "..a..b..", "n@example.com", "<a.b@example.com>", true},
		{"double dots", "a..b", "n@example.com", "<a.b@example.com>", true},
		{"quotes and backslashes", `a"b\c`, "n@example.com", "<a.b.c@example.com>", true},
		{"non-ASCII", "café-1", "n@example.com", "<caf.-1@example.com>", true},
		{"the atom marks stay", "a+b=c/d_e-f#g", "n@example.com", "<a+b=c/d_e-f#g@example.com>", true},
		{"nothing left of the id", "@@ ..", "n@example.com", "", false},
		{"an empty id", "", "n@example.com", "", false},
		{"no domain", "id1", "news", "", false},
		{"an empty domain", "id1", "news@", "", false},
		{"an empty From", "id1", "", "", false},
		{"a domain with a space", "id1", "news@exa mple.com", "", false},
		{"a non-ASCII domain", "id1", "news@exämple.com", "", false},
		{"an empty label", "id1", "news@example..com", "", false},
		{"a label that starts with a hyphen", "id1", "news@-example.com", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := smtpMessageID(tc.id, tc.from)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)
			if ok {
				_, err := mail.ParseAddress(got)
				assert.NoError(t, err, "a parser reads it as an address in brackets")
			}
		})
	}
}

func TestOnOneLine(t *testing.T) {
	const raw = "Message-ID:\r\n <kanga_1@example.com>\r\nSubject: a\r\n b\r\nX-UNIONE:\r\n {\"a\":1}\r\nX-Other:\r\n c\r\n\r\nbody\r\nX-UNIONE:\r\n not a header\r\n"
	assert.Equal(t, "Message-ID: <kanga_1@example.com>\r\nSubject: a\r\n b\r\nX-UNIONE: {\"a\":1}\r\nX-Other:\r\n c\r\n\r\nbody\r\nX-UNIONE:\r\n not a header\r\n",
		string(onOneLine([]byte(raw), "Message-ID", "X-UNIONE")), "the named headers only, the first one too, never the body")

	last := "Subject: a\r\nX-UNIONE:\r\n {}\r\n\r\nbody"
	assert.Equal(t, "Subject: a\r\nX-UNIONE: {}\r\n\r\nbody", string(onOneLine([]byte(last), "X-UNIONE")), "the last header")

	for _, same := range []string{
		"Message-ID: <a@example.com>\r\n\r\nbody", "no headers at all", "", "X-UNIONE:\r\n " + strings.Repeat("a", 990) + "\r\n\r\nbody",
	} {
		assert.Equal(t, same, string(onOneLine([]byte(same), "Message-ID", "X-UNIONE")))
	}
}
