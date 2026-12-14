//go:build integration

package integration

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/tests/testutil"
)

// The deletion of a workspace and the stops of a person, through the real server (docs/setting-changes.md).

// rootRig is a server with its platform's root user signed in, the one who makes and deletes workspaces.
type rootRig struct {
	t      *testing.T
	suite  *testutil.IntegrationTestSuite
	system *sql.DB
}

func newRootRig(t *testing.T) *rootRig {
	t.Helper()
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	t.Cleanup(testutil.CleanupTestEnvironment)
	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	t.Cleanup(suite.Cleanup)
	suite.APIClient.SetToken(performCompleteSignInFlow(t, suite.APIClient, settingChangesRootEmail))
	return &rootRig{t: t, suite: suite, system: suite.DBManager.GetDB()}
}

func (r *rootRig) post(route string, body map[string]interface{}) (int, string) {
	r.t.Helper()
	resp, err := r.suite.APIClient.Post("/api/"+route, body)
	require.NoError(r.t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(r.t, err)
	return resp.StatusCode, string(raw)
}

// workspace makes a workspace with its own database and says its id and the name of its database.
func (r *rootRig) workspace() (id, databaseName string) {
	r.t.Helper()
	id = "wsround" + strings.ReplaceAll(uuid.New().String()[:8], "-", "")
	status, raw := r.post("workspaces.create", map[string]interface{}{"id": id, "name": "Round three",
		"settings": map[string]interface{}{"timezone": "UTC", "default_language": "en", "languages": []string{"en"}}})
	require.Equal(r.t, http.StatusCreated, status, raw)
	db, err := r.suite.DBManager.GetWorkspaceDB(id)
	require.NoError(r.t, err)
	require.NoError(r.t, db.QueryRow(`SELECT current_database()`).Scan(&databaseName))
	return id, databaseName
}

func (r *rootRig) count(query string, args ...interface{}) int {
	r.t.Helper()
	var n int
	require.NoError(r.t, r.system.QueryRow(query, args...).Scan(&n))
	return n
}

// R10. The drop worked and the commit did not: the database is gone and the row is still there. The next deletion removes the row and succeeds.
func TestSettingChanges_ADeletionThatDroppedTheDatabaseCanBeRepeated(t *testing.T) {
	rig := newRootRig(t)
	id, databaseName := rig.workspace()

	// the database goes by hand, with the workspace's pool still open on it, the way a drop that worked and a commit that failed leaves it
	_, err := rig.system.Exec(`DROP DATABASE ` + databaseName + ` WITH (FORCE)`)
	require.NoError(t, err)
	require.Equal(t, 1, rig.count(`SELECT count(*) FROM workspaces WHERE id = $1`, id), "the row is still there")
	require.Equal(t, 0, rig.count(`SELECT count(*) FROM pg_database WHERE datname = $1`, databaseName))

	status, raw := rig.post("workspaces.delete", map[string]interface{}{"id": id})
	require.Equal(t, http.StatusOK, status, raw)
	assert.Equal(t, 0, rig.count(`SELECT count(*) FROM workspaces WHERE id = $1`, id))
	assert.Equal(t, 0, rig.count(`SELECT count(*) FROM user_workspaces WHERE workspace_id = $1`, id))
	assert.Equal(t, 1, rig.count(`SELECT count(*) FROM setting_changes WHERE what = 'workspaces' AND which = $1 AND operation = 'deleted'`, id))

	// and once more is the same answer as for any workspace that is not there
	status, _ = rig.post("workspaces.delete", map[string]interface{}{"id": id})
	assert.NotEqual(t, http.StatusOK, status)
}

// R11. A deletion and the migration of the record at once. The migration holds the tables of the record and then the workspaces table while it
// makes its triggers, and goes on to want the workspace's name lock, as the manager does; the deletion holds that name lock and wants the rows.
// PostgreSQL does not see this cycle (one side waits for a lock of a table and the other for an advisory lock of a connection of its own).
// The deletion now asks the record first, which is locked by the migration's tables: it waits 2 seconds, refuses, and its name lock goes. When
// the record is free and only the rows are held (a later migration that writes the workspaces table), the deletion waits for them a short while
// and then fails, saying so, and its name lock goes with it. Either way both finish.
func TestSettingChanges_ADeletionAndTheMigrationAtOnceBothFinish(t *testing.T) {
	cases := []struct {
		name string
		// statements are what the migration has done when it asks for the name lock
		statements func() []string
		// waitsFor is what the deletion is seen waiting for before the migration asks for the name lock
		waitsFor string
	}{
		{"the migration of the record, tables and triggers", schema.SettingChangeSystemDefinitions, `SELECT setting_changes_can_write()`},
		{"only the workspaces table is held", func() []string {
			return schema.SettingChangeTriggerDefinitions(schema.SettingChangeSystemTables[0])
		}, `DELETE FROM %`},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			rig := newRootRig(t)
			id, databaseName := rig.workspace()
			was := repository.WorkspaceDeleteLockTimeout
			repository.WorkspaceDeleteLockTimeout = 2 * time.Second
			defer func() { repository.WorkspaceDeleteLockTimeout = was }()

			// the migration's own statements, in a transaction that stays open
			tx, err := rig.system.Begin()
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			for _, statement := range c.statements() {
				_, err := tx.Exec(statement)
				require.NoError(t, err, statement)
			}

			deleted := make(chan int, 1)
			go func() {
				status, _ := rig.post("workspaces.delete", map[string]interface{}{"id": id})
				deleted <- status
			}()
			// the deletion has the name lock and waits
			require.Eventually(t, func() bool {
				return rig.count(`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND query LIKE $1`, c.waitsFor) > 0
			}, 10*time.Second, 50*time.Millisecond, "the deletion waits for what the migration holds")

			// the migration goes on to the name lock of this workspace, which the deletion holds
			locked := make(chan error, 1)
			go func() {
				locked <- database.WithWorkspaceDatabaseLock(context.Background(), &rig.suite.Config.Database, databaseName, func(ctx context.Context, admin *sql.DB) error { return nil })
			}()

			select {
			case status := <-deleted:
				assert.Equal(t, http.StatusInternalServerError, status, "the deletion fails clean")
			case <-time.After(20 * time.Second):
				_ = tx.Rollback()
				t.Fatal("the deletion and the migration wait for each other")
			}
			select {
			case err := <-locked:
				require.NoError(t, err, "the migration gets the name lock once the deletion has let it go")
			case <-time.After(20 * time.Second):
				_ = tx.Rollback()
				t.Fatal("the migration waits for the name lock of a deletion that has failed")
			}
			require.NoError(t, tx.Commit(), "the migration finishes")
			assert.Equal(t, 1, rig.count(`SELECT count(*) FROM workspaces WHERE id = $1`, id), "the deletion changed nothing")
			assert.Equal(t, 1, rig.count(`SELECT count(*) FROM pg_database WHERE datname = $1`, databaseName))
		})
	}
}

