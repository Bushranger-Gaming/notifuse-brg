package service

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/textproto"
	"os"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/emailerror"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/wneessen/go-mail"
)

// getSMTPDialTimeout returns the SMTP dial timeout.
// Can be overridden via SMTP_DIAL_TIMEOUT environment variable for testing.
// Default is 30 seconds (industry standard for SMTP).
func getSMTPDialTimeout() time.Duration {
	if timeout := os.Getenv("SMTP_DIAL_TIMEOUT"); timeout != "" {
		if d, err := time.ParseDuration(timeout); err == nil {
			return d
		}
	}
	return 30 * time.Second
}

// getSMTPCommandTimeout returns how long one SMTP exchange — a command and its reply,
// or a write and the reply it waits for — may take before the send gives up on it.
// Can be overridden via SMTP_COMMAND_TIMEOUT environment variable for testing.
//
// Default is 30 seconds, the same as the dial. RFC 5321's minutes-long timers are
// sized for a receiver taking arbitrary traffic from strangers; this client hands a
// pre-composed message to a relay it authenticates with, where half a minute without
// a reply is a server that has hung. A hung send holds the integration's only SMTP
// lane slot (SMTP send concurrency is one), so every second it waits past a real
// reply time is a second the queue's other rows wait with it. A non-positive value
// is a misconfiguration, not a request for no bound: the deadlines exist so that no
// server can hold the send for ever, so they cannot be turned off from the
// environment, and the default is what a non-positive or unparseable value leaves.
func getSMTPCommandTimeout() time.Duration {
	if timeout := os.Getenv("SMTP_COMMAND_TIMEOUT"); timeout != "" {
		if d, err := time.ParseDuration(timeout); err == nil && d > 0 {
			return d
		}
	}
	return 30 * time.Second
}

// getSMTPMessageTimeout returns how long one message's whole SMTP conversation —
// connection, greeting, EHLO, STARTTLS, AUTH, MAIL FROM, the RCPT TOs, DATA and its
// reply — may take, whatever the individual exchanges add up to. Can be overridden
// via SMTP_MESSAGE_TIMEOUT environment variable for testing.
//
// Default is 120 seconds: four times the command timeout, roughly what a
// conversation of a dozen exchanges (a message with CC and BCC recipients) needs
// when every reply takes as long as the command timeout allows, so a normal-sized
// conversation never runs into it, but a server that answers every command just
// inside its own deadline cannot hold the lane for as long as its patience. As with
// the command timeout, a non-positive value falls back to the default rather than
// lifting the cap.
func getSMTPMessageTimeout() time.Duration {
	if timeout := os.Getenv("SMTP_MESSAGE_TIMEOUT"); timeout != "" {
		if d, err := time.ParseDuration(timeout); err == nil && d > 0 {
			return d
		}
	}
	return 120 * time.Second
}

// implicitTLSPort is the port on which SMTP servers expect a TLS handshake
// immediately after the TCP connection is opened (SMTPS), before any SMTP
// greeting. Package variable so tests can substitute an ephemeral port.
var implicitTLSPort = 465

// smtpTLSConfig builds the client TLS configuration used for both implicit-TLS
// and STARTTLS connections. Package variable so tests can trust a self-signed
// certificate.
var smtpTLSConfig = func(host string) *tls.Config {
	return &tls.Config{
		ServerName: host,
		MinVersion: tls.VersionTLS12,
	}
}

// smtpFinalReplyTimeout bounds the reply to the message body's terminating dot.
// Longer than a command timeout: this is the reply content scanners on the relay
// send after reading the whole message, and a scan of a big message legitimately
// takes longer than a command round-trip. Package variable so tests can shorten it.
var smtpFinalReplyTimeout = 2 * time.Minute

// smtpQuitTimeout bounds the QUIT exchange. The message was accepted before QUIT is
// sent, so the send does not fail whatever this reply does — but it does not wait a
// full command timeout for a goodbye either. Package variable so tests can shorten
// it.
var smtpQuitTimeout = 5 * time.Second

// smtpConnection wraps a connection to an SMTP server and provides low-level
// command sending that avoids the SMTP extension issues (BODY=8BITMIME, SMTPUTF8)
// that both go-mail and net/smtp.Client.Mail() add when the server advertises
// support for them. This causes problems with strict SMTP servers like Sender.net
// (issue #172).
//
// The connection also bounds the server side of the conversation: every exchange —
// a command and its reply, or a write and the reply it waits for — waits at most
// commandTimeout for the server, and no exchange's deadline goes past
// messageDeadline, so a server that accepts the connection and then stops answering
// can hold the send for one exchange at most, not for ever. The body of the message
// is bounded by progress instead of by one exchange (see writeDotBody): a large
// body on a slow relay takes longer than any single exchange, and what must not
// happen is the writing going idle.
type smtpConnection struct {
	conn   net.Conn
	reader *bufio.Reader
	// ctx is the send's context: its cancellation is refused before every exchange
	// and, through the watcher sendRawEmailWithSettings starts, unblocks an exchange
	// that is already waiting on the server.
	ctx context.Context
	// commandTimeout bounds one exchange; zero means no bound.
	commandTimeout time.Duration
	// messageDeadline is when the whole message's conversation ends, whatever the
	// per-exchange timeouts add up to; zero means no cap.
	messageDeadline time.Time
	// exchangeBound is the bound beginExchange set for the current exchange, which
	// is what endExchange names when the deadline passes.
	exchangeBound time.Duration
	// exchangeCapped says the bound the current exchange ran into was the message
	// deadline rather than the exchange's own patience, which endExchange names
	// when it reports the timeout.
	exchangeCapped bool
}

