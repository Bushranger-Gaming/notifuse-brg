package http

// The settings of several checker servers through the whole way: the real handler, the real auth middleware and the real WorkspaceService, with only
// the repository behind them mocked, and bodies that are the JSON a console sends. Round 3, point 5: a save that names server 1 only in `servers`, or
// names no server 1 at all, passes without endpoint_url, the access id or any other field of today at the top, and the stored ones stay.

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/crypto"
)

const serversPassphrase = "secret_key" // what newCheckerSwitchServer's service encrypts with

func encrypted(t *testing.T, plain string) string {
	t.Helper()
	out, err := crypto.EncryptString(plain, serversPassphrase)
	require.NoError(t, err)
	return out
}

// storedChecker is the stored integration with the first server and the servers 2 and 3, each with a token of its own.
func storedChecker(t *testing.T) *domain.EmailValidationSettings {
	t.Helper()
	on := true
	return &domain.EmailValidationSettings{
		EndpointURL: "https://one.test", AccessClientID: "id.one", EncryptedAccessClientSecret: encrypted(t, "token-one"), Enabled: true,
		ProbeIP: "203.0.113.1", MailLanePerMinute: 3, DailyCap: 900, LastServerID: 3,
		OtherServers: []domain.EmailValidationServer{
			{ID: 2, Name: "Two", EndpointURL: "https://two.test", AccessClientID: "id.two", EncryptedAccessClientSecret: encrypted(t, "token-two"), ProbeIP: "203.0.113.2", Enabled: &on, ChecksPerMinute: 2},
			{ID: 3, Name: "Three", EndpointURL: "https://three.test", AccessClientID: "id.three", EncryptedAccessClientSecret: encrypted(t, "token-three"), ProbeIP: "203.0.113.3", Enabled: &on, ChecksPerMinute: 4},
		},
	}
}

// settingsBody is the update a console sends with only this inside email_validation_settings.
func settingsBody(settings string) string {
	return `{"workspace_id":"ws-1","integration_id":"int-1","name":"Checker","email_validation_settings":` + settings + `}`
}

// saved is the settings the handler's save left (decrypted for the comparison), after requiring that it answered 200.
func saved(t *testing.T, s *checkerSwitchServer, rec interface{ Result() *http.Response }) *domain.EmailValidationSettings {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Result().StatusCode)
	require.NotNil(t, *s.saved, "the save was written")
	got := (*s.saved).Integrations[0].EmailValidationSettings
	require.NotNil(t, got)
	require.NoError(t, got.DecryptSecretKeys(serversPassphrase))
	return got
}

func requireFirstServerAsStored(t *testing.T, got *domain.EmailValidationSettings) {
	t.Helper()
	assert.Equal(t, "https://one.test", got.EndpointURL, "server 1's address stays")
	assert.Equal(t, "id.one", got.AccessClientID)
	assert.Equal(t, "token-one", got.AccessClientSecret, "server 1's secret stays")
	assert.Equal(t, "203.0.113.1", got.ProbeIP)
	assert.Equal(t, 3, got.MailLanePerMinute)
	assert.Equal(t, 900, got.DailyCap)
	assert.True(t, got.Enabled)
}

func TestWorkspaceHandler_UpdateIntegration_ASaveThatNamesServerOneOnlyInServersKeepsTheFieldsOfToday(t *testing.T) {
	s := newCheckerSwitchServer(t, storedChecker(t))
	rec := s.do("/api/workspaces.updateIntegration", settingsBody(`{"servers":[{"id":1,"name":"First, renamed"}]}`))
	got := saved(t, s, rec)
	first, ok := got.ServerEntry(1)
	require.True(t, ok)
	assert.Equal(t, "First, renamed", first.Name)
	requireFirstServerAsStored(t, got)
	require.Len(t, got.OtherServers, 2)
	assert.Equal(t, "token-two", got.OtherServers[0].AccessClientSecret)
	assert.Equal(t, "token-three", got.OtherServers[1].AccessClientSecret)
}

