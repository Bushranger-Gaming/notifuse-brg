package repository

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/service"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// GetBroadcastStats sums these message_history columns, one SUM per outcome.
func TestMessageHistoryRepository_GetBroadcastStats_SumsTheOutcomeColumns(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), "ws-1").Return(db, nil)
	mock.ExpectQuery(`SUM\(CASE WHEN delivered_at IS NOT NULL THEN 1 ELSE 0 END\) as total_delivered,` +
		`.*SUM\(CASE WHEN bounced_at IS NOT NULL THEN 1 ELSE 0 END\) as total_bounced,` +
		`.*SUM\(CASE WHEN complained_at IS NOT NULL THEN 1 ELSE 0 END\) as total_complained,` +
		`.*FROM message_history WHERE broadcast_id = \$1`).
		WithArgs("broadcast-1").
		WillReturnRows(sqlmock.NewRows([]string{
			"total_sent", "total_delivered", "total_failed", "total_opened", "total_clicked",
			"total_bounced", "total_complained", "total_unsubscribed", "total_opens_tracked", "total_clicks_tracked",
		}).AddRow(3, 1, 0, 0, 0, 1, 1, 0, 3, 3))

	stats, err := repo.GetBroadcastStats(context.Background(), "ws-1", "broadcast-1")

	require.NoError(t, err)
	assert.Equal(t, 1, stats.TotalDelivered)
	assert.Equal(t, 1, stats.TotalBounced)
	assert.Equal(t, 1, stats.TotalComplained)
	require.NoError(t, mock.ExpectationsWereMet())
}

