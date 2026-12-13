package repository

// Real-PostgreSQL checks for the suppressed table grouped by address and for re-enabling a
// bounced membership. They run only when NOTIFUSE_TEST_PG_DSN names a PostgreSQL server the
// test may create databases on, and are skipped otherwise. Each test makes its own database
// with the real workspace schema (database.InitializeWorkspaceDatabase), whose triggers write the
// contact timeline the re-enable reads: what a bounce recorded is not something a mock can
// answer for.

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
)

const deliverabilityTestWorkspace = "ws-deliverability"

func newDeliverabilityPG(t *testing.T) (domain.DeliverabilityRepository, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("NOTIFUSE_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("NOTIFUSE_TEST_PG_DSN is not set; skipping the real-PostgreSQL check")
	}

	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })

	name := fmt.Sprintf("deliverability_test_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE DATABASE " + name)
	require.NoError(t, err)

	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	parsed.Path = "/" + name
	db, err := sql.Open("postgres", parsed.String())
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)")
	})
	require.NoError(t, database.InitializeWorkspaceDatabase(db))

	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), gomock.Any()).Return(db, nil).AnyTimes()
	return NewDeliverabilityRepository(workspaceRepo), db
}

type pgMember struct {
	db *sql.DB
	t  *testing.T
}

func (m pgMember) list(id string) {
	m.t.Helper()
	_, err := m.db.Exec(`INSERT INTO lists (id, name) VALUES ($1, $2) ON CONFLICT DO NOTHING`, id, "List "+id)
	require.NoError(m.t, err)
}

// add inserts a membership with the status it starts at: the insert trigger records it.
func (m pgMember) add(email, listID, status string) {
	m.t.Helper()
	m.list(listID)
	_, err := m.db.Exec(`INSERT INTO contact_lists (email, list_id, status) VALUES ($1, $2, $3)`, email, listID, status)
	require.NoError(m.t, err)
}

// set changes the status the way the bounce writers do: a plain update, whose trigger records
// the status it left. Entries are told apart by created_at, so each change waits a moment.
func (m pgMember) set(email, listID, status string) {
	m.t.Helper()
	time.Sleep(5 * time.Millisecond)
	_, err := m.db.Exec(`UPDATE contact_lists SET status = $3, updated_at = NOW() WHERE email = $1 AND list_id = $2`, email, listID, status)
	require.NoError(m.t, err)
}

func (m pgMember) status(email, listID string) string {
	m.t.Helper()
	var status string
	require.NoError(m.t, m.db.QueryRow(`SELECT status FROM contact_lists WHERE email = $1 AND list_id = $2`, email, listID).Scan(&status))
	return status
}

// seedAlice puts one address on the lists a hard bounce can find it on, each with a different
// history: subscribed, awaiting double opt-in confirmation, opted out before the bounce, and a
// row that was created already bounced.
func seedAlice(m pgMember) {
	const alice = "alice@example.com"
	m.add(alice, "l-active", "active")
	m.set(alice, "l-active", "bounced")

	m.add(alice, "l-pending", "pending")
	m.set(alice, "l-pending", "bounced")

	// Until 47 a bounce overwrote an unsubscribe with 'bounced'
	m.add(alice, "l-optout", "active")
	m.set(alice, "l-optout", "unsubscribed")
	m.set(alice, "l-optout", "bounced")

	// An automation emailed a non-member: the row appears already bounced, with no history
	m.add(alice, "l-fresh", "bounced")

	// A complaint is the recipient's own verdict
	m.add(alice, "l-complaint", "active")
	m.set(alice, "l-complaint", "complained")
}

func TestDeliverabilityPG_GroupedListShowsWhatEachBouncedRowWouldRestore(t *testing.T) {
	repo, db := newDeliverabilityPG(t)
	m := pgMember{db, t}
	seedAlice(m)

	result, err := repo.ListSuppressedByAddress(context.Background(), deliverabilityTestWorkspace,
		domain.SuppressedListParams{WorkspaceID: deliverabilityTestWorkspace, Status: "suppressed", Limit: 20, Group: domain.SuppressedGroupByEmail})
	require.NoError(t, err)
	require.Len(t, result.Addresses, 1)

	alice := result.Addresses[0]
	assert.Equal(t, "alice@example.com", alice.Email)
	assert.Equal(t, 5, alice.ListCount)
	assert.Equal(t, domain.SuppressedStatusMixed, alice.Status, "bounced and complained lists differ")
	restore := map[string]string{}
	status := map[string]string{}
	for _, list := range alice.Lists {
		restore[list.ListID] = list.RestoreStatus
		status[list.ListID] = list.Status
	}
	assert.Equal(t, map[string]string{
		"l-active":    "active",
		"l-pending":   "pending",
		"l-optout":    "", // the history says it was unsubscribed: not offered
		"l-fresh":     "", // no history at all
		"l-complaint": "", // not bounced
	}, restore)
	assert.Equal(t, "complained", status["l-complaint"])
}