func TestWorkspaceHandler_UpdateIntegration_ASaveThatNamesNoServerOneKeepsTheFieldsOfToday(t *testing.T) {
	for name, c := range map[string]struct {
		body  string
		check func(t *testing.T, got *domain.EmailValidationSettings)
	}{
		"only another entry": {`{"servers":[{"id":2,"name":"Two, renamed"}]}`, func(t *testing.T, got *domain.EmailValidationSettings) {
			require.Len(t, got.OtherServers, 2)
			assert.Equal(t, "Two, renamed", got.OtherServers[0].Name)
			assert.Equal(t, "token-two", got.OtherServers[0].AccessClientSecret)
		}},
		"only remove_servers": {`{"remove_servers":[3]}`, func(t *testing.T, got *domain.EmailValidationSettings) {
			require.Len(t, got.OtherServers, 1)
			assert.Equal(t, 2, got.OtherServers[0].ID)
			assert.Equal(t, "token-two", got.OtherServers[0].AccessClientSecret)
			assert.Equal(t, 3, got.LastServerID, "an id is never used again")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newCheckerSwitchServer(t, storedChecker(t))
			rec := s.do("/api/workspaces.updateIntegration", settingsBody(c.body))
			got := saved(t, s, rec)
			requireFirstServerAsStored(t, got)
			c.check(t, got)
		})
	}
	// A server that is not in the list is the person's to fix, with the words of the list, and nothing is written.
	s := newCheckerSwitchServer(t, storedChecker(t))
	rec := s.do("/api/workspaces.updateIntegration", settingsBody(`{"servers":[{"id":9,"name":"Nine"}]}`))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "there is no server 9")
	assert.Zero(t, *s.writes)
}

// oneChecker is the stored integration with the first server alone.
func oneChecker(t *testing.T) *domain.EmailValidationSettings {
	t.Helper()
	return &domain.EmailValidationSettings{
		EndpointURL: "https://one.test", AccessClientID: "id.one", EncryptedAccessClientSecret: encrypted(t, "token-one"), Enabled: true,
		ProbeIP: "203.0.113.1", MailLanePerMinute: 3, DailyCap: 900,
	}
}

// --- c10 begin ---
// Round 3, C10 through the handler: the daily cap left out of a save is kept, 0 sent is none.
func TestWorkspaceHandler_UpdateIntegration_TheDailyCapLeftOutIsKept(t *testing.T) {
	s := newCheckerSwitchServer(t, storedChecker(t))
	got := saved(t, s, s.do("/api/workspaces.updateIntegration", settingsBody(`{"endpoint_url":"https://one.test","access_client_id":"id.one","enabled":true}`)))
	assert.Equal(t, 900, got.DailyCap, "left out keeps the stored cap")
	s = newCheckerSwitchServer(t, storedChecker(t))
	got = saved(t, s, s.do("/api/workspaces.updateIntegration", settingsBody(`{"endpoint_url":"https://one.test","access_client_id":"id.one","enabled":true,"daily_cap":0}`)))
	assert.Zero(t, got.DailyCap, "0 sent is none")
}

// --- c10 end ---
// --- c11 begin ---
// Round 3, C11 through the handler: the limit of 4 is judged on the merged list (with one server server 1's entry may be 8, with two 16 is refused,
// whatever else the save names).
func TestWorkspaceHandler_UpdateIntegration_TheLimitOfFourIsJudgedOnTheMergedList(t *testing.T) {
	s := newCheckerSwitchServer(t, oneChecker(t))
	got := saved(t, s, s.do("/api/workspaces.updateIntegration", settingsBody(`{"servers":[{"id":1,"checks_per_minute":8}]}`)))
	assert.Equal(t, 8, got.MailLanePerMinute, "one server: server 1's entry may be 8, as its field was")
	for name, body := range map[string]string{
		"server 1's entry": `{"servers":[{"id":1,"checks_per_minute":16}]}`,
		"today's field":    `{"endpoint_url":"https://one.test","access_client_id":"id.one","mail_lane_per_minute":16}`,
	} {
		s = newCheckerSwitchServer(t, storedChecker(t))
		rec := s.do("/api/workspaces.updateIntegration", settingsBody(body))
		assert.Equal(t, http.StatusBadRequest, rec.Code, name)
		assert.Contains(t, rec.Body.String(), domain.EmailValidationPerServerLimitMessage, name)
		assert.Zero(t, *s.writes, name)
	}
}

