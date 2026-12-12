package queue

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// integrationWithSender is an SMTP integration whose one sender, the default, has this address.
func integrationWithSender(id, email string) domain.Integration {
	return domain.Integration{
		ID:   id,
		Type: domain.IntegrationTypeEmail,
		EmailProvider: domain.EmailProvider{
			Kind:               domain.EmailProviderKindSMTP,
			RateLimitPerMinute: 100,
			Senders:            []domain.EmailSender{{ID: "sender-" + id, Email: email, Name: id, IsDefault: true}},
		},
	}
}

// transactionalOnlyIntegration is an integration that cannot serve marketing sends.
func transactionalOnlyIntegration(id, email string) domain.Integration {
	integration := integrationWithSender(id, email)
	integration.EmailProvider.Kind = domain.EmailProviderKindMailjet
	return integration
}

// movedSenderWorkspace splits one integration in two: "old" keeps the default sender, and the
// sender "sender-moved" (moved@example.com) now lives on "new", with a rate of its own.
func movedSenderWorkspace() *domain.Workspace {
	old := integrationWithSender("old", "default@example.com")
	moved := integrationWithSender("new", "moved@example.com")
	moved.EmailProvider.Senders[0].ID = "sender-moved"
	moved.EmailProvider.RateLimitPerMinute = 30
	return &domain.Workspace{ID: "ws-1", Integrations: []domain.Integration{old, moved}}
}

// rowQueuedOnOld is a row queued on "old" back when it had the sender that has since moved.
func rowQueuedOnOld(email string) *domain.EmailQueueEntry {
	row := mailRow("old", email)
	row.ProviderKind = domain.EmailProviderKindSMTP
	row.Payload = domain.EmailQueuePayload{
		FromAddress:        "moved@example.com",
		FromName:           "Moved",
		SenderID:           "sender-moved",
		ResolvedSenderID:   "sender-moved",
		Subject:            "Subject",
		HTMLContent:        "<p>Hello</p>",
		RateLimitPerMinute: 100,
	}
	return row
}