func TestDeliverabilityPG_ReenableRestoresEachListToItsOwnStatusAndRefusesTheRest(t *testing.T) {
	repo, db := newDeliverabilityPG(t)
	m := pgMember{db, t}
	seedAlice(m)
	ctx := context.Background()
	const alice = "alice@example.com"

	restored, err := repo.ReenableBounced(ctx, deliverabilityTestWorkspace, alice, "l-active")
	require.NoError(t, err)
	assert.Equal(t, domain.ContactListStatusActive, restored)
	assert.Equal(t, "active", m.status(alice, "l-active"))

	// pending comes back pending, never active
	restored, err = repo.ReenableBounced(ctx, deliverabilityTestWorkspace, alice, "l-pending")
	require.NoError(t, err)
	assert.Equal(t, domain.ContactListStatusPending, restored)
	assert.Equal(t, "pending", m.status(alice, "l-pending"))

	// unsubscribed then bounced: refused, and still bounced, so no opt-out is undone
	_, err = repo.ReenableBounced(ctx, deliverabilityTestWorkspace, alice, "l-optout")
	var refused *domain.SuppressionReenableRefused
	require.ErrorAs(t, err, &refused)
	assert.Contains(t, refused.Error(), "may have unsubscribed")
	assert.Equal(t, "bounced", m.status(alice, "l-optout"))

	// a row with no member history: refused
	_, err = repo.ReenableBounced(ctx, deliverabilityTestWorkspace, alice, "l-fresh")
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, "bounced", m.status(alice, "l-fresh"))

	// a complaint is not a bounce: refused with its own status, untouched
	_, err = repo.ReenableBounced(ctx, deliverabilityTestWorkspace, alice, "l-complaint")
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, domain.ContactListStatusComplained, refused.Status)
	assert.Equal(t, "complained", m.status(alice, "l-complaint"))

	// no such membership
	_, err = repo.ReenableBounced(ctx, deliverabilityTestWorkspace, alice, "l-nowhere")
	var notFound *domain.ErrContactListNotFound
	require.ErrorAs(t, err, &notFound)

	// a second re-enable of a list already brought back is refused, not repeated
	_, err = repo.ReenableBounced(ctx, deliverabilityTestWorkspace, alice, "l-active")
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, domain.ContactListStatusActive, refused.Status)
}

// A membership that moved on after its bounce (the contact unsubscribed since) is not
// "bounced" any more and is refused whatever its older history says
func TestDeliverabilityPG_ReenableRefusesWhatMovedOnAfterTheBounce(t *testing.T) {
	repo, db := newDeliverabilityPG(t)
	m := pgMember{db, t}
	const bob = "bob@example.com"
	m.add(bob, "l1", "active")
	m.set(bob, "l1", "bounced")
	m.set(bob, "l1", "unsubscribed")

	_, err := repo.ReenableBounced(context.Background(), deliverabilityTestWorkspace, bob, "l1")

	var refused *domain.SuppressionReenableRefused
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, "unsubscribed", m.status(bob, "l1"))
}

func TestDeliverabilityPG_GroupedPagesByAddressAndKeepsEveryListOfAnAddress(t *testing.T) {
	repo, db := newDeliverabilityPG(t)
	m := pgMember{db, t}
	// "first~last" holds a tilde (the old flat cursor split on it); each address is on three lists
	for _, email := range []string{"a1@example.com", "first~last@example.com", "z9@example.com"} {
		for _, listID := range []string{"l1", "l2", "l3"} {
			m.add(email, listID, "active")
			m.set(email, listID, "bounced")
		}
	}
	ctx := context.Background()
	page := func(cursor string) *domain.SuppressedAddressResult {
		params := domain.SuppressedListParams{WorkspaceID: deliverabilityTestWorkspace, Status: "suppressed", Limit: 1, Group: domain.SuppressedGroupByEmail, Cursor: cursor}
		require.NoError(t, params.Validate())
		result, err := repo.ListSuppressedByAddress(ctx, deliverabilityTestWorkspace, params)
		require.NoError(t, err)
		return result
	}

	var seen []string
	cursor := ""
	for i := 0; i < 5; i++ {
		result := page(cursor)
		require.Len(t, result.Addresses, 1, "one address a page")
		// every list of the address is on its page, however the rows would have fallen on a row limit
		assert.Equal(t, 3, result.Addresses[0].ListCount)
		assert.Len(t, result.Addresses[0].Lists, 3)
		seen = append(seen, result.Addresses[0].Email)
		if !result.HasMore {
			break
		}
		require.NotEmpty(t, result.NextCursor)
		cursor = result.NextCursor
	}
	assert.Equal(t, []string{"a1@example.com", "first~last@example.com", "z9@example.com"}, seen)

	// a flat cursor never resumes a grouped page
	flat := encodeSuppressedCursor("a1@example.com", "l1")
	params := domain.SuppressedListParams{WorkspaceID: deliverabilityTestWorkspace, Status: "suppressed", Group: domain.SuppressedGroupByEmail, Cursor: flat}
	assert.Error(t, params.Validate())
}

