// Package disposable_emails answers one question: is this domain a throwaway mailbox service?
//
// The list is the CC0 "disposable-email-domains" blocklist, kept as a data file next to this
// code (domains.txt) and embedded in the binary.
//
//	Source:  https://github.com/disposable-email-domains/disposable-email-domains
//	         (file disposable_email_blocklist.conf)
//	Licence: CC0 1.0 Universal, a public domain dedication
//	Fetched: the date is in the header of domains.txt, which the refresh script rewrites
//	Refresh: scripts/refresh-disposable-domains.sh, as a monthly pull request
//
// This is the only disposable list in the code base: the address check (pkg/addresscheck) and the
// Supabase before-user-created hook both ask it, with a domain.
package disposable_emails

import (
	_ "embed"
	"strings"
	"sync"
)

// domainsData is domains.txt: a header of # comments, then one domain per line.
//
//go:embed domains.txt
var domainsData string

var (
	disposableSet     map[string]struct{}
	disposableSetOnce sync.Once
)

// loadSet parses the embedded list into a set. Blank lines and # comments are skipped.
func loadSet(data string) map[string]struct{} {
	lines := strings.Split(data, "\n")
	set := make(map[string]struct{}, len(lines))
	for _, line := range lines {
		line = strings.ToLower(strings.TrimSpace(line))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		set[line] = struct{}{}
	}
	return set
}

// IsDisposableEmail reports whether the given DOMAIN (not a full address) is on the list. The
// match is on the exact domain, case-insensitively. The list is held as a set, built once on
// first use: the import address check asks for every distinct domain of a batch.
func IsDisposableEmail(domain string) bool {
	disposableSetOnce.Do(func() {
		disposableSet = loadSet(domainsData)
	})
	domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	_, ok := disposableSet[domain]
	return ok
}
