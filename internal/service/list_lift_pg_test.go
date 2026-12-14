package service_test

// A lifted block must not undo an opt-out. On real PostgreSQL, the way the production paths run:
// the bounce is written by contactLists.suppress (ContactListRepository.SuppressEmails), the
// opt-out by the unsubscribe link (ListService.UnsubscribeFromLists), the lift by
// EmailSuppressionRepository.Lift. They run only when NOTIFUSE_TEST_PG_DSN names a server the test may
// create databases on, and are skipped otherwise.

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/pkg/cache"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	liftWS     = "ws-lift"
	liftSecret = "lift-test-secret"
)

type liftBed struct {
	t            *testing.T
	db           *sql.DB
	ctx          context.Context
	contactLists domain.ContactListRepository
	suppressions domain.EmailSuppressionRepository
	lists        *service.ListService
}

func newLiftBed(t *testing.T) *liftBed {
	t.Helper()
	dsn := os.Getenv("NOTIFUSE_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("NOTIFUSE_TEST_PG_DSN is not set; skipping the real-PostgreSQL check")
	}
	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })
	name := fmt.Sprintf("lift_svc_%d", time.Now().UnixNano())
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
	workspaces := mocks.NewMockWorkspaceRepository(ctrl)
	workspaces.EXPECT().GetConnection(gomock.Any(), gomock.Any()).Return(db, nil).AnyTimes()
	workspaces.EXPECT().GetByID(gomock.Any(), liftWS).
		Return(&domain.Workspace{ID: liftWS, Settings: domain.WorkspaceSettings{SecretKey: liftSecret}}, nil).AnyTimes()
	listRepo := mocks.NewMockListRepository(ctrl)
	listRepo.EXPECT().GetLists(gomock.Any(), liftWS).DoAndReturn(func(context.Context, string) ([]*domain.List, error) {
		rows, err := db.Query(`SELECT id, name FROM lists`)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		var out []*domain.List
		for rows.Next() {
			l := &domain.List{}
			require.NoError(t, rows.Scan(&l.ID, &l.Name))
			out = append(out, l)
		}
		return out, rows.Err()
	}).AnyTimes()

	listRepo.EXPECT().GetListByID(gomock.Any(), liftWS, gomock.Any()).DoAndReturn(func(_ context.Context, _, id string) (*domain.List, error) {
		return &domain.List{ID: id, Name: "List " + id}, nil
	}).AnyTimes()

	bed := &liftBed{t: t, db: db, ctx: context.Background()}
	bed.contactLists = repository.NewContactListRepository(workspaces)
	bed.suppressions = repository.NewEmailSuppressionRepository(workspaces)
	bed.lists = service.NewListService(listRepo, workspaces, bed.contactLists, repository.NewContactRepository(workspaces),
		repository.NewMessageHistoryRepository(workspaces), mocks.NewMockAuthService(ctrl), mocks.NewMockEmailServiceInterface(ctrl),
		logger.NewLoggerWithLevel("error"), "https://api.example.test", cache.NewInMemoryCache(time.Minute))
	return bed
}

func (b *liftBed) exec(query string, args ...interface{}) {
	b.t.Helper()
	_, err := b.db.Exec(query, args...)
	require.NoError(b.t, err)
}

// member puts the address on the lists as an active member, with its contact.
func (b *liftBed) member(email string, listIDs ...string) {
	b.t.Helper()
	b.exec(`INSERT INTO contacts (email) VALUES ($1) ON CONFLICT DO NOTHING`, email)
	for _, id := range listIDs {
		b.exec(`INSERT INTO lists (id, name) VALUES ($1, $2) ON CONFLICT DO NOTHING`, id, "List "+id)
		b.exec(`INSERT INTO contact_lists (email, list_id, status) VALUES ($1, $2, 'active')`, email, id)
	}
}

