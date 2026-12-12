package addresscheck

import (
	"strings"
	"sync"

	emailverifier "github.com/AfterShip/email-verifier"
)

// providerList answers IsMailProvider. It reads the library's own list and opens no connection.
var providerList = sync.OnceValue(func() *emailverifier.Verifier {
	return emailverifier.NewVerifier().DisableSMTPCheck().DisableCatchAllCheck().DisableAutoUpdateDisposable()
})

// IsMailProvider says whether a domain belongs to a provider whose mailboxes anybody can have
// (gmail.com, outlook.com, yahoo.com.au, icloud.com, bigpond.com, optusnet.com.au), rather than to
// a business that sends from a domain of its own. It is the same list the address check reads its
// Free answer from. Only the domain itself counts: mail.gmail.com and gmail.com.example.org are not.
func IsMailProvider(domain string) bool {
	return providerList().IsFreeDomain(strings.ToLower(strings.TrimSpace(domain)))
}
