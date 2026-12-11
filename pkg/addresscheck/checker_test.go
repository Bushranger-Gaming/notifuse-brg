package addresscheck

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeResolver answers from a table and counts what it was asked. There is no real NXDOMAIN or
// SERVFAIL fixture to point at, so the resolver is the one injected seam; the rules and the
// cache run for real above it.
type fakeResolver struct {
	mu       sync.Mutex
	mx       map[string]resolverAnswer[[]*net.MX]
	hosts    map[string]resolverAnswer[[]string]
	mxCalls  map[string]int
	inFlight int32
	maxSeen  int32
	delay    time.Duration
}

type resolverAnswer[T any] struct {
	value T
	err   error
}

func newFakeResolver() *fakeResolver {
	return &fakeResolver{
		mx:      map[string]resolverAnswer[[]*net.MX]{},
		hosts:   map[string]resolverAnswer[[]string]{},
		mxCalls: map[string]int{},
	}
}

var errNXDomain = &net.DNSError{Err: "no such host", IsNotFound: true}
var errServfail = &net.DNSError{Err: "server misbehaving", IsTemporary: true}
var errTimeout = &net.DNSError{Err: "i/o timeout", IsTimeout: true, IsTemporary: true}

func (f *fakeResolver) mailable(domain string) {
	f.mx[domain] = resolverAnswer[[]*net.MX]{value: []*net.MX{{Host: "mx." + domain + ".", Pref: 10}}}
}

func (f *fakeResolver) LookupMX(ctx context.Context, name string) ([]*net.MX, error) {
	now := atomic.AddInt32(&f.inFlight, 1)
	for {
		seen := atomic.LoadInt32(&f.maxSeen)
		if now <= seen || atomic.CompareAndSwapInt32(&f.maxSeen, seen, now) {
			break
		}
	}
	defer atomic.AddInt32(&f.inFlight, -1)
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mxCalls[name]++
	if a, ok := f.mx[name]; ok {
		return a.value, a.err
	}
	return nil, errNXDomain
}

func (f *fakeResolver) LookupHost(ctx context.Context, host string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if a, ok := f.hosts[host]; ok {
		return a.value, a.err
	}
	return nil, errNXDomain
}

func (f *fakeResolver) calls(domain string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mxCalls[domain]
}

func TestRules_EachReasonCode(t *testing.T) {
	r := newFakeResolver()
	r.mailable("example.com")
	r.hosts["a-only.example"] = resolverAnswer[[]string]{value: []string{"192.0.2.1"}}
	r.mx["nullmx.example"] = resolverAnswer[[]*net.MX]{value: []*net.MX{{Host: ".", Pref: 0}}}
	r.mx["servfail.example"] = resolverAnswer[[]*net.MX]{err: errServfail}
	r.mx["timeout.example"] = resolverAnswer[[]*net.MX]{err: errTimeout}
	c := New(r)

	cases := []struct {
		name       string
		email      string
		known      Known
		status     Status
		code       string
		suggestion string
		source     string
	}{
		{"syntax: no at", "nobody.example.com", Known{}, StatusInvalid, ReasonSyntax, "", SourceImportRules},
		{"suppressed bounce", "gone@example.com", Known{Suppressed: map[string]string{"gone@example.com": CauseBounced}}, StatusInvalid, ReasonSuppressedBounced, "", SourceImportRules},
		{"suppressed complaint", "angry@example.com", Known{Suppressed: map[string]string{"angry@example.com": CauseComplained}}, StatusInvalid, ReasonSuppressedComplaint, "", SourceImportRules},
		{"typo domain with suggestion", "Sam@Gmail.con", Known{}, StatusInvalid, ReasonTypoDomain, "sam@gmail.com", SourceImportRules},
		// AfterShip's disposable list holds the look-alike domains of the big providers.
		{"typo-trap domain is on the disposable list", "Sam@Gmial.com", Known{}, StatusInvalid, ReasonDisposable, "", SourceImportRules},
		{"disposable typo of a popular domain carries the suggestion", "sam@gmaill.com", Known{}, StatusInvalid, ReasonDisposable, "sam@gmail.com", SourceImportRules},
		{"disposable", "x@mailinator.com", Known{}, StatusInvalid, ReasonDisposable, "", SourceImportRules},
		{"domain does not exist", "x@nxdomain.example", Known{}, StatusInvalid, ReasonNoMailDomain, "", SourceImportRules},
		{"null MX", "x@nullmx.example", Known{}, StatusInvalid, ReasonNoMailDomain, "", SourceImportRules},
		{"no MX but an A record is mailable", "x@a-only.example", Known{}, StatusRisky, ReasonMailboxUnknown, "", SourceImportRules},
		{"SERVFAIL is risky, never invalid", "x@servfail.example", Known{}, StatusRisky, ReasonDNSUnavailable, "", SourceImportRules},
		{"timeout is risky, never invalid", "x@timeout.example", Known{}, StatusRisky, ReasonDNSUnavailable, "", SourceImportRules},
		{"role address", "info@example.com", Known{}, StatusRisky, ReasonRole, "", SourceImportRules},
		{"role address with a tag", "Support+promo@example.com", Known{}, StatusRisky, ReasonRole, "", SourceImportRules},
		{"nothing known against it", "jane@example.com", Known{}, StatusRisky, ReasonMailboxUnknown, "", SourceImportRules},
		{"delivered before is valid", "jane@example.com", Known{Delivered: map[string]bool{"jane@example.com": true}}, StatusValid, "", "", SourceDeliveryHistory},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := c.Check(context.Background(), tc.email, tc.known)
			assert.Equal(t, tc.status, got.Status)
			assert.Equal(t, tc.code, got.ReasonCode)
			assert.Equal(t, tc.suggestion, got.Suggestion)
			assert.Equal(t, tc.source, got.Source)
			if tc.status != StatusValid {
				assert.NotEmpty(t, got.Reason, "every failing rule says why in plain words")
			}
		})
	}
}

