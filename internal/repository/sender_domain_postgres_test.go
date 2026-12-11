package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupSenderDomainRepo(t *testing.T) (*SenderDomainRepository, sqlmock.Sqlmock) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), "ws-1").Return(db, nil).AnyTimes()
	return NewSenderDomainRepository(workspaceRepo), mock
}

var senderDomainTestColumns = []string{
	"domain", "daily_cap", "warmup_day", "warmup_status", "warmup_gates_enabled", "warmup_hold",
	"warmup_start_date", "last_reason", "blocklist_status", "blocklist_since", "blocklist_checked_at",
	"vendor_info", "updated_at", "updated_by",
}

func TestSenderDomainRepository_ListAndGet(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)

	t.Run("a seeded row reads with every warm-up and blocklist field empty", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectQuery(`SELECT domain, daily_cap.+FROM sender_domains ORDER BY domain`).
			WillReturnRows(sqlmock.NewRows(senderDomainTestColumns).
				AddRow("mail.example.com", 480, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, now, "migration"))

		records, err := repo.List(ctx, "ws-1")

		require.NoError(t, err)
		require.Len(t, records, 1)
		assert.Equal(t, "mail.example.com", records[0].Domain)
		assert.Equal(t, 480, records[0].DailyCap)
		assert.Nil(t, records[0].WarmupDay)
		assert.Nil(t, records[0].WarmupStatus)
		assert.Nil(t, records[0].BlocklistStatus)
		assert.Empty(t, records[0].VendorInfo)
		assert.Equal(t, "migration", records[0].UpdatedBy)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a written row reads back whole, vendor info as the JSON it was", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectQuery(`FROM sender_domains WHERE domain = \$1`).WithArgs("mail.example.com").
			WillReturnRows(sqlmock.NewRows(senderDomainTestColumns).
				AddRow("mail.example.com", 976, 5, "warming", true, false, now, "clean day", "listed", now, now,
					[]byte(`{"daily_limit":2000}`), now, "apikey-1"))

		record, err := repo.Get(ctx, "ws-1", "mail.example.com")

		require.NoError(t, err)
		require.NotNil(t, record)
		assert.Equal(t, 976, record.DailyCap)
		require.NotNil(t, record.WarmupDay)
		assert.Equal(t, 5, *record.WarmupDay)
		assert.Equal(t, "warming", *record.WarmupStatus)
		assert.True(t, *record.WarmupGatesEnabled)
		assert.False(t, *record.WarmupHold)
		assert.Equal(t, "listed", *record.BlocklistStatus)
		assert.JSONEq(t, `{"daily_limit":2000}`, string(record.VendorInfo))
	})

	t.Run("a domain with no row is nil, not an error", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectQuery(`FROM sender_domains WHERE domain = \$1`).WithArgs("none.example.com").
			WillReturnError(sql.ErrNoRows)

		record, err := repo.Get(ctx, "ws-1", "none.example.com")

		require.NoError(t, err)
		assert.Nil(t, record)
	})

	t.Run("a database error is wrapped", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectQuery(`FROM sender_domains ORDER BY domain`).WillReturnError(errors.New("boom"))
		_, err := repo.List(ctx, "ws-1")
		assert.ErrorContains(t, err, "failed to list sender domains")

		mock.ExpectQuery(`FROM sender_domains WHERE domain = \$1`).WillReturnError(errors.New("boom"))
		_, err = repo.Get(ctx, "ws-1", "mail.example.com")
		assert.ErrorContains(t, err, "failed to get the sender domain")
	})
}

func TestSenderDomainRepository_Upsert(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)

	t.Run("writes every column, one row per domain", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		day, status, gates := 5, "warming", true
		record := &domain.SenderDomain{
			Domain: "mail.example.com", DailyCap: 976, WarmupDay: &day, WarmupStatus: &status,
			WarmupGatesEnabled: &gates, VendorInfo: json.RawMessage(`{"a":1}`), UpdatedAt: now, UpdatedBy: "user-1",
		}
		mock.ExpectExec(`INSERT INTO sender_domains.+ON CONFLICT \(domain\) DO UPDATE SET`).
			WithArgs("mail.example.com", 976, &day, &status, &gates, nil, nil, nil, nil, nil, nil,
				[]byte(`{"a":1}`), now, "user-1").
			WillReturnResult(sqlmock.NewResult(0, 1))

		require.NoError(t, repo.Upsert(ctx, "ws-1", record))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a record with no vendor info writes NULL, never an empty JSON", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectExec(`INSERT INTO sender_domains`).
			WithArgs("mail.example.com", 480, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, now, "migration").
			WillReturnResult(sqlmock.NewResult(0, 1))

		require.NoError(t, repo.Upsert(ctx, "ws-1", &domain.SenderDomain{
			Domain: "mail.example.com", DailyCap: 480, UpdatedAt: now, UpdatedBy: "migration",
		}))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a database error is wrapped", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectExec(`INSERT INTO sender_domains`).WillReturnError(errors.New("boom"))

		err := repo.Upsert(ctx, "ws-1", &domain.SenderDomain{Domain: "mail.example.com", UpdatedAt: now})

		assert.ErrorContains(t, err, "failed to upsert the sender domain")
	})
}

