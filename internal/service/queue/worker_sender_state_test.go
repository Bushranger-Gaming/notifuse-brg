package queue

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The state of a sender domain, through the lane that sends the mail: a held domain's
// rows are not fetched, not claimed, not sent — they wait in the queue, due, until the
// domain is released — and a hold that lands after the round's snapshot still stops the
// row it caught, releasing it with the queue's retry delay and its attempt returned.

// heldRecord is a sender domain record held by a person, with the reason they gave.
func heldRecord(name, reason string) domain.SenderDomain {
	return domain.SenderDomain{
		Domain: name, DailyCap: 480,
		State: domain.SenderDomainStateHeldManual, StateReason: &reason,
		StateBy: "user-7",
	}
}

// stateLane is a lane whose worker reads the given sender domain records: the state of
// each domain, and no cap the throttle is asked to hold anyone to.
func stateLane(t *testing.T, cfg *EmailQueueWorkerConfig, records []domain.SenderDomain, rows ...*domain.EmailQueueEntry) *throttleLane {
	t.Helper()
	l := newThrottleLane(t, cfg, 0, rows...)
	ctrl := gomock.NewController(t)
	repo := mocks.NewMockSenderDomainRepository(ctrl)
	repo.EXPECT().ListForSending(gomock.Any(), "ws-1", gomock.Any()).Return(records, nil).AnyTimes()
	repo.EXPECT().DailyCaps(gomock.Any(), "ws-1").Return(nil, nil).AnyTimes()
	l.w.SetSenderDomainRepo(repo)
	return l
}

func TestEmailQueueWorker_SenderDomainHeld(t *testing.T) {
	t.Run("the rows of a held domain wait in the queue, the other domains' rows go", func(t *testing.T) {
		rows := []*domain.EmailQueueEntry{
			capsRow("a1@example.net", "held.example.com"),
			capsRow("a2@example.net", "held.example.com"),
			capsRow("b1@example.net", "live.example.com"),
			capsRow("b2@example.net", "live.example.com"),
		}
		l := stateLane(t, batchOf(10), []domain.SenderDomain{heldRecord("held.example.com", "Bird refusing logins, 11 Dec")}, rows...)

		l.round(t, capsWorkspace("held.example.com", "live.example.com"))

		sent := l.sent()
		assert.ElementsMatch(t, []string{"b1@example.net", "b2@example.net"}, sent, "only the live domain's mail went")
		for _, row := range l.queue.rows {
			if domain.SenderDomainOfEmail(row.Payload.FromAddress) != "held.example.com" {
				continue
			}
			assert.Equal(t, domain.EmailQueueStatusPending, row.Status, "held back, waiting in the queue as it is")
			assert.Equal(t, 0, row.Attempts, "never claimed, so no attempt of it spent")
			assert.Nil(t, row.NextRetryAt, "due, as it always was")
		}

		// The lane left the held domain out of its fetch the way it leaves a spent one
		// out, so the held rows cannot fill a batch ahead of the live domain's.
		excluded := l.queue.excludedSenderFetches["intg-1"]
		require.NotEmpty(t, excluded, "the first fetch of the round left the held domain out")
		assert.Contains(t, excluded[0], "held.example.com")
	})

	t.Run("a hold that lands after the round's snapshot releases the row it caught, with the queue's retry delay and its attempt returned", func(t *testing.T) {
		row := capsRow("a1@example.net", "late-hold.example.com")
		l := stateLane(t, batchOf(10), []domain.SenderDomain{heldRecord("late-hold.example.com", "Bird refusing logins")}, row)
		workspace := capsWorkspace("late-hold.example.com")
		// The round's snapshot was read before the hold landed, so the row was fetched
		// and claimed; the pre-send check asks the state one last time and finds the
		// hold. Reserve nothing: the check runs before the throttle's handoff.
		integration := workspace.GetIntegrationsByType(domain.IntegrationTypeEmail)[0]

		opened := l.w.processReservedEntry(workspace, integration, row,
			map[string]domain.SenderDomain{"late-hold.example.com": heldRecord("late-hold.example.com", "Bird refusing logins")},
			nil, nil, 0, DestinationSlot{})

		assert.Nil(t, opened, "no provider error: the row is not sent, not failed")
		assert.Empty(t, l.sent(), "the email did not reach the provider")
		assert.Equal(t, domain.EmailQueueStatusPending, row.Status, "back in the queue, for a round that can send it")
		assert.Equal(t, 0, row.Attempts, "the claim's attempt was returned with the claim")
		require.NotNil(t, row.NextRetryAt, "due again at the queue's retry delay, not at once")
		assert.True(t, row.NextRetryAt.After(time.Now()), "the retry delay backs the row off")
	})

	t.Run("a row whose domain has no record, or no From, sends as it always did", func(t *testing.T) {
		// A domain with no record is not held: no row names its state, and the check
		// knows the difference between unknown and held.
		rows := []*domain.EmailQueueEntry{capsRow("a1@example.net", "unrecorded.example.com")}
		l := stateLane(t, batchOf(10), nil, rows...)
		l.round(t, capsWorkspace("unrecorded.example.com"))
		assert.Equal(t, []string{"a1@example.net"}, l.sent())
	})
}