func TestRules_AreAppliedInOrder(t *testing.T) {
	r := newFakeResolver()
	c := New(r)

	// Syntax beats suppression: an address with no @ is never looked up anywhere.
	got := c.Check(context.Background(), "bad address", Known{Suppressed: map[string]string{"bad address": CauseBounced}})
	assert.Equal(t, ReasonSyntax, got.ReasonCode)

	// A suppression beats everything after it, a delivery on record included: the address
	// complained after the delivery.
	both := Known{
		Suppressed: map[string]string{"a@mailinator.com": CauseComplained},
		Delivered:  map[string]bool{"a@mailinator.com": true},
	}
	got = c.Check(context.Background(), "a@mailinator.com", both)
	assert.Equal(t, ReasonSuppressedComplaint, got.ReasonCode)

	// A delivery on record beats the typo, disposable and DNS rules, and costs no lookup.
	got = c.Check(context.Background(), "a@gmial.com", Known{Delivered: map[string]bool{"a@gmial.com": true}})
	assert.Equal(t, StatusValid, got.Status)
	assert.Zero(t, r.calls("gmial.com"))

	// The disposable rule beats the DNS rule and costs no lookup.
	got = c.Check(context.Background(), "a@mailinator.com", Known{})
	assert.Equal(t, ReasonDisposable, got.ReasonCode)
	got = c.Check(context.Background(), "a@gmial.com", Known{})
	assert.Equal(t, ReasonDisposable, got.ReasonCode, "AfterShip lists gmial.com as disposable")
	assert.Zero(t, r.calls("gmial.com"))
	assert.Zero(t, r.calls("mailinator.com"))

	// The typo rule is a DNS rule: it only ever fires after the lookup said there is no mail server.
	got = c.Check(context.Background(), "a@gmail.con", Known{})
	assert.Equal(t, ReasonTypoDomain, got.ReasonCode)
	assert.Equal(t, 1, r.calls("gmail.con"))
}

func TestSyntax(t *testing.T) {
	long := func(n int, c byte) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = c
		}
		return string(b)
	}
	valid := []string{
		"a@b.co", "first.last@example.com", "o'brien@example.com", "a+tag@example.com",
		"x_y-z@sub.example.com", "a@xn--bcher-kva.example", long(64, 'a') + "@example.com",
		"a@" + long(63, 'a') + ".com",
	}
	for _, email := range valid {
		_, _, ok := New(nil).splitAddress(email)
		assert.True(t, ok, email)
	}
	invalid := map[string]string{
		"empty":                "",
		"no at":                "example.com",
		"two ats":              "a@b@example.com",
		"empty local":          "@example.com",
		"empty domain":         "a@",
		"space inside":         "a b@example.com",
		"tab inside":           "a\t@example.com",
		"control char":         "a\x01@example.com",
		"non ascii local":      "josé@example.com",
		"non ascii domain":     "a@exämple.com",
		"leading dot local":    ".a@example.com",
		"trailing dot local":   "a.@example.com",
		"double dot local":     "a..b@example.com",
		"quoted local":         "\"a b\"@example.com",
		"angle brackets":       "<a@example.com>",
		"no dot in domain":     "a@localhost",
		"leading dot domain":   "a@.example.com",
		"trailing dot domain":  "a@example.com.",
		"double dot domain":    "a@example..com",
		"hyphen first label":   "a@-example.com",
		"hyphen last label":    "a@example-.com",
		"numeric tld":          "a@example.123",
		"one letter tld":       "a@example.c",
		"underscore in domain": "a@exa_mple.com",
		"local too long":       long(65, 'a') + "@example.com",
		"label too long":       "a@" + long(64, 'a') + ".com",
		"address too long":     long(60, 'a') + "@" + long(63, 'b') + "." + long(63, 'c') + "." + long(63, 'd') + ".com",
	}
	for name, email := range invalid {
		_, _, ok := New(nil).splitAddress(email)
		assert.False(t, ok, name)
	}
}

