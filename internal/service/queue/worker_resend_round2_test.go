package queue

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
)

// historyFake is message history's Upsert with a say over what it does: every write is an event
// ("upsert-sent" for a write that is a send, "upsert-failed" for one that records a failure), and
// refuse, when set, makes it fail the writes it returns an error for, as a write that waits on a
// lock somebody else holds does when its deadline ends the wait.
type historyFake struct {
	mu     sync.Mutex
	events *recorder
	refuse func(message *domain.MessageHistory) error
	writes []*domain.MessageHistory
}

func (h *historyFake) upsert(_ context.Context, _ string, _ string, message *domain.MessageHistory) error {
	h.mu.Lock()
	refuse := h.refuse
	h.writes = append(h.writes, message)
	h.mu.Unlock()
	kind := "upsert-sent"
	if message.FailedAt != nil {
		kind = "upsert-failed"
	}
	h.events.add(kind + ":" + message.ID)
	if refuse != nil {
		return refuse(message)
	}
	return nil
}

func (h *historyFake) setRefuse(refuse func(message *domain.MessageHistory) error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.refuse = refuse
}

// refuseFailures is a lock held on the history row: only the write that records a failure meets it
// (the mark that comes before the provider call was made while the row was free).
func refuseFailures(message *domain.MessageHistory) error {
	if message.FailedAt != nil {
		return fmt.Errorf("failed to upsert message history: %w", context.DeadlineExceeded)
	}
	return nil
}

// roundTwoFixture is one worker over a fake queue, with a resender, a history and one recorder
// of everything that happens to them, for the integration the workspace has.
type roundTwoFixture struct {
	*laneTest
	resender  *fakeResender
	history   *historyFake
	events    *recorder
	workspace *domain.Workspace
	warns     *logCounter
}

func newRoundTwoFixture(t *testing.T, cfg *EmailQueueWorkerConfig, workspace *domain.Workspace, rows ...*domain.EmailQueueEntry) *roundTwoFixture {
	t.Helper()
	lt := newLaneTest(t, cfg, rows...)
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	counter := &logCounter{}
	lt.w.logger = counter.logger(ctrl)

	events := &recorder{}
	resender := newFakeResender()
	resender.events = events
	lt.w.SetHistoryResender(resender)

	history := &historyFake{events: events}
	repo := mocks.NewMockMessageHistoryRepository(ctrl)
	repo.EXPECT().Upsert(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(history.upsert).AnyTimes()
	lt.w.messageHistoryRepo = repo

	return &roundTwoFixture{laneTest: lt, resender: resender, history: history, events: events, workspace: workspace, warns: counter}
}

// sends makes the provider answer each send with the next of answers (the last one repeats), and
// records every send as an event.
func (f *roundTwoFixture) sends(answers ...error) {
	var mu sync.Mutex
	call := 0
	f.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).
		DoAndReturn(func(_ context.Context, request domain.SendEmailProviderRequest, _ bool) error {
			f.events.add("send:" + request.MessageID)
			mu.Lock()
			defer mu.Unlock()
			answer := answers[min(call, len(answers)-1)]
			call++
			return answer
		}).AnyTimes()
}

func mailgunWorkspace() *domain.Workspace {
	return &domain.Workspace{ID: "ws-1", Integrations: []domain.Integration{
		emailIntegration("mg-1", domain.EmailProviderKindMailgun, 6000),
	}}
}

// mailgunRows are automation rows of a Mailgun integration: the sends whose history row is written
// before the provider is called, so that a fast reply can be matched to them.
func mailgunRows(n int) []*domain.EmailQueueEntry {
	rows := queuedRows("mg-1", n)
	for _, row := range rows {
		row.ProviderKind = domain.EmailProviderKindMailgun
		row.SourceType = domain.EmailQueueSourceAutomation
		row.SourceID = "auto-1"
		row.Payload.FromAddress = "sender@example.com"
	}
	return rows
}

func sesBroadcastWorkspace() *domain.Workspace {
	return &domain.Workspace{ID: "ws-1", Integrations: []domain.Integration{
		emailIntegration("ses-1", domain.EmailProviderKindSES, 6000),
	}}
}

