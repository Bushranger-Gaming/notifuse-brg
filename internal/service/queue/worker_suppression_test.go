package queue

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const suppressedRecipient = "ses-1-row-000@example.com"

// queueWorkspace is a one-integration workspace whose sending rules are as given
// (nil for the defaults).
func queueWorkspace(rules *domain.SendingRules) *domain.Workspace {
	return &domain.Workspace{
		ID: "ws-1",
		Settings: domain.WorkspaceSettings{
			SendingRules: rules,
		},
		Integrations: []domain.Integration{
			emailIntegration("ses-1", domain.EmailProviderKindSES, 6000),
		},
	}
}

// assertSkippedAtSendTime pins the shape of a send-time skip: the row is removed as not
// sent, never retried, never failed, and the reason is on its message_history row.
func assertSkippedAtSendTime(t *testing.T, lt *laneTest, reasonPart string) {
	t.Helper()

	assert.Equal(t, 1, lt.queue.sentCount("ses-1"), "the row is removed from the queue as not sent")
	assert.Equal(t, 0, lt.queue.failedCount("ses-1"), "a skip is not a failure of the provider or the row")
	assert.Equal(t, 0, lt.queue.claimReleasedCount("ses-1"), "a skip is not retried")
	assert.Equal(t, 0, lt.queue.pending(), "nothing is left waiting")

	messages := lt.historyMessages()
	require.Len(t, messages, 1, "one message_history row records the skip")
	require.NotNil(t, messages[0].StatusInfo)
	assert.Contains(t, *messages[0].StatusInfo, reasonPart)
	assert.NotNil(t, messages[0].FailedAt, "the skip reads as a not-sent outcome, not as a sent one")
	assert.False(t, lt.w.GetCircuitBreakerStats()["ses-1"].IsOpen, "the breaker never hears of a skip")
}

func suppressionRepoFor(t *testing.T, lt *laneTest) *mocks.MockEmailSuppressionRepository {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	repo := mocks.NewMockEmailSuppressionRepository(ctrl)
	lt.w.SetEmailSuppressionRepo(repo)
	return repo
}

// An address that hard-bounced or complained is not mailed, whatever queued the row: the queue
// worker looks the recipient up in email_suppressions right before the provider send, and
// settles the row the way a rule-blocked one is settled (skipped, with the reason on its
// message_history row, no retry, nothing counted against the provider).
func TestEmailQueueWorker_SuppressedAddressIsNotSent(t *testing.T) {
	for _, cause := range []string{domain.EmailSuppressionCauseBounced, domain.EmailSuppressionCauseComplained} {
		t.Run(cause, func(t *testing.T) {
			lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
			suppressions := suppressionRepoFor(t, lt)
			suppressions.EXPECT().Get(gomock.Any(), "ws-1", suppressedRecipient).
				Return(&domain.EmailSuppression{Email: suppressedRecipient, Cause: cause}, nil).Times(1)
			// No SendEmail expectation: a provider call fails the test.

			within(t, 5*time.Second, func() {
				lt.w.processWorkspace(queueWorkspace(nil))
			})

			assertSkippedAtSendTime(t, lt, "skipped: address suppressed ("+cause+")")
		})
	}
}

// An address with no suppression goes out as it always did, after exactly one lookup of its
// own: one primary-key read per send, not one per round and not a scan.
func TestEmailQueueWorker_UnsuppressedAddressIsSentAfterOneLookup(t *testing.T) {
	lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
	suppressions := suppressionRepoFor(t, lt)
	suppressions.EXPECT().Get(gomock.Any(), "ws-1", suppressedRecipient).Return(nil, domain.ErrEmailSuppressionNotFound).Times(1)
	lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)

	within(t, 5*time.Second, func() {
		lt.w.processWorkspace(queueWorkspace(nil))
	})

	assert.Equal(t, 1, lt.queue.sentCount("ses-1"))
	messages := lt.historyMessages()
	require.Len(t, messages, 1)
	assert.Nil(t, messages[0].StatusInfo, "a sent email records no failure")
}

