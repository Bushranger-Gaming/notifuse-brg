// Package disposable_emails answers one question: is this domain a throwaway mailbox service?
//
// The list is AfterShip's (github.com/AfterShip/email-verifier, MIT), the one disposable list in
// the code base: the address check (pkg/addresscheck) and the Supabase before-user-created hook
// both ask it, with a domain. It is the list compiled into the pinned module version: the
// verifier's own auto-update (a daily download) is never switched on, so the answer changes only
// when the module is bumped.
package disposable_emails

import (
	"strings"

	emailverifier "github.com/AfterShip/email-verifier"
)

// verifier is used for its list only. It makes no network call: the SMTP check is off by default
// and the disposable list's auto-update is never enabled (and is stopped here, to be explicit).
var verifier = emailverifier.NewVerifier().DisableSMTPCheck().DisableAutoUpdateDisposable()

// IsDisposableEmail reports whether the given DOMAIN (not a full address) is on the list. The
// match is on the exact domain, case-insensitively, a trailing dot ignored.
func IsDisposableEmail(domain string) bool {
	domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	if domain == "" {
		return false
	}
	return verifier.IsDisposable(domain)
}
