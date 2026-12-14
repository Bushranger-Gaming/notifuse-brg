package schema

// The verified (cold) upload pipeline and the "check a list" page: what the fork stages, checks
// and reports before an address becomes a contact.
//
//   - email_validation_jobs is one upload or one check. Its counters are kept on the row, updated
//     in the transaction of every row decision, so a job's progress, ETA and history are served
//     from this small table and never from a count over its rows (a job holds up to hundreds of
//     thousands of them). The identity the counters keep is
//     total = staged + waiting + retry + passed_safe + passed_risky + skipped + not_checked +
//     rejected + already_in_crm + cancelled
//     where approved is a gauge inside the passed counters (passed, not yet inserted).
//   - email_validation_rows is one address of a job and what became of it. The staged contact
//     (the whole import row) is kept only until the address is decided and inserted, then nulled.
//     Partial indexes serve the worker's claims (rows still to do), the live feed (the latest
//     decisions of a job) and the duplicate check at staging (an address already in a job).
//   - email_validation_state is the one row that holds the pace gate shared by every job and
//     "check a list": when the last probe started, the lease of the probe in flight, the probes
//     started today (workspace day) and what the validator last said.
//   - email_validation_daily is the day-by-day roll-up the 30-day totals read.

// EmailValidationTableDefinitions returns the DDL of the verified upload pipeline. Shared
// verbatim by internal/database/init.go and the v55 migration, so a fresh install and an
// upgraded one cannot drift.
func EmailValidationTableDefinitions() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS email_validation_jobs (
	id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
	kind TEXT NOT NULL CHECK (kind IN ('upload', 'check')),
	name TEXT NOT NULL DEFAULT '',
	content_hash TEXT NOT NULL DEFAULT '',
	list_ids TEXT[] NOT NULL DEFAULT '{}',
	state TEXT NOT NULL DEFAULT 'running' CHECK (state IN ('running', 'paused', 'cancelled', 'finished')),
	created_by TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	finished_at TIMESTAMPTZ,
	total INTEGER NOT NULL DEFAULT 0,
	n_staged INTEGER NOT NULL DEFAULT 0,
	n_waiting INTEGER NOT NULL DEFAULT 0,
	n_retry INTEGER NOT NULL DEFAULT 0,
	n_approved INTEGER NOT NULL DEFAULT 0,
	n_passed_safe INTEGER NOT NULL DEFAULT 0,
	n_passed_risky INTEGER NOT NULL DEFAULT 0,
	n_skipped INTEGER NOT NULL DEFAULT 0,
	n_rejected INTEGER NOT NULL DEFAULT 0,
	n_cancelled INTEGER NOT NULL DEFAULT 0,
	rejects JSONB NOT NULL DEFAULT '{}'
)`,
		`CREATE INDEX IF NOT EXISTS idx_email_validation_jobs_created ON email_validation_jobs (created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_email_validation_jobs_hash ON email_validation_jobs (content_hash) WHERE content_hash <> ''`,
		`CREATE INDEX IF NOT EXISTS idx_email_validation_jobs_running ON email_validation_jobs (created_at) WHERE state = 'running'`,
		`CREATE TABLE IF NOT EXISTS email_validation_rows (
	id BIGSERIAL PRIMARY KEY,
	job_id UUID NOT NULL REFERENCES email_validation_jobs (id) ON DELETE CASCADE,
	row_number INTEGER NOT NULL DEFAULT 0,
	email TEXT NOT NULL,
	contact JSONB,
	state TEXT NOT NULL DEFAULT 'staged' CHECK (state IN ('staged', 'waiting', 'retry', 'approved', 'passed', 'rejected', 'skipped', 'cancelled')),
	result TEXT,
	reason_code TEXT,
	reason TEXT,
	detail TEXT,
	suggestion TEXT,
	stage TEXT,
	attempts INTEGER NOT NULL DEFAULT 0,
	retry_at TIMESTAMPTZ,
	last_error TEXT,
	checked_at TIMESTAMPTZ,
	UNIQUE (job_id, email)
)`,
		// The worker's claims, one small index per kind of work, each in FILE order (row_number, the
		// line of the uploaded file; id breaks a tie): rows for the rules stage, rows waiting for a
		// probe (or its retry), rows approved and waiting to be inserted. The earlier id-ordered
		// versions of these indexes never shipped, but a database that ran an earlier state of this
		// branch drops them here.
		`DROP INDEX IF EXISTS idx_email_validation_rows_staged`,
		`DROP INDEX IF EXISTS idx_email_validation_rows_probe`,
		`DROP INDEX IF EXISTS idx_email_validation_rows_approved`,
		`CREATE INDEX IF NOT EXISTS idx_email_validation_rows_staged_order ON email_validation_rows (job_id, row_number, id) WHERE state = 'staged'`,
		`CREATE INDEX IF NOT EXISTS idx_email_validation_rows_probe_order ON email_validation_rows (job_id, row_number, id) WHERE state IN ('waiting', 'retry')`,
		`CREATE INDEX IF NOT EXISTS idx_email_validation_rows_approved_order ON email_validation_rows (job_id, row_number, id) WHERE state = 'approved'`,
		// A job's rows in file order (the rows page and the report).
		`CREATE INDEX IF NOT EXISTS idx_email_validation_rows_job ON email_validation_rows (job_id, id)`,
		`CREATE INDEX IF NOT EXISTS idx_email_validation_rows_job_order ON email_validation_rows (job_id, row_number, id)`,
		// The live feed: a job's latest activity, newest first - the decided rows and the rows
		// waiting for their retry (whose checked_at is the time of their first try). The index
		// carries the id of the tie-break, so the 50 newest are read off its head, never sorted.
		`DROP INDEX IF EXISTS idx_email_validation_rows_decided`,
		`CREATE INDEX IF NOT EXISTS idx_email_validation_rows_feed ON email_validation_rows (job_id, checked_at DESC, id DESC) WHERE checked_at IS NOT NULL`,
		// The duplicate check at staging: is this address already in a job. A row that was left
		// alone because the address is already a contact (skipped) does not hold the address: it
		// was never staged for a check. One refused because it is on the suppression list (also
		// skipped, reason code suppressed) does hold it, so the same file sent twice leaves no
		// second job.
		// A row rejected as in_doubt (the checker said the mailbox does not exist, but too many of its
		// answers did) does not hold its address either: the person can be uploaded again and is
		// checked afresh.
		`DROP INDEX IF EXISTS idx_email_validation_rows_email`,
		`DROP INDEX IF EXISTS idx_email_validation_rows_email_held`,
		`DROP INDEX IF EXISTS idx_email_validation_rows_email_hold`,
		`CREATE INDEX IF NOT EXISTS idx_email_validation_rows_hold ON email_validation_rows (email)
	WHERE (state NOT IN ('cancelled', 'skipped') AND NOT (state = 'rejected' AND reason_code = 'in_doubt')) OR reason_code = 'suppressed'`,
		`CREATE TABLE IF NOT EXISTS email_validation_state (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	day DATE,
	probes_today INTEGER NOT NULL DEFAULT 0,
	last_started_at TIMESTAMPTZ,
	in_flight_until TIMESTAMPTZ,
	in_flight_token TEXT,
	last_success_at TIMESTAMPTZ,
	last_error TEXT,
	last_error_at TIMESTAMPTZ,
	last_test_at TIMESTAMPTZ,
	last_test_ok BOOLEAN,
	last_test_status TEXT,
	last_test_error TEXT
)`,
		`INSERT INTO email_validation_state (id) VALUES (1) ON CONFLICT (id) DO NOTHING`,
		`CREATE TABLE IF NOT EXISTS email_validation_daily (
	day DATE NOT NULL,
	kind TEXT NOT NULL,
	outcome TEXT NOT NULL,
	code TEXT NOT NULL DEFAULT '',
	n INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (day, kind, outcome, code)
)`,
		// The pace of the two lanes: every probe start of the last minutes is one row, so the
		// rolling windows (a group's own pace, the port-25 lane's shared ceiling) are exact and
		// survive a restart. Rows older than a few minutes are pruned as the gate is taken.
		`CREATE TABLE IF NOT EXISTS email_validation_pace_starts (
	started_at TIMESTAMPTZ NOT NULL,
	lane TEXT NOT NULL,
	provider_group TEXT NOT NULL DEFAULT 'other'
)`,
		`CREATE INDEX IF NOT EXISTS idx_email_validation_pace_starts_at ON email_validation_pace_starts (started_at)`,
		// The columns the probe rules of round 3 added. v55 never shipped (this branch is the only
		// place it exists; trunk is at 53), so they are part of v55 itself: ALTER ... IF NOT EXISTS
		// keeps a database that ran an earlier state of this branch identical to a fresh one, and
		// a fresh install runs them right after its CREATEs for the same result.
		`ALTER TABLE email_validation_rows ADD COLUMN IF NOT EXISTS provider_group TEXT NOT NULL DEFAULT 'other'`,
		`ALTER TABLE email_validation_rows ADD COLUMN IF NOT EXISTS lane TEXT NOT NULL DEFAULT 'port25'`,
		`ALTER TABLE email_validation_jobs ADD COLUMN IF NOT EXISTS n_not_checked INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS web_in_flight_until TIMESTAMPTZ`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS web_in_flight_token TEXT`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS blocked_reason TEXT`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS blocked_at TIMESTAMPTZ`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS canary_at TIMESTAMPTZ`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS canary_ok BOOLEAN`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS no_answer_streak INTEGER NOT NULL DEFAULT 0`,
		// Round 6: when the worker last saw the probe's IP listed (zen.spamhaus.org); empty while it is
		// not. While it is set no new address is asked.
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS ip_listed_at TIMESTAMPTZ`,
		// Round 6: how many times the trust guard doubted this row's "invalid" (the time it waits
		// before it is asked again doubles with each, from 15 minutes to at most 6 hours; the wait
		// itself is retry_at, on a waiting row too), and a control check the worker owes: an
		// "invalid" or a check without an answer needed the control inbox and found no slot.
		`ALTER TABLE email_validation_rows ADD COLUMN IF NOT EXISTS doubts INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS canary_wanted BOOLEAN NOT NULL DEFAULT FALSE`,
		// Round 6: the Microsoft (web) lane's brake, like the box script's: every check of the lane
		// with or without an answer is a row, so "more than 3 of the last 30 without an answer" is
		// counted from stored data across passes, jobs and restarts. The stop is columns on the
		// gate's one row (the stop's own record, not a history): that it is on, since when and with
		// what count, and who started the lane again, when and why; since_check_id is the last check
		// before the restart, so only checks after it count.
		`CREATE TABLE IF NOT EXISTS email_validation_lane_checks (
	id BIGSERIAL PRIMARY KEY,
	lane TEXT NOT NULL,
	at TIMESTAMPTZ NOT NULL,
	answered BOOLEAN NOT NULL
)`,
		`CREATE INDEX IF NOT EXISTS idx_email_validation_lane_checks_lane ON email_validation_lane_checks (lane, id DESC)`,
		// The stop is in two windows (D19): window a is every Microsoft domain except outlook.com,
		// window b is outlook.com; the stop's own record says which one stopped the lane and keeps
		// both windows' counts, so the status reads them without counting.
		`ALTER TABLE email_validation_lane_checks ADD COLUMN IF NOT EXISTS lane_window TEXT NOT NULL DEFAULT 'a'`,
		`CREATE INDEX IF NOT EXISTS idx_email_validation_lane_checks_window ON email_validation_lane_checks (lane, lane_window, id DESC)`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS web_stopped_window TEXT`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS web_a_silent INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS web_a_of INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS web_b_silent INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS web_b_of INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS web_stopped BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS web_stopped_at TIMESTAMPTZ`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS web_stopped_silent INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS web_stopped_of INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS web_restarted_at TIMESTAMPTZ`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS web_restarted_by TEXT`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS web_restart_reason TEXT`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS web_since_check_id BIGINT NOT NULL DEFAULT 0`,
		// Round 6: the provider groups whose trust brake holds right now ({group: {invalid, of,
		// since}}), kept on the gate's row so the status reads it without counting rows; the worker
		// moves it with every real answer it writes. The partial index serves that count: a group's
		// last 50 real answers (safe, risky, rejected as invalid), newest first.
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS brakes JSONB NOT NULL DEFAULT '{}'`,
		`CREATE INDEX IF NOT EXISTS idx_email_validation_rows_answers ON email_validation_rows (provider_group, checked_at DESC, id DESC)
	WHERE stage = 'probe' AND ((state IN ('approved', 'passed') AND result IN ('safe', 'risky')) OR (state = 'rejected' AND reason_code = 'invalid'))`,
		// Round 4: what an upload does with an address that is already a contact (skip by default),
		// the count of the ones it left alone, and the row state they end in (skipped). The rows'
		// state CHECK of an earlier state of this branch is replaced once, only when it lacks the
		// new state.
		`ALTER TABLE email_validation_jobs ADD COLUMN IF NOT EXISTS existing_contacts TEXT NOT NULL DEFAULT 'skip'`,
		`ALTER TABLE email_validation_jobs ADD COLUMN IF NOT EXISTS n_already_in_crm INTEGER NOT NULL DEFAULT 0`,
		// Round 5: the addresses on the suppression list are counted apart from rejected, like the
		// contacts already in the CRM: row state skipped, reason code suppressed, this counter.
		`ALTER TABLE email_validation_jobs ADD COLUMN IF NOT EXISTS n_suppressed INTEGER NOT NULL DEFAULT 0`,
		// The undecided addresses of the job per provider group (staged, waiting and retry rows),
		// kept with the other counters so the ETA of a job is served from this row and never from
		// a count over its rows. A staged row carries the group its domain name tells; the rules
		// stage refines it with the MX answer.
		`ALTER TABLE email_validation_jobs ADD COLUMN IF NOT EXISTS pending_groups JSONB NOT NULL DEFAULT '{}'`,
		`DO $$ BEGIN
	IF EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'email_validation_rows_state_check' AND pg_get_constraintdef(oid) NOT LIKE '%skipped%') THEN
		ALTER TABLE email_validation_rows DROP CONSTRAINT email_validation_rows_state_check;
		ALTER TABLE email_validation_rows ADD CONSTRAINT email_validation_rows_state_check
			CHECK (state IN ('staged', 'waiting', 'retry', 'approved', 'passed', 'rejected', 'skipped', 'cancelled'));
	END IF;
