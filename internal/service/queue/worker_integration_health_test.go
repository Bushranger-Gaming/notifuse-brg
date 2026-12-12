package queue

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service/integrationhealth"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What the worker reports to the integration health recorder: the outcome of every send that
// reached the provider, and nothing for a row that did not get there.

// healthOf is what the route would say of the integration "ses-1" of "ws-1".
func healthOf(r *integrationhealth.Recorder, id string) domain.IntegrationHealth {
	return r.Health("ws-1", []string{id})[id]
}

func withRecorder(lt *laneTest) *integrationhealth.Recorder {
	r := integrationhealth.New()
	lt.w.SetIntegrationHealth(r)
	return r
}

func TestEmailQueueWorker_ReportsOutcomesToIntegrationHealth(t *testing.T) {
	t.Run("an accepted send is the last send, with 0 errors", func(t *testing.T) {
		lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 2)...)
		r := withRecorder(lt)
		lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil).Times(2)

		within(t, 5*time.Second, func() { lt.w.processWorkspace(queueWorkspace(nil)) })

		h := healthOf(r, "ses-1")
		require.NotNil(t, h.LastSentAt)
		require.NotNil(t, h.ErrorsLastHour)
		assert.Equal(t, 0, *h.ErrorsLastHour)
		assert.Nil(t, h.LastError)
	})

	t.Run("a refused address is counted apart, by the class the classifier gave it, and is no error of the provider", func(t *testing.T) {
		lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
		r := withRecorder(lt)
		sendErr := errors.New("MessageRejected: Email address is not verified: ses-1-row-000@example.com")
		lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(sendErr)

		within(t, 5*time.Second, func() { lt.w.processWorkspace(queueWorkspace(nil)) })

		h := healthOf(r, "ses-1")
		require.NotNil(t, h.ErrorsLastHour)
		assert.Equal(t, 0, *h.ErrorsLastHour, "a bad address is counted apart")
		assert.Equal(t, 1, *h.RecipientErrorsLastHour)
		assert.Nil(t, h.LastSentAt, "nothing was accepted")
		assert.Nil(t, h.LastErrorClass)
		assert.Nil(t, h.LastError)
		assert.Equal(t, "recipient", string(lt.w.errorClassifier.Classify(sendErr, domain.EmailProviderKindSES).Type))
		assert.Nil(t, h.LastErrorAt)
	})

	t.Run("a provider refusal reads as the provider's", func(t *testing.T) {
		lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
		r := withRecorder(lt)
		lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(errors.New("AccessDeniedException: status code: 403"))

		within(t, 5*time.Second, func() { lt.w.processWorkspace(queueWorkspace(nil)) })

		assert.Equal(t, "provider", *healthOf(r, "ses-1").LastErrorClass)
	})

	t.Run("a refusal for the sending pace proves the provider was reached, and is no error", func(t *testing.T) {
		lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
		r := withRecorder(lt)
		lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(errors.New("ThrottlingException: Rate exceeded"))

		within(t, 5*time.Second, func() { lt.w.processWorkspace(queueWorkspace(nil)) })

		h := healthOf(r, "ses-1")
		require.NotNil(t, h.ErrorsLastHour, "the provider answered")
		assert.Equal(t, 0, *h.ErrorsLastHour, "the queue slows down and sends it later by itself")
		assert.Nil(t, h.LastError)
		assert.Nil(t, h.LastSentAt)
		assert.Equal(t, 0, lt.queue.failedCount("ses-1"), "the row itself was only given back, as before")
	})

	t.Run("a pace the provider still refuses at its floor is an error: slowing down no longer helps", func(t *testing.T) {
		lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
		r := withRecorder(lt)
		lt.w.rateLimiter.floorDwell = 0 // every refusal at the floor is past the dwell
		lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(errors.New("ThrottlingException: Rate exceeded"))

		workspace := queueWorkspace(nil)
		for i := range workspace.Integrations {
			workspace.Integrations[i].EmailProvider.RateLimitPerMinute = 1 // its own floor
		}
		within(t, 5*time.Second, func() { lt.w.processWorkspace(workspace) })

		h := healthOf(r, "ses-1")
		require.NotNil(t, h.ErrorsLastHour)
		assert.Equal(t, 1, *h.ErrorsLastHour)
		assert.Equal(t, "provider", *h.LastErrorClass)
	})

	t.Run("the recorder is optional", func(t *testing.T) {
		lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
		lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)
		within(t, 5*time.Second, func() { lt.w.processWorkspace(queueWorkspace(nil)) })
		assert.Equal(t, 1, lt.queue.sentCount("ses-1"))
	})
}

