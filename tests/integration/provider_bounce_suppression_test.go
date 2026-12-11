//go:build integration

package integration

import (
	"context"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A bounce a provider's webhook reports without a message to record it on, and the
// consecutive-soft-bounce threshold, reach the database through MarkEmailsAsBounced. It now
// writes the one home of "this address bounced" too (email_suppressions), by the rules
// contactLists.suppress writes with, so every path that marks a contact bounced remembers the
// address; the list rule is unchanged.
func TestMarkEmailsAsBounced_RemembersTheAddress(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	ctx := context.Background()
	contacts := e.factory.ContactRepository()
	at := time.Now().UTC().Truncate(time.Second)

	active := e.newMessage("active")
	pending := e.newMessage("pending")
	optedOut := e.newMessage("optedout")
	complained := e.newMessage("complained")
	_, err := e.db.Exec(`UPDATE contact_lists SET status = 'pending' WHERE email = $1`, pending.email)
	require.NoError(t, err)
	_, err = e.db.Exec(`UPDATE contact_lists SET status = 'unsubscribed' WHERE email = $1`, optedOut.email)
	require.NoError(t, err)
	// An address that complained earlier, a year ago: the complaint outranks the bounce, and
	// first_seen keeps the older date.
	earlier := at.AddDate(-1, 0, 0)
	e.suppress("complained", "complaint_feed", &earlier, complained.email)
	// An address with no contact at all, written in mixed case.
	ghost := "Ghost-" + e.tag + "@Example.COM"

	require.NoError(t, contacts.MarkEmailsAsBounced(ctx, e.ws.ID,
		[]string{active.email, pending.email, optedOut.email, complained.email, ghost, active.email}, at))

	t.Run("the list rule is unchanged: active and pending bounce, an opt-out stays", func(t *testing.T) {
		assert.Equal(t, "bounced", active.listStatus())
		assert.Equal(t, "bounced", pending.listStatus())
		assert.Equal(t, "unsubscribed", optedOut.listStatus())
		assert.Equal(t, "complained", complained.listStatus())
	})

	t.Run("every address is remembered, once, lower-cased", func(t *testing.T) {
		for _, f := range []statusFixture{active, pending, optedOut} {
			row, ok := f.suppression()
			require.True(t, ok, f.email)
			assert.Equal(t, "bounced", row.Cause)
			assert.Equal(t, "provider_bounce", row.Source)
			assert.True(t, at.Equal(row.FirstSeen) && at.Equal(row.LastSeen), "%v %v", row.FirstSeen, row.LastSeen)
		}
		row, ok := e.suppression("ghost-" + e.tag + "@example.com")
		require.True(t, ok, "an address with no contact is remembered, lower-cased")
		assert.Equal(t, "bounced", row.Cause)
	})

	t.Run("a complaint already remembered outranks the bounce and keeps its source and first date", func(t *testing.T) {
		row, ok := complained.suppression()
		require.True(t, ok)
		assert.Equal(t, "complained", row.Cause)
		assert.Equal(t, "complaint_feed", row.Source)
		assert.True(t, earlier.Equal(row.FirstSeen), "first_seen: %v", row.FirstSeen)
		assert.True(t, at.Equal(row.LastSeen), "last_seen follows the latest report: %v", row.LastSeen)
	})

	t.Run("a second call changes nothing", func(t *testing.T) {
		require.NoError(t, contacts.MarkEmailsAsBounced(ctx, e.ws.ID, []string{active.email}, at.Add(time.Hour)))
		row, _ := active.suppression()
		assert.True(t, at.Equal(row.FirstSeen), "first_seen never moves later")
		assert.True(t, at.Add(time.Hour).Equal(row.LastSeen), "last_seen moves to the later report")
		var rows int
		require.NoError(t, e.db.QueryRow(`SELECT count(*) FROM email_suppressions WHERE email = $1`, active.email).Scan(&rows))
		assert.Equal(t, 1, rows)
	})

	t.Run("the queue's per-send lookup now refuses the address", func(t *testing.T) {
		// The suppression is the row checkNotSuppressed reads, by primary key.
		var cause string
		require.NoError(t, e.db.QueryRow(`SELECT cause FROM email_suppressions WHERE email = $1`, pending.email).Scan(&cause))
		assert.Equal(t, "bounced", cause)
	})
}
