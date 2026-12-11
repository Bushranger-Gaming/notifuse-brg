package service

import (
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The case that broke: the CRM's API endpoint and a workspace's custom endpoint are both behind
// Cloudflare, in different accounts. Each resolves to its own anycast addresses, and Cloudflare
// refuses a cross-account CNAME to a proxied host (error 1014), so the DNS ownership check could
// never pass. CUSTOM_ENDPOINT_TRUSTED_HOSTS is the operator's way past it, for exact hosts only.
const (
	trustedTestAPIEndpoint = "https://notifuse.brgdesk.com"
	trustedTestHost        = "go.kangapokies2.com"
	trustedTestURL         = "https://go.kangapokies2.com"
)

// recordingResolver answers the DNS service's lookups from a fixed table and records them, so a
// test can say that no lookup happened at all. Each host has its own addresses, as two Cloudflare
// accounts' hosts do; every host is its own canonical name (no CNAME), which sends the check to
// the A record comparison.
type recordingResolver struct {
	mu    sync.Mutex
	cname []string
	ip    []string
}

func (r *recordingResolver) lookupCNAME(host string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cname = append(r.cname, host)
	return host + ".", nil
}

func (r *recordingResolver) lookupIP(host string) ([]net.IP, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ip = append(r.ip, host)
	switch host {
	case "notifuse.brgdesk.com":
		return []net.IP{net.ParseIP("104.21.10.1"), net.ParseIP("172.67.10.1")}, nil
	default:
		return []net.IP{net.ParseIP("104.21.99.9"), net.ParseIP("172.67.99.9")}, nil
	}
}

func (r *recordingResolver) lookups() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.cname) + len(r.ip)
}

// newTrustedHostsDNSService builds the DNS service with the recording resolver and the operator's
// raw CUSTOM_ENDPOINT_TRUSTED_HOSTS value, parsed the way config parses it.
func newTrustedHostsDNSService(t *testing.T, ctrl *gomock.Controller, raw string) (*DNSVerificationService, *recordingResolver, *pkgmocks.MockLogger) {
	t.Helper()

	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()

	resolver := &recordingResolver{}
	dns := NewDNSVerificationService(mockLogger, trustedTestAPIEndpoint)
	dns.lookupCNAME = resolver.lookupCNAME
	dns.lookupIP = resolver.lookupIP

	hosts, _ := config.ParseCustomEndpointTrustedHosts(raw)
	dns.SetTrustedHosts(hosts)
	return dns, resolver, mockLogger
}

