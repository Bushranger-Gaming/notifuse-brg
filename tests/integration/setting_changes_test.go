//go:build integration

package integration

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/tests/testutil"
)

// The record of changes through the real server (docs/setting-changes.md): every route of the first cut that changes one of the five watched
// tables is driven, an owner makes the change, and the record holds exactly what it should: who, the route, the request id, and no row that
// says "direct". A route that writes a watched table and is in none of the lists below fails the second test.

// settingChangesRootEmail is the platform's root user of the harness (RootEmail in its configuration).
const settingChangesRootEmail = "test@example.com"

// wantRow is one row a route must write, exactly: from which database, for which table, which operation, which row, and every field with its
// entry, no more and no fewer. In Which and in the fields {ws} {integ} {created} {auto} {bcast} {list} {domain} {user} {newws} are the ids of
// this run, and {wsname} {integname} {username} {until} the names and the time it was made with. An entry is JSON, and "~" in place of a value
// says "there, whatever it is": for a time or an id that the server draws, and for nothing else (TestSettingChanges_TildeIsOnlyForTimesAndIds).
type wantRow struct {
	Source, What, Operation, Which string
	Fields                         map[string]string
	// Group are fields that come in numbers the product decides, as the default filters of a new workspace do: every field that starts with it
	// is "<group><id>]", holds an object with that id and a name (on the side the operation says), and the names are exactly GroupNames. The rest
	// of the row is exact.
	Group      string
	GroupNames []string
}

// defaultFilterNames are the names of the rules a new workspace starts with, as the product defines them.
func defaultFilterNames() []string {
	var names []string
	for _, filter := range domain.DefaultWebFilters() {
		names = append(names, filter.Name)
	}
	return names
}

// "~" in a wanted entry says "whatever is there", and is for times and ids only: the leaf of the path says which.
var tildeLeaf = regexp.MustCompile(`(_at|since|until|filters_version)$`)

func TestSettingChanges_TildeIsOnlyForTimesAndIds(t *testing.T) {
	for route, rows := range settingChangeDriven {
		for _, row := range rows {
			for path, entry := range row.Fields {
				if strings.Contains(entry, `"~"`) {
					assert.Regexp(t, tildeLeaf, path, "%s: ~ stands for anything, and only a time or an id is anything", route)
				}
			}
		}
	}
}

