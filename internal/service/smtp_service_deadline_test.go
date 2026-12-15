package service

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/emailerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A relay that stops answering once the connection is up — it hangs its banner, it
// answers one command and then nothing, it accepts a message and never reads it —
// held the send for ever before the deadlines: only the dial and the TLS handshake
// had one, and everything after them waited for the server to speak, holding the
// integration's only SMTP lane slot with it (SMTP send concurrency is one). These
// tests run the raw SMTP client against a real TCP stand-in that hangs at each
// stage and pin what has to hold: the send fails within its deadline, with a
// retryable provider error and no address in the failure.

// hangSMTPServer is a real TCP SMTP stand-in that stops answering at a chosen
// stage: "greeting" never sends its banner; "ehlo" sends it and never answers
// EHLO; "auth" advertises AUTH and never answers it; "starttls" advertises
// STARTTLS and never answers it; "mail" answers EHLO and then never replies to
// MAIL FROM; "rcpt" replies to MAIL FROM and then never to RCPT TO; "body"
// answers DATA with 354 and then stops reading (the sender's body write fills
// the socket and waits); "final" reads the whole body and then never sends the
// final reply; "quit" answers everything and then never the QUIT.
//
// delay, when set, slows every reply by it: a server that is slow but alive,
// which no single exchange's deadline refuses but a whole conversation may
// outlast.
type hangSMTPServer struct {
	listener net.Listener
	stage    string
	delay    time.Duration
}

func startHangSMTPServer(t *testing.T, stage string) *hangSMTPServer {
	t.Helper()
	return startDelayedHangSMTPServer(t, stage, 0)
}

// startDelayedHangSMTPServer is startHangSMTPServer with every reply slowed by
// delay: a server that is slow but alive, which no single exchange's deadline
// refuses but a whole conversation may outlast.
func startDelayedHangSMTPServer(t *testing.T, stage string, delay time.Duration) *hangSMTPServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := &hangSMTPServer{listener: listener, stage: stage, delay: delay}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go server.serve(conn)
		}
	}()
	t.Cleanup(func() { listener.Close() })
	return server
}

func (s *hangSMTPServer) Port() int { return s.listener.Addr().(*net.TCPAddr).Port }

func (s *hangSMTPServer) serve(conn net.Conn) {
	defer conn.Close()
	hang := func() { <-make(chan struct{}) }
	reply := func(line string) {
		if s.delay > 0 {
			time.Sleep(s.delay)
		}
		fmt.Fprintf(conn, "%s\r\n", line)
	}
	if s.stage == "greeting" {
		hang()
	}
	reply("220 hang.test ESMTP")
	reader := bufio.NewReader(conn)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		command := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(command, "EHLO "), strings.HasPrefix(command, "HELO "):
			if s.stage == "ehlo" {
				hang()
			}
			reply("250-hang.test")
			switch s.stage {
			case "auth":
				reply("250 AUTH PLAIN LOGIN")
			case "starttls":
				reply("250-STARTTLS")
				reply("250 HELP")
			default:
				reply("250 8BITMIME")
			}
		case command == "STARTTLS":
			if s.stage == "starttls" {
				hang()
			}
			reply("220 ready to start TLS")
		case strings.HasPrefix(command, "AUTH"):
			if s.stage == "auth" {
				hang()
			}
			reply("235 ok")
		case strings.HasPrefix(command, "MAIL FROM:"):
			if s.stage == "mail" {
				hang()
			}
			reply("250 ok")
		case strings.HasPrefix(command, "RCPT TO:"):
			if s.stage == "rcpt" {
				hang()
			}
			reply("250 ok")
		case command == "DATA":
			reply("354 go ahead")
			if s.stage == "body" {
				hang()
			}
			for {
				body, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				if body == ".\r\n" {
					break
				}
			}
			if s.stage == "final" {
				hang()
			}
			reply("250 queued")
		case command == "QUIT":
			if s.stage == "quit" {
				hang()
			}
			reply("221 bye")
			return
		default:
			return
		}
	}
}

// hangTestMessage is the message the deadline tests send: enough of a real one that
// every stage of the conversation is reached.
var hangTestMessage = []byte("From: sender@example.com\r\nTo: recipient@example.com\r\n" +
	"Subject: the deadline tests\r\nContent-Type: text/html\r\n\r\n<html><body>a body</body></html>")

