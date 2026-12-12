package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// probeCapture is the server side of the tests below: it records the requests that arrive and
// answers with a recorded reply. It decides nothing.
type probeCapture struct {
	mu       sync.Mutex
	requests []*http.Request
	reply    []byte
	status   int
}

func (c *probeCapture) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		c.requests = append(c.requests, r.Clone(context.Background()))
		status, reply := c.status, c.reply
		c.mu.Unlock()
		if status != 0 && status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(reply)
	})
}

func (c *probeCapture) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.requests)
}

func recordedSafeReply(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("../../pkg/reacher/testdata/safe.json")
	require.NoError(t, err)
	return data
}

type emailValidationTestKit struct {
	svc           *EmailValidationService
	auth          *mocks.MockAuthService
	workspaceRepo *mocks.MockWorkspaceRepository
	repo          *mocks.MockEmailValidationRepository
	workspace     *domain.Workspace
	ctx           context.Context
}

func newEmailValidationTestKit(t *testing.T) *emailValidationTestKit {
	t.Helper()
	ctrl := gomock.NewController(t)
	logger := pkgmocks.NewMockLogger(ctrl)
	logger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(logger).AnyTimes()
	logger.EXPECT().WithFields(gomock.Any()).Return(logger).AnyTimes()
	logger.EXPECT().Info(gomock.Any()).AnyTimes()
	logger.EXPECT().Warn(gomock.Any()).AnyTimes()
	logger.EXPECT().Error(gomock.Any()).AnyTimes()
	logger.EXPECT().Debug(gomock.Any()).AnyTimes()
	auth := mocks.NewMockAuthService(ctrl)
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	evRepo := mocks.NewMockEmailValidationRepository(ctrl)
	kit := &emailValidationTestKit{
		svc:           NewEmailValidationService(auth, workspaceRepo, evRepo, nil, logger),
		auth:          auth,
		workspaceRepo: workspaceRepo,
		repo:          evRepo,
		workspace:     &domain.Workspace{ID: "ws1"},
		ctx:           context.Background(),
	}
	workspaceRepo.EXPECT().GetByID(gomock.Any(), "ws1").DoAndReturn(func(context.Context, string) (*domain.Workspace, error) { return kit.workspace, nil }).AnyTimes()
	// The probe gate: a free slot, released, and the test recorded.
	evRepo.EXPECT().AcquireProbeSlot(gomock.Any(), "ws1", gomock.Any()).Return(domain.EmailValidationSlot{Acquired: true}, nil).AnyTimes()
	evRepo.EXPECT().ReleaseProbeSlot(gomock.Any(), "ws1", gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	evRepo.EXPECT().RecordTest(gomock.Any(), "ws1", gomock.Any()).Return(nil).AnyTimes()
	return kit
}

func (k *emailValidationTestKit) asRole(role string) {
	k.auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws1").
		Return(k.ctx, &domain.User{ID: "u1"}, &domain.UserWorkspace{UserID: "u1", WorkspaceID: "ws1", Role: role}, nil)
}

func (k *emailValidationTestKit) storedIntegration(url string) {
	k.workspace = &domain.Workspace{
		ID: "ws1",
		Integrations: []domain.Integration{{
			ID: "ev1", Name: "Email validation", Type: domain.IntegrationTypeEmailValidation,
			EmailValidationSettings: &domain.EmailValidationSettings{
				EndpointURL: url, AccessClientID: "stored-id.access", AccessClientSecret: "stored-secret", Enabled: true,
			},
		}},
	}
}

// Test connection checks the ONE fixed address through the endpoint and sends the token headers
// of the integration. The server only records what arrives.
func TestEmailValidationService_TestConnection_StoredIntegration(t *testing.T) {
	k := newEmailValidationTestKit(t)
	cap := &probeCapture{reply: recordedSafeReply(t)}
	server := httptest.NewServer(cap.Handler())
	defer server.Close()
	k.asRole("owner")
	k.storedIntegration(server.URL)

	result, err := k.svc.TestConnection(k.ctx, domain.TestEmailValidationRequest{WorkspaceID: "ws1", IntegrationID: "ev1"})
	require.NoError(t, err)
	assert.True(t, result.Reachable)
	assert.Equal(t, "safe", result.Status)
	assert.Equal(t, domain.EmailValidationTestAddress, result.TestAddress)
	assert.Equal(t, "0.11.11", result.ReacherVersion)
	assert.Empty(t, result.Error)

	require.Equal(t, 1, cap.count(), "ONE check")
	req := cap.requests[0]
	assert.Equal(t, "/v0/check_email", req.URL.Path)
	assert.Equal(t, "stored-id.access", req.Header.Get("CF-Access-Client-Id"))
	assert.Equal(t, "stored-secret", req.Header.Get("CF-Access-Client-Secret"))
}

func TestEmailValidationService_TestConnection_TypedValuesWinAndNewIdDropsStoredSecret(t *testing.T) {
	k := newEmailValidationTestKit(t)
	cap := &probeCapture{reply: recordedSafeReply(t)}
	server := httptest.NewServer(cap.Handler())
	defer server.Close()

	// Typed secret with the stored integration: the typed one is sent.
	k.asRole("owner")
	k.storedIntegration("http://unused.test")
	_, err := k.svc.TestConnection(k.ctx, domain.TestEmailValidationRequest{
		WorkspaceID: "ws1", IntegrationID: "ev1", EndpointURL: server.URL, AccessClientID: "typed-id.access", AccessClientSecret: "typed-secret",
	})
	require.NoError(t, err)
	require.Equal(t, 1, cap.count())
	assert.Equal(t, "typed-id.access", cap.requests[0].Header.Get("CF-Access-Client-Id"))
	assert.Equal(t, "typed-secret", cap.requests[0].Header.Get("CF-Access-Client-Secret"))

	// A new id with no secret typed: the stored secret belongs to another token and is not sent.
	k.asRole("owner")
	k.storedIntegration(server.URL)
	_, err = k.svc.TestConnection(k.ctx, domain.TestEmailValidationRequest{
		WorkspaceID: "ws1", IntegrationID: "ev1", AccessClientID: "other-id.access",
	})
	require.NoError(t, err)
	require.Equal(t, 2, cap.count())
	assert.Equal(t, "other-id.access", cap.requests[1].Header.Get("CF-Access-Client-Id"))
	assert.Equal(t, "", cap.requests[1].Header.Get("CF-Access-Client-Secret"), "the stored secret is not sent with another client id")

	// The id left as stored and the secret left blank: the stored secret is used.
	k.asRole("owner")
	k.storedIntegration(server.URL)
	_, err = k.svc.TestConnection(k.ctx, domain.TestEmailValidationRequest{WorkspaceID: "ws1", IntegrationID: "ev1"})
	require.NoError(t, err)
	assert.Equal(t, "stored-secret", cap.requests[2].Header.Get("CF-Access-Client-Secret"))
}

func TestEmailValidationService_TestConnection_Failures(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		wantCode string
		wantText string
	}{
		{"401 from Access", http.StatusUnauthorized, domain.EmailValidationErrorAccessRejected, "Access token rejected"},
		{"403 from Access", http.StatusForbidden, domain.EmailValidationErrorAccessRejected, "Access token rejected"},
		{"a 502 from the tunnel", http.StatusBadGateway, domain.EmailValidationErrorHTTPStatus, "HTTP 502"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k := newEmailValidationTestKit(t)
			cap := &probeCapture{status: tc.status}
			server := httptest.NewServer(cap.Handler())
			defer server.Close()
			k.asRole("owner")
			result, err := k.svc.TestConnection(k.ctx, domain.TestEmailValidationRequest{WorkspaceID: "ws1", EndpointURL: server.URL, AccessClientID: "id", AccessClientSecret: "secret"})
			require.NoError(t, err, "a failed test is an answer, not an error")
			assert.False(t, result.Reachable)
			assert.Equal(t, tc.wantCode, result.ErrorCode)
			assert.Contains(t, result.Error, tc.wantText)
			assert.Empty(t, result.Status)
			assert.NotContains(t, result.Error, "secret")
		})
	}

	t.Run("an unreachable endpoint", func(t *testing.T) {
		k := newEmailValidationTestKit(t)
		server := httptest.NewServer(http.NotFoundHandler())
		url := server.URL
		server.Close()
		k.asRole("owner")
		result, err := k.svc.TestConnection(k.ctx, domain.TestEmailValidationRequest{WorkspaceID: "ws1", EndpointURL: url})
		require.NoError(t, err)
		assert.False(t, result.Reachable)
		assert.Equal(t, domain.EmailValidationErrorUnreachable, result.ErrorCode)
	})

	t.Run("a bad endpoint URL", func(t *testing.T) {
		k := newEmailValidationTestKit(t)
		k.asRole("owner")
		result, err := k.svc.TestConnection(k.ctx, domain.TestEmailValidationRequest{WorkspaceID: "ws1", EndpointURL: "not a url"})
		require.NoError(t, err)
		assert.Equal(t, domain.EmailValidationErrorBadEndpoint, result.ErrorCode)
	})
}

