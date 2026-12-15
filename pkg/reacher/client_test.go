package reacher

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fixture(t *testing.T, name string) map[string]any {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(data, &out))
	return out
}

func encode(t *testing.T, v map[string]any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	require.NoError(t, err)
	return data
}

// set writes a value at a path of nested keys in a recorded reply.
func set(v map[string]any, value any, path ...string) {
	node := v
	for _, key := range path[:len(path)-1] {
		node = node[key].(map[string]any)
	}
	node[path[len(path)-1]] = value
}

// The reply of the live probe (11 Dec 2026, address replaced) maps to safe, with nothing to say.
func TestParseResult_RecordedSafeReply(t *testing.T) {
	data, err := os.ReadFile("testdata/safe.json")
	require.NoError(t, err)
	got, err := ParseResult(data, MethodSmtp)
	require.NoError(t, err)
	assert.Equal(t, OutcomeSafe, got.Outcome)
	assert.Empty(t, got.SubReasons)
	assert.True(t, got.SMTPAttempted)
	assert.True(t, got.Pass())
	assert.Equal(t, "0.11.11", got.ReacherVersion)
}

// A reserved domain is decided from DNS: invalid, no_mx, and no connection to a mail server.
func TestParseResult_RecordedInvalidReplyMadeNoSMTPAttempt(t *testing.T) {
	data, err := os.ReadFile("testdata/invalid-skipped.json")
	require.NoError(t, err)
	got, err := ParseResult(data, MethodSmtp)
	require.NoError(t, err)
	assert.Equal(t, OutcomeInvalid, got.Outcome)
	assert.Equal(t, []string{SubNoMX}, got.SubReasons)
	assert.False(t, got.SMTPAttempted, "the probe decided from DNS: no port 25 traffic")
	assert.False(t, got.Pass())
}

func TestParseResult_MapsEveryVerdictAndKeepsTheSubReasons(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(v map[string]any)
		outcome Outcome
		subs    []string
		pass    bool
	}{
		{"safe", func(v map[string]any) {}, OutcomeSafe, nil, true},
		{"risky catch-all", func(v map[string]any) {
			set(v, "risky", "is_reachable")
			set(v, true, "smtp", "is_catch_all")
		}, OutcomeRisky, []string{SubCatchAll}, true},
		{"risky full inbox and role", func(v map[string]any) {
			set(v, "risky", "is_reachable")
			set(v, true, "smtp", "has_full_inbox")
			set(v, true, "misc", "is_role_account")
		}, OutcomeRisky, []string{SubRole, SubFullInbox}, true},
		{"invalid disabled", func(v map[string]any) {
			set(v, "invalid", "is_reachable")
			set(v, true, "smtp", "is_disabled")
			set(v, false, "smtp", "is_deliverable")
		}, OutcomeInvalid, []string{SubDisabled}, false},
		{"invalid no mx", func(v map[string]any) {
			set(v, "invalid", "is_reachable")
			set(v, false, "mx", "accepts_mail")
		}, OutcomeInvalid, []string{SubNoMX}, false},
		{"invalid disposable", func(v map[string]any) {
			set(v, "invalid", "is_reachable")
			set(v, true, "misc", "is_disposable")
		}, OutcomeInvalid, []string{SubDisposable}, false},
		{"unknown, could not connect", func(v map[string]any) {
			set(v, "unknown", "is_reachable")
			set(v, false, "smtp", "can_connect_smtp")
		}, OutcomeUnknown, []string{SubCannotConnect}, false},
		{"unknown, smtp error block", func(v map[string]any) {
			set(v, "unknown", "is_reachable")
			set(v, map[string]any{"error": map[string]any{"type": "Timeout", "message": "timed out"}}, "smtp")
		}, OutcomeUnknown, []string{SubSMTPError}, false},
		{"an unrecognised verdict is unknown", func(v map[string]any) {
			set(v, "maybe", "is_reachable")
		}, OutcomeUnknown, nil, false},
		{"a typo suggestion is kept", func(v map[string]any) {
			set(v, "risky", "is_reachable")
			set(v, "qa@gmail.com", "syntax", "suggestion")
		}, OutcomeRisky, nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := fixture(t, "safe.json")
			tc.mutate(v)
			got, err := ParseResult(encode(t, v), MethodSmtp)
			require.NoError(t, err)
			assert.Equal(t, tc.outcome, got.Outcome)
			assert.Equal(t, tc.subs, got.SubReasons)
			assert.Equal(t, tc.pass, got.Pass())
			if tc.name == "a typo suggestion is kept" {
				assert.Equal(t, "qa@gmail.com", got.Suggestion)
			}
		})
	}
}