// hangBodyMessage is the message whose write blocks: larger than any socket
// buffer, so a server that stops reading leaves the sender's write waiting.
var hangBodyMessage = func() []byte {
	longLine := strings.Repeat("a", 76) + "\r\n"
	body := strings.Repeat(longLine, 200*1024) // ~15 MB
	return append([]byte("From: sender@example.com\r\nSubject: big\r\n\r\n"), []byte(body)...)
}()

func TestSendRawEmailWithSettings_HangsFailWithinTheDeadline(t *testing.T) {
	sendToAServerHungAtEveryStage(t)
}

// How long each send took to fail on its deadline: a wall-clock bound, so it runs alone on request
// (the cost-tests switch). That every send fails with the timeout, as a retry of the provider's, is
// checked in TestSendRawEmailWithSettings_HangsFailWithinTheDeadline.
func TestSendRawEmailWithSettings_HangsFailWithinTheDeadline_Timing(t *testing.T) {
	requireCostTests(t)
	runs := sendToAServerHungAtEveryStage(t)
	for _, run := range runs {
		t.Logf("a server hung at %q: the send failed after %s (bound: under 5s)", run.stage, run.took)
	}
	for _, run := range runs {
		assert.Less(t, run.took, 5*time.Second, "%s: the deadline failed the send, not the test", run.stage)
	}
}

// hungSend is how long the send to a server hung at one stage took to fail.
type hungSend struct {
	stage string
	took  time.Duration
}

// sendToAServerHungAtEveryStage sends to a server that stops answering at each stage in turn, checks
// that each send fails on its own deadline as a retry of the provider's, and says how long each took.
func sendToAServerHungAtEveryStage(t *testing.T) []hungSend {
	t.Helper()
	// Every stage of the conversation gets the same short deadline, so the test
	// waits no longer than it for the send to give up.
	t.Setenv("SMTP_COMMAND_TIMEOUT", "300ms")
	t.Setenv("SMTP_MESSAGE_TIMEOUT", "3s")

	var runs []hungSend
	for _, stage := range []string{"greeting", "ehlo", "auth", "starttls", "mail", "rcpt", "body", "final"} {
		t.Run(stage, func(t *testing.T) {
			server := startHangSMTPServer(t, stage)
			settings := &domain.SMTPSettings{Host: "127.0.0.1", Port: server.Port()}
			switch stage {
			case "auth":
				settings.Username, settings.Password = "user", "pass"
			case "starttls":
				settings.UseTLS = true
			}

			msg := hangTestMessage
			if stage == "body" {
				msg = hangBodyMessage
			}

			// The send is run with the test's own outer bound as well, so a regression
			// that waits for the server speaks in the failure and not in a hung test:
			// on the old code, with no deadline past the dial, this is the timeout
			// that fired.
			done := make(chan error, 1)
			started := time.Now()
			go func() {
				done <- sendRawEmailWithSettings(context.Background(), settings,
					"sender@example.com", []string{"recipient@example.com"}, msg, nil)
			}()
			var err error
			select {
			case err = <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("the send is still blocked ten seconds later: a server that stops answering holds the send for ever")
			}

			took := time.Since(started)
			runs = append(runs, hungSend{stage: stage, took: took})

			require.Error(t, err, "the hung server refused nothing: the send failed on its own deadline")

			// The failure is a retry: a hung server is the provider's condition, not
			// the recipient's, so the queue retries the row rather than bouncing or
			// giving up on it.
			classified := emailerror.NewClassifier().Classify(err, domain.EmailProviderKindSMTP)
			require.NotNil(t, classified)
			assert.True(t, classified.Retryable, "a hung server is retried, not bounced: %v", err)
			assert.Equal(t, emailerror.ErrorTypeProvider, classified.Type, "and it is the provider that is blamed: %v", err)

			// The failure says the timeout and names no address: it is what the queue
			// row's last_error and the log line keep. The final reply is the one
			// exchange whose own patience outlasts the message deadline of this test,
			// so there it is the message cap that is named.
			expected := "timed out"
			if stage == "final" {
				expected = "message deadline reached"
			}
			// Only there had the server the whole message, so only that retry can arrive twice.
			assert.Equal(t, stage == "final", errors.Is(err, emailerror.ErrUnconfirmed))
			assert.Contains(t, err.Error(), expected, "the failure says the timeout: %v", err)
			assert.NotContains(t, err.Error(), "recipient@example.com", "the failure names no recipient: %v", err)
			assert.NotContains(t, err.Error(), "sender@example.com", "the failure names no sender: %v", err)
		})
	}
	return runs
}

