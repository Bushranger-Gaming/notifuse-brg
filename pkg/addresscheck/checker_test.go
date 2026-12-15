package addresscheck

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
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
		// AfterShip's disposable list holds the look-alike domains of the big providers; the typo rule wins.
		{"a typo on the disposable list is a typo", "Sam@Gmial.com", Known{}, StatusInvalid, ReasonTypoDomain, "sam@gmail.com", SourceImportRules},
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

	// The typo rule beats the disposable rule, which beats the DNS rule: neither costs a lookup.
	got = c.Check(context.Background(), "a@mailinator.com", Known{})
	assert.Equal(t, ReasonDisposable, got.ReasonCode)
	got = c.Check(context.Background(), "a@gmial.com", Known{})
	assert.Equal(t, ReasonTypoDomain, got.ReasonCode, "AfterShip lists gmial.com as disposable; the typo rule asks first")
	assert.Zero(t, r.calls("gmial.com"))
	assert.Zero(t, r.calls("mailinator.com"))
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

func TestTypos(t *testing.T) {
	// Every reviewed correction is a popular domain, so a suggestion is never an unknown one,
	// and the map never points a domain at itself.
	for typo, fixed := range typoDomains {
		assert.Contains(t, popularSet, fixed, "typo %s -> %s", typo, fixed)
		assert.NotEqual(t, typo, fixed)
		assert.NotContains(t, popularSet, typo, "%s is itself a popular domain", typo)
		assert.NotContains(t, notTypos, typo, "%s is a real domain and a typo at once", typo)
	}

	fixes := map[string]string{
		"gmial.com":      "gmail.com",
		"hotmial.com":    "hotmail.com",
		"yahooo.com":     "yahoo.com",
		"gmail.co":       "gmail.com",
		"outlok.com":     "outlook.com",
		"bigpnd.com":     "bigpond.com",
		"gmaiil.com":     "gmail.com",      // not in the map: distance-1 insertion
		"gmail.cpm":      "gmail.com",      // distance-1 substitution
		"gamil.co":       "",               // two edits and not in the map
		"hotmaill.com":   "hotmail.com",    // map
		"hotmial.co.uk":  "hotmail.co.uk",  // transposition against the popular list
		"outlook.com.u":  "outlook.com.au", // deletion against the popular list
		"icloud.con":     "icloud.com",
		"yahoo.com.aau":  "yahoo.com.au",
		"optusnet.com.a": "optusnet.com.au",
	}
	for typo, want := range fixes {
		got, _ := suggestDomain(typo)
		assert.Equal(t, want, got, typo)
	}

	// Only a reviewed misspelling is a typo whatever DNS says: a distance-1 match alone is a hint.
	reviewed, isReviewed := suggestDomain("gmial.com")
	assert.Equal(t, "gmail.com", reviewed)
	assert.True(t, isReviewed)
	fuzzy, isReviewed := suggestDomain("gmaiil.com")
	assert.Equal(t, "gmail.com", fuzzy)
	assert.False(t, isReviewed, "a distance-1 match is not reviewed")

	notTypo := []string{
		"gmail.com", "hotmail.com.au", "yahoo.co.uk", // popular
		"email.com", "mail.com", // one edit from gmail.com, and real
		"live.co.uk", "me.co", "aol.org", "msn.org", // too short to match fuzzily
		"example.com", "company.com.au", "outlook.de", "yahoo.fr",
		"yahoo.com.ar", "hotmail.com.ar", "outlook.com.ar", // one letter from the .au ones, and real
	}
	for _, domain := range notTypo {
		got, _ := suggestDomain(domain)
		assert.Empty(t, got, domain)
	}
}

