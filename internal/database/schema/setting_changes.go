package schema

import (
	"fmt"
	"strconv"
	"strings"
)

// The record of changes (docs/setting-changes.md). The tables whose rows decide what is sent or checked have a trigger that writes one
// row to setting_changes, in the same transaction, for every change: what it was, what it is, who made it and through which route. A
// route, the engine, a migration or a person in psql all reach the same trigger, so a change without its row cannot exist.
//
// This file holds what is the same for every database: the two small tables, the cleaning, and the list of columns of each watched table.
// The trigger of a table is built from that list, so the columns it fires on, the columns it compares and the columns it writes about are
// one list, and a test over the real schema requires every column of a watched table to stand on it or on the list of columns that are not
// recorded, with the reason.

const (
	// SettingChangeKeepDays is how long rows are kept. The server's cleaning job reads the setting SETTING_CHANGES_KEEP_DAYS and falls
	// back to this.
	SettingChangeKeepDays = 400
	// SettingChangeMaxFieldBytes is the most one field may store: a longer value is recorded as its length and "changed".
	SettingChangeMaxFieldBytes = 4096
	// SettingChangeMaxFields is the most fields one row holds; with more, the row holds the first ones and fields_total says how many there were.
	SettingChangeMaxFields = 200
	// SettingChangeSecretNames are the words that make a field a secret by its name, at every depth, also inside lists and steps. A field
	// with one of them in its name is recorded as "changed" and never with a value. "header" is there for the same reason: a header value
	// may carry a token. A harmless name that happens to hold one of the words is left out, which is the safe side. The names the test over
	// the providers' settings found that these words miss follow in SettingChangeExtraSecretNames.
	SettingChangeSecretNames = "password|secret|key|token|credential|encrypted|header|authorization"
	// SettingChangeFailureState is the SQLSTATE a refused save carries, so the server can answer it with a clear sentence.
	SettingChangeFailureState = "BRG01"
)

// SettingChangeExtraSecretNames are secrets the words of SettingChangeSecretNames miss, found by the test that walks every struct of the
// workspace's settings and integrations: a field the code encrypts at a save (its encrypted_ copy is caught by "encrypted") whose plain
// field is not. The plain field is cleared before a save, so these never reach a row; the name is here for a value written by hand. The
// server writes the function that holds the names again at every start, so a name added here is known to the trigger with the version that
// brings it, without a migration.
var SettingChangeExtraSecretNames = []string{"username"}

// SettingChangeSecretPattern is the rule by name, as the trigger's function and the Go tests use it: one alternation of every word.
func SettingChangeSecretPattern() string {
	return strings.Join(append([]string{SettingChangeSecretNames}, SettingChangeExtraSecretNames...), "|")
}

// SettingChangeColumn names a column that is not recorded, and why.
type SettingChangeColumn struct {
	Name   string
	Reason string
}

// SettingChangeTable is one watched table.
type SettingChangeTable struct {
	Name string
	// Which are the columns, comma separated, that name one row: the "which" of a record.
	Which string
	// WorkspaceColumn is the column that holds the workspace's id, or "" when the table has none.
	WorkspaceColumn string
	// Recorded are the columns the trigger fires on and compares. A new setting inside one of the document columns is recorded without
	// anybody doing anything.
	Recorded []string
	// NotRecorded are the columns that change by themselves all day, or that no one sets as a setting, each with its reason.
	NotRecorded []SettingChangeColumn
}

// SettingChangeSystemTables are the watched tables of the system database.
var SettingChangeSystemTables = []SettingChangeTable{
	{
		Name:            "workspaces",
		Which:           "id",
		WorkspaceColumn: "id",
		Recorded:        []string{"name", "settings", "integrations"},
		NotRecorded: []SettingChangeColumn{
			{"id", "the key of the row; it is never written after the row is made"},
			{"created_at", "set once when the workspace is made"},
			{"updated_at", "changes with every save and says nothing about a setting"},
		},
	},
}

