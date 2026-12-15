package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/crypto"
)

// T10: the settings of several checker servers, through the real UpdateIntegration with the body of a request.

const serversPassphrase = "secret_key"

func encryptedFor(t *testing.T, plain string) string {
	t.Helper()
	out, err := crypto.EncryptString(plain, serversPassphrase)
	require.NoError(t, err)
	return out
}

// storedServers is a stored integration with the first server and the servers 2 and 3, each with a token of its own.
func storedServers(t *testing.T) *domain.EmailValidationSettings {
	t.Helper()
	on := true
	return &domain.EmailValidationSettings{
		EndpointURL: "https://one.test", AccessClientID: "id.one", EncryptedAccessClientSecret: encryptedFor(t, "token-one"), Enabled: true,
		ProbeIP: "203.0.113.1", MailLanePerMinute: 3, DailyCap: 900, LastServerID: 3,
		OtherServers: []domain.EmailValidationServer{
			{ID: 2, Name: "Two", EndpointURL: "https://two.test", AccessClientID: "id.two", EncryptedAccessClientSecret: encryptedFor(t, "token-two"), ProbeIP: "203.0.113.2", Enabled: &on, ChecksPerMinute: 2},
			{ID: 3, Name: "Three", EndpointURL: "https://three.test", AccessClientID: "id.three", EncryptedAccessClientSecret: encryptedFor(t, "token-three"), ProbeIP: "203.0.113.3", Enabled: &on, ChecksPerMinute: 4},
		},
	}
}

// saveBody runs a save of the JSON body against the stored settings through UpdateIntegration. highest is what the state table knows.
func saveBody(t *testing.T, stored *domain.EmailValidationSettings, body string, highest int) (*domain.EmailValidationSettings, error) {
	t.Helper()
	svc, repo, auth := newWorkspaceServiceForEmailValidation(t)
	asOwner(auth)
	repo.EXPECT().GetByID(gomock.Any(), "ws1").Return(&domain.Workspace{ID: "ws1", Integrations: []domain.Integration{{
		ID: "ev1", Name: "Email validation", Type: domain.IntegrationTypeEmailValidation, EmailValidationSettings: stored,
	}}}, nil)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.ExpectQuery(`SELECT COALESCE\(MAX\(id\), 0\) FROM email_validation_state`).WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(highest))
	repo.EXPECT().GetConnection(gomock.Any(), "ws1").Return(db, nil).AnyTimes()
	var got *domain.EmailValidationSettings
	repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ws *domain.Workspace) error {
		got = ws.Integrations[0].EmailValidationSettings
		return nil
	}).AnyTimes()
	var settings domain.EmailValidationSettings
	require.NoError(t, json.Unmarshal([]byte(body), &settings))
	err = svc.UpdateIntegration(context.Background(), domain.UpdateIntegrationRequest{
		WorkspaceID: "ws1", IntegrationID: "ev1", Name: "Email validation", EmailValidationSettings: &settings,
	})
	return got, err
}

func serverOf(t *testing.T, s *domain.EmailValidationSettings, id int) domain.EmailValidationServer {
	t.Helper()
	e, ok := s.ServerEntry(id)
	require.True(t, ok, "server %d is in the list", id)
	return e
}

func TestServers_TodaysJSONLoadsUnchanged(t *testing.T) {
	today := `{"endpoint_url":"https://one.test","access_client_id":"id.one","encrypted_access_client_secret":"abc","enabled":true,"pace_per_minute":4,"mail_lane_per_minute":3,"daily_cap":900,"unknown_retry_minutes":30,"probe_ip":"203.0.113.1"}`
	var s domain.EmailValidationSettings
	require.NoError(t, json.Unmarshal([]byte(today), &s))
	all := s.AllServers()
	require.Len(t, all, 1, "the one server there always was")
	assert.Equal(t, 1, all[0].ID)
	assert.Equal(t, "https://one.test", all[0].EndpointURL)
	assert.Equal(t, 3, all[0].ChecksPerMinute)
	assert.True(t, all[0].On(), "missing is on")
	out, err := json.Marshal(&s)
	require.NoError(t, err)
	for _, key := range []string{"servers", "other_servers", "server_name", "server_off", "last_server_id", "remove_servers"} {
		assert.NotContains(t, string(out), `"`+key+`"`, "one server configured stores exactly what it stored before")
	}
}

