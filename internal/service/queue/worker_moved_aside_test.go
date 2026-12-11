package queue

import (
	"context"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
)

// How many times a row has been moved aside is on the row, not in the worker: a worker started
// after the earlier one stopped finds the count where it was left, goes on with the delay it had
// reached, and gives the row up after the same seven tries, instead of starting its budget, and
// its warning, over each time the process restarts.
func TestEmailQueueWorker_MovedAsideCountSurvivesARestart(t *testing.T) {
	t.Setenv("EMAIL_QUEUE_RETRY_BASE", "") // the queue's own one minute

	rows := smtpRows(1)
	rowID, messageID := rows[0].ID, rows[0].MessageID
	cfg := DefaultWorkerConfig()
	cfg.HistoryWriteTimeout = 20 * time.Millisecond
	first := newResendFixture(t, cfg, rows...)
	first.resender.locked[messageID] = true
	first.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Times(0)

	due := func(lt *laneTest) {
		lt.queue.mu.Lock()
		defer lt.queue.mu.Unlock()
		lt.queue.rows[0].NextRetryAt = nil
	}
	retryDelay := func(lt *laneTest, from time.Time) time.Duration {
		got := lt.queue.rowCopy(rowID)
		require.NotNil(t, got.NextRetryAt)
		return got.NextRetryAt.Sub(from).Round(10 * time.Second)
	}

	// The first worker moves the row aside three times
	var delays []time.Duration
	for try := 1; try <= 3; try++ {
		due(first.laneTest)
		started := time.Now()
		within(t, 5*time.Second, func() { first.w.processWorkspace(first.workspace) })
		delays = append(delays, retryDelay(first.laneTest, started))
		assert.Equal(t, try, first.queue.rowCopy(rowID).Payload.MovedAside, "the count is on the row")
	}
	assert.Equal(t, []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute}, delays)
	assert.Equal(t, 1, first.warns.warnsContaining(firstMoveAside), "said once")

	// A worker that starts afterwards, over the same queue and the same locked row, remembers nothing
	// of that but what the row says
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	counter := &logCounter{}
	queueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	first.queue.wire(queueRepo)
	emailService := mocks.NewMockEmailServiceInterface(ctrl)
	emailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Times(0)
	history := mocks.NewMockMessageHistoryRepository(ctrl)
	history.EXPECT().Upsert(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	second := NewEmailQueueWorker(queueRepo, mocks.NewMockWorkspaceRepository(ctrl), emailService, history, cfg, counter.logger(ctrl))
	second.initContexts(context.Background())
	resender := newFakeResender()
	resender.locked[messageID] = true
	second.SetHistoryResender(resender)
	var given []error
	second.SetCallbacks(nil, func(_ string, _ domain.EmailQueueSourceType, _ string, _ string, err error, _ bool) {
		given = append(given, err)
	})

	for try := 4; try < movedAsideGiveUpAfter; try++ {
		due(first.laneTest)
		started := time.Now()
		within(t, 5*time.Second, func() { second.processWorkspace(first.workspace) })
		delays = append(delays, retryDelay(first.laneTest, started))
		assert.Equal(t, try, first.queue.rowCopy(rowID).Payload.MovedAside)
	}
	assert.Equal(t, []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 32 * time.Minute}, delays,
		"the delay goes on doubling where the first worker left it")
	assert.Zero(t, counter.warnsContaining(firstMoveAside), "and the second worker does not say it again")

	// The seventh time is the last
	due(first.laneTest)
	within(t, 5*time.Second, func() { second.processWorkspace(first.workspace) })
	assert.Equal(t, 1, first.queue.perRow(func(q *fakeQueue) map[string]int { return q.given }, rowID), "given up on, after seven tries in all")
	require.Len(t, given, 1)
	assert.Contains(t, given[0].Error(), "given up after 7 tries")
	assert.Equal(t, 1, counter.warnsContaining("Giving up on a queued email"))
}

// A worker that starts over a row that has already been moved aside six times gives it up at the
// next one: the budget is not the process's.
func TestEmailQueueWorker_RowMovedAsideSixTimesIsGivenUpAtTheSeventh(t *testing.T) {
	rows := smtpRows(1)
	rows[0].Payload.MovedAside = movedAsideGiveUpAfter - 1
	rowID, messageID := rows[0].ID, rows[0].MessageID
	cfg := DefaultWorkerConfig()
	cfg.HistoryWriteTimeout = 20 * time.Millisecond
	f := newResendFixture(t, cfg, rows...)
	f.resender.locked[messageID] = true
	f.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Times(0)

	within(t, 5*time.Second, func() { f.w.processWorkspace(f.workspace) })

	assert.Equal(t, 1, f.queue.perRow(func(q *fakeQueue) map[string]int { return q.given }, rowID))
	assert.Zero(t, f.warns.warnsContaining(firstMoveAside), "it is not the first time")
}