// A distance-1 match against the popular domains is only a hint: a real domain can sit one edit
// from a popular one (cloud.com is icloud.com minus a letter). It is a typo only when DNS says the
// domain cannot receive mail; a reviewed misspelling is a typo without asking.
func TestCheck_AFuzzyTypoIsRejectedOnlyWhenTheDomainCannotReceiveMail(t *testing.T) {
	ctx := context.Background()
	r := newFakeResolver()
	r.mailable("iclud.com") // one deletion from icloud.com, and it takes mail
	r.hosts["gmaill.co.nz"] = resolverAnswer[[]string]{value: []string{"192.0.2.7"}}
	r.mx["gmail.cpm"] = resolverAnswer[[]*net.MX]{err: errNXDomain}
	r.mx["hotmail.co.ukk"] = resolverAnswer[[]*net.MX]{err: errNXDomain}
	r.mx["bigpondd.com"] = resolverAnswer[[]*net.MX]{err: errTimeout}
	r.mx["bigponde.com"] = resolverAnswer[[]*net.MX]{err: errServfail}
	r.mx["outlook.com.ay"] = resolverAnswer[[]*net.MX]{value: []*net.MX{{Host: ".", Pref: 0}}} // a null MX
	c := New(r)

	t.Run("a real domain one edit from a popular one is not a typo", func(t *testing.T) {
		got := c.Check(ctx, "jane@iclud.com", Known{})

		assert.Equal(t, StatusRisky, got.Status, "it has a mail server: a normal address")
		assert.Equal(t, ReasonMailboxUnknown, got.ReasonCode)
		assert.Equal(t, "jane@icloud.com", got.Suggestion, "kept as a hint for the report")
		assert.Equal(t, 1, r.calls("iclud.com"), "the domain was asked about")
	})

	t.Run("a domain with only an address record is real too", func(t *testing.T) {
		got := c.Check(ctx, "jane@gmaill.co.nz", Known{})

		assert.NotEqual(t, ReasonTypoDomain, got.ReasonCode)
		assert.Equal(t, StatusRisky, got.Status)
	})

	t.Run("a reviewed misspelling is a typo without asking DNS", func(t *testing.T) {
		got := c.Check(ctx, "Sam@Gmial.com", Known{})

		assert.Equal(t, StatusInvalid, got.Status)
		assert.Equal(t, ReasonTypoDomain, got.ReasonCode)
		assert.Equal(t, "sam@gmail.com", got.Suggestion)
		assert.Zero(t, r.calls("gmial.com"), "no lookup: the map decided")
	})

	t.Run("a near miss that does not exist is a typo, with the suggestion", func(t *testing.T) {
		for domain, fixed := range map[string]string{"gmail.cpm": "gmail.com", "hotmail.co.ukk": "hotmail.co.uk"} {
			got := c.Check(ctx, "sam@"+domain, Known{})

			assert.Equal(t, StatusInvalid, got.Status, domain)
			assert.Equal(t, ReasonTypoDomain, got.ReasonCode, domain)
			assert.Equal(t, "sam@"+fixed, got.Suggestion, domain)
			assert.NotEmpty(t, got.Reason)
			assert.Equal(t, 1, r.calls(domain), "DNS decided")
		}
	})

	t.Run("a near miss with a null MX is a typo too", func(t *testing.T) {
		got := c.Check(ctx, "sam@outlook.com.ay", Known{})

		assert.Equal(t, ReasonTypoDomain, got.ReasonCode)
		assert.Equal(t, "sam@outlook.com.au", got.Suggestion)
	})

	t.Run("a near miss DNS cannot answer for is not rejected", func(t *testing.T) {
		for _, domain := range []string{"bigpondd.com", "bigponde.com"} {
			got := c.Check(ctx, "sam@"+domain, Known{})

			assert.Equal(t, StatusRisky, got.Status, domain)
			assert.Equal(t, ReasonDNSUnavailable, got.ReasonCode, domain)
			assert.NotEmpty(t, got.Suggestion, domain)
		}
	})

	t.Run("a near miss is not rejected when the DNS rules are off", func(t *testing.T) {
		got := NewWithoutDNS().Check(ctx, "sam@gmail.cpm", Known{})

		assert.Equal(t, StatusRisky, got.Status)
		assert.Equal(t, ReasonMailboxUnknown, got.ReasonCode)
		assert.Equal(t, StatusInvalid, NewWithoutDNS().Check(ctx, "sam@gmial.com", Known{}).Status, "a reviewed misspelling still is")
	})

	t.Run("a batch decides each near miss by its own domain", func(t *testing.T) {
		got := c.CheckBatch(ctx, []string{"a@iclud.com", "b@gmail.cpm", "c@gmial.com"}, Known{})

		assert.Equal(t, ReasonMailboxUnknown, got[0].ReasonCode)
		assert.Equal(t, ReasonTypoDomain, got[1].ReasonCode)
		assert.Equal(t, "b@gmail.com", got[1].Suggestion)
		assert.Equal(t, ReasonTypoDomain, got[2].ReasonCode)
	})
}

// What AfterShip's own suggestions got wrong for our players (12 Dec 2026): it has no Australian
// provider, so these used to pass, lose their correction or get a wrong one.
func TestCheck_TyposOurPlayersMake(t *testing.T) {
	c := NewWithoutDNS()
	for typo, want := range map[string]string{
		"gmail.com.au": "gmail.com", "gmial.com": "gmail.com", "gamil.com": "gmail.com", "hotmial.com": "hotmail.com",
		"hotmail.con": "hotmail.com", "bigpnd.com": "bigpond.com", "bigpon.com": "bigpond.com",
		"optusnet.com": "optusnet.com.au", "iclould.com": "icloud.com",
	} {
		got := c.Check(context.Background(), "sam@"+typo, Known{})
		assert.Equal(t, StatusInvalid, got.Status, typo)
		assert.Equal(t, ReasonTypoDomain, got.ReasonCode, typo)
		assert.Equal(t, "sam@"+want, got.Suggestion, typo)
	}
	for _, real := range []string{"gmail.com", "bigpond.com", "bigpond.net.au", "optusnet.com.au", "iinet.net.au", "tpg.com.au",
		"internode.on.net", "westnet.com.au", "telstra.com", "dodo.com.au", "y7mail.com", "hotmail.com.au", "live.com.au"} {
		got := c.Check(context.Background(), "sam@"+real, Known{})
		assert.Equal(t, StatusRisky, got.Status, real)
		assert.Equal(t, ReasonMailboxUnknown, got.ReasonCode, real)
		assert.Empty(t, got.Suggestion, real)
	}
}

