package queue

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

// fakeResender stands in for message history's BeginResend. A message id in locked is one whose
// row somebody else holds: the write waits for its context to end, as an update waits for a lock,
// and returns the context's error. A message id in failed is one whose row says failed. Every
// write is recorded in the order it came, with the time it was given.
type fakeResender struct {
	mu     sync.Mutex
	locked map[string]bool
	failed map[string]bool
	err    error
	calls  []string
	times  []time.Time
	// options are the channel options each mark carried: what the attempt writes of its sender
	options []*domain.ChannelOptions
	events  *recorder
}

func newFakeResender() *fakeResender {
	return &fakeResender{locked: map[string]bool{}, failed: map[string]bool{}}
}

func (f *fakeResender) BeginResend(ctx context.Context, _ string, messageID string, at time.Time, options *domain.ChannelOptions) (bool, error) {
	f.mu.Lock()
	f.calls = append(f.calls, messageID)
	f.times = append(f.times, at)
	f.options = append(f.options, options)
	locked, failed, err := f.locked[messageID], f.failed[messageID], f.err
	f.mu.Unlock()
	if f.events != nil {
		f.events.add("resend:" + messageID)
	}
	if locked {
		<-ctx.Done()
		return false, fmt.Errorf("failed to record the message as sent again: %w", ctx.Err())
	}
	if err != nil {
		return false, err
	}
	return failed, nil
}

func (f *fakeResender) callsFor(messageID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, id := range f.calls {
		if id == messageID {
			n++
		}
	}
	return n
}

// resendFixture is one worker over a fake queue, with the SMTP integration "smtp-1" (which sends
// one email at a time, as every SMTP integration does) and a resender.
type resendFixture struct {
	*laneTest
	resender  *fakeResender
	workspace *domain.Workspace
	warns     *logCounter
}

// logCounter counts the worker's log lines by level.
type logCounter struct {
	mu    sync.Mutex
	warns []string
	errs  []string
}

func (c *logCounter) logger(ctrl *gomock.Controller) *pkgmocks.MockLogger {
	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithFields(gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Debug(gomock.Any()).AnyTimes()
	log.EXPECT().Info(gomock.Any()).AnyTimes()
	log.EXPECT().Warn(gomock.Any()).Do(func(message string) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.warns = append(c.warns, message)
	}).AnyTimes()
	log.EXPECT().Error(gomock.Any()).Do(func(message string) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.errs = append(c.errs, message)
	}).AnyTimes()
	return log
}

func (c *logCounter) warnsContaining(text string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, line := range c.warns {
		if strings.Contains(line, text) {
			n++
		}
	}
	return n
}

// firstMoveAside is what the worker says the first time it moves a row aside.
const firstMoveAside = "A queued email could not be sent or settled"

func newResendFixture(t *testing.T, cfg *EmailQueueWorkerConfig, rows ...*domain.EmailQueueEntry) *resendFixture {
	t.Helper()
	lt := newLaneTest(t, cfg, rows...)
	counter := &logCounter{}
	// A logger of the test's own, over the worker newLaneTest built
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	lt.w.logger = counter.logger(ctrl)
	resender := newFakeResender()
	lt.w.SetHistoryResender(resender)
	workspace := &domain.Workspace{ID: "ws-1", Integrations: []domain.Integration{
		emailIntegration("smtp-1", domain.EmailProviderKindSMTP, 6000),
	}}
	return &resendFixture{laneTest: lt, resender: resender, workspace: workspace, warns: counter}
}

// messageIDs and rowIDs are read before a test runs the lane: the fake queue removes a sent row
// from the slice it was given, which moves the rows the test still holds.
func messageIDs(rows []*domain.EmailQueueEntry) []string {
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.MessageID
	}
	return ids
}

func rowIDs(rows []*domain.EmailQueueEntry) []string {
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	return ids
}

func smtpRows(n int) []*domain.EmailQueueEntry {
	rows := queuedRows("smtp-1", n)
	for _, row := range rows {
		row.ProviderKind = domain.EmailProviderKindSMTP
		row.Payload.FromAddress = "sender@example.com"
	}
	return rows
}

