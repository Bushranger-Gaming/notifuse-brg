package service_test

// Round 3, point 5: Test connection of a server of the list, three ways, each of which looks at EVERY row afterwards: by server_id with the stored
// fields; with typed fields over them; and for a NEW server that is not saved yet (new_server, typed endpoint_url, access id and secret, no
// server_id), which asks through the typed address only, never sends a stored token and records nothing on any server's row. Real PostgreSQL, a fake
// checker per address.

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// everyTable is every row of every table a check can leave something in, as text: the gate's rows (one per server), the pace starts, the checks of
// the lanes, the day counts of the servers, the jobs and the rows of the jobs. Two equal snapshots mean nothing was written anywhere.
func (b *multiBed) everyTable() map[string]string {
	b.t.Helper()
	out := map[string]string{}
	for _, table := range []string{"email_validation_state", "email_validation_pace_starts", "email_validation_lane_checks", "email_validation_server_days",
		"email_validation_jobs", "email_validation_rows", "email_validation_daily"} {
		var text string
		require.NoError(b.t, b.db.QueryRow(`SELECT COALESCE(string_agg(j, E'\n' ORDER BY j), '') FROM (SELECT to_jsonb(t)::text AS j FROM `+table+` t) x`).Scan(&text))
		out[table] = text
	}
	return out
}

// stateRowOf is the gate's row of one server as text ("" when there is none).
func (b *multiBed) stateRowOf(id int) string {
	b.t.Helper()
	var text string
	err := b.db.QueryRow(`SELECT to_jsonb(s)::text FROM email_validation_state s WHERE id = $1`, id).Scan(&text)
	if err != nil {
		return ""
	}
	return text
}

// lastHeaders is the headers of the last request a fake checker got.
func lastHeaders(p *evProbe) http.Header {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.headers.Clone()
}

// testBed is a bed of three servers whose rows exist, a fault on each of them (a good test of a server clears its own and nobody else's), and a
// fourth fake checker that is no server of the list: the address somebody types.
func testBed(t *testing.T) (*multiBed, *evProbe) {
	t.Helper()
	b := newMultiBed(t, 3, defaultEvSettings())
	for _, id := range []int{1, 2, 3} {
		require.NoError(t, b.repo.ForServer(id).EnsureServer(b.ctx, evWS))
	}
	b.exec(`UPDATE email_validation_state SET blocked_reason = 'a fault', blocked_at = $1`, b.clock.Now())
	return b, newEvProbe(t, b.clock.Now)
}

func (b *multiBed) askedAnywhere(extra ...*evProbe) int {
	n := 0
	for _, p := range b.probes {
		n += p.count()
	}
	for _, p := range extra {
		n += p.count()
	}
	return n
}

func TestServers_TestConnection_ByServerIdWithTheStoredFieldsTouchesThatServersRowOnly(t *testing.T) {
	b, typed := testBed(t)
	before := b.everyTable()
	row1, row2, row3 := b.stateRowOf(1), b.stateRowOf(2), b.stateRowOf(3)
	result, err := b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{WorkspaceID: evWS, IntegrationID: "ev1", ServerID: 2})
	require.NoError(t, err)
	require.True(t, result.Reachable, "%+v", result)
	assert.Equal(t, 1, b.probes[2].count(), "one check, through the stored address of server 2")
	assert.Zero(t, b.probes[1].count()+b.probes[3].count()+typed.count(), "through no other")
	assert.Equal(t, row1, b.stateRowOf(1), "server 1's row is as it was")
	assert.Equal(t, row3, b.stateRowOf(3), "server 3's row is as it was")
	assert.NotEqual(t, row2, b.stateRowOf(2), "server 2's own row has its last test")
	assert.Empty(t, b.gateOf(2).BlockedReason)
	after := b.everyTable()
	assert.NotEqual(t, before["email_validation_state"], after["email_validation_state"])
	for _, table := range []string{"email_validation_lane_checks", "email_validation_jobs", "email_validation_rows", "email_validation_daily"} {
		assert.Equal(t, before[table], after[table], table)
	}
	assert.Zero(t, b.count(`SELECT COUNT(*) FROM email_validation_pace_starts WHERE server <> 2`), "no pace start of another server")
	assert.Zero(t, b.count(`SELECT COUNT(*) FROM email_validation_server_days WHERE server <> 2`), "no day count of another server")
}

