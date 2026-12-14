package service_test

// The verified (cold) upload pipeline on real PostgreSQL: the real repository, the real worker
// and the real gate, with the probe's replies served from a fixture server that answers with the
// shapes of Reacher's recorded replies (the live reply of 11 Dec 2026, addresses replaced). The
// fixture server only records and answers; the same pipeline runs against the stock Reacher image
// in tests/integration. They run only when NOTIFUSE_TEST_PG_DSN names a server the test may
// create databases on, and are skipped otherwise.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/pkg/addresscheck"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/Notifuse/notifuse/pkg/reacher"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const evWS = "ws-ev"

// ---- fakes: the rules stage's facts and the contact import -------------------------------------

// evChecker is the rules stage: an address named delivered-* has a delivery on record, bad-* is a
// disposable domain, everything else is risky (the domain takes mail, nobody confirmed the mailbox).
type evChecker struct {
	mu    sync.Mutex
	calls int
	opts  []addresscheck.Options
}

// evMXHosts are the mail servers the fixture checker's DNS lookup answers for a domain: the
// domains Yahoo hosts, whose group is told by the MX answer and not by the name.
var evMXHosts = map[string][]string{
	"btinternet.com":  {"mta5.am0.yahoodns.net"},
	"regroup.example": {"mta7.am0.yahoodns.net"},
}

func (c *evChecker) CheckEmailsWith(_ context.Context, _ string, emails []string, opts addresscheck.Options) ([]addresscheck.Result, error) {
	c.mu.Lock()
	c.calls++
	c.opts = append(c.opts, opts)
	c.mu.Unlock()
	out := make([]addresscheck.Result, len(emails))
	for i, email := range emails {
		r := addresscheck.Result{Email: email, Status: addresscheck.StatusRisky, ReasonCode: addresscheck.ReasonMailboxUnknown, Source: addresscheck.SourceImportRules}
		if at := strings.LastIndex(email, "@"); at >= 0 {
			r.MXHosts = evMXHosts[strings.ToLower(email[at+1:])]
		}
		switch {
		case strings.HasPrefix(email, "delivered"):
			r = addresscheck.Result{Email: email, Status: addresscheck.StatusValid, Source: addresscheck.SourceDeliveryHistory}
		case strings.HasPrefix(email, "bad"):
			r = addresscheck.Result{Email: email, Status: addresscheck.StatusInvalid, ReasonCode: addresscheck.ReasonDisposable, Reason: "The domain is a disposable email service", Source: addresscheck.SourceImportRules}
		case strings.HasPrefix(email, "onlist"):
			// On the suppression list, which the rules stage reads at its own turn (a check job
			// looks nothing up at staging).
			r = addresscheck.Result{Email: email, Status: addresscheck.StatusInvalid, ReasonCode: addresscheck.ReasonSuppressedBounced, Reason: "on the suppression list", Source: addresscheck.SourceImportRules}
		case strings.HasPrefix(email, "slip"):
			r.Suggestion = strings.Replace(email, "@example.test", "@gmail.com", 1)
		}
		out[i] = r
	}
	return out, nil
}

type evImported struct {
	row   service.VerifiedRow
	lists []string
}

type evImporter struct {
	mu       sync.Mutex
	imported []evImported
	failures map[string]string
	err      error
	// contacts, when set, is the database the imported people become contacts in, as the real import does.
	contacts *sql.DB
}

func (i *evImporter) ImportVerified(_ context.Context, _ *sql.Tx, _ string, rows []service.VerifiedRow, listIDs []string, _ bool, _ time.Time) (*service.VerifiedImportOutcome, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.err != nil {
		return nil, i.err
	}
	outcome := &service.VerifiedImportOutcome{Failed: map[string]string{}, AlreadyContact: map[string]struct{}{}, Suppressed: map[string]struct{}{}}
	for _, row := range rows {
		if reason, bad := i.failures[row.Contact.Email]; bad {
			outcome.Failed[row.Contact.Email] = reason
			continue
		}
		if i.contacts != nil {
			if _, err := i.contacts.Exec(`INSERT INTO contacts (email) VALUES ($1) ON CONFLICT (email) DO NOTHING`, row.Contact.Email); err != nil {
				return nil, err
			}
		}
		i.imported = append(i.imported, evImported{row: row, lists: listIDs})
	}
	return outcome, nil
}

func (i *evImporter) emails() []string {
	i.mu.Lock()
	defer i.mu.Unlock()
	out := make([]string, len(i.imported))
	for n, row := range i.imported {
		out[n] = row.row.Contact.Email
	}
	sort.Strings(out)
	return out
}

// order is the addresses in the order they were imported.
func (i *evImporter) order() []string {
	i.mu.Lock()
	defer i.mu.Unlock()
	out := make([]string, len(i.imported))
	for n, row := range i.imported {
		out[n] = row.row.Contact.Email
	}
	return out
}

func (i *evImporter) find(email string) (evImported, bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	for _, row := range i.imported {
		if row.row.Contact.Email == email {
			return row, true
		}
	}
	return evImported{}, false
}

// ---- the clock, the log and the probe fixture -----------------------------------------------------

type evClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *evClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *evClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// evLog records every line the pipeline logs, with its fields, so a test can prove no address is in them.
type evLog struct {
	mu    *sync.Mutex
	lines *[]string
	extra string
}

func newEvLog() *evLog { return &evLog{mu: &sync.Mutex{}, lines: &[]string{}} }

func (l *evLog) add(level, msg string) {
	l.mu.Lock()
	*l.lines = append(*l.lines, level+" "+msg+" "+l.extra)
	l.mu.Unlock()
}
func (l *evLog) Debug(msg string) { l.add("debug", msg) }
func (l *evLog) Info(msg string)  { l.add("info", msg) }
func (l *evLog) Warn(msg string)  { l.add("warn", msg) }
func (l *evLog) Error(msg string) { l.add("error", msg) }
func (l *evLog) Fatal(msg string) { l.add("fatal", msg) }
func (l *evLog) WithField(key string, value interface{}) logger.Logger {
	return &evLog{mu: l.mu, lines: l.lines, extra: l.extra + fmt.Sprintf("%s=%v ", key, value)}
}
func (l *evLog) WithFields(fields map[string]interface{}) logger.Logger {
	out := l.extra
	for k, v := range fields {
		out += fmt.Sprintf("%s=%v ", k, v)
	}
	return &evLog{mu: l.mu, lines: l.lines, extra: out}
}
func (l *evLog) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(*l.lines, "\n")
}

// evProbe serves recorded Reacher replies by the local part of the address asked about.
type evProbe struct {
	server  *httptest.Server
	mu      sync.Mutex
	asked   []evAsk
	live    int32
	maxLive int32
	delay   time.Duration
	clock   func() time.Time
	pings   int32
	headers http.Header
	// kind, when set, answers for a request the way its return value names ("msnoanswer": the probe could not reach the mail server, "timeout": cut by
	// Cloudflare, "mspage": a page the checker does not know); "" leaves the address's own answer.
	kind func(email string) string
	// madeUp is how Microsoft's mail server answers the made-up control address (20 random letters and digits
	// at outlook.com): "refused" (the default: invalid, no text), "skipped" (invalid, but no mailbox was asked), "special", "safe", "risky", "unknown" (no
	// text), "blocked" (unknown, a 5.7.1 refusal text), "421" (unknown, a plain 421), "timeout" (cut by Cloudflare) or
	// "fault" (HTTP 500).
	madeUp string
	// madeUpSeq, while it is not empty, is the answers of the next made-up controls at outlook.com, one each, before madeUp holds again.
	madeUpSeq []string
	// madeUpHotmail is the same for the made-up control at hotmail.com (20 random letters and digits at hotmail.com): "refused" by
	// default; "safe" and "risky" are the answers of a Microsoft that accepts every address.
	madeUpHotmail string
	// madeUpHotmailSeq, while it is not empty, is the answers of the next made-up controls at hotmail.com, one each, before
	// madeUpHotmail holds again.
	madeUpHotmailSeq []string
	// allFault: the checker is down, every check answers HTTP 500 (the control inbox's too).
	allFault bool
	// allCut: the checker hangs, every check is cut by Cloudflare (the control inbox's too).
	allCut bool
	// mailError is the error text of an address named mmerr*: what Microsoft's server said in its temporary error.
	mailError func(local string) string
	// gate, when set, is the checker's own gate in front of every request (nginx limit_req): it says whether the request of that lane (the
	// X-Probe-Lane header, "" for port 25) is let through at that moment. A request it refuses is answered 429 with Retry-After: 30 and is not in asked;
	// gated counts them, gatedAt says when.
	gate    func(lane string, at time.Time) bool
	gated   int
	gatedAt []time.Time
	// takes is how long a check takes (a real one takes 20 seconds and more): while it is set, every request moves the bed's clock on by it, after the
	// question was noted and before the answer. The checker's own gate counts the starts as a bucket (two at once, then one at the rate), so a test
	// whose control question follows its person's check in the same second needs the time that a real check takes between them. tick is how the
	// clock is moved (the bed sets it).
	takes time.Duration
	tick  func(time.Duration)
	// slow, when set, says how much longer than takes the check of an address takes (the bed's clock moves on by it as well): R14's stalls are checks
	// that take more than 12 seconds.
	slow func(email string) time.Duration
}

// msAnswer is one of the real answers of Microsoft's mail server (13 Dec 2026, only the address masked),
// read from testdata/ms-answers: refused, risky, safe, special.
func msAnswer(t *testing.T, name string, mutate func(map[string]any)) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/ms-answers/" + name + ".json")
	require.NoError(t, err)
	if mutate == nil {
		return data
	}
	var v map[string]any
	require.NoError(t, json.Unmarshal(data, &v))
	mutate(v)
	out, err := json.Marshal(v)
	require.NoError(t, err)
	return out
}

// evMadeUp says whether the address is a made-up control of Microsoft's special answer: 20 random letters and
// digits, starting with a letter, at outlook.com.
func evMadeUp(email string) bool { return evMadeUpAt(email, "outlook.com") }

// evMadeUpHotmail says whether the address is the made-up control of the "safe" answers at hotmail.com: the same maker of names.
func evMadeUpHotmail(email string) bool { return evMadeUpAt(email, "hotmail.com") }