func TestParseResult_RefusesAReplyThatIsNotAVerdict(t *testing.T) {
	for _, body := range []string{``, `<html>login</html>`, `{}`, `{"is_reachable":null}`, `[]`} {
		_, err := ParseResult([]byte(body), MethodSmtp)
		assert.Error(t, err, body)
	}
}

func TestResult_DetailJoinsInOrder(t *testing.T) {
	assert.Equal(t, "role,catch_all", Result{SubReasons: []string{SubRole, SubCatchAll}}.Detail())
	assert.Equal(t, "", Result{}.Detail())
}

// capture is the server side of the header test: it records what arrives and answers with a
// recorded reply. It records; it decides nothing about the client's behaviour.
type capture struct {
	mu      sync.Mutex
	headers http.Header
	method  string
	path    string
	body    string
}

func (c *capture) handler(t *testing.T, reply []byte) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		c.headers = r.Header.Clone()
		c.method, c.path = r.Method, r.URL.Path
		raw := new(strings.Builder)
		buf := make([]byte, 4096)
		for {
			n, err := r.Body.Read(buf)
			raw.Write(buf[:n])
			if err != nil {
				break
			}
		}
		c.body = raw.String()
		c.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(reply)
	})
}

// Every call carries the Cloudflare Access service token from the integration, in the two
// headers Access reads. The server here only records the request.
func TestClient_SendsTheAccessTokenOnEveryCall(t *testing.T) {
	data, err := os.ReadFile("testdata/safe.json")
	require.NoError(t, err)
	rec := &capture{}
	server := httptest.NewServer(rec.handler(t, data))
	defer server.Close()

	client := &Client{BaseURL: server.URL + "/", AccessClientID: "id-123.access", AccessClientSecret: "s3cret-value"}
	got, err := client.Check(context.Background(), "qa+safe@example.test", SMTPMethods())
	require.NoError(t, err)
	assert.Equal(t, OutcomeSafe, got.Outcome)

	rec.mu.Lock()
	defer rec.mu.Unlock()
	assert.Equal(t, http.MethodPost, rec.method)
	assert.Equal(t, "/v0/check_email", rec.path)
	assert.Equal(t, "id-123.access", rec.headers.Get("CF-Access-Client-Id"))
	assert.Equal(t, "s3cret-value", rec.headers.Get("CF-Access-Client-Secret"))
	assert.Equal(t, "application/json", rec.headers.Get("Content-Type"))
	assert.JSONEq(t, `{"to_email":"qa+safe@example.test","hotmailb2c_verif_method":"Smtp","yahoo_verif_method":"Smtp"}`, rec.body)
}

func TestClient_PingSendsTheTokenToo(t *testing.T) {
	rec := &capture{}
	server := httptest.NewServer(rec.handler(t, []byte(`{"version":"0.11.11"}`)))
	defer server.Close()

	client := &Client{BaseURL: server.URL, AccessClientID: "id", AccessClientSecret: "secret"}
	version, err := client.Ping(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "0.11.11", version)

	rec.mu.Lock()
	defer rec.mu.Unlock()
	assert.Equal(t, http.MethodGet, rec.method)
	assert.Equal(t, "/version", rec.path)
	assert.Equal(t, "id", rec.headers.Get("CF-Access-Client-Id"))
	assert.Equal(t, "secret", rec.headers.Get("CF-Access-Client-Secret"))
}

