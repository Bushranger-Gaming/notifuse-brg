//go:build integration
// +build integration

package integration

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A recipient whose first send failed (a relay refused the login, SMTP 535) and was given up on
// is sent again when the campaign is retried: ResetTerminallyFailedBySource puts the very same
// queue row, with the very same message id, back in the queue. These tests run the real worker
// against PostgreSQL and Mailpit and pin what has to hold for such a row:
//
//   - it is delivered, and its message_history row says so: no failure left on it, dated at the
//     send that went out and not at the attempt that failed days earlier. The date is what a
//     delay after the email counts from, what a delivery or bounce event is matched to the
//     message by, and what a sender domain's day is counted from;
//   - a row that cannot be written to history (its history row is held by someone else's
//     transaction) is moved out of the fetch window and does not stop the rows behind it.

// refusingSMTP is an SMTP server that refuses every login the way a relay does when its
// credentials are wrong: it greets, offers PLAIN and LOGIN, and answers the AUTH with 535. The
// worker reaches it through its real SMTP client, so a row sent through it fails with the error a
// broken password gives; an integration pointed at Mailpit afterwards sends the same row for real.
type refusingSMTP struct {
	listener net.Listener
	auths    atomic.Int64

	mu sync.Mutex
	// mode is how the relay refuses: refuseLogin (the default) answers the AUTH with a 535;
	// refusePace accepts the login and answers MAIL FROM with a 421 that asks the sender to slow down.
	mode string
	// beforeRefusal, when set, runs once, just before the relay gives its answer: a test uses it to
	// do something to the database at the moment the provider is mid-call.
	beforeRefusal func()
}

const (
	refuseLogin = "login"
	refusePace  = "pace"
)

func (s *refusingSMTP) setMode(mode string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mode = mode
}

func (s *refusingSMTP) onceBeforeRefusal(hook func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.beforeRefusal = hook
}

// refuse runs the hook that is waiting, once, and says how the relay refuses now.
func (s *refusingSMTP) refuse() string {
	s.mu.Lock()
	hook, mode := s.beforeRefusal, s.mode
	s.beforeRefusal = nil
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	if mode == "" {
		return refuseLogin
	}
	return mode
}

func startRefusingSMTP(t *testing.T) *refusingSMTP {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := &refusingSMTP{listener: listener}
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

func (s *refusingSMTP) Port() int { return s.listener.Addr().(*net.TCPAddr).Port }

func (s *refusingSMTP) serve(conn net.Conn) {
	defer conn.Close()
	reply := func(line string) { fmt.Fprintf(conn, "%s\r\n", line) }
	reply("220 refusing.test ESMTP")
	reader := bufio.NewReader(conn)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		command := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(command, "EHLO"), strings.HasPrefix(command, "HELO"):
			reply("250-refusing.test")
			reply("250 AUTH PLAIN LOGIN")
		case strings.HasPrefix(command, "AUTH"):
			s.auths.Add(1)
			s.mu.Lock()
			mode := s.mode
			s.mu.Unlock()
			if mode == refusePace {
				reply("235 2.7.0 Authentication successful")
				continue
			}
			s.refuse()
			reply("535 5.7.8 Authentication credentials invalid")
		case strings.HasPrefix(command, "MAIL FROM"):
			s.refuse()
			reply("421 4.7.0 too many messages, rate limit exceeded")
		case strings.HasPrefix(command, "QUIT"):
			reply("221 bye")
			return
		default:
			reply("503 5.5.1 authenticate first")
		}
	}
}

// mailpitHas reports whether Mailpit holds a message with this subject for the recipient. It asks
// Mailpit's search, so it finds the message however many others the shared Mailpit holds.
func mailpitHas(subject, recipient string) bool {
	query := url.QueryEscape(fmt.Sprintf(`subject:"%s" to:%s`, subject, recipient))
	response, err := (&http.Client{Timeout: 5 * time.Second}).Get(testutil.MailpitAPIURL() + "/api/v1/search?query=" + query)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	var body struct {
		Count int `json:"messages_count"`
	}
	if json.NewDecoder(response.Body).Decode(&body) != nil {
		return false
	}
	return body.Count > 0
}