// message records an email sent to the address for a list.
func (b *liftBed) message(id, email, listID string) {
	b.t.Helper()
	b.exec(`INSERT INTO message_history (id, contact_email, list_id, template_id, template_version, channel, message_data, sent_at)
		VALUES ($1, $2, $3, 't1', 1, 'email', '{}', NOW() - INTERVAL '1 hour')`, id, email, listID)
}

// bounce is the real suppress call, as the bounce sync writes it.
func (b *liftBed) bounce(email string) {
	b.t.Helper()
	time.Sleep(20 * time.Millisecond)
	_, err := b.contactLists.SuppressEmails(b.ctx, liftWS, []string{email}, domain.ContactListStatusBounced, domain.SuppressionMeta{Source: "test"})
	require.NoError(b.t, err)
	time.Sleep(20 * time.Millisecond)
}

func (b *liftBed) complain(email string) {
	b.t.Helper()
	_, err := b.contactLists.SuppressEmails(b.ctx, liftWS, []string{email}, domain.ContactListStatusComplained, domain.SuppressionMeta{Source: "test"})
	require.NoError(b.t, err)
}

// unsubscribe is the link of an email: the list-scoped token, as the notification center posts it.
func (b *liftBed) unsubscribe(email, listID, messageID string) {
	b.t.Helper()
	err := b.lists.UnsubscribeFromLists(b.ctx, &domain.UnsubscribeFromListsRequest{
		WorkspaceID: liftWS, Email: email, ListIDs: []string{listID}, MessageID: messageID,
		UnsubscribeToken: domain.UnsubscribeToken(liftSecret, email, listID),
	}, false)
	require.NoError(b.t, err)
}

func (b *liftBed) statuses(email string) map[string]string {
	b.t.Helper()
	rows, err := b.db.Query(`SELECT list_id, status FROM contact_lists WHERE email = $1`, email)
	require.NoError(b.t, err)
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var id, status string
		require.NoError(b.t, rows.Scan(&id, &status))
		out[id] = status
	}
	return out
}

func (b *liftBed) suppressed(email string) bool {
	b.t.Helper()
	var n int
	require.NoError(b.t, b.db.QueryRow(`SELECT COUNT(*) FROM email_suppressions WHERE email = $1`, email).Scan(&n))
	return n == 1
}

// An unsubscribe that reaches a list the bounce closed is recorded on it, and the lift of the block that
// follows leaves it unsubscribed: before, the link answered "recorded" and wrote nothing, so the lift
// made the person active again on a list they had left.
func TestLift_AnUnsubscribeOnABouncedListSurvivesTheLift_OnPostgres(t *testing.T) {
	b := newLiftBed(t)
	const email = "left@example.test"
	b.member(email, "news", "offers")
	b.message("m-news", email, "news")
	b.bounce(email)
	require.Equal(t, map[string]string{"news": "bounced", "offers": "bounced"}, b.statuses(email))

	b.unsubscribe(email, "news", "m-news")

	assert.Equal(t, map[string]string{"news": "unsubscribed", "offers": "bounced"}, b.statuses(email), "the opt-out is on the row that the bounce had closed")
	assert.True(t, b.suppressed(email), "the address stays blocked: an unsubscribe is a list matter")

	lift, err := b.suppressions.Lift(b.ctx, liftWS, email, "not a bad address", "tony", "")
	require.NoError(t, err)

	assert.Equal(t, "unsubscribed", b.statuses(email)["news"], "the lift does not undo the opt-out")
	assert.False(t, b.suppressed(email))
	// The message that carried the link says unsubscribed after the bounce. Any message of the address
	// counts, whatever its list, so the other list is not put back either: it is named.
	assert.Equal(t, "bounced", b.statuses(email)["offers"])
	assert.Empty(t, lift.RestoredLists)
	assert.Equal(t, []string{"offers"}, lift.BouncedLists)
}