// A bare local probe has no token: no Access header is sent at all.
func TestClient_NoTokenMeansNoAccessHeaders(t *testing.T) {
	rec := &capture{}
	server := httptest.NewServer(rec.handler(t, []byte(`{"version":"0.11.11"}`)))
	defer server.Close()

	_, err := (&Client{BaseURL: server.URL}).Ping(context.Background())
	require.NoError(t, err)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	_, hasID := rec.headers["Cf-Access-Client-Id"]
	_, hasSecret := rec.headers["Cf-Access-Client-Secret"]
	assert.False(t, hasID)
	assert.False(t, hasSecret)
}

func TestClient_RefusedTokenIsAccessRejected(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte("<html>Forbidden</html>"))
		}))
		client := &Client{BaseURL: server.URL, AccessClientID: "id", AccessClientSecret: "secret"}
		_, err := client.Check(context.Background(), "qa@example.test", SMTPMethods())
		assert.ErrorIs(t, err, ErrAccessRejected, status)
		_, err = client.Ping(context.Background())
		assert.ErrorIs(t, err, ErrAccessRejected, status)
		server.Close()
	}
}

// Cloudflare Access answers a missing token with a redirect to its login page. It is a refusal,
// and it is not followed (following it would end in an HTML page that says 200).
func TestClient_RedirectToALoginPageIsAccessRejectedAndNotFollowed(t *testing.T) {
	followed := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" {
			followed = true
			_, _ = w.Write([]byte("<html>login</html>"))
			return
		}
		http.Redirect(w, r, "/login", http.StatusFound)
	}))
	defer server.Close()

	_, err := (&Client{BaseURL: server.URL}).Check(context.Background(), "qa@example.test", SMTPMethods())
	assert.ErrorIs(t, err, ErrAccessRejected)
	assert.False(t, followed)
}

func TestClient_ServerErrorsAreNotAnswers(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway, http.StatusNotFound} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
		_, err := (&Client{BaseURL: server.URL}).Check(context.Background(), "qa@example.test", SMTPMethods())
		var statusErr *StatusError
		require.ErrorAs(t, err, &statusErr, status)
		assert.Equal(t, status, statusErr.Code)
		server.Close()
	}
}

func TestClient_AnEndpointThatIsNotReacherIsNotAVersion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<html>hello</html>")) }))
	defer server.Close()
	_, err := (&Client{BaseURL: server.URL}).Ping(context.Background())
	assert.Error(t, err)
}

func TestClient_BadEndpointAndUnreachableHost(t *testing.T) {
	for _, base := range []string{"", "not a url", "ftp://host", "http://"} {
		_, err := (&Client{BaseURL: base}).Check(context.Background(), "qa@example.test", SMTPMethods())
		assert.ErrorIs(t, err, ErrBadEndpoint, base)
	}
	// Nothing listens on a closed server's port: a transport error, carrying neither the address nor the token.
	server := httptest.NewServer(http.NotFoundHandler())
	url := server.URL
	server.Close()
	_, err := (&Client{BaseURL: url, AccessClientID: "id", AccessClientSecret: "topsecret"}).Check(context.Background(), "qa+leak@example.test", SMTPMethods())
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "qa+leak")
	assert.NotContains(t, err.Error(), "topsecret")
	assert.NotContains(t, err.Error(), url, "the URL of a failed call is not repeated in the error")
}

func TestClient_TimeoutEndsTheCall(t *testing.T) {
	callAServerThatNeverAnswers(t)
}

// How long the call took to end on its 100ms timeout: a wall-clock bound, so it runs alone on request
// (the cost-tests switch). That the call ends with an error is checked in TestClient_TimeoutEndsTheCall.
func TestClient_TimeoutEndsTheCall_Timing(t *testing.T) {
	requireCostTests(t)
	took := callAServerThatNeverAnswers(t)
	t.Logf("a call with a timeout of 100ms to a server that never answers returned after %s (bound: under 3s)", took)
	assert.Less(t, took, 3*time.Second)
}

// callAServerThatNeverAnswers calls a server that never answers with a timeout of 100ms, checks that the
// call fails, and returns how long it took.
func callAServerThatNeverAnswers(t *testing.T) time.Duration {
	t.Helper()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer close(release)

	started := time.Now()
	_, err := (&Client{BaseURL: server.URL, Timeout: 100 * time.Millisecond}).Check(context.Background(), "qa@example.test", SMTPMethods())
	took := time.Since(started)
	require.Error(t, err)
	return took
}