// settingChangeDriven are the routes the first test drives, each with the rows it must write: all of them, exactly.
var settingChangeDriven = map[string][]wantRow{
	"workspaces.create": {{"system", "workspaces", "made", "{newws}", map[string]string{
		"integrations": `{"new":[]}`, "name": `{"new":"Made by the record test"}`,
		"settings.blog_enabled": `{"new":false}`, "settings.default_language": `{"new":"en"}`,
		"settings.email_tracking.clicks_enabled": `{"new":true}`, "settings.email_tracking.opens_enabled": `{"new":true}`,
		"settings.email_tracking.unknown_consent": `{"new":"track"}`, "settings.email_tracking_enabled": `{"new":true}`,
		"settings.file_manager.access_key": `{"changed":true}`, "settings.file_manager.bucket": `{"new":""}`,
		"settings.file_manager.endpoint": `{"new":""}`, "settings.file_manager.force_path_style": `{"new":false}`,
		"settings.languages": `{"new":["en"]}`, "settings.timezone": `{"new":"UTC"}`,
		"settings.web_analytics.bounce_threshold_seconds": `{"new":10}`, "settings.web_analytics.enabled": `{"new":false}`,
		"settings.web_analytics.filters_version": `{"new":"~"}`, "settings.web_analytics.geo_coordinates_precision": `{"new":2}`,
		"settings.web_analytics.geo_enabled": `{"new":true}`, "settings.web_analytics.geo_store_city": `{"new":true}`,
		"settings.web_analytics.geo_store_region": `{"new":true}`, "settings.web_analytics.identify_from_email_links": `{"new":false}`,
	}, "settings.web_analytics.filters[", defaultFilterNames()}},
	"workspaces.update": {{"system", "workspaces", "changed", "{ws}", map[string]string{
		"name":                      `{"old":"{wsname}","new":"Renamed by the record test"}`,
		"settings.default_language": `{"old":"","new":"en"}`,
		"settings.languages":        `{"new":["en"]}`,
		"settings.timezone":         `{"old":"UTC","new":"Europe/Paris"}`,
	}, "", nil}},
	"workspaces.updateSendingRules": {{"system", "workspaces", "changed", "{ws}", map[string]string{
		"settings.sending_rules.bounce_alert.rate_pct": `{"old":3,"new":4}`,
	}, "", nil}},
	"marketingPause.set": {{"system", "workspaces", "changed", "{ws}", map[string]string{
		"settings.sending_rules.marketing_pause.by":      `{"changed":true}`,
		"settings.sending_rules.marketing_pause.by_name": `{"changed":true,"new_length":{usernamelength}}`,
		"settings.sending_rules.marketing_pause.on":      `{"new":true}`,
		"settings.sending_rules.marketing_pause.reason":  `{"new":"wrong price"}`,
		"settings.sending_rules.marketing_pause.since":   `{"new":"~"}`,
	}, "", nil}},
	"sendDecision.setShadow": {{"system", "workspaces", "changed", "{ws}", map[string]string{
		"settings.sending_rules.decision_shadow": `{"old":"off","new":"on"}`,
	}, "", nil}},
	"workspaces.setIntegrationEnabled": {{"system", "workspaces", "changed", "{ws}", map[string]string{
		"integrations[{integ}].disabled_at":     `{"new":"~"}`,
		"integrations[{integ}].disabled_by":     `{"new":"{user}"}`,
		"integrations[{integ}].disabled_reason": `{"new":"a quiet hour"}`,
		"integrations[{integ}].enabled":         `{"new":false}`,
	}, "", nil}},
	"workspaces.updateIntegration": {{"system", "workspaces", "changed", "{ws}", map[string]string{
		"integrations[{integ}].name": `{"old":"{integname}","new":"Renamed integration"}`,
	}, "", nil}},
	"workspaces.applyDefaultThrottle": {{"system", "workspaces", "changed", "{ws}", map[string]string{
		"integrations[{integ}].email_provider.rate_limit_per_minute":           `{"old":25,"new":6}`,
		"integrations[{integ}].email_provider.throttle.enabled":                `{"new":true}`,
		"integrations[{integ}].email_provider.throttle.group_limits.apple":     `{"new":20}`,
		"integrations[{integ}].email_provider.throttle.group_limits.gmail":     `{"new":15}`,
		"integrations[{integ}].email_provider.throttle.group_limits.microsoft": `{"new":20}`,
		"integrations[{integ}].email_provider.throttle.group_limits.other":     `{"new":50}`,
		"integrations[{integ}].email_provider.throttle.group_limits.yahoo":     `{"new":10}`,
		"integrations[{integ}].email_provider.throttle.max_per_window":         `{"new":50}`,
		"integrations[{integ}].email_provider.throttle.per_destination":        `{"new":true}`,
		"integrations[{integ}].email_provider.throttle.spread_randomly":        `{"new":true}`,
		"integrations[{integ}].email_provider.throttle.window_seconds":         `{"new":300}`,
	}, "", nil}},
	"integrations.setDestinationSlowdown": {{"system", "workspaces", "changed", "{ws}", map[string]string{
		"integrations[{integ}].email_provider.destination_slowdowns[#0].factor": `{"new":0.5}`,
		"integrations[{integ}].email_provider.destination_slowdowns[#0].group":  `{"new":"gmail"}`,
		"integrations[{integ}].email_provider.destination_slowdowns[#0].reason": `{"changed":true,"new_length":10}`,
		"integrations[{integ}].email_provider.destination_slowdowns[#0].until":  `{"new":"{until}"}`,
	}, "", nil}},
	"integrations.clearDestinationSlowdown": {{"system", "workspaces", "changed", "{ws}", map[string]string{
		"integrations[{integ}].email_provider.destination_slowdowns[#0].factor": `{"old":0.5}`,
		"integrations[{integ}].email_provider.destination_slowdowns[#0].group":  `{"old":"gmail"}`,
		"integrations[{integ}].email_provider.destination_slowdowns[#0].reason": `{"changed":true,"old_length":10}`,
		"integrations[{integ}].email_provider.destination_slowdowns[#0].until":  `{"old":"{until}"}`,
	}, "", nil}},
	"workspaces.createIntegration": {{"system", "workspaces", "changed", "{ws}", map[string]string{
		"integrations[{created}]": `{"new":{"id":"{created}","type":"email_validation","name":"Probe"}}`,
	}, "", nil}},
	"workspaces.deleteIntegration": {{"system", "workspaces", "changed", "{ws}", map[string]string{
		"integrations[{created}]": `{"old":{"id":"{created}","type":"email_validation","name":"Probe"}}`,
	}, "", nil}},
	"senderDomains.update": {
		{"workspace", "sender_domains", "made", "{domain}", map[string]string{
			"bounce_stop_threshold_pct": `{"new":5}`, "daily_cap": `{"new":480}`, "state": `{"new":"active"}`, "state_by": `{"new":""}`,
			"warmup_bad_day_cut_pct": `{"new":25}`, "warmup_enabled": `{"new":false}`, "warmup_min_use_pct": `{"new":50}`, "warmup_start_cap": `{"new":500}`,
			"warmup_steps[#0].growth_pct": `{"new":25}`, "warmup_steps[#0].until_day": `{"new":5}`,
			"warmup_steps[#1].growth_pct": `{"new":15}`, "warmup_steps[#1].until_day": `{"new":10}`,
			"warmup_steps[#2].growth_pct": `{"new":10}`, "warmup_steps[#2].until_day": `{"new":14}`,
			"warmup_steps[#3].growth_pct": `{"new":3}`,
		}, "", nil},
		{"workspace", "sender_domains", "changed", "{domain}", map[string]string{"daily_cap": `{"old":480,"new":600}`}, "", nil},
	},
	"nightPause.set": {{"workspace", "night_pauses", "made", "sender:{domain}", map[string]string{
		"from_time": `{"new":"01:00"}`, "mode": `{"new":"hours"}`, "to_time": `{"new":"06:00"}`,
	}, "", nil}},
	"automations.create": {{"workspace", "automations", "made", "{auto}", map[string]string{
		"exit_on_reply": `{"new":false}`, "list_id": `{"new":"{list}"}`, "name": `{"changed":true,"new_length":4}`,
		"nodes[n1]": `{"new":{"id":"n1","type":"delay"}}`, "root_node_id": `{"new":"n1"}`, "status": `{"new":"draft"}`, "tags": `{"new":[]}`,
		"trigger_config.custom_event_name": `{"new":"signed_up"}`, "trigger_config.event_kind": `{"new":"custom_event"}`, "trigger_config.frequency": `{"new":"every_time"}`,
	}, "", nil}},
	"automations.update": {{"workspace", "automations", "changed", "{auto}", map[string]string{
		"name": `{"changed":true,"old_length":4,"new_length":12}`,
	}, "", nil}},
	"automations.activate": {{"workspace", "automations", "changed", "{auto}", map[string]string{
		"status": `{"old":"draft","new":"live"}`,
	}, "", nil}},
	"automations.pause": {{"workspace", "automations", "changed", "{auto}", map[string]string{
		"status": `{"old":"live","new":"paused"}`,
	}, "", nil}},
	"automations.delete": {{"workspace", "automations", "deleted", "{auto}", map[string]string{
		"deleted_at": `{"new":"~"}`,
	}, "", nil}},
	"broadcasts.create": {{"workspace", "broadcasts", "made", "{bcast}", map[string]string{
		"audience.exclude_unsubscribed": `{"new":true}`, "audience.list": `{"new":"{list}"}`, "name": `{"changed":true,"new_length":9}`,
		"schedule.is_scheduled": `{"new":false}`, "schedule.use_recipient_timezone": `{"new":false}`, "status": `{"new":"draft"}`, "tags": `{"new":[]}`,
		"test_settings.auto_send_winner": `{"new":false}`, "test_settings.enabled": `{"new":false}`, "test_settings.sample_percentage": `{"new":0}`,
		"test_settings.variations": `{"new":[]}`,
	}, "", nil}},
	"broadcasts.update": {{"workspace", "broadcasts", "changed", "{bcast}", map[string]string{
		"name": `{"changed":true,"old_length":9,"new_length":17}`,
	}, "", nil}},
	"broadcasts.pause": {{"workspace", "broadcasts", "changed", "{bcast}", map[string]string{
		"status": `{"old":"processing","new":"paused"}`,
	}, "", nil}},
	"broadcasts.resume": {{"workspace", "broadcasts", "changed", "{bcast}", map[string]string{
		"status": `{"old":"paused","new":"processing"}`,
	}, "", nil}},
	"broadcasts.delete": {{"workspace", "broadcasts", "deleted", "{bcast}", map[string]string{
		"audience.exclude_unsubscribed": `{"old":true}`, "audience.list": `{"old":"{list}"}`, "name": `{"changed":true,"old_length":17}`,
		"schedule.is_scheduled": `{"old":false}`, "schedule.use_recipient_timezone": `{"old":false}`, "status": `{"old":"draft"}`, "tags": `{"old":[]}`,
		"test_settings.auto_send_winner": `{"old":false}`, "test_settings.enabled": `{"old":false}`, "test_settings.sample_percentage": `{"old":0}`,
		"test_settings.variations": `{"old":[]}`,
	}, "", nil}},
	"workspaces.delete": {{"system", "workspaces", "deleted", "{newws}", map[string]string{
		"integrations": `{"old":[]}`, "name": `{"old":"Made by the record test"}`,
		"settings.blog_enabled": `{"old":false}`, "settings.default_language": `{"old":"en"}`,
		"settings.email_tracking.clicks_enabled": `{"old":true}`, "settings.email_tracking.opens_enabled": `{"old":true}`,
		"settings.email_tracking.unknown_consent": `{"old":"track"}`, "settings.email_tracking_enabled": `{"old":true}`,
		"settings.file_manager.access_key": `{"changed":true}`, "settings.file_manager.bucket": `{"old":""}`,
		"settings.file_manager.endpoint": `{"old":""}`, "settings.file_manager.force_path_style": `{"old":false}`,
		"settings.languages": `{"old":["en"]}`, "settings.timezone": `{"old":"UTC"}`,
		"settings.web_analytics.bounce_threshold_seconds": `{"old":10}`, "settings.web_analytics.enabled": `{"old":false}`,
		"settings.web_analytics.filters_version": `{"old":"~"}`, "settings.web_analytics.geo_coordinates_precision": `{"old":2}`,
		"settings.web_analytics.geo_enabled": `{"old":true}`, "settings.web_analytics.geo_store_city": `{"old":true}`,
		"settings.web_analytics.geo_store_region": `{"old":true}`, "settings.web_analytics.identify_from_email_links": `{"old":false}`,
	}, "settings.web_analytics.filters[", defaultFilterNames()}},
}