func TestServers_ASaveOfTodaysConsoleKeepsEveryOtherServerAndItsSecret(t *testing.T) {
	got, err := saveBody(t, storedServers(t), `{"endpoint_url":"https://one.test","access_client_id":"id.one","daily_cap":500}`, 0)
	require.NoError(t, err)
	assert.Equal(t, 500, got.DailyCap)
	require.Len(t, got.OtherServers, 2)
	two, three := serverOf(t, got, 2), serverOf(t, got, 3)
	assert.Equal(t, "Two", two.Name)
	assert.Equal(t, "https://two.test", two.EndpointURL)
	assert.Equal(t, 2, two.ChecksPerMinute)
	assert.NoError(t, got.DecryptSecretKeys(serversPassphrase))
	assert.Equal(t, "token-two", serverOf(t, got, 2).AccessClientSecret, "the secret of server 2 is kept")
	assert.Equal(t, "token-three", serverOf(t, got, 3).AccessClientSecret)
	assert.Equal(t, "token-one", got.AccessClientSecret)
	assert.Equal(t, 4, three.ChecksPerMinute)
}

func TestServers_TwoOpenFormsThatChangeDifferentServersBothWin(t *testing.T) {
	stored := storedServers(t)
	// Form A was opened first and changes server 2; form B, opened at the same time, changes server 3. Neither sends the other's server.
	afterA, err := saveBody(t, stored, `{"endpoint_url":"https://one.test","access_client_id":"id.one","servers":[{"id":2,"name":"Two renamed","checks_per_minute":1}]}`, 0)
	require.NoError(t, err)
	afterB, err := saveBody(t, afterA, `{"endpoint_url":"https://one.test","access_client_id":"id.one","servers":[{"id":3,"enabled":false}]}`, 0)
	require.NoError(t, err)
	two, three := serverOf(t, afterB, 2), serverOf(t, afterB, 3)
	assert.Equal(t, "Two renamed", two.Name)
	assert.Equal(t, 1, two.ChecksPerMinute)
	assert.False(t, three.On())
	assert.Equal(t, "Three", three.Name, "what the save left out keeps its stored value")
	assert.Equal(t, "https://three.test", three.EndpointURL)
	assert.True(t, two.On())
	assert.NoError(t, afterB.DecryptSecretKeys(serversPassphrase))
	assert.Equal(t, "token-two", serverOf(t, afterB, 2).AccessClientSecret, "a field left out keeps the secret too")
}

func TestServers_AddRemoveAndTheIdIsNeverUsedAgain(t *testing.T) {
	stored := storedServers(t)
	added, err := saveBody(t, stored, `{"endpoint_url":"https://one.test","access_client_id":"id.one","servers":[{"name":"Four","endpoint_url":"https://four.test","probe_ip":"203.0.113.4"}]}`, 3)
	require.NoError(t, err)
	four := serverOf(t, added, 4)
	assert.Equal(t, "Four", four.Name)
	assert.Equal(t, 3, four.ChecksPerMinute, "a new entry takes the number of the first server")
	assert.True(t, four.On())
	assert.Len(t, added.AllServers(), 4)

	removed, err := saveBody(t, added, `{"endpoint_url":"https://one.test","access_client_id":"id.one","remove_servers":[4,2]}`, 4)
	require.NoError(t, err)
	assert.Equal(t, []int{1, 3}, removed.ServerIDs())

	again, err := saveBody(t, removed, `{"endpoint_url":"https://one.test","access_client_id":"id.one","servers":[{"name":"Five","endpoint_url":"https://five.test","probe_ip":"203.0.113.5"}]}`, 0)
	require.NoError(t, err)
	assert.Equal(t, []int{1, 3, 5}, again.ServerIDs(), "4 was the highest ever used: a server added afterwards gets a new id")

	// The state table has seen a higher id than the settings ever named: the new one is above it.
	viaState, err := saveBody(t, storedServers(t), `{"endpoint_url":"https://one.test","access_client_id":"id.one","servers":[{"name":"Late","endpoint_url":"https://late.test","probe_ip":"203.0.113.9"}]}`, 11)
	require.NoError(t, err)
	assert.Equal(t, []int{1, 2, 3, 12}, viaState.ServerIDs())
}

