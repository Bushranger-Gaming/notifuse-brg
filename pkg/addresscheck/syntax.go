package addresscheck

import "strings"

// RFC 5321 limits: local part 64, domain 255 (and 63 per label), whole address 254.
const (
	maxLocalLen   = 64
	maxDomainLen  = 255
	maxLabelLen   = 63
	maxAddressLen = 254
)

// splitAddress cuts an address at its single @ and reports whether the syntax holds:
// exactly one @, a dot-atom local part, a domain of LDH labels with an alphabetic top-level
// label, no spaces or control characters, and the RFC 5321 lengths. Quoted local parts and
// non-ASCII addresses are refused: mail systems downstream do not reliably carry them.
func splitAddress(address string) (local, domain string, ok bool) {
	if address == "" || len(address) > maxAddressLen {
		return "", "", false
	}
	for i := 0; i < len(address); i++ {
		c := address[i]
		if c <= 0x20 || c >= 0x7f {
			return "", "", false
		}
	}
	at := strings.IndexByte(address, '@')
	if at < 0 || at != strings.LastIndexByte(address, '@') {
		return "", "", false
	}
	local, domain = address[:at], address[at+1:]
	if !validLocal(local) || !validDomain(domain) {
		return "", "", false
	}
	return local, domain, true
}

func validLocal(local string) bool {
	if local == "" || len(local) > maxLocalLen {
		return false
	}
	if local[0] == '.' || local[len(local)-1] == '.' || strings.Contains(local, "..") {
		return false
	}
	for i := 0; i < len(local); i++ {
		c := local[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte("!#$%&'*+-/=?^_`{|}~.", c) >= 0:
		default:
			return false
		}
	}
	return true
}

func validDomain(domain string) bool {
	if domain == "" || len(domain) > maxDomainLen {
		return false
	}
	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if label == "" || len(label) > maxLabelLen {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	// The top-level label is alphabetic (or a punycode label): 'user@host.123' is not an address.
	tld := labels[len(labels)-1]
	if len(tld) < 2 {
		return false
	}
	if strings.HasPrefix(strings.ToLower(tld), "xn--") {
		return true
	}
	for i := 0; i < len(tld); i++ {
		c := tld[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			return false
		}
	}
	return true
}