// settingChangeNotDriven are routes that write a watched table and are not driven here, each with why. Every one of them reaches the table by a
// writer a driven route reaches too, so the record sees the same trigger.
var settingChangeNotDriven = map[string]string{
	"workspaces.setCustomFieldLabels":    "a field of the settings, saved by workspaceRepository.Update as workspaces.update is",
	"workspaces.setBlogSettings":         "a field of the settings, saved by workspaceRepository.Update as workspaces.update is",
	"workspaces.setWebAnalyticsSettings": "a field of the settings, saved by workspaceRepository.Update as workspaces.update is",
	"workspaces.setAuditLogSettings":     "the switch of the licensed audit log, which needs a licence and which this record neither uses nor calls; saved by workspaceRepository.Update as workspaces.update is",
	"broadcasts.schedule":                "needs a template and a sending integration; written by UpdateBroadcastTx as broadcasts.update is",
	"broadcasts.cancel":                  "needs a scheduled broadcast; written by UpdateBroadcastStatusTx, as broadcasts.pause is",
	"broadcasts.selectWinner":            "needs an A/B test with results; written by UpdateBroadcastTx as broadcasts.update is",
	"broadcasts.retryFailed":             "needs failed emails; it changes the broadcast's counts, which are not recorded",
	"broadcasts.refreshGlobalFeed":       "needs a data feed that answers; written by UpdateBroadcastTx as broadcasts.update is",
	"ses.enableTenantIsolation":          "needs Amazon SES; written by PatchIntegrationSESSettings, which workspace_ses_patch_test pins",
	"ses.verifyTenant":                   "needs Amazon SES; written by PatchIntegrationSESSettings, which workspace_ses_patch_test pins",
	"webhooks.register":                  "needs an email provider that registers webhooks; written by PatchIntegrationSESSettings for SES",
	"demo.reset":                         "demo mode only; written by workspaceRepository.Create and Delete, which workspaces.create and workspaces.delete drive",
}

// settingChangeNeverWrites are the routes, by family or by name, that never write a watched table.
var settingChangeNeverWrites = []string{
	"analytics.", "annotations.", "auditLogs.", "blogCategories.", "blogPosts.", "blogThemes.", "contactLists.", "contacts.", "cron", "cron.status", "customEvents.",
	"deliverability.", "detect-favicon", "email.testProvider", "emailSuppressions.", "emailValidation.", "inboundWebhookEvents.", "licence.", "lists.",
	"llm.", "messages.", "segments.", "settings.", "setup.", "tasks.", "templateBlocks.", "templates.", "timeline.", "transactional.", "usage.", "user.",
	"webAnalytics.", "webhookSubscriptions.",
	// by name: the routes of the families that do write
	"automations.enrolMissed", "automations.get", "automations.list", "automations.nodeExecutions", "automations.novuWorkflows",
	"broadcasts.get", "broadcasts.getTestResults", "broadcasts.list", "broadcasts.recipients", "broadcasts.sendToIndividual", "broadcasts.testRecipientFeed",
	"marketingPause.get", "nightPause.list", "sendDecision.differences", "senderDomains.list", "sensitive.operation", "settingChanges.list",
	"ses.listConfigurationSets", "ses.listTenants", "webhooks.status",
	"workspaces.acceptInvitation", "workspaces.connectZapier", "workspaces.createAPIKey", "workspaces.deleteInvitation", "workspaces.get",
	"workspaces.getSendingRules", "workspaces.integrationHealth", "workspaces.inviteMember", "workspaces.joinInvitation", "workspaces.list",
	"workspaces.members", "workspaces.pendingInvitations", "workspaces.removeMember", "workspaces.setUserPermissions",
	"workspaces.verifyInvitationToken",
}