// newSMTPConnection wraps a connection to an SMTP server with the send's context
// and the deadlines its exchanges are bounded by.
func newSMTPConnection(conn net.Conn, ctx context.Context, commandTimeout time.Duration, messageDeadline time.Time) *smtpConnection {
	return &smtpConnection{
		conn:            conn,
		reader:          bufio.NewReader(conn),
		ctx:             ctx,
		commandTimeout:  commandTimeout,
		messageDeadline: messageDeadline,
	}
}

// beginExchange bounds the next SMTP exchange by the given bound, capped at the
// message deadline, and refuses to start one after the send was cancelled. The
// deadline lands on the net.Conn, so it covers the command's write and its reply's
// read alike. The cancellation is re-checked after the deadline is set: the watcher
// may have set a past deadline on the connection while this exchange was between
// its check and its own SetDeadline, and the later call wins — so the check after
// it must be the one that refuses.
func (c *smtpConnection) beginExchange(op string, bound time.Duration) error {
	ctxErr := c.ctx.Err()
	if ctxErr != nil {
		return fmt.Errorf("%s: the send was cancelled: %w", op, ctxErr)
	}
	if bound <= 0 {
		return nil
	}
	deadline := time.Now().Add(bound)
	capped := false
	if !c.messageDeadline.IsZero() && deadline.After(c.messageDeadline) {
		deadline = c.messageDeadline
		bound = time.Until(c.messageDeadline)
		capped = true
	}
	if err := c.conn.SetDeadline(deadline); err != nil {
		return fmt.Errorf("%s: setting the exchange deadline failed: %w", op, err)
	}
	if ctxErr := c.ctx.Err(); ctxErr != nil {
		_ = c.conn.SetDeadline(time.Now())
		return fmt.Errorf("%s: the send was cancelled: %w", op, ctxErr)
	}
	c.exchangeBound = bound
	c.exchangeCapped = capped
	return nil
}

// endExchange reports an exchange's outcome. A send cancelled while it waited says so
// (the worker leaves the row in processing, as for a crash: nothing refused
// anything), and a deadline that passed is named as the timeout it is — the stage,
// the bound, and no address, which is what the queue row's last_error and its log
// line keep. When the deadline the exchange ran into was the message cap, that is
// what the error says, so a cumulative timeout is not read as one exchange the
// server failed to answer. Anything else is the transport error itself, with its
// stage prefixed.
func (c *smtpConnection) endExchange(op string, err error) error {
	if err == nil {
		return nil
	}
	if ctxErr := c.ctx.Err(); ctxErr != nil {
		return fmt.Errorf("%s: the send was cancelled: %w", op, ctxErr)
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		if c.exchangeCapped {
			return fmt.Errorf("%s timed out: message deadline reached after %s of the send", op, c.exchangeBound.Round(time.Millisecond))
		}
		return fmt.Errorf("%s timed out after %s", op, c.exchangeBound.Round(time.Millisecond))
	}
	return fmt.Errorf("%s: %w", op, err)
}

func (c *smtpConnection) readResponse() (int, string, error) {
	line, err := c.reader.ReadString('\n')
	if err != nil {
		return 0, "", err
	}

	if len(line) < 4 {
		return 0, "", fmt.Errorf("short response: %s", line)
	}

	code := 0
	if _, err := fmt.Sscanf(line[:3], "%d", &code); err != nil {
		return 0, "", fmt.Errorf("invalid response code: %s", line)
	}

	return code, strings.TrimSpace(line[4:]), nil
}

func (c *smtpConnection) readMultilineResponse() (int, error) {
	for {
		line, err := c.reader.ReadString('\n')
		if err != nil {
			return 0, err
		}

		if len(line) < 4 {
			return 0, fmt.Errorf("short response: %s", line)
		}

		code := 0
		if _, err := fmt.Sscanf(line[:3], "%d", &code); err != nil {
			return 0, fmt.Errorf("invalid response code: %s", line)
		}

		// If the 4th char is a space, it's the last line
		if line[3] == ' ' {
			return code, nil
		}
		// If it's a dash, continue reading
	}
}

// readMultilineResponseWithLines is like readMultilineResponse but also returns
// every text line of a multiline reply (the part after the status code/separator).
// It is used to parse advertised ESMTP capabilities, in particular the AUTH
// mechanisms a server supports.
func (c *smtpConnection) readMultilineResponseWithLines() (int, []string, error) {
	var lines []string
	for {
		line, err := c.reader.ReadString('\n')
		if err != nil {
			return 0, nil, err
		}

		if len(line) < 4 {
			return 0, nil, fmt.Errorf("short response: %s", line)
		}

		code := 0
		if _, err := fmt.Sscanf(line[:3], "%d", &code); err != nil {
			return 0, nil, fmt.Errorf("invalid response code: %s", line)
		}

		lines = append(lines, strings.TrimSpace(line[4:]))

		// If the 4th char is a space, it's the last line
		if line[3] == ' ' {
			return code, lines, nil
		}
		// If it's a dash, continue reading
	}
}

