package addresscheck

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"time"
)

// Resolver is the part of a DNS resolver the check uses. *net.Resolver satisfies it, so the
// container's system resolver (the one SMTP sending already uses) is the default; tests inject
// their own.
type Resolver interface {
	LookupMX(ctx context.Context, name string) ([]*net.MX, error)
	LookupHost(ctx context.Context, host string) ([]string, error)
}

// domainState is what DNS says about a domain's ability to receive mail.
type domainState int

// domainFacts is a domain's state and its MX host names, what one lookup answered.
type domainFacts struct {
	state domainState
	hosts []string
}

const (
	// domainMailable: the domain has an MX, or no MX but an A/AAAA record (RFC 5321 implicit MX).
	domainMailable domainState = iota
	// domainNoMail: the domain does not exist, has neither MX nor address records, or its only
	// MX is the null MX ("."): it cannot receive mail.
	domainNoMail
	// domainUnknown: a timeout or SERVFAIL. Not proof of anything, so never cached and never a
	// reason to reject.
	domainUnknown
)

// How long an answer is kept. A mailable answer is stable; a dead one is re-asked sooner, since
// a domain registered yesterday starts to resolve; an unknown one is not kept at all.
const (
	positiveTTL = 24 * time.Hour
	negativeTTL = 6 * time.Hour
)

type mxEntry struct {
	state   domainState
	hosts   []string
	expires time.Time
}

// mxCache keeps domain answers in process.
type mxCache struct {
	mu      sync.Mutex
	entries map[string]mxEntry
	now     func() time.Time
}

func newMXCache(now func() time.Time) *mxCache {
	return &mxCache{entries: make(map[string]mxEntry), now: now}
}

func (c *mxCache) get(domain string) (domainState, []string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[domain]
	if !ok {
		return 0, nil, false
	}
	if !c.now().Before(entry.expires) {
		delete(c.entries, domain)
		return 0, nil, false
	}
	return entry.state, entry.hosts, true
}

// put keeps a definite answer; an unknown one is dropped on purpose.
func (c *mxCache) put(domain string, state domainState, hosts []string) {
	var ttl time.Duration
	switch state {
	case domainMailable:
		ttl = positiveTTL
	case domainNoMail:
		ttl = negativeTTL
	default:
		return
	}
	c.mu.Lock()
	c.entries[domain] = mxEntry{state: state, hosts: hosts, expires: c.now().Add(ttl)}
	c.mu.Unlock()
}

// lookupDomain asks DNS once whether the domain can receive mail, and answers with the MX host
// names it found (nil for a domain that receives by its implicit MX or not at all).
func lookupDomain(ctx context.Context, resolver Resolver, domain string) (domainState, []string) {
	mx, err := resolver.LookupMX(ctx, domain)
	if err == nil && len(mx) > 0 {
		var hosts []string
		for _, record := range mx {
			if record.Host != "." {
				// A trailing dot is the root label, not part of the name.
				hosts = append(hosts, strings.ToLower(strings.TrimSuffix(record.Host, ".")))
			}
		}
		if len(hosts) > 0 {
			return domainMailable, hosts
		}
		// Every MX is the null MX (RFC 7505): the domain says it takes no mail.
		return domainNoMail, nil
	}
	if err != nil && !isNotFound(err) {
		return domainUnknown, nil
	}
	// No MX records: the domain's own address is the implicit MX.
	addrs, err := resolver.LookupHost(ctx, domain)
	if err == nil && len(addrs) > 0 {
		return domainMailable, nil
	}
	if err != nil && !isNotFound(err) {
		return domainUnknown, nil
	}
	return domainNoMail, nil
}

// isNotFound reports a definite "no such name / no such record" answer, as opposed to a
// timeout, SERVFAIL or a cancelled lookup.
func isNotFound(err error) bool {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return dnsErr.IsNotFound && !dnsErr.IsTimeout && !dnsErr.IsTemporary
	}
	return false
}
