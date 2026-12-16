//go:build integration

package integration

import (
	"database/sql"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/tests/testutil"
)

// The last round, through the routes of the product with the record broken in both databases (its table renamed away): a hold on a sender domain
// that has no row yet, a hold that comes with a block list verdict, one hold made another, the growth hold, a broadcast cancelled by an API key, and
// the pause of a flow whose stored row Go does not write back the way it read it, all go through; the opposite of each is refused; and every
// refusal is counted by the server, in a row of its own, with who made it.
func TestSettingChanges_TheHoldsAndThePauseOfTheRealRoutesGoThroughABrokenRecord(t *testing.T) {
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
	ownerToken := suite.APIClient.GetToken()
	system := suite.DBManager.GetDB()
	workspaceDB, err := suite.DBManager.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)
	apiKey, err := suite.DataFactory.CreateAPIKey(workspace.ID)
	require.NoError(t, err)
	keyToken := suite.ServerManager.GetApp().GetAuthService().(*service.AuthService).GenerateAPIAuthToken(apiKey)
	require.NotEmpty(t, keyToken)

	post := func(token, route string, body map[string]interface{}) (int, string) {
		suite.APIClient.SetToken(token)
		resp, err := suite.APIClient.Post("/api/"+route, body)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(raw)
	}
	senderDomain := integration.EmailProvider.Senders[0].Email[strings.Index(integration.EmailProvider.Senders[0].Email, "@")+1:]

	// the state the stops start from, made while the record is healthy: a flow that is live and whose stored row does not round-trip through Go
	// (an empty category that Go reads as none and writes as NULL, and a key of a step and of the trigger that Go does not know), and a broadcast
	automationID := "auto-" + uuid.New().String()[:8]
	status, raw := post(ownerToken, "automations.create", map[string]interface{}{"workspace_id": workspace.ID, "automation": map[string]interface{}{
		"id": automationID, "workspace_id": workspace.ID, "name": "Flow", "status": "draft", "list_id": list.ID,
		"trigger":      map[string]interface{}{"event_kind": "custom_event", "custom_event_name": "signed_up", "frequency": "every_time"},
		"root_node_id": "n1",
		"nodes": []interface{}{map[string]interface{}{"id": "n1", "automation_id": automationID, "type": "delay",
			"config": map[string]interface{}{"duration": 1, "unit": "days"}, "position": map[string]interface{}{"x": 0, "y": 0}}},
		"stats": map[string]interface{}{"enrolled": 0, "completed": 0, "exited": 0, "failed": 0}}})
	require.Equal(t, http.StatusCreated, status, raw)
	status, raw = post(ownerToken, "automations.activate", map[string]interface{}{"workspace_id": workspace.ID, "automation_id": automationID})
	require.Equal(t, http.StatusOK, status, raw)
	_, err = workspaceDB.Exec(`UPDATE automations SET category = '', nodes = jsonb_set(nodes, '{0,legacy_key}', '"kept"'), trigger_config = jsonb_set(trigger_config, '{legacy_key}', '"kept"') WHERE id = $1`, automationID)
	require.NoError(t, err)
	status, raw = post(ownerToken, "broadcasts.create", map[string]interface{}{"workspace_id": workspace.ID, "name": "Broadcast",
		"audience": map[string]interface{}{"list": list.ID, "exclude_unsubscribed": true}, "schedule": map[string]interface{}{"is_scheduled": false},
		"test_settings": map[string]interface{}{"enabled": false}})
	require.Equal(t, http.StatusCreated, status, raw)
	pausedID := jsonField(t, raw, "broadcast", "id")
	status, raw = post(ownerToken, "broadcasts.create", map[string]interface{}{"workspace_id": workspace.ID, "name": "Broadcast to cancel",
		"audience": map[string]interface{}{"list": list.ID, "exclude_unsubscribed": true}, "schedule": map[string]interface{}{"is_scheduled": false},
		"test_settings": map[string]interface{}{"enabled": false}})
	require.Equal(t, http.StatusCreated, status, raw)
	cancelledID := jsonField(t, raw, "broadcast", "id")
	_, err = workspaceDB.Exec(`UPDATE broadcasts SET status = 'processing' WHERE id IN ($1, $2)`, pausedID, cancelledID)
	require.NoError(t, err)

	// the record is broken in both databases
	for _, db := range []*sql.DB{system, workspaceDB} {
		_, err := db.Exec(`ALTER TABLE setting_changes RENAME TO setting_changes_away`)
		require.NoError(t, err)
		db := db
		defer func() { _, _ = db.Exec(`ALTER TABLE IF EXISTS setting_changes_away RENAME TO setting_changes`) }()
	}

	domains := map[string]string{"person": senderDomain, "growth": "growth.example.test", "lowered": "lowered.example.test", "gate": "gate.example.test", "listing": "listing.example.test", "raised": "raised.example.test"}
	now := time.Now().UTC().Format(time.RFC3339)
	type call struct {
		what, token, route string
		body               map[string]interface{}
		ok                 bool
	}
	calls := []call{
		// a domain with no row yet is made by an insert and held
		{"a person holds a domain that has no row yet", ownerToken, "senderDomains.update",
			map[string]interface{}{"workspace_id": workspace.ID, "domain": domains["person"], "state": "held_manual", "state_reason": "wrong price"}, true},
		{"a key switches on the growth hold of a domain that has no row yet", keyToken, "senderDomains.update",
			map[string]interface{}{"workspace_id": workspace.ID, "domain": domains["growth"], "warmup_hold": true}, true},
		{"a person lowers the limit of a domain that has no row yet", ownerToken, "senderDomains.update",
			map[string]interface{}{"workspace_id": workspace.ID, "domain": domains["lowered"], "daily_cap": 300}, true},
		{"a key holds a domain for its gate, and then a person's hold takes it over", keyToken, "senderDomains.update",
			map[string]interface{}{"workspace_id": workspace.ID, "domain": domains["gate"], "state": "held_gate", "state_reason": "the gate"}, true},
		{"a key makes the gate's hold a manual one", keyToken, "senderDomains.update",
			map[string]interface{}{"workspace_id": workspace.ID, "domain": domains["gate"], "state": "held_manual", "state_reason": "taken over"}, true},
		{"a key holds a domain that a listing made, with the verdict that comes with it", keyToken, "senderDomains.update",
			map[string]interface{}{"workspace_id": workspace.ID, "domain": domains["listing"], "blocklist_status": "listed", "blocklist_since": now, "blocklist_checked_at": now,
				"vendor_info": map[string]interface{}{"vendor": "dbl", "lists": []string{"one"}}}, true},
		// the opposite of each is refused
		{"a person raises the limit of a domain that has no row yet", ownerToken, "senderDomains.update",
			map[string]interface{}{"workspace_id": workspace.ID, "domain": domains["raised"], "daily_cap": 900}, false},
		{"a person releases the hold", ownerToken, "senderDomains.update",
			map[string]interface{}{"workspace_id": workspace.ID, "domain": domains["person"], "state": "active", "state_reason": "back"}, false},
		{"a key releases a gate's hold", keyToken, "senderDomains.update",
			map[string]interface{}{"workspace_id": workspace.ID, "domain": domains["gate"], "state": "active", "state_reason": "back"}, false},
		{"a key switches the growth hold off", keyToken, "senderDomains.update",
			map[string]interface{}{"workspace_id": workspace.ID, "domain": domains["growth"], "warmup_hold": false}, false},
		// the pause of a flow whose row does not round-trip, and the cancel of a broadcast by a key
		{"a flow paused, whose stored row Go does not write back as it read it", ownerToken, "automations.pause",
			map[string]interface{}{"workspace_id": workspace.ID, "automation_id": automationID}, true},
		{"a flow made live", ownerToken, "automations.activate", map[string]interface{}{"workspace_id": workspace.ID, "automation_id": automationID}, false},
		{"a broadcast cancelled by an API key", keyToken, "broadcasts.cancel", map[string]interface{}{"workspace_id": workspace.ID, "id": cancelledID}, true},
		{"a broadcast paused", ownerToken, "broadcasts.pause", map[string]interface{}{"workspace_id": workspace.ID, "id": pausedID}, true},
		{"a broadcast resumed", ownerToken, "broadcasts.resume", map[string]interface{}{"workspace_id": workspace.ID, "id": pausedID}, false},
	}
	refused := 0
	for _, c := range calls {
		status, raw := post(c.token, c.route, c.body)
		if c.ok {
			assert.Equal(t, http.StatusOK, status, "%s goes through a broken record: %s", c.what, raw)
		} else {
			assert.Equal(t, http.StatusInternalServerError, status, "%s is refused while the record is broken: %s", c.what, raw)
			assert.Contains(t, raw, "The change was not saved", c.what)
			refused++
		}
	}

	// what stopped is stopped, and a domain whose limit was raised was not made
	state := func(domain string) (state string, cap int, hold bool, blocklist sql.NullString) {
		require.NoError(t, workspaceDB.QueryRow(`SELECT state, daily_cap, coalesce(warmup_hold, false), blocklist_status FROM sender_domains WHERE domain = $1`, domain).Scan(&state, &cap, &hold, &blocklist))
		return
	}
	held, _, _, _ := state(domains["person"])
	assert.Equal(t, "held_manual", held)
	_, _, hold, _ := state(domains["growth"])
	assert.True(t, hold)
	_, lowered, _, _ := state(domains["lowered"])
	assert.Equal(t, 300, lowered)
	taken, _, _, _ := state(domains["gate"])
	assert.Equal(t, "held_manual", taken)
	listed, _, _, verdict := state(domains["listing"])
	assert.Equal(t, "held_blocklist", listed)
	assert.Equal(t, "listed", verdict.String)
	var rows int
	require.NoError(t, workspaceDB.QueryRow(`SELECT count(*) FROM sender_domains WHERE domain = $1`, domains["raised"]).Scan(&rows))
	assert.Zero(t, rows, "a refused request creates nothing")
	var automationStatus string
	var category sql.NullString
	require.NoError(t, workspaceDB.QueryRow(`SELECT status, category FROM automations WHERE id = $1`, automationID).Scan(&automationStatus, &category))
	assert.Equal(t, "paused", automationStatus)
	assert.True(t, category.Valid && category.String == "", "the pause wrote the status and nothing else: the row is as it was")
	var legacy string
	require.NoError(t, workspaceDB.QueryRow(`SELECT nodes #>> '{0,legacy_key}' FROM automations WHERE id = $1`, automationID).Scan(&legacy))
	assert.Equal(t, "kept", legacy)
	assert.Equal(t, "cancelled", broadcastStatusOf(t, workspaceDB, cancelledID))
	assert.Equal(t, "paused", broadcastStatusOf(t, workspaceDB, pausedID), "the resume was refused")

	// every refusal is counted by the server in a row of its own, with who made it, and the stops that went through in the row of the table
	var refusedCount int
	require.NoError(t, workspaceDB.QueryRow(`SELECT coalesce(sum(failures), 0) FROM setting_change_failures WHERE table_name LIKE 'refused:%'`).Scan(&refusedCount))
	assert.Equal(t, refused, refusedCount, "one count for each refusal")
	var kind, who string
	require.NoError(t, workspaceDB.QueryRow(`SELECT last_who_kind, last_who FROM setting_change_failures WHERE table_name = 'refused:sender_domains'`).Scan(&kind, &who))
	assert.Contains(t, []string{"user", "key"}, kind)
	assert.NotEmpty(t, who)
	var counted int
	require.NoError(t, workspaceDB.QueryRow(`SELECT coalesce(sum(failures), 0) FROM setting_change_failures WHERE table_name = 'sender_domains'`).Scan(&counted))
	assert.Greater(t, counted, 0, "the stops that went through are counted as before")
}

func broadcastStatusOf(t *testing.T, db *sql.DB, id string) string {
	t.Helper()
	var status string
	require.NoError(t, db.QueryRow(`SELECT status FROM broadcasts WHERE id = $1`, id).Scan(&status))
	return status
}
