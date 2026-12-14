// Package reacher is the client of a Reacher mailbox probe (reacherhq/backend), reached through
// an email validation integration: an endpoint URL and, behind Cloudflare Access, a service
// token. One call asks the probe whether a mailbox exists and says what it found.
//
// A transport failure, a refused token or a 5xx is never an answer about the address: Check
// returns an error for each, and the caller leaves the address unchecked. The package never
// logs and never puts an address or a credential into an error.
package reacher

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Outcome is what the probe concluded about a mailbox: Reacher's is_reachable.
type Outcome string

const (
	// OutcomeSafe: the mailbox exists and mail to it is expected to arrive.
	OutcomeSafe Outcome = "safe"
	// OutcomeRisky: the mailbox may exist, but mail to it may bounce or be unwanted (catch-all
	// domain, full inbox, role account, disposable).
	OutcomeRisky Outcome = "risky"
	// OutcomeInvalid: the mailbox does not exist, or the domain cannot receive mail.
	OutcomeInvalid Outcome = "invalid"
	// OutcomeUnknown: the probe could not tell (greylisting, a timeout at the mail server, a
	// refusal to answer). Worth asking once more later, not an answer.
	OutcomeUnknown Outcome = "unknown"
)

// Sub-reasons Reacher gives next to its outcome. They are kept next to the outcome: a risky
// address says why it is risky, an invalid one says whether the domain or the mailbox is the
// problem.
const (
	SubCatchAll       = "catch_all"
	SubFullInbox      = "full_inbox"
	SubDisabled       = "disabled"
	SubNoMX           = "no_mx"
	SubRole           = "role"
	SubDisposable     = "disposable"
	SubCannotConnect  = "cannot_connect"
	SubSMTPError      = "smtp_error"
	SubSyntax         = "syntax"
	subOrderSeparator = ","
)

// Result is one probe answer.
type Result struct {
	Outcome Outcome
	// SubReasons are the codes above that apply, in a fixed order.
	SubReasons []string
	// SMTPAttempted is whether the probe opened a connection to the recipient's mail server.
	// False when it decided from DNS and syntax alone.
	SMTPAttempted bool
	// Suggestion is the corrected address the probe offered for a mistyped domain, or "".
	Suggestion string
	// ReacherVersion is the probe's own version, for the operator.
	ReacherVersion string
	// VerifMethod is the method the probe says it used ("Smtp", "Headless", "Skipped" or empty).
	VerifMethod string
	// ErrorText is what the mail server said in the error of the SMTP exchange (smtp.error.message) when it
	// said one, "" otherwise: Microsoft's temporary errors come with their text. It is the server's own words:
	// callers read it, and must never log it or store it next to an address.
	ErrorText string
	// Deliverable is smtp.is_deliverable: the mail server said it takes the address. Reacher looks at the catch-all, the
	// role name, the disposable domain and the full inbox BEFORE it looks at this, so "risky" with Deliverable false and
	// neither catch-all nor full inbox is a mail server that refused the address (a role name), not one that accepts it.
	Deliverable bool
	// ProberTrouble says the PROBE could not judge the mailbox: its own browser crashed
	// (ProberTroubleHeadless) or it could not reach the mailbox's server (ProberTroubleNoConnect).
	// Such an answer is never a verdict in any group.
	ProberTrouble string
}

// The probe's own troubles, Result.ProberTrouble.
const (
	ProberTroubleHeadless  = "headless"
	ProberTroubleNoConnect = "no_connect"
)

// Skipped reports whether the probe asked no mailbox at all (verif_method "Skipped": the domain
// has no mail server, or the address cannot be parsed). The answer is never a verdict about the
// mailbox; whether it may be a reject is the caller's to decide, from its own DNS facts.
func (r Result) Skipped() bool { return strings.EqualFold(r.VerifMethod, "Skipped") }

// outcomeOf reads Reacher's is_reachable word.
func outcomeOf(reachable string) Outcome {
	switch Outcome(strings.ToLower(reachable)) {
	case OutcomeSafe:
		return OutcomeSafe
	case OutcomeRisky:
		return OutcomeRisky
	case OutcomeInvalid:
		return OutcomeInvalid
	default:
		return OutcomeUnknown
	}
}

// Detail is the sub-reasons as one comma-separated string, the form stored next to a row.
func (r Result) Detail() string { return strings.Join(r.SubReasons, subOrderSeparator) }

// Pass reports whether the address may be imported: safe or risky.
func (r Result) Pass() bool { return r.Outcome == OutcomeSafe || r.Outcome == OutcomeRisky }