// The typo suggestion is AfterShip's. This pins what the pinned module version answers for the
// typos our players actually make, so a module bump that changes an answer fails here and is read
// before it ships. The suggestion is advice for the report, never a decision: a typo is rejected
// only when DNS says the domain cannot receive mail.
func TestSuggestDomain_PinnedAnswers(t *testing.T) {
	c := New(nil)
	fixes := map[string]string{
		"gmai.com":      "gmail.com",
		"gmaill.com":    "gmail.com",
		"gnail.com":     "gmail.com",
		"gmail.co":      "gmail.com",
		"gmail.cm":      "gmail.com",
		"gmail.con":     "gmail.com",
		"gmail.comm":    "gmail.com",
		"hotmai.com":    "hotmail.com",
		"hotmail.con":   "hotmail.com",
		"outlok.com":    "outlook.com",
		"outlook.con":   "outlook.com",
		"yahooo.com":    "yahoo.com",
		"yahoo.com.a":   "yahoo.com.au",
		"icloud.con":    "icloud.com",
		"iclould.com":   "icloud.com",
		"bigpnd.com":    "bigpond.com",
		"bigpond.con":   "bigpond.com",
		"outlook.co.au": "outlook.com.au",
	}
	// AfterShip picks the closest popular domain from a map, so two equally close ones (hotmail.com
	// and hotmail.co for hotmail.con) are returned in no fixed order. The invariant is that the
	// suggestion names the provider the player meant, which is what the report needs.
	for typo, want := range fixes {
		got := c.suggestDomain(typo)
		assert.NotEmpty(t, got, typo)
		assert.Equal(t, strings.SplitN(want, ".", 2)[0], strings.SplitN(got, ".", 2)[0], "%s -> %s", typo, got)
	}
	// What the suggester does not offer: a transposition it scores under its threshold. These are
	// rejected as disposable instead (AfterShip lists them), which the next test pins.
	for _, typo := range []string{"gmial.com", "hotmial.com"} {
		assert.Empty(t, c.suggestDomain(typo), typo)
		assert.True(t, c.verifier.IsDisposable(typo), typo)
	}

	notTypo := []string{
		"gmail.com", "hotmail.com.au", "yahoo.co.uk", "yahoo.com.au", "bigpond.net.au", "optusnet.com.au",
		"icloud.com", "live.com.au", "tpg.com.au", "iinet.net.au", "internode.on.net", "protonmail.com", "proton.me",
		"email.com", "mail.com", "gmx.com", "zoho.com", "fastmail.com", "outlook.de", "example.com", "company.com.au",
	}
	for _, domain := range notTypo {
		assert.Empty(t, c.suggestDomain(domain), domain)
	}
}

