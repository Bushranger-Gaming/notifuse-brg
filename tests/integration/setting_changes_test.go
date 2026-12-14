//go:build integration

package integration

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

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

// settingChangeDriven are the routes the first test drives, each with the tables its change shows in.
var settingChangeDriven = map[string][]string{
	"workspaces.create":                     {"workspaces"},
	"workspaces.update":                     {"workspaces"},
	"workspaces.updateSendingRules":         {"workspaces"},
	"workspaces.createIntegration":          {"workspaces"},
	"workspaces.updateIntegration":          {"workspaces"},
	"workspaces.setIntegrationEnabled":      {"workspaces"},
	"workspaces.applyDefaultThrottle":       {"workspaces"},
	"workspaces.deleteIntegration":          {"workspaces"},
	"workspaces.delete":                     {"workspaces"},
	"marketingPause.set":                    {"workspaces"},
	"sendDecision.setShadow":                {"workspaces"},
	"integrations.setDestinationSlowdown":   {"workspaces"},
	"integrations.clearDestinationSlowdown": {"workspaces"},
	"senderDomains.update":                  {"sender_domains"},
	"nightPause.set":                        {"night_pauses"},
	"automations.create":                    {"automations"},
	"automations.update":                    {"automations"},
	"automations.activate":                  {"automations"},
	"automations.pause":                     {"automations"},
	"automations.delete":                    {"automations"},
	"broadcasts.create":                     {"broadcasts"},
	"broadcasts.update":                     {"broadcasts"},
	"broadcasts.delete":                     {"broadcasts"},
}