// SettingChangeWorkspaceTables are the watched tables of every workspace database.
var SettingChangeWorkspaceTables = []SettingChangeTable{
	{
		Name:  "sender_domains",
		Which: "domain",
		Recorded: []string{
			"daily_cap", "warmup_enabled", "warmup_start_cap", "warmup_steps", "warmup_bad_day_cut_pct", "warmup_min_use_pct", "warmup_cap",
			"warmup_day", "warmup_status", "warmup_gates_enabled", "warmup_hold", "warmup_start_date", "state", "state_reason", "state_by",
			"blocklist_status", "blocklist_since", "provider_shares", "unchecked_share_pct", "feedback_source", "bounce_stop_enabled",
			"bounce_stop_threshold_pct", "bounce_stop_reason", "bounce_stop_changed_by",
		},
		NotRecorded: []SettingChangeColumn{
			{"domain", "the key of the row; it is never written after the row is made"},
			{"last_reason", "the engine's text of each day's judging; the day's own change (warmup_day, warmup_status, warmup_cap) is recorded"},
			{"state_since", "the time of a hold or a release, which the row's own time says"},
			{"blocklist_checked_at", "changes with every check of the block lists, also one that found nothing new"},
			{"vendor_info", "the answer of the last block list check, replaced with every check"},
			{"bounce_stop_changed_at", "the time of a change of the stop's switch, which the row's own time says"},
			{"bounce_stop_today_rate", "today's bounce rate, written by the engine all day"},
			{"bounce_stop_at", "the time the 5% stop fired, which the row's own time says; the hold itself (state) is recorded"},
			{"updated_at", "changes with every save and says nothing about a setting"},
			{"updated_by", "names who saved, which every record says itself"},
		},
	},
	{
		Name:     "night_pauses",
		Which:    "kind,ref",
		Recorded: []string{"mode", "from_time", "to_time"},
		NotRecorded: []SettingChangeColumn{
			{"kind", "the key of the row; it is never written after the row is made"},
			{"ref", "the key of the row; it is never written after the row is made"},
			{"updated_at", "changes with every save and says nothing about a setting"},
			{"updated_by", "names who saved, which every record says itself"},
		},
	},
	{
		Name:            "automations",
		Which:           "id",
		WorkspaceColumn: "workspace_id",
		Recorded: []string{
			"name", "status", "list_id", "category", "tags", "exit_on_reply", "trigger_config", "root_node_id", "nodes", "deleted_at",
		},
		NotRecorded: []SettingChangeColumn{
			{"id", "the key of the row; it is never written after the row is made"},
			{"workspace_id", "the key of the row; it is never written after the row is made"},
			{"trigger_sql", "compiled from trigger_config and written with it, which is recorded"},
			{"stats", "the server's own counts, written on every enrolment and every step; the trigger is not even called for them"},
			{"created_at", "set once when the flow is made"},
			{"updated_at", "changes with every save and says nothing about a setting"},
		},
	},
	{
		Name:            "broadcasts",
		Which:           "id",
		WorkspaceColumn: "workspace_id",
		Recorded: []string{
			"name", "status", "category", "tags", "audience", "schedule", "test_settings", "utm_parameters", "metadata", "winning_template",
			"pause_reason", "data_feed", "tracking_mode",
		},
		NotRecorded: []SettingChangeColumn{
			{"id", "the key of the row; it is never written after the row is made"},
			{"workspace_id", "the key of the row; it is never written after the row is made"},
			{"test_sent_at", "progress, set by the sending itself"},
			{"winner_sent_at", "progress, set by the sending itself"},
			{"test_phase_recipient_count", "a count, written as the sending goes on"},
			{"winner_phase_recipient_count", "a count, written as the sending goes on"},
			{"enqueued_count", "a count, written as the sending goes on"},
			{"created_at", "set once when the broadcast is made"},
			{"updated_at", "changes with every save and says nothing about a setting"},
			{"started_at", "the time the status changed to sending, which the status change records"},
			{"completed_at", "the time the status changed to finished, which the status change records"},
			{"cancelled_at", "the time the status changed to cancelled, which the status change records"},
			{"paused_at", "the time the status changed to paused, which the status change records"},
		},
	},
}

