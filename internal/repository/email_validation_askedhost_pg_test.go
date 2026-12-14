package repository

// Round 3, C1: an answer of the old address does not count for the new one. A check is in flight at a server's old address in one process while
// another process sees the new address and runs ForgetAddress; the answer then commits under the server. Another address is another sender: what
// the old one taught is nothing of the new one's. The decision of a check carries the address it was asked at (WithAskedHost) and the row says
// which address it last asked through (asked_host): where they differ a refusal writes no wait, no count and no confirmation, and the good answers
// and the controls do nothing. Real PostgreSQL (NOTIFUSE_TEST_PG_DSN).

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	oldAddress = "https://old.example:443"
	newAddress = "https://new.example:443"
)

type askedHostBed struct {
	t    *testing.T
	repo domain.EmailValidationRepository
	db   *sql.DB
	job  string
	ids  []int64
	at   time.Time
}

// newAskedHostBed is a job with five rows and server 2's row, which another process has seen with its new address (asked_host).
func newAskedHostBed(t *testing.T) *askedHostBed {
	t.Helper()
	repo, db := newEmailValidationPG(t)
	b := &askedHostBed{t: t, repo: repo, db: db, at: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)}
	b.job = evCreate(t, repo, domain.EmailValidationJobUpload, "j", evRows("a", 5, false)).ID
	rows, err := db.Query(`SELECT id FROM email_validation_rows WHERE job_id = $1 ORDER BY row_number`, b.job)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var id int64
		require.NoError(t, rows.Scan(&id))
		b.ids = append(b.ids, id)
	}
	require.NoError(t, repo.ForServer(2).EnsureServer(context.Background(), evWorkspace))
	b.exec(`UPDATE email_validation_state SET asked_host = $1 WHERE id = 2`, newAddress)
	return b
}

func (b *askedHostBed) exec(query string, args ...any) {
	b.t.Helper()
	_, err := b.db.Exec(query, args...)
	require.NoError(b.t, err)
}

// counters makes the job's stored counters its rows' own.
func (b *askedHostBed) counters() {
	b.t.Helper()
	b.exec(`UPDATE email_validation_jobs j SET state = 'running',
		n_staged = (SELECT COUNT(*) FROM email_validation_rows r WHERE r.job_id = j.id AND r.state = 'staged'),
		n_waiting = (SELECT COUNT(*) FROM email_validation_rows r WHERE r.job_id = j.id AND r.state = 'waiting'),
		n_retry = (SELECT COUNT(*) FROM email_validation_rows r WHERE r.job_id = j.id AND r.state = 'retry'),
		pending_groups = (SELECT COALESCE(jsonb_object_agg(g, n), '{}'::jsonb) FROM (SELECT COALESCE(r.provider_group, 'other') AS g, COUNT(*) AS n
			FROM email_validation_rows r WHERE r.job_id = j.id AND r.state IN ('staged', 'waiting', 'retry') GROUP BY 1) x) WHERE j.id = $1`, b.job)
}

func (b *askedHostBed) rowText(id int64) string {
	b.t.Helper()
	var text string
	require.NoError(b.t, b.db.QueryRow(`SELECT to_jsonb(r)::text FROM email_validation_rows r WHERE id = $1`, id).Scan(&text))
	return text
}

func (b *askedHostBed) stateText(server int) string {
	b.t.Helper()
	var text string
	require.NoError(b.t, b.db.QueryRow(`SELECT to_jsonb(s)::text FROM email_validation_state s WHERE id = $1`, server).Scan(&text))
	return text
}

func (b *askedHostBed) streak() (streak int, stopped bool) {
	b.t.Helper()
	require.NoError(b.t, b.db.QueryRow(`SELECT mail_invalid_streak, mail_stopped FROM email_validation_state WHERE id = 2`).Scan(&streak, &stopped))
	return streak, stopped
}