func TestServers_TestConnection_TypedFieldsOverTheStoredOnesAskThroughTheTypedAddressOnly(t *testing.T) {
	b, typed := testBed(t)
	before := b.everyTable()
	// A typed address without its secret: the stored token belongs to the stored address and goes nowhere; nothing is asked, nothing is written.
	result, err := b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{WorkspaceID: evWS, IntegrationID: "ev1", ServerID: 2, EndpointURL: typed.server.URL})
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationErrorSecretRequired, result.ErrorCode)
	assert.Zero(t, b.askedAnywhere(typed), "no request went anywhere")
	assert.Equal(t, before, b.everyTable(), "and no row of any table changed")

	// With its own token typed: asked through the typed address with the typed token only.
	row1, row3 := b.stateRowOf(1), b.stateRowOf(3)
	result, err = b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{WorkspaceID: evWS, IntegrationID: "ev1", ServerID: 2,
		EndpointURL: typed.server.URL, AccessClientID: "typed.id", AccessClientSecret: "typed-secret"})
	require.NoError(t, err)
	require.True(t, result.Reachable, "%+v", result)
	assert.Equal(t, 1, typed.count(), "one check")
	headers := lastHeaders(typed)
	assert.Equal(t, "typed.id", headers.Get("CF-Access-Client-Id"))
	assert.Equal(t, "typed-secret", headers.Get("CF-Access-Client-Secret"))
	assert.Zero(t, b.askedAnywhere(), "the stored addresses of the servers were not asked")
	assert.Equal(t, row1, b.stateRowOf(1), "server 1's row is as it was")
	assert.Equal(t, row3, b.stateRowOf(3), "server 3's row is as it was")
	assert.Zero(t, b.count(`SELECT COUNT(*) FROM email_validation_pace_starts WHERE server <> 2`))
	assert.Zero(t, b.count(`SELECT COUNT(*) FROM email_validation_server_days WHERE server <> 2`))
}

func TestServers_TestConnection_ANewServerAsksThroughTheTypedAddressOnlyAndWritesNowhere(t *testing.T) {
	b, typed := testBed(t)
	// Server 1 is at its pace: a test of a new server that took server 1's slot would be refused here, and would leave a start behind.
	b.exec(`INSERT INTO email_validation_pace_starts (started_at, lane, provider_group, server) VALUES ($1, 'port25', 'gmail', 1)`, b.clock.Now())
	before := b.everyTable()

	result, err := b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{WorkspaceID: evWS, IntegrationID: "ev1", NewServer: true,
		EndpointURL: typed.server.URL, AccessClientID: "new.id", AccessClientSecret: "new-secret"})
	require.NoError(t, err)
	require.True(t, result.Reachable, "%+v", result)
	assert.Equal(t, 1, typed.count(), "one check, like any test")
	headers := lastHeaders(typed)
	assert.Equal(t, "new.id", headers.Get("CF-Access-Client-Id"))
	assert.Equal(t, "new-secret", headers.Get("CF-Access-Client-Secret"))
	for id, probe := range b.probes {
		assert.Zero(t, probe.count(), "the stored address of server %d was not asked", id)
	}
	assert.Equal(t, before, b.everyTable(), "every row of every table is as it was: no last test, no fault cleared, no slot, no pace, no count")
	assert.Equal(t, "a fault", b.gateOf(1).BlockedReason)
	assert.Nil(t, b.gateOf(1).LastTest)

	// Without an integration, and with no token at all: the same.
	result, err = b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{WorkspaceID: evWS, NewServer: true, EndpointURL: typed.server.URL})
	require.NoError(t, err)
	require.True(t, result.Reachable, "%+v", result)
	assert.Equal(t, 2, typed.count())
	assert.Empty(t, lastHeaders(typed).Get("CF-Access-Client-Id"), "no token typed: none sent, and server 1's is not put in its place")
	assert.Empty(t, lastHeaders(typed).Get("CF-Access-Client-Secret"))
	assert.Equal(t, before, b.everyTable())

	// An address that does not answer: the test says so, and still writes nothing.
	typed.server.Close()
	result, err = b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{WorkspaceID: evWS, IntegrationID: "ev1", NewServer: true,
		EndpointURL: typed.server.URL, AccessClientID: "new.id", AccessClientSecret: "new-secret"})
	require.NoError(t, err)
	assert.False(t, result.Reachable)
	assert.NotEmpty(t, result.ErrorCode)
	assert.False(t, strings.Contains(result.Error, "new-secret"), "no token in the answer")
	assert.Equal(t, before, b.everyTable())
	assert.Zero(t, b.askedAnywhere())
}

