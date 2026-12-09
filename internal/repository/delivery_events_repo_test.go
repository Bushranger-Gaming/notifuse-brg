package repository

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMessageHistoryRepository_FindRecentMessagesSentToBatch(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	ws := "ws-1"
	notAfter := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	t.Run("returns each lookup's window newest first in one indexed query", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
		rows := sqlmock.NewRows([]string{"ordinality", "id", "contact_email", "sent_at", "from_address"}).
			AddRow(1, "msg-new", "player@example.com", notAfter.Add(-time.Hour), "News@Example.com").
			AddRow(1, "msg-old", "player@example.com", notAfter.Add(-30*time.Hour), nil).
			AddRow(2, "msg-two", "second@example.com", notAfter.Add(-2*time.Hour), "other@example.net")
		// The sender filter sits inside the per-address subquery, before its ORDER
		// BY and LIMIT: a cap applied first would count other senders' messages.
		mock.ExpectQuery(`FROM unnest\(\$1::text\[\], \$2::timestamptz\[\], \$3::text\[\]\) WITH ORDINALITY`+
			`.*WHERE contact_email = w\.email`+
			`.*lower\(btrim\(channel_options->>'from_address'\)\) = lower\(btrim\(w\.sent_from\)\)`+
			`.*ORDER BY sent_at DESC, id DESC LIMIT \$6 \) mh ON true`).
			WithArgs(`{"player@example.com","second@example.com"}`, sqlmock.AnyArg(), `{"News@Example.com",""}`,
				"DELETED_EMAIL", float64(72*60*60), 50).
			WillReturnRows(rows)

		messages, err := repo.FindRecentMessagesSentToBatch(ctx, ws, []domain.MessageWindowLookup{
			{Email: "Player@Example.com", NotAfter: notAfter, SentFrom: " News@Example.com "},
			{Email: "second@example.com", NotAfter: notAfter},
		}, 72*time.Hour, 50)
		require.NoError(t, err)
		require.Len(t, messages, 2)
		require.Len(t, messages[0], 2)
		assert.Equal(t, "msg-new", messages[0][0].ID)
		require.NotNil(t, messages[0][0].ChannelOptions)
		assert.Equal(t, "News@Example.com", messages[0][0].ChannelOptions.FromAddress)
		assert.Equal(t, "msg-old", messages[0][1].ID)
		assert.Nil(t, messages[0][1].ChannelOptions)
		require.Len(t, messages[1], 1)
		assert.Equal(t, "msg-two", messages[1][0].ID)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("an empty batch needs no workspace connection", func(t *testing.T) {
		messages, err := repo.FindRecentMessagesSentToBatch(ctx, ws, nil, 72*time.Hour, 50)
		require.NoError(t, err)
		assert.Empty(t, messages)
	})
}

func TestInboundWebhookEventRepository_GetEventsByIDs(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	db, mock, err := sqlmock.New(sqlmock.ValueConverterOption(StringArrayConverter{}))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)
	ctx := context.Background()
	ws := "ws-1"

	ids := []string{"a", "b", "c"}
	at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
	// The marker the ingest reads back lives in the payload, not a column.
	mock.ExpectQuery(`FROM inbound_webhook_events WHERE id = ANY\(\$1\)`).
		WithArgs(`{"a","b","c"}`).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "type", "source", "integration_id", "recipient_email", "message_id", "timestamp",
			"raw_payload", "bounce_type", "bounce_category", "bounce_diagnostic", "complaint_feedback_type",
		}).AddRow("b", "delivered", "unione", "delivery-events", "player@example.com", "msg-1",
			at, `{"effects_applied": true}`, nil, nil, nil, nil))

	existing, err := repo.GetEventsByIDs(ctx, ws, ids)
	require.NoError(t, err)
	require.Len(t, existing, 1)
	event := existing["b"]
	require.NotNil(t, event)
	assert.Equal(t, domain.EmailEventDelivered, event.Type)
	assert.Equal(t, domain.WebhookSource("unione"), event.Source)
	require.NotNil(t, event.MessageID)
	assert.Equal(t, "msg-1", *event.MessageID)
	assert.Equal(t, `{"effects_applied": true}`, event.RawPayload)
}