// A suggestion is fuzzy: a real domain can sit one edit from a popular one (cloud.com is icloud.com
// minus a letter). It is a typo only when DNS says the domain cannot receive mail; with a mail
// server the address is risky and the suggestion is carried for the report.
func TestCheck_ATypoIsRejectedOnlyWhenTheDomainCannotReceiveMail(t *testing.T) {
	ctx := context.Background()
	r := newFakeResolver()
	r.mailable("cloud.com") // one deletion from icloud.com, and a real company
	r.mailable("gmail.con") // a squatter that takes mail
	r.hosts["gmail.cm"] = resolverAnswer[[]string]{value: []string{"192.0.2.7"}}
	r.mx["hotmail.con"] = resolverAnswer[[]*net.MX]{err: errNXDomain}
	r.mx["outlook.con"] = resolverAnswer[[]*net.MX]{value: []*net.MX{{Host: ".", Pref: 0}}} // a null MX
	r.mx["gmail.comm"] = resolverAnswer[[]*net.MX]{err: errTimeout}
	r.mx["yahoo.cm"] = resolverAnswer[[]*net.MX]{err: errServfail}
	c := New(r)

	t.Run("a real domain one edit from a popular one is not rejected, and carries the suggestion", func(t *testing.T) {
		got := c.Check(ctx, "jane@cloud.com", Known{})

		assert.Equal(t, StatusRisky, got.Status, "it has a mail server: a normal address")
		assert.Equal(t, ReasonMailboxUnknown, got.ReasonCode)
		assert.Equal(t, "jane@icloud.com", got.Suggestion, "the report can still say it")
		assert.Equal(t, 1, r.calls("cloud.com"), "the domain was asked about")
	})

	t.Run("a misspelling with a mail server is risky with the suggestion, not rejected", func(t *testing.T) {
		got := c.Check(ctx, "Sam@Gmail.con", Known{})

		assert.Equal(t, StatusRisky, got.Status)
		assert.Equal(t, ReasonMailboxUnknown, got.ReasonCode)
		assert.True(t, strings.HasPrefix(got.Suggestion, "sam@gmail."), got.Suggestion)
		assert.Contains(t, got.Reason, "looks like a typo of gmail.")
		assert.Equal(t, 1, r.calls("gmail.con"), "DNS decided: no reviewed list decides without it")
	})

	t.Run("a domain with only an address record has a mail server too", func(t *testing.T) {
		got := c.Check(ctx, "jane@gmail.cm", Known{})

		assert.Equal(t, StatusRisky, got.Status)
		assert.True(t, strings.HasPrefix(got.Suggestion, "jane@gmail."), got.Suggestion)
	})

	t.Run("a near miss that does not exist is a typo, with the suggestion", func(t *testing.T) {
		got := c.Check(ctx, "sam@hotmail.con", Known{})

		assert.Equal(t, StatusInvalid, got.Status)
		assert.Equal(t, ReasonTypoDomain, got.ReasonCode)
		assert.True(t, strings.HasPrefix(got.Suggestion, "sam@hotmail."), got.Suggestion)
		assert.NotEmpty(t, got.Reason)
		assert.Equal(t, 1, r.calls("hotmail.con"))
	})

	t.Run("a near miss with a null MX is a typo too", func(t *testing.T) {
		got := c.Check(ctx, "sam@outlook.con", Known{})

		assert.Equal(t, ReasonTypoDomain, got.ReasonCode)
		assert.True(t, strings.HasPrefix(got.Suggestion, "sam@outlook."), got.Suggestion)
	})

	t.Run("a near miss DNS cannot answer for is not rejected", func(t *testing.T) {
		for _, domain := range []string{"gmail.comm", "yahoo.cm"} {
			got := c.Check(ctx, "sam@"+domain, Known{})

			assert.Equal(t, StatusRisky, got.Status, domain)
			assert.Equal(t, ReasonDNSUnavailable, got.ReasonCode, domain)
		}
	})

	t.Run("a near miss is not rejected when the DNS rules are off", func(t *testing.T) {
		got := NewWithoutDNS().Check(ctx, "sam@hotmail.con", Known{})

		assert.Equal(t, StatusRisky, got.Status)
		assert.Equal(t, ReasonMailboxUnknown, got.ReasonCode)
		assert.True(t, strings.HasPrefix(got.Suggestion, "sam@hotmail."), got.Suggestion)
	})

	t.Run("a batch decides each near miss by its own domain", func(t *testing.T) {
		got := c.CheckBatch(ctx, []string{"a@cloud.com", "b@hotmail.con", "c@gmial.com"}, Known{})

		assert.Equal(t, ReasonMailboxUnknown, got[0].ReasonCode)
		assert.Equal(t, ReasonTypoDomain, got[1].ReasonCode)
		assert.True(t, strings.HasPrefix(got[1].Suggestion, "b@hotmail."), got[1].Suggestion)
		assert.Equal(t, ReasonDisposable, got[2].ReasonCode)
	})

	t.Run("the option that turns the typo rule off removes both the rejection and the suggestion", func(t *testing.T) {
		got := c.CheckBatchWith(ctx, []string{"b@hotmail.con", "c@cloud.com"}, Known{}, Options{SkipTypo: true})

		assert.Equal(t, ReasonNoMailDomain, got[0].ReasonCode, "no mail server is still no mail server")
		assert.Empty(t, got[0].Suggestion)
		assert.Equal(t, ReasonMailboxUnknown, got[1].ReasonCode)
		assert.Empty(t, got[1].Suggestion)
	})
}