// sendCommand sends one SMTP command and reads its reply, within the exchange
// deadline. The stage the deadline error names is the command's first word, so no
// address of the command's own text lands in the error.
func (c *smtpConnection) sendCommand(cmd string) (int, string, error) {
	op, _, _ := strings.Cut(cmd, " ")
	return c.sendCommandAs(op, cmd)
}

// sendCommandAs is sendCommand with the stage the deadline error names given by the
// caller: some commands' text would name no stage anyone can read (the AUTH LOGIN
// handshake's legs send a base64 string as their whole command).
func (c *smtpConnection) sendCommandAs(op string, cmd string) (int, string, error) {
	if err := c.beginExchange(op, c.commandTimeout); err != nil {
		return 0, "", err
	}
	if _, err := fmt.Fprintf(c.conn, "%s\r\n", cmd); err != nil {
		return 0, "", c.endExchange(op, err)
	}
	code, line, err := c.readResponse()
	if err != nil {
		return 0, "", c.endExchange(op, err)
	}
	return code, line, nil
}

// sendCommandMultilineWithLines is sendCommand for a reply that may span several
// lines (an EHLO's advertised capabilities).
func (c *smtpConnection) sendCommandMultilineWithLines(cmd string) (int, []string, error) {
	op, _, _ := strings.Cut(cmd, " ")
	if err := c.beginExchange(op, c.commandTimeout); err != nil {
		return 0, nil, err
	}
	if _, err := fmt.Fprintf(c.conn, "%s\r\n", cmd); err != nil {
		return 0, nil, c.endExchange(op, err)
	}
	code, lines, err := c.readMultilineResponseWithLines()
	if err != nil {
		return 0, nil, c.endExchange(op, err)
	}
	return code, lines, nil
}

// readGreeting reads the server's banner, the first thing it says, within the
// exchange deadline: a relay that accepts the connection and then never greets is
// the plainest hang there is.
func (c *smtpConnection) readGreeting() (int, error) {
	if err := c.beginExchange("the greeting", c.commandTimeout); err != nil {
		return 0, err
	}
	code, err := c.readMultilineResponse()
	if err != nil {
		return 0, c.endExchange("the greeting", err)
	}
	return code, nil
}

// readFinalReply reads the reply that ends a message: the response to its body's
// terminating dot. Its bound is the scanner patience, not the command timeout, and
// the message deadline caps it like every exchange.
func (c *smtpConnection) readFinalReply() (int, string, error) {
	if err := c.beginExchange("the message reply", smtpFinalReplyTimeout); err != nil {
		return 0, "", err
	}
	code, text, err := c.readResponse()
	if err != nil {
		return 0, "", c.endExchange("the message reply", err)
	}
	return code, text, nil
}

// bodyChunkWriter is the writer the message body goes out through: every chunk it is
// handed re-arms the exchange deadline before it is written, so the body is bounded
// by progress — a relay that keeps reading, however slowly, is never timed out for
// the total, and a relay that stops reading is refused within one idle period —
// with the message deadline still capping the whole send.
type bodyChunkWriter struct {
	c *smtpConnection
}

func (w bodyChunkWriter) Write(p []byte) (int, error) {
	if err := w.c.beginExchange("the message body", w.c.commandTimeout); err != nil {
		return 0, err
	}
	return w.c.conn.Write(p)
}

// writeDotBody writes the message body with dot-stuffing (RFC 5321 section 4.5.2)
// and the terminating dot, within the progress deadline bodyChunkWriter keeps
// re-arming: a server that answers DATA with 354 and then stops reading cannot make
// the send wait for it past one idle period, and a big body on a slow relay — which
// takes longer than any single exchange, and used to fail on the whole-body
// deadline — goes through.
func (c *smtpConnection) writeDotBody(msg []byte) error {
	if err := c.beginExchange("the message body", c.commandTimeout); err != nil {
		return err
	}
	tw := textproto.NewWriter(bufio.NewWriter(bodyChunkWriter{c: c}))
	dw := tw.DotWriter()
	if _, err := dw.Write(msg); err != nil {
		dw.Close()
		return c.endExchange("the message body", err)
	}
	if err := dw.Close(); err != nil {
		return c.endExchange("the message body", err)
	}
	return nil
}

// sendQuit ends the conversation. The message was accepted before QUIT is sent, so
// nothing this exchange does — least of all a server that never answers it — fails
// the send: the errors are discarded, and the patience is smtpQuitTimeout seconds,
// capped by the message deadline like every exchange.
func (c *smtpConnection) sendQuit() {
	if err := c.beginExchange("QUIT", smtpQuitTimeout); err != nil {
		return
	}
	if _, err := fmt.Fprintf(c.conn, "QUIT\r\n"); err != nil {
		return
	}
	_, _, _ = c.readResponse()
}