func TestSenderDomainRepository_DailyCaps(t *testing.T) {
	ctx := context.Background()

	t.Run("answers the cap of every domain with a record, by domain", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectQuery(`SELECT domain, daily_cap FROM sender_domains`).
			WillReturnRows(sqlmock.NewRows([]string{"domain", "daily_cap"}).
				AddRow("a.example.com", 2).AddRow("B.Example.com", 0))

		caps, err := repo.DailyCaps(ctx, "ws-1")

		require.NoError(t, err)
		assert.Equal(t, map[string]int{"a.example.com": 2, "b.example.com": 0}, caps,
			"keyed the way the worker reads a From domain, whoever wrote the key")
	})

	t.Run("an error is an error, never an empty answer the worker would read as no caps", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectQuery(`SELECT domain, daily_cap FROM sender_domains`).WillReturnError(errors.New("boom"))

		caps, err := repo.DailyCaps(ctx, "ws-1")

		assert.Nil(t, caps)
		assert.ErrorContains(t, err, "failed to read the sender domain caps")
	})
}

func TestSenderDomainRepository_StatsSince(t *testing.T) {
	ctx := context.Background()
	since := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)

	t.Run("one pass over the day behind, grouped by the From domain", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectQuery(`(?s)FROM message_history\s+WHERE sent_at >= \$1\s+AND channel = 'email'.+GROUP BY sender_domain`).
			WithArgs(since).
			WillReturnRows(sqlmock.NewRows([]string{"sender_domain", "sent", "delivered", "deferred", "bounced"}).
				AddRow("mail.example.com", 100, 90, 6, 4))

		stats, err := repo.StatsSince(ctx, "ws-1", since)

		require.NoError(t, err)
		assert.Equal(t, domain.SenderDomainStats{Sent: 100, Delivered: 90, Deferred: 6, Bounced: 4}, stats["mail.example.com"])
	})

	t.Run("the deferral pattern has no backslash for a Go raw string and PostgreSQL to read differently", func(t *testing.T) {
		assert.NotContains(t, senderDomainDeferralPattern, `\`)
	})

	t.Run("a database error is wrapped", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectQuery(`FROM message_history`).WillReturnError(errors.New("boom"))

		_, err := repo.StatsSince(ctx, "ws-1", since)

		assert.ErrorContains(t, err, "failed to read the sender domain stats")
	})
}

func TestSenderDomainRepository_PoolUsers(t *testing.T) {
	ctx := context.Background()

	t.Run("one entry per broadcast or automation, with the senders of its pool in order", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectQuery(`(?s)FROM broadcasts b.+UNION ALL.+FROM automations a`).
			WillReturnRows(sqlmock.NewRows([]string{"kind", "id", "name", "sender_id"}).
				AddRow("automation", "a1", "Welcome", "s1").
				AddRow("automation", "a1", "Welcome", "s2").
				AddRow("broadcast", "b1", "Newsletter", "s1").
				AddRow("broadcast", "b2", "Promo", nil))

		users, err := repo.PoolUsers(ctx, "ws-1")

		require.NoError(t, err)
		assert.Equal(t, []domain.SenderPoolUser{
			{Kind: "automation", ID: "a1", Name: "Welcome", SenderIDs: []string{"s1", "s2"}},
			{Kind: "broadcast", ID: "b1", Name: "Newsletter", SenderIDs: []string{"s1"}},
		}, users, "a pool entry with no sender id is left out")
	})

	t.Run("only broadcasts still to send and automations not deleted are read", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectQuery(`(?s)b\.status NOT IN \('processed', 'cancelled', 'failed'\).+a\.deleted_at IS NULL AND n ->> 'type' = 'email'`).
			WillReturnRows(sqlmock.NewRows([]string{"kind", "id", "name", "sender_id"}))

		users, err := repo.PoolUsers(ctx, "ws-1")

		require.NoError(t, err)
		assert.Empty(t, users)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a database error is wrapped", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectQuery(`FROM broadcasts b`).WillReturnError(errors.New("boom"))

		_, err := repo.PoolUsers(ctx, "ws-1")

		assert.ErrorContains(t, err, "failed to read the sender pools")
	})
}

func TestSenderDomainRepository_SendTimesSince(t *testing.T) {
	ctx := context.Background()
	since := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	first := since.Add(time.Hour)
	second := since.Add(2 * time.Hour)

	t.Run("the sends of the named domains, oldest first, by domain", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectQuery(`(?s)FROM message_history\s+WHERE sent_at >= \$1.+= ANY\(\$2\)\s+ORDER BY sent_at`).
			WithArgs(since, pq.Array([]string{"a.example.com", "b.example.com"})).
			WillReturnRows(sqlmock.NewRows([]string{"sender_domain", "sent_at"}).
				AddRow("a.example.com", first).AddRow("b.example.com", first).AddRow("a.example.com", second))

		times, err := repo.SendTimesSince(ctx, "ws-1", []string{"a.example.com", "b.example.com"}, since)

		require.NoError(t, err)
		assert.Equal(t, map[string][]time.Time{
			"a.example.com": {first, second},
			"b.example.com": {first},
		}, times)
	})

	t.Run("no domain is no query", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)

		times, err := repo.SendTimesSince(ctx, "ws-1", nil, since)

		require.NoError(t, err)
		assert.Empty(t, times)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a database error is wrapped", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectQuery(`FROM message_history`).WillReturnError(errors.New("boom"))

		_, err := repo.SendTimesSince(ctx, "ws-1", []string{"a.example.com"}, since)

		assert.ErrorContains(t, err, "failed to read the sender domain sends")
	})
}