// The disposable rule is AfterShip's list, and a workspace can switch it off.
func TestCheck_DisposableOption(t *testing.T) {
	ctx := context.Background()
	c := NewWithoutDNS()

	assert.Equal(t, ReasonDisposable, c.Check(ctx, "x@mailinator.com", Known{}).ReasonCode)
	got := c.CheckBatchWith(ctx, []string{"x@mailinator.com"}, Known{}, Options{SkipDisposable: true})
	assert.Equal(t, StatusRisky, got[0].Status)
	assert.Equal(t, ReasonMailboxUnknown, got[0].ReasonCode)
}

// The free-provider flag is AfterShip's list, informational.
func TestCheck_FreeProvider(t *testing.T) {
	c := NewWithoutDNS()
	assert.True(t, c.Check(context.Background(), "x@gmail.com", Known{}).Free)
	assert.False(t, c.Check(context.Background(), "x@kangapokies.com", Known{}).Free)
}

// AfterShip's verifier is used for its lists and its parser only: no SMTP check, and no
// auto-update of its disposable list (a daily download from GitHub). A process that checked
// addresses has made no HTTP request and opened no connection of its own.
func TestChecker_AfterShipMakesNoNetworkCalls(t *testing.T) {
	transport := &countingRoundTripper{}
	previous := http.DefaultTransport
	http.DefaultTransport = transport
	http.DefaultClient.Transport = transport
	defer func() {
		http.DefaultTransport = previous
		http.DefaultClient.Transport = nil
	}()

	c := NewWithoutDNS()
	got := c.CheckBatch(context.Background(), []string{"a@mailinator.com", "b@gmail.con", "info@example.com", "c@gmail.com"}, Known{})
	require.Len(t, got, 4)
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, int64(0), transport.calls.Load())
}

type countingRoundTripper struct{ calls atomic.Int64 }

func (c *countingRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	c.calls.Add(1)
	return nil, errors.New("no network in this test")
}

func TestRoleLocals(t *testing.T) {
	c := New(nil)
	for _, local := range []string{"info", "ADMIN", "noreply", "no-reply", "postmaster", "support+x", "sales", "contact"} {
		assert.True(t, c.isRole(local), local)
	}
	for _, local := range []string{"jane", "info.jane", "supporter", "+info", "alex", "mike"} {
		assert.False(t, c.isRole(local), local)
	}
}

func TestCheckBatch_OneLookupPerDistinctDomain(t *testing.T) {
	r := newFakeResolver()
	r.mailable("example.com")
	r.mailable("other.example")
	c := New(r)

	emails := make([]string, 0, 300)
	for i := 0; i < 100; i++ {
		// Locals no role list holds (AfterShip's has words like "bod"): a letter, a counter.
		emails = append(emails, fmt.Sprintf("ua%d@example.com", i))
		emails = append(emails, fmt.Sprintf("ub%d@other.example", i))
		emails = append(emails, fmt.Sprintf("uc%d@Example.com", i))
	}
	results := c.CheckBatch(context.Background(), emails, Known{})
	require.Len(t, results, len(emails))
	for i, got := range results {
		assert.Equal(t, ReasonMailboxUnknown, got.ReasonCode, emails[i])
	}
	assert.Equal(t, 1, r.calls("example.com"))
	assert.Equal(t, 1, r.calls("other.example"))

	// Results keep the order of the input.
	assert.Equal(t, "ua0@example.com", results[0].Email)
	assert.Equal(t, "ub0@other.example", results[1].Email)
	assert.Equal(t, "uc0@example.com", results[2].Email, "the checked address is lower-cased")
}

func TestCheckBatch_ParallelLookupsAreBounded(t *testing.T) {
	r := newFakeResolver()
	r.delay = 20 * time.Millisecond
	c := New(r)
	var emails []string
	for i := 0; i < 80; i++ {
		domain := "d" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + ".example"
		r.mailable(domain)
		emails = append(emails, "x@"+domain)
	}
	c.CheckBatch(context.Background(), emails, Known{})
	assert.LessOrEqual(t, atomic.LoadInt32(&r.maxSeen), int32(maxParallelLookups))
	assert.Greater(t, atomic.LoadInt32(&r.maxSeen), int32(1), "lookups do run in parallel")
	assert.Equal(t, 16, maxParallelLookups)
}

