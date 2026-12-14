package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
)

// sendDecisionWorld is a real workspace database with the two tables of the comparison, which the real-PostgreSQL
// helper of the fetch makes (the DDL is run again here: it is safe to run twice, which is what a migration needs).
func sendDecisionWorld(t *testing.T) (*SendDecisionRepository, *sql.DB) {
	t.Helper()
	_, db := newEmailQueueFetchPG(t)
	for pass := 0; pass < 2; pass++ {
		for _, statement := range schema.SendDecisionTableDefinitions() {
			_, err := db.Exec(statement)
			require.NoError(t, err)
		}
	}
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), gomock.Any()).Return(db, nil).AnyTimes()
	return NewSendDecisionRepository(workspaceRepo), db
}

func seedGroupRow(t *testing.T, db *sql.DB, id, to, from, sourceType, sourceID string, unchecked bool, retryIn string) {
	t.Helper()
	_, err := db.Exec(`
		INSERT INTO email_queue
		(id, status, priority, source_type, source_id, integration_id, provider_kind, contact_email, message_id, template_id, payload,
		 attempts, max_attempts, created_at, updated_at, unchecked_first, next_retry_at)
		VALUES ($1, 'pending', 5, $2, $3, 'intg-1', 'smtp', $4, $1, 'tpl', jsonb_build_object('from_address', $5::text), 0, 3, NOW(), NOW(), $6,
		        CASE WHEN $7 = '' THEN NULL ELSE NOW() + $7::interval END)`,
		id, sourceType, sourceID, to, from, unchecked, retryIn)
	require.NoError(t, err)
}

func TestSendDecisionRepository_WaitingGroups_OneRowPerGroupOfDueEmails(t *testing.T) {
	repo, db := sendDecisionWorld(t)
	seedGroupRow(t, db, "a1", "one@gmail.com", "news@a.example.com", "broadcast", "b1", false, "")
	seedGroupRow(t, db, "a2", "two@GMAIL.com", "news@a.example.com", "broadcast", "b1", false, "")
	seedGroupRow(t, db, "a3", "three@outlook.com", "news@a.example.com", "broadcast", "b1", false, "")
	seedGroupRow(t, db, "a4", "four@hotmail.fr", "news@a.example.com", "broadcast", "b1", true, "")
	seedGroupRow(t, db, "a5", "five@somewhere.example.net", "news@A.example.com", "automation", "f1", false, "")
	seedGroupRow(t, db, "a6", "six@icloud.com", "", "automation", "f1", false, "")
	seedGroupRow(t, db, "a7", "seven@gmail.com", "news@a.example.com", "broadcast", "b1", false, "1 hour") // not due yet

	groups, err := repo.WaitingGroups(context.Background(), "ws-1")
	require.NoError(t, err)

	got := map[string]domain.WaitingGroup{}
	for _, group := range groups {
		got[fmt.Sprintf("%s|%s|%s|%s|%v", group.SenderDomain, group.Group, group.SourceType, group.SourceID, group.UncheckedFirst)] = group
	}
	require.Len(t, got, 5, "%v", got)
	gmail := got["a.example.com|gmail|broadcast|b1|false"]
	assert.Equal(t, int64(2), gmail.Count, "two emails of one group are one row, and the one not due yet is not in it")
	assert.Equal(t, "a1", gmail.ExampleEntryID)
	assert.Equal(t, "intg-1", gmail.IntegrationID)
	assert.Equal(t, int64(1), got["a.example.com|microsoft|broadcast|b1|false"].Count)
	assert.Equal(t, int64(1), got["a.example.com|microsoft|broadcast|b1|true"].Count, "hotmail.fr is Microsoft, and the mark makes its own group")
	assert.Equal(t, int64(1), got["a.example.com|other|automation|f1|false"].Count, "the sender domain is the normalised one the queue keeps")
	assert.Equal(t, int64(1), got["|apple|automation|f1|false"].Count, "an email with no From address has no sender domain in the row")
}