func TestSendRawEmailWithSettings_CancelledSendDoesNotWaitForTheServer(t *testing.T) {
	// A command timeout long enough that only the cancellation can end the send: a
	// stop that has waited out its shutdown grace must not wait for the next
	// deadline, which on a hung server never comes by itself.
	t.Setenv("SMTP_COMMAND_TIMEOUT", "30s")
	t.Setenv("SMTP_MESSAGE_TIMEOUT", "60s")

	server := startHangSMTPServer(t, "greeting")
	settings := &domain.SMTPSettings{Host: "127.0.0.1", Port: server.Port()}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- sendRawEmailWithSettings(ctx, settings,
			"sender@example.com", []string{"recipient@example.com"}, hangTestMessage, nil)
	}()

	time.Sleep(200 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cancelled", "the failure is the cancellation, not a timeout: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the cancelled send is still blocked: cancellation must not wait for the next deadline")
	}
}

func TestSendRawEmailWithSettings_TheMessageDeadlineCapsTheConversation(t *testing.T) {
	sendUnderAMessageDeadlineToAHungServer(t)
}

// How long the send took to fail at the message deadline: a wall-clock bound, so it runs alone on request
// (the cost-tests switch). That it fails naming the cap is checked in
// TestSendRawEmailWithSettings_TheMessageDeadlineCapsTheConversation.
func TestSendRawEmailWithSettings_TheMessageDeadlineCapsTheConversation_Timing(t *testing.T) {
	requireCostTests(t)
	took := sendUnderAMessageDeadlineToAHungServer(t)
	t.Logf("a message deadline of 400ms against a server that never greets: the send failed after %s (bound: under 5s)", took)
	assert.Less(t, took, 5*time.Second, "the message deadline failed the send, not the test")
}

// sendUnderAMessageDeadlineToAHungServer sends to a server that never greets, under a message deadline of
// 400ms, checks the failure names the cap, and returns how long the send took.
func sendUnderAMessageDeadlineToAHungServer(t *testing.T) time.Duration {
	t.Helper()
	// A command timeout the hung server would be waited out on, capped by a message
	// deadline far shorter: the exchange fails at the message deadline, so a
	// conversation of many exchanges cannot outlast its message either.
	t.Setenv("SMTP_COMMAND_TIMEOUT", "30s")
	t.Setenv("SMTP_MESSAGE_TIMEOUT", "400ms")

	server := startHangSMTPServer(t, "greeting")
	settings := &domain.SMTPSettings{Host: "127.0.0.1", Port: server.Port()}

	started := time.Now()
	err := sendRawEmailWithSettings(context.Background(), settings,
		"sender@example.com", []string{"recipient@example.com"}, hangTestMessage, nil)
	took := time.Since(started)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "message deadline reached", "the failure names the cap that fired, not a command timeout that did not: %v", err)
	return took
}

// TestSendRawEmailWithSettings_AMessageCapOnASlowButLiveServer pins the cumulative
// side of the message deadline: a server that answers everything, never stalling any
// single exchange past its own deadline, but always slower than the message cap adds
// up to. The send must fail at the cap and say so — not at a command timeout, which
// no exchange reached.
func TestSendRawEmailWithSettings_AMessageCapOnASlowButLiveServer(t *testing.T) {
	sendUnderAMessageCapToASlowButLiveServer(t)
}

// How long the send took to fail at the message cap: a wall-clock bound, so it runs alone on request
// (the cost-tests switch). That it fails at the cap, not at a command timeout, as a retry, is checked in
// TestSendRawEmailWithSettings_AMessageCapOnASlowButLiveServer.
func TestSendRawEmailWithSettings_AMessageCapOnASlowButLiveServer_Timing(t *testing.T) {
	requireCostTests(t)
	took := sendUnderAMessageCapToASlowButLiveServer(t)
	t.Logf("a message cap of 600ms against a server that answers every command after 150ms: the send failed after %s (bound: under 5s)", took)
	assert.Less(t, took, 5*time.Second, "the message deadline failed the send, not the test")
}