func (c *smtpConnection) Close() error {
	return c.conn.Close()
}

// OAuth2TokenProvider is an interface for getting OAuth2 access tokens
type OAuth2TokenProvider interface {
	GetAccessToken(settings *domain.SMTPSettings) (string, error)
	InvalidateCacheForSettings(settings *domain.SMTPSettings)
}

// parseAuthMechanisms extracts the SASL mechanisms advertised in an EHLO reply.
// It handles both the standard "AUTH PLAIN LOGIN" form and the legacy "AUTH=LOGIN"
// (Exchange) form, and is case-insensitive. The returned set contains uppercased
// mechanism names. Lines that merely start with "AUTH" but are a different
// capability (e.g. "AUTHORIZE") are ignored.
func parseAuthMechanisms(ehloLines []string) map[string]bool {
	mechs := map[string]bool{}
	for _, line := range ehloLines {
		upper := strings.ToUpper(strings.TrimSpace(line))
		if !strings.HasPrefix(upper, "AUTH ") && !strings.HasPrefix(upper, "AUTH=") {
			continue
		}
		rest := strings.TrimPrefix(upper, "AUTH")
		for _, tok := range strings.FieldsFunc(rest, func(r rune) bool { return r == ' ' || r == '=' }) {
			if tok != "" {
				mechs[tok] = true
			}
		}
	}
	return mechs
}

// sortedKeys returns the keys of a set in deterministic (sorted) order, for
// stable error messages.
func sortedKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// smtpAuthPlain performs SASL PLAIN authentication in a single command.
func smtpAuthPlain(c *smtpConnection, username, password string) error {
	authString := fmt.Sprintf("\x00%s\x00%s", username, password)
	encoded := base64.StdEncoding.EncodeToString([]byte(authString))
	code, _, err := c.sendCommandAs("AUTH PLAIN", "AUTH PLAIN "+encoded)
	if err != nil {
		return err
	}
	if code != 235 {
		return fmt.Errorf("authentication failed with code: %d", code)
	}
	return nil
}

// smtpAuthLogin performs the SASL LOGIN handshake. It is driven entirely by the
// 334/235 status codes rather than decoding the server's base64 challenge prompts
// (which are server-specific and may be localized). This is required for servers
// that advertise only AUTH LOGIN, such as Azure Communication Services.
func smtpAuthLogin(c *smtpConnection, username, password string) error {
	code, _, err := c.sendCommandAs("AUTH LOGIN", "AUTH LOGIN")
	if err != nil {
		return err
	}
	if code != 334 {
		return fmt.Errorf("authentication failed with code: %d", code)
	}
	code, _, err = c.sendCommandAs("AUTH LOGIN username", base64.StdEncoding.EncodeToString([]byte(username)))
	if err != nil {
		return err
	}
	if code != 334 {
		return fmt.Errorf("authentication failed (username) with code: %d", code)
	}
	code, _, err = c.sendCommandAs("AUTH LOGIN password", base64.StdEncoding.EncodeToString([]byte(password)))
	if err != nil {
		return err
	}
	if code != 235 {
		return fmt.Errorf("authentication failed with code: %d", code)
	}
	return nil
}

// sendRawEmail sends an email using raw SMTP commands without the problematic
// SMTP extensions (BODY=8BITMIME, SMTPUTF8) that cause issues with strict SMTP
// servers like Sender.net (issue #172).
//
// Both go-mail and Go's standard library smtp.Client.Mail() automatically add
// these extensions when the server advertises support, so we need to bypass
// them by sending raw SMTP commands.
//
// Deprecated: Use sendRawEmailWithSettings for new code that needs OAuth2 support.
func sendRawEmail(host string, port int, username, password string, useTLS bool, from string, to []string, msg []byte) error {
	settings := &domain.SMTPSettings{
		Host:     host,
		Port:     port,
		Username: username,
		Password: password,
		UseTLS:   useTLS,
		AuthType: "basic",
	}
	return sendRawEmailWithSettings(context.Background(), settings, from, to, msg, nil)
}

