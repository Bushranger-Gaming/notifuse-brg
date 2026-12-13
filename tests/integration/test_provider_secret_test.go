//go:build integration

package integration

import (
	"bufio"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// loginRecorder is a mail server that writes down every login it is offered.
type loginRecorder struct {
	port   int
	mu     sync.Mutex
	logins []string
}

func (r *loginRecorder) seen() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.logins, " ")
}

func newLoginRecorder(t *testing.T) *loginRecorder {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	r := &loginRecorder{port: listener.Addr().(*net.TCPAddr).Port}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go r.talk(conn)
		}
	}()
	return r
}

func (r *loginRecorder) talk(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	say := func(line string) { _, _ = io.WriteString(conn, line+"\r\n") }
	say("220 recorder")
	in, body := bufio.NewScanner(conn), false
	for in.Scan() {
		line := in.Text()
		switch upper := strings.ToUpper(line); {
		case body:
			if line == "." {
				body = false
				say("250 ok")
			}
		case strings.HasPrefix(upper, "EHLO"):
			say("250-recorder")
			say("250 AUTH PLAIN")
		case strings.HasPrefix(upper, "AUTH PLAIN "):
			login, _ := base64.StdEncoding.DecodeString(line[len("AUTH PLAIN "):])
			r.mu.Lock()
			r.logins = append(r.logins, strings.ReplaceAll(string(login), "\x00", "/"))
			r.mu.Unlock()
			say("235 ok")
		case upper == "DATA":
			body = true
			say("354 go on")
		case upper == "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

// A test of a saved integration logs in with its stored password, and a test that names another
// server never sends that password there.
func TestTestProviderKeepsTheStoredPassword(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()
	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	defer suite.Cleanup()
	client, factory := suite.APIClient, suite.DataFactory

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspaceWithPermissions(user.ID, workspace.ID, "member", domain.UserPermissions{
		domain.PermissionResourceTransactional: {Read: true, Write: true},
	}))

	own, foreign := newLoginRecorder(t), newLoginRecorder(t)
	sender := domain.NewEmailSender("noreply@notifuse.test", "Recorder")
	integration, err := factory.SetupWorkspaceWithSMTPProvider(workspace.ID, testutil.WithIntegrationEmailProvider(domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP, Senders: []domain.EmailSender{sender}, RateLimitPerMinute: 60,
		SMTP: &domain.SMTPSettings{Host: "127.0.0.1", Port: own.port, Username: "stored-user", Password: "stored-password"},
	}))
	require.NoError(t, err)
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)

	test := func(port int, username string) string {
		resp, err := client.Post("/api/email.testProvider", map[string]interface{}{
			"workspace_id": workspace.ID, "integration_id": integration.ID, "to": "somebody@example.com",
			"provider": map[string]interface{}{
				"kind": "smtp", "senders": []map[string]interface{}{{"id": sender.ID, "email": sender.Email, "name": sender.Name}}, "rate_limit_per_minute": 60,
				"smtp": map[string]interface{}{"host": "127.0.0.1", "port": port, "username": username, "use_tls": false},
			},
		})
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		answer, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode, string(answer))
		return string(answer)
	}

	assert.Contains(t, test(own.port, ""), `"success":true`)
	assert.Equal(t, "/stored-user/stored-password", own.seen())

	test(foreign.port, "")
	test(foreign.port, "stored-user")
	assert.NotContains(t, foreign.seen(), "stored-password", "the stored password reached a server the request named")
}