func TestEmailQueueWorker_ResendIsMarkedBeforeTheProviderIsCalled(t *testing.T) {
	rows := smtpRows(2)
	ids := messageIDs(rows)
	f := newResendFixture(t, DefaultWorkerConfig(), rows...)
	events := &recorder{}
	f.resender.events = events
	f.resender.failed[ids[0]] = true // the first row failed before; the second is a first send
	f.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).
		DoAndReturn(func(_ context.Context, req domain.SendEmailProviderRequest, _ bool) error {
			events.add("send:" + req.MessageID)
			return nil
		}).Times(2)

	before := time.Now().UTC()
	within(t, 5*time.Second, func() { f.w.processWorkspace(f.workspace) })

	assert.Equal(t, []string{
		"resend:" + ids[0], "send:" + ids[0],
		"resend:" + ids[1], "send:" + ids[1],
	}, events.list(), "each row is marked right before its own provider call")
	assert.Equal(t, 2, f.queue.sentCount("smtp-1"))
	for _, at := range f.resender.times {
		assert.False(t, at.Before(before), "the mark carries the moment of this send")
		assert.True(t, at.Location() == time.UTC, "in UTC, as every stored time is")
	}
}

func TestEmailQueueWorker_ResendIsOffWithoutAResender(t *testing.T) {
	rows := smtpRows(1)
	ids := messageIDs(rows)
	f := newResendFixture(t, DefaultWorkerConfig(), rows...)
	f.w.SetHistoryResender(nil)
	f.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil).Times(1)

	within(t, 5*time.Second, func() { f.w.processWorkspace(f.workspace) })

	assert.Equal(t, 1, f.queue.sentCount("smtp-1"))
	assert.Zero(t, f.resender.callsFor(ids[0]))
}

// A row whose history row is held by somebody else's transaction cannot be recorded, so it is not
// sent: it is put back in the queue, due later, and the rows behind it are sent.
func TestEmailQueueWorker_RowThatCannotBeRecordedDoesNotStopTheRowsBehindIt(t *testing.T) {
	const poisoned, behind = 4, 6
	rows := smtpRows(poisoned + behind)
	ids, poisonRowIDs := messageIDs(rows), rowIDs(rows[:poisoned])
	cfg := DefaultWorkerConfig()
	cfg.HistoryWriteTimeout = 40 * time.Millisecond
	f := newResendFixture(t, cfg, rows...)
	for _, id := range ids[:poisoned] {
		f.resender.locked[id] = true
	}
	var sentMu sync.Mutex
	var sentIDs []string
	f.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).
		DoAndReturn(func(_ context.Context, req domain.SendEmailProviderRequest, _ bool) error {
			sentMu.Lock()
			defer sentMu.Unlock()
			sentIDs = append(sentIDs, req.MessageID)
			return nil
		}).AnyTimes()

	within(t, 10*time.Second, func() { f.w.processWorkspace(f.workspace) })

	sentMu.Lock()
	defer sentMu.Unlock()
	assert.Equal(t, ids[poisoned:], sentIDs, "the rows behind the poisoned ones are sent, in order; the poisoned ones are not")
	for _, id := range poisonRowIDs {
		got := f.queue.rowCopy(id)
		assert.Equal(t, domain.EmailQueueStatusPending, got.Status, id)
		assert.Equal(t, 0, got.Attempts, "nothing was tried: %s", id)
		require.NotNil(t, got.NextRetryAt, id)
		assert.True(t, got.NextRetryAt.After(time.Now()), "due later, so the fetch passes it by: %s", id)
		assert.Equal(t, 1, f.queue.perRow(func(q *fakeQueue) map[string]int { return q.claimReleased }, id))
	}
	assert.Equal(t, poisoned, f.warns.warnsContaining(firstMoveAside), "said once for each row")
}

// Whatever stops the history from being written, a refusal of the database or its absence, ends the
// same way: nothing is sent for the row, and it waits out of the window.
func TestEmailQueueWorker_AnyFailureToWriteTheHistoryMovesTheRowAside(t *testing.T) {
	for name, cause := range map[string]error{
		"a value that does not fit its column": errors.New("pq: value too long for type character varying(32)"),
		"a database that is gone":              errors.New("dial tcp 10.0.0.5:5432: connect: connection refused"),
		"a trigger that raises":                errors.New("pq: record \"new\" has no field \"x\""),
	} {
		cause := cause
		t.Run(name, func(t *testing.T) {
			rows := smtpRows(2)
			ids, rowID := messageIDs(rows), rows[0].ID
			f := newResendFixture(t, DefaultWorkerConfig(), rows...)
			f.resender.mu.Lock()
			f.resender.err = cause
			f.resender.mu.Unlock()
			f.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Times(0)

			within(t, 5*time.Second, func() { f.w.processWorkspace(f.workspace) })

			assert.Equal(t, 0, f.queue.sentCount("smtp-1"), "nothing is sent for an email whose history cannot be recorded")
			got := f.queue.rowCopy(rowID)
			assert.Equal(t, domain.EmailQueueStatusPending, got.Status)
			require.NotNil(t, got.NextRetryAt)
			assert.True(t, got.NextRetryAt.After(time.Now()))
			assert.Equal(t, 1, f.resender.callsFor(ids[0]))
		})
	}
}

