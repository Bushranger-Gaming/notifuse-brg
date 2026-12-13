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

const optOutList = "newsletter"

func contactListRepoFor(t *testing.T, lt *laneTest) *mocks.MockContactListRepository {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	repo := mocks.NewMockContactListRepository(ctrl)
	lt.w.SetContactListRepo(repo)
	return repo
}

// optOutRow is one queued row for the list, from the source given.
func optOutRow(source domain.EmailQueueSourceType, mutate func(*domain.EmailQueueEntry)) []*domain.EmailQueueEntry {
	rows := queuedRows("ses-1", 1)
	rows[0].SourceType = source
	rows[0].Payload.ListID = optOutList
	if mutate != nil {
		mutate(rows[0])
	}
	return rows
}

func listRow(status domain.ContactListStatus, removed bool) *domain.ContactList {
	cl := &domain.ContactList{Email: suppressedRecipient, ListID: optOutList, Status: status}
	if removed {
		now := time.Now()
		cl.DeletedAt = &now
	}
	return cl
}

func runOptOutRound(t *testing.T, lt *laneTest) {
	t.Helper()
	within(t, 5*time.Second, func() {
		lt.w.processWorkspace(queueWorkspace(nil))
	})
}

// Someone who unsubscribed or complained while the email waited is not mailed: the worker reads
// the person's row on the list right before the provider send and settles the row as skipped.
func TestEmailQueueWorker_OptedOutPersonIsNotSent(t *testing.T) {
	cases := []struct {
		name    string
		row     *domain.ContactList
		message string
	}{
		{"unsubscribed", listRow(domain.ContactListStatusUnsubscribed, false), "skipped: the person unsubscribed after this email was queued"},
		{"complained", listRow(domain.ContactListStatusComplained, false), "skipped: the person complained after this email was queued"},
		{"removed from the list but unsubscribed", listRow(domain.ContactListStatusUnsubscribed, true), "skipped: the person unsubscribed after this email was queued"},
	}
	for _, source := range []domain.EmailQueueSourceType{domain.EmailQueueSourceAutomation, domain.EmailQueueSourceBroadcast} {
		for _, tc := range cases {
			t.Run(string(source)+" "+tc.name, func(t *testing.T) {
				lt := newLaneTest(t, DefaultWorkerConfig(), optOutRow(source, func(e *domain.EmailQueueEntry) {
					e.Payload.EmailOptions.ListUnsubscribeURL = "https://example.com/unsub"
				})...)
				suppressionRepoFor(t, lt).EXPECT().Get(gomock.Any(), "ws-1", suppressedRecipient).Return(nil, domain.ErrEmailSuppressionNotFound)
				lists := contactListRepoFor(t, lt)
				lists.EXPECT().GetContactListIncludingRemoved(gomock.Any(), "ws-1", suppressedRecipient, optOutList).Return(tc.row, nil).Times(1)
				// No SendEmail expectation: a provider call fails the test.

				runOptOutRound(t, lt)

				assertSkippedAtSendTime(t, lt, tc.message)
			})
		}
	}
}

// An active or pending person, a person with no row, and a bounced one are all sent: a bounce is
// for email_suppressions to decide, and a flow's one retry after a sender-side rejection goes
// out to a contact still marked bounced on purpose.
func TestEmailQueueWorker_NotOptedOutPersonIsSent(t *testing.T) {
	cases := []struct {
		name string
		row  *domain.ContactList
		err  error
	}{
		{"active", listRow(domain.ContactListStatusActive, false), nil},
		{"pending", listRow(domain.ContactListStatusPending, false), nil},
		{"no row", nil, &domain.ErrContactListNotFound{Message: "not found"}},
		{"bounced", listRow(domain.ContactListStatusBounced, false), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lt := newLaneTest(t, DefaultWorkerConfig(), optOutRow(domain.EmailQueueSourceAutomation, nil)...)
			lists := contactListRepoFor(t, lt)
			lists.EXPECT().GetContactListIncludingRemoved(gomock.Any(), "ws-1", suppressedRecipient, optOutList).Return(tc.row, tc.err).Times(1)
			lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)

			runOptOutRound(t, lt)

			assert.Equal(t, 1, lt.queue.sentCount("ses-1"))
			messages := lt.historyMessages()
			require.Len(t, messages, 1)
			assert.Nil(t, messages[0].StatusInfo, "a sent email records no failure")
		})
	}
}