func TestEmailValidationService_TestConnection_OnlyOwnersAndKnownIntegrations(t *testing.T) {
	t.Run("a member who is not the owner is refused before any call", func(t *testing.T) {
		k := newEmailValidationTestKit(t)
		cap := &probeCapture{reply: recordedSafeReply(t)}
		server := httptest.NewServer(cap.Handler())
		defer server.Close()
		k.asRole("member")
		_, err := k.svc.TestConnection(k.ctx, domain.TestEmailValidationRequest{WorkspaceID: "ws1", EndpointURL: server.URL})
		var unauthorized *domain.ErrUnauthorized
		require.ErrorAs(t, err, &unauthorized)
		assert.Equal(t, 0, cap.count())
	})

	t.Run("an integration of another type or an unknown id", func(t *testing.T) {
		k := newEmailValidationTestKit(t)
		k.asRole("owner")
		k.workspace = &domain.Workspace{
			ID:           "ws1",
			Integrations: []domain.Integration{{ID: "fc1", Name: "fc", Type: domain.IntegrationTypeFirecrawl, FirecrawlSettings: &domain.FirecrawlSettings{}}},
		}
		_, err := k.svc.TestConnection(k.ctx, domain.TestEmailValidationRequest{WorkspaceID: "ws1", IntegrationID: "fc1"})
		assert.ErrorContains(t, err, "integration not found")
	})

	t.Run("a request with no endpoint and no integration", func(t *testing.T) {
		k := newEmailValidationTestKit(t)
		_, err := k.svc.TestConnection(k.ctx, domain.TestEmailValidationRequest{WorkspaceID: "ws1"})
		assert.Error(t, err)
	})
}