func evMadeUpAt(email, domainName string) bool {
	local, host, ok := strings.Cut(email, "@")
	if !ok || host != domainName || len(local) != 20 || local[0] < 'a' || local[0] > 'z' {
		return false
	}
	for _, c := range local {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

type evAsk struct {
	email string
	at    time.Time
	// lane is the request's X-Probe-Lane header ("" = the default port-25 lane); hotmail and
	// yahoo are the verification methods the request named for the two families.
	lane    string
	hotmail string
	yahoo   string
	// kind is the request's X-Check-Kind header: "" for a person, known-good or made-up for our own controls.
	kind string
}

func evReply(t *testing.T, verdict string, mutate func(map[string]any)) []byte {
	t.Helper()
	data, err := os.ReadFile("../../pkg/reacher/testdata/safe.json")
	require.NoError(t, err)
	var v map[string]any
	require.NoError(t, json.Unmarshal(data, &v))
	v["is_reachable"] = verdict
	if mutate != nil {
		mutate(v)
	}
	out, err := json.Marshal(v)
	require.NoError(t, err)
	return out
}

func newEvProbe(t *testing.T, clock func() time.Time) *evProbe {
	t.Helper()
	p := &evProbe{clock: clock}
	safe := evReply(t, "safe", nil)
	risky := evReply(t, "risky", func(v map[string]any) { v["smtp"].(map[string]any)["is_catch_all"] = true })
	invalidData, err := os.ReadFile("../../pkg/reacher/testdata/invalid-skipped.json")
	require.NoError(t, err)
	// The recorded invalid is "Skipped" (a reserved domain, no mail server); a mailbox that WAS
	// asked and refused is the same answer with the method named.
	invalidAsked := evReply(t, "invalid", func(v map[string]any) {
		v["mx"].(map[string]any)["accepts_mail"] = true
		v["debug"].(map[string]any)["smtp"].(map[string]any)["verif_method"].(map[string]any)["type"] = "Smtp"
		v["smtp"].(map[string]any)["can_connect_smtp"] = true
	})
	unknown := evReply(t, "unknown", func(v map[string]any) { v["smtp"].(map[string]any)["can_connect_smtp"] = true })
	msSafe, msRisky, msRefused, msSpecial := msAnswer(t, "safe", nil), msAnswer(t, "risky", nil), msAnswer(t, "refused", nil), msAnswer(t, "special", nil)

	p.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" {
			atomic.AddInt32(&p.pings, 1)
			_, _ = w.Write([]byte(`{"version":"0.11.11"}`))
			return
		}
		var body struct {
			To                    string `json:"to_email"`
			HotmailB2CVerifMethod string `json:"hotmailb2c_verif_method"`
			YahooVerifMethod      string `json:"yahoo_verif_method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if p.gate != nil {
			p.mu.Lock()
			at := p.clock()
			let := p.gate(r.Header.Get("X-Probe-Lane"), at)
			if !let {
				p.gated++
				p.gatedAt = append(p.gatedAt, at)
			}
			p.mu.Unlock()
			if !let {
				w.Header().Set("Retry-After", "30")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"rate limited"}`))
				return
			}
		}
		live := atomic.AddInt32(&p.live, 1)
		defer atomic.AddInt32(&p.live, -1)
		for {
			seen := atomic.LoadInt32(&p.maxLive)
			if live <= seen || atomic.CompareAndSwapInt32(&p.maxLive, seen, live) {
				break
			}
		}
		p.mu.Lock()
		p.asked = append(p.asked, evAsk{email: body.To, at: p.clock(), lane: r.Header.Get("X-Probe-Lane"),
			hotmail: body.HotmailB2CVerifMethod, yahoo: body.YahooVerifMethod, kind: r.Header.Get("X-Check-Kind")})
		p.headers = r.Header.Clone()
		allFault, allCut := p.allFault, p.allCut
		p.mu.Unlock()
		if p.takes > 0 && p.tick != nil {
			p.tick(p.takes)
		}
		if p.slow != nil && p.tick != nil {
			p.mu.Lock()
			extra := p.slow(body.To)
			p.mu.Unlock()
			if extra > 0 {
				p.tick(extra)
			}
		}
		if allCut {
			w.WriteHeader(524)
			return
		}
		if allFault {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if p.delay > 0 {
			time.Sleep(p.delay)
		}
		w.Header().Set("Content-Type", "application/json")
		local := strings.SplitN(body.To, "@", 2)[0]
		if p.kind != nil {
			p.mu.Lock()
			override := p.kind(body.To)
			p.mu.Unlock()
			if override != "" {
				local = override
			}
		}
		madeUp := ""
		if evMadeUp(body.To) {
			p.mu.Lock()
			if len(p.madeUpSeq) > 0 {
				madeUp, p.madeUpSeq = p.madeUpSeq[0], p.madeUpSeq[1:]
			} else if madeUp = p.madeUp; madeUp == "" {
				madeUp = "refused"
			}
			p.mu.Unlock()
		} else if evMadeUpHotmail(body.To) {
			p.mu.Lock()
			if len(p.madeUpHotmailSeq) > 0 {
				madeUp, p.madeUpHotmailSeq = p.madeUpHotmailSeq[0], p.madeUpHotmailSeq[1:]
			} else if madeUp = p.madeUpHotmail; madeUp == "" {
				madeUp = "refused"
			}
			p.mu.Unlock()
		}
		switch {
		case madeUp == "special":
			_, _ = w.Write(msSpecial)
		case madeUp == "safe":
			_, _ = w.Write(msSafe)
		case madeUp == "risky":
			_, _ = w.Write(msRisky)
		case madeUp == "unknown":
			_, _ = w.Write(unknown)
		case madeUp == "skipped":
			_, _ = w.Write(invalidData)
		case madeUp == "blocked", madeUp == "421":
			// Microsoft's temporary error with another text: a refusal of our server (5.7.1 ... blocked), or a plain 421.
			text := "transient: 550 5.7.1 Service unavailable, client host blocked"
			if madeUp == "421" {
				text = "transient: 421 4.4.1 Connection timed out"
			}
			w.Write(msAnswer(t, "special", func(v map[string]any) {
				v["smtp"].(map[string]any)["error"].(map[string]any)["message"] = text
			}))
		case madeUp == "timeout":
			w.WriteHeader(524)
		case madeUp == "fault":
			w.WriteHeader(http.StatusInternalServerError)
		case madeUp != "":
			_, _ = w.Write(msRefused)
		case strings.HasPrefix(local, "mmsafe"):
			_, _ = w.Write(msSafe)
		case strings.HasPrefix(local, "mmrisky"):
			_, _ = w.Write(msRisky)
		case strings.HasPrefix(local, "mmrefused"):
			_, _ = w.Write(msRefused)
		case strings.HasPrefix(local, "mmrole"):
			// A role name (info@, support@) that the server refused: Reacher calls it risky before it looks at
			// is_deliverable, which is false; no catch-all, no full inbox.
			_, _ = w.Write(msAnswer(t, "risky", func(v map[string]any) {
				v["misc"].(map[string]any)["is_role_account"] = true
				v["smtp"].(map[string]any)["is_catch_all"] = false
				v["smtp"].(map[string]any)["is_deliverable"] = false
			}))
		case strings.HasPrefix(local, "mmspecial"):
			_, _ = w.Write(msSpecial)
		case strings.HasPrefix(local, "mmerr"):
			// Microsoft's temporary error with another text: the special answer's own shape, its words replaced.
			text := "transient: 4.7.0 try again later"
			p.mu.Lock()
			if p.mailError != nil {
				text = p.mailError(local)
			}
			p.mu.Unlock()
			w.Write(msAnswer(t, "special", func(v map[string]any) {
				v["smtp"].(map[string]any)["error"].(map[string]any)["message"] = text
			}))
		case strings.HasPrefix(local, "risky"):
			_, _ = w.Write(risky)
		case strings.HasPrefix(local, "invalid"):
			if local == "invalidskipped" {
				_, _ = w.Write(invalidData)
				break
			}
			_, _ = w.Write(invalidAsked)
		case strings.HasPrefix(local, "unknown"):
			_, _ = w.Write(unknown)
		case strings.HasPrefix(local, "full"):
			w.Write(evReply(t, "risky", func(v map[string]any) {
				v["smtp"].(map[string]any)["has_full_inbox"] = true
				v["smtp"].(map[string]any)["is_catch_all"] = strings.HasPrefix(local, "fullcatchall")
			}))
		case strings.HasPrefix(local, "noanswer"), strings.HasPrefix(local, "msnoanswer"):
			if r.Header.Get("X-Probe-Lane") == "web" {
				// The browser's check was cut by Cloudflare: a timeout of the browser lane, which has no stalls (R14 is port 25's).
				w.WriteHeader(524)
				break
			}
			// The checker answered, with no answer about this address: the probe could not reach its mail server (a check that gives no answer about the
			// address, and is no stall of port 25 (R14): the row's try after a fresh safe control, as a timeout was before R14).
			w.Write(evReply(t, "unknown", func(v map[string]any) { v["smtp"].(map[string]any)["can_connect_smtp"] = false }))
		case strings.HasPrefix(local, "timeout"):
			// Cloudflare cut this address's check while the probe waited on its mail server: no answer at all, a stall of port 25 (R14).
			w.WriteHeader(524)
		case strings.HasPrefix(local, "forbidden"):
			w.WriteHeader(http.StatusForbidden)
		case strings.HasPrefix(local, "status"):
			// A proxy, or Cloudflare, in front of the checker answers this status instead of the checker ("status502", "status530").
			code, _ := strconv.Atoi(strings.TrimPrefix(local, "status"))
			w.WriteHeader(code)
		case strings.HasPrefix(local, "fault"):
			// The checker fails on this one address every time and answers every other.
			w.WriteHeader(http.StatusInternalServerError)
		case strings.HasPrefix(local, "mspage"):
			// The provider showed the probe's browser a page it has no rule for: the browser crashed
			// (the recorded shape of a HeadlessError: unknown, can_connect_smtp false).
			w.Write(evReply(t, "unknown", func(v map[string]any) {
				v["debug"].(map[string]any)["smtp"].(map[string]any)["verif_method"].(map[string]any)["type"] = "Headless"
				v["debug"].(map[string]any)["smtp"].(map[string]any)["error"] = map[string]any{"type": "HeadlessError"}
				v["smtp"].(map[string]any)["can_connect_smtp"] = false
			}))
		case strings.HasPrefix(local, "msbrowser"):
			// The answer of the web lane: found by the headless browser.
			w.Write(evReply(t, "safe", func(v map[string]any) {
				v["debug"].(map[string]any)["smtp"].(map[string]any)["verif_method"].(map[string]any)["type"] = "Headless"
			}))
		case strings.HasPrefix(local, "msinvalid"):
			// A mailbox the headless browser was asked about and found missing.
			w.Write(evReply(t, "invalid", func(v map[string]any) {
				v["mx"].(map[string]any)["accepts_mail"] = true
				v["debug"].(map[string]any)["smtp"].(map[string]any)["verif_method"].(map[string]any)["type"] = "Headless"
				v["smtp"].(map[string]any)["can_connect_smtp"] = true
			}))
		case strings.HasPrefix(local, "trap"):
			// An SMTP request answered by the browser: the fault that stops the worker. The
			// fixture plays a probe mis-configured once: after the person's Test connection it
			// answers normally again.
			if p.askedFor(body.To) <= 1 {
				w.Write(evReply(t, "safe", func(v map[string]any) {
					v["debug"].(map[string]any)["smtp"].(map[string]any)["verif_method"].(map[string]any)["type"] = "Headless"
				}))
				break
			}
			_, _ = w.Write(safe)
		case strings.HasPrefix(local, "ratelong"):
			// The checker's gate is full for three seconds, once.
			if p.askedFor(body.To) <= 1 {
				w.Header().Set("Retry-After", "3")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"rate limited"}`))
				break
			}
			_, _ = w.Write(safe)
		case strings.HasPrefix(local, "rate"):
			n := p.askedFor(body.To)
			if n <= 2 {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"rate limited"}`))
				break
			}
			_, _ = w.Write(safe)
		default:
			_, _ = w.Write(safe)
		}
	}))
	t.Cleanup(p.server.Close)
	return p
}