END $$`,
	}
}

// EmailValidationLaneRestDefinitions are the columns v59 added: until when a stopped Microsoft lane
// rests (empty: 12 hours from its stop), the length of its last rest (0: none, or an owner started the
// lane by hand since), how many second checks were made and answered, and on each stored check of the
// lane whether it was a second one (false for every check of the version before, which never stored
// one: the default also lets that version insert into the table).
func EmailValidationLaneRestDefinitions() []string {
	return []string{
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS web_rest_until TIMESTAMPTZ`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS web_rest_hours INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS web_second_asked INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS web_second_answered INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE email_validation_lane_checks ADD COLUMN IF NOT EXISTS second BOOLEAN NOT NULL DEFAULT FALSE`,
	}
}

// EmailValidationMailServerDefinitions are the columns v61 added, for asking Microsoft by its mail server
// (lane ms_mail) instead of a browser: its own stop, counted apart, in the same one-row table (the stop's
// columns a second time with the prefix mail_; the web_ ones of the browser lane are the first time), the
// reason a lane stopped (web_stop_reason too), the state of the made-up control that guards Microsoft's
// special answer, the made-up control of the "safe" answers at hotmail.com, hotmail.fr and hotmail.nl, and the "invalid"
// answers that wait for a good one. Each is empty or has a default, and no row is written.
func EmailValidationMailServerDefinitions() []string {
	statements := []string{
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS web_stop_reason TEXT`,
	}
	// The stop of the mail-server lane: the web_ columns again, by the same names after the prefix.
	for _, column := range []string{
		"stopped_window TEXT", "a_silent INTEGER NOT NULL DEFAULT 0", "a_of INTEGER NOT NULL DEFAULT 0",
		"b_silent INTEGER NOT NULL DEFAULT 0", "b_of INTEGER NOT NULL DEFAULT 0", "stopped BOOLEAN NOT NULL DEFAULT FALSE",
		"stopped_at TIMESTAMPTZ", "stopped_silent INTEGER NOT NULL DEFAULT 0", "stopped_of INTEGER NOT NULL DEFAULT 0",
		"restarted_at TIMESTAMPTZ", "restarted_by TEXT", "restart_reason TEXT", "since_check_id BIGINT NOT NULL DEFAULT 0",
		"rest_until TIMESTAMPTZ", "rest_hours INTEGER NOT NULL DEFAULT 0", "second_asked INTEGER NOT NULL DEFAULT 0",
		"second_answered INTEGER NOT NULL DEFAULT 0", "stop_reason TEXT",
	} {
		statements = append(statements, `ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_`+column)
	}
	return append(statements,
		// The made-up control of Microsoft's special answer: when it was asked, whether it was good or
		// distrusted ("" before the first), since when, the last check of the lane when it was asked
		// (NULL: not fresh, a rest, a pause or a restart by hand made it ask again), and whether it is
		// owed (a special answer came while it was not fresh).
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_control_at TIMESTAMPTZ`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_control_state TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_control_since TIMESTAMPTZ`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_control_check_id BIGINT`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_control_wanted BOOLEAN NOT NULL DEFAULT FALSE`,
		// "Invalid" answers of the mail lane in a row without a good answer between them, and when the
		// mailbox that confirms them (one that passed before) was last asked for.
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_invalid_streak INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_confirm_asked_at TIMESTAMPTZ`,
		// The made-up control of the "safe" answers at hotmail.com, hotmail.fr and hotmail.nl, in a state of its own beside the
		// other control's: when it was asked, whether it was good ("" before the first), the last check of the lane when it was
		// asked (NULL: not fresh, a stop, a rest, a pause or a restart by hand made it ask again), whether it is owed (a "safe"
		// came while it was not fresh), and how many made-up addresses in a row were not refused.
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_hotmail_control_at TIMESTAMPTZ`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_hotmail_control_state TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_hotmail_control_check_id BIGINT`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_hotmail_control_wanted BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_hotmail_control_accepted INTEGER NOT NULL DEFAULT 0`,
		// A control that does not get good again after a rest does not stop the lane for ever. rested: the lane rested for this control
		// and the control was not good since (the next failure is read for what it is worth, not a stop). unreliable_at and
		// unreliable_check_id: since when the answers that need the control are read like that, and the last check of the lane then
		// (NULL: it ran out, a stop or a rest made it ask again; empty: not in that state). failed (outlook.com's control only): its
		// silent or "risky" answers since the rest, which count instead of the lane's window while it is rested.
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_hotmail_control_rested BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_hotmail_control_unreliable_at TIMESTAMPTZ`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_hotmail_control_unreliable_check_id BIGINT`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_control_rested BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_control_failed INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_control_unreliable_at TIMESTAMPTZ`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_control_unreliable_check_id BIGINT`,
	)
}