// claimAndDecide claims the next waiting or due row of the port-25 lane for server 2, through a repository whose writes were asked at the host, and
// answers with the refusal.
func (b *askedHostBed) claimAndDecide(host string) {
	b.t.Helper()
	found, err := b.repo.ForServer(2).WithAskedHost(host).ProcessNextProbe(context.Background(), evWorkspace, b.at, domain.EmailValidationLanePort25, nil,
		func(row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
			d := refusalDecision(2, b.at)
			d.Lane = domain.EmailValidationLanePort25
			return d, nil
		})
	require.NoError(b.t, err)
	require.True(b.t, found, "a row was claimed")
}

func TestEmailValidationRepo_ARefusalOfACheckAskedAtTheOldAddressCountsForNothing(t *testing.T) {
	// A first refusal: the row stays an ordinary waiting row, no wait, no count, no stop, no try.
	b := newAskedHostBed(t)
	b.exec(`UPDATE email_validation_rows SET state = 'waiting', lane = 'port25', provider_group = 'microsoft' WHERE id = $1`, b.ids[0])
	b.counters()
	before := b.rowText(b.ids[0])
	stateBefore := b.stateText(2)
	b.claimAndDecide(oldAddress)
	var state, reason, lastError sql.NullString
	var attempts int
	require.NoError(t, b.db.QueryRow(`SELECT state, reason_code, last_error, attempts FROM email_validation_rows WHERE id = $1`, b.ids[0]).Scan(&state, &reason, &lastError, &attempts))
	assert.Equal(t, "waiting", state.String, "an ordinary waiting row")
	assert.False(t, reason.Valid, "no wait: no marker")
	assert.Equal(t, 0, attempts, "no try used")
	assert.Contains(t, lastError.String, "address changed", "the row says why, without an address")
	assert.NotContains(t, lastError.String, "example")
	streak, stopped := b.streak()
	assert.Zero(t, streak, "no count")
	assert.False(t, stopped, "no stop, though the limit was one")
	assert.NotEqual(t, before, b.rowText(b.ids[0]), "only the last error is written")
	b.exec(`UPDATE email_validation_rows SET last_error = NULL WHERE id = $1`, b.ids[0])
	assert.Equal(t, before, b.rowText(b.ids[0]), "and nothing else about the row")
	assert.Equal(t, stateBefore, b.stateText(2), "the server's row is as it was")
	assertCountersMatchRows(t, b.repo, b.job)

	// The same refusal asked at the address the row last asked through counts, as it always did.
	b.claimAndDecide(newAddress)
	require.NoError(t, b.db.QueryRow(`SELECT state, reason_code FROM email_validation_rows WHERE id = $1`, b.ids[0]).Scan(&state, &reason))
	assert.Equal(t, "waiting", state.String)
	assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, reason.String, "a wait")
	streak, stopped = b.streak()
	assert.True(t, stopped, "and its count reached the limit of one")
	_ = streak
}

func TestEmailValidationRepo_ASecondRefusalOfACheckAskedAtTheOldAddressLeavesTheSecondCheckWithItsNote(t *testing.T) {
	b := newAskedHostBed(t)
	due := b.at.Add(-time.Minute)
	b.exec(`UPDATE email_validation_rows SET state = 'retry', lane = 'port25', provider_group = 'microsoft', reason_code = $2, first_server = 1, attempts = 1, retry_at = $3 WHERE id = $1`,
		b.ids[1], domain.EmailValidationReasonMSInvalidOnce, due)
	b.counters()
	before := b.rowText(b.ids[1])
	b.claimAndDecide(oldAddress)
	b.exec(`UPDATE email_validation_rows SET last_error = NULL WHERE id = $1`, b.ids[1])
	assert.Equal(t, before, b.rowText(b.ids[1]), "a second check stays a second check with its note, its try and its time: nothing is used")
	streak, stopped := b.streak()
	assert.Zero(t, streak)
	assert.False(t, stopped)
	assertCountersMatchRows(t, b.repo, b.job)
}

