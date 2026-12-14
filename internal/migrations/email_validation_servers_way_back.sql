-- The way back from several checker servers to one (a workspace database of 64.x going to 63.x).
--
-- HOW OPS RUNS IT: with psql, against the STOPPED app, on the WORKSPACE database (one command, one file; there is no second hand-written SQL beside
-- it). See CHANGELOG.md under [64.0] for what the version before does on this database, and for the safe order: switch every server but server 1
-- off in the settings and wait for the pass that lets its people go first; this file is for when there is no time for it, and for ops' rollback,
-- which runs the CHECK and refuses to go back on red.
--
--   CHECK (the default), read-only:
--     psql -v ON_ERROR_STOP=1 -f email_validation_servers_way_back.sql "$WORKSPACE_DB"
--     Fine: it prints one line, "safe to go back: nothing belongs to a server other than 1", and psql exits 0.
--     Not fine: it lists what still belongs to a server other than 1 (counts: waiting or retry rows, pace starts, lane checks, and the probes that
--     another server made on the day of server 1's row, or on a later one, that server 1's count does not hold yet: the daily cap would open again
--     in the version before), names the missing step ("not safe to go back yet: ..."; run GIVE BACK, or switch the servers off and wait), and psql
--     exits 3. Decided rows do not count: their server is only history. After GIVE BACK the CHECK passes.
--
--   GIVE BACK, for every server but 1 at once:
--     psql -v ON_ERROR_STOP=1 -v give_back=1 -f email_validation_servers_way_back.sql "$WORKSPACE_DB"
--     Fine: it prints one line per count ("give back: N - what it did") and then "give back: done; run the CHECK to see that it is safe to go
--     back", and psql exits 0. It does what the pass of a server that can ask does when a server is switched off (R10): the first waits are ordinary
--     waiting rows again, the second waits and the second confirmations not decided yet are second checks again with their note (due now), the job
--     counters move with them in the same statement, the notes that stay are server 1's (first_server = 1), the undecided rows are server 1's to
--     ask, what the other servers' pace starts and lane checks said is deleted, and the probes the other servers made today are added to server
--     1's count of the day (so going back on the same day does not open the daily cap again). No note is moved earlier and no try is changed.
--
-- IT NAMES COUNTS ONLY: never an address, a name, a token or a person. psql writes the lines above on its error output as NOTICEs.
--
-- What it can not undo, named so that nobody wonders: the version before reads the last answers of EVERY server as its own for the trust brake (a
-- short window of the last answers per provider group, with no server in its filter).
--
-- One transaction, idempotent: running it twice is the same as once (the CHECK is read-only; the GIVE BACK finds nothing the second time and prints
-- zeroes). lock_timeout 20s, as the migration: another connection holding one of the tables for 20 seconds fails it with an error and nothing has
-- changed.

\set ON_ERROR_STOP on
\if :{?give_back}
\else
\set give_back 0
\endif

BEGIN;
SET LOCAL lock_timeout = '20s';

\if :give_back
-- The counts of what this does, for the notice at the end (dropped with the transaction).
CREATE TEMP TABLE way_back_counts (what TEXT NOT NULL, n INT NOT NULL DEFAULT 0) ON COMMIT DROP;