func TestDNSVerificationService_TrustedEndpointHost(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	t.Run("a listed host is trusted whatever the case, trailing dot, port or path of the URL", func(t *testing.T) {
		dns, _, _ := newTrustedHostsDNSService(t, ctrl, "go.kangapokies2.com")

		for _, u := range []string{
			"https://go.kangapokies2.com",
			"http://go.kangapokies2.com",
			"https://GO.KangaPokies2.COM",
			"https://go.kangapokies2.com.",
			"https://go.kangapokies2.com:8443",
			"https://go.kangapokies2.com:8443/",
			"https://go.kangapokies2.com/track/open?x=1",
			"https://user:pw@go.kangapokies2.com",
		} {
			host, trusted := dns.TrustedEndpointHost(u)
			assert.True(t, trusted, "%s", u)
			assert.Equal(t, trustedTestHost, host, "%s: the host to log is normalised", u)
		}
	})

	t.Run("list entries are normalised the same way", func(t *testing.T) {
		dns, _, _ := newTrustedHostsDNSService(t, ctrl, "  GO.KangaPokies2.com. ")

		_, trusted := dns.TrustedEndpointHost(trustedTestURL)
		assert.True(t, trusted)
	})

	t.Run("only the exact host is trusted: not a subdomain, a parent, a look-alike or a userinfo trick", func(t *testing.T) {
		dns, _, _ := newTrustedHostsDNSService(t, ctrl, "go.kangapokies2.com")

		for _, u := range []string{
			"https://kangapokies2.com",
			"https://x.go.kangapokies2.com",
			"https://go.kangapokies2.com.evil.example",
			"https://ago.kangapokies2.com",
			"https://go.kangapokies2.com@evil.example",
			"https://evil.example/go.kangapokies2.com",
			"https://evil.example?h=go.kangapokies2.com",
			"https://go.kangapokies.com",
		} {
			_, trusted := dns.TrustedEndpointHost(u)
			assert.False(t, trusted, "%s", u)
		}
	})

	t.Run("an unparseable URL or one with no host is never trusted", func(t *testing.T) {
		dns, _, _ := newTrustedHostsDNSService(t, ctrl, "go.kangapokies2.com")

		for _, u := range []string{"", "not a url", "https://", "://go.kangapokies2.com", "/go.kangapokies2.com", "https://go.kangapokies2.com:bad"} {
			_, trusted := dns.TrustedEndpointHost(u)
			assert.False(t, trusted, "%q", u)
		}
	})

	t.Run("a wildcard entry trusts nothing, parsed or handed over directly", func(t *testing.T) {
		dns, _, _ := newTrustedHostsDNSService(t, ctrl, "*.kangapokies2.com")
		_, trusted := dns.TrustedEndpointHost("https://go.kangapokies2.com")
		assert.False(t, trusted, "a wildcard is dropped when the environment is read")

		direct := NewDNSVerificationService(pkgmocks.NewMockLogger(ctrl), trustedTestAPIEndpoint)
		direct.SetTrustedHosts([]string{"*.kangapokies2.com", "*", "https://go.kangapokies2.com", "1.2.3.4"})
		for _, u := range []string{"https://go.kangapokies2.com", "https://anything.kangapokies2.com", "https://1.2.3.4", "https://*.kangapokies2.com"} {
			_, trusted := direct.TrustedEndpointHost(u)
			assert.False(t, trusted, "SetTrustedHosts must not accept a pattern: %s", u)
		}
	})

	t.Run("empty, unset, and a service that was never given a list trust nothing", func(t *testing.T) {
		empty, _, _ := newTrustedHostsDNSService(t, ctrl, "")
		_, trusted := empty.TrustedEndpointHost(trustedTestURL)
		assert.False(t, trusted)

		never := NewDNSVerificationService(pkgmocks.NewMockLogger(ctrl), trustedTestAPIEndpoint)
		_, trusted = never.TrustedEndpointHost(trustedTestURL)
		assert.False(t, trusted)

		_, trusted = (&DNSVerificationService{}).TrustedEndpointHost(trustedTestURL)
		assert.False(t, trusted)

		var nilService *DNSVerificationService
		_, trusted = nilService.TrustedEndpointHost(trustedTestURL)
		assert.False(t, trusted)
	})

	t.Run("a look-alike of the listed host is not the listed host", func(t *testing.T) {
		dns, _, _ := newTrustedHostsDNSService(t, ctrl, "go.kangapokies2.com")

		// Unicode lower-casing folds U+0130 and U+212A onto the ASCII letters i and k, but a browser
		// resolves each of these as its own punycode name. Written as escapes: the source says which
		// character each one is.
		for name, u := range map[string]string{
			"dotted capital I (U+0130)":               "https://go.kangapok\u0130es2.com",
			"dotted capital I, percent-encoded":       "https://go.kangapok%C4%B0es2.com",
			"Kelvin sign (U+212A)":                    "https://go.\u212aangapokies2.com",
			"Kelvin sign, percent-encoded":            "https://go.%E2%84%AAangapokies2.com",
			"Cyrillic a (U+0430)":                     "https://go.k\u0430ngapokies2.com",
			"Cyrillic o (U+043E)":                     "https://go.kangap\u043ekies2.com",
			"fullwidth g (U+FF47)":                    "https://\uff47o.kangapokies2.com",
			"fullwidth capital G (U+FF27)":            "https://\uff27O.kangapokies2.com",
			"dotless i (U+0131)":                      "https://go.kangapok\u0131es2.com",
			"dotted capital I with a port and a path": "https://go.kangapok\u0130es2.com:8443/x",
		} {
			host, trusted := dns.TrustedEndpointHost(u)
			assert.False(t, trusted, "%s: %s", name, u)
			assert.Equal(t, "", host, name)
		}

		_, trusted := dns.TrustedEndpointHost("https://go.xn--kangapokies2-u4g.com")
		assert.False(t, trusted, "the punycode name of a look-alike is a different host")
	})

	t.Run("a look-alike entry on the list trusts nothing, parsed or handed over directly", func(t *testing.T) {
		dns, _, _ := newTrustedHostsDNSService(t, ctrl, "go.kangapok\u0130es2.com,go.\u212aangapokies2.com")
		for _, u := range []string{"https://go.kangapokies2.com", "https://go.kangapok\u0130es2.com", "https://go.\u212aangapokies2.com"} {
			_, trusted := dns.TrustedEndpointHost(u)
			assert.False(t, trusted, u)
		}

		direct := NewDNSVerificationService(pkgmocks.NewMockLogger(ctrl), trustedTestAPIEndpoint)
		direct.SetTrustedHosts([]string{"go.kangapok\u0130es2.com", "go.\u212aangapokies2.com"})
		for _, u := range []string{"https://go.kangapokies2.com", "https://go.kangapok\u0130es2.com", "https://go.\u212aangapokies2.com"} {
			_, trusted := direct.TrustedEndpointHost(u)
			assert.False(t, trusted, "SetTrustedHosts must not fold a look-alike onto ASCII: %s", u)
		}
	})

	t.Run("an IPv4 address in any notation a browser accepts is never trusted", func(t *testing.T) {
		// Each of these reaches the loopback (or a private address) in a browser. None is a hostname,
		// so none can be listed, and none can be matched.
		legacy := []string{"127.0.0.1", "127.1", "2130706433", "0x7f000001", "0177.0.0.1", "0x7f.1", "0x7f.0x0.0x0.0x1", "10.1"}

		dns, _, _ := newTrustedHostsDNSService(t, ctrl, strings.Join(legacy, ","))
		direct := NewDNSVerificationService(pkgmocks.NewMockLogger(ctrl), trustedTestAPIEndpoint)
		direct.SetTrustedHosts(legacy)

		for _, h := range legacy {
			for _, u := range []string{"https://" + h, "http://" + h + ":8080/x"} {
				_, trusted := dns.TrustedEndpointHost(u)
				assert.False(t, trusted, "listed through the environment: %s", u)
				_, trusted = direct.TrustedEndpointHost(u)
				assert.False(t, trusted, "listed through SetTrustedHosts: %s", u)
			}
		}
	})

	t.Run("a new list replaces the old one", func(t *testing.T) {
		dns, _, _ := newTrustedHostsDNSService(t, ctrl, "go.kangapokies2.com")
		dns.SetTrustedHosts([]string{"track.example.org"})

		_, trusted := dns.TrustedEndpointHost(trustedTestURL)
		assert.False(t, trusted)
		_, trusted = dns.TrustedEndpointHost("https://track.example.org")
		assert.True(t, trusted)
	})
}

