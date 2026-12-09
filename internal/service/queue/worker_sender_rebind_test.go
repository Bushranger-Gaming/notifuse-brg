package queue

import (
	"context"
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
		l.w.processLane(workspace, workspace.GetIntegrationByID("old"))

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
		l.w.processLane(workspace, workspace.GetIntegrationByID("new"))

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

		l.w.processLane(workspace, workspace.GetIntegrationByID("old"))
		l.w.processLane(workspace, workspace.GetIntegrationByID("new"))

		assert.Equal(t, 1, l.queue.perRow(func(q *fakeQueue) map[string]int { return q.rebound }, rowID))
		assert.Equal(t, []string{"a@example.com"}, l.sent())
	})

	t.Run("an automation row moves too", func(t *testing.T) {
		workspace := movedSenderWorkspace()
		row := rowQueuedOnOld("a@example.com")
		row.SourceType = domain.EmailQueueSourceAutomation
		l := newThrottleLane(t, batchOf(10), 0, row)

		l.w.processLane(workspace, workspace.GetIntegrationByID("old"))
		l.w.processLane(workspace, workspace.GetIntegrationByID("new"))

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

		l.w.processLane(workspace, workspace.GetIntegrationByID("old"))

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

			l.w.processLane(workspace, workspace.GetIntegrationByID("old"))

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

	queueRepo.EXPECT().RebindToIntegration(gomock.Any(), "ws-1", row.ID, "old", "new", domain.EmailProviderKindSMTP, 30).
		Return(false, assert.AnError)
	assert.True(t, w.rebindToSenderOwner(workspace, workspace.GetIntegrationByID("old"), row), "dealt with: not refused")

	queueRepo.EXPECT().RebindToIntegration(gomock.Any(), "ws-1", row.ID, "old", "new", domain.EmailProviderKindSMTP, 30).
		Return(false, nil)
	assert.True(t, w.rebindToSenderOwner(workspace, workspace.GetIntegrationByID("old"), row), "already moved by someone else: left alone")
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