-- The first waits of other servers and their first confirmations not decided yet: ordinary waiting
-- rows again (waiting stays waiting, so the job's counters do not move).
WITH moved AS (
	UPDATE email_validation_rows SET reason_code = NULL, retry_at = NULL, server = 1
	 WHERE state = 'waiting' AND reason_code IN ('ms_invalid_waiting', 'ms_invalid_confirmed') AND server <> 1
	RETURNING 1
)
INSERT INTO way_back_counts SELECT 'first waits made ordinary waiting rows again', COUNT(*) FROM moved;
-- The second waits and the second confirmations not decided yet: second checks again with their
-- note, due now. The row changes from waiting to retry, so the job's counters move with it, by the
-- same number per job, in the same statement.
WITH moved AS (
	UPDATE email_validation_rows SET state = 'retry', reason_code = 'ms_invalid_once', retry_at = NOW(), server = 1, first_server = 1
	 WHERE state = 'waiting' AND reason_code IN ('ms_invalid_waiting_again', 'ms_invalid_confirmed_again') AND server <> 1
	RETURNING job_id
), per_job AS (
	SELECT job_id, COUNT(*) AS n FROM moved GROUP BY job_id
), counted AS (
	UPDATE email_validation_jobs j SET n_waiting = j.n_waiting - p.n, n_retry = j.n_retry + p.n, updated_at = NOW()
	FROM per_job p WHERE j.id = p.job_id
	RETURNING p.n
)
INSERT INTO way_back_counts SELECT 'second waits and second confirmations made second checks again', COALESCE((SELECT SUM(n) FROM per_job), 0);
-- The notes that stay are server 1's: the version before knows no other server, and its stop takes
-- back every note (not only its own), so a note of another server must not be left for it.
WITH moved AS (
	UPDATE email_validation_rows SET first_server = 1
	 WHERE first_server IS NOT NULL AND first_server <> 1
	RETURNING 1
)
INSERT INTO way_back_counts SELECT 'notes that are server 1''s now', COUNT(*) FROM moved;
-- Every other undecided row (an ordinary wait or retry whose last answer came from another server)
-- is server 1's to ask; its server was only who would have asked next.
WITH moved AS (
	UPDATE email_validation_rows SET server = 1
	 WHERE state IN ('waiting', 'retry') AND server <> 1
	RETURNING 1
)
INSERT INTO way_back_counts SELECT 'undecided rows that are server 1''s to ask now', COUNT(*) FROM moved;
-- What the other servers asked, and how their lanes were read, is not server 1's: gone.
WITH gone AS (
	DELETE FROM email_validation_pace_starts WHERE server <> 1 RETURNING 1
)
INSERT INTO way_back_counts SELECT 'pace starts of other servers deleted', COUNT(*) FROM gone;
WITH gone AS (
	DELETE FROM email_validation_lane_checks WHERE server <> 1 RETURNING 1
)
INSERT INTO way_back_counts SELECT 'lane checks of other servers deleted', COUNT(*) FROM gone;
-- The day's count of the daily cap: the version before has ONE row for it (row 1), so the probes the other servers made on the latest day are
-- added to row 1's count of that day (row 1's own count counts only when it is of that day), and their rows' counts are made 0: the second time
-- there is nothing left to add.
WITH latest AS (
	SELECT MAX(day) AS day FROM email_validation_state
), added AS (
	SELECT COALESCE(SUM(s.probes_today), 0) AS n FROM email_validation_state s, latest l WHERE s.id <> 1 AND s.day = l.day
), moved AS (
	UPDATE email_validation_state s1 SET probes_today = CASE WHEN s1.day = l.day THEN s1.probes_today ELSE 0 END + a.n, day = l.day
	FROM latest l, added a WHERE s1.id = 1 AND l.day IS NOT NULL AND a.n > 0
	RETURNING a.n
)
INSERT INTO way_back_counts SELECT 'probes of today of other servers added to server 1''s count', COALESCE((SELECT SUM(n) FROM moved), 0);
UPDATE email_validation_state SET probes_today = 0 WHERE id <> 1 AND probes_today <> 0;
-- The day counts of v64, when the database has them: the version before never reads them, but they
-- are not server 1's either.
DO $$
DECLARE gone INT;
BEGIN
	IF to_regclass('email_validation_server_days') IS NOT NULL THEN
		DELETE FROM email_validation_server_days WHERE server <> 1;
		GET DIAGNOSTICS gone = ROW_COUNT;
		INSERT INTO way_back_counts VALUES ('day counts of other servers deleted', gone);
	END IF;
END $$;
-- Counts only, never an address.
DO $$
DECLARE r RECORD;
BEGIN
	FOR r IN SELECT what, n FROM way_back_counts ORDER BY what LOOP
		RAISE NOTICE 'give back: % - %', r.n, r.what;
	END LOOP;
	RAISE NOTICE 'give back: done; run the CHECK to see that it is safe to go back';
END $$;
\else
DO $$
DECLARE
	waiting_or_retry INT;
	pace_starts INT;
	lane_checks INT;
	probes_not_held INT;
BEGIN
	SELECT COUNT(*) INTO waiting_or_retry FROM email_validation_rows
	 WHERE state IN ('waiting', 'retry') AND (server <> 1 OR (first_server IS NOT NULL AND first_server <> 1));
	SELECT COUNT(*) INTO pace_starts FROM email_validation_pace_starts WHERE server <> 1;
	SELECT COUNT(*) INTO lane_checks FROM email_validation_lane_checks WHERE server <> 1;
	-- The probes another server made on the day of row 1 (or a later one) that row 1 does not hold yet: GIVE BACK adds them to row 1 and makes their
	-- own 0, so after it there are none. (An older day is no day of the daily cap that the version before reads.)
	SELECT COALESCE(SUM(s.probes_today), 0) INTO probes_not_held FROM email_validation_state s
	 WHERE s.id <> 1 AND s.probes_today > 0 AND s.day >= COALESCE((SELECT day FROM email_validation_state WHERE id = 1), DATE '0001-01-01');
	IF waiting_or_retry > 0 OR pace_starts > 0 OR lane_checks > 0 OR probes_not_held > 0 THEN
		RAISE EXCEPTION
		  'not safe to go back yet: % waiting or retry row(s) and % pace start(s) and % lane check(s) still belong to a server other than 1, and % probe(s) of the day that another server made are not in server 1''s count of it. Run this file with -v give_back=1 (or switch every server but server 1 off in the settings and wait for the pass that lets its people go), then run the CHECK again',
		  waiting_or_retry, pace_starts, lane_checks, probes_not_held
		  USING ERRCODE = 'check_violation';
	END IF;
	RAISE NOTICE 'safe to go back: nothing belongs to a server other than 1';
END $$;
\endif

COMMIT;
