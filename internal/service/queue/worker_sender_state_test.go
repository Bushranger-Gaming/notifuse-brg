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

// What the worker cannot read for longer than ten minutes it does not guess: whichever of the records
// (who is stopped) and the caps (who has spent the day) is missing, the last good read stands in for
// ten minutes, then the workspace's marketing waits, the domains with nothing against them included.
// It goes on by itself once the read works again.
func TestEmailQueueWorker_WhatStopsADomainCannotBeRead(t *testing.T) {
	for _, missing := range []string{"records", "caps"} {
		t.Run(missing, func(t *testing.T) {
			l := newThrottleLane(t, batchOf(10), 0, capsRow("a1@example.net", "held.example.com"), capsRow("a2@example.net", "live.example.com"))
			ctrl := gomock.NewController(t)
			repo := mocks.NewMockSenderDomainRepository(ctrl)
			failing := ""
			repo.EXPECT().ListForSending(gomock.Any(), "ws-1", gomock.Any()).DoAndReturn(func(context.Context, string, time.Time) ([]domain.SenderDomain, error) {
				if failing == "records" {
					return nil, errors.New("connection lost")
				}
				return []domain.SenderDomain{heldRecord("held.example.com", "refusing logins")}, nil
			}).AnyTimes()
			repo.EXPECT().DailyCaps(gomock.Any(), "ws-1").DoAndReturn(func(context.Context, string) (map[string]int, error) {
				if failing == "caps" {
					return nil, errors.New("connection lost")
				}
				return map[string]int{"live.example.com": 100, "spent.example.com": 0}, nil
			}).AnyTimes()
			repo.EXPECT().SendTimesSince(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
			l.w.SetSenderDomainRepo(repo)
			clock := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
			l.w.now = func() time.Time { return clock }
			workspace := capsWorkspace("held.example.com", "live.example.com", "spent.example.com")
			add := func(row *domain.EmailQueueEntry) {
				l.queue.mu.Lock()
				l.queue.rows = append(l.queue.rows, row)
				l.queue.mu.Unlock()
			}

			l.round(t, workspace)
			require.Equal(t, []string{"a2@example.net"}, l.sent(), "held, from a good read")

			failing = missing
			add(capsRow("b1@example.net", "live.example.com"))
			add(capsRow("b2@example.net", "spent.example.com"))
			clock = clock.Add(9 * time.Minute)
			l.round(t, workspace)
			assert.Equal(t, []string{"a2@example.net", "b1@example.net"}, l.sent(), "the good read of 9 minutes ago still holds the two domains, and only them")

			add(capsRow("c1@example.net", "live.example.com"))
			clock = clock.Add(time.Minute)
			l.round(t, workspace)
			assert.Len(t, l.sent(), 2, "ten minutes without a good read: nothing goes")

			failing = ""
			l.round(t, workspace)
			assert.Equal(t, []string{"a2@example.net", "b1@example.net", "c1@example.net"}, l.sent(), "it goes on by itself, and the two domains still wait")
		})
		t.Run(missing+", from the first round after a start", func(t *testing.T) {
			l := newThrottleLane(t, batchOf(10), 0, capsRow("a1@example.net", "live.example.com"))
			repo := mocks.NewMockSenderDomainRepository(gomock.NewController(t))
			lost := map[string]error{missing: errors.New("connection lost")}
			repo.EXPECT().ListForSending(gomock.Any(), "ws-1", gomock.Any()).Return(nil, lost["records"]).AnyTimes()
			repo.EXPECT().DailyCaps(gomock.Any(), "ws-1").Return(nil, lost["caps"]).AnyTimes()
			l.w.SetSenderDomainRepo(repo)
			l.round(t, capsWorkspace("live.example.com"))
			assert.Empty(t, l.sent())
		})
	}
}

// After a start the sends a domain already made today are read once. While that read fails, the
// domains with a limit wait; one without goes on.
func TestEmailQueueWorker_TheDaysSendsCannotBeRead(t *testing.T) {
	l := newThrottleLane(t, batchOf(10), 0, capsRow("a1@example.net", "capped.example.com"), capsRow("a2@example.net", "free.example.com"))
	repo := mocks.NewMockSenderDomainRepository(gomock.NewController(t))
	lost := errors.New("connection lost")
	repo.EXPECT().ListForSending(gomock.Any(), "ws-1", gomock.Any()).Return(nil, nil).AnyTimes()
	repo.EXPECT().DailyCaps(gomock.Any(), "ws-1").Return(map[string]int{"capped.example.com": 100}, nil).AnyTimes()
	repo.EXPECT().SendTimesSince(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, string, []string, time.Time) (map[string][]time.Time, error) { return nil, lost }).AnyTimes()
	l.w.SetSenderDomainRepo(repo)
	workspace := capsWorkspace("capped.example.com", "free.example.com")

	l.round(t, workspace)
	assert.Equal(t, []string{"a2@example.net"}, l.sent())

	lost = nil
	l.round(t, workspace)
	assert.Equal(t, []string{"a2@example.net", "a1@example.net"}, l.sent())
}