// routesOfTheServer reads the routes the server registers from the sources of its handlers, as the server's own router is built from them.
func routesOfTheServer(t *testing.T) []string {
	t.Helper()
	literal := regexp.MustCompile(`\.Handle(?:Func)?\(\s*"/api/([A-Za-z0-9_.-]+)"`)
	entries, err := os.ReadDir("../../internal/http")
	require.NoError(t, err)
	seen := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		source, err := os.ReadFile(filepath.Join("../../internal/http", name))
		require.NoError(t, err)
		for _, match := range literal.FindAllStringSubmatch(string(source), -1) {
			seen[match[1]] = true
		}
	}
	var routes []string
	for route := range seen {
		routes = append(routes, route)
	}
	sort.Strings(routes)
	return routes
}

// Every route the server registers is driven, or not driven with a reason, or one that never writes a watched table: a new route is none of
// them until somebody decides, and the test fails until then.
func TestSettingChanges_EveryRouteIsDrivenOrSaysWhyNot(t *testing.T) {
	routes := routesOfTheServer(t)
	require.NotEmpty(t, routes)
	registered := map[string]bool{}
	var unclassified []string
	for _, route := range routes {
		registered[route] = true
		_, driven := settingChangeDriven[route]
		_, notDriven := settingChangeNotDriven[route]
		never := false
		for _, entry := range settingChangeNeverWrites {
			never = never || entry == route || (strings.HasSuffix(entry, ".") && strings.HasPrefix(route, entry))
		}
		count := 0
		for _, ok := range []bool{driven, notDriven, never} {
			if ok {
				count++
			}
		}
		if count != 1 {
			unclassified = append(unclassified, route)
		}
	}
	assert.Empty(t, unclassified, "each route must be in exactly one of settingChangeDriven, settingChangeNotDriven (with a reason) or settingChangeNeverWrites")
	for route := range settingChangeDriven {
		assert.True(t, registered[route], "%s is driven here and is not a route of the server", route)
	}
	for route, reason := range settingChangeNotDriven {
		assert.True(t, registered[route], "%s is listed as not driven and is not a route of the server", route)
		assert.NotEmpty(t, reason)
	}
}

type routeEnv struct {
	t           *testing.T
	client      *testutil.APIClient
	factory     *testutil.TestDataFactory
	user        *domain.User
	workspace   *domain.Workspace
	integration *domain.Integration
	listID      string
	system      *sql.DB
	workspaceDB *sql.DB

	// filters are the rules a new workspace starts with, id and name, read from the workspace's own row after it was made
	filters map[string]string

	createdIntegrationID string
	newWorkspaceID       string
	automationID         string
	broadcastID          string
}