// The same, through a link that names no message: nothing marks a message unsubscribed, the opt-out is on
// the row alone and the list that was not unsubscribed is restored.
func TestLift_AnUnsubscribeWithoutAMessageLeavesTheOtherListsToBeRestored_OnPostgres(t *testing.T) {
	b := newLiftBed(t)
	const email = "left2@example.test"
	b.member(email, "news", "offers")
	b.bounce(email)

	b.unsubscribe(email, "news", "")
	lift, err := b.suppressions.Lift(b.ctx, liftWS, email, "not a bad address", "tony", "")
	require.NoError(t, err)

	assert.Equal(t, map[string]string{"news": "unsubscribed", "offers": "active"}, b.statuses(email))
	assert.Equal(t, []domain.LiftedList{{ListID: "offers", Status: domain.ContactListStatusActive}}, lift.RestoredLists)
	assert.Empty(t, lift.BouncedLists)
}

// A complaint is never changed by an unsubscribe: it outranks it, and a broadcast that includes
// unsubscribed people would mail a plain "unsubscribed" again.
func TestUnsubscribeOnAComplainedListChangesNothing_OnPostgres(t *testing.T) {
	b := newLiftBed(t)
	const email = "angry@example.test"
	b.member(email, "news")
	b.message("m-angry", email, "news")
	b.complain(email)

	b.unsubscribe(email, "news", "m-angry")

	assert.Equal(t, map[string]string{"news": "complained"}, b.statuses(email))
	assert.True(t, b.suppressed(email))
	lift, err := b.suppressions.Lift(b.ctx, liftWS, email, "x", "tony", "")
	require.NoError(t, err)
	assert.Empty(t, lift.RestoredLists)
	assert.Equal(t, "complained", b.statuses(email)["news"], "a complaint is lifted as an address; the list stays closed")
}

// A provider's unsubscribe event is recorded on a bounced list the same way (UnsubscribeFromMessageList
// is what the inbound events call), and so is the "unsubscribe from all" of the preferences page.
func TestUnsubscribeEventAndUnsubscribeAllOnABouncedList_OnPostgres(t *testing.T) {
	b := newLiftBed(t)
	b.member("event@example.test", "news")
	b.message("m-event", "event@example.test", "news")
	b.bounce("event@example.test")
	require.NoError(t, b.lists.UnsubscribeFromMessageList(b.ctx, liftWS, "event@example.test", "news", "m-event"))
	assert.Equal(t, map[string]string{"news": "unsubscribed"}, b.statuses("event@example.test"))
	assert.True(t, b.suppressed("event@example.test"))
	_, err := b.suppressions.Lift(b.ctx, liftWS, "event@example.test", "x", "tony", "")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"news": "unsubscribed"}, b.statuses("event@example.test"))

	// The preferences page's "unsubscribe from all" (the email HMAC, no list named) reaches the bounced list.
	b.member("all@example.test", "news", "offers")
	b.bounce("all@example.test")
	require.NoError(t, b.lists.UnsubscribeFromLists(b.ctx, &domain.UnsubscribeFromListsRequest{
		WorkspaceID: liftWS, Email: "all@example.test", All: true, EmailHMAC: domain.ComputeEmailHMAC("all@example.test", liftSecret),
	}, false))
	assert.Equal(t, map[string]string{"news": "unsubscribed", "offers": "unsubscribed"}, b.statuses("all@example.test"))

	// A bounced row that a removal took off the list takes the opt-out too and stays removed.
	b.member("gone@example.test", "news")
	b.bounce("gone@example.test")
	b.exec(`UPDATE contact_lists SET deleted_at = NOW() WHERE email = 'gone@example.test'`)
	b.unsubscribe("gone@example.test", "news", "")
	assert.Equal(t, map[string]string{"news": "unsubscribed"}, b.statuses("gone@example.test"))
	var removed bool
	require.NoError(t, b.db.QueryRow(`SELECT deleted_at IS NOT NULL FROM contact_lists WHERE email = 'gone@example.test'`).Scan(&removed))
	assert.True(t, removed, "a removed row stays removed")
}
