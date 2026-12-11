package addresscheck

import "strings"

// popularDomains is the short list of mailbox providers our players actually use (Australian
// players first). It is the only set a typo is ever corrected to: a suggestion is never a
// domain nobody on this list has heard of.
var popularDomains = []string{
	"gmail.com", "googlemail.com",
	"hotmail.com", "hotmail.com.au", "hotmail.co.uk",
	"outlook.com", "outlook.com.au",
	"live.com", "live.com.au",
	"yahoo.com", "yahoo.com.au", "yahoo.co.uk", "ymail.com",
	"icloud.com", "me.com", "mac.com",
	"bigpond.com", "bigpond.net.au", "optusnet.com.au", "telstra.com", "tpg.com.au",
	"iinet.net.au", "internode.on.net", "westnet.com.au",
	"aol.com", "msn.com", "protonmail.com", "proton.me",
}

// typoDomains is the reviewed map of misspellings we have seen to the domain they were meant
// to be. Every value is on popularDomains (a test pins it).
var typoDomains = map[string]string{
	// gmail
	"gmial.com": "gmail.com", "gmai.com": "gmail.com", "gmaill.com": "gmail.com", "gamil.com": "gmail.com",
	"gnail.com": "gmail.com", "gmali.com": "gmail.com", "gmil.com": "gmail.com", "gmal.com": "gmail.com",
	"gemail.com": "gmail.com", "gmail.co": "gmail.com", "gmail.cm": "gmail.com", "gmail.con": "gmail.com",
	"gmail.om": "gmail.com", "gmail.vom": "gmail.com", "gmail.comm": "gmail.com", "gmail.coom": "gmail.com",
	"gmail.com.au": "gmail.com", "gmail.com.com": "gmail.com", "gmail.cim": "gmail.com", "gmail.xom": "gmail.com",
	"googlmail.com": "googlemail.com",
	// hotmail
	"hotmial.com": "hotmail.com", "hotmai.com": "hotmail.com", "hotmal.com": "hotmail.com", "hotmil.com": "hotmail.com",
	"hotamil.com": "hotmail.com", "hotmailcom.com": "hotmail.com", "hotmail.co": "hotmail.com",
	"hotmail.con": "hotmail.com", "hotmail.cm": "hotmail.com", "hotmaill.com": "hotmail.com",
	"hotmail.com.a": "hotmail.com.au", "hotmail.com.u": "hotmail.com.au", "hotmail.con.au": "hotmail.com.au",
	"hotmail.co.au": "hotmail.com.au", "hotmial.com.au": "hotmail.com.au",
	// outlook
	"outlok.com": "outlook.com", "outllok.com": "outlook.com", "outlool.com": "outlook.com", "outook.com": "outlook.com",
	"outlook.co": "outlook.com", "outlook.con": "outlook.com", "outlook.cm": "outlook.com", "oulook.com": "outlook.com",
	"outlook.com.a": "outlook.com.au", "outlok.com.au": "outlook.com.au", "outlook.co.au": "outlook.com.au",
	// live
	"live.con": "live.com", "live.com.a": "live.com.au",
	"live.co.au": "live.com.au",
	// yahoo
	"yahooo.com": "yahoo.com", "yaho.com": "yahoo.com", "yhoo.com": "yahoo.com", "yahou.com": "yahoo.com",
	"yahoo.co": "yahoo.com", "yahoo.con": "yahoo.com", "yahoo.cm": "yahoo.com", "yaoo.com": "yahoo.com",
	"yahoo.com.a": "yahoo.com.au", "yahooo.com.au": "yahoo.com.au", "yaho.com.au": "yahoo.com.au",
	"yahoo.co.au": "yahoo.com.au", "yahoo.con.au": "yahoo.com.au", "yahoo.com.u": "yahoo.com.au",
	"yahoo.co.u": "yahoo.co.uk", "yahoo.couk": "yahoo.co.uk",
	// icloud
	"iclould.com": "icloud.com", "icoud.com": "icloud.com", "icload.com": "icloud.com", "iclod.com": "icloud.com",
	"icloud.co": "icloud.com", "icloud.con": "icloud.com", "icloud.cm": "icloud.com", "iclould.com.au": "icloud.com",
	// bigpond, optus, telstra, tpg
	"bigpnd.com": "bigpond.com", "bigpon.com": "bigpond.com", "bigpond.co": "bigpond.com", "bigpond.con": "bigpond.com",
	"bigpond.net": "bigpond.net.au", "bigpond.net.a": "bigpond.net.au",
	"optusnet.com": "optusnet.com.au", "optusnet.com.a": "optusnet.com.au", "optusnet.co.au": "optusnet.com.au",
	"optusent.com.au": "optusnet.com.au", "optunet.com.au": "optusnet.com.au",
	"telstra.co": "telstra.com", "telstra.con": "telstra.com", "tpg.com.a": "tpg.com.au",
	"iinet.net": "iinet.net.au", "iinet.net.a": "iinet.net.au",
	// others
	"protonmial.com": "protonmail.com", "protonmal.com": "protonmail.com", "protonmail.co": "protonmail.com",
	"aol.con": "aol.com", "msn.con": "msn.com", "ymail.con": "ymail.com",
}