func TestDeliverabilityPG_GroupedSearchAndTabs(t *testing.T) {
	repo, db := newDeliverabilityPG(t)
	m := pgMember{db, t}
	m.add("kanga@example.com", "l1", "active")
	m.set("kanga@example.com", "l1", "bounced")
	m.add("kanga@example.com", "l2", "active")
	m.set("kanga@example.com", "l2", "unsubscribed")
	m.add("other@example.com", "l1", "active")
	m.set("other@example.com", "l1", "unsubscribed")
	ctx := context.Background()
	list := func(status, search string) []*domain.SuppressedAddress {
		result, err := repo.ListSuppressedByAddress(ctx, deliverabilityTestWorkspace,
			domain.SuppressedListParams{WorkspaceID: deliverabilityTestWorkspace, Status: status, Search: search, Limit: 20, Group: domain.SuppressedGroupByEmail})
		require.NoError(t, err)
		return result.Addresses
	}

	// the first tab shows an address with its bounced list only, the second its unsubscribed ones
	suppressed := list("suppressed", "")
	require.Len(t, suppressed, 1)
	assert.Equal(t, 1, suppressed[0].ListCount)
	assert.Equal(t, "bounced", suppressed[0].Status)
	unsubscribed := list("unsubscribed", "")
	require.Len(t, unsubscribed, 2)
	assert.Equal(t, "unsubscribed", unsubscribed[0].Status)

	assert.Len(t, list("unsubscribed", "kanga"), 1)
	assert.Empty(t, list("suppressed", "nobody"))
}

// The flat endpoint (no group) keeps working beside the grouped one
func TestDeliverabilityPG_FlatListStillAnswers(t *testing.T) {
	repo, db := newDeliverabilityPG(t)
	m := pgMember{db, t}
	seedAlice(m)

	result, err := repo.ListSuppressed(context.Background(), deliverabilityTestWorkspace,
		domain.SuppressedListParams{WorkspaceID: deliverabilityTestWorkspace, Status: "suppressed", Limit: 20})
	require.NoError(t, err)
	assert.Len(t, result.Contacts, 5)
}

// An email of 08:00 in Brisbane is of that day there and of the day before in UTC; its soft bounce counts with it.
func TestDeliverabilityPG_DaysAreTheZones(t *testing.T) {
	repo, db := newDeliverabilityPG(t)
	_, err := db.Exec(`INSERT INTO contacts (email) VALUES ('qa@example.test')`)
	require.NoError(t, err)
	for id, at := range map[string]string{"early": "2026-12-06 22:00+00", "late": "2026-12-07 13:59+00", "next": "2026-12-07 14:00+00"} {
		_, err := db.Exec(`INSERT INTO message_history (id, contact_email, template_id, template_version, channel, message_data, sent_at, created_at, updated_at)
			VALUES ($1, 'qa@example.test', 'qa', 1, 'email', '{}', $2, $2, $2)`, id, at)
		require.NoError(t, err)
	}
	_, err = db.Exec(`INSERT INTO inbound_webhook_events (id, type, source, integration_id, recipient_email, message_id, timestamp, raw_payload, bounce_diagnostic, created_at)
		VALUES ('00000000-0000-4000-8000-000000000001', 'bounce', 'smtp', 'int', 'qa@example.test', 'early', '2026-12-06 22:05+00', '{}', 'full', now())`)
	require.NoError(t, err)

	day := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	brisbane := domain.DeliverabilityStatsParams{From: day, To: day, Timezone: "Australia/Brisbane"}
	days, err := repo.DailyStats(context.Background(), deliverabilityTestWorkspace, brisbane)
	require.NoError(t, err)
	require.Len(t, days, 1)
	assert.Equal(t, domain.DeliverabilityDay{Date: "2026-12-07", Sent: 2, BounceSoft: 1}, days[0])
	reasons, err := repo.TopBounceReasons(context.Background(), deliverabilityTestWorkspace, brisbane, 10)
	require.NoError(t, err)
	assert.Len(t, reasons, 1)

	days, err = repo.DailyStats(context.Background(), deliverabilityTestWorkspace, domain.DeliverabilityStatsParams{From: day, To: day})
	require.NoError(t, err)
	require.Len(t, days, 1)
	assert.Equal(t, domain.DeliverabilityDay{Date: "2026-12-07", Sent: 2}, days[0])
	reasons, err = repo.TopBounceReasons(context.Background(), deliverabilityTestWorkspace, domain.DeliverabilityStatsParams{From: day, To: day}, 10)
	require.NoError(t, err)
	assert.Empty(t, reasons)
}