func TestCheck_TheTypoOptionTurnsTheRuleOff(t *testing.T) {
	r := newFakeResolver()
	r.mailable("iclud.com")
	r.mx["hotmail.con"] = resolverAnswer[[]*net.MX]{err: errNXDomain}
	got := New(r).CheckBatchWith(context.Background(), []string{"b@hotmail.con", "c@iclud.com"}, Known{}, Options{SkipTypo: true})

	assert.Equal(t, ReasonNoMailDomain, got[0].ReasonCode, "no mail server is still no mail server")
	assert.Empty(t, got[0].Suggestion)
	assert.Equal(t, ReasonMailboxUnknown, got[1].ReasonCode)
	assert.Empty(t, got[1].Suggestion)
}

// One Checker serves every import at once: run with -race.
func TestCheckBatch_ManyAtOnce(t *testing.T) {
	c := NewWithoutDNS()
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				got := c.CheckBatch(context.Background(), []string{"info@gmail.com", "a@mailinator.com", "b@gmial.com"}, Known{})
				assert.Equal(t, ReasonRole, got[0].ReasonCode)
				assert.Equal(t, ReasonDisposable, got[1].ReasonCode)
				assert.Equal(t, ReasonTypoDomain, got[2].ReasonCode)
			}
		}()
	}
	wg.Wait()
}

func TestWithinOneEdit(t *testing.T) {
	yes := [][2]string{{"gmial", "gmail"}, {"gmai", "gmail"}, {"gmaill", "gmail"}, {"gmeil", "gmail"}, {"ab", "ba"}}
	for _, p := range yes {
		assert.True(t, withinOneEdit(p[0], p[1]), "%v", p)
		assert.True(t, withinOneEdit(p[1], p[0]), "%v reversed", p)
	}
	no := [][2]string{{"gmail", "gmail"}, {"gmial", "gamil"}, {"gm", "gmail"}, {"abc", "xyz"}, {"abcd", "badc"}}
	for _, p := range no {
		assert.False(t, withinOneEdit(p[0], p[1]), "%v", p)
	}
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
	checkASlowResolver(t)
}

// How long the check took to give up on a resolver that answers after a second, with a timeout of 30ms:
// a wall-clock bound, so it runs alone on request (the cost-tests switch). That the slow resolver gives a risky
// result with its reason, and not a dead domain, is checked in TestCheckBatch_LookupTimesOutAfterTwoSeconds.
func TestCheckBatch_LookupTimesOutAfterTwoSeconds_Timing(t *testing.T) {
	requireCostTests(t)
	took := checkASlowResolver(t)
	t.Logf("a resolver that answers after 1s, with a timeout of 30ms: the check returned after %s (bound: under 500ms)", took)
	assert.Less(t, took, 500*time.Millisecond)
}

// checkASlowResolver checks an address against a resolver that answers after a second, with a timeout of
// 30ms, checks the result is risky, with the DNS-unavailable reason, and returns how long the check took.
func checkASlowResolver(t *testing.T) time.Duration {
	t.Helper()
	assert.Equal(t, 2*time.Second, lookupTimeout)
	r := newFakeResolver()
	r.delay = time.Second
	c := New(r)
	c.timeout = 30 * time.Millisecond
	start := time.Now()
	got := c.Check(context.Background(), "x@slow.example", Known{})
	took := time.Since(start)
	assert.Equal(t, StatusRisky, got.Status, "a slow resolver is not proof of a dead domain")
	assert.Equal(t, ReasonDNSUnavailable, got.ReasonCode)
	return took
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
	state, _ := lookupDomain(ctx, r, "mx-err.example")
	assert.Equal(t, domainUnknown, state, "an error that is not a DNS answer proves nothing")

	// No MX records, and the address lookup fails for real: unknown, not dead.
	r.hosts["host-err.example"] = resolverAnswer[[]string]{err: errServfail}
	state, _ = lookupDomain(ctx, r, "host-err.example")
	assert.Equal(t, domainUnknown, state)

	// An MX answer with only a null MX and one real record is mailable.
	r.mx["mixed.example"] = resolverAnswer[[]*net.MX]{value: []*net.MX{{Host: "."}, {Host: "mx.mixed.example."}}}
	state, hosts := lookupDomain(ctx, r, "mixed.example")
	assert.Equal(t, domainMailable, state)
	assert.Equal(t, []string{"mx.mixed.example"}, hosts, "the MX host names are answered with the state")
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
