package queue_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/repository"
)

// The list status on a real PostgreSQL, for a flow and for a broadcast: whoever unsubscribed or
// complained while the email waited gets nothing, removed from the list or not; everybody else gets
// theirs, and so does everybody when the email is a notice for the unsubscribed too.
func TestRealQueue_WhoLeftTheListWhileTheEmailWaited(t *testing.T) {
	d := newRealDay(t, time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)) // noon in Brisbane
	ctx := context.Background()
	workspaceRepo := mocks.NewMockWorkspaceRepository(gomock.NewController(t))
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), gomock.Any()).Return(d.db, nil).AnyTimes()
	d.worker.SetContactListRepo(repository.NewContactListRepository(workspaceRepo))
	exec := func(query string, args ...interface{}) {
		_, err := d.db.Exec(query, args...)
		require.NoError(t, err)
	}
	exec(`INSERT INTO lists (id, name, is_double_optin, is_public, created_at, updated_at) VALUES ('news', 'News', false, true, NOW(), NOW())`)

	want := map[string]bool{} // who gets an email
	for _, campaign := range []string{"cold", "friday"} {
		for _, notice := range []bool{false, true} {
			for _, status := range []string{"active", "unsubscribed", "complained", "bounced", "removed and unsubscribed", "on no list"} {
				to := fmt.Sprintf("%s.%v.%d@example.net", campaign, notice, len(want))
				exec(`INSERT INTO contacts (email) VALUES ($1)`, to)
				switch status {
				case "on no list":
				case "removed and unsubscribed":
					exec(`INSERT INTO contact_lists (email, list_id, status, deleted_at) VALUES ($1, 'news', 'unsubscribed', NOW())`, to)
				default:
					exec(`INSERT INTO contact_lists (email, list_id, status) VALUES ($1, 'news', $2)`, to, status)
				}
				email := d.entry(campaign, "news@plain.example.com", to)
				email.Payload.ListID, email.Payload.IgnoresOptOut = "news", notice
				if !notice {
					email.Payload.EmailOptions.ListUnsubscribeURL = "https://example.com/unsubscribe-oneclick"
				}
				require.NoError(t, d.queue.Enqueue(ctx, "ws-1", []*domain.EmailQueueEntry{email}))
				want[to] = notice || status == "active" || status == "bounced" || status == "on no list"
			}
		}
	}

	for round := 0; round < 4; round++ {
		d.worker.RunRound(d.workspace)
	}

	for to, gets := range want {
		_, got := d.sent[to]
		assert.Equal(t, gets, got, to)
	}
	var waiting, skipped int
	require.NoError(t, d.db.QueryRow(`SELECT COUNT(*) FROM email_queue`).Scan(&waiting))
	assert.Zero(t, waiting, "nothing is left to be tried again")
	require.NoError(t, d.db.QueryRow(`SELECT COUNT(*) FROM message_history WHERE status_info LIKE $1`, domain.MessageSkippedPrefix+"%").Scan(&skipped))
	assert.Equal(t, 6, skipped)
}

// A person who opted out on a list the bounce had closed is not mailed by an email that was queued
// before: the opt-out is recorded on the bounced row (the list says unsubscribed, not bounced), and
// the worker's last look at the list reads it. A bounced list nobody opted out of still goes through
// on this check (email_suppressions decides there), and a complaint stays a complaint.
func TestRealQueue_OptOutOnABouncedListIsFoundBeforeTheSend(t *testing.T) {
	d := newRealDay(t, time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC))
	ctx := context.Background()
	workspaceRepo := mocks.NewMockWorkspaceRepository(gomock.NewController(t))
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), gomock.Any()).Return(d.db, nil).AnyTimes()
	contactLists := repository.NewContactListRepository(workspaceRepo)
	d.worker.SetContactListRepo(contactLists)
	exec := func(query string, args ...interface{}) {
		_, err := d.db.Exec(query, args...)
		require.NoError(t, err)
	}
	exec(`INSERT INTO lists (id, name, is_double_optin, is_public, created_at, updated_at) VALUES ('news', 'News', false, true, NOW(), NOW())`)

	want := map[string]bool{}
	for _, who := range []string{"bounced and opted out", "bounced only", "complained and opted out"} {
		to := fmt.Sprintf("%d@example.net", len(want))
		status := "bounced"
		if who == "complained and opted out" {
			status = "complained"
		}
		exec(`INSERT INTO contacts (email) VALUES ($1)`, to)
		exec(`INSERT INTO contact_lists (email, list_id, status) VALUES ($1, 'news', $2)`, to, status)
		email := d.entry("friday", "news@plain.example.com", to)
		email.Payload.ListID = "news"
		email.Payload.EmailOptions.ListUnsubscribeURL = "https://example.com/unsubscribe-oneclick"
		require.NoError(t, d.queue.Enqueue(ctx, "ws-1", []*domain.EmailQueueEntry{email}))
		if who != "bounced only" {
			recorded, err := contactLists.MarkContactListUnsubscribed(ctx, "ws-1", to, "news")
			require.NoError(t, err)
			assert.Equal(t, who == "bounced and opted out", recorded, who)
		}
		want[to] = who == "bounced only"
	}

	for round := 0; round < 4; round++ {
		d.worker.RunRound(d.workspace)
	}
	for to, gets := range want {
		_, got := d.sent[to]
		assert.Equal(t, gets, got, to)
	}
	var status string
	require.NoError(t, d.db.QueryRow(`SELECT status FROM contact_lists WHERE email = '2@example.net'`).Scan(&status))
	assert.Equal(t, "complained", status)
	require.NoError(t, d.db.QueryRow(`SELECT status FROM contact_lists WHERE email = '0@example.net'`).Scan(&status))
	assert.Equal(t, "unsubscribed", status)
}
