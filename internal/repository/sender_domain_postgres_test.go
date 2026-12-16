package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/database/schema"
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
	"vendor_info", "state", "state_reason", "state_since", "state_by",
	"warmup_enabled", "warmup_start_cap", "warmup_steps", "warmup_bad_day_cut_pct", "warmup_min_use_pct",
	"warmup_cap", "feedback_source", "provider_shares", "unchecked_share_pct",
	"bounce_stop_enabled", "bounce_stop_threshold_pct", "bounce_stop_today_rate", "bounce_stop_at",
	"bounce_stop_reason", "bounce_stop_changed_by", "bounce_stop_changed_at",
	"updated_at", "updated_by",
}

// senderDomainWarmupDefaults are the values of the warm-up columns of a row nobody has set up:
// the warm-up off, the growth scale and the bounce stop at their defaults, no limit, no
// feedback source, no provider shares of the domain's own.
var senderDomainWarmupDefaults = []driver.Value{false, 500,
	[]byte(`[{"until_day":5,"growth_pct":25},{"until_day":10,"growth_pct":15},{"until_day":14,"growth_pct":10},{"until_day":null,"growth_pct":3}]`),
	25.0, 50.0, nil, nil, nil, nil, nil, 5.0, nil, nil, nil, nil, nil}

func TestSenderDomainRepository_ListAndGet(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	earlier := now.Add(-time.Hour)

	t.Run("a seeded row reads with every warm-up and blocklist field empty", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectQuery(`SELECT domain, daily_cap.+FROM sender_domains ORDER BY domain`).
			WillReturnRows(sqlmock.NewRows(senderDomainTestColumns).
				AddRow(append(append([]driver.Value{"mail.example.com", 480, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, "active", nil, nil, ""}, senderDomainWarmupDefaults...), now, "migration")...))

		records, err := repo.List(ctx, "ws-1")

		require.NoError(t, err)
		require.Len(t, records, 1)
		assert.Equal(t, "mail.example.com", records[0].Domain)
		assert.Equal(t, 480, records[0].DailyCap)
		assert.Nil(t, records[0].WarmupDay)
		assert.Nil(t, records[0].WarmupStatus)
		assert.Nil(t, records[0].BlocklistStatus)
		assert.Empty(t, records[0].VendorInfo)
		assert.Equal(t, "active", records[0].State, "the column's default, read back")
		assert.Nil(t, records[0].StateReason)
		assert.Nil(t, records[0].StateSince)
		assert.Equal(t, "migration", records[0].UpdatedBy)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a written row reads back whole, vendor info as the JSON it was", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectQuery(`FROM sender_domains WHERE domain = \$1`).WithArgs("mail.example.com").
			WillReturnRows(sqlmock.NewRows(senderDomainTestColumns).
				AddRow("mail.example.com", 976, 5, "warming", true, false, now, "clean day", "listed", now, now,
					[]byte(`{"daily_limit":2000}`), "held_manual", "Bird refusing logins, 11 Dec", earlier, "user-7",
					false, 500, []byte(`[{"until_day":5,"growth_pct":25}]`), 25.0, 50.0, 1220.7, nil, nil, nil, true, 5.0, nil, nil, nil, nil, nil, now, "apikey-1"))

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
		assert.Equal(t, "held_manual", record.State)
		require.NotNil(t, record.StateReason)
		assert.Equal(t, "Bird refusing logins, 11 Dec", *record.StateReason)
		require.NotNil(t, record.StateSince)
		assert.Equal(t, earlier, *record.StateSince)
		assert.Equal(t, "user-7", record.StateBy)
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

// A lock on the row, taken inside the transaction, is what makes two writers of different
// fields both land; the statements below pin the shape that does it: the read is FOR UPDATE, the
// write names only the request's fields, the commit follows the write, and a refusal rolls back.
func TestSenderDomainRepository_Patch(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	earlier := now.Add(-time.Hour)
	intPtr := func(v int) *int { return &v }
	strPtr := func(v string) *string { return &v }
	boolPtr := func(v bool) *bool { return &v }

	const lockRead = `(?s)SELECT domain, daily_cap.+FROM sender_domains WHERE domain = \$1 FOR UPDATE`
	held := func(cap int) *sqlmock.Rows {
		day, status := 4, "warming"
		return sqlmock.NewRows(senderDomainTestColumns).
			AddRow(append(append([]driver.Value{"mail.example.com", cap, day, status, true, false, earlier, "clean day", nil, nil, nil, nil, "active", nil, nil, ""}, senderDomainWarmupDefaults...), earlier, "controller")...)
	}

	t.Run("names only the request's fields, under a lock taken first, and commits once", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectBegin()
		expectChangeWho(mock)
		mock.ExpectQuery(lockRead).WithArgs("mail.example.com").WillReturnRows(held(1200))
		mock.ExpectQuery(`UPDATE sender_domains SET daily_cap = \$2, updated_at = \$3, updated_by = \$4 WHERE domain = \$1 RETURNING domain`).
			WithArgs("mail.example.com", 1300, now, "user-1").
			WillReturnRows(held(1300))
		mock.ExpectCommit()

		before, after, _, err := repo.Patch(ctx, "ws-1", &domain.UpdateSenderDomainRequest{
			WorkspaceID: "ws-1", Domain: "Mail.Example.com", DailyCap: intPtr(1300),
		}, domain.DefaultCancelOnReleaseRule(), now, "user-1")

		require.NoError(t, err)
		require.NotNil(t, before)
		assert.Equal(t, 1200, before.DailyCap, "what the lock found, for the audit log")
		assert.Equal(t, 1300, after.DailyCap)
		require.NotNil(t, after.WarmupStatus)
		assert.Equal(t, "warming", *after.WarmupStatus, "a field the request did not name is the committed one")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("every field the request names is set, in one statement, and no other", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectBegin()
		expectChangeWho(mock)
		mock.ExpectQuery(lockRead).WillReturnRows(held(1200))
		mock.ExpectQuery(`UPDATE sender_domains SET daily_cap = \$2, warmup_day = \$3, warmup_status = \$4, warmup_gates_enabled = \$5, warmup_hold = \$6, `+
			`warmup_start_date = \$7, last_reason = \$8, blocklist_status = \$9, blocklist_since = \$10, blocklist_checked_at = \$11, `+
			`state = \$12, state_reason = \$13, state_since = \$14, state_by = \$15, vendor_info = \$16, `+
			`updated_at = \$17, updated_by = \$18 WHERE domain = \$1 RETURNING`).
			WithArgs("mail.example.com", 976, 5, "held", false, true, earlier, "bounce rate 3%", "listed", earlier, now,
				// The request's own state is written whole with the verdict beside it: a listing
				// never overwrites a hold another holder made, so the manual hold the request
				// names stands, with its reason, and the listing's hold waits underneath it.
				"held_manual", "Bird refusing logins", now, "key-1", []byte(`{"a":1}`), now, "key-1").
			WillReturnRows(held(976))
		mock.ExpectCommit()

		_, _, _, err := repo.Patch(ctx, "ws-1", &domain.UpdateSenderDomainRequest{
			WorkspaceID: "ws-1", Domain: "mail.example.com",
			DailyCap: intPtr(976), WarmupDay: intPtr(5), WarmupStatus: strPtr("held"),
			WarmupGatesEnabled: boolPtr(false), WarmupHold: boolPtr(true), WarmupStartDate: &earlier,
			LastReason: strPtr("  bounce rate 3% "), BlocklistStatus: strPtr("listed"),
			BlocklistSince: &earlier, BlocklistCheckedAt: &now, VendorInfo: json.RawMessage(`{"a":1}`),
			State: strPtr("held_manual"), StateReason: strPtr(" Bird refusing logins "),
		}, domain.DefaultCancelOnReleaseRule(),
			now, "key-1")

		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a request naming nothing still stamps who wrote and when, and writes no field", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectBegin()
		expectChangeWho(mock)
		mock.ExpectQuery(lockRead).WillReturnRows(held(1200))
		mock.ExpectQuery(`UPDATE sender_domains SET updated_at = \$2, updated_by = \$3 WHERE domain = \$1`).
			WithArgs("mail.example.com", now, "user-1").WillReturnRows(held(1200))
		mock.ExpectCommit()

		_, _, _, err := repo.Patch(ctx, "ws-1", &domain.UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: "mail.example.com"}, domain.DefaultCancelOnReleaseRule(), now, "user-1")

		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a domain with no record is created at the seed cap in the same transaction", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectBegin()
		expectChangeWho(mock)
		mock.ExpectQuery(lockRead).WillReturnError(sql.ErrNoRows)
		mock.ExpectExec(`INSERT INTO sender_domains \(domain, daily_cap, updated_at, updated_by\)\s+VALUES \(\$1, \$2, \$3, \$4\)\s+ON CONFLICT \(domain\) DO NOTHING`).
			WithArgs("mail.example.com", 480, now, "user-1").WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`UPDATE sender_domains SET warmup_hold = \$2, updated_at`).
			WithArgs("mail.example.com", true, now, "user-1").WillReturnRows(held(480))
		mock.ExpectCommit()

		before, after, _, err := repo.Patch(ctx, "ws-1", &domain.UpdateSenderDomainRequest{
			WorkspaceID: "ws-1", Domain: "mail.example.com", WarmupHold: boolPtr(true),
		}, domain.DefaultCancelOnReleaseRule(), now, "user-1")

		require.NoError(t, err)
		assert.Nil(t, before, "there was no record before: the audit says so")
		assert.Equal(t, 480, after.DailyCap)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a row another writer created between the read and the insert is the one that is locked and read", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectBegin()
		expectChangeWho(mock)
		mock.ExpectQuery(lockRead).WillReturnError(sql.ErrNoRows)
		mock.ExpectExec(`INSERT INTO sender_domains .+ON CONFLICT \(domain\) DO NOTHING`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(lockRead).WillReturnRows(held(2000))
		mock.ExpectQuery(`UPDATE sender_domains SET daily_cap = \$2`).WillReturnRows(held(1300))
		mock.ExpectCommit()

		before, after, _, err := repo.Patch(ctx, "ws-1", &domain.UpdateSenderDomainRequest{
			WorkspaceID: "ws-1", Domain: "mail.example.com", DailyCap: intPtr(1300),
		}, domain.DefaultCancelOnReleaseRule(), now, "user-1")

		require.NoError(t, err)
		require.NotNil(t, before, "the record the other writer committed")
		assert.Equal(t, 2000, before.DailyCap)
		assert.Equal(t, 1300, after.DailyCap)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a cap over the warm-up target is refused under the lock and rolls everything back", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectBegin()
		expectChangeWho(mock)
		mock.ExpectQuery(lockRead).WillReturnError(sql.ErrNoRows)
		mock.ExpectExec(`INSERT INTO sender_domains`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectRollback()

		_, _, _, err := repo.Patch(ctx, "ws-1", &domain.UpdateSenderDomainRequest{
			WorkspaceID: "ws-1", Domain: "mail.example.com",
			DailyCap: intPtr(9096), WarmupStatus: strPtr("warming"), WarmupTargetCap: intPtr(9095),
		}, domain.DefaultCancelOnReleaseRule(), now, "user-1")

		var validation domain.ValidationError
		require.ErrorAs(t, err, &validation, "the caller's error, not a failure of the write")
		assert.Contains(t, err.Error(), "warm-up target 9095")
		require.NoError(t, mock.ExpectationsWereMet(), "no UPDATE, no COMMIT: the row the refusal created is rolled back")
	})

	t.Run("the target is checked against the record the lock found, not the request alone", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectBegin()
		expectChangeWho(mock)
		mock.ExpectQuery(lockRead).WillReturnRows(held(1200)) // already warming
		mock.ExpectRollback()

		_, _, _, err := repo.Patch(ctx, "ws-1", &domain.UpdateSenderDomainRequest{
			WorkspaceID: "ws-1", Domain: "mail.example.com", DailyCap: intPtr(9096), WarmupTargetCap: intPtr(9095),
		}, domain.DefaultCancelOnReleaseRule(), now, "user-1")

		assert.ErrorContains(t, err, "warm-up target 9095")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a failed write rolls back and is wrapped", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectBegin()
		expectChangeWho(mock)
		mock.ExpectQuery(lockRead).WillReturnRows(held(1200))
		mock.ExpectQuery(`UPDATE sender_domains`).WillReturnError(errors.New("boom"))
		mock.ExpectRollback()

		_, _, _, err := repo.Patch(ctx, "ws-1", &domain.UpdateSenderDomainRequest{
			WorkspaceID: "ws-1", Domain: "mail.example.com", DailyCap: intPtr(1300),
		}, domain.DefaultCancelOnReleaseRule(), now, "user-1")

		assert.ErrorContains(t, err, "failed to update the sender domain")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a failed read rolls back and is wrapped", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectBegin()
		expectChangeWho(mock)
		mock.ExpectQuery(lockRead).WillReturnError(errors.New("boom"))
		mock.ExpectRollback()

		_, _, _, err := repo.Patch(ctx, "ws-1", &domain.UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: "mail.example.com"}, domain.DefaultCancelOnReleaseRule(), now, "user-1")

		assert.ErrorContains(t, err, "failed to read the sender domain for update")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a failed commit is an error, not a success", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectBegin()
		expectChangeWho(mock)
		mock.ExpectQuery(lockRead).WillReturnRows(held(1200))
		mock.ExpectQuery(`UPDATE sender_domains`).WillReturnRows(held(1300))
		mock.ExpectCommit().WillReturnError(errors.New("boom"))

		_, _, _, err := repo.Patch(ctx, "ws-1", &domain.UpdateSenderDomainRequest{
			WorkspaceID: "ws-1", Domain: "mail.example.com", DailyCap: intPtr(1300),
		}, domain.DefaultCancelOnReleaseRule(), now, "user-1")

		assert.ErrorContains(t, err, "failed to commit the sender domain update")
	})
}