// historyState is the part of a message_history row these tests read.
type historyState struct {
	Found      bool
	SentAt     time.Time
	FailedAt   *time.Time
	StatusInfo *string
}

func readHistoryState(t *testing.T, db *sql.DB, messageID string) historyState {
	t.Helper()
	var state historyState
	err := db.QueryRow(`SELECT sent_at, failed_at, status_info FROM message_history WHERE id = $1`, messageID).
		Scan(&state.SentAt, &state.FailedAt, &state.StatusInfo)
	if err != nil {
		return historyState{}
	}
	state.Found = true
	return state
}

// setHistoryWriteTimeout shortens how long the worker waits on one message_history write. It sets
// the field by name, so this file also compiles and runs against a tree that has none (the old
// code, which waits for ever).
func setHistoryWriteTimeout(worker interface{}, timeout time.Duration) {
	config := reflect.ValueOf(worker).MethodByName("GetConfig").Call(nil)[0].Elem()
	if field := config.FieldByName("HistoryWriteTimeout"); field.IsValid() && field.CanSet() {
		field.Set(reflect.ValueOf(timeout))
	}
}

// resendSenders are the senders of the integrations these tests build: the second is the From of
// testutil.CreateTestEmailQueueEntry, which the worker only sends for an integration that has it.
func resendSenders() []domain.EmailSender {
	queued := domain.NewEmailSender("test@example.com", "Test Sender")
	queued.IsDefault = false
	return []domain.EmailSender{domain.NewEmailSender("noreply@notifuse.test", "Notifuse Test"), queued}
}