func (p *evProbe) ask(email string) (evAsk, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := len(p.asked) - 1; i >= 0; i-- {
		if p.asked[i].email == email {
			return p.asked[i], true
		}
	}
	return evAsk{}, false
}

func (p *evProbe) askedFor(email string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, a := range p.asked {
		if a.email == email {
			n++
		}
	}
	return n
}

func (p *evProbe) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.asked)
}

func (p *evProbe) times() []time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]time.Time, len(p.asked))
	for i, a := range p.asked {
		out[i] = a.at
	}
	return out
}

// evDNSBL answers the block lists the way a clean probe box sees them: the canary entry is
// listed (so the resolver's answers mean something) and the probe's own IP is not.
type evDNSBL struct{ ip string }

func (d *evDNSBL) LookupHost(_ context.Context, host string) ([]string, error) {
	if strings.HasSuffix(host, ".zen.spamhaus.org") || strings.HasSuffix(host, ".b.barracudacentral.org") {
		if strings.HasPrefix(host, "2.0.0.127.") {
			return []string{"127.0.0.2"}, nil
		}
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

// ---- the bed ---------------------------------------------------------------------------------------

type evBed struct {
	t        *testing.T
	db       *sql.DB
	repo     domain.EmailValidationRepository
	svc      *service.EmailValidationService
	worker   *service.EmailValidationWorker
	checker  *evChecker
	importer *evImporter
	wsRepo   *mocks.MockWorkspaceRepository
	probe    *evProbe
	clock    *evClock
	log      *evLog
	ws       *domain.Workspace
	ctx      context.Context
}

func newEvBed(t *testing.T, tz string, settings domain.EmailValidationSettings) *evBed {
	t.Helper()
	bed := newEvBedBare(t, tz, settings)
	if settings.MicrosoftMailServer != nil {
		// A "safe" at hotmail.com, hotmail.fr or hotmail.nl is believed only while the made-up control at hotmail.com is good and
		// fresh. The tests of the mail-server lane that are not about that control start with it good (as mailInvalidBed starts
		// with the control inbox answered), so each keeps its own assertions; the tests of the control itself use newEvBedBare.
		bed.hotmailControlGood()
	}
	return bed
}

// hotmailControlGood makes the made-up control at hotmail.com good and fresh now, as if it had just been asked and refused.
func (b *evBed) hotmailControlGood() {
	b.t.Helper()
	b.exec(`
		INSERT INTO email_validation_state (id, mail_hotmail_control_at, mail_hotmail_control_state, mail_hotmail_control_check_id)
		VALUES (1, $1, 'good', COALESCE((SELECT MAX(id) FROM email_validation_lane_checks WHERE lane = 'ms_mail'), 0))
		ON CONFLICT (id) DO UPDATE SET mail_hotmail_control_at = EXCLUDED.mail_hotmail_control_at,
			mail_hotmail_control_state = EXCLUDED.mail_hotmail_control_state, mail_hotmail_control_check_id = EXCLUDED.mail_hotmail_control_check_id,
			mail_hotmail_control_wanted = FALSE, mail_hotmail_control_accepted = 0`, b.clock.Now())
}

// newEvBedBare is newEvBed with nothing known about the made-up control at hotmail.com.
func newEvBedBare(t *testing.T, tz string, settings domain.EmailValidationSettings) *evBed {
	t.Helper()
	dsn := os.Getenv("NOTIFUSE_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("NOTIFUSE_TEST_PG_DSN is not set; skipping the real-PostgreSQL check")
	}
	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })
	name := fmt.Sprintf("email_validation_svc_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE DATABASE " + name)
	require.NoError(t, err)
	parsed, _ := url.Parse(dsn)
	parsed.Path = "/" + name
	db, err := sql.Open("postgres", parsed.String())
	require.NoError(t, err)
	db.SetMaxOpenConns(32)
	t.Cleanup(func() {
		_ = db.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)")
	})
	require.NoError(t, database.InitializeWorkspaceDatabase(db))

	clock := &evClock{t: time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)}
	probe := newEvProbe(t, clock.Now)
	probe.tick = clock.Advance
	// A real check takes longer than a second. The checker's gate counts the starts as a bucket (two at once, then one at the rate), so a control
	// question that follows its person's check in the same instant would be refused by our own slot: the fake takes a second a check, as the real one
	// takes 20 and more.
	probe.takes = time.Second
	if settings.EndpointURL == "" {
		settings.EndpointURL = probe.server.URL
	}

	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	bed := &evBed{t: t, db: db, probe: probe, clock: clock, checker: &evChecker{}, importer: &evImporter{failures: map[string]string{}},
		log: newEvLog(), ctx: context.Background()}
	bed.ws = &domain.Workspace{ID: evWS, Settings: domain.WorkspaceSettings{Timezone: tz}, Integrations: []domain.Integration{{
		ID: "ev1", Name: "Email validation", Type: domain.IntegrationTypeEmailValidation, EmailValidationSettings: &settings,
	}}}
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), gomock.Any()).Return(db, nil).AnyTimes()
	workspaceRepo.EXPECT().GetByID(gomock.Any(), evWS).DoAndReturn(func(context.Context, string) (*domain.Workspace, error) { return bed.ws, nil }).AnyTimes()
	workspaceRepo.EXPECT().List(gomock.Any()).DoAndReturn(func(context.Context) ([]*domain.Workspace, error) { return []*domain.Workspace{bed.ws}, nil }).AnyTimes()
	auth := mocks.NewMockAuthService(ctrl)
	auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), evWS).
		Return(context.Background(), &domain.User{ID: "u1", Email: "owner@example.test"}, &domain.UserWorkspace{UserID: "u1", WorkspaceID: evWS, Role: "owner"}, nil).AnyTimes()

	if settings.MicrosoftMailServer != nil {
		bed.importer.contacts = db // only a person who is still a contact is ever asked again to prove the lane
	}
	bed.wsRepo = workspaceRepo
	bed.repo = repository.NewEmailValidationRepository(workspaceRepo)
	bed.svc = service.NewEmailValidationService(auth, workspaceRepo, bed.repo, nil, bed.log)
	bed.svc.SetDNSBLResolver(&evDNSBL{ip: settings.ProbeIP})
	bed.worker = service.NewEmailValidationWorker(bed.svc, bed.checker, bed.importer, bed.log)
	bed.worker.SetClock(clock.Now)
	return bed
}

func (b *evBed) upload(name string, emails ...string) *domain.EmailValidationStageResult {
	b.t.Helper()
	contacts := make([]*domain.Contact, len(emails))
	for i, e := range emails {
		contacts[i] = &domain.Contact{Email: e}
	}
	res, err := b.svc.StageAuthorized(b.ctx, evWS, service.VerifiedStageInput{Kind: domain.EmailValidationJobUpload, Name: name, ListIDs: []string{"newsletter"}, Contacts: contacts})
	require.NoError(b.t, err)
	return res
}

func (b *evBed) check(name string, emails ...string) *domain.EmailValidationStageResult {
	b.t.Helper()
	res, err := b.svc.Check(b.ctx, domain.EmailValidationStageRequest{WorkspaceID: evWS, Name: name, Emails: emails})
	require.NoError(b.t, err)
	return res
}

// run makes passes, a second of the injected clock apart, until the job set is done or the passes run out.
func (b *evBed) run(passes int, step time.Duration, done func() bool) {
	b.t.Helper()
	for i := 0; i < passes; i++ {
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		if done != nil && done() {
			return
		}
		b.clock.Advance(step)
	}
}

func (b *evBed) job(id string) *domain.EmailValidationJob {
	b.t.Helper()
	job, err := b.repo.GetJob(b.ctx, evWS, id)
	require.NoError(b.t, err)
	return job
}

func (b *evBed) rowState(jobID, email string) domain.EmailValidationRowView {
	b.t.Helper()
	rows, err := b.repo.ListRows(b.ctx, evWS, jobID, 0, 1000, nil, nil)
	require.NoError(b.t, err)
	for _, r := range rows {
		if r.Email == email {
			return r
		}
	}
	b.t.Fatalf("no row for an address of the job")
	return domain.EmailValidationRowView{}
}

func defaultEvSettings() domain.EmailValidationSettings {
	return domain.EmailValidationSettings{Enabled: true, AccessClientID: "qa.access", AccessClientSecret: "qa-secret-value"}
}

// ---- tests -----------------------------------------------------------------------------------------