// Reacher's default for consumer Microsoft and Yahoo mailboxes is a browser on the provider's
// password-reset page. No request may leave without BOTH methods named, whatever the settings
// chose: the probe's own default can never silently apply.
func TestCheckRequest_AlwaysNamesBothMethods(t *testing.T) {
	for _, email := range []string{"a@hotmail.com", "a@outlook.com", "a@yahoo.com", "a@btinternet.com", "a@example.test", ""} {
		body, err := json.Marshal(newCheckRequest(email, SMTPMethods()))
		require.NoError(t, err)
		var sent map[string]string
		require.NoError(t, json.Unmarshal(body, &sent))
		assert.Equal(t, map[string]string{"to_email": email, "hotmailb2c_verif_method": "Smtp", "yahoo_verif_method": "Smtp"}, sent)
	}
	// The browser request names the browser for Microsoft and SMTP for Yahoo, both explicitly.
	body, err := json.Marshal(newCheckRequest("a@hotmail.com", BrowserMethodsForMicrosoft()))
	require.NoError(t, err)
	var sent map[string]string
	require.NoError(t, json.Unmarshal(body, &sent))
	assert.Equal(t, map[string]string{"to_email": "a@hotmail.com", "hotmailb2c_verif_method": "Headless", "yahoo_verif_method": "Smtp"}, sent)
}

// An answer found by a method the request did not choose is ErrUnexpectedMethod, whoever the
// address is with; "Skipped" asked no mailbox and is never that fault. The chosen method is the
// call's own: a Headless answer is right for the browser request and a fault for the SMTP one.
func TestParseResult_RefusesAnAnswerFoundByAMethodNotChosen(t *testing.T) {
	reply := func(method string) []byte {
		return []byte(`{"is_reachable":"safe","mx":{"accepts_mail":true},"smtp":{"can_connect_smtp":true},"debug":{"smtp":{"verif_method":{"type":"` + method + `"}}}}`)
	}
	for _, method := range []string{"Headless", "Api", "SomethingNew"} {
		_, err := ParseResult(reply(method), MethodSmtp)
		assert.ErrorIs(t, err, ErrUnexpectedMethod, method)
	}
	for _, method := range []string{"Smtp", "Api", "SomethingNew"} {
		if method == "Smtp" {
			continue
		}
		_, err := ParseResult(reply(method), MethodHeadless)
		assert.ErrorIs(t, err, ErrUnexpectedMethod, method)
	}
	result, err := ParseResult(reply("Smtp"), MethodSmtp)
	require.NoError(t, err)
	assert.Equal(t, OutcomeSafe, result.Outcome)
	result, err = ParseResult(reply("Headless"), MethodHeadless)
	require.NoError(t, err)
	assert.Equal(t, OutcomeSafe, result.Outcome)
	// Skipped (no mailbox was asked) and a reply that names no method are read, not refused.
	result, err = ParseResult(reply("Skipped"), MethodSmtp)
	require.NoError(t, err)
	assert.True(t, result.Skipped())
	assert.False(t, result.SMTPAttempted)
	result, err = ParseResult(reply(""), MethodSmtp)
	require.NoError(t, err)
	assert.False(t, result.Skipped())
}

// A browser request runs in the web lane and carries its header; an SMTP request does not.
func TestClient_OnlyTheBrowserRequestCarriesTheWebLaneHeader(t *testing.T) {
	data, err := os.ReadFile("testdata/safe.json")
	require.NoError(t, err)
	browserReply := bytesOrDie(t, data, "Headless")

	rec := &capture{}
	server := httptest.NewServer(rec.handler(t, browserReply))
	defer server.Close()

	client := &Client{BaseURL: server.URL}
	_, err = client.Check(context.Background(), "qa+ms@hotmail.example", BrowserMethodsForMicrosoft())
	require.NoError(t, err)
	rec.mu.Lock()
	assert.Equal(t, "web", rec.headers.Get(HeaderProbeLane))
	rec.mu.Unlock()

	rec2 := &capture{}
	smtp := httptest.NewServer(rec2.handler(t, data))
	defer smtp.Close()
	_, err = (&Client{BaseURL: smtp.URL}).Check(context.Background(), "qa@example.test", SMTPMethods())
	require.NoError(t, err)
	rec2.mu.Lock()
	assert.Empty(t, rec2.headers.Get(HeaderProbeLane))
	rec2.mu.Unlock()
}