// sesRows are broadcast rows of an SES integration: nothing is written to history for them before
// the provider is called, unless they are sent again.
func sesRows(n int) []*domain.EmailQueueEntry {
	rows := queuedRows("ses-1", n)
	for _, row := range rows {
		row.ProviderKind = domain.EmailProviderKindSES
		row.Payload.FromAddress = "sender@example.com"
	}
	return rows
}

// The stop-on-reply write of a Mailgun automation email says sent, and over a failed row it clears
// the failure and dates the message. It is made right before the provider is called, after the
// throttle handoff and the mark of a message sent again, so that a send cancelled or refused
// before that is never recorded as sent, and the date it leaves is the moment of the send.
func TestEmailQueueWorker_StopOnReplyWriteIsRightBeforeTheProviderCall(t *testing.T) {
	t.Run("a message sent again is marked first, then the stop-on-reply row is written, then it is sent", func(t *testing.T) {
		rows := mailgunRows(1)
		id := rows[0].MessageID
		f := newRoundTwoFixture(t, DefaultWorkerConfig(), mailgunWorkspace(), rows...)
		f.resender.failed[id] = true
		f.sends(nil)

		within(t, 5*time.Second, func() { f.w.processWorkspace(f.workspace) })

		assert.Equal(t, []string{"resend:" + id, "upsert-sent:" + id, "send:" + id, "upsert-sent:" + id}, f.events.list(),
			"the mark, the stop-on-reply write, the provider, and the write after it")
		assert.Equal(t, 1, f.queue.sentCount("mg-1"))
	})

	t.Run("a first send writes the stop-on-reply row right before the provider too", func(t *testing.T) {
		rows := mailgunRows(1)
		id := rows[0].MessageID
		f := newRoundTwoFixture(t, DefaultWorkerConfig(), mailgunWorkspace(), rows...)
		f.sends(nil)

		within(t, 5*time.Second, func() { f.w.processWorkspace(f.workspace) })

		assert.Equal(t, []string{"resend:" + id, "upsert-sent:" + id, "send:" + id, "upsert-sent:" + id}, f.events.list())
	})
}

// A Mailgun row sent again that the provider then refuses for its pace goes back to the queue with
// its history row saying failed again, not sent.
func TestEmailQueueWorker_MailgunResendRefusedForPaceReadsFailedAgain(t *testing.T) {
	rows := mailgunRows(1)
	id := rows[0].MessageID
	f := newRoundTwoFixture(t, DefaultWorkerConfig(), mailgunWorkspace(), rows...)
	f.resender.failed[id] = true
	f.sends(mailgunThrottle)

	within(t, 5*time.Second, func() { processOne(f.w, f.workspace, rows[0]) })

	assert.Equal(t, []string{"resend:" + id, "upsert-sent:" + id, "send:" + id, "upsert-failed:" + id}, f.events.list())
	assert.Equal(t, 1, f.queue.releasedCount("mg-1"), "the row went back to the queue")
	f.history.mu.Lock()
	defer f.history.mu.Unlock()
	require.Len(t, f.history.writes, 2)
	assert.NotNil(t, f.history.writes[1].FailedAt, "the last word on the history row is the failure")
}

// A Mailgun row sent again that bounces for good (the mailbox does not exist) is failed, and its
// history row says so.
func TestEmailQueueWorker_MailgunResendThatBouncesReadsFailed(t *testing.T) {
	rows := mailgunRows(1)
	id := rows[0].MessageID
	f := newRoundTwoFixture(t, DefaultWorkerConfig(), mailgunWorkspace(), rows...)
	f.resender.failed[id] = true
	f.sends(errors.New("550 5.1.1 mailbox unavailable"))

	within(t, 5*time.Second, func() { processOne(f.w, f.workspace, rows[0]) })

	assert.Equal(t, []string{"resend:" + id, "upsert-sent:" + id, "send:" + id, "upsert-failed:" + id}, f.events.list())
	assert.Equal(t, 1, f.queue.perRow(func(q *fakeQueue) map[string]int { return q.given }, rows[0].ID), "failed for good")
	f.history.mu.Lock()
	defer f.history.mu.Unlock()
	require.Len(t, f.history.writes, 2)
	require.NotNil(t, f.history.writes[1].FailedAt)
	require.NotNil(t, f.history.writes[1].StatusInfo)
	assert.Contains(t, *f.history.writes[1].StatusInfo, "mailbox unavailable")
}