func TestEmailQueueResendAfterAuthenticationFailure(t *testing.T) {
	testutil.SkipIfShort(t)

	// The queue's own revival is source-generic; the broadcast retry is what calls it in
	// production, and an automation's row is what a delay after an email step looks up.
	for _, source := range []domain.EmailQueueSourceType{domain.EmailQueueSourceBroadcast, domain.EmailQueueSourceAutomation} {
		source := source
		t.Run(string(source), func(t *testing.T) {
			testutil.SetupTestEnvironment()
			defer testutil.CleanupTestEnvironment()

			suite := testutil.NewIntegrationTestSuite(t, appFactory)
			defer suite.Cleanup()
			factory := suite.DataFactory
			app := suite.ServerManager.GetApp()
			ctx := context.Background()

			user, err := factory.CreateUser()
			require.NoError(t, err)
			workspace, err := factory.CreateWorkspace()
			require.NoError(t, err)
			require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))
			db, err := factory.GetWorkspaceDB(workspace.ID)
			require.NoError(t, err)

			// An SMTP relay that refuses the login: a send through it fails with a 535
			refuser := startRefusingSMTP(t)
			integration, err := factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
				Kind:               domain.EmailProviderKindSMTP,
				Senders:            resendSenders(),
				SMTP:               &domain.SMTPSettings{Host: "127.0.0.1", Port: refuser.Port(), Username: "user", Password: "wrong"},
				RateLimitPerMinute: 6000,
			}))
			require.NoError(t, err)

			queueRepo := app.GetEmailQueueRepository()
			historyRepo := app.GetMessageHistoryRepository()
			workerCtx, cancelWorker := context.WithCancel(context.Background())
			defer cancelWorker()
			require.NoError(t, suite.ServerManager.StartBackgroundWorkers(workerCtx))

			sourceID := "resend-" + testutil.GenerateRandomString(8)
			recipient := strings.ToLower("resend-"+testutil.GenerateRandomString(8)) + "@example.com"
			subject := "Resent after a 535 " + testutil.GenerateRandomString(8)
			entry := testutil.CreateTestEmailQueueEntry(integration.ID, recipient, sourceID, source)
			entry.Payload.Subject = subject
			entry.MaxAttempts = 1 // the first refusal is the last attempt
			require.NoError(t, queueRepo.Enqueue(ctx, workspace.ID, []*domain.EmailQueueEntry{entry}))

			// 1. The send is refused with a 535 and given up on, and message history says so.
			testutil.WaitForCondition(t, func() bool {
				return readHistoryState(t, db, entry.MessageID).FailedAt != nil
			}, 30*time.Second, "the first send to fail with the relay's 535")
			rows, err := queueRepo.GetBySourceID(ctx, workspace.ID, source, sourceID)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Equal(t, domain.EmailQueueStatusFailed, rows[0].Status)
			require.Nil(t, rows[0].NextRetryAt, "given up on: only a retry brings it back")
			failed := readHistoryState(t, db, entry.MessageID)
			require.NotNil(t, failed.StatusInfo)
			require.Contains(t, *failed.StatusInfo, "535")

			// It failed three days ago, as in production, where the campaign is retried once someone
			// has fixed the relay's credentials.
			longAgo := time.Now().UTC().Add(-72 * time.Hour)
			_, err = db.Exec(`UPDATE message_history SET sent_at = $2, failed_at = $2 WHERE id = $1`, entry.MessageID, longAgo)
			require.NoError(t, err)

			// 2. The credentials are fixed (the integration now reaches Mailpit) and the campaign is
			// retried: the queue puts the same row, with the same message id, back.
			workspaceRepo := app.GetWorkspaceRepository()
			stored, err := workspaceRepo.GetByID(ctx, workspace.ID)
			require.NoError(t, err)
			fixed := *stored.GetIntegrationByID(integration.ID)
			fixed.EmailProvider.SMTP = &domain.SMTPSettings{Host: testutil.TestSMTPHost(), Port: testutil.TestSMTPPort()}
			stored.AddIntegration(fixed)
			require.NoError(t, workspaceRepo.Update(ctx, stored))

			routes, err := queueRepo.ListTerminallyFailedRoutes(ctx, workspace.ID, source, sourceID)
			require.NoError(t, err)
			require.Len(t, routes, 1)
			routes[0].TargetIntegrationID = integration.ID
			routes[0].TargetProviderKind = domain.EmailProviderKindSMTP
			routes[0].TargetRateLimitPerMinute = 6000
			resetAt := time.Now().UTC()
			requeued, err := queueRepo.ResetTerminallyFailedBySource(ctx, workspace.ID, source, sourceID, routes)
			require.NoError(t, err)
			require.Equal(t, int64(1), requeued)

			// 3. It is delivered.
			testutil.WaitForCondition(t, func() bool { return mailpitHas(subject, recipient) },
				30*time.Second, "the revived row to reach Mailpit")
			require.NoError(t, testutil.WaitForQueueEmpty(t, queueRepo, workspace.ID, 30*time.Second))

			// 4. Its history row says it was sent: no failure left on it, and dated at this send.
			var sent historyState
			testutil.WaitForCondition(t, func() bool {
				sent = readHistoryState(t, db, entry.MessageID)
				return sent.Found && sent.FailedAt == nil
			}, 20*time.Second, "the history row to stop saying failed")
			assert.Nil(t, sent.StatusInfo, "the earlier failure's text is gone with the failure")
			assert.True(t, sent.SentAt.After(resetAt.Add(-time.Second)),
				"sent_at %s is the moment of the send that went out, not the attempt that failed three days earlier (%s)", sent.SentAt, longAgo)

			// 5. What reads that date sees the re-send.
			// 5a. The delay after the email counts from the send that went out.
			delay := service.NewDelayNodeExecutor(historyRepo, queueRepo, nil)
			nextNode := "node-after-the-delay"
			result, err := delay.Execute(ctx, service.NodeExecutionParams{
				WorkspaceID: workspace.ID,
				Contact:     &domain.ContactAutomation{ContactEmail: recipient},
				Automation:  &domain.Automation{ID: sourceID},
				Node: &domain.AutomationNode{
					ID:         "node-delay",
					Type:       domain.NodeTypeDelay,
					Config:     map[string]interface{}{"duration": 1, "unit": "days"},
					NextNodeID: &nextNode,
				},
				ExecutionContext: map[string]interface{}{
					"node-email": map[string]interface{}{"node_type": string(domain.NodeTypeEmail), "message_id": entry.MessageID},
				},
			})
			require.NoError(t, err)
			require.NotNil(t, result.ScheduledAt)
			// The day is not up, so the delay stays on its own node until it is (it judges what became of the
			// email when it is due) and says which send it counts from: the one that went out.
			assert.Equal(t, "waiting_until_due", result.Output["delay_from"])
			countedFrom, ok := result.Output["sent_at"].(time.Time)
			require.True(t, ok, "the delay says which send it counts from: %v", result.Output["sent_at"])
			assert.WithinDuration(t, sent.SentAt, countedFrom, time.Second, "a re-sent message is one the delay can count from")
			assert.WithinDuration(t, sent.SentAt.Add(24*time.Hour), *result.ScheduledAt, time.Second)
			assert.True(t, result.ScheduledAt.After(resetAt.Add(23*time.Hour)),
				"the day counts from the re-send, so it ends %s, a day after %s, not three days ago", result.ScheduledAt, resetAt)

			// 5b. A delivery or bounce event that carries no message id is matched to the message by
			// the address and the time it was sent: the re-send is inside the window of an event that
			// follows it.
			matches, err := historyRepo.FindRecentMessagesSentToBatch(ctx, workspace.ID, []domain.MessageWindowLookup{
				{Email: recipient, NotAfter: time.Now().UTC().Add(time.Minute)},
			}, 2*time.Hour, 5)
			require.NoError(t, err)
			require.Len(t, matches, 1)
			require.Len(t, matches[0], 1, "an event for the re-sent message finds it")
			assert.Equal(t, entry.MessageID, matches[0][0].ID)

			// 5c. A delivery event updates the same row.
			require.NoError(t, historyRepo.SetStatusesIfNotSet(ctx, workspace.ID, []domain.MessageEventUpdate{
				{ID: entry.MessageID, Event: domain.MessageEventDelivered, Timestamp: time.Now().UTC()},
			}))
			var deliveredAt *time.Time
			require.NoError(t, db.QueryRow(`SELECT delivered_at FROM message_history WHERE id = $1`, entry.MessageID).Scan(&deliveredAt))
			assert.NotNil(t, deliveredAt, "the delivery of the re-sent message lands on its one history row")
		})
	}
}