// countingLogger records how often the worker says a row was moved, at Info. The worker logs
// the first move of a (workspace, From, integration) at Info and the rest at Debug.
func countingLogger(ctrl *gomock.Controller, infos *int, mu *sync.Mutex) *pkgmocks.MockLogger {
	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithFields(gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Debug(gomock.Any()).AnyTimes()
	log.EXPECT().Info(gomock.Any()).Do(func(string) {
		mu.Lock()
		defer mu.Unlock()
		*infos++
	}).AnyTimes()
	log.EXPECT().Warn(gomock.Any()).AnyTimes()
	log.EXPECT().Error(gomock.Any()).AnyTimes()
	return log
}

// A row queued on an integration whose sender then moved to another integration is not failed:
// the worker hands it to the integration that owns the sender, and that integration's lane sends
// it, as the address the row carries. Splitting one integration into one per sending domain while
// rows are queued on it failed every such row for good before.
func TestEmailQueueWorker_RowWhoseSenderMovedGoesToItsOwner(t *testing.T) {
	t.Run("the row is moved by the old lane and sent by the new one", func(t *testing.T) {
		workspace := movedSenderWorkspace()
		// The old integration has a throttle with one Gmail place a window: the row holds that
		// place when it is found not to be the old integration's to send
		workspace.Integrations[0].EmailProvider.Throttle = enabledThrottle(true, 1, 300, false)
		row := rowQueuedOnOld("a@gmail.com")
		rowID := row.ID
		l := newLaneTest(t, batchOf(10), row)

		var sentRequests []domain.SendEmailProviderRequest
		var mu sync.Mutex
		l.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).
			DoAndReturn(func(_ context.Context, request domain.SendEmailProviderRequest, _ bool) error {
				mu.Lock()
				defer mu.Unlock()
				sentRequests = append(sentRequests, request)
				return nil
			}).AnyTimes()

		// Round one: the old lane claims the row and finds the sender gone
		l.w.processLane(workspace, workspace.GetIntegrationByID("old"), nil, nil, nil)

		assert.Equal(t, 1, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.rebound }, rowID), "moved once")
		assert.Zero(t, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.given }, rowID), "not refused")
		assert.Zero(t, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.failed }, rowID), "not failed")
		moved := l.queue.rows[0]
		assert.Equal(t, domain.EmailQueueStatusPending, moved.Status, "left pending for the owner's lane")
		assert.Equal(t, "new", moved.IntegrationID)
		assert.Equal(t, domain.EmailProviderKindSMTP, moved.ProviderKind)
		assert.Equal(t, 30, moved.Payload.RateLimitPerMinute, "the rate limit is the owner's")
		assert.Zero(t, moved.Attempts, "the claim's attempt is given back: nothing was sent and nobody refused it")
		mu.Lock()
		assert.Empty(t, sentRequests, "nothing reached a provider yet")
		mu.Unlock()
		assert.Empty(t, l.w.destThrottle.buckets, "the old integration's throttle place is given back")
		assert.Zero(t, l.w.GetCircuitBreakerStats()["old"].Failures, "a moved row is not a provider failure")
		assert.False(t, l.w.circuitBreaker.IsOpen("old"))

		// Round two: the owner's lane sends it
		l.w.processLane(workspace, workspace.GetIntegrationByID("new"), nil, nil, nil)

		mu.Lock()
		defer mu.Unlock()
		require.Len(t, sentRequests, 1, "sent once")
		assert.Equal(t, "new", sentRequests[0].IntegrationID, "through the integration that owns the sender")
		assert.Equal(t, "moved@example.com", sentRequests[0].FromAddress, "as the address the row was queued with")
		assert.Equal(t, "a@gmail.com", sentRequests[0].To)
		assert.Zero(t, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.given }, rowID))
		assert.Equal(t, 0, l.queue.pending(), "the row is gone, sent")
	})

	t.Run("a row sent without a chosen sender follows its From by address", func(t *testing.T) {
		// Rows queued before the sender was recorded carry only the From
		workspace := movedSenderWorkspace()
		row := rowQueuedOnOld("a@example.com")
		row.Payload.SenderID = ""
		row.Payload.ResolvedSenderID = ""
		rowID := row.ID
		l := newThrottleLane(t, batchOf(10), 0, row)

		l.w.processLane(workspace, workspace.GetIntegrationByID("old"), nil, nil, nil)
		l.w.processLane(workspace, workspace.GetIntegrationByID("new"), nil, nil, nil)

		assert.Equal(t, 1, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.rebound }, rowID))
		assert.Equal(t, []string{"a@example.com"}, l.sent())
	})

	t.Run("an automation row moves too", func(t *testing.T) {
		workspace := movedSenderWorkspace()
		row := rowQueuedOnOld("a@example.com")
		row.SourceType = domain.EmailQueueSourceAutomation
		l := newThrottleLane(t, batchOf(10), 0, row)

		l.w.processLane(workspace, workspace.GetIntegrationByID("old"), nil, nil, nil)
		l.w.processLane(workspace, workspace.GetIntegrationByID("new"), nil, nil, nil)

		assert.Equal(t, []string{"a@example.com"}, l.sent())
	})

	t.Run("a probe the row held is given back, so the breaker is not left waiting on it", func(t *testing.T) {
		workspace := movedSenderWorkspace()
		row := rowQueuedOnOld("a@example.com")
		cfg := batchOf(10)
		cfg.CircuitBreakerCooldown = 20 * time.Millisecond
		l := newThrottleLane(t, cfg, 0, row)
		openCircuit(t, l.w, "old")
		time.Sleep(60 * time.Millisecond) // past the cooldown: the lane's next round is a probe

		l.w.processLane(workspace, workspace.GetIntegrationByID("old"), nil, nil, nil)

		assert.Equal(t, 1, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.rebound }, row.ID))
		ticket, allowed := l.w.circuitBreaker.Allow("old")
		assert.True(t, allowed, "the next round can probe at once, not after another cooldown")
		assert.True(t, ticket.Probe)
	})
}

