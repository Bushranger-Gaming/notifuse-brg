package migrations

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
)

// wayBackDatabase is a throwaway workspace database as several checker servers left it, and the psql
// DSN to run the way-back file on it. The people are named by their row keys, never by an address.
func wayBackDatabase(t *testing.T) (*sql.DB, string) {
	t.Helper()
	dsn := os.Getenv("NOTIFUSE_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("NOTIFUSE_TEST_PG_DSN is not set; skipping the real-PostgreSQL check")
	}
	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })
	name := fmt.Sprintf("way_back_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE DATABASE " + name)
	require.NoError(t, err)
	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	parsed.Path = "/" + name
	workspace := parsed.String()
	db, err := sql.Open("postgres", workspace)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)")
	})
	require.NoError(t, database.InitializeWorkspaceDatabase(db))
	return db, workspace
}

// runWayBack runs the way-back file with psql, as ops does, and answers whether psql was happy.
func runWayBack(t *testing.T, dsn string, giveBack bool) (bool, string) {
	t.Helper()
	if _, err := exec.LookPath("psql"); err != nil {
		t.Skip("psql is not in PATH; skipping the psql run")
	}
	args := []string{"-v", "ON_ERROR_STOP=1"}
	if giveBack {
		args = append(args, "-v", "give_back=1")
	}
	args = append(args, "-f", filepath.Join("email_validation_servers_way_back.sql"), dsn)
	out, err := exec.Command("psql", args...).CombinedOutput()
	return err == nil, string(out)
}