// Each Reacher answer maps to the right outcome, and what the contact is stored with follows: safe
// is valid, risky keeps its caveat, invalid is rejected with the probe's sub-reason, an unknown is
// asked ONCE more after the retry delay and then rejected as unknown.
func TestEmailValidationWorker_EachAnswerMapsToItsOutcome(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	res := b.upload("mapping", "safeproven@gmail.com", "risky1@example.test", "invalid1@example.test", "unknown1@example.test")
	require.Equal(t, 4, res.NewRows)

	done := func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished }
	b.run(300, 10*time.Second, done)
	job := b.job(res.JobID)
	require.Equal(t, domain.EmailValidationJobFinished, job.State, "%+v", job.Counts())

	// A safe answer proves the mailbox at Gmail; at a server that accepts every address (any
	// other domain) it is recorded as risky, accepts_all.
	safe := b.rowState(res.JobID, "safeproven@gmail.com")
	assert.Equal(t, "passed", safe.Outcome)
	assert.Equal(t, domain.EmailValidationResultSafe, safe.Result)
	assert.Equal(t, domain.EmailValidationStageProbe, safe.Stage)
	assert.Equal(t, domain.EmailValidationGroupGmail, safe.ProviderGroup)
	risky := b.rowState(res.JobID, "risky1@example.test")
	assert.Equal(t, domain.EmailValidationResultRisky, risky.Result)
	assert.Equal(t, "catch_all", risky.ReasonCode)
	invalid := b.rowState(res.JobID, "invalid1@example.test")
	assert.Equal(t, "rejected", invalid.Outcome)
	assert.Equal(t, domain.EmailValidationReasonInvalid, invalid.ReasonCode)
	assert.Empty(t, invalid.Detail, "a mailbox was asked and refused: no DNS sub-reason")
	assert.NotEmpty(t, invalid.Reason)
	unknown := b.rowState(res.JobID, "unknown1@example.test")
	assert.Equal(t, "rejected", unknown.Outcome)
	assert.Equal(t, domain.EmailValidationReasonUnknown, unknown.ReasonCode)
	assert.Equal(t, 2, unknown.Attempts)

	// Only the passing rows were inserted, with what the contact is stored with.
	assert.Equal(t, []string{"risky1@example.test", "safeproven@gmail.com"}, b.importer.emails())
	got, _ := b.importer.find("risky1@example.test")
	assert.Equal(t, domain.EmailValidationResultRisky, got.row.Result)
	assert.Equal(t, "catch_all", got.row.ReasonCode)
	assert.Equal(t, []string{"newsletter"}, got.lists)

	// The unknown was asked exactly twice, the others once: retried ONCE, then rejected.
	assert.Equal(t, 2, b.probe.askedFor("unknown1@example.test"))
	assert.Equal(t, 1, b.probe.askedFor("safeproven@gmail.com"))
	// And not before the retry delay (30 minutes) had passed.
	times := b.probe.times()
	var first, second time.Time
	b.probe.mu.Lock()
	for _, a := range b.probe.asked {
		if a.email == "unknown1@example.test" {
			if first.IsZero() {
				first = a.at
			} else {
				second = a.at
			}
		}
	}
	b.probe.mu.Unlock()
	require.NotEmpty(t, times)
	assert.GreaterOrEqual(t, second.Sub(first), 30*time.Minute)

	counts := job.Counts()
	assert.Equal(t, 2, counts.Passed)
	assert.Equal(t, 1, counts.PassedSafe)
	assert.Equal(t, 1, counts.PassedRisky)
	assert.Equal(t, 2, counts.Rejected)
	assert.Equal(t, 2, counts.Inserted)
	// The guard of the invalid answer asked the control inbox, and it answered safe once.
	gate, err := b.repo.GateState(b.ctx, evWS, "2026-12-12")
	require.NoError(t, err)
	require.NotNil(t, gate.CanaryAt)
	require.NotNil(t, gate.CanaryOK)
	assert.True(t, *gate.CanaryOK)
	assert.Equal(t, map[string]int{domain.EmailValidationReasonInvalid: 1, domain.EmailValidationReasonUnknown: 1}, job.RejectReasons)

	// The token travelled in the Access headers of every probe call.
	b.probe.mu.Lock()
	assert.Equal(t, "qa.access", b.probe.headers.Get("CF-Access-Client-Id"))
	assert.Equal(t, "qa-secret-value", b.probe.headers.Get("CF-Access-Client-Secret"))
	b.probe.mu.Unlock()
}

// An address with an email already delivered skips the probe and passes; a rules reject stops
// before the probe with its reason; neither costs a probe slot.
func TestEmailValidationWorker_PastDeliveriesSkipTheProbeAndRulesRejectsStopBeforeIt(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	res := b.upload("skips", "delivered1@example.test", "delivered2@example.test", "bad1@example.test")
	b.run(10, time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })

	assert.Zero(t, b.probe.count(), "no probe call at all")
	job := b.job(res.JobID)
	assert.Equal(t, domain.EmailValidationJobFinished, job.State)
	counts := job.Counts()
	assert.Equal(t, 2, counts.SkippedDelivered)
	assert.Equal(t, 2, counts.Passed)
	assert.Equal(t, 1, counts.Rejected)
	assert.Equal(t, map[string]int{"disposable": 1}, job.RejectReasons)
	row := b.rowState(res.JobID, "delivered1@example.test")
	assert.Equal(t, domain.EmailValidationResultDelivered, row.Result)
	assert.Equal(t, domain.EmailValidationStageRules, row.Stage)
	rejected := b.rowState(res.JobID, "bad1@example.test")
	assert.Equal(t, "disposable", rejected.ReasonCode)
	assert.Equal(t, []string{"delivered1@example.test", "delivered2@example.test"}, b.importer.emails())
	gate, err := b.repo.GateState(b.ctx, evWS, "2026-12-12")
	require.NoError(t, err)
	assert.Zero(t, gate.ProbesToday, "no slot was taken")
}

// The typo and disposable options of the integration reach the rules stage.
func TestEmailValidationWorker_PassesTheIntegrationsRuleOptions(t *testing.T) {
	off := false
	settings := defaultEvSettings()
	settings.TypoSuggestions, settings.DisposableCheck = &off, &off
	b := newEvBed(t, "UTC", settings)
	b.upload("options", "safe1@example.test")
	b.run(2, time.Second, nil)
	require.NotEmpty(t, b.checker.opts)
	assert.Equal(t, addresscheck.Options{SkipDisposable: true, SkipTypo: true}, b.checker.opts[0])
}

// The pace of a provider group (two a minute by default) holds across two uploads and a
// check-a-list sharing the gate, the jobs are served first in, first out, and the port-25 lane
// runs one probe at a time.
func TestEmailValidationWorker_PaceHoldsAcrossJobsAndChecks(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	first := b.upload("first", "safe1@gmail.com", "safe2@gmail.com", "safe3@gmail.com")
	time.Sleep(5 * time.Millisecond)
	second := b.upload("second", "safe4@gmail.com", "safe5@gmail.com")
	time.Sleep(5 * time.Millisecond)
	checked := b.check("checklist", "safe6@gmail.com", "safe7@gmail.com")

	allDone := func() bool {
		for _, id := range []string{first.JobID, second.JobID, checked.JobID} {
			if b.job(id).State != domain.EmailValidationJobFinished {
				return false
			}
		}
		return true
	}
	b.run(600, time.Second, allDone)
	require.True(t, allDone())

	times := b.probe.times()
	require.Len(t, times, 7)
	// Never more than two starts of the group in any rolling minute.
	for i := range times {
		within := 0
		for j := range times {
			if times[j].After(times[i].Add(-time.Minute)) && !times[j].After(times[i]) {
				within++
			}
		}
		assert.LessOrEqual(t, within, 2, "more than two gmail probes in a minute around %v", times[i])
	}
	b.probe.mu.Lock()
	var order []string
	for _, a := range b.probe.asked {
		order = append(order, a.email)
	}
	b.probe.mu.Unlock()
	assert.Equal(t, []string{"safe1@gmail.com", "safe2@gmail.com", "safe3@gmail.com", "safe4@gmail.com", "safe5@gmail.com", "safe6@gmail.com", "safe7@gmail.com"}, order, "first in, first out")
	assert.Equal(t, int32(1), atomic.LoadInt32(&b.probe.maxLive), "the port-25 lane runs one probe at a time")

	// A check inserts nothing; an upload inserts its passes.
	assert.Equal(t, []string{"safe1@gmail.com", "safe2@gmail.com", "safe3@gmail.com", "safe4@gmail.com", "safe5@gmail.com"}, b.importer.emails())
	assert.Equal(t, 2, b.job(checked.JobID).Counts().PassedSafe)
}

// The daily cap is shared by every job and check, and the count starts again at 00:00 UTC like every
// other daily limit, not at the workspace's own midnight (Sydney here, 13:00 UTC). A waiting job says
// when it can next start.
func TestEmailValidationWorker_DailyCapIsSharedAndResetsAtMidnightUTC(t *testing.T) {
	settings := defaultEvSettings()
	settings.DailyCap = 3
	b := newEvBed(t, "Australia/Sydney", settings)
	b.clock.t = time.Date(2026, 12, 12, 23, 40, 0, 0, time.UTC)
	midnight := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)

	upload := b.upload("cap", "safe1@example.test", "safe2@example.test")
	check := b.check("cap check", "safe3@example.test", "safe4@example.test")

	// Run up to just before midnight: three probes happen, the fourth waits. The loop stops with
	// the clock short of the last step, so the pass and the reads below happen inside the old day.
	for b.clock.Now().Add(10 * time.Second).Before(midnight.Add(-time.Second)) {
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(10 * time.Second)
	}
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	assert.Equal(t, 3, b.probe.count(), "the cap of three is shared by the upload and the check")

	status, err := b.svc.GetJob(b.ctx, evWS, check.JobID)
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationWaitingDailyCap, status.Job.WaitingReason)
	require.NotNil(t, status.Job.ETA)
	require.NotNil(t, status.Job.ETA.NextStartAt)
	assert.True(t, !status.Job.ETA.NextStartAt.Before(midnight), "the next start is at or after midnight UTC: %v", status.Job.ETA.NextStartAt)
	assert.WithinDuration(t, midnight, *status.Job.ETA.NextStartAt, 20*time.Second)
	require.NotNil(t, status.Job.ETA.CapResetsAt)
	assert.True(t, status.Job.ETA.CapResetsAt.Equal(midnight))
	assert.Equal(t, 3, status.Validator.ProbesToday)

	// After midnight UTC the count restarts and the last probe goes through.
	for i := 0; i < 12; i++ {
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(10 * time.Second)
	}
	assert.Equal(t, 4, b.probe.count())
	for _, a := range b.probe.times()[3:] {
		assert.False(t, a.Before(midnight), "the fourth probe waited for midnight UTC")
	}
	_ = upload
}

