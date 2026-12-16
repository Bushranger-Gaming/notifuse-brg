package schema

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/Notifuse/notifuse/internal/domain"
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
	// SettingChangeKeepDaysFloor is the fewest days rows are kept: a setting below it is raised to it, and clean_setting_changes refuses to
	// delete rows younger than it, so a mistaken value cannot wipe the record of what changed in the last month.
	SettingChangeKeepDaysFloor = 30
	// SettingChangeMaxFieldBytes is the most one field may store: a longer value is recorded as its length and "changed".
	SettingChangeMaxFieldBytes = 4096
	// SettingChangeMaxFields is the most fields one row holds. The walk stops after that many: fields_total then says 201, which means "more
	// than 200", and the row holds the first 200.
	SettingChangeMaxFields = 200
	// SettingChangeMaxDepth is how deep the walk goes into a document: what lies below is recorded as "changed" and no more.
	SettingChangeMaxDepth = 12
	// SettingChangeLockTimeout is how long the trigger waits for each lock on the record's tables. A locked table is a failure of the record
	// like any other, and the 5% stop must not wait for it: every wait is bounded by this, and the count of failures has the same bound. A
	// change that meets several locked things can wait this long for each of them; no total is promised.
	SettingChangeLockTimeout = "2s"
	// SettingChangeSecretNames are the words that make a field a secret by its name, at every depth, also inside lists and steps. A field
	// with one of them in its name is recorded as "changed" and never with a value. "header" is there for the same reason: a header value
	// may carry a token. "username" is encrypted at a save like a password, and its plain field is cleared before the save, so the word is
	// for a value written by hand. A harmless name that happens to hold one of the words is left out, which is the safe side. This is the
	// one list: the function in the database is made from it, and the test that walks every provider's settings fails when a field the code
	// encrypts is not caught by it (add the name here and write the function again in a migration).
	SettingChangeSecretNames = "password|secret|key|token|credential|encrypted|header|authorization|username"
	// SettingChangeFreeTextColumns are the columns whose documents hold free texts (the steps of a flow, a broadcast's variations, its data
	// feed, its metadata): there, a field named like a text is never recorded as its text, only as "changed" with its length.
	SettingChangeFreeTextColumns = "nodes|test_settings|data_feed|metadata"
	// SettingChangeFreeTextNames are the field names of free texts: subjects, bodies, messages, titles. The message nodes of a flow are the email
	// node (template_id and subject_override: "subject" is here), the Novu message node (workflow_id, title, body: "title" was missing and is
	// here now) and the webhook node (url and headers, no text of a message).
	SettingChangeFreeTextNames = "subject|title|body|html|mjml|text|message|content|preview|description|caption|note|comment"
	// SettingChangeReadableNames are the field names whose strings stay readable in a row, at any depth: the known setting fields, which hold an
	// id, an enum, a time zone, a language, a time or a link (a link is cut to its scheme and host). THE RULE: a string is recorded with its text
	// only at one of these, at the three paths of a reason and at a sender's own address; any other string is recorded as its length, so a
	// text somebody typed (a prompt, a template's blocks, a display name, a phone number in a condition) is never in the table, and a field that
	// is new is private until it is listed here. A number and a flag keep their values, except the values of a condition. A value over
	// SettingChangeMaxPlainChars characters is a length whatever its name.
	SettingChangeReadableNames = `id|[a-z0-9_]+_ids?|type|[a-z0-9_]+_type|kind|[a-z0-9_]+_kind|status|[a-z0-9_]+_status|state|mode|[a-z0-9_]+_mode|category|name|` +
		`timezone|default_language|language|languages|provider|group|unit|operator|[a-z0-9_]+_operator|frequency|scope|[a-z0-9_]+_scope|source|[a-z0-9_]+_source|` +
		`region|host|domain|url|[a-z0-9_]+_url|endpoint|[a-z0-9_]+_endpoint|from|to|until|since|date|[a-z0-9_]+_(at|date|time|since|until)|day|decision_shadow|tags|lists|segments|` +
		`field_name|table|event_name|custom_event_name|goal_name|by|[a-z0-9_]+_by|template|[a-z0-9_]+_template|list|selection|direction|currency|locale|ref|version|[a-z0-9_]+_version|format|level|` +
		`bucket|platform|[a-z0-9_]+_platforms|[a-z0-9_]+_categories|[a-z0-9_]+_domains|[a-z0-9_]+_provider|[a-z0-9_]+_stream|[a-z0-9_]+_consent|[a-z0-9_]+_hostname|hostname|[a-z0-9_]+_utc`
	// SettingChangeMaxPlainChars is the longest string that is kept as its text, at a field that is readable: a longer one is free text.
	SettingChangeMaxPlainChars = 120
	// SettingChangePersonalNames are the names of fields that hold the name of a person, whatever else the rule says: who switched the pause of
	// all marketing on.
	SettingChangePersonalNames = "by_name"
	// SettingChangeConditionValueNames are the names of the fields, inside a condition (the trigger of a flow, a filter or a branch step), that
	// hold what a contact's data is compared with: a phone number, a surname, a number. Whatever type they are, they are recorded as a length.
	SettingChangeConditionValueNames = "string_values|number_values|timeframe_values|value|value_2|json_path"
	// SettingChangeSegmentPattern is what an object key or the id of a list entry must look like to be written into a path. Anything else
	// is never written: a list entry is named by its position, and an object key is not told, only that its parent changed.
	SettingChangeSegmentPattern = `^[A-Za-z0-9_.:-]{1,64}$`
	// SettingChangeFreeTextWhole are the columns that are a free text as a whole: a broadcast's pause reason can carry a recipient and an address.
	SettingChangeFreeTextWhole = "pause_reason"
	// SettingChangeSenderPath is where an email address may be kept as it is: a sender's own address and its reply address, in the integrations,
	// and only when the whole value is one address.
	SettingChangeSenderPath = `^integrations\[[^\]]*\]\.email_provider\.senders\[[^\]]*\]\.(email|reply_to)$`
	// SettingChangeReasonPaths are the only paths of a reason that is kept as a text, cleaned of addresses and links: the integration's
	// disabled_reason, the reason of the pause of all marketing and a sender domain's state_reason. A key named "reason" anywhere else is a free
	// text (its length only), and nothing is a reason by the end of its name. A broadcast's pause_reason is a free text as a whole
	// (SettingChangeFreeTextWhole).
	SettingChangeReasonPaths = `^(integrations\[[^\]]*\]\.disabled_reason|settings\.sending_rules\.marketing_pause\.reason|state_reason)$`
	// SettingChangeSlowdownMaxDays is how far ahead the end of a destination slowdown may be for the change to count as a stop: the sending
	// writes 24 hours at most, and a value Go cannot read as a time would make the workspace unloadable.
	SettingChangeSlowdownMaxDays = 400
	// SettingChangeFailureState is the SQLSTATE a refused save carries, so the server can answer it with a clear sentence.
	SettingChangeFailureState = "BRG01"
)