func TestServers_WhatASaveMayNotDo(t *testing.T) {
	cases := map[string]struct{ body, want string }{
		"a host already in the list":          {`{"servers":[{"name":"Dup","endpoint_url":"https://two.test/","probe_ip":"203.0.113.8"}]}`, "same host"},
		"the host of the first server":        {`{"servers":[{"name":"Dup","endpoint_url":"https://ONE.test","probe_ip":"203.0.113.8"}]}`, "same host"},
		"an unknown id":                       {`{"servers":[{"id":9,"name":"x"}]}`, "no server 9"},
		"an unknown id to remove":             {`{"remove_servers":[9]}`, "no server 9"},
		"server 1 cannot be removed":          {`{"remove_servers":[1]}`, "cannot be removed"},
		"no probe ip":                         {`{"servers":[{"name":"x","endpoint_url":"https://x.test"}]}`, "probe IP is required"},
		"a probe ip that is not IPv4":         {`{"servers":[{"name":"x","endpoint_url":"https://x.test","probe_ip":"::1"}]}`, "IPv4"},
		"checks per minute above 4":           {`{"servers":[{"id":2,"checks_per_minute":5}]}`, "checks_per_minute"},
		"a new entry with a token but none":   {`{"servers":[{"name":"x","endpoint_url":"https://x.test","probe_ip":"203.0.113.8","access_client_id":"id.x"}]}`, "secret is required"},
		"the last one switched off":           {`{"remove_servers":[2,3],"servers":[{"id":1,"enabled":false}]}`, "At least one server must stay on. To stop all checks, switch Enabled off instead."},
		"the same entry twice":                {`{"servers":[{"id":2,"name":"a"},{"id":2,"name":"b"}]}`, "twice"},
		"both ways of naming and they differ": {`{"endpoint_url":"https://one.test","probe_ip":"203.0.113.77","servers":[{"id":1,"probe_ip":"203.0.113.1"}]}`, "differ"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			body := c.body
			if !strings.Contains(body, `"endpoint_url":"https://one.test"`) {
				body = `{"endpoint_url":"https://one.test","access_client_id":"id.one",` + strings.TrimPrefix(body, "{")
			}
			_, err := saveBody(t, storedServers(t), body, 3)
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.want)
			var invalid domain.ValidationError
			assert.ErrorAs(t, err, &invalid, "a person's to fix: a 400 with its sentence")
		})
	}
}

func TestServers_TheLastOneOnAndServerOneOff(t *testing.T) {
	// Server 1 can be switched off while another is on.
	got, err := saveBody(t, storedServers(t), `{"endpoint_url":"https://one.test","access_client_id":"id.one","servers":[{"id":1,"enabled":false,"name":"Old"}]}`, 0)
	require.NoError(t, err)
	one := serverOf(t, got, 1)
	assert.False(t, one.On())
	assert.Equal(t, "Old", one.Name)
	assert.True(t, got.ServerOff)
	assert.False(t, got.ServerOn(1))
	assert.True(t, got.ServerOn(2))
	// ... and then the others cannot all go.
	_, err = saveBody(t, got, `{"endpoint_url":"https://one.test","access_client_id":"id.one","remove_servers":[2],"servers":[{"id":3,"enabled":false}]}`, 0)
	require.ErrorContains(t, err, "At least one server must stay on")
	// An old client that sends today's fields keeps the switch of server 1.
	again, err := saveBody(t, got, `{"endpoint_url":"https://one.test","access_client_id":"id.one","daily_cap":1}`, 0)
	require.NoError(t, err)
	assert.False(t, serverOf(t, again, 1).On())
	// Only the first server, switched off: refused (nothing else would be on).
	_, err = saveBody(t, &domain.EmailValidationSettings{EndpointURL: "https://one.test", Enabled: true}, `{"endpoint_url":"https://one.test","servers":[{"id":1,"enabled":false}]}`, 0)
	require.ErrorContains(t, err, "At least one server must stay on")
}

