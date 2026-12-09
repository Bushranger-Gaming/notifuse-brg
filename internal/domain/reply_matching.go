package domain

import (
	"regexp"
	"strings"
)

// RFCMessageIDValue returns the canonical message-id value WITHOUT angle brackets
// ("messageID@domain", domain taken from the From address). This is what we store
// as message_history.smtp_message_id and what we match against a reply's parsed
// In-Reply-To (also bracket-stripped), so both sides use the identical form.
// The message id (e.g. "kanga_<uuid>") is used as the msg-id local part, so any
// character a dot-atom may not hold (RFC 5322 atext) becomes a '.'.
func RFCMessageIDValue(messageID, fromAddress string) string {
	domain := "notifuse.local"
	if at := strings.LastIndex(fromAddress, "@"); at >= 0 && at+1 < len(fromAddress) {
		domain = fromAddress[at+1:]
	}
	return sanitizeMsgIDLocalPart(messageID) + "@" + domain
}

// isMsgIDAtext reports whether r is RFC 5322 atext, the characters a msg-id's
// dot-atom local part may contain (RFC 5322 section 3.2.3).
func isMsgIDAtext(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return true
	}
	switch r {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '/', '=', '?', '^', '_', '`', '{', '|', '}', '~':
		return true
	}
	return false
}

// sanitizeMsgIDLocalPart maps every character a dot-atom may not hold to '.',
// collapses runs of dots to one and trims the dots off both ends, so a message id
// of any shape yields a well-formed msg-id local part (ids of the form
// "<workspace>_<uuid>" are atext throughout and pass unchanged).
func sanitizeMsgIDLocalPart(messageID string) string {
	sanitized := strings.Map(func(r rune) rune {
		if isMsgIDAtext(r) {
			return r
		}
		return '.'
	}, messageID)
	var b strings.Builder
	for _, r := range sanitized {
		if r == '.' && b.Len() > 0 && strings.HasSuffix(b.String(), ".") {
			continue
		}
		b.WriteRune(r)
	}
	return strings.Trim(b.String(), ".")
}

// BuildRFCMessageID returns the RFC 5322 Message-ID header value ("<value>") for
// providers that let us set it (set_own). The recipient's reply echoes this in
// In-Reply-To; after bracket-stripping it equals RFCMessageIDValue (the stored
// smtp_message_id), enabling the match.
func BuildRFCMessageID(messageID, fromAddress string) string {
	return "<" + RFCMessageIDValue(messageID, fromAddress) + ">"
}

// ProviderSetsOwnMessageID reports whether Notifuse sets the recipient-visible RFC
// Message-ID itself for this provider (the "set_own" strategy). For these, the
// stored smtp_message_id is BuildRFCMessageID(...). Capture providers (e.g. Mailjet)
// and sender-match providers (SendGrid, SparkPost) are handled separately.
//
// Only providers whose send path actually sets the header are listed here; others
// are added as their send services are updated.
func ProviderSetsOwnMessageID(kind EmailProviderKind) bool {
	switch kind {
	case EmailProviderKindMailgun, EmailProviderKindSMTP:
		return true
	default:
		return false
	}
}

// ProviderRecordsMessageIDOnEverySend reports whether EVERY send through this
// provider records its recipient-visible Message-ID in message_history
// (message_history.smtp_message_id), not only automation sends: the header is
// what a delivery provider's bounce webhook (e.g. Postal's) reports, so storing
// it for every send makes each bounce match the exact Notifuse email. SMTP is
// such a provider — its Message-ID is deterministic, set by the SMTP service
// itself. Mailgun keeps recording it for automation sends only, as it did.
func ProviderRecordsMessageIDOnEverySend(kind EmailProviderKind) bool {
	return kind == EmailProviderKindSMTP
}

// amazonSESMessageIDHost matches the host of an SES-stamped Message-ID. SES overwrites the
// Message-ID with "<localpart@<sub>.amazonses.com>", but the exact subdomain is NOT
// contractually pinned by AWS — public reports show "email.amazonses.com",
// "mail.amazonses.com", and region-qualified variants. So matching keys off the globally
// unique local part (the value SES returns and we store), not the host. Case-insensitive.
var amazonSESMessageIDHost = regexp.MustCompile(`(?i)@[a-z0-9.-]*amazonses\.com$`)

// SESStoredMessageID returns the value to store as message_history.smtp_message_id for a
// captured SES MessageId. SES overwrites the Message-ID header and returns only the
// (globally unique) local part, so we store that bare local part rather than reconstruct a
// host that AWS may change. A reply's In-Reply-To echoes "<localpart@<sub>.amazonses.com>";
// SESReplyCandidate strips the host back to this local part at match time, so matching is
// independent of the exact SES host.
func SESStoredMessageID(returnedMessageID string) string {
	return strings.TrimSpace(returnedMessageID)
}

// SESReplyCandidate returns the host-independent match key for a bracket-stripped
// In-Reply-To / References value: when the value is an "...@<sub>.amazonses.com" address it
// returns the local part (which equals the SES-returned MessageId we stored); otherwise "".
// Used to recover the match when SES's Message-ID host differs from any single assumption.
func SESReplyCandidate(messageID string) string {
	if !amazonSESMessageIDHost.MatchString(messageID) {
		return ""
	}
	if at := strings.IndexByte(messageID, '@'); at > 0 {
		return messageID[:at]
	}
	return ""
}

// ProviderCapturesMessageID reports whether the provider OVERWRITES the Message-ID at send
// time and returns its own (the "capture" strategy): we cannot set our own header, so we
// capture the provider-returned MessageId and store the reconstructed value. Currently SES.
func ProviderCapturesMessageID(kind EmailProviderKind) bool {
	return kind == EmailProviderKindSES
}