// sendRawEmailWithSettings sends an email using raw SMTP commands with full settings support.
// It supports both basic authentication and OAuth2 (XOAUTH2) authentication.
//
// The whole conversation is deadline-bounded, and honours cancellation: each
// exchange — a command and its reply, a write and the reply it waits for — waits at
// most the command timeout for the server, no exchange's deadline goes past the
// message deadline, and a cancelled send (a stop that has waited out its shutdown
// grace) is refused before every exchange and unblocked while it waits. A server
// that stops answering can therefore hold the send for one exchange at most, not
// for ever; on the timeout the send fails with a timeout error, which the queue's
// classifier reads as a retryable provider error, so the row is retried — not
// bounced, not given up on.
func sendRawEmailWithSettings(ctx context.Context, settings *domain.SMTPSettings, from string, to []string, msg []byte, oauth2Provider OAuth2TokenProvider) error {
	addr := net.JoinHostPort(settings.Host, fmt.Sprintf("%d", settings.Port))

	// Connect to SMTP server with configurable timeout, on the send's context: a
	// cancelled send surfaces as a cancellation, not as the timeout the dialer
	// would otherwise report for it.
	dialer := &net.Dialer{Timeout: getSMTPDialTimeout()}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("connecting: the send was cancelled: %w", ctxErr)
		}
		return fmt.Errorf("failed to connect: %w", err)
	}

	// The message deadline, from the moment the connection was dialled: everything
	// below the dial shares it, so a conversation of many exchanges cannot outlast
	// its message either. A context with an earlier deadline (a shutdown that has
	// waited out its grace) caps it.
	messageDeadline := time.Now().Add(getSMTPMessageTimeout())
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(messageDeadline) {
		messageDeadline = deadline
	}

	// The deadlines bound a server that has hung; a cancellation must not wait for
	// the next one to arrive. Setting a deadline on a net.Conn is safe from another
	// goroutine while an operation is blocked on it, and a past deadline wakes that
	// operation at once with the deadline error, which the exchange reports as the
	// cancellation it is. The deadline is set on the raw connection the dial
	// returned — captured here, before the goroutine starts, because the variable
	// below is reassigned by the TLS upgrades, and a watcher reading it would race
	// with that write — so a blocked exchange wakes wherever in the stack it waits:
	// the TLS layer sits on the same connection.
	rawConn := conn
	watchDone := make(chan struct{})
	defer close(watchDone)
	go func() {
		select {
		case <-ctx.Done():
			_ = rawConn.SetDeadline(time.Now())
		case <-watchDone:
		}
	}()

	// On the SMTPS port the server starts with a TLS handshake instead of a
	// plaintext greeting, so the connection must be upgraded before any SMTP
	// exchange. STARTTLS is skipped later on such connections.
	implicitTLS := settings.UseTLS && settings.Port == implicitTLSPort
	if implicitTLS {
		tlsConn := tls.Client(conn, smtpTLSConfig(settings.Host))
		// The dialer timeout only covers the TCP connect; bound the handshake too —
		// by the dial, and by the message deadline like every exchange — so a
		// server that accepts the connection but never speaks TLS cannot block the
		// sender forever. The handshake runs on the send's context as well, and a
		// cancellation in it surfaces as the cancellation it is.
		handshakeDeadline := time.Now().Add(getSMTPDialTimeout())
		if handshakeDeadline.After(messageDeadline) {
			handshakeDeadline = messageDeadline
		}
		conn.SetDeadline(handshakeDeadline)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			conn.Close()
			if ctxErr := ctx.Err(); ctxErr != nil {
				return fmt.Errorf("implicit TLS handshake: the send was cancelled: %w", ctxErr)
			}
			return fmt.Errorf("implicit TLS handshake failed: %w", err)
		}
		conn.SetDeadline(time.Time{})
		conn = tlsConn
	}

	smtpConn := newSMTPConnection(conn, ctx, getSMTPCommandTimeout(), messageDeadline)
	defer smtpConn.Close()

	// Read greeting (use multiline to handle RFC 5321 multi-line banners - issue #183)
	code, err := smtpConn.readGreeting()
	if err != nil {
		return err
	}
	if code != 220 {
		return fmt.Errorf("unexpected greeting code: %d", code)
	}

	// Send EHLO - use configured hostname, fall back to from-email domain, then SMTP host
	hostname := settings.EHLOHostname
	if hostname == "" {
		if idx := strings.LastIndex(from, "@"); idx >= 0 {
			hostname = from[idx+1:]
		}
	}
	if hostname == "" {
		hostname = settings.Host
	}
	code, ehloLines, err := smtpConn.sendCommandMultilineWithLines(fmt.Sprintf("EHLO %s", hostname))
	if err != nil {
		return err
	}
	if code != 250 {
		return fmt.Errorf("EHLO rejected with code %s", smtpReplyDetail(code, strings.Join(ehloLines, " ")))
	}
	// Advertised AUTH mechanisms. On STARTTLS connections this is replaced by the
	// post-TLS EHLO below, since many servers only advertise AUTH after STARTTLS.
	authMechs := parseAuthMechanisms(ehloLines)

	// STARTTLS if enabled (implicit-TLS connections are already encrypted)
	if settings.UseTLS && !implicitTLS {
		var startTLSResp string
		code, startTLSResp, err = smtpConn.sendCommand("STARTTLS")
		if err != nil {
			return err
		}
		if code != 220 {
			return fmt.Errorf("STARTTLS rejected with code %s", smtpReplyDetail(code, startTLSResp))
		}

		// Upgrade connection to TLS, bounding the handshake like the dial, by the
		// message deadline like every exchange, and by the send's context, whose
		// cancellation surfaces as the cancellation it is.
		tlsConn := tls.Client(conn, smtpTLSConfig(settings.Host))
		handshakeDeadline := time.Now().Add(getSMTPDialTimeout())
		if handshakeDeadline.After(messageDeadline) {
			handshakeDeadline = messageDeadline
		}
		conn.SetDeadline(handshakeDeadline)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return fmt.Errorf("TLS handshake: the send was cancelled: %w", ctxErr)
			}
			return fmt.Errorf("TLS handshake failed: %w", err)
		}
		conn.SetDeadline(time.Time{})

		// Replace connection with TLS connection
		smtpConn = newSMTPConnection(tlsConn, ctx, getSMTPCommandTimeout(), messageDeadline)
		defer smtpConn.Close()

		// Send EHLO again after TLS. Capabilities advertised here supersede the
		// pre-TLS set: many servers (including Azure Communication Services) only
		// advertise their AUTH mechanisms after STARTTLS.
		var tlsEhloLines []string
		code, tlsEhloLines, err = smtpConn.sendCommandMultilineWithLines(fmt.Sprintf("EHLO %s", hostname))
		if err != nil {
			return err
		}
		if code != 250 {
			return fmt.Errorf("EHLO after TLS rejected with code %s", smtpReplyDetail(code, strings.Join(tlsEhloLines, " ")))
		}
		authMechs = parseAuthMechanisms(tlsEhloLines)
	}

	// Authentication
	if settings.AuthType == "oauth2" {
		// OAuth2 XOAUTH2 authentication
		if oauth2Provider == nil {
			return fmt.Errorf("OAuth2 authentication requires a token provider")
		}

		accessToken, err := oauth2Provider.GetAccessToken(settings)
		if err != nil {
			return fmt.Errorf("failed to get OAuth2 token: %w", err)
		}

		// XOAUTH2 format: base64("user=" + email + "\x01auth=Bearer " + token + "\x01\x01")
		// Use the sender email (from) as the user, not settings.Username
		// This ensures emails are sent from the correct mailbox and stored in its Sent folder
		xoauth2String := fmt.Sprintf("user=%s\x01auth=Bearer %s\x01\x01", from, accessToken)
		encoded := base64.StdEncoding.EncodeToString([]byte(xoauth2String))

		code, response, err := smtpConn.sendCommandAs("AUTH XOAUTH2", fmt.Sprintf("AUTH XOAUTH2 %s", encoded))
		if err != nil {
			return err
		}
		if code != 235 {
			// Try refresh once if this looks like a token expiry (535)
			if code == 535 && oauth2Provider != nil {
				oauth2Provider.InvalidateCacheForSettings(settings)
				if newToken, retryErr := oauth2Provider.GetAccessToken(settings); retryErr == nil {
					retryXoauth2 := fmt.Sprintf("user=%s\x01auth=Bearer %s\x01\x01", from, newToken)
					retryEncoded := base64.StdEncoding.EncodeToString([]byte(retryXoauth2))
					if retryCode, _, retryErr := smtpConn.sendCommandAs("AUTH XOAUTH2", fmt.Sprintf("AUTH XOAUTH2 %s", retryEncoded)); retryErr == nil && retryCode == 235 {
						goto authComplete
					}
				}
			}
			// Decode error response for debugging (XOAUTH2 errors may be base64-encoded JSON)
			// The response may include an enhanced status code like "5.7.8 <base64>" so try both
			responseToTry := response
			if parts := strings.SplitN(response, " ", 2); len(parts) == 2 {
				responseToTry = parts[1] // Try the part after the status code
			}
			if decoded, decodeErr := base64.StdEncoding.DecodeString(responseToTry); decodeErr == nil && len(decoded) > 0 {
				return fmt.Errorf("XOAUTH2 authentication failed: %s", string(decoded))
			}
			// Also try the full response in case it's just base64
			if decoded, decodeErr := base64.StdEncoding.DecodeString(response); decodeErr == nil && len(decoded) > 0 {
				return fmt.Errorf("XOAUTH2 authentication failed: %s", string(decoded))
			}
			return fmt.Errorf("XOAUTH2 authentication failed with code: %d, response: %s", code, response)
		}
	authComplete:
	} else {
		// Basic authentication (default). Negotiate the mechanism from the AUTH
		// list the server advertised: prefer PLAIN, fall back to LOGIN for servers
		// that only support LOGIN such as Azure Communication Services.
		if settings.Username != "" && settings.Password != "" {
			switch {
			case authMechs["PLAIN"]:
				if err := smtpAuthPlain(smtpConn, settings.Username, settings.Password); err != nil {
					return err
				}
			case authMechs["LOGIN"]:
				if err := smtpAuthLogin(smtpConn, settings.Username, settings.Password); err != nil {
					return err
				}
			default:
				// No PLAIN/LOGIN advertised (or no AUTH line at all). Do not
				// blind-fire AUTH PLAIN: on a plaintext connection that would leak
				// credentials, and otherwise it only reproduces the opaque error
				// this negotiation exists to avoid. Fail with a diagnostic instead.
				return fmt.Errorf("SMTP server advertised no supported AUTH mechanism (PLAIN/LOGIN); offered: [%s]", strings.Join(sortedKeys(authMechs), " "))
			}
		}
	}

	// MAIL FROM - without any extensions (this is the key fix for issue #172)
	code, mailFromResp, err := smtpConn.sendCommand(fmt.Sprintf("MAIL FROM:<%s>", from))
	if err != nil {
		return err
	}
	if code != 250 {
		return fmt.Errorf("MAIL FROM rejected with code %s", smtpReplyDetail(code, mailFromResp))
	}

	// RCPT TO for each recipient
	for _, recipient := range to {
		if recipient == "" {
			continue
		}
		var rcptResp string
		code, rcptResp, err = smtpConn.sendCommand(fmt.Sprintf("RCPT TO:<%s>", recipient))
		if err != nil {
			// The exchange's own error names the stage and no address: it is what
			// the queue row's last_error and the log line keep, and an address
			// there is player data in a place that has no use for it.
			return err
		}
		if code != 250 && code != 251 {
			return fmt.Errorf("RCPT TO rejected for %s with code %s", recipient, smtpReplyDetail(code, rcptResp))
		}
	}

	// DATA
	var dataResp string
	code, dataResp, err = smtpConn.sendCommand("DATA")
	if err != nil {
		return err
	}
	if code != 354 {
		return fmt.Errorf("DATA rejected with code %s", smtpReplyDetail(code, dataResp))
	}

	// Send message body using textproto.DotWriter for automatic dot-stuffing
	// Per RFC 5321 Section 4.5.2, lines starting with a period must be escaped
	// by doubling the period. This prevents the SMTP server from stripping
	// leading periods or misinterpreting them as end-of-message markers.
	// The DotWriter handles this automatically and also sends the terminating
	// CRLF.CRLF sequence when Close() is called.
	// See: https://datatracker.ietf.org/doc/html/rfc5321#section-4.5.2
	if err := smtpConn.writeDotBody(msg); err != nil {
		return err
	}

	// Read response after DATA
	var sendResp string
	code, sendResp, err = smtpConn.readFinalReply()
	if err != nil {
		// The server has the whole message and may have taken it: whoever retries this
		// must be able to tell it from a send that never got that far.
		return fmt.Errorf("%w: %w", err, emailerror.ErrUnconfirmed)
	}
	if code != 250 {
		return fmt.Errorf("message rejected with code %s", smtpReplyDetail(code, sendResp))
	}

	// QUIT
	smtpConn.sendQuit()

	return nil
}