// sendUnderAMessageCapToASlowButLiveServer sends under a message cap of 600ms to a server that answers every
// command after 150ms, checks the cap is what fired and that the failure is a retry, and returns how long
// the send took.
func sendUnderAMessageCapToASlowButLiveServer(t *testing.T) time.Duration {
	t.Helper()
	// Every reply arrives within the command timeout; the conversation as a whole
	// outlasts the message cap.
	t.Setenv("SMTP_COMMAND_TIMEOUT", "1s")
	t.Setenv("SMTP_MESSAGE_TIMEOUT", "600ms")

	server := startDelayedHangSMTPServer(t, "", 150*time.Millisecond)
	settings := &domain.SMTPSettings{Host: "127.0.0.1", Port: server.Port()}

	started := time.Now()
	err := sendRawEmailWithSettings(context.Background(), settings,
		"sender@example.com", []string{"recipient@example.com"}, hangTestMessage, nil)
	took := time.Since(started)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "message deadline reached", "the cumulative cap is what fired: %v", err)
	assert.NotContains(t, err.Error(), "after 1s", "no single exchange stalled for its own deadline: %v", err)

	classified := emailerror.NewClassifier().Classify(err, domain.EmailProviderKindSMTP)
	require.NotNil(t, classified)
	assert.True(t, classified.Retryable, "a slow server is retried, not bounced: %v", err)
	assert.Equal(t, emailerror.ErrorTypeProvider, classified.Type, "and it is the provider that is blamed: %v", err)
	return took
}

// TestSMTPTimeoutEnvironmentFallbacks pins that a non-positive timeout in the
// environment is a misconfiguration, not a request for no deadline at all: the
// dial-and-command timeout of 0 the old code accepted turned every exchange
// deadline off, and the whole point of the deadlines is that they cannot be off.
func TestSMTPTimeoutEnvironmentFallbacks(t *testing.T) {
	for _, env := range []string{"SMTP_COMMAND_TIMEOUT", "SMTP_MESSAGE_TIMEOUT"} {
		defaults := map[string]time.Duration{
			"SMTP_COMMAND_TIMEOUT": 30 * time.Second,
			"SMTP_MESSAGE_TIMEOUT": 120 * time.Second,
		}
		getter := map[string]func() time.Duration{
			"SMTP_COMMAND_TIMEOUT": getSMTPCommandTimeout,
			"SMTP_MESSAGE_TIMEOUT": getSMTPMessageTimeout,
		}
		t.Run(env, func(t *testing.T) {
			for _, value := range []string{"0", "0s", "-5s"} {
				t.Setenv(env, value)
				assert.Equal(t, defaults[env], getter[env](),
					"%s=%s falls back to the default: no deadline at all is not on offer", env, value)
			}
			t.Setenv(env, "45s")
			assert.Equal(t, 45*time.Second, getter[env](), "a positive override is honoured")
			t.Setenv(env, "not-a-duration")
			assert.Equal(t, defaults[env], getter[env](), "an unparseable value falls back to the default")
		})
	}
}

// dripBodyMessage is a body of about 2 MB: more than any socket buffer, so a server
// that does not keep reading leaves the sender's write waiting.
var dripBodyMessage = func() []byte {
	longLine := strings.Repeat("a", 76) + "\r\n"
	body := strings.Repeat(longLine, 26*1024) // ~2 MB
	return []byte("From: sender@example.com\r\nTo: recipient@example.com\r\nSubject: big\r\n\r\n" + body)
}()

// dripSMTPServer reads a large DATA body at a steady, slow pace: slower than the
// command timeout covers for the whole body, but never idle for even a fraction of
// it. stall stops reading after the first chunk instead.
type dripSMTPServer struct {
	listener  net.Listener
	chunk     int
	pause     time.Duration
	stall     bool
	completed bool
}

func startDripSMTPServer(t *testing.T, chunk int, pause time.Duration, stall bool) *dripSMTPServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := &dripSMTPServer{listener: listener, chunk: chunk, pause: pause, stall: stall}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go server.serve(conn)
		}
	}()
	t.Cleanup(func() { listener.Close() })
	return server
}