// What is staged for an upload reads back as the row the caller sent, with every field it carried:
// a zero timestamp is not written out, since the import's own reader refuses it.
func TestStagedContactJSON_RoundTripsWhatTheImportReads(t *testing.T) {
	contact, err := domain.FromJSON(gjson.Parse(`{"email":"Qa+Staged@Example.test","first_name":"Quinn","country":"AU","custom_string_1":"vip","custom_number_1":12.5,"custom_json_1":{"tier":"gold"}}`))
	require.NoError(t, err)

	staged, err := stagedContactJSON(contact)
	require.NoError(t, err)
	assert.NotContains(t, string(staged), "created_at", "a timestamp the row did not carry is not written out")
	assert.NotContains(t, string(staged), "contact_lists")

	read, err := domain.FromJSON(gjson.ParseBytes(staged))
	require.NoError(t, err)
	assert.Equal(t, "qa+staged@example.test", read.Email)
	assert.Equal(t, contact.FirstName, read.FirstName)
	assert.Equal(t, contact.Country, read.Country)
	assert.Equal(t, contact.CustomString1, read.CustomString1)
	assert.Equal(t, contact.CustomNumber1, read.CustomNumber1)
	assert.Equal(t, contact.CustomJSON1, read.CustomJSON1)

	// A row that did carry its dates keeps them.
	dated, err := domain.FromJSON(gjson.Parse(`{"email":"dated@example.test","created_at":"2024-05-01T10:00:00Z"}`))
	require.NoError(t, err)
	staged, err = stagedContactJSON(dated)
	require.NoError(t, err)
	read, err = domain.FromJSON(gjson.ParseBytes(staged))
	require.NoError(t, err)
	assert.True(t, dated.CreatedAt.Equal(read.CreatedAt))
}