func TestInboundWebhookEventRepository_StoreEventsReturningInserted(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)
	ctx := context.Background()
	ws := "ws-1"

	messageID := "msg-1"
	events := []*domain.InboundWebhookEvent{
		domain.NewInboundWebhookEvent("a", domain.EmailEventDelivered, "unione", "delivery-events",
			"player@example.com", &messageID, time.Now().UTC(), `{}`),
		domain.NewInboundWebhookEvent("b", domain.EmailEventBounce, "unione", "delivery-events",
			"other@example.com", &messageID, time.Now().UTC(), `{}`),
	}

	// Only the first row comes back: the second conflicted, so its effects must
	// not be applied by the caller that lost the race.
	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
	mock.ExpectQuery(`ON CONFLICT DO NOTHING RETURNING id`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("a"))

	inserted, err := repo.StoreEventsReturningInserted(ctx, ws, events)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"a": true}, inserted)
}

func TestInboundWebhookEventRepository_MarkDeliveryEventEffectsApplied(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	db, mock, err := sqlmock.New(sqlmock.ValueConverterOption(StringArrayConverter{}))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewInboundWebhookEventRepository(mockWorkspaceRepo)
	ctx := context.Background()
	ws := "ws-1"

	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
	mock.ExpectExec(`jsonb_set\(raw_payload::jsonb, '\{effects_applied\}', 'true'::jsonb, true\)`).
		WithArgs(`{"a","b"}`).
		WillReturnResult(sqlmock.NewResult(0, 2))

	err = repo.MarkDeliveryEventEffectsApplied(ctx, ws, []string{"a", "b"})
	require.NoError(t, err)
}

func TestDeliverabilityRepository_DailyStats(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	db, mock, err := sqlmock.New(sqlmock.ValueConverterOption(StringArrayConverter{}))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewDeliverabilityRepository(mockWorkspaceRepo)

	ctx := context.Background()
	ws := "ws-1"
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)

	// sent/delivered/hard/complaint from message_history by UTC send date, soft
	// bounces from the bounce events of messages that never hard-bounced, deferrals
	// from the deferred events of the day's sending.
	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
	rows := sqlmock.NewRows([]string{"day", "sent", "delivered", "bounce_hard", "bounce_soft", "deferred", "complaint"}).
		AddRow("2026-12-07", 100, 90, 5, 3, 7, 2)
	mock.ExpectQuery(`WITH days AS`).
		WithArgs(from, to).
		WillReturnRows(rows)

	days, err := repo.DailyStats(ctx, ws, domain.DeliverabilityStatsParams{From: from, To: to})
	require.NoError(t, err)
	require.Len(t, days, 1)
	assert.Equal(t, domain.DeliverabilityDay{
		Date: "2026-12-07", Sent: 100, Delivered: 90, BounceHard: 5, BounceSoft: 3, Deferred: 7, Complaint: 2,
	}, days[0])
}

// dailyStatsSQL runs DailyStats against a sqlmock whose matcher keeps the SQL
// the repository sent, whitespace collapsed, with the args it bound.
func dailyStatsSQL(t *testing.T, from, to time.Time) (query string, args []interface{}) {
	t.Helper()
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherFunc(
		func(_, actual string) error {
			query = strings.Join(strings.Fields(actual), " ")
			return nil
		})))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), "ws-1").Return(db, nil)
	mock.ExpectQuery("daily").
		WithArgs(from, to).
		WillReturnRows(sqlmock.NewRows([]string{"day", "sent", "delivered", "bounce_hard", "bounce_soft", "deferred", "complaint"}))
	args = []interface{}{from, to}

	_, err = NewDeliverabilityRepository(mockWorkspaceRepo).
		DailyStats(context.Background(), "ws-1", domain.DeliverabilityStatsParams{From: from, To: to})
	require.NoError(t, err)
	return query, args
}