// Errors a call can end in. None carries an address or a credential.
var (
	// ErrAccessRejected: the endpoint answered 401 or 403, or redirected to a login page. The
	// Cloudflare Access service token is missing, wrong or expired.
	ErrAccessRejected = errors.New("access token rejected")
	// ErrUnexpectedMethod: the probe said it verified the mailbox by a method the request did
	// not choose for that address (Reacher's default for consumer Microsoft and Yahoo is a
	// headless browser that types the address into the provider's password-reset page). The
	// answer is thrown away, nothing in it is a verdict, and the caller must stop asking until
	// a person has looked (a successful Test connection).
	ErrUnexpectedMethod = errors.New("the probe used a verification method that was not chosen")
	// ErrBadEndpoint: the configured endpoint is not a usable http(s) URL.
	ErrBadEndpoint = errors.New("the endpoint URL is not valid")
	// ErrTimedOut: this address's check did not answer in time (the call's own deadline, or
	// Cloudflare cutting it with 524/504). Not a verdict, and not proof the endpoint is down.
	ErrTimedOut = errors.New("the probe did not answer in time")
	// ErrGatewayTimedOut is an ErrTimedOut that a proxy in front of the checker made by answering 504: the proxy could not reach the checker. It is
	// no "no answer at all" of the checker's port 25 (a stall, R14) but a checker that can not be reached; errors.Is(err, ErrTimedOut) holds for it as
	// before, and errors.Is(err, ErrGatewayTimedOut) tells it apart from a 524 and from the call's own deadline.
	ErrGatewayTimedOut = fmt.Errorf("%w: a proxy answered 504", ErrTimedOut)
)

// StatusError is a response that is not an answer: a 5xx, a 429, or any other status.
type StatusError struct {
	Code int
	// RetryAfter is a 429's own word for how long to wait: the checker's own gate is full, the
	// SAME address is asked again after this long (30 s when it says nothing).
	RetryAfter time.Duration
}

func (e *StatusError) Error() string { return fmt.Sprintf("the probe answered HTTP %d", e.Code) }

// RateLimited reports the checker's own gate is full (HTTP 429): never a verdict, never a
// failure, never a use of the retry - the same address is asked again after a wait.
func (e *StatusError) RateLimited() bool { return e.Code == http.StatusTooManyRequests }

// Header names the Cloudflare Access service token travels in.
const (
	HeaderAccessClientID     = "CF-Access-Client-Id"
	HeaderAccessClientSecret = "CF-Access-Client-Secret"
)

// DefaultTimeout bounds one probe call: a probe waits on the recipient's mail server.
const DefaultTimeout = 90 * time.Second

// pingTimeout bounds the reachability call, which touches no mail server.
const pingTimeout = 15 * time.Second

// maxBody bounds what is read from an answer.
const maxBody = 1 << 20

// Client calls one Reacher endpoint.
type Client struct {
	// BaseURL is the endpoint without a trailing slash, e.g. https://validator-api.example.
	BaseURL string
	// AccessClientID and AccessClientSecret are the Cloudflare Access service token. Both are
	// sent on every call when either is set; a bare local probe leaves them empty.
	AccessClientID     string
	AccessClientSecret string
	// HTTP is the transport; nil means a default client. Redirects are never followed.
	HTTP *http.Client
	// Timeout bounds one Check; zero means DefaultTimeout.
	Timeout time.Duration
}

func (c *Client) client() *http.Client {
	base := c.HTTP
	if base == nil {
		base = &http.Client{}
	}
	// A copy that refuses redirects: Cloudflare Access answers a missing token with a redirect
	// to its login page, and following it would turn a refusal into a 200 HTML page.
	copied := *base
	copied.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &copied
}

func (c *Client) endpoint(path string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(c.BaseURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", ErrBadEndpoint
	}
	return strings.TrimRight(parsed.String(), "/") + path, nil
}