// No usable owner, no move: the row is refused for good as before, with its message history
// failure, and nothing is rebound.
func TestEmailQueueWorker_RowWithNoOwnerOfItsSenderIsStillRefused(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(w *domain.Workspace)
		from   string
	}{
		{"nobody has the address", func(w *domain.Workspace) {}, "ghost@example.com"},
		{"only a transactional-only integration has it", func(w *domain.Workspace) {
			w.Integrations = append(w.Integrations, transactionalOnlyIntegration("mj", "moved@example.com"))
			w.Integrations[1].EmailProvider.Senders[0].Email = "renamed@example.com"
		}, "moved@example.com"},
		{"two integrations have it", func(w *domain.Workspace) {
			w.Integrations = append(w.Integrations, integrationWithSender("twin", "moved@example.com"))
		}, "moved@example.com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			workspace := movedSenderWorkspace()
			tc.mutate(workspace)
			row := rowQueuedOnOld("a@example.com")
			row.Payload.FromAddress = tc.from
			row.Payload.SenderID = ""
			row.Payload.ResolvedSenderID = ""
			rowID := row.ID
			l := newThrottleLane(t, batchOf(10), 0, row)

			l.w.processLane(workspace, workspace.GetIntegrationByID("old"), nil, nil, nil)

			assert.Zero(t, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.rebound }, rowID), "not moved")
			assert.Equal(t, 1, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.given }, rowID), "refused for good")
			assert.Empty(t, l.sent())
		})
	}
}

// One line says rows are being moved for a (workspace, From, integration); the rest of its rows
// go at Debug, so a campaign of thousands does not write thousands of lines. Another From, or
// another owner, is another line.
func TestEmailQueueWorker_MovingRowsIsLoggedOncePerSenderAndOwner(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	var infos int
	var mu sync.Mutex

	queue := newFakeQueue()
	queueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	queue.wire(queueRepo)
	history := mocks.NewMockMessageHistoryRepository(ctrl)
	w := NewEmailQueueWorker(queueRepo, mocks.NewMockWorkspaceRepository(ctrl), mocks.NewMockEmailServiceInterface(ctrl),
		history, DefaultWorkerConfig(), countingLogger(ctrl, &infos, &mu))
	w.initContexts(context.Background())

	workspace := movedSenderWorkspace()
	workspace.Integrations = append(workspace.Integrations, integrationWithSender("third", "elsewhere@example.com"))
	move := func(from, email string) {
		row := rowQueuedOnOld(email)
		row.Payload.FromAddress = from
		row.Payload.SenderID = ""
		row.Payload.ResolvedSenderID = ""
		queue.rows = append(queue.rows, row)
		queue.mu.Lock()
		row.Status = domain.EmailQueueStatusProcessing
		queue.mu.Unlock()
		w.rebindToSenderOwner(workspace, workspace.GetIntegrationByID("old"), row)
	}

	move("moved@example.com", "a@example.com")
	move("moved@example.com", "b@example.com")
	move("Moved@Example.com", "c@example.com")
	mu.Lock()
	assert.Equal(t, 1, infos, "three rows of one From to one owner: one line")
	mu.Unlock()

	move("elsewhere@example.com", "d@example.com")
	mu.Lock()
	assert.Equal(t, 2, infos, "another From, another owner: one more")
	mu.Unlock()
}