// S, through the routes of the product. With the record broken (its table renamed away, in both databases), what a person does to stop sending
// goes through, and the opposite of each is refused with the clear sentence.
func TestSettingChanges_TheStopsOfTheRealRoutesGoThroughABrokenRecord(t *testing.T) {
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
	system := suite.DBManager.GetDB()
	workspaceDB, err := suite.DBManager.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	post := func(route string, body map[string]interface{}) (int, string) {
		resp, err := suite.APIClient.Post("/api/"+route, body)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(raw)
	}
	senderDomain := integration.EmailProvider.Senders[0].Email[strings.Index(integration.EmailProvider.Senders[0].Email, "@")+1:]

	// the state the stops start from, made while the record is healthy
	automationID := "auto-" + uuid.New().String()[:8]
	status, raw := post("automations.create", map[string]interface{}{"workspace_id": workspace.ID, "automation": map[string]interface{}{
		"id": automationID, "workspace_id": workspace.ID, "name": "Flow", "status": "draft", "list_id": list.ID,
		"trigger":      map[string]interface{}{"event_kind": "custom_event", "custom_event_name": "signed_up", "frequency": "every_time"},
		"root_node_id": "n1",
		"nodes": []interface{}{map[string]interface{}{"id": "n1", "automation_id": automationID, "type": "delay",
			"config": map[string]interface{}{"duration": 1, "unit": "days"}, "position": map[string]interface{}{"x": 0, "y": 0}}},
		"stats": map[string]interface{}{"enrolled": 0, "completed": 0, "exited": 0, "failed": 0}}})
	require.Equal(t, http.StatusCreated, status, raw)
	status, raw = post("automations.activate", map[string]interface{}{"workspace_id": workspace.ID, "automation_id": automationID})
	require.Equal(t, http.StatusOK, status, raw)
	status, raw = post("broadcasts.create", map[string]interface{}{"workspace_id": workspace.ID, "name": "Broadcast",
		"audience": map[string]interface{}{"list": list.ID, "exclude_unsubscribed": true}, "schedule": map[string]interface{}{"is_scheduled": false},
		"test_settings": map[string]interface{}{"enabled": false}})
	require.Equal(t, http.StatusCreated, status, raw)
	broadcastID := jsonField(t, raw, "broadcast", "id")
	_, err = workspaceDB.Exec(`UPDATE broadcasts SET status = 'processing' WHERE id = $1`, broadcastID)
	require.NoError(t, err)
	status, raw = post("senderDomains.update", map[string]interface{}{"workspace_id": workspace.ID, "domain": senderDomain, "daily_cap": 600})
	require.Equal(t, http.StatusOK, status, raw)

	// the record is broken in both databases
	for _, db := range []*sql.DB{system, workspaceDB} {
		_, err := db.Exec(`ALTER TABLE setting_changes RENAME TO setting_changes_away`)
		require.NoError(t, err)
		db := db
		defer func() { _, _ = db.Exec(`ALTER TABLE IF EXISTS setting_changes_away RENAME TO setting_changes`) }()
	}

	until := time.Now().UTC().Add(6 * time.Hour).Format(time.RFC3339)
	lowered := func(provider interface{}, limit int) interface{} {
		copied := map[string]interface{}{}
		for key, value := range provider.(map[string]interface{}) {
			copied[key] = value
		}
		copied["rate_limit_per_minute"] = limit
		return copied
	}
	type call struct {
		what, route string
		body        map[string]interface{}
		ok          bool
	}
	calls := []call{
		{"the pause of all marketing", "marketingPause.set", map[string]interface{}{"workspace_id": workspace.ID, "on": true, "reason": "wrong price"}, true},
		{"the pause of all marketing, lifted", "marketingPause.set", map[string]interface{}{"workspace_id": workspace.ID, "on": false}, false},
		{"an integration switched off", "workspaces.setIntegrationEnabled", map[string]interface{}{"workspace_id": workspace.ID, "integration_id": integration.ID, "enabled": false, "reason": "a quiet hour"}, true},
		{"an integration switched on", "workspaces.setIntegrationEnabled", map[string]interface{}{"workspace_id": workspace.ID, "integration_id": integration.ID, "enabled": true, "reason": "back"}, false},
		{"a destination slowed down", "integrations.setDestinationSlowdown", map[string]interface{}{"workspace_id": workspace.ID, "integration_id": integration.ID, "group": "gmail", "factor": 0.5, "until": until, "reason": "421 4.7.28"}, true},
		{"a slowdown cleared", "integrations.clearDestinationSlowdown", map[string]interface{}{"workspace_id": workspace.ID, "integration_id": integration.ID, "group": "gmail"}, false},
		{"a flow paused", "automations.pause", map[string]interface{}{"workspace_id": workspace.ID, "automation_id": automationID}, true},
		{"a flow made live", "automations.activate", map[string]interface{}{"workspace_id": workspace.ID, "automation_id": automationID}, false},
		{"a broadcast paused", "broadcasts.pause", map[string]interface{}{"workspace_id": workspace.ID, "id": broadcastID}, true},
		{"a broadcast resumed", "broadcasts.resume", map[string]interface{}{"workspace_id": workspace.ID, "id": broadcastID}, false},
		{"a sender domain's daily limit lowered", "senderDomains.update", map[string]interface{}{"workspace_id": workspace.ID, "domain": senderDomain, "daily_cap": 300}, true},
		{"a sender domain's daily limit raised", "senderDomains.update", map[string]interface{}{"workspace_id": workspace.ID, "domain": senderDomain, "daily_cap": 900}, false},
		// The form saves the whole workspace, and a full save encrypts the workspace's secret key again with a new nonce, so the row differs in a
		// field that is neither a stop nor a time stamp: the stop rule compares the whole row and refuses it. The limit is lowered by the stop's
		// other ways (the integration switched off, the pause of all marketing). This line pins how it is today; allowing it is one more entry in
		// StopMayDiffer of the workspaces table, and the lead decides.
		{"an integration's limit lowered through the form that saves the whole workspace", "workspaces.updateIntegration", map[string]interface{}{"workspace_id": workspace.ID, "integration_id": integration.ID, "name": integration.Name,
			"provider": lowered(storedIntegration(t, suite.APIClient, workspace.ID, integration.ID)["email_provider"], 5)}, false},
		// changes that are no stop at all, by every route that makes one, are refused and say so
		{"a rename of the workspace", "workspaces.update", map[string]interface{}{"id": workspace.ID, "name": "Renamed, record broken",
			"settings": map[string]interface{}{"timezone": "Europe/Paris", "default_language": "en", "languages": []string{"en"}}}, false},
		{"the sending rules", "workspaces.updateSendingRules", map[string]interface{}{"workspace_id": workspace.ID, "sending_rules": map[string]interface{}{"bounce_alert": map[string]interface{}{"rate_pct": 4}}}, false},
		{"the comparison of the send decision", "sendDecision.setShadow", map[string]interface{}{"workspace_id": workspace.ID, "decision_shadow": "on"}, false},
		{"the default throttle", "workspaces.applyDefaultThrottle", map[string]interface{}{"workspace_id": workspace.ID}, false},
		{"a night pause", "nightPause.set", map[string]interface{}{"workspace_id": workspace.ID, "kind": "sender", "id": senderDomain, "mode": "hours", "from": "01:00", "to": "06:00"}, false},
		{"a broadcast renamed", "broadcasts.update", map[string]interface{}{"workspace_id": workspace.ID, "id": broadcastID, "name": "Renamed",
			"audience": map[string]interface{}{"list": list.ID, "exclude_unsubscribed": true}, "schedule": map[string]interface{}{"is_scheduled": false}, "test_settings": map[string]interface{}{"enabled": false}}, false},
		{"a flow renamed", "automations.update", map[string]interface{}{"workspace_id": workspace.ID, "automation": map[string]interface{}{
			"id": automationID, "workspace_id": workspace.ID, "name": "Renamed", "status": "paused", "list_id": list.ID,
			"trigger":      map[string]interface{}{"event_kind": "custom_event", "custom_event_name": "signed_up", "frequency": "every_time"},
			"root_node_id": "n1",
			"nodes": []interface{}{map[string]interface{}{"id": "n1", "automation_id": automationID, "type": "delay",
				"config": map[string]interface{}{"duration": 1, "unit": "days"}, "position": map[string]interface{}{"x": 0, "y": 0}}}}}, false},
		{"an integration made", "workspaces.createIntegration", map[string]interface{}{"workspace_id": workspace.ID, "name": "Probe", "type": "email_validation",
			"email_validation_settings": map[string]interface{}{"endpoint_url": "https://validator-api.example.test/", "enabled": true}}, false},
		{"an integration renamed", "workspaces.updateIntegration", map[string]interface{}{"workspace_id": workspace.ID, "integration_id": integration.ID, "name": "Renamed integration",
			"provider": storedIntegration(t, suite.APIClient, workspace.ID, integration.ID)["email_provider"]}, false},
	}
	for _, c := range calls {
		status, raw := post(c.route, c.body)
		if c.ok {
			assert.Equal(t, http.StatusOK, status, "%s goes through a broken record: %s", c.what, raw)
		} else {
			assert.Equal(t, http.StatusInternalServerError, status, "%s is refused while the record is broken: %s", c.what, raw)
			assert.Contains(t, raw, "The change was not saved", c.what)
		}
	}

	// what stopped is stopped, and what was refused changed nothing
	var paused bool
	require.NoError(t, system.QueryRow(`SELECT coalesce((settings #>> '{sending_rules,marketing_pause,on}')::boolean, false) FROM workspaces WHERE id = $1`, workspace.ID).Scan(&paused))
	assert.True(t, paused)
	var automationStatus, broadcastStatus string
	var dailyCap int
	require.NoError(t, workspaceDB.QueryRow(`SELECT status FROM automations WHERE id = $1`, automationID).Scan(&automationStatus))
	require.NoError(t, workspaceDB.QueryRow(`SELECT status FROM broadcasts WHERE id = $1`, broadcastID).Scan(&broadcastStatus))
	require.NoError(t, workspaceDB.QueryRow(`SELECT daily_cap FROM sender_domains WHERE domain = $1`, senderDomain).Scan(&dailyCap))
	assert.Equal(t, "paused", automationStatus)
	assert.Equal(t, "paused", broadcastStatus)
	assert.Equal(t, 300, dailyCap)
	stored := storedIntegration(t, suite.APIClient, workspace.ID, integration.ID)
	assert.Equal(t, false, stored["enabled"], "switched off")
	slowdowns, _ := stored["email_provider"].(map[string]interface{})["destination_slowdowns"].([]interface{})
	require.Len(t, slowdowns, 1, "the slowdown is still there: clearing it was refused")
	assert.EqualValues(t, 0.5, slowdowns[0].(map[string]interface{})["factor"])
	assert.Equal(t, until, slowdowns[0].(map[string]interface{})["until"])

	// and each stop that went through is counted, with who and which row
	for table, db := range map[string]*sql.DB{"workspaces": system, "automations": workspaceDB, "broadcasts": workspaceDB, "sender_domains": workspaceDB} {
		var failures int
		var kind, who string
		require.NoError(t, db.QueryRow(`SELECT failures, last_who_kind, last_who FROM setting_change_failures WHERE table_name = $1`, table).Scan(&failures, &kind, &who), table)
		assert.Greater(t, failures, 0, table)
		assert.Equal(t, "user", kind, table)
		assert.Equal(t, user.ID, who, table)
	}
}

