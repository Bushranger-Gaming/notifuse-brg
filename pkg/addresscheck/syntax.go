package addresscheck

import "strings"

// RFC 5321 limits: local part 64, domain 255, whole address 254.
const (
	maxLocalLen   = 64
	maxDomainLen  = 255
	maxLabelLen   = 63
	maxAddressLen = 254
)

// splitAddress cuts an address into its local part and domain and reports whether the syntax
// holds. The verdict is AfterShip's address parser (its ParseAddress); on top of it the package
// keeps the guards that downstream senders and the database rely on and the parser does not
// give: the RFC 5321 lengths, no space or control character, no non-ASCII and no quoted local
// part, which mail systems downstream do not reliably carry.
func (c *Checker) splitAddress(address string) (local, domain string, ok bool) {
	if address == "" || len(address) > maxAddressLen {
		return "", "", false
	}
	for i := 0; i < len(address); i++ {
		ch := address[i]
		if ch <= 0x20 || ch >= 0x7f {
			return "", "", false
		}
	}
	at := strings.IndexByte(address, '@')
	if at < 0 || at != strings.LastIndexByte(address, '@') {
		return "", "", false
	}
	if at > maxLocalLen || len(address)-at-1 > maxDomainLen || strings.ContainsRune(address[:at], '"') {
		return "", "", false
	}
	labels := strings.Split(address[at+1:], ".")
	for _, label := range labels {
		if len(label) > maxLabelLen {
			return "", "", false
		}
	}
	// A trailing dot (a rooted name) and a one-letter top-level label are valid to the parser and
	// to no mailbox provider.
	if last := labels[len(labels)-1]; len(last) < 2 {
		return "", "", false
	}
	syntax := c.verifier.ParseAddress(address)
	if !syntax.Valid {
		return "", "", false
	}
	return address[:at], syntax.Domain, true
}
