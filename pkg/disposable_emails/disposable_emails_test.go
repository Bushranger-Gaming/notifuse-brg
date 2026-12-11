package disposable_emails

import (
	"bufio"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsDisposableEmail(t *testing.T) {
	tests := []struct {
		domain string
		want   bool
	}{
		// Throwaway mailbox services that are on the CC0 list.
		{domain: "mailinator.com", want: true},
		{domain: "guerrillamail.com", want: true},
		{domain: "10minutemail.com", want: true},
		{domain: "yopmail.com", want: true},
		{domain: "disposable-email.ml", want: true},
		// The mailbox providers of real players, the Australian ones included, are not.
		{domain: "gmail.com", want: false},
		{domain: "outlook.com", want: false},
		{domain: "hotmail.com", want: false},
		{domain: "yahoo.com", want: false},
		{domain: "icloud.com", want: false},
		{domain: "bigpond.com", want: false},
		{domain: "optusnet.com.au", want: false},
		{domain: "live.com.au", want: false},
		{domain: "example.com", want: false},
		{domain: "", want: false},
		// A domain is looked up, not an address: the whole address never matches.
		{domain: "someone@mailinator.com", want: false},
		// Case and a trailing dot do not hide a domain.
		{domain: "MailInator.COM", want: true},
		{domain: "mailinator.com.", want: true},
		// Exact domains only: the parent of a listed subdomain is not listed because of it.
		{domain: "dynv6.net", want: false},
	}

	for _, test := range tests {
		t.Run(test.domain, func(t *testing.T) {
			assert.Equal(t, test.want, IsDisposableEmail(test.domain))
		})
	}
}

// The embedded file is the CC0 list: a few thousand to some tens of thousands of domains. The
// bounds are wide on purpose, a refresh moves the count, but they hold out the much larger scrape
// this package used to carry, and an empty or truncated download.
func TestEmbeddedListSize(t *testing.T) {
	set := loadSet(domainsData)

	assert.GreaterOrEqual(t, len(set), 3000, "the list is not truncated")
	assert.LessOrEqual(t, len(set), 30000, "the list is the CC0 one, not a 100k+ scrape")
}

// The data file's own shape: a header that says where it came from, then clean domains.
func TestEmbeddedListFormat(t *testing.T) {
	var comments []string
	scanner := bufio.NewScanner(strings.NewReader(domainsData))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	domains := 0
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "#") {
			comments = append(comments, line)
			continue
		}
		require.NotEmpty(t, line, "no blank lines in the data")
		domains++
		require.Equal(t, strings.ToLower(line), line, "lower case: %q", line)
		require.Equal(t, strings.TrimSpace(line), line, "no stray space: %q", line)
		require.Contains(t, line, ".", "a domain has a dot: %q", line)
		require.NotContains(t, line, "@", "a domain, not an address: %q", line)
		require.NotContains(t, line, " ", "one domain per line: %q", line)
	}
	require.NoError(t, scanner.Err())
	assert.Equal(t, domains, len(loadSet(domainsData)), "no domain is listed twice")

	// The header names the source, the licence and the date the list was fetched, and the refresh script.
	header := strings.Join(comments, "\n")
	assert.Contains(t, header, "https://github.com/disposable-email-domains/disposable-email-domains")
	assert.Contains(t, header, "disposable_email_blocklist.conf")
	assert.Contains(t, header, "CC0")
	assert.Regexp(t, `Fetched: \d{4}-\d{2}-\d{2}`, header)
	assert.Contains(t, header, "scripts/refresh-disposable-domains.sh")
}

// A listed mailbox provider would reject real players at every import and subscribe form: the
// refresh script refuses such a list, and this holds the committed data to the same rule.
func TestEmbeddedListHoldsNoMajorMailboxProvider(t *testing.T) {
	for _, provider := range []string{
		"gmail.com", "googlemail.com", "outlook.com", "hotmail.com", "live.com", "msn.com",
		"yahoo.com", "yahoo.com.au", "icloud.com", "me.com", "aol.com", "proton.me", "protonmail.com",
		"bigpond.com", "bigpond.net.au", "optusnet.com.au", "telstra.com", "live.com.au",
		"hotmail.com.au", "outlook.com.au", "iinet.net.au", "tpg.com.au", "westnet.com.au",
	} {
		assert.False(t, IsDisposableEmail(provider), "%s is a real mailbox provider", provider)
	}
}