// The same row moved aside again says nothing more, waits twice as long, and is given up on after
// movedAsideGiveUpAfter tries.
func TestEmailQueueWorker_MovedAsideRowWaitsLongerEachTimeAndIsGivenUp(t *testing.T) {
	t.Setenv("EMAIL_QUEUE_RETRY_BASE", "") // the queue's own one minute
	rows := smtpRows(1)
	rowID := rows[0].ID
	cfg := DefaultWorkerConfig()
	cfg.HistoryWriteTimeout = 20 * time.Millisecond
	f := newResendFixture(t, cfg, rows...)
	f.resender.locked[rows[0].MessageID] = true
	f.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Times(0)
	var failures []error
	f.w.SetCallbacks(nil, func(_ string, _ domain.EmailQueueSourceType, _ string, _ string, err error, permanent bool) {
		assert.True(t, permanent)
		failures = append(failures, err)
	})

	base := 1 * time.Minute
	var gaps []time.Duration
	for try := 1; try <= movedAsideGiveUpAfter; try++ {
		// The row is due again (its time has come)
		f.queue.mu.Lock()
		f.queue.rows[0].NextRetryAt = nil
		f.queue.mu.Unlock()
		started := time.Now()
		within(t, 5*time.Second, func() { f.w.processWorkspace(f.workspace) })
		got := f.queue.rowCopy(rowID)
		if try < movedAsideGiveUpAfter {
			require.NotNil(t, got.NextRetryAt, "try %d", try)
			gaps = append(gaps, got.NextRetryAt.Sub(started).Round(10*time.Second))
		}
	}

	var want []time.Duration
	for try := 0; try < movedAsideGiveUpAfter-1; try++ {
		want = append(want, base<<uint(try))
	}
	assert.Equal(t, want, gaps, "the delay doubles each time, as the queue's retry delay does")
	assert.Equal(t, 1, f.warns.warnsContaining(firstMoveAside), "said once, the first time")
	assert.Equal(t, 1, f.warns.warnsContaining("Giving up on a queued email"), "and once when given up on")
	assert.Equal(t, 1, f.queue.perRow(func(q *fakeQueue) map[string]int { return q.given }, rowID), "given up on for good")
	require.Len(t, failures, 1)
	assert.Contains(t, failures[0].Error(), fmt.Sprintf("given up after %d tries", movedAsideGiveUpAfter))
	assert.Contains(t, failures[0].Error(), "message history could not be written")
}

// A row that failed before and is refused for its pace by the provider now goes back to the queue
// with the failure on its history row again: the mark said it was sent, and it is not.
func TestEmailQueueWorker_ResentRowRefusedForPaceReadsFailedAgain(t *testing.T) {
	rows := smtpRows(1)
	f := newResendFixture(t, DefaultWorkerConfig(), rows...)
	f.resender.failed[rows[0].MessageID] = true
	f.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(errors.New("421 4.7.0 too many messages, rate limit exceeded")).AnyTimes()

	within(t, 5*time.Second, func() { processOne(f.w, f.workspace, rows[0]) })

	messages := f.historyMessages()
	require.Len(t, messages, 1)
	assert.Equal(t, rows[0].MessageID, messages[0].ID)
	require.NotNil(t, messages[0].FailedAt, "the history row says failed again, as the email is not sent")
	assert.Equal(t, 1, f.queue.releasedCount("smtp-1"), "the row went back to the queue")
}

// A first send that the provider refuses for its pace writes no history: a first row would fire
// the email.sent webhook for an email not sent yet.
func TestEmailQueueWorker_FirstSendRefusedForPaceWritesNoHistory(t *testing.T) {
	rows := smtpRows(1)
	f := newResendFixture(t, DefaultWorkerConfig(), rows...)
	f.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(errors.New("421 4.7.0 too many messages, rate limit exceeded")).AnyTimes()

	within(t, 5*time.Second, func() { processOne(f.w, f.workspace, rows[0]) })

	assert.Empty(t, f.historyMessages())
	assert.Equal(t, 1, f.queue.releasedCount("smtp-1"))
}

// A write of a message's history that waits on a lock ends at HistoryWriteTimeout, and the send
// goes on: the row is settled, whatever its history did. The wall-clock bound on how long the send takes is in
// TestEmailQueueWorker_HistoryWriteIsBounded_Timing, which runs only when asked (the cost-tests switch).
func TestEmailQueueWorker_HistoryWriteIsBounded(t *testing.T) {
	testEmailQueueWorkerHistoryWriteIsBounded(t, false)
}