// The probe's own trouble is carried on the result, never as a verdict-changing word: a browser
// that crashed (HeadlessError) or a mail server it could not reach.
func TestParseResult_CarriesTheProbersOwnTrouble(t *testing.T) {
	crashed := []byte(`{"is_reachable":"unknown","mx":{"accepts_mail":true},"smtp":{"can_connect_smtp":false},"debug":{"smtp":{"verif_method":{"type":"Headless"},"error":{"type":"HeadlessError"}}}}`)
	got, err := ParseResult(crashed, MethodHeadless)
	require.NoError(t, err)
	assert.Equal(t, OutcomeUnknown, got.Outcome)
	assert.Equal(t, ProberTroubleHeadless, got.ProberTrouble)

	noConnect := []byte(`{"is_reachable":"unknown","mx":{"accepts_mail":true},"smtp":{"can_connect_smtp":false},"debug":{"smtp":{"verif_method":{"type":"Smtp"}}}}`)
	got, err = ParseResult(noConnect, MethodSmtp)
	require.NoError(t, err)
	assert.Equal(t, OutcomeUnknown, got.Outcome)
	assert.Equal(t, ProberTroubleNoConnect, got.ProberTrouble)

	// A verdict the probe did reach is not "trouble", even with sub-reasons.
	fine := []byte(`{"is_reachable":"risky","mx":{"accepts_mail":true},"smtp":{"can_connect_smtp":true,"is_catch_all":true},"debug":{"smtp":{"verif_method":{"type":"Smtp"}}}}`)
	got, err = ParseResult(fine, MethodSmtp)
	require.NoError(t, err)
	assert.Empty(t, got.ProberTrouble)
}

// The checker's own gate being full is 429 with an optional Retry-After in seconds.
func TestClient_RateLimitedAnswersCarryRetryAfter(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "17")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()
	_, err := (&Client{BaseURL: server.URL}).Check(context.Background(), "qa@example.test", SMTPMethods())
	var statusErr *StatusError
	require.ErrorAs(t, err, &statusErr)
	assert.True(t, statusErr.RateLimited())
	assert.Equal(t, 17*time.Second, statusErr.RetryAfter)
}

// 524 and 504 are Cloudflare or a proxy cutting the request while it waited on the mail server:
// a timeout of this address's check, not an endpoint that is down.
func TestClient_GatewayTimeoutsAreTimeouts(t *testing.T) {
	for _, status := range []int{524, http.StatusGatewayTimeout} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
		_, err := (&Client{BaseURL: server.URL}).Check(context.Background(), "qa@example.test", SMTPMethods())
		assert.ErrorIs(t, err, ErrTimedOut, status)
		server.Close()
	}
}

// R14: only a 504 can be told apart from the rest of the timeouts. A proxy that answers 504 could not reach the checker (a server that can not be reached,
// which is no stall of port 25), while a 524 and the call's own deadline are a check that got no answer at all. Both are timeouts, as before.
func TestClient_AGatewayTimeoutIsTheOneThatIsNotAStall(t *testing.T) {
	for status, gateway := range map[int]bool{524: false, http.StatusGatewayTimeout: true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
		_, err := (&Client{BaseURL: server.URL}).Check(context.Background(), "qa@example.test", SMTPMethods())
		assert.ErrorIs(t, err, ErrTimedOut, status)
		assert.Equal(t, gateway, errors.Is(err, ErrGatewayTimedOut), status)
		server.Close()
	}
}

// timeoutError is a net.Error that is a timeout, as a dial that ran out of time returns.
type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

