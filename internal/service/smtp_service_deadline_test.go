package service

import (
	"bufio"
	"context"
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
// stage: "greeting" never sends its banner; "mail" answers EHLO and then never
// replies to MAIL FROM; "rcpt" replies to MAIL FROM and then never to RCPT TO;
// "body" answers DATA with 354 and then stops reading (the sender's body write
// fills the socket and waits); "final" reads the whole body and then never sends
// the final reply.
type hangSMTPServer struct {
	listener net.Listener
	stage    string
}

func startHangSMTPServer(t *testing.T, stage string) *hangSMTPServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := &hangSMTPServer{listener: listener, stage: stage}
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
	reply := func(line string) { fmt.Fprintf(conn, "%s\r\n", line) }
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
			reply("250-hang.test")
			reply("250 8BITMIME")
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
	// Every stage of the conversation gets the same short deadline, so the test
	// waits no longer than it for the send to give up.
	t.Setenv("SMTP_COMMAND_TIMEOUT", "300ms")
	t.Setenv("SMTP_MESSAGE_TIMEOUT", "3s")

	for _, stage := range []string{"greeting", "mail", "rcpt", "body", "final"} {
		t.Run(stage, func(t *testing.T) {
			server := startHangSMTPServer(t, stage)
			settings := &domain.SMTPSettings{Host: "127.0.0.1", Port: server.Port()}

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

			require.Error(t, err, "the hung server refused nothing: the send failed on its own deadline")
			assert.Less(t, time.Since(started), 5*time.Second, "the deadline failed the send, not the test")

			// The failure is a retry: a hung server is the provider's condition, not
			// the recipient's, so the queue retries the row rather than bouncing or
			// giving up on it.
			classified := emailerror.NewClassifier().Classify(err, domain.EmailProviderKindSMTP)
			require.NotNil(t, classified)
			assert.True(t, classified.Retryable, "a hung server is retried, not bounced: %v", err)
			assert.Equal(t, emailerror.ErrorTypeProvider, classified.Type, "and it is the provider that is blamed: %v", err)

			// The failure says the timeout and names no address: it is what the queue
			// row's last_error and the log line keep.
			assert.Contains(t, err.Error(), "timed out", "the failure says the timeout: %v", err)
			assert.NotContains(t, err.Error(), "recipient@example.com", "the failure names no recipient: %v", err)
			assert.NotContains(t, err.Error(), "sender@example.com", "the failure names no sender: %v", err)
		})
	}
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
	require.Error(t, err)
	assert.Less(t, time.Since(started), 5*time.Second, "the message deadline failed the send, not the test")
	assert.Contains(t, err.Error(), "timed out", "the failure says the timeout: %v", err)
}