// A send cut at shutdown while it waits for its turn in the destination window was never sent, so
// nothing about it is written to history: not the mark of a message sent again, not the
// stop-on-reply row.
func TestEmailQueueWorker_SendCancelledWhileItWaitsForItsTurnWritesNoHistory(t *testing.T) {
	const (
		workspaceID  = "ws-1"
		senderDomain = "example.com"
	)
	rows := mailgunRows(1)
	id := rows[0].MessageID
	f := newRoundTwoFixture(t, DefaultWorkerConfig(), mailgunWorkspace(), rows...)
	f.resender.failed[id] = true
	f.sends(nil)

	// A destination window whose day holds two sends, so that the third waits for the first to
	// leave it; the wait is cut by the shutdown.
	th, clock := clockedThrottle(0)
	th.sleep = func(context.Context, time.Duration) bool {
		f.w.abortSends()
		return false
	}
	f.w.destThrottle = th
	policy := domainPolicyOf(t, &domain.EmailProvider{}, 6000, map[string]int{senderDomain: 2}, clock.Now())
	far := clock.Now().Add(2 * domain.SenderDomainCapWindow)
	for _, address := range []string{"a@gmail.com", "b@outlook.com"} {
		slot, ok := th.Reserve("ws-1/mg-1", workspaceID, policy, domain.DestinationGroupOf(address), senderDomain, far)
		require.True(t, ok)
		require.True(t, th.Handoff(context.Background(), slot))
	}
	place, ok := th.Reserve("ws-1/mg-1", workspaceID, policy, domain.DestinationGroupOther, senderDomain, far)
	require.True(t, ok)
	require.Positive(t, place.Delay, "its turn is a day away")

	integration := f.workspace.GetIntegrationByID("mg-1")
	f.w.rateLimiter.EffectivePerMinute(integration.ID, integrationRate(integration))
	within(t, 5*time.Second, func() {
		f.w.processReservedEntry(f.workspace, integration, rows[0], nil, nil, nil, f.w.rateLimiter.CurrentGeneration(integration.ID), place)
	})

	assert.Empty(t, f.events.list(), "no mark, no stop-on-reply row, no send: nothing about the message was written")
	assert.Zero(t, f.queue.sentCount("mg-1"))
	assert.Equal(t, domain.EmailQueueStatusProcessing, f.queue.rowCopy(rows[0].ID).Status, "the row stays in processing, as a send cut at that point does")
}