// G5: a dial that timed out (no TCP connection to the checker) is a checker that can not be reached, not "no answer at all" of a check: it is no
// ErrTimedOut, so it is no stall of the checker's port 25, and its words are those of every other connection that failed. A timeout after the
// connection (the call's own deadline) is what it was.
func TestClient_ADialTimeoutIsUnreachableNotATimeout(t *testing.T) {
	dial := &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: timeoutError{}}
	}}}
	_, err := (&Client{BaseURL: "http://checker.example.test", HTTP: dial}).Check(context.Background(), "qa@example.test", SMTPMethods())
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrTimedOut, "no connection is no timeout of a check")
	assert.NotErrorIs(t, err, ErrGatewayTimedOut)
	assert.Contains(t, err.Error(), "could not be reached")
	assert.NotContains(t, err.Error(), "qa@example.test")

	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer close(release)
	_, err = (&Client{BaseURL: server.URL, Timeout: 100 * time.Millisecond}).Check(context.Background(), "qa@example.test", SMTPMethods())
	assert.ErrorIs(t, err, ErrTimedOut, "a connection that got no answer is a check with no answer, as before")
}

// bytesOrDie returns the recorded reply with its verif method replaced.
func bytesOrDie(t *testing.T, data []byte, method string) []byte {
	t.Helper()
	var v map[string]any
	require.NoError(t, json.Unmarshal(data, &v))
	set(v, method, "debug", "smtp", "verif_method", "type")
	return encode(t, v)
}

// D21 (g): the answer is judged against the method the request chose for the address's OWN provider
// family: a Yahoo address asked by the browser (Yahoo: Headless) that comes back from the browser is
// the right method, not a fault; and the same reply for a Hotmail address, asked by SMTP, still is.
func TestClient_CheckJudgesTheMethodOfTheAddressesOwnFamily(t *testing.T) {
	reply := []byte(`{"is_reachable":"safe","mx":{"accepts_mail":true},"smtp":{"can_connect_smtp":true},"debug":{"smtp":{"verif_method":{"type":"Headless"}}}}`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(reply)
	}))
	defer server.Close()
	client := &Client{BaseURL: server.URL}
	browserForYahoo := CheckMethods{HotmailB2C: MethodSmtp, Yahoo: MethodHeadless}

	got, err := client.Check(context.Background(), "someone@yahoo.com", browserForYahoo)
	require.NoError(t, err, "a Headless Yahoo request answered by the browser is judged right")
	assert.Equal(t, OutcomeSafe, got.Outcome)
	_, err = client.Check(context.Background(), "someone@hotmail.com", browserForYahoo)
	assert.ErrorIs(t, err, ErrUnexpectedMethod, "a Hotmail address was asked by SMTP: the browser answering is the fault")
	_, err = client.Check(context.Background(), "someone@yahoo.com", SMTPMethods())
	assert.ErrorIs(t, err, ErrUnexpectedMethod, "and a Yahoo address asked by SMTP likewise")
	for email, want := range map[string]bool{
		"a@yahoo.com": true, "a@YAHOO.com.au": true, "a@ymail.com": true, "a@aol.com": true, "a@yahoo.co.uk": true,
		"a@hotmail.com": false, "a@gmail.com": false, "a@notyahoo.com": false, "a@yahoo.example.test": false, "nothing": false,
	} {
		assert.Equal(t, want, YahooFamily(email), email)
	}
}