func (s *dripSMTPServer) Port() int { return s.listener.Addr().(*net.TCPAddr).Port }

// Completed reports whether a full body, terminating dot included, was read.
func (s *dripSMTPServer) Completed() bool { return s.completed }

func (s *dripSMTPServer) serve(conn net.Conn) {
	defer conn.Close()
	reply := func(line string) { fmt.Fprintf(conn, "%s\r\n", line) }
	reply("220 drip.test ESMTP")
	reader := bufio.NewReader(conn)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		command := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(command, "EHLO "), strings.HasPrefix(command, "HELO "):
			reply("250-drip.test")
			reply("250 8BITMIME")
		case strings.HasPrefix(command, "MAIL FROM:"), strings.HasPrefix(command, "RCPT TO:"):
			reply("250 ok")
		case command == "DATA":
			reply("354 go ahead")
			buf := make([]byte, s.chunk)
			var tail []byte
			for {
				n, err := reader.Read(buf)
				if err != nil {
					return
				}
				tail = append(tail, buf[:n]...)
				if len(tail) > 5 {
					tail = tail[len(tail)-5:]
				}
				if s.stall {
					<-make(chan struct{})
				}
				if string(tail) == "\r\n.\r\n" {
					break
				}
				if s.pause > 0 {
					time.Sleep(s.pause)
				}
			}
			s.completed = true
			reply("250 queued")
		case command == "QUIT":
			reply("221 bye")
			return
		default:
			return
		}
	}
}

// TestSendRawEmailWithSettings_SlowButSteadyBodySucceeds pins the body deadline's
// shape: one deadline for the whole DATA body failed a 2 MB body on a relay that
// reads it slowly but steadily — big attachments on slow relays, permanently. The
// body is bounded by progress instead: each chunk that goes out re-arms the
// patience, and only the message deadline caps the total.
func TestSendRawEmailWithSettings_SlowButSteadyBodySucceeds(t *testing.T) {
	sendASlowButSteadyBody(t)
}

// How long the slow body took: a wall-clock bound, so it runs alone on request (the cost-tests switch). It is the
// guard that the body took longer than one exchange's patience, so that the test exercises what it means to.
// That the whole body arrives is checked in TestSendRawEmailWithSettings_SlowButSteadyBodySucceeds.
func TestSendRawEmailWithSettings_SlowButSteadyBodySucceeds_Timing(t *testing.T) {
	requireCostTests(t)
	took := sendASlowButSteadyBody(t)
	t.Logf("a 2 MB body read in 64 kB chunks, 50ms apart, with an idle patience of 400ms: the send took %s (bound: over 400ms)", took)
	assert.Greater(t, took, 400*time.Millisecond, "the body took longer than one exchange's patience: the test exercised what it means to")
}

// sendASlowButSteadyBody sends a 2 MB body to a relay that reads it slowly but steadily, checks that the
// whole body, terminating dot included, arrived and that the send succeeded, and returns how long it took.
func sendASlowButSteadyBody(t *testing.T) time.Duration {
	t.Helper()
	// An idle patience far shorter than the body takes altogether on this server:
	// only progress, not total time, can keep the write alive.
	t.Setenv("SMTP_COMMAND_TIMEOUT", "400ms")
	t.Setenv("SMTP_MESSAGE_TIMEOUT", "30s")

	server := startDripSMTPServer(t, 64*1024, 50*time.Millisecond, false)
	settings := &domain.SMTPSettings{Host: "127.0.0.1", Port: server.Port()}

	started := time.Now()
	err := sendRawEmailWithSettings(context.Background(), settings,
		"sender@example.com", []string{"recipient@example.com"}, dripBodyMessage, nil)
	took := time.Since(started)
	require.NoError(t, err, "a relay that keeps reading, however slowly, gets the whole body: %v", err)
	assert.True(t, server.Completed(), "the terminating dot arrived")
	return took
}

// TestSendRawEmailWithSettings_StalledBodyStillTimesOut is the other side of the
// progress deadline: a relay that reads a little and then stops is refused within
// one idle period, not waited on for the whole message deadline. The body is the
// big one on purpose: it has to outlast the socket buffers, or the sender's writes
// all complete into them and it is the final reply, not the stalled write, that
// waits.
func TestSendRawEmailWithSettings_StalledBodyStillTimesOut(t *testing.T) {
	sendABodyToARelayThatStalls(t)
}

