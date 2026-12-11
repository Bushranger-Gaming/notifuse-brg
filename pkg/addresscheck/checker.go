package addresscheck

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/pkg/disposable_emails"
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
	}
}

// Check checks one address.
func (c *Checker) Check(ctx context.Context, email string, known Known) Result {
	return c.CheckBatch(ctx, []string{email}, known)[0]
}

// CheckBatch checks addresses, returning one Result per input, in order. Each distinct domain
// is looked up at most once for the whole batch, at most maxParallelLookups at a time, and only
// for the addresses that reach the DNS rule: an address already decided by an earlier rule
// costs no lookup.
func (c *Checker) CheckBatch(ctx context.Context, emails []string, known Known) []Result {
	results := make([]Result, len(emails))
	// Addresses that passed every rule before the DNS one, by index, and their domain.
	type pending struct {
		index  int
		local  string
		domain string
		// fuzzy is the popular domain a distance-1 match found (never a reviewed misspelling,
		// which is decided before DNS): it is a typo only when DNS says the domain cannot receive mail.
		fuzzy string
	}
	var queue []pending
	domains := make(map[string]struct{})

	for i, raw := range emails {
		email := strings.ToLower(strings.TrimSpace(raw))
		results[i] = Result{Email: email, Source: SourceImportRules}

		local, domain, ok := splitAddress(email)
		if !ok {
			results[i].decide(StatusInvalid, ReasonSyntax,
				"The email address is not valid: it needs one @, a name before it and a real domain after it", "")
			continue
		}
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
		fixed, reviewed := suggestDomain(domain)
		if fixed != "" && reviewed {
			results[i].decide(StatusInvalid, ReasonTypoDomain,
				fmt.Sprintf("The domain %s looks like a typo of %s", domain, fixed), local+"@"+fixed)
			continue
		}
		if disposable_emails.IsDisposableEmail(domain) {
			results[i].decide(StatusInvalid, ReasonDisposable,
				fmt.Sprintf("The domain %s is a disposable email service", domain), "")
			continue
		}
		queue = append(queue, pending{index: i, local: local, domain: domain, fuzzy: fixed})
		domains[domain] = struct{}{}
	}

	states := c.lookupDomains(ctx, domains)
	for _, p := range queue {
		switch states[p.domain] {
		case domainNoMail:
			if p.fuzzy != "" {
				// One edit from a popular domain, and no mail server: a slip of the finger.
				results[p.index].decide(StatusInvalid, ReasonTypoDomain,
					fmt.Sprintf("The domain %s looks like a typo of %s", p.domain, p.fuzzy), p.local+"@"+p.fuzzy)
				continue
			}
			results[p.index].decide(StatusInvalid, ReasonNoMailDomain,
				fmt.Sprintf("The domain %s cannot receive email", p.domain), "")
		case domainUnknown:
			results[p.index].decide(StatusRisky, ReasonDNSUnavailable,
				fmt.Sprintf("The domain %s could not be checked right now (DNS did not answer)", p.domain), "")
		default:
			if isRoleLocal(p.local) {
				results[p.index].decide(StatusRisky, ReasonRole,
					fmt.Sprintf("%s@ is a shared role address, not a person", p.local), "")
			} else {
				results[p.index].decide(StatusRisky, ReasonMailboxUnknown,
					"The domain accepts email but nobody has confirmed that this mailbox exists", "")
			}
		}
	}
	return results
}

// lookupDomains resolves every domain once: from the cache when it holds a definite answer,
// otherwise through the resolver, with a bounded number of lookups in flight.
func (c *Checker) lookupDomains(ctx context.Context, domains map[string]struct{}) map[string]domainState {
	states := make(map[string]domainState, len(domains))
	if c.noDNS {
		for domain := range domains {
			states[domain] = domainMailable
		}
		return states
	}
	var toLookup []string
	for domain := range domains {
		if state, ok := c.cache.get(domain); ok {
			states[domain] = state
			continue
		}
		toLookup = append(toLookup, domain)
	}
	if len(toLookup) == 0 {
		return states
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
			state := lookupDomain(lookupCtx, c.resolver, domain)
			cancel()
			// A lookup cut short by the caller's own cancellation says nothing about the domain.
			if ctx.Err() != nil {
				state = domainUnknown
			}
			c.cache.put(domain, state)
			mu.Lock()
			states[domain] = state
			mu.Unlock()
		}(domain)
	}
	wg.Wait()
	return states
}

func (r *Result) decide(status Status, code, reason, suggestion string) {
	r.Status = status
	r.ReasonCode = code
	r.Reason = reason
	r.Suggestion = suggestion
}