// Microsoft's mail server says why in its temporary error: the text is on the result (the real reply of 13 Dec
// 2026, only the address masked), and the reply is still "unknown" with the probe's no-connect trouble as before.
func TestParseResult_CarriesTheTextOfTheServersError(t *testing.T) {
	data, err := os.ReadFile("testdata/ms-special.json")
	require.NoError(t, err)
	got, err := ParseResult(data, MethodSmtp)
	require.NoError(t, err)
	assert.Equal(t, OutcomeUnknown, got.Outcome)
	assert.Contains(t, got.ErrorText, "4.5.3 Recipients belong to multiple regions")
	assert.True(t, got.SMTPAttempted)
	assert.Equal(t, ProberTroubleNoConnect, got.ProberTrouble, "unchanged: no verdict")

	// The refusal of the real reply (invalid, no text at all: the makers' issue #1684) has none to carry.
	data, err = os.ReadFile("testdata/ms-refused.json")
	require.NoError(t, err)
	got, err = ParseResult(data, MethodSmtp)
	require.NoError(t, err)
	assert.Equal(t, OutcomeInvalid, got.Outcome)
	assert.Empty(t, got.ErrorText)

	// The text as a plain string, an error without a message, null, and no error at all.
	for name, raw := range map[string]string{
		"a plain string": `"550 5.7.1 blocked"`, "no message": `{"type":"AsyncSmtpError"}`, "null": `null`, "none": ``,
	} {
		smtp := `"smtp":{"can_connect_smtp":true}`
		if raw != "" {
			smtp = `"smtp":{"error":` + raw + `}`
		}
		reply := []byte(`{"is_reachable":"unknown","mx":{"accepts_mail":true},` + smtp + `,"debug":{"smtp":{"verif_method":{"type":"Smtp"}}}}`)
		got, err := ParseResult(reply, MethodSmtp)
		require.NoError(t, err, name)
		if name == "a plain string" {
			assert.Equal(t, "550 5.7.1 blocked", got.ErrorText, name)
		} else {
			assert.Empty(t, got.ErrorText, name)
		}
	}
}

// smtp.is_deliverable is read as Deliverable. Reacher says "risky" for a role name before it looks at it, so a refused
// role name is risky with Deliverable false, and one that was taken is risky with Deliverable true.
func TestParseResult_ReadsIsDeliverable(t *testing.T) {
	safe, err := ParseResult(encode(t, fixture(t, "safe.json")), MethodSmtp)
	require.NoError(t, err)
	assert.True(t, safe.Deliverable)

	refusedRole := func(v map[string]any) {
		set(v, "risky", "is_reachable")
		set(v, true, "misc", "is_role_account")
		set(v, false, "smtp", "is_deliverable")
	}
	v := fixture(t, "safe.json")
	refusedRole(v)
	got, err := ParseResult(encode(t, v), MethodSmtp)
	require.NoError(t, err)
	assert.Equal(t, OutcomeRisky, got.Outcome)
	assert.Equal(t, []string{SubRole}, got.SubReasons)
	assert.False(t, got.Deliverable, "refused: risky only because it is a role name")

	v = fixture(t, "safe.json")
	set(v, "risky", "is_reachable")
	set(v, true, "misc", "is_role_account")
	got, err = ParseResult(encode(t, v), MethodSmtp)
	require.NoError(t, err)
	assert.True(t, got.Deliverable, "a role name the server took")

	refused, err := os.ReadFile("testdata/ms-refused.json")
	require.NoError(t, err)
	got, err = ParseResult(refused, MethodSmtp)
	require.NoError(t, err)
	assert.False(t, got.Deliverable)
}

// CheckAs sends X-Check-Kind for our own control questions and Check, a person's check, never.
func TestCheckKindHeaderIsSentOnlyForControls(t *testing.T) {
	var got []http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Clone())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"is_reachable":"safe","misc":{},"mx":{"accepts_mail":true},"smtp":{"can_connect_smtp":true,"is_deliverable":true},"syntax":{"is_valid_syntax":true}}`))
	}))
	defer server.Close()
	client := &Client{BaseURL: server.URL}

	_, err := client.Check(context.Background(), "person@example.test", SMTPMethods())
	require.NoError(t, err)
	_, err = client.CheckAs(context.Background(), "person@example.test", SMTPMethods(), "")
	require.NoError(t, err)
	_, err = client.CheckAs(context.Background(), "control@example.test", SMTPMethods(), CheckKindKnownGood)
	require.NoError(t, err)
	_, err = client.CheckAs(context.Background(), "nobody@example.test", SMTPMethods(), CheckKindMadeUp)
	require.NoError(t, err)

	require.Len(t, got, 4)
	_, present := got[0][HeaderCheckKind]
	assert.False(t, present, "a person's check has no kind")
	_, present = got[1][HeaderCheckKind]
	assert.False(t, present, "an empty kind sends no header")
	assert.Equal(t, "known-good", got[2].Get("X-Check-Kind"))
	assert.Equal(t, "made-up", got[3].Get("X-Check-Kind"))
}