// If recording the move fails the row is not failed: it stays claimed and comes back after two
// minutes, as a send cut by a crash does. A row someone else moved first is left as it is.
func TestEmailQueueWorker_AMoveThatCannotBeRecordedFailsNothing(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	queueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	w := NewEmailQueueWorker(queueRepo, mocks.NewMockWorkspaceRepository(ctrl), mocks.NewMockEmailServiceInterface(ctrl),
		mocks.NewMockMessageHistoryRepository(ctrl), DefaultWorkerConfig(), quietLogger(ctrl))
	w.initContexts(context.Background())
	workspace := movedSenderWorkspace()
	row := rowQueuedOnOld("a@example.com")

	// The move fails: the row is not failed, and its claim is released at once rather than left
	// in processing for the stuck-row reclaim to find
	queueRepo.EXPECT().RebindToIntegration(gomock.Any(), "ws-1", row.ID, "old", "new", domain.EmailProviderKindSMTP, 30, "sender-moved").
		Return(false, assert.AnError)
	queueRepo.EXPECT().ReleaseClaim(gomock.Any(), "ws-1", row.ID, "old", gomock.Any()).Return(nil)
	assert.True(t, w.rebindToSenderOwner(workspace, workspace.GetIntegrationByID("old"), row), "dealt with: not refused")

	// The row is no longer the claim of the old integration (another instance moved it): the
	// release is asked for all the same, and the update leaves a row that is not ours alone
	queueRepo.EXPECT().RebindToIntegration(gomock.Any(), "ws-1", row.ID, "old", "new", domain.EmailProviderKindSMTP, 30, "sender-moved").
		Return(false, nil)
	queueRepo.EXPECT().ReleaseClaim(gomock.Any(), "ws-1", row.ID, "old", gomock.Any()).Return(nil)
	assert.True(t, w.rebindToSenderOwner(workspace, workspace.GetIntegrationByID("old"), row), "already moved by someone else: nothing is left in processing")
}

// A row that needs no move is not touched.
func TestEmailQueueWorker_ARowItsIntegrationStillOwnsIsNotMoved(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	queueRepo := mocks.NewMockEmailQueueRepository(ctrl) // no expectation: any call fails the test
	w := NewEmailQueueWorker(queueRepo, mocks.NewMockWorkspaceRepository(ctrl), mocks.NewMockEmailServiceInterface(ctrl),
		mocks.NewMockMessageHistoryRepository(ctrl), DefaultWorkerConfig(), quietLogger(ctrl))
	w.initContexts(context.Background())
	workspace := movedSenderWorkspace()

	own := mailRow("new", "a@example.com")
	own.Payload.FromAddress = "moved@example.com"
	own.Payload.SenderID = "sender-moved"
	assert.False(t, w.rebindToSenderOwner(workspace, workspace.GetIntegrationByID("new"), own))

	noFrom := mailRow("old", "a@example.com")
	assert.False(t, w.rebindToSenderOwner(workspace, workspace.GetIntegrationByID("old"), noFrom), "no From: the provider's own sender")
}

// warnLogger records the Warn lines of the worker that are about a refused sender, and counts them
// by (message prefix).
type refusalLog struct {
	mu    sync.Mutex
	lines []map[string]interface{}
}

func (l *refusalLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.lines)
}

func refusalLogger(ctrl *gomock.Controller, log *refusalLog) *pkgmocks.MockLogger {
	logger := pkgmocks.NewMockLogger(ctrl)
	logger.EXPECT().WithFields(gomock.Any()).DoAndReturn(func(fields map[string]interface{}) *pkgmocks.MockLogger {
		scoped := pkgmocks.NewMockLogger(ctrl)
		scoped.EXPECT().Debug(gomock.Any()).AnyTimes()
		scoped.EXPECT().Info(gomock.Any()).AnyTimes()
		scoped.EXPECT().Error(gomock.Any()).AnyTimes()
		scoped.EXPECT().Warn(gomock.Any()).Do(func(message string) {
			if strings.HasPrefix(message, "Queued emails are refused because their sender") {
				log.mu.Lock()
				defer log.mu.Unlock()
				line := map[string]interface{}{"message": message}
				for k, v := range fields {
					line[k] = v
				}
				log.lines = append(log.lines, line)
			}
		}).AnyTimes()
		return scoped
	}).AnyTimes()
	logger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(logger).AnyTimes()
	logger.EXPECT().Debug(gomock.Any()).AnyTimes()
	logger.EXPECT().Info(gomock.Any()).AnyTimes()
	logger.EXPECT().Warn(gomock.Any()).AnyTimes()
	logger.EXPECT().Error(gomock.Any()).AnyTimes()
	return logger
}