func TestEmailValidationRepo_AGoodAnswerOrAControlAskedAtTheOldAddressDoesNothing(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	for name, host := range map[string]string{"the old address": oldAddress} {
		t.Run(name, func(t *testing.T) {
			b := newAskedHostBed(t)
			stale := b.repo.ForServer(2).WithAskedHost(host)
			// People who wait for a good answer of server 2, and the first refusal of a proving mailbox.
			for _, id := range b.ids[:2] {
				b.exec(`UPDATE email_validation_rows SET state = 'waiting', lane = 'ms_mail', provider_group = 'microsoft', reason_code = $2, server = 2, retry_at = $3 WHERE id = $1`,
					id, domain.EmailValidationReasonMSInvalidWaiting, at.Add(10*time.Minute))
			}
			b.counters()
			b.exec(`UPDATE email_validation_state SET mail_proof_pending = TRUE, mail_invalid_streak = 3 WHERE id = 2`)
			before := b.stateText(2)
			rowsBefore := []string{b.rowText(b.ids[0]), b.rowText(b.ids[1])}

			confirmed, err := stale.ConfirmMailInvalid(ctx, evWorkspace, at)
			require.NoError(t, err)
			assert.Zero(t, confirmed, "a good answer of the old address confirms nobody")
			released, rejectedBefore, err := stale.ReleaseMailInvalidAfterProof(ctx, evWorkspace, at)
			require.NoError(t, err)
			assert.Zero(t, released+rejectedBefore, "nor does a proof asked at the old address release anybody")
			require.NoError(t, stale.RecordMailControl(ctx, evWorkspace, domain.EmailValidationControlGood, at))
			require.NoError(t, stale.RecordHotmailControlGood(ctx, evWorkspace, at))
			require.NoError(t, stale.RecordCanary(ctx, evWorkspace, at, true))
			assert.Equal(t, before, b.stateText(2), "the controls say nothing of the new address: the server's row is exactly as it was")
			assert.Equal(t, rowsBefore, []string{b.rowText(b.ids[0]), b.rowText(b.ids[1])}, "and so are the rows")

			// The same calls through the address the row last asked through, and through no address at all, work as they always did.
			good := b.repo.ForServer(2).WithAskedHost(newAddress)
			require.NoError(t, good.RecordCanary(ctx, evWorkspace, at, true))
			require.NoError(t, good.RecordMailControl(ctx, evWorkspace, domain.EmailValidationControlGood, at))
			require.NoError(t, b.repo.ForServer(2).RecordHotmailControlGood(ctx, evWorkspace, at))
			var canaryOK sql.NullBool
			var control, hotmail string
			require.NoError(t, b.db.QueryRow(`SELECT canary_ok, mail_control_state, mail_hotmail_control_state FROM email_validation_state WHERE id = 2`).Scan(&canaryOK, &control, &hotmail))
			assert.True(t, canaryOK.Valid && canaryOK.Bool)
			assert.Equal(t, domain.EmailValidationControlGood, control)
			assert.Equal(t, domain.EmailValidationControlGood, hotmail)
			b.exec(`UPDATE email_validation_state SET mail_proof_pending = FALSE WHERE id = 2`)
			confirmed, err = good.ConfirmMailInvalid(ctx, evWorkspace, at)
			require.NoError(t, err)
			assert.Equal(t, 2, confirmed, "a good answer of the address the row asked through confirms the people who wait")
			b.exec(`UPDATE email_validation_state SET mail_proof_pending = TRUE WHERE id = 2`)
			_, _, err = good.ReleaseMailInvalidAfterProof(ctx, evWorkspace, at)
			require.NoError(t, err)
			var pending bool
			require.NoError(t, b.db.QueryRow(`SELECT mail_proof_pending FROM email_validation_state WHERE id = 2`).Scan(&pending))
			assert.False(t, pending)
		})
	}
	// A row that never asked, and a repository with no address, are never "another".
	b := newAskedHostBed(t)
	b.exec(`UPDATE email_validation_state SET asked_host = NULL WHERE id = 2`)
	require.NoError(t, b.repo.ForServer(2).WithAskedHost(oldAddress).RecordCanary(ctx, evWorkspace, at, true))
	var canaryOK sql.NullBool
	require.NoError(t, b.db.QueryRow(`SELECT canary_ok FROM email_validation_state WHERE id = 2`).Scan(&canaryOK))
	assert.True(t, canaryOK.Valid && canaryOK.Bool, "a row that never asked takes the answer")
}
