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
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The queue worker writes a message's history row with a bounded write (HistoryWriteTimeout, 5
// seconds): the first write of a send (an insert that the contact's timeline trigger follows), and
// BeginResend for a message sent again. The delivery-event ingest writes a batch of bounces in one
// transaction that first takes the per-address advisory locks (repository.lockEmailAddresses) and
// then updates the messages, whose triggers write the address memory, the lists and the timeline.
//
// The two must compose. The worker takes no advisory lock, so the ordered locks cannot be part of
// a cycle with it; the row locks both take (the message row, then the contact's timeline queue
// row) are taken in the same order by every writer; a worker write that waits behind a batch ends
// at its deadline with an error (the worker puts the row back in the queue) and never deadlocks
// with it. This test races them on the same contacts, in opposite orders, over several rounds:
// every write of every writer must succeed within its deadline, and each outcome must be what the
// writers meant: the batches' bounces recorded and remembered, the new messages inserted, the
// re-sent messages cleared and re-dated.
func TestWorkerHistoryWritesAndIngestStatusBatchesComposeWithoutDeadlock(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	ctx := context.Background()
	messages := e.factory.MessageHistoryRepository()
	lists := e.factory.ContactListRepository()
	workspace, err := e.factory.WorkspaceRepository().GetByID(ctx, e.ws.ID)
	require.NoError(t, err)
	secret := workspace.Settings.SecretKey

	const rounds = 8
	const contacts = 20
	yes := true

	forward := make([]int, contacts)
	reverse := make([]int, contacts)
	for i := range forward {
		forward[i] = i
		reverse[i] = contacts - 1 - i
	}
	// workerDeadline is the worker's HistoryWriteTimeout.
	const workerDeadline = 5 * time.Second

	for round := 0; round < rounds; round++ {
		emails := make([]string, contacts)
		sent := make([]string, contacts)   // a sent message of each contact: the ingest bounces it
		failed := make([]string, contacts) // a message whose first attempt failed: the worker sends it again
		for i := range emails {
			f := e.newMessage(fmt.Sprintf("compose-%d-%d", round, i))
			emails[i], sent[i] = f.email, f.message
			failed[i] = e.sentMessage(f.email, e.list.ID)
			_, err := e.db.Exec(`UPDATE message_history SET failed_at = now() - interval '1 hour', status_info = 'provider refused' WHERE id = $1`, failed[i])
			require.NoError(t, err)
		}
		reversedEmails := make([]string, contacts)
		for i, j := range reverse {
			reversedEmails[i] = emails[j]
		}
		at := time.Now().UTC().Truncate(time.Millisecond)

		bounceUpdates := make([]domain.MessageEventUpdate, 0, contacts)
		reason := "550 5.1.1 User unknown"
		for _, i := range forward {
			bounceUpdates = append(bounceUpdates, domain.MessageEventUpdate{
				ID: sent[i], Event: domain.MessageEventBounced, Timestamp: at, StatusInfo: &reason, BounceSuppresses: &yes,
			})
		}

		newIDs := make([]string, contacts)
		errs := make(chan error, 4*contacts)
		start := make(chan struct{})
		var wg sync.WaitGroup
		run := func(name string, f func() error) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if err := f(); err != nil {
					errs <- fmt.Errorf("%s: %w", name, err)
				}
			}()
		}

		// The ingest: one batch of bounces for every contact, in order.
		run("ingest bounce batch", func() error {
			batchCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			return messages.SetStatusesIfNotSet(batchCtx, e.ws.ID, bounceUpdates)
		})
		// The sync service: a suppress of the same addresses in the opposite order.
		run("suppress, reversed", func() error {
			_, err := lists.SuppressEmails(ctx, e.ws.ID, reversedEmails, domain.ContactListStatusBounced,
				domain.SuppressionMeta{Source: "message_history", SeenAt: at})
			return err
		})
		// The worker, first writes: a new message for each contact, in the opposite order, each
		// write bounded by the worker's deadline (this is the retry of a rejection: a NEW id).
		run("worker first writes, reversed", func() error {
			for _, i := range reverse {
				id := shortID()
				newIDs[i] = id
				writeCtx, cancel := context.WithTimeout(ctx, workerDeadline)
				err := messages.Upsert(writeCtx, e.ws.ID, secret, &domain.MessageHistory{
					ID: id, ContactEmail: emails[i], ListID: &e.list.ID, TemplateID: shortID(), TemplateVersion: 1,
					Channel:        "email",
					MessageData:    domain.MessageData{Data: map[string]interface{}{"subject": "retry"}},
					ChannelOptions: &domain.ChannelOptions{FromAddress: "kp2@domain-b.example"},
					SentAt:         at, CreatedAt: at, UpdatedAt: at,
				})
				cancel()
				if err != nil {
					return fmt.Errorf("contact %d: %w", i, err)
				}
			}
			return nil
		})
		// The worker, re-sends of the SAME id: the message whose attempt failed is sent again
		// from another sender, and so is a message the ingest is bouncing in the same moment.
		run("worker re-sends, reversed", func() error {
			for _, i := range reverse {
				for _, id := range []string{failed[i], sent[i]} {
					writeCtx, cancel := context.WithTimeout(ctx, workerDeadline)
					_, err := messages.BeginResend(writeCtx, e.ws.ID, id, at.Add(time.Minute), &domain.ChannelOptions{FromAddress: "kp2@domain-b.example"})
					cancel()
					if err != nil {
						return fmt.Errorf("contact %d: %w", i, err)
					}
				}
			}
			return nil
		})
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			require.NoError(t, err, "round %d (a deadlock, or a write that did not finish within its deadline?)", round)
		}

		// What each writer meant happened.
		var bounced, remembered, bouncedLists, resentCleared, newRows int
		require.NoError(t, e.db.QueryRow(`SELECT count(*) FROM message_history WHERE id = ANY($1) AND bounced_at IS NOT NULL`, pq.Array(sent)).Scan(&bounced))
		require.NoError(t, e.db.QueryRow(`SELECT count(*) FROM email_suppressions WHERE email = ANY($1)`, pq.Array(emails)).Scan(&remembered))
		require.NoError(t, e.db.QueryRow(`SELECT count(*) FROM contact_lists WHERE email = ANY($1) AND list_id = $2 AND status = 'bounced'`, pq.Array(emails), e.list.ID).Scan(&bouncedLists))
		require.NoError(t, e.db.QueryRow(`SELECT count(*) FROM message_history WHERE id = ANY($1) AND failed_at IS NULL AND status_info IS NULL AND channel_options->>'from_address' = 'kp2@domain-b.example'`, pq.Array(failed)).Scan(&resentCleared))
		require.NoError(t, e.db.QueryRow(`SELECT count(*) FROM message_history WHERE id = ANY($1)`, pq.Array(newIDs)).Scan(&newRows))
		assert.Equal(t, contacts, bounced, "round %d: every bounce is recorded on its message", round)
		assert.Equal(t, contacts, remembered, "round %d: every address is remembered, once", round)
		assert.Equal(t, contacts, bouncedLists, "round %d: every list is bounced", round)
		assert.Equal(t, contacts, resentCleared, "round %d: every re-sent message is cleared and takes the sender it went out from", round)
		assert.Equal(t, contacts, newRows, "round %d: every retry's new message is a fresh row", round)
	}
}