// An email with no list is not looked up at all: gomock fails the test on an unexpected read.
func TestEmailQueueWorker_NoListMeansNoOptOutRead(t *testing.T) {
	lt := newLaneTest(t, DefaultWorkerConfig(), optOutRow(domain.EmailQueueSourceAutomation, func(e *domain.EmailQueueEntry) {
		e.Payload.ListID = ""
	})...)
	contactListRepoFor(t, lt) // no expectation
	lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)

	runOptOutRound(t, lt)

	assert.Equal(t, 1, lt.queue.sentCount("ses-1"))
}

// A row that goes to unsubscribed people on purpose is not looked up at all.
func TestEmailQueueWorker_IgnoresOptOutIsSentWithoutARead(t *testing.T) {
	for _, source := range []domain.EmailQueueSourceType{domain.EmailQueueSourceAutomation, domain.EmailQueueSourceBroadcast} {
		t.Run(string(source), func(t *testing.T) {
			lt := newLaneTest(t, DefaultWorkerConfig(), optOutRow(source, func(e *domain.EmailQueueEntry) {
				e.Payload.IgnoresOptOut = true
				e.Payload.EmailOptions.ListUnsubscribeURL = "https://example.com/unsub"
			})...)
			contactListRepoFor(t, lt) // no expectation: a read fails the test
			lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)

			runOptOutRound(t, lt)

			assert.Equal(t, 1, lt.queue.sentCount("ses-1"))
		})
	}
}

// A broadcast row queued before IgnoresOptOut existed has no field. It is checked when it carries
// a List-Unsubscribe URL (a marketing send) and left alone when it carries none (a notice).
func TestEmailQueueWorker_OldBroadcastRowIsCheckedOnlyWithTheHeader(t *testing.T) {
	t.Run("with the header it is checked", func(t *testing.T) {
		lt := newLaneTest(t, DefaultWorkerConfig(), optOutRow(domain.EmailQueueSourceBroadcast, func(e *domain.EmailQueueEntry) {
			e.Payload.EmailOptions.ListUnsubscribeURL = "https://example.com/unsub"
		})...)
		lists := contactListRepoFor(t, lt)
		lists.EXPECT().GetContactListIncludingRemoved(gomock.Any(), "ws-1", suppressedRecipient, optOutList).
			Return(listRow(domain.ContactListStatusUnsubscribed, false), nil).Times(1)

		runOptOutRound(t, lt)

		assertSkippedAtSendTime(t, lt, "skipped: the person unsubscribed")
	})

	t.Run("without the header it is not", func(t *testing.T) {
		lt := newLaneTest(t, DefaultWorkerConfig(), optOutRow(domain.EmailQueueSourceBroadcast, nil)...)
		contactListRepoFor(t, lt) // no expectation: a read fails the test
		lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)

		runOptOutRound(t, lt)

		assert.Equal(t, 1, lt.queue.sentCount("ses-1"))
	})
}

// A flow's row with no IgnoresOptOut (queued before it existed) is checked, header or not.
func TestEmailQueueWorker_OldFlowRowIsChecked(t *testing.T) {
	lt := newLaneTest(t, DefaultWorkerConfig(), optOutRow(domain.EmailQueueSourceAutomation, nil)...)
	lists := contactListRepoFor(t, lt)
	lists.EXPECT().GetContactListIncludingRemoved(gomock.Any(), "ws-1", suppressedRecipient, optOutList).
		Return(listRow(domain.ContactListStatusUnsubscribed, false), nil).Times(1)

	runOptOutRound(t, lt)

	assertSkippedAtSendTime(t, lt, "skipped: the person unsubscribed")
}

