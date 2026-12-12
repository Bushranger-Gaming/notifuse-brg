//go:build integration
// +build integration

package integration

import (
	"bufio"
	"context"
	"database/sql"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A relay that stops answering once the connection is up — it hangs its banner, or it
// answers one command and then nothing — holds the send for ever if nothing bounds the
// exchange: only the dial and the TLS handshake have deadlines, and everything after
// them waits for the server to speak. The SMTP lane holds one slot at a time
// (SMTPSendConcurrency default 1), so the send in flight also holds the integration's
// whole round: the queued rows behind it wait for as long as the hung server pleases.
//
// These tests run the real worker against PostgreSQL and a real TCP SMTP stand-in that
// hangs its first connection and serves the ones after it, and pin what has to hold:
//
//   - the hung send fails as a retry, within its command deadline, not as a permanent
//     failure or a bounce: the row keeps its attempts and its retry date, and its last
//     error says the timeout and no address;
//   - the lane keeps sending: the row behind the hung one goes out through the same
//     integration.

// hangingSMTP is a real TCP SMTP server whose first connection hangs right after the
// connection is accepted — no banner, nothing — and whose later connections are served
// a complete SMTP transaction.
type hangingSMTP struct {
	listener net.Listener
	conns    atomic.Int64
	served   atomic.Int64

	mu    sync.Mutex
	bound []net.Conn
}

func startHangingSMTP(t *testing.T) *hangingSMTP {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := &hangingSMTP{listener: listener}
	t.Cleanup(func() {
		listener.Close()
		server.mu.Lock()
		for _, conn := range server.bound {
			conn.Close()
		}
		server.mu.Unlock()
	})
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			server.mu.Lock()
			server.bound = append(server.bound, conn)
			server.mu.Unlock()
			go server.serve(conn)
		}
	}()
	return server
}

func (s *hangingSMTP) Port() int { return s.listener.Addr().(*net.TCPAddr).Port }

func (s *hangingSMTP) serve(conn net.Conn) {
	defer conn.Close()
	if s.conns.Add(1) == 1 {
		// The first connection hangs: accepted, and then nothing, for as long as the
		// test runs — exactly like a relay that has stopped answering.
		<-make(chan struct{})
	}
	s.served.Add(1)
	reply := func(line string) { fmt.Fprintf(conn, "%s\r\n", line) }
	reply("220 hanging.test ESMTP")
	reader := bufio.NewReader(conn)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		command := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(command, "EHLO "), strings.HasPrefix(command, "HELO "):
			reply("250-hanging.test")
			reply("250 8BITMIME")
		case strings.HasPrefix(command, "MAIL FROM:"):
			reply("250 ok")
		case strings.HasPrefix(command, "RCPT TO:"):
			reply("250 ok")
		case command == "DATA":
			reply("354 go ahead")
			for {
				body, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				if body == ".\r\n" {
					break
				}
			}
			reply("250 queued")
		case command == "QUIT":
			reply("221 bye")
			return
		default:
			reply("503 5.5.1 unexpected")
		}
	}
}

func TestEmailQueueLaneSurvivesAHangingSMTPServer(t *testing.T) {
	testutil.SkipIfShort(t)

	// The deadline these tests need: short, so the round the hung send belongs to
	// does not wait a real one out. The old code reads none of it, which is the point.
	deadline := "800ms"
	require.NoError(t, os.Setenv("SMTP_COMMAND_TIMEOUT", deadline))
	t.Cleanup(func() { os.Unsetenv("SMTP_COMMAND_TIMEOUT") })

	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()
	factory := suite.DataFactory
	ctx := context.Background()

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))
	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	hanger := startHangingSMTP(t)
	integration, err := factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind:    domain.EmailProviderKindSMTP,
		Senders: resendSenders(),
		SMTP: &domain.SMTPSettings{
			Host: "127.0.0.1", Port: hanger.Port(),
			// No credentials: the client sends no AUTH, so the stand-in does not serve it.
		},
		RateLimitPerMinute: 6000,
	}))
	require.NoError(t, err)

	queueRepo := suite.ServerManager.GetApp().GetEmailQueueRepository()
	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()
	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(workerCtx))

	sourceID := "smtp-deadline-" + testutil.GenerateRandomString(8)

	// The row that hangs the lane is the oldest, so it is fetched and dispatched
	// first; the row behind it is free.
	hungRecipient := strings.ToLower("hung-" + testutil.GenerateRandomString(8)) + "@example.com"
	hung := testutil.CreateTestEmailQueueEntry(integration.ID, hungRecipient, sourceID, domain.EmailQueueSourceBroadcast)
	require.NoError(t, queueRepo.Enqueue(ctx, workspace.ID, []*domain.EmailQueueEntry{hung}))
	nextRecipient := strings.ToLower("next-" + testutil.GenerateRandomString(8)) + "@example.com"
	next := testutil.CreateTestEmailQueueEntry(integration.ID, nextRecipient, sourceID, domain.EmailQueueSourceBroadcast)
	require.NoError(t, queueRepo.Enqueue(ctx, workspace.ID, []*domain.EmailQueueEntry{next}))
	_, err = db.Exec(`UPDATE email_queue SET created_at = NOW() - INTERVAL '1 minute' WHERE id = $1`, hung.ID)
	require.NoError(t, err)

	// The row behind the hung one goes out through the same integration: the lane is
	// not held by the send that timed out. On the old code this is the line that
	// fails — the send never returns, the slot never goes back, and nothing is sent.
	var sent historyState
	testutil.WaitForCondition(t, func() bool {
		sent = readHistoryState(t, db, next.MessageID)
		return sent.Found && sent.SentAt.After(time.Now().Add(-time.Minute)) && sent.FailedAt == nil
	}, 30*time.Second, "the row behind the hung one to be sent")
	assert.Nil(t, sent.StatusInfo, "the send that went out recorded no failure")

	// The hung row failed as a retry: within the deadline, with its attempts kept,
	// a retry date to come back at, and its last error naming the timeout and no
	// address.
	var failed struct {
		Status      string
		Attempts    int
		LastError   sql.NullString
		NextRetryAt sql.NullTime
	}
	testutil.WaitForCondition(t, func() bool {
		row := db.QueryRow(`
			SELECT status, attempts, last_error, next_retry_at FROM email_queue WHERE id = $1`, hung.ID)
		row.Scan(&failed.Status, &failed.Attempts, &failed.LastError, &failed.NextRetryAt)
		return failed.Status == string(domain.EmailQueueStatusFailed)
	}, 30*time.Second, "the hung row to fail as a retry")
	assert.Equal(t, 1, failed.Attempts, "one attempt is spent: the one that timed out")
	require.True(t, failed.LastError.Valid)
	assert.Contains(t, failed.LastError.String, "timed out", "the failure says what happened")
	assert.NotContains(t, failed.LastError.String, hungRecipient, "and names no address")
	assert.NotContains(t, failed.LastError.String, nextRecipient)
	assert.True(t, failed.NextRetryAt.Valid, "a retry date brings the row back")
	assert.True(t, failed.NextRetryAt.Time.After(time.Now()), "not due at once: the retry path's backoff")

	// The send that went out really did go through this server: the lane sent the
	// next row after the hung one failed on its deadline. (The hung row's own retry
	// connects again, and hangs again, which is the queue's normal retry doing its
	// work — how many connections it makes is the retry's business, not this test's.)
	assert.GreaterOrEqual(t, hanger.served.Load(), int64(1), "a connection of this integration was served")
}