func TestSendDecisionRepository_WaitingGroups_AgreesWithTheDestinationGroupOfEveryAddress(t *testing.T) {
	repo, db := sendDecisionWorld(t)
	addresses := []string{"a@gmail.com", "a@googlemail.com", "a@msn.com", "a@outlook.com", "a@hotmail.co.uk", "a@live.com.au", "a@outlook.example.org",
		"a@ymail.com", "a@yahoo.com", "a@yahoo.co.jp", "a@rocketmail.com", "a@icloud.com", "a@me.com", "a@mac.com", "a@icloud.example.net",
		"a@example.com", "no-at-sign", "a@sub.gmail.com", "a@Gmail.COM"}
	want := map[domain.DestinationGroup]int64{}
	for i, address := range addresses {
		seedGroupRow(t, db, fmt.Sprintf("r%02d", i), address, "news@a.example.com", "broadcast", "b1", false, "")
		want[domain.DestinationGroupOf(address)]++
	}
	groups, err := repo.WaitingGroups(context.Background(), "ws-1")
	require.NoError(t, err)
	got := map[domain.DestinationGroup]int64{}
	for _, group := range groups {
		got[group.Group] += group.Count
	}
	assert.Equal(t, want, got, "the SQL and the Go classifier name the same group for every address")
}

func TestSendDecisionRepository_Flush_AddsToTheHoursRowsAndKeepsTheNewestExample(t *testing.T) {
	repo, _ := sendDecisionWorld(t)
	ctx := context.Background()
	hour := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
	at := hour.Add(10 * time.Minute)
	facts := func(s string) json.RawMessage { return json.RawMessage(`{"limit":` + s + `}`) }

	batch := domain.SendDecisionBatch{
		Differences: []domain.SendDecisionDifference{
			{Hour: hour, Moment: 2, OldCode: "night_pause", NewCode: "may_go", Name: domain.SendDiffUnexplained, Count: 3, LastAt: at, ExampleEntryID: "e-1", ExampleFacts: facts("1")},
			{Hour: hour, Moment: 2, OldCode: "domain_day_spent", NewCode: "may_go", Name: domain.SendDiffTwoSeconds, Count: 1, LastAt: at},
		},
		Questions: []domain.SendDecisionQuestions{{Hour: hour, Moment: 1, Asked: 10, EmailsSent: 10}, {Hour: hour, Moment: 2, Asked: 4}},
	}
	require.NoError(t, repo.Flush(ctx, "ws-1", batch))
	batch.Differences[0].Count, batch.Differences[0].LastAt, batch.Differences[0].ExampleEntryID, batch.Differences[0].ExampleFacts = 2, at.Add(time.Minute), "e-9", facts("9")
	batch.Differences[1].Count, batch.Differences[1].LastAt = 4, at.Add(-time.Minute)
	require.NoError(t, repo.Flush(ctx, "ws-1", batch))

	// Only questions, or only differences: the other list is empty, and the statement still works.
	require.NoError(t, repo.Flush(ctx, "ws-1", domain.SendDecisionBatch{Questions: []domain.SendDecisionQuestions{{Hour: hour, Moment: 3, Asked: 14}}}))
	require.NoError(t, repo.Flush(ctx, "ws-1", domain.SendDecisionBatch{Differences: []domain.SendDecisionDifference{
		{Hour: hour, Moment: 3, OldCode: "a", NewCode: "b", Name: domain.SendDiffTwoSeconds, Count: 1, LastAt: at}}}))

	differences, err := repo.Differences(ctx, "ws-1", hour)
	require.NoError(t, err)
	require.Len(t, differences, 3, "the two of the first flushes and the one of the differences-only flush")
	byName := map[string]domain.SendDecisionDifference{}
	for _, d := range differences {
		if d.Moment == 2 {
			byName[d.Name] = d
		}
	}
	unexplained := byName[domain.SendDiffUnexplained]
	assert.Equal(t, int64(5), unexplained.Count)
	assert.Equal(t, "e-9", unexplained.ExampleEntryID, "the newest example")
	assert.JSONEq(t, `{"limit":9}`, string(unexplained.ExampleFacts))
	assert.True(t, unexplained.LastAt.Equal(at.Add(time.Minute)))
	two := byName[domain.SendDiffTwoSeconds]
	assert.Equal(t, int64(5), two.Count)
	assert.Empty(t, two.ExampleEntryID, "no example is none, not an empty id")
	assert.True(t, two.LastAt.Equal(at), "the latest of the two moments, whichever came last")

	questions, err := repo.Questions(ctx, "ws-1", hour)
	require.NoError(t, err)
	require.Len(t, questions, 3)
	assert.Equal(t, domain.SendDecisionQuestions{Hour: questions[0].Hour, Moment: 1, Asked: 20, EmailsSent: 20}, questions[0])
	assert.Equal(t, int64(8), questions[1].Asked)
	assert.Equal(t, int64(14), questions[2].Asked)

	// Nothing to write is no statement at all.
	require.NoError(t, repo.Flush(ctx, "ws-1", domain.SendDecisionBatch{}))
}