// A sender renamed or deleted while a campaign is queued refuses every remaining row of it, one
// by one and for good. Each row records its failure in message history; the operator is told once
// an hour for each (workspace, integration, sender), by a line that says what to check.
func TestEmailQueueWorker_RefusedSenderIsWarnedAboutOncePerHour(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := &refusalLog{}

	queue := newFakeQueue()
	queueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	queue.wire(queueRepo)
	history := mocks.NewMockMessageHistoryRepository(ctrl)
	var written []*domain.MessageHistory
	var historyMu sync.Mutex
	history.EXPECT().Upsert(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, message *domain.MessageHistory) error {
			historyMu.Lock()
			defer historyMu.Unlock()
			written = append(written, message)
			return nil
		}).AnyTimes()
	w := NewEmailQueueWorker(queueRepo, mocks.NewMockWorkspaceRepository(ctrl), mocks.NewMockEmailServiceInterface(ctrl),
		history, DefaultWorkerConfig(), refusalLogger(ctrl, log))
	w.initContexts(context.Background())
	clock := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	w.now = func() time.Time { return clock }

	workspace := movedSenderWorkspace()
	refuse := func(workspaceID, from string) {
		ws := *workspace
		ws.ID = workspaceID
		row := rowQueuedOnOld(fmt.Sprintf("r%d@example.com", len(queue.rows)))
		row.ID = fmt.Sprintf("old-row-%d", len(queue.rows))
		row.Payload.FromAddress = from
		row.Payload.SenderID = ""
		row.Payload.ResolvedSenderID = ""
		queue.rows = append(queue.rows, row)
		processOne(w, &ws, row)
	}

	// A hundred rows of one sender: one line
	for i := 0; i < 100; i++ {
		refuse("ws-1", "ghost@example.com")
	}
	assert.Equal(t, 1, log.count(), "one line for a hundred refused rows")
	assert.Len(t, written, 100, "and each row's failure is in message history")
	require.NotNil(t, written[0].FailedAt)
	require.NotNil(t, written[0].StatusInfo)
	assert.Contains(t, *written[0].StatusInfo, "ghost@example.com", "the reason names the address")
	assert.Contains(t, *written[0].StatusInfo, "not a sender of integration old", "and the integration")
	assert.Equal(t, "ws-1", log.lines[0]["workspace_id"])
	assert.Equal(t, "old", log.lines[0]["integration_id"])
	assert.Equal(t, "ghost@example.com", log.lines[0]["sender"])

	// The same address in another case is the same sender
	refuse("ws-1", "Ghost@Example.com")
	assert.Equal(t, 1, log.count())

	// Another sender, and another workspace, are other lines
	refuse("ws-1", "other-ghost@example.com")
	assert.Equal(t, 2, log.count())
	refuse("ws-2", "ghost@example.com")
	assert.Equal(t, 3, log.count())

	// Within the hour nothing more; once it has passed the next refusal says it again
	clock = clock.Add(59 * time.Minute)
	refuse("ws-1", "ghost@example.com")
	assert.Equal(t, 3, log.count())
	clock = clock.Add(2 * time.Minute)
	refuse("ws-1", "ghost@example.com")
	assert.Equal(t, 4, log.count(), "an hour on, the refusal is still happening and is said again")
}

