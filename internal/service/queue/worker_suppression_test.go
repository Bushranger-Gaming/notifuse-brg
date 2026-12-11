package queue

import (
	"errors"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const suppressedRecipient = "ses-1-row-000@example.com"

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
				lt.w.processWorkspace(eligibilityWorkspace(nil))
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
		lt.w.processWorkspace(eligibilityWorkspace(nil))
	})

	assert.Equal(t, 1, lt.queue.sentCount("ses-1"))
	messages := lt.historyMessages()
	require.Len(t, messages, 1)
	assert.Nil(t, messages[0].StatusInfo, "a sent email records no failure")
}

// A suppression that cannot be read is not waved through: the row is released with its attempt
// returned and retried later, like a contact that cannot be read for the eligibility check.
func TestEmailQueueWorker_SuppressionReadErrorIsRetried(t *testing.T) {
	lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
	suppressions := suppressionRepoFor(t, lt)
	suppressions.EXPECT().Get(gomock.Any(), "ws-1", suppressedRecipient).Return(nil, errors.New("database is restarting"))

	within(t, 5*time.Second, func() {
		lt.w.processWorkspace(eligibilityWorkspace(nil))
	})

	assert.Equal(t, 0, lt.queue.sentCount("ses-1"), "fail closed: nothing was sent")
	assert.Equal(t, 1, lt.queue.claimReleasedCount("ses-1"), "the claim is given back for a later round")
	assert.Equal(t, 1, lt.queue.pending())
	assert.Equal(t, 0, lt.queue.failedCount("ses-1"))
	assert.Empty(t, lt.historyMessages(), "a temporary failure records no outcome")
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
		lt.w.processWorkspace(eligibilityWorkspace(nil))
	})

	assertSkippedAtSendTime(t, lt, "skipped: address suppressed (bounced)")
}

// A worker with no suppression repository (a harness that never wired one) sends as before.
func TestEmailQueueWorker_WithoutASuppressionRepoSendsAsBefore(t *testing.T) {
	lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
	lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)

	within(t, 5*time.Second, func() {
		lt.w.processWorkspace(eligibilityWorkspace(nil))
	})

	assert.Equal(t, 1, lt.queue.sentCount("ses-1"))
}