func TestSendDecisionRepository_Flush_IsOneStatement(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), gomock.Any()).Return(db, nil).AnyTimes()
	repo := NewSendDecisionRepository(workspaceRepo)

	mock.ExpectQuery(regexp.QuoteMeta("send_decision_differences")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(3))
	hour := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
	require.NoError(t, repo.Flush(context.Background(), "ws-1", domain.SendDecisionBatch{
		Differences: []domain.SendDecisionDifference{{Hour: hour, Moment: 1, OldCode: "sent", NewCode: "x", Name: "unexplained", Count: 1, LastAt: hour}},
		Questions:   []domain.SendDecisionQuestions{{Hour: hour, Moment: 1, Asked: 1}, {Hour: hour, Moment: 3, Asked: 14}},
	}), "the differences and the questions of all the moments go in one statement")
	require.NoError(t, mock.ExpectationsWereMet())

	sentinel := errors.New("the database is away")
	mock.ExpectQuery(regexp.QuoteMeta("send_decision_differences")).WillReturnError(sentinel)
	err = repo.Flush(context.Background(), "ws-1", domain.SendDecisionBatch{Questions: []domain.SendDecisionQuestions{{Hour: hour, Moment: 1, Asked: 1}}})
	require.ErrorIs(t, err, sentinel)
}

