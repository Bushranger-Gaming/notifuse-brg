package service

import (
	"net/mail"
	"strings"

	"github.com/Notifuse/notifuse/internal/domain"
)

// smtpMessageID returns the Message-ID header value of an SMTP email, "<id@sender-domain>", and
// false when there is none to give. go-mail's own is "<random@hostname-of-the-container>", a name
// no receiver can tie to the sender; a Message-ID in the domain of the From address is what
// mail from a real mail system looks like.
//
// The id is the message's, so a resend of the same message has the same Message-ID. A missing,
// odd or non-ASCII From domain, or an id with nothing left in it, gives false: the send goes out
// with go-mail's own header rather than not at all.
func smtpMessageID(messageID, fromAddress string) (string, bool) {
	parsed, err := mail.ParseAddress(fromAddress)
	if err != nil {
		return "", false
	}
	at := strings.LastIndex(parsed.Address, "@")
	if at < 0 || !validMessageIDDomain(parsed.Address[at+1:]) {
		return "", false
	}
	local := messageIDLocalPart(messageID)
	if local == "" {
		return "", false
	}
	return domain.BuildRFCMessageID(local, parsed.Address), true
}

// messageIDLocalPart turns the message's id into what the left side of a Message-ID may hold
// (a dot-atom, RFC 5322): every character an atom does not hold becomes a dot, with no two dots
// in a row and none at either end. "kanga_" and a uuid have nothing to change.
func messageIDLocalPart(id string) string {
	var b strings.Builder
	for _, r := range id {
		if isAtomRune(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte('.')
		}
	}
	parts := strings.FieldsFunc(b.String(), func(r rune) bool { return r == '.' })
	return strings.Join(parts, ".")
}

// isAtomRune is atext of RFC 5322: letters, digits and these marks; the dot is handled apart.
func isAtomRune(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return true
	}
	return strings.ContainsRune("!#$%&'*+-/=?^_`{|}~", r)
}

// validMessageIDDomain says whether the From domain is a plain ASCII host name.
func validMessageIDDomain(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}