// The daily query must be answerable by an index on sent_at and must not scan every
// bounce event ever stored, and its placeholders must be the ones the repository
// binds: PostgreSQL refuses a statement that refers to a parameter nobody passed.
func TestDeliverabilityRepository_DailyStatsQueryShape(t *testing.T) {
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	query, args := dailyStatsSQL(t, from, to)

	t.Run("refers to exactly the parameters it binds", func(t *testing.T) {
		refs := map[string]bool{}
		for _, m := range regexp.MustCompile(`\$(\d+)`).FindAllStringSubmatch(query, -1) {
			refs[m[1]] = true
		}
		for i := 1; i <= len(args); i++ {
			assert.True(t, refs[strconv.Itoa(i)], "$%d is bound but never used", i)
		}
		for ref := range refs {
			n, err := strconv.Atoi(ref)
			require.NoError(t, err)
			assert.LessOrEqual(t, n, len(args), "$%d is used but only %d parameters are bound", n, len(args))
		}
	})

	t.Run("bounds sent_at by plain timestamps, not a per-row date cast", func(t *testing.T) {
		assert.NotContains(t, query, "(sent_at AT TIME ZONE 'UTC')::date >=")
		assert.NotContains(t, query, "(sent_at AT TIME ZONE 'UTC')::date <=")
		assert.NotContains(t, query, "(mh.sent_at AT TIME ZONE 'UTC')::date >=")
		assert.Equal(t, 1, strings.Count(query,
			"sent_at >= ($1::date)::timestamp AT TIME ZONE 'UTC' AND sent_at < ($2::date + 1)::timestamp AT TIME ZONE 'UTC'"),
			"the message_history scan")
		assert.Equal(t, 2, strings.Count(query,
			"mh.sent_at >= ($1::date)::timestamp AT TIME ZONE 'UTC' AND mh.sent_at < ($2::date + 1)::timestamp AT TIME ZONE 'UTC'"),
			"the soft-bounce join and the deferred join")
	})

	t.Run("does not join every bounce event ever stored", func(t *testing.T) {
		assert.Contains(t, query, "e.timestamp >= ($1::date)::timestamp AT TIME ZONE 'UTC'")
	})

	t.Run("reads no event later than 72 hours after the range ends", func(t *testing.T) {
		// A bounce is reported within 72 hours of its send (the window delivery
		// events are matched in), so what a later event could add is nothing;
		// without this bound the scan reaches every bounce stored after the range.
		// Both event joins — soft bounces and deferrals — carry the bound.
		assert.Equal(t, 2, strings.Count(query,
			"e.timestamp < (($2::date + 1)::timestamp AT TIME ZONE 'UTC') + interval '72 hours'"))
	})
}

func TestDeliverabilityRepository_TopBounceReasons(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	db, mock, err := sqlmock.New(sqlmock.ValueConverterOption(StringArrayConverter{}))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewDeliverabilityRepository(mockWorkspaceRepo)

	ctx := context.Background()
	ws := "ws-1"
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)

	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
	rows := sqlmock.NewRows([]string{"reason", "count"}).
		AddRow("5.1.1 mailbox not found", 12).
		AddRow("unknown", 3)
	// The range is [from, to+1d): the last day's events belong to it whole.
	mock.ExpectQuery(`SELECT COALESCE\(NULLIF\(trim\(e\.bounce_diagnostic\), ''\), 'unknown'\)`).
		WithArgs(from, to.AddDate(0, 0, 1), 10).
		WillReturnRows(rows)

	reasons, err := repo.TopBounceReasons(ctx, ws, domain.DeliverabilityStatsParams{From: from, To: to}, 10)
	require.NoError(t, err)
	assert.Equal(t, []domain.BounceReasonCount{
		{Reason: "5.1.1 mailbox not found", Count: 12},
		{Reason: "unknown", Count: 3},
	}, reasons)
}

// A deferral is not a bounce, so it reaches the reasons only when the caller
// asked for it; the default answer never widens on its own.
func TestDeliverabilityRepository_TopBounceReasonsIncludeDeferred(t *testing.T) {
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	for _, include := range []bool{false, true} {
		t.Run(fmt.Sprintf("include_deferred=%v", include), func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
			var query string
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherFunc(
				func(_, actual string) error {
					query = strings.Join(strings.Fields(actual), " ")
					return nil
				})))
			require.NoError(t, err)
			defer func() { _ = db.Close() }()

			mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), "ws-1").Return(db, nil)
			mock.ExpectQuery(`FROM inbound_webhook_events e`).
				WithArgs(from, to.AddDate(0, 0, 1), 10).
				WillReturnRows(sqlmock.NewRows([]string{"reason", "count"}).
					AddRow("421 try again later", 40))

			repo := NewDeliverabilityRepository(mockWorkspaceRepo)
			_, err = repo.TopBounceReasons(context.Background(), "ws-1",
				domain.DeliverabilityStatsParams{From: from, To: to, IncludeDeferred: include}, 10)
			require.NoError(t, err)

			if include {
				assert.Contains(t, query, "e.type IN ('bounce', 'deferred')")
			} else {
				assert.Contains(t, query, "e.type = 'bounce'")
				assert.NotContains(t, query, "'deferred'")
			}
		})
	}
}