func (e *routeEnv) post(route string, body map[string]interface{}) (int, string) {
	e.t.Helper()
	resp, err := e.client.Post("/api/"+route, body)
	require.NoError(e.t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(e.t, err)
	return resp.StatusCode, string(raw)
}

type recordedRow struct {
	Source, What, Which, Operation, WhoKind, Who, Route, RequestID string
	Changes                                                        map[string]json.RawMessage
	FieldsTotal                                                    int
}

// storedFilters reads the web filters of a workspace from its row, the table the route wrote.
func (e *routeEnv) storedFilters(workspaceID string) map[string]string {
	e.t.Helper()
	var raw []byte
	require.NoError(e.t, e.system.QueryRow(`SELECT settings #> '{web_analytics,filters}' FROM workspaces WHERE id = $1`, workspaceID).Scan(&raw))
	var filters []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	require.NoError(e.t, json.Unmarshal(raw, &filters))
	made := map[string]string{}
	for _, filter := range filters {
		made[filter.ID] = filter.Name
	}
	require.NotEmpty(e.t, made)
	return made
}

func (e *routeEnv) lastIDs() (system, workspace int64) {
	e.t.Helper()
	require.NoError(e.t, e.system.QueryRow(`SELECT coalesce(max(id), 0) FROM setting_changes`).Scan(&system))
	require.NoError(e.t, e.workspaceDB.QueryRow(`SELECT coalesce(max(id), 0) FROM setting_changes`).Scan(&workspace))
	return system, workspace
}

func (e *routeEnv) rowsSince(system, workspace int64) []recordedRow {
	e.t.Helper()
	read := func(db *sql.DB, source string, after int64) []recordedRow {
		rows, err := db.Query(`SELECT what, which, operation, who_kind, who, route, request_id, changes, fields_total FROM setting_changes WHERE id > $1 ORDER BY id`, after)
		require.NoError(e.t, err)
		defer func() { _ = rows.Close() }()
		var out []recordedRow
		for rows.Next() {
			r := recordedRow{Source: source}
			var changes []byte
			require.NoError(e.t, rows.Scan(&r.What, &r.Which, &r.Operation, &r.WhoKind, &r.Who, &r.Route, &r.RequestID, &changes, &r.FieldsTotal))
			require.NoError(e.t, json.Unmarshal(changes, &r.Changes))
			out = append(out, r)
		}
		require.NoError(e.t, rows.Err())
		return out
	}
	return append(read(e.system, "system", system), read(e.workspaceDB, "workspace", workspace)...)
}

// assertExactRows asks for exactly the rows a route must write: how many, in which database, which table, which operation, which row, and every
// field of each with its old and new value. A row, a field or a value that is not in the wanted list fails it, and so does a wanted one that is not
// there; the message holds both in full.
//
// A grouped path (the default filters of a new workspace) is asserted against what the test itself made: made is the id and the name of each
// thing under the group, read from the table the route wrote and not from the record, so the ids in the row are the exact ones and no id is
// missing or extra.
func assertExactRows(t *testing.T, ids *strings.Replacer, want []wantRow, got []recordedRow, made map[string]string) {
	t.Helper()
	describe := func() string {
		dump, _ := json.MarshalIndent(got, "", " ")
		return "rows written:\n" + string(dump)
	}
	require.Len(t, got, len(want), "the number of rows the route wrote\n%s", describe())
	for n, w := range want {
		row := got[n]
		assert.Equal(t, w.Source, row.Source, "row %d: the database", n)
		assert.Equal(t, w.What, row.What, "row %d: the table", n)
		assert.Equal(t, w.Operation, row.Operation, "row %d: the operation", n)
		assert.Equal(t, ids.Replace(w.Which), row.Which, "row %d: the row of the table", n)
		assert.Equal(t, len(row.Changes), row.FieldsTotal, "row %d: fields_total says how many fields there are", n)

		var group []string
		wanted := map[string]string{}
		for path, entry := range w.Fields {
			wanted[ids.Replace(path)] = ids.Replace(entry)
		}
		for path, entry := range row.Changes {
			if w.Group != "" && strings.HasPrefix(path, w.Group) {
				var sides map[string]map[string]interface{}
				require.NoError(t, json.Unmarshal(entry, &sides), "row %d: %s", n, path)
				require.Len(t, sides, 1, "row %d: %s is made or deleted whole, one side", n, path)
				for _, object := range sides {
					id := fmt.Sprint(object["id"])
					assert.Equal(t, w.Group+id+"]", path, "row %d: the field is named by the id of what it holds", n)
					name, _ := object["name"].(string)
					madeName, known := made[id]
					assert.True(t, known, "row %d: %s is an id the test did not make", n, path)
					assert.Equal(t, madeName, name, "row %d: %s holds the name of what was made", n, path)
					group = append(group, id)
				}
				continue
			}
			want, ok := wanted[path]
			if !assert.True(t, ok, "row %d: a field the route is not said to change: %s = %s\n%s", n, path, entry, describe()) {
				continue
			}
			var wantEntry, gotEntry interface{}
			require.NoError(t, json.Unmarshal([]byte(want), &wantEntry), "row %d: %s: the wanted entry is JSON", n, path)
			require.NoError(t, json.Unmarshal(entry, &gotEntry))
			assert.True(t, entryMatches(wantEntry, gotEntry), "row %d: %s is %s, wanted %s", n, path, entry, want)
		}
		for path := range wanted {
			_, ok := row.Changes[path]
			assert.True(t, ok, "row %d: the field %s is not in the row\n%s", n, path, describe())
		}
		if w.Group != "" {
			require.NotEmpty(t, made, "row %d: the test made nothing under %s", n, w.Group)
			var madeIDs, madeNames []string
			for id, name := range made {
				madeIDs = append(madeIDs, id)
				madeNames = append(madeNames, name)
			}
			sort.Strings(group)
			sort.Strings(madeIDs)
			assert.Equal(t, madeIDs, group, "row %d: the ids under %s are exactly the ones that were made", n, w.Group)
			wantNames := append([]string{}, w.GroupNames...)
			sort.Strings(wantNames)
			sort.Strings(madeNames)
			assert.Equal(t, wantNames, madeNames, "row %d: what was made under %s is the product's own set of names", n, w.Group)
		}
	}
}

// entryMatches compares a wanted entry with the one in the row: equal, where "~" in the wanted one stands for any value that is there.
func entryMatches(want, got interface{}) bool {
	switch w := want.(type) {
	case string:
		return w == "~" && got != nil || got == want
	case map[string]interface{}:
		g, ok := got.(map[string]interface{})
		if !ok || len(g) != len(w) {
			return false
		}
		for key, value := range w {
			if gotValue, present := g[key]; !present || !entryMatches(value, gotValue) {
				return false
			}
		}
		return true
	case []interface{}:
		g, ok := got.([]interface{})
		if !ok || len(g) != len(w) {
			return false
		}
		for i := range w {
			if !entryMatches(w[i], g[i]) {
				return false
			}
		}
		return true
	}
	return want == got
}

// An owner makes the change of every driven route, in the order that lets each one find what it needs, through the server a real client uses.
func TestSettingChanges_EveryChangingRouteIsRecordedWithWho(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()
	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()

	user, err := suite.DataFactory.CreateUser()
	require.NoError(t, err)
	workspace, err := suite.DataFactory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, suite.DataFactory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))
	integration, err := suite.DataFactory.SetupWorkspaceWithSMTPProvider(workspace.ID)
	require.NoError(t, err)
	list, err := suite.DataFactory.CreateList(workspace.ID)
	require.NoError(t, err)
	require.NoError(t, suite.APIClient.Login(user.Email, "password"))
	suite.APIClient.SetWorkspaceID(workspace.ID)

	workspaceDB, err := suite.DBManager.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)
	e := &routeEnv{t: t, client: suite.APIClient, factory: suite.DataFactory, user: user, workspace: workspace, integration: integration,
		listID: list.ID, system: suite.DBManager.GetDB(), workspaceDB: workspaceDB}

	node := func(id, nodeType string, config map[string]interface{}, next string) map[string]interface{} {
		n := map[string]interface{}{"id": id, "automation_id": e.automationID, "type": nodeType, "config": config, "position": map[string]interface{}{"x": 0, "y": 0}}
		if next != "" {
			n["next_node_id"] = next
		}
		return n
	}
	automation := func(name string) map[string]interface{} {
		return map[string]interface{}{
			"id": e.automationID, "workspace_id": workspace.ID, "name": name, "status": "draft", "list_id": list.ID,
			"trigger":      map[string]interface{}{"event_kind": "custom_event", "custom_event_name": "signed_up", "frequency": "every_time"},
			"root_node_id": "n1",
			"nodes":        []interface{}{node("n1", "delay", map[string]interface{}{"duration": 1, "unit": "days"}, "")},
			"stats":        map[string]interface{}{"enrolled": 0, "completed": 0, "exited": 0, "failed": 0},
		}
	}
	e.automationID = "auto-" + uuid.New().String()[:8]
	e.broadcastID = ""
	e.newWorkspaceID = "wsrec" + strings.ReplaceAll(uuid.New().String()[:8], "-", "")

	type step struct {
		route string
		body  func() map[string]interface{}
		// ok is the status that says the change was made
		ok int
		// after reads what the route made, when a later route needs it
		after func(raw string)
		// prepare brings the data to the state the route needs (a broadcast that is sending), before the rows of the route are counted
		prepare func()
	}
	until := time.Now().UTC().Add(12 * time.Hour).Format(time.RFC3339)
	// a sender domain of the workspace: the domain of the integration's own sender
	require.NotEmpty(t, integration.EmailProvider.Senders)
	senderDomain := integration.EmailProvider.Senders[0].Email[strings.Index(integration.EmailProvider.Senders[0].Email, "@")+1:]
	stored := func() map[string]interface{} { return storedIntegration(t, e.client, workspace.ID, integration.ID) }
	steps := []step{
		{"workspaces.update", func() map[string]interface{} {
			return map[string]interface{}{"id": workspace.ID, "name": "Renamed by the record test",
				"settings": map[string]interface{}{"timezone": "Europe/Paris", "default_language": "en", "languages": []string{"en"}}}
		}, http.StatusOK, nil, nil},
		{"workspaces.updateSendingRules", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "sending_rules": map[string]interface{}{"bounce_alert": map[string]interface{}{"rate_pct": 4}}}
		}, http.StatusOK, nil, nil},
		{"marketingPause.set", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "on": true, "reason": "wrong price"}
		}, http.StatusOK, nil, nil},
		{"sendDecision.setShadow", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "decision_shadow": "on"}
		}, http.StatusOK, nil, nil},
		{"workspaces.setIntegrationEnabled", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "integration_id": integration.ID, "enabled": false, "reason": "a quiet hour"}
		}, http.StatusOK, nil, nil},
		{"workspaces.updateIntegration", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "integration_id": integration.ID, "name": "Renamed integration", "provider": stored()["email_provider"]}
		}, http.StatusOK, nil, nil},
		{"workspaces.applyDefaultThrottle", func() map[string]interface{} { return map[string]interface{}{"workspace_id": workspace.ID} }, http.StatusOK, nil, nil},
		{"integrations.setDestinationSlowdown", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "integration_id": integration.ID, "group": "gmail", "factor": 0.5, "until": until, "reason": "421 4.7.28"}
		}, http.StatusOK, nil, nil},
		{"integrations.clearDestinationSlowdown", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "integration_id": integration.ID, "group": "gmail"}
		}, http.StatusOK, nil, nil},
		{"workspaces.createIntegration", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "name": "Probe", "type": string(domain.IntegrationTypeEmailValidation),
				"email_validation_settings": map[string]interface{}{"endpoint_url": "https://validator-api.example.test/", "enabled": true}}
		}, http.StatusCreated, func(raw string) {
			var created struct {
				IntegrationID string `json:"integration_id"`
			}
			require.NoError(t, json.Unmarshal([]byte(raw), &created))
			e.createdIntegrationID = created.IntegrationID
		}, nil},
		{"workspaces.deleteIntegration", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "integration_id": e.createdIntegrationID}
		}, http.StatusOK, nil, nil},
		{"senderDomains.update", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "domain": senderDomain, "daily_cap": 600}
		}, http.StatusOK, nil, nil},
		{"nightPause.set", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "kind": "sender", "id": senderDomain, "mode": "hours", "from": "01:00", "to": "06:00"}
		}, http.StatusOK, nil, nil},
		{"automations.create", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "automation": automation("Flow")}
		}, http.StatusCreated, nil, nil},
		{"automations.update", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "automation": automation("Flow renamed")}
		}, http.StatusOK, nil, nil},
		{"automations.activate", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "automation_id": e.automationID}
		}, http.StatusOK, nil, nil},
		{"automations.pause", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "automation_id": e.automationID}
		}, http.StatusOK, nil, nil},
		{"automations.delete", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "automation_id": e.automationID}
		}, http.StatusOK, nil, nil},
		{"broadcasts.create", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "name": "Broadcast",
				"audience":      map[string]interface{}{"list": list.ID, "exclude_unsubscribed": true},
				"schedule":      map[string]interface{}{"is_scheduled": false},
				"test_settings": map[string]interface{}{"enabled": false}}
		}, http.StatusCreated, func(raw string) {
			var created struct {
				Broadcast struct {
					ID string `json:"id"`
				} `json:"broadcast"`
			}
			require.NoError(t, json.Unmarshal([]byte(raw), &created))
			e.broadcastID = created.Broadcast.ID
		}, nil},
		{"broadcasts.update", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "id": e.broadcastID, "name": "Broadcast renamed",
				"audience":      map[string]interface{}{"list": list.ID, "exclude_unsubscribed": true},
				"schedule":      map[string]interface{}{"is_scheduled": false},
				"test_settings": map[string]interface{}{"enabled": false}}
		}, http.StatusOK, nil, nil},
		{"broadcasts.pause", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "id": e.broadcastID}
		}, http.StatusOK, nil, func() {
			_, err := e.workspaceDB.Exec(`UPDATE broadcasts SET status = 'processing' WHERE id = $1`, e.broadcastID)
			require.NoError(t, err)
		}},
		{"broadcasts.resume", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "id": e.broadcastID}
		}, http.StatusOK, nil, nil},
		{"broadcasts.delete", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "id": e.broadcastID}
		}, http.StatusOK, nil, func() {
			_, err := e.workspaceDB.Exec(`UPDATE broadcasts SET status = 'draft' WHERE id = $1`, e.broadcastID)
			require.NoError(t, err)
		}},
		{"workspaces.create", func() map[string]interface{} {
			return map[string]interface{}{"id": e.newWorkspaceID, "name": "Made by the record test",
				"settings": map[string]interface{}{"timezone": "UTC", "default_language": "en", "languages": []string{"en"}}}
		}, http.StatusCreated, func(string) { e.filters = e.storedFilters(e.newWorkspaceID) }, nil},
		{"workspaces.delete", func() map[string]interface{} { return map[string]interface{}{"id": e.newWorkspaceID} }, http.StatusOK, nil, nil},
	}

	// Only the root user makes or deletes a workspace.
	rootOnly := map[string]bool{"workspaces.create": true, "workspaces.delete": true}
	ownerToken := e.client.GetToken()
	rootToken := performCompleteSignInFlow(t, e.client, settingChangesRootEmail)
	rootUser, err := suite.ServerManager.GetApp().GetUserRepository().GetUserByEmail(context.Background(), settingChangesRootEmail)
	require.NoError(t, err)
	e.client.SetToken(ownerToken)

	driven := map[string]bool{}
	for _, s := range steps {
		driven[s.route] = true
	}
	for route := range settingChangeDriven {
		assert.True(t, driven[route], "%s is in settingChangeDriven and has no step here", route)
	}
	for route := range driven {
		_, listed := settingChangeDriven[route]
		assert.True(t, listed, "%s has a step and is not in settingChangeDriven", route)
	}

	for _, s := range steps {
		s := s
		t.Run(s.route, func(t *testing.T) {
			e.t = t
			who := user.ID
			e.client.SetToken(ownerToken)
			if rootOnly[s.route] {
				who = rootUser.ID
				e.client.SetToken(rootToken)
			}
			if s.prepare != nil {
				s.prepare()
			}
			lastSystem, lastWorkspace := e.lastIDs()
			status, raw := e.post(s.route, s.body())
			require.Equal(t, s.ok, status, "%s: %s", s.route, raw)
			if s.after != nil {
				s.after(raw)
			}

			rows := e.rowsSince(lastSystem, lastWorkspace)
			for _, row := range rows {
				assert.NotEqual(t, "direct", row.WhoKind, "a change by the route that says nobody: %+v", row)
				assert.Equal(t, "user", row.WhoKind, "%+v", row)
				assert.Equal(t, who, row.Who, "%+v", row)
				assert.Equal(t, "/api/"+s.route, row.Route, "%+v", row)
				assert.NotEmpty(t, row.RequestID, "%+v", row)
			}
			ids := strings.NewReplacer("{ws}", workspace.ID, "{wsname}", workspace.Name, "{integ}", integration.ID, "{integname}", integration.Name,
				"{username}", user.Name, "{usernamelength}", strconv.Itoa(utf8.RuneCountInString(user.Name)), "{until}", until, "{created}", e.createdIntegrationID, "{auto}", e.automationID,
				"{bcast}", e.broadcastID, "{list}", list.ID, "{domain}", senderDomain, "{user}", user.ID, "{newws}", e.newWorkspaceID)
			assertExactRows(t, ids, settingChangeDriven[s.route], rows, e.filters)
		})
	}

	// The deleted workspace's database is gone and its rows in the system database stay, for their days.
	t.Run("a deleted workspace's rows stay in the system database", func(t *testing.T) {
		var made, deleted int
		require.NoError(t, e.system.QueryRow(`SELECT count(*) FILTER (WHERE operation = 'made'), count(*) FILTER (WHERE operation = 'deleted') FROM setting_changes WHERE what = 'workspaces' AND which = $1`, e.newWorkspaceID).Scan(&made, &deleted))
		assert.Equal(t, 1, made)
		assert.Equal(t, 1, deleted)
	})
	e.client.SetToken(ownerToken)

	// One request id for one request, and the response carries it.
	t.Run("the request id is the client's own when it sends one", func(t *testing.T) {
		e.t = t
		lastSystem, lastWorkspace := e.lastIDs()
		resp, err := e.client.PostWithHeaders("/api/marketingPause.set", map[string]interface{}{"workspace_id": workspace.ID, "on": false},
			map[string]string{"X-Request-ID": "my-request-0001"})
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, "my-request-0001", resp.Header.Get("X-Request-ID"))
		rows := e.rowsSince(lastSystem, lastWorkspace)
		require.NotEmpty(t, rows)
		assert.Equal(t, "my-request-0001", rows[0].RequestID)
	})

	// An API key's change says "key", with its own id; and the key and a member read the list as their rights allow.
	t.Run("a key's change says key, a key reads the list, a member does not", func(t *testing.T) {
		e.t = t
		apiKey, err := suite.DataFactory.CreateAPIKey(workspace.ID)
		require.NoError(t, err)
		keyToken := suite.ServerManager.GetApp().GetAuthService().(*service.AuthService).GenerateAPIAuthToken(apiKey)
		require.NotEmpty(t, keyToken)

		lastSystem, lastWorkspace := e.lastIDs()
		e.client.SetToken(keyToken)
		status, raw := e.post("senderDomains.update", map[string]interface{}{"workspace_id": workspace.ID, "domain": senderDomain, "daily_cap": 650})
		require.Equal(t, http.StatusOK, status, raw)
		rows := e.rowsSince(lastSystem, lastWorkspace)
		assertExactRows(t, strings.NewReplacer("{domain}", senderDomain), []wantRow{{"workspace", "sender_domains", "changed", "{domain}",
			map[string]string{"daily_cap": `{"old":600,"new":650}`}, "", nil}}, rows, nil)
		for _, row := range rows {
			assert.Equal(t, "key", row.WhoKind)
			assert.Equal(t, apiKey.ID, row.Who)
			assert.Equal(t, "/api/senderDomains.update", row.Route)
			assert.NotEmpty(t, row.RequestID)
		}

		// each question has one answer: a key that may read everything reads the changes of every table, a key that may only read the workspace
		// reads the settings and not the flows or the broadcasts
		listStatus := func(what string) int {
			query := map[string]string{"workspace_id": workspace.ID}
			if what != "" {
				query["what"] = what
			}
			resp, err := e.client.Get("/api/settingChanges.list", query)
			require.NoError(t, err)
			_ = resp.Body.Close()
			return resp.StatusCode
		}
		for _, what := range []string{"", "workspaces", "sender_domains", "night_pauses", "automations", "broadcasts"} {
			assert.Equal(t, http.StatusOK, listStatus(what), "a key that may read everything reads %q", what)
		}
		restrictedKey, err := suite.DataFactory.CreateAPIKey(workspace.ID, testutil.WithAPIKeyPermissions(domain.UserPermissions{
			domain.PermissionResourceWorkspace: {Read: true},
		}))
		require.NoError(t, err)
		e.client.SetToken(suite.ServerManager.GetApp().GetAuthService().(*service.AuthService).GenerateAPIAuthToken(restrictedKey))
		for what, want := range map[string]int{"": http.StatusOK, "workspaces": http.StatusOK, "sender_domains": http.StatusOK, "night_pauses": http.StatusOK,
			"automations": http.StatusForbidden, "broadcasts": http.StatusForbidden} {
			assert.Equal(t, want, listStatus(what), "a key that may only read the workspace asks for %q", what)
		}
		resp, err := e.client.Get("/api/settingChanges.list", map[string]string{"workspace_id": workspace.ID})
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
		var restricted domain.SettingChangePage
		require.NoError(t, json.Unmarshal(body, &restricted))
		require.NotEmpty(t, restricted.Changes)
		for _, change := range restricted.Changes {
			assert.NotContains(t, []string{"automations", "broadcasts"}, change.What, "no flow and no broadcast in what a key without those rights reads")
		}
		e.client.SetToken(keyToken)

		member, err := suite.DataFactory.CreateUser()
		require.NoError(t, err)
		require.NoError(t, suite.DataFactory.AddUserToWorkspace(member.ID, workspace.ID, "member"))
		require.NoError(t, e.client.Login(member.Email, "password"))
		e.client.SetWorkspaceID(workspace.ID)
		resp, err = e.client.Get("/api/settingChanges.list", map[string]string{"workspace_id": workspace.ID})
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusForbidden, resp.StatusCode, "a member is no owner and no key")
		e.client.SetToken(ownerToken)
	})

	// The list route: the owner reads what was just made, and a key that reads the workspace reads the settings and not the flows.
	t.Run("the list route answers what was recorded", func(t *testing.T) {
		e.t = t
		resp, err := e.client.Get("/api/settingChanges.list", map[string]string{"workspace_id": workspace.ID, "what": "automations"})
		require.NoError(t, err)
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, string(raw))
		var page domain.SettingChangePage
		require.NoError(t, json.Unmarshal(raw, &page))
		require.NotEmpty(t, page.Changes)
		sawDeleted := false
		for _, change := range page.Changes {
			assert.Equal(t, "automations", change.What)
			assert.Equal(t, workspace.ID, change.WorkspaceID)
			assert.Equal(t, user.ID, change.Who)
			sawDeleted = sawDeleted || change.Operation == "deleted"
		}
		assert.True(t, sawDeleted, "the flow's deletion is in the list")
		assert.NotContains(t, string(raw), "password")
	})
}