func TestServers_AChangedEndpointNeedsItsSecretAgain(t *testing.T) {
	// Server 2: another host, an access id, no secret.
	_, err := saveBody(t, storedServers(t), `{"endpoint_url":"https://one.test","access_client_id":"id.one","servers":[{"id":2,"endpoint_url":"https://moved.test"}]}`, 0)
	require.ErrorContains(t, err, domain.EmailValidationSecretRequiredMessage)
	// With the secret in the same save: fine, and the new secret replaces the old.
	got, err := saveBody(t, storedServers(t), `{"endpoint_url":"https://one.test","access_client_id":"id.one","servers":[{"id":2,"endpoint_url":"https://moved.test","access_client_secret":"fresh"}]}`, 0)
	require.NoError(t, err)
	require.NoError(t, got.DecryptSecretKeys(serversPassphrase))
	assert.Equal(t, "fresh", serverOf(t, got, 2).AccessClientSecret)
	assert.Equal(t, "token-three", serverOf(t, got, 3).AccessClientSecret, "another server's token is untouched")
	// A path alone is not a change of address.
	got, err = saveBody(t, storedServers(t), `{"endpoint_url":"https://one.test","access_client_id":"id.one","servers":[{"id":2,"endpoint_url":"https://two.test/api"}]}`, 0)
	require.NoError(t, err)
	require.NoError(t, got.DecryptSecretKeys(serversPassphrase))
	assert.Equal(t, "token-two", serverOf(t, got, 2).AccessClientSecret)
	// The first server, by today's fields: the same rule.
	_, err = saveBody(t, storedServers(t), `{"endpoint_url":"https://moved-one.test","access_client_id":"id.one"}`, 0)
	require.ErrorContains(t, err, domain.EmailValidationSecretRequiredMessage)
	// ... and by its entry.
	_, err = saveBody(t, storedServers(t), `{"servers":[{"id":1,"endpoint_url":"https://moved-one.test"}]}`, 0)
	require.ErrorContains(t, err, domain.EmailValidationSecretRequiredMessage)
	// Clearing the access id moves the server off Access; the secret goes with it.
	got, err = saveBody(t, storedServers(t), `{"endpoint_url":"https://one.test","access_client_id":"id.one","servers":[{"id":3,"endpoint_url":"http://plain.test:8080","access_client_id":""}]}`, 0)
	require.NoError(t, err)
	assert.Empty(t, serverOf(t, got, 3).EncryptedAccessClientSecret)
}

func TestServers_NoSecretOfAnyEntryIsInAnAPIAnswer(t *testing.T) {
	stored := storedServers(t)
	require.NoError(t, stored.DecryptSecretKeys(serversPassphrase)) // as a read of the workspace leaves them
	integration := domain.Integration{ID: "ev1", Type: domain.IntegrationTypeEmailValidation, EmailValidationSettings: stored}
	workspace := &domain.Workspace{ID: "ws1", Integrations: []domain.Integration{integration}}
	enc2, enc3 := stored.OtherServers[0].EncryptedAccessClientSecret, stored.OtherServers[1].EncryptedAccessClientSecret
	workspace.Redact()
	workspace.Redact() // twice is the same as once
	out, err := json.Marshal(workspace)
	require.NoError(t, err)
	text := string(out)
	for _, secret := range []string{"token-one", "token-two", "token-three", enc2, enc3} {
		assert.NotContains(t, text, secret, "no secret, plain or encrypted, of any server but what server 1 carries today")
	}
	assert.NotContains(t, text, "other_servers")
	assert.Contains(t, text, `"servers"`)
	raw, err := json.Marshal(workspace.Integrations[0].EmailValidationSettings)
	require.NoError(t, err)
	var answered domain.EmailValidationSettings
	require.NoError(t, json.Unmarshal(raw, &answered))
	require.Len(t, answered.Servers, 3, "the API answers servers with ALL entries")
	assert.Equal(t, []int{1, 2, 3}, []int{answered.Servers[0].ID, answered.Servers[1].ID, answered.Servers[2].ID})
	assert.Equal(t, "https://two.test", answered.Servers[1].EndpointURL)
	for _, e := range answered.Servers {
		assert.Empty(t, e.AccessClientSecret)
		assert.Empty(t, e.EncryptedAccessClientSecret)
	}
}

