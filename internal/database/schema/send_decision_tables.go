package schema

// The comparison of the send decision (docs/send-decision-shadow.md) keeps what it counted in two small tables of
// the workspace database, one row per kind and hour, so that a fault is 24 rows a day and not 15,000. The queue's
// own table is not touched. Rows older than 14 days are deleted by the comparison's own hourly flush. B1c removes
// both tables with the comparison.

// SendDecisionTableDefinitions returns the DDL for send_decision_differences and send_decision_questions. Shared
// verbatim by internal/database/init.go and the migration that adds them, so a fresh install and an upgraded one
// cannot drift.
func SendDecisionTableDefinitions() []string {
	return []string{
		// moment 1 to 4 are the places the two answers are compared at; 0 counts the comparison's own failures; 5 is the number of emails one clock for the daily
		// limit would have allowed more or fewer, counted beside the differences (old_code is the sender domain, new_code
		// "more" or "fewer"). example_facts holds limits, counts and states of one example and never an address or a name.
		`CREATE TABLE IF NOT EXISTS send_decision_differences (
	hour TIMESTAMPTZ NOT NULL,
	moment SMALLINT NOT NULL CHECK (moment BETWEEN 0 AND 5),
	old_code TEXT NOT NULL,
	new_code TEXT NOT NULL,
	name TEXT NOT NULL,
	count BIGINT NOT NULL DEFAULT 0,
	last_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	example_entry_id TEXT,
	example_facts JSONB,
	PRIMARY KEY (hour, moment, old_code, new_code, name)
)`,
		`CREATE TABLE IF NOT EXISTS send_decision_questions (
	hour TIMESTAMPTZ NOT NULL,
	moment SMALLINT NOT NULL CHECK (moment BETWEEN 0 AND 5),
	asked BIGINT NOT NULL DEFAULT 0,
	emails_sent BIGINT NOT NULL DEFAULT 0,
	PRIMARY KEY (hour, moment)
)`,
	}
}
