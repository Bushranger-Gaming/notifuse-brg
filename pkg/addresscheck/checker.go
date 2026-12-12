package addresscheck

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	emailverifier "github.com/AfterShip/email-verifier"
)

const (
	// lookupTimeout bounds one domain lookup.
	lookupTimeout = 2 * time.Second
	// maxParallelLookups bounds the lookups of one batch that run at once.
	maxParallelLookups = 16
)

// Checker applies the rules. It is safe for concurrent use; one Checker is shared by the whole
// process so that its domain cache is.
type Checker struct {
	resolver Resolver
	// noDNS skips the DNS rules: every domain that passed the earlier rules is taken as able to
	// receive mail. For a host with no outbound DNS, and for the test harness.
	noDNS    bool
	cache    *mxCache
	timeout  time.Duration
	parallel int
	// verifier is AfterShip's email-verifier, used for its parser, its disposable list, its role
	// list and its free-provider list only. Typos stay with typo.go: AfterShip knows no Australian
	// provider, answers gmail.com.au with kmail.com.au, and lists gmial.com and its like as
	// disposable, which loses the correction. Its SMTP check is off and its
	// list auto-update is off: it never opens a connection of its own, and the DNS rules below
	// (implicit MX, null MX, the cache) stay this package's.
	verifier *emailverifier.Verifier
}

// Options switch rules of the check off for a caller whose workspace chose so. The zero value
// runs every rule.
type Options struct {
	// SkipDisposable leaves the disposable-domain rule out.
	SkipDisposable bool
	// SkipTypo leaves the domain typo rule out (no suggestion, no typo rejection).
	SkipTypo bool
}

// New returns a Checker over the given resolver, or the system resolver when nil.
func New(resolver Resolver) *Checker {
	return newChecker(resolver, time.Now)
}

// NewWithoutDNS returns a Checker that runs every rule except the DNS ones: it never looks a
// domain up, so no address is ever no_mail_domain or dns_unavailable.
func NewWithoutDNS() *Checker {
	c := newChecker(nil, time.Now)
	c.noDNS = true
	return c
}

func newChecker(resolver Resolver, now func() time.Time) *Checker {
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	return &Checker{
		resolver: resolver,
		cache:    newMXCache(now),
		timeout:  lookupTimeout,
		parallel: maxParallelLookups,
		verifier: emailverifier.NewVerifier().DisableSMTPCheck().DisableCatchAllCheck().DisableAutoUpdateDisposable(),
	}
}

// Check checks one address.
func (c *Checker) Check(ctx context.Context, email string, known Known) Result {
	return c.CheckBatch(ctx, []string{email}, known)[0]
}

// CheckBatch checks addresses with every rule on. See CheckBatchWith.
func (c *Checker) CheckBatch(ctx context.Context, emails []string, known Known) []Result {
	return c.CheckBatchWith(ctx, emails, known, Options{})
}

