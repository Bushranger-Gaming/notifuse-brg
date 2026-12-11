package config

import (
	"net"
	"strings"
)

// NormalizeHost puts a hostname in the one form the custom-endpoint allow-list compares in: trimmed,
// lower-cased, without a single trailing dot. The list entries and the host of a workspace's custom
// endpoint both go through it, so they cannot drift apart. A port is not part of a hostname; callers
// that start from a URL take url.URL.Hostname(), which has already dropped it.
func NormalizeHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
}

// IsExactHostname reports whether host (already through NormalizeHost) is one concrete DNS hostname:
// dot-separated labels of 1 to 63 characters from a-z, 0-9 and hyphen, no label starting or ending
// with a hyphen, 253 characters at most. A wildcard, an IP address, a URL, a port or anything with a
// non-ASCII letter is not one. (A single label such as "localhost" is.)
func IsExactHostname(host string) bool {
	if host == "" || len(host) > 253 || net.ParseIP(host) != nil {
		return false
	}
	for _, label := range strings.Split(host, ".") {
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
	return true
}

// ParseCustomEndpointTrustedHosts reads CUSTOM_ENDPOINT_TRUSTED_HOSTS: a comma-separated list of exact
// hostnames whose workspace custom endpoint skips the DNS ownership check. Each entry is trimmed,
// lower-cased and stripped of one trailing dot; a repeat is dropped. There are no wildcards: an entry
// that contains "*", or is otherwise not a valid hostname, is left out and its 1-based position in
// the list comes back in ignored, so a caller can say which entry was refused without repeating its
// value. An empty entry (a trailing comma, ", ,") is skipped without a report. An empty or unset
// value yields no hosts and no ignored positions.
func ParseCustomEndpointTrustedHosts(raw string) (hosts []string, ignored []int) {
	seen := make(map[string]bool)
	for i, entry := range strings.Split(raw, ",") {
		host := NormalizeHost(entry)
		if strings.TrimSpace(entry) == "" {
			continue
		}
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