func TestDeliverabilityRepository_ListSuppressed(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	db, mock, err := sqlmock.New(sqlmock.ValueConverterOption(StringArrayConverter{}))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewDeliverabilityRepository(mockWorkspaceRepo)

	ctx := context.Background()
	ws := "ws-1"
	suppressedAt := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)

	t.Run("lists bounced and complained rows with the recorded reason", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
		rows := sqlmock.NewRows([]string{"email", "list_id", "name", "status", "updated_at", "reason"}).
			AddRow("player@example.com", "l1", "VIPs", "bounced", suppressedAt, "hardbounce unione 5.1.1 mailbox not found")
		mock.ExpectQuery(`mh\.contact_email = cl\.email\s+AND mh\.list_id = cl\.list_id`).
			WithArgs(`{"bounced","complained"}`, 21).
			WillReturnRows(rows)

		result, err := repo.ListSuppressed(ctx, ws, domain.SuppressedListParams{Status: "suppressed", Limit: 20})
		require.NoError(t, err)
		require.Len(t, result.Contacts, 1)
		contact := result.Contacts[0]
		assert.Equal(t, "player@example.com", contact.Email)
		assert.Equal(t, "l1", contact.ListID)
		assert.Equal(t, "VIPs", contact.ListName)
		assert.Equal(t, "bounced", contact.Status)
		assert.Equal(t, "hardbounce unione 5.1.1 mailbox not found", contact.Reason)
		require.NotNil(t, contact.Date)
		assert.Equal(t, suppressedAt, *contact.Date)
		assert.False(t, result.HasMore)
	})

	t.Run("the unsubscribed tab reads the unsubscribed rows", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
		mock.ExpectQuery(`cl\.status = ANY\(\$1\)`).
			WithArgs(`{"unsubscribed"}`, 21).
			WillReturnRows(sqlmock.NewRows([]string{"email", "list_id", "name", "status", "updated_at", "reason"}).
				AddRow("player@example.com", "l1", nil, "unsubscribed", suppressedAt, nil))

		result, err := repo.ListSuppressed(ctx, ws, domain.SuppressedListParams{Status: "unsubscribed", Limit: 20})
		require.NoError(t, err)
		require.Len(t, result.Contacts, 1)
		assert.Equal(t, "unsubscribed", result.Contacts[0].Status)
		assert.Empty(t, result.Contacts[0].ListName)
		assert.Empty(t, result.Contacts[0].Reason)
	})

	t.Run("search filters by address and a page past the cursor follows it", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
		mock.ExpectQuery(`cl\.email ILIKE \$2`).
			WithArgs(`{"bounced","complained"}`, "%kanga%", 21).
			WillReturnRows(sqlmock.NewRows([]string{"email", "list_id", "name", "status", "updated_at", "reason"}))

		result, err := repo.ListSuppressed(ctx, ws, domain.SuppressedListParams{Status: "suppressed", Search: "kanga", Limit: 20})
		require.NoError(t, err)
		assert.Empty(t, result.Contacts)
	})
}

// An address may contain "~", so the cursor that carries the last row's address and
// list id must not depend on it staying out of the address.
func TestDeliverabilityRepository_ListSuppressedCursorSurvivesTildeInEmail(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	db, mock, err := sqlmock.New(sqlmock.ValueConverterOption(StringArrayConverter{}))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewDeliverabilityRepository(mockWorkspaceRepo)

	ctx := context.Background()
	ws := "ws-1"
	at := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	columns := []string{"email", "list_id", "name", "status", "updated_at", "reason"}
	const tildeEmail = "first~last@example.com"

	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil).Times(2)
	// Limit 1 asks for two rows: the second one's presence is what sets HasMore.
	mock.ExpectQuery(`FROM contact_lists cl`).
		WithArgs(`{"bounced","complained"}`, 2).
		WillReturnRows(sqlmock.NewRows(columns).
			AddRow(tildeEmail, "list~one", "VIPs", "bounced", at, nil).
			AddRow("zed@example.com", "list-2", "VIPs", "bounced", at, nil))

	first, err := repo.ListSuppressed(ctx, ws, domain.SuppressedListParams{Status: "suppressed", Limit: 1})
	require.NoError(t, err)
	require.True(t, first.HasMore)
	require.Len(t, first.Contacts, 1)
	require.NotEmpty(t, first.NextCursor)

	// The next page resumes strictly after the whole (address, list) pair.
	mock.ExpectQuery(`cl\.email > \$2 OR \(cl\.email = \$2 AND cl\.list_id > \$3\)`).
		WithArgs(`{"bounced","complained"}`, tildeEmail, "list~one", 2).
		WillReturnRows(sqlmock.NewRows(columns).
			AddRow("zed@example.com", "list-2", "VIPs", "bounced", at, nil))

	second, err := repo.ListSuppressed(ctx, ws, domain.SuppressedListParams{Status: "suppressed", Limit: 1, Cursor: first.NextCursor})
	require.NoError(t, err)
	require.Len(t, second.Contacts, 1)
	assert.Equal(t, "zed@example.com", second.Contacts[0].Email)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDecodeSuppressedCursor(t *testing.T) {
	t.Run("round-trips an address and list id whatever characters they hold", func(t *testing.T) {
		for _, c := range []suppressedCursor{
			{email: "plain@example.com", listID: "list-1"},
			{email: "first~last@example.com", listID: "list~one"},
			{email: "~@example.com", listID: "~"},
			{email: "a+b/c=d@example.com", listID: "l"},
		} {
			got, err := decodeSuppressedCursor(encodeSuppressedCursor(c.email, c.listID))
			require.NoError(t, err)
			assert.Equal(t, c, *got)
		}
	})

	t.Run("refuses what is not a cursor this code made", func(t *testing.T) {
		for _, bad := range []string{
			"not a cursor!",
			"",
			base64.RawURLEncoding.EncodeToString([]byte("email~list")),
			base64.RawURLEncoding.EncodeToString([]byte(`{"e":"","l":"list"}`)),
			base64.RawURLEncoding.EncodeToString([]byte(`{"e":"a@example.com","l":""}`)),
		} {
			_, err := decodeSuppressedCursor(bad)
			assert.Error(t, err, "cursor %q", bad)
		}
	})
}