// Deleting a workspace with a record that cannot be written is refused and takes nothing: the workspace's row, its members and its database,
// with the rows in it, are all there afterwards. The delete of its row is the one the record refuses, and it comes before the drop of the
// database, which could not be undone. Mended, the same call deletes the workspace and drops its database.
func TestSettingChanges_DeletingAWorkspaceWithABrokenRecordKeepsItsDatabase(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()
	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()

	rootToken := performCompleteSignInFlow(t, suite.APIClient, settingChangesRootEmail)
	suite.APIClient.SetToken(rootToken)
	system := suite.DBManager.GetDB()

	workspaceID := "wsbroken" + strings.ReplaceAll(uuid.New().String()[:8], "-", "")
	post := func(route string, body map[string]interface{}) (int, string) {
		resp, err := suite.APIClient.Post("/api/"+route, body)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(raw)
	}
	status, raw := post("workspaces.create", map[string]interface{}{"id": workspaceID, "name": "To be deleted",
		"settings": map[string]interface{}{"timezone": "UTC", "default_language": "en", "languages": []string{"en"}}})
	require.Equal(t, http.StatusCreated, status, raw)

	workspaceDB, err := suite.DBManager.GetWorkspaceDB(workspaceID)
	require.NoError(t, err)
	var databaseName string
	require.NoError(t, workspaceDB.QueryRow(`SELECT current_database()`).Scan(&databaseName))
	_, err = workspaceDB.Exec(`INSERT INTO sender_domains (domain, daily_cap) VALUES ('kept.example.test', 700)`)
	require.NoError(t, err)

	rowsOf := func(query string, args ...interface{}) int {
		var n int
		require.NoError(t, system.QueryRow(query, args...).Scan(&n))
		return n
	}

	// the record of the system database is broken
	_, err = system.Exec(`ALTER TABLE setting_changes RENAME TO setting_changes_away`)
	require.NoError(t, err)
	mended := false
	mend := func() {
		if !mended {
			mended = true
			_, err := system.Exec(`ALTER TABLE setting_changes_away RENAME TO setting_changes`)
			require.NoError(t, err)
		}
	}
	defer mend()

	status, raw = post("workspaces.delete", map[string]interface{}{"id": workspaceID})
	assert.Equal(t, http.StatusInternalServerError, status, raw)
	assert.Contains(t, raw, "The change was not saved")
	assert.Equal(t, 1, rowsOf(`SELECT count(*) FROM workspaces WHERE id = $1`, workspaceID), "the workspace's row is there")
	assert.Equal(t, 1, rowsOf(`SELECT count(*) FROM user_workspaces WHERE workspace_id = $1`, workspaceID), "its owner is still a member")
	assert.Equal(t, 1, rowsOf(`SELECT count(*) FROM pg_database WHERE datname = $1`, databaseName), "its database is there")
	var domains int
	require.NoError(t, workspaceDB.QueryRow(`SELECT count(*) FROM sender_domains WHERE domain = 'kept.example.test'`).Scan(&domains))
	assert.Equal(t, 1, domains, "and the rows in it")

	// mended, the same call deletes the workspace and drops its database
	mend()
	status, raw = post("workspaces.delete", map[string]interface{}{"id": workspaceID})
	require.Equal(t, http.StatusOK, status, raw)
	assert.Equal(t, 0, rowsOf(`SELECT count(*) FROM workspaces WHERE id = $1`, workspaceID))
	assert.Equal(t, 0, rowsOf(`SELECT count(*) FROM pg_database WHERE datname = $1`, databaseName))
	assert.Equal(t, 1, rowsOf(`SELECT count(*) FROM setting_changes WHERE what = 'workspaces' AND which = $1 AND operation = 'deleted'`, workspaceID))
}