// An ingested delivery event reaches the broadcast stats and the per-contact message
// log through the message_history columns the stats sum. This runs the real ingest
// service over the real message-history repository on a recording SQL driver: the
// UPDATE statements the ingest issues name the columns it sets, GetBroadcastStats's
// own SQL names the columns it sums, and the two must be the same three columns —
// delivered_at, bounced_at and complained_at, and no other. A change to either side
// that breaks the link fails here, which a test that stubs the repository's answer
// cannot see.
func TestIngestedOutcomesLandInTheColumnsBroadcastStatsSums(t *testing.T) {
	const ws = "ws-1"
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	var executed []string
	// Out of order, a statement is offered to each pending expectation until one
	// accepts it, so only an accepted match counts as a statement that ran.
	recordingRegexp := sqlmock.QueryMatcherFunc(func(expectedSQL, actualSQL string) error {
		if err := sqlmock.QueryMatcherRegexp.Match(expectedSQL, actualSQL); err != nil {
			return err
		}
		executed = append(executed, strings.Join(strings.Fields(actualSQL), " "))
		return nil
	})
	db, mock, err := sqlmock.New(
		sqlmock.QueryMatcherOption(recordingRegexp),
		sqlmock.ValueConverterOption(StringArrayConverter{}),
	)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	// The three outcome groups are written in the order a map happens to yield.
	mock.MatchExpectationsInOrder(false)

	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), ws).Return(db, nil).AnyTimes()
	messageHistory := NewMessageHistoryRepository(workspaceRepo)

	webhookRepo := mocks.NewMockInboundWebhookEventRepository(ctrl)
	webhookRepo.EXPECT().GetEventsByIDs(gomock.Any(), ws, gomock.Any()).
		Return(map[string]*domain.InboundWebhookEvent{}, nil)
	webhookRepo.EXPECT().StoreEventsReturningInserted(gomock.Any(), ws, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, events []*domain.InboundWebhookEvent) (map[string]bool, error) {
			inserted := map[string]bool{}
			for _, e := range events {
				inserted[e.ID] = true
			}
			return inserted, nil
		})
	webhookRepo.EXPECT().MarkDeliveryEventEffectsApplied(gomock.Any(), ws, gomock.Any()).Return(nil)
	contactRepo := mocks.NewMockContactRepository(ctrl)
	contactRepo.EXPECT().MarkEmailsAsBounced(gomock.Any(), ws, []string{"b@example.com"}, gomock.Any()).Return(nil)

	authService := mocks.NewMockAuthService(ctrl)
	authService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), ws).
		DoAndReturn(func(ctx context.Context, _ string) (context.Context, *domain.User, *domain.UserWorkspace, error) {
			return ctx, &domain.User{ID: "u1"}, &domain.UserWorkspace{
				UserID: "u1", WorkspaceID: ws, Role: "member",
				Permissions: domain.UserPermissions{
					domain.PermissionResourceLists:    {Read: true, Write: true},
					domain.PermissionResourceContacts: {Read: true, Write: true},
				},
			}, nil
		})
	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Info(gomock.Any()).AnyTimes()
	log.EXPECT().Debug(gomock.Any()).AnyTimes()

	ingest := service.NewInboundWebhookEventService(
		webhookRepo, authService, log, workspaceRepo, messageHistory, contactRepo,
		mocks.NewMockAutomationRepository(ctrl), nil,
	)

	at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	events := []domain.DeliveryEventIngest{
		{MessageID: "msg-d", ContactEmail: "a@example.com", EventTime: at, Type: domain.DeliveryEventDelivered, Provider: "unione", ProviderEventID: "e1"},
		{MessageID: "msg-b", ContactEmail: "b@example.com", EventTime: at, Type: domain.DeliveryEventBounceHard, Provider: "unione", ProviderEventID: "e2", Reason: "5.1.1 mailbox not found"},
		{MessageID: "msg-c", ContactEmail: "c@example.com", EventTime: at, Type: domain.DeliveryEventComplaint, Provider: "unione", ProviderEventID: "e3"},
	}

	mock.ExpectQuery(`SELECT id, contact_email FROM message_history WHERE id = ANY`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "contact_email"}).
			AddRow("msg-d", "a@example.com").AddRow("msg-b", "b@example.com").AddRow("msg-c", "c@example.com"))
	// The bounce carries the writer's answer (it suppresses: 5.1.1), so the batch runs in
	// a transaction that sets notifuse.bounce_suppresses just before the bounce's update.
	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`SELECT set_config\('notifuse\.bounce_suppresses', \$1, true\)`).
		WithArgs("on").WillReturnResult(sqlmock.NewResult(0, 0))
	for _, column := range []string{"delivered_at", "bounced_at", "complained_at"} {
		mock.ExpectExec(`UPDATE message_history SET ` + column + ` = updates\.timestamp`).
			WillReturnResult(sqlmock.NewResult(0, 1))
	}
	mock.ExpectCommit()

	counts, err := ingest.IngestDeliveryEvents(context.Background(), ws, events)
	require.NoError(t, err)
	require.Equal(t, &domain.DeliveryEventCounts{Matched: 3}, counts)

	// The columns the ingest set, read off the statements it sent. The matcher is
	// offered an accepted statement more than once, so they are collected as a set.
	setColumn := regexp.MustCompile(`^UPDATE message_history SET (\w+) = `)
	seen := map[string]bool{}
	var set []string
	for _, statement := range executed {
		if m := setColumn.FindStringSubmatch(statement); m != nil && !seen[m[1]] {
			seen[m[1]] = true
			set = append(set, m[1])
		}
	}
	assert.ElementsMatch(t, []string{"delivered_at", "bounced_at", "complained_at"}, set,
		"the ingest sets exactly the delivered, bounced and complained columns")

	// The stats SQL, run for the broadcast these messages belong to, sums each of them.
	mock.ExpectQuery(`FROM message_history WHERE broadcast_id = \$1`).
		WithArgs("broadcast-1").
		WillReturnRows(sqlmock.NewRows([]string{
			"total_sent", "total_delivered", "total_failed", "total_opened", "total_clicked",
			"total_bounced", "total_complained", "total_unsubscribed", "total_opens_tracked", "total_clicks_tracked",
		}).AddRow(3, 1, 0, 0, 0, 1, 1, 0, 3, 3))
	_, err = messageHistory.GetBroadcastStats(context.Background(), ws, "broadcast-1")
	require.NoError(t, err)

	statsSQL := executed[len(executed)-1]
	require.Contains(t, statsSQL, "FROM message_history WHERE broadcast_id = $1")
	for _, column := range set {
		assert.Contains(t, statsSQL, "SUM(CASE WHEN "+column+" IS NOT NULL THEN 1 ELSE 0 END)",
			"GetBroadcastStats must sum %s, which the ingest sets", column)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}
