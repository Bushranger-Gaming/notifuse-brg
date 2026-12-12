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
	"net/http"
	"net/url"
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
	// ErrBrowserMethod: the probe said it used a browser (or a provider's web API) on the address
	// although every request forbids it. The answer is thrown away and the caller must stop asking.
	ErrBrowserMethod = errors.New("the probe used a browser method that is not allowed")
	// ErrBadEndpoint: the configured endpoint is not a usable http(s) URL.
	ErrBadEndpoint = errors.New("the endpoint URL is not valid")
)

// StatusError is a response that is not an answer: a 5xx, a 429, or any other status.
type StatusError struct{ Code int }

func (e *StatusError) Error() string { return fmt.Sprintf("the probe answered HTTP %d", e.Code) }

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

func (c *Client) do(ctx context.Context, method, path string, body []byte, timeout time.Duration) (int, []byte, error) {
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

	resp, err := c.client().Do(req)
	if err != nil {
		// url.Error carries the URL (no credential: the token is a header) and the cause; the
		// address is in the body and never in either.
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
	case resp.StatusCode != http.StatusOK:
		return resp.StatusCode, nil, &StatusError{Code: resp.StatusCode}
	}
	return resp.StatusCode, data, nil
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
	_, data, err := c.do(ctx, http.MethodGet, "/version", nil, pingTimeout)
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

// verifMethodSMTP is the only way this client lets the probe verify a mailbox: an SMTP
// conversation that stops before any message.
const verifMethodSMTP = "Smtp"

// checkRequest is the whole body of a probe. Both methods are always "Smtp", and there is no
// setting for them on purpose: left out, Reacher checks mailboxes hosted by consumer Microsoft
// and by Yahoo with a browser that types the address into the provider's password-reset page,
// which on Yahoo can send the person a reset code. Reacher chooses by the domain's MX, so this
// covers every domain those two host, not only their own names.
type checkRequest struct {
	ToEmail               string `json:"to_email"`
	HotmailB2CVerifMethod string `json:"hotmailb2c_verif_method"`
	YahooVerifMethod      string `json:"yahoo_verif_method"`
}

func newCheckRequest(email string) checkRequest {
	return checkRequest{ToEmail: email, HotmailB2CVerifMethod: verifMethodSMTP, YahooVerifMethod: verifMethodSMTP}
}

// Check asks the probe about one address. An error is not an answer about the address.
func (c *Client) Check(ctx context.Context, email string) (Result, error) {
	body, err := json.Marshal(newCheckRequest(email))
	if err != nil {
		return Result{}, err
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	_, data, err := c.do(ctx, http.MethodPost, "/v0/check_email", body, timeout)
	if err != nil {
		return Result{}, err
	}
	return ParseResult(data)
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
		} `json:"smtp"`
	} `json:"debug"`
}

type smtpBlock struct {
	CanConnect   bool            `json:"can_connect_smtp"`
	HasFullInbox bool            `json:"has_full_inbox"`
	IsCatchAll   bool            `json:"is_catch_all"`
	IsDisabled   bool            `json:"is_disabled"`
	Error        json.RawMessage `json:"error"`
}

// ParseResult maps Reacher's JSON reply to a Result. It is exported so the mapping can be
// tested against recorded replies.
func ParseResult(data []byte) (Result, error) {
	var a answer
	if err := json.Unmarshal(data, &a); err != nil {
		return Result{}, errors.New("the probe's answer was not understood")
	}
	if a.IsReachable == nil {
		return Result{}, errors.New("the probe's answer had no verdict")
	}

	// Belt and braces: a probe that ignored the request's methods must not be asked again.
	switch method := a.Debug.SMTP.Method.Type; {
	case method == "", strings.EqualFold(method, verifMethodSMTP), strings.EqualFold(method, "Skipped"):
	default:
		return Result{}, ErrBrowserMethod
	}

	var smtp smtpBlock
	if len(a.SMTP) > 0 {
		// A reply that reports a failed exchange has {"error": ...} here instead of the fields.
		_ = json.Unmarshal(a.SMTP, &smtp)
	}

	result := Result{
		ReacherVersion: a.Debug.Version,
		SMTPAttempted:  a.Debug.SMTP.Method.Type != "" && !strings.EqualFold(a.Debug.SMTP.Method.Type, "Skipped"),
	}
	switch Outcome(strings.ToLower(*a.IsReachable)) {
	case OutcomeSafe:
		result.Outcome = OutcomeSafe
	case OutcomeRisky:
		result.Outcome = OutcomeRisky
	case OutcomeInvalid:
		result.Outcome = OutcomeInvalid
	default:
		result.Outcome = OutcomeUnknown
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
	if len(smtp.Error) > 0 && string(smtp.Error) != "null" {
		result.SubReasons = append(result.SubReasons, SubSMTPError)
	} else if a.MX.AcceptsMail && result.SMTPAttempted && !smtp.CanConnect {
		result.SubReasons = append(result.SubReasons, SubCannotConnect)
	}
	return result, nil
}