// insertFailedHistory writes the history row an earlier failed attempt left for a message.
func insertFailedHistory(t *testing.T, db *sql.DB, messageID, email, templateID, broadcastID string) {
	t.Helper()
	failedAt := time.Now().UTC().Add(-48 * time.Hour)
	_, err := db.Exec(`
		INSERT INTO message_history (id, contact_email, broadcast_id, template_id, template_version, channel,
			status_info, message_data, sent_at, failed_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, 1, 'email', '535 earlier refusal', '{}'::jsonb, $5, $5, $5, $5)`,
		messageID, email, broadcastID, templateID, failedAt)
	require.NoError(t, err)
}

// TestEmailQueuePoisonRowsDoNotStopTheRowsBehindThem pins that one row the worker cannot write to
// history never stalls its integration. The rows at the head of the window each have a failed
// message_history row from an earlier attempt, and another transaction holds that row (a bulk
// ingest of delivery events, an operator's UPDATE left open): the worker's write of the new
// attempt waits on the lock. The integration sends one email at a time, so a write that waits for
// ever holds the only place the integration has, and nothing behind the rows is ever sent. Nothing
// is logged for a statement that waits.
//
// The rows at the head are moved out of the window instead (pending, due later, nothing sent) and
// the rows behind them go out; once the lock is gone the moved rows are sent too, and their
// history rows say so.
func TestEmailQueuePoisonRowsDoNotStopTheRowsBehindThem(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()
	factory := suite.DataFactory
	app := suite.ServerManager.GetApp()
	ctx := context.Background()

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))
	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	integration, err := factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind:               domain.EmailProviderKindSMTP,
		Senders:            resendSenders(),
		SMTP:               &domain.SMTPSettings{Host: testutil.TestSMTPHost(), Port: testutil.TestSMTPPort()},
		RateLimitPerMinute: 6000,
	}))
	require.NoError(t, err)
	queueRepo := app.GetEmailQueueRepository()

	const (
		poisoned = 3
		good     = 5
	)
	sourceID := "poison-" + testutil.GenerateRandomString(6)
	subject := "Behind the poisoned rows " + testutil.GenerateRandomString(8)
	var poisonRows, goodRows []*domain.EmailQueueEntry
	var poisonIDs []string
	for i := 0; i < poisoned; i++ {
		entry := testutil.CreateTestEmailQueueEntry(integration.ID, fmt.Sprintf("poisoned-%d-%s@example.com", i, strings.ToLower(testutil.GenerateRandomString(5))), sourceID, domain.EmailQueueSourceBroadcast)
		entry.Payload.Subject = subject
		insertFailedHistory(t, db, entry.MessageID, entry.ContactEmail, entry.TemplateID, sourceID)
		poisonRows = append(poisonRows, entry)
		poisonIDs = append(poisonIDs, entry.MessageID)
	}
	// The poisoned rows are the oldest: the head of the window
	require.NoError(t, queueRepo.Enqueue(ctx, workspace.ID, poisonRows))
	time.Sleep(100 * time.Millisecond)
	for i := 0; i < good; i++ {
		entry := testutil.CreateTestEmailQueueEntry(integration.ID, fmt.Sprintf("good-%d-%s@example.com", i, strings.ToLower(testutil.GenerateRandomString(5))), sourceID, domain.EmailQueueSourceBroadcast)
		entry.Payload.Subject = subject
		goodRows = append(goodRows, entry)
	}
	require.NoError(t, queueRepo.Enqueue(ctx, workspace.ID, goodRows))

	// Someone else's transaction holds the three history rows
	lock, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	released := false
	release := func() {
		if !released {
			released = true
			_ = lock.Rollback()
		}
	}
	defer release()
	_, err = lock.Exec(`UPDATE message_history SET updated_at = updated_at WHERE id = ANY($1)`, pq.Array(poisonIDs))
	require.NoError(t, err)

	worker := app.GetEmailQueueWorker()
	setHistoryWriteTimeout(worker, 2*time.Second)
	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()
	require.NoError(t, suite.ServerManager.StartBackgroundWorkers(workerCtx))

	// The rows behind the poisoned ones are all sent while the lock is still held.
	countSent := func(rows []*domain.EmailQueueEntry) int {
		sentCount := 0
		for _, entry := range rows {
			if mailpitHas(subject, entry.ContactEmail) {
				sentCount++
			}
		}
		return sentCount
	}
	deadline := time.Now().Add(60 * time.Second)
	for countSent(goodRows) < good && time.Now().Before(deadline) {
		time.Sleep(500 * time.Millisecond)
	}
	require.Equal(t, good, countSent(goodRows),
		"the rows behind the %d poisoned ones are sent while the lock is held (the poisoned rows that went out meanwhile: %d)", poisoned, countSent(poisonRows))
	for _, entry := range goodRows {
		testutil.WaitForCondition(t, func() bool { return readHistoryState(t, db, entry.MessageID).Found },
			20*time.Second, "the history row of a row behind the poisoned ones")
	}

	// The poisoned rows were not sent, and sit in the queue, out of the window.
	for _, entry := range poisonRows {
		assert.False(t, mailpitHas(subject, entry.ContactEmail), "a row whose history cannot be written is not sent")
	}
	rows, err := queueRepo.GetBySourceID(ctx, workspace.ID, domain.EmailQueueSourceBroadcast, sourceID)
	require.NoError(t, err)
	byID := map[string]*domain.EmailQueueEntry{}
	for _, row := range rows {
		byID[row.ID] = row
	}
	require.Len(t, rows, poisoned, "only the poisoned rows are left: the others were sent")
	for _, entry := range poisonRows {
		row := byID[entry.ID]
		require.NotNil(t, row)
		assert.Equal(t, domain.EmailQueueStatusPending, row.Status)
		assert.Equal(t, 0, row.Attempts, "nothing was tried: the attempt is given back")
		require.NotNil(t, row.NextRetryAt, "due later, so the fetch passes it by")
		assert.True(t, row.NextRetryAt.After(time.Now()))
		require.NotNil(t, row.LastError)
		assert.Contains(t, *row.LastError, "history")
	}

	// Once the lock is gone, and the rows' time has come, they are sent and recorded as sent.
	release()
	resumedAt := time.Now().UTC()
	_, err = db.Exec(`UPDATE email_queue SET next_retry_at = NOW() - INTERVAL '1 second' WHERE source_id = $1`, sourceID)
	require.NoError(t, err)
	for _, entry := range poisonRows {
		entry := entry
		testutil.WaitForCondition(t, func() bool { return mailpitHas(subject, entry.ContactEmail) },
			60*time.Second, "a moved row to be sent once its history can be written")
		testutil.WaitForCondition(t, func() bool {
			state := readHistoryState(t, db, entry.MessageID)
			return state.Found && state.FailedAt == nil
		}, 20*time.Second, "the history row of a moved row to say it was sent")
		assert.True(t, readHistoryState(t, db, entry.MessageID).SentAt.After(resumedAt.Add(-time.Second)),
			"dated at the send that went out, not the failure of two days ago")
	}
	require.NoError(t, testutil.WaitForQueueEmpty(t, queueRepo, workspace.ID, 30*time.Second))
}