// An integration that is off, or missing, or unreachable leaves the rows staged: nothing is
// ever inserted unchecked.
func TestEmailValidationWorker_OffOrUnreachableMeansWaitingAndNeverInsertedUnchecked(t *testing.T) {
	t.Run("off", func(t *testing.T) {
		settings := defaultEvSettings()
		settings.Enabled = false
		b := newEvBed(t, "UTC", settings)
		res := b.upload("off", "safe1@example.test", "delivered1@example.test")
		b.run(20, 20*time.Second, nil)
		assert.Zero(t, b.probe.count())
		assert.Empty(t, b.importer.emails(), "not even the row with a delivery on record: the whole upload waits")
		job := b.job(res.JobID)
		assert.Equal(t, 2, job.Staged)
		status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
		require.NoError(t, err)
		assert.Equal(t, domain.EmailValidationWaitingValidatorOff, status.Job.WaitingReason, "waiting for email validation")
		assert.False(t, status.Validator.On)
		assert.True(t, status.Validator.Configured)
	})

	t.Run("no integration at all", func(t *testing.T) {
		b := newEvBed(t, "UTC", defaultEvSettings())
		res := b.upload("none", "safe1@example.test")
		b.ws.Integrations = nil
		b.run(10, 20*time.Second, nil)
		assert.Zero(t, b.probe.count())
		assert.Empty(t, b.importer.emails())
		assert.Equal(t, 1, b.job(res.JobID).Staged)
		status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
		require.NoError(t, err)
		assert.Equal(t, domain.EmailValidationWaitingValidatorOff, status.Job.WaitingReason)
	})

	t.Run("unreachable", func(t *testing.T) {
		settings := defaultEvSettings()
		dead := httptest.NewServer(http.NotFoundHandler())
		settings.EndpointURL = dead.URL
		dead.Close()
		b := newEvBed(t, "UTC", settings)
		res := b.upload("unreachable", "safe1@example.test", "safe2@example.test")
		b.run(12, 20*time.Second, nil)

		assert.Empty(t, b.importer.emails(), "an address is never inserted unchecked")
		job := b.job(res.JobID)
		assert.Equal(t, 2, job.Waiting, "the rows stay, waiting for a probe")
		assert.Zero(t, job.Rejected)
		row := b.rowState(res.JobID, "safe1@example.test")
		assert.NotEmpty(t, row.LastError, "the failure is surfaced as the row's last error")
		assert.NotContains(t, row.LastError, "safe1@example.test")
		gate, err := b.repo.GateState(b.ctx, evWS, "2026-12-12")
		require.NoError(t, err)
		assert.Zero(t, gate.ProbesToday, "a call that never reached a mail server does not count against the day")
		status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
		require.NoError(t, err)
		assert.Equal(t, domain.EmailValidationWaitingValidatorUnreachable, status.Job.WaitingReason)
		assert.NotEmpty(t, status.Validator.LastError)

		// Back up: the same rows are probed and inserted.
		b.ws.Integrations[0].EmailValidationSettings.EndpointURL = b.probe.server.URL
		b.run(40, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
		assert.Equal(t, []string{"safe1@example.test", "safe2@example.test"}, b.importer.emails())
	})

	t.Run("the Access token is refused", func(t *testing.T) {
		b := newEvBed(t, "UTC", defaultEvSettings())
		res := b.upload("forbidden", "forbidden1@example.test")
		b.run(3, 20*time.Second, nil)
		assert.Empty(t, b.importer.emails())
		job := b.job(res.JobID)
		assert.Equal(t, 1, job.Waiting)
		assert.Equal(t, "Access token rejected", b.rowState(res.JobID, "forbidden1@example.test").LastError)
	})
}

// Two workers on one database: the port-25 lane runs one probe at a time and never more than
// four starts in any rolling minute, every row is probed once, and no row is decided twice.
func TestEmailValidationWorker_TwoWorkersAreSingleFlight(t *testing.T) {
	settings := defaultEvSettings()
	// The groups' own pace is opened wide, so the lane's shared ceiling is what is left to test.
	// Gmail addresses, where a safe answer proves the mailbox.
	sixty := 60
	settings.Groups = map[string]*domain.EmailValidationGroupSettings{
		domain.EmailValidationGroupGmail: {PacePerMinute: sixty},
	}
	b := newEvBed(t, "UTC", settings)
	b.probe.delay = 200 * time.Millisecond
	real := func() time.Time { return time.Now() }
	b.probe.clock = real
	b.worker.SetClock(real)
	second := service.NewEmailValidationWorker(b.svc, b.checker, b.importer, b.log)
	second.SetClock(real)

	emails := []string{"safe1@gmail.com", "safe2@gmail.com", "safe3@gmail.com", "safe4@gmail.com", "safe5@gmail.com"}
	res := b.upload("single flight", emails...)

	// The lane's ceiling of four a minute means the fifth start waits for the first to leave the
	// rolling minute: the run needs just over a minute of wall time.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, w := range []*service.EmailValidationWorker{b.worker, second} {
		wg.Add(1)
		go func(w *service.EmailValidationWorker) {
			defer wg.Done()
			for ctx.Err() == nil {
				w.ProcessWorkspace(ctx, b.ws)
				time.Sleep(20 * time.Millisecond)
				if b.job(res.JobID).State == domain.EmailValidationJobFinished {
					return
				}
			}
		}(w)
	}
	wg.Wait()

	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State)
	assert.Equal(t, int32(1), atomic.LoadInt32(&b.probe.maxLive), "never two port-25 probes in flight")
	require.Len(t, b.probe.times(), 5, "each row probed exactly once")
	// The ceiling is measured on the starts the gate itself recorded: the time a probe's request
	// reaches the fixture a few milliseconds later is jitter, not the pace.
	rows, err := b.db.Query(`SELECT started_at FROM email_validation_pace_starts WHERE lane = 'port25' ORDER BY started_at`)
	require.NoError(t, err)
	var times []time.Time
	for rows.Next() {
		var at time.Time
		require.NoError(t, rows.Scan(&at))
		times = append(times, at)
	}
	require.NoError(t, rows.Close())
	require.GreaterOrEqual(t, len(times), 5)
	for i := range times {
		within := 0
		for j := range times {
			if times[j].After(times[i].Add(-time.Minute)) && !times[j].After(times[i]) {
				within++
			}
		}
		assert.LessOrEqual(t, within, domain.EmailValidationPort25LanePerMinute, "more than four lane starts in a minute around %v", times[i])
	}
	for _, e := range emails {
		assert.Equal(t, 1, b.probe.askedFor(e), e)
	}
	assert.Len(t, b.importer.emails(), 5)
	recount, err := b.repo.RecountJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, 5, recount.PassedSafe)
}

// Staging: the new / already-in-a-job split, the content hash of the same file under another name,
// the option that imports anyway, repeats in the file, a dry run that stages nothing, and a check
// that does not hold an address.
func TestEmailValidationService_StagingSkipsAddressesAlreadyInAJob(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	first := b.upload("file one.csv", "a1@example.test", "a2@example.test", "a3@example.test")
	assert.Equal(t, 3, first.NewRows)
	assert.Zero(t, first.AlreadyInJob)
	assert.Nil(t, first.SameFileJob)
	require.NotEmpty(t, first.ContentHash)

	// A dry run says the split and stages nothing.
	contacts := func(emails ...string) []*domain.Contact {
		out := make([]*domain.Contact, len(emails))
		for i, e := range emails {
			out[i] = &domain.Contact{Email: e}
		}
		return out
	}
	dry, err := b.svc.StageAuthorized(b.ctx, evWS, service.VerifiedStageInput{Kind: domain.EmailValidationJobUpload, DryRun: true,
		Contacts: contacts("a1@example.test", "a2@example.test", "n1@example.test", "n2@example.test", "n2@example.test")})
	require.NoError(t, err)
	assert.True(t, dry.DryRun)
	assert.Equal(t, 5, dry.TotalRows)
	assert.Equal(t, 2, dry.NewRows)
	assert.Equal(t, 2, dry.AlreadyInJob)
	assert.Equal(t, 1, dry.DuplicatesInFile)
	assert.Empty(t, dry.JobID)
	jobs, err := b.repo.ListJobs(b.ctx, evWS, "", 10)
	require.NoError(t, err)
	assert.Len(t, jobs, 1, "a dry run stages nothing")

	// The same file again, under another name and in another order, is recognised by its content.
	again, err := b.svc.StageAuthorized(b.ctx, evWS, service.VerifiedStageInput{Kind: domain.EmailValidationJobUpload, Name: "renamed copy.csv",
		Contacts: contacts("a3@example.test", "A1@example.test", "a2@example.test")})
	require.NoError(t, err)
	assert.Equal(t, first.ContentHash, again.ContentHash, "the hash is of the normalised addresses, not of the file name or the order")
	require.NotNil(t, again.SameFileJob)
	assert.Equal(t, first.JobID, again.SameFileJob.ID)
	assert.Equal(t, 0, again.NewRows)
	assert.Equal(t, 3, again.AlreadyInJob)
	assert.Empty(t, again.JobID, "nothing new: no empty job is created")

	// A mix: the new ones are staged in a job of their own.
	mixed, err := b.svc.StageAuthorized(b.ctx, evWS, service.VerifiedStageInput{Kind: domain.EmailValidationJobUpload, Name: "mixed",
		Contacts: contacts("a1@example.test", "m1@example.test", "m2@example.test")})
	require.NoError(t, err)
	assert.Equal(t, 2, mixed.NewRows)
	assert.Equal(t, 1, mixed.AlreadyInJob)
	assert.Equal(t, 2, b.job(mixed.JobID).Total)

	// import_all_anyway stages what an earlier upload holds too.
	all, err := b.svc.StageAuthorized(b.ctx, evWS, service.VerifiedStageInput{Kind: domain.EmailValidationJobUpload, Name: "all", ImportAllAnyway: true,
		Contacts: contacts("a1@example.test", "a2@example.test")})
	require.NoError(t, err)
	assert.Equal(t, 2, all.NewRows)
	assert.Zero(t, all.AlreadyInJob)

	// A check-a-list does not hold an address: it can check the same list twice.
	c1 := b.check("c1", "a1@example.test")
	c2 := b.check("c2", "a1@example.test")
	assert.Equal(t, 1, c1.NewRows)
	assert.Equal(t, 1, c2.NewRows)

	// A cancelled upload frees its undecided addresses.
	require.NoError(t, b.svc.CancelJob(b.ctx, evWS, mixed.JobID))
	freed, err := b.svc.StageAuthorized(b.ctx, evWS, service.VerifiedStageInput{Kind: domain.EmailValidationJobUpload, DryRun: true, Contacts: contacts("m1@example.test")})
	require.NoError(t, err)
	assert.Equal(t, 1, freed.NewRows)
}

// A row whose contact fields are not valid is staged as rejected at once, with a reason, and counted.
func TestEmailValidationService_UnusableRowsAreRejectedAtStaging(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	res, err := b.svc.StageAuthorized(b.ctx, evWS, service.VerifiedStageInput{Kind: domain.EmailValidationJobUpload,
		Contacts: []*domain.Contact{{Email: "ok1@example.test"}, {Email: "not an address"}, {Email: ""}, nil}})
	require.NoError(t, err)
	assert.Equal(t, 1, res.NewRows)
	assert.Equal(t, 3, res.Unusable, "the bad address, the empty one and the nil row")
	job := b.job(res.JobID)
	assert.Equal(t, 2, job.Total, "the empty and the nil rows have no address to key: they are only counted in the answer")
	assert.Equal(t, 1, job.Rejected)
	assert.Equal(t, 1, job.Staged)
}