func (c *Client) do(ctx context.Context, method, path string, body []byte, timeout time.Duration, extraHeaders map[string]string) (int, []byte, error) {
	target, err := c.endpoint(path)
	if err != nil {
		return 0, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return 0, nil, ErrBadEndpoint
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if c.AccessClientID != "" || c.AccessClientSecret != "" {
		req.Header.Set(HeaderAccessClientID, c.AccessClientID)
		req.Header.Set(HeaderAccessClientSecret, c.AccessClientSecret)
	}
	for name, value := range extraHeaders {
		req.Header.Set(name, value)
	}

	resp, err := c.client().Do(req)
	if err != nil {
		// url.Error carries the URL (no credential: the token is a header) and the cause; the
		// address is in the body and never in either.
		// G5: no TCP connection to the checker (a dial that timed out) is a checker that can not be reached, never "no answer at all" of a check: the probe
		// was not asked, so there is no stall of its port 25 to speak of.
		if !notConnected(err) && (errors.Is(err, context.DeadlineExceeded) || isTimeout(err)) {
			return 0, nil, ErrTimedOut
		}
		return 0, nil, fmt.Errorf("the probe could not be reached: %w", sanitize(err))
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("the probe's answer could not be read: %w", sanitize(err))
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return resp.StatusCode, nil, ErrAccessRejected
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return resp.StatusCode, nil, ErrAccessRejected
	case resp.StatusCode == http.StatusGatewayTimeout:
		// A proxy (504) could not reach the checker, or cut the request while the probe waited on the mail server: a timeout of this address's
		// check, not an endpoint that is down; and, for the stalls of a server's port 25, not a check that got no answer at all.
		return resp.StatusCode, nil, ErrGatewayTimedOut
	case resp.StatusCode == 524:
		// Cloudflare (524) cut the request while the probe waited on the mail server: a timeout of this address's check, not an endpoint that is down.
		return resp.StatusCode, nil, ErrTimedOut
	case resp.StatusCode != http.StatusOK:
		return resp.StatusCode, nil, &StatusError{Code: resp.StatusCode, RetryAfter: retryAfter(resp)}
	}
	return resp.StatusCode, data, nil
}

// notConnected says the call never got a connection to the checker: the dial failed, whatever it failed with, a timeout included. Nothing was sent, so
// nothing waited on a mail server.
func notConnected(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

// isTimeout reports a transport error that is a timeout at heart (net.Error with Timeout).
func isTimeout(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// retryAfter reads a 429's Retry-After header as seconds; zero when it is absent or not seconds.
func retryAfter(resp *http.Response) time.Duration {
	if raw := strings.TrimSpace(resp.Header.Get("Retry-After")); raw != "" {
		if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
			return time.Duration(secs) * time.Second
		}
	}
	return 0
}

// sanitize drops the URL a url.Error carries, keeping the cause.
func sanitize(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

// Ping is the cheap reachability call: it asks the probe for its version and touches no mail
// server. It returns the version.
func (c *Client) Ping(ctx context.Context) (string, error) {
	_, data, err := c.do(ctx, http.MethodGet, "/version", nil, pingTimeout, nil)
	if err != nil {
		return "", err
	}
	var payload struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return "", errors.New("the endpoint did not answer like a Reacher probe")
	}
	return payload.Version, nil
}

// The verification methods a request can name for the two provider families Reacher would
// otherwise pick for itself: an SMTP conversation that stops before any message ("Smtp"), or a
// headless browser that opens the provider's password-reset page and enters the address there
// ("Headless" - on Yahoo this may send the person a reset code). The method is a setting of the
// integration per provider group; whatever it is, BOTH fields are always named, so the probe's
// own default (a browser for consumer Microsoft and Yahoo) can never silently apply. A group
// that is not asked at all (method off) still names "Smtp": such an address is never sent.
const (
	MethodSmtp     = "Smtp"
	MethodHeadless = "Headless"
	// HeaderProbeLane names the lane a check runs in: the web lane (Microsoft's browser checks)
	// is served beside the port-25 lane, and the checker tells them apart by this header. No
	// header means the default (port-25) lane.
	HeaderProbeLane = "X-Probe-Lane"
	// HeaderCheckKind says that a check is one of our own control questions and what it should answer:
	// CheckKindKnownGood (an address that exists) or CheckKindMadeUp (an invented one). It is sent only for
	// our own controls, never for a person's address. A router in front of several checkers asks every one
	// of them for a control and gives the worst answer back.
	HeaderCheckKind    = "X-Check-Kind"
	CheckKindKnownGood = "known-good"
	CheckKindMadeUp    = "made-up"
)

// SMTPMethods is the plain port-25 request: both families by SMTP.
func SMTPMethods() CheckMethods { return CheckMethods{HotmailB2C: MethodSmtp, Yahoo: MethodSmtp} }

// BrowserMethodsForMicrosoft is the one browser request there is: consumer Microsoft by the
// headless browser, Yahoo (not asked, but named for certainty) by SMTP.
func BrowserMethodsForMicrosoft() CheckMethods {
	return CheckMethods{HotmailB2C: MethodHeadless, Yahoo: MethodSmtp}
}

// yahooName matches the domain names of the Yahoo family (the same names as the yahoo group of the
// verified upload's provider groups: yahoo, yahoo7, ymail, rocketmail, aol, aim and their country
// endings).
var yahooName = regexp.MustCompile(`^(yahoo|yahoo7|ymail|rocketmail|aol|aim)\.[a-z]{2,3}(\.[a-z]{2})?$`)

// YahooFamily reports whether the address's domain name is Yahoo's family, whose verification
// method is the request's Yahoo one; every other address is judged by the Hotmail/Microsoft one.
func YahooFamily(email string) bool {
	at := strings.LastIndex(email, "@")
	return at >= 0 && yahooName.MatchString(strings.ToLower(strings.TrimSpace(email[at+1:])))
}

// CheckMethods are the two verification methods one request names.
type CheckMethods struct {
	HotmailB2C string
	Yahoo      string
}

// Browser reports whether the request chooses the browser for either family: such a check runs
// in the web lane and carries its header.
func (m CheckMethods) Browser() bool {
	return strings.EqualFold(m.HotmailB2C, MethodHeadless) || strings.EqualFold(m.Yahoo, MethodHeadless)
}

// checkRequest is the whole body of a probe.
type checkRequest struct {
	ToEmail               string `json:"to_email"`
	HotmailB2CVerifMethod string `json:"hotmailb2c_verif_method"`
	YahooVerifMethod      string `json:"yahoo_verif_method"`
}

func newCheckRequest(email string, methods CheckMethods) checkRequest {
	hotmail, yahoo := methods.HotmailB2C, methods.Yahoo
	if hotmail == "" {
		hotmail = MethodSmtp
	}
	if yahoo == "" {
		yahoo = MethodSmtp
	}
	return checkRequest{ToEmail: email, HotmailB2CVerifMethod: hotmail, YahooVerifMethod: yahoo}
}

// Check asks the probe about one address, naming both verification methods for the call; the
// answer is judged against the method the request chose for this address. A browser check runs
// in the web lane and carries its header. An error is not an answer about the address.
func (c *Client) Check(ctx context.Context, email string, methods CheckMethods) (Result, error) {
	return c.CheckAs(ctx, email, methods, "")
}

// CheckAs is Check for one of our own control questions: kind is CheckKindKnownGood or CheckKindMadeUp and goes out
// as the header X-Check-Kind. An empty kind sends no header, which is what a person's check does.
func (c *Client) CheckAs(ctx context.Context, email string, methods CheckMethods, kind string) (Result, error) {
	request := newCheckRequest(email, methods)
	body, err := json.Marshal(request)
	if err != nil {
		return Result{}, err
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	var headers map[string]string
	// The answer is judged against the method the request chose for THIS address's own provider
	// family: the Yahoo family by the Yahoo method, everyone else by the Hotmail/Microsoft one.
	chosen := MethodSmtp
	family := methods.HotmailB2C
	if YahooFamily(email) {
		family = methods.Yahoo
	}
	if strings.EqualFold(family, MethodHeadless) {
		chosen = MethodHeadless
	}
	if methods.Browser() {
		headers = map[string]string{HeaderProbeLane: "web"}
	}
	if kind != "" {
		if headers == nil {
			headers = map[string]string{}
		}
		headers[HeaderCheckKind] = kind
	}
	_, data, err := c.do(ctx, http.MethodPost, "/v0/check_email", body, timeout, headers)
	if err != nil {
		return Result{}, err
	}
	return ParseResult(data, chosen)
}

// answer is the part of Reacher's reply the mapping reads. Every field the reply may leave out is
// a pointer or an optional raw value, so a reply of another shape fails to map instead of mapping
// to a default.
type answer struct {
	IsReachable *string `json:"is_reachable"`
	Misc        struct {
		IsDisposable bool `json:"is_disposable"`
		IsRole       bool `json:"is_role_account"`
	} `json:"misc"`
	MX struct {
		AcceptsMail bool `json:"accepts_mail"`
	} `json:"mx"`
	SMTP   json.RawMessage `json:"smtp"`
	Syntax struct {
		IsValid    *bool   `json:"is_valid_syntax"`
		Suggestion *string `json:"suggestion"`
	} `json:"syntax"`
	Debug struct {
		Version string `json:"reacher_version"`
		SMTP    struct {
			Method struct {
				Type string `json:"type"`
			} `json:"verif_method"`
			Error struct {
				Type string `json:"type"`
			} `json:"error"`
		} `json:"smtp"`
	} `json:"debug"`
}

type smtpBlock struct {
	CanConnect    bool            `json:"can_connect_smtp"`
	HasFullInbox  bool            `json:"has_full_inbox"`
	IsCatchAll    bool            `json:"is_catch_all"`
	IsDeliverable bool            `json:"is_deliverable"`
	IsDisabled    bool            `json:"is_disabled"`
	Error         json.RawMessage `json:"error"`
}

// errorTextOf is the message of an smtp.error: {"type": "...", "message": "..."} as Reacher gives it, or the
// text itself when the reply holds one; "" when there is none.
func errorTextOf(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var object struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &object) == nil && object.Message != "" {
		return strings.TrimSpace(object.Message)
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return strings.TrimSpace(text)
	}
	return ""
}

// ParseResult maps Reacher's JSON reply to a Result, told which verification method the request
// chose for this address ("Smtp" or "Headless"): an answer that says it used a method that was
// not chosen is ErrUnexpectedMethod - never a verdict, and a fault the caller must stop for.
// "Skipped" (the domain has no mail server, or the address cannot be parsed, so no mailbox was
// asked) is never that fault: the answer carries no verdict about a mailbox either way, and the
// caller decides it. Exported so the mapping can be tested against recorded replies.
func ParseResult(data []byte, chosenMethod string) (Result, error) {
	var a answer
	if err := json.Unmarshal(data, &a); err != nil {
		return Result{}, errors.New("the probe's answer was not understood")
	}
	if a.IsReachable == nil {
		return Result{}, errors.New("the probe's answer had no verdict")
	}

	// First of all, before any other reading of the reply: a probe that answered by a method the
	// request did not choose must not be asked again until a person has looked.
	if method := a.Debug.SMTP.Method.Type; method != "" && !strings.EqualFold(method, "Skipped") &&
		!strings.EqualFold(method, chosenMethod) {
		return Result{}, ErrUnexpectedMethod
	}

	var smtp smtpBlock
	if len(a.SMTP) > 0 {
		// A reply that reports a failed exchange has {"error": ...} here instead of the fields.
		_ = json.Unmarshal(a.SMTP, &smtp)
	}

	result := Result{
		ReacherVersion: a.Debug.Version,
		VerifMethod:    a.Debug.SMTP.Method.Type,
		SMTPAttempted:  a.Debug.SMTP.Method.Type != "" && !strings.EqualFold(a.Debug.SMTP.Method.Type, "Skipped"),
		Outcome:        outcomeOf(*a.IsReachable),
		Deliverable:    smtp.IsDeliverable,
	}
	// The probe's own trouble, which says nothing about the mailbox: its headless browser
	// crashed (smtp.error.type HeadlessError), or it could not connect to or resolve the
	// mailbox's server (an unknown with an smtp error or can_connect_smtp false). Such an
	// answer is never a verdict in any group and never uses up the retry.
	switch {
	case a.Debug.SMTP.Error.Type == "HeadlessError":
		result.ProberTrouble = ProberTroubleHeadless
	case result.Outcome == OutcomeUnknown && (len(smtp.Error) > 0 && string(smtp.Error) != "null" || !smtp.CanConnect):
		result.ProberTrouble = ProberTroubleNoConnect
	}
	if a.Syntax.Suggestion != nil {
		result.Suggestion = strings.TrimSpace(*a.Syntax.Suggestion)
	}

	// The sub-reasons, in a fixed order so the stored string is stable.
	if a.Syntax.IsValid != nil && !*a.Syntax.IsValid {
		result.SubReasons = append(result.SubReasons, SubSyntax)
	}
	if !a.MX.AcceptsMail {
		result.SubReasons = append(result.SubReasons, SubNoMX)
	}
	if a.Misc.IsDisposable {
		result.SubReasons = append(result.SubReasons, SubDisposable)
	}
	if a.Misc.IsRole {
		result.SubReasons = append(result.SubReasons, SubRole)
	}
	if smtp.IsCatchAll {
		result.SubReasons = append(result.SubReasons, SubCatchAll)
	}
	if smtp.HasFullInbox {
		result.SubReasons = append(result.SubReasons, SubFullInbox)
	}
	if smtp.IsDisabled {
		result.SubReasons = append(result.SubReasons, SubDisabled)
	}
	result.ErrorText = errorTextOf(smtp.Error)
	if len(smtp.Error) > 0 && string(smtp.Error) != "null" {
		result.SubReasons = append(result.SubReasons, SubSMTPError)
	} else if a.MX.AcceptsMail && result.SMTPAttempted && !smtp.CanConnect {
		result.SubReasons = append(result.SubReasons, SubCannotConnect)
	}
	return result, nil
}