// An unlisted host is checked exactly as it was: the two Cloudflare accounts' addresses differ,
// so the A record comparison fails with the message the operator saw.
func TestDNSVerificationService_VerifyDomainOwnership_UnlistedHostStillChecked(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	for name, raw := range map[string]string{
		"empty list":         "",
		"another host":       "track.example.org",
		"only a wildcard":    "*.kangapokies2.com",
		"a parent host only": "kangapokies2.com",
	} {
		t.Run(name, func(t *testing.T) {
			dns, resolver, _ := newTrustedHostsDNSService(t, ctrl, raw)

			err := dns.VerifyDomainOwnership(context.Background(), trustedTestURL)

			require.Error(t, err)
			var validation domain.ValidationError
			require.ErrorAs(t, err, &validation)
			assert.Contains(t, err.Error(), "A record verification failed")
			assert.Contains(t, err.Error(), trustedTestHost)
			assert.Positive(t, resolver.lookups(), "the check must still resolve the host")
		})
	}
}

// The service-level path the console takes: workspaces.update with a custom endpoint URL, in
// production, where a failed DNS check refuses the save.
func TestWorkspaceService_UpdateWorkspace_CustomEndpointTrustedHosts(t *testing.T) {
	const workspaceID = "testworkspace"

	type outcome struct {
		err      error
		saved    *domain.Workspace
		resolver *recordingResolver
	}

	// run saves a workspace whose custom endpoint is endpointURL, in production, with the operator's
	// raw CUSTOM_ENDPOINT_TRUSTED_HOSTS. wantInfo, when set, is the one info line that must be
	// logged; when empty no info line may be.
	run := func(t *testing.T, raw, endpointURL, wantInfo string) outcome {
		t.Helper()

		// NewController registers its own Finish as a cleanup, which runs after the assertions
		// below: a failure then reads as the save's outcome first and the missing log line second.
		ctrl := gomock.NewController(t)

		dns, resolver, mockLogger := newTrustedHostsDNSService(t, ctrl, raw)
		// Only the expected skip line may be logged at info level: not "DNS verification successful",
		// not a second line.
		if wantInfo != "" {
			mockLogger.EXPECT().Info(wantInfo).Times(1)
		}

		mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mockAuthService := mocks.NewMockAuthService(ctrl)

		svc := NewWorkspaceService(
			mockRepo,
			mocks.NewMockUserRepository(ctrl),
			mocks.NewMockTaskRepository(ctrl),
			mockLogger,
			mocks.NewMockUserServiceInterface(ctrl),
			mockAuthService,
			pkgmocks.NewMockMailer(ctrl),
			&config.Config{RootEmail: "root@example.com", Environment: "production"},
			mocks.NewMockContactService(ctrl),
			mocks.NewMockListService(ctrl),
			mocks.NewMockContactListService(ctrl),
			mocks.NewMockTemplateService(ctrl),
			mocks.NewMockWebhookRegistrationService(ctrl),
			"secret_key",
			&SupabaseService{},
			dns,
			&BlogService{},
			fullyLicensedProvider(ctrl),
		)

		ctx := context.Background()
		mockAuthService.EXPECT().
			AuthenticateUserForWorkspace(ctx, workspaceID).
			Return(ctx, &domain.User{ID: "u1"}, &domain.UserWorkspace{
				UserID: "u1", WorkspaceID: workspaceID, Role: "owner",
			}, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(&domain.Workspace{
			ID:        workspaceID,
			Name:      "Kanga",
			Settings:  domain.WorkspaceSettings{Timezone: "UTC", DefaultLanguage: "en", Languages: []string{"en"}},
			CreatedAt: time.Now().Add(-24 * time.Hour),
		}, nil)

		var saved *domain.Workspace
		mockRepo.EXPECT().Update(ctx, gomock.Any()).
			DoAndReturn(func(_ context.Context, w *domain.Workspace) error {
				saved = w
				return nil
			}).AnyTimes()

		_, err := svc.UpdateWorkspace(ctx, workspaceID, "Kanga", domain.WorkspaceSettings{
			Timezone:          "UTC",
			DefaultLanguage:   "en",
			Languages:         []string{"en"},
			CustomEndpointURL: &endpointURL,
		})
		return outcome{err: err, saved: saved, resolver: resolver}
	}

	skipLine := "custom endpoint go.kangapokies2.com is on CUSTOM_ENDPOINT_TRUSTED_HOSTS; DNS ownership check skipped"

	t.Run("a listed host saves with no DNS lookup and one info line", func(t *testing.T) {
		got := run(t, "go.kangapokies2.com", trustedTestURL, skipLine)

		require.NoError(t, got.err)
		require.NotNil(t, got.saved, "the workspace must be stored")
		require.NotNil(t, got.saved.Settings.CustomEndpointURL)
		assert.Equal(t, trustedTestURL, *got.saved.Settings.CustomEndpointURL)
		assert.Zero(t, got.resolver.lookups(), "the resolver must not be asked at all")
	})

	t.Run("case, port and a list entry written in capitals still match", func(t *testing.T) {
		got := run(t, " GO.KangaPokies2.COM. ", "https://GO.KangaPokies2.com:8443", skipLine)

		require.NoError(t, got.err)
		require.NotNil(t, got.saved)
		assert.Equal(t, "https://GO.KangaPokies2.com:8443", *got.saved.Settings.CustomEndpointURL,
			"the URL is stored as the user wrote it; only the comparison is normalised")
		assert.Zero(t, got.resolver.lookups())
	})

	t.Run("an unlisted host is still checked, and still refused on mismatched addresses", func(t *testing.T) {
		got := run(t, "track.example.org", trustedTestURL, "")

		require.Error(t, got.err)
		assert.Contains(t, got.err.Error(), "A record verification failed")
		assert.Nil(t, got.saved, "a refused check must not store the workspace")
		assert.Positive(t, got.resolver.lookups())
	})

	t.Run("an empty or unset variable keeps today's behaviour", func(t *testing.T) {
		got := run(t, "", trustedTestURL, "")

		require.Error(t, got.err)
		assert.Contains(t, got.err.Error(), "A record verification failed")
		assert.Nil(t, got.saved)
		assert.Positive(t, got.resolver.lookups())
	})

	t.Run("a wildcard entry trusts no host", func(t *testing.T) {
		got := run(t, "*.kangapokies2.com", trustedTestURL, "")

		require.Error(t, got.err)
		assert.Contains(t, got.err.Error(), "A record verification failed")
		assert.Nil(t, got.saved)
		assert.Positive(t, got.resolver.lookups())
	})

	t.Run("a look-alike of a listed host is still checked, not skipped", func(t *testing.T) {
		got := run(t, "go.kangapokies2.com", "https://go.kangapok\u0130es2.com", "")

		require.Error(t, got.err)
		assert.Contains(t, got.err.Error(), "A record verification failed")
		assert.Nil(t, got.saved)
		assert.Positive(t, got.resolver.lookups(), "the DNS check must run for a host that is not the listed one")
	})

	t.Run("an IPv4 literal is still checked, whatever the list says", func(t *testing.T) {
		for _, host := range []string{"127.1", "2130706433", "0x7f000001", "0177.0.0.1", "0x7f.1"} {
			got := run(t, host, "https://"+host, "")

			require.Error(t, got.err, host)
			assert.Nil(t, got.saved, host)
			assert.Positive(t, got.resolver.lookups(), "%s must be checked, not trusted", host)
		}
	})

	t.Run("a sibling of a listed host is still checked", func(t *testing.T) {
		got := run(t, "go.kangapokies2.com", "https://evil.go.kangapokies2.com", "")

		require.Error(t, got.err)
		assert.Nil(t, got.saved)
		assert.Positive(t, got.resolver.lookups())
	})

	t.Run("the URL is still validated: a listed host with another scheme is refused", func(t *testing.T) {
		got := run(t, "go.kangapokies2.com", "ftp://go.kangapokies2.com", "custom endpoint go.kangapokies2.com is on CUSTOM_ENDPOINT_TRUSTED_HOSTS; DNS ownership check skipped")

		require.Error(t, got.err)
		assert.Contains(t, got.err.Error(), "http or https")
		assert.Nil(t, got.saved)
	})
}