// TestEmailQueueWorker_HistoryWriteIsBounded_Timing is that test with its bound on how long the send takes; it prints the number before it asserts.
func TestEmailQueueWorker_HistoryWriteIsBounded_Timing(t *testing.T) {
	requireCostTests(t)
	testEmailQueueWorkerHistoryWriteIsBounded(t, true)
}

func testEmailQueueWorkerHistoryWriteIsBounded(t *testing.T, timing bool) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	counter := &logCounter{}
	queueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	email := mocks.NewMockEmailServiceInterface(ctrl)
	history := mocks.NewMockMessageHistoryRepository(ctrl)
	cfg := DefaultWorkerConfig()
	cfg.HistoryWriteTimeout = 50 * time.Millisecond
	w := NewEmailQueueWorker(queueRepo, mocks.NewMockWorkspaceRepository(ctrl), email, history, cfg, counter.logger(ctrl))
	w.initContexts(context.Background())

	workspace := &domain.Workspace{ID: "ws-1", Integrations: []domain.Integration{
		emailIntegration("smtp-1", domain.EmailProviderKindSMTP, 6000),
	}}
	entry := smtpRows(1)[0]
	queueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "ws-1", entry.ID, "smtp-1").Return(nil)
	email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)
	queueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", entry.ID).Return(nil)
	history.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, _ string, _ string, _ *domain.MessageHistory) error {
			<-ctx.Done() // somebody else holds the row
			return ctx.Err()
		})

	took := within(t, 5*time.Second, func() { processOne(w, workspace, entry) })

	if timing {
		t.Logf("a send whose history write waits on a lock, the write's limit 50ms: %s (bound: under 2s)", took)
		assert.Less(t, took, 2*time.Second, "the write did not wait for the lock to go")
	}
	assert.Equal(t, 1, counter.warnsContaining("Failed to upsert message history"))
}

// A send that panics does not take the worker down: a row that had not reached the provider is
// moved aside, and one that had is settled as failed for good, so neither comes back to panic
// again.
func TestEmailQueueWorker_PanickingSendIsSettled(t *testing.T) {
	t.Run("before the provider is called the row is moved aside", func(t *testing.T) {
		rows := smtpRows(1)
		f := newResendFixture(t, DefaultWorkerConfig(), rows...)
		f.w.SetHistoryResender(panickingResender{})
		f.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Times(0)

		within(t, 5*time.Second, func() { f.w.processWorkspace(f.workspace) })

		got := f.queue.rowCopy(rows[0].ID)
		assert.Equal(t, domain.EmailQueueStatusPending, got.Status)
		require.NotNil(t, got.NextRetryAt)
		assert.True(t, got.NextRetryAt.After(time.Now()))
		assert.Equal(t, 0, f.queue.sentCount("smtp-1"))
	})

	t.Run("after the provider was called the row is failed for good", func(t *testing.T) {
		rows := smtpRows(2)
		f := newResendFixture(t, DefaultWorkerConfig(), rows...)
		f.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).
			DoAndReturn(func(_ context.Context, req domain.SendEmailProviderRequest, _ bool) error {
				if req.MessageID == rows[0].MessageID {
					panic("the provider client blew up")
				}
				return nil
			}).Times(2)

		within(t, 5*time.Second, func() { f.w.processWorkspace(f.workspace) })

		assert.Equal(t, 1, f.queue.perRow(func(q *fakeQueue) map[string]int { return q.given }, rows[0].ID), "failed for good")
		assert.Equal(t, 1, f.queue.perRow(func(q *fakeQueue) map[string]int { return q.sent }, rows[1].ID), "the row behind it is sent")
		f.warns.mu.Lock()
		defer f.warns.mu.Unlock()
		assert.Len(t, f.warns.errs, 1, "the panic is logged")
	})
}

type panickingResender struct{}

func (panickingResender) BeginResend(context.Context, string, string, time.Time, *domain.ChannelOptions) (bool, error) {
	panic("history exploded")
}

func TestEmailQueueWorker_HistoryWriteTimeoutDefaults(t *testing.T) {
	assert.Equal(t, 5*time.Second, DefaultWorkerConfig().HistoryWriteTimeout)
	cfg := EmailQueueWorkerConfig{}
	assert.Equal(t, 5*time.Second, cfg.withSendDefaults().HistoryWriteTimeout, "a partial configuration cannot wait for ever")
	cfg.HistoryWriteTimeout = time.Second
	assert.Equal(t, time.Second, cfg.withSendDefaults().HistoryWriteTimeout)
}