// --- c11 end ---
// --- c12 begin ---
// Round 3, C12 through the handler: an empty probe_ip for server 1 is refused in words while there are two servers, and reads as "keeps the stored"
// with one.
func TestWorkspaceHandler_UpdateIntegration_AnEmptyProbeIPForServerOne(t *testing.T) {
	s := newCheckerSwitchServer(t, storedChecker(t))
	rec := s.do("/api/workspaces.updateIntegration", settingsBody(`{"servers":[{"id":1,"probe_ip":""}]}`))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), domain.EmailValidationFirstServerProbeIPMessage)
	s = newCheckerSwitchServer(t, oneChecker(t))
	got := saved(t, s, s.do("/api/workspaces.updateIntegration", settingsBody(`{"servers":[{"id":1,"probe_ip":""}]}`)))
	assert.Equal(t, "203.0.113.1", got.ProbeIP, "with one server it reads as keeps the stored one")
}

// --- c12 end ---
// Round 3, point 10: other_servers, last_server_id, server_name and server_off are the stored shape of the server list: the API never answers them and a
// save that sends them is ignored in them, so the stored list and its secrets can not be replaced that way.
func TestWorkspaceHandler_UpdateIntegration_TheStoredShapeOfTheListIsNeverTakenFromASave(t *testing.T) {
	stored := storedChecker(t)
	stored.ServerName = "Main"
	s := newCheckerSwitchServer(t, stored)
	body := settingsBody(`{"endpoint_url":"https://one.test","access_client_id":"id.one","daily_cap":900,"enabled":true,` +
		`"other_servers":[{"id":2,"name":"Evil","endpoint_url":"https://evil.test","access_client_id":"evil.id","encrypted_access_client_secret":"deadbeef","probe_ip":"203.0.113.9","checks_per_minute":1}],` +
		`"last_server_id":99,"server_name":"Hijacked","server_off":true}`)
	rec := s.do("/api/workspaces.updateIntegration", body)
	got := saved(t, s, rec)
	require.Len(t, got.OtherServers, 2, "the stored list stays, entry for entry")
	assert.Equal(t, "Two", got.OtherServers[0].Name)
	assert.Equal(t, "https://two.test", got.OtherServers[0].EndpointURL)
	assert.Equal(t, "token-two", got.OtherServers[0].AccessClientSecret, "and its secret")
	assert.Equal(t, "Three", got.OtherServers[1].Name)
	assert.Equal(t, "token-three", got.OtherServers[1].AccessClientSecret)
	assert.Equal(t, 3, got.LastServerID, "the highest id ever used is the server's own")
	assert.Equal(t, "Main", got.ServerName)
	assert.False(t, got.ServerOff, "server 1 is not switched off by a key that is not a field of the API")
	assert.Equal(t, "token-one", got.AccessClientSecret)

	// Nothing of it is invalid enough to refuse the save: a list with no ids, said in these keys, is ignored too.
	s = newCheckerSwitchServer(t, storedChecker(t))
	rec = s.do("/api/workspaces.updateIntegration", settingsBody(`{"endpoint_url":"https://one.test","access_client_id":"id.one","other_servers":[{"name":"no id"}],"server_off":true}`))
	got = saved(t, s, rec)
	assert.Len(t, got.OtherServers, 2)
	assert.False(t, got.ServerOff)
}