// EmailValidationMailLimitsDefinitions are the columns v62 added to the mail-server lane's part of the gate's one row, each empty or with
// a default, and no row is written:
//
//   - mail_hotmail_control_failed: the silent or unknown answers of the made-up control at hotmail.com since the lane rested for it
//     (the counterpart of mail_control_failed for the control at outlook.com).
//   - mail_accepts_all_day and mail_accepts_all_passed: how many people the reading "Microsoft accepts every address at hotmail.com"
//     passed on that day (the day of the gate), so that a whole import can not pass like that.
//   - mail_proof_refused, mail_proof_refused_at and mail_proof_pending: the mailbox that passed before and was refused when it was asked
//     as proof (not asked again as proof for 30 days if another exists), and whether it was the first refusal, which waits for the next
//     mailbox's answer before the lane is stopped.
//   - mail_rejected_before: how many people housekeeping had rejected as invalid (every one of them on a second confirmation) in the 12
//     hours before the last spell of refusals was proven, 0 when the last stop was of another kind. The status shows it with the stop.
func EmailValidationMailLimitsDefinitions() []string {
	return []string{
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_hotmail_control_failed INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_accepts_all_day DATE`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_accepts_all_passed INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_proof_refused TEXT`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_proof_refused_at TIMESTAMPTZ`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_proof_pending BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_rejected_before INTEGER NOT NULL DEFAULT 0`,
	}
}