func TestSenderDomainRepository_DailyCaps(t *testing.T) {
	ctx := context.Background()

	t.Run("answers the cap of every domain with a record, by domain", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectQuery(`(?s)SELECT domain, CASE WHEN warmup_enabled.+AS daily_cap FROM sender_domains`).
			WillReturnRows(sqlmock.NewRows([]string{"domain", "daily_cap"}).
				AddRow("a.example.com", 2).AddRow("B.Example.com", 0))

		caps, err := repo.DailyCaps(ctx, "ws-1")

		require.NoError(t, err)
		assert.Equal(t, map[string]int{"a.example.com": 2, "b.example.com": 0}, caps,
			"keyed the way the worker reads a From domain, whoever wrote the key")
	})

	t.Run("an error is an error, never an empty answer the worker would read as no caps", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectQuery(`(?s)SELECT domain, CASE WHEN warmup_enabled.+AS daily_cap FROM sender_domains`).WillReturnError(errors.New("boom"))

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

	t.Run("groups by the same reading of the From domain as the seed and the fetch", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		mock.ExpectQuery(`(?s)SELECT ` + regexp.QuoteMeta(senderDomainOfSQL("channel_options->>'from_address'")) + ` AS sender_domain`).
			WithArgs(since).
			WillReturnRows(sqlmock.NewRows([]string{"sender_domain", "sent", "delivered", "deferred", "bounced"}))

		_, err := repo.StatsSince(ctx, "ws-1", since)

		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("the reading is the last at-sign, never the second", func(t *testing.T) {
		assert.NotContains(t, senderDomainOfSQL("x"), "split_part", "split_part(.., '@', 2) cuts a quoted local part's own at-sign")
		assert.Contains(t, senderDomainOfSQL("x"), `'@([^@]*)$'`)
		assert.Contains(t, schema.EmailQueueSenderDomainColumn, senderDomainOfSQL("payload->>'from_address'"),
			"the queue's sender_domain column is generated by the same reading, so the fetch reads it the same way")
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
			WillReturnRows(sqlmock.NewRows([]string{"sender_domain", "contact_email", "sent_at", "unchecked"}).
				AddRow("a.example.com", "x@outlook.com", first, false).AddRow("b.example.com", "y@example.org", first, false).
				AddRow("a.example.com", "z@outlook.com", second, false))

		times, err := repo.SendTimesSince(ctx, "ws-1", []string{"a.example.com", "b.example.com"}, since)

		require.NoError(t, err)
		assert.Equal(t, map[string]domain.DomainSends{
			"a.example.com": {ByGroup: map[domain.DestinationGroup][]time.Time{domain.DestinationGroupMicrosoft: {first, second}}},
			"b.example.com": {ByGroup: map[domain.DestinationGroup][]time.Time{domain.DestinationGroupOther: {first}}},
		}, times)
	})

	t.Run("counts the messages of the queue only, by the one reading of the From domain", func(t *testing.T) {
		repo, mock := setupSenderDomainRepo(t)
		// What the throttle charges is a queue send: a broadcast's or an automation's. A
		// transactional or other direct send has a history row and was never a place it held.
		mock.ExpectQuery(`(?s)AND \(broadcast_id IS NOT NULL OR automation_id IS NOT NULL\)\s+AND `+
			regexp.QuoteMeta(senderDomainOfSQL("channel_options->>'from_address'"))+` = ANY\(\$2\)`).
			WithArgs(since, pq.Array([]string{"a.example.com"})).
			WillReturnRows(sqlmock.NewRows([]string{"sender_domain", "contact_email", "sent_at"}))

		_, err := repo.SendTimesSince(ctx, "ws-1", []string{" A.Example.com "}, since)

		require.NoError(t, err, "and the names asked for are read the way the keys are stored")
		require.NoError(t, mock.ExpectationsWereMet())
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