// A message marked as sent before the provider is called whose failure cannot then be written to
// history (a lock appeared on the row since) must not be settled as if all were well: its history
// row would read sent for an email the provider refused, for good if this was its last attempt,
// and the next attempt, which would find the row not saying failed, would not date it again. The
// row goes back to the queue, out of the window, with its attempt returned; its next attempt marks
// the row again, and this time the failure is written.
func TestEmailQueueWorker_FailedAttemptWhoseHistoryCannotBeWrittenIsNotSettled(t *testing.T) {
	cases := []struct {
		name string
		// refusal is what the provider answers; settled is what the attempt does once the failure can be
		// written, as the queue's own counters see it
		refusal error
		settled func(t *testing.T, lt *laneTest, rowID string)
	}{
		{
			name:    "an ordinary provider failure",
			refusal: unavailable,
			settled: func(t *testing.T, lt *laneTest, rowID string) {
				assert.Equal(t, 1, lt.queue.perRow(func(q *fakeQueue) map[string]int { return q.failed }, rowID), "retried, as any provider failure is")
				assert.Zero(t, lt.queue.perRow(func(q *fakeQueue) map[string]int { return q.given }, rowID))
			},
		},
		{
			name:    "a refusal for the sending pace",
			refusal: sesThrottle,
			settled: func(t *testing.T, lt *laneTest, rowID string) {
				assert.Equal(t, 1, lt.queue.perRow(func(q *fakeQueue) map[string]int { return q.released }, rowID), "given back for the lower pace")
			},
		},
		{
			name:    "a mailbox that does not exist",
			refusal: sesRecipient,
			settled: func(t *testing.T, lt *laneTest, rowID string) {
				assert.Equal(t, 1, lt.queue.perRow(func(q *fakeQueue) map[string]int { return q.given }, rowID), "failed for good")
			},
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			rows := sesRows(1)
			id, rowID := rows[0].MessageID, rows[0].ID
			f := newRoundTwoFixture(t, DefaultWorkerConfig(), sesBroadcastWorkspace(), rows...)
			f.resender.failed[id] = true
			f.history.setRefuse(refuseFailures)
			f.sends(tc.refusal)

			// 1. The failure cannot be written: nothing is settled
			within(t, 5*time.Second, func() { f.w.processWorkspace(f.workspace) })

			got := f.queue.rowCopy(rowID)
			assert.Equal(t, domain.EmailQueueStatusPending, got.Status, "back in the queue, not failed")
			require.NotNil(t, got.NextRetryAt)
			assert.True(t, got.NextRetryAt.After(time.Now()), "due later")
			assert.Equal(t, 0, got.Attempts, "the attempt is given back")
			assert.Zero(t, f.queue.perRow(func(q *fakeQueue) map[string]int { return q.failed }, rowID), "not failed")
			assert.Zero(t, f.queue.perRow(func(q *fakeQueue) map[string]int { return q.given }, rowID), "not given up on")
			assert.Zero(t, f.queue.perRow(func(q *fakeQueue) map[string]int { return q.released }, rowID), "not given back as it was")
			assert.Equal(t, 1, f.queue.claimReleasedCount("ses-1"), "moved aside")

			// 2. The lock is gone and the row's time has come: the next attempt marks the history row
			// again (it does not say failed any more, and that is no reason to skip it), the provider
			// refuses again, and now the failure is written and the attempt settled.
			f.history.setRefuse(nil)
			f.queue.mu.Lock()
			f.queue.rows[0].NextRetryAt = nil
			f.queue.mu.Unlock()
			within(t, 5*time.Second, func() { f.w.processWorkspace(f.workspace) })

			assert.Equal(t, 2, f.resender.callsFor(id), "the second attempt marks the row again")
			events := f.events.list()
			require.NotEmpty(t, events)
			assert.Equal(t, "upsert-failed:"+id, events[len(events)-1], "the last word on the history row is the failure")
			tc.settled(t, f.laneTest, rowID)
		})
	}
}

// A Mailgun automation email's stop-on-reply write is a mark like the other, and a failure that
// cannot be written over it is handled the same way.
func TestEmailQueueWorker_MailgunFailedAttemptWhoseHistoryCannotBeWrittenIsNotSettled(t *testing.T) {
	rows := mailgunRows(1)
	rowID := rows[0].ID
	f := newRoundTwoFixture(t, DefaultWorkerConfig(), mailgunWorkspace(), rows...)
	f.history.setRefuse(refuseFailures)
	f.sends(unavailable)

	within(t, 5*time.Second, func() { f.w.processWorkspace(f.workspace) })

	got := f.queue.rowCopy(rowID)
	assert.Equal(t, domain.EmailQueueStatusPending, got.Status)
	require.NotNil(t, got.NextRetryAt)
	assert.Zero(t, f.queue.perRow(func(q *fakeQueue) map[string]int { return q.failed }, rowID))
}

// A first send that fails and whose failure cannot be written has no history row that says
// anything: it is settled as ever (nothing was marked), whatever the history does.
func TestEmailQueueWorker_FirstSendThatFailsIsSettledWhateverTheHistoryDoes(t *testing.T) {
	rows := sesRows(1)
	rowID := rows[0].ID
	f := newRoundTwoFixture(t, DefaultWorkerConfig(), sesBroadcastWorkspace(), rows...)
	f.history.setRefuse(refuseFailures)
	f.sends(unavailable)

	within(t, 5*time.Second, func() { f.w.processWorkspace(f.workspace) })

	assert.Equal(t, 1, f.queue.perRow(func(q *fakeQueue) map[string]int { return q.failed }, rowID), "retried")
	assert.Zero(t, f.queue.claimReleasedCount("ses-1"))
}