// A suppression that cannot be read is not waved through: the row is released with its attempt
// returned and retried later, like a contact that cannot be read for the eligibility check. It
// is retried after the queue's own retry delay, not at once: a row released as due now is read
// again by the next round, and a database that is down is hit in a loop.
func TestEmailQueueWorker_SuppressionReadErrorIsRetried(t *testing.T) {
	t.Setenv("EMAIL_QUEUE_RETRY_BASE", "90s")
	lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
	suppressions := suppressionRepoFor(t, lt)
	// Exactly one read: the second round below must not find the row due.
	suppressions.EXPECT().Get(gomock.Any(), "ws-1", suppressedRecipient).Return(nil, errors.New("database is restarting")).Times(1)

	before := time.Now()
	within(t, 5*time.Second, func() {
		lt.w.processWorkspace(queueWorkspace(nil))
	})
	after := time.Now()

	assert.Equal(t, 0, lt.queue.sentCount("ses-1"), "fail closed: nothing was sent")
	assert.Equal(t, 1, lt.queue.claimReleasedCount("ses-1"), "the claim is given back for a later round")
	assert.Equal(t, 1, lt.queue.pending())
	assert.Equal(t, 0, lt.queue.failedCount("ses-1"))
	assert.Empty(t, lt.historyMessages(), "a temporary failure records no outcome")

	// Not due now: due after the retry delay of a first attempt (the base, 90s here).
	row := lt.queue.rowCopy("ses-1-row-000")
	require.NotNil(t, row.NextRetryAt, "a release with no retry time is due at once, and is read again by the next round")
	assert.False(t, row.NextRetryAt.Before(before.Add(90*time.Second)), "the delay is the queue's retry base: %s", row.NextRetryAt)
	assert.False(t, row.NextRetryAt.After(after.Add(90*time.Second)), "and no more than that for a first attempt: %s", row.NextRetryAt)
	assert.Equal(t, 0, row.Attempts, "the attempt the claim counted is given back")

	// The next round does not read it again.
	within(t, 5*time.Second, func() {
		lt.w.processWorkspace(queueWorkspace(nil))
	})
	assert.Equal(t, 1, lt.queue.claimCount("ses-1"), "the row was claimed once: the next round did not find it due")
}

// The delay follows the queue's retry backoff by the row's attempts, and stays bounded by them:
// a row a crash left on its third claim waits four bases, the most a row with three attempts can.
func TestEmailQueueWorker_SuppressionReadErrorBackoffFollowsTheQueuesRetryDelay(t *testing.T) {
	t.Setenv("EMAIL_QUEUE_RETRY_BASE", "1m")
	for attempts, want := range map[int]time.Duration{0: time.Minute, 1: 2 * time.Minute, 2: 4 * time.Minute} {
		t.Run(fmt.Sprintf("%d attempts already spent", attempts), func(t *testing.T) {
			rows := queuedRows("ses-1", 1)
			rows[0].Attempts = attempts
			lt := newLaneTest(t, DefaultWorkerConfig(), rows...)
			suppressions := suppressionRepoFor(t, lt)
			suppressions.EXPECT().Get(gomock.Any(), "ws-1", suppressedRecipient).Return(nil, errors.New("database is restarting"))

			before := time.Now()
			within(t, 5*time.Second, func() {
				lt.w.processWorkspace(queueWorkspace(nil))
			})

			row := lt.queue.rowCopy("ses-1-row-000")
			require.NotNil(t, row.NextRetryAt)
			delay := row.NextRetryAt.Sub(before)
			assert.GreaterOrEqual(t, delay, want-time.Second)
			assert.LessOrEqual(t, delay, want+5*time.Second)
		})
	}
}

// A skipped email is logged without the address it was for: the queue row and the message name
// the email, and the address is player data that does not belong in the logs. Neither does the
// failure to read the suppression carry it.
func TestEmailQueueWorker_SuppressionLogsCarryNoAddress(t *testing.T) {
	t.Run("a suppressed address is skipped and logged without its address", func(t *testing.T) {
		lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
		logs := &capturingLogger{records: &logRecords{}}
		lt.w.logger = logs
		suppressions := suppressionRepoFor(t, lt)
		suppressions.EXPECT().Get(gomock.Any(), "ws-1", suppressedRecipient).
			Return(&domain.EmailSuppression{Email: suppressedRecipient, Cause: domain.EmailSuppressionCauseComplained}, nil)

		within(t, 5*time.Second, func() {
			lt.w.processWorkspace(queueWorkspace(nil))
		})

		skipped := logs.records.matching("Not sending a queued email")
		require.Len(t, skipped, 1, "the skip is logged")
		assert.Equal(t, "ses-1-row-000", skipped[0].fields["entry_id"], "the queue row names the email")
		assert.Equal(t, "msg-ses-1-row-000", skipped[0].fields["message_id"])
		assert.Equal(t, "skipped: address suppressed (complained)", skipped[0].fields["reason"])
		logs.records.assertNoAddress(t, suppressedRecipient)
	})

	t.Run("a suppression that cannot be read is logged without the address", func(t *testing.T) {
		lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
		logs := &capturingLogger{records: &logRecords{}}
		lt.w.logger = logs
		suppressions := suppressionRepoFor(t, lt)
		suppressions.EXPECT().Get(gomock.Any(), "ws-1", suppressedRecipient).Return(nil, errors.New("database is restarting"))

		within(t, 5*time.Second, func() {
			lt.w.processWorkspace(queueWorkspace(nil))
		})

		require.Len(t, logs.records.matching("Reading the email suppression failed"), 1)
		logs.records.assertNoAddress(t, suppressedRecipient)
	})
}