// How long the send took to fail on the stalled body: a wall-clock bound, so it runs alone on request
// (the cost-tests switch). That it fails with the timeout and the body never completes is checked in
// TestSendRawEmailWithSettings_StalledBodyStillTimesOut.
func TestSendRawEmailWithSettings_StalledBodyStillTimesOut_Timing(t *testing.T) {
	requireCostTests(t)
	took := sendABodyToARelayThatStalls(t)
	t.Logf("a relay that stops reading after the first chunk, with an idle patience of 300ms: the send failed after %s (bound: under 5s)", took)
	assert.Less(t, took, 5*time.Second, "the idle deadline failed the send, not the test")
}

// sendABodyToARelayThatStalls sends the big body to a relay that reads one chunk and stops, checks that the
// send fails with the timeout and that the body never completed, and returns how long the send took.
func sendABodyToARelayThatStalls(t *testing.T) time.Duration {
	t.Helper()
	t.Setenv("SMTP_COMMAND_TIMEOUT", "300ms")
	t.Setenv("SMTP_MESSAGE_TIMEOUT", "30s")

	server := startDripSMTPServer(t, 64*1024, 0, true)
	settings := &domain.SMTPSettings{Host: "127.0.0.1", Port: server.Port()}

	started := time.Now()
	err := sendRawEmailWithSettings(context.Background(), settings,
		"sender@example.com", []string{"recipient@example.com"}, hangBodyMessage, nil)
	took := time.Since(started)
	require.Error(t, err, "a relay that stops reading mid-body does not get to hold the send")
	assert.Contains(t, err.Error(), "timed out", "the failure says the timeout: %v", err)
	assert.False(t, server.Completed())
	return took
}

// TestSendRawEmailWithSettings_QuitHasAShortBoundAndNeverFailsTheSend pins the end
// of the conversation: the message was accepted before QUIT is sent, so nothing
// QUIT can do — least of all a server that does not answer it — fails the send, and
// the patience for the reply is seconds, not a command timeout, so a silent goodbye
// does not hold the integration's SMTP lane.
func TestSendRawEmailWithSettings_QuitHasAShortBoundAndNeverFailsTheSend(t *testing.T) {
	sendToAServerThatDoesNotAnswerQuit(t)
}

// How long the send took with a QUIT that is never answered: a wall-clock bound, so it runs alone on request
// (the cost-tests switch). That the send succeeds all the same is checked in
// TestSendRawEmailWithSettings_QuitHasAShortBoundAndNeverFailsTheSend.
func TestSendRawEmailWithSettings_QuitHasAShortBoundAndNeverFailsTheSend_Timing(t *testing.T) {
	requireCostTests(t)
	took := sendToAServerThatDoesNotAnswerQuit(t)
	t.Logf("a QUIT bound of 200ms against a server that never answers QUIT: the send took %s (bound: under 5s)", took)
	assert.Less(t, took, 5*time.Second, "the send did not wait a command timeout for the QUIT reply")
}

// sendToAServerThatDoesNotAnswerQuit sends to a server that accepts the message and never answers QUIT,
// with a QUIT bound of 200ms, checks that the send succeeds, and returns how long it took.
func sendToAServerThatDoesNotAnswerQuit(t *testing.T) time.Duration {
	t.Helper()
	t.Setenv("SMTP_COMMAND_TIMEOUT", "30s")
	t.Setenv("SMTP_MESSAGE_TIMEOUT", "60s")

	prev := smtpQuitTimeout
	smtpQuitTimeout = 200 * time.Millisecond
	t.Cleanup(func() { smtpQuitTimeout = prev })

	server := startHangSMTPServer(t, "quit")
	settings := &domain.SMTPSettings{Host: "127.0.0.1", Port: server.Port()}

	started := time.Now()
	err := sendRawEmailWithSettings(context.Background(), settings,
		"sender@example.com", []string{"recipient@example.com"}, hangTestMessage, nil)
	took := time.Since(started)
	require.NoError(t, err, "the message was accepted: an unanswered QUIT cannot fail the send")
	return took
}