// smtpReplyDetail formats a rejection so the server's own explanation survives.
// The code comes first because status_info is stored truncated at 255 characters:
// whatever else is lost, the code has to reach the log. The text is bounded so one
// verbose server cannot crowd out the rest of the message.
func smtpReplyDetail(code int, response string) string {
	response = strings.TrimSpace(response)
	if response == "" {
		return fmt.Sprintf("%d", code)
	}
	// Cut on runes, not bytes. An SMTPUTF8 server answers in its own language, and a
	// byte slice through a multi-byte character yields invalid UTF-8 — which Postgres
	// refuses as a bind parameter, so the message-history upsert fails and the failed
	// recipient disappears from the logs entirely. The upsert only logs its errors.
	const maxDetail = 180
	if utf8.RuneCountInString(response) > maxDetail {
		response = string([]rune(response)[:maxDetail])
	}
	return fmt.Sprintf("%d: %s", code, response)
}

// SMTPService implements the domain.EmailProviderService interface for SMTP
type SMTPService struct {
	logger         logger.Logger
	oauth2Provider OAuth2TokenProvider
}

// NewSMTPService creates a new instance of SMTPService
func NewSMTPService(logger logger.Logger) *SMTPService {
	return &SMTPService{
		logger: logger,
	}
}

// NewSMTPServiceWithOAuth2 creates a new instance of SMTPService with OAuth2 support
func NewSMTPServiceWithOAuth2(logger logger.Logger, oauth2Provider OAuth2TokenProvider) *SMTPService {
	return &SMTPService{
		logger:         logger,
		oauth2Provider: oauth2Provider,
	}
}