// notTypos are real mailbox domains that sit one edit away from a popular one (email.com is
// gmail.com minus a letter, mail.com is gmail.com with the g dropped): the fuzzy match must
// never treat them as a slip of the finger.
var notTypos = map[string]struct{}{
	"email.com": {}, "mail.com": {}, "gmx.com": {}, "gmx.net": {}, "gmx.de": {}, "zoho.com": {},
	"fastmail.com": {}, "fastmail.fm": {}, "yandex.com": {}, "rocketmail.com": {}, "hey.com": {},
	"outlook.de": {}, "outlook.fr": {}, "outlook.es": {}, "outlook.it": {}, "live.nl": {},
	"live.fr": {}, "live.de": {}, "live.it": {}, "yahoo.de": {}, "yahoo.fr": {}, "yahoo.es": {},
	"yahoo.it": {}, "yahoo.in": {}, "yahoo.ca": {}, "yahoo.co.nz": {}, "yahoo.co.in": {},
	"yahoo.co.jp": {}, "hotmail.fr": {}, "hotmail.de": {}, "hotmail.it": {}, "hotmail.es": {},
	"hotmail.co.nz": {}, "hotmail.ca": {}, "icloud.com.au": {},
	"y7mail.com": {}, "cloud.com": {}, // a Yahoo7 domain; a company
	// One letter from the .au of an Australian provider, and real: the Argentine ones.
	"yahoo.com.ar": {}, "hotmail.com.ar": {}, "outlook.com.ar": {},
}

// minFuzzyLabel is the shortest first label the distance-1 match is applied to. Short names
// (me, aol, msn, live) are one edit from many real domains, so they are matched through the
// reviewed map only.
const minFuzzyLabel = 5

var popularSet = func() map[string]struct{} {
	set := make(map[string]struct{}, len(popularDomains))
	for _, domain := range popularDomains {
		set[domain] = struct{}{}
	}
	return set
}()

// suggestDomain returns the popular domain the given domain was probably meant to be, or
// "" when it is not a typo: a popular domain is never one, nor a real domain on notTypos.
// The reviewed map decides first; the Damerau-Levenshtein distance-1 match against the
// popular list catches the slips the map lacks.
//
// reviewed says which of the two answered. A reviewed misspelling (gmial.com) is a typo whatever
// DNS says. A distance-1 match alone is only a hint: a real domain can be one edit from a popular
// one (cloud.com is icloud.com minus a letter, and a company's), so the caller rejects it only
// when DNS says the domain cannot receive mail.
func suggestDomain(domain string) (fixed string, reviewed bool) {
	if _, ok := popularSet[domain]; ok {
		return "", false
	}
	if fixed, ok := typoDomains[domain]; ok {
		return fixed, true
	}
	if _, ok := notTypos[domain]; ok {
		return "", false
	}
	for _, candidate := range popularDomains {
		if !fuzzyEligible(candidate) {
			continue
		}
		if withinOneEdit(domain, candidate) {
			return candidate, false
		}
	}
	return "", false
}

func fuzzyEligible(candidate string) bool {
	label := candidate
	if dot := strings.IndexByte(candidate, '.'); dot >= 0 {
		label = candidate[:dot]
	}
	return len(label) >= minFuzzyLabel
}

// withinOneEdit reports whether a and b differ by exactly one insertion, deletion,
// substitution or transposition of two adjacent characters (Damerau-Levenshtein distance 1).
func withinOneEdit(a, b string) bool {
	if a == b {
		return false
	}
	la, lb := len(a), len(b)
	if la-lb > 1 || lb-la > 1 {
		return false
	}
	i := 0
	for i < la && i < lb && a[i] == b[i] {
		i++
	}
	switch {
	case la == lb:
		// One substitution, or one transposition of the pair at i.
		if a[i+1:] == b[i+1:] {
			return true
		}
		return i+1 < la && a[i] == b[i+1] && a[i+1] == b[i] && a[i+2:] == b[i+2:]
	case la+1 == lb:
		return a[i:] == b[i+1:]
	default:
		return a[i+1:] == b[i:]
	}
}