func TestSendDecisionRepository_DeleteBefore_RemovesOldHoursFromBothTables(t *testing.T) {
	repo, _ := sendDecisionWorld(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
	old, recent := now.Add(-15*24*time.Hour), now.Add(-13*24*time.Hour)
	require.NoError(t, repo.Flush(ctx, "ws-1", domain.SendDecisionBatch{
		Differences: []domain.SendDecisionDifference{
			{Hour: old, Moment: 1, OldCode: "a", NewCode: "b", Name: "unexplained", Count: 1, LastAt: old},
			{Hour: recent, Moment: 1, OldCode: "a", NewCode: "b", Name: "unexplained", Count: 1, LastAt: recent}},
		Questions: []domain.SendDecisionQuestions{{Hour: old, Moment: 1, Asked: 1}, {Hour: recent, Moment: 1, Asked: 1}},
	}))
	require.NoError(t, repo.DeleteBefore(ctx, "ws-1", now.Add(-domain.SendDecisionKeepDays*24*time.Hour)))

	differences, err := repo.Differences(ctx, "ws-1", old.Add(-time.Hour))
	require.NoError(t, err)
	require.Len(t, differences, 1)
	assert.True(t, differences[0].Hour.Equal(recent))
	questions, err := repo.Questions(ctx, "ws-1", old.Add(-time.Hour))
	require.NoError(t, err)
	require.Len(t, questions, 1)
	assert.True(t, questions[0].Hour.Equal(recent))
}

func TestSendDecisionRepository_ReadsOfEmptyTablesAreEmpty(t *testing.T) {
	repo, _ := sendDecisionWorld(t)
	differences, err := repo.Differences(context.Background(), "ws-1", time.Now().Add(-time.Hour))
	require.NoError(t, err)
	assert.Empty(t, differences)
	groups, err := repo.WaitingGroups(context.Background(), "ws-1")
	require.NoError(t, err)
	assert.Empty(t, groups)
}

// idleConnections leaves exactly n connections idle in the pool: n are opened at once and given back, and the pool is allowed to keep no more than n.
func idleConnections(t *testing.T, db *sql.DB, n int) {
	t.Helper()
	db.SetMaxIdleConns(0) // closes the idle ones that are there
	db.SetMaxIdleConns(n)
	conns := make([]*sql.Conn, 0, n)
	for i := 0; i < n; i++ {
		c, err := db.Conn(context.Background())
		require.NoError(t, err)
		conns = append(conns, c)
	}
	for _, c := range conns {
		require.NoError(t, c.Close())
	}
	require.Equal(t, n, db.Stats().Idle)
}

// The daily delete of the old hours must never delay the live sending: it uses a pool of the workspace that is ALREADY open and has at least two connections
// idle (it never takes the last one), and makes no pool of its own.
func TestSendDecisionRepository_DeleteBeforeIfIdle_OnlyThroughAnOpenPoolWithAnIdleConnection(t *testing.T) {
	writer, db := sendDecisionWorld(t)
	ctx := context.Background()
	old := time.Now().UTC().Add(-20 * 24 * time.Hour).Truncate(time.Hour)
	fresh := time.Now().UTC().Truncate(time.Hour)
	for _, hour := range []time.Time{old, fresh} {
		require.NoError(t, writer.Flush(ctx, "ws-1", domain.SendDecisionBatch{
			Differences: []domain.SendDecisionDifference{{Hour: hour, Moment: 1, OldCode: "sent", NewCode: "x", Name: domain.SendDiffUnexplained, Count: 1, LastAt: hour}},
			Questions:   []domain.SendDecisionQuestions{{Hour: hour, Moment: 1, Asked: 2, EmailsSent: 2}},
		}))
	}
	rows := func() (int, int) {
		var a, b int
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM send_decision_differences`).Scan(&a))
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM send_decision_questions`).Scan(&b))
		return a, b
	}
	require.Equal(t, []int{2, 2}, func() []int { a, b := rows(); return []int{a, b} }())
	before := time.Now().UTC().Add(-14 * 24 * time.Hour)

	manager := newMockConnectionManager(nil)
	repo := NewSendDecisionRepository(&workspaceRepository{connectionManager: manager})

	t.Run("no pool is open: nothing is deleted and no pool is made", func(t *testing.T) {
		done, err := repo.DeleteBeforeIfIdle(ctx, "ws-1", before)
		require.NoError(t, err)
		assert.False(t, done)
		assert.Empty(t, manager.created, "the connection manager was never asked to make one")
		assert.Equal(t, []string{"ws-1"}, manager.openAsked)
		a, b := rows()
		assert.Equal(t, 2, a)
		assert.Equal(t, 2, b)
	})

	t.Run("a pool with exactly one idle connection is skipped: the delete does not take the last one", func(t *testing.T) {
		manager.AddWorkspaceDB("ws-1", db)
		idleConnections(t, db, 1)
		done, err := repo.DeleteBeforeIfIdle(ctx, "ws-1", before)
		require.NoError(t, err)
		assert.False(t, done)
		a, b := rows()
		assert.Equal(t, 2, a)
		assert.Equal(t, 2, b, "the old rows are still there")
	})

	t.Run("a pool that is open and has two idle connections: the old hours go, the new stay", func(t *testing.T) {
		idleConnections(t, db, 2)
		done, err := repo.DeleteBeforeIfIdle(ctx, "ws-1", before)
		require.NoError(t, err)
		assert.True(t, done)
		assert.Empty(t, manager.created)
		a, b := rows()
		assert.Equal(t, 1, a)
		assert.Equal(t, 1, b)
	})

	t.Run("a pool with no idle connection is skipped", func(t *testing.T) {
		require.NoError(t, writer.Flush(ctx, "ws-1", domain.SendDecisionBatch{
			Questions: []domain.SendDecisionQuestions{{Hour: old, Moment: 2, Asked: 1}},
		}))
		db.SetMaxIdleConns(0) // every connection that is returned is closed: none is idle
		require.Zero(t, db.Stats().Idle)
		done, err := repo.DeleteBeforeIfIdle(ctx, "ws-1", before)
		require.NoError(t, err)
		assert.False(t, done)
		_, b := rows()
		assert.Equal(t, 2, b, "the old row is still there")
		assert.Empty(t, manager.created)
	})
}