// Cancel keeps the contacts already inserted, and nothing more is probed or inserted.
func TestEmailValidationService_CancelKeepsInsertedRowsAndStopsTheRest(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	res := b.upload("cancel", "safe1@example.test", "safe2@example.test", "safe3@example.test", "safe4@example.test")
	// Stop after the pass that probed safe2: within a pass the insert of one row and the probe of
	// the next happen together, so the observable point is two probes, one import, safe2 approved.
	b.run(60, 20*time.Second, func() bool { return b.probe.count() == 2 && len(b.importer.emails()) == 1 })
	require.Equal(t, 2, b.probe.count())
	require.Len(t, b.importer.emails(), 1)

	require.NoError(t, b.svc.CancelJob(b.ctx, evWS, res.JobID))
	b.run(30, 20*time.Second, nil)

	assert.Equal(t, 2, b.probe.count(), "no probe after the cancel")
	assert.Len(t, b.importer.emails(), 2, "the inserted rows stay")
	job := b.job(res.JobID)
	assert.Equal(t, domain.EmailValidationJobCancelled, job.State)
	counts := job.Counts()
	assert.Equal(t, 2, counts.Passed)
	assert.Equal(t, 2, counts.Cancelled)
	assert.Equal(t, 2, counts.Inserted)
	feed, err := b.svc.Feed(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Empty(t, feed, "the live feed is not kept after the job ends")
}

func TestEmailValidationService_PauseHoldsTheJobAndResumeContinues(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	res := b.upload("pause", "safe1@example.test", "safe2@example.test")
	require.NoError(t, b.svc.PauseJob(b.ctx, evWS, res.JobID))
	b.run(30, 20*time.Second, nil)
	assert.Zero(t, b.probe.count())
	status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationJobPaused, status.Job.State)
	assert.Equal(t, domain.EmailValidationWaitingPaused, status.Job.WaitingReason)

	require.NoError(t, b.svc.ResumeJob(b.ctx, evWS, res.JobID))
	b.run(60, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	assert.Equal(t, 2, b.probe.count())
}

// The live feed: the last 50 validations of a running job, with their stage; the report CSV:
// email, outcome, reason, checked_at; an address that would run as a spreadsheet formula is quoted.
func TestEmailValidationService_FeedAndReport(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())

	// A job that runs for a while: 60 addresses decided by the rules, one by a probe, one waiting for the next slot.
	emails := make([]string, 0, 62)
	for i := 0; i < 60; i++ {
		emails = append(emails, fmt.Sprintf("delivered%02d@example.test", i))
	}
	emails = append(emails, "risky1@example.test", "safe2@example.test")
	running := b.upload("feed running", emails...)
	b.run(1, time.Second, nil)
	require.Equal(t, domain.EmailValidationJobRunning, b.job(running.JobID).State)

	feed, err := b.svc.Feed(b.ctx, evWS, running.JobID)
	require.NoError(t, err)
	require.Len(t, feed, 50, "the last 50 validations, not all 61")
	assert.Equal(t, domain.EmailValidationStageProbe, feed[0].Stage, "newest first: the probe's answer came last")
	assert.Equal(t, domain.EmailValidationResultRisky, feed[0].Result)
	assert.False(t, feed[0].CheckedAt.Before(*feed[49].CheckedAt))
	stages := map[string]bool{}
	for _, entry := range feed {
		stages[entry.Stage] = true
		assert.NotEmpty(t, entry.Email, "the feed carries the address (only through the authenticated API)")
	}
	assert.True(t, stages[domain.EmailValidationStageRules] && stages[domain.EmailValidationStageProbe], "both stages show")

	// A finished job's report: every row, with outcome, reason and time.
	done := b.upload("report", "delivered70@example.test", "bad1@example.test", "=cmd@example.test")
	b.run(5, 20*time.Second, func() bool { return b.job(done.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(done.JobID).State)

	var report strings.Builder
	name, err := b.svc.Report(b.ctx, evWS, done.JobID, &report)
	require.NoError(t, err)
	assert.Equal(t, "email-validation-report.csv", name)
	lines := strings.Split(strings.TrimSpace(report.String()), "\n")
	assert.Equal(t, "email,outcome,reason,checked_at,reason_code,result,suggestion,stage", lines[0])
	assert.Len(t, lines, 4)
	body := report.String()
	assert.Contains(t, body, "bad1@example.test,rejected,The domain is a disposable email service,")
	assert.Contains(t, body, "'=cmd@example.test", "a formula-looking address is quoted")
	assert.Contains(t, body, "delivered70@example.test,passed,,")

	// Once the job ends the feed is gone. The passes drive every job of the workspace, so the
	// running job may have finished on its own; either way it is no longer running.
	if b.job(running.JobID).State == domain.EmailValidationJobRunning {
		require.NoError(t, b.svc.CancelJob(b.ctx, evWS, running.JobID))
	}
	feed, err = b.svc.Feed(b.ctx, evWS, running.JobID)
	require.NoError(t, err)
	assert.Empty(t, feed)
}

// No address is ever written to a log by the pipeline, whatever happens to it.
func TestEmailValidationPipeline_LogsHoldNoAddress(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	emails := []string{"safe1@example.test", "risky1@example.test", "invalid1@example.test", "unknown1@example.test", "forbidden1@example.test", "delivered1@example.test", "bad1@example.test"}
	res := b.upload("logs", emails...)
	b.check("logs check", "safe2@example.test")
	b.importer.err = nil
	b.run(120, 40*time.Second, nil)
	_, _ = b.svc.Status(b.ctx, evWS)
	_, _ = b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{WorkspaceID: evWS, IntegrationID: "ev1"})
	_ = res

	logs := b.log.text()
	require.NotEmpty(t, logs)
	for _, e := range append(emails, "safe2@example.test", domain.EmailValidationTestAddress) {
		assert.NotContains(t, logs, e)
	}
	assert.NotContains(t, logs, "@example.test")
	assert.NotContains(t, logs, "qa-secret-value")
	evNoAddressInTheTexts(b)
}

// evNoAddressInTheTexts: no error and no reason the pipeline stored quotes an address.
func evNoAddressInTheTexts(b *evBed) {
	b.t.Helper()
	var quoted int
	require.NoError(b.t, b.db.QueryRow(`SELECT COUNT(*) FROM email_validation_rows WHERE last_error LIKE '%@%' OR reason LIKE '%@%' OR detail LIKE '%@%'`).Scan(&quoted))
	assert.Zero(b.t, quoted, "rows whose last_error, reason or detail quotes an address")
	require.NoError(b.t, b.db.QueryRow(`SELECT COUNT(*) FROM email_validation_state WHERE last_error LIKE '%@%' OR blocked_reason LIKE '%@%'`).Scan(&quoted))
	assert.Zero(b.t, quoted, "the gate's last error")
}

// evListedLater is a clean probe IP that zen.spamhaus.org begins to list when listed is set.
type evListedLater struct{ listed atomic.Bool }

func (r *evListedLater) LookupHost(ctx context.Context, host string) ([]string, error) {
	if r.listed.Load() && strings.HasSuffix(host, ".zen.spamhaus.org") && !strings.HasPrefix(host, "2.0.0.127.") {
		return []string{"127.0.0.4"}, nil
	}
	return (&evDNSBL{}).LookupHost(ctx, host)
}

// The insert failing leaves rows approved, to be tried again; a row the import refuses is rejected
// with the import's reason and its pass is taken back.
func TestEmailValidationWorker_InsertFailuresRetryOrReject(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	res := b.upload("insert", "delivered1@example.test", "delivered2@example.test")
	b.importer.err = fmt.Errorf("subscribing to the lists failed")
	b.run(3, time.Second, nil)
	job := b.job(res.JobID)
	assert.Equal(t, 2, job.Approved, "not inserted: still approved")
	assert.Equal(t, domain.EmailValidationJobRunning, job.State)

	b.importer.err = nil
	b.importer.failures["delivered2@example.test"] = "the contact could not be written"
	b.run(3, time.Second, nil)
	job = b.job(res.JobID)
	assert.Equal(t, domain.EmailValidationJobFinished, job.State)
	assert.Equal(t, 1, job.Counts().Passed)
	assert.Equal(t, 1, job.Rejected)
	assert.Equal(t, map[string]int{domain.EmailValidationReasonNotImported: 1}, job.RejectReasons)
	recount, err := b.repo.RecountJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, job.Skipped, recount.Skipped)
}