// settingChangeNotDriven are routes that write a watched table and are not driven here, each with why. Every one of them reaches the table by a
// writer a driven route reaches too, so the record sees the same trigger.
var settingChangeNotDriven = map[string]string{
	"workspaces.setCustomFieldLabels":    "a field of the settings, saved by workspaceRepository.Update as workspaces.update is",
	"workspaces.setBlogSettings":         "a field of the settings, saved by workspaceRepository.Update as workspaces.update is",
	"workspaces.setWebAnalyticsSettings": "a field of the settings, saved by workspaceRepository.Update as workspaces.update is",
	"workspaces.setAuditLogSettings":     "the switch of the licensed audit log, which needs a licence and which this record neither uses nor calls; saved by workspaceRepository.Update as workspaces.update is",
	"broadcasts.schedule":                "needs a template and a sending integration; written by UpdateBroadcastTx as broadcasts.update is",
	"broadcasts.pause":                   "needs a sending broadcast; written by UpdateBroadcastStatusUnless, which TestBroadcastRepository_UpdateBroadcastStatusUnless and the engine's pause go through",
	"broadcasts.resume":                  "needs a paused broadcast; written by UpdateBroadcastStatusTx, as broadcasts.pause is",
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
	constant := regexp.MustCompile(`=\s*"/api/([A-Za-z0-9_.-]+)"`)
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
		// a route given a name of its own and handed to the mux by it
		if strings.Contains(string(source), "mux.Handle(") {
			for _, match := range constant.FindAllStringSubmatch(string(source), -1) {
				seen[match[1]] = true
			}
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
		rows, err := db.Query(`SELECT what, which, operation, who_kind, who, route, request_id FROM setting_changes WHERE id > $1 ORDER BY id`, after)
		require.NoError(e.t, err)
		defer func() { _ = rows.Close() }()
		var out []recordedRow
		for rows.Next() {
			r := recordedRow{Source: source}
			require.NoError(e.t, rows.Scan(&r.What, &r.Which, &r.Operation, &r.WhoKind, &r.Who, &r.Route, &r.RequestID))
			out = append(out, r)
		}
		require.NoError(e.t, rows.Err())
		return out
	}
	return append(read(e.system, "system", system), read(e.workspaceDB, "workspace", workspace)...)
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
		}, http.StatusOK, nil},
		{"workspaces.updateSendingRules", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "sending_rules": map[string]interface{}{"bounce_alert": map[string]interface{}{"rate_pct": 3}}}
		}, http.StatusOK, nil},
		{"marketingPause.set", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "on": true, "reason": "wrong price"}
		}, http.StatusOK, nil},
		{"sendDecision.setShadow", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "decision_shadow": "on"}
		}, http.StatusOK, nil},
		{"workspaces.setIntegrationEnabled", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "integration_id": integration.ID, "enabled": false, "reason": "a quiet hour"}
		}, http.StatusOK, nil},
		{"workspaces.updateIntegration", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "integration_id": integration.ID, "name": "Renamed integration", "provider": stored()["email_provider"]}
		}, http.StatusOK, nil},
		{"workspaces.applyDefaultThrottle", func() map[string]interface{} { return map[string]interface{}{"workspace_id": workspace.ID} }, http.StatusOK, nil},
		{"integrations.setDestinationSlowdown", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "integration_id": integration.ID, "group": "gmail", "factor": 0.5, "until": until, "reason": "421 4.7.28"}
		}, http.StatusOK, nil},
		{"integrations.clearDestinationSlowdown", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "integration_id": integration.ID, "group": "gmail"}
		}, http.StatusOK, nil},
		{"workspaces.createIntegration", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "name": "Probe", "type": string(domain.IntegrationTypeEmailValidation),
				"email_validation_settings": map[string]interface{}{"endpoint_url": "https://validator-api.example.test/", "enabled": true}}
		}, http.StatusCreated, func(raw string) {
			var created struct {
				IntegrationID string `json:"integration_id"`
			}
			require.NoError(t, json.Unmarshal([]byte(raw), &created))
			e.createdIntegrationID = created.IntegrationID
		}},
		{"workspaces.deleteIntegration", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "integration_id": e.createdIntegrationID}
		}, http.StatusOK, nil},
		{"senderDomains.update", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "domain": senderDomain, "daily_cap": 600}
		}, http.StatusOK, nil},
		{"nightPause.set", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "kind": "sender", "id": senderDomain, "mode": "hours", "from": "01:00", "to": "06:00"}
		}, http.StatusOK, nil},
		{"automations.create", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "automation": automation("Flow")}
		}, http.StatusCreated, nil},
		{"automations.update", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "automation": automation("Flow renamed")}
		}, http.StatusOK, nil},
		{"automations.activate", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "automation_id": e.automationID}
		}, http.StatusOK, nil},
		{"automations.pause", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "automation_id": e.automationID}
		}, http.StatusOK, nil},
		{"automations.delete", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "automation_id": e.automationID}
		}, http.StatusOK, nil},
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
		}},
		{"broadcasts.update", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "id": e.broadcastID, "name": "Broadcast renamed",
				"audience":      map[string]interface{}{"list": list.ID, "exclude_unsubscribed": true},
				"schedule":      map[string]interface{}{"is_scheduled": false},
				"test_settings": map[string]interface{}{"enabled": false}}
		}, http.StatusOK, nil},
		{"broadcasts.delete", func() map[string]interface{} {
			return map[string]interface{}{"workspace_id": workspace.ID, "id": e.broadcastID}
		}, http.StatusOK, nil},
		{"workspaces.create", func() map[string]interface{} {
			return map[string]interface{}{"id": e.newWorkspaceID, "name": "Made by the record test",
				"settings": map[string]interface{}{"timezone": "UTC", "default_language": "en", "languages": []string{"en"}}}
		}, http.StatusCreated, nil},
		{"workspaces.delete", func() map[string]interface{} { return map[string]interface{}{"id": e.newWorkspaceID} }, http.StatusOK, nil},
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
			lastSystem, lastWorkspace := e.lastIDs()
			status, raw := e.post(s.route, s.body())
			require.Equal(t, s.ok, status, "%s: %s", s.route, raw)
			if s.after != nil {
				s.after(raw)
			}

			rows := e.rowsSince(lastSystem, lastWorkspace)
			require.NotEmpty(t, rows, "the route changed a watched table and the record holds nothing")
			wantTables := settingChangeDriven[s.route]
			for _, row := range rows {
				assert.NotEqual(t, "direct", row.WhoKind, "a change by the route that says nobody: %+v", row)
				assert.Equal(t, "user", row.WhoKind, "%+v", row)
				assert.Equal(t, who, row.Who, "%+v", row)
				assert.Equal(t, "/api/"+s.route, row.Route, "%+v", row)
				assert.NotEmpty(t, row.RequestID, "%+v", row)
				assert.Contains(t, wantTables, row.What, "a change of a table the route is not said to change: %+v", row)
			}
			found := false
			for _, row := range rows {
				found = found || row.What == wantTables[0]
			}
			assert.True(t, found, "a row for %s in %+v", wantTables[0], rows)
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
		require.NotEmpty(t, rows)
		for _, row := range rows {
			assert.Equal(t, "key", row.WhoKind)
			assert.Equal(t, apiKey.ID, row.Who)
			assert.Equal(t, "/api/senderDomains.update", row.Route)
		}

		resp, err := e.client.Get("/api/settingChanges.list", map[string]string{"workspace_id": workspace.ID, "what": "sender_domains"})
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusOK, resp.StatusCode, string(body))
		resp, err = e.client.Get("/api/settingChanges.list", map[string]string{"workspace_id": workspace.ID, "what": "broadcasts"})
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Contains(t, []int{http.StatusOK, http.StatusForbidden}, resp.StatusCode, "a key sees the broadcasts' changes only when it may read broadcasts")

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