// CheckBatchWith checks addresses, returning one Result per input, in order. Each distinct domain
// is looked up at most once for the whole batch, at most maxParallelLookups at a time, and only
// for the addresses that reach the DNS rule: an address already decided by an earlier rule
// costs no lookup.
func (c *Checker) CheckBatchWith(ctx context.Context, emails []string, known Known, opts Options) []Result {
	results := make([]Result, len(emails))
	// Addresses that passed every rule before the DNS one, by index, and their domain.
	type pending struct {
		index  int
		local  string
		domain string
		// suggested is the popular domain one edit away (suggestDomain). That match is
		// fuzzy (a real company's domain can sit one edit from a popular one), so it is a typo
		// only when DNS says the domain cannot receive mail; with a mail server the address is
		// risky and the suggestion is carried for the report.
		suggested string
	}
	var queue []pending
	domains := make(map[string]struct{})

	for i, raw := range emails {
		email := strings.ToLower(strings.TrimSpace(raw))
		results[i] = Result{Email: email, Source: SourceImportRules}

		local, domain, ok := c.splitAddress(email)
		if !ok {
			results[i].decide(StatusInvalid, ReasonSyntax,
				"The email address is not valid: it needs one @, a name before it and a real domain after it", "")
			continue
		}
		results[i].Free = c.verifier.IsFreeDomain(domain)
		if cause, suppressed := known.Suppressed[email]; suppressed {
			if cause == CauseComplained {
				results[i].decide(StatusInvalid, ReasonSuppressedComplaint,
					"This address complained about our email and stays suppressed", "")
			} else {
				results[i].decide(StatusInvalid, ReasonSuppressedBounced,
					"This address hard-bounced before and stays suppressed", "")
			}
			continue
		}
		if known.Delivered[email] {
			// We already delivered to this mailbox: no rule below can know better.
			results[i].Status = StatusValid
			results[i].Source = SourceDeliveryHistory
			continue
		}
		suggested := ""
		if !opts.SkipTypo {
			var reviewed bool
			suggested, reviewed = suggestDomain(domain)
			if reviewed {
				// A misspelling a person reviewed is a typo whatever DNS or the disposable list say:
				// the address carries its correction instead of being called disposable.
				results[i].decide(StatusInvalid, ReasonTypoDomain,
					fmt.Sprintf("The domain %s looks like a typo of %s", domain, suggested), local+"@"+suggested)
				continue
			}
		}
		if !opts.SkipDisposable && c.verifier.IsDisposable(domain) {
			suggestion := ""
			if suggested != "" {
				suggestion = local + "@" + suggested
			}
			results[i].decide(StatusInvalid, ReasonDisposable,
				fmt.Sprintf("The domain %s is a disposable email service", domain), suggestion)
			continue
		}
		queue = append(queue, pending{index: i, local: local, domain: domain, suggested: suggested})
		domains[domain] = struct{}{}
	}

	states := c.lookupDomains(ctx, domains)
	for _, p := range queue {
		suggestion := ""
		if p.suggested != "" {
			suggestion = p.local + "@" + p.suggested
		}
		results[p.index].MXHosts = states[p.domain].hosts
		switch states[p.domain].state {
		case domainNoMail:
			if p.suggested != "" {
				// One edit from a popular domain, and no mail server: a slip of the finger.
				results[p.index].decide(StatusInvalid, ReasonTypoDomain,
					fmt.Sprintf("The domain %s looks like a typo of %s", p.domain, p.suggested), suggestion)
				continue
			}
			results[p.index].decide(StatusInvalid, ReasonNoMailDomain,
				fmt.Sprintf("The domain %s cannot receive email", p.domain), "")
		case domainUnknown:
			results[p.index].decide(StatusRisky, ReasonDNSUnavailable,
				fmt.Sprintf("The domain %s could not be checked right now (DNS did not answer)", p.domain), suggestion)
		default:
			switch {
			case c.isRole(p.local):
				results[p.index].decide(StatusRisky, ReasonRole,
					fmt.Sprintf("%s@ is a shared role address, not a person", p.local), suggestion)
			case p.suggested != "":
				results[p.index].decide(StatusRisky, ReasonMailboxUnknown,
					fmt.Sprintf("The domain %s looks like a typo of %s but accepts email, and nobody has confirmed that this mailbox exists", p.domain, p.suggested), suggestion)
			default:
				results[p.index].decide(StatusRisky, ReasonMailboxUnknown,
					"The domain accepts email but nobody has confirmed that this mailbox exists", "")
			}
		}
	}
	return results
}

// isRole reports whether the local part is a role name. A '+tag' suffix does not hide it:
// info+promo@ is still info@.
func (c *Checker) isRole(local string) bool {
	local = strings.ToLower(local)
	if plus := strings.IndexByte(local, '+'); plus > 0 {
		local = local[:plus]
	}
	return c.verifier.IsRoleAccount(local)
}

// lookupDomains resolves every domain once: from the cache when it holds a definite answer,
// otherwise through the resolver, with a bounded number of lookups in flight. It answers each
// domain's state and, for a domain with MX records, their host names.
func (c *Checker) lookupDomains(ctx context.Context, domains map[string]struct{}) map[string]domainFacts {
	facts := make(map[string]domainFacts, len(domains))
	if c.noDNS {
		for domain := range domains {
			facts[domain] = domainFacts{state: domainMailable}
		}
		return facts
	}
	var toLookup []string
	for domain := range domains {
		if state, hosts, ok := c.cache.get(domain); ok {
			facts[domain] = domainFacts{state: state, hosts: hosts}
			continue
		}
		toLookup = append(toLookup, domain)
	}
	if len(toLookup) == 0 {
		return facts
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, c.parallel)
	for _, domain := range toLookup {
		wg.Add(1)
		slots <- struct{}{}
		go func(domain string) {
			defer wg.Done()
			defer func() { <-slots }()
			lookupCtx, cancel := context.WithTimeout(ctx, c.timeout)
			state, hosts := lookupDomain(lookupCtx, c.resolver, domain)
			cancel()
			// A lookup cut short by the caller's own cancellation says nothing about the domain.
			if ctx.Err() != nil {
				state, hosts = domainUnknown, nil
			}
			c.cache.put(domain, state, hosts)
			mu.Lock()
			facts[domain] = domainFacts{state: state, hosts: hosts}
			mu.Unlock()
		}(domain)
	}
	wg.Wait()
	return facts
}

func (r *Result) decide(status Status, code, reason, suggestion string) {
	r.Status = status
	r.ReasonCode = code
	r.Reason = reason
	r.Suggestion = suggestion
}