// AllColumns are the recorded and the not recorded columns of the table.
func (t SettingChangeTable) AllColumns() []string {
	columns := append([]string{}, t.Recorded...)
	for _, c := range t.NotRecorded {
		columns = append(columns, c.Name)
	}
	return columns
}

// SettingChangeTableDefinitions returns the DDL for setting_changes and setting_change_failures, the same in the system database and in
// every workspace database (a transaction cannot reach two databases, so each keeps the record of its own tables).
func SettingChangeTableDefinitions() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS setting_changes (
	id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
	workspace_id TEXT NOT NULL DEFAULT '',
	what TEXT NOT NULL,
	which TEXT NOT NULL,
	operation TEXT NOT NULL,
	changes JSONB NOT NULL DEFAULT '{}',
	fields_total INTEGER NOT NULL DEFAULT 0,
	who TEXT NOT NULL DEFAULT '',
	who_name TEXT NOT NULL DEFAULT '',
	who_kind TEXT NOT NULL,
	route TEXT NOT NULL DEFAULT '',
	request_id TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL DEFAULT ''
)`,
		`CREATE INDEX IF NOT EXISTS idx_setting_changes_workspace_at ON setting_changes (workspace_id, at DESC, id DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_setting_changes_what_which ON setting_changes (what, which)`,
		`CREATE INDEX IF NOT EXISTS idx_setting_changes_at ON setting_changes (at)`,
		// How many changes the record could not write, one row for each watched table: the server reads it every five minutes.
		`CREATE TABLE IF NOT EXISTS setting_change_failures (
	table_name TEXT PRIMARY KEY,
	failures BIGINT NOT NULL DEFAULT 0,
	last_failed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	last_sqlstate TEXT NOT NULL DEFAULT ''
)`,
		// Nobody but the owner reads the two tables: not the reports' users, whose rights may come from default privileges.
		`DO $$
DECLARE
	v_role record;
BEGIN
	FOR v_role IN
		SELECT DISTINCT r.rolname
		FROM pg_class c
		CROSS JOIN LATERAL aclexplode(c.relacl) AS a
		JOIN pg_roles r ON r.oid = a.grantee
		WHERE c.oid IN (to_regclass('setting_changes'), to_regclass('setting_change_failures'))
			AND a.grantee <> c.relowner
			AND a.grantee <> 0
	LOOP
		EXECUTE format('REVOKE ALL ON setting_changes, setting_change_failures FROM %I', v_role.rolname);
	END LOOP;
	REVOKE ALL ON setting_changes, setting_change_failures FROM PUBLIC;
END
$$`,
		`CREATE OR REPLACE TRIGGER setting_changes_no_change BEFORE UPDATE OR DELETE ON setting_changes FOR EACH ROW EXECUTE FUNCTION setting_changes_guard()`,
		`CREATE OR REPLACE TRIGGER setting_changes_no_truncate BEFORE TRUNCATE ON setting_changes FOR EACH STATEMENT EXECUTE FUNCTION setting_changes_guard()`,
	}
}

// SettingChangeFunctionDefinitions returns the functions of the record, with the limits and the secret names filled in.
func SettingChangeFunctionDefinitions() []string {
	replacer := strings.NewReplacer(
		"{{SECRET_NAMES}}", SettingChangeSecretPattern(),
		"{{MAX_BYTES}}", strconv.Itoa(SettingChangeMaxFieldBytes),
		"{{MAX_FIELDS}}", strconv.Itoa(SettingChangeMaxFields),
		"BRG01", SettingChangeFailureState,
	)
	definitions := make([]string, 0, len(settingChangeFunctionTemplates))
	for _, template := range settingChangeFunctionTemplates {
		definitions = append(definitions, replacer.Replace(template))
	}
	return definitions
}

// SettingChangeSecretNamesDefinition returns the one function that holds the secret names. The server runs it again at every start, in the
// system database and in every workspace database.
func SettingChangeSecretNamesDefinition() string {
	for _, statement := range SettingChangeFunctionDefinitions() {
		if strings.HasPrefix(statement, "CREATE OR REPLACE FUNCTION setting_changes_hidden_key(") {
			return statement
		}
	}
	panic("the function that holds the secret names is not among the functions of the record of changes")
}

// SettingChangeTriggerDefinitions returns the triggers of one watched table: one for a row made, one for a row deleted, and one for a
// change. The change trigger fires only when the statement names a recorded column, and calls the function only when one of them really
// differs, both in the trigger's own definition, so a write of columns that are not recorded (a flow's statistics, a bounce rate) never
// calls it.
func SettingChangeTriggerDefinitions(t SettingChangeTable) []string {
	arguments := []string{quoteSettingChangeLiteral(t.Which), quoteSettingChangeLiteral(t.WorkspaceColumn)}
	differs := make([]string, 0, len(t.Recorded))
	for _, column := range t.Recorded {
		arguments = append(arguments, quoteSettingChangeLiteral(column))
		differs = append(differs, fmt.Sprintf("OLD.%s IS DISTINCT FROM NEW.%s", column, column))
	}
	call := "EXECUTE FUNCTION record_setting_change(" + strings.Join(arguments, ", ") + ")"
	// CREATE OR REPLACE takes a lock that lets the table be read, where DROP TRIGGER takes one that does not: the migration of the system
	// database holds it while it reads the list of workspaces on another connection.
	return []string{
		`CREATE OR REPLACE TRIGGER setting_change_made AFTER INSERT ON ` + t.Name + ` FOR EACH ROW ` + call,
		`CREATE OR REPLACE TRIGGER setting_change_changed AFTER UPDATE OF ` + strings.Join(t.Recorded, ", ") + ` ON ` + t.Name +
			` FOR EACH ROW WHEN (` + strings.Join(differs, " OR ") + `) ` + call,
		`CREATE OR REPLACE TRIGGER setting_change_deleted AFTER DELETE ON ` + t.Name + ` FOR EACH ROW ` + call,
	}
}

func quoteSettingChangeLiteral(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// SettingChangeDropTriggerDefinitions returns the statements that take the triggers of the tables off, the first step of the way back
// to a version that does not know the record: the version before it sets no kind of change, so its changes would say "direct", and a
// broken record would stop them. The tables and functions may stay, nothing reads them.
func SettingChangeDropTriggerDefinitions(tables []SettingChangeTable) []string {
	var statements []string
	for _, t := range tables {
		for _, name := range []string{"setting_change_made", "setting_change_changed", "setting_change_deleted"} {
			statements = append(statements, "DROP TRIGGER IF EXISTS "+name+" ON "+t.Name)
		}
	}
	return statements
}

// SettingChangeSystemDefinitions is the whole record for the system database: its tables, its functions and the triggers of the watched
// system tables. Shared verbatim by internal/database/init.go and the migration that adds it, so a fresh install and an upgraded one
// cannot drift. Every statement may run twice.
func SettingChangeSystemDefinitions() []string {
	return settingChangeDefinitions(SettingChangeSystemTables)
}

// SettingChangeWorkspaceDefinitions is the whole record for a workspace database, as SettingChangeSystemDefinitions is for the system one.
func SettingChangeWorkspaceDefinitions() []string {
	return settingChangeDefinitions(SettingChangeWorkspaceTables)
}

func settingChangeDefinitions(tables []SettingChangeTable) []string {
	// The functions come first: the triggers of setting_changes name one of them.
	statements := append([]string{}, SettingChangeFunctionDefinitions()...)
	statements = append(statements, SettingChangeTableDefinitions()...)
	for _, t := range tables {
		statements = append(statements, SettingChangeTriggerDefinitions(t)...)
	}
	return statements
}

// SettingChangeNoSetting lists every other table of the system database and of the workspace databases, with why the record does not watch it.
// A test reads the real schema of both databases: a table that is on neither this list nor the watched ones fails it, so a new table cannot
// appear without somebody deciding whether it holds a setting. Tables of people's data and of the sending's own work are never watched: no
// player data goes into the record.
var SettingChangeNoSetting = map[string]string{
	// both databases
	"setting_changes":         "the record itself",
	"setting_change_failures": "the record's own counter",
	// the system database
	"users":                 "a person's account; the rights of people and API keys are one more trigger when wanted, not in the first cut",
	"user_sessions":         "sign-in sessions, written on every sign-in",
	"user_workspaces":       "the rights of a person in a workspace: one more trigger when wanted, not in the first cut",
	"workspace_invitations": "invitations of people, no sending setting",
	"federated_identities":  "the sign-in identities of people",
	"tasks":                 "the server's own work, written all day",
	"settings":              "the server's own key and value settings (the system's mail and its secrets), not a workspace's sending setting; one more trigger when wanted",
	"audit_logs":            "the licensed audit log, which this record neither uses nor changes",
	// the workspace databases
	"contacts":                     "people's data; none of it goes into the record",
	"contact_lists":                "people's data (who is on which list); none of it goes into the record",
	"contact_segments":             "people's data (who is in which segment); none of it goes into the record",
	"contact_segment_queue":        "the server's own queue of contacts to look at again",
	"contact_timeline":             "people's data (what each contact did); none of it goes into the record",
	"custom_events":                "people's data (events of each contact); none of it goes into the record",
	"message_history":              "what was sent to whom, written with every email",
	"message_attachments":          "files of sent emails",
	"inbound_webhook_events":       "what the providers told us, written all day",
	"email_queue":                  "the queue, written with every email",
	"email_suppressions":           "the addresses not mailed (people's data); lifting a block is one more trigger when wanted",
	"email_suppression_lifts":      "the lift audit of the address check; lifting a block is one more trigger when wanted",
	"lists":                        "lists: one more trigger when wanted, not in the first cut",
	"templates":                    "templates: one more trigger when wanted, not in the first cut",
	"segments":                     "segment definitions: one more trigger when wanted, not in the first cut",
	"transactional_notifications":  "transactional notifications: one more trigger when wanted, not in the first cut",
	"webhook_subscriptions":        "outgoing webhooks: one more trigger when wanted, not in the first cut",
	"webhook_deliveries":           "the deliveries of outgoing webhooks, written all day",
	"contact_automations":          "the progress of each person in a flow, written all day",
	"automation_node_executions":   "the progress of each person in a flow, written all day",
	"automation_trigger_log":       "who a flow was triggered for, written as flows run",
	"sender_domain_log":            "the warm-up engine's own log of each day",
	"sender_pool_cursors":          "the position of each sender pool, written with every send",
	"send_decision_differences":    "the comparison of the send decision's counts, written every minute",
	"send_decision_questions":      "the comparison of the send decision's counts, written every minute",
	"email_validation_jobs":        "the address check's jobs: its settings are in the workspace's integration, which is recorded",
	"email_validation_rows":        "the address check's own rows (people's addresses)",
	"email_validation_daily":       "the address check's day counts",
	"email_validation_state":       "the address check's own state",
	"email_validation_pace_starts": "the address check's own pace",
	"email_validation_lane_checks": "the address check's own lanes",
	"blog_categories":              "blog content, not a sending setting",
	"blog_posts":                   "blog content, not a sending setting",
	"blog_themes":                  "blog content, not a sending setting",
	"annotations":                  "markers drawn over the analytics charts",
	"monthly_usage":                "monthly usage counts",
	"web_goals":                    "web analytics",
	"web_pages":                    "web analytics",
	"web_sessions":                 "web analytics",
	"web_sessions_y":               "web analytics",
}