// The advice in the refusal warning is for the row it is about: a broadcast can be retried, an
// automation's email has no retry to offer.
func TestEmailQueueWorker_RefusalAdviceMatchesTheSource(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := &refusalLog{}
	queue := newFakeQueue()
	queueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	queue.wire(queueRepo)
	history := mocks.NewMockMessageHistoryRepository(ctrl)
	history.EXPECT().Upsert(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	w := NewEmailQueueWorker(queueRepo, mocks.NewMockWorkspaceRepository(ctrl), mocks.NewMockEmailServiceInterface(ctrl),
		history, DefaultWorkerConfig(), refusalLogger(ctrl, log))
	w.initContexts(context.Background())
	workspace := movedSenderWorkspace()

	for i, source := range []domain.EmailQueueSourceType{domain.EmailQueueSourceBroadcast, domain.EmailQueueSourceAutomation} {
		row := rowQueuedOnOld(fmt.Sprintf("advice%d@example.com", i))
		row.ID = fmt.Sprintf("old-row-advice-%d", i)
		row.SourceType = source
		row.Payload.FromAddress = fmt.Sprintf("ghost%d@example.com", i)
		row.Payload.SenderID = ""
		row.Payload.ResolvedSenderID = ""
		queue.rows = append(queue.rows, row)
		processOne(w, workspace, row)
	}

	require.Equal(t, 2, log.count())
	assert.Contains(t, log.lines[0]["message"], "then retry the broadcast")
	assert.NotContains(t, log.lines[1]["message"], "retry the broadcast", "an automation's email cannot be retried")
	assert.Contains(t, log.lines[1]["message"], "check that integration's senders")
}

// The line that says rows are being moved is said again an hour on: moving the sender out and back
// in later in the life of one worker is not silenced by the first time.
func TestEmailQueueWorker_MovingRowsIsSaidAgainAnHourLater(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	var infos int
	var mu sync.Mutex
	queue := newFakeQueue()
	queueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	queue.wire(queueRepo)
	w := NewEmailQueueWorker(queueRepo, mocks.NewMockWorkspaceRepository(ctrl), mocks.NewMockEmailServiceInterface(ctrl),
		mocks.NewMockMessageHistoryRepository(ctrl), DefaultWorkerConfig(), countingLogger(ctrl, &infos, &mu))
	w.initContexts(context.Background())
	clock := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	w.now = func() time.Time { return clock }
	workspace := movedSenderWorkspace()
	move := func(email string) {
		row := rowQueuedOnOld(email)
		queue.rows = append(queue.rows, row)
		queue.mu.Lock()
		row.Status = domain.EmailQueueStatusProcessing
		queue.mu.Unlock()
		require.True(t, w.rebindToSenderOwner(workspace, workspace.GetIntegrationByID("old"), row))
	}
	count := func() int { mu.Lock(); defer mu.Unlock(); return infos }

	move("a@example.com")
	move("b@example.com")
	assert.Equal(t, 1, count())
	clock = clock.Add(59 * time.Minute)
	move("c@example.com")
	assert.Equal(t, 1, count())
	clock = clock.Add(2 * time.Minute)
	move("d@example.com")
	assert.Equal(t, 2, count(), "an hour on, the move is said again")
}

// Another instance fetched the same row, waited for its turn, and meanwhile the first moved it to
// the integration that owns its From. The claim names the integration the row was fetched for, so
// the stale instance neither claims it (an attempt counted for a send that is not its to make) nor
// sends it through the integration that no longer owns the sender.
func TestEmailQueueWorker_ARowMovedWhileItWaitedIsNotClaimedByTheOldLane(t *testing.T) {
	workspace := movedSenderWorkspace()
	moved := rowQueuedOnOld("a@example.com")
	stale := *moved // what the slower instance fetched: still queued on "old"
	l := newThrottleLane(t, batchOf(10), 0, moved)
	// the faster instance claimed it and moved it
	require.NoError(t, l.w.queueRepo.MarkAsProcessing(context.Background(), "ws-1", moved.ID, "old"))
	moved = l.queue.rows[0]
	changed, err := l.w.queueRepo.RebindToIntegration(context.Background(), "ws-1", moved.ID, "old", "new", domain.EmailProviderKindSMTP, 30, "sender-moved")
	require.NoError(t, err)
	require.True(t, changed)

	opened := processOne(l.w, workspace, &stale)

	assert.Nil(t, opened)
	assert.Empty(t, l.sent(), "not sent through the old integration")
	assert.Equal(t, 1, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.claims }, moved.ID), "only the faster instance's claim: no second one")
	assert.Zero(t, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.given }, moved.ID))
	assert.Equal(t, domain.EmailQueueStatusPending, l.queue.rows[0].Status, "left for the lane that owns it")
	assert.Equal(t, "new", l.queue.rows[0].IntegrationID)
	assert.Zero(t, l.queue.rows[0].Attempts)
}