// The 30-day totals: what passed (safe, risky, skipped) and what was rejected, by reason.
func TestEmailValidationService_Totals(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	res := b.upload("totals", "safeproven@gmail.com", "risky1@example.test", "acceptsall@example.test", "invalid1@example.test", "delivered1@example.test", "bad1@example.test")
	b.run(200, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	totals, err := b.svc.Totals(b.ctx, evWS, 30)
	require.NoError(t, err)
	assert.Equal(t, 4, totals.Passed)
	assert.Equal(t, 1, totals.PassedSafe)
	assert.Equal(t, 2, totals.PassedRisky)
	assert.Equal(t, 1, totals.SkippedDelivered)
	assert.Equal(t, 2, totals.Rejected)
	assert.Equal(t, map[string]int{"invalid": 1, "disposable": 1}, totals.RejectsByReason)
	require.Len(t, totals.ByDay, 1)
	// A safe answer at a server that accepts every address counts as risky, never as safe.
	assert.Equal(t, domain.EmailValidationResultRisky, b.rowState(res.JobID, "acceptsall@example.test").Result)
	assert.Equal(t, domain.EmailValidationReasonAcceptsAll, b.rowState(res.JobID, "acceptsall@example.test").ReasonCode)
}

// The status block: reachable through the integration (kept five minutes), the probe IP on the
// block lists with a canary, the day's probes against the capacity.
func TestEmailValidationService_Status(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.svc.SetDNSBLResolver(evResolver{
		"2.0.0.127.zen.spamhaus.org":       {"127.0.0.2"},
		"238.64.7.187.zen.spamhaus.org":    {"127.0.0.2"},
		"2.0.0.127.b.barracudacentral.org": {"127.0.0.2"},
	})
	status, err := b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	assert.True(t, status.Configured)
	assert.True(t, status.On)
	require.NotNil(t, status.Reachable)
	assert.True(t, *status.Reachable)
	assert.Equal(t, "0.11.11", status.ReacherVersion)
	assert.Equal(t, service.DefaultProbeIP, status.ProbeIP)
	assert.Equal(t, 5760, status.DailyCapacity)
	assert.Equal(t, 4, status.PacePerMinute)
	require.Len(t, status.DNSBL, 2)
	assert.True(t, *status.DNSBL[0].Listed, "the probe IP is on zen.spamhaus.org here")
	assert.False(t, status.DNSBL[0].CantTell)
	// Barracuda has its canary but no entry for the IP: not listed.
	require.NotNil(t, status.DNSBL[1].Listed)
	assert.False(t, *status.DNSBL[1].Listed)

	// Cached: a second read inside five minutes asks nobody.
	before := atomic.LoadInt32(&b.probe.pings)
	_, err = b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	assert.Equal(t, before, atomic.LoadInt32(&b.probe.pings))
	b.clock.Advance(6 * time.Minute)
	_, err = b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	assert.Equal(t, before+1, atomic.LoadInt32(&b.probe.pings))
}

// The status's pace and the day's capacity answer mail_lane_per_minute, bounded by the daily cap;
// the older pace_per_minute changes neither of them. With nothing set every number stays what it
// was (4 a minute, 5,760 a day).
func TestEmailValidationService_StatusAnswersTheMailLaneNotTheOlderPace(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	status := func(t *testing.T) *domain.EmailValidationStatus {
		t.Helper()
		status, err := b.svc.Status(b.ctx, evWS)
		require.NoError(t, err)
		return status
	}
	s := status(t)
	assert.Equal(t, 4, s.PacePerMinute)
	assert.Equal(t, 4*24*60, s.DailyCapacity)

	b.ws.Integrations[0].EmailValidationSettings.PacePerMinute = 10
	b.ws.Integrations[0].EmailValidationSettings.MailLanePerMinute = 2
	s = status(t)
	assert.Equal(t, 2, s.PacePerMinute, "the checks a minute in all are the mail lane's, not the older pace_per_minute's")
	assert.Equal(t, 2*24*60, s.DailyCapacity, "a stored pace_per_minute of 10 changes neither field")

	// The cap is measured against the lane's day (2,880), not the older pace's (1,440 at a pace of 1).
	b.ws.Integrations[0].EmailValidationSettings.PacePerMinute = 1
	b.ws.Integrations[0].EmailValidationSettings.DailyCap = 2000
	s = status(t)
	assert.Equal(t, 2, s.PacePerMinute)
	assert.Equal(t, 2000, s.DailyCapacity, "a daily cap below the lane's day is the day's capacity")
}

// A resolver that cannot answer for a list (its canary does not read as listed) is "can't tell",
// never "not listed".
func TestEmailValidationService_BlocklistWithoutCanaryIsCantTell(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.svc.SetDNSBLResolver(evResolver{
		"2.0.0.127.zen.spamhaus.org": {"127.255.255.254"}, // Spamhaus refusing a public resolver
		// barracuda: no canary entry at all
	})
	status, err := b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	require.Len(t, status.DNSBL, 2)
	for _, v := range status.DNSBL {
		assert.True(t, v.CantTell, v.Zone)
		assert.Nil(t, v.Listed, v.Zone)
	}
}

type evResolver map[string][]string

func (r evResolver) LookupHost(_ context.Context, host string) ([]string, error) {
	if answers, ok := r[host]; ok {
		return answers, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

// Test connection takes a probe slot like every other probe: with the gate held it waits and then
// says the validator is busy.
func TestEmailValidationService_TestConnectionKeepsThePace(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.svc.SetTestAddress("safe1@example.test")
	b.svc.SetClock(func() time.Time { return time.Now() })

	result, err := b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{WorkspaceID: evWS, IntegrationID: "ev1"})
	require.NoError(t, err)
	assert.True(t, result.Reachable)
	assert.Equal(t, "safe", result.Status)
	gate, err := b.repo.GateState(b.ctx, evWS, time.Now().UTC().Format("2006-01-02"))
	require.NoError(t, err)
	assert.Equal(t, 1, gate.ProbesToday, "the test counts as a probe of the day")
	require.NotNil(t, gate.LastTest)
	assert.True(t, gate.LastTest.OK)
	assert.Equal(t, "safe", gate.LastTest.Status)

	// The test address is a Gmail inbox, and its group's pace is two a minute: a second test
	// right after the first still fits the window and goes through at once.
	result, err = b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{WorkspaceID: evWS, IntegrationID: "ev1"})
	require.NoError(t, err)
	assert.True(t, result.Reachable)
	// The third inside the same minute does not: it waits (at most 20 s, less than the window)
	// and then says the validator is busy, without asking anything.
	busy, err := b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{WorkspaceID: evWS, IntegrationID: "ev1"})
	require.NoError(t, err)
	assert.False(t, busy.Reachable)
	assert.Equal(t, domain.EmailValidationErrorBusy, busy.ErrorCode)
	gate, _ = b.repo.GateState(b.ctx, evWS, time.Now().UTC().Format("2006-01-02"))
	assert.Equal(t, 2, gate.ProbesToday, "the refused test asked nothing and counted nothing")
}

// A changed endpoint ADDRESS never receives the stored access secret. Test connection with a
// new host, scheme or port and a blank secret refuses before any request is made - a capture
// server sees nothing; the same address, or a new path alone, still works with the stored secret.
func TestEmailValidationService_TestConnectionChangedAddressNeedsTheSecretAgain(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.svc.SetTestAddress("safe1@example.test")

	// The would-be new endpoint: a capture server that only counts and answers.
	var otherSeen int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&otherSeen, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(evReply(t, "safe", nil))
	}))
	t.Cleanup(other.Close)

	t.Run("a changed host with a blank secret sends nothing anywhere", func(t *testing.T) {
		before := b.probe.count()
		result, err := b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{
			WorkspaceID: evWS, IntegrationID: "ev1", EndpointURL: other.URL,
		})
		require.NoError(t, err)
		assert.False(t, result.Reachable)
		assert.Equal(t, domain.EmailValidationErrorSecretRequired, result.ErrorCode)
		assert.Equal(t, domain.EmailValidationSecretRequiredMessage, result.Error)
		assert.EqualValues(t, 0, atomic.LoadInt32(&otherSeen), "the new endpoint saw no request")
		assert.Equal(t, before, b.probe.count(), "the stored endpoint saw no request either")
	})

	t.Run("the same address with a blank secret still uses the stored secret", func(t *testing.T) {
		b.clock.Advance(31 * time.Second) // past the group pace window (two a minute)
		result, err := b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{WorkspaceID: evWS, IntegrationID: "ev1"})
		require.NoError(t, err)
		assert.True(t, result.Reachable)
		require.NotEmpty(t, b.probe.headers)
		assert.Equal(t, "qa-secret-value", b.probe.headers.Get(reacher.HeaderAccessClientSecret))
		assert.Equal(t, "qa.access", b.probe.headers.Get(reacher.HeaderAccessClientID))
	})

	t.Run("a changed path alone still uses the stored secret: the server is the same", func(t *testing.T) {
		b.clock.Advance(31 * time.Second)
		result, err := b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{
			WorkspaceID: evWS, IntegrationID: "ev1", EndpointURL: b.probe.server.URL + "/probe",
		})
		require.NoError(t, err)
		assert.True(t, result.Reachable)
		assert.Equal(t, "qa-secret-value", b.probe.headers.Get(reacher.HeaderAccessClientSecret))
	})

	t.Run("a changed host with the secret typed uses the typed secret", func(t *testing.T) {
		b.clock.Advance(31 * time.Second)
		result, err := b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{
			WorkspaceID: evWS, IntegrationID: "ev1", EndpointURL: other.URL, AccessClientSecret: "a-new-secret",
		})
		require.NoError(t, err)
		assert.True(t, result.Reachable)
		assert.EqualValues(t, 1, atomic.LoadInt32(&otherSeen))
	})
}

// ---- the round-3 probe rules ----------------------------------------------------------------------

