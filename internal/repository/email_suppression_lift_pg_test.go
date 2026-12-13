package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A lifted block puts back the lists the block had set to bounced, and no other (12 Dec 2026: ten people
// whose block was lifted stayed bounced on all their lists and got no mail). Real PostgreSQL: the block is
// written by contactLists.suppress, the history by the database's own triggers.
func TestEmailSuppressionLift_PutsTheListsBack_OnPostgres(t *testing.T) {
	_, db := newDeliverabilityPG(t)
	ctrl := gomock.NewController(t)
	workspaces := mocks.NewMockWorkspaceRepository(ctrl)
	workspaces.EXPECT().GetConnection(gomock.Any(), gomock.Any()).Return(db, nil).AnyTimes()
	lists, suppressions := NewContactListRepository(workspaces), NewEmailSuppressionRepository(workspaces)
	ctx, m := context.Background(), pgMember{db: db, t: t}
	statuses := func(email string) map[string]string {
		t.Helper()
		rows, err := db.Query(`SELECT list_id, status || CASE WHEN deleted_at IS NULL THEN '' ELSE ' (removed)' END FROM contact_lists WHERE email = $1`, email)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		out := map[string]string{}
		for rows.Next() {
			var id, status string
			require.NoError(t, rows.Scan(&id, &status))
			out[id] = status
		}
		return out
	}
	contact := func(email string) {
		_, err := db.Exec(`INSERT INTO contacts (email) VALUES ($1)`, email)
		require.NoError(t, err)
	}
	block := func(email string, status domain.ContactListStatus) {
		time.Sleep(5 * time.Millisecond)
		_, err := lists.SuppressEmails(ctx, "ws", []string{email}, status, domain.SuppressionMeta{Source: "test"})
		require.NoError(t, err)
	}

	contact("bounced@example.test")
	for id, status := range map[string]string{"active": "active", "waits": "pending", "left": "active", "gone": "active", "asbounced": "bounced"} {
		m.add("bounced@example.test", id, status)
	}
	m.set("bounced@example.test", "left", "unsubscribed")
	_, err := db.Exec(`UPDATE contact_lists SET deleted_at = NOW() WHERE email = 'bounced@example.test' AND list_id = 'gone'`)
	require.NoError(t, err)
	block("bounced@example.test", domain.ContactListStatusBounced)
	require.Equal(t, map[string]string{"active": "bounced", "waits": "bounced", "left": "unsubscribed", "gone": "active (removed)", "asbounced": "bounced"}, statuses("bounced@example.test"))

	contact("other@example.test")
	m.add("other@example.test", "active", "active")
	block("other@example.test", domain.ContactListStatusBounced)

	lift, err := suppressions.Lift(ctx, "ws", "Bounced@Example.test", "not a bad address", "tony")
	require.NoError(t, err)
	assert.Equal(t, []domain.LiftedList{{ListID: "active", Status: "active"}, {ListID: "waits", Status: "pending"}}, lift.RestoredLists)
	assert.Equal(t, []string{"asbounced"}, lift.BouncedLists, "added as bounced: nothing says what it was")
	assert.Equal(t, map[string]string{"active": "active", "waits": "pending", "left": "unsubscribed", "gone": "active (removed)", "asbounced": "bounced"}, statuses("bounced@example.test"),
		"an unsubscribe and a removal stay")
	assert.Equal(t, "bounced", statuses("other@example.test")["active"], "nobody else")

	// An unsubscribe that came after the bounce is the newest word.
	contact("later@example.test")
	m.add("later@example.test", "active", "active")
	block("later@example.test", domain.ContactListStatusBounced)
	m.set("later@example.test", "active", "unsubscribed")
	lift, err = suppressions.Lift(ctx, "ws", "later@example.test", "x", "tony")
	require.NoError(t, err)
	assert.Empty(t, lift.RestoredLists)
	assert.Equal(t, "unsubscribed", statuses("later@example.test")["active"])

	// A complaint is lifted as an address; the lists it closed stay closed.
	contact("complained@example.test")
	m.add("complained@example.test", "active", "active")
	block("complained@example.test", domain.ContactListStatusComplained)
	lift, err = suppressions.Lift(ctx, "ws", "complained@example.test", "x", "tony")
	require.NoError(t, err)
	assert.Empty(t, lift.RestoredLists)
	assert.Equal(t, "complained", statuses("complained@example.test")["active"])

	// An address without a contact or a list is lifted as before.
	block("nobody@example.test", domain.ContactListStatusBounced)
	lift, err = suppressions.Lift(ctx, "ws", "nobody@example.test", "x", "tony")
	require.NoError(t, err)
	assert.Equal(t, []domain.LiftedList{}, lift.RestoredLists)

	// A second bounce after the lift closes them again, and a second lift opens them again.
	block("bounced@example.test", domain.ContactListStatusBounced)
	assert.Equal(t, "bounced", statuses("bounced@example.test")["active"])
	_, err = suppressions.Lift(ctx, "ws", "bounced@example.test", "x", "tony")
	require.NoError(t, err)
	assert.Equal(t, "active", statuses("bounced@example.test")["active"])
}