// SettingChangeKeepDaysFor is how many days rows are kept for a configured number: none or less is the default, and a number under the floor is
// the floor.
func SettingChangeKeepDaysFor(configured int) int {
	switch {
	case configured < 1:
		return SettingChangeKeepDays
	case configured < SettingChangeKeepDaysFloor:
		return SettingChangeKeepDaysFloor
	}
	return configured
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
	// NotRecordedPaths are fields inside a recorded document that change by themselves, as dotted paths from the column (data the server fetched
	// is no setting, nor is a key encrypted again at every save), each with its reason.
	NotRecordedPaths []SettingChangeColumn
	// LengthOnly are the recorded columns that are a text somebody typed as a whole (the name of a broadcast or a flow): recorded as the length
	// of what it was and what it is, never as the text.
	LengthOnly []string
	// StopMayDiffer is the stop rule's own short list (setting_change_only_stops, see the description above the lists of tables): the columns
	// that may differ between the two rows of a change that only stops something, because the save stamps them. It is not the NotRecorded
	// list, which holds what changes by itself all day: a column is on this one only when it is a time stamp or says who saved. Every other
	// column of the row, the key, the ids and the data the server fetched included, must be equal on both sides.
	StopMayDiffer []SettingChangeColumn
}

// The stop rule. When the record cannot be written, a change that only stops something goes through all the same, for a person, a key and a
// change by hand (docs/setting-changes.md, "When the record itself fails"). The whole closed list lives in one SQL function,
// setting_change_only_stops, which compares the two whole rows: the fields of a stop have the stopping value, the fields that go with it
// may change (they are named in the function, beside the rule they belong to), the columns of StopMayDiffer may change, and no other field
// of the row differs. What is a stop:
//
//	workspaces      the pause of all marketing switched on; an integration's sending switched off; an integration's limit per minute
//	                lowered, or added where there was none; a destination slowdown added or made stronger, exactly (see the function)
//	broadcasts      the status to paused (from scheduled, processing or processed, the ones the pause route takes) or to cancelled
//	automations     the status to paused
//	sender_domains  the state to a hold, from active or from another hold, with the block list verdict that comes with a listing's hold; the
//	                growth hold switched on; the daily limit lowered. A domain with no row yet is made by an insert first: a row that is the
//	                default row of the product, or only differs from it by stops, goes through (setting_change_fresh_row_only_stops)
//
// Not stops, and so refused while the record is broken: raising, resuming, releasing or switching on anything; the numbers of an
// integration's throttle (lowering the window's total raises the share a destination inherits, and lowering a group's limit can change which
// group is the exempt largest); the night pause going from "never" to "hours", which the settled list does not name.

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
		NotRecordedPaths: []SettingChangeColumn{
			{"settings.encrypted_secret_key", "encrypted again with a new nonce at every full save of the workspace, so it differs each time and the key it holds does not"},
		},
		StopMayDiffer: []SettingChangeColumn{
			{"updated_at", "stamped by every save"},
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
			"bounce_stop_threshold_pct", "bounce_stop_reason", "bounce_stop_changed_by", "bounce_stop_at",
		},
		NotRecorded: []SettingChangeColumn{
			{"domain", "the key of the row; it is never written after the row is made"},
			{"last_reason", "the engine's text of each day's judging; the day's own change (warmup_day, warmup_status, warmup_cap) is recorded"},
			{"state_since", "the time of a hold or a release, which the row's own time says"},
			{"blocklist_checked_at", "changes with every check of the block lists, also one that found nothing new"},
			{"vendor_info", "the answer of the last block list check, replaced with every check"},
			{"bounce_stop_changed_at", "the time of a change of the stop's switch, which the row's own time says"},
			{"bounce_stop_today_rate", "today's bounce rate, written by the engine all day"},
			{"updated_at", "changes with every save and says nothing about a setting"},
			{"updated_by", "names who saved, which every record says itself"},
		},
		StopMayDiffer: []SettingChangeColumn{
			{"updated_at", "stamped by every save"},
			{"updated_by", "names who saved"},
			{"state_since", "the time of a hold, which goes with the hold"},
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
		LengthOnly: []string{"name"},
		NotRecorded: []SettingChangeColumn{
			{"id", "the key of the row; it is never written after the row is made"},
			{"workspace_id", "the key of the row; it is never written after the row is made"},
			{"trigger_sql", "compiled from trigger_config and written with it, which is recorded"},
			{"stats", "the server's own counts, written on every enrolment and every step; the trigger is not even called for them"},
			{"created_at", "set once when the flow is made"},
			{"updated_at", "changes with every save and says nothing about a setting"},
		},
		StopMayDiffer: []SettingChangeColumn{
			{"updated_at", "stamped by every save"},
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
		LengthOnly: []string{"name"},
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
		NotRecordedPaths: []SettingChangeColumn{
			{"data_feed.global_feed_data", "what the server fetched from the feed is no setting; it is replaced with every fetch"},
			{"data_feed.global_feed_fetched_at", "the time of the last fetch of the feed, which the server writes"},
		},
		StopMayDiffer: []SettingChangeColumn{
			{"updated_at", "stamped by every save"},
			{"paused_at", "the time of a pause, which goes with the pause"},
			{"cancelled_at", "the time of a cancel, which goes with the cancel"},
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
		// How many changes the record could not write, one row for each watched table, with who made the last (kind and id: no name, no address)
		// and which row it was: the server reads it every five minutes.
		`CREATE TABLE IF NOT EXISTS setting_change_failures (
	table_name TEXT PRIMARY KEY,
	failures BIGINT NOT NULL DEFAULT 0,
	last_failed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	last_sqlstate TEXT NOT NULL DEFAULT '',
	last_who_kind TEXT NOT NULL DEFAULT '',
	last_who TEXT NOT NULL DEFAULT '',
	last_which TEXT NOT NULL DEFAULT ''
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

// SettingChangeFunctionDefinitions returns the functions of the record, with the limits, the names and the lists of columns filled in.
func SettingChangeFunctionDefinitions() []string {
	arguments := []string{
		"{{SECRET_NAMES}}", SettingChangeSecretNames,
		"{{MAX_BYTES}}", strconv.Itoa(SettingChangeMaxFieldBytes),
		"{{MAX_FIELDS}}", strconv.Itoa(SettingChangeMaxFields),
		"{{MAX_DEPTH}}", strconv.Itoa(SettingChangeMaxDepth),
		"{{LOCK_TIMEOUT}}", SettingChangeLockTimeout,
		"{{FREE_TEXT_COLUMNS}}", SettingChangeFreeTextColumns,
		"{{FREE_TEXT_NAMES}}", SettingChangeFreeTextNames,
		"{{FREE_TEXT_WHOLE}}", SettingChangeFreeTextWhole,
		"{{SENDER_PATH}}", SettingChangeSenderPath,
		"{{REASON_PATHS}}", SettingChangeReasonPaths,
		"{{SLOWDOWN_MAX_DAYS}}", strconv.Itoa(SettingChangeSlowdownMaxDays),
		"{{DEFAULT_RATE}}", strconv.Itoa(domain.DefaultEmailRatePerMinute),
		"{{READABLE_NAMES}}", SettingChangeReadableNames,
		"{{MAX_PLAIN_CHARS}}", strconv.Itoa(SettingChangeMaxPlainChars),
		"{{PERSONAL_NAMES}}", SettingChangePersonalNames,
		"{{CONDITION_VALUE_NAMES}}", SettingChangeConditionValueNames,
		"{{SEED_DAILY_CAP}}", strconv.Itoa(domain.SenderDomainSeedDailyCap),
		"{{MIN_KEEP_DAYS}}", strconv.Itoa(SettingChangeKeepDaysFloor),
		"{{SEGMENT_PATTERN}}", SettingChangeSegmentPattern,
		"BRG01", SettingChangeFailureState,
	}
	for _, t := range allSettingChangeTables() {
		var columns []string
		for _, c := range t.StopMayDiffer {
			columns = append(columns, c.Name)
		}
		arguments = append(arguments, "{{STOP_MAY_DIFFER:"+t.Name+"}}", settingChangeTextArray(columns))
	}
	replacer := strings.NewReplacer(arguments...)
	definitions := make([]string, 0, len(settingChangeFunctionTemplates))
	for _, template := range settingChangeFunctionTemplates {
		definitions = append(definitions, replacer.Replace(template))
	}
	return definitions
}

func allSettingChangeTables() []SettingChangeTable {
	return append(append([]SettingChangeTable{}, SettingChangeSystemTables...), SettingChangeWorkspaceTables...)
}

// settingChangeTextArray is a SQL array of texts, typed also when it is empty.
func settingChangeTextArray(names []string) string {
	quoted := make([]string, 0, len(names))
	for _, name := range names {
		quoted = append(quoted, quoteSettingChangeLiteral(name))
	}
	return "ARRAY[" + strings.Join(quoted, ", ") + "]::text[]"
}

var settingChangeFunctionName = regexp.MustCompile(`^CREATE OR REPLACE FUNCTION (\w+)\(`)

// SettingChangeFunctionNames are the names of the functions of the record.
func SettingChangeFunctionNames() []string {
	var names []string
	for _, definition := range settingChangeFunctionTemplates {
		names = append(names, settingChangeFunctionName.FindStringSubmatch(definition)[1])
	}
	return names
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
	// The fields of a recorded document that change by themselves are named after the columns, with a dash: the function leaves them out.
	for _, path := range t.NotRecordedPaths {
		arguments = append(arguments, quoteSettingChangeLiteral("-"+path.Name))
	}
	// The columns that are a text as a whole are named with a "!": the function records their length and no text.
	for _, column := range t.LengthOnly {
		arguments = append(arguments, quoteSettingChangeLiteral("!"+column))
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
	"email_validation_server_days": "the address check's day counts per checker server",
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