// A read that fails is not waved through: the email waits, the attempt is given back, nothing is
// sent. When it is due again and the read works, it goes.
func TestEmailQueueWorker_OptOutReadErrorWaitsThenSends(t *testing.T) {
	t.Setenv("EMAIL_QUEUE_RETRY_BASE", "90s")
	lt := newLaneTest(t, DefaultWorkerConfig(), optOutRow(domain.EmailQueueSourceAutomation, nil)...)
	lists := contactListRepoFor(t, lt)
	first := lists.EXPECT().GetContactListIncludingRemoved(gomock.Any(), "ws-1", suppressedRecipient, optOutList).
		Return(nil, errors.New("database is restarting")).Times(1)

	before := time.Now()
	runOptOutRound(t, lt)

	assert.Equal(t, 0, lt.queue.sentCount("ses-1"), "fail closed: nothing was sent")
	assert.Equal(t, 1, lt.queue.claimReleasedCount("ses-1"), "the claim is given back for a later round")
	assert.Equal(t, 1, lt.queue.pending())
	assert.Equal(t, 0, lt.queue.failedCount("ses-1"))
	assert.Empty(t, lt.historyMessages(), "a temporary failure records no outcome")
	row := lt.queue.rowCopy("ses-1-row-000")
	require.NotNil(t, row.NextRetryAt, "a release with no retry time is read again by the next round")
	assert.False(t, row.NextRetryAt.Before(before.Add(90*time.Second)), "the delay is the queue's retry base: %s", row.NextRetryAt)
	assert.Equal(t, 0, row.Attempts, "the attempt the claim counted is given back")

	// Due again, and the database is back.
	lt.queue.mu.Lock()
	lt.queue.find("ses-1-row-000").NextRetryAt = nil
	lt.queue.mu.Unlock()
	lists.EXPECT().GetContactListIncludingRemoved(gomock.Any(), "ws-1", suppressedRecipient, optOutList).
		Return(listRow(domain.ContactListStatusActive, false), nil).Times(1).After(first)
	lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)

	runOptOutRound(t, lt)

	assert.Equal(t, 1, lt.queue.sentCount("ses-1"))
}

// A worker with no contact list repository (a harness that never wired one) sends as before.
func TestEmailQueueWorker_WithoutAContactListRepoSendsAsBefore(t *testing.T) {
	lt := newLaneTest(t, DefaultWorkerConfig(), optOutRow(domain.EmailQueueSourceAutomation, nil)...)
	lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)

	runOptOutRound(t, lt)

	assert.Equal(t, 1, lt.queue.sentCount("ses-1"))
}

// The logs of a skip and of a failed read carry no address.
func TestEmailQueueWorker_OptOutLogsCarryNoAddress(t *testing.T) {
	t.Run("skipped", func(t *testing.T) {
		lt := newLaneTest(t, DefaultWorkerConfig(), optOutRow(domain.EmailQueueSourceAutomation, nil)...)
		logs := &capturingLogger{records: &logRecords{}}
		lt.w.logger = logs
		lists := contactListRepoFor(t, lt)
		lists.EXPECT().GetContactListIncludingRemoved(gomock.Any(), "ws-1", suppressedRecipient, optOutList).
			Return(listRow(domain.ContactListStatusUnsubscribed, false), nil)

		runOptOutRound(t, lt)

		require.Len(t, logs.records.matching("Not sending a queued email"), 1)
		logs.records.assertNoAddress(t, suppressedRecipient)
	})
	t.Run("read failed", func(t *testing.T) {
		lt := newLaneTest(t, DefaultWorkerConfig(), optOutRow(domain.EmailQueueSourceAutomation, nil)...)
		logs := &capturingLogger{records: &logRecords{}}
		lt.w.logger = logs
		lists := contactListRepoFor(t, lt)
		lists.EXPECT().GetContactListIncludingRemoved(gomock.Any(), "ws-1", suppressedRecipient, optOutList).
			Return(nil, errors.New("database is restarting"))

		runOptOutRound(t, lt)

		require.Len(t, logs.records.matching("Reading the contact's list status failed"), 1)
		logs.records.assertNoAddress(t, suppressedRecipient)
	})
}