// wayBackRows seeds a mid-job workspace of two checker servers: people who wait on an answer of
// server 2 (the first and the second round of the wait, a note whose time has not come, plain
// rows), a decided row whose server is only history, one refusal of server 1's own, and what both
// servers asked. It answers the row ids by key, so the test names people without an address.
func wayBackRows(t *testing.T, db *sql.DB) (string, map[string]int64) {
	t.Helper()
	var jobID string
	require.NoError(t, db.QueryRow(`INSERT INTO email_validation_jobs (kind, name, state, total, n_waiting, n_retry) VALUES ('upload', 'two servers', 'running', 9, 6, 2) RETURNING id`).Scan(&jobID))
	now := time.Now().UTC()
	at := func(d time.Duration) any { return now.Add(d) }
	seed := []struct {
		key, state, reason string
		server             int
		firstServer        any
		retryAt, checkedAt any
	}{
		{"s2_first_wait", "waiting", "ms_invalid_waiting", 2, nil, at(time.Hour), nil},      // due inside the window the version before confirms in
		{"s2_confirmed", "waiting", "ms_invalid_confirmed", 2, nil, at(time.Hour), nil},     // confirmed by server 2, not decided yet
		{"s2_second_wait", "waiting", "ms_invalid_waiting_again", 2, 1, at(time.Hour), nil}, // a note of server 1, the second no of server 2
		{"s2_second_confirmed", "waiting", "ms_invalid_confirmed_again", 2, 2, at(time.Hour), nil},
		{"s2_note", "retry", "ms_invalid_once", 2, 2, at(36 * time.Hour), nil}, // its time has not come: never moved earlier
		{"s2_plain_wait", "waiting", "", 2, nil, nil, nil},
		{"s2_plain_retry", "retry", "", 2, nil, at(2 * time.Hour), nil},
		{"s2_decided", "rejected", "invalid", 2, nil, nil, at(-time.Hour)}, // decided: its server is only history
		{"s1_first_wait", "waiting", "ms_invalid_waiting", 1, nil, at(time.Hour), nil}, // server 1's own refusal
	}
	ids := map[string]int64{}
	for i, r := range seed {
		var reason any
		if r.reason != "" {
			reason = r.reason
		}
		var id int64
		err := db.QueryRow(`INSERT INTO email_validation_rows (job_id, row_number, email, state, reason_code, retry_at, lane, provider_group, attempts, server, first_server, checked_at)
			VALUES ($1, $2, $3, $4, $5, $6, 'ms_mail', 'microsoft', 1, $7, $8, $9) RETURNING id`,
			jobID, i+1, r.key+"@example.org", r.state, reason, r.retryAt, r.server, r.firstServer, r.checkedAt).Scan(&id)
		ids[r.key] = id
		require.NoError(t, err, r.key)
	}
	// The day's count: row 1 made 7 today and server 2 made 5.
	_, err := db.Exec(`INSERT INTO email_validation_state (id, day, probes_today) VALUES (2, CURRENT_DATE, 5)`)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE email_validation_state SET day = CURRENT_DATE, probes_today = 7 WHERE id = 1`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO email_validation_pace_starts (started_at, lane, provider_group, server) VALUES ($1, 'ms_mail', 'microsoft', 1), ($1, 'port25', 'gmail', 2), ($1, 'port25', 'gmail', 2)`, at(0))
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO email_validation_lane_checks (lane, lane_window, at, answered, second, server) VALUES ('ms_mail', 'a', $1, TRUE, FALSE, 1), ('ms_mail', 'a', $1, FALSE, FALSE, 2), ('ms_mail', 'a', $1, FALSE, TRUE, 2)`, at(0))
	require.NoError(t, err)
	return jobID, ids
}

// reasonOf reads a row's reason code by its id ("" for none).
func reasonOf(t *testing.T, db *sql.DB, id int64) string {
	t.Helper()
	var reason sql.NullString
	require.NoError(t, db.QueryRow(`SELECT reason_code FROM email_validation_rows WHERE id = $1`, id).Scan(&reason))
	return reason.String
}

// The confirmation of a good answer, exactly as the version before runs it (4265ff9b, no server in
// its filters): this is the statement that must not confirm a refusal of server 2 once the way back
// has given its people to server 1.
func oldConfirmMailInvalid(t *testing.T, db *sql.DB, askedAt time.Time) int {
	t.Helper()
	tx, err := db.Begin()
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.Exec(`INSERT INTO email_validation_state (id) VALUES (1) ON CONFLICT (id) DO NOTHING`)
	require.NoError(t, err)
	var resting, pending bool
	require.NoError(t, tx.QueryRow(`UPDATE email_validation_state SET mail_invalid_streak = 0 WHERE id = 1 RETURNING mail_stopped, mail_proof_pending`).Scan(&resting, &pending))
	if resting || pending {
		require.NoError(t, tx.Commit())
		return 0
	}
	res, err := tx.Exec(`
		UPDATE email_validation_rows SET reason_code = CASE reason_code WHEN $2 THEN $3 ELSE $4 END, retry_at = NULL WHERE id IN (
			SELECT r.id FROM email_validation_rows r WHERE r.lane = $1 AND r.state = 'waiting' AND r.reason_code IN ('ms_invalid_waiting', 'ms_invalid_waiting_again') AND r.retry_at > $6 AND r.retry_at <= $5
			ORDER BY r.id FOR UPDATE SKIP LOCKED)`,
		domain.EmailValidationLaneMicrosoftMail, domain.EmailValidationReasonMSInvalidWaiting, domain.EmailValidationReasonMSInvalidConfirmed,
		domain.EmailValidationReasonMSInvalidConfirmedAgain, askedAt.UTC().Add(domain.EmailValidationMailInvalidWait), askedAt.UTC())
	require.NoError(t, err)
	n, err := res.RowsAffected()
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	return int(n)
}

// The way back (CRM lead, 13 Dec): CHECK names the missing step and fails while anything belongs to a
// server other than 1; GIVE BACK does, for every server but 1 at once, what the pass of a server that
// can ask does (R10); after it the CHECK passes; twice is the same as once; and the version before's
// own confirmation, run against the result, confirms nobody by a server 1 answer for a refusal of
// server 2, everybody ends decided, and the job's counters add up.
func TestWayBack_GiveBackThenCheck(t *testing.T) {
	db, dsn := wayBackDatabase(t)
	jobID, ids := wayBackRows(t, db)

	// The trap, on a twin that does not go back: the version before's confirmation confirms a
	// refusal of server 2 by a server 1 answer, which the rules of several servers do not allow.
	twin, _ := wayBackDatabase(t)
	_, twinIDs := wayBackRows(t, twin)
	confirmed := oldConfirmMailInvalid(t, twin, time.Now().UTC())
	assert.Greater(t, confirmed, 0, "the version before confirms refusals it can not tell apart")
	assert.Equal(t, domain.EmailValidationReasonMSInvalidConfirmed, reasonOf(t, twin, twinIDs["s2_first_wait"]),
		"the trap: a refusal of server 2 is confirmed by a server 1 answer")

	// CHECK: what still belongs to a server other than 1, named, and a failure.
	ok, out := runWayBack(t, dsn, false)
	assert.False(t, ok, "the CHECK fails while people wait on server 2")
	assert.Contains(t, out, "not safe to go back")
	assert.Contains(t, out, "give_back=1", "the missing step is named")

	// GIVE BACK.
	ok, out = runWayBack(t, dsn, true)
	require.True(t, ok, out)
	assert.NotContains(t, out, "@", "counts only, never an address")

	type row struct {
		state, reason string
		server        int
		firstServer   sql.NullInt64
		retryAt       sql.NullTime
	}
	read := func(key string) row {
		var r row
		require.NoError(t, db.QueryRow(`SELECT state, COALESCE(reason_code, ''), server, first_server, retry_at FROM email_validation_rows WHERE id = $1`, ids[key]).
			Scan(&r.state, &r.reason, &r.server, &r.firstServer, &r.retryAt))
		return r
	}
	// The first waits and the first confirmations: ordinary waiting rows again.
	for _, key := range []string{"s2_first_wait", "s2_confirmed"} {
		r := read(key)
		assert.Equal(t, "waiting", r.state, key)
		assert.Empty(t, r.reason, key)
		assert.False(t, r.retryAt.Valid, key)
		assert.Equal(t, 1, r.server, key)
	}
	// The second waits and second confirmations: second checks again with their note, due now, the note server 1's.
	for _, key := range []string{"s2_second_wait", "s2_second_confirmed"} {
		r := read(key)
		assert.Equal(t, "retry", r.state, key)
		assert.Equal(t, domain.EmailValidationReasonMSInvalidOnce, r.reason, key)
		assert.Equal(t, 1, r.server, key)
		assert.True(t, r.firstServer.Valid, key)
		assert.EqualValues(t, 1, r.firstServer.Int64, key)
		if r.retryAt.Valid {
			assert.LessOrEqual(t, r.retryAt.Time.Unix(), time.Now().Unix()+5, key+": due now")
		}
	}
	// The note whose time has not come stays a note at its own time, and is server 1's now.
	r := read("s2_note")
	assert.Equal(t, "retry", r.state)
	assert.Equal(t, domain.EmailValidationReasonMSInvalidOnce, r.reason)
	assert.True(t, r.retryAt.Valid)
	assert.Greater(t, r.retryAt.Time, time.Now().Add(30*time.Hour), "no note is moved earlier")
	assert.Equal(t, 1, r.server)
	assert.EqualValues(t, 1, r.firstServer.Int64)
	// Plain undecided rows are server 1's to ask; a decided row's server is only history.
	assert.Equal(t, 1, read("s2_plain_wait").server)
	assert.Equal(t, 1, read("s2_plain_retry").server)
	assert.Equal(t, 2, read("s2_decided").server, "a decided row does not change")
	// Server 1's own refusal is untouched.
	r = read("s1_first_wait")
	assert.Equal(t, "waiting", r.state)
	assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, r.reason)
	assert.True(t, r.retryAt.Valid, "no wait of server 1's own is moved")
	// The job's counters moved with the rows.
	var waiting, retry int
	require.NoError(t, db.QueryRow(`SELECT n_waiting, n_retry FROM email_validation_jobs WHERE id = $1`, jobID).Scan(&waiting, &retry))
	assert.Equal(t, 4, waiting, "the first waits and the plain waits of both servers")
	assert.Equal(t, 4, retry, "the second checks, the note and the plain retry")
	var rowsWaiting, rowsRetry int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FILTER (WHERE state = 'waiting'), COUNT(*) FILTER (WHERE state = 'retry') FROM email_validation_rows WHERE job_id = $1`, jobID).Scan(&rowsWaiting, &rowsRetry))
	assert.Equal(t, waiting, rowsWaiting, "the counters say what the rows say")
	assert.Equal(t, retry, rowsRetry, "the counters say what the rows say")
	// What the other servers asked is gone; server 1's own stays.
	var starts, checks int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM email_validation_pace_starts WHERE server <> 1`).Scan(&starts))
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM email_validation_lane_checks WHERE server <> 1`).Scan(&checks))
	assert.Equal(t, 0, starts)
	assert.Equal(t, 0, checks)
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM email_validation_pace_starts`).Scan(&starts))
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM email_validation_lane_checks`).Scan(&checks))
	assert.Equal(t, 1, starts)
	assert.Equal(t, 1, checks)

	// The daily cap does not open again by going back on the same day (C6): server 1's count of the day is now the probes of all servers.
	var day1, day2 int
	require.NoError(t, db.QueryRow(`SELECT probes_today FROM email_validation_state WHERE id = 1`).Scan(&day1))
	require.NoError(t, db.QueryRow(`SELECT probes_today FROM email_validation_state WHERE id = 2`).Scan(&day2))
	assert.Equal(t, 12, day1, "the 7 server 1 made and the 5 server 2 made")
	assert.Zero(t, day2, "and the other server's count is not counted a second time")
	assert.Contains(t, out, "probes of today of other servers added to server 1's count")

	// After GIVE BACK the CHECK passes; twice is the same as once.
	ok, out = runWayBack(t, dsn, false)
	require.True(t, ok, out)
	assert.Contains(t, out, "safe to go back")
	snapshot := func() string {
		var s string
		require.NoError(t, db.QueryRow(`SELECT COALESCE(string_agg(to_jsonb(x)::text, '|' ORDER BY id), '') FROM
			(SELECT id, state, reason_code, retry_at, server, first_server FROM email_validation_rows) x`).Scan(&s))
		return s
	}
	afterOnce := snapshot()
	ok, out = runWayBack(t, dsn, true)
	require.True(t, ok, out)
	assert.Equal(t, afterOnce, snapshot(), "running it twice is the same as once")
	require.NoError(t, db.QueryRow(`SELECT probes_today FROM email_validation_state WHERE id = 1`).Scan(&day1))
	assert.Equal(t, 12, day1, "and the day's count is not added twice")

	// The version before's confirmation, against the result: nobody who waited on server 2 is
	// confirmed by a server 1 answer; server 1's own refusal is, as it always was.
	confirmed = oldConfirmMailInvalid(t, db, time.Now().UTC())
	assert.Equal(t, 1, confirmed, "only server 1's own refusal is confirmed")
	assert.Empty(t, reasonOf(t, db, ids["s2_first_wait"]), "the person who waited on server 2 is an ordinary waiting row")
	assert.Equal(t, domain.EmailValidationReasonMSInvalidOnce, reasonOf(t, db, ids["s2_second_wait"]),
		"the second round is a second check again, waiting for no confirmation of a server 1 answer")
	assert.Equal(t, domain.EmailValidationReasonMSInvalidConfirmed, reasonOf(t, db, ids["s1_first_wait"]))

	// Everybody ends decided, by the version before's own statement shape (one statement per
	// transition, the counters moving with the rows), and the counters add up.
	for _, step := range []struct{ from string; counter string }{
		{"waiting", "n_waiting"}, {"retry", "n_retry"},
	} {
		_, err := db.Exec(`
			WITH moved AS (
				UPDATE email_validation_rows SET state = 'rejected', reason_code = 'invalid', retry_at = NULL, checked_at = NOW()
				 WHERE job_id = $1 AND state = $2
				RETURNING job_id
			), per_job AS (
				SELECT job_id, COUNT(*) AS n FROM moved GROUP BY job_id
			)
			UPDATE email_validation_jobs j SET `+step.counter+` = j.`+step.counter+` - p.n, updated_at = NOW()
			FROM per_job p WHERE j.id = p.job_id`, jobID, step.from)
		require.NoError(t, err)
	}
	require.NoError(t, db.QueryRow(`SELECT n_waiting, n_retry FROM email_validation_jobs WHERE id = $1`, jobID).Scan(&waiting, &retry))
	assert.Equal(t, 0, waiting)
	assert.Equal(t, 0, retry)
	var undecided, decided, total int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FILTER (WHERE state IN ('waiting', 'retry', 'staged')), COUNT(*) FILTER (WHERE state IN ('rejected', 'approved', 'passed', 'cancelled')) FROM email_validation_rows WHERE job_id = $1`, jobID).Scan(&undecided, &decided))
	require.NoError(t, db.QueryRow(`SELECT total FROM email_validation_jobs WHERE id = $1`, jobID).Scan(&total))
	assert.Equal(t, 0, undecided)
	assert.Equal(t, total, decided, "everybody ends decided")
}

// The CHECK on a workspace where only server 1 ever asked passes, and names nothing to do.
func TestWayBack_CheckPassesOnOneServer(t *testing.T) {
	db, dsn := wayBackDatabase(t)
	jobID, ids := wayBackRows(t, db)
	_, _ = jobID, ids
	// Everything that belonged to server 2 is gone before the look, as the safe order leaves it.
	_, err := db.Exec(`DELETE FROM email_validation_rows WHERE server <> 1 OR first_server <> 1`)
	require.NoError(t, err)
	_, err = db.Exec(`DELETE FROM email_validation_pace_starts WHERE server <> 1`)
	require.NoError(t, err)
	_, err = db.Exec(`DELETE FROM email_validation_lane_checks WHERE server <> 1`)
	require.NoError(t, err)
	// ... and the probes it made today are in server 1's count of the day (B8: the CHECK is red while they are not, see the test of it).
	_, err = db.Exec(`UPDATE email_validation_state SET probes_today = 0 WHERE id <> 1`)
	require.NoError(t, err)
	ok, out := runWayBack(t, dsn, false)
	require.True(t, ok, out)
	assert.Contains(t, out, "safe to go back")
}

// B8: the CHECK goes red while another server has probes of the day of row 1 (or a later day) that row 1 does not hold yet, and names GIVE BACK as the
// step; after GIVE BACK it is green. A count of an older day is no count of the daily cap and does not make it red.
func TestWayBack_TheCheckIsRedWhileAnotherServersProbesOfTheDayAreNotInServerOnes(t *testing.T) {
	db, dsn := wayBackDatabase(t)
	// Nothing else belongs to server 2: only its count of today, and server 1's count of today, which does not hold it.
	_, err := db.Exec(`UPDATE email_validation_state SET day = CURRENT_DATE, probes_today = 7 WHERE id = 1`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO email_validation_state (id, day, probes_today) VALUES (2, CURRENT_DATE, 5)`)
	require.NoError(t, err)
	ok, out := runWayBack(t, dsn, false)
	require.False(t, ok, "the CHECK is red: %s", out)
	assert.Contains(t, out, "not safe to go back yet")
	assert.Contains(t, out, "give_back=1", "it names GIVE BACK as the step")
	assert.Contains(t, out, "5 probe(s)", "and says how many")
	assert.NotContains(t, out, "@", "counts only")

	// The same on a LATER day than row 1's.
	_, err = db.Exec(`UPDATE email_validation_state SET day = CURRENT_DATE + 1 WHERE id = 2`)
	require.NoError(t, err)
	ok, out = runWayBack(t, dsn, false)
	require.False(t, ok, out)

	// An older day is no day of the cap.
	_, err = db.Exec(`UPDATE email_validation_state SET day = CURRENT_DATE - 1 WHERE id = 2`)
	require.NoError(t, err)
	ok, out = runWayBack(t, dsn, false)
	require.True(t, ok, "an older day does not count: %s", out)

	// GIVE BACK, then green.
	_, err = db.Exec(`UPDATE email_validation_state SET day = CURRENT_DATE WHERE id = 2`)
	require.NoError(t, err)
	ok, out = runWayBack(t, dsn, true)
	require.True(t, ok, out)
	ok, out = runWayBack(t, dsn, false)
	require.True(t, ok, "after GIVE BACK it is green: %s", out)
	var n int
	require.NoError(t, db.QueryRow(`SELECT probes_today FROM email_validation_state WHERE id = 1`).Scan(&n))
	assert.Equal(t, 12, n, "7 and 5")

	// Row 1 with no day at all (nothing counted yet): another server's count is not held by it either.
	_, err = db.Exec(`UPDATE email_validation_state SET day = NULL, probes_today = 0 WHERE id = 1`)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE email_validation_state SET day = CURRENT_DATE, probes_today = 3 WHERE id = 2`)
	require.NoError(t, err)
	ok, out = runWayBack(t, dsn, false)
	require.False(t, ok, out)
}

// The day's count of the other servers is added to server 1's only when it is of the same day; server 1's own count of an older day is not carried
// over (the version before starts a day at 0, as it always did). Twice is the same as once.
func TestWayBack_TheDaysCountIsThatOfTheLatestDay(t *testing.T) {
	db, dsn := wayBackDatabase(t)
	_, err := db.Exec(`UPDATE email_validation_state SET day = CURRENT_DATE - 1, probes_today = 90 WHERE id = 1`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO email_validation_state (id, day, probes_today) VALUES (2, CURRENT_DATE, 5), (3, CURRENT_DATE, 6), (4, CURRENT_DATE - 2, 70)`)
	require.NoError(t, err)
	ok, out := runWayBack(t, dsn, true)
	require.True(t, ok, out)
	var day string
	var n int
	require.NoError(t, db.QueryRow(`SELECT to_char(day, 'YYYY-MM-DD'), probes_today FROM email_validation_state WHERE id = 1`).Scan(&day, &n))
	assert.Equal(t, 11, n, "server 1's 90 are of yesterday: today's count is the 5 and the 6 of the others")
	assert.Equal(t, time.Now().UTC().Format("2006-01-02"), day, "the day is today's")
	ok, out = runWayBack(t, dsn, true)
	require.True(t, ok, out)
	require.NoError(t, db.QueryRow(`SELECT probes_today FROM email_validation_state WHERE id = 1`).Scan(&n))
	assert.Equal(t, 11, n, "twice is the same as once")
}