func jsonField(t *testing.T, raw string, path ...string) string {
	t.Helper()
	var doc map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(raw), &doc))
	var current interface{} = doc
	for _, key := range path {
		object, ok := current.(map[string]interface{})
		require.True(t, ok, "%s in %s", key, raw)
		current = object[key]
	}
	text, ok := current.(string)
	require.True(t, ok, "%v in %s", path, raw)
	return text
}

// F5. A deletion asks the record whether it can write before it tears anything down. With the record broken it removes nothing: the integrations
// are still on the workspace, the tasks are still there, the database is still there, and "Nothing was changed" is true.
func TestSettingChanges_ABrokenRecordRemovesNothingOfAWorkspaceThatIsDeleted(t *testing.T) {
	rig := newRootRig(t)
	workspace, err := rig.suite.DataFactory.CreateWorkspace()
	require.NoError(t, err)
	integration, err := rig.suite.DataFactory.SetupWorkspaceWithSMTPProvider(workspace.ID)
	require.NoError(t, err)
	_, err = rig.suite.DataFactory.CreateTask(workspace.ID)
	require.NoError(t, err)
	workspaceDB, err := rig.suite.DBManager.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)
	var databaseName string
	require.NoError(t, workspaceDB.QueryRow(`SELECT current_database()`).Scan(&databaseName))

	integrationsOf := func() int {
		return rig.count(`SELECT coalesce(jsonb_array_length(integrations), 0) FROM workspaces WHERE id = $1`, workspace.ID)
	}
	tasksOf := func() int { return rig.count(`SELECT count(*) FROM tasks WHERE workspace_id = $1`, workspace.ID) }
	require.Equal(t, 1, integrationsOf())
	require.Equal(t, 1, tasksOf())

	_, err = rig.system.Exec(`ALTER TABLE setting_changes RENAME TO setting_changes_away`)
	require.NoError(t, err)
	mended := false
	mend := func() {
		if !mended {
			mended = true
			_, err := rig.system.Exec(`ALTER TABLE setting_changes_away RENAME TO setting_changes`)
			require.NoError(t, err)
		}
	}
	defer mend()

	status, raw := rig.post("workspaces.delete", map[string]interface{}{"id": workspace.ID})
	assert.Equal(t, http.StatusInternalServerError, status, raw)
	assert.Contains(t, raw, "The change was not saved")
	assert.Contains(t, raw, "Nothing was changed")
	assert.Equal(t, 1, integrationsOf(), "the integration %s is still on the workspace", integration.ID)
	assert.Equal(t, 1, tasksOf(), "its task is still there")
	assert.Equal(t, 1, rig.count(`SELECT count(*) FROM pg_database WHERE datname = $1`, databaseName), "its database is still there")
	assert.Equal(t, 1, rig.count(`SELECT count(*) FROM workspaces WHERE id = $1`, workspace.ID))

	// mended, the same call deletes it all
	mend()
	status, raw = rig.post("workspaces.delete", map[string]interface{}{"id": workspace.ID})
	require.Equal(t, http.StatusOK, status, raw)
	assert.Equal(t, 0, tasksOf())
	assert.Equal(t, 0, rig.count(`SELECT count(*) FROM workspaces WHERE id = $1`, workspace.ID))
}