// F10: a secret that is sent as an empty string, while one is stored, is left out: the stored one stays. For server 1's field at the top, for server 1's entry
// and for the entry of another server alike, with the secret of every other server untouched.
func TestServers_AnEmptySecretIsLeftOutAndTheStoredOneStays(t *testing.T) {
	for name, body := range map[string]string{
		"server 1, the field at the top":        `{"endpoint_url":"https://one.test","access_client_id":"id.one","access_client_secret":""}`,
		"server 1, its entry":                   `{"endpoint_url":"https://one.test","access_client_id":"id.one","servers":[{"id":1,"access_client_secret":""}]}`,
		"server 1, its entry only":              `{"servers":[{"id":1,"access_client_secret":""}]}`,
		"server 2, its entry":                   `{"endpoint_url":"https://one.test","access_client_id":"id.one","servers":[{"id":2,"access_client_secret":""}]}`,
		"server 2, its entry only":              `{"servers":[{"id":2,"access_client_secret":""}]}`,
		"server 2, entry with the id":           `{"endpoint_url":"https://one.test","access_client_id":"id.one","servers":[{"id":2,"access_client_id":"id.two","access_client_secret":""}]}`,
		"every secret at once":                  `{"endpoint_url":"https://one.test","access_client_id":"id.one","access_client_secret":"","servers":[{"id":1,"access_client_secret":""},{"id":2,"access_client_secret":""},{"id":3,"access_client_secret":""}]}`,
		"server 3, with the same address":       `{"endpoint_url":"https://one.test","access_client_id":"id.one","servers":[{"id":3,"endpoint_url":"https://three.test","access_client_secret":""}]}`,
		"server 2, every field but the secret":  `{"endpoint_url":"https://one.test","access_client_id":"id.one","servers":[{"id":2,"name":"Two","endpoint_url":"https://two.test","access_client_id":"id.two","access_client_secret":"","probe_ip":"203.0.113.2","enabled":true,"checks_per_minute":2}]}`,
		"a null is left out as well":            `{"endpoint_url":"https://one.test","access_client_id":"id.one","access_client_secret":null,"servers":[{"id":2,"access_client_secret":null}]}`,
		"server 1, its entry with every field":  `{"servers":[{"id":1,"endpoint_url":"https://one.test","access_client_id":"id.one","access_client_secret":"","probe_ip":"203.0.113.1"}]}`,
		"server 1, at the top and in its entry": `{"endpoint_url":"https://one.test","access_client_id":"id.one","access_client_secret":"","servers":[{"id":1,"endpoint_url":"https://one.test","access_client_id":"id.one","access_client_secret":""}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := saveBody(t, storedServers(t), body, 0)
			require.NoError(t, err)
			require.NoError(t, got.DecryptSecretKeys(serversPassphrase))
			assert.Equal(t, "token-one", got.AccessClientSecret)
			assert.Equal(t, "token-two", serverOf(t, got, 2).AccessClientSecret)
			assert.Equal(t, "token-three", serverOf(t, got, 3).AccessClientSecret)
		})
	}
}

// createBody runs a create of the JSON body through CreateIntegration, with a state table whose highest id is `highest`, and answers the settings it stored.
func createBody(t *testing.T, body string, highest int) (*domain.EmailValidationSettings, error) {
	t.Helper()
	svc, repo, auth := newWorkspaceServiceForEmailValidation(t)
	asOwner(auth)
	repo.EXPECT().GetByID(gomock.Any(), "ws1").Return(&domain.Workspace{ID: "ws1"}, nil)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.ExpectQuery(`SELECT COALESCE\(MAX\(id\), 0\) FROM email_validation_state`).WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(highest))
	repo.EXPECT().GetConnection(gomock.Any(), "ws1").Return(db, nil).AnyTimes()
	var got *domain.EmailValidationSettings
	repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ws *domain.Workspace) error {
		got = ws.Integrations[0].EmailValidationSettings
		return nil
	}).AnyTimes()
	var settings domain.EmailValidationSettings
	require.NoError(t, json.Unmarshal([]byte(body), &settings))
	_, err = svc.CreateIntegration(context.Background(), domain.CreateIntegrationRequest{
		WorkspaceID: "ws1", Name: "Email validation", Type: domain.IntegrationTypeEmailValidation, EmailValidationSettings: &settings,
	})
	return got, err
}

// G6: a create that names `servers` gives its new servers ids above the highest the state table ever held, as an update does: an integration that was
// deleted and made again never gives id 2 to a new server while the state row of the old server 2 (its stalls, its rest, its counts) is still there.
func TestServers_ACreateNeverReusesAnIdOfAnOldStateRow(t *testing.T) {
	const body = `{"endpoint_url":"https://one.test","access_client_id":"id.one","access_client_secret":"tok-one","servers":[` +
		`{"name":"Two","endpoint_url":"https://two.test","probe_ip":"203.0.113.2"},{"name":"Three","endpoint_url":"https://three.test","probe_ip":"203.0.113.3"}]}`
	fresh, err := createBody(t, body, 0)
	require.NoError(t, err)
	assert.Equal(t, 2, serverOf(t, fresh, 2).ID, "no state row was ever made: the ids are from 2")
	assert.Equal(t, "Three", serverOf(t, fresh, 3).Name)

	again, err := createBody(t, body, 4)
	require.NoError(t, err)
	ids := []int{}
	for _, e := range again.AllServers() {
		ids = append(ids, e.ID)
	}
	assert.Equal(t, []int{1, 5, 6}, ids, "the old servers 2 to 4 left state rows behind: the new ones are 5 and 6")
	assert.Equal(t, 6, again.LastServerID)
}