// A row whose integration was deleted after its sender moved is not failed with "integration not
// found": the orphan pass hands it to the integration that owns the From, which sends it. A row no
// integration owns still ends in a terminal state.
func TestEmailQueueWorker_OrphanRowsFindTheOwnerOfTheirSender(t *testing.T) {
	// "old" is gone: only the integration the sender moved to is left
	workspace := movedSenderWorkspace()
	workspace.Integrations = workspace.Integrations[1:]
	require.Equal(t, "new", workspace.Integrations[0].ID)

	t.Run("a row of a deleted integration moves to the owner of its From and is sent", func(t *testing.T) {
		row := rowQueuedOnOld("orphan@example.com")
		rowID := row.ID
		l := newThrottleLane(t, batchOf(10), 0, row)

		l.w.failOrphan(workspace, l.queue.rows[0])

		assert.Equal(t, 1, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.rebound }, rowID))
		assert.Zero(t, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.failed }, rowID), "not failed")
		assert.Equal(t, "new", l.queue.rows[0].IntegrationID)
		assert.Zero(t, l.queue.rows[0].Attempts, "the claim's attempt is given back")

		l.w.processLane(workspace, workspace.GetIntegrationByID("new"), nil, nil, nil)
		assert.Equal(t, []string{"orphan@example.com"}, l.sent())
	})

	t.Run("a row nobody owns is failed as before", func(t *testing.T) {
		row := rowQueuedOnOld("nobody@example.com")
		row.Payload.FromAddress = "ghost@example.com"
		row.Payload.SenderID = ""
		row.Payload.ResolvedSenderID = ""
		rowID := row.ID
		l := newThrottleLane(t, batchOf(10), 0, row)

		l.w.failOrphan(workspace, l.queue.rows[0])

		assert.Zero(t, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.rebound }, rowID))
		assert.Equal(t, 1, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.failed }, rowID))
	})
}

// An integration split off through the console mints new sender ids: a row queued with the id the
// sender had before names a sender the owner does not have. Its address finds the owner, and the
// row takes the owner's sender, which the worker then accepts.
func TestEmailQueueWorker_ARowWhoseSenderIdChangedWithTheSplitIsStillSent(t *testing.T) {
	workspace := movedSenderWorkspace()
	row := rowQueuedOnOld("a@example.com")
	row.Payload.SenderID = "sender-before-the-split"
	row.Payload.ResolvedSenderID = "sender-before-the-split"
	l := newThrottleLane(t, batchOf(10), 0, row)

	l.w.processLane(workspace, workspace.GetIntegrationByID("old"), nil, nil, nil)

	require.Len(t, l.queue.rows, 1)
	assert.Equal(t, "new", l.queue.rows[0].IntegrationID)
	assert.Equal(t, "sender-moved", l.queue.rows[0].Payload.SenderID, "the sender the row names is one the owner has")
	assert.Equal(t, "sender-moved", l.queue.rows[0].Payload.ResolvedSenderID)

	l.w.processLane(workspace, workspace.GetIntegrationByID("new"), nil, nil, nil)

	assert.Equal(t, []string{"a@example.com"}, l.sent(), "sent, not refused for a sender the integration does not have")
	assert.Zero(t, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.given }, "old-row-a@example.com"))
}