func TestServers_TestConnection_ANewServerIsRefusedWhenItIsNotNew(t *testing.T) {
	for name, req := range map[string]domain.TestEmailValidationRequest{
		"with a server_id":              {WorkspaceID: evWS, NewServer: true, ServerID: 2, EndpointURL: "https://new.test"},
		"without an address":            {WorkspaceID: evWS, IntegrationID: "ev1", NewServer: true},
		"an id without its secret":      {WorkspaceID: evWS, NewServer: true, EndpointURL: "https://new.test", AccessClientID: "new.id"},
		"a secret without its id":       {WorkspaceID: evWS, NewServer: true, EndpointURL: "https://new.test", AccessClientSecret: "new-secret"},
		"an address that is no address": {WorkspaceID: evWS, NewServer: true, EndpointURL: "ftp://new.test"},
	} {
		assert.Error(t, req.Validate(), name)
	}
	assert.NoError(t, (&domain.TestEmailValidationRequest{WorkspaceID: evWS, NewServer: true, EndpointURL: "https://new.test", AccessClientID: "new.id", AccessClientSecret: "s"}).Validate())
	assert.NoError(t, (&domain.TestEmailValidationRequest{WorkspaceID: evWS, NewServer: true, EndpointURL: "https://new.test"}).Validate())
}

// Round 10, B: a new server typed with the address of a server that is SAVED is not asked: its worker may be asking that checker through the slot of its
// server at that moment (the gate lets one request through at a time), and a test that takes no slot must not be the second one. The answer says so, with a code of
// its own, whatever the spelling of the address; nothing is written anywhere, and any other address is tested as before.
func TestServers_TestConnection_ANewServerTypedWithASavedServersAddressIsRefusedAndNothingIsAsked(t *testing.T) {
	b, typed := testBed(t)
	before := b.everyTable()
	for id := 1; id <= 3; id++ {
		saved := b.probes[id].server.URL
		for name, spelled := range map[string]string{
			"as saved":                 saved,
			"a trailing slash":         saved + "/",
			"the scheme in upper case": strings.Replace(saved, "http://", "HTTP://", 1),
			"a path":                   saved + "/check",
		} {
			result, err := b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{WorkspaceID: evWS, IntegrationID: "ev1", NewServer: true,
				EndpointURL: spelled, AccessClientID: "new.id", AccessClientSecret: "new-secret"})
			require.NoError(t, err, "server %d, %s", id, name)
			assert.False(t, result.Reachable, "server %d, %s", id, name)
			assert.Equal(t, domain.EmailValidationErrorServerSaved, result.ErrorCode, "server %d, %s", id, name)
			assert.Equal(t, "this server is saved: test it there", result.Error)
			assert.Zero(t, b.askedAnywhere(typed), "nothing was asked: server %d, %s", id, name)
		}
	}
	assert.Equal(t, before, b.everyTable(), "and nothing was written")

	// Without the integration named the saved servers are the workspace's own, and the refusal is the same.
	result, err := b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{WorkspaceID: evWS, NewServer: true, EndpointURL: b.probes[2].server.URL})
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationErrorServerSaved, result.ErrorCode)
	assert.Zero(t, b.askedAnywhere(typed))

	// An address that is no saved server's is tested as before.
	result, err = b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{WorkspaceID: evWS, IntegrationID: "ev1", NewServer: true,
		EndpointURL: typed.server.URL, AccessClientID: "new.id", AccessClientSecret: "new-secret"})
	require.NoError(t, err)
	require.True(t, result.Reachable, "%+v", result)
	assert.Equal(t, 1, typed.count())
	assert.Zero(t, b.askedAnywhere())
}
