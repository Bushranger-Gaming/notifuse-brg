package config

import (
	"strings"
)

// asciiSpace is what is trimmed from a list entry or a host: ASCII white space only. A Unicode space
// (a no-break space pasted from a document) is not trimmed, so the entry fails the ASCII check and
// is refused by position rather than quietly accepted.
const asciiSpace = " \t\n\v\f\r"

// NormalizeHost puts a hostname in the one form the custom-endpoint allow-list compares in: trimmed
// of ASCII white space, lower-cased with ASCII-only lowering, without a single trailing dot. The list
// entries and the host of a workspace's custom endpoint both go through it, so they cannot drift
// apart. A port is not part of a hostname; callers that start from a URL take url.URL.Hostname(),
// which has already dropped it.
//
// Hostnames here are ASCII. A host with any non-ASCII byte is not normalised but refused: the result
// is "", which is no hostname. This is checked BEFORE any case folding, because Unicode lower-casing
// maps look-alikes onto ASCII letters (U+0130, capital I with dot above, and U+212A, the Kelvin sign,
// lower-case to "i" and "k"), and a browser resolves such a host as its own punycode name, not as the
// allow-listed one. An internationalised name has to be written in its punycode ("xn--") form, and is
// compared as written.
func NormalizeHost(host string) string {
	host = strings.Trim(host, asciiSpace)
	for i := 0; i < len(host); i++ {
		if host[i] >= 0x80 {
			return ""
		}
	}
	lower := []byte(host)
	for i, c := range lower {
		if 'A' <= c && c <= 'Z' {
			lower[i] = c + ('a' - 'A')
		}
	}
	return strings.TrimSuffix(string(lower), ".")
}

// IsExactHostname reports whether host (already through NormalizeHost) is one concrete DNS hostname:
// dot-separated labels of 1 to 63 characters from a-z, 0-9 and hyphen, no label starting or ending
// with a hyphen, 253 characters at most. A wildcard, a URL, a port, an IPv6 address or anything with
// a non-ASCII letter is not one. A single label such as "localhost" is.
//
// An IPv4 address is not one either, in any form a browser accepts: under the WHATWG URL rule a host
// whose last label is all digits, or a 0x hexadecimal number, is an IPv4 host ("127.0.0.1", "127.1",
// "2130706433", "0x7f000001", "0177.0.0.1", "0x7f.1"), so such a host is refused here, not read as a
// name.
func IsExactHostname(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return false
			}
		}
	}
	return !endsInNumber(labels[len(labels)-1])
}

// endsInNumber reports whether a (lower-case, ASCII) last label makes its host an IPv4 address to a
// browser: all decimal digits, or "0x" followed by hexadecimal digits (possibly none).
func endsInNumber(label string) bool {
	if strings.HasPrefix(label, "0x") {
		for i := 2; i < len(label); i++ {
			c := label[i]
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
				return false
			}
		}
		return true
	}
	for i := 0; i < len(label); i++ {
		if label[i] < '0' || label[i] > '9' {
			return false
		}
	}
	return label != ""
}

// ParseCustomEndpointTrustedHosts reads CUSTOM_ENDPOINT_TRUSTED_HOSTS: a comma-separated list of exact
// hostnames whose workspace custom endpoint skips the DNS ownership check. Each entry is trimmed,
// lower-cased (ASCII only) and stripped of one trailing dot; a repeat is dropped. There are no
// wildcards and no non-ASCII: an entry that contains "*", a non-ASCII character, or is otherwise not
// an exact hostname (a URL, an IP address in any notation) is left out and its 1-based position in the
// list comes back in ignored, so a caller can say which entry was refused without repeating its value.
// An empty entry (a trailing comma, ", ,") is skipped without a report. An empty or unset value yields
// no hosts and no ignored positions.
func ParseCustomEndpointTrustedHosts(raw string) (hosts []string, ignored []int) {
	seen := make(map[string]bool)
	for i, entry := range strings.Split(raw, ",") {
		if strings.Trim(entry, asciiSpace) == "" {
			continue
		}
		host := NormalizeHost(entry)
		if !IsExactHostname(host) {
			ignored = append(ignored, i+1)
			continue
		}
		if !seen[host] {
			seen[host] = true
			hosts = append(hosts, host)
		}
	}
	return hosts, ignored
}