// The reason shown beside a row is the one its own status recorded: a bounced row
// reads the bounce's reason, a complained row the complaint's, an unsubscribed row
// the opt-out's. Reading "a bounce or a complaint, whichever is newer" showed a
// complaint's text on a bounced row and the other way round.
func TestDeliverabilityRepository_ListSuppressedReasonMatchesTheRowStatus(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	var query string
	db, mock, err := sqlmock.New(
		sqlmock.QueryMatcherOption(sqlmock.QueryMatcherFunc(func(_, actual string) error {
			query = strings.Join(strings.Fields(actual), " ")
			return nil
		})),
		sqlmock.ValueConverterOption(StringArrayConverter{}),
	)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), "ws-1").Return(db, nil)
	mock.ExpectQuery("suppressed").
		WillReturnRows(sqlmock.NewRows([]string{"email", "list_id", "name", "status", "updated_at", "reason"}))
	_, err = NewDeliverabilityRepository(mockWorkspaceRepo).
		ListSuppressed(context.Background(), "ws-1", domain.SuppressedListParams{Status: "suppressed", Limit: 20})
	require.NoError(t, err)

	t.Run("each status reads its own outcome timestamp", func(t *testing.T) {
		assert.Contains(t, query, "WHEN 'unsubscribed' THEN mh.unsubscribed_at IS NOT NULL")
		assert.Contains(t, query, "WHEN 'bounced' THEN mh.bounced_at IS NOT NULL")
		assert.Contains(t, query, "WHEN 'complained' THEN mh.complained_at IS NOT NULL")
	})

	t.Run("a bounced row never takes a complaint's reason, nor the reverse", func(t *testing.T) {
		// status_info is one column the later of the two outcomes overwrote, so a
		// message whose other outcome came later has no reason of this one.
		assert.Contains(t, query, "mh.bounced_at IS NOT NULL AND (mh.complained_at IS NULL OR mh.complained_at <= mh.bounced_at)")
		assert.Contains(t, query, "mh.complained_at IS NOT NULL AND (mh.bounced_at IS NULL OR mh.bounced_at <= mh.complained_at)")
		assert.NotContains(t, query, "ELSE mh.bounced_at IS NOT NULL OR mh.complained_at IS NOT NULL")
	})

	t.Run("the newest message of the row's own outcome wins", func(t *testing.T) {
		assert.Contains(t, query,
			"ORDER BY CASE cl.status WHEN 'unsubscribed' THEN mh.unsubscribed_at WHEN 'bounced' THEN mh.bounced_at ELSE mh.complained_at END DESC LIMIT 1")
	})
}