// The day's sends the eligibility question is asked with are read from the throttle's own
// bucket: the places that reached the provider, never the places only taken.
func TestDomainSentToday(t *testing.T) {
	th := NewDestinationThrottle()
	now := time.Now()
	th.now = func() time.Time { return now }

	t.Run("counts the sends that reached the provider, in the day", func(t *testing.T) {
		th.SeedDomain("ws-1", "mail.example.com", []time.Time{now.Add(-time.Hour), now.Add(-2 * time.Hour)})
		policy := &destinationPolicy{domains: map[string]bucketSpec{
			"mail.example.com": {limit: 10, window: domain.SenderDomainCapWindow},
		}}
		slot, ok := th.Reserve("intg-1", "ws-1", policy, domain.DestinationGroupOther, "mail.example.com", now.Add(time.Minute))
		require.True(t, ok)

		// The reservation is a plan, not a send: it counts for nothing.
		assert.Equal(t, 2, th.DomainSentToday("ws-1", "mail.example.com"))

		require.True(t, th.Handoff(context.Background(), slot))
		assert.Equal(t, 3, th.DomainSentToday("ws-1", "mail.example.com"))
	})

	t.Run("a send as old as the day is not in it", func(t *testing.T) {
		th2 := NewDestinationThrottle()
		th2.now = func() time.Time { return now }
		th2.SeedDomain("ws-1", "mail.example.com", []time.Time{
			now.Add(-domain.SenderDomainCapWindow + time.Minute),
			now.Add(-domain.SenderDomainCapWindow - time.Hour),
		})
		assert.Equal(t, 1, th2.DomainSentToday("ws-1", "mail.example.com"))
	})

	t.Run("a domain with no bucket has sent nothing", func(t *testing.T) {
		assert.Equal(t, 0, th.DomainSentToday("ws-1", "never-heard-of.example.com"))
	})
}

// The records of the sender domains are keyed by the domain as a sender's From is read: a record
// written with padding or capitals still holds its domain's rows.
func TestEmailQueueWorker_SenderDomainRecordKeysAreNormalised(t *testing.T) {
	rows := []*domain.EmailQueueEntry{
		capsRow("a1@example.net", "held.example.com"),
		capsRow("b1@example.net", "live.example.com"),
	}
	l := stateLane(t, batchOf(10), []domain.SenderDomain{heldRecord("  Held.Example.COM ", "Bird refusing logins, 11 Dec")}, rows...)

	l.round(t, capsWorkspace("held.example.com", "live.example.com"))

	assert.Equal(t, []string{"b1@example.net"}, l.sent(), "the held domain's row waited although its record's key was written in capitals")
}

// A read of the records that fails does not lift the holds: the last good read of the workspace
// stands in for it while it is younger than ten minutes; with none that young the round sends as it
// did before the state existed.
func TestEmailQueueWorker_SenderDomainRecordsReadFails(t *testing.T) {
	l := newThrottleLane(t, batchOf(10), 0, capsRow("a1@example.net", "held.example.com"))
	ctrl := gomock.NewController(t)
	repo := mocks.NewMockSenderDomainRepository(ctrl)
	failing := false
	repo.EXPECT().ListForSending(gomock.Any(), "ws-1", gomock.Any()).DoAndReturn(func(context.Context, string, time.Time) ([]domain.SenderDomain, error) {
		if failing {
			return nil, errors.New("connection lost")
		}
		return []domain.SenderDomain{heldRecord("held.example.com", "Bird refusing logins, 11 Dec")}, nil
	}).AnyTimes()
	repo.EXPECT().DailyCaps(gomock.Any(), "ws-1").Return(nil, nil).AnyTimes()
	l.w.SetSenderDomainRepo(repo)
	clock := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	l.w.now = func() time.Time { return clock }
	workspace := capsWorkspace("held.example.com")

	l.round(t, workspace)
	require.Empty(t, l.sent(), "held, from a good read")

	failing = true
	clock = clock.Add(9 * time.Minute)
	l.round(t, workspace)
	assert.Empty(t, l.sent(), "the read failed, and the good read of 9 minutes ago still holds the domain")

	clock = clock.Add(2 * time.Minute)
	l.round(t, workspace)
	assert.Equal(t, []string{"a1@example.net"}, l.sent(),
		"11 minutes after the last good read nothing stands in for it: the round sends as it did before the state existed")
}

// With no good read at all (the first round after a start) a failed read enforces nothing, as the
// caps' read does.
func TestEmailQueueWorker_SenderDomainRecordsFirstReadFails(t *testing.T) {
	l := newThrottleLane(t, batchOf(10), 0, capsRow("a1@example.net", "held.example.com"))
	ctrl := gomock.NewController(t)
	repo := mocks.NewMockSenderDomainRepository(ctrl)
	repo.EXPECT().ListForSending(gomock.Any(), "ws-1", gomock.Any()).Return(nil, errors.New("connection lost")).AnyTimes()
	repo.EXPECT().DailyCaps(gomock.Any(), "ws-1").Return(nil, nil).AnyTimes()
	l.w.SetSenderDomainRepo(repo)

	l.round(t, capsWorkspace("held.example.com"))

	assert.Equal(t, []string{"a1@example.net"}, l.sent())
}