// The methods and lanes of the settings: Microsoft's consumer mailboxes asked by the browser
// (both methods named explicitly, the web lane header set, a Headless answer accepted), Yahoo
// off (never asked, added as not checked), Gmail over port 25 as ever.
func TestEmailValidationWorker_MethodsAndLanesAndNotChecked(t *testing.T) {
	settings := defaultEvSettings()
	settings.Groups = map[string]*domain.EmailValidationGroupSettings{
		domain.EmailValidationGroupMicrosoft: {Method: domain.EmailValidationMethodBrowser},
	}
	b := newEvBed(t, "UTC", settings)
	res := b.upload("lanes", "msbrowser1@hotmail.com", "yahoo1@yahoo.com", "safe1@gmail.com")
	b.run(60, 10*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v", b.job(res.JobID).Counts())

	// The browser request: both methods named, the web lane header set, the answer accepted.
	ask, ok := b.probe.ask("msbrowser1@hotmail.com")
	require.True(t, ok)
	assert.Equal(t, "Headless", ask.hotmail)
	assert.Equal(t, "Smtp", ask.yahoo, "Yahoo is named too, SMTP: it is not asked at all")
	assert.Equal(t, "web", ask.lane)
	msRow := b.rowState(res.JobID, "msbrowser1@hotmail.com")
	assert.Equal(t, domain.EmailValidationResultSafe, msRow.Result, "a safe answer proves the mailbox at Microsoft")
	assert.Equal(t, domain.EmailValidationGroupMicrosoft, msRow.ProviderGroup)

	// The port-25 request carries no lane header.
	ask, ok = b.probe.ask("safe1@gmail.com")
	require.True(t, ok)
	assert.Empty(t, ask.lane)
	assert.Equal(t, "Smtp", ask.hotmail)

	// Yahoo was never asked; its row was inserted as not checked.
	assert.Equal(t, 0, b.probe.askedFor("yahoo1@yahoo.com"))
	yahooRow := b.rowState(res.JobID, "yahoo1@yahoo.com")
	assert.Equal(t, "passed", yahooRow.State)
	assert.Equal(t, domain.EmailValidationResultNotChecked, yahooRow.Result)
	assert.Equal(t, domain.EmailValidationReasonNotChecked, yahooRow.ReasonCode)
	assert.Equal(t, "We can't check Yahoo mailboxes", yahooRow.Reason)

	// Both lanes ran: the web lane beside port 25. The snapshot only holds the rolling minute and
	// the run outlasts it (the Yahoo row waits the off grace out), so the starts are counted.
	var webStarts, port25Starts int
	require.NoError(t, b.db.QueryRow(`SELECT COUNT(*) FILTER (WHERE lane = 'web'), COUNT(*) FILTER (WHERE lane = 'port25') FROM email_validation_pace_starts`).Scan(&webStarts, &port25Starts))
	assert.Equal(t, 1, webStarts)
	assert.Equal(t, 1, port25Starts)

	// The not-checked row is part of inserted, never of passed; the report says it in words.
	counts := b.job(res.JobID).Counts()
	assert.Equal(t, 2, counts.Passed)
	assert.Equal(t, 1, counts.NotChecked)
	assert.Equal(t, 3, counts.Inserted)
	assert.Equal(t, []string{"msbrowser1@hotmail.com", "safe1@gmail.com", "yahoo1@yahoo.com"}, b.importer.emails())
	// The contact of a not-checked row is stored unchecked with the reason.
	imported, found := b.importer.find("yahoo1@yahoo.com")
	require.True(t, found)
	assert.Equal(t, domain.EmailValidationResultNotChecked, imported.row.Result)
	var report strings.Builder
	_, err := b.svc.Report(b.ctx, evWS, res.JobID, &report)
	require.NoError(t, err)
	assert.Contains(t, report.String(), `yahoo1@yahoo.com,"added, not checked"`)

	// The 30-day totals count not checked on their own.
	totals, err := b.svc.Totals(b.ctx, evWS, 30)
	require.NoError(t, err)
	assert.Equal(t, 2, totals.Passed)
	assert.Equal(t, 1, totals.NotChecked)
}

// The trust guard of an invalid answer: only when all of it holds may the address be rejected.
func TestEmailValidationWorker_AnInvalidIsOnlyActedOnWhenTheGuardHolds(t *testing.T) {
	t.Run("the share brake: a group whose last answers are mostly invalid is not trusted", func(t *testing.T) {
		// Nothing is written by hand: the worker asks the stand-in checker and writes every verdict
		// itself, and the group's window is what it wrote. Five invalid answers come back first
		// (each acted on: the window was clean when it was asked), then the sixth is in doubt.
		b := newEvBed(t, "UTC", defaultEvSettings())
		res := b.upload("brake", "invalid1@example.test", "invalid2@example.test", "invalid3@example.test", "invalid4@example.test",
			"invalid5@example.test", "invalid6@example.test", "safe1@example.test")
		b.run(30, 30*time.Second, nil)
		for _, e := range []string{"invalid1@example.test", "invalid2@example.test", "invalid3@example.test", "invalid4@example.test", "invalid5@example.test"} {
			row := b.rowState(res.JobID, e)
			assert.Equal(t, domain.EmailValidationRowRejected, row.State, "an invalid asked while the window was clean is acted on")
			assert.Equal(t, domain.EmailValidationReasonInvalid, row.ReasonCode)
		}
		row := b.rowState(res.JobID, "invalid6@example.test")
		assert.Equal(t, domain.EmailValidationRowWaiting, row.State, "the sixth waits: could not be checked")
		assert.Contains(t, row.LastError, "too many invalid answers")
		assert.Equal(t, []string{"safe1@example.test"}, b.importer.emails(), "nothing is inserted on an untrusted invalid; the one after it goes on")
	})

	t.Run("a listed probe IP stops the asking", func(t *testing.T) {
		b := newEvBed(t, "UTC", defaultEvSettings())
		b.svc.SetDNSBLResolver(evResolver{
			"2.0.0.127.zen.spamhaus.org":    {"127.0.0.2"},
			"238.64.7.187.zen.spamhaus.org": {"127.0.0.4"}, // the probe's own IP, listed
		})
		res := b.upload("listed", "invalid1@example.test", "safe1@gmail.com")
		b.run(6, 30*time.Second, nil)
		row := b.rowState(res.JobID, "invalid1@example.test")
		assert.Equal(t, domain.EmailValidationRowWaiting, row.State)
		assert.Zero(t, b.probe.count(), "a listed IP is not asked from at all: nothing new is asked while it is listed")
	})

	t.Run("an invalid that comes back while the IP got listed rejects nobody", func(t *testing.T) {
		b := newEvBed(t, "UTC", defaultEvSettings())
		dns := &evListedLater{}
		b.svc.SetDNSBLResolver(dns)
		// The list changes while the checker is asked: the answer comes from a listed IP, and what the service remembers of the list is old by then. Only
		// the service's clock moves on for that: a check that took 11 minutes of the worker's would be a stall of the checker's port 25 (R14), and what a
		// stalled check answered "invalid" is no refusal at all.
		var skew atomic.Int64
		b.svc.SetClock(func() time.Time { return b.clock.Now().Add(time.Duration(skew.Load())) })
		b.probe.kind = func(email string) string {
			if email == "invalid1@example.test" {
				dns.listed.Store(true)
				skew.Add(int64(11 * time.Minute))
			}
			return ""
		}
		res := b.upload("listed meanwhile", "invalid1@example.test")
		b.run(3, 30*time.Second, nil)
		require.Equal(t, 1, b.probe.askedFor("invalid1@example.test"))
		row := b.rowState(res.JobID, "invalid1@example.test")
		assert.Equal(t, domain.EmailValidationRowWaiting, row.State)
		assert.Contains(t, row.LastError, "listed on zen.spamhaus.org")
		evNoAddressInTheTexts(b)
	})

	t.Run("a control inbox that does not answer safe holds the invalid back", func(t *testing.T) {
		settings := defaultEvSettings()
		settings.ControlAddress = "invalid1@example.test" // the control inbox answers invalid here
		b := newEvBed(t, "UTC", settings)
		res := b.upload("canary", "invalid1@example.test")
		b.run(6, 30*time.Second, nil)
		row := b.rowState(res.JobID, "invalid1@example.test")
		assert.Equal(t, domain.EmailValidationRowWaiting, row.State)
		assert.Contains(t, row.LastError, "control inbox")
		evNoAddressInTheTexts(b)
	})

	t.Run("a safe control answer proves the checker for 15 minutes, not longer", func(t *testing.T) {
		b := newEvBed(t, "UTC", defaultEvSettings())
		const control = "emilyypondd@gmail.com"
		res := b.upload("fresh", "invalid1@example.test")
		b.run(20, 30*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationRowRejected, b.rowState(res.JobID, "invalid1@example.test").State)
		require.Equal(t, 1, b.probe.askedFor(control))

		// Sixteen minutes later the control inbox does not answer safe any more.
		b.clock.Advance(16 * time.Minute)
		b.probe.mu.Lock()
		b.probe.kind = func(email string) string {
			if email == control {
				return "invalid1"
			}
			return ""
		}
		b.probe.mu.Unlock()
		res = b.upload("stale", "invalid2@example.test")
		b.run(6, 30*time.Second, nil)
		assert.Equal(t, 2, b.probe.askedFor(control), "asked again: the answer of 16 minutes ago proves nothing")
		row := b.rowState(res.JobID, "invalid2@example.test")
		assert.Equal(t, domain.EmailValidationRowWaiting, row.State, "an invalid of an unproven checker rejects nobody")
		assert.Contains(t, row.LastError, "control inbox")
	})

	t.Run("a Skipped invalid is never a reject when our own DNS said the domain takes mail", func(t *testing.T) {
		b := newEvBed(t, "UTC", defaultEvSettings())
		res := b.upload("skipped", "invalidskipped@example.test")
		b.run(10, 30*time.Second, nil)
		row := b.rowState(res.JobID, "invalidskipped@example.test")
		assert.NotEqual(t, domain.EmailValidationRowRejected, row.State, "no mailbox was asked: not a verdict")
		assert.Contains(t, row.LastError+row.Reason, "asked no mailbox")
	})
}

// A 429 is the checker's own gate being full: the SAME address is asked again after the wait it
// names, never a verdict, never a failure, never a use of the retry.
func TestEmailValidationWorker_RateLimitedWaitsAndAsksAgain(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	res := b.upload("rate", "rate1@example.test")
	b.run(10, 30*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State)
	row := b.rowState(res.JobID, "rate1@example.test")
	assert.Equal(t, domain.EmailValidationRowPassed, row.State)
	assert.Equal(t, 3, b.probe.askedFor("rate1@example.test"), "asked again twice, then answered")
	assert.Equal(t, 1, row.Attempts, "the rate-limited tries did not use up the retry")
}

// An answer by a method that was not chosen is a fault that stops the worker until a person's
// Test connection succeeds; the rows wait and the status says why.
func TestEmailValidationWorker_AnUnexpectedMethodStopsTheWorker(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	res := b.upload("trap", "trap1@example.test", "safe1@gmail.com")
	b.run(6, 30*time.Second, nil)

	row := b.rowState(res.JobID, "trap1@example.test")
	assert.Equal(t, domain.EmailValidationRowWaiting, row.State, "nothing from the answer is a verdict")
	assert.Equal(t, 0, b.probe.askedFor("safe1@gmail.com"), "the worker stopped: the later row was not asked")
	gate, err := b.repo.GateState(b.ctx, evWS, "2026-12-12")
	require.NoError(t, err)
	assert.NotEmpty(t, gate.BlockedReason)
	status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, gate.BlockedReason, status.Validator.Blocked)

	// A person's successful Test connection clears it and the rows go on.
	require.NoError(t, b.repo.RecordTest(b.ctx, evWS, domain.EmailValidationLastTest{At: b.clock.Now(), OK: true, Status: "safe"}))
	b.run(30, 30*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State)
	assert.Equal(t, 1, b.probe.askedFor("safe1@gmail.com"))
}

// An unknown of a group the checker can judge follows the group's policy after its one retry:
// rejected at Gmail, added as not checked where the policy says so.
func TestEmailValidationWorker_UnknownPolicies(t *testing.T) {
	settings := defaultEvSettings()
	settings.Groups = map[string]*domain.EmailValidationGroupSettings{
		domain.EmailValidationGroupOther: {UnknownPolicy: domain.EmailValidationUnknownNotChecked},
	}
	b := newEvBed(t, "UTC", settings)
	res := b.upload("unknowns", "unknown1@gmail.com", "unknown1@example.test")
	b.run(400, 30*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State)

	gmailRow := b.rowState(res.JobID, "unknown1@gmail.com")
	assert.Equal(t, domain.EmailValidationRowRejected, gmailRow.State)
	assert.Equal(t, domain.EmailValidationReasonUnknown, gmailRow.ReasonCode)
	assert.Equal(t, 2, gmailRow.Attempts)

	otherRow := b.rowState(res.JobID, "unknown1@example.test")
	assert.Equal(t, domain.EmailValidationRowPassed, otherRow.State)
	assert.Equal(t, domain.EmailValidationResultNotChecked, otherRow.Result)
	assert.Equal(t, 2, otherRow.Attempts, "one retry first, then added as not checked")
	counts := b.job(res.JobID).Counts()
	assert.Equal(t, 1, counts.Rejected)
	assert.Equal(t, 1, counts.NotChecked)
}