func TestDeliverabilityRepository_ReenableBounced(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewDeliverabilityRepository(mockWorkspaceRepo)

	const priorQuery = `SELECT kind, changes->'status'->>'old'\s+FROM contact_timeline.*ORDER BY created_at DESC, id DESC\s+LIMIT 1`
	expectBounced := func() {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), "ws-1").Return(db, nil)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT status\s+FROM contact_lists`).
			WithArgs("player@example.com", "list-1").
			WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow("bounced"))
	}

	t.Run("a bounce of an active row goes back to active", func(t *testing.T) {
		expectBounced()
		mock.ExpectQuery(priorQuery).
			WithArgs("player@example.com", "list-1").
			WillReturnRows(sqlmock.NewRows([]string{"kind", "old"}).AddRow("list.bounced", "active"))
		mock.ExpectExec(`UPDATE contact_lists\s+SET status = \$1`).
			WithArgs(domain.ContactListStatusActive, sqlmock.AnyArg(), "player@example.com", "list-1", domain.ContactListStatusBounced).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		restored, err := repo.ReenableBounced(context.Background(), "ws-1", "Player@Example.com", "list-1")
		require.NoError(t, err)
		assert.Equal(t, domain.ContactListStatusActive, restored)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	// A double opt-in the contact never confirmed must not become active by a click.
	t.Run("a bounce of a pending row goes back to pending", func(t *testing.T) {
		expectBounced()
		mock.ExpectQuery(priorQuery).
			WithArgs("player@example.com", "list-1").
			WillReturnRows(sqlmock.NewRows([]string{"kind", "old"}).AddRow("list.bounced", "pending"))
		mock.ExpectExec(`UPDATE contact_lists\s+SET status = \$1`).
			WithArgs(domain.ContactListStatusPending, sqlmock.AnyArg(), "player@example.com", "list-1", domain.ContactListStatusBounced).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		restored, err := repo.ReenableBounced(context.Background(), "ws-1", "player@example.com", "list-1")
		require.NoError(t, err)
		assert.Equal(t, domain.ContactListStatusPending, restored)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	// Bounces recorded before 47 could overwrite an opt-out: the timeline then says the row
	// was unsubscribed, and no update may follow.
	for name, prior := range map[string]*sqlmock.Rows{
		"was unsubscribed before the bounce":   sqlmock.NewRows([]string{"kind", "old"}).AddRow("list.bounced", "unsubscribed"),
		"was complained before the bounce":     sqlmock.NewRows([]string{"kind", "old"}).AddRow("list.bounced", "complained"),
		"was created bounced (no old status)":  sqlmock.NewRows([]string{"kind", "old"}).AddRow("list.bounced", nil),
		"has no bounce entry in the timeline":  sqlmock.NewRows([]string{"kind", "old"}),
		"was bounced by an unknown old status": sqlmock.NewRows([]string{"kind", "old"}).AddRow("list.bounced", ""),
		// the newest entry about the membership is something else: the bounce is stale, and the
		// status the row holds now was set another way. Its old status is still "active".
		"has a newer entry that is not its bounce":  sqlmock.NewRows([]string{"kind", "old"}).AddRow("list.unsubscribed", "active"),
		"has a newer re-subscribe after its bounce": sqlmock.NewRows([]string{"kind", "old"}).AddRow("list.resubscribed", "bounced"),
		"was bounced by a status of another era":    sqlmock.NewRows([]string{"kind", "old"}).AddRow("list.bounced", "removed"),
	} {
		t.Run("refuses a row that "+name, func(t *testing.T) {
			expectBounced()
			mock.ExpectQuery(priorQuery).
				WithArgs("player@example.com", "list-1").
				WillReturnRows(prior)
			mock.ExpectRollback()

			restored, err := repo.ReenableBounced(context.Background(), "ws-1", "player@example.com", "list-1")
			var refused *domain.SuppressionReenableRefused
			require.ErrorAs(t, err, &refused)
			assert.Equal(t, domain.ContactListStatusBounced, refused.Status)
			assert.Contains(t, refused.Error(), "unsubscribed")
			assert.Empty(t, restored)
			require.NoError(t, mock.ExpectationsWereMet(), "no UPDATE may run")
		})
	}

	t.Run("refuses a complaint without updating it", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), "ws-1").Return(db, nil)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT status\s+FROM contact_lists`).
			WithArgs("player@example.com", "list-1").
			WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow("complained"))
		mock.ExpectRollback()

		_, err := repo.ReenableBounced(context.Background(), "ws-1", "player@example.com", "list-1")
		var refused *domain.SuppressionReenableRefused
		require.ErrorAs(t, err, &refused)
		assert.Equal(t, domain.ContactListStatusComplained, refused.Status)
	})

	t.Run("a missing or removed membership is not found", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), "ws-1").Return(db, nil)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT status\s+FROM contact_lists`).
			WithArgs("player@example.com", "list-1").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectRollback()

		_, err := repo.ReenableBounced(context.Background(), "ws-1", "player@example.com", "list-1")
		var notFound *domain.ErrContactListNotFound
		require.ErrorAs(t, err, &notFound)
	})
}

// One hard bounce marks every list an address is on, so the grouped table shows the
// address once with its lists inside it, and pages by address so an address is
// never split between two pages.
func TestDeliverabilityRepository_ListSuppressedByAddress(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	db, mock, err := sqlmock.New(sqlmock.ValueConverterOption(StringArrayConverter{}))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewDeliverabilityRepository(mockWorkspaceRepo)

	ctx := context.Background()
	ws := "ws-1"
	older := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	newer := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	columns := []string{"email", "list_id", "name", "status", "updated_at", "reason", "restore_status"}

	t.Run("one entry per address, with the lists, the shared status, the latest date and reason", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
		// The page is chosen by address (GROUP BY cl.email) and every row of those
		// addresses is then read: the limit counts addresses, not rows.
		mock.ExpectQuery(`WITH page AS \(\s*SELECT cl\.email\s+FROM contact_lists cl.*GROUP BY cl\.email ORDER BY cl\.email LIMIT \$2\)`+
			`.*JOIN page ON page\.email = cl\.email`).
			WithArgs(`{"bounced","complained"}`, 21).
			WillReturnRows(sqlmock.NewRows(columns).
				AddRow("player@example.com", "l1", "VIPs", "bounced", older, "mailbox full", "active").
				AddRow("player@example.com", "l2", "News", "bounced", newer, "mailbox not found", "pending").
				AddRow("player@example.com", "l3", nil, "bounced", older, nil, nil).
				AddRow("solo@example.com", "l1", "VIPs", "complained", older, nil, nil))

		result, err := repo.ListSuppressedByAddress(ctx, ws, domain.SuppressedListParams{Status: "suppressed", Limit: 20, Group: "email"})
		require.NoError(t, err)
		require.Len(t, result.Addresses, 2)
		assert.False(t, result.HasMore)

		player := result.Addresses[0]
		assert.Equal(t, "player@example.com", player.Email)
		assert.Equal(t, 3, player.ListCount)
		assert.Equal(t, "bounced", player.Status, "lists that share a status show it")
		require.NotNil(t, player.Date)
		assert.Equal(t, newer, *player.Date, "the most recent change among the lists")
		assert.Equal(t, "mailbox not found", player.Reason, "the reason of the most recent list")
		require.Len(t, player.Lists, 3)
		assert.Equal(t, "l1", player.Lists[0].ListID)
		assert.Equal(t, "VIPs", player.Lists[0].ListName)
		assert.Equal(t, "mailbox full", player.Lists[0].Reason)
		// what re-enabling each bounced row would restore, read the way the action reads it
		assert.Equal(t, "active", player.Lists[0].RestoreStatus)
		assert.Equal(t, "pending", player.Lists[1].RestoreStatus)
		assert.Empty(t, player.Lists[2].RestoreStatus, "no history that it was subscribed: the action would refuse it")

		solo := result.Addresses[1]
		assert.Equal(t, 1, solo.ListCount)
		assert.Equal(t, "complained", solo.Status)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("an address whose lists differ is mixed", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
		mock.ExpectQuery(`GROUP BY cl\.email`).
			WithArgs(`{"bounced","complained"}`, 21).
			WillReturnRows(sqlmock.NewRows(columns).
				AddRow("player@example.com", "l1", "VIPs", "bounced", older, nil, nil).
				AddRow("player@example.com", "l2", "News", "complained", newer, nil, nil))

		result, err := repo.ListSuppressedByAddress(ctx, ws, domain.SuppressedListParams{Status: "suppressed", Limit: 20, Group: "email"})
		require.NoError(t, err)
		require.Len(t, result.Addresses, 1)
		assert.Equal(t, domain.SuppressedStatusMixed, result.Addresses[0].Status)
		assert.Equal(t, 2, result.Addresses[0].ListCount)
	})

	t.Run("a reason is taken from a list that has one, not blanked by one that does not", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
		mock.ExpectQuery(`GROUP BY cl\.email`).
			WithArgs(`{"unsubscribed"}`, 21).
			WillReturnRows(sqlmock.NewRows(columns).
				AddRow("player@example.com", "l1", "VIPs", "unsubscribed", older, "one-click", nil).
				AddRow("player@example.com", "l2", "News", "unsubscribed", newer, nil, nil))

		result, err := repo.ListSuppressedByAddress(ctx, ws, domain.SuppressedListParams{Status: "unsubscribed", Limit: 20, Group: "email"})
		require.NoError(t, err)
		require.Len(t, result.Addresses, 1)
		assert.Equal(t, "one-click", result.Addresses[0].Reason)
	})

	t.Run("pages by address: an address with many lists is never split across pages", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil).Times(2)
		// Limit 1 asks for two addresses: the second one's presence sets HasMore and
		// all of the first address's lists are on this page.
		mock.ExpectQuery(`GROUP BY cl\.email`).
			WithArgs(`{"bounced","complained"}`, 2).
			WillReturnRows(sqlmock.NewRows(columns).
				AddRow("first~last@example.com", "l1", "VIPs", "bounced", older, nil, nil).
				AddRow("first~last@example.com", "l2", "News", "bounced", older, nil, nil).
				AddRow("first~last@example.com", "l3", "Promos", "bounced", older, nil, nil).
				AddRow("zed@example.com", "l1", "VIPs", "bounced", older, nil, nil))

		first, err := repo.ListSuppressedByAddress(ctx, ws, domain.SuppressedListParams{Status: "suppressed", Limit: 1, Group: "email"})
		require.NoError(t, err)
		require.True(t, first.HasMore)
		require.Len(t, first.Addresses, 1)
		assert.Len(t, first.Addresses[0].Lists, 3)
		require.NotEmpty(t, first.NextCursor)

		// The next page resumes strictly after the address, whatever it contains
		mock.ExpectQuery(`AND cl\.email > \$2 GROUP BY cl\.email`).
			WithArgs(`{"bounced","complained"}`, "first~last@example.com", 2).
			WillReturnRows(sqlmock.NewRows(columns).
				AddRow("zed@example.com", "l1", "VIPs", "bounced", older, nil, nil))

		second, err := repo.ListSuppressedByAddress(ctx, ws, domain.SuppressedListParams{Status: "suppressed", Limit: 1, Group: "email", Cursor: first.NextCursor})
		require.NoError(t, err)
		require.Len(t, second.Addresses, 1)
		assert.Equal(t, "zed@example.com", second.Addresses[0].Email)
		assert.False(t, second.HasMore)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("search filters the addresses", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)
		mock.ExpectQuery(`cl\.email ILIKE \$2`).
			WithArgs(`{"bounced","complained"}`, "%kanga%", 21).
			WillReturnRows(sqlmock.NewRows(columns))

		result, err := repo.ListSuppressedByAddress(ctx, ws, domain.SuppressedListParams{Status: "suppressed", Search: "kanga", Limit: 20, Group: "email"})
		require.NoError(t, err)
		assert.Empty(t, result.Addresses)
	})

	t.Run("refuses a cursor that is not an address cursor", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil)

		_, err := repo.ListSuppressedByAddress(ctx, ws, domain.SuppressedListParams{Status: "suppressed", Limit: 20, Cursor: "not a cursor!"})
		assert.Error(t, err)
	})
}

func TestDecodeSuppressedGroupCursor(t *testing.T) {
	for _, email := range []string{"plain@example.com", "first~last@example.com", "a+b/c=d@example.com"} {
		got, err := decodeSuppressedGroupCursor(encodeSuppressedGroupCursor(email))
		require.NoError(t, err)
		assert.Equal(t, email, got)
	}
	for _, bad := range []string{"", "not a cursor!", base64.RawURLEncoding.EncodeToString([]byte(`{"e":""}`))} {
		_, err := decodeSuppressedGroupCursor(bad)
		assert.Error(t, err, "cursor %q", bad)
	}
}

// The cursors the repository hands out are the ones the params accept, for the kind of page
// they were issued for and for no other
func TestSuppressedCursorsAreAcceptedByTheirPageKind(t *testing.T) {
	flat := encodeSuppressedCursor("first~last@example.com", "list~one")
	grouped := encodeSuppressedGroupCursor("first~last@example.com")

	flatParams := domain.SuppressedListParams{WorkspaceID: "ws-1", Cursor: flat}
	assert.NoError(t, flatParams.Validate())
	groupedParams := domain.SuppressedListParams{WorkspaceID: "ws-1", Group: domain.SuppressedGroupByEmail, Cursor: grouped}
	assert.NoError(t, groupedParams.Validate())

	// a flat cursor never resumes a grouped page: it would skip the rest of that address
	_, err := decodeSuppressedGroupCursor(flat)
	assert.Error(t, err)
	mismatched := domain.SuppressedListParams{WorkspaceID: "ws-1", Group: domain.SuppressedGroupByEmail, Cursor: flat}
	assert.Error(t, mismatched.Validate())
}