// EmailValidationServersDefinitions are what v64 added, for one upload that is checked by several checker servers at once (any number, the
// list in the settings has no upper bound). Server 1 is the server there always was; the rows of the others are made by the code when a
// server is first used. Nothing is rewritten:
//
//   - email_validation_state: the CHECK (id = 1) becomes CHECK (id >= 1). The old one is found by its definition, never by a guessed name;
//     the new one is found by its definition too, so running it twice is the same as once. Row 1 is not written; the row of another server
//     is made when that server needs it.
//   - server INTEGER NOT NULL DEFAULT 1 on email_validation_pace_starts, email_validation_lane_checks and email_validation_rows, and
//     first_server INTEGER (null) on email_validation_rows. On PostgreSQL 11 and later a column added with a constant default is kept in
//     the catalog and no row is rewritten (the table keeps its relfilenode): the existing rows read as server 1, which is what they are.
//     rows.server is the server that gave the row's last answer; rows.first_server is the server whose refusal became the note
//     ms_invalid_once, and is null when there is no note.
//   - asked_host TEXT on email_validation_state: the address the server's row last asked through (another address is another sender).
//   - failing_since TIMESTAMPTZ on email_validation_state: since when the server has had only failures (null while it has none).
//   - stalls_at TIMESTAMPTZ[], resting_until TIMESTAMPTZ and rest_bad_tries INTEGER on email_validation_state (R14): the last stalls of the server's port
//     25, when its rest ends, and how many tries after a rest were not good in a row.
//   - down_until TIMESTAMPTZ on email_validation_state (G4): the end of the 60-second wait of a server that was found down (R13); while it is in force the
//     server is out of the equal split of the providers (R12), as one at rest is.
//   - proxy_servers INTEGER[] on email_validation_rows (P1): the servers whose question about the person came back as a proxy's fault (502, 503, 504, 530);
//     when every server that can ask has drawn one, the control inbox decides as it does with one server. Cleared when the person is decided.
//   - rest_row_id BIGINT and rest_row_tries INTEGER on email_validation_state (F4): the person whose check began the rest (when that check was no answer
//     about him), and how many tries he had then; he is charged that check as one try when the first question after the rest proves port 25 good. And
//     stalled_at TIMESTAMPTZ on email_validation_rows (G1): the row whose check stalled goes to the back of its line until it is decided.
//   - mail_proof_catchall INTEGER and mail_proof_catchall_at TIMESTAMPTZ on email_validation_state: how many answers "risky, catch-all" in a row the
//     mailbox that proves the mail-server lane gave, and when the last came (the proof is asked again, at most three times, a minute apart).
//   - owed_server INTEGER and owed_at TIMESTAMPTZ on email_validation_rows: the server whose control inbox is owed as the proof that a person's
//     timeout was the person's own, and since when (null for everybody else).
//   - one partial index on the rows that wait on a server's answer (see the statement), the only one EXPLAIN on 100,000 rows asked for.
//   - email_validation_server_days: one row per server, day and provider group, with the counts the status shows: starts (the checks the server
//     started that day: the equal split is judged on starts, not answers, for a server that asks and gets silence is not one that asks less),
//     answers (the checks of that day that got an answer about the person), noes (the final noes, rejects for invalid, so that bounces can be
//     split by server later).
//   - email_validation_rows.asked: how often the person was asked, per server (e.g. {"1":2,"2":1}), counted with every answer or silence that
//     was about this person and written with the decision. A server that is down never uses up a person's try (R13), and counts nowhere here.
//   - email_validation_state.mail_refusal_people: at a stop for refusals in a row, how many different people the refusals came from ("5 refusals
//     from 5 people"), for the stop's log line and the status.
//
// Every statement is idempotent.
func EmailValidationServersDefinitions() []string {
	// The definition of what the id may be, as PostgreSQL prints it: an old table has CHECK ((id = 1)), the new one CHECK ((id >= 1)).
	const swapCheck = `DO $v64$
DECLARE c TEXT;
BEGIN
	FOR c IN SELECT conname FROM pg_constraint
		WHERE conrelid = 'email_validation_state'::regclass AND contype = 'c' AND pg_get_constraintdef(oid) ~ '^CHECK \(+id = 1\)+$'
	LOOP
		EXECUTE format('ALTER TABLE email_validation_state DROP CONSTRAINT %I', c);
	END LOOP;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint
		WHERE conrelid = 'email_validation_state'::regclass AND contype = 'c' AND pg_get_constraintdef(oid) ~ '^CHECK \(+id >= 1\)+$') THEN
		ALTER TABLE email_validation_state ADD CONSTRAINT email_validation_state_id_positive CHECK (id >= 1);
	END IF;
END
$v64$`
	return []string{
		swapCheck,
		`ALTER TABLE email_validation_pace_starts ADD COLUMN IF NOT EXISTS server INTEGER NOT NULL DEFAULT 1`,
		`ALTER TABLE email_validation_lane_checks ADD COLUMN IF NOT EXISTS server INTEGER NOT NULL DEFAULT 1`,
		`ALTER TABLE email_validation_rows ADD COLUMN IF NOT EXISTS server INTEGER NOT NULL DEFAULT 1`,
		`ALTER TABLE email_validation_rows ADD COLUMN IF NOT EXISTS first_server INTEGER`,
		// The address (scheme, host and port) each server's row last asked through: another address is another sender, so what the row learned is
		// from the old one and is forgotten, once, before the server's next question. Null until the server asks.
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS asked_host TEXT`,
		// Since when a server has had only failures: the first failure after its last success, set with it and cleared by a success. The hour of
		// "only failures" (R10) is read from here by the worker, the status and the rule of a start by hand alike, so a restart of the worker does
		// not begin the hour again. Null while the server is not failing.
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS failing_since TIMESTAMPTZ`,
		// The mailbox that proves the mail-server lane came back "risky, catch-all" (or a plain "safe" at a name that proves nothing) and the proof is owed
		// again: how many such answers in a row (mail_proof_catchall) and when the last came (mail_proof_catchall_at). A good answer, a refusal or the third
		// of them starts the count over (SetMailConfirmAsked); one older than ten minutes is not counted.
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_proof_catchall INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_proof_catchall_at TIMESTAMPTZ`,
		// R14, a server whose port 25 stalls rests and is tried again by itself: the times of its last stalls (stalls_at, those within ten minutes of
		// the newest), until when it rests (resting_until, kept, in the past, until the try after the rest is good) and how many tries after a rest were
		// not good in a row (rest_bad_tries). All of it is on the server's own row, so that a restart of the worker changes nothing.
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS stalls_at TIMESTAMPTZ[]`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS resting_until TIMESTAMPTZ`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS rest_bad_tries INTEGER NOT NULL DEFAULT 0`,
		// F4: the person whose check began the rest, when it was no answer about him (a timeout, or a slow answer that decides nothing), and his tries then:
		// the first question after the rest, when port 25 answers it well, shows the check was his address's own, and charges him one try. Cleared when the
		// rest ends, or begins again. G1: a row whose check stalled goes to the back of its line (stalled_at), so that one address is never first again
		// right after a rest; any decision of the row clears it.
		// G4: until when the server that was found down waits (R13). The split of the providers leaves it out while the wait is in force.
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS down_until TIMESTAMPTZ`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS rest_row_id BIGINT`,
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS rest_row_tries INTEGER`,
		`ALTER TABLE email_validation_rows ADD COLUMN IF NOT EXISTS stalled_at TIMESTAMPTZ`,
		// P1: the servers whose question about the person came back as a proxy's fault (502, 503, 504, 530) with several servers; null for everybody else.
		`ALTER TABLE email_validation_rows ADD COLUMN IF NOT EXISTS proxy_servers INTEGER[]`,
		// A person whose check of a server timed out or failed while that server's control inbox could not be asked is owed a proof: the server whose
		// proof it is (owed_server) and since when (owed_at). Only that server reads it as its own, and other servers leave the person to it for a
		// while (a ten-minute hold), so two servers can not take the person by turns for ever. Null for everybody else.
		`ALTER TABLE email_validation_rows ADD COLUMN IF NOT EXISTS owed_server INTEGER`,
		`ALTER TABLE email_validation_rows ADD COLUMN IF NOT EXISTS owed_at TIMESTAMPTZ`,
		// The people who wait on a server's answer are few among the rows that wait: every pass of every server asks whether there are any that wait on a
		// server that can not ask (R10), which would read every waiting row of a large upload without this. Found with EXPLAIN on 100,000 rows: the
		// pace and answer windows need no index of their own for server (they read a few hundred rows by their time or their group), this does.
		`CREATE INDEX IF NOT EXISTS idx_email_validation_rows_mail_markers ON email_validation_rows (server, id)
	WHERE state = 'waiting' AND reason_code IN ('ms_invalid_waiting', 'ms_invalid_confirmed', 'ms_invalid_waiting_again', 'ms_invalid_confirmed_again')`,
		// The numbers of a day per server and provider: the pace starts are kept only for the pace window (an hour), so the counts of a day need
		// their own place, written in the same transactions as the start and the decision they count.
		`CREATE TABLE IF NOT EXISTS email_validation_server_days (
			day DATE NOT NULL,
			server INTEGER NOT NULL,
			provider_group TEXT NOT NULL,
			starts INTEGER NOT NULL DEFAULT 0,
			answers INTEGER NOT NULL DEFAULT 0,
			noes INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (server, day, provider_group)
		)`,
		// How often a person was asked, per server, e.g. {"1":2,"2":1}.
		`ALTER TABLE email_validation_rows ADD COLUMN IF NOT EXISTS asked JSONB NOT NULL DEFAULT '{}'`,
		// At a stop for refusals in a row, how many different people they came from.
		`ALTER TABLE email_validation_state ADD COLUMN IF NOT EXISTS mail_refusal_people INTEGER`,
	}
}