// logRecord is one log line: its message and the fields it carried.
type logRecord struct {
	message string
	fields  map[string]interface{}
}

type logRecords struct {
	mu   sync.Mutex
	list []logRecord
}

func (r *logRecords) add(message string, fields map[string]interface{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	copied := make(map[string]interface{}, len(fields))
	for k, v := range fields {
		copied[k] = v
	}
	r.list = append(r.list, logRecord{message: message, fields: copied})
}

func (r *logRecords) matching(messagePart string) []logRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	var found []logRecord
	for _, record := range r.list {
		if strings.Contains(record.message, messagePart) {
			found = append(found, record)
		}
	}
	return found
}

// assertNoAddress fails when any log line, its message or any field name or value, carries the
// address, or any email address at all.
func (r *logRecords) assertNoAddress(t *testing.T, address string) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	require.NotEmpty(t, r.list, "the worker logged nothing: the test would pass for the wrong reason")
	for _, record := range r.list {
		line := record.message
		for k, v := range record.fields {
			line += " " + k + "=" + fmt.Sprint(v)
		}
		assert.NotContains(t, line, address, "a log line carries the address: %q", line)
		assert.NotContains(t, line, "@", "a log line carries an email address: %q", line)
	}
}

// capturingLogger is a logger.Logger that keeps what it is asked to write.
type capturingLogger struct {
	records *logRecords
	fields  map[string]interface{}
}

func (l *capturingLogger) log(message string) { l.records.add(message, l.fields) }
func (l *capturingLogger) Debug(msg string)   { l.log(msg) }
func (l *capturingLogger) Info(msg string)    { l.log(msg) }
func (l *capturingLogger) Warn(msg string)    { l.log(msg) }
func (l *capturingLogger) Error(msg string)   { l.log(msg) }
func (l *capturingLogger) Fatal(msg string)   { l.log(msg) }

func (l *capturingLogger) WithField(key string, value interface{}) logger.Logger {
	return l.WithFields(map[string]interface{}{key: value})
}

func (l *capturingLogger) WithFields(fields map[string]interface{}) logger.Logger {
	merged := make(map[string]interface{}, len(l.fields)+len(fields))
	for k, v := range l.fields {
		merged[k] = v
	}
	for k, v := range fields {
		merged[k] = v
	}
	return &capturingLogger{records: l.records, fields: merged}
}

// It applies to an automation email as well as a broadcast one, and settles it like any
// other not-sent automation email: no failure callback, no further step owed.
func TestEmailQueueWorker_SuppressedAddressOfAnAutomationIsSkippedToo(t *testing.T) {
	lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
	suppressions := suppressionRepoFor(t, lt)
	suppressions.EXPECT().Get(gomock.Any(), "ws-1", suppressedRecipient).
		Return(&domain.EmailSuppression{Cause: domain.EmailSuppressionCauseBounced}, nil)
	entry := queuedRows("ses-1", 1)[0]
	entry.SourceType = domain.EmailQueueSourceAutomation
	lt.queue.rows = []*domain.EmailQueueEntry{entry}

	within(t, 5*time.Second, func() {
		lt.w.processWorkspace(queueWorkspace(nil))
	})

	assertSkippedAtSendTime(t, lt, "skipped: address suppressed (bounced)")
}

// A worker with no suppression repository (a harness that never wired one) sends as before.
func TestEmailQueueWorker_WithoutASuppressionRepoSendsAsBefore(t *testing.T) {
	lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
	lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)

	within(t, 5*time.Second, func() {
		lt.w.processWorkspace(queueWorkspace(nil))
	})

	assert.Equal(t, 1, lt.queue.sentCount("ses-1"))
}