func TestEmailQueueWorker_NotAReportToIntegrationHealth(t *testing.T) {
	assertNothing := func(t *testing.T, r *integrationhealth.Recorder, id string) {
		t.Helper()
		h := healthOf(r, id)
		assert.Equal(t, domain.IntegrationHealth{}, h, "nothing reached the provider: all null, not an error and not an OK")
	}

	t.Run("a held sender domain is no error", func(t *testing.T) {
		row := capsRow("a1@example.net", "held.example.com")
		l := stateLane(t, batchOf(10), []domain.SenderDomain{heldRecord("held.example.com", "Bird refusing logins")}, row)
		r := withRecorder(l.laneTest)

		l.round(t, capsWorkspace("held.example.com"))
		// And the late hold, which releases a row this round had already claimed.
		workspace := capsWorkspace("held.example.com")
		integration := workspace.GetIntegrationsByType(domain.IntegrationTypeEmail)[0]
		l.w.processReservedEntry(workspace, integration, row,
			map[string]domain.SenderDomain{"held.example.com": heldRecord("held.example.com", "Bird refusing logins")},
			nil, nil, 0, DestinationSlot{})

		assert.Empty(t, l.sent())
		assertNothing(t, r, "intg-1")
	})

	t.Run("a switched-off integration is no error", func(t *testing.T) {
		l := newThrottleLane(t, batchOf(10), 0, mailRows("intg-2", "off-1@example.net")...)
		r := withRecorder(l.laneTest)

		l.round(t, switchWorkspace(false))

		assert.Empty(t, l.sent())
		assertNothing(t, r, "intg-2")
	})

	t.Run("a suppressed address is no error", func(t *testing.T) {
		lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
		r := withRecorder(lt)
		suppressions := suppressionRepoFor(t, lt)
		suppressions.EXPECT().Get(gomock.Any(), "ws-1", suppressedRecipient).
			Return(&domain.EmailSuppression{Email: suppressedRecipient, Cause: domain.EmailSuppressionCauseBounced}, nil)

		within(t, 5*time.Second, func() { lt.w.processWorkspace(queueWorkspace(nil)) })

		assertNothing(t, r, "ses-1")
	})

	t.Run("an open circuit leaves the rows queued and reports nothing for them", func(t *testing.T) {
		lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
		openCircuit(t, lt.w, "ses-1")
		r := withRecorder(lt)

		within(t, 5*time.Second, func() { lt.w.processWorkspace(queueWorkspace(nil)) })

		assertNothing(t, r, "ses-1")
	})

	t.Run("a send cut short by the shutdown is not a refusal", func(t *testing.T) {
		lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
		r := withRecorder(lt)
		lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).
			DoAndReturn(func(ctx context.Context, _ domain.SendEmailProviderRequest, _ bool) error {
				lt.w.abortSends()
				return context.Canceled
			})

		within(t, 5*time.Second, func() { lt.w.processWorkspace(queueWorkspace(nil)) })

		assertNothing(t, r, "ses-1")
	})
}

func TestEmailQueueWorker_WaitingInTheThrottleIsNoErrorAndTheSendAfterItIsAnOK(t *testing.T) {
	l := newThrottleLane(t, batchOf(10), 0, mailRows("intg-1", "a@example.net", "b@example.net")...)
	r := withRecorder(l.laneTest)

	l.round(t, switchWorkspace(true))

	require.Len(t, l.sent(), 2)
	h := r.Health("ws-1", []string{"intg-1"})["intg-1"]
	require.NotNil(t, h.ErrorsLastHour)
	assert.Equal(t, 0, *h.ErrorsLastHour)
	assert.NotNil(t, h.LastSentAt)
}