func TestCheckBatch_LookupTimesOutAfterTwoSeconds(t *testing.T) {
	assert.Equal(t, 2*time.Second, lookupTimeout)
	r := newFakeResolver()
	r.delay = time.Second
	c := New(r)
	c.timeout = 30 * time.Millisecond
	start := time.Now()
	got := c.Check(context.Background(), "x@slow.example", Known{})
	assert.Less(t, time.Since(start), 500*time.Millisecond)
	assert.Equal(t, StatusRisky, got.Status, "a slow resolver is not proof of a dead domain")
	assert.Equal(t, ReasonDNSUnavailable, got.ReasonCode)
}

func TestMXCache_TTLs(t *testing.T) {
	r := newFakeResolver()
	r.mailable("live.example")
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	c := newChecker(r, func() time.Time { return now })

	check := func(email string) Result { return c.Check(context.Background(), email, Known{}) }

	// A positive answer is kept for 24 h.
	require.Equal(t, ReasonMailboxUnknown, check("a@live.example").ReasonCode)
	require.Equal(t, 1, r.calls("live.example"))
	now = now.Add(24*time.Hour - time.Minute)
	check("b@live.example")
	assert.Equal(t, 1, r.calls("live.example"), "still cached just under 24 h")
	now = now.Add(2 * time.Minute)
	check("c@live.example")
	assert.Equal(t, 2, r.calls("live.example"), "asked again after 24 h")

	// A dead domain is kept for 6 h only.
	require.Equal(t, ReasonNoMailDomain, check("a@dead.example").ReasonCode)
	require.Equal(t, 1, r.calls("dead.example"))
	now = now.Add(6*time.Hour - time.Minute)
	check("b@dead.example")
	assert.Equal(t, 1, r.calls("dead.example"), "still cached just under 6 h")
	// ... and when the domain starts to resolve, the next ask after 6 h sees it.
	r.mailable("dead.example")
	now = now.Add(2 * time.Minute)
	assert.Equal(t, ReasonMailboxUnknown, check("c@dead.example").ReasonCode)
	assert.Equal(t, 2, r.calls("dead.example"))
}

func TestMXCache_ErrorsAreNotCached(t *testing.T) {
	r := newFakeResolver()
	r.mx["flaky.example"] = resolverAnswer[[]*net.MX]{err: errServfail}
	c := New(r)

	got := c.Check(context.Background(), "a@flaky.example", Known{})
	require.Equal(t, ReasonDNSUnavailable, got.ReasonCode)
	got = c.Check(context.Background(), "b@flaky.example", Known{})
	require.Equal(t, ReasonDNSUnavailable, got.ReasonCode)
	assert.Equal(t, 2, r.calls("flaky.example"), "a SERVFAIL is tried again next time")

	// The resolver recovers: the next check sees the real answer at once.
	r.mailable("flaky.example")
	got = c.Check(context.Background(), "c@flaky.example", Known{})
	assert.Equal(t, ReasonMailboxUnknown, got.ReasonCode)
}

func TestLookupDomain_ErrorKinds(t *testing.T) {
	ctx := context.Background()
	r := newFakeResolver()

	r.mx["mx-err.example"] = resolverAnswer[[]*net.MX]{err: errors.New("boom")}
	assert.Equal(t, domainUnknown, lookupDomain(ctx, r, "mx-err.example"), "an error that is not a DNS answer proves nothing")

	// No MX records, and the address lookup fails for real: unknown, not dead.
	r.hosts["host-err.example"] = resolverAnswer[[]string]{err: errServfail}
	assert.Equal(t, domainUnknown, lookupDomain(ctx, r, "host-err.example"))

	// An MX answer with only a null MX and one real record is mailable.
	r.mx["mixed.example"] = resolverAnswer[[]*net.MX]{value: []*net.MX{{Host: "."}, {Host: "mx.mixed.example."}}}
	assert.Equal(t, domainMailable, lookupDomain(ctx, r, "mixed.example"))
}

func TestCheckBatch_CancelledContextDoesNotInventAnAnswer(t *testing.T) {
	r := newFakeResolver()
	r.mailable("example.com")
	c := New(r)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got := c.Check(ctx, "a@example.com", Known{})
	assert.Equal(t, StatusRisky, got.Status)
	assert.Equal(t, ReasonDNSUnavailable, got.ReasonCode)
	// And nothing was cached from the cancelled run.
	got = c.Check(context.Background(), "a@example.com", Known{})
	assert.Equal(t, ReasonMailboxUnknown, got.ReasonCode)
}
