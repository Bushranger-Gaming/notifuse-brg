//go:build integration

package integration

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Two writers of several addresses at once must not deadlock on them. The message status
// function's row triggers write email_suppressions and the list row of each message's
// contact in the order a bulk update reaches its rows (address A, then B, ...);
// contactLists.suppress writes the same addresses in the order it was given them. With the two
// in opposite orders each ends up waiting for the address the other holds, and PostgreSQL
// aborts one of them with "deadlock detected": a failed ingest or a failed call of the sync
// service, retried from scratch. Every such writer now locks all its addresses first, in one
// global order (repository.lockEmailAddresses), before it writes any.
//
// The test drives the write paths directly, so nothing else locks in between (the ingest
// handler stores its events first, which has its own, separate row locks). In a loop it races,
// over N addresses, a bounce batch (SetStatusesIfNotSet, whose row triggers write the
// suppressions) against a suppress of the same addresses in the REVERSE order
// (SuppressEmails), and, separately, two bounce batches of different messages of the same
// addresses in opposite orders. Every call must succeed. On the tree before the lock (1f89d984)
// both fail on the first iteration with "deadlock detected".
func TestEmailAddressWriters_NeverDeadlockOnReversedAddresses(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	ctx := context.Background()
	messages := e.factory.MessageHistoryRepository()
	lists := e.factory.ContactListRepository()

	const iterations = 12
	const addresses = 24
	yes := true

	updates := func(ids []string, order []int, at time.Time) []domain.MessageEventUpdate {
		out := make([]domain.MessageEventUpdate, 0, len(order))
		reason := "550 5.1.1 User unknown"
		for _, i := range order {
			out = append(out, domain.MessageEventUpdate{
				ID: ids[i], Event: domain.MessageEventBounced, Timestamp: at, StatusInfo: &reason, BounceSuppresses: &yes,
			})
		}
		return out
	}
	forward := make([]int, addresses)
	reverse := make([]int, addresses)
	for i := range forward {
		forward[i] = i
		reverse[i] = addresses - 1 - i
	}

	// race runs the writers at the same moment and returns the first error of any.
	race := func(writers map[string]func() error) error {
		errs := make(chan error, len(writers))
		start := make(chan struct{})
		var wg sync.WaitGroup
		for name, f := range writers {
			wg.Add(1)
			go func(name string, f func() error) {
				defer wg.Done()
				<-start
				if err := f(); err != nil {
					errs <- fmt.Errorf("%s: %w", name, err)
				}
			}(name, f)
		}
		close(start)
		wg.Wait()
		close(errs)
		return <-errs
	}

	// fresh creates a round of addresses with two sent messages each.
	prefix := 0
	fresh := func() (emails, first, second, reversedEmails []string) {
		prefix++
		emails = make([]string, addresses)
		first = make([]string, addresses)
		second = make([]string, addresses)
		for i := range emails {
			f := e.newMessage(fmt.Sprintf("lock-%d-%d", prefix, i))
			emails[i], first[i] = f.email, f.message
			second[i] = e.sentMessage(f.email, e.list.ID)
		}
		reversedEmails = make([]string, addresses)
		for i, j := range reverse {
			reversedEmails[i] = emails[j]
		}
		return emails, first, second, reversedEmails
	}

	t.Run("a bounce batch against a suppress of the same addresses in reverse order", func(t *testing.T) {
		for iteration := 0; iteration < iterations; iteration++ {
			_, first, _, reversedEmails := fresh()
			at := time.Now().UTC()
			err := race(map[string]func() error{
				"bounce batch, forward": func() error {
					return messages.SetStatusesIfNotSet(ctx, e.ws.ID, updates(first, forward, at))
				},
				"suppress, reversed": func() error {
					_, err := lists.SuppressEmails(ctx, e.ws.ID, reversedEmails, domain.ContactListStatusBounced,
						domain.SuppressionMeta{Source: "message_history", SeenAt: at})
					return err
				},
			})
			require.NoError(t, err, "iteration %d (a deadlock between writers of the same addresses?)", iteration)
		}
	})

	t.Run("two bounce batches of different messages of the same addresses in opposite orders", func(t *testing.T) {
		for iteration := 0; iteration < iterations; iteration++ {
			_, first, second, _ := fresh()
			at := time.Now().UTC()
			err := race(map[string]func() error{
				"bounce batch, forward": func() error {
					return messages.SetStatusesIfNotSet(ctx, e.ws.ID, updates(first, forward, at))
				},
				"bounce batch, reversed": func() error {
					return messages.SetStatusesIfNotSet(ctx, e.ws.ID, updates(second, reverse, at))
				},
			})
			require.NoError(t, err, "iteration %d (a deadlock between writers of the same addresses?)", iteration)
		}
	})

	t.Run("a bounce batch and MarkEmailsAsBounced and a suppress, all three over the same addresses in different orders", func(t *testing.T) {
		contacts := e.factory.ContactRepository()
		for iteration := 0; iteration < iterations; iteration++ {
			emails, first, _, reversedEmails := fresh()
			at := time.Now().UTC()
			// A third order: the middle out.
			shuffled := append(append([]string{}, emails[addresses/2:]...), emails[:addresses/2]...)
			err := race(map[string]func() error{
				"bounce batch, forward": func() error {
					return messages.SetStatusesIfNotSet(ctx, e.ws.ID, updates(first, forward, at))
				},
				"MarkEmailsAsBounced, reversed": func() error {
					return contacts.MarkEmailsAsBounced(ctx, e.ws.ID, reversedEmails, at)
				},
				"suppress, shuffled": func() error {
					_, err := lists.SuppressEmails(ctx, e.ws.ID, shuffled, domain.ContactListStatusBounced,
						domain.SuppressionMeta{Source: "message_history", SeenAt: at})
					return err
				},
			})
			require.NoError(t, err, "iteration %d (a deadlock between writers of the same addresses?)", iteration)
		}
	})

	// Whatever the interleaving, every address ended remembered, once.
	var remembered int
	require.NoError(t, e.db.QueryRow(`SELECT count(*) FROM email_suppressions WHERE email LIKE 'lock-%-%'`).Scan(&remembered))
	assert.Equal(t, 3*iterations*addresses, remembered)
}