// TestMessageHistoryUpsertDatesAReSentMessageAtTheSend pins the history row's own rule, below the
// worker: a message whose recorded attempt failed and which is written again as sent is dated at
// that send and loses the failure; every other write leaves the date where it was. The worker's
// writes are all of these two kinds, and the engine's delivery and bounce updates (delivered_at,
// bounced_at, opened_at) are other columns the rule never touches.
func TestMessageHistoryUpsertDatesAReSentMessageAtTheSend(t *testing.T) {
	testutil.SkipIfShort(t)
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
	repo := suite.ServerManager.GetApp().GetMessageHistoryRepository()

	write := func(id string, at time.Time, failure string) {
		message := &domain.MessageHistory{
			ID: id, ContactEmail: "upsert-rule@example.com", TemplateID: "tpl-rule", TemplateVersion: 1, Channel: "email",
			SentAt: at, CreatedAt: at, UpdatedAt: at,
		}
		if failure != "" {
			message.FailedAt = &at
			message.StatusInfo = &failure
		}
		require.NoError(t, repo.Upsert(ctx, workspace.ID, testutil.TestSecretKey, message))
	}
	state := func(id string) historyState { return readHistoryState(t, db, id) }

	t0 := time.Now().UTC().Add(-72 * time.Hour).Truncate(time.Millisecond)
	t1 := t0.Add(72 * time.Hour)
	t2 := t1.Add(time.Minute)
	t3 := t2.Add(time.Minute)

	t.Run("a send after a failure replaces the failure and the date", func(t *testing.T) {
		id := "rule-" + testutil.GenerateRandomString(8)
		write(id, t0, "535 refused")
		write(id, t1, "")
		got := state(id)
		assert.Nil(t, got.FailedAt)
		assert.Nil(t, got.StatusInfo)
		assert.WithinDuration(t, t1, got.SentAt, time.Millisecond, "dated at the send")
	})

	t.Run("a second send of a sent message keeps the date of the first", func(t *testing.T) {
		id := "rule-" + testutil.GenerateRandomString(8)
		write(id, t0, "")
		write(id, t1, "")
		assert.WithinDuration(t, t0, state(id).SentAt, time.Millisecond, "the pre-send write fixes the time; the write after the send does not move it")
	})

	t.Run("a failure keeps the date of the attempt it follows, and a later send takes its own", func(t *testing.T) {
		id := "rule-" + testutil.GenerateRandomString(8)
		write(id, t0, "")
		write(id, t1, "pace refused")
		got := state(id)
		require.NotNil(t, got.FailedAt)
		assert.WithinDuration(t, t0, got.SentAt, time.Millisecond)
		write(id, t2, "")
		got = state(id)
		assert.Nil(t, got.FailedAt)
		assert.WithinDuration(t, t2, got.SentAt, time.Millisecond)
		write(id, t3, "")
		assert.WithinDuration(t, t2, state(id).SentAt, time.Millisecond)
	})

	t.Run("the delivery of a message sent again is kept", func(t *testing.T) {
		id := "rule-" + testutil.GenerateRandomString(8)
		write(id, t0, "535 refused")
		deliveredAt := t1.Add(5 * time.Second)
		_, err := db.Exec(`UPDATE message_history SET delivered_at = $2 WHERE id = $1`, id, deliveredAt)
		require.NoError(t, err)
		write(id, t1, "")
		var kept *time.Time
		require.NoError(t, db.QueryRow(`SELECT delivered_at FROM message_history WHERE id = $1`, id).Scan(&kept))
		require.NotNil(t, kept)
		assert.WithinDuration(t, deliveredAt, *kept, time.Millisecond)
	})
}