// SetOAuth2Provider sets the OAuth2 token provider for the SMTP service
func (s *SMTPService) SetOAuth2Provider(provider OAuth2TokenProvider) {
	s.oauth2Provider = provider
}

// SendEmail sends an email using SMTP
func (s *SMTPService) SendEmail(ctx context.Context, request domain.SendEmailProviderRequest) error {
	// Validate the request
	if err := request.Validate(); err != nil {
		return fmt.Errorf("invalid request: %w", err)
	}

	if request.Provider.SMTP == nil {
		return fmt.Errorf("SMTP settings required")
	}

	smtpSettings := request.Provider.SMTP

	// Create and configure the message using go-mail for MIME composition
	msg := mail.NewMsg(mail.WithNoDefaultUserAgent())

	if err := msg.FromFormat(request.FromName, request.FromAddress); err != nil {
		return fmt.Errorf("invalid sender: %w", err)
	}
	if err := msg.To(request.To); err != nil {
		return fmt.Errorf("invalid recipient: %w", err)
	}

	// Collect all recipients for SMTP envelope
	recipients := []string{request.To}

	// Add CC recipients if specified (filter out empty strings)
	if len(request.EmailOptions.CC) > 0 {
		validCC := make([]string, 0, len(request.EmailOptions.CC))
		for _, ccAddr := range request.EmailOptions.CC {
			if ccAddr != "" {
				validCC = append(validCC, ccAddr)
			}
		}
		if len(validCC) > 0 {
			if err := msg.Cc(validCC...); err != nil {
				return fmt.Errorf("invalid CC recipients: %w", err)
			}
			recipients = append(recipients, validCC...)
		}
	}

	// Add BCC recipients if specified (filter out empty strings)
	if len(request.EmailOptions.BCC) > 0 {
		validBCC := make([]string, 0, len(request.EmailOptions.BCC))
		for _, bccAddr := range request.EmailOptions.BCC {
			if bccAddr != "" {
				validBCC = append(validBCC, bccAddr)
			}
		}
		if len(validBCC) > 0 {
			if err := msg.Bcc(validBCC...); err != nil {
				return fmt.Errorf("invalid BCC recipients: %w", err)
			}
			recipients = append(recipients, validBCC...)
		}
	}

	// Add Reply-To if specified
	if request.EmailOptions.ReplyTo != "" {
		if err := msg.ReplyTo(request.EmailOptions.ReplyTo); err != nil {
			return fmt.Errorf("invalid reply-to address: %w", err)
		}
	}

	// Add message ID tracking header
	msg.SetGenHeader("X-Message-ID", request.MessageID)

	// The same id as JSON metadata: UniOne copies X-Metadata into the delivery
	// events the sync job downloads, so the job can name the exact message
	// (POST /api/messages.ingestDeliveryEvents) instead of matching by address.
	// Harmless everywhere else. One line of valid JSON, no newlines to fold.
	if metadata, err := json.Marshal(map[string]string{"notifuse_message_id": request.MessageID}); err == nil {
		msg.SetGenHeader("X-Metadata", string(metadata))
	}

	// Add RFC-8058 List-Unsubscribe headers for one-click unsubscribe
	if request.EmailOptions.ListUnsubscribeURL != "" {
		msg.SetGenHeader("List-Unsubscribe", fmt.Sprintf("<%s>", request.EmailOptions.ListUnsubscribeURL))
		msg.SetGenHeader("List-Unsubscribe-Post", "List-Unsubscribe=One-Click")
	}

	// The Message-ID is the message's id in the sender's domain. A From go-mail cannot use for
	// it keeps go-mail's own, so the send is not refused for it.
	if messageID, ok := smtpMessageID(request.MessageID, request.FromAddress); ok {
		msg.SetGenHeader(mail.HeaderMessageID, messageID)
	}

	// UniOne and Maileroo wrap every link again and add their own pixel unless the email says
	// not to. Only an integration that was told to ("off", on a platform that has the header)
	// sends it; any other combination sends nothing and is not an error.
	if name, value, ok := request.Provider.ProviderTrackingHeader(); ok {
		msg.SetGenHeader(mail.Header(name), value)
	}

	msg.Subject(request.Subject)
	// The text beside the HTML: multipart/alternative, text first and HTML last as mail
	// clients expect. An HTML that has nothing to read goes alone, as it always did.
	if text := plainTextFromHTML(request.Content); text != "" {
		msg.SetBodyString(mail.TypeTextPlain, text)
		msg.AddAlternativeString(mail.TypeTextHTML, request.Content)
	} else {
		msg.SetBodyString(mail.TypeTextHTML, request.Content)
	}

	// Add attachments if specified
	for i, att := range request.EmailOptions.Attachments {
		// Decode base64 content
		content, err := att.DecodeContent()
		if err != nil {
			return fmt.Errorf("attachment %d: failed to decode content: %w", i, err)
		}

		// Prepare file options for go-mail
		var fileOpts []mail.FileOption

		// Set content type if provided
		if att.ContentType != "" {
			fileOpts = append(fileOpts, mail.WithFileContentType(mail.ContentType(att.ContentType)))
		}

		// Add attachment or embed inline
		if att.Disposition == "inline" {
			// For inline attachments, set Content-ID for HTML references.
			// Use the caller-provided content_id when present, else the filename.
			// RFC 2045 requires the header value to be wrapped in angle brackets
			// (Content-ID: <id>); go-mail writes the value verbatim and only adds
			// brackets itself when no Content-ID was set, so wrap it here. Strict
			// clients (Outlook desktop) won't resolve a bracket-less Content-ID.
			contentID := att.EffectiveContentID()
			fileOpts = append(fileOpts, mail.WithFileContentID("<"+contentID+">"))
			if err := msg.EmbedReader(att.Filename, bytes.NewReader(content), fileOpts...); err != nil {
				return fmt.Errorf("attachment %d: failed to embed inline: %w", i, err)
			}
		} else {
			if err := msg.AttachReader(att.Filename, bytes.NewReader(content), fileOpts...); err != nil {
				return fmt.Errorf("attachment %d: failed to attach: %w", i, err)
			}
		}
	}

	// Write the composed message to a buffer
	var buf bytes.Buffer
	if _, err := msg.WriteTo(&buf); err != nil {
		return fmt.Errorf("failed to write message: %w", err)
	}

	// Send using native net/smtp (avoids BODY=8BITMIME extension issues - fix for issue #172)
	// Use sendRawEmailWithSettings for OAuth2 support
	if err := sendRawEmailWithSettings(
		ctx,
		smtpSettings,
		request.FromAddress,
		recipients,
		buf.Bytes(),
		s.oauth2Provider,
	); err != nil {
		return fmt.Errorf("failed to send email: %w", err)
	}

	return nil
